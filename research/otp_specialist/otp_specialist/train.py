"""Bounded, reproducible scratch training with development-only selection."""

from __future__ import annotations

import argparse
from dataclasses import asdict
from datetime import datetime, timezone
import math
import os
from pathlib import Path
import random
import time

import numpy as np
import torch
from torch.nn import functional as F

from .decoding import build_boundary_targets
from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, source_hashes, write_json, write_rows
from .inference import load_checkpoint, predict_rows
from .model import HybridOTPModel, ModelConfig
from .schema import PURPOSES, STATUSES, validate_row
from .tokenization import ByteBPETokenizer


def set_seed(seed: int):
    random.seed(seed)
    np.random.seed(seed)
    torch.manual_seed(seed)
    if torch.cuda.is_available():
        torch.cuda.manual_seed_all(seed)


def span_targets(rows, metadata, device, corrupt_boundaries=False):
    """Gold spans and optional source-valid corrupted spans for purpose learning."""
    candidates = []
    for row, source in zip(rows, metadata, strict=True):
        spans = [(s["start"], s["end"], s["purpose"], s["status"]) for s in row["spans"]]
        if corrupt_boundaries:
            for span in row["spans"]:
                if span["end"] - span["start"] > 1:
                    spans.append((span["start"] + 1, span["end"], "other", "unresolved"))
        candidates.append([(source.byte_span(start, end), purpose, status)
                           for start, end, purpose, status in spans])
    count = max(1, max(map(len, candidates)))
    starts = torch.zeros((len(rows), count), dtype=torch.long, device=device)
    ends = torch.ones_like(starts)
    mask = torch.zeros_like(starts, dtype=torch.bool)
    purpose = torch.full_like(starts, -100)
    status = torch.full_like(starts, -100)
    for i, spans in enumerate(candidates):
        for j, ((start, end), role, state) in enumerate(spans):
            starts[i, j], ends[i, j], mask[i, j] = start, end, True
            purpose[i, j], status[i, j] = PURPOSES.index(role), STATUSES.index(state)
    return starts, ends, mask, purpose, status


def training_loss(boundary_logits, boundary_targets, heads, purpose, status):
    weights = boundary_logits.new_tensor([0.15, 1, 1, 1, 1])
    element = F.cross_entropy(boundary_logits.float().transpose(1, 2), boundary_targets,
                              weight=weights.float(), ignore_index=-100, reduction="none")
    valid = boundary_targets != -100
    boundary_loss = ((element * valid).sum(1) / valid.sum(1).clamp_min(1)).mean()
    has_spans = purpose != -100
    if has_spans.any():
        purpose_loss = F.cross_entropy(heads["purpose_logits"].float()[has_spans], purpose[has_spans])
        status_loss = F.cross_entropy(heads["status_logits"].float()[has_spans], status[has_spans])
    else:
        purpose_loss = heads["purpose_logits"].sum() * 0
        status_loss = heads["status_logits"].sum() * 0
    total = boundary_loss + purpose_loss + 0.25 * status_loss
    return total, {"boundary": float(boundary_loss.detach()), "purpose": float(purpose_loss.detach()),
                   "status": float(status_loss.detach())}


def shuffled_roles(rows, seed):
    """Preserve source geometry; remove purpose/status supervision signal."""
    rng = random.Random(seed)
    buckets = {}
    for row in rows:
        for span in row["spans"]:
            key = (len(span["text"]), span["text"].isdigit(), span["text"].isalpha())
            buckets.setdefault(key, []).append((span["purpose"], span["status"]))
    for values in buckets.values():
        rng.shuffle(values)
    changed = []
    for row in rows:
        copy = {**row, "spans": []}
        for span in row["spans"]:
            key = (len(span["text"]), span["text"].isdigit(), span["text"].isalpha())
            role, status = buckets[key].pop()
            copy["spans"].append({**span, "purpose": role, "status": status,
                                   "eligible": role in {"auth", "reset", "transaction"} and status == "current"})
        changed.append(copy)
    return changed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--epochs", type=int, default=3)
    parser.add_argument("--batch-size", type=int, default=32)
    parser.add_argument("--learning-rate", type=float, default=3e-4)
    parser.add_argument("--backbone-learning-rate", type=float, default=2e-5)
    parser.add_argument("--model-kind", choices=["scratch", "ettin"], default="scratch")
    parser.add_argument("--seed", type=int, default=17)
    parser.add_argument("--width", type=int, default=192)
    parser.add_argument("--hidden", type=int, default=768)
    parser.add_argument("--layers", type=int, default=4)
    parser.add_argument("--gated", action="store_true")
    parser.add_argument("--dropout", type=float, default=0.1)
    parser.add_argument("--vocab-size", type=int, default=8192)
    parser.add_argument("--device", default="cuda")
    parser.add_argument("--threads", type=int, default=4)
    parser.add_argument("--max-steps", type=int)
    parser.add_argument("--train-limit", type=int)
    parser.add_argument("--dev-limit", type=int)
    parser.add_argument("--evaluate-every", type=int, default=0, help="Steps; zero evaluates at epoch boundaries")
    parser.add_argument("--shuffle-purpose", action="store_true")
    parser.add_argument("--corrupt-boundaries", action="store_true")
    parser.add_argument("--teacher", type=Path)
    parser.add_argument("--kd-weight", type=float, default=0.5)
    args = parser.parse_args()
    if min(args.epochs, args.batch_size) < 1 or (args.max_steps is not None and args.max_steps < 1):
        parser.error("epochs, batch size, and any step limit must be positive")
    if args.shuffle_purpose and args.teacher:
        parser.error("Shuffled supervision control must not see true teacher labels")
    if (args.output / "config.json").exists():
        parser.error("Output already contains a run; use a new directory to preserve evidence")
    args.output.mkdir(parents=True, exist_ok=True)
    os.environ["TOKENIZERS_PARALLELISM"] = "false"
    torch.set_num_threads(args.threads)
    torch.set_num_interop_threads(1)
    set_seed(args.seed)
    device = torch.device(args.device)
    if device.type == "cuda" and not torch.cuda.is_available():
        raise RuntimeError("CUDA requested but unavailable; explicitly select CPU to change the experiment")
    train_path, dev_path = args.data / "train.jsonl", args.data / "dev.jsonl"
    train_rows = read_rows(train_path, {"train"})
    dev_rows = read_rows(dev_path, {"dev"})
    for row in train_rows + dev_rows:
        validate_row(row)
    if args.train_limit:
        train_rows = train_rows[:args.train_limit]
    if args.dev_limit:
        dev_rows = dev_rows[:args.dev_limit]
    if not train_rows or not dev_rows:
        raise ValueError("Training and development rows are both required")
    if {r["family"] for r in train_rows} & {r["family"] for r in dev_rows}:
        raise ValueError("Training/development families overlap")
    if args.model_kind == "ettin":
        from .pretrained import EttinConfig, EttinOTPModel, EttinTokenizer
        tokenizer = EttinTokenizer()
        tokenizer.save(args.output / "tokenizer")
        model = EttinOTPModel(EttinConfig(dropout=args.dropout)).to(device)
        config = model.config
        tokenizer_files = {str(p.relative_to(args.output)): sha256(p)
                           for p in sorted((args.output / "tokenizer").glob("*")) if p.is_file()}
        tokenizer_sha = tokenizer_files["tokenizer/tokenizer.json"]
    else:
        tokenizer = ByteBPETokenizer.train((row["text"] for row in train_rows), args.vocab_size)
        tokenizer.save(args.output / "tokenizer.json")
        config = ModelConfig(vocab_size=args.vocab_size, width=args.width, hidden=args.hidden,
                             layers=args.layers, gated=args.gated, dropout=args.dropout)
        model = HybridOTPModel(config).to(device)
        tokenizer_sha = sha256(args.output / "tokenizer.json")
        tokenizer_files = {"tokenizer.json": tokenizer_sha}
    teacher = teacher_tokenizer = None
    if args.teacher:
        teacher, teacher_tokenizer, _ = load_checkpoint(args.teacher, str(device))
    if args.shuffle_purpose:
        train_rows = shuffled_roles(train_rows, args.seed + 1)
    parameters = model.parameters()
    if args.model_kind == "ettin":
        parameters = [{"params": model.backbone.parameters(), "lr": args.backbone_learning_rate},
                      {"params": [p for n, p in model.named_parameters() if not n.startswith("backbone.")],
                       "lr": args.learning_rate}]
    optimizer = torch.optim.AdamW(parameters, lr=args.learning_rate, weight_decay=.01)
    steps_per_epoch = math.ceil(len(train_rows) / args.batch_size)
    total_steps = min(args.epochs * steps_per_epoch, args.max_steps or args.epochs * steps_per_epoch)
    warmup = max(1, int(.05 * total_steps))
    schedule = torch.optim.lr_scheduler.LambdaLR(
        optimizer, lambda step: (step + 1) / warmup if step < warmup else
        .5 * (1 + math.cos(math.pi * min(1, (step - warmup) / max(1, total_steps - warmup))))
    )
    bf16 = device.type == "cuda" and torch.cuda.is_bf16_supported()
    metadata = {
        "started_utc": datetime.now(timezone.utc).isoformat(),
        "arguments": {key: str(value) if isinstance(value, Path) else value for key, value in vars(args).items()},
        "model_config": asdict(config), "parameters": sum(p.numel() for p in model.parameters()),
        "actual_tokenizer_vocabulary": tokenizer.vocab_size,
        "train_rows": len(train_rows), "dev_rows": len(dev_rows),
        "train_sha256": sha256(train_path), "dev_sha256": sha256(dev_path),
        "tokenizer_sha256": tokenizer_sha, "tokenizer_files": tokenizer_files,
        "selection": "development exact-action accuracy then code F1 at fixed threshold 0.5",
        "code": code_state(), "source_hashes": source_hashes(),
        "torch": str(torch.__version__), "cuda": torch.version.cuda,
        "device": str(device), "device_name": torch.cuda.get_device_name(device) if device.type == "cuda" else "CPU",
        "mixed_precision": "bfloat16" if bf16 else "float32", "total_steps": total_steps,
        "teacher_sha256": sha256(args.teacher / "best.pt") if args.teacher else None,
        "evaluation_scope": "Synthetic pilot; calibration, certification and blind test are not accessed",
    }
    write_json(args.output / "config.json", metadata)
    best_key = (-1., -1.)
    step, log_rows, dev_history = 0, [], []
    started = time.perf_counter()
    rng = random.Random(args.seed)

    def evaluate(epoch):
        nonlocal best_key
        predictions = predict_rows(model, tokenizer, dev_rows, str(device), args.batch_size)
        report = evaluate_predictions(dev_rows, predictions, threshold=.5)
        summary = report["summary"]
        key = (summary["exact_action_accuracy"], summary["code_f1"])
        dev_history.append({"step": step, "epoch": epoch, "summary": summary})
        write_json(args.output / "development_history.json", dev_history)
        if key > best_key:
            best_key = key
            checkpoint = {"model_kind": args.model_kind, "model_config": asdict(config), "model_state": model.state_dict(),
                          "step": step, "epoch": epoch, "seed": args.seed,
                          "selection_summary": summary, "tokenizer_sha256": tokenizer_sha,
                          "tokenizer_files": tokenizer_files}
            torch.save(checkpoint, args.output / "best.pt")
            write_json(args.output / "best_dev_metrics.json", report)
            write_rows(args.output / "best_dev_predictions.jsonl", predictions)
        print({"event": "development", "step": step, "epoch": epoch,
               "exact_action_accuracy": key[0], "code_f1": key[1],
               "code_recall": summary["code_recall"], "failure_messages": summary["failure_messages"]}, flush=True)
        model.train()

    for epoch in range(1, args.epochs + 1):
        model.train()
        order = list(range(len(train_rows)))
        rng.shuffle(order)
        for offset in range(0, len(order), args.batch_size):
            rows = [train_rows[i] for i in order[offset:offset + args.batch_size]]
            batch = tokenizer.encode_batch([r["text"] for r in rows], device=device)
            targets = build_boundary_targets(batch["metadata"], [r["spans"] for r in rows]).to(device)
            starts, ends, mask, purpose, status = span_targets(rows, batch["metadata"], device, args.corrupt_boundaries)
            optimizer.zero_grad(set_to_none=True)
            with torch.autocast(device_type=device.type, dtype=torch.bfloat16, enabled=bf16):
                features = model.encode(batch)
                heads = model.classify(features, starts, ends, mask)
                loss, parts = training_loss(features.boundary_logits, targets, heads, purpose, status)
                if teacher is not None and mask.any():
                    with torch.no_grad():
                        teacher_batch = teacher_tokenizer.encode_batch([r["text"] for r in rows], device=device)
                        teacher_features = teacher.encode(teacher_batch)
                        teacher_heads = teacher.classify(teacher_features, starts, ends, mask)
                    temperature = 2.
                    # Known gold outranks teacher guesses. Synthetic corrupted
                    # boundaries are supervised negatives, never KD targets.
                    kd_mask = mask & (teacher_heads["purpose_logits"].argmax(-1) == purpose)
                    for index, row in enumerate(rows):
                        kd_mask[index, len(row["spans"]):] = False
                    if kd_mask.any():
                        distillation = F.kl_div(
                            F.log_softmax(heads["purpose_logits"].float()[kd_mask] / temperature, -1),
                            F.softmax(teacher_heads["purpose_logits"].float()[kd_mask] / temperature, -1),
                            reduction="batchmean") * temperature ** 2
                        loss = loss + args.kd_weight * min(1, (step + 1) / max(1, total_steps * .1)) * distillation
                        parts["distillation"] = float(distillation.detach())
                    parts["distilled_spans"] = int(kd_mask.sum())
            if not torch.isfinite(loss):
                raise RuntimeError(f"Non-finite loss at step {step}")
            loss.backward()
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), 1., error_if_nonfinite=True)
            optimizer.step()
            schedule.step()
            step += 1
            record = {"step": step, "epoch": epoch, "loss": float(loss.detach()), **parts,
                      "gradient_norm": float(norm), "learning_rate": schedule.get_last_lr()[0],
                      "elapsed_seconds": time.perf_counter() - started}
            log_rows.append(record)
            if step == 1 or step % 25 == 0:
                write_rows(args.output / "training.jsonl", log_rows)
                print({"event": "training", **record}, flush=True)
            if args.evaluate_every and step % args.evaluate_every == 0:
                evaluate(epoch)
            if step >= total_steps:
                break
        if not dev_history or dev_history[-1]["step"] != step:
            evaluate(epoch)
        if step >= total_steps:
            break
    write_rows(args.output / "training.jsonl", log_rows)
    write_json(args.output / "completion.json", {
        "complete": True, "steps": step, "elapsed_seconds": time.perf_counter() - started,
        "best_development_key": best_key, "checkpoint_sha256": sha256(args.output / "best.pt"),
        "peak_cuda_allocated_bytes": torch.cuda.max_memory_allocated(device) if device.type == "cuda" else None,
        "status": "trained; final calibration and held-out evaluation pending",
    })


if __name__ == "__main__":
    main()
