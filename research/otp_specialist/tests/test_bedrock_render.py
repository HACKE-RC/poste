import pytest

from otp_specialist.bedrock_render import accept_render, make_plan, validate_written


def example():
    plan = {"id": "test", "candidates": [{"value": "雨-0042", "purpose": "auth", "status": "old"}]}
    written = {"subject": "", "body": "Login value 雨-0042 has been revoked."}
    judgment = {"candidates": [{"value": "雨-0042", "purpose": "auth", "status": "old", "evidence": [written["body"]]}]}
    return plan, written, judgment


def test_accepted_render_source_offsets_and_incomplete_annotation_contract():
    plan, written, judgment = example()
    row, sidecar = accept_render(plan, written, written["body"], judgment)
    assert row["split"] == "train" and row["spans"][0]["eligible"] is False
    span = row["spans"][0]
    assert row["text"][span["start"]:span["end"]] == "雨-0042"
    assert sidecar["candidate_annotations_complete"] is False
    assert sidecar["evidence"][0]["contradiction"][0]["text"] == written["body"]


@pytest.mark.parametrize("failure", ["status", "purpose", "evidence", "missing", "extra", "duplicate"])
def test_blind_judge_disagreement_or_invalid_evidence_rejects(failure):
    plan, written, judgment = example()
    item = judgment["candidates"][0]
    if failure == "status": item["status"] = "current"
    if failure == "purpose": item["purpose"] = "reference"
    if failure == "evidence": item["evidence"] = ["This was not in the source."]
    if failure == "missing": judgment["candidates"] = []
    if failure == "extra": item["other"] = "no"
    if failure == "duplicate": judgment["candidates"].append(dict(item))
    with pytest.raises(ValueError):
        accept_render(plan, written, written["body"], judgment)


def test_writer_cannot_change_or_repeat_values():
    plan, written, _ = example()
    for body in ("The code was revoked.", written["body"] * 2):
        with pytest.raises(ValueError): validate_written(plan, {"subject": "", "body": body})


def test_typed_plans_are_deterministic_and_cover_states():
    plans = [make_plan(i, 17) for i in range(64)]
    assert plans == [make_plan(i, 17) for i in range(64)]
    assert {p["candidates"][0]["status"] for p in plans} == {"current", "old", "example", "unresolved"}
    assert sum(p["candidates"][0]["status"] == "current" for p in plans) == 32
