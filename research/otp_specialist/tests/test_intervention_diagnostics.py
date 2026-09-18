import pytest

from otp_specialist.intervention_diagnostics import summarize


def fixture():
    rows, sidecars, predictions = [], [], []
    for view in ("base", "value_rename", "status_flip", "irrelevant_append"):
        code = "34" if view == "value_rename" else "12"
        text = code + (" footer" if view == "irrelevant_append" else "")
        row = {"id": view, "text": text, "spans": [{"start": 0, "end": 2, "text": code,
            "purpose": "auth", "status": "old" if view == "status_flip" else "current",
            "eligible": view != "status_flip"}]}
        rows.append(row)
        sidecars.append({"id": view, "pair_id": "scene", "intervention": view, "candidate_keys": ["primary"]})
        spans = [{"start": 0, "end": 2, "text": code, "score": .9}]
        predictions.append({"id": view, "spans": spans, "proposals": spans})
    return rows, sidecars, predictions


def test_invariance_does_not_imply_correct_status_response():
    result = summarize(*fixture())["views"]
    assert result["value_rename"]["both_actions_correct"] == 1
    assert result["status_flip"]["gold_eligibility_changing_pairs"] == 1
    assert result["status_flip"]["changed_acceptance_changed"] == 0
    assert result["status_flip"]["changing_pairs_both_actions_correct"] == 0


def test_missing_prediction_stays_failed_pair():
    rows, sidecars, predictions = fixture()
    result = summarize(rows, sidecars, predictions[1:])["views"]
    assert all(view["failed_pairs"] == 1 for view in result.values())
    assert all(view["both_actions_correct"] == 0 for view in result.values())


def test_incomplete_intervention_groups_fail():
    rows, sidecars, predictions = fixture()
    with pytest.raises(ValueError, match="all four"):
        summarize(rows[:-1], sidecars[:-1], predictions[:-1])
