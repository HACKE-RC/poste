import json

import pytest

from otp_specialist.experiment import sha256
from otp_specialist.public_evaluate import prediction_accounting, verify_dataset, verify_model


def test_frozen_model_rejects_artifact_change(tmp_path):
    for name in ("best.pt", "config.json", "completion.json", "tokenizer.json"):
        (tmp_path / name).write_text(name)
    frozen = {"checkpoint_sha256": sha256(tmp_path / "best.pt"),
              "config_sha256": sha256(tmp_path / "config.json"),
              "completion_sha256": sha256(tmp_path / "completion.json"),
              "tokenizer_files": {"tokenizer.json": sha256(tmp_path / "tokenizer.json")}}
    assert len(verify_model(tmp_path, frozen)) == 4
    (tmp_path / "tokenizer.json").write_text("different tokenizer")
    with pytest.raises(ValueError, match="artifact mismatch"):
        verify_model(tmp_path, frozen)


def test_dataset_hash_split_and_unique_ids_are_enforced(tmp_path):
    path = tmp_path / "test.jsonl"
    path.write_text(json.dumps({"id": "one", "split": "test"}) + "\n")
    digest = sha256(path)
    assert verify_dataset(path, digest)[1]["rows"] == 1
    with pytest.raises(ValueError, match="hash mismatch"):
        verify_dataset(path, "0" * 64)
    path.write_text(path.read_text() * 2)
    with pytest.raises(ValueError, match="unique"):
        verify_dataset(path, sha256(path))
    path.write_text(json.dumps({"id": "one", "split": "calibration"}) + "\n")
    with pytest.raises(ValueError, match="Disallowed splits"):
        verify_dataset(path, sha256(path))


def test_prediction_accounting_detects_missing_duplicate_or_extra_ids():
    gold = [{"id": "a"}, {"id": "b"}]
    assert prediction_accounting(gold, [{"id": "b"}, {"id": "a"}])["complete"]
    for predictions in ([{"id": "a"}], [{"id": "a"}, {"id": "a"}],
                        [{"id": "a"}, {"id": "b"}, {"id": "c"}]):
        assert not prediction_accounting(gold, predictions)["complete"]
