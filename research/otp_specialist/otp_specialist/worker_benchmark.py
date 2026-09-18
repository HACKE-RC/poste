"""Persistent JSONL worker CPU comparison on explicitly supplied development mail."""

from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
import math
import os
from pathlib import Path
import random
import select
import signal
import statistics
import subprocess
import time

from .evaluation import evaluate_predictions


def sha256(path):
    digest = hashlib.sha256()
    with Path(path).open("rb") as handle:
        for block in iter(lambda: handle.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def write_json(path, value):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(value, indent=2, allow_nan=False) + "\n")
    temporary.replace(path)


def statistics_ms(values):
    values = sorted(values)
    return {"observations": len(values), "p50_ms": statistics.median(values) if values else None,
            "sample_p95_ms": values[math.ceil(.95 * len(values)) - 1] if values else None,
            "maximum_ms": max(values) if values else None}


def byte_bin(size):
    return "0-255" if size < 256 else "256-1023" if size < 1024 else "1024-4095" if size < 4096 else "4096+"


def process_state(pid):
    try:
        fields = dict(line.split(":", 1) for line in Path(f"/proc/{pid}/status").read_text().splitlines())
        return {"pid": pid, "rss_bytes": int(fields["VmRSS"].split()[0]) * 1024,
                "peak_rss_bytes": int(fields["VmHWM"].split()[0]) * 1024,
                "resident_threads": int(fields["Threads"]), "affinity": sorted(os.sched_getaffinity(pid)),
                "scope": "Direct worker process, excluding driver; thread count is resident, not active cores"}
    except (FileNotFoundError, ProcessLookupError, KeyError):
        return {"pid": pid, "unavailable": True}


class JsonlWorker:
    """One outstanding request; any transport failure kills the process group."""

    def __init__(self, command, *, cwd, environment, stderr_path):
        self.started = time.perf_counter()
        self.log = Path(stderr_path).open("wb")
        try:
            self.process = subprocess.Popen(command, cwd=cwd, env=environment, stdin=subprocess.PIPE,
                stdout=subprocess.PIPE, stderr=self.log, bufsize=0, start_new_session=True)
        except Exception:
            self.log.close()
            raise
        os.set_blocking(self.process.stdin.fileno(), False)
        os.set_blocking(self.process.stdout.fileno(), False)
        self.closed = False

    def request(self, text, timeout=30.):
        if self.closed or self.process.poll() is not None:
            raise RuntimeError("worker_unavailable")
        deadline = time.perf_counter() + timeout
        payload = (json.dumps({"text": text}, ensure_ascii=False) + "\n").encode()
        source, sink = self.process.stdout.fileno(), self.process.stdin.fileno()
        try:
            # Unsolicited output would otherwise become the next request's reply.
            if select.select([source], [], [], 0)[0]:
                raise ValueError("unexpected_worker_output")
            offset = 0
            while offset < len(payload):
                remaining = deadline - time.perf_counter()
                if remaining <= 0 or not select.select([], [sink], [], remaining)[1]:
                    raise TimeoutError("worker_timeout")
                offset += os.write(sink, payload[offset:])
            response = bytearray()
            while b"\n" not in response:
                remaining = deadline - time.perf_counter()
                if remaining <= 0 or not select.select([source], [], [], remaining)[0]:
                    raise TimeoutError("worker_timeout")
                block = os.read(source, 65536)
                if not block:
                    raise RuntimeError("worker_exited")
                response.extend(block)
                if len(response) > 1 << 20:
                    raise ValueError("oversized_worker_response")
            line, extra = response.split(b"\n", 1)
            if extra:
                raise ValueError("multiple_worker_responses")
            value = json.loads(line)
            if not isinstance(value, dict):
                raise ValueError("worker_response_not_object")
            return value
        except Exception:
            self.close(force=True)
            raise

    def close(self, force=False):
        if self.closed:
            return
        self.closed = True
        if self.process.poll() is None:
            os.killpg(self.process.pid, signal.SIGKILL if force else signal.SIGTERM)
            try:
                self.process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                os.killpg(self.process.pid, signal.SIGKILL)
                self.process.wait()
        self.process.stdin.close()
        self.process.stdout.close()
        self.log.close()


def checked_prediction(row, response):
    if response.get("error"):
        return {"id": row["id"], "spans": [], "error": "worker_error"}
    matches = response.get("matches")
    if not isinstance(matches, list):
        raise ValueError("matches_not_list")
    spans = []
    for match in matches:
        if not isinstance(match, dict):
            raise ValueError("invalid_match")
        start, end, text, score = (match[key] for key in ("start", "end", "text", "confidence"))
        if type(start) is not int or type(end) is not int or not 0 <= start < end <= len(row["text"]) or row["text"][start:end] != text:
            raise ValueError("invalid_source_span")
        if type(score) not in (int, float) or not math.isfinite(score) or not 0 <= score <= 1:
            raise ValueError("invalid_score")
        spans.append({"start": start, "end": end, "text": text, "score": float(score)})
    return {"id": row["id"], "spans": sorted(spans, key=lambda s: (s["start"], s["end"], s["text"]))}


def repeat_difference(reference, prediction):
    if reference.get("error") or prediction.get("error"):
        return {"different": reference.get("error") != prediction.get("error"), "max_score_drift": None}
    signature = lambda row: [(s["start"], s["end"], s["text"]) for s in row["spans"]]
    if signature(reference) != signature(prediction):
        return {"different": True, "max_score_drift": None}
    drift = max((abs(a["score"] - b["score"]) for a, b in zip(reference["spans"], prediction["spans"], strict=True)), default=0.)
    return {"different": drift > 1e-6, "max_score_drift": drift}


def run_round(configuration, rows, order, references, output, round_index, root, timeout):
    environment = dict(os.environ)
    environment.update({"OMP_NUM_THREADS": "1", "MKL_NUM_THREADS": "1", "OPENBLAS_NUM_THREADS": "1",
        "TOKENIZERS_PARALLELISM": "false", "POSTE_OTP_DECODER": "python",
        "HF_HUB_OFFLINE": "1", "TRANSFORMERS_OFFLINE": "1"})
    result = {"configuration": configuration["name"], "round": round_index, "startup": {}, "warmups": [], "requests": []}
    worker = None
    try:
        try:
            worker = JsonlWorker(configuration["command"], cwd=root, environment=environment,
                                 stderr_path=output / f"round{round_index}-{configuration['name']}.stderr")
            response = worker.request("", timeout=90.)
            startup = checked_prediction({"id": "startup", "text": ""}, response)
            if startup.get("error"):
                raise RuntimeError("startup_worker_error")
            result["startup"] = {"success": True, "launch_to_empty_response_ms": (time.perf_counter() - worker.started) * 1000,
                                 "process": process_state(worker.process.pid)}
        except Exception as error:
            result["startup"] = {"success": False, "error": type(error).__name__,
                                 "launch_to_failure_ms": (time.perf_counter() - worker.started) * 1000 if worker else None}
            if worker:
                worker.close(force=True)
        for phase in ("warmups", "requests"):
            for index, row_index in enumerate(order):
                row = rows[row_index]
                record = {"id": row["id"], "utf8_bytes": len(row["text"].encode()), "request_attempted": False, "latency_ms": None}
                if worker is None or worker.closed:
                    prediction = {"id": row["id"], "spans": [], "error": "not_sent_after_worker_failure"}
                else:
                    started = time.perf_counter()
                    record["request_attempted"] = True
                    try:
                        response = worker.request(row["text"], timeout)
                        record["latency_ms"] = (time.perf_counter() - started) * 1000
                        prediction = checked_prediction(row, response)
                    except Exception as error:
                        record["latency_ms"] = (time.perf_counter() - started) * 1000
                        prediction = {"id": row["id"], "spans": [], "error": type(error).__name__}
                reference = references.get(row["id"])
                if reference is None and not prediction.get("error"):
                    references[row["id"]] = prediction
                record["repeat_check"] = repeat_difference(reference, prediction) if reference is not None else None
                record["prediction"] = prediction
                result[phase].append(record)
                if (index + 1) % 60 == 0:
                    print(json.dumps({"configuration": configuration["name"], "round": round_index,
                                      "phase": phase, "completed": index + 1}), flush=True)
        result["process_after_work"] = process_state(worker.process.pid) if worker else {"unavailable": True}
    finally:
        if worker:
            worker.close()
    timed = result["requests"]
    if len(timed) != len(rows) or len({record["id"] for record in timed}) != len(rows):
        raise RuntimeError("Timed request denominator or unique IDs changed")
    evaluated = evaluate_predictions(rows, [record["prediction"] for record in timed], threshold=0.)
    by_id = {example["id"]: example for example in evaluated["examples"]}
    for record in timed:
        example = by_id[record["id"]]
        record.update(correct=example["correct"], action=example["action"], gold_action=example["gold_action"])
    result["action_summary"] = {key: value for key, value in evaluated["summary"].items()
                                if key not in ("latency_ms", "single_action_zero_error_upper95")}
    return result


def summarize(results, names):
    summaries = {}
    for name in names:
        rounds = [value for value in results if value["configuration"] == name]
        timed = [record for value in rounds for record in value["requests"]]
        warm = [record for value in rounds for record in value["warmups"]]
        errors = Counter(record["prediction"]["error"] for record in timed if record["prediction"].get("error"))
        memory = [value["process_after_work"] for value in rounds if not value["process_after_work"].get("unavailable")]
        summaries[name] = {"process_rounds": len(rounds), "startup_failures": sum(not value["startup"]["success"] for value in rounds),
            "requested_messages": len(timed), "request_attempts": sum(record["request_attempted"] for record in timed),
            "failed_messages": sum(errors.values()), "failure_types": dict(errors),
            "warmup_messages": len(warm), "warmup_failures": sum(bool(record["prediction"].get("error")) for record in warm),
            "repeat_mismatches": sum(bool(record["repeat_check"] and record["repeat_check"]["different"]) for record in warm + timed),
            "max_repeat_score_drift": max((record["repeat_check"]["max_score_drift"] or 0 for record in warm + timed if record["repeat_check"]), default=0.),
            "launch_to_empty_response": statistics_ms([value["startup"]["launch_to_empty_response_ms"] for value in rounds if value["startup"]["success"]]),
            "warm_roundtrip": statistics_ms([record["latency_ms"] for record in timed if record["latency_ms"] is not None]),
            "byte_bins": {bin_name: {"requested_messages": sum(byte_bin(record["utf8_bytes"]) == bin_name for record in timed),
                "failed_messages": sum(bool(record["prediction"].get("error")) for record in timed if byte_bin(record["utf8_bytes"]) == bin_name),
                **statistics_ms([record["latency_ms"] for record in timed if byte_bin(record["utf8_bytes"]) == bin_name and record["latency_ms"] is not None])}
                for bin_name in ("0-255", "256-1023", "1024-4095", "4096+")},
            "correct_actions_including_repeats": sum(record["correct"] for record in timed),
            "accuracy_including_repeats": sum(record["correct"] for record in timed) / len(timed) if timed else None,
            "per_round_action_summary": [value["action_summary"] for value in rounds],
            "maximum_worker_rss_bytes": max((value["rss_bytes"] for value in memory), default=None),
            "maximum_worker_peak_rss_bytes": max((value["peak_rss_bytes"] for value in memory), default=None),
            "resident_thread_counts": sorted({value["resident_threads"] for value in memory})}
    return summaries


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[3])
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("--rounds", type=int, default=3)
    parser.add_argument("--timeout", type=float, default=30.)
    args = parser.parse_args()
    if args.rounds < 1 or args.timeout <= 0:
        parser.error("rounds and timeout must be positive")
    root = args.root.resolve()
    package = root / "research/otp_specialist"
    rows = [json.loads(line) for line in args.data.read_text().splitlines() if line.strip()]
    if len(rows) != 120 or any(row.get("split") not in ("dev", "development") for row in rows):
        raise ValueError("This declared benchmark requires all120 development messages")
    evaluate_predictions(rows, [], 0.)  # Validate unique IDs and gold coordinates before timing.
    if args.output.exists() and any(args.output.iterdir()):
        raise ValueError("Use a new output directory to preserve previous timing evidence")
    args.output.mkdir(parents=True, exist_ok=True)
    cpus = {1, 3, 6, 8}
    if not cpus.issubset(os.sched_getaffinity(0)):
        raise ValueError("Declared four-P-core CPU affinity is unavailable")
    os.sched_setaffinity(0, cpus)
    incumbent = root / "internal/otp/runtime"
    runtime = package / "runtime"
    configurations = [{"name": "production_gliner_threads4", "command": [str(incumbent / ".venv/bin/python"), str(incumbent / "worker.py")],
        "threads": 4, "model": "fastino/gliner2.5-small-v1", "revision": "f1e4d8fdd6fe328f45dee6aca3e6a07c9db4296e"}]
    for name, run, variant, threads in (("scratch_v2_int8_threads1", "scratch192-full-v2-seed17", "int8", 1),
                                       ("scratch_v2_int8_threads4", "scratch192-full-v2-seed17", "int8", 4),
                                       ("ettin_v2_fp32_threads4", "ettin17m-full-v2-seed17", "fp32", 4)):
        directory = package / "runs" / run / "onnx"
        manifest = json.loads((directory / "manifest.json").read_text())
        configurations.append({"name": name, "variant": variant, "threads": threads, "classifier_threads": 1,
            "manifest_sha256": sha256(directory / "manifest.json"), "checkpoint_sha256": manifest["checkpoint_sha256"],
            "graph_sha256": {graph: info["sha256"] for graph, info in manifest["variants"][variant].items()},
            "command": [str(runtime / ".venv/bin/python"), str(runtime / "worker.py"), "--export", str(directory),
                        "--variant", variant, "--threads", str(threads), "--threshold", "0.5"]})
    source_paths = [Path(__file__), incumbent / "worker.py", incumbent / "uv.lock", runtime / "worker.py", runtime / "uv.lock"]
    source_paths += [package / "otp_specialist" / name for name in ("onnx_inference.py", "deployed_tokenization.py", "tokenization.py", "source_alignment.py", "decoding.py", "windowing.py", "evaluation.py", "tags.py")]
    cache = Path(os.environ.get("HF_HUB_CACHE", Path(os.environ.get("HF_HOME", Path.home() / ".cache/huggingface")) / "hub"))
    snapshot = cache / "models--fastino--gliner2.5-small-v1/snapshots/f1e4d8fdd6fe328f45dee6aca3e6a07c9db4296e"
    if not snapshot.is_dir():
        raise ValueError("Pinned original GLiNER model must already be cached; no downloads during benchmark")
    baseline_files = {path.name: {"sha256": sha256(path), "bytes": path.stat().st_size} for path in snapshot.iterdir()
                      if path.is_file() and path.suffix in (".json", ".safetensors")}
    configurations[0]["cached_model_files"] = baseline_files
    runtime_versions = {}
    for name, directory, packages in (("production", incumbent, ["torch", "gliner2", "transformers"]),
                                       ("research", runtime, ["onnxruntime", "numpy", "tokenizers"])):
        code = "import importlib.metadata,json,sys;print(json.dumps({'python':sys.version,'packages':{name:importlib.metadata.version(name) for name in sys.argv[1:]}}))"
        runtime_versions[name] = json.loads(subprocess.check_output([str(directory / ".venv/bin/python"), "-c", code, *packages], text=True))
    topology = {str(cpu): {name: (Path(f"/sys/devices/system/cpu/cpu{cpu}/topology") / name).read_text().strip()
                           for name in ("physical_package_id", "core_id", "thread_siblings_list")} for cpu in sorted(cpus)}
    report = {"protocol": {"rounds": args.rounds, "messages_per_round": 120, "seed": 17,
        "warmup": "First empty response loads model, then every input once before timing the same per-round order",
        "order": "Seed17 randomized config order per round; independently seed17+round randomized message order shared by all configurations",
        "threshold": "Worker acceptance policy: GLiNER unchanged extraction0.5 and purpose veto0.9; specialist ranking0.5. Returned spans scored without further filtering.",
        "decoder": "python", "timeout_seconds": args.timeout, "startup_timeout_seconds": 90,
        "memory": "Direct persistent worker process /proc VmRSS and VmHWM; excludes driver; resident threads are not active cores",
        "includes": "JSON serialization, pipe IPC, worker tokenization, model, source decoder, window planning/merge where used, and response JSON parsing",
        "excludes": "MIME/HTML normalization, Go client and UI; source/action validation happens after the timed roundtrip",
        "startup": "Launch through first empty response, including interpreter/import/model load; filesystem caches not evicted",
        "repeat_check": "Exact returned source spans; score tolerance1e-6 against each configuration's first successful warmup result",
        "limitations": "120 authored development messages and repeated observations are correlated; sample p95 is descriptive, not a production tail guarantee. No calibration/challenge accessed. No text response cache.",
        "cpu_affinity": sorted(cpus)}, "hardware": {"kernel": os.uname().release, "cpu_topology": topology,
            "cpu_model": next(line.split(":", 1)[1].strip() for line in Path("/proc/cpuinfo").read_text().splitlines() if line.startswith("model name"))},
        "configurations": configurations, "runtime_versions": runtime_versions, "data_sha256": sha256(args.data),
        "source_sha256": {str(path.relative_to(root)): sha256(path) for path in source_paths}, "rounds": [], "summary": {}}
    references = {configuration["name"]: {} for configuration in configurations}
    write_json(args.output / "results.json", report)
    config_random = random.Random(17)
    for round_index in range(args.rounds):
        order = list(range(len(rows)))
        random.Random(17 + round_index).shuffle(order)
        shuffled = list(configurations)
        config_random.shuffle(shuffled)
        for configuration in shuffled:
            value = run_round(configuration, rows, order, references[configuration["name"]], args.output, round_index, root, args.timeout)
            report["rounds"].append(value)
            report["summary"] = summarize(report["rounds"], references)
            write_json(args.output / "results.json", report)
            print(json.dumps({"finished": configuration["name"], "round": round_index}), flush=True)
    report["complete"] = True
    report["operationally_valid"] = all(not value["failed_messages"] and not value["warmup_failures"] and not value["startup_failures"] and not value["repeat_mismatches"] for value in report["summary"].values())
    report["source_hashes_unchanged"] = all(sha256(root / name) == digest for name, digest in report["source_sha256"].items())
    report["frozen_inputs_unchanged"] = sha256(args.data) == report["data_sha256"] and all(sha256(snapshot / name) == entry["sha256"] for name, entry in baseline_files.items())
    for configuration in configurations[1:]:
        directory = Path(configuration["command"][3])
        manifest = json.loads((directory / "manifest.json").read_text())
        report["frozen_inputs_unchanged"] &= sha256(directory / "manifest.json") == configuration["manifest_sha256"]
        report["frozen_inputs_unchanged"] &= all(sha256(directory / manifest["variants"][configuration["variant"]][name]["file"]) == expected
                                                for name, expected in configuration["graph_sha256"].items())
    report["operationally_valid"] &= report["source_hashes_unchanged"] and report["frozen_inputs_unchanged"]
    write_json(args.output / "results.json", report)
    compact = {key: value for key, value in report.items() if key != "rounds"}
    compact.update(raw_results=str(args.output / "results.json"), raw_results_sha256=sha256(args.output / "results.json"))
    write_json(args.evidence, compact)


if __name__ == "__main__":
    main()
