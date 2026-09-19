"""Campaign gates without executing a trained model or reading development data."""

import copy
import json
from pathlib import Path
from types import SimpleNamespace

import pytest
import torch

from test_encoder_adaptation_train import setup
from otp_specialist.encoder_retention import PROFILES, ZERO, DETERMINISM
from otp_specialist.encoder_retention_train import campaign, compare_zero_canary, validate_completed_canary
import otp_specialist.encoder_retention_train as runner
from otp_specialist.experiment import sha256, write_json
from otp_specialist.retained_decoder_train import ARMS


def test_full_requires_completed_canary_before_data_or_model_access(tmp_path):
    args = SimpleNamespace(device="cuda", protocol=Path("experiments/encoder_retention_v6b.json"),
                           mode="full", canary_run=None)
    with pytest.raises(ValueError, match="successful --canary-run"):
        campaign(args)


def fake_canary(directory):
    anchors = directory / "anchors"
    anchors.mkdir()
    cache = anchors / "targets.pt"
    cache.write_bytes(b"target cache, no model")
    common_cache = {"path": str(cache), "sha256": sha256(cache)}
    metadata = {arm: {"logits_sha256": "logits-" + arm} for arm in ARMS}
    manifest = {"anchors": metadata, "closure": {str(cache): sha256(cache)},
                "span_cache": common_cache, "selection": common_cache}
    write_json(anchors / "manifest.json", manifest)
    profiles = list(PROFILES)
    config = {"mode": "canary", "profiles": profiles, "protocol_sha256": "protocol",
              "source_sha256": {"source": "hash"}, "input_files": {},
              "base_protocol": {}, "parent": {"path": "test-parent"}, "determinism": DETERMINISM,
              "span_cache": common_cache, "selection": common_cache}
    write_json(directory / "config.json", config)
    complete = {"complete": True, "execution_only_canary": True, "protocol_sha256": "protocol",
                "config_sha256": sha256(directory / "config.json"), "zero_retention_parity": {"passed": True},
                "base_reference": {"test-binding": True}, "determinism": DETERMINISM, "completed_training_arms": 10,
                "anchor_manifest": {"path": str(anchors / "manifest.json"), "sha256": sha256(anchors / "manifest.json")},
                "profiles": {}}
    for profile in profiles:
        child = directory / profile
        child.mkdir()
        weights = ZERO if profile == "no_retention" else PROFILES[profile]
        write_json(child / "config.json", {"steps": 4, "execution_only_canary": True,
            "protocol_sha256": "protocol", "source_sha256": config["source_sha256"],
            "determinism": DETERMINISM,
            "encoder_retention": {"profile": profile, **weights, "temperature": 2., "protocol_sha256": "protocol",
                "anchors": metadata if weights["purpose_kl_weight"] else {}, "determinism": DETERMINISM}})
        result = {"complete": True, "arms": {}, "determinism": DETERMINISM}
        for arm in ARMS:
            folder = child / arm
            folder.mkdir()
            (folder / "best.pt").write_bytes((profile + arm).encode())
            lines = []
            for step in range(1, 5):
                paths = {}
                for name, weight in weights.items():
                    if weight:
                        component = name.removesuffix("_weight")
                        paths[component] = {group: {"l2": 1., "connected_tensors": 6} for group in ("block5", "block6", "head")}
                        if component == "boundary_ce":
                            paths[component]["head"] = {"l2": 0., "connected_tensors": 0}
                lines.append({"step": step, "source_ids": list(range(16)),
                    "components": {key: 1. for key in ("task", "purpose_kl", "boundary_ce", "weighted_total")},
                    "component_gradient_paths": paths})
            (folder / "steps.jsonl").write_text("".join(json.dumps(line) + "\n" for line in lines))
            result["arms"][arm] = {"checkpoint_sha256": sha256(folder / "best.pt"), "steps": 4,
                "frozen_tensors_unchanged": 49, "changed_trainable_tensors": 18,
                "steps_sha256": sha256(folder / "steps.jsonl")}
        write_json(child / "completion.json", result)
        complete["profiles"][profile] = {"config_sha256": sha256(child / "config.json"),
            "completion_sha256": sha256(child / "completion.json"),
            "checkpoints": {arm: result["arms"][arm]["checkpoint_sha256"] for arm in ARMS}}
    write_json(directory / "completion.json", complete)
    return cache


def test_full_canary_gate_requires_all_profiles_and_unchanged_anchor_closure(tmp_path, monkeypatch):
    monkeypatch.setattr(runner, "bind_base_reference", lambda *_: {"test-binding": True})
    monkeypatch.setattr(runner, "compare_zero_canary", lambda *_: {"passed": True})
    cache = fake_canary(tmp_path)
    proof = validate_completed_canary(tmp_path, "protocol", {"source": "hash"})
    assert set(proof["anchor_logits_sha256"]) == set(ARMS)
    cache.write_bytes(b"modified after canary")
    with pytest.raises(ValueError, match="anchor/source cache closure"):
        validate_completed_canary(tmp_path, "protocol", {"source": "hash"})
    complete = json.loads((tmp_path / "completion.json").read_text())
    del complete["profiles"]["boundary_ce"]
    write_json(tmp_path / "completion.json", complete)
    with pytest.raises(ValueError, match="complete source-matched"):
        validate_completed_canary(tmp_path, "protocol", {"source": "hash"})


def test_saved_zero_canary_gate_compares_actual_tensors_and_exact_losses(setup, tmp_path, monkeypatch):
    model, _, _ = setup
    parent = {"model_state": copy.deepcopy(model.state_dict())}
    old = copy.deepcopy(parent)
    old["model_state"]["purpose.bias"][0] += .1
    new = copy.deepcopy(old)
    reference, candidate = tmp_path / "reference", tmp_path / "candidate"
    reference.mkdir(); candidate.mkdir()
    spec = {"directory": str(reference), "checkpoints": {}, "training_records": {}}
    record = {"steps": 4, "training_loss": [1., .8, .7, .6], "order_sha256": {"same": True},
              "initial_trainable_sha256": "initial", "final_trainable_sha256": "final"}
    for name in ("config", "completion"):
        write_json(reference / f"{name}.json", {})
        spec[f"{name}_sha256"] = sha256(reference / f"{name}.json")
    for arm in ARMS:
        for directory in (reference, candidate):
            (directory / arm).mkdir()
            (directory / arm / "best.pt").write_bytes(directory.name.encode())
            write_json(directory / arm / "training.json", record)
        spec["checkpoints"][arm] = sha256(reference / arm / "best.pt")
        spec["training_records"][arm] = sha256(reference / arm / "training.json")
    parent_path = tmp_path / "parent.pt"
    monkeypatch.setattr(torch, "load", lambda path, **_: parent if path == parent_path else
                        (old if Path(path).is_relative_to(reference) else new))
    result = compare_zero_canary(candidate, spec, parent_path)
    assert all(item["all_67_tensors_exact"] for item in result.values())
    new["model_state"]["purpose.bias"][0] += .001
    with pytest.raises(ValueError, match="exact contemporary base tensors"):
        compare_zero_canary(candidate, spec, parent_path)


def test_base_reference_requires_bound_protocol_and_actual_deterministic_flags(tmp_path):
    write_json(tmp_path / "config.json", {"protocol_sha256": "protocol", "protocol": "base.json",
        "recipe": runner.base.RECIPE, "steps": 4, "execution_only_canary": True, "determinism": {}})
    write_json(tmp_path / "completion.json", {"complete": True})
    with pytest.raises(ValueError, match="base-only deterministic"):
        runner.bind_base_reference(tmp_path, {"sha256": "protocol", "path": "base.json"}, {})
