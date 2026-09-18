from copy import deepcopy

import pytest
import torch

from otp_specialist.evidence_model import CandidateEvidenceHead, EvidenceConfig
from otp_specialist.evidence_train import training_loss
from otp_specialist.rationale_loss import stable_log_attention


def test_training_keeps_candidate_slot_reduction_and_other_losses_fixed(monkeypatch):
    logits = torch.tensor([[0., 0., -2., 1.]], requires_grad=True)
    log_attention = stable_log_attention(logits, torch.ones_like(logits, dtype=torch.bool))
    outputs = {"eligibility_logits": torch.zeros(1, requires_grad=True),
               "purpose_logits": torch.zeros(1, 7, requires_grad=True),
               "status_logits": torch.zeros(1, 4, requires_grad=True),
               "attention": log_attention.exp()[None].expand(1, 3, 1, 4),
               "log_attention": log_attention[None].expand(1, 3, 1, 4)}
    monkeypatch.setattr("otp_specialist.evidence_train.classify_document", lambda *args, **kwargs: outputs)
    cache = {"candidates": [{"gold_index": 0, "start": 0, "end": 1}],
             "token_bounds": torch.tensor([[[0, 1], [1, 2], [2, 3], [3, 4]]]),
             "token_mask": torch.ones(1, 4, dtype=torch.bool)}
    row = {"spans": [{"purpose": "auth", "status": "current", "eligible": True}]}
    sidecar = {"candidate_annotations_complete": True, "evidence": [{"start": 0, "end": 1,
        "support": [{"start": 0, "end": 2}, {"start": 2, "end": 3}], "contradiction": [], "uncertainty": []}]}
    legacy, dl = training_loss(None, cache, row, sidecar)
    union, du = training_loss(None, cache, row, sidecar, rationale_objective="stable_union")
    equal, de = training_loss(None, cache, row, sidecar, rationale_objective="stable_equal_reference")
    torch.testing.assert_close(legacy, union)
    assert dl["rationale_slots"] == du["rationale_slots"] == de["rationale_slots"] == 1
    for key in ("eligibility_loss", "purpose_loss", "status_loss"):
        assert dl[key] == du[key] == de[key]
    torch.testing.assert_close(equal - union, union.new_tensor(.2 * (de["rationale_loss"] - du["rationale_loss"])))
    blank = deepcopy(sidecar); blank["evidence"] = []
    _, missing = training_loss(None, cache, row, blank, rationale_objective="stable_equal_reference")
    assert missing["rationale_slots"] == missing["rationale_loss"] == 0


def test_head_log_attention_is_finite_on_valid_tokens_and_preserves_parameter_count():
    head = CandidateEvidenceHead(EvidenceConfig(source_width=256, candidate_width=256, dropout=0))
    assert sum(p.numel() for p in head.parameters()) == 183960
    mask = torch.tensor([[True, True, False], [False, False, False]])
    memory = head.prepare_memory(torch.randn(2, 3, 256), mask, torch.zeros(2, 3))
    args = (torch.randn(1, 256), memory, torch.tensor([.1]),
            torch.zeros(1, 2, 3, dtype=torch.bool), torch.zeros(1, 2, 3, dtype=torch.bool))
    normal = head(*args)
    extra = head(*args, return_attention=True)
    for key in normal:
        assert torch.equal(normal[key], extra[key])
    torch.testing.assert_close(extra["attention"], extra["log_attention"].exp())
    assert torch.isfinite(extra["log_attention"][..., mask]).all()
    assert torch.equal(extra["log_attention"][..., ~mask].exp(), torch.zeros_like(extra["attention"][..., ~mask]))
    with pytest.raises(ValueError, match="Unknown rationale"):
        training_loss(None, None, None, None, rationale_objective="invented")
