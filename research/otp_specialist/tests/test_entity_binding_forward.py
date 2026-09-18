from types import SimpleNamespace

import pytest
import torch
from torch import nn

from otp_specialist.entity_binding_forward import forward_aligned_quartet


def head(training, dropout):
    return SimpleNamespace(span_hidden=nn.Identity(), purpose=nn.Identity(),
                           status=nn.Identity(), training=training, dropout=dropout)


def test_shared_masks_remove_stochastic_difference_between_identical_views():
    torch.manual_seed(17)
    x = torch.ones(4, 8, 64, requires_grad=True)
    p, s = forward_aligned_quartet(head(True, .5), x)
    assert torch.equal(p, s)
    assert all(torch.equal(p[0], p[i]) for i in (1, 2, 3))
    assert not torch.equal(p[0, 0], p[0, 1])  # Separate candidate masks.
    assert set(p.detach().unique().tolist()) == {0., 2.}
    p.sum().backward()
    assert torch.equal(x.grad, p.detach())
    second, _ = forward_aligned_quartet(head(True, .5), x)
    assert not torch.equal(p, second)


def test_eval_or_no_dropout_retains_original_classifier_and_rejects_incomplete_views():
    x = torch.randn(4, 2, 64)
    for training, dropout in ((False, .1), (True, 0.)):
        p, s = forward_aligned_quartet(head(training, dropout), x)
        assert torch.equal(p, x) and torch.equal(s, x)
    with pytest.raises(ValueError, match="four views"):
        forward_aligned_quartet(head(True, .1), x[:3])
