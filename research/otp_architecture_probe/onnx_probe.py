#!/usr/bin/env python3
"""Bounded static-shape ONNX CPU screening with random weights and inputs."""

from __future__ import annotations

import argparse
from collections import Counter
from datetime import datetime, timezone
import hashlib
import importlib.metadata
import json
import os
from pathlib import Path
import platform
import random
import statistics
import sys
import time

# Reuse cached CPU PyTorch without changing its environment or downloading it.
# Isolated environment packages keep precedence over this fallback directory.
if os.environ.get("POSTE_TORCH_SITE_PACKAGES"):
    sys.path.append(os.environ["POSTE_TORCH_SITE_PACKAGES"])

import numpy as np
import onnx
import onnxruntime as ort
from onnxruntime.quantization import QuantType, quantize_dynamic
from onnxruntime.quantization.shape_inference import quant_pre_process
import torch

from probe import CONFIGS, HybridExtractor, SubwordExtractor, cpu_name, percentile


def differences(reference, candidate):
    summaries = []
    for expected, actual in zip(reference, candidate, strict=True):
        assert expected.shape == actual.shape
        assert np.isfinite(actual).all()
        summaries.append({
            "shape": list(actual.shape),
            "max_abs_error": float(np.max(np.abs(expected - actual))),
            "mean_abs_error": float(np.mean(np.abs(expected - actual))),
            "argmax_disagreement_fraction": float(np.mean(expected.argmax(-1) != actual.argmax(-1))),
        })
    return summaries


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repeats", type=int, default=40)
    parser.add_argument("--warmup", type=int, default=8)
    parser.add_argument("--cpu-budget-seconds", type=float, default=110)
    parser.add_argument("--models", nargs="+", choices=["subword_4x192_gelu768", "hybrid_4x256_geglu512_byte64", "hybrid_4x192_gelu768_byte64"], default=["subword_4x192_gelu768", "hybrid_4x256_geglu512_byte64"])
    parser.add_argument("--output", type=Path, default=Path(__file__).with_name("results_onnx.json"))
    args = parser.parse_args()
    folder = Path(__file__).parent
    artifacts = folder / "artifacts"
    artifacts.mkdir(exist_ok=True)
    output_path = args.output
    torch.set_num_interop_threads(1)
    torch.set_num_threads(4)
    started_cpu, started_wall = time.process_time(), time.perf_counter()
    result = {
        "purpose": "Random-weight runtime/quantization screening; no task accuracy measured",
        "started_utc": datetime.now(timezone.utc).isoformat(),
        "script_sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
        "architecture_script_sha256": hashlib.sha256((folder / "probe.py").read_bytes()).hexdigest(),
        "environment": {
            "cpu": cpu_name(), "affinity": sorted(os.sched_getaffinity(0)),
            "python": platform.python_version(), "platform": platform.platform(),
            "versions": {name: importlib.metadata.version(name) for name in ("torch", "numpy", "onnx", "onnxruntime")},
            "ort_available_providers": ort.get_available_providers(),
            "load_average_at_start": os.getloadavg(),
        },
        "protocol": {
            "threads": 4, "interop_threads": 1, "batch": 1, "seed": 1729,
            "subword_tokens": 512, "hybrid_bytes": 2048, "hybrid_candidate_spans": 8,
            "warmup": args.warmup, "requested_repeats": args.repeats,
            "export": "Legacy TorchScript exporter, opset17, static input/output shapes, constant folding",
            "quantization": "Dynamic signed INT8 per-channel constant MatMul/Gemm weights; embeddings, convolution, norms, activations and attention products remain outside this weight quantization",
            "runtime": "CPUExecutionProvider, ORT_ENABLE_ALL, sequential graph execution, session thread-pool spinning disabled",
            "timing": "Randomized model/runtime order per round; torch forward vs session.run with precreated numpy inputs; output allocation/copy included; conversions excluded",
            "excluded": "Tokenizer, real byte offsets, HTML/MIME, candidate decoding, extraction quality, training, package/startup/RSS and Go/IPC",
            "fp32_check": "np.testing.assert_allclose against same PyTorch model/input: rtol=1e-4, atol=1e-5",
            "error_scope": "One synthetic random input per architecture; INT8 argmax disagreements are not OTP errors",
        },
        "models": {}, "measurements": [], "complete": False,
    }
    output_path.write_text(json.dumps(result, indent=2) + "\n")
    runners, samples = {}, {}
    for model_name in args.models:
        torch.manual_seed(1729)
        hybrid = model_name.startswith("hybrid")
        cfg = CONFIGS[model_name]
        model = (HybridExtractor(cfg["width"], cfg["hidden"], cfg["gated"]) if hybrid else SubwordExtractor(**cfg)).eval()
        inputs = (torch.randint(8192, (1, 512)), torch.randint(8, (1, 512)))
        input_names = ["subword_ids", "structure"]
        if hybrid:
            starts = torch.linspace(0, 2040, 8).long()[None]
            inputs += (torch.randint(256, (1, 2048)), torch.arange(512).repeat_interleave(4)[None], starts, starts + 5)
            input_names += ["byte_ids", "byte_to_token", "candidate_starts", "candidate_ends"]
        fp32 = artifacts / f"{model_name}.fp32.onnx"
        prepared = artifacts / f"{model_name}.prepared.onnx"
        int8 = artifacts / f"{model_name}.int8.onnx"
        with torch.inference_mode():
            reference = [tensor.numpy() for tensor in model(*inputs)]
            torch.onnx.export(model, inputs, fp32, input_names=input_names,
                              output_names=["boundaries", "purpose"], opset_version=17,
                              dynamo=False, do_constant_folding=True)
        onnx.checker.check_model(str(fp32))
        quant_pre_process(str(fp32), str(prepared), skip_optimization=True)
        quantize_dynamic(str(prepared), str(int8), weight_type=QuantType.QInt8,
                         per_channel=True, op_types_to_quantize=["MatMul", "Gemm"],
                         extra_options={"MatMulConstBOnly": True})
        onnx.checker.check_model(str(int8))
        array_inputs = {name: tensor.numpy() for name, tensor in zip(input_names, inputs, strict=True)}
        entry = {"parameters": sum(p.numel() for p in model.parameters()), "config": cfg, "runtimes": {}}
        result["models"][model_name] = entry
        runners[(model_name, "torch_fp32")] = lambda m=model, x=inputs: m(*x)
        for runtime_name, path in (("ort_fp32", fp32), ("ort_dynamic_int8", int8)):
            options = ort.SessionOptions()
            options.intra_op_num_threads = 4
            options.inter_op_num_threads = 1
            options.execution_mode = ort.ExecutionMode.ORT_SEQUENTIAL
            options.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
            options.add_session_config_entry("session.intra_op.allow_spinning", "0")
            options.add_session_config_entry("session.inter_op.allow_spinning", "0")
            session = ort.InferenceSession(str(path), options, providers=["CPUExecutionProvider"])
            actual = session.run(None, array_inputs)
            if runtime_name == "ort_fp32":
                for expected, observed in zip(reference, actual, strict=True):
                    np.testing.assert_allclose(observed, expected, rtol=1e-4, atol=1e-5)
            graph = onnx.load(str(path))
            entry["runtimes"][runtime_name] = {
                "artifact_bytes": path.stat().st_size,
                "graph_operator_counts": dict(Counter(node.op_type for node in graph.graph.node)),
                "output_comparison_vs_torch": differences(reference, actual),
                "providers": session.get_providers(),
            }
            runners[(model_name, runtime_name)] = lambda s=session, x=array_inputs: s.run(None, x)
        output_path.write_text(json.dumps(result, indent=2) + "\n")
        print(f"Exported and verified {model_name}; FP32/INT8 output drift recorded", flush=True)
    with torch.inference_mode():
        for key, run in runners.items():
            for _ in range(args.warmup):
                run()
            samples[key] = []
        rng = random.Random(1729)
        for _ in range(args.repeats):
            order = list(runners)
            rng.shuffle(order)
            for key in order:
                before = time.perf_counter_ns()
                runners[key]()
                samples[key].append((time.perf_counter_ns() - before) / 1e6)
            result["measurements"] = [
                {"model": key[0], "runtime": key[1], "samples_ms": values,
                 "median_ms": statistics.median(values), "p95_ms": percentile(values, .95),
                 "repeats": len(values)} for key, values in samples.items()
            ]
            output_path.write_text(json.dumps(result, indent=2) + "\n")
            if time.process_time() - started_cpu > args.cpu_budget_seconds:
                break
    result["complete"] = all(len(values) == args.repeats for values in samples.values())
    result["elapsed"] = {"wall_seconds": time.perf_counter() - started_wall, "process_cpu_seconds": time.process_time() - started_cpu}
    result["environment"]["load_average_at_end"] = os.getloadavg()
    output_path.write_text(json.dumps(result, indent=2) + "\n")
    for row in result["measurements"]:
        print(f"{row['model']} {row['runtime']} median={row['median_ms']:.3f} ms p95={row['p95_ms']:.3f} ms n={row['repeats']}", flush=True)


if __name__ == "__main__":
    main()
