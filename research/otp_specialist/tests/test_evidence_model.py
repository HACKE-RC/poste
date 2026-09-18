import torch

from otp_specialist.evidence_model import (CandidateEvidenceHead, EvidenceConfig,
                                          merge_softmax_states, reduce_window_states,
                                          window_softmax_states)


def test_partitioned_reduction_matches_dense_softmax_and_gradients():
    torch.manual_seed(4)
    scores = torch.randn(2, 3, 4, 7, requires_grad=True)
    values = torch.randn(4, 7, 9, requires_grad=True)
    mask = torch.ones(4, 7, dtype=torch.bool)
    mask[1] = False
    mask[3, 4:] = False
    pooled = reduce_window_states(window_softmax_states(scores, values, mask))
    weights = scores.masked_fill(~mask[None, None], -torch.inf).flatten(2).softmax(-1)
    dense = weights @ values.flatten(0, 1)
    torch.testing.assert_close(pooled, dense)
    a = torch.autograd.grad(pooled.square().sum(), (scores, values), retain_graph=True)
    b = torch.autograd.grad(dense.square().sum(), (scores, values))
    for actual, expected in zip(a, b):
        torch.testing.assert_close(actual, expected, atol=2e-6, rtol=2e-5)


def test_state_tree_order_and_empty_partitions():
    torch.manual_seed(8)
    state = window_softmax_states(torch.randn(2, 3, 4, 5), torch.randn(4, 5, 6),
                                 torch.tensor([[1] * 5, [0] * 5, [1] * 5, [0] * 5], dtype=torch.bool))
    states = [tuple(part[:, :, i] for part in state) for i in range(4)]
    a = merge_softmax_states(merge_softmax_states(states[0], states[1]), merge_softmax_states(states[2], states[3]))
    b = merge_softmax_states(states[3], merge_softmax_states(states[1], merge_softmax_states(states[2], states[0])))
    for actual, expected in zip(a, b):
        torch.testing.assert_close(actual, expected)
    torch.testing.assert_close(a[2] / a[1], reduce_window_states(state))
    empty = merge_softmax_states(states[1], states[3])
    assert all(torch.isfinite(value).all() for value in empty)
    assert empty[1].sum() == empty[2].sum() == 0


def test_distant_memory_affects_global_but_not_local_ablation():
    torch.manual_seed(9)
    model = CandidateEvidenceHead(EvidenceConfig(source_width=8, candidate_width=12, width=16, dropout=0)).eval()
    candidates = torch.randn(2, 12)
    tokens = torch.randn(3, 5, 8)
    mask = torch.ones(3, 5, dtype=torch.bool)
    positions = torch.arange(15).reshape(3, 5) / 15
    cpos = torch.tensor([0., .1])
    identity = torch.zeros(2, 3, 5)
    same = torch.zeros_like(identity, dtype=torch.bool)
    same[:, 0] = True
    def run(value, mode):
        return model(candidates, model.prepare_memory(value, mask, positions), cpos, identity, same, mode=mode)
    modified = tokens.clone()
    modified[2] += 100
    torch.testing.assert_close(run(tokens, "local")["status_logits"], run(modified, "local")["status_logits"])
    assert not torch.allclose(run(tokens, "evidence")["status_logits"], run(modified, "evidence")["status_logits"])


def test_padded_memory_and_window_order_do_not_change_decisions():
    torch.manual_seed(6)
    model = CandidateEvidenceHead(EvidenceConfig(source_width=8, candidate_width=12, width=16, dropout=0)).eval()
    tokens, candidates = torch.randn(3, 5, 8), torch.randn(2, 12)
    mask = torch.ones(3, 5, dtype=torch.bool)
    mask[2, 3:] = False
    pos = torch.arange(15).reshape(3, 5) / 15
    cpos = torch.tensor([0., .1])
    identity = torch.rand(2, 3, 5) > .5
    same = torch.rand(2, 3, 5) > .5
    a = model(candidates, model.prepare_memory(tokens, mask, pos), cpos, identity, same)
    tokens[~mask] = 999
    perm = torch.tensor([2, 0, 1])
    b = model(candidates, model.prepare_memory(tokens[perm], mask[perm], pos[perm]), cpos,
              identity[:, perm], same[:, perm])
    for name in a:
        torch.testing.assert_close(a[name], b[name], atol=1e-6, rtol=1e-5)
