import copy
import json

import pytest

from otp_specialist.encoder_adaptation_evaluate import validate_parent_metadata, validate_training_identity
from otp_specialist.experiment import sha256


def contract(tmp_path):
    training = {"updates": 1000, "head_learning_rate": .001,
                "encoder_learning_rate": .00001, "recipe": "last_two1000",
                "expected_order_sha256": {"replay": "same-order", "auxiliary": "same-index"}}
    protocol = {"training": training}
    path = tmp_path / "protocol.json"
    path.write_text(json.dumps(protocol))
    config = {"protocol": str(path), "protocol_sha256": sha256(path), "steps": 1000,
              **{k: v for k, v in training.items() if k != "updates"},
              "threshold": .5, "execution_only_canary": False,
              "order_sha256": training["expected_order_sha256"]}
    arm = {"steps": 1000, "trainable_parameters": 1132299, "frozen_tensors_unchanged": 49,
           "initial_trainable_sha256": "same-parent", "order_sha256": {"replay": "same-order", "auxiliary": "same-index"}}
    completion = {"complete": True, "arms": {name: copy.deepcopy(arm) for name in
                  ("old_auxiliary_control", "audited_teacher_auxiliary")}}
    return path, protocol, config, completion


def test_only_completed_fixed_final_pair_is_evaluable(tmp_path):
    path, protocol, config, completion = contract(tmp_path)
    assert validate_training_identity(tmp_path, path, protocol, config, completion)["steps"] == 1000
    config["execution_only_canary"] = True
    with pytest.raises(ValueError, match="fixed-final"):
        validate_training_identity(tmp_path, path, protocol, config, completion)
    config["execution_only_canary"] = False
    completion["complete"] = False
    with pytest.raises(ValueError, match="fixed-final"):
        validate_training_identity(tmp_path, path, protocol, config, completion)


@pytest.mark.parametrize("field,value", [("head_learning_rate", .0001), ("encoder_learning_rate", .0001),
                                         ("steps", 4), ("threshold", .4)])
def test_optimizer_and_operating_point_cannot_drift(tmp_path, field, value):
    path, protocol, config, completion = contract(tmp_path)
    config[field] = value
    with pytest.raises(ValueError, match="fixed-final"):
        validate_training_identity(tmp_path, path, protocol, config, completion)


@pytest.mark.parametrize("field,value", [("initial_trainable_sha256", "different"),
                                         ("order_sha256", {"replay": "different"})])
def test_matched_initialization_and_exposures_are_required(tmp_path, field, value):
    path, protocol, config, completion = contract(tmp_path)
    completion["arms"]["audited_teacher_auxiliary"][field] = value
    with pytest.raises(ValueError, match="initialization or sampling"):
        validate_training_identity(tmp_path, path, protocol, config, completion)


def test_agreement_on_wrong_schedule_still_fails(tmp_path):
    path, protocol, config, completion = contract(tmp_path)
    config["order_sha256"] = {"replay": "different", "auxiliary": "same-index"}
    for arm in completion["arms"].values():
        arm["order_sha256"] = config["order_sha256"]
    with pytest.raises(ValueError, match="fixed-final"):
        validate_training_identity(tmp_path, path, protocol, config, completion)


@pytest.mark.parametrize("field", ["model_config", "model_kind", "tokenizer_files", "tokenizer_sha256"])
def test_fixed_weights_do_not_permit_changed_architecture_or_tokenizer(field):
    parent = {"model_kind": "ettin", "model_config": {"hf_config": {"local_attention": 128}},
              "tokenizer_files": {"tokenizer.json": "original"}, "tokenizer_sha256": "original"}
    adapted = copy.deepcopy(parent)
    validate_parent_metadata(adapted, parent)
    adapted[field] = "changed"
    with pytest.raises(ValueError, match="architecture or tokenizer"):
        validate_parent_metadata(adapted, parent)
