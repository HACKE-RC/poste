"""One bounded, blind Bedrock annotation call for each frozen V8 source.

Collection creates unreviewed wrappers, never admitted training rows. Run the
registered external timeout for the local process cap; no remote cancellation
or automatic resume is promised. Preflight constructs no AWS client.
"""
from __future__ import annotations

import argparse
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from importlib.metadata import version
import json
import os
from pathlib import Path
import signal
import sys
import threading
import time

from .bedrock_render import dependency_hashes, run_stage
from .experiment import code_state, sha256, write_json, write_rows
from .occurrence_reannotation import digest_text, load_inputs, materialize, serialize_payload, verify_files

ROOT = Path(__file__).resolve().parents[1]


def sources():
    return {**dependency_hashes(), **{name: sha256(Path(__file__).with_name(name)) for name in
            ("occurrence_reannotation.py", "occurrence_reannotation_collect.py")}}


LOADED_SOURCES = sources()


def utc_now():
    return datetime.now(timezone.utc).isoformat()


def append_durable(path, value):
    with path.open("a", encoding="utf-8") as stream:
        stream.write(serialize_payload(value) + "\n")
        stream.flush()
        os.fsync(stream.fileno())


def strict_json(text):
    def object_pairs(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError("Duplicate JSON object key")
            result[key] = value
        return result
    def nonfinite(_):
        raise ValueError("Nonfinite JSON constant")
    return json.loads(text, object_pairs_hook=object_pairs, parse_constant=nonfinite)


def call_judge(client, judge, payload_text):
    """Preserve the full response even when its JSON/schema cannot be used."""
    started, raw = time.monotonic(), None
    try:
        raw = client.converse(modelId=judge["model_id"], system=[{"text": judge["system_prompt"]}],
                              messages=[{"role": "user", "content": [{"text": payload_text}]}],
                              inferenceConfig={"maxTokens": 2048})
    except Exception as error:
        name = type(error).__name__
        return None, {"response": None, "error_type": name, "detail": str(error)[:1000],
                      "category": "timeout" if "Timeout" in name else "transport_failed",
                      "elapsed_ms": (time.monotonic() - started) * 1000}
    trace = {"response": raw, "elapsed_ms": (time.monotonic() - started) * 1000}
    stop = raw.get("stopReason")
    if stop != "end_turn":
        return None, {**trace, "category": "content_filtered" if stop in
                      {"content_filtered", "guardrail_intervened"} else "truncated", "stop_reason": stop}
    try:
        text = "".join(c["text"] for c in raw["output"]["message"]["content"] if "text" in c)
        return strict_json(text), {**trace, "category": "response_complete", "parsed_json": True}
    except (ValueError, TypeError, KeyError) as error:
        return None, {**trace, "category": "malformed_json", "error_type": type(error).__name__, "detail": str(error)[:1000]}


class Journal:
    """At-most-once dispatch journal, with immutable final snapshots and late log."""

    def __init__(self, output, records, deadline, verify, clock=time.monotonic):
        self.output, self.deadline, self.verify, self.clock = output, deadline, verify, clock
        self.lock, self.finalized = threading.Lock(), False
        self.records = {}
        (output / "attempts").mkdir()
        for source in records:
            identifier = source["request_id"]
            if identifier in self.records or not identifier or any(c not in "abcdefghijklmnopqrstuvwxyz0123456789_" for c in identifier):
                raise ValueError("Invalid or duplicate request ID")
            self.records[identifier] = {"id": identifier, "source_id": source["source_id"],
                "reporting_only_mode": source["reporting_only_mode"], "stage_status": {"judge": "not_started"},
                "config_sha256": sha256(output / "config.json"),
                "payload_sha256": digest_text(serialize_payload(source["judge_payload"])), "category": "not_dispatched"}
            self.persist(identifier, "planned")

    def persist(self, identifier, event):
        record = self.records[identifier]
        # Append and fsync the full state before dispatch. Atomic snapshots aid
        # recovery, while events retain the state even if a snapshot is cut off.
        append_durable(self.output / "events.jsonl", {"event": event, "utc": utc_now(), "record": record})
        write_json(self.output / "attempts" / f"{identifier}.json", record)

    def cancelled(self, identifier, stage):
        with self.lock:
            record = self.records[identifier]
            if record["stage_status"][stage] == "not_started":
                record["stage_status"][stage] = "cancelled_before_start"
                self.persist(identifier, "cancelled_before_start")

    def invoke(self, identifier, stage, operation):
        self.verify()
        with self.lock:
            record = self.records[identifier]
            if self.finalized or stage != "judge" or record["stage_status"][stage] != "not_started":
                raise ValueError("A dispatched request cannot be repeated")
            if self.clock() >= self.deadline:
                record["stage_status"][stage] = "cancelled_before_start"
                self.persist(identifier, "deadline_before_start")
                return None
            record.update(category="dispatched", dispatched_utc=utc_now())
            record["stage_status"][stage] = "started"
            self.persist(identifier, "dispatched")
        result, trace = operation()
        with self.lock:
            outcome = {"trace": trace, "result": result, "category": trace["category"], "finished_utc": utc_now()}
            if self.finalized:
                append_durable(self.output / "late-results.jsonl", {"id": identifier, **outcome})
            else:
                record.update(outcome)
                record["stage_status"][stage] = "complete" if trace.get("response") is not None else "failed"
                self.persist(identifier, "request_finished")
        return result, trace

    def finalize(self, protocol, integrity, reason):
        with self.lock:
            if self.finalized:
                raise ValueError("Completion is immutable")
            self.finalized = True
            records = list(self.records.values())
            for record in records:
                if record["stage_status"]["judge"] == "started":
                    record["category"] = "unresolved_inflight"
                    self.persist(record["id"], "unresolved_at_close")
            return persist_result(self.output, records, protocol, integrity, reason)


def persist_result(output, records, protocol, integrity, reason):
    results = [r["result"] for r in records if r.get("result") is not None]
    wrappers = [r["candidate"] for r in results]
    write_rows(output / "candidate-label-rows.jsonl", wrappers)
    write_rows(output / "candidate-evidence.jsonl", [r["evidence"] for r in results])
    write_rows(output / "blind-review.jsonl", [r["blind_review"] for r in results])
    decisions = [{"id": r["id"], "source_id": r["source_id"], "payload_sha256": r["payload_sha256"],
                  "attempt_sha256": sha256(output / "attempts" / f"{r['id']}.json"),
                  "review_status": r["result"]["candidate"]["review_status"] if r.get("result") else r["category"],
                  "label_admitted": False, "rationale_admitted": False, "training_admitted": False,
                  "candidate_annotations_complete": False} for r in records]
    write_rows(output / "decisions.jsonl", decisions)
    write_rows(output / "attempts.jsonl", records)

    def counts(subset):
        stages = Counter(r["stage_status"]["judge"] for r in subset)
        schema_valid = sum(r.get("result") is not None for r in subset)
        return {"planned": len(subset), "dispatched": sum(stages[k] for k in ("started", "complete", "failed")),
                "returned": stages["complete"], "transport_failed": stages["failed"], "unresolved": stages["started"],
                "normal_end_turn": sum((r.get("trace", {}).get("response") or {}).get("stopReason") == "end_turn" for r in subset),
                "parsed_json": sum(r.get("trace", {}).get("parsed_json") is True for r in subset),
                "unattempted": stages["not_started"] + stages["cancelled_before_start"],
                "categories": dict(Counter(r["category"] for r in subset)), "schema_valid": schema_valid,
                "source_identity_valid": schema_valid, "independently_reviewed": 0, "label_admitted": 0,
                "rationale_admitted": 0, "pending_source_reviews": schema_valid}
    overall = counts(records)
    returned_usage = [(r.get("trace", {}).get("response") or {}).get("usage") for r in records if "dispatched_utc" in r]
    usage_keys = ("inputTokens", "outputTokens", "totalTokens")
    def valid_usage_keys(value):
        return {k for k in usage_keys if isinstance(value, dict) and type(value.get(k)) is int and value[k] >= 0}
    known = [valid_usage_keys(value) for value in returned_usage]
    usage = {key: sum(u[key] for u, keys in zip(returned_usage, known) if key in keys) for key in usage_keys}
    fully_known = sum(len(keys) == len(usage_keys) for keys in known)
    names = ("candidate-label-rows.jsonl", "candidate-evidence.jsonl", "blind-review.jsonl", "decisions.jsonl",
             "attempts.jsonl", "events.jsonl", "config.json", "inventory-copy.jsonl")
    complete = bool(integrity and reason is None and overall["unresolved"] == overall["unattempted"] == 0)
    summary = {"complete": complete, "integrity_valid": integrity, "reason": reason, "snapshot_utc": utc_now(),
               "counts": overall, "strata": {mode: counts([r for r in records if r["reporting_only_mode"] == mode])
                                              for mode in protocol["source_scope"]["reporting_strata"]},
               "usage": usage, "dispatched_calls_missing_usage": len(known) - fully_known,
               "usage_completeness": {"fully_known_calls": fully_known,
                                      "partial_calls": sum(0 < len(keys) < len(usage_keys) for keys in known),
                                      "absent_or_invalid_calls": sum(not keys for keys in known)},
               "usage_calls_missing_by_key": {key: sum(key not in keys for keys in known) for key in usage_keys},
               "writer_calls": 0, "judge_calls": overall["dispatched"], "admission_complete": False,
               "candidate_annotations_complete": False, "training_admitted": False,
               "viability": {"evaluated": False, "passed": None, "label_rows_minimum": 21, "label_rows_denominator": 28,
                             "reference_rows_minimum": 7, "reference_rows_denominator": 9},
               "artifact_sha256": {name: sha256(output / name) for name in names},
               "trace_scope": "Final snapshot is immutable. Atomic attempts/events may preserve an interrupted stage; later responses only append late-results.jsonl and never admit rows.",
               "remote_cancellation_claim": False}
    write_json(output / "completion.json", summary)
    return summary


def collect(client, output, protocol, records, verify, *, call=call_judge, clock=time.monotonic):
    if not 1 <= len(records) <= 28:
        raise ValueError("Source count exceeds the fixed call cap")
    deadline = clock() + protocol["budget"]["scheduling_deadline_seconds"]
    journal = Journal(output, records, deadline, verify, clock)
    # Persist every planned denominator before a first dispatch or interruption.
    persist_result(output, list(journal.records.values()), protocol, False, "Collection in progress")
    pool = ThreadPoolExecutor(max_workers=protocol["budget"]["concurrency"])
    drained = False

    def operation(item):
        source = item["source"]
        judgment, trace = call(client, protocol["judge"], serialize_payload(source["judge_payload"]))
        if trace["category"] != "response_complete":
            return None, trace
        try:
            candidate, evidence = materialize(source, judgment)
            category = candidate["review_status"]
            review = {"review_id": source["request_id"], "source": source["judge_payload"], "proposed_annotation": judgment}
            return {"candidate": candidate, "evidence": evidence, "judgment": judgment,
                    "blind_review": review}, {**trace, "category": category}
        except (ValueError, TypeError, KeyError) as error:
            return None, {**trace, "category": "schema_failed", "parsed_judgment": judgment,
                          "error_type": type(error).__name__, "detail": str(error)[:1000]}

    try:
        items = [{"id": r["request_id"], "source": r} for r in records]
        run_stage(pool, journal, items, "judge", operation, lambda *_: None,
                  protocol["budget"]["concurrency"], deadline,
                  drain_seconds=protocol["budget"]["inflight_result_wait_seconds"], clock=clock)
        verify()
        drained = True
        return journal.finalize(protocol, True, None)
    except BaseException as error:
        journal.finalize(protocol, False, f"{type(error).__name__}: {error}")
        raise
    finally:
        pool.shutdown(wait=drained, cancel_futures=True)


def runtime_versions():
    packages = ("boto3", "botocore", "s3transfer", "jmespath", "urllib3", "python-dateutil", "awscrt", "numpy", "tokenizers")
    observed = {name: version(name) for name in packages}
    if observed["boto3"] != "1.43.98" or observed["botocore"] != "1.43.98":
        raise ValueError("Install the project's frozen teacher SDK versions")
    return {"python": sys.version, "packages": observed}


def prepare(root, protocol_path):
    protocol, records, files = load_inputs(root, protocol_path)
    if sources() != LOADED_SOURCES:
        raise ValueError("Imported source changed during preflight")
    for name, digest in LOADED_SOURCES.items():
        files[str(Path(__file__).with_name(name))] = digest
    for name in ("pyproject.toml", "uv.lock"):
        files[str(root / name)] = sha256(root / name)
    environment = runtime_versions()
    verify_files(files)
    return protocol, records, files, environment


def make_client(judge):
    import boto3
    from botocore.config import Config
    client = boto3.client("bedrock-runtime", region_name=judge["region"], config=Config(
        connect_timeout=10, read_timeout=120, max_pool_connections=4, retries={"total_max_attempts": 1}))
    config = client.meta.config
    if (client.meta.region_name != judge["region"] or config.connect_timeout != 10 or config.read_timeout != 120
            or config.max_pool_connections != 4 or config.retries.get("total_max_attempts") != 1):
        raise ValueError("Actual SDK call limits differ")
    return client


def run(root, output, protocol_path, *, preflight_only=False):
    root, output = Path(root).resolve(), Path(output).resolve()
    if output.exists():
        raise ValueError("Preserve existing pilot attempts; automatic resume is unsupported")
    try:
        protocol, records, files, environment = prepare(root, protocol_path)
    except Exception as error:
        if not preflight_only:
            write_json(output / "preflight-failure.json", {"complete": False, "planned": 28, "unattempted": 28,
                       "model_calls": 0, "error_type": type(error).__name__, "detail": str(error)})
        raise
    if preflight_only:
        return {"preflight_passed": True, "planned": len(records), "model_calls": 0,
                "protocol_sha256": sha256(protocol_path), "bound_artifacts": len(files), "environment": environment}
    output.mkdir(parents=True)
    write_rows(output / "inventory-copy.jsonl", records)
    for name in LOADED_SOURCES:
        (output / "sources").mkdir(exist_ok=True)
        (output / "sources" / name).write_bytes(Path(__file__).with_name(name).read_bytes())
        files[str(output / "sources" / name)] = LOADED_SOURCES[name]
    config = {"recipe": protocol["recipe"], "started_utc": utc_now(), "code_state": code_state(),
              "protocol_sha256": sha256(protocol_path), "judge": protocol["judge"], "budget": protocol["budget"],
              "source_sha256": LOADED_SOURCES, "input_sha256": files.copy(), "environment": environment,
              "payload_sha256": {r["request_id"]: digest_text(serialize_payload(r["judge_payload"])) for r in records},
              "candidate_annotations_complete": False, "training_admitted": False,
              "api_documentation": ["https://docs.aws.amazon.com/boto3/latest/reference/services/bedrock-runtime/client/converse.html",
                                    "https://github.com/boto/botocore/blob/develop/botocore/args.py"]}
    write_json(output / "config.json", config)
    for path in (output / "config.json", output / "inventory-copy.jsonl"):
        files[str(path)] = sha256(path)
    def verify():
        verify_files(files)
        if runtime_versions() != environment:
            raise ValueError("SDK/runtime environment changed during collection")
    verify()
    # Client creation itself makes no inference, but can fail on credentials.
    try:
        client = make_client(protocol["judge"])
    except Exception as error:
        journal = Journal(output, records, 0., verify)
        journal.finalize(protocol, True, f"Client setup failed: {type(error).__name__}: {error}")
        raise
    return collect(client, output, protocol, records, verify)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT)
    parser.add_argument("--protocol", type=Path)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--preflight-only", action="store_true")
    args = parser.parse_args()
    def terminate(_signal, _frame):
        raise InterruptedError("Local supervisor sent SIGTERM")
    signal.signal(signal.SIGTERM, terminate)
    summary = run(args.root, args.output, args.protocol or args.root / "experiments/occurrence_reannotation_v8.json",
                  preflight_only=args.preflight_only)
    print(json.dumps(summary), flush=True)
    if not args.preflight_only and not summary["complete"]:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
