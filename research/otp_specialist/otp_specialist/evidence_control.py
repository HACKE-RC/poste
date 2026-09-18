"""Bounded training-only fit control for paired current/old code contexts.

This is an optimization/capacity diagnostic, not a deployable model comparison.
Selection uses source annotations only; no development rows or scores are read.
"""

from __future__ import annotations

import argparse
from dataclasses import asdict
import json
from pathlib import Path
import time

import torch

from .evidence_diagnostics import binary_metrics, boundary_ceiling
from .evidence_inference import classify_document, prediction_from_cache
from .evidence_model import CandidateEvidenceHead, EvidenceConfig
from .evidence_train import load_examples, read_cache, training_loss, source_hashes
from .evaluation import evaluate_predictions
from .experiment import sha256, write_json, write_rows


def balanced_status_pairs(examples, pairs=16):
    """First annotated base/status-flip single-code pairs, no score selection."""
    grouped = {}
    for index, (row, annotation) in enumerate(examples):
        grouped.setdefault(annotation["pair_id"], {})[annotation["intervention"]] = index
    selected = []
    for group in grouped.values():
        if not {"base", "status_flip"} <= set(group):
            continue
        indices = [group["base"], group["status_flip"]]
        rows = [examples[index][0] for index in indices]
        if any(len(row["spans"]) != 1 for row in rows):
            continue
        left, right = (row["spans"][0] for row in rows)
        if (left["purpose"] != right["purpose"] or left["purpose"] not in {"auth", "reset", "transaction"}
                or left["text"] != right["text"] or {left["status"], right["status"]} != {"current", "old"}
                or left["eligible"] == right["eligible"]):
            continue
        selected.extend(indices)
        if len(selected) == 2 * pairs:
            return selected
    raise ValueError("Not enough current/old counterfactual pairs for the declared control")


@torch.no_grad()
def measure(head, examples, caches, device):
    labels, probabilities, predictions = [], [], []
    head.eval()
    for (row, _), cache in zip(examples, caches, strict=True):
        output = classify_document(head, cache, mode="evidence", device=device)
        scores = output["eligibility_logits"].sigmoid().cpu().tolist()
        for index, candidate in enumerate(cache["candidates"]):
            if candidate["gold_index"] >= 0:
                labels.append(int(row["spans"][candidate["gold_index"]]["eligible"]))
                probabilities.append(scores[index])
        predictions.append(prediction_from_cache(head, cache, row["id"], device=device))
    return {"gold_binary": binary_metrics(labels, probabilities),
            "actual_actions": evaluate_predictions([row for row, _ in examples], predictions, threshold=.5)["summary"]}, predictions


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--reference-run", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", default="cuda")
    parser.add_argument("--steps", type=int, default=200)
    args = parser.parse_args()
    if args.output.exists() or not 1 <= args.steps <= 200:
        parser.error("Use a new output path and a hard budget of1–200 updates")
    torch.set_num_threads(4)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    examples = load_examples(args.data / "train.jsonl", args.data / "train.evidence.jsonl", "train")
    indices = balanced_status_pairs(examples)
    selected = [examples[index] for index in indices]
    completion = json.loads((args.reference_run / "completion.json").read_text())
    config = json.loads((args.reference_run / "config.json").read_text())
    if sha256(args.data / "train.jsonl") != config["input_sha256"]["train"]:
        raise ValueError("Reference cache belongs to a different training source")
    manifest_path = Path(completion["cache_manifests"]["train"]["path"])
    if sha256(manifest_path) != completion["cache_manifests"]["train"]["sha256"]:
        raise ValueError("Training manifest changed")
    manifest = json.loads(manifest_path.read_text())
    caches = []
    for index in indices:
        record = manifest["documents"][index]
        if record["id"] != examples[index][0]["id"] or sha256(manifest_path.parent / record["file"]) != record["sha256"]:
            raise ValueError("Selected cache identity/hash mismatch")
        cache = read_cache(manifest_path.parent, record)
        caches.append({key: value.to(args.device) if isinstance(value, torch.Tensor) else value
                       for key, value in cache.items()})
    torch.manual_seed(17)
    head_config = EvidenceConfig(dropout=0.)
    head = CandidateEvidenceHead(head_config).to(args.device)
    optimizer = torch.optim.AdamW(head.parameters(), lr=1e-3, weight_decay=0.)
    args.output.mkdir(parents=True)
    contract = {"scope": "Training-only optimization/capacity control; not model selection or deployment evaluation",
                "rows": 32, "pairs": 16, "selection": "First base/status_flip single-code auth/reset/transaction pairs with same value and current/old labels; no model score selection",
                "selected_ids": [row["id"] for row, _ in selected], "head_config": asdict(head_config),
                "max_steps": args.steps, "full_batch_documents": 32, "learning_rate": .001, "weight_decay": 0.,
                "dropout": 0., "seed": 17, "rationale_weight": 0., "threshold": .5,
                "objective": "eligibility BCE + purpose CE + .25 status CE; full batch; clip gradient norm1",
                "stopping": "Check only at steps0,25,50,100,200 or final budget; stop after perfect gold binary fit and attaining the boundary-limited positive-action ceiling with no negative false actions",
                "inputs": {name: sha256(args.data / f"{name}.jsonl") for name in ("train", "train.evidence")},
                "cache_manifest_sha256": sha256(manifest_path), "source_sha256": source_hashes(),
                "control_source_sha256": sha256(__file__)}
    write_json(args.output / "config.json", contract)
    torch.save(head.state_dict(), args.output / "initial.pt")
    initial, initial_predictions = measure(head, selected, caches, args.device)
    ceiling = boundary_ceiling([row for row, _ in selected], initial_predictions)
    history = [{"step": 0, **initial}]; started = time.perf_counter(); fitted = False
    for step in range(1, args.steps + 1):
        head.train(); optimizer.zero_grad(set_to_none=True)
        losses = [training_loss(head, cache, row, annotation, mode="evidence", device=args.device,
                                rationale_weight=0.)[0]
                  for (row, annotation), cache in zip(selected, caches, strict=True)]
        loss = torch.stack(losses).mean()
        if not bool(torch.isfinite(loss)):
            raise RuntimeError("Nonfinite control loss; preserve the failed attempt")
        loss.backward(); norm = torch.nn.utils.clip_grad_norm_(head.parameters(), 1.); optimizer.step()
        if step in {25, 50, 100, 200, args.steps}:
            measured, predictions = measure(head, selected, caches, args.device)
            history.append({"step": step, "loss": float(loss.detach()), "gradient_norm_before_clip": float(norm), **measured})
            write_json(args.output / "history.json", history)
            write_rows(args.output / f"predictions-step{step}.jsonl", predictions)
            print(json.dumps(history[-1]), flush=True)
            fitted = (measured["gold_binary"]["accuracy"] == 1.
                      and measured["actual_actions"]["correct_positive_actions"] == ceiling["operational_recoverable_positive_messages"]
                      and measured["actual_actions"]["no_code_false_positives"] == 0)
            if fitted:
                break
    torch.save({"head_config": asdict(head_config), "state_dict": head.state_dict()}, args.output / "final.pt")
    write_json(args.output / "completion.json", {"steps": step, "fitted": fitted, "boundary_ceiling": ceiling,
                                                 "elapsed_seconds": time.perf_counter() - started,
                                                 "source_unchanged": source_hashes() == contract["source_sha256"],
                                                 "initial_sha256": sha256(args.output / "initial.pt"),
                                                 "final_sha256": sha256(args.output / "final.pt")})


if __name__ == "__main__":
    main()
