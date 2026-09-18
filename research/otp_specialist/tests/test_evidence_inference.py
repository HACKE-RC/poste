from types import SimpleNamespace
from dataclasses import asdict

import pytest
import torch

from otp_specialist.evidence_inference import (
    classify_document, encode_document, prediction_from_cache,
    load_evidence_checkpoint,
)
from otp_specialist.experiment import sha256
from otp_specialist.evidence_model import CandidateEvidenceHead, EvidenceConfig
from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.tokenization import ByteBPETokenizer


def components(text):
    torch.manual_seed(17)
    tokenizer = ByteBPETokenizer.train([text], vocab_size=300)
    backbone = HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=32,
                                         hidden=64, layers=1, dropout=0))
    with torch.no_grad():
        backbone.boundaries.weight.zero_()
        backbone.boundaries.bias.copy_(torch.tensor([12., -12., -12., -12., -12.]))
    return backbone, tokenizer


def test_unicode_global_coverage_occurrences_and_head_gradient(monkeypatch):
    value = "１２A🙂"
    text = "é\t" + value + " first. " + (" distant café evidence " * 12) + value + " current."
    backbone, tokenizer = components(text)
    starts = [text.index(value), text.rindex(value)]
    gold = [{"start": start, "end": start + len(value), "text": value} for start in starts]
    calls = []
    original = backbone.encode
    def counted(inputs):
        calls.append(len(inputs["metadata"]))
        return original(inputs)
    monkeypatch.setattr(backbone, "encode", counted)
    cache = encode_document(backbone, tokenizer, text, gold, max_tokens=24, overlap_tokens=8)
    assert len(cache["windows"]) > 2
    assert sum(calls) == len(cache["windows"])
    assert [span["start"] for span in cache["candidates"]] == starts
    assert torch.equal(cache["value_incidence"][0], cache["value_incidence"][1])
    assert not torch.equal(cache["same_window"][0], cache["same_window"][1])
    assert cache["candidate_features"].shape == (2, 192)
    covered = set()
    for start, end in cache["token_bounds"][cache["token_mask"]].tolist():
        assert 0 <= start < end <= len(text)
        covered.update(range(start, end))
    assert covered == set(range(len(text)))
    positions = cache["token_positions"][cache["token_mask"]]
    assert bool(((positions > 0) & (positions < 1)).all())
    head = CandidateEvidenceHead(EvidenceConfig(width=16, dropout=0))
    outputs = classify_document(head, cache, return_attention=True)
    loss = outputs["eligibility_logits"].square().mean() + outputs["purpose_logits"].square().mean()
    loss.backward()
    assert head.query.weight.grad.abs().sum() > 0
    assert all(parameter.grad is None for parameter in backbone.parameters())
    assert sum(calls) == len(cache["windows"])
    assert torch.allclose(outputs["attention"].sum((-1, -2)), torch.ones((2, 3)))
    # Injected gold is never offered as an inference proposal.
    assert prediction_from_cache(head, cache, "row")["spans"] == []


def test_source_proposals_remain_occurrence_specific_and_use_direct_eligibility(monkeypatch):
    text, value = "Old 12é. New 12é.", "12é"
    backbone, tokenizer = components(text)
    def decoded(logits, metadata, mask):
        results = []
        for source in metadata:
            found, start = [], source.text.find(value)
            while start >= 0:
                found.append(SimpleNamespace(start=start, end=start + len(value), text=value, confidence=.8))
                start = source.text.find(value, start + 1)
            results.append(found)
        return results
    monkeypatch.setattr("otp_specialist.evidence_inference.decode_spans", decoded)
    cache = encode_document(backbone, tokenizer, text)
    head = CandidateEvidenceHead(EvidenceConfig(width=16, dropout=0))
    with torch.no_grad():
        head.eligibility.weight.zero_(); head.eligibility.bias.zero_()
        head.purpose.weight.zero_(); head.purpose.bias.zero_(); head.purpose.bias[3] = 20
    prediction = prediction_from_cache(head, cache, "test")
    assert len(prediction["spans"]) == 2
    assert all(span["score"] == pytest.approx(.4) for span in prediction["spans"])
    assert all(span["purpose"] == "coupon" for span in prediction["spans"])
    assert {span["start"] for span in prediction["spans"]} == {4, 13}


def test_empty_source_and_missing_gold_are_explicit():
    backbone, tokenizer = components("empty training text")
    head = CandidateEvidenceHead(EvidenceConfig(width=16, dropout=0))
    cache = encode_document(backbone, tokenizer, "")
    assert not cache["token_mask"].any()
    assert prediction_from_cache(head, cache, "empty")["spans"] == []
    with pytest.raises(ValueError, match="exact source"):
        encode_document(backbone, tokenizer, "abc", [{"start": 0, "end": 2, "text": "wrong"}])


def test_best_and_final_checkpoint_selection_is_explicit(tmp_path, monkeypatch):
    backbone_dir = tmp_path / "backbone"; backbone_dir.mkdir()
    (backbone_dir / "best.pt").write_bytes(b"frozen")
    monkeypatch.setattr("otp_specialist.evidence_inference.load_checkpoint", lambda *args: (None, None, None))
    config = EvidenceConfig(width=16, dropout=0)
    head = CandidateEvidenceHead(config)
    for name, bias in (("best.pt", 1.), ("last.pt", 2.)):
        with torch.no_grad():
            head.eligibility.bias.fill_(bias)
        torch.save({"head_config": asdict(config), "head_state": head.state_dict(),
                    "backbone_path": str(backbone_dir), "backbone_sha256": sha256(backbone_dir / "best.pt")},
                   tmp_path / name)
    assert float(load_evidence_checkpoint(tmp_path)[2].eligibility.bias.detach()[0]) == 1.
    assert float(load_evidence_checkpoint(tmp_path, checkpoint_file="last.pt")[2].eligibility.bias.detach()[0]) == 2.
    with pytest.raises(ValueError, match="explicitly"):
        load_evidence_checkpoint(tmp_path, checkpoint_file="../best.pt")
