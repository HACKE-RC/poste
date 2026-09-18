import pytest
import torch

from otp_specialist.evidence_diagnostics import binary_metrics, boundary_ceiling, categorical_metrics, summarize_attention


def test_categorical_confusion_preserves_absent_classes_and_orientation():
    result = categorical_metrics(["current", "old", "old"], ["old", "old", "current"],
                                 ["current", "old", "unresolved"])
    assert result["confusion_gold_rows_prediction_columns"] == [[0, 1, 0], [1, 1, 0], [0, 0, 0]]
    assert result["accuracy"] == pytest.approx(1 / 3)
    assert categorical_metrics([], [], ["current"])["accuracy"] is None


def test_auc_ties_missing_classes_and_fixed_confusion():
    assert binary_metrics([0, 1], [.1, .9])["roc_auc"] == 1
    assert binary_metrics([0, 1], [.9, .1])["roc_auc"] == 0
    tied = binary_metrics([0, 1], [.5, .5])
    assert tied["roc_auc"] == .5
    assert tied["true_positive"] == tied["false_positive"] == 1
    assert binary_metrics([1, 1], [.2, .8])["roc_auc"] is None
    assert binary_metrics([], [])["accuracy"] is None
    with pytest.raises(ValueError):
        binary_metrics([0], [float("nan")])


def test_boundary_ceiling_dedupes_values_and_retains_failure_denominators():
    rows = [{"id": "one", "text": "42 42 98", "spans": [
        {"text": "42", "eligible": True}, {"text": "42", "eligible": True}, {"text": "98", "eligible": True}]},
        {"id": "missing", "text": "12", "spans": [{"text": "12", "eligible": True}]}]
    proposals = [{"id": "one", "spans": [
        {"start": 0, "end": 2, "text": "42", "boundary_score": .8},
        {"start": 6, "end": 8, "text": "98", "boundary_score": .4}]}]
    result = boundary_ceiling(rows, proposals)
    assert result["positive_messages"] == 2
    assert result["eligible_distinct_values"] == 3
    assert result["boundary_recoverable_values"] == result["input_failure_messages"] == 1
    assert result["operational_recoverable_positive_messages"] == 0
    proposals[0]["spans"][1]["boundary_score"] = .5
    assert boundary_ceiling(rows, proposals)["operational_recoverable_positive_messages"] == 1
    proposals[0]["unresolved"] = [{"score": .8}]
    assert boundary_ceiling(rows, proposals)["operational_recoverable_positive_messages"] == 0


def test_annotated_mass_uses_source_coordinates_and_skips_empty_slots():
    cache = {"token_bounds": torch.tensor([[[0, 1], [1, 2]], [[2, 3], [3, 4]]]),
             "token_mask": torch.ones((2, 2), dtype=torch.bool),
             "same_window": torch.tensor([[[True, True], [False, False]]]),
             "candidates": [{"start": 0, "end": 1, "gold_index": 0}]}
    annotation = {"evidence": [{"start": 0, "end": 1, "support": [],
                                "contradiction": [{"start": 2, "end": 3}]}]}
    uniform = torch.full((1, 3, 2, 2), .25)
    result = summarize_attention(cache, annotation, uniform, "evidence")
    assert len(result) == 1
    assert result[0]["annotated_mass"] == result[0]["uniform_global_mass"] == .25
    assert result[0]["normalized_entropy"] == pytest.approx(1.)
    local = torch.tensor([[[[.5, .5], [0., 0.]]]*3])
    result = summarize_attention(cache, annotation, local, "local")
    assert result[0]["unreachable"]
    assert result[0]["annotated_mass"] == result[0]["uniform_allowed_mass"] == 0.
