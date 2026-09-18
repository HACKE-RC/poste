"""Evaluate frozen FP32 specialists against hash-pinned external test JSONL.

No training, threshold search, source rewriting, or automatic retry is performed.
One --model per invocation permits clean CPU measurements between GPU jobs.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
from importlib.metadata import version
import json
import os
from pathlib import Path
import time

from .evaluation import evaluate_predictions
from .experiment import read_rows, sha256, write_json, write_rows


RUNTIME_FILES = ("public_evaluate.py", "inference.py", "model.py", "pretrained.py",
                 "tokenization.py", "decoding.py", "windowing.py", "tags.py", "schema.py",
                 "evaluation.py", "experiment.py")


def runtime_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in RUNTIME_FILES}


def verify_model(directory: Path, frozen: dict) -> dict:
    expected = {"best.pt": frozen["checkpoint_sha256"], "config.json": frozen["config_sha256"],
                "completion.json": frozen["completion_sha256"], **frozen["tokenizer_files"]}
    actual = {}
    for name, digest in expected.items():
        path = directory / name
        if not path.resolve().is_relative_to(directory.resolve()):
            raise ValueError("Frozen model paths must remain inside the checkpoint directory")
        if not path.is_file() or sha256(path) != digest:
            raise ValueError(f"Frozen model artifact mismatch: {name}")
        actual[name] = digest
    return actual


def verify_dataset(path: Path, expected: str) -> tuple[list[dict], dict]:
    before = sha256(path)
    if before != expected:
        raise ValueError("Frozen input dataset hash mismatch")
    rows = read_rows(path, {"test"})
    if sha256(path) != before:
        raise ValueError("Input dataset changed while being read")
    ids = [row.get("id") for row in rows]
    if any(not isinstance(identifier, str) or not identifier for identifier in ids) or len(set(ids)) != len(ids):
        raise ValueError("Frozen gold rows require unique nonempty IDs")
    return rows, {"path": str(path), "sha256": before, "rows": len(rows), "unique_ids": len(set(ids))}


def prediction_accounting(rows, predictions):
    gold_ids = {row["id"] for row in rows}
    ids = [row.get("id") for row in predictions if isinstance(row, dict)]
    valid = [identifier for identifier in ids if isinstance(identifier, str)]
    return {"gold_rows": len(rows), "prediction_rows": len(predictions),
            "unique_prediction_ids": len(set(valid)), "missing_ids": len(gold_ids - set(valid)),
            "extra_ids": len(set(valid) - gold_ids),
            "complete": len(predictions) == len(valid) == len(set(valid)) == len(rows)
                        and set(valid) == gold_ids}


def _named(value):
    name, separator, value = value.partition("=")
    if not separator or not name or not value or Path(name).name != name or name in (".", ".."):
        raise argparse.ArgumentTypeError("Use a simple NAME=VALUE")
    return name, value


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--freeze", type=Path, required=True)
    parser.add_argument("--runs", type=Path, default=Path("research/otp_specialist/runs"))
    parser.add_argument("--model", action="append", help="Evaluate named frozen models; defaults to all")
    parser.add_argument("--dataset", action="append", type=_named, required=True, metavar="NAME=PATH")
    parser.add_argument("--expected-sha", action="append", type=_named, required=True, metavar="NAME=SHA256")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", default="cuda")
    parser.add_argument("--batch-size", type=int, default=64)
    parser.add_argument("--threads", type=int, default=4)
    args = parser.parse_args()
    if min(args.batch_size, args.threads) < 1:
        parser.error("Batch size and CPU thread count must be positive")
    freeze_sha = sha256(args.freeze)
    freeze = json.loads(args.freeze.read_text())
    if freeze.get("threshold") != .5:
        parser.error("This public comparison requires the preregistered threshold0.5")
    models = {item["name"]: item for item in freeze["models"]}
    selected = args.model or list(models)
    if len(set(selected)) != len(selected) or set(selected) - set(models):
        parser.error("Requested models must be unique members of the freeze")
    if any(Path(name).name != name or name in (".", "..") for name in selected):
        parser.error("Model names must be simple directory names")
    dataset_paths, expected = dict(args.dataset), dict(args.expected_sha)
    if (len(dataset_paths) != len(args.dataset) or len(expected) != len(args.expected_sha)
            or set(dataset_paths) != set(expected)):
        parser.error("Each dataset requires one distinct path and expected SHA256")
    datasets = {name: verify_dataset(Path(path), expected[name]) for name, path in dataset_paths.items()}
    for model_name in selected:
        for dataset_name in datasets:
            target = args.output / model_name / dataset_name
            if any(target.with_suffix(suffix).exists()
                   for suffix in (".jsonl", ".metrics.json", ".provenance.json")):
                parser.error("Existing evaluation evidence will not be overwritten; use a new output directory")
    os.environ["POSTE_OTP_DECODER"] = "python"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"
    import torch
    from .inference import load_checkpoint, predict_rows
    torch.set_num_threads(args.threads)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    if args.device.startswith("cuda") and not torch.cuda.is_available():
        raise RuntimeError("CUDA quality evaluation requested but unavailable")
    for model_name in selected:
        directory = args.runs / model_name
        model_before = verify_model(directory, models[model_name])
        model, tokenizer, checkpoint = load_checkpoint(directory, args.device)
        if any(parameter.is_floating_point() and parameter.dtype != torch.float32 for parameter in model.parameters()):
            raise RuntimeError("Frozen checkpoint did not load as FP32")
        for dataset_name, (rows, dataset_before) in datasets.items():
            target = args.output / model_name / dataset_name
            before = runtime_hashes()
            provenance = {
                "started_utc": datetime.now(timezone.utc).isoformat(), "complete": False,
                "freeze_path": str(args.freeze), "freeze_sha256": freeze_sha,
                "model": model_name, "checkpoint_step": checkpoint["step"], "model_before": model_before,
                "dataset": dataset_name, "input_before": dataset_before, "runtime_before": before,
                "threshold": .5, "precision": "FP32; no autocast; highest matmul precision; cuDNN TF32 disabled",
                "device": args.device, "batch_size": args.batch_size, "threads": args.threads,
                "decoder": "python", "window_tokens": 512, "overlap_tokens": 64,
                "versions": {name: version(name) for name in ("torch", "numpy", "transformers", "tokenizers")},
                "scope": "Frozen public test quality evaluation; no training/calibration; wall time is not CPU latency evidence",
            }
            write_json(target.with_suffix(".provenance.json"), provenance)
            started = time.perf_counter()
            try:
                predictions = predict_rows(model, tokenizer, rows, args.device, args.batch_size)
                report = evaluate_predictions(rows, predictions, threshold=.5)
                write_rows(target.with_suffix(".jsonl"), predictions)
                write_json(target.with_suffix(".metrics.json"), report)
                provenance.update(accounting=prediction_accounting(rows, predictions),
                                  elapsed_seconds=time.perf_counter() - started,
                                  predictions_sha256=sha256(target.with_suffix(".jsonl")),
                                  metrics_sha256=sha256(target.with_suffix(".metrics.json")),
                                  input_after_sha256=sha256(Path(dataset_paths[dataset_name])),
                                  model_after=verify_model(directory, models[model_name]),
                                  runtime_after=runtime_hashes(), freeze_after_sha256=sha256(args.freeze))
                unchanged = (provenance["input_after_sha256"] == dataset_before["sha256"]
                             and provenance["model_after"] == model_before
                             and provenance["runtime_after"] == before
                             and provenance["freeze_after_sha256"] == freeze_sha)
                provenance["complete"] = unchanged and provenance["accounting"]["complete"]
                write_json(target.with_suffix(".provenance.json"), provenance)
                if not provenance["complete"]:
                    raise RuntimeError("Frozen inputs/runtime or prediction accounting changed; partial evidence preserved")
                print(json.dumps({"model": model_name, "dataset": dataset_name,
                                  "summary": report["summary"], "accounting": provenance["accounting"]}), flush=True)
            except Exception as error:
                provenance.update(complete=False, error_type=type(error).__name__, error=str(error),
                                  elapsed_seconds=time.perf_counter() - started)
                write_json(target.with_suffix(".provenance.json"), provenance)
                raise
        del model, tokenizer
        if args.device.startswith("cuda"):
            torch.cuda.empty_cache()


if __name__ == "__main__":
    main()
