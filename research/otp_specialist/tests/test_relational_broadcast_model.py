"""CUDA-only synthetic checks for source-derived occurrence communication."""
import pytest
import torch

from otp_specialist.relational_pretrain_model import ScratchModel
from otp_specialist.relational_broadcast_model import (
    BroadcastAttention, BroadcastModel, BroadcastTokenizer, broadcast_delta, other_occurrence_mean,
)


@pytest.fixture(autouse=True)
def cuda_only():
    if not torch.cuda.is_available():
        pytest.skip("CUDA required; no CPU model fallback")
    torch.set_num_threads(1)


def test_occurrence_balanced_means_exclude_all_own_subtokens():
    # Three spellings equal, with2/1/3 BPE pieces. Each occurrence gets ONE vote.
    h = torch.tensor([[[1., 3.], [3., 5.], [8., 10.], [9., 11.], [12., 14.], [15., 17.], [99., 99.]]], device="cuda", requires_grad=True)
    lex = torch.tensor([[1, 1, 1, 1, 1, 1, 0]], device="cuda")
    occ = torch.tensor([[1, 1, 2, 3, 3, 3, 0]], device="cuda")
    mean = other_occurrence_mean(h, lex, occ)
    expected = torch.tensor([[[10., 12.], [10., 12.], [7., 9.], [5., 7.], [5., 7.], [5., 7.], [0., 0.]]], device="cuda")
    torch.testing.assert_close(mean, expected, atol=0, rtol=0)
    mean[0, 0].sum().backward()
    assert torch.count_nonzero(h.grad[0, :2]) == 0
    torch.testing.assert_close(h.grad[0, 2], torch.full((2,), .5, device="cuda"))
    torch.testing.assert_close(h.grad[0, 3:6], torch.full((3, 2), 1 / 6, device="cuda"))
    assert torch.count_nonzero(h.grad[0, 6]) == 0


def test_single_occurrence_padding_and_batch_isolation_are_exact_zero():
    hidden = torch.randn(2, 5, 8, device="cuda", requires_grad=True)
    lex = torch.tensor([[1, 1, 2, 0, 0], [1, 1, 2, 0, 0]], device="cuda")
    occ = torch.tensor([[1, 1, 2, 0, 0], [1, 1, 2, 0, 0]], device="cuda")
    delta = broadcast_delta(hidden, lex, occ)
    assert torch.count_nonzero(delta) == 0
    delta.sum().backward()
    assert torch.count_nonzero(hidden.grad) == 0


def test_unicode_occurrences_and_adjacent_identical_words():
    tokenizer = BroadcastTokenizer.train(["small training corpus"])
    text = "Zéphyr界 Zéphyr界 a\u0301 a\u0301 á 123456 123456 🙂"
    batch = tokenizer.encode_batch([text, ""], device="cuda")
    def group(start, value):
        left, right = batch["metadata"][0].byte_span(start, start + len(value))
        tokens = batch["byte_to_token"][0, left:right].unique()
        return (batch["lexeme_ids"][0, tokens].unique().tolist(), batch["lexeme_occurrence_ids"][0, tokens].unique().tolist(), len(tokens))
    first, second = group(0, "Zéphyr界"), group(text.rindex("Zéphyr界"), "Zéphyr界")
    assert first[0] == second[0] and first[1] != second[1]
    assert first[2] > 1 and second[2] > 1
    accent = group(text.index("a\u0301"), "a\u0301")
    again = group(text.rindex("a\u0301"), "a\u0301")
    assert accent[0] == again[0] and accent[1] != again[1]
    assert accent[0] != group(text.index("á"), "á")[0]
    assert batch["lexeme_occurrence_ids"][1].count_nonzero() == 0
    assert batch["lexeme_occurrence_ids"][~batch["source_token_mask"]].count_nonzero() == 0


def test_disabled_model_exact_raw_state_and_outputs():
    torch.manual_seed(17)
    raw = ScratchModel().cuda().eval()
    torch.manual_seed(17)
    routed = BroadcastModel(broadcast_enabled=False).cuda().eval()
    assert set(raw.state_dict()) == set(routed.state_dict())
    assert sum(p.numel() for p in routed.parameters()) == 2330577
    assert all(torch.equal(v, routed.state_dict()[k]) for k, v in raw.state_dict().items())
    assert [i for i, layer in enumerate(routed.backbone.layers) if isinstance(layer.attn, BroadcastAttention)] == [1, 4]
    tokenizer = BroadcastTokenizer.train(["Alpha current 123456. Alpha old 654321."])
    batch = tokenizer.encode_batch(["Alpha current 123456. Alpha old 654321.", ""], device="cuda")
    with torch.no_grad():
        left, right = raw.encode(batch), routed.encode(batch)
        for field in ("boundary_logits", "semantic_features", "byte_features"):
            torch.testing.assert_close(getattr(left, field), getattr(right, field), atol=0, rtol=0)
        starts = torch.tensor([[14], [0]], device="cuda")
        mask = torch.tensor([[True], [False]], device="cuda")
        a, b = raw.classify(left, starts, starts + 6, mask), routed.classify(right, starts, starts + 6, mask)
        for key in a:
            torch.testing.assert_close(a[key], b[key], atol=0, rtol=0)


def test_attention_mask_unchanged_broadcast_crosses_local_window():
    raw = ScratchModel().cuda().eval().backbone.layers[1].attn
    routed = BroadcastAttention(raw).cuda().eval()
    hidden = torch.randn(1, 140, 128, device="cuda")
    positions = (torch.ones(1, 140, 32, device="cuda"), torch.zeros(1, 140, 32, device="cuda"))
    allowed = (torch.arange(140, device="cuda")[:, None] - torch.arange(140, device="cuda")[None, :]).abs() <= 64
    mask = torch.zeros(1, 1, 140, 140, device="cuda").masked_fill(~allowed[None, None], -torch.inf)
    saved = mask.clone()
    lex = torch.zeros(1, 140, dtype=torch.long, device="cuda"); lex[0, [0, 139]] = 1
    occ = torch.zeros_like(lex); occ[0, 0], occ[0, 139] = 1, 2
    with torch.no_grad():
        plain = raw(hidden, positions, mask)[0]
        actual = routed(hidden, positions, mask, broadcast_lexemes=lex, broadcast_occurrences=occ)[0]
        expected = plain + broadcast_delta(hidden, lex, occ)
    torch.testing.assert_close(actual, expected, atol=0, rtol=0)
    torch.testing.assert_close(actual[:, 1:139], plain[:, 1:139], atol=0, rtol=0)
    assert not torch.equal(actual[:, 0], plain[:, 0])
    assert torch.equal(mask, saved)


def test_enabled_full_backward_and_saved_state_reload(tmp_path):
    torch.manual_seed(19)
    model = BroadcastModel().cuda().train()
    tokenizer = BroadcastTokenizer.train(["Alpha code 123456. Alpha remains current."])
    batch = tokenizer.encode_batch(["Alpha code 123456. Alpha remains current."], device="cuda")
    features = model.encode(batch)
    starts = torch.tensor([[11]], device="cuda")
    heads = model.classify(features, starts, starts + 6)
    (features.boundary_logits.square().mean() + heads["status_logits"].square().mean()).backward()
    for parameter in (model.backbone.get_input_embeddings().weight, model.backbone.layers[1].attn.Wqkv.weight,
                      model.backbone.layers[4].attn.Wo.weight, model.status.weight):
        assert parameter.grad is not None and torch.isfinite(parameter.grad).all() and parameter.grad.abs().sum() > 0
    path = tmp_path / "state.pt"
    torch.save(model.state_dict(), path)
    restored = BroadcastModel().cuda().eval()
    restored.load_state_dict(torch.load(path, map_location="cuda", weights_only=True), strict=True)
    with torch.no_grad():
        a, b = model.eval().encode(batch), restored.encode(batch)
        torch.testing.assert_close(a.boundary_logits, b.boundary_logits, atol=0, rtol=0)
