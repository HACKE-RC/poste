"""Synthetic scratch initialization, source alignment, gradients, and reload."""

from dataclasses import replace

import pytest
import torch
from torch import nn
from torch.nn import functional as F

from otp_specialist.model import EncodedFeatures
from otp_specialist.relational_pretrain_model import (
    EMPTY, MASK, PAD, ScratchConfig, ScratchModel, ScratchTokenizer,
    load_checkpoint, save_checkpoint,
)


@pytest.fixture
def tokenizer():
    return ScratchTokenizer.train(["Request alpha code 007. Old request beta code 007.",
                                   "Valid current rejected unknown 🙂 碼 Ελληνικά ١٢٣٤."])


def test_reserved_ids_preserve_all_source_bytes_and_empty(tokenizer, tmp_path):
    texts = ["  🙂 碼 007-４２\t [PAD] [MASK] [EMPTY]  ", "", "\x00!"]
    batch = tokenizer.encode_batch(texts)
    assert tokenizer.vocab_size == 8192
    for i, text in enumerate(texts):
        encoded = tokenizer.encode(text)
        assert tokenizer.decode(encoded.input_ids) == text
        assert bytes(batch["byte_ids"][i, batch["byte_mask"][i]].tolist()) == text.encode()
        if text:
            assert min(encoded.input_ids) >= 3
            mapping = batch["byte_to_token"][i, batch["byte_mask"][i]]
            assert batch["source_token_mask"][i, mapping].all()
            for position, token in enumerate(mapping):
                assert batch["token_byte_starts"][i, token] <= position < batch["token_byte_ends"][i, token]
        else:
            assert encoded.input_ids == (EMPTY,)
            assert batch["attention_mask"][i].sum() == 1
            assert not batch["source_token_mask"][i].any()
            assert not batch["byte_mask"][i].any()
    assert batch["input_ids"][~batch["attention_mask"]].eq(PAD).all()
    corruption = batch["input_ids"].clone()
    corruption[0, 0] = MASK
    assert batch["input_ids"][0, 0] != MASK
    with pytest.raises(ValueError, match="Reserved"):
        tokenizer.decode([MASK])
    tokenizer.save(tmp_path)
    restored = ScratchTokenizer.load(tmp_path)
    assert restored.encode(texts[0]) == tokenizer.encode(texts[0])


def test_scratch_architecture_parameter_count_and_no_hub(monkeypatch):
    torch.set_num_threads(1)
    def forbidden(*args, **kwargs):
        raise AssertionError("Scratch initialization attempted to load pretrained weights")
    monkeypatch.setattr("otp_specialist.pretrained.AutoModel.from_pretrained", forbidden)
    model = ScratchModel()
    assert sum(p.numel() for p in model.backbone.parameters()) == 2254464
    assert sum(p.numel() for p in model.parameters()) == 2330577
    assert sum(isinstance(m, nn.RMSNorm) for m in model.backbone.modules()) == 13
    assert not any(isinstance(m, nn.LayerNorm) for m in model.backbone.modules())
    assert isinstance(model.backbone.layers[0].attn_norm, nn.Identity)
    probe = torch.linspace(-4, 4, 17)
    torch.testing.assert_close(model.backbone.layers[0].mlp.act(probe), F.silu(probe))
    assert model.backbone.layers[0].mlp.Wi.out_features == 704
    assert model.backbone.config.layer_types == ["full_attention", "sliding_attention", "sliding_attention"] * 2
    assert model.backbone.get_input_embeddings().padding_idx == PAD
    with pytest.raises(ValueError, match="contract"):
        replace(ScratchConfig(), normalization="layernorm")


def test_unique_token_pooling_unicode_and_repeated_occurrences(tokenizer):
    torch.set_num_threads(1)
    text = "🙂 alpha 007; beta 007!"
    batch = tokenizer.encode_batch([text])
    n = batch["input_ids"].shape[1]
    raw = torch.arange(n * 128, dtype=torch.float32).reshape(1, n, 128)
    features = EncodedFeatures(None, None, raw, None, batch["byte_mask"], batch["attention_mask"])
    spans = [(0, 1), (text.index("007"), text.index("007") + 3),
             (text.rindex("007"), text.rindex("007") + 3)]
    byte_spans = [batch["metadata"][0].byte_span(*p) for p in spans]
    starts, ends = (torch.tensor([[p[j] for p in byte_spans]]) for j in (0, 1))
    model = ScratchModel()
    pooled = model.pool_source_spans(features, batch, starts, ends, torch.ones_like(starts, dtype=torch.bool))
    for i, (start, end) in enumerate(byte_spans):
        tokens = batch["byte_to_token"][0, start:end].unique()
        torch.testing.assert_close(pooled[0, i], raw[0, tokens].mean(0))
    assert not torch.equal(pooled[0, 1], pooled[0, 2])
    with pytest.raises(ValueError, match="Invalid real"):
        model.pool_source_spans(features, batch, starts, ends + 1000, torch.ones_like(starts, dtype=torch.bool))


def test_one_shared_forward_backward_copy_and_link_masks(tokenizer):
    torch.set_num_threads(1)
    torch.manual_seed(17)
    model = ScratchModel().train()
    texts = ["Request alpha code 007. Old request beta code 007.", ""]
    batch = tokenizer.encode_batch(texts)
    features = model.encode(batch)
    assert features.semantic_features.shape[-1] == 128
    assert features.byte_features.shape[-1] == 64
    assert features.byte_features[1].count_nonzero() == 0
    assert features.semantic_features[~batch["attention_mask"]].count_nonzero() == 0
    p1, p2 = texts[0].index("007"), texts[0].rindex("007")
    starts, ends = torch.tensor([[p1, p2], [0, 0]]), torch.tensor([[p1 + 3, p2 + 3], [0, 0]])
    mask = torch.tensor([[True, True], [False, False]])
    output = model.classify(features, starts, ends, mask)
    relations = model.relations(features, batch, starts, ends, mask, starts[:, :1], ends[:, :1], mask[:, :1])
    assert relations["link_logits"].shape == (2, 1, 3)
    assert relations["link_mask"][0].all()
    assert not relations["link_mask"][1].any()
    # Independent links allow two supported targets. No exactly-one softmax.
    link_loss = F.binary_cross_entropy_with_logits(relations["link_logits"][0, 0], torch.tensor([1., 1., 0.]))
    loss = output["purpose_logits"][0].square().mean() + features.boundary_logits[0].square().mean() + link_loss
    loss.backward()
    for p in (model.backbone.get_input_embeddings().weight, model.event_query.weight,
              model.issuance_key.weight, model.none_link.weight, model.boundaries.weight):
        assert p.grad is not None and torch.isfinite(p.grad).all() and p.grad.abs().sum() > 0
    assert model.backbone.get_input_embeddings().weight.grad[PAD].count_nonzero() == 0
    with torch.no_grad():
        # Auxiliary relation calls never alter the product decisions.
        repeated = model.classify(features, starts, ends, mask)
        torch.testing.assert_close(repeated["purpose_logits"], output["purpose_logits"], atol=0, rtol=0)


def test_none_only_empty_graph_and_context_guard(tokenizer):
    torch.set_num_threads(1)
    model = ScratchModel().eval()
    batch = tokenizer.encode_batch(["unknown event", ""])
    features = model.encode(batch)
    empty = torch.zeros((2, 0), dtype=torch.long)
    starts, ends = torch.tensor([[0], [0]]), torch.tensor([[7], [0]])
    mask = torch.tensor([[True], [False]])
    result = model.relations(features, batch, empty, empty, empty.bool(), starts, ends, mask)
    assert result["link_logits"].shape == (2, 1, 1)
    assert result["link_mask"].tolist() == [[[True]], [[False]]]
    no_events = model.relations(features, batch, empty, empty, empty.bool(), empty, empty, empty.bool())
    assert no_events["link_logits"].shape == (2, 0, 1)
    long_batch = {**batch, "input_ids": torch.zeros((2, 257), dtype=torch.long),
                  "attention_mask": torch.ones((2, 257), dtype=torch.bool)}
    with pytest.raises(ValueError, match="max positions"):
        model.encode(long_batch)


def test_checkpoint_rebuilds_rms_and_binds_reserved_tokenizer(tokenizer, tmp_path):
    torch.set_num_threads(1)
    torch.manual_seed(17)
    model = ScratchModel().eval()
    batch = tokenizer.encode_batch(["🙂 code 007", ""])
    with torch.no_grad():
        before = model.encode(batch)
    directory = tmp_path / "checkpoint"
    save_checkpoint(directory, model, tokenizer, metadata={"synthetic_test": True})
    restored, saved_tokenizer, saved = load_checkpoint(directory)
    assert saved["metadata"] == {"synthetic_test": True}
    assert sum(isinstance(m, nn.RMSNorm) for m in restored.backbone.modules()) == 13
    with torch.no_grad():
        after = restored.encode(saved_tokenizer.encode_batch(["🙂 code 007", ""]))
    torch.testing.assert_close(after.semantic_features, before.semantic_features, rtol=0, atol=0)
    torch.testing.assert_close(after.boundary_logits, before.boundary_logits, rtol=0, atol=0)
    with pytest.raises(FileExistsError):
        save_checkpoint(directory, model, tokenizer)
    with (directory / "tokenizer" / "reserved.json").open("a") as stream:
        stream.write(" ")
    with pytest.raises(ValueError, match="hash changed"):
        load_checkpoint(directory)
