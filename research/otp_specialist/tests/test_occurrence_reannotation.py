"""V8 collector contracts with synthetic inputs and mocked transport only."""
from copy import deepcopy
from pathlib import Path
import json
import threading

import pytest

from otp_specialist import occurrence_reannotation as data
from otp_specialist import occurrence_reannotation_collect as collector
from otp_specialist.experiment import read_rows, sha256, write_json, write_rows


def example(index=0):
    value = "雨-e\u0301-0042"
    raw = {"subject": "Notice", "body": f"Example: {value}.\nFor this sign-in enter {value}.", "html": ""}
    payload = data.occurrence_payload(raw["subject"] + "\n" + raw["body"], [value])
    record = {"source_id": f"private_parent_{index}", "request_id": f"v8_test{index}",
              "reporting_only_mode": "reference_only", "raw_writer_input": raw,
              "judge_payload": payload, "candidate_annotations_complete": False}
    judgment = {"candidates": [{"occurrence_id": s["occurrence_id"], "purpose": "auth",
        "status": "example" if i == 0 else "current", "purpose_evidence_ids": [f"c{i+1:03}"],
        "status_evidence_ids": [f"c{i+1:03}"], "binding_evidence_ids": [], "binding_ambiguous": False}
        for i, s in enumerate(payload["occurrences"])]}
    return record, judgment


def protocol():
    return json.loads((Path(__file__).parents[1] / "experiments/occurrence_reannotation_v8.json").read_text())


def output_files(path, records):
    path.mkdir()
    write_json(path / "config.json", {"offline_test": True})
    write_rows(path / "inventory-copy.jsonl", records)
    return path


def trace(judgment=None, **overrides):
    raw = {"stopReason": "end_turn", "output": {"message": {"content": [{"text": json.dumps(judgment)}]}},
           "usage": {"inputTokens": 3, "outputTokens": 2, "totalTokens": 5}}
    raw.update(overrides)
    return {"category": "response_complete", "parsed_json": True, "response": raw, "elapsed_ms": 1.0}


def test_repeated_value_can_have_distinct_source_exact_labels_and_never_admits():
    record, judgment = example()
    judgment["candidates"].reverse()  # Response order must not override source identity.
    wrapper, sidecar = data.materialize(record, judgment)
    spans = wrapper["row"]["spans"]
    assert [s["status"] for s in spans] == ["example", "current"]
    assert spans[0]["text"] == spans[1]["text"] and spans[0]["start"] != spans[1]["start"]
    assert [s["eligible"] for s in spans] == [False, True]
    assert all(wrapper["row"]["text"][s["start"]:s["end"]] == s["text"] for s in spans)
    assert len(spans[0]["text"].encode()) > len(spans[0]["text"])
    assert sidecar["candidate_keys"] == ["o000", "o001"]
    for item in (wrapper, sidecar):
        assert all(item[k] is False for k in ("training_admitted", "candidate_annotations_complete", "label_admitted", "rationale_admitted"))


@pytest.mark.parametrize("failure", ["missing", "duplicate", "unknown", "extra_key", "empty_evidence", "unknown_chunk",
                                     "duplicate_chunk", "wrong_containing_chunk", "purpose", "status", "bool_string", "value_copy"])
def test_response_contract_rejects_without_repair(failure):
    record, judgment = example()
    first = judgment["candidates"][0]
    if failure == "missing": judgment["candidates"].pop()
    elif failure == "duplicate": judgment["candidates"].append(deepcopy(first))
    elif failure == "unknown": first["occurrence_id"] = "o999"
    elif failure == "extra_key": first["confidence"] = 1.0
    elif failure == "empty_evidence": first["status_evidence_ids"] = []
    elif failure == "unknown_chunk": first["purpose_evidence_ids"] = ["c999"]
    elif failure == "duplicate_chunk": first["purpose_evidence_ids"] *= 2
    elif failure == "wrong_containing_chunk":
        first["purpose_evidence_ids"] = first["status_evidence_ids"] = ["c002"]
    elif failure == "purpose": first["purpose"] = "security"
    elif failure == "status": first["status"] = "probably_valid"
    elif failure == "bool_string": first["binding_ambiguous"] = "false"
    elif failure == "value_copy": first["value"] = record["judge_payload"]["occurrences"][0]["text"]
    with pytest.raises(ValueError):
        data.materialize(record, judgment)


def test_ambiguous_binding_stays_visible_but_cannot_auto_admit():
    record, judgment = example()
    judgment["candidates"][0]["binding_ambiguous"] = True
    wrapper, _ = data.materialize(record, judgment)
    assert wrapper["review_status"] == "binding_ambiguous"
    assert not wrapper["label_admitted"]


def test_payload_allowlist_and_coordinate_tampering_fail():
    record, _ = example()
    for change in ("hidden_label", "offset", "chunk", "duplicate"):
        payload = deepcopy(record["judge_payload"])
        if change == "hidden_label": payload["purpose"] = "auth"
        if change == "offset": payload["occurrences"][0]["start"] += 1
        if change == "chunk": payload["source_chunks"][1]["text"] = "rewritten"
        if change == "duplicate": payload["occurrences"].append(payload["occurrences"][0])
        with pytest.raises(ValueError): data.validate_payload(payload)


def test_chunks_preserve_original_offsets_across_blank_lines_and_crlf():
    text = "π\r\n\r\nUse 雨42.\n  \nRepeat 雨42."
    payload = data.occurrence_payload(text, ["雨42"])
    assert [c["text"] for c in payload["source_chunks"]] == ["π", "Use 雨42.", "Repeat 雨42."]
    assert all(text[c["start"]:c["end"]] == c["text"] for c in payload["source_chunks"])


def test_blind_payload_has_no_parent_fields_and_dispatch_precedes_mock_call(tmp_path):
    records = [example(i)[0] for i in range(2)]
    output = output_files(tmp_path / "run", records)
    calls = []
    def call(_client, judge, payload_text):
        payload = json.loads(payload_text)
        assert set(payload) == {"message_text", "occurrences", "source_chunks"}
        assert "private_parent" not in payload_text and "reporting_only_mode" not in payload_text
        assert judge["model_id"] == "qwen.qwen3-next-80b-a3b"
        started = [r for r in read_rows(output / "events.jsonl") if r["event"] == "dispatched"]
        assert started and all(r["record"]["config_sha256"] == sha256(output / "config.json") for r in started)
        assert json.loads((output / "completion.json").read_text())["complete"] is False
        calls.append(payload_text)
        judgment = example()[1]
        return judgment, trace(judgment)
    summary = collector.collect(None, output, protocol(), records, lambda: None, call=call)
    assert summary["complete"] and len(calls) == 2
    assert summary["counts"]["normal_end_turn"] == summary["counts"]["parsed_json"] == 2
    assert summary["counts"]["schema_valid"] == 2 and summary["counts"]["label_admitted"] == 0
    assert summary["strata"]["reference_only"]["normal_end_turn"] == 2
    assert summary["usage"] == {"inputTokens": 6, "outputTokens": 4, "totalTokens": 10}
    assert summary["usage_completeness"]["fully_known_calls"] == 2
    assert summary["viability"]["evaluated"] is False and summary["training_admitted"] is False
    blind = read_rows(output / "blind-review.jsonl")
    assert len(blind) == 2 and set(blind[0]) == {"review_id", "source", "proposed_annotation"}
    assert "private_parent" not in json.dumps(blind)
    assert all(not r["training_admitted"] for r in read_rows(output / "candidate-label-rows.jsonl"))
    assert all(sha256(output / name) == digest for name, digest in summary["artifact_sha256"].items())


def test_transport_truncation_json_schema_and_partial_usage_have_distinct_counts(tmp_path):
    records = [example(i)[0] for i in range(5)]
    output = output_files(tmp_path / "run", records)
    # Serialize calls to assign each fixed failure exactly once.
    spec = protocol(); spec["budget"]["concurrency"] = 1
    responses = iter([
        (None, {"category": "timeout", "response": None, "elapsed_ms": 10}),
        (None, {**trace(), "category": "truncated", "parsed_json": False, "response": {"stopReason": "max_tokens", "usage": {"inputTokens": 9}}}),
        (None, {**trace(), "category": "malformed_json", "parsed_json": False}),
        ({"candidates": []}, trace()),
        (example()[1], trace(usage={"inputTokens": 3, "outputTokens": True})),
    ])
    summary = collector.collect(None, output, spec, records, lambda: None, call=lambda *_: next(responses))
    assert summary["complete"] and summary["judge_calls"] == 5
    assert summary["counts"]["normal_end_turn"] == 3
    assert summary["counts"]["parsed_json"] == 2
    assert summary["counts"]["returned"] == 4 and summary["counts"]["schema_valid"] == 1
    assert summary["counts"]["categories"] == {"timeout": 1, "truncated": 1, "malformed_json": 1, "schema_failed": 1, "source_review_pending": 1}
    assert summary["usage_completeness"] == {"fully_known_calls": 2, "partial_calls": 2, "absent_or_invalid_calls": 1}
    assert summary["dispatched_calls_missing_usage"] == 3
    assert summary["usage_calls_missing_by_key"] == {"inputTokens": 1, "outputTokens": 3, "totalTokens": 3}
    assert len(read_rows(output / "attempts.jsonl")) == 5


@pytest.mark.parametrize("kind", ["truncated", "filtered", "json", "duplicate_json", "nonfinite", "transport", "valid"])
def test_real_call_adapter_preserves_raw_response_and_sends_exact_parameters(kind):
    record, judgment = example()
    response = trace(judgment)["response"]
    if kind == "truncated": response["stopReason"] = "max_tokens"
    if kind == "filtered": response["stopReason"] = "content_filtered"
    if kind == "json": response["output"]["message"]["content"] = [{"text": "not json"}]
    if kind == "duplicate_json": response["output"]["message"]["content"] = [{"text": '{"candidates":[],"candidates":[]}'}]
    if kind == "nonfinite": response["output"]["message"]["content"] = [{"text": '{"candidates":NaN}'}]
    payload_text = data.serialize_payload(record["judge_payload"])
    class Client:
        def converse(self, **kwargs):
            assert kwargs["messages"] == [{"role": "user", "content": [{"text": payload_text}]}]
            assert kwargs["inferenceConfig"] == {"maxTokens": 2048}
            assert kwargs["modelId"] == protocol()["judge"]["model_id"]
            if kind == "transport": raise ConnectionError("offline transport failure")
            return response
    result, observed = collector.call_judge(Client(), protocol()["judge"], payload_text)
    assert observed["response"] == (None if kind == "transport" else response)
    expected = {"truncated": "truncated", "filtered": "content_filtered", "json": "malformed_json",
                "duplicate_json": "malformed_json", "nonfinite": "malformed_json", "transport": "transport_failed", "valid": "response_complete"}
    assert observed["category"] == expected[kind]
    assert (result == judgment) if kind == "valid" else result is None


def test_deadline_keeps_unattempted_in_denominator_without_retry(tmp_path):
    records = [example(i)[0] for i in range(3)]
    output = output_files(tmp_path / "run", records)
    spec = protocol(); spec["budget"].update(concurrency=1, scheduling_deadline_seconds=10)
    now = [0.0]; calls = []
    def call(*_):
        calls.append(1); now[0] = 11
        return example()[1], trace()
    summary = collector.collect(None, output, spec, records, lambda: None, call=call, clock=lambda: now[0])
    assert not summary["complete"] and len(calls) == 1
    assert summary["counts"]["planned"] == 3 and summary["counts"]["unattempted"] == 2


def test_late_result_does_not_rewrite_final_snapshot_and_duplicate_dispatch_fails(tmp_path):
    record, _ = example()
    output = output_files(tmp_path / "run", [record])
    journal = collector.Journal(output, [record], float("inf"), lambda: None)
    started, release = threading.Event(), threading.Event()
    def operation():
        started.set(); assert release.wait(2)
        return None, trace()
    thread = threading.Thread(target=lambda: journal.invoke(record["request_id"], "judge", operation))
    thread.start()
    try:
        assert started.wait(2)
        summary = journal.finalize(protocol(), False, "offline interrupted drain")
        before = {name: sha256(output / name) for name in (*summary["artifact_sha256"], "completion.json")}
        assert summary["counts"]["unresolved"] == 1
        with pytest.raises(ValueError, match="cannot be repeated"):
            journal.invoke(record["request_id"], "judge", operation)
    finally:
        release.set(); thread.join(2)
    assert not thread.is_alive() and len(read_rows(output / "late-results.jsonl")) == 1
    assert all(sha256(output / name) == digest for name, digest in before.items())


def test_source_change_aborts_before_a_new_dispatch(tmp_path):
    record, _ = example(); output = output_files(tmp_path / "run", [record])
    def verify(): raise ValueError("source changed")
    with pytest.raises(ValueError, match="source changed"):
        collector.collect(None, output, protocol(), [record], verify, call=lambda *_: pytest.fail("must not call"))
    summary = json.loads((output / "completion.json").read_text())
    assert not summary["integrity_valid"] and summary["judge_calls"] == 0 and summary["counts"]["unattempted"] == 1


def test_preflight_never_constructs_client_or_output_and_refuses_overwrite(tmp_path, monkeypatch):
    monkeypatch.setattr(collector, "prepare", lambda *_: (protocol(), [example()[0]], {}, {}))
    monkeypatch.setattr(collector, "make_client", lambda *_: pytest.fail("preflight must not construct AWS client"))
    output = tmp_path / "run"
    path = Path(__file__).parents[1] / "experiments/occurrence_reannotation_v8.json"
    result = collector.run(tmp_path, output, path, preflight_only=True)
    assert result["model_calls"] == 0 and not output.exists()
    output.mkdir()
    with pytest.raises(ValueError, match="Preserve"):
        collector.run(tmp_path, output, path, preflight_only=True)


def test_wrong_protocol_stops_before_opening_inventory_or_normalizer(tmp_path):
    path = tmp_path / "wrong.json"; path.write_text("{}")
    with pytest.raises(ValueError, match="registered"):
        data.load_inputs(tmp_path, path)
