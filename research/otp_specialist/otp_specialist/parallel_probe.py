"""Bounded CPU scheduling probe; development/synthetic inputs, never a holdout.

Each configuration/round runs in a fresh process. Batch response latency is
never divided by batch size; throughput and queued response time are separate.
"""

from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import importlib.metadata
import json
import math
import os
from pathlib import Path
import random
import statistics
import subprocess
import sys
import threading
import time


def _write(path, value):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n")
    temporary.replace(path)


def _sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def _process_state():
    status = {}
    for line in Path("/proc/self/status").read_text().splitlines():
        name, _, value = line.partition(":")
        if name in ("VmRSS", "VmHWM"):
            status[name + "_bytes"] = int(value.split()[0]) * 1024
        elif name == "Threads":
            status[name] = int(value)
    return status


def _stats(values):
    return {"n": len(values), "median_ms": statistics.median(values),
            "sample_p95_ms": sorted(values)[math.ceil(.95 * len(values)) - 1]}


def _signature(prediction):
    return [(s["start"], s["end"], s["text"], s["purpose"], s["status"])
            for s in prediction["spans"]]


def _compare(reference, actual):
    if actual.get("error") or _signature(reference) != _signature(actual):
        return False, None
    drift = max((abs(a["score"] - b["score"])
                 for a, b in zip(reference["spans"], actual["spans"], strict=True)), default=0.)
    accepted = lambda p: {s["text"] for s in p["spans"] if s["score"] >= .5}
    return drift <= 1e-4 and accepted(reference) == accepted(actual), drift


def _configs():
    base = {"threads": 1, "classifier_threads": 1, "execution_mode": "sequential", "interop_threads": 1}
    definitions = [
        ("serial1", {}, 1, 1), ("intra2", {"threads": 2}, 1, 1),
        ("intra4", {"threads": 4}, 1, 1),
        ("batch2", {}, 2, 1), ("batch4", {}, 4, 1), ("batch8", {}, 8, 1),
        ("workers2", {}, 1, 2), ("workers4", {}, 1, 4),
        ("workers2_intra2", {"threads": 2}, 1, 2),
        ("graph_parallel2", {"execution_mode": "parallel", "interop_threads": 2}, 1, 1),
        ("legacy_intra4_head4", {"threads": 4, "classifier_threads": 4}, 1, 1),
    ]
    return [{"name": name, "runtime": base | changes, "batch": batch, "concurrency": concurrency}
            for name, changes, batch, concurrency in definitions]


def prepare_workloads(directory, development, output):
    from .onnx_inference import OnnxOTPModel, predict_batch
    from .tokenization import ByteBPETokenizer
    from .windowing import split_text

    tokenizer = ByteBPETokenizer.load(directory / "tokenizer.json")
    rows = [json.loads(line) for line in development.read_text().splitlines() if line.strip()]
    if not rows or any(row.get("split") not in ("dev", "development") for row in rows):
        raise ValueError("Probe input must contain development rows only")
    eligible = [row for row in rows[:1024] if any(s.get("eligible") for s in row["spans"])]
    if not eligible:
        raise ValueError("A development positive is required for representative cached-head work")
    chosen = min(eligible, key=lambda row: (abs(len(tokenizer.encode(row["text"]).input_ids) - 64), row["id"]))
    long_text = chosen["text"] + "\n" + "This notice describes account preferences and service availability. " * 180
    cases = [{"name": "short_dev", "text": chosen["text"], "origin_id": chosen["id"]},
             {"name": "long_synthetic", "text": split_text(long_text, tokenizer, 512, 64)[0].text,
              "origin_id": chosen["id"], "construction": "Development prefix plus neutral repeated boilerplate, first complete 512-token window"}]
    model = OnnxOTPModel(directory, "int8", threads=1, classifier_threads=1)
    for case in cases:
        encoded = tokenizer.encode(case["text"])
        case.update({"tokens": len(encoded.input_ids), "bytes": len(encoded.byte_ids),
                     "text_sha256": hashlib.sha256(case["text"].encode()).hexdigest(),
                     "reference": predict_batch(model, tokenizer, [{"id": case["name"], "text": case["text"]}])[0]})
        eligible_gold = {(span["start"], span["end"], span["text"]) for span in chosen["spans"] if span.get("eligible")}
        proposals = {(span["start"], span["end"], span["text"]) for span in case["reference"]["spans"]}
        if not proposals or not eligible_gold.intersection(proposals):
            raise ValueError("Workload reference must propose an original eligible gold span and exercise classification")
        case["reference_candidates"] = len(proposals)
        case["reference_proposes_original_eligible_gold"] = True
    _write(output, {"development_sha256": _sha(development), "cases": cases})


def worker(directory, workload_path, config, windows, round_index):
    from .onnx_inference import OnnxOTPModel, predict_batch, predict_encoded_batch
    from .tokenization import ByteBPETokenizer

    imported = _process_state()
    started = time.perf_counter()
    model = OnnxOTPModel(directory, "int8", **config["runtime"])
    tokenizer = ByteBPETokenizer.load(directory / "tokenizer.json")
    loaded = _process_state()
    result = {"configuration": config, "runtime_configuration": model.runtime_configuration,
              "round": round_index, "imported_process": imported, "loaded_process": loaded,
              "model_and_tokenizer_load_ms": (time.perf_counter() - started) * 1000,
              "affinity": sorted(os.sched_getaffinity(0)), "cases": []}
    cases = json.loads(workload_path.read_text())["cases"]
    order = [(case, mode) for case in cases for mode in ("pretokenized", "end_to_end")]
    random.Random(1700 + round_index).shuffle(order)
    for case, mode in order:
        size = config["batch"]
        rows = [{"id": str(index), "text": case["text"]} for index in range(size)]
        encoded = tokenizer.encode_numpy_batch([case["text"]] * size)

        def call():
            profile = {}
            begin = time.perf_counter()
            predictions = (predict_batch(model, tokenizer, rows, stage_times=profile) if mode == "end_to_end"
                           else predict_encoded_batch(model, encoded, rows, stage_times=profile))
            end = time.perf_counter()
            return {"start": begin, "end": end, "service_ms": (end - begin) * 1000,
                    "stages_ms": profile, "attempted_windows": size, "predictions": predictions}

        def validate(batch):
            predictions = batch.pop("predictions")
            expected_ids = [row["id"] for row in rows]
            actual_ids = [prediction["id"] for prediction in predictions]
            if len(predictions) != batch["attempted_windows"] or len(set(actual_ids)) != len(actual_ids) or actual_ids != expected_ids:
                raise ValueError("Prediction count or unique request IDs do not match the attempted batch")
            batch["checked_windows"] = len(predictions)
            checks = [_compare(case["reference"], pred) for pred in predictions]
            batch["mismatches"] = sum(not valid for valid, _ in checks)
            batch["max_score_drift"] = max((drift for _, drift in checks if drift is not None), default=0.)

        warmup = [call() for _ in range(2)]
        for batch in warmup:
            validate(batch)
        with ThreadPoolExecutor(max_workers=config["concurrency"]) as pool:
            # Establish workers before timing, then release all work at one burst.
            barrier = threading.Barrier(config["concurrency"])
            list(pool.map(lambda _: barrier.wait(), range(config["concurrency"])))
            burst_started = time.perf_counter()
            futures = [pool.submit(call) for _ in range(windows // size)]
            batches = [future.result() for future in futures]
            finished = time.perf_counter()
            live_state = _process_state()
        makespan = (finished - burst_started) * 1000
        responses = [(batch["end"] - burst_started) * 1000 for batch in batches for _ in range(size)]
        for batch in batches:
            validate(batch)
            batch["queue_ms"] = (batch.pop("start") - burst_started) * 1000
            batch["response_ms"] = (batch.pop("end") - burst_started) * 1000
        result["cases"].append({"name": case["name"], "mode": mode, "tokens": case["tokens"], "bytes": case["bytes"],
            "attempted_windows": windows, "mismatches": sum(b["mismatches"] for b in batches),
            "warmup_mismatches": sum(b["mismatches"] for b in warmup), "warmup_windows": 2 * size,
            "burst_makespan_ms": makespan, "windows_per_second": windows * 1000 / makespan,
            "batch_service": _stats([b["service_ms"] for b in batches]), "window_burst_response": _stats(responses),
            "live_process": live_state, "raw_batches": batches})
    result["final_process"] = _process_state()
    result["torch_imported"] = "torch" in sys.modules
    result["valid"] = not result["torch_imported"] and all(not case["mismatches"] and not case["warmup_mismatches"] for case in result["cases"])
    return result


def summarize(results):
    groups = {}
    for result in results:
        if "cases" not in result:
            continue
        for case in result["cases"]:
            key = (result["configuration"]["name"], case["name"], case["mode"])
            groups.setdefault(key, []).append(case)
    summaries = []
    for (name, workload, mode), cases in groups.items():
        attempts = [result for result in results if result["configuration"]["name"] == name]
        batches = [batch for case in cases for batch in case["raw_batches"]]
        responses = [batch["response_ms"] for batch in batches for _ in range(batch["attempted_windows"])]
        total = sum(case["attempted_windows"] for case in cases)
        summaries.append({"configuration": name, "workload": workload, "mode": mode,
            "attempted_rounds": len(attempts), "successful_rounds": sum(result["valid"] for result in attempts),
            "failed_rounds": sum(not result["valid"] for result in attempts),
            "attempted_windows": total, "mismatches": sum(case["mismatches"] + case["warmup_mismatches"] for case in cases),
            "batch_service": _stats([batch["service_ms"] for batch in batches]),
            "window_burst_response": _stats(responses),
            "burst_makespan": _stats([case["burst_makespan_ms"] for case in cases]),
            "windows_per_second": total * 1000 / sum(case["burst_makespan_ms"] for case in cases),
            "median_stages_ms": {stage: statistics.median([batch["stages_ms"][stage] for batch in batches]) for stage in batches[0]["stages_ms"]},
            "max_score_drift": max(batch["max_score_drift"] for batch in batches),
            "max_live_threads": max(case["live_process"]["Threads"] for case in cases),
            "max_rss_bytes": max(case["live_process"]["VmRSS_bytes"] for case in cases)})
    return summaries


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--development", type=Path)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--rounds", type=int, default=3)
    parser.add_argument("--windows", type=int, default=16)
    parser.add_argument("--worker-config")
    parser.add_argument("--round-index", type=int, default=0)
    parser.add_argument("--workload", type=Path)
    parser.add_argument("--prepare-only", action="store_true")
    args = parser.parse_args()
    if args.windows < 8 or args.windows % 8 or args.rounds < 1:
        parser.error("windows must be a positive multiple of 8 and rounds positive")
    if args.worker_config:
        _write(args.output, worker(args.directory, args.workload, json.loads(args.worker_config), args.windows, args.round_index))
        return
    if args.development is None:
        parser.error("--development is required for the coordinator")
    args.output.mkdir(parents=True, exist_ok=True)
    workload_path = args.output / "workloads.json"
    os.environ["POSTE_OTP_DECODER"] = "python"
    prepare_workloads(args.directory, args.development, workload_path)
    if args.prepare_only:
        return
    environment = dict(os.environ)
    environment.update({"OMP_NUM_THREADS": "1", "MKL_NUM_THREADS": "1", "OPENBLAS_NUM_THREADS": "1", "TOKENIZERS_PARALLELISM": "false", "POSTE_OTP_DECODER": "python"})
    source_files = ("parallel_probe.py", "onnx_inference.py", "tokenization.py", "decoding.py", "tags.py", "windowing.py")
    report = {"scope": "Trained INT8 controlled equal-content window scheduling, not held-out accuracy or a production latency distribution",
        "includes": "NumPy/Rust tokenizer in end_to_end mode; validated encoder, Python constrained decoder, cached classification, proposal construction in both modes",
        "excludes": "MIME/HTML normalization, window planning/merge, startup in service timings, Go/IPC, clipboard",
        "parity": "All timed and warmup outputs compared to serial reference: exact source spans, diagnostic labels and threshold-0.5 action set; score tolerance 1e-4",
        "limitations": "Repeated identical content controls lengths and dynamic INT8 batch scale; heterogeneous-batch accuracy is not established. Sample p95 is descriptive, not a tail guarantee. Burst response includes queue time; no artificial batch latency division. Configurations share one pair of session pools across caller threads, not one model per caller. Threads counts are resident process threads, not active cores; affinity bounds scheduling to the recorded logical CPUs.",
        "protocol": {"rounds": args.rounds, "windows_per_burst": args.windows, "warmup_batches_per_case": 2, "seed": 932, "decoder": "python",
                     "separate_fresh_process_per_config_round": True, "request_submission": "All windows arrive as one burst", "spinning": False},
        "affinity": sorted(os.sched_getaffinity(0)), "versions": {name: importlib.metadata.version(name) for name in ("onnxruntime", "numpy", "tokenizers")},
        "source_sha256": {name: _sha(Path(__file__).parent / name) for name in source_files},
        "manifest_sha256": _sha(args.directory / "manifest.json"), "workloads_sha256": _sha(workload_path),
        "results": [], "summary": []}
    rng = random.Random(932)
    for round_index in range(args.rounds):
        configs = _configs()
        rng.shuffle(configs)
        for config in configs:
            destination = args.output / f"round{round_index}-{config['name']}.json"
            command = [sys.executable, "-m", "otp_specialist.parallel_probe", "--directory", str(args.directory),
                       "--output", str(destination), "--workload", str(workload_path), "--worker-config", json.dumps(config),
                       "--windows", str(args.windows), "--round-index", str(round_index)]
            try:
                process = subprocess.run(command, env=environment, text=True, capture_output=True, timeout=120)
            except subprocess.TimeoutExpired:
                value = {"configuration": config, "round": round_index, "valid": False,
                         "error": "worker_timeout_120s", "attempted_windows_requested": args.windows * 4}
            else:
                if process.returncode:
                    value = {"configuration": config, "round": round_index, "valid": False,
                             "error": process.stderr[-2000:], "attempted_windows_requested": args.windows * 4}
                else:
                    value = json.loads(destination.read_text())
            report["results"].append(value)
            report["configuration_status"] = [{"configuration": name,
                "attempted_rounds": sum(item["configuration"]["name"] == name for item in report["results"]),
                "successful_rounds": sum(item["configuration"]["name"] == name and item["valid"] for item in report["results"]),
                "failed_rounds": sum(item["configuration"]["name"] == name and not item["valid"] for item in report["results"])}
                for name in sorted({item["configuration"]["name"] for item in report["results"]})]
            report["summary"] = summarize(report["results"])
            report["valid"] = all(item["valid"] for item in report["results"])
            _write(args.output / "results.json", report)
            print(json.dumps({"round": round_index, "configuration": config["name"], "valid": value["valid"]}), flush=True)
    if not report["valid"]:
        raise SystemExit("At least one attempted configuration failed; inspect preserved results")


if __name__ == "__main__":
    main()
