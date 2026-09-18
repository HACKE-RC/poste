#!/usr/bin/env python3
"""Random-weight CPU forward screening; no task-accuracy or production claim."""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
import json
import math
import os
from pathlib import Path
import platform
import random
import statistics
import time

import torch
from torch import nn
from torch.nn import functional as F


class Rotary(nn.Module):
    def __init__(self, head_dim: int, maximum: int = 4096):
        super().__init__()
        inverse = 1.0 / (10000 ** (torch.arange(0, head_dim, 2) / head_dim))
        angles = torch.arange(maximum).outer(inverse)
        self.register_buffer("cos", angles.cos()[None, None], persistent=False)
        self.register_buffer("sin", angles.sin()[None, None], persistent=False)

    def forward(self, x: torch.Tensor) -> torch.Tensor:
        length = x.shape[-2]
        even, odd = x[..., ::2], x[..., 1::2]
        cos, sin = self.cos[:, :, :length], self.sin[:, :, :length]
        return torch.stack((even * cos - odd * sin, even * sin + odd * cos), -1).flatten(-2)


class Block(nn.Module):
    def __init__(self, width: int, hidden: int, gated: bool):
        super().__init__()
        self.heads = 4
        self.gated = gated
        self.norm1 = nn.LayerNorm(width)
        self.qkv = nn.Linear(width, 3 * width)
        self.rotary = Rotary(width // self.heads)
        self.out = nn.Linear(width, width)
        self.norm2 = nn.LayerNorm(width)
        self.up = nn.Linear(width, hidden * (2 if gated else 1))
        self.down = nn.Linear(hidden, width)

    def forward(self, x: torch.Tensor) -> torch.Tensor:
        batch, length, width = x.shape
        q, k, v = self.qkv(self.norm1(x)).reshape(
            batch, length, 3, self.heads, width // self.heads
        ).permute(2, 0, 3, 1, 4).unbind(0)
        attended = F.scaled_dot_product_attention(self.rotary(q), self.rotary(k), v)
        x = x + self.out(attended.transpose(1, 2).reshape(batch, length, width))
        up = self.up(self.norm2(x))
        if self.gated:
            gate, value = up.chunk(2, dim=-1)
            up = F.gelu(gate) * value
        else:
            up = F.gelu(up)
        return x + self.down(up)


class Encoder(nn.Module):
    def __init__(self, layers: int, width: int, hidden: int, gated: bool):
        super().__init__()
        self.blocks = nn.Sequential(*(Block(width, hidden, gated) for _ in range(layers)))
        self.norm = nn.LayerNorm(width)

    def forward(self, x: torch.Tensor) -> torch.Tensor:
        return self.norm(self.blocks(x))


class SubwordExtractor(nn.Module):
    def __init__(self, layers: int, width: int, hidden: int, gated: bool, vocab: int = 8192):
        super().__init__()
        self.embedding = nn.Embedding(vocab, width)
        self.structure = nn.Embedding(8, width)
        self.encoder = Encoder(layers, width, hidden, gated)
        self.boundaries = nn.Linear(width, 5)
        self.message = nn.Linear(width, 3)

    def forward(self, ids: torch.Tensor, structure: torch.Tensor):
        x = self.encoder(self.embedding(ids) + self.structure(structure))
        return self.boundaries(x), self.message(x.mean(dim=1))


class CompressedByteExtractor(nn.Module):
    """Retains full byte positions, not a proof of lossless learned information."""

    def __init__(self):
        super().__init__()
        self.embedding = nn.Embedding(257, 96)
        self.structure = nn.Embedding(8, 96)
        self.local = nn.Conv1d(96, 96, 7, padding=3, groups=96)
        self.local_mix = nn.Conv1d(96, 96, 1)
        self.downsample = nn.Conv1d(96, 192, 4, stride=4)
        self.encoder = Encoder(4, 192, 768, False)
        self.restore = nn.Linear(192 + 96, 96)
        self.restore_local = nn.Conv1d(96, 96, 7, padding=3, groups=96)
        self.norm = nn.LayerNorm(96)
        self.boundaries = nn.Linear(96, 5)
        self.message = nn.Linear(192, 3)

    def forward(self, ids: torch.Tensor, structure: torch.Tensor):
        length = ids.shape[1]
        x = (self.embedding(ids) + self.structure(structure)).transpose(1, 2)
        local = x + self.local_mix(F.gelu(self.local(x)))
        # Pad only for the fixed stride. Every real input byte has an output slot.
        pad = (-length) % 4
        semantic = self.encoder(self.downsample(F.pad(local, (0, pad))).transpose(1, 2))
        repeated = semantic.repeat_interleave(4, dim=1)[:, :length]
        restored = F.gelu(self.restore(torch.cat((local.transpose(1, 2), repeated), -1)))
        restored = self.norm(restored + self.restore_local(restored.transpose(1, 2)).transpose(1, 2))
        return self.boundaries(restored), self.message(semantic.mean(dim=1))


class HybridExtractor(nn.Module):
    """Subword semantics plus a full-resolution byte boundary path."""

    def __init__(self, width: int = 256, hidden: int = 512, gated: bool = True):
        super().__init__()
        self.embedding = nn.Embedding(8192, width)
        self.structure = nn.Embedding(8, width)
        self.encoder = Encoder(4, width, hidden, gated)
        self.byte_embedding = nn.Embedding(256, 64)
        self.local = nn.ModuleList(nn.Sequential(
            nn.Conv1d(64, 64, 5, padding=2, groups=64), nn.GELU(), nn.Conv1d(64, 64, 1)
        ) for _ in range(2))
        self.project = nn.Linear(width, 64)
        self.restore = nn.Linear(128, 64)
        self.norm = nn.LayerNorm(64)
        self.boundaries = nn.Linear(64, 5)
        self.purpose = nn.Sequential(nn.Linear(192, 64), nn.GELU(), nn.Linear(64, 8))

    def forward(self, ids, structure, byte_ids, byte_to_token, starts, ends):
        semantic = self.encoder(self.embedding(ids) + self.structure(structure))
        projected = self.project(semantic)
        aligned = torch.gather(projected, 1, byte_to_token[:, :, None].expand(-1, -1, 64))
        local = self.byte_embedding(byte_ids).transpose(1, 2)
        for block in self.local:
            local = local + block(local)
        restored = self.norm(F.gelu(self.restore(torch.cat((local.transpose(1, 2), aligned), -1))))
        left = torch.gather(restored, 1, starts[:, :, None].expand(-1, -1, 64))
        right = torch.gather(restored, 1, ends[:, :, None].expand(-1, -1, 64))
        context = projected.mean(1, keepdim=True).expand(-1, starts.shape[1], -1)
        return self.boundaries(restored), self.purpose(torch.cat((left, right, context), -1))


CONFIGS = {
    "subword_6x256_geglu768": dict(layers=6, width=256, hidden=768, gated=True),
    "subword_6x256_gelu1024": dict(layers=6, width=256, hidden=1024, gated=False),
    "subword_4x192_gelu768": dict(layers=4, width=192, hidden=768, gated=False),
    "bytes_stride4_4x192_gelu768": dict(layers=4, width=192, hidden=768, gated=False),
    "subword_7x256_geglu384_vocab50368": dict(layers=7, width=256, hidden=384, gated=True, vocab=50368),
    "hybrid_4x256_geglu512_byte64": dict(layers=4, width=256, hidden=512, gated=True),
    "hybrid_4x192_gelu768_byte64": dict(layers=4, width=192, hidden=768, gated=False),
}


def estimate_macs(name: str, semantic_length: int) -> dict:
    cfg = CONFIGS[name]
    length, width, hidden, layers = semantic_length, cfg["width"], cfg["hidden"], cfg["layers"]
    ffn_matrices = 3 if cfg["gated"] else 2
    encoder_linear = layers * length * (4 * width * width + ffn_matrices * width * hidden)
    attention = layers * 2 * length * length * width
    if name.startswith("hybrid"):
        raw = length * 4
        remaining = raw * (2 * (64 * 5 + 64 * 64) + 128 * 64 + 64 * 5)
        remaining += length * width * 64 + 8 * (192 * 64 + 64 * 8)
    elif name.startswith("bytes"):
        raw = length * 4
        # local depthwise, local pointwise, stride convolution, restore projection,
        # restore depthwise, boundary head, and pooled message head.
        remaining = raw * (96 * 7 + 96 * 96 + (192 + 96) * 96 + 96 * 7 + 96 * 5)
        remaining += length * 192 * 96 * 4 + 192 * 3
    else:
        remaining = length * width * 5 + width * 3
    return {
        "encoder_linear_macs": encoder_linear,
        "attention_qk_av_macs": attention,
        "other_linear_convolution_macs": remaining,
        "total_counted_macs": encoder_linear + attention + remaining,
        "excluded": "embeddings, normalization, RoPE, softmax, activations, copies, pooling, biases",
    }


def cpu_name() -> str:
    for line in Path("/proc/cpuinfo").read_text().splitlines():
        if line.startswith("model name"):
            return line.split(":", 1)[1].strip()
    return platform.processor()


def percentile(values: list[float], quantile: float) -> float:
    ordered = sorted(values)
    return ordered[max(0, math.ceil(len(ordered) * quantile) - 1)]


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, default=Path(__file__).with_name("results.json"))
    parser.add_argument("--repeats", type=int, default=40)
    parser.add_argument("--warmup", type=int, default=8)
    parser.add_argument("--cpu-budget-seconds", type=float, default=110)
    parser.add_argument("--models", nargs="+", choices=list(CONFIGS), default=list(CONFIGS))
    parser.add_argument("--lengths", nargs="+", type=int, default=[128, 512, 1024])
    parser.add_argument("--threads", nargs="+", type=int, default=[1, 4])
    args = parser.parse_args()
    if args.repeats < 1 or args.warmup < 1 or any(length < 1 or length > 4096 for length in args.lengths):
        parser.error("Use positive repeats/warmup and lengths in [1,4096].")
    torch.manual_seed(1729)
    torch.set_num_interop_threads(1)
    torch.set_num_threads(1)
    process_start, wall_start = time.process_time(), time.perf_counter()
    models = {
        name: (CompressedByteExtractor() if name.startswith("bytes") else HybridExtractor(cfg["width"], cfg["hidden"], cfg["gated"]) if name.startswith("hybrid") else SubwordExtractor(**cfg)).eval()
        for name, cfg in CONFIGS.items() if name in args.models
    }
    results = {
        "purpose": "Random-weight FP32 full-forward architecture screening; no accuracy measured",
        "started_utc": datetime.now(timezone.utc).isoformat(),
        "script_sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
        "environment": {
            "cpu": cpu_name(), "platform": platform.platform(), "python": platform.python_version(),
            "torch": torch.__version__, "torch_build": torch.__config__.show(),
            "affinity": sorted(os.sched_getaffinity(0)), "load_average_at_start": os.getloadavg(),
            "intraop_threads": args.threads, "interop_threads": 1, "seed": 1729,
            "dtype": "float32", "batch": 1, "compile": False,
            "restricted_cpu_affinity": len(os.sched_getaffinity(0)) < os.cpu_count(),
        },
        "protocol": {
            "warmup_per_case": args.warmup, "repeats_per_case": args.repeats,
            "order": "Each repeat shuffles selected models deterministically within length/thread groups",
            "length_groups": args.lengths,
            "byte_length": "Four times the subword length: a sizing heuristic, not measured tokenizer equivalence",
            "timed": "Embedding, structural embedding, RoPE, dense SDPA encoder, boundary/message heads; byte path also local convolutions, downsampling and full-position restoration",
            "excluded": "Import/load, tokenizer, MIME/HTML parsing, source-offset mapping, decoding, calibration, Go/IPC, clipboard, training and quantization",
            "hybrid_offsets": "Synthetic fixed four-bytes-per-token map; 8 fixed synthetic candidate spans. No tokenizer or candidate decoding is timed.",
            "cpu_budget_seconds": args.cpu_budget_seconds,
        },
        "models": {}, "measurements": [], "complete": False,
    }
    for name, model in models.items():
        count = sum(p.numel() for p in model.parameters())
        results["models"][name] = {
            "config": CONFIGS[name], "parameters": count, "fp32_parameter_bytes": 4 * count,
            "embedding_parameters": sum(p.numel() for module in model.modules() if isinstance(module, nn.Embedding) for p in module.parameters()),
            "parameter_bytes_int8_hypothetical": count,
            "note": "Parameter storage only; not peak RSS or an actual quantized artifact",
        }
    with torch.inference_mode():
        # Includes a non-multiple-of-stride input in basic shape/finite verification.
        if "bytes_stride4_4x192_gelu768" in models:
            byte_check = models["bytes_stride4_4x192_gelu768"](torch.ones(1, 129, dtype=torch.long), torch.zeros(1, 129, dtype=torch.long))
            assert byte_check[0].shape == (1, 129, 5)
            assert all(torch.isfinite(output).all() for output in byte_check)
        budget_exhausted = False
        for threads in args.threads:
            torch.set_num_threads(threads)
            for semantic_length in args.lengths:
                inputs, samples = {}, {name: [] for name in models}
                for name, model in models.items():
                    raw = semantic_length * (4 if name.startswith("bytes") else 1)
                    vocab = 257 if name.startswith("bytes") else CONFIGS[name].get("vocab", 8192)
                    inputs[name] = (torch.randint(vocab, (1, raw)), torch.randint(8, (1, raw)))
                    expected_output_length = raw
                    if name.startswith("hybrid"):
                        byte_length = 4 * semantic_length
                        mapping = torch.arange(semantic_length).repeat_interleave(4)[None]
                        starts = torch.linspace(0, byte_length - 8, 8).long()[None]
                        inputs[name] += (torch.randint(256, (1, byte_length)), mapping, starts, starts + 5)
                        expected_output_length = byte_length
                    for _ in range(args.warmup):
                        output = model(*inputs[name])
                    assert output[0].shape == (1, expected_output_length, 5)
                    assert all(torch.isfinite(x).all() for x in output)
                rng = random.Random(1729 + threads + semantic_length)
                for _ in range(args.repeats):
                    order = list(models)
                    rng.shuffle(order)
                    for name in order:
                        before = time.perf_counter_ns()
                        models[name](*inputs[name])
                        samples[name].append((time.perf_counter_ns() - before) / 1e6)
                    if time.process_time() - process_start > args.cpu_budget_seconds:
                        budget_exhausted = True
                        break
                for name, values in samples.items():
                    row = {
                        "model": name, "threads": threads, "semantic_length": semantic_length,
                        "input_length": inputs[name][0].shape[1],
                        "input_unit": "bytes" if name.startswith("bytes") else "subword_tokens",
                        "byte_length": semantic_length * 4 if name.startswith(("bytes", "hybrid")) else None,
                        "median_ms": statistics.median(values), "p95_ms": percentile(values, .95),
                        "min_ms": min(values), "max_ms": max(values), "samples_ms": values,
                        "measured_repeats": len(values), "complete": len(values) == args.repeats,
                        "analytical_compute": estimate_macs(name, semantic_length),
                    }
                    results["measurements"].append(row)
                    print(f"{threads} threads {name:32} input={row['input_length']:4} {row['input_unit']:14} median={row['median_ms']:7.3f} ms p95={row['p95_ms']:7.3f} ms", flush=True)
                # Persist every group; a stop must not discard completed observations.
                args.output.write_text(json.dumps(results, indent=2) + "\n")
                if budget_exhausted:
                    break
            if budget_exhausted:
                break
    results["complete"] = not budget_exhausted
    results["stop_reason"] = "cpu_budget_exhausted" if budget_exhausted else "completed"
    results["elapsed"] = {"wall_seconds": time.perf_counter() - wall_start, "process_cpu_seconds": time.process_time() - process_start}
    results["environment"]["load_average_at_end"] = os.getloadavg()
    args.output.write_text(json.dumps(results, indent=2) + "\n")


if __name__ == "__main__":
    main()
