"""Tests for the otpformer pipeline: tokenizer, data, model, decode, train."""

from __future__ import annotations

from pathlib import Path
from typing import cast

import pytest
import torch

from otpformer.data import FAMILIES_BY_SPLIT, generate, load_scenes, make_scene, write_dataset
from otpformer.decode import Candidate, _char_span_for_bytes, action_for
from otpformer.model import Block, ModelConfig, OtpFormer, build_attention_bias
from otpformer.tokenizer import (decode_span, encode_bytes, load_tokenizer,
                                 save_tokenizer, train_tokenizer)
from otpformer.train import (PackedDataset, collate, evaluate, mask_tokens,
                             train_step)


# --- tokenizer -------------------------------------------------------------

def test_tokenizer_roundtrip_arbitrary_unicode(tmp_path: Path) -> None:
    texts = [
        "Your login code is 482913.",
        "Unicode: héllo wörld — 日本語 emoji 🎉 combining e\u0301",
        "Leading zeros 004219 and hyphens 123-456.",
    ]
    tok = train_tokenizer(texts)
    for t in texts + ["Unseen bytes: å∫ç∂ ¥€ £", "\x00\x01 control"]:
        ids, spans = encode_bytes(tok, t)
        assert ids, f"empty encoding for {t!r}"
        raw = t.encode("utf-8")
        # Every token span lies within the source bytes (reversibility).
        for s, e in spans:
            assert 0 <= s < e <= len(raw)
        decoded = decode_span(tok, ids)
        assert decoded == t


def test_tokenizer_save_load(tmp_path: Path) -> None:
    tok = train_tokenizer(["code 123456 test"])
    path = tmp_path / "tok.json"
    save_tokenizer(tok, path)
    tok2 = load_tokenizer(path)
    ids1, _ = encode_bytes(tok, "code 654321")
    ids2, _ = encode_bytes(tok2, "code 654321")
    assert ids1 == ids2


# --- data ------------------------------------------------------------------

def test_family_split_disjoint() -> None:
    splits = list(FAMILIES_BY_SPLIT.values())
    for i in range(len(splits)):
        for j in range(i + 1, len(splits)):
            assert not (set(splits[i]) & set(splits[j]))


def test_scene_spans_match_text() -> None:
    import random
    rng = random.Random(0)
    for split in FAMILIES_BY_SPLIT:
        for i in range(50):
            sc = make_scene(rng, split, i)
            for sp in sc.spans:
                assert sc.text[sp.start:sp.end] == sp.text, (
                    f"span mismatch in {sc.id}: {sc.text[sp.start:sp.end]!r} != {sp.text!r}")
            golds = [s for s in sc.spans if s.purpose == "otp" and s.status == "active"]
            if sc.action == "none":
                assert not golds
            elif sc.action == "copy":
                assert len(golds) == 1
            elif sc.action == "picker":
                assert len(golds) >= 2


def test_dataset_roundtrip(tmp_path: Path) -> None:
    scenes = generate(20, 10, 0, seed=17)
    manifest = write_dataset(scenes, tmp_path)
    assert manifest["splits"]["train"]["scenes"] == 20
    loaded = load_scenes(tmp_path / "train.jsonl")
    assert len(loaded) == 20
    assert loaded[0].text == scenes["train"][0].text
    with pytest.raises(ValueError, match="corrupt scene row"):
        (tmp_path / "bad.jsonl").write_text("{not json}\n")
        load_scenes(tmp_path / "bad.jsonl")


# --- model -----------------------------------------------------------------

def _tiny_cfg() -> ModelConfig:
    return ModelConfig(vocab_size=512, width=64, layers=2, heads=2,
                       geglu_inner=128, local_window=8, global_every=2,
                       max_seq=64, byte_width=32, dropout=0.0)


def test_model_forward_shapes() -> None:
    cfg = _tiny_cfg()
    model = OtpFormer(cfg)
    B, L, Nb = 2, 16, 40
    ids = torch.randint(0, cfg.vocab_size, (B, L))
    bytes_t = torch.randint(0, 256, (B, Nb))
    tbs = torch.zeros(B, L, 2, dtype=torch.long)
    tbs[..., 1] = 2  # each token covers bytes [0,2) -> mid 1
    positions = torch.arange(L).unsqueeze(0).expand(B, -1)
    doc_ids = torch.zeros(B, L, dtype=torch.long)
    bias = build_attention_bias(doc_ids)
    out = model(ids, bytes_t, tbs, positions, bias)
    assert out["start"].shape == (B, Nb)
    assert out["end"].shape == (B, Nb)
    assert out["inside"].shape == (B, Nb)
    assert out["mlm"].shape == (B, L, cfg.vocab_size)
    spans = torch.tensor([[[1, 10], [5, 20]], [[0, 8], [2, 30]]])
    pooled = model.span_features(out["fused"], spans)
    logits = model.span_logits(pooled)
    assert logits["rerank"].shape == (B, 2)
    assert logits["purpose"].shape == (B, 2, 2)
    assert logits["status"].shape == (B, 2, 3)


def test_attention_bias_blocks_cross_document() -> None:
    doc_ids = torch.tensor([[0, 0, 1, 1]])
    bias = build_attention_bias(doc_ids)  # (B, 1, L, L)
    assert bias.shape == (1, 1, 4, 4)
    assert bias[0, 0, 0, 2].item() == float("-inf")
    assert bias[0, 0, 0, 1].item() == 0.0


def test_alternating_attention_layers() -> None:
    cfg = _tiny_cfg()  # global_every=2 -> layer 1 global, layer 0 local
    model = OtpFormer(cfg)
    assert not cast(Block, model.blocks[0]).attn.is_global
    assert cast(Block, model.blocks[1]).attn.is_global


# --- decode ----------------------------------------------------------------

def test_char_span_for_bytes_unicode() -> None:
    text = "héllo"  # é = 2 bytes
    raw = text.encode("utf-8")
    assert _char_span_for_bytes(text, 0, len(raw)) == (0, 5)
    assert _char_span_for_bytes(text, 1, 3) == (1, 2)  # é
    assert _char_span_for_bytes(text, 1, 2) is None    # splits é


def test_action_mapping() -> None:
    def cand(purpose: str, status: str, text: str) -> Candidate:
        return Candidate(0, 1, 0, 1, text, 0.9, 0.9, purpose, status)

    assert action_for([])[0] == "none"
    assert action_for([cand("decoy", "uncertain", "X")])[0] == "none"
    assert action_for([cand("otp", "expired", "1")])[0] == "none"
    assert action_for([cand("otp", "active", "1")])[0] == "copy"
    assert action_for([cand("otp", "active", "1"),
                       cand("otp", "active", "2")])[0] == "picker"


# --- train smoke -----------------------------------------------------------

def test_train_step_and_eval_smoke() -> None:
    torch.manual_seed(0)
    scenes = generate(32, 8, 0, seed=17)
    tok = train_tokenizer([s.text for s in scenes["train"]], vocab_size=512)
    cfg = _tiny_cfg()
    cfg.vocab_size = 512
    model = OtpFormer(cfg)
    ds = PackedDataset(scenes["train"], tok, 128, 2048)
    assert len(ds) > 0
    batch = collate([ds[0], ds[0]], 128, 2048)
    device = torch.device("cpu")
    rng = torch.Generator(device=device)
    rng.manual_seed(0)
    model.to(device)
    losses = train_step(model, batch, 0, cfg, rng, device)
    total = losses["total"]
    total.backward()
    assert torch.isfinite(total)
    metrics = evaluate(model, scenes["dev"][:4], tok, device)
    assert 0.0 <= metrics["exact_action_accuracy"] <= 1.0
    assert metrics["n"] == 4


def test_mask_tokens_rate_and_labels() -> None:
    ids = torch.arange(100).unsqueeze(0)
    doc_ids = torch.zeros_like(ids)
    rng = torch.Generator().manual_seed(0)
    out, labels = mask_tokens(ids, doc_ids, 0, 512, rng)
    masked = labels[0] >= 0
    rate = masked.float().mean().item()
    assert 0.15 < rate < 0.45
    assert (labels[0][~masked] == -100).all()
