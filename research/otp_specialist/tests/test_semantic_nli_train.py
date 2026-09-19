"""Pure schedule/accounting checks; no encoder or GPU calls."""
import pytest

from otp_specialist.semantic_nli_train import collate, select_exposures, summarize


def test_schedule_keeps_partial_cycles_and_matches_seeds():
    rows = [{"id": str(i)} for i in range(5)]
    a = list(select_exposures(rows, updates=3, batch_size=4, seed=239))
    assert a == list(select_exposures(rows, updates=3, batch_size=4, seed=239))
    sequence = [row["id"] for batch in a for row in batch["rows"]]
    assert len(sequence) == 12
    assert set(sequence[:5]) == set(sequence[5:10]) == set(map(str, range(5)))


def test_failed_prediction_does_not_become_neutral_correct():
    result = summarize([
        {"id": "a", "genre": "letters", "label": 0, "predicted": 0},
        {"id": "b", "genre": "letters", "label": 1, "error": "failed"},
    ], ["a", "b"])
    assert result["attempted"] == 2 and result["scored"] == 1
    assert result["errors"] == 1 and result["accuracy_all_attempts"] == .5
    assert result["confusion_scored"][1] == [0, 0, 0]
    with pytest.raises(ValueError): summarize([], ["missing"])


def test_collation_preserves_both_sides_and_native_labels():
    rows = [
        {"premise_ids": [1, 3, 2], "hypothesis_ids": [1, 7, 8, 2], "label": 2},
        {"premise_ids": [1, 2], "hypothesis_ids": [1, 9, 2], "label": 1},
    ]
    batch = collate(rows, 0, 4, device="cpu")
    assert batch["premise_ids"].tolist() == [[1, 3, 2], [1, 2, 0]]
    assert batch["premise_mask"].tolist() == [[True, True, True], [True, True, False]]
    assert batch["labels"].tolist() == [2, 1]
    with pytest.raises(ValueError): collate(rows, 0, 3, device="cpu")
