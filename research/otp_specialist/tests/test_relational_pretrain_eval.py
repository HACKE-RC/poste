import pytest

from otp_specialist.relational_pretrain_eval import score_predictions


def fixture():
    spans = [{"start": 0, "end": 2, "text": "42", "occurrence_id": "a",
              "purpose": "auth", "status": "old"},
             {"start": 3, "end": 5, "text": "42", "occurrence_id": "b",
              "purpose": "auth", "status": "current"}]
    rows = [{"id": view, "program_id": "p", "view": view, "kind": "repeat",
             "text": "42 42", "spans": spans, "expected_eligible_occurrence_ids": ["b"]}
            for view in ("original", "renamed")]
    predictions = [{"id": row["id"], "proposals": [dict(s, score=.1 if i == 0 else .9)
                    for i, s in enumerate(spans)]} for row in rows]
    return rows, predictions


def test_repeated_value_wrong_occurrence_is_not_correct():
    rows, predictions = fixture()
    predictions[0]["proposals"][0]["score"] = .9
    predictions[0]["proposals"][1]["score"] = .1
    result = score_predictions(rows, predictions)["summary"]
    assert result["exact_actions"] == 1
    assert result["both_view_exact_action_programs"] == 0
    assert result["false_accepts"] == result["missed_accepts"] == 1


def test_failed_empty_result_does_not_count_as_correct_rejection():
    rows, predictions = fixture()
    for row in rows:
        row["spans"] = []
        row["expected_eligible_occurrence_ids"] = []
    predictions = [{"id": row["id"], "error": "failed", "spans": []} for row in rows]
    result = score_predictions(rows, predictions)["summary"]
    assert result["attempted"] == result["errors"] == 2
    assert result["scored"] == result["exact_actions"] == 0


def test_source_copy_and_complete_accounting_are_required():
    rows, predictions = fixture()
    assert score_predictions(rows, predictions)["summary"]["both_view_exact_action_programs"] == 1
    with pytest.raises(ValueError, match="Every attempted"):
        score_predictions(rows, predictions[:1])
    predictions[0]["proposals"][0]["text"] = "43"
    with pytest.raises(ValueError, match="copy"):
        score_predictions(rows, predictions)
