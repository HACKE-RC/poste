"""Pure schedule/saved-output checks; no CPU or GPU model forwards."""
from types import SimpleNamespace

import pytest
import torch

from otp_specialist.joint_graph_evaluate import failed_diagnostic, inspect_graph, summarize_diagnostics, swap_summary
from otp_specialist.joint_graph_train import backbone_matches, lr_scale


def test_registered_warmup_and_decay():
    assert lr_scale(1) == .01
    assert lr_scale(100) == 1
    assert lr_scale(550) == .5
    assert lr_scale(1000) == 0
    with pytest.raises(ValueError):
        lr_scale(0)


def test_pretrained_prefix_and_changed_tensor_rejection():
    value = torch.tensor([1., 2.])
    backbone = SimpleNamespace(state_dict=lambda: {"a": value}, parameters=lambda: [value])
    model = SimpleNamespace(backbone=backbone)
    assert backbone_matches(model, {"model.a": value.clone(), "decoder.weight": value})["exact"]
    with pytest.raises(ValueError, match="differs"):
        backbone_matches(model, {"model.a": value + 1})


def _programs():
    return [{"id": state, "root_program_id": "r", "counterfactual_kind": kind,
             "views": [{"id": state + ":" + view, "view": view} for view in ("original", "renamed")]}
            for state, kind in (("a", "base"), ("b", "event_target_swap"))]


def _record(identifier, status="current"):
    return {"id": identifier, "error": None, "oracle_error": None,
            "candidates": [{"occurrence_id": "c", "gold_status": status, "gold_purpose": "auth",
                            "actual_status": status, "actual_purpose": "auth", "oracle_status": status,
                            "oracle_status_gold_edges": status, "oracle_purpose": "auth"}],
            "evidence": [], "nodes": {}, "links": {}, "oracle_links": {}}


def test_swap_requires_both_states_and_preserves_missing_and_error_denominators():
    programs = _programs()
    records = [_record(v["id"], "old" if p["id"] == "b" else "current") for p in programs for v in p["views"]]
    assert swap_summary(programs, records)["correct"] == 2
    records[2]["candidates"][0]["actual_status"] = None
    assert swap_summary(programs, records)["correct"] == 1
    records[3]["error"] = "work budget"
    actual = swap_summary(programs, records)
    assert (actual["pairs"], actual["correct"]) == (2, 0)
    assert swap_summary(programs, records, "oracle_status")["correct"] == 2
    assert swap_summary(programs, records[:1])["pairs"] == 2
    assert swap_summary(programs, records[:1])["correct"] == 0
    assert swap_summary(programs, records[2:])["unchanged_status_pairs"] == 0
    summary = summarize_diagnostics(records)
    assert summary["errors"] == 1 and summary["oracle_errors"] == 0
    assert summary["actual_scored_gold_candidates"] == 3
    assert summary["oracle_scored_gold_candidates"] == 4


def test_same_forward_oracle_does_not_repair_missing_actual_code():
    outputs = {"span_logits": torch.full((2, 7, 7), -10.),
               "purpose_logits": torch.full((7, 7, 7), -10.),
               "evidence_status_logits": torch.full((4, 7, 7), -10.),
               "endpoint_logits": torch.full((4, 2, 7, 7), -10.)}
    outputs["purpose_logits"][0, 1, 1] = 10
    outputs["evidence_status_logits"][0, 3, 4] = 10
    outputs["endpoint_logits"][0, 0, 1, 3] = 10
    outputs["endpoint_logits"][0, 1, 1, 4] = 10
    code = {"id": "code", "occurrence_id": "c", "start": 1, "end": 2,
            "token_start": 1, "token_end": 1, "purpose": "auth", "status": "current"}
    evidence = {"id": "e", "token_start": 3, "token_end": 4, "status": "current"}
    gold = {"id": "row", "source_sha256": "x", "codes": [code], "referents": [], "evidence": [evidence],
            "edges": [{"type": "code_evidence", "source": "code", "target": "e"}]}
    prediction = {"proposals": [], "graph": {"codes": [], "referents": [], "evidence": [], "links": [[], [], [], []]},
                  "error": "work guard"}
    result = inspect_graph(outputs, prediction, gold)
    assert result["candidates"][0]["actual_status"] is None
    assert result["candidates"][0]["oracle_status"] == "current"
    assert result["oracle_error"] is None and result["error"] == "work guard"
    assert result["oracle_links"]["code_evidence"] == {"predicted": 1, "gold": 1, "correct": 1}
    failed = failed_diagnostic(gold, "oracle bug", {"proposals": [{"start": 1, "end": 2, "purpose": "auth", "status": "current"}], "error": None})
    assert failed["error"] is None and failed["oracle_error"] == "oracle bug"
    assert failed["candidates"][0]["actual_status"] == "current"
    summary = summarize_diagnostics([result, failed])
    assert summary["errors"] == 1 and summary["oracle_errors"] == 1
    assert summary["nodes"]["codes"]["gold"] == 2
    assert summary["nodes"]["codes"]["unscored_gold"] == 2
    assert summary["oracle_links"]["code_evidence"]["gold"] == 2
    assert summary["oracle_links"]["code_evidence"]["unscored_gold"] == 1
