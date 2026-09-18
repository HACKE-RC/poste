import math

import pytest
import torch
from torch.nn import functional as F

from otp_specialist.evidence_train import eligibility_weighting, training_loss


def document(labels, *, unknown=0, complete=True):
    row = {"spans": [{"eligible": bool(label), "purpose": "auth", "status": "current" if label else "old"}
                     for label in labels]}
    cache = {"candidates": [{"gold_index": index, "start": index, "end": index + 1}
                            for index in range(len(labels))] + [{"gold_index": -1}] * unknown,
             "token_bounds": torch.empty((0, 0, 2), dtype=torch.long),
             "token_mask": torch.empty((0, 0), dtype=torch.bool)}
    return cache, row, {"candidate_annotations_complete": complete, "evidence": []}


def test_balancing_matches_document_mean_not_occurrence_counts():
    docs = [document([1]), document([0] * 9)]
    result = eligibility_weighting(docs, "balanced")
    assert result["positive_candidates"] == 1
    assert result["negative_candidates"] == 9
    assert result["positive_document_mass"] == result["negative_document_mass"] == 1
    assert result["positive_weight"] == result["negative_weight"] == 1
    assert result["positive_to_negative_weight_ratio"] == 1


def test_balanced_class_gradient_mass_and_total_task_scale_are_preserved():
    docs = [document([1, 0, 0]), document([0, 0])]
    result = eligibility_weighting(docs, "balanced")
    positive, negative = result["positive_weight"], result["negative_weight"]
    assert positive == pytest.approx(3)
    assert negative == pytest.approx(.6)
    assert positive * result["positive_document_mass"] == pytest.approx(1)
    assert negative * result["negative_document_mass"] == pytest.approx(1)
    parameter = torch.tensor(0., requires_grad=True)
    loss = torch.stack([F.binary_cross_entropy_with_logits(parameter.expand(len(row["spans"])),
                        torch.tensor([float(span["eligible"]) for span in row["spans"]]),
                        weight=torch.tensor([positive if span["eligible"] else negative for span in row["spans"]]))
                        for _, row, _ in docs]).mean()
    assert loss.item() == pytest.approx(math.log(2))
    loss.backward()
    assert parameter.grad.item() == pytest.approx(0., abs=1e-7)


def test_annotation_completeness_and_missing_classes_are_explicit():
    result = eligibility_weighting([document([1], unknown=3, complete=False), document([0])], "balanced")
    assert result["positive_candidates"] == result["negative_candidates"] == 1
    complete = eligibility_weighting([document([1], unknown=3)], "balanced")
    assert complete["negative_candidates"] == 3
    for docs in ([], [document([])], [document([0])], [document([1])]):
        with pytest.raises(ValueError, match="both positive and negative"):
            eligibility_weighting(docs, "balanced")
    unchanged = eligibility_weighting([document([0])], "unweighted")
    assert unchanged["positive_weight"] == unchanged["negative_weight"] == 1


def test_weighting_changes_only_binary_loss_and_default_matches_original(monkeypatch):
    cache, row, sidecar = document([1, 0])
    logits = torch.tensor([.3, -.8], requires_grad=True)
    purpose = torch.tensor([[.5, 0., 0., 0., 0., 0., 0.]] * 2, requires_grad=True)
    status = torch.tensor([[.7, .3, 0., 0.]] * 2, requires_grad=True)
    monkeypatch.setattr("otp_specialist.evidence_train.classify_document", lambda *args, **kwargs: {
        "eligibility_logits": logits, "purpose_logits": purpose, "status_logits": status})
    loss, raw = training_loss(None, cache, row, sidecar, rationale_weight=0)
    expected = (F.binary_cross_entropy_with_logits(logits, torch.tensor([1., 0.]))
                + F.cross_entropy(purpose, torch.tensor([0, 0]))
                + .25 * F.cross_entropy(status, torch.tensor([0, 1])))
    assert torch.equal(loss, expected)
    weighted, changed = training_loss(None, cache, row, sidecar, rationale_weight=0,
                                      eligibility_class_weights=(.6, 3.))
    expected_binary = F.binary_cross_entropy_with_logits(logits, torch.tensor([1., 0.]),
                                                         weight=torch.tensor([3., .6]))
    assert changed["purpose_loss"] == raw["purpose_loss"]
    assert changed["status_loss"] == raw["status_loss"]
    assert changed["rationale_loss"] == raw["rationale_loss"]
    assert weighted.item() == pytest.approx(expected.item() - raw["eligibility_loss"] + expected_binary.item())
    original_gradient = torch.autograd.grad(loss, logits)[0]
    weighted_gradient = torch.autograd.grad(weighted, logits)[0]
    torch.testing.assert_close(weighted_gradient, original_gradient * torch.tensor([3., .6]))
