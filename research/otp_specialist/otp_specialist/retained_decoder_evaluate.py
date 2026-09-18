"""Fixed, provenance-bound development evaluation of retained decoder updates.

The original extractor, window merge and score are used unchanged. This is a
quality comparison on reused development sets, never a latency benchmark.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
from importlib.metadata import version
import json
import math
import os
from pathlib import Path
import time

import torch

from .evaluation import evaluate_predictions
from .experiment import code_state, sha256, write_json, write_rows
from .inference import load_checkpoint, predict_rows
from .schema import validate_row


RUNTIME_FILES = ("retained_decoder_evaluate.py", "inference.py", "model.py", "pretrained.py",
                 "tokenization.py", "source_alignment.py", "decoding.py", "windowing.py",
                 "tags.py", "schema.py", "evaluation.py", "experiment.py")
DATASETS = {
    "natural-dev": ("fixtures/natural_development.jsonl", "47e3d4feca2753957dcc5b5ef15122c54c64eb633b74a9f477fdd1537cb63616", 120, 120),
    "v2-dev1024": ("artifacts/dataset-v2/dev.jsonl", "35fc49a204bdf5acf46b7c5102d32666db3b0b7039f1c1cdf17417a5546b4378", 8000, 1024),
    "evidence-dev": ("artifacts/evidence-v3-canary-v2/dev.jsonl", "1fb5f2a1bda106a28db836d8289748b9e8e976f86a1b35045388d4fa3d99b717", 400, 400),
    "mechanism": ("artifacts/evidence-v3-canary-v2/mechanism.jsonl", "ac79e729a4902c8d2aab040525cc210145e4d5f3c2d4b5c7a177af4cdbcccee5", 80, 80),
}
ADAPTED_ARMS = ("old_auxiliary_control", "audited_teacher_auxiliary")


def digest_json(value):
    return hashlib.sha256(json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def runtime_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in RUNTIME_FILES}


def seed_checkpoint_directory(root, registered_path):
    path = Path(root) / registered_path
    if path.name != "best.pt":
        raise ValueError("The registered seed must name its exact best.pt checkpoint")
    return path.parent


def verify_files(files):
    if any(not Path(path).is_file() or sha256(path) != digest for path, digest in files.items()):
        raise ValueError("A frozen model, tokenizer, dataset, or protocol artifact changed")


def capture_dataset(path, expected_sha, source_count, selected_count):
    path = Path(path)
    if sha256(path) != expected_sha:
        raise ValueError("Development source hash differs from the frozen input")
    lines = [line for line in path.read_text().splitlines() if line.strip()]
    if len(lines) != source_count or not 0 < selected_count <= source_count:
        raise ValueError("Development source/selection count differs from the protocol")
    selected = [json.loads(line) for line in lines[:selected_count]]
    for row in selected:
        validate_row(row)
        if row["split"] != "dev":
            raise ValueError("Only authorized development rows may be evaluated")
    ids = [row["id"] for row in selected]
    if len(ids) != len(set(ids)):
        raise ValueError("Development IDs must be unique")
    if sha256(path) != expected_sha:
        raise ValueError("Development source changed while reading")
    return selected, {"path": str(path.resolve()), "sha256": expected_sha,
                      "source_rows": source_count, "selected_rows": selected_count,
                      "selection": "first selected_rows nonempty JSONL rows in frozen file order",
                      "ordered_ids_sha256": digest_json(ids), "selected_rows_sha256": digest_json(selected)}


def capture_checkpoint(directory, expected_sha, *, arm="unchanged", parent_sha=None, config_sha=None, expected_steps=250):
    directory = Path(directory)
    path = directory / "best.pt"
    if sha256(path) != expected_sha:
        raise ValueError("Checkpoint differs from the frozen model")
    checkpoint = torch.load(path, map_location="cpu", weights_only=True)
    tokenizers = checkpoint.get("tokenizer_files")
    if tokenizers is None:
        tokenizers = {"tokenizer.json": checkpoint["tokenizer_sha256"]}
    files = {str(path.resolve()): expected_sha}
    for name, expected in tokenizers.items():
        item = directory / name
        if not item.resolve().is_relative_to(directory.resolve()):
            raise ValueError("Tokenizer path escapes the checkpoint directory")
        files[str(item.resolve())] = expected
    verify_files(files)
    adaptation = checkpoint.get("retained_decoder_adaptation")
    if arm == "unchanged":
        if adaptation is not None:
            raise ValueError("Unchanged model unexpectedly contains adaptation metadata")
        steps = 0
    else:
        if (arm not in ADAPTED_ARMS or not adaptation or adaptation.get("arm") != arm
                or adaptation.get("steps") != expected_steps or adaptation.get("parent_sha256") != parent_sha
                or adaptation.get("config_sha256") != config_sha):
            raise ValueError("Adaptation metadata does not identify the registered fixed-step arm")
        steps = adaptation["steps"]
    return {"directory": str(directory.resolve()), "checkpoint_sha256": expected_sha, "files": files,
            "adaptation_steps": steps, "upstream_training_step": checkpoint.get("step"),
            "step_note": "adaptation_steps describes this experiment; upstream_training_step is inherited seed metadata",
            "retained_decoder_adaptation": adaptation, "model_kind": checkpoint.get("model_kind", "scratch")}


def accounting(rows, predictions):
    expected = {row["id"] for row in rows}
    ids = [row.get("id") for row in predictions if isinstance(row, dict)]
    valid = [identifier for identifier in ids if isinstance(identifier, str)]
    return {"expected_rows": len(rows), "prediction_rows": len(predictions), "unique_prediction_ids": len(set(valid)),
            "missing_ids": len(expected - set(valid)), "unexpected_ids": len(set(valid) - expected),
            "complete": len(predictions) == len(valid) == len(set(valid)) == len(rows) and set(valid) == expected}


def evaluate_dataset(model, tokenizer, rows, dataset, model_record, target, frozen_files, *, device="cuda", threads=4,
                     max_tokens=512, overlap_tokens=64):
    target = Path(target)
    paths = {kind: target.with_suffix(suffix) for kind, suffix in
             (("predictions", ".jsonl"), ("metrics", ".metrics.json"), ("provenance", ".provenance.json"))}
    if any(path.exists() for path in paths.values()):
        raise ValueError("Preserve existing evaluation outputs")
    verify_files(frozen_files)
    before = runtime_hashes()
    provenance = {"complete": False, "started_utc": datetime.now(timezone.utc).isoformat(),
                  "dataset": dataset, "model": model_record, "runtime_before": before,
                  "frozen_artifacts": frozen_files, "threshold": .5, "batch_size": 16,
                  "max_tokens": max_tokens, "overlap_tokens": overlap_tokens, "decoder": "python", "device": device,
                  "threads": threads, "precision": "FP32, no autocast, highest matmul precision, TF32 disabled",
                  "scope": "Fixed final quality evaluation on reused development; no latency or SOTA claim"}
    write_json(paths["provenance"], provenance)
    started = time.perf_counter()
    try:
        predictions = predict_rows(model, tokenizer, rows, device=device, batch_size=16,
                                   max_tokens=max_tokens, overlap_tokens=overlap_tokens)
        # Missing/duplicate/error rows stay in evaluator denominators, and also
        # fail the independent identity accounting rather than disappearing.
        metrics = evaluate_predictions(rows, predictions, threshold=.5)
        write_rows(paths["predictions"], predictions)
        write_json(paths["metrics"], metrics)
        provenance.update(accounting=accounting(rows, predictions), predictions_sha256=sha256(paths["predictions"]),
                          metrics_sha256=sha256(paths["metrics"]), runtime_after=runtime_hashes())
        verify_files(frozen_files)
        provenance["complete"] = provenance["runtime_after"] == before and provenance["accounting"]["complete"]
        if not provenance["complete"]:
            raise RuntimeError("Runtime or prediction identity accounting changed; partial evidence preserved")
    except Exception as error:
        provenance.update(complete=False, error_type=type(error).__name__, error=str(error))
        raise
    finally:
        provenance["elapsed_seconds"] = time.perf_counter() - started
        write_json(paths["provenance"], provenance)
    return {"summary": metrics["summary"], "accounting": provenance["accounting"],
            "predictions": str(paths["predictions"]), "predictions_sha256": provenance["predictions_sha256"],
            "provenance_sha256": sha256(paths["provenance"]), "adaptation_steps": model_record["adaptation_steps"]}


def validate_training_recipe(root, protocol_path, protocol, config):
    """Bind optimizer/update identity to its prospective protocol; reject canaries."""
    expected_steps = protocol["training"]["updates"]
    expected_lr = protocol["training"]["learning_rate"]
    expected_recipe = protocol["training"].get("recipe", "initial250")
    recorded_path = Path(config["protocol"])
    if not recorded_path.is_absolute():
        recorded_path = Path(root) / recorded_path
    if (type(expected_steps) is not int or expected_steps <= 4
            or not isinstance(expected_lr, (float, int)) or not math.isfinite(expected_lr) or expected_lr <= 0
            or config["steps"] != expected_steps or config["learning_rate"] != expected_lr
            or config["threshold"] != .5 or config["execution_only_canary"]
            or config.get("recipe", "initial250") != expected_recipe
            or recorded_path.resolve() != Path(protocol_path).resolve()):
        raise ValueError("Training recipe differs from the registered update/LR/protocol or is a canary")
    if "protocol_sha256" in config and config["protocol_sha256"] != sha256(protocol_path):
        raise ValueError("Training protocol hash differs from the recorded contract")
    return {"updates": expected_steps, "learning_rate": expected_lr, "recipe": expected_recipe,
            "protocol": str(Path(protocol_path).resolve()), "protocol_sha256": sha256(protocol_path)}


def run_evaluation(root, output, *, device="cuda", threads=4, protocol_path=None, adaptation_run=None):
    root, output = Path(root), Path(output)
    if output.exists():
        raise ValueError("Preserve previous campaign attempts; use a new output directory")
    protocol_path = Path(protocol_path) if protocol_path is not None else root / "experiments/retained_decoder_data_v3.json"
    protocol = json.loads(protocol_path.read_text())
    adaptation_run = Path(adaptation_run) if adaptation_run is not None else root / "runs/retained-decoder-data-v3-seed17"
    completion_path, config_path = adaptation_run / "completion.json", adaptation_run / "config.json"
    completion, config = json.loads(completion_path.read_text()), json.loads(config_path.read_text())
    recipe = validate_training_recipe(root, protocol_path, protocol, config)
    if not completion["complete"]:
        raise ValueError("Evaluation requires a completed registered training pair")
    initial, orders = None, None
    for arm in ADAPTED_ARMS:
        trained = completion["arms"][arm]
        if trained["steps"] != recipe["updates"] or trained["trainable_parameters"] != 17163 or trained["frozen_tensors_unchanged"] != 61:
            raise ValueError("Unexpected trained/frozen parameter or update accounting")
        if initial is None:
            initial, orders = trained["initial_head_sha256"], trained["order_sha256"]
        if trained["initial_head_sha256"] != initial or trained["order_sha256"] != orders:
            raise ValueError("Adapted arms do not share initialization and sampling")
    parent_sha = protocol["initialization"]["sha256"]
    models = {"unchanged": capture_checkpoint(seed_checkpoint_directory(root, protocol["initialization"]["checkpoint"]), parent_sha)}
    for arm in ADAPTED_ARMS:
        models[arm] = capture_checkpoint(adaptation_run / arm, completion["arms"][arm]["checkpoint_sha256"],
                                         arm=arm, parent_sha=parent_sha, config_sha=sha256(config_path), expected_steps=recipe["updates"])
    datasets = {name: capture_dataset(root / filename, digest, total, selected)
                for name, (filename, digest, total, selected) in DATASETS.items()}
    frozen_files = {str(path.resolve()): sha256(path) for path in (protocol_path, completion_path, config_path)}
    frozen_files.update({metadata["path"]: metadata["sha256"] for _, metadata in datasets.values()})
    for model in models.values():
        frozen_files.update(model["files"])
    for arm in ADAPTED_ARMS:
        path = adaptation_run / arm / "training.json"
        frozen_files[str(path.resolve())] = sha256(path)
    runtime = runtime_hashes()
    output.mkdir(parents=True)
    campaign = {"complete": False, "scope": "Three frozen models; four reused development sets; no latency claim",
                "code_state": code_state(), "runtime_before": runtime, "frozen_artifacts": frozen_files,
                "models": models, "datasets": {name: metadata for name, (_, metadata) in datasets.items()},
                "training_recipe": recipe, "adaptation_run": str(adaptation_run.resolve()),
                "expected_rows_per_model": 1624, "expected_total_rows": 4872, "threshold": .5,
                "versions": {name: version(name) for name in ("torch", "numpy", "tokenizers", "transformers")},
                "passes": [{"model": name, "dataset": dataset, "expected_rows": len(rows), "status": "pending"}
                           for name in models for dataset, (rows, _) in datasets.items()]}
    write_json(output / "campaign.json", campaign)
    try:
        for name, record in models.items():
            verify_files(frozen_files)
            model, tokenizer, _ = load_checkpoint(record["directory"], device)
            if any(p.is_floating_point() and p.dtype != torch.float32 for p in model.parameters()):
                raise ValueError("Evaluation requires unchanged FP32 precision")
            for dataset_name, (rows, metadata) in datasets.items():
                item = next(p for p in campaign["passes"] if p["model"] == name and p["dataset"] == dataset_name)
                item["status"] = "running"; write_json(output / "campaign.json", campaign)
                item.update(evaluate_dataset(model, tokenizer, rows, metadata, record, output / name / dataset_name,
                                             frozen_files, device=device, threads=threads))
                item["status"] = "complete"; write_json(output / "campaign.json", campaign)
                print(json.dumps({"model": name, "dataset": dataset_name, "adaptation_steps": record["adaptation_steps"],
                                  "summary": item["summary"]}), flush=True)
            del model, tokenizer
            if device.startswith("cuda"):
                torch.cuda.empty_cache()
        verify_files(frozen_files)
        campaign["runtime_after"] = runtime_hashes()
        campaign["complete"] = campaign["runtime_after"] == runtime and all(p["status"] == "complete" for p in campaign["passes"])
        if not campaign["complete"]:
            raise RuntimeError("Campaign source or completion accounting changed")
    except Exception as error:
        campaign.update(complete=False, error_type=type(error).__name__, error=str(error))
        for item in campaign["passes"]:
            if item["status"] == "running":
                item["status"] = "failed"
        raise
    finally:
        write_json(output / "campaign.json", campaign)
    return campaign


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path("research/otp_specialist"))
    parser.add_argument("--protocol", type=Path, help="Explicit prospective protocol; defaults to initial250")
    parser.add_argument("--adaptation-run", type=Path, help="Completed matched run directory; defaults to the initial250 pair")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", choices=("cuda", "cpu"), default="cuda")
    parser.add_argument("--threads", type=int, default=4)
    args = parser.parse_args()
    if args.threads < 1:
        parser.error("Threads must be positive")
    os.environ["POSTE_OTP_DECODER"] = "python"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"
    torch.set_num_threads(args.threads)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    if args.device == "cuda" and not torch.cuda.is_available():
        raise RuntimeError("Requested CUDA evaluation is unavailable")
    existed_before = args.output.exists()
    try:
        run_evaluation(args.root, args.output, device=args.device, threads=args.threads,
                       protocol_path=args.protocol, adaptation_run=args.adaptation_run)
    except Exception as error:
        if not existed_before and not (args.output / "campaign.json").exists():
            write_json(args.output / "preflight-failure.json", {
                "complete": False, "phase": "preflight", "model_calls": 0,
                "error_type": type(error).__name__, "error": str(error),
                "code_state": code_state(), "source_sha256": runtime_hashes(),
                "expected_rows_per_model": 1624, "expected_total_rows": 4872})
        raise


if __name__ == "__main__":
    main()
