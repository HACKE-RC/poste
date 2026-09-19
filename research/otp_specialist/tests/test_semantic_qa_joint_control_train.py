"""Pure continuation and physical/logical-work checks; no model invocations."""
from copy import deepcopy
import json

import pytest
import torch

from otp_specialist import semantic_qa_joint_control_train as module


def schedule():
    return [{"step": 1, "original_step": 3001, "ids": ["a", "b"]},
            {"step": 2, "original_step": 3002, "ids": ["c", "a"]}]


def test_existing_continuation_schedule_keeps_exact_original_and_local_positions():
    protocol = {"prior_updates": 3000, "training": {"updates": 2, "batch_size": 2}}
    module.check_schedule(schedule(), protocol)
    for key, value in (("step", 2), ("original_step", 3000), ("ids", ["a"])):
        bad = schedule(); bad[0][key] = value
        with pytest.raises(ValueError): module.check_schedule(bad, protocol)
    with pytest.raises(ValueError): module.check_schedule(schedule()[:1], protocol)


def expected_work():
    return {"source_tokens": 11, "query_tokens": 7, "padded_tokens": 24, "padded_source_tokens": 14,
            "source_memory_pairs_per_attention_head": 22, "padded_source_memory_pairs_per_attention_head": 36}


def training():
    return {"completed_updates": 2, "completed_pairs": 4, "source_tokens": 11, "query_tokens": 7,
            "source_encoder_calls": 2, "question_encoder_calls": 2, "head_calls": 2, "padded_tokens": 24}


def counters(arm):
    common = {"pair_calls": 2, "source_rows": 4, "query_rows": 4}
    if arm == "final_bidirectional":
        return common | {"final_source_qkv_padded_positions": 14, "final_query_qkv_padded_positions": 10,
            "cross_attention_active_pairs": 88, "cross_attention_padded_pairs": 144,
            "joint_attention_active_pairs": 184, "joint_attention_padded_pairs": 296}
    return common | {"joint_encoder_calls": 2, "packed_active_positions": 18, "packed_padded_positions": 24,
                     "source_active_positions": 11, "query_active_positions": 7}


@pytest.mark.parametrize("arm", module.ARMS)
def test_actual_work_delta_separates_logical_batches_and_padding(arm):
    delta = counters(arm)
    before = {key: 91 for key in delta}
    after = {key: value + 91 for key, value in delta.items()}
    old = training()
    result = module.training_accounting(old, before, after, expected_work(), arm=arm, heads=2)
    assert result["actual_model_work_delta"] == delta
    assert result["logical_source_batches"] == result["logical_question_batches"] == 2
    assert result["pointer_head_calls"] == 2
    assert result["logical_separate_padded_positions"] == 24
    assert all(k not in result for k in ("source_encoder_calls", "question_encoder_calls", "head_calls", "padded_tokens"))
    assert old == training()
    key = "cross_attention_active_pairs" if arm == "final_bidirectional" else "packed_active_positions"
    after[key] += 1
    with pytest.raises(ValueError): module.training_accounting(old, before, after, expected_work(), arm=arm, heads=2)


@pytest.mark.parametrize("field,value", [("joint_encoder_calls", 4), ("source_active_positions", 10),
    ("packed_padded_positions", 25), ("packed_padded_positions", 17), ("query_rows", 3)])
def test_full_joint_cannot_claim_two_encoders_drop_tokens_or_underreport_padding(field, value):
    after = counters("full_joint"); after[field] = value
    with pytest.raises(ValueError):
        module.training_accounting(training(), {k: 0 for k in after}, after, expected_work(), arm="full_joint", heads=2)


def test_preparation_reuses_manifest_and_reads_only_small_batch_json(monkeypatch, tmp_path):
    batches = schedule()
    # Fixture uses the real3000..6000 range binding but just2 scheduled updates;
    # production protocol and hash require all3000, without reopening train JSON.
    batch_path, old_path, completion_path = [tmp_path / name for name in ("batches.jsonl", "old.json", "completion.json")]
    batch_path.write_text("\n".join(json.dumps(r) for r in batches))
    old = expected_work() | {"scheduled_pairs": 4, "diagnostic_pairs": 1024, "versions": {},
        "original_step_range": [3001, 6000], "input_sha256": {str(batch_path): "hash"}, "source_sha256": {},
        "unique_training_pairs": 3, "label_counts": {}, "bos_id": 1, "pad_id": 0}
    old_path.write_text(json.dumps(old))
    completion_path.write_text(json.dumps({"complete": True, "smoke": False, "artifacts": {"final.pt": "hash"}}))
    protocol = {"name": module.MODEL_KIND, "arms": list(module.ARMS), "prepared_path": "prepared",
        "prior_updates": 3000, "training": {"updates": 2, "batch_size": 2},
        "inputs": {"continuation_manifest": {"path": "old.json", "sha256": "hash"},
            "batches": {"path": "batches.jsonl", "sha256": "hash"},
            "completion": {"path": "completion.json", "sha256": "hash"},
            "checkpoint": {"path": "final.pt", "sha256": "hash"},
            "train": {"path": "never-parse-train.jsonl", "sha256": "hash"}}}
    path = tmp_path / "protocol.json"; path.write_text(json.dumps(protocol))
    monkeypatch.setattr(module, "PROJECT", tmp_path)
    monkeypatch.setattr(module, "sha256", lambda _: "hash")
    checks = []; monkeypatch.setattr(module.base, "verify", lambda bound: checks.append(bound.copy()))
    def read_only_batches(path):
        assert path == batch_path, "Preparation must not parse the training corpus"
        return deepcopy(batches)
    monkeypatch.setattr(module, "read_rows", read_only_batches)
    result = module.prepare(path)
    assert result["training_json_rows_parsed"] == result["model_calls"] == 0
    assert result["schedule_reused_byte_for_byte"]
    assert any(str(tmp_path / "never-parse-train.jsonl") in bound for bound in checks)
    assert (tmp_path / "prepared/manifest.json").exists()


def test_registered_new_controls_match_existing_higher_lr_exposure_recipe():
    current = json.loads((module.PROJECT / "experiments/semantic_qa_joint_control_v1.json").read_text())
    previous = json.loads((module.PROJECT / "experiments/semantic_qa_interaction_lr1e4_v1.json").read_text())
    for key in ("checkpoint", "completion", "train", "dev"):
        assert current["inputs"][key] == previous["inputs"][key]
    for key in ("updates", "batch_size", "encoder_learning_rate", "head_learning_rate", "warmup_updates", "loss", "wall_cap_seconds"):
        assert current["training"][key] == previous["training"][key]
    assert current["arms"] == list(module.ARMS)
    assert current["evaluation"]["attempted_total"] == 2048
    assert current["evaluation"]["phases"] == ["fixed_final_local3000_cumulative6000"]


def test_existing_output_fails_before_gpu_or_model_access(monkeypatch, tmp_path):
    monkeypatch.setattr(torch.cuda, "is_available", lambda: pytest.fail("No CUDA access"))
    with pytest.raises(ValueError): module.run(tmp_path / "missing.json", tmp_path, True)
    assert not list(tmp_path.iterdir())
