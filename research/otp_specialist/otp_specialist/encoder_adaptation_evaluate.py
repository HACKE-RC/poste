"""Fixed final encoder adaptation, with reused audited control predictions.

Only the two new checkpoints receive inference. Controls are independently
recounted and hash-bound; no locked, provider-template or public data is read.
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path

import torch

from .context_window_evaluate import AUDITS, compare_predictions, validate_control_pass
from .experiment import code_state, read_rows, sha256, write_json
from .inference import load_checkpoint
from .retained_decoder_evaluate import (ADAPTED_ARMS, DATASETS, capture_dataset,
                                       evaluate_dataset, runtime_hashes, verify_files)
from .retained_decoder_train import tensor_hash

PREFIXES = ("backbone.layers.5.", "backbone.layers.6.", "span_hidden.", "purpose.", "status.")
PARAMETERS = 1132299


def sources():
    return {**runtime_hashes(), **{name: sha256(Path(__file__).with_name(name)) for name in
            ("encoder_adaptation_evaluate.py", "context_window_evaluate.py", "retained_decoder_train.py")}}


def read_json(path):
    return json.loads(Path(path).read_text())


def validate_training_identity(root, protocol_path, protocol, config, completion):
    """Refuse a disposable execution canary or a different optimizer recipe."""
    registered = protocol["training"]
    recorded = Path(config["protocol"])
    if not recorded.is_absolute():
        recorded = Path(root) / recorded
    expected = {"steps": 1000, "head_learning_rate": .001,
                "encoder_learning_rate": .00001, "recipe": "last_two1000"}
    if (registered["updates"] != expected["steps"]
            or any(registered[key] != expected[key] for key in expected if key != "steps")
            or any(config.get(key) != value for key, value in expected.items())
            or config.get("execution_only_canary") is not False or config.get("threshold") != .5
            or recorded.resolve() != Path(protocol_path).resolve()
            or config.get("protocol_sha256") != sha256(protocol_path)
            or completion.get("complete") is not True
            or set(completion.get("arms", {})) != set(ADAPTED_ARMS)
            or config.get("order_sha256") != registered["expected_order_sha256"]):
        raise ValueError("Require the completed, registered fixed-final encoder pair")
    initial, orders = None, None
    for arm in ADAPTED_ARMS:
        item = completion["arms"][arm]
        if (item["steps"] != 1000 or item["trainable_parameters"] != PARAMETERS
                or item["frozen_tensors_unchanged"] != 49):
            raise ValueError("Encoder training parameter or update accounting differs")
        if initial is None:
            initial, orders = item["initial_trainable_sha256"], item["order_sha256"]
        if (item["initial_trainable_sha256"] != initial or item["order_sha256"] != orders
                or item["order_sha256"] != registered["expected_order_sha256"]):
            raise ValueError("Encoder arms differ in initialization or sampling")
    return expected


def validate_parent_metadata(checkpoint, parent):
    if any(checkpoint.get(key) != parent.get(key) for key in
           ("model_kind", "model_config", "tokenizer_files", "tokenizer_sha256")):
        raise ValueError("Adaptation changed pinned architecture or tokenizer metadata")


def capture_adapted(directory, expected_sha, *, arm, parent, parent_sha, config_sha):
    directory = Path(directory)
    checkpoint_path = directory / "best.pt"
    if sha256(checkpoint_path) != expected_sha:
        raise ValueError("Final encoder checkpoint hash differs")
    checkpoint = torch.load(checkpoint_path, map_location="cpu", weights_only=True)
    validate_parent_metadata(checkpoint, parent)
    parent = parent["model_state"]
    adaptation = checkpoint.get("encoder_adaptation", {})
    expected = {"parent_sha256": parent_sha, "arm": arm, "config_sha256": config_sha,
                "steps": 1000, "execution_only_canary": False}
    if any(adaptation.get(key) != value for key, value in expected.items()):
        raise ValueError("Checkpoint does not identify this fixed-final encoder arm")
    state = checkpoint["model_state"]
    if set(state) != set(parent):
        raise ValueError("Encoder adaptation changes original tensor inventory")
    trained = [name for name in state if name.startswith(PREFIXES)]
    frozen = [name for name in state if not name.startswith(PREFIXES)]
    if (len(trained) != 18 or len(frozen) != 49 or sum(state[name].numel() for name in trained) != PARAMETERS
            or any(state[name].shape != parent[name].shape or state[name].dtype != parent[name].dtype for name in state)
            or any(not torch.equal(state[name], parent[name]) for name in frozen)
            or any(not bool(torch.isfinite(value).all()) for value in state.values())):
        raise ValueError("Serialized encoder weights fail frozen-state or finite-tensor checks")
    files = {str(checkpoint_path.resolve()): expected_sha}
    for name, digest in checkpoint["tokenizer_files"].items():
        item = directory / name
        if not item.resolve().is_relative_to(directory.resolve()):
            raise ValueError("Tokenizer path escapes checkpoint directory")
        files[str(item.resolve())] = digest
    verify_files(files)
    return {"directory": str(directory.resolve()), "checkpoint_sha256": expected_sha, "files": files,
            "adaptation_steps": 1000, "upstream_training_step": checkpoint.get("step"),
            "encoder_adaptation": adaptation, "frozen_tensors_verified": len(frozen),
            "trainable_parameters": PARAMETERS, "model_kind": checkpoint.get("model_kind", "scratch")}


def capture_controls(root, protocol):
    path = Path(root) / protocol["frozen_control"]["campaign"]
    if sha256(path) != protocol["frozen_control"]["campaign_sha256"]:
        raise ValueError("Historical control campaign differs")
    control = read_json(path)
    if not control["complete"] or control["runtime_before"] != control["runtime_after"]:
        raise ValueError("Historical control source/accounting audit incomplete")
    files = {str(path.resolve()): sha256(path), **control["frozen_artifacts"]}
    for name, digest in AUDITS.items():
        files[str((Path(root) / name).resolve())] = digest
    verify_files(files)
    for name, digest in control["runtime_before"].items():
        if name != "retained_decoder_evaluate.py" and sha256(Path(__file__).with_name(name)) != digest:
            raise ValueError("Current inference/scoring source differs from audited controls")
    if set(control["datasets"]) != set(DATASETS) or set(control["models"]) != {"unchanged", *ADAPTED_ARMS}:
        raise ValueError("Historical model or dataset inventory differs")
    datasets, predictions = {}, {}
    for name, metadata in control["datasets"].items():
        rows, recorded = capture_dataset(metadata["path"], metadata["sha256"],
                                         metadata["source_rows"], metadata["selected_rows"])
        if recorded != metadata:
            raise ValueError("Historical ordered dataset selection differs")
        datasets[name] = (rows, metadata)
        for model, model_record in control["models"].items():
            matches = [p for p in control["passes"] if p["model"] == model and p["dataset"] == name]
            if len(matches) != 1:
                raise ValueError("Historical model/dataset pass missing or duplicated")
            predictions[model, name], bound = validate_control_pass(control, matches[0], path.parent,
                                                                    rows, metadata, model_record)
            files.update(bound)
    return datasets, predictions, files, control


def prepare(root, output, protocol_path, training_run):
    root, output, protocol_path, training_run = map(Path, (root, output, protocol_path, training_run))
    if output.exists():
        raise ValueError("Preserve earlier evaluation attempts")
    protocol = read_json(protocol_path)
    settings = protocol["evaluation"]
    if (settings["expected_new_predictions"], settings["window_max_tokens"],
            settings["window_overlap_tokens"], settings["threshold"], settings["batch_size"]) != (3248, 512, 64, .5, 16):
        raise ValueError("Evaluation settings differ from the declared operational contract")
    config_path, completion_path = training_run / "config.json", training_run / "completion.json"
    config, completion = read_json(config_path), read_json(completion_path)
    recipe = validate_training_identity(root, protocol_path, protocol, config, completion)
    datasets, controls, frozen, old = capture_controls(root, protocol)
    parent_path = root / protocol["initialization"]["checkpoint"]
    parent_sha = protocol["initialization"]["sha256"]
    if sha256(parent_path) != parent_sha or parent_sha != old["models"]["unchanged"]["checkpoint_sha256"]:
        raise ValueError("Parent differs from the unchanged historical reference")
    parent = torch.load(parent_path, weights_only=True, map_location="cpu")
    initial_sha = tensor_hash({name: value for name, value in parent["model_state"].items() if name.startswith(PREFIXES)})
    if any(completion["arms"][arm]["initial_trainable_sha256"] != initial_sha for arm in ADAPTED_ARMS):
        raise ValueError("Reported initial trainable tensors do not match the pinned parent")
    models = {arm: capture_adapted(training_run / arm, completion["arms"][arm]["checkpoint_sha256"],
                                   arm=arm, parent=parent, parent_sha=parent_sha, config_sha=sha256(config_path))
              for arm in ADAPTED_ARMS}
    for path in (protocol_path, config_path, completion_path, parent_path,
                 *(training_run / arm / "training.json" for arm in ADAPTED_ARMS)):
        frozen[str(path.resolve())] = sha256(path)
    for model in models.values():
        frozen.update(model["files"])
    frozen.update({str(Path(__file__).with_name(name).resolve()): digest for name, digest in sources().items()})
    if sum(len(rows) for rows, _ in datasets.values()) * len(models) != 3248:
        raise ValueError("Unexpected prediction denominator")
    verify_files(frozen)
    return protocol, recipe, models, datasets, controls, frozen


def run(root, output, protocol_path, training_run, *, device="cuda", threads=4, preflight_only=False):
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python":
        raise ValueError("This evaluation binds the Python decoder only")
    output = Path(output)
    try:
        protocol, recipe, models, datasets, controls, frozen = prepare(root, output, protocol_path, training_run)
    except Exception as exc:
        if not output.exists():
            output.mkdir(parents=True)
            write_json(output / "preflight-failure.json", {"complete": False, "model_calls": 0,
                        "error_type": type(exc).__name__, "error": str(exc)})
        raise
    if preflight_only:
        return {"preflight_passed": True, "new_models": len(models), "expected_new_predictions": 3248,
                "historical_control_passes": len(controls), "frozen_artifacts": len(frozen)}
    runtime = sources()
    output.mkdir(parents=True)
    campaign = {"complete": False, "scope": "Two new fixed-final models, four reused development sets, three audited historical controls",
                "code_state": code_state(), "runtime_before": runtime, "frozen_artifacts": frozen,
                "protocol": str(Path(protocol_path).resolve()), "protocol_sha256": sha256(protocol_path),
                "training_recipe": recipe, "models": models, "expected_new_predictions": 3248,
                "datasets": {name: m for name, (_, m) in datasets.items()},
                "passes": [{"model": name, "dataset": dataset, "status": "pending", "expected_rows": len(rows)}
                           for name in models for dataset, (rows, _) in datasets.items()]}
    write_json(output / "campaign.json", campaign)
    try:
        for name, record in models.items():
            model, tokenizer, _ = load_checkpoint(record["directory"], device)
            if any(p.is_floating_point() and p.dtype != torch.float32 for p in model.parameters()):
                raise ValueError("Require FP32 evaluation")
            for dataset, (rows, metadata) in datasets.items():
                item = next(p for p in campaign["passes"] if p["model"] == name and p["dataset"] == dataset)
                item["status"] = "running"; write_json(output / "campaign.json", campaign)
                target = output / name / dataset
                item.update(evaluate_dataset(model, tokenizer, rows, metadata, record, target, frozen,
                                             device=device, threads=threads, max_tokens=512, overlap_tokens=64))
                metrics = read_json(target.with_suffix(".metrics.json"))
                item["source_records_valid"] = not metrics["run_errors"] and not any(
                    example["proposal_errors"] for example in metrics["examples"])
                if not item["source_records_valid"]:
                    raise ValueError("Source-invalid prediction/proposal records; outputs preserved")
                predictions = read_rows(target.with_suffix(".jsonl"))
                lengths = {row["id"]: len(tokenizer.encode(row["text"]).input_ids) for row in rows}
                comparison = {reference: compare_predictions(rows, controls[reference, dataset], predictions, lengths)
                              for reference in ("unchanged", *ADAPTED_ARMS)}
                comparison_path = target.with_suffix(".comparison.json")
                write_json(comparison_path, comparison)
                item.update(status="complete", comparison=str(comparison_path), comparison_sha256=sha256(comparison_path))
                write_json(output / "campaign.json", campaign)
                print(json.dumps({"model": name, "dataset": dataset, "summary": item["summary"]}), flush=True)
            del model, tokenizer
            if device.startswith("cuda"):
                torch.cuda.empty_cache()
        verify_files(frozen)
        campaign.update(runtime_after=sources(), complete=sources() == runtime)
        campaign["processing_complete"] = all(item["summary"]["failure_messages"] == 0 for item in campaign["passes"])
        if not campaign["complete"]:
            raise ValueError("Evaluation source changed during campaign")
    except BaseException as exc:
        campaign.update(complete=False, error_type=type(exc).__name__, error=str(exc))
        raise
    finally:
        write_json(output / "campaign.json", campaign)
    return {"complete": True, "predictions": 3248, "campaign_sha256": sha256(output / "campaign.json")}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--protocol", type=Path, required=True)
    parser.add_argument("--training-run", type=Path, required=True)
    parser.add_argument("--device", choices=("cuda", "cpu"), default="cuda")
    parser.add_argument("--threads", type=int, default=4)
    parser.add_argument("--preflight-only", action="store_true")
    args = parser.parse_args()
    torch.set_num_threads(args.threads)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    os.environ.setdefault("TOKENIZERS_PARALLELISM", "false")
    os.environ["POSTE_OTP_DECODER"] = "python"
    print(json.dumps(run(args.root, args.output, args.protocol, args.training_run,
                         device=args.device, threads=args.threads, preflight_only=args.preflight_only)))


if __name__ == "__main__":
    main()
