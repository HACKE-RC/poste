import math

import pytest
import torch

from otp_specialist.rationale_loss import (
    reference_slot_loss,
    source_reference_masks,
    stable_log_attention,
)


def log_attention(values):
    scores = torch.tensor(values, dtype=torch.float64, requires_grad=True)
    return scores, stable_log_attention(scores, torch.ones_like(scores, dtype=torch.bool))


def test_equal_reference_minimum_and_union_loophole():
    masks = torch.eye(2, dtype=torch.bool)
    _, balanced = log_attention([0., 0.])
    torch.testing.assert_close(reference_slot_loss(balanced, masks, "stable_equal_reference"), torch.tensor(0.))
    _, collapsed = log_attention([0., -100.])
    torch.testing.assert_close(reference_slot_loss(collapsed, masks, "stable_union"), torch.tensor(0.))
    assert reference_slot_loss(collapsed, masks, "stable_equal_reference").item() > 49


def test_equal_reference_localization_and_conditional_kl_identity():
    _, attention = log_attention([math.log(.3), math.log(.2), math.log(.5)])
    masks = torch.tensor([[True, False, False], [False, True, False]])
    equal = reference_slot_loss(attention, masks, "stable_equal_reference")
    union = reference_slot_loss(attention, masks, "stable_union")
    kl = .5 * math.log(.5 / .6) + .5 * math.log(.5 / .4)
    torch.testing.assert_close(equal, union + kl)
    assert union.item() > .69  # Conditional KL alone would ignore the outside mass.
    torch.testing.assert_close(equal, reference_slot_loss(attention, masks.flip(0), "stable_equal_reference"))


def test_single_reference_objectives_and_balanced_reference_gradients_match():
    masks = torch.tensor([[True, True, False]])
    scores, attention = log_attention([2., -1., 1.])
    union = reference_slot_loss(attention, masks, "stable_union")
    equal = reference_slot_loss(attention, masks, "stable_equal_reference")
    assert torch.equal(union, equal)
    gu = torch.autograd.grad(union, scores, retain_graph=True)[0]
    ge = torch.autograd.grad(equal, scores)[0]
    assert torch.equal(gu, ge)
    scores, attention = log_attention([0., 0., 1.])
    masks = torch.tensor([[True, False, False], [False, True, False]])
    gu = torch.autograd.grad(reference_slot_loss(attention, masks, "stable_union"), scores, retain_graph=True)[0]
    ge = torch.autograd.grad(reference_slot_loss(attention, masks, "stable_equal_reference"), scores)[0]
    torch.testing.assert_close(gu, ge)


def test_tiny_reference_mass_has_finite_nonzero_recovery_gradient():
    scores, attention = log_attention([0., -10000.])
    loss = reference_slot_loss(attention, torch.eye(2, dtype=torch.bool), "stable_equal_reference")
    loss.backward()
    assert torch.isfinite(loss) and torch.isfinite(scores.grad).all()
    torch.testing.assert_close(scores.grad, torch.tensor([.5, -.5], dtype=torch.float64))


@pytest.mark.parametrize("objective", ["stable_union", "stable_equal_reference"])
def test_reference_contract_rejects_overlap_and_missing_source(objective):
    _, attention = log_attention([0., 0.])
    with pytest.raises(ValueError, match="disjoint"):
        reference_slot_loss(attention, torch.tensor([[True, True], [False, True]]), objective)
    with pytest.raises(ValueError, match="source-aligned"):
        reference_slot_loss(attention, torch.tensor([[True, False], [False, False]]), objective)
    with pytest.raises(ValueError, match="nonempty"):
        reference_slot_loss(attention, torch.empty((0, 2), dtype=torch.bool), objective)


def test_all_masked_attention_has_zero_mass_and_finite_zero_gradient():
    scores = torch.tensor([[1., 2.], [3., 4.]], requires_grad=True)
    mask = torch.tensor([[False, False], [True, False]])
    attention = stable_log_attention(scores, mask)
    assert torch.equal(attention.exp(), torch.tensor([[0., 0.], [1., 0.]]))
    attention.exp().sum().backward()
    assert torch.equal(scores.grad, torch.zeros_like(scores))
    with pytest.raises(ValueError, match="no allowed"):
        reference_slot_loss(attention[0], torch.tensor([[True, False]]), "stable_union")


def test_source_reference_preserves_window_copies_without_extra_outer_weight():
    bounds = torch.tensor([[[0, 2], [4, 6]], [[4, 6], [0, 0]]])
    valid = torch.tensor([[True, True], [True, False]])
    masks = source_reference_masks(bounds, valid, [{"start": 0, "end": 2}, {"start": 4, "end": 6}])
    assert masks.sum((1, 2)).tolist() == [1, 2]
    logits = torch.tensor([[math.log(.5), math.log(.25)], [math.log(.25), 1e6]])
    attention = stable_log_attention(logits.flatten(), valid.flatten()).reshape_as(logits)
    first = reference_slot_loss(attention, masks, "stable_equal_reference")
    torch.testing.assert_close(first, torch.tensor(0.))
    # Two references still yield ONE candidate-slot term, just like one reference.
    second = reference_slot_loss(attention, masks[:1], "stable_equal_reference")
    torch.testing.assert_close(torch.stack([first, second]).mean(), torch.tensor(math.log(2) / 2))
    assert source_reference_masks(bounds, valid, []).shape == (0, 2, 2)
