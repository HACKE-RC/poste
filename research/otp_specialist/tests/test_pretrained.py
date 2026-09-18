"""Offline adapter checks plus opt-in public pretrained checkpoint verification."""

import os

import pytest
import torch
from transformers import ModernBertConfig

from otp_specialist.pretrained import (
    ETTIN_REVISION, EttinConfig, EttinOTPModel, EttinTokenizer, align_source_bytes,
)
from otp_specialist.tokenization import SourceMetadata


def test_overlapping_unicode_offsets_and_deterministic_holes():
    source = SourceMetadata.from_text("  🙂 x ")
    mapping = align_source_bytes(source, [(0, 0), (2, 3), (2, 3), (4, 5), (0, 0)],
                                  [True] * 5)
    assert len(mapping) == len(source.utf8_bytes)
    assert mapping[:6] == (1,) * 6  # Leading holes and all four emoji bytes.
    assert mapping[6] == 1  # Interior hole uses the preceding semantic token.
    assert mapping[7:] == (3, 3)
    assert align_source_bytes(SourceMetadata.from_text("  "), [(0, 0)], [True]) == (0, 0)
    with pytest.raises(ValueError, match="offsets"):
        align_source_bytes(source, [(0, 100)], [True])


def test_offline_model_has_no_scratch_trunk_and_roundtrips():
    torch.set_num_threads(1)
    hf_config = ModernBertConfig(vocab_size=300, hidden_size=32, intermediate_size=48,
                                 num_hidden_layers=2, num_attention_heads=4,
                                 global_attn_every_n_layers=2, local_attention=8,
                                 max_position_embeddings=64, pad_token_id=0,
                                 cls_token_id=1, sep_token_id=2)
    config = EttinConfig(byte_width=16, dropout=0, hf_config=hf_config.to_dict())
    model = EttinOTPModel(config, load_pretrained=False).eval()
    assert not hasattr(model, "blocks") and not hasattr(model, "embedding")
    inputs = {
        "input_ids": torch.tensor([[1, 5, 2, 0]]),
        "attention_mask": torch.tensor([[True, True, True, False]]),
        "byte_ids": torch.tensor([[65, 0]]), "byte_mask": torch.tensor([[True, False]]),
        "byte_to_token": torch.tensor([[1, 0]]),
    }
    features = model.encode(inputs)
    output = model.classify(features, torch.tensor([[0]]), torch.tensor([[1]]))
    assert output["purpose_logits"].shape == (1, 1, 7)
    assert output["status_logits"].shape == (1, 1, 4)
    assert features.byte_features[:, 1].count_nonzero() == 0
    restored = EttinOTPModel(model.config, load_pretrained=False).eval()
    restored.load_state_dict(model.state_dict())
    torch.testing.assert_close(restored.encode(inputs).boundary_logits, features.boundary_logits)


@pytest.mark.skipif(os.environ.get("POSTE_TEST_PRETRAINED") != "1",
                    reason="Opt-in public HF checkpoint test: POSTE_TEST_PRETRAINED=1")
def test_real_checkpoint_tokenizer_and_one_cpu_backward(tmp_path):
    torch.set_num_threads(1)
    tokenizer = EttinTokenizer()
    text = "  碼🙂 007-４２\t [PAD]  "
    batch = tokenizer.encode_batch([text, ""])
    original = tokenizer.tokenizer([text, ""], add_special_tokens=True,
                                    padding=True, truncation=False, return_tensors="pt")
    assert torch.equal(batch["input_ids"], original["input_ids"])
    assert bytes(batch["byte_ids"][0, batch["byte_mask"][0]].tolist()) == text.encode()
    assert batch["metadata"][0].text == text
    assert batch["byte_mask"][1].sum() == 0
    assert all(batch["attention_mask"][0, index] for index in
               batch["byte_to_token"][0, batch["byte_mask"][0]])
    tokenizer.save(tmp_path / "tokenizer")
    restored = EttinTokenizer.load(tmp_path / "tokenizer")
    assert restored.encode(text) == tokenizer.encode(text)
    model = EttinOTPModel(EttinConfig(dropout=0)).train()
    assert model.config.revision == ETTIN_REVISION
    assert model.backbone.config.local_attention == 128
    assert model.backbone.config.global_attn_every_n_layers == 3
    features = model.encode(batch)
    loss = features.boundary_logits[0, :len(text.encode())].square().mean()
    loss.backward()
    grad = model.backbone.get_input_embeddings().weight.grad
    assert grad is not None and torch.isfinite(grad).all() and grad.abs().sum() > 0
