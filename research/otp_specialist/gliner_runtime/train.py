"""Task-adapted incumbent control in an isolated Transformers-4 environment."""
from __future__ import annotations

import argparse
from dataclasses import asdict
import importlib.util
from importlib.metadata import version
import json
import math
import os
from pathlib import Path
import sys
import time

os.environ.setdefault("TOKENIZERS_PARALLELISM", "false")
os.environ.setdefault("HF_HUB_DISABLE_TELEMETRY", "1")
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from otp_specialist.experiment import code_state, read_rows, sha256, write_json, write_rows
from otp_specialist.evaluation import evaluate_predictions


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--train-limit", type=int, default=8000)
    parser.add_argument("--dev-limit", type=int, default=256)
    parser.add_argument("--epochs", type=int, default=3)
    parser.add_argument("--max-steps", type=int, default=-1)
    parser.add_argument("--batch-size", type=int, default=8)
    parser.add_argument("--seed", type=int, default=17)
    args = parser.parse_args()
    if min(args.train_limit, args.dev_limit, args.epochs, args.batch_size) < 1:
        parser.error("Training/dev limits, epochs, and batch size must be positive")
    if args.max_steps == 0 or args.max_steps < -1 or args.max_steps > 3000:
        parser.error("This bounded canary allows at most 3000 optimizer updates")
    if (args.output / "control.json").exists():
        parser.error("Use a new output directory to preserve the previous run")
    import torch
    from gliner2 import AutoExtractor
    from gliner2.training.data import InputExample
    from gliner2.training.trainer import ExtractorTrainer, TrainingConfig
    from huggingface_hub import snapshot_download

    torch.set_num_threads(4)
    torch.set_num_interop_threads(1)
    if not torch.cuda.is_available():
        raise RuntimeError("This declared control requires the local CUDA device")
    root = Path(__file__).resolve().parents[3]
    worker_path = root / "internal/otp/runtime/worker.py"
    spec = importlib.util.spec_from_file_location("incumbent_worker", worker_path)
    worker = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(worker)
    path = snapshot_download(repo_id=worker.MODEL, revision=worker.REVISION,
                             allow_patterns=["*.json", "*.safetensors"], local_files_only=True)
    model = AutoExtractor.from_pretrained(path)
    train_path, dev_path = args.data / "train.jsonl", args.data / "dev.jsonl"
    train = read_rows(train_path, {"train"})[:args.train_limit]
    dev = read_rows(dev_path, {"dev"})[:args.dev_limit]
    if not train or not dev:
        raise ValueError("Training and development subsets must be nonempty")
    if {r["family"] for r in train} & {r["family"] for r in dev}:
        raise ValueError("Training/development phrase families overlap")

    def examples(rows):
        return [InputExample(text=row["text"],
                             entities={worker.ENTITY: list(dict.fromkeys(
                                 s["text"] for s in row["spans"] if s["eligible"]))},
                             entity_descriptions=worker.SCHEMA) for row in rows]

    planned_steps = min(3000, math.ceil(len(train) / args.batch_size) * args.epochs)
    if args.max_steps > 0:
        planned_steps = min(planned_steps, args.max_steps)
    config = TrainingConfig(
        output_dir=str(args.output / "trainer"), num_epochs=args.epochs,
        max_steps=planned_steps, batch_size=args.batch_size, eval_batch_size=args.batch_size,
        encoder_lr=1e-5, task_lr=5e-4, fp16=False, bf16=True,
        eval_strategy="epoch", save_best=True, metric_for_best="eval_loss",
        report_to_wandb=False, num_workers=0, seed=args.seed, logging_steps=50,
    )
    write_json(args.output / "control.json", {
        "arguments": {k: str(v) if isinstance(v, Path) else v for k, v in vars(args).items()},
        "model": worker.MODEL, "revision": worker.REVISION, "code": code_state(),
        "script_sha256": sha256(Path(__file__)), "worker_sha256": sha256(worker_path),
        "train_sha256": sha256(train_path), "dev_sha256": sha256(dev_path),
        "train_rows": len(train), "dev_rows": len(dev), "torch": str(torch.__version__),
        "configuration": asdict(config), "planned_optimizer_updates": planned_steps,
        "environment": {name: version(name) for name in ("gliner2", "transformers", "tokenizers", "accelerate")},
        "lock_sha256": sha256(Path(__file__).with_name("uv.lock")),
        "subset_selection": "First N rows in each source file; no action-metric selection",
        "train_ids": [row["id"] for row in train], "dev_ids": [row["id"] for row in dev],
        "selection": "Upstream best checkpoint uses dev eval_loss, but reported action metrics evaluate final in-memory weights; this differs from specialist dev action selection",
        "supervision": "Eligible source values only; all other source candidates remain negative",
        "limitations": "Purpose veto is unchanged; extraction-only and full worker modes are both evaluated",
    })
    started = time.perf_counter()
    trainer = ExtractorTrainer(model, config)
    try:
        result = trainer.train(train_data=examples(train), eval_data=examples(dev))
    except Exception as exc:
        write_json(args.output / "failure.json", {
            "complete": False, "phase": "training", "error_type": type(exc).__name__,
            "error": str(exc), "elapsed_seconds": time.perf_counter() - started,
            "optimizer_updates": getattr(trainer, "global_step", 0),
        })
        raise
    training_seconds = time.perf_counter() - started
    write_json(args.output / "training_result.json", result)
    model.eval()
    for mode in ("extraction_only", "production_veto"):
        predictions = []
        for row in dev:
            try:
                with torch.inference_mode():
                    if mode == "production_veto":
                        matches = worker.extract(model, row["text"])
                    else:
                        matches = model.extract_entities_long(
                            row["text"], worker.SCHEMA, threshold=.5, chunk_size=384,
                            chunk_overlap=64, batch_size=2, include_confidence=True,
                            include_spans=True).get("entities", {}).get(worker.ENTITY, [])
                predictions.append({"id": row["id"], "spans": [
                    {"start": s["start"], "end": s["end"], "text": s["text"],
                     "score": s.get("confidence", 1.)} for s in matches]})
            except Exception as exc:
                predictions.append({"id": row["id"], "spans": [], "error": type(exc).__name__})
        report = evaluate_predictions(dev, predictions, threshold=.5)
        write_rows(args.output / f"{mode}.jsonl", predictions)
        write_json(args.output / f"{mode}.metrics.json", report)
        print(json.dumps({"mode": mode, "summary": report["summary"]}), flush=True)
    model.save_pretrained(str(args.output / "final_model"))
    write_json(args.output / "completion.json", {
        "complete": True, "elapsed_seconds": time.perf_counter() - started,
        "training_seconds": training_seconds,
        "peak_cuda_allocated_bytes": torch.cuda.max_memory_allocated(),
        "trainer_result": result, "evaluated_checkpoint": "final in-memory model",
    })


if __name__ == "__main__":
    main()
