"""Run deterministic retention canaries or all eight fixed-final continuations.

No development evaluation is performed. Full execution requires the complete
four-step campaign, including exact contemporary base-versus-inactive parity.
"""

from __future__ import annotations

import argparse
import copy
import json
import math
from pathlib import Path
import shutil

import torch

from . import encoder_adaptation_train as base
from .encoder_retention import (AnchorStore, PROFILES, ZERO, TEMPERATURE, DETERMINISM, Retention,
    TrainingBudget, configure_determinism, require_determinism, source_hashes, validate_protocol)
from .experiment import code_state, sha256, write_json
from .retained_decoder_train import ARMS, tensor_hash


def sources():
    return {**base.source_hashes(), **source_hashes()}


def bind_base_reference(directory, base_protocol, current_sources):
    config = json.loads((directory / "config.json").read_text())
    complete = json.loads((directory / "completion.json").read_text())
    expected_sources = {key: value for key, value in current_sources.items()
                        if key not in source_hashes()}
    if (config["protocol_sha256"] != base_protocol["sha256"] or
            config["protocol"] != base_protocol["path"] or config["recipe"] != base.RECIPE or
            config["steps"] != 4 or config["execution_only_canary"] is not True or
            config["determinism"] != DETERMINISM or complete["determinism"] != DETERMINISM or
            config["source_sha256"] != expected_sources or not complete["complete"] or
            not complete["execution_only_canary"] or set(complete["arms"]) != set(ARMS)):
        raise ValueError("Contemporary base-only deterministic canary provenance differs")
    binding = {"directory": str(directory), "config_sha256": sha256(directory / "config.json"),
               "completion_sha256": sha256(directory / "completion.json"), "determinism": DETERMINISM,
               "checkpoints": {}, "training_records": {}}
    for arm in ARMS:
        record = json.loads((directory / arm / "training.json").read_text())
        if (record["steps"] != 4 or record["frozen_tensors_unchanged"] != 49 or
                record["changed_trainable_tensors"] != 18 or record["training_seconds"] > 120 or
                complete["arms"][arm]["checkpoint_sha256"] != sha256(directory / arm / "best.pt")):
            raise ValueError("Contemporary base-only canary failed its resource or tensor gate")
        binding["checkpoints"][arm] = sha256(directory / arm / "best.pt")
        binding["training_records"][arm] = sha256(directory / arm / "training.json")
    return binding


def compare_zero_canary(directory, spec, parent_path):
    reference = Path(spec["directory"])
    for name in ("config", "completion"):
        if sha256(reference / f"{name}.json") != spec[f"{name}_sha256"]:
            raise ValueError("Contemporary base canary provenance changed")
    parent = torch.load(parent_path, map_location="cpu", weights_only=True)["model_state"]
    report = {}
    for arm in ARMS:
        if (sha256(reference / arm / "best.pt") != spec["checkpoints"][arm] or
                sha256(reference / arm / "training.json") != spec["training_records"][arm]):
            raise ValueError("Contemporary base four-step tensors or losses changed")
        old = torch.load(reference / arm / "best.pt", map_location="cpu", weights_only=True)
        new = torch.load(directory / arm / "best.pt", map_location="cpu", weights_only=True)
        old_record = json.loads((reference / arm / "training.json").read_text())
        new_record = json.loads((directory / arm / "training.json").read_text())
        if old_record["steps"] != 4 or new_record["steps"] != 4:
            raise ValueError("Zero retention parity may only compare four-step canaries")
        for state in (old["model_state"], new["model_state"]):
            base.verify_frozen(parent, state)
        if any(not torch.equal(value, new["model_state"][name]) for name, value in old["model_state"].items()):
            raise ValueError("Zero retention did not reproduce the exact contemporary base tensors")
        for name in ("training_loss", "order_sha256", "initial_trainable_sha256", "final_trainable_sha256"):
            if old_record[name] != new_record[name]:
                raise ValueError(f"Zero retention contemporary base {name} differs")
        report[arm] = {"all_67_tensors_exact": True, "trainable_tensors_exact": 18,
            "frozen_tensors_unchanged": 49, "four_losses_exact": True, "order_exact": True,
            "final_trainable_sha256": tensor_hash(base.selected_state(new["model_state"])),
            "reference_checkpoint_sha256": spec["checkpoints"][arm],
            "new_checkpoint_sha256": sha256(directory / arm / "best.pt")}
    return report


def validate_completed_canary(directory, protocol_hash, current_sources):
    complete = json.loads((directory / "completion.json").read_text())
    config = json.loads((directory / "config.json").read_text())
    expected = list(PROFILES)
    if (not complete.get("complete") or complete.get("execution_only_canary") is not True or
            config["mode"] != "canary" or config["profiles"] != expected or
            complete["config_sha256"] != sha256(directory / "config.json") or
            config["protocol_sha256"] != protocol_hash or complete["protocol_sha256"] != protocol_hash or
            config["source_sha256"] != current_sources or set(complete["profiles"]) != set(expected) or
            config.get("determinism") != DETERMINISM or complete.get("determinism") != DETERMINISM or
            not complete.get("zero_retention_parity") or complete.get("completed_training_arms") != 10):
        raise ValueError("Require the complete source-matched zero-plus-three-profile canary campaign")
    if any(sha256(path) != expected for path, expected in config["input_files"].items()):
        raise ValueError("Canary input closure changed")
    base_binding = bind_base_reference(directory / "base_reference", config["base_protocol"], current_sources)
    if complete["base_reference"] != base_binding:
        raise ValueError("Canary contemporary base reference changed")
    if compare_zero_canary(directory / "no_retention", base_binding, Path(config["parent"]["path"])) != complete["zero_retention_parity"]:
        raise ValueError("Canary contemporary zero parity changed")
    anchor_binding = complete["anchor_manifest"]
    manifest_path = directory / "anchors" / "manifest.json"
    if anchor_binding != {"path": str(manifest_path), "sha256": sha256(manifest_path)}:
        raise ValueError("Canary anchor manifest changed")
    manifest = json.loads(manifest_path.read_text())
    if (manifest["span_cache"] != config["span_cache"] or manifest["selection"] != config["selection"] or
            set(manifest["anchors"]) != set(ARMS) or
            any(sha256(path) != expected for path, expected in manifest["closure"].items())):
        raise ValueError("Canary anchor/source cache closure changed")
    for profile in expected:
        binding = complete["profiles"][profile]
        child = directory / profile
        if (sha256(child / "config.json") != binding["config_sha256"] or
                sha256(child / "completion.json") != binding["completion_sha256"]):
            raise ValueError("Canary profile provenance changed")
        child_complete = json.loads((child / "completion.json").read_text())
        child_config = json.loads((child / "config.json").read_text())
        if (not child_complete["complete"] or child_config["steps"] != 4 or
                not child_config["execution_only_canary"] or
                child_config["encoder_retention"]["profile"] != profile or
                child_config["protocol_sha256"] != protocol_hash or
                child_config["source_sha256"] != current_sources or
                child_config["determinism"] != DETERMINISM or child_complete["determinism"] != DETERMINISM or
                set(child_complete["arms"]) != set(ARMS) or set(binding["checkpoints"]) != set(ARMS)):
            raise ValueError("Incomplete/mismatched retention canary profile")
        expected_anchors = manifest["anchors"] if profile in {"purpose_kl", "purpose_kl_boundary_ce"} else {}
        retention = child_config["encoder_retention"]
        weights = ZERO if profile == "no_retention" else PROFILES[profile]
        if (retention["anchors"] != expected_anchors or retention["temperature"] != TEMPERATURE or
                retention["protocol_sha256"] != protocol_hash or
                retention["determinism"] != DETERMINISM or
                any(retention[key] != value for key, value in weights.items())):
            raise ValueError("Canary profile anchor metadata differs from its cache manifest")
        for arm in ARMS:
            if sha256(child / arm / "best.pt") != binding["checkpoints"][arm]:
                raise ValueError("Canary checkpoint changed")
            saved = child_complete["arms"][arm]
            if (saved["checkpoint_sha256"] != binding["checkpoints"][arm] or saved["steps"] != 4 or
                    saved["frozen_tensors_unchanged"] != 49 or saved["changed_trainable_tensors"] != 18):
                raise ValueError("Canary tensor/update gates did not pass")
            if sha256(child / arm / "steps.jsonl") != saved["steps_sha256"]:
                raise ValueError("Canary component accounting changed")
            lines = [json.loads(line) for line in (child / arm / "steps.jsonl").read_text().splitlines()]
            if (len(lines) != 4 or [line["step"] for line in lines] != [1, 2, 3, 4] or
                    any(len(line["source_ids"]) != 16 or
                        set(line["components"]) != {"task", "purpose_kl", "boundary_ce", "weighted_total"} or
                        not all(math.isfinite(value) for value in line["components"].values()) for line in lines)):
                raise ValueError("Canary step accounting incomplete")
            if profile != "no_retention":
                paths = lines[0].get("component_gradient_paths", {})
                required = {key for key, weight in PROFILES[profile].items() if weight}
                if set(paths) != {name.removesuffix("_weight") for name in required}:
                    raise ValueError("Canary component gradient gates are missing")
                for component, groups in paths.items():
                    if set(groups) != {"block5", "block6", "head"}:
                        raise ValueError("Canary component gradient groups are missing")
                    for group, values in groups.items():
                        if component == "boundary_ce" and group == "head":
                            passed = values["connected_tensors"] == 0 and values["l2"] == 0
                        else:
                            passed = values["connected_tensors"] > 0 and math.isfinite(values["l2"]) and values["l2"] > 0
                        if not passed:
                            raise ValueError("Canary component gradient path failed")
    return {"directory": str(directory), "config_sha256": sha256(directory / "config.json"),
            "completion_sha256": sha256(directory / "completion.json"),
            "base_reference": base_binding,
            "anchor_manifest": anchor_binding,
            "anchor_logits_sha256": {arm: manifest["anchors"][arm]["logits_sha256"] for arm in ARMS}}


def campaign(args):
    if args.device != "cuda":
        raise ValueError("The registered retention campaign requires CUDA FP32; offline tests use the helpers directly")
    protocol = json.loads(args.protocol.read_text())
    validate_protocol(protocol)
    before = sources()
    protocol_hash = sha256(args.protocol)
    profiles = ["no_retention"] if args.mode == "zero-canary" else list(PROFILES)
    canary = args.mode != "full"
    if not canary and args.canary_run is None:
        raise ValueError("Full campaign requires a successful --canary-run")
    determinism = configure_determinism()
    prerequisite = None if canary else validate_completed_canary(args.canary_run, protocol_hash, before)
    selection = json.loads(args.selection.read_text())
    paths = [args.protocol, Path(protocol["base_protocol"]["path"]), args.selection, args.cache,
             args.backbone / "best.pt", *[Path(info["path"]) for info in selection["input_hashes"].values()]]
    inputs = {str(path): sha256(path) for path in paths}
    config = {"mode": args.mode, "profiles": profiles, "protocol": str(args.protocol),
              "protocol_sha256": protocol_hash, "steps_per_arm": 4 if canary else 1000,
              "execution_only_canary": canary, "source_sha256": before, "input_files": inputs,
              "determinism": determinism, "base_protocol": protocol["base_protocol"],
              "parent": {"path": str(args.backbone / "best.pt"), "sha256": sha256(args.backbone / "best.pt")},
              "code_state": code_state(), "canary_prerequisite": prerequisite,
              "span_cache": {"path": str(args.cache), "sha256": sha256(args.cache)},
              "selection": {"path": str(args.selection), "sha256": sha256(args.selection)},
              "training_budget_seconds": 120 if canary else 1200,
              "training_budget_scope": "Per canary arm" if canary else "All eight full training loops combined",
              "development_evaluation_performed": False}
    snapshot = args.output / "source-snapshot"
    snapshot.mkdir()
    for name, expected in before.items():
        shutil.copyfile(Path(__file__).with_name(name), snapshot / name)
        if sha256(snapshot / name) != expected:
            raise ValueError("Source changed while preserving the campaign snapshot")
    write_json(args.output / "config.json", config)
    budget = TrainingBudget(args.output / "training-budget.json", canary)
    anchors = AnchorStore(args.output / "anchors", None if prerequisite is None else prerequisite["anchor_logits_sha256"])
    completed, zero_parity, base_binding = {}, None, None
    try:
        if canary:
            reference = copy.copy(args)
            reference.output = args.output / "base_reference"
            reference.output.mkdir()
            reference.protocol = Path(protocol["base_protocol"]["path"])
            reference.steps = 4
            require_determinism()
            base.train(reference, extension=None)
            require_determinism()
            base_binding = bind_base_reference(reference.output, protocol["base_protocol"], before)
            for arm in ARMS:
                record = json.loads((reference.output / arm / "training.json").read_text())
                budget.completed.append({"profile": "base_reference", "arm": arm,
                                         "training_seconds": record["training_seconds"]})
            write_json(args.output / "training-budget.json", budget.snapshot())
        for profile in profiles:
            child = copy.copy(args)
            child.output = args.output / profile
            child.output.mkdir()
            child.steps = 4 if canary else 1000
            extension = Retention(profile, anchors, budget)
            base.train(child, extension=extension)
            result = json.loads((child.output / "completion.json").read_text())
            if not result["complete"] or set(result["arms"]) != set(ARMS):
                raise ValueError("Profile did not finish both fixed arms")
            if profile == "no_retention" and canary:
                zero_parity = compare_zero_canary(child.output, base_binding, args.backbone / "best.pt")
                write_json(child.output / "contemporary-base-parity.json", zero_parity)
            completed[profile] = {"config_sha256": sha256(child.output / "config.json"),
                "completion_sha256": sha256(child.output / "completion.json"),
                "checkpoints": {arm: result["arms"][arm]["checkpoint_sha256"] for arm in ARMS}}
            if sources() != before or any(sha256(path) != expected for path, expected in inputs.items()):
                raise ValueError("Campaign source/input closure changed")
            write_json(args.output / "progress.json", {"completed_profiles": completed,
                "training_seconds": budget.snapshot()["training_seconds"], "complete": False})
        anchors.verify()
        require_determinism()
        write_json(args.output / "completion.json", {"complete": True, "profiles": completed,
            "config_sha256": sha256(args.output / "config.json"), "protocol_sha256": protocol_hash,
            "execution_only_canary": canary, "training_seconds": budget.snapshot()["training_seconds"],
            "completed_training_arms": len(budget.completed), "zero_retention_parity": zero_parity,
            "base_reference": base_binding, "determinism": require_determinism(),
            "anchor_manifest": {"path": str(anchors.directory / "manifest.json"),
                                "sha256": sha256(anchors.directory / "manifest.json")} if anchors.records else None,
            "sources_unchanged": True, "inputs_unchanged": True, "development_evaluation_performed": False})
    except Exception:
        # Preserve the elapsed portion of a failed in-flight update as well.
        write_json(args.output / "training-budget.json", budget.snapshot())
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--backbone", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--selection", type=Path, default=Path("artifacts/retained-decoder-data-v3/selection-v2.json"))
    parser.add_argument("--cache", type=Path, default=Path("artifacts/retained-decoder-data-v3/span-cache.pt"))
    parser.add_argument("--protocol", type=Path, default=Path("experiments/encoder_retention_v6b.json"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--mode", choices=("zero-canary", "canary", "full"), default="canary")
    parser.add_argument("--canary-run", type=Path)
    parser.add_argument("--device", choices=("cpu", "cuda"), default="cuda")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve prior attempts; use a new output directory")
    args.output.mkdir(parents=True)
    try:
        campaign(args)
    except Exception as error:
        write_json(args.output / "failure.json", {"complete": False, "mode": args.mode,
            "error_type": type(error).__name__, "error": str(error)})
        raise


if __name__ == "__main__":
    main()
