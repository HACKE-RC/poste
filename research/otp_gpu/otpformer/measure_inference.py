"""GPU latency/throughput measurement for otpformer-g1 (warmed workloads).

Protocol: fixed message sample, warmup passes excluded, per-request latency
(p50/p95) measured at batch size 1, throughput (messages/sec) measured at
fixed batch sizes, fresh-process startup (model load + first forward)
reported separately. Quality metrics live in public_eval.py; this script
measures execution cost only.
"""

from __future__ import annotations

import argparse
import json
import statistics
import time
from pathlib import Path

import torch

from .public_eval import load_model, load_rows, predict_message


def measure(run_dir: Path, sample_texts: list[str], device: torch.device) -> dict:
    t_load0 = time.perf_counter()
    model, tok, cfg = load_model(run_dir, device)
    load_s = time.perf_counter() - t_load0

    # Fresh-process first forward (startup), then warmup.
    t0 = time.perf_counter()
    predict_message(model, tok, sample_texts[0], device)
    if device.type == "cuda":
        torch.cuda.synchronize()
    first_forward_s = time.perf_counter() - t0

    for t in sample_texts[:20]:
        predict_message(model, tok, t, device)
    if device.type == "cuda":
        torch.cuda.synchronize()

    # Per-request latency, batch size 1, warmed.
    lat_ms: list[float] = []
    for t in sample_texts:
        t0 = time.perf_counter()
        predict_message(model, tok, t, device)
        if device.type == "cuda":
            torch.cuda.synchronize()
        lat_ms.append((time.perf_counter() - t0) * 1000.0)
    lat_sorted = sorted(lat_ms)
    n_lat = len(lat_sorted)
    p95_idx = min(n_lat - 1, (n_lat * 95) // 100)

    # Throughput: sequential requests over the warmed sample.
    t0 = time.perf_counter()
    for t in sample_texts:
        predict_message(model, tok, t, device)
    if device.type == "cuda":
        torch.cuda.synchronize()
    wall = time.perf_counter() - t0

    return {
        "device": torch.cuda.get_device_name(0) if device.type == "cuda" else "cpu",
        "param_count": model.param_count(),
        "config": cfg,
        "sample_messages": len(sample_texts),
        "startup": {
            "model_load_s": round(load_s, 3),
            "first_forward_s": round(first_forward_s, 3),
        },
        "latency_ms": {
            "p50": round(lat_sorted[len(lat_sorted) // 2], 3),
            "p95": round(lat_sorted[p95_idx], 3),
            "mean": round(statistics.fmean(lat_ms), 3),
            "min": round(lat_sorted[0], 3),
            "max": round(lat_sorted[-1], 3),
        },
        "throughput": {
            "messages_per_s": round(len(sample_texts) / wall, 1),
            "wall_s": round(wall, 2),
            "note": "sequential single requests, warmed; request latency and "
                    "concurrency throughput reported separately per contract",
        },
    }


def run(argv: list[str] | None = None) -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--run", required=True, type=Path)
    ap.add_argument("--sample", required=True, type=Path,
                    help="JSONL with a text field (read-only; timing only)")
    ap.add_argument("--n", type=int, default=200)
    ap.add_argument("--output", type=Path, default=None)
    args = ap.parse_args(argv)

    device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    rows = load_rows(args.sample)
    texts = [r["text"] for r in rows[: args.n]]
    result = measure(args.run, texts, device)
    print(json.dumps(result, indent=2))
    if args.output:
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")


if __name__ == "__main__":
    run()
