"""Pure schedules, checkpoint-tensor joins, and saved prediction diagnostics."""
from copy import deepcopy

import pytest
import torch

from otp_specialist.semantic_otp_transfer import diagnostics, digest_state, evaluate, lr_scale, one_epoch_order, transfer_backbone


def test_one_epoch_visits_every_source_exactly_once_and_matches_between_arms():
    order = one_epoch_order(80000, 32, 239)
    assert len(order) == len(set(order)) == 80000
    assert sorted(order) == list(range(80000))
    assert order == one_epoch_order(80000, 32, 239)
    assert len(order) // 32 == 2500
    with pytest.raises(ValueError): one_epoch_order(17, 8, 239)


def test_lr_has_fixed_warmup_and_final_zero_no_extra_step():
    assert lr_scale(1, 2500, 125) == 1 / 125
    assert lr_scale(125, 2500, 125) == 1
    assert lr_scale(2500, 2500, 125) == 0
    assert 0 < lr_scale(2499, 2500, 125) < lr_scale(1000, 2500, 125) < 1
    with pytest.raises(ValueError): lr_scale(2501, 2500, 125)


def fixture():
    template = {"backbone.layer": torch.zeros(2, 3), "purpose.weight": torch.tensor([3., 7.]),
                "boundaries.weight": torch.tensor([11.])}
    checkpoint = {"model_kind": "semantic_nli_v1", "head_config": {"alignment": "softmax"},
                  "label_order": ["entailment", "neutral", "contradiction"],
                  "model_state": {"backbone.layer": torch.ones(2, 3), "verifier.weight": torch.tensor([999.]),
                                  "purpose.weight": torch.tensor([-9., -9.])}}
    return template, checkpoint


def test_only_backbone_transfers_task_heads_are_exact_and_verifier_excluded():
    template, saved = fixture()
    combined = transfer_backbone(saved, template, alignment="softmax")
    assert set(combined) == set(template)
    assert torch.equal(combined["backbone.layer"], torch.ones(2, 3))
    assert torch.equal(combined["purpose.weight"], template["purpose.weight"])
    assert torch.equal(combined["boundaries.weight"], template["boundaries.weight"])
    assert torch.equal(template["backbone.layer"], torch.zeros(2, 3))
    assert digest_state({k:v for k,v in combined.items() if not k.startswith("backbone.")}) == digest_state(
        {k:v for k,v in template.items() if not k.startswith("backbone.")})


@pytest.mark.parametrize("change", ["labels", "alignment", "missing", "shape", "dtype", "nan"])
def test_checkpoint_join_fails_closed(change):
    template, saved = fixture()
    if change == "labels": saved["label_order"] = ["neutral", "contradiction", "entailment"]
    if change == "alignment": saved["head_config"]["alignment"] = "uniform"
    if change == "missing": del saved["model_state"]["backbone.layer"]
    if change == "shape": saved["model_state"]["backbone.layer"] = torch.ones(2)
    if change == "dtype": saved["model_state"]["backbone.layer"] = torch.ones(2, 3, dtype=torch.float64)
    if change == "nan": saved["model_state"]["backbone.layer"][0, 0] = float("nan")
    with pytest.raises(ValueError): transfer_backbone(saved, template, alignment="softmax")


def test_missing_failed_and_repeated_literal_occurrences_stay_in_diagnostics():
    spans = [{"start": 0, "end": 3, "text": "123", "purpose": "auth", "status": "old", "eligible": False},
             {"start": 4, "end": 7, "text": "123", "purpose": "auth", "status": "current", "eligible": True}]
    rows = [{"id": "a", "text": "123 123", "spans": spans}, {"id": "b", "text": "123 123", "spans": spans}]
    predictions = [{"id": "a", "proposals": [deepcopy(spans[1])]}]
    result = diagnostics(rows, predictions)
    assert result["groups"]["all"] == {"attempted": 4, "scored": 2, "recovered": 1, "purpose_correct": 1, "status_correct": 1}
    assert result["groups"]["status:old"]["recovered"] == 0
    assert result["groups"]["shape:digits3"]["attempted"] == 4
    predictions[0]["error"] = "window failure"
    result = diagnostics(rows, predictions)
    assert result["groups"]["all"]["scored"] == result["groups"]["all"]["recovered"] == 0


def test_evaluation_strips_all_gold_fields_and_retains_window_failure(monkeypatch, tmp_path):
    from otp_specialist import semantic_otp_transfer as module
    spans = [{"start": 0, "end": 3, "text": "123", "purpose": "auth", "status": "current", "eligible": True}]
    rows = [{"id": "positive", "text": "123" + " unchanged" * 2000, "spans": spans, "gold_alias": "NEVER INPUT"},
            {"id": "empty", "text": "Nothing", "spans": [], "targets": "NEVER INPUT"}]
    calls = []
    def source_api(model, tokenizer, actual, device, batch_size, max_tokens, overlap):
        calls.append(actual)
        assert device == "cuda" and (max_tokens, overlap) == (512, 64)
        assert actual == [{"id": row["id"], "text": row["text"]} for row in rows]
        return [{"id": "positive", "spans": [{**spans[0], "score": .9}], "proposals": [{**spans[0], "score": .9}]},
                {"id": "empty", "spans": [], "error": "window failure"}]
    monkeypatch.setattr(module, "predict_rows", source_api)
    report = evaluate(None, None, rows, tmp_path, "fixture", {"batch_size": 16, "max_tokens": 512, "overlap_tokens": 64})
    assert len(calls) == 1
    assert report["messages"] == 2 and report["correct_actions"] == 1
    assert report["failure_messages"] == 1


def test_prediction_cardinality_error_marks_all_attempted_rows(monkeypatch, tmp_path):
    from otp_specialist import semantic_otp_transfer as module
    rows = [{"id": "a", "text": "nothing", "spans": []}, {"id": "b", "text": "other", "spans": []}]
    monkeypatch.setattr(module, "predict_rows", lambda *args: [])
    report = evaluate(None, None, rows, tmp_path, "fixture", {"batch_size": 16, "max_tokens": 512, "overlap_tokens": 64})
    assert report["messages"] == report["failure_messages"] == 2
    assert report["correct_actions"] == 0
