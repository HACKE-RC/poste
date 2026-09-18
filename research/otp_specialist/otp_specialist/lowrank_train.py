"""Recover rank-constrained input embeddings through an otherwise frozen Ettin.

This first capacity control matches frozen-teacher window representations and
boundary distributions. It never assigns whole-message status labels to crops.
It does not implement the later counterfactual or global evidence objective.
Invoke explicitly only after coordinating an experiment slot; importing is inert.
"""

from __future__ import annotations

import argparse
from collections import defaultdict
from datetime import datetime, timezone
import math
import os
from pathlib import Path
import random
import time

import torch
from torch.nn import functional as F

from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint, predict_rows
from .lowrank_embedding import LowRankEmbedding, replace_ettin_embedding
from .schema import validate_row
from .windowing import split_text


SOURCE_FILES = ("lowrank_train.py", "lowrank_embedding.py", "inference.py", "pretrained.py",
                "model.py", "tokenization.py", "source_alignment.py", "windowing.py",
                "decoding.py", "tags.py", "evaluation.py", "schema.py", "experiment.py")


def load_recovery_rows(directory):
    result = {}
    for split in ("train", "dev"):
        rows = read_rows(Path(directory) / f"{split}.jsonl", {split})
        if not rows:
            raise ValueError(f"Empty {split} dataset")
        for row in rows:
            validate_row(row)
        if len({row["id"] for row in rows}) != len(rows):
            raise ValueError(f"Duplicate {split} row ID")
        result[split] = rows
    for field in ("id", "scene_id", "family"):
        if {r[field] for r in result["train"]} & {r[field] for r in result["dev"]}:
            raise ValueError(f"Training/development {field} overlap")
    return result


def plan_training_windows(rows, tokenizer, max_tokens=512, overlap_tokens=64):
    """Each scene gets equal mass, then each view, then each complete window.

    Records contain text/source identity only. No gold purpose/status or evidence
    annotation can become a cropped target through this interface.
    """
    groups = defaultdict(list)
    for row in rows:
        groups[row["scene_id"]].append(row)
    planned = {}
    for scene_id, views in groups.items():
        records = []
        for row in views:
            windows = split_text(row["text"], tokenizer, max_tokens, overlap_tokens)
            for index, window in enumerate(windows):
                records.append({"id": row["id"], "window": index, "text": window.text,
                                "source_start": window.start, "source_end": window.end,
                                "mass": 1 / (len(views) * len(windows))})
        planned[scene_id] = records
    return planned


def recovery_loss(student, teacher, batch, *, feature_weight=1., boundary_weight=1.):
    """Return per-window losses, masking padding before any reduction."""
    token_mask = batch["attention_mask"].bool()
    byte_mask = batch["byte_mask"].bool()
    reference = teacher.projected_semantic.detach().float()
    squared = (student.projected_semantic.float() - reference).square().mean(-1)
    count = token_mask.sum(-1).clamp_min(1)
    energy = (reference.square().mean(-1) * token_mask).sum(-1) / count
    feature = (squared * token_mask).sum(-1) / count / energy.clamp_min(1e-4)
    reference_logits = teacher.boundary_logits.detach().float()
    boundary = F.kl_div(student.boundary_logits.float().log_softmax(-1),
                        reference_logits.softmax(-1), reduction="none").sum(-1)
    boundary = (boundary * byte_mask).sum(-1) / byte_mask.sum(-1).clamp_min(1)
    loss = feature_weight * feature + boundary_weight * boundary
    return loss, {"feature": feature.detach(), "boundary": boundary.detach()}


def install_saved_factors(model, payload):
    original = model.backbone.get_input_embeddings()
    dimensions = (original.num_embeddings, original.embedding_dim, original.padding_idx)
    if dimensions != (payload["num_embeddings"], payload["embedding_dim"], payload["padding_idx"]):
        raise ValueError("Factor dimensions/padding do not match the source model")
    factor = LowRankEmbedding(*dimensions[:2], payload["rank"], dimensions[2],
                              dtype=original.weight.dtype, device=original.weight.device)
    factor.load_state_dict(payload["state_dict"], strict=True)
    if any(not torch.isfinite(p).all() for p in factor.parameters()):
        raise ValueError("Non-finite saved factors")
    if factor.padding_idx is not None and not torch.equal(factor.padding_embedding,
                                                         original.weight[factor.padding_idx]):
        raise ValueError("Saved padding vector differs from the immutable source")
    model.backbone.set_input_embeddings(factor)
    return factor


def factor_checkpoint(factor, backbone, backbone_sha, step, *, summary=None):
    return {"format": "research_lowrank_recovery_v1", "backbone_path": str(Path(backbone).resolve()),
            "source_checkpoint_sha256": backbone_sha, "rank": factor.rank,
            "num_embeddings": factor.num_embeddings, "embedding_dim": factor.embedding_dim,
            "padding_idx": factor.padding_idx, "step": step, "selection_summary": summary,
            "state_dict": {key: value.detach().cpu().clone() for key, value in factor.state_dict().items()}}


def load_recovered_checkpoint(directory, device="cpu", *, filename="best.pt", backbone=None):
    """Explicit research loader; shared production/checkpoint loaders are untouched."""
    payload = torch.load(Path(directory) / filename, map_location="cpu", weights_only=True)
    if payload.get("format") != "research_lowrank_recovery_v1":
        raise ValueError("Not a low-rank recovery artifact")
    path = Path(backbone or payload["backbone_path"])
    if sha256(path / "best.pt") != payload["source_checkpoint_sha256"]:
        raise ValueError("Frozen source checkpoint hash mismatch")
    model, tokenizer, _ = load_checkpoint(path, device)
    model.requires_grad_(False)
    install_saved_factors(model, payload)
    return model.eval(), tokenizer, payload


def run(args):
    if args.output.exists():
        raise ValueError("Preserve previous attempts; output directory must be new")
    if min(args.steps, args.groups_per_step, args.microbatch_windows, args.evaluate_every, args.threads) < 1:
        raise ValueError("Step/batch/evaluation/thread counts must be positive")
    if any(not math.isfinite(value) or value <= 0 for value in
           (args.learning_rate, args.feature_weight, args.boundary_weight)):
        raise ValueError("Learning rate and loss weights must be finite and positive")
    source_before = {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_FILES}
    input_hashes = {split: sha256(args.data / f"{split}.jsonl") for split in ("train", "dev")}
    os.environ["TOKENIZERS_PARALLELISM"] = "false"
    os.environ["POSTE_OTP_DECODER"] = "python"
    torch.set_num_threads(args.threads)
    torch.manual_seed(args.seed)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    if args.device.startswith("cuda") and not torch.cuda.is_available():
        raise ValueError("CUDA requested but unavailable; CPU is an explicit experiment choice")
    rows = load_recovery_rows(args.data)
    source_hash = sha256(args.backbone / "best.pt")
    teacher, tokenizer, source = load_checkpoint(args.backbone, "cpu")
    if source.get("model_kind") != "ettin":
        raise ValueError("Recovery currently supports only the frozen Ettin source")
    student, _, _ = load_checkpoint(args.backbone, "cpu")
    teacher.requires_grad_(False).eval()
    student.requires_grad_(False).eval()
    if args.initial_factors:
        payload = torch.load(args.initial_factors, map_location="cpu", weights_only=True)
        if payload["source_checkpoint_sha256"] != source_hash or payload["rank"] != args.rank:
            raise ValueError("Initial factors belong to a different checkpoint/rank")
        factor = install_saved_factors(student, payload)
    else:
        _, factor = replace_ettin_embedding(student, args.rank)
    teacher.to(args.device)
    student.to(args.device)
    factor_ids = {id(p) for p in factor.parameters()}
    if any(p.requires_grad != (id(p) in factor_ids) for p in student.parameters()):
        raise ValueError("Only the two embedding factors may require gradients")
    groups = plan_training_windows(rows["train"], tokenizer, args.max_tokens, args.overlap_tokens)
    config = {key: str(value) if isinstance(value, Path) else value for key, value in vars(args).items()}
    config.update(
        created_utc=datetime.now(timezone.utc).isoformat(), code_state=code_state(),
        source_hashes=source_before, backbone_sha256=source_hash,
        input_hashes=input_hashes,
        initial_factors_sha256=sha256(args.initial_factors) if args.initial_factors else None,
        train_rows=len(rows["train"]), train_scene_groups=len(groups),
        train_windows=sum(map(len, groups.values())), dev_rows=len(rows["dev"]),
        dev_scene_groups=len({row["scene_id"] for row in rows["dev"]}),
        teacher_parameters=sum(p.numel() for p in teacher.parameters()),
        student_parameters=sum(p.numel() for p in student.parameters()),
        trainable_parameters=sum(p.numel() for p in factor.parameters()),
        objective="per-window normalized projected-semantic MSE + boundary KL; equal scene/view/window mass",
        training_labels="No hard gold labels; complete source windows matched only to the same frozen teacher window",
        selection="dev exact-action accuracy, then fewer wrong nonempty actions, then fewer failures, earliest tie; threshold 0.5",
        scope="Capacity/recovery control only; teacher quality is not certified. No calibration, blind challenge, or public evaluation accessed.",
        precision="float32; model.eval keeps all dropout disabled while gradients reach factors",
        teacher_cache="none; frozen teacher forward once per visited training window",
        torch_version=str(torch.__version__), cuda_version=torch.version.cuda)
    args.output.mkdir(parents=True)
    write_json(args.output / "config.json", config)
    optimizer = torch.optim.AdamW(factor.parameters(), lr=args.learning_rate, weight_decay=0.)
    rng = random.Random(args.seed)
    schedule, cursor, epoch = [], 0, 0
    history, logs, best_key, best_step = [], [], None, 0
    visited_groups, visited_rows = set(), set()
    started = time.perf_counter()

    def save(name, step, summary=None):
        temporary = args.output / (name + ".tmp")
        torch.save(factor_checkpoint(factor, args.backbone, source_hash, step, summary=summary), temporary)
        temporary.replace(args.output / name)

    def evaluate(model, label, step):
        predictions = predict_rows(model, tokenizer, rows["dev"], args.device, args.microbatch_windows,
                                   args.max_tokens, args.overlap_tokens)
        report = evaluate_predictions(rows["dev"], predictions, threshold=.5)
        write_json(args.output / f"{label}.metrics.json", report)
        write_rows(args.output / f"{label}.predictions.jsonl", predictions)
        summary = report["summary"]
        history.append({"label": label, "step": step, "summary": summary})
        write_json(args.output / "development_history.json", history)
        return summary

    try:
        evaluate(teacher, "teacher", 0)
        initial = evaluate(student, "initial_rank", 0)
        save("initial.pt", 0, initial)
        save("best.pt", 0, initial)
        best_key = (initial["exact_action_accuracy"], -initial["wrong_nonempty_actions"], -initial["failure_messages"])
        for step in range(1, args.steps + 1):
            if cursor >= len(schedule):
                schedule = list(groups)
                rng.shuffle(schedule)
                cursor, epoch = 0, epoch + 1
            selected = schedule[cursor:cursor + args.groups_per_step]
            cursor += len(selected)
            windows = [record for key in selected for record in groups[key]]
            visited_groups.update(selected)
            visited_rows.update(record["id"] for record in windows)
            optimizer.zero_grad(set_to_none=True)
            totals = {"loss": 0., "feature": 0., "boundary": 0.}
            tokens = 0
            for offset in range(0, len(windows), args.microbatch_windows):
                part = windows[offset:offset + args.microbatch_windows]
                batch = tokenizer.encode_batch([r["text"] for r in part], device=args.device)
                mass = torch.tensor([r["mass"] / len(selected) for r in part], device=args.device)
                with torch.no_grad():
                    target = teacher.encode(batch)
                actual = student.encode(batch)
                per_window, parts = recovery_loss(actual, target, batch,
                    feature_weight=args.feature_weight, boundary_weight=args.boundary_weight)
                loss = (per_window * mass).sum()
                if not torch.isfinite(loss):
                    raise ValueError("Non-finite recovery loss")
                loss.backward()
                totals["loss"] += float(loss.detach())
                for key in parts:
                    totals[key] += float((parts[key] * mass).sum())
                tokens += int(batch["attention_mask"].sum())
            norm = torch.nn.utils.clip_grad_norm_(factor.parameters(), 1., error_if_nonfinite=True)
            optimizer.step()
            logs.append({"step": step, "epoch": epoch, "scene_groups": len(selected),
                         "windows": len(windows), "tokens": tokens, "gradient_norm": float(norm), **totals})
            if step % 25 == 0 or step == args.steps:
                write_json(args.output / "training_history.json", logs)
                save("last.pt", step)
                print({"step": step, "loss": totals["loss"], "windows": len(windows)}, flush=True)
            if step % args.evaluate_every == 0 or step == args.steps:
                summary = evaluate(student, f"step-{step}", step)
                key = (summary["exact_action_accuracy"], -summary["wrong_nonempty_actions"], -summary["failure_messages"])
                if key > best_key:
                    best_key = key
                    best_step = step
                    save("best.pt", step, summary)
                if step == args.steps:
                    save("final.pt", step, summary)
        if sha256(args.backbone / "best.pt") != source_hash:
            raise ValueError("Frozen source changed during recovery")
        if source_before != {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_FILES}:
            raise ValueError("Source code changed during recovery")
        if input_hashes != {split: sha256(args.data / f"{split}.jsonl") for split in rows}:
            raise ValueError("Input data changed during recovery")
        result = {"status": "completed", "optimizer_steps": args.steps,
                  "training_scene_groups_seen": len(visited_groups), "training_rows_seen": len(visited_rows),
                  "training_window_visits": sum(log["windows"] for log in logs),
                  "training_token_visits": sum(log["tokens"] for log in logs),
                  "training_and_quality_wall_seconds": time.perf_counter() - started,
                  "timing_scope": "Initial development, training and final development after model loading/window planning/optimizer setup; not a CPU deployment benchmark",
                  "last_development": history[-1], "best_selection_key": best_key, "best_step": best_step,
                  "source_unchanged": True}
        write_json(args.output / "result.json", result)
        return result
    except BaseException as error:
        write_json(args.output / "failure.json", {"status": "failed", "error_type": type(error).__name__,
                                                  "completed_steps": len(logs), "scope": config["scope"]})
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--backbone", type=Path, required=True)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--initial-factors", type=Path)
    parser.add_argument("--rank", type=int, default=96)
    parser.add_argument("--steps", type=int, default=50, help="First bounded capacity canary; 500 is a separate follow-up")
    parser.add_argument("--groups-per-step", type=int, default=8)
    parser.add_argument("--microbatch-windows", type=int, default=4)
    parser.add_argument("--evaluate-every", type=int, default=125)
    parser.add_argument("--learning-rate", type=float, default=3e-4)
    parser.add_argument("--feature-weight", type=float, default=1.)
    parser.add_argument("--boundary-weight", type=float, default=1.)
    parser.add_argument("--max-tokens", type=int, default=512)
    parser.add_argument("--overlap-tokens", type=int, default=64)
    parser.add_argument("--threads", type=int, default=1)
    parser.add_argument("--seed", type=int, default=17)
    parser.add_argument("--device", default="cuda")
    print(run(parser.parse_args()))


if __name__ == "__main__":
    main()
