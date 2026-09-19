import copy
import itertools
import math

import pytest
import torch

from otp_specialist.semantic_span_pointer import (
    PointerOutput, SemanticSpanPointer, candidate_log_odds, log_partition, marginal_nll,
)


def output():
    start = torch.tensor([[[0., .2, -.3, .6], [0., -.1, .8, -.2]]], requires_grad=True)
    end = torch.tensor([[[0., -.2, .5, -.4], [0., .7, -.1, .2]]], requires_grad=True)
    valid = torch.tensor([[False, True, True, True]])
    return PointerOutput(start.masked_fill(~valid[:, None], torch.finfo(start.dtype).min),
                         end.masked_fill(~valid[:, None], torch.finfo(end.dtype).min),
                         torch.tensor([[.1, -.3]], requires_grad=True), valid,
                         torch.ones(1, 2, dtype=torch.bool))


def test_linear_partition_matches_brute_force_ordered_spans():
    o = output()
    brute = []
    for q in range(2):
        logits = [o.null[0, q]] + [o.start[0, q, i] + o.end[0, q, j]
                                 for i, j in itertools.product(range(1, 4), repeat=2) if i <= j]
        brute.append(torch.logsumexp(torch.stack(logits), 0))
    torch.testing.assert_close(log_partition(o)[0], torch.stack(brute))


def test_partial_answer_marginal_preserves_pairs_and_explicit_null():
    o = output()
    starts, ends = torch.tensor([[[1, 3], [0, 0]]]), torch.tensor([[[2, 3], [0, 0]]])
    masks = torch.tensor([[[True, True], [False, False]]])
    null = torch.tensor([[False, True]])
    loss = marginal_nll(o, starts, ends, masks, null)
    gold = torch.logsumexp(torch.stack((o.start[0, 0, 1] + o.end[0, 0, 2], o.start[0, 0, 3] + o.end[0, 0, 3])), 0)
    expected = ((log_partition(o)[0, 0] - gold) + (log_partition(o)[0, 1] - o.null[0, 1])) / 2
    torch.testing.assert_close(loss, expected)
    loss.backward()
    assert torch.isfinite(o.null.grad).all()


def test_candidate_endpoints_are_not_crossed():
    o = output()
    starts = torch.tensor([[[1, 3], [1, 3]]])
    ends = torch.tensor([[[2, 3], [2, 3]]])
    scores = candidate_log_odds(o, starts, ends, torch.ones_like(starts, dtype=torch.bool))
    torch.testing.assert_close(scores[0, :, 1], o.start[0, :, 3] + o.end[0, :, 3] - o.null[0])


def test_pointer_masks_padding_and_backpropagates_through_both_strings():
    torch.manual_seed(1)
    model = SemanticSpanPointer(8, 4)
    source = torch.randn(2, 5, 8, requires_grad=True)
    queries = torch.randn(2, 2, 3, 8, requires_grad=True)
    sm = torch.tensor([[True, True, True, True, False], [True, True, True, False, False]])
    tm = sm.clone()
    tm[:, 0] = False
    qm = torch.ones(2, 2, 3, dtype=torch.bool)
    qm[..., -1] = False
    o = model(source, queries, sm, qm, tm, torch.zeros(2, dtype=torch.long))
    starts = torch.ones(2, 2, 1, dtype=torch.long)
    loss = marginal_nll(o, starts, starts, torch.ones_like(starts, dtype=torch.bool), torch.zeros(2, 2, dtype=torch.bool))
    loss.backward()
    assert torch.isfinite(source.grad).all() and source.grad.abs().sum() > 0
    assert torch.isfinite(queries.grad).all() and queries.grad.abs().sum() > 0
    assert source.grad[~sm].abs().sum() == 0 and queries.grad[~qm].abs().sum() == 0
    with torch.no_grad():
        dirty_source, dirty_queries = source.clone(), queries.clone()
        dirty_source[~sm] = float("nan")
        dirty_queries[~qm] = float("nan")
        dirty = model(dirty_source, dirty_queries, sm, qm, tm, torch.zeros(2, dtype=torch.long))
    torch.testing.assert_close(o.null, dirty.null)


def test_explicit_null_with_no_answer_tokens_has_zero_loss_and_finite_gradients():
    model = SemanticSpanPointer(8, 4)
    source = torch.randn(1, 2, 8, requires_grad=True)
    query = torch.randn(1, 1, 2, 8, requires_grad=True)
    o = model(source, query, torch.ones(1, 2, dtype=torch.bool), torch.ones(1, 1, 2, dtype=torch.bool),
              torch.zeros(1, 2, dtype=torch.bool), torch.zeros(1, dtype=torch.long))
    empty = torch.zeros(1, 1, 0, dtype=torch.long)
    loss = marginal_nll(o, empty, empty, empty.bool(), torch.ones(1, 1, dtype=torch.bool))
    torch.testing.assert_close(loss, torch.tensor(0.))
    loss.backward()
    assert torch.isfinite(source.grad).all() and torch.isfinite(query.grad).all()


@pytest.mark.parametrize("kind", ["missing", "duplicate", "plausible_as_answer", "special", "reversed"])
def test_bad_supervision_rejected(kind):
    o = output()
    starts = torch.ones(1, 2, 2, dtype=torch.long)
    ends = starts.clone()
    mask = torch.tensor([[[True, False], [True, False]]])
    null = torch.zeros(1, 2, dtype=torch.bool)
    if kind == "missing": mask[:] = False
    if kind == "duplicate": mask[:] = True
    if kind == "plausible_as_answer": null[:] = True
    if kind == "special": starts[:] = 0
    if kind == "reversed": starts[:] = 2
    with pytest.raises(ValueError): marginal_nll(o, starts, ends, mask, null)


def test_parameter_inventory():
    assert sum(p.numel() for p in SemanticSpanPointer().parameters()) == 65920


def test_empty_question_mask_is_explicitly_invalid():
    model = SemanticSpanPointer(8, 4)
    o = model(torch.ones(1, 2, 8), torch.ones(1, 1, 2, 8),
              torch.ones(1, 2, dtype=torch.bool), torch.zeros(1, 1, 2, dtype=torch.bool),
              torch.tensor([[False, True]]), torch.zeros(1, dtype=torch.long))
    assert not o.pair_valid.any()
    starts = torch.ones(1, 1, 1, dtype=torch.long)
    with pytest.raises(ValueError): candidate_log_odds(o, starts, starts, starts.bool())


def test_query_side_reassociation_preserves_bilinear_scores_and_gradients():
    torch.manual_seed(2)
    model, source, query = SemanticSpanPointer(8, 4), torch.randn(2, 6, 8), torch.randn(2, 3, 5, 8)
    reference = copy.deepcopy(model)
    sm, qm = torch.ones(2, 6, dtype=torch.bool), torch.ones(2, 3, 5, dtype=torch.bool)
    tm = sm.clone()
    tm[:, 0] = False
    actual = model(source, query, sm, qm, tm, torch.zeros(2, dtype=torch.long))
    keys, pooled = reference.project(source), reference.project(query).mean(2)
    start = torch.einsum("bld,bqd->bql", reference.start_key(keys), pooled) / math.sqrt(4)
    end = torch.einsum("bld,bqd->bql", reference.end_key(keys), pooled) / math.sqrt(4)
    torch.testing.assert_close(actual.start[..., 1:], start[..., 1:])
    torch.testing.assert_close(actual.end[..., 1:], end[..., 1:])
    (actual.start[..., 1:].sum() + actual.end[..., 1:].sum() + actual.null.sum()).backward()
    (start[..., 1:].sum() + end[..., 1:].sum() + (start[..., 0] + end[..., 0]).sum()).backward()
    for a, b in zip(model.parameters(), reference.parameters(), strict=True):
        torch.testing.assert_close(a.grad, b.grad, atol=2e-6, rtol=2e-5)
