import pytest

from otp_specialist.bedrock_render import accept_render, make_plan, make_curriculum_plan, validate_written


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


def test_style_is_not_a_deterministic_eligibility_shortcut():
    from collections import defaultdict
    states = defaultdict(set)
    for i in range(256):
        plan = make_plan(i, 17)
        states[plan["style"]].add(plan["candidates"][0]["status"] == "current")
    assert len(states) == 8
    assert all(observed == {False, True} for observed in states.values())


def test_code_only_rationale_cannot_support_semantic_supervision():
    plan, written, judgment = example()
    judgment["candidates"][0]["evidence"] = ["雨-0042"]
    with pytest.raises(ValueError, match="alone"):
        accept_render(plan, written, written["body"], judgment)


def test_ambiguous_repeated_evidence_is_not_assigned_to_first_occurrence():
    plan, written, judgment = example()
    text = written["body"] + " Please note. Please note."
    judgment["candidates"][0]["evidence"] = ["Please note."]
    with pytest.raises(ValueError, match="unique"):
        accept_render(plan, written, text, judgment)


def test_curriculum_covers_distinct_actions_without_value_or_style_shortcuts():
    from collections import defaultdict
    from otp_specialist.schema import eligible
    plans = [make_curriculum_plan(i, 41) for i in range(768)]
    assert plans == [make_curriculum_plan(i, 41) for i in range(768)]
    expected = {"single_usable": 1, "single_revoked": 0, "illustrative": 0,
                "uncertain_validity": 0, "coupon_only": 0, "reference_only": 0,
                "two_usable": 2, "usable_and_revoked": 1, "usable_and_distractor": 1,
                "unrelated_revocation": 1, "no_opaque_values": 0, "unknown_purpose": 0}
    styles, orders = defaultdict(set), defaultdict(set)
    for plan in plans:
        labels = [eligible(c["purpose"], c["status"]) for c in plan["candidates"]]
        assert sum(labels) == expected[plan["mode"]]
        styles[plan["style"]].add(any(labels))
        if len(labels) == 2 and sum(labels) == 1:
            orders[plan["mode"]].add(tuple(labels))
        values = [c["value"] for c in plan["candidates"]]
        assert all(a not in b for i, a in enumerate(values) for j, b in enumerate(values) if i != j)
    assert all(states == {False, True} for states in styles.values())
    assert all(seen == {(True, False), (False, True)} for seen in orders.values())


def test_no_value_agreement_does_not_imply_exhaustive_negative_annotation():
    plan = make_curriculum_plan(10, 41)
    written = {"subject": "Preferences updated", "body": "Your display preferences were saved."}
    validate_written(plan, written)
    row, sidecar = accept_render(plan, written, written["body"], {"candidates": []})
    assert row["spans"] == [] and sidecar["evidence"] == []
    assert row["family"] == "bedrock-render-v3-training-only"
    assert sidecar["candidate_annotations_complete"] is False


def test_two_usable_values_survive_source_exact_admission_together():
    plan = make_curriculum_plan(6, 41)
    sentences = []
    candidates = []
    descriptions = {"auth": "finish signing in", "reset": "reset your password",
                    "transaction": "authorize a pending payment"}
    for index, item in enumerate(plan["candidates"]):
        sentence = f"For account {chr(65 + index)}, enter {item['value']} to {descriptions[item['purpose']]}."
        sentences.append(sentence)
        candidates.append({"value": item["value"], "purpose": item["purpose"],
                           "status": "current", "evidence": [sentence]})
    body = "\n".join(sentences)
    row, _ = accept_render(plan, {"subject": "", "body": body}, body, {"candidates": candidates})
    assert len(row["spans"]) == 2 and all(span["eligible"] for span in row["spans"])
    assert {body[s["start"]:s["end"]] for s in row["spans"]} == {c["value"] for c in candidates}
