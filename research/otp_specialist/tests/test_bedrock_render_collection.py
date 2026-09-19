"""Offline collector accounting tests; no Bedrock credentials or model calls."""
from concurrent.futures import Future, ThreadPoolExecutor
import hashlib
import json
from pathlib import Path
import threading
from types import SimpleNamespace

import pytest

from otp_specialist import bedrock_render as render


def rows(path):
    return [json.loads(line) for line in path.read_text().splitlines()]


def plans(count=3):
    return [{"id": f"offline-{i}", "candidates": [] if i == 2 else [
        {"value": f"雨-e\u0301-{i}42", "purpose": "auth", "status": "current"}]} for i in range(count)]


def arguments(output, **overrides):
    result = SimpleNamespace(output=output, writer="writer", judge="judge", concurrency=1, wall_seconds=None)
    for key, value in overrides.items():
        setattr(result, key, value)
    return result


def successful_calls(output, calls):
    by_text = {}

    def call(_client, model, system, payload):
        stage = "writer" if model == "writer" else "judge"
        if stage == "writer":
            assert system == render.WRITER
            identifier = payload["id"]
            body = "Your display preferences were saved."
            if payload["candidates"]:
                body = f"Enter {payload['candidates'][0]['value']} to finish signing in."
            written = {"subject": "", "body": body}
            by_text[body] = payload
            result = written
        else:
            assert system == render.JUDGE and set(payload) == {"message_text"}
            body = payload["message_text"]
            plan = by_text[body]
            identifier = plan["id"]
            result = {"candidates": [{**item, "evidence": [body]} for item in plan["candidates"]]}
        persisted = json.loads((output / "attempts" / f"{identifier}.json").read_text())
        assert persisted["stage_status"][stage] == "started"
        assert json.loads((output / "completion.json").read_text())["complete"] is False
        calls.append((identifier, stage))
        trace = {"response": {"stopReason": "end_turn", "usage": {
            "inputTokens": 3, "outputTokens": 2, "totalTokens": 5}}, "elapsed_ms": 1}
        return result, trace

    return call


def test_every_call_is_journalled_before_execution_and_final_counts_include_empty_rows(tmp_path):
    output = tmp_path / "run"
    calls = []
    selected = plans()
    result = render.collect(None, arguments(output), selected, lambda subject, body, html: body,
                            call=successful_calls(output, calls))
    assert result["complete"] and result["late_results_reconciled"]
    assert result["writer_calls"] == result["judge_calls"] == 3
    assert result["accepted_scenes"] == 3 and result["rejected_scenes"] == 0
    assert result["usage"] == {"inputTokens": 18, "outputTokens": 12, "totalTokens": 30}
    assert len(calls) == len(set(calls)) == 6
    assert [row["id"] for row in rows(output / "train.jsonl")] == [plan["id"] for plan in selected]
    assert rows(output / "train.jsonl")[-1]["spans"] == []
    assert all(not row["candidate_annotations_complete"] for row in rows(output / "train.evidence.jsonl"))
    for row in rows(output / "train.jsonl"):
        assert all(row["text"][span["start"]:span["end"]] == span["text"] for span in row["spans"])
    assert result["independent_training_admission"] is False
    for name, digest in result["artifacts_sha256"].items():
        assert render.sha256(output / name) == digest


def test_transport_failure_and_semantic_rejection_remain_distinct_from_unattempted(tmp_path):
    output = tmp_path / "run"
    calls = []
    success = successful_calls(output, calls)

    def call(client, model, system, payload):
        if model == "writer" and payload["id"] == "offline-0":
            return None, {"error": "ReadTimeoutError", "response": None, "elapsed_ms": 120000}
        if model == "writer" and payload["id"] == "offline-1":
            return {"subject": "", "body": "Missing the required opaque value."}, {
                "response": {"stopReason": "end_turn"}, "elapsed_ms": 1}
        return success(client, model, system, payload)

    result = render.collect(None, arguments(output), plans(), lambda subject, body, html: body, call=call)
    assert result["complete"] and result["rejected_scenes"] == 2 and result["accepted_scenes"] == 1
    assert result["request_accounting"]["writer"] == {
        "eligible": 3, "attempted": 3, "complete": 2, "failed": 1,
        "unresolved": 0, "unattempted": 0, "cancelled_before_start": 0}
    assert result["judge_calls"] == 1 and calls == [("offline-2", "writer"), ("offline-2", "judge")]
    assert rows(output / "attempts.jsonl")[0]["writer"]["error"] == "ReadTimeoutError"


def test_deadline_stops_new_calls_without_replenishment_or_false_rejections(tmp_path):
    output = tmp_path / "run"
    now = [0.0]
    calls = []
    success = successful_calls(output, calls)

    def call(*args):
        result = success(*args)
        now[0] = 2.0
        return result

    result = render.collect(None, arguments(output, wall_seconds=1), plans(),
                            lambda subject, body, html: body, call=call, clock=lambda: now[0])
    assert not result["complete"] and result["writer_calls"] == 1 and result["judge_calls"] == 0
    assert result["request_accounting"]["writer"]["unattempted"] == 2
    assert result["request_accounting"]["judge"]["eligible"] == 1
    assert result["request_accounting"]["judge"]["unattempted"] == 1
    assert result["rejected_scenes"] == 0 and result["unresolved_scenes"] == 3
    assert calls == [("offline-0", "writer")]
    assert not (output / "train.jsonl").exists()
    assert (output / "train.partial.jsonl").exists()


def test_worker_rechecks_cutoff_before_invoking_request(tmp_path):
    journal = render.AttemptJournal(tmp_path / "run", plans(1), deadline=1, clock=lambda: 2)
    result = journal.invoke("offline-0", "writer", lambda: pytest.fail("No call after cutoff"))
    assert result is None
    summary = render.persist_collection(tmp_path / "run", plans(1), journal, False)
    assert summary["writer_calls"] == 0
    assert summary["request_accounting"]["writer"]["cancelled_before_start"] == 1


def test_late_trace_survives_but_cannot_upgrade_frozen_incomplete_summary(tmp_path):
    output = tmp_path / "run"
    # The clock advances only after the worker has begun. No sleeping or API calls.
    now = [0.0]
    journal = render.AttemptJournal(output, plans(1), deadline=1, clock=lambda: now[0])
    started, release = threading.Event(), threading.Event()
    pool = ThreadPoolExecutor(max_workers=1)

    def blocked(_plan):
        started.set()
        release.wait(timeout=5)
        return None, {"response": {"stopReason": "end_turn"}, "elapsed_ms": 1}

    real_wait = render.wait

    def wait_for_started(futures, **kwargs):
        assert started.wait(timeout=2)
        now[0] = 2
        return set(), set(futures)

    try:
        # Force both scheduling and result-wait deadlines without timing-sensitive sleeps.
        render.wait = wait_for_started
        with pytest.raises(TimeoutError, match="result wait"):
            render.run_stage(pool, journal, plans(1), "writer", blocked, lambda *args: None,
                             1, deadline=1, drain_seconds=0.01, clock=lambda: now[0])
        summary = render.persist_collection(output, plans(1), journal, False, "inflight unresolved")
        assert summary["request_accounting"]["writer"]["unresolved"] == 1
        before = render.sha256(output / "completion.json")
        release.set()
        pool.shutdown(wait=True)
        assert json.loads((output / "attempts/offline-0.json").read_text())["stage_status"]["writer"] == "complete"
        assert render.sha256(output / "completion.json") == before
        assert not json.loads((output / "completion.json").read_text())["complete"]
        assert rows(output / "attempts.jsonl")[0]["stage_status"]["writer"] == "started"
        assert "events.jsonl" not in summary["artifacts_sha256"]
    finally:
        render.wait = real_wait
        release.set()
        pool.shutdown(wait=True)


def test_source_verification_failure_never_writes_complete_or_training_admission(tmp_path):
    output = tmp_path / "run"

    def fail_integrity():
        raise RuntimeError("Dependency changed")

    with pytest.raises(RuntimeError, match="Dependency changed"):
        render.collect(None, arguments(output), plans(1), lambda subject, body, html: body,
                       call=successful_calls(output, []), verify=fail_integrity)
    assert not json.loads((output / "completion.json").read_text())["complete"]
    assert not (output / "train.jsonl").exists()
    assert len(rows(output / "train.partial.jsonl")) == 1


def test_runtime_exception_preserves_unresolved_attempt_and_all_planned_denominators(tmp_path):
    output = tmp_path / "run"

    def crash(*args):
        raise RuntimeError("Local worker failed")

    with pytest.raises(RuntimeError, match="Local worker failed"):
        render.collect(None, arguments(output), plans(), lambda subject, body, html: body, call=crash)
    summary = json.loads((output / "completion.json").read_text())
    assert not summary["complete"] and summary["planned_scenes"] == 3
    assert summary["writer_calls"] == 1 and summary["request_accounting"]["writer"]["unresolved"] == 1
    assert summary["request_accounting"]["writer"]["unattempted"] == 2
    assert summary["rejected_scenes"] == 0


def test_interruption_marks_queued_jobs_cancelled_before_start(tmp_path, monkeypatch):
    journal = render.AttemptJournal(tmp_path / "run", plans(1))

    class QueuedPool:
        def submit(self, *args):
            return Future()

    def interrupt(*args, **kwargs):
        raise KeyboardInterrupt()

    monkeypatch.setattr(render, "wait", interrupt)
    with pytest.raises(KeyboardInterrupt):
        render.run_stage(QueuedPool(), journal, plans(1), "writer", lambda *args: None,
                         lambda *args: None, 1)
    assert journal.snapshot()[0]["stage_status"]["writer"] == "cancelled_before_start"


@pytest.mark.parametrize("filename", ["plans.jsonl", "config.json"])
def test_persisted_plan_and_config_mutations_fail_integrity(tmp_path, filename):
    output = tmp_path / "run"
    normalizer = tmp_path / "normalizer"
    normalizer.write_text("offline normalizer stand-in")
    selected = plans(1)
    config = {"protocol": None, "dependency_sha256": render.dependency_hashes(),
              "normalizer_sha256": render.sha256(normalizer),
              "plan_content_sha256": render.plans_digest(selected)}
    render.write_json(output / "config.json", config)
    render.write_rows(output / "plans.jsonl", selected)
    config_digest = render.sha256(output / "config.json")
    args = arguments(output, normalizer=normalizer)
    render.verify_collection_artifacts(args, config, config_digest)
    with (output / filename).open("a") as stream:
        stream.write(" ")
    with pytest.raises(RuntimeError, match="changed during collection"):
        render.verify_collection_artifacts(args, config, config_digest)


def test_prospective_prompt_and_plan_bindings_preserve_seed73_content():
    protocol = json.loads((Path(__file__).parents[1] / "experiments/bedrock_render_expansion_v6.json").read_text())
    assert hashlib.sha256(render.WRITER.encode()).hexdigest() == protocol["generator"]["writer_prompt_sha256"]
    assert hashlib.sha256(render.JUDGE.encode()).hexdigest() == protocol["generator"]["judge_prompt_sha256"]
    assert render.plans_digest([render.make_curriculum_plan(i, 73) for i in range(128)]) == protocol["generator"]["plan_content_sha256"]
    assert set(render.dependency_hashes()) == {
        "__init__.py", "bedrock_render.py", "data.py", "scenes.py", "schema.py", "evidence_scenes.py",
        "tokenization.py", "experiment.py"}


@pytest.mark.parametrize("changed", ["seed", "writer", "normalizer", "wall_seconds", "completeness"])
def test_protocol_mismatch_rejected_before_collection(tmp_path, changed):
    protocol_path = Path(__file__).parents[1] / "experiments/bedrock_render_expansion_v6.json"
    protocol = json.loads(protocol_path.read_text())
    normalizer = tmp_path / "normalizer"
    normalizer.write_text("offline normalizer stand-in")
    protocol["normalizer"]["sha256"] = render.sha256(normalizer)
    local_protocol = tmp_path / "protocol.json"
    render.write_json(local_protocol, protocol)
    args = arguments(tmp_path / "run", protocol=local_protocol, normalizer=normalizer, seed=73,
                     curriculum="compositional-v3", scenes=128, concurrency=4,
                     writer="openai.gpt-oss-120b-1:0", judge="qwen.qwen3-next-80b-a3b",
                     region="us-east-1", wall_seconds=1800)
    selected = [render.make_curriculum_plan(i, 73) for i in range(128)]
    assert render.validate_collection_protocol(args, selected)["sha256"] == render.sha256(local_protocol)
    if changed == "normalizer":
        normalizer.write_text("mutated")
    elif changed == "completeness":
        protocol["admission"]["annotation_completeness"] = True
        render.write_json(local_protocol, protocol)
    else:
        setattr(args, changed, "different" if changed == "writer" else -1)
    with pytest.raises(ValueError):
        render.validate_collection_protocol(args, selected)
