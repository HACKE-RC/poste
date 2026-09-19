"""Synthetic source equality, original-state parity, masks and trainable routing."""

from dataclasses import replace

import pytest
import torch
from torch import nn

from otp_specialist.relational_pretrain_model import ScratchModel, ScratchTokenizer
from otp_specialist.relational_transfer_model import (
    EqualityAttention, EqualityTransferModel, EqualityTokenizer, TransferModel,
    TransferTokenizer, SemanticFeatures, load_checkpoint,
    save_checkpoint, source_lexeme_ids,
)


@pytest.fixture
def tokenizer():
    return EqualityTokenizer.train(["Alpha request current 123456. Beta request old 654321."] * 4)


def identities_for(batch, row, start, end):
    left, right = batch["metadata"][row].byte_span(start, end)
    tokens = batch["byte_to_token"][row, left:right].unique()
    return batch["lexeme_ids"][row, tokens].unique().tolist()


def test_whole_source_lexemes_not_piece_equality_or_gold(tokenizer):
    text = "Zéphyr界 Zéphyr界 Zéphyr別 a\u0301 a\u0301 á Alpha123 Alpha123,🙂 !"
    batch = tokenizer.encode_batch([text, ""])
    first, second = text.index("Zéphyr界"), text.rindex("Zéphyr界")
    assert identities_for(batch, 0, first, first + 7) == identities_for(batch, 0, second, second + 7)
    other = text.index("Zéphyr別")
    assert identities_for(batch, 0, other, other + 7) != identities_for(batch, 0, first, first + 7)
    accent = text.index("a\u0301")
    assert identities_for(batch, 0, accent, accent + 2) == identities_for(batch, 0, text.rindex("a\u0301"), text.rindex("a\u0301") + 2)
    assert identities_for(batch, 0, text.index("á"), text.index("á") + 1) != identities_for(batch, 0, accent, accent + 2)
    alnum = text.index("Alpha123")
    assert len(identities_for(batch, 0, alnum, alnum + 8)) == 1
    assert batch["lexeme_ids"][1].count_nonzero() == 0
    assert batch["lexeme_ids"][~batch["source_token_mask"]].count_nonzero() == 0
    plain = ScratchTokenizer(tokenizer.base).encode_batch([text, ""])
    for key in plain:
        if isinstance(plain[key], torch.Tensor):
            assert torch.equal(plain[key], batch[key])
    assert tokenizer.decode(tokenizer.encode(text).input_ids) == text


def test_pieces_of_distinct_words_and_token_holes(tokenizer):
    batch = tokenizer.encode_batch(["abcdef abcdeg !"])
    assert identities_for(batch, 0, 0, 6) != identities_for(batch, 0, 7, 13)
    # Even if a future tokenizer merges across punctuation/space, do not silently
    # attribute one token to either of two lexemes.
    bad = {**batch, "token_byte_starts": torch.tensor([[0]]),
           "token_byte_ends": torch.tensor([[13]]), "source_token_mask": torch.tensor([[True]])}
    with pytest.raises(ValueError, match="multiple whole lexemes"):
        source_lexeme_ids(bad)


def test_zero_bias_preserves_all_original_weights_and_outputs(tokenizer):
    torch.set_num_threads(1)
    torch.manual_seed(17)
    baseline = ScratchModel().eval()
    torch.manual_seed(17)
    model = EqualityTransferModel().eval()
    extra = set(model.state_dict()) - set(baseline.state_dict())
    assert extra == {f"backbone.layers.{i}.attn.equality_scale" for i in range(6)}
    assert sum(p.numel() for p in model.parameters()) == 2330601
    for key, value in baseline.state_dict().items():
        assert torch.equal(value, model.state_dict()[key])
    batch = tokenizer.encode_batch(["Alpha code 123456. Alpha remains current.", ""])
    with torch.no_grad():
        old, new = baseline.encode(batch), model.encode(batch)
    for key in ("boundary_logits", "byte_features", "semantic_features", "projected_semantic"):
        torch.testing.assert_close(getattr(old, key), getattr(new, key), atol=0, rtol=0)
    assert sum(isinstance(m, nn.RMSNorm) for m in model.backbone.modules()) == 13


def test_attention_bias_respects_local_and_boolean_masks(tokenizer):
    torch.set_num_threads(1)
    attention = EqualityTransferModel().backbone.layers[0].attn.eval()
    assert isinstance(attention, EqualityAttention)
    n, width = 140, 128
    torch.manual_seed(19)
    hidden = torch.randn(1, n, width)
    positions = (torch.ones(1, n, 32), torch.zeros(1, n, 32))
    equality = torch.zeros(1, n, n, dtype=torch.bool)
    equality[0, 0, -1] = True
    local = (torch.arange(n)[:, None] - torch.arange(n)[None, :]).abs() <= 64
    allowed = local[None, None]
    additive = torch.zeros_like(allowed, dtype=torch.float32).masked_fill(~allowed, -torch.inf)
    with torch.no_grad():
        baseline_local = attention(hidden, positions, additive)[0]
        baseline_global = attention(hidden, positions)[0]
        attention.equality_scale.fill_(4)
        changed_local = attention(hidden, positions, additive, lexeme_equal=equality)[0]
        changed_bool = attention(hidden, positions, allowed, lexeme_equal=equality)[0]
        changed_global = attention(hidden, positions, lexeme_equal=equality)[0]
    torch.testing.assert_close(changed_local, baseline_local, atol=0, rtol=0)
    torch.testing.assert_close(changed_bool, changed_local, atol=0, rtol=0)
    assert not torch.allclose(changed_global[0, 0], baseline_global[0, 0])


def test_shared_encoder_gradients_and_disabled_control(tokenizer):
    torch.set_num_threads(1)
    torch.manual_seed(17)
    model = EqualityTransferModel().train()
    batch = tokenizer.encode_batch(["Alpha code 123456. Beta code 654321. Alpha current Beta old."])
    before = {key: value.clone() for key, value in batch.items() if isinstance(value, torch.Tensor)}
    features = model.encode(batch)
    starts = torch.tensor([[11, 29]])
    ends = starts + 6
    heads = model.classify(features, starts, ends, torch.ones_like(starts, dtype=torch.bool))
    (features.boundary_logits.square().mean() + heads["status_logits"].square().mean()).backward()
    for layer in model.backbone.layers:
        grad = layer.attn.equality_scale.grad
        assert grad is not None and torch.isfinite(grad).all() and grad.abs().sum() > 0
    assert model.backbone.get_input_embeddings().weight.grad.abs().sum() > 0
    for key, value in before.items():
        assert torch.equal(value, batch[key])
    model.zero_grad(set_to_none=True)
    model.equality_enabled = False
    model.encode(batch).boundary_logits.square().mean().backward()
    assert all(layer.attn.equality_scale.grad is None for layer in model.backbone.layers)


def test_reload_restores_enabled_flag_and_learned_scales(tokenizer, tmp_path):
    torch.set_num_threads(1)
    model = EqualityTransferModel().eval()
    with torch.no_grad():
        model.backbone.layers[0].attn.equality_scale.fill_(.7)
        before = model.encode(tokenizer.encode_batch(["Alpha Alpha 123456", ""]))
    directory = tmp_path / "model"
    save_checkpoint(directory, model, tokenizer)
    restored, tok, saved = load_checkpoint(directory)
    with torch.no_grad():
        after = restored.encode(tok.encode_batch(["Alpha Alpha 123456", ""]))
    assert saved["equality_enabled"] is True
    torch.testing.assert_close(before.boundary_logits, after.boundary_logits, atol=0, rtol=0)
    with pytest.raises(FileExistsError):
        save_checkpoint(directory, model, tokenizer)
    with (directory / "tokenizer/reserved.json").open("a") as stream:
        stream.write(" ")
    with pytest.raises(ValueError, match="hash changed"):
        load_checkpoint(directory)


@pytest.fixture
def gpu():
    if not torch.cuda.is_available():
        pytest.skip("GPU required; no CPU inference fallback for selected variant")
    torch.set_num_threads(1)
    return "cuda"


def test_gpu_semantic_readout_same_state_boundary_and_no_byte_input(gpu):
    torch.manual_seed(17)
    baseline = ScratchModel().to(gpu).eval()
    model = TransferModel().to(gpu).eval()
    model.load_state_dict(baseline.state_dict(), strict=True)
    assert sum(p.numel() for p in model.parameters()) == 2330577
    assert set(model.state_dict()) == set(baseline.state_dict())
    tokenizer = TransferTokenizer.train(["Alpha code 123456 remains usable."])
    texts = ["🙂 Alpha code 123456 remains usable.", ""]
    batch = tokenizer.encode_batch(texts, device=gpu)
    begin = texts[0].index("123456")
    left, right = batch["metadata"][0].byte_span(begin, begin + 6)
    starts, ends = torch.tensor([[left], [0]], device=gpu), torch.tensor([[right], [0]], device=gpu)
    mask = torch.tensor([[True], [False]], device=gpu)
    with torch.no_grad():
        old, new = baseline.encode(batch), model.encode(batch)
        assert isinstance(new, SemanticFeatures)
        torch.testing.assert_close(old.boundary_logits, new.boundary_logits, atol=0, rtol=0)
        torch.testing.assert_close(old.byte_features, new.byte_features, atol=0, rtol=0)
        out = model.classify(new, starts, ends, mask)
        corrupted = replace(new, byte_features=torch.randn_like(new.byte_features) * 100)
        again = model.classify(corrupted, starts, ends, mask)
        expected = baseline.classify(replace(new, byte_features=new.semantic_byte_features), starts, ends, mask)
    for name in ("purpose_logits", "status_logits"):
        torch.testing.assert_close(out[name], again[name], atol=0, rtol=0)
        torch.testing.assert_close(out[name], expected[name], atol=0, rtol=0)
    assert new.semantic_byte_features[~batch["byte_mask"]].count_nonzero() == 0
    with pytest.raises(ValueError, match="own encoded"):
        model.classify(old, starts, ends, mask)


def test_gpu_semantic_gradient_bypasses_local_bytes_but_reaches_encoder(gpu):
    torch.manual_seed(17)
    model = TransferModel().to(gpu).train()
    tokenizer = TransferTokenizer.train(["Alpha code 123456 remains usable."])
    batch = tokenizer.encode_batch(["Alpha code 123456 remains usable."], device=gpu)
    starts = torch.tensor([[11]], device=gpu)
    features = model.encode(batch)
    heads = model.classify(features, starts, starts + 6)
    (heads["purpose_logits"].square().mean() + heads["status_logits"].square().mean()).backward()
    for parameter in (model.byte_embedding.weight, model.restore.weight, model.byte_norm.weight,
                      model.local[0][0].weight, model.boundaries.weight):
        assert parameter.grad is None
    for parameter in (model.project.weight, model.backbone.get_input_embeddings().weight,
                      model.span_hidden[0].weight, model.purpose.weight, model.status.weight):
        assert parameter.grad is not None and torch.isfinite(parameter.grad).all()
        assert parameter.grad.abs().sum() > 0
    # Boundary supervision still trains the original local byte path.
    model.zero_grad(set_to_none=True)
    model.encode(batch).boundary_logits.square().mean().backward()
    assert model.byte_embedding.weight.grad.abs().sum() > 0
    assert model.restore.weight.grad.abs().sum() > 0


def test_gpu_semantic_checkpoint_roundtrip_and_variant_identity(gpu, tmp_path):
    model = TransferModel().to(gpu).eval()
    tokenizer = TransferTokenizer.train(["Alpha code 123456 remains usable."])
    texts = ["Alpha code 123456 remains usable.", ""]
    batch = tokenizer.encode_batch(texts, device=gpu)
    starts = torch.tensor([[11], [0]], device=gpu)
    ends = torch.tensor([[17], [0]], device=gpu)
    mask = torch.tensor([[True], [False]], device=gpu)
    with torch.no_grad():
        features = model.encode(batch)
        original = model.classify(features, starts, ends, mask)
    directory = tmp_path / "semantic"
    save_checkpoint(directory, model, tokenizer)
    restored, restored_tokenizer, saved = load_checkpoint(directory, device=gpu)
    assert saved["model_kind"] == "relational_scratch_semantic_only_v1"
    assert saved["equality_enabled"] is False
    assert type(restored) is TransferModel
    with torch.no_grad():
        result_features = restored.encode(restored_tokenizer.encode_batch(texts, device=gpu))
        result = restored.classify(result_features, starts, ends, mask)
    torch.testing.assert_close(result_features.boundary_logits, features.boundary_logits, atol=0, rtol=0)
    for name in original:
        torch.testing.assert_close(result[name], original[name], atol=0, rtol=0)
