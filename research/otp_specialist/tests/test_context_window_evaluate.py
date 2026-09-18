import json
from types import SimpleNamespace

import pytest

from otp_specialist.context_window_evaluate import (compare_predictions, lengths_for, run, validate_control_pass)
from otp_specialist.evaluation import evaluate_predictions
from otp_specialist.experiment import sha256, write_json, write_rows
from otp_specialist.retained_decoder_evaluate import evaluate_dataset


def row(identifier="one", text="Code α123. Again α123."):
    start = text.index("α123")
    return {"id": identifier, "scene_id": identifier, "family": "test-family", "split": "dev", "variant": "base",
            "subject": "", "body": text, "html": "", "text": text, "tags": [],
            "spans": [{"start": start, "end": start + 4, "text": "α123", "purpose": "auth", "status": "current", "eligible": True}]}


def pred(gold, *, last=False, score=.9):
    start = gold["text"].rindex("α123") if last else gold["text"].index("α123")
    span = {"start": start, "end": start + 4, "text": "α123", "score": score}
    return {"id": gold["id"], "spans": [span], "proposals": [span]}


def control_fixture(tmp_path):
    rows = [row()]; predictions = [pred(rows[0])]
    metrics = evaluate_predictions(rows, predictions)
    target = tmp_path / "unchanged" / "natural-dev"
    write_rows(target.with_suffix(".jsonl"), predictions)
    write_json(target.with_suffix(".metrics.json"), metrics)
    source = {"inference.py": "source"}; metadata = {"selected_rows": 1}; model = {"checkpoint_sha256": "model"}
    campaign = {"runtime_before": source, "runtime_after": source, "frozen_artifacts": {}}
    provenance = {"complete": True, "max_tokens": 512, "overlap_tokens": 64, "threshold": .5, "batch_size": 16,
                  "dataset": metadata, "model": model, "runtime_before": source, "runtime_after": source,
                  "frozen_artifacts": {}, "predictions_sha256": sha256(target.with_suffix(".jsonl")),
                  "metrics_sha256": sha256(target.with_suffix(".metrics.json"))}
    write_json(target.with_suffix(".provenance.json"), provenance)
    item = {"model": "unchanged", "dataset": "natural-dev", "status": "complete", "summary": metrics["summary"],
            "predictions_sha256": provenance["predictions_sha256"], "provenance_sha256": sha256(target.with_suffix(".provenance.json"))}
    return rows, target, campaign, item, metadata, model


def test_control_prediction_metric_and_runtime_are_all_bound(tmp_path):
    rows, target, campaign, item, metadata, model = control_fixture(tmp_path)
    observed, files = validate_control_pass(campaign, item, tmp_path, rows, metadata, model)
    assert observed == [pred(rows[0])] and len(files) == 3
    target.with_suffix(".metrics.json").write_text("{}")
    with pytest.raises(ValueError, match="metadata, metrics"):
        validate_control_pass(campaign, item, tmp_path, rows, metadata, model)


def test_control_provenance_cannot_relabel_a_different_context_policy(tmp_path):
    rows, target, campaign, item, metadata, model = control_fixture(tmp_path)
    path = target.with_suffix(".provenance.json")
    data = json.loads(path.read_text()); data["max_tokens"] = 2048; write_json(path, data)
    item["provenance_sha256"] = sha256(path)
    with pytest.raises(ValueError, match="policy"):
        validate_control_pass(campaign, item, tmp_path, rows, metadata, model)


def test_comparison_distinguishes_occurrence_drift_from_value_action_change():
    rows = [row("short"), row("long")]
    before = [pred(r) for r in rows]
    after = [pred(rows[0], last=True), pred(rows[1], score=.1)]
    result = compare_predictions(rows, before, after, {"short": 512, "long": 513})
    short, long = result["short_le512"], result["long_gt512"]
    assert short["paired"]["action_value_sets_changed"] == 0
    assert short["paired"]["complete_candidate_intervals_changed_messages"] == 1
    assert short["paired"]["complete_candidate_intervals_added"] == short["paired"]["complete_candidate_intervals_removed"] == 1
    assert long["paired"]["reference_only_correct"] == 1
    assert long["paired"]["complete_candidate_intervals_changed_messages"] == 0


def test_missing_prediction_remains_a_failure_and_empty_strata_are_explicit():
    rows = [row()]
    result = compare_predictions(rows, [pred(rows[0])], [], {"one": 12})
    assert result["all"]["changed"]["messages"] == 1
    assert result["all"]["changed"]["failure_messages"] == 1
    assert result["all"]["paired"]["reference_only_correct"] == 1
    assert result["long_gt512"]["changed"]["messages"] == 0
    assert result["long_gt512"]["changed"]["exact_action_accuracy"] is None
    with pytest.raises(ValueError, match="every gold"):
        compare_predictions(rows, [], [], {})


def test_length_gate_uses_actual_special_token_inclusive_encoding():
    class Tokenizer:
        def encode(self, text):
            return SimpleNamespace(input_ids=[1] * (len(text) + 2))
    rows = [{"id": "one", "text": "x" * 2046}]
    assert lengths_for(rows, Tokenizer()) == {"one": 2048}
    rows[0]["text"] += "x"
    with pytest.raises(ValueError, match="feasibility"):
        lengths_for(rows, Tokenizer())


def test_registered_cap_reaches_original_predictor_and_provenance(tmp_path, monkeypatch):
    rows = [row()]
    def predict(model, tokenizer, received, **kwargs):
        assert received == rows and kwargs == {"device": "cpu", "batch_size": 16, "max_tokens": 2048, "overlap_tokens": 64}
        return [pred(rows[0])]
    monkeypatch.setattr("otp_specialist.retained_decoder_evaluate.predict_rows", predict)
    evaluate_dataset(None, None, rows, {"selected_rows": 1}, {"adaptation_steps": 0}, tmp_path / "result", {},
                     device="cpu", max_tokens=2048)
    provenance = json.loads((tmp_path / "result.provenance.json").read_text())
    assert provenance["complete"] and provenance["max_tokens"] == 2048


def test_context_campaign_refuses_overwriting_any_attempt(tmp_path):
    with pytest.raises(ValueError, match="Preserve"):
        run(tmp_path, tmp_path, tmp_path / "unused.json", device="cpu")
