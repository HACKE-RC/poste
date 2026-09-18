"""Source-exact specialist inference, preserving all candidate diagnostics."""

from __future__ import annotations

import argparse
from dataclasses import asdict
from pathlib import Path
import time

import torch

from .decoding import decode_spans
from .experiment import read_rows, sha256, write_json, write_rows
from .model import HybridOTPModel, ModelConfig
from .schema import PURPOSES, STATUSES
from .tokenization import ByteBPETokenizer


ELIGIBLE_PURPOSES = {"auth", "reset", "transaction"}


def load_checkpoint(directory: str | Path, device: str = "cpu"):
    directory = Path(directory)
    checkpoint = torch.load(directory / "best.pt", map_location="cpu", weights_only=True)
    files = checkpoint.get("tokenizer_files", {"tokenizer.json": checkpoint["tokenizer_sha256"]})
    for name, expected in files.items():
        path = directory / name
        if not path.is_file() or sha256(path) != expected:
            raise ValueError("Checkpoint tokenizer hash does not match its saved tokenizer")
    if checkpoint.get("model_kind", "scratch") == "ettin":
        from .pretrained import EttinConfig, EttinOTPModel, EttinTokenizer
        model = EttinOTPModel(EttinConfig(**checkpoint["model_config"]), load_pretrained=False)
        tokenizer = EttinTokenizer.load(directory / "tokenizer")
    else:
        model = HybridOTPModel(ModelConfig(**checkpoint["model_config"]))
        tokenizer = ByteBPETokenizer.load(directory / "tokenizer.json")
    model.load_state_dict(checkpoint["model_state"])
    model.to(device).eval()
    return model, tokenizer, checkpoint


@torch.inference_mode()
def predict_batch(model, tokenizer, rows: list[dict], device: str = "cpu") -> list[dict]:
    if not rows:
        return []
    started = time.perf_counter()
    batch = tokenizer.encode_batch([row["text"] for row in rows], device=device)
    features = model.encode(batch)
    decoded = decode_spans(features.boundary_logits, batch["metadata"], batch["byte_mask"])
    count = max(1, max(map(len, decoded)))
    starts = torch.zeros((len(rows), count), dtype=torch.long, device=device)
    ends = torch.ones_like(starts)
    mask = torch.zeros_like(starts, dtype=torch.bool)
    for i, spans in enumerate(decoded):
        for j, span in enumerate(spans):
            starts[i, j], ends[i, j], mask[i, j] = span.start_byte, span.end_byte, True
    classified = model.classify(features, starts, ends, mask)
    purpose = classified["purpose_logits"].float().softmax(-1).cpu()
    status = classified["status_logits"].float().softmax(-1).cpu()
    eligible_ids = [i for i, name in enumerate(PURPOSES) if name in ELIGIBLE_PURPOSES]
    current = STATUSES.index("current")
    elapsed_ms = (time.perf_counter() - started) * 1000
    predictions = []
    for i, (row, spans) in enumerate(zip(rows, decoded, strict=True)):
        offered, proposals = [], []
        for j, span in enumerate(spans):
            role = PURPOSES[int(purpose[i, j].argmax())]
            state = STATUSES[int(status[i, j].argmax())]
            score = float(span.confidence * purpose[i, j, eligible_ids].sum() * status[i, j, current])
            proposal = {"start": span.start, "end": span.end, "text": span.text,
                        "score": score, "purpose": role, "status": state,
                        "boundary_score": span.confidence}
            proposals.append(proposal)
            # Grouped eligibility mass defines ranking. The largest individual
            # subtype need not be eligible even when their combined mass is.
            # A declared external threshold, not an extra subtype argmax, makes
            # the acceptance decision. Purpose/status remain diagnostics.
            offered.append(proposal)
        predictions.append({"id": row["id"], "spans": offered, "proposals": proposals,
                            "latency_ms": elapsed_ms if len(rows) == 1 else None,
                            "batch_latency_ms": elapsed_ms, "batch_size": len(rows)})
    return predictions


def predict_rows(model, tokenizer, rows, device="cpu", batch_size=16):
    predictions = []
    model.eval()
    for offset in range(0, len(rows), batch_size):
        part = rows[offset:offset + batch_size]
        try:
            predictions.extend(predict_batch(model, tokenizer, part, device))
        except (ValueError, RuntimeError) as exc:
            predictions.extend({"id": row["id"], "spans": [], "error": type(exc).__name__}
                               for row in part)
    return predictions


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkpoint", type=Path, required=True)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", default="cpu")
    parser.add_argument("--batch-size", type=int, default=1)
    parser.add_argument("--threads", type=int, default=4)
    parser.add_argument("--threshold", type=float, default=0.5)
    args = parser.parse_args()
    torch.set_num_threads(args.threads)
    model, tokenizer, checkpoint = load_checkpoint(args.checkpoint, args.device)
    rows = read_rows(args.data)
    predictions = predict_rows(model, tokenizer, rows, args.device, args.batch_size)
    write_rows(args.output, predictions)
    from .evaluation import evaluate_predictions
    metrics = evaluate_predictions(rows, predictions, threshold=args.threshold)
    write_json(args.output.with_suffix(".metrics.json"), metrics)
    print({"examples": len(rows), "parameters": sum(p.numel() for p in model.parameters()),
           "model_config": asdict(model.config), "checkpoint_step": checkpoint["step"],
           "output": str(args.output)})


if __name__ == "__main__":
    main()
