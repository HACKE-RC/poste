import pytest
import torch

from otp_specialist.entity_binding_loss import (
    factorized_eligibility_logit, normalized_js, paired_response_loss,
)


def quartet():
    purpose_targets = torch.tensor([[0, 0], [0, 0], [0, 0], [0, 0]])
    status_targets = torch.tensor([[0, 1], [1, 0], [0, 1], [1, 0]])
    p = torch.full((4, 2, 7), -3.)
    s = torch.full((4, 2, 4), -3.)
    p.scatter_(-1, purpose_targets[..., None], 3.)
    s.scatter_(-1, status_targets[..., None], 3.)
    return p, s, purpose_targets, status_targets


def test_stable_log_odds_matches_direct_probability_and_keeps_extreme_gradients():
    generator = torch.Generator().manual_seed(29)
    p = torch.randn(30, 7, generator=generator, dtype=torch.float64)
    s = torch.randn(30, 4, generator=generator, dtype=torch.float64)
    q = p.softmax(-1)[:, :3].sum(-1) * s.softmax(-1)[:, 0]
    torch.testing.assert_close(factorized_eligibility_logit(p, s).sigmoid(), q)
    p = torch.tensor([[10000., -10000., -10000., -10000., -10000., -10000., -10000.]], requires_grad=True)
    s = torch.tensor([[10000., -10000., -10000., -10000.]], requires_grad=True)
    odds = factorized_eligibility_logit(p, s)
    assert torch.isfinite(odds).all() and odds.item() > 19000
    odds.sum().backward()
    assert torch.isfinite(p.grad).all() and torch.isfinite(s.grad).all()
    assert p.grad.abs().sum() > 0 and s.grad.abs().sum() > 0


def test_swapped_argument_response_has_correct_direction_and_symmetric_view_order():
    p, s, pt, st = quartet()
    good = paired_response_loss(p, s, pt, st)
    bad = paired_response_loss(p, s[[1, 0, 3, 2]], pt, st)
    assert good["counts"] == {"changed": 4, "unchanged": 0, "nuisance": 4}
    assert good["loss"] < .001 and bad["loss"] > 3
    reverse = [1, 0, 3, 2]
    torch.testing.assert_close(good["loss"], paired_response_loss(p[reverse], s[reverse], pt[reverse], st[reverse])["loss"])
    s = torch.zeros_like(s, requires_grad=True)
    paired_response_loss(p, s, pt, st)["loss"].backward()
    # Gradient descent raises base currentness and lowers edited currentness
    # for candidate0, and does the opposite for candidate1.
    assert s.grad[0, 0, 0] < 0 < s.grad[1, 0, 0]
    assert s.grad[0, 1, 0] > 0 > s.grad[1, 1, 0]


def test_unrelated_nonsecurity_status_changes_do_not_impose_status_invariance():
    p, s, pt, st = quartet()
    pt[:] = 3  # Coupon values remain ineligible despite current/old edits.
    p[:] = -20.; p[:, :, 3] = 20.
    result = paired_response_loss(p, s, pt, st)
    assert result["counts"] == {"changed": 0, "unchanged": 4, "nuisance": 4}
    assert result["loss"].abs() < 1e-6
    assert normalized_js(s[0].log_softmax(-1), s[1].log_softmax(-1)).mean() > .9


def test_candidate_duplication_does_not_change_quartet_loss_and_bad_alignment_fails():
    p, s, pt, st = quartet()
    expected = paired_response_loss(p, s, pt, st)["loss"]
    torch.testing.assert_close(expected, paired_response_loss(p.repeat(1, 3, 1), s.repeat(1, 3, 1),
                                                            pt.repeat(1, 3), st.repeat(1, 3))["loss"])
    pt[2, 0] = 1
    with pytest.raises(ValueError, match="renaming"):
        paired_response_loss(p, s, pt, st)
    with pytest.raises(ValueError, match="complete aligned"):
        paired_response_loss(p[:3], s[:3], pt[:3], st[:3])


def test_mixed_changed_and_unchanged_terms_have_finite_correct_gradients():
    generator = torch.Generator().manual_seed(13)
    p = torch.randn(4, 2, 7, generator=generator, dtype=torch.float64, requires_grad=True)
    s = torch.randn(4, 2, 4, generator=generator, dtype=torch.float64, requires_grad=True)
    pt = torch.tensor([[0, 3]] * 4)
    st = torch.tensor([[0, 0], [1, 1], [0, 0], [1, 1]])
    result = paired_response_loss(p, s, pt, st)
    assert result["counts"] == {"changed": 2, "unchanged": 2, "nuisance": 4}
    assert set(result["terms"]) == {"changed", "unchanged", "nuisance"}
    torch.testing.assert_close(result["loss"], torch.stack(list(result["terms"].values())).mean())
    assert torch.autograd.gradcheck(lambda x, y: paired_response_loss(x, y, pt, st)["loss"], (p, s), fast_mode=True)
