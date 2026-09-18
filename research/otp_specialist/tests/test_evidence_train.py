import json

import pytest
import torch

from otp_specialist.evidence_inference import encode_document, prediction_from_cache
from otp_specialist.evidence_model import CandidateEvidenceHead, EvidenceConfig
from otp_specialist.evidence_train import load_examples, prepare_cache, read_cache, training_loss
from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.tokenization import ByteBPETokenizer


def example():
    text = "Your sign-in code is 12é. The code is revoked."
    start = text.index("12é")
    span = {"start": start, "end": start + 3, "text": "12é", "purpose": "auth", "status": "old", "eligible": False}
    row = dict(id="row", scene_id="scene", family="trainphrase", split="train", variant="base",
               subject="", body=text, html="", text=text, spans=[span], tags=[])
    clause = text.index("The code")
    sidecar = dict(id="row", pair_id="pair", intervention="base", candidate_annotations_complete=True,
                   candidate_keys=["candidate1"], evidence=[{
                       **{key: span[key] for key in ("start", "end", "text")},
                       "support": [{"start": 0, "end": start, "text": text[:start]}],
                       "contradiction": [{"start": clause, "end": len(text), "text": text[clause:]}],
                       "uncertainty": []}])
    return row, sidecar


def cache_for(row):
    tokenizer = ByteBPETokenizer.train([row["text"]], vocab_size=300)
    model = HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=32, hidden=64, layers=1, dropout=0))
    with torch.no_grad():
        model.boundaries.weight.zero_(); model.boundaries.bias.copy_(torch.tensor([12., -12., -12., -12., -12.]))
    return encode_document(model, tokenizer, row["text"], row["spans"])


def test_sidecar_join_and_source_integrity(tmp_path):
    row, sidecar = example()
    base, evidence = tmp_path / "train.jsonl", tmp_path / "train.evidence.jsonl"
    base.write_text(json.dumps(row) + "\n")
    evidence.write_text(json.dumps(sidecar) + "\n")
    assert load_examples(base, evidence, "train") == [(row, sidecar)]
    for changed in ({**sidecar, "id": "wrong"}, {**sidecar, "candidate_keys": []}):
        evidence.write_text(json.dumps(changed) + "\n")
        with pytest.raises(ValueError):
            load_examples(base, evidence, "train")
    sidecar["evidence"][0]["contradiction"][0]["text"] = "fabricated"
    evidence.write_text(json.dumps(sidecar) + "\n")
    with pytest.raises(ValueError, match="exact source"):
        load_examples(base, evidence, "train")


def test_global_targets_rationale_gradient_and_empty_slot_handling():
    row, sidecar = example(); cache = cache_for(row)
    head = CandidateEvidenceHead(EvidenceConfig(width=16, dropout=0))
    loss, diagnostics = training_loss(head, cache, row, sidecar)
    assert diagnostics["gold_candidates"] == diagnostics["binary_candidates"] == 1
    assert diagnostics["rationale_slots"] == 2
    assert diagnostics["unreachable_rationale_slots"] == 0
    loss.backward()
    assert head.eligibility.weight.grad.abs().sum() > 0
    assert head.query.weight.grad.abs().sum() > 0
    blank = {**sidecar, "evidence": []}
    _, diagnostics = training_loss(head, cache, row, blank)
    assert diagnostics["rationale_slots"] == diagnostics["rationale_loss"] == 0


def test_nongold_negatives_require_complete_candidate_annotations():
    row, sidecar = example(); cache = cache_for(row)
    cache["candidates"][0]["gold_index"] = -1
    cache["candidates"][0]["is_proposal"] = True
    row = {**row, "spans": []}
    sidecar = {**sidecar, "candidate_keys": [], "evidence": [], "candidate_annotations_complete": False}
    head = CandidateEvidenceHead(EvidenceConfig(width=16, dropout=0))
    _, incomplete = training_loss(head, cache, row, sidecar)
    _, complete = training_loss(head, cache, row, {**sidecar, "candidate_annotations_complete": True})
    assert incomplete["binary_candidates"] == 0
    assert complete["binary_candidates"] == 1
    assert complete["gold_candidates"] == 0


def test_dev_cache_never_receives_gold_and_rejects_mutation(tmp_path, monkeypatch):
    row, sidecar = example(); calls = []
    def fake_encode(backbone, tokenizer, text, gold, **kwargs):
        calls.append(gold)
        return {"source": text, "tensor": torch.ones(1)}
    monkeypatch.setattr("otp_specialist.evidence_train.encode_document", fake_encode)
    directory, manifest = prepare_cache(None, None, [(row, sidecar)], tmp_path, {"split": "dev"},
                                        device="cpu", training=False, window_options={})
    assert calls == [None]
    assert read_cache(directory, manifest["documents"][0])["source"] == row["text"]
    prepare_cache(None, None, [(row, sidecar)], tmp_path, {"split": "dev"},
                  device="cpu", training=False, window_options={})
    assert calls == [None]
    (directory / manifest["documents"][0]["file"]).write_bytes(b"modified")
    with pytest.raises(ValueError, match="integrity"):
        prepare_cache(None, None, [(row, sidecar)], tmp_path, {"split": "dev"},
                      device="cpu", training=False, window_options={})


def test_failed_dev_encoding_remains_a_message_failure(tmp_path, monkeypatch):
    row, sidecar = example()
    def fail(*args, **kwargs):
        raise ValueError("forced window failure")
    monkeypatch.setattr("otp_specialist.evidence_train.encode_document", fail)
    directory, manifest = prepare_cache(None, None, [(row, sidecar)], tmp_path, {"split": "dev"},
                                        device="cpu", training=False, window_options={})
    cache = read_cache(directory, manifest["documents"][0])
    assert prediction_from_cache(None, cache, "row") == {"id": "row", "spans": [], "error": "ValueError"}
