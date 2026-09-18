import pytest
import torch
from torch import nn
from transformers import ModernBertConfig

from otp_specialist.lowrank_embedding import LowRankEmbedding, replace_ettin_embedding
from otp_specialist.pretrained import EttinConfig, EttinOTPModel


def test_exact_control_preserves_arbitrary_padding_and_dynamic_indices():
    torch.manual_seed(17)
    source = nn.Embedding(11, 5, padding_idx=2, dtype=torch.float64)
    with torch.no_grad():
        source.weight[2].fill_(0.3)
    factor = LowRankEmbedding.from_embedding(source, 5, initialization="exact")
    for indices in (torch.tensor([[0, 2, 10], [10, 4, 2]]), torch.empty((0, 3), dtype=torch.long)):
        torch.testing.assert_close(factor(indices), source(indices), rtol=0, atol=0)
    assert not hasattr(factor, "weight")  # No accidental full-table runtime accessor.


def test_svd_error_matches_best_rank_and_preserves_input():
    torch.manual_seed(17)
    source = nn.Embedding(13, 7, dtype=torch.float64)
    before = source.weight.detach().clone()
    factor = LowRankEmbedding.from_embedding(source, 3)
    reconstructed = factor(torch.arange(13))
    tail_energy = torch.linalg.svdvals(before)[3:].square().sum()
    torch.testing.assert_close((reconstructed - before).square().sum(), tail_energy)
    torch.testing.assert_close(source.weight, before, rtol=0, atol=0)
    assert sum(p.numel() for p in factor.parameters()) == 3 * (13 + 7)


def test_both_factors_receive_gradients_while_padding_remains_fixed():
    torch.manual_seed(19)
    source = nn.Embedding(13, 7, padding_idx=0)
    with torch.no_grad():
        source.weight[0].fill_(0.2)
    factor = LowRankEmbedding.from_embedding(source, 3)
    expected_pad = source.weight[0].detach().clone()
    factor(torch.tensor([0, 1, 4, 4])).square().sum().backward()
    for parameter in factor.parameters():
        assert parameter.grad is not None and torch.isfinite(parameter.grad).all()
        assert parameter.grad.count_nonzero() > 0
    assert factor.rows.weight.grad[0].count_nonzero() == 0
    with torch.no_grad():
        for parameter in factor.parameters():
            parameter.add_(parameter.grad, alpha=-0.1)
    torch.testing.assert_close(factor(torch.tensor(0)), expected_pad, rtol=0, atol=0)


def test_saved_factors_roundtrip_without_expanding_the_vocabulary(tmp_path):
    factor = LowRankEmbedding.from_embedding(nn.Embedding(100, 9, padding_idx=0), 3)
    path = tmp_path / "factors.pt"
    torch.save(factor.state_dict(), path)
    restored = LowRankEmbedding(100, 9, 3, padding_idx=0)
    restored.load_state_dict(torch.load(path, weights_only=True))
    observed = []
    hook = restored.projection.register_forward_pre_hook(
        lambda module, args: observed.append(tuple(args[0].shape)))
    indices = torch.tensor([[1, 5, 0], [5, 99, 1]])
    torch.testing.assert_close(restored(indices), factor(indices), rtol=0, atol=0)
    hook.remove()
    assert observed == [(2, 3, 3)]  # Project six selected rows, not all 100.


def test_full_rank_modernbert_forward_and_other_weights_are_unchanged():
    torch.set_num_threads(1)
    spec = ModernBertConfig(vocab_size=30, hidden_size=16, intermediate_size=24,
                           num_hidden_layers=2, num_attention_heads=2,
                           global_attn_every_n_layers=2, local_attention=8,
                           max_position_embeddings=64, pad_token_id=0,
                           cls_token_id=1, sep_token_id=2)
    model = EttinOTPModel(EttinConfig(byte_width=8, dropout=0, hf_config=spec.to_dict()),
                          load_pretrained=False).eval().requires_grad_(False)
    batch = {"input_ids": torch.tensor([[1, 5, 2, 0], [1, 2, 0, 0]]),
             "attention_mask": torch.tensor([[1, 1, 1, 0], [1, 1, 0, 0]]).bool(),
             "byte_ids": torch.tensor([[65, 66], [0, 0]]),
             "byte_mask": torch.tensor([[True, True], [False, False]]),
             "byte_to_token": torch.tensor([[1, 1], [0, 0]])}
    with torch.no_grad():
        expected = model.encode(batch)
    untouched = {name: parameter for name, parameter in model.named_parameters()
                 if name != "backbone.embeddings.tok_embeddings.weight"}
    replace_ettin_embedding(model, 16, initialization="exact")
    actual = model.encode(batch)
    torch.testing.assert_close(actual.boundary_logits, expected.boundary_logits, rtol=0, atol=0)
    assert all(dict(model.named_parameters())[name] is value for name, value in untouched.items())
    actual.boundary_logits.square().sum().backward()
    assert model.backbone.get_input_embeddings().projection.weight.grad.count_nonzero() > 0
    assert all(value.grad is None for value in untouched.values())


def test_invalid_rank_and_unsupported_semantics_fail_explicitly():
    source = nn.Embedding(7, 5)
    for rank in (0, 6):
        with pytest.raises(ValueError):
            LowRankEmbedding.from_embedding(source, rank)
    with pytest.raises(ValueError, match="Exact"):
        LowRankEmbedding.from_embedding(source, 3, initialization="exact")
    with pytest.raises(ValueError, match="dense"):
        LowRankEmbedding.from_embedding(nn.Embedding(7, 5, max_norm=1), 3)
    with torch.no_grad():
        source.weight[0, 0] = torch.nan
    with pytest.raises(ValueError, match="finite"):
        LowRankEmbedding.from_embedding(source, 3)
