"""Train and evaluate a frozen-parent candidate-local residual classifier."""

from __future__ import annotations

import argparse
import json
import math
import time
from pathlib import Path

import torch
from torch.nn import functional as F

from .candidate_local import CandidateLocalConfig, CandidateLocalHead, checkpoint_record
from .candidate_local import predict_rows as predict_candidate_local
from .evaluation import evaluate_predictions
from .experiment import read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint
from .inference import predict_rows as predict_parent
from .retained_decoder_data import read_training, select_cohorts
from .retained_decoder_train import schedule
from .train import span_targets

ARMS = ("common_replay", "audited_teacher_auxiliary")


def load_training_rows(selection_path: Path):
    selection = json.loads(selection_path.read_text())
    if not selection.get("full_context_gate_passed"):
        raise ValueError("Frozen training selection did not pass its full-context gate")
    inputs = selection["input_hashes"]
    for name in ("old_data", "teacher_data"):
        if sha256(inputs[name]["path"]) != inputs[name]["sha256"]:
            raise ValueError(f"Frozen {name} input changed")
    cohorts, scene_ids = select_cohorts(
        read_training(inputs["old_data"]["path"]),
        read_training(inputs["teacher_data"]["path"]),
    )
    if scene_ids != selection["common_scene_ids"]:
        raise ValueError("Reconstructed common replay differs from the frozen selection")
    for name in ARMS:
        if [row["id"] for row in cohorts[name]] != selection["cohorts"][name]["ids"]:
            raise ValueError(f"Reconstructed {name} order differs from the frozen selection")
    return cohorts


def document_mean_loss(outputs, purpose, status, span_mask):
    losses = []
    for index in range(span_mask.shape[0]):
        count = int(span_mask[index].sum())
        if count:
            losses.append(F.cross_entropy(outputs["purpose_logits"][index, :count], purpose[index, :count]) +
                          .25 * F.cross_entropy(outputs["status_logits"][index, :count], status[index, :count]))
        else:
            losses.append(outputs["purpose_logits"][index].sum() * 0)
    return torch.stack(losses).mean()


def train_step(parent, head, tokenizer, rows, optimizer, device):
    batch = tokenizer.encode_batch([row["text"] for row in rows], device=device)
    if bool((batch["attention_mask"].sum(1) > 512).any()):
        raise ValueError("Candidate-local training requires complete inputs within 512 tokens")
    with torch.no_grad():
        features = parent.encode(batch)
    starts, ends, span_mask, purpose, status = span_targets(rows, batch["metadata"], device)
    outputs = head(parent, features, batch, starts, ends, span_mask)
    loss = document_mean_loss(outputs, purpose, status, span_mask)
    if not bool(torch.isfinite(loss)):
        raise ValueError("Nonfinite candidate-local training loss")
    optimizer.zero_grad(set_to_none=True)
    loss.backward()
    parameters = [parameter for parameter in head.parameters() if parameter.requires_grad]
    if any(parameter.grad is None or not bool(torch.isfinite(parameter.grad).all()) for parameter in parameters):
        raise ValueError("Candidate-local parameter received no finite gradient")
    gradient_norm = float(torch.stack([parameter.grad.float().square().sum()
                                      for parameter in parameters]).sum().sqrt())
    if not math.isfinite(gradient_norm) or gradient_norm <= 0:
        raise ValueError("Candidate-local gradient norm must be finite and positive")
    optimizer.step()
    return float(loss.detach()), gradient_norm


def validate_protocol(protocol, args):
    expected = {
        "batch_size": 16,
        "common_documents_per_update": 12,
        "auxiliary_documents_per_update": 4,
        "learning_rate": .001,
        "weight_decay": .01,
        "seed": 17,
        "threshold": .5,
    }
    if any(protocol["training"].get(name) != value for name, value in expected.items()):
        raise ValueError("Runtime training constants differ from the registered protocol")
    if args.steps not in (4, protocol["training"]["steps"]):
        raise ValueError("Only the four-step execution check or registered training run is allowed")
    if args.batch_size != protocol["training"]["batch_size"]:
        raise ValueError("Evaluation batch size differs from the registered protocol")
    if sha256(args.parent / "best.pt") != protocol["parent"]["sha256"]:
        raise ValueError("Frozen parent checkpoint differs from the registered protocol")
    if sha256(args.selection) != protocol["data"]["selection_sha256"]:
        raise ValueError("Frozen training selection differs from the registered protocol")
    if sha256(args.evaluation) != protocol["evaluation"]["sha256"]:
        raise ValueError("Development evaluation input differs from the registered protocol")


def run(args):
    protocol = json.loads(args.protocol.read_text())
    validate_protocol(protocol, args)
    cohorts = load_training_rows(args.selection)
    parent, tokenizer, _ = load_checkpoint(args.parent, args.device)
    parent.requires_grad_(False).eval()
    config = CandidateLocalConfig(**protocol["head"])
    torch.manual_seed(protocol["training"]["seed"])
    head = CandidateLocalHead(config).to(args.device)
    optimizer = torch.optim.AdamW(head.parameters(), lr=protocol["training"]["learning_rate"],
                                  weight_decay=protocol["training"]["weight_decay"])
    common_order = schedule(len(cohorts[ARMS[0]]), args.steps, 12, 17)
    auxiliary_order = schedule(len(cohorts[ARMS[1]]), args.steps, 4, 29)
    losses, gradients = [], []
    started = time.perf_counter()
    head.train()
    for step, (common, auxiliary) in enumerate(zip(common_order, auxiliary_order, strict=True)):
        rows = ([cohorts[ARMS[0]][index] for index in common] +
                [cohorts[ARMS[1]][index] for index in auxiliary])
        torch.manual_seed(17 + step)
        loss, gradient = train_step(parent, head, tokenizer, rows, optimizer, args.device)
        losses.append(loss)
        gradients.append(gradient)
    training_seconds = time.perf_counter() - started
    args.output.mkdir(parents=True, exist_ok=False)
    parent_sha = sha256(args.parent / "best.pt")
    torch.save(checkpoint_record(
        head, parent_sha, steps=args.steps, training_loss=losses,
        gradient_norms=gradients, training_seconds=training_seconds,
        protocol_sha256=sha256(args.protocol), selection_sha256=sha256(args.selection),
    ), args.output / "best.pt")

    rows = read_rows(args.evaluation)
    if not rows:
        raise ValueError("Development evaluation must contain at least one message")
    if args.device == "cuda":
        torch.cuda.synchronize()
    evaluation_started = time.perf_counter()
    parent_predictions = predict_parent(parent, tokenizer, rows, args.device, args.batch_size)
    if args.device == "cuda":
        torch.cuda.synchronize()
    parent_seconds = time.perf_counter() - evaluation_started
    evaluation_started = time.perf_counter()
    candidate_predictions = predict_candidate_local(parent, head, tokenizer, rows, args.device, args.batch_size)
    if args.device == "cuda":
        torch.cuda.synchronize()
    candidate_seconds = time.perf_counter() - evaluation_started
    write_rows(args.output / "parent.predictions.jsonl", parent_predictions)
    write_rows(args.output / "candidate_local.predictions.jsonl", candidate_predictions)
    threshold = protocol["training"]["threshold"]
    metrics = {
        "parent": evaluate_predictions(rows, parent_predictions, threshold),
        "candidate_local": evaluate_predictions(rows, candidate_predictions, threshold),
        "training": {
            "steps": args.steps,
            "parameters": sum(parameter.numel() for parameter in head.parameters()),
            "initial_loss": losses[0],
            "final_loss": losses[-1],
            "training_seconds": training_seconds,
            "gradient_norm_min": min(gradients),
            "gradient_norm_max": max(gradients),
        },
        "inference": {
            "batch_size": args.batch_size,
            "messages": len(rows),
            "parent_seconds": parent_seconds,
            "candidate_local_seconds": candidate_seconds,
            "parent_ms_per_message": parent_seconds * 1000 / len(rows),
            "candidate_local_ms_per_message": candidate_seconds * 1000 / len(rows),
        },
    }
    write_json(args.output / "metrics.json", metrics)
    print(json.dumps({
        "parent_correct_actions": metrics["parent"]["summary"]["correct_actions"],
        "candidate_local_correct_actions": metrics["candidate_local"]["summary"]["correct_actions"],
        "messages": len(rows),
        "output": str(args.output),
    }))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/candidate_local_attention_v1.json"))
    parser.add_argument("--parent", type=Path,
                        default=Path("runs/joint-context-v10-seed17/extra_common"))
    parser.add_argument("--selection", type=Path,
                        default=Path("artifacts/retained-decoder-data-v3/selection-v2.json"))
    parser.add_argument("--evaluation", type=Path, default=Path("fixtures/natural_development.jsonl"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--steps", type=int, choices=(4, 1000), default=1000)
    parser.add_argument("--batch-size", type=int, default=16)
    parser.add_argument("--device", choices=("cpu", "cuda"), default="cuda")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve prior attempts; choose a new output directory")
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    torch.backends.cuda.matmul.allow_tf32 = False
    run(args)


if __name__ == "__main__":
    main()
