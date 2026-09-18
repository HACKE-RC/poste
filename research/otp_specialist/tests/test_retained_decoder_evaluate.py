import json
from pathlib import Path

import pytest
import torch

from otp_specialist.experiment import sha256, write_rows
from otp_specialist.retained_decoder_evaluate import accounting, capture_checkpoint, capture_dataset, evaluate_dataset, seed_checkpoint_directory, validate_training_recipe


def gold(identifier="one", code="1234"):
    text = f"Your code is {code}."
    start = text.index(code)
    return {"id": identifier, "scene_id": identifier, "family": "dev-family", "split": "dev", "variant": "base",
            "subject": "", "body": text, "html": "", "text": text, "tags": [],
            "spans": [{"start": start, "end": start + len(code), "text": code,
                       "purpose": "auth", "status": "current", "eligible": True}]}


def test_registered_seed_path_already_includes_checkpoint_filename(tmp_path):
    assert seed_checkpoint_directory(tmp_path, "runs/seed/best.pt") == tmp_path / "runs/seed"
    with pytest.raises(ValueError, match="exact best.pt"):
        seed_checkpoint_directory(tmp_path, "runs/seed")


def prediction(row):
    return {"id": row["id"], "spans": [{**row["spans"][0], "score": .9}]}


def test_development_slice_binds_full_file_and_exact_order(tmp_path):
    path = tmp_path / "dev.jsonl"
    rows = [gold(str(i)) for i in range(3)]; write_rows(path, rows)
    selected, record = capture_dataset(path, sha256(path), 3, 2)
    assert selected == rows[:2] and record["source_rows"] == 3 and record["selected_rows"] == 2
    assert record["ordered_ids_sha256"] and record["selected_rows_sha256"]
    with pytest.raises(ValueError, match="count"):
        capture_dataset(path, sha256(path), 2, 2)
    old_hash = sha256(path); write_rows(path, list(reversed(rows)))
    with pytest.raises(ValueError, match="hash"):
        capture_dataset(path, old_hash, 3, 2)
    rows[0]["split"] = "test"; write_rows(path, rows)
    with pytest.raises(ValueError, match="development"):
        capture_dataset(path, sha256(path), 3, 2)


def test_adaptation_steps_are_not_inherited_seed_step_and_tokenizer_is_bound(tmp_path):
    (tmp_path / "tokenizer.json").write_text("{}")
    checkpoint = {"step": 7500, "tokenizer_files": {"tokenizer.json": sha256(tmp_path / "tokenizer.json")},
                  "retained_decoder_adaptation": {"arm": "old_auxiliary_control", "steps": 250,
                                                   "parent_sha256": "parent", "config_sha256": "config"}}
    path = tmp_path / "best.pt"; torch.save(checkpoint, path)
    record = capture_checkpoint(tmp_path, sha256(path), arm="old_auxiliary_control", parent_sha="parent", config_sha="config")
    assert record["adaptation_steps"] == 250 and record["upstream_training_step"] == 7500
    with pytest.raises(ValueError, match="metadata"):
        capture_checkpoint(tmp_path, sha256(path), arm="audited_teacher_auxiliary", parent_sha="parent", config_sha="config")
    (tmp_path / "tokenizer.json").write_text("changed")
    with pytest.raises(ValueError, match="artifact changed"):
        capture_checkpoint(tmp_path, sha256(path), arm="old_auxiliary_control", parent_sha="parent", config_sha="config")


def fixture(tmp_path):
    rows = [gold("one"), gold("two", "α567")]
    path = tmp_path / "input.jsonl"; write_rows(path, rows)
    selected, metadata = capture_dataset(path, sha256(path), 2, 2)
    return selected, metadata, {str(path): sha256(path)}


def test_original_inference_arguments_and_worker_failures_stay_in_denominator(tmp_path, monkeypatch):
    rows, dataset, files = fixture(tmp_path)
    def predict(model, tokenizer, received, **kwargs):
        assert received == rows
        assert kwargs == {"device": "cpu", "batch_size": 16, "max_tokens": 512, "overlap_tokens": 64}
        return [prediction(rows[0]), {"id": "two", "spans": [], "error": "RuntimeError"}]
    monkeypatch.setattr("otp_specialist.retained_decoder_evaluate.predict_rows", predict)
    target = tmp_path / "result"
    result = evaluate_dataset(None, None, rows, dataset, {"adaptation_steps": 250}, target, files, device="cpu")
    assert result["accounting"]["complete"]
    assert result["summary"]["messages"] == 2 and result["summary"]["failure_messages"] == 1
    assert result["summary"]["correct_actions"] == 1
    assert json.loads(target.with_suffix(".provenance.json").read_text())["complete"]
    with pytest.raises(ValueError, match="Preserve"):
        evaluate_dataset(None, None, rows, dataset, {"adaptation_steps": 250}, target, files, device="cpu")


def test_missing_prediction_preserves_metrics_and_fails_completion(tmp_path, monkeypatch):
    rows, dataset, files = fixture(tmp_path)
    monkeypatch.setattr("otp_specialist.retained_decoder_evaluate.predict_rows", lambda *a, **k: [prediction(rows[0])])
    target = tmp_path / "partial"
    with pytest.raises(RuntimeError, match="accounting"):
        evaluate_dataset(None, None, rows, dataset, {"adaptation_steps": 0}, target, files, device="cpu")
    metrics = json.loads(target.with_suffix(".metrics.json").read_text())
    provenance = json.loads(target.with_suffix(".provenance.json").read_text())
    assert metrics["summary"]["messages"] == 2 and metrics["summary"]["failure_messages"] == 1
    assert provenance["accounting"]["missing_ids"] == 1 and not provenance["complete"]


def test_artifact_mutation_after_prediction_retains_partial_evidence(tmp_path, monkeypatch):
    rows, dataset, files = fixture(tmp_path)
    def predict(*args, **kwargs):
        Path(dataset["path"]).write_text("mutated")
        return list(map(prediction, rows))
    monkeypatch.setattr("otp_specialist.retained_decoder_evaluate.predict_rows", predict)
    target = tmp_path / "mutated"
    with pytest.raises(ValueError, match="artifact changed"):
        evaluate_dataset(None, None, rows, dataset, {"adaptation_steps": 0}, target, files, device="cpu")
    assert target.with_suffix(".jsonl").exists()
    provenance = json.loads(target.with_suffix(".provenance.json").read_text())
    assert not provenance["complete"] and provenance["error_type"] == "ValueError"


def test_unexpected_predictor_exception_still_records_attempt(tmp_path, monkeypatch):
    rows, dataset, files = fixture(tmp_path)
    def failure(*args, **kwargs):
        raise OSError("forced failure")
    monkeypatch.setattr("otp_specialist.retained_decoder_evaluate.predict_rows", failure)
    target = tmp_path / "failed"
    with pytest.raises(OSError):
        evaluate_dataset(None, None, rows, dataset, {"adaptation_steps": 0}, target, files, device="cpu")
    provenance = json.loads(target.with_suffix(".provenance.json").read_text())
    assert not provenance["complete"] and provenance["dataset"]["selected_rows"] == 2
    assert provenance["error_type"] == "OSError"


def test_duplicate_or_unknown_predictions_cannot_satisfy_accounting():
    rows = [gold("one"), gold("two")]
    assert not accounting(rows, [{"id": "one"}, {"id": "one"}])["complete"]
    assert not accounting(rows, [{"id": "one"}, {"id": "unknown"}])["complete"]


@pytest.mark.parametrize("steps,lr,recipe", [(250, .0001, "initial250"), (1000, .001, "strong1000")])
def test_recipe_binds_updates_learning_rate_and_protocol_without_accepting_canary(tmp_path, steps, lr, recipe):
    path = tmp_path / "experiments" / f"{recipe}.json"; path.parent.mkdir()
    protocol = {"training": {"updates": steps, "learning_rate": lr}}
    if recipe != "initial250":
        protocol["training"]["recipe"] = recipe
    path.write_text(json.dumps(protocol))
    config = {"protocol": f"experiments/{recipe}.json", "steps": steps, "learning_rate": lr,
              "threshold": .5, "execution_only_canary": False}
    if recipe != "initial250":
        config.update(recipe=recipe, protocol_sha256=sha256(path))
    result = validate_training_recipe(tmp_path, path, protocol, config)
    assert result["updates"] == steps and result["learning_rate"] == lr
    for damage in ({"steps": 4}, {"learning_rate": lr * 2}, {"execution_only_canary": True},
                   {"protocol": "experiments/unregistered.json"}, {"protocol_sha256": "changed"}):
        with pytest.raises(ValueError):
            validate_training_recipe(tmp_path, path, protocol, {**config, **damage})


def test_thousand_step_checkpoint_requires_matching_registered_steps(tmp_path):
    token = tmp_path / "tokenizer.json"; token.write_text("{}")
    checkpoint = {"step": 2500, "tokenizer_files": {"tokenizer.json": sha256(token)},
                  "retained_decoder_adaptation": {"arm": "old_auxiliary_control", "steps": 1000,
                                                   "parent_sha256": "parent", "config_sha256": "config"}}
    path = tmp_path / "best.pt"; torch.save(checkpoint, path)
    with pytest.raises(ValueError, match="metadata"):
        capture_checkpoint(tmp_path, sha256(path), arm="old_auxiliary_control", parent_sha="parent", config_sha="config")
    result = capture_checkpoint(tmp_path, sha256(path), arm="old_auxiliary_control", parent_sha="parent",
                                config_sha="config", expected_steps=1000)
    assert result["adaptation_steps"] == 1000 and result["upstream_training_step"] == 2500
