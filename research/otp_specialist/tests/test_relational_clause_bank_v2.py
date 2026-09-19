import json

import pytest

from otp_specialist.relational_clause_bank import judge_items
from otp_specialist.relational_clause_bank_v2 import (
    JUDGE, WRITER, call_with_fence, check_judgments, collect, collection_plans,
    parse_outer_json, writer_entries,
)


def written(plan):
    if plan["kind"] == "issuance":
        return {"templates": [f"For request {{name}}, {{value}} is recorded {word} to {{action}}."
                              for word in ("here", "above", "below", "now", "separately", "alongside", "first", "last")]}
    frames = ("The code for {name} ", "For {name}, the assigned value ")
    return {"families": [{state: frame + suffix for state, suffix in (
        ("current", "remains usable."), ("old", "was revoked."),
        ("example", "is an illustration only."), ("unresolved", "has uncertain validity."))}
        for frame in frames]}


def test_outer_fence_preserves_json_escapes_and_rejects_repairs():
    value = {"text": "line one\nline two", "code": "٠١٢٣"}
    encoded = json.dumps(value, ensure_ascii=False)
    for text in (encoded, "```json\n" + encoded + "\n```", "```\r\n" + encoded + "\r\n```"):
        assert parse_outer_json(text) == value
    for text in ("Here:\n```json\n{}\n```", "```json\\n{}\\n```", "```python\n{}\n```",
                 "```json\n{}\n```\nextra", "```json\n{}", '{"broken": }'):
        with pytest.raises(ValueError):
            parse_outer_json(text)


def test_fence_recovery_keeps_original_trace_and_never_recovers_truncation():
    class Client:
        stop = "end_turn"
        calls = 0

        def converse(self, **kwargs):
            self.calls += 1
            return {"stopReason": self.stop, "output": {"message": {"content": [{"text": "```json\n{}\n```"}]}}}

    client = Client()
    parsed, trace = call_with_fence(client, JUDGE, "system", {}, 8192)
    assert parsed == {} and trace["error"] == "JSONDecodeError"
    assert trace["response"]["output"]["message"]["content"][0]["text"].startswith("```json")
    assert "outer_json_recovery" in trace and client.calls == 1
    client.stop = "max_tokens"
    parsed, trace = call_with_fence(client, JUDGE, "system", {}, 8192)
    assert parsed is None and "outer_json_recovery" not in trace and client.calls == 2


def test_single_event_mismatch_quarantines_entire_family():
    plan = collection_plans()[0]
    entries = writer_entries(plan, written(plan))
    _, expected, _ = judge_items(entries)
    items = [{"id": key, **value} for key, value in expected.items()]
    items[0]["status"] = "unspecified"
    result = check_judgments(entries, {"items": items})
    assert len(result["rejected"]) == 1
    assert len(result["incomplete_family_quarantine"]) == 3
    assert len(result["accepted"]) == 4
    with pytest.raises(ValueError, match="coverage"):
        check_judgments(entries, {"items": items + [items[0]]})


def test_collection_caps_calls_and_keeps_unadmitted_artifacts(tmp_path):
    plans = collection_plans()
    events = []
    directory = tmp_path / "pilot"
    requests = {p["request"]: p for p in plans}

    def call(client, model, system, payload, max_tokens):
        assert (directory / "plan.json").exists()
        events.append((model, max_tokens))
        if model == WRITER:
            plan = requests[payload["request"]]
            assert json.loads((directory / (plan["id"] + ".json")).read_text())["writer_started"]
            return written(plan), {"response": {"stopReason": "end_turn"}}
        assert model == JUDGE
        for plan in plans:
            inputs, expected, _ = judge_items(writer_entries(plan, written(plan)))
            if inputs == payload["clauses"]:
                return {"items": [{"id": key, **value} for key, value in expected.items()]}, {"response": {}}
        raise AssertionError("Unknown judge payload")

    result = collect(directory, client=object(), call=call)
    assert result["complete"] and result["batch_errors"] == 0
    assert result["writer_attempted"] == result["judge_attempted"] == 3
    assert events.count((WRITER, 4096)) == events.count((JUDGE, 8192)) == 3
    bank = json.loads((directory / "candidate-bank.json").read_text())
    assert bank["training_admitted"] is False
    assert len(bank["events"]) == 16 and len(bank["issuance"]) == 8
    assert sum(e["split"] == "dev" for e in bank["events"]) == 4
    assert sum(e["split"] == "dev" for e in bank["issuance"]) == 2
    with pytest.raises(FileExistsError):
        collect(directory, client=object(), call=call)


def test_bad_writer_skips_judges_without_retry(tmp_path):
    calls = []

    def fail(client, model, system, payload, max_tokens):
        calls.append(model)
        return None, {"error": "ProviderError", "response": None}

    result = collect(tmp_path / "failed", client=object(), call=fail)
    assert result["complete"] and result["batch_errors"] == 3
    assert result["writer_attempted"] == 3 and result["judge_attempted"] == 0
    assert result["candidate_clauses"] == 0 and calls == [WRITER] * 3
