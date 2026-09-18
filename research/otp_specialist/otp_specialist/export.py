"""Export a trained specialist into dynamic encoder and cached-classifier graphs."""

from __future__ import annotations

import argparse
from dataclasses import asdict
from datetime import datetime, timezone
import hashlib
import importlib.metadata
import json
import math
import os
from pathlib import Path
import random
import shutil
import statistics
import subprocess
import sys
import time

import numpy as np
import onnx
from onnxruntime.quantization import QuantType, quantize_dynamic
from onnxruntime.quantization.shape_inference import quant_pre_process
import torch
from torch import nn

from .inference import load_checkpoint, predict_batch as torch_predict_batch, predict_rows as torch_predict_rows
from .model import EncodedFeatures, PURPOSES, STATUSES, TAG_NAMES
from .onnx_inference import OnnxOTPModel, predict_batch as ort_predict_batch, predict_rows as ort_predict_rows
from .deployed_tokenization import load_deployed_tokenizer


ENCODER_INPUTS = ("input_ids", "attention_mask", "byte_ids", "byte_mask", "byte_to_token", "structure_ids")
ENCODER_OUTPUTS = ("boundary_logits", "byte_features", "projected_semantic")
CLASSIFIER_INPUTS = ("byte_features", "projected_semantic", "attention_mask", "span_starts", "span_ends", "span_mask")
CLASSIFIER_OUTPUTS = ("purpose_logits", "status_logits")
QUANTIZATION_RECIPES = ("u8s8", "u8s8_reduce_range", "u8u8")


def _quantization_configuration(recipe: str) -> dict:
    if recipe not in QUANTIZATION_RECIPES:
        raise ValueError(f"Unsupported quantization recipe: {recipe}")
    return {"recipe": recipe, "weight_type": "QUInt8" if recipe == "u8u8" else "QInt8",
            "reduce_range": recipe == "u8s8_reduce_range", "per_channel": True,
            "op_types_to_quantize": ["MatMul", "Gemm"], "MatMulConstBOnly": True}


def _quantize_graph(source: Path, destination: Path, recipe: str) -> None:
    configuration = _quantization_configuration(recipe)
    prepared = destination.with_suffix(".prepared.onnx")
    quant_pre_process(str(source), str(prepared), skip_optimization=True, skip_symbolic_shape=True)
    try:
        quantize_dynamic(str(prepared), str(destination),
                         weight_type=getattr(QuantType, configuration["weight_type"]),
                         reduce_range=configuration["reduce_range"], per_channel=True,
                         op_types_to_quantize=["MatMul", "Gemm"], extra_options={"MatMulConstBOnly": True})
        onnx.checker.check_model(str(destination))
    finally:
        prepared.unlink(missing_ok=True)


class _EncoderGraph(nn.Module):
    def __init__(self, model):
        super().__init__()
        self.model = model

    def forward(self, input_ids, attention_mask, byte_ids, byte_mask, byte_to_token, structure_ids):
        inputs = dict(zip(ENCODER_INPUTS, (input_ids, attention_mask, byte_ids, byte_mask, byte_to_token, structure_ids), strict=True))
        encoded = self.model.encode(inputs)
        return encoded.boundary_logits, encoded.byte_features, encoded.projected_semantic


class _ClassifierGraph(nn.Module):
    def __init__(self, model):
        super().__init__()
        self.model = model

    def forward(self, byte_features, projected_semantic, attention_mask, span_starts, span_ends, span_mask):
        # Only byte_features, projected_semantic, and masks are consumed by the
        # shared model's classify method. Coordinate validation is performed by
        # the runtime before this graph because Python exceptions do not export.
        features = EncodedFeatures(byte_features[..., :5], byte_features,
                                   projected_semantic, projected_semantic,
                                   torch.ones_like(byte_features[..., 0], dtype=torch.bool), attention_mask)
        result = self.model.classify(features, span_starts, span_ends, span_mask)
        return result["purpose_logits"], result["status_logits"]


def _sha(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def _write(path: Path, data) -> None:
    path.write_text(json.dumps(data, indent=2, ensure_ascii=False, allow_nan=False) + "\n", encoding="utf-8")


def _file(path: Path) -> dict:
    graph = onnx.load(str(path))
    counts = {}
    for node in graph.graph.node:
        counts[node.op_type] = counts.get(node.op_type, 0) + 1
    return {"file": path.name, "bytes": path.stat().st_size, "sha256": _sha(path), "operator_counts": counts,
            "inputs": [value.name for value in graph.graph.input], "outputs": [value.name for value in graph.graph.output]}


def _comparison(expected, observed) -> dict:
    if isinstance(expected, torch.Tensor):
        expected = expected.detach().float().cpu().numpy()
    expected, observed = np.asarray(expected), np.asarray(observed)
    if expected.shape != observed.shape or not np.isfinite(observed).all():
        raise ValueError("Export output shape or finiteness mismatch")
    return {"shape": list(expected.shape),
            "max_abs_error": float(np.abs(expected - observed).max()) if expected.size else 0.0,
            "mean_abs_error": float(np.abs(expected - observed).mean()) if expected.size else 0.0,
            "argmax_disagreement_fraction": float(np.mean(expected.argmax(-1) != observed.argmax(-1))) if expected.size else 0.0}


def _signature(prediction: dict) -> tuple:
    # Ranking scores may differ by a rounding unit. Require exact source spans
    # and exact purpose/status argmax, plus an exact offered set at fixed .5.
    if prediction.get("error"):
        return ("error", prediction["error"])
    proposals = tuple((s["start"], s["end"], s["text"], s["purpose"], s["status"]) for s in prediction["proposals"])
    accepted = tuple(sorted({s["text"] for s in prediction["spans"] if s["score"] >= .5}))
    return proposals, accepted


def verify_exports(model, tokenizer, directory: Path, variants: list[str], threads: int = 1) -> dict:
    """Synthetic operational parity only; no training or independent-test data."""
    batches = [
        [""],
        ["Enter 063927 to confirm this session."],
        ["🙂 Sign-in code Å7q2. Reference 883104.", "", "Use 16 08 42 to approve access."],
        ["Notice paragraph without a credential. " * 18 + " Confirm using Z8p3K1.", "Short note."],
    ]
    runtimes = {variant: OnnxOTPModel(directory, variant, threads, _allow_incomplete=True) for variant in variants}
    deployed_tokenizer = load_deployed_tokenizer(directory)
    report = {"kind": "synthetic_export_parity_not_accuracy", "rtol": 1e-4, "atol": 2e-5,
              "candidate_counts_tested": [0, 1, 13], "cases": [], "fp32_exact_prediction_match": True,
              "deployed_tokenizer_exact_array_parity": True}
    with torch.inference_mode():
        for batch_index, texts in enumerate(batches):
            inputs = tokenizer.encode_batch(texts, device="cpu")
            deployed_inputs = deployed_tokenizer.encode_numpy_batch(texts)
            for key in ENCODER_INPUTS:
                np.testing.assert_array_equal(deployed_inputs[key], inputs[key].numpy())
            if deployed_inputs["metadata"] != inputs["metadata"]:
                raise ValueError("Deployed tokenizer changed source coordinates")
            reference = model.encode(inputs)
            rows = [{"id": f"parity-{batch_index}-{i}", "text": text} for i, text in enumerate(texts)]
            expected_predictions = torch_predict_batch(model, tokenizer, rows, "cpu")
            for variant, runtime in runtimes.items():
                encoded = runtime.encode(deployed_inputs)
                case = {"batch_index": batch_index, "variant": variant, "batch_size": len(texts),
                        "token_storage": int(inputs["input_ids"].shape[1]), "byte_storage": int(inputs["byte_ids"].shape[1]),
                        "encoder": {}, "classify": []}
                for name in ENCODER_OUTPUTS:
                    expected, actual = getattr(reference, name), getattr(encoded, name)
                    case["encoder"][name] = _comparison(expected, actual)
                    if variant == "fp32":
                        np.testing.assert_allclose(actual, expected.numpy(), rtol=1e-4, atol=2e-5)
                for count in (0, 1, 13):
                    starts = torch.zeros((len(texts), count), dtype=torch.long)
                    ends = torch.ones_like(starts)
                    mask = torch.zeros_like(starts, dtype=torch.bool)
                    for i, source in enumerate(inputs["metadata"]):
                        if source.text:
                            for j in range(count):
                                char = j % len(source.text)
                                starts[i, j], ends[i, j] = source.byte_span(char, char + 1)
                                mask[i, j] = True
                    expected = model.classify(reference, starts, ends, mask)
                    actual = runtime.classify(encoded, starts, ends, mask)
                    comparison = {"candidates": count, **{key: _comparison(expected[key], actual[key]) for key in CLASSIFIER_OUTPUTS}}
                    if variant == "fp32":
                        for key in CLASSIFIER_OUTPUTS:
                            np.testing.assert_allclose(actual[key], expected[key].numpy(), rtol=1e-4, atol=2e-5)
                    case["classify"].append(comparison)
                actual_predictions = ort_predict_batch(runtime, deployed_tokenizer, rows)
                case["prediction_signature_disagreements"] = sum(_signature(a) != _signature(b)
                    for a, b in zip(expected_predictions, actual_predictions, strict=True))
                if variant == "fp32" and case["prediction_signature_disagreements"]:
                    report["fp32_exact_prediction_match"] = False
                report["cases"].append(case)
    if not report["fp32_exact_prediction_match"]:
        raise ValueError("FP32 export changed a synthetic decoded span, role/status, or thresholded value set")
    return report


def export_checkpoint(checkpoint_directory: str | Path, output_directory: str | Path,
                      *, quantize: bool = True, threads: int = 1,
                      quantization_recipe: str = "u8s8") -> dict:
    quantization = _quantization_configuration(quantization_recipe)
    checkpoint_directory, output_directory = Path(checkpoint_directory), Path(output_directory)
    if checkpoint_directory.resolve() == output_directory.resolve():
        raise ValueError("Export into a separate directory from the checkpoint")
    torch.set_num_threads(threads)
    started = time.perf_counter()
    checkpoint_hash = _sha(checkpoint_directory / "best.pt")
    model, tokenizer, checkpoint = load_checkpoint(checkpoint_directory, "cpu")
    kind = checkpoint.get("model_kind", "scratch")
    tokenizer_file = "tokenizer/tokenizer.json" if kind == "ettin" else "tokenizer.json"
    tokenizer_hash = _sha(checkpoint_directory / tokenizer_file)
    tokenizer_files = checkpoint.get("tokenizer_files", {tokenizer_file: tokenizer_hash})
    model_config = asdict(model.config)
    runtime_config = model_config if kind == "scratch" else {
        "vocab_size": model.backbone.config.vocab_size,
        "max_positions": model.backbone.config.max_position_embeddings,
        "structure_vocab_size": 1, "byte_width": model.config.byte_width,
    }
    model.float().eval()
    output_directory.mkdir(parents=True, exist_ok=True)
    manifest_path = output_directory / "manifest.json"
    source_files = ("model.py", "pretrained.py", "source_alignment.py", "deployed_tokenization.py", "tokenization.py", "decoding.py", "tags.py", "windowing.py", "inference.py", "export.py", "onnx_inference.py")
    source_root = Path(__file__).parent
    metadata = {"schema_version": 1, "complete": False, "created_utc": datetime.now(timezone.utc).isoformat(),
                "checkpoint_sha256": checkpoint_hash, "tokenizer_sha256": tokenizer_hash,
                "checkpoint_step": checkpoint.get("step"), "model_kind": kind, "model_config": model_config,
                "runtime_config": runtime_config,
                "model_parameters": sum(parameter.numel() for parameter in model.parameters()),
                "source_sha256": {name: _sha(source_root / name) for name in source_files},
                "versions": {name: importlib.metadata.version(name) for name in ("torch", "onnx", "onnxruntime", "numpy", "tokenizers")},
                "labels": {"purposes": list(PURPOSES), "statuses": list(STATUSES), "boundary_tags": list(TAG_NAMES)},
                "tokenizer_file": tokenizer_file, "tokenizer_files": tokenizer_files, "variants": {},
                "protocol": {"opset": 17, "exporter": "PyTorch legacy TorchScript dynamo=False",
                    "dynamic_axes": "batch, token positions, byte positions, candidate count; empty bytes use one masked storage position; Ettin preserves official active special tokens; zero candidates return empty logits without a classifier call",
                    "backbone": "Actual saved model without replacement; Ettin retains upstream local/global attention, RoPE, masks and special tokens",
                    "encode_once": "Span classification consumes cached byte and semantic features and never re-encodes the message",
                    "quantization": "Selective dynamic per-channel constant MatMul/Gemm only; embeddings, convolution and nonconstant attention products stay outside this weight quantization",
                    "quantization_configuration": quantization,
                    "ranking": "boundary confidence * summed auth/reset/transaction probability * current probability; role/status argmax are diagnostics, not acceptance vetoes",
                    "scores_are_calibrated_probabilities": False,
                    "production_scope": "NumPy/ORT core and saved scratch or official Ettin text/window tokenizer require no Torch or Transformers; export and training use Torch"}}
    _write(manifest_path, metadata)
    try:
        for name in tokenizer_files:
            destination = output_directory / name
            destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(checkpoint_directory / name, destination)
        sample = tokenizer.encode_batch(["Export example 062739.", "🙂 Another value Q7m2.", ""])
        with torch.inference_mode():
            features = model.encode(sample)
            starts = torch.zeros((3, 2), dtype=torch.long)
            ends = torch.ones_like(starts)
            mask = torch.tensor([[True, False], [True, False], [False, False]])
            specs = {
                "encode": (_EncoderGraph(model), tuple(sample[name] for name in ENCODER_INPUTS), ENCODER_INPUTS, ENCODER_OUTPUTS,
                    {name: {0: "batch", 1: "tokens" if name in ("input_ids", "attention_mask", "structure_ids", "projected_semantic") else "bytes"}
                     for name in (*ENCODER_INPUTS, *ENCODER_OUTPUTS)}),
                "classify": (_ClassifierGraph(model), (features.byte_features, features.projected_semantic, features.attention_mask, starts, ends, mask), CLASSIFIER_INPUTS, CLASSIFIER_OUTPUTS,
                    {name: {0: "batch", 1: "bytes" if name == "byte_features" else "tokens" if name in ("projected_semantic", "attention_mask") else "candidates"}
                     for name in (*CLASSIFIER_INPUTS, *CLASSIFIER_OUTPUTS)}),
            }
            for graph, (wrapper, inputs, input_names, output_names, axes) in specs.items():
                path = output_directory / f"{graph}.fp32.onnx"
                torch.onnx.export(wrapper.eval(), inputs, str(path), input_names=list(input_names), output_names=list(output_names),
                                  dynamic_axes=axes, opset_version=17, dynamo=False, do_constant_folding=True)
                onnx.checker.check_model(str(path))
                metadata["variants"].setdefault("fp32", {})[graph] = _file(path)
                if quantize:
                    quantized = output_directory / f"{graph}.int8.onnx"
                    _quantize_graph(path, quantized, quantization_recipe)
                    metadata["variants"].setdefault("int8", {})[graph] = _file(quantized)
        _write(manifest_path, metadata)
        metadata["synthetic_parity"] = verify_exports(model, tokenizer, output_directory, list(metadata["variants"]), threads)
        if checkpoint_hash != _sha(checkpoint_directory / "best.pt") or any(expected != _sha(checkpoint_directory / name) for name, expected in tokenizer_files.items()):
            raise ValueError("Checkpoint/tokenizer changed during export")
        metadata["elapsed_seconds"] = time.perf_counter() - started
        metadata["complete"] = True
        _write(manifest_path, metadata)
        return metadata
    except Exception as error:
        metadata["complete"] = False
        metadata["error"] = f"{type(error).__name__}: {error}"
        _write(manifest_path, metadata)
        raise


def requantize_export(checkpoint_directory: str | Path, source_directory: str | Path,
                      output_directory: str | Path, *, recipe: str, threads: int = 1) -> dict:
    """Derive a new bundle from immutable FP32 graphs; never retrace or overwrite."""
    configuration = _quantization_configuration(recipe)
    checkpoint_directory, source_directory, output_directory = map(Path, (checkpoint_directory, source_directory, output_directory))
    if output_directory.exists() and any(output_directory.iterdir()):
        raise ValueError("Requantization requires a new empty output directory")
    source_manifest = source_directory / "manifest.json"
    source_hash = _sha(source_manifest)
    metadata = json.loads(source_manifest.read_text())
    if not metadata.get("complete") or "fp32" not in metadata["variants"]:
        raise ValueError("Source export must contain completed FP32 graphs")
    checkpoint_hash = _sha(checkpoint_directory / "best.pt")
    if checkpoint_hash != metadata["checkpoint_sha256"]:
        raise ValueError("Source FP32 export and checkpoint differ")
    source_files = {entry["file"]: entry["sha256"] for entry in metadata["variants"]["fp32"].values()}
    source_files.update(metadata.get("tokenizer_files", {metadata["tokenizer_file"]: metadata["tokenizer_sha256"]}))
    for name, expected in source_files.items():
        if _sha(source_directory / name) != expected:
            raise ValueError("Source graph/tokenizer hash mismatch")
    output_directory.mkdir(parents=True, exist_ok=True)
    for name in source_files:
        destination = output_directory / name
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source_directory / name, destination)
    metadata.update(complete=False, created_utc=datetime.now(timezone.utc).isoformat(),
                    derivation={"source_manifest_sha256": source_hash, "source_files_sha256": source_files,
                                "quantization_export_source_sha256": _sha(Path(__file__)),
                                "method": "Copied immutable FP32 graphs; no retracing or weight changes before quantization"})
    metadata["protocol"]["quantization_configuration"] = configuration
    metadata["protocol"]["quantization"] = "Selective dynamic per-channel constant MatMul/Gemm only; see explicit recipe configuration"
    metadata["variants"] = {"fp32": metadata["variants"]["fp32"], "int8": {}}
    metadata.pop("synthetic_parity", None)
    metadata.pop("elapsed_seconds", None)
    manifest_path = output_directory / "manifest.json"
    _write(manifest_path, metadata)
    try:
        for graph, entry in metadata["variants"]["fp32"].items():
            path = output_directory / f"{graph}.int8.onnx"
            _quantize_graph(output_directory / entry["file"], path, recipe)
            metadata["variants"]["int8"][graph] = _file(path)
        _write(manifest_path, metadata)
        torch.set_num_threads(threads)
        model, tokenizer, _ = load_checkpoint(checkpoint_directory, "cpu")
        metadata["synthetic_parity"] = verify_exports(model.float().eval(), tokenizer, output_directory, ["fp32", "int8"], threads)
        if checkpoint_hash != _sha(checkpoint_directory / "best.pt") or source_hash != _sha(source_manifest):
            raise ValueError("Source checkpoint/export changed during requantization")
        if any(_sha(source_directory / name) != expected for name, expected in source_files.items()):
            raise ValueError("Source graph/tokenizer changed during requantization")
        metadata["complete"] = True
        _write(manifest_path, metadata)
        return metadata
    except Exception as error:
        metadata.update(complete=False, error=f"{type(error).__name__}: {error}")
        _write(manifest_path, metadata)
        raise


def compare_development(checkpoint_directory: Path, directory: Path, data: Path,
                        *, limit: int = 256, threads: int = 1, benchmark: bool = False,
                        batch_size: int = 8, report_name: str = "development-parity.json") -> dict:
    """Compare trained outputs on development only, without changing weights/thresholds."""
    from .evaluation import evaluate_predictions

    if limit < 1:
        raise ValueError("Development limit must be positive")
    if isinstance(batch_size, bool) or not isinstance(batch_size, int) or batch_size < 1:
        raise ValueError("Development batch size must be a positive integer")
    if Path(report_name).name != report_name or not report_name.endswith(".json"):
        raise ValueError("Development report name must be a plain JSON filename")
    rows = []
    with data.open(encoding="utf-8") as handle:
        for line in handle:
            row = json.loads(line)
            if row.get("split") not in ("dev", "development"):
                raise ValueError("Export comparison may read only development rows")
            rows.append(row)
            if len(rows) == limit:
                break
    if not rows:
        raise ValueError("Development data is empty")
    torch.set_num_threads(threads)
    model, tokenizer, _ = load_checkpoint(checkpoint_directory, "cpu")
    manifest = json.loads((directory / "manifest.json").read_text())
    if manifest["checkpoint_sha256"] != _sha(checkpoint_directory / "best.pt"):
        raise ValueError("Export and development comparison use different checkpoints")
    runtimes = {name: OnnxOTPModel(directory, name, threads) for name in manifest["variants"]}
    deployed_tokenizer = load_deployed_tokenizer(directory)
    predictions = {"torch_fp32": torch_predict_rows(model, tokenizer, rows, "cpu", batch_size=batch_size)}
    predictions.update({name: ort_predict_rows(runtime, deployed_tokenizer, rows, batch_size=batch_size) for name, runtime in runtimes.items()})
    reference = predictions["torch_fp32"]
    report = {"scope": "Development numerical/task regression only; no final test or calibration accessed",
              "data_sha256": _sha(data), "rows": len(rows), "row_ids": [row["id"] for row in rows],
              "checkpoint_sha256": manifest["checkpoint_sha256"], "threshold": .5,
              "batch_size": batch_size, "threads": threads,
              "quality_pass_timing": "Instrumented correctness run; latency fields are not suitable for performance comparisons",
              "metrics": {name: evaluate_predictions(rows, values, .5)["summary"] for name, values in predictions.items()},
              "signature_disagreements_vs_torch": {}, "max_aligned_score_error_vs_torch": {},
              "boundary_disagreements_vs_torch": {}, "action_set_disagreements_vs_torch": {},
              "predictions": predictions}
    for name, values in predictions.items():
        report["signature_disagreements_vs_torch"][name] = sum(_signature(a) != _signature(b) for a, b in zip(reference, values, strict=True))
        report["boundary_disagreements_vs_torch"][name] = sum(
            [(s["start"], s["end"], s["text"]) for s in a.get("proposals", [])] !=
            [(s["start"], s["end"], s["text"]) for s in b.get("proposals", [])]
            for a, b in zip(reference, values, strict=True))
        report["action_set_disagreements_vs_torch"][name] = sum(
            {s["text"] for s in a["spans"] if s["score"] >= .5} !=
            {s["text"] for s in b["spans"] if s["score"] >= .5}
            for a, b in zip(reference, values, strict=True))
        differences = [abs(a["score"] - b["score"]) for left, right in zip(reference, values, strict=True)
                       if _signature(left) == _signature(right) and not left.get("error")
                       for a, b in zip(left["proposals"], right["proposals"], strict=True)]
        report["max_aligned_score_error_vs_torch"][name] = max(differences, default=0.0)
    report["fp32_exact_prediction_match"] = report["signature_disagreements_vs_torch"]["fp32"] == 0
    if benchmark:
        report["benchmark"] = benchmark_development(model, tokenizer, runtimes, rows, threads)
        report["isolated_core_process_memory"] = measure_core_memory(directory, list(runtimes), threads)
    _write(directory / report_name, report)
    if not report["fp32_exact_prediction_match"]:
        raise ValueError(f"FP32 development predictions differ; inspect {report_name}")
    return report


def benchmark_development(model, tokenizer, runtimes, rows, threads: int) -> dict:
    """Batch-one text-to-proposals timings; decoding and both graph calls included."""
    ordered = sorted(rows, key=lambda row: len(row["text"].encode("utf-8")))
    selected = []
    for quantile in (.25, .5, .9, .99):
        row = ordered[min(len(ordered) - 1, int(quantile * (len(ordered) - 1)))]
        if row["id"] not in {item["id"] for item in selected}:
            selected.append(row)
    repeats, warmup = 20, 3
    result = {"scope": "Development-selected length cases; not a workload distribution or production tail guarantee",
              "threads": threads, "cpu_affinity": sorted(os.sched_getaffinity(0)),
              "batch": 1, "repeats": repeats, "warmup": warmup, "cases": [],
              "includes": "Research tokenizer, input conversion/validation, encoder, constrained UTF-8 decoder, cached candidate classification and Python proposal construction",
              "excludes": "MIME/HTML normalization, process/session startup, Go/IPC, calibration decision and clipboard",
              "order": "Seeded random interleaving of runtime variants per repeat"}
    torch.set_num_threads(threads)
    rng = random.Random(1729)
    with torch.inference_mode():
        for row in selected:
            run = {"torch_fp32": lambda r=row: torch_predict_batch(model, tokenizer, [r], "cpu")}
            run.update({name: (lambda runtime=runtime, r=row: ort_predict_batch(runtime, tokenizer, [r])) for name, runtime in runtimes.items()})
            for function in run.values():
                for _ in range(warmup):
                    function()
            samples = {name: [] for name in run}
            for _ in range(repeats):
                order = list(run)
                rng.shuffle(order)
                for name in order:
                    started = time.perf_counter_ns()
                    run[name]()
                    samples[name].append((time.perf_counter_ns() - started) / 1e6)
            encoded = tokenizer.encode(row["text"])
            result["cases"].append({"id": row["id"], "bytes": len(encoded.byte_ids), "tokens": len(encoded.input_ids),
                "runtimes": {name: {"median_ms": statistics.median(values),
                                     "sample_p95_ms": sorted(values)[math.ceil(.95 * len(values)) - 1],
                                     "samples_ms": values} for name, values in samples.items()}})
    return result


def measure_core_memory(directory: Path, variants: list[str], threads: int) -> dict:
    """Fresh subprocess per variant: measure actual ORT-core RSS without Torch."""
    source = """
import json, sys, time
started = time.perf_counter()
import numpy as np
from otp_specialist.onnx_inference import OnnxOTPModel
def memory_field(name):
    with open('/proc/self/status') as handle:
        return int(next(line for line in handle if line.startswith(name+':')).split()[1]) * 1024
def rss():
    return memory_field('VmRSS')
before = rss()
load_started = time.perf_counter()
model = OnnxOTPModel(sys.argv[1], sys.argv[2], int(sys.argv[3]))
load_seconds = time.perf_counter() - load_started
loaded = rss()
tokens, size = min(512, model.config.max_positions), 2048
inputs = {'input_ids':np.zeros((1,tokens),dtype=np.int64), 'attention_mask':np.ones((1,tokens),dtype=np.bool_),
          'structure_ids':np.zeros((1,tokens),dtype=np.int64), 'byte_ids':np.zeros((1,size),dtype=np.int64),
          'byte_mask':np.ones((1,size),dtype=np.bool_), 'byte_to_token':(np.arange(size)*tokens//size)[None].astype(np.int64)}
features = model.encode(inputs)
starts = np.arange(13,dtype=np.int64)[None]
model.classify(features, starts, starts+1)
print(json.dumps({'rss_after_import_bytes':before, 'rss_loaded_bytes':loaded, 'rss_after_forward_bytes':rss(),
                  'peak_rss_bytes':memory_field('VmHWM'),
                  'session_load_seconds':load_seconds, 'import_load_forward_seconds':time.perf_counter()-started,
                  'torch_imported':'torch' in sys.modules, 'tokens':tokens, 'bytes':size, 'candidates':13}))
"""
    environment = dict(os.environ)
    environment["PYTHONPATH"] = str(Path(__file__).resolve().parent.parent) + os.pathsep + environment.get("PYTHONPATH", "")
    measurements = {}
    for variant in variants:
        process = subprocess.run([sys.executable, "-c", source, str(directory.resolve()), variant, str(threads)],
                                 env=environment, check=True, text=True, capture_output=True, timeout=60)
        measurements[variant] = json.loads(process.stdout)
        if measurements[variant]["torch_imported"]:
            raise RuntimeError("ORT core unexpectedly imports Torch")
    return {"scope": "Fresh Linux Python/NumPy/ORT process, two graph sessions, one synthetic 512-token/2048-byte forward and 13 cached candidates; not complete application RSS",
            "peak_counter": "Linux /proc/self/status VmHWM; rusage ru_maxrss can inherit a parent's pre-exec peak and is not used",
            "startup_scope": "Fresh process with filesystem caches already warm; session-load time excludes Python and module imports",
            "excludes": "Text tokenizer, constrained decoder, MIME/HTML parser, Go/IPC and UI; see parallel probe for full text adapter RSS",
            "measurements": measurements}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkpoint", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--threads", type=int, default=1)
    parser.add_argument("--fp32-only", action="store_true")
    parser.add_argument("--quantization-recipe", choices=QUANTIZATION_RECIPES, default="u8s8")
    parser.add_argument("--from-fp32", type=Path, help="Copy immutable FP32 graphs from this bundle and quantize into a new directory")
    parser.add_argument("--development", type=Path)
    parser.add_argument("--development-limit", type=int, default=256)
    parser.add_argument("--development-batch-size", type=int, default=8)
    parser.add_argument("--development-report-name", default="development-parity.json")
    parser.add_argument("--benchmark-development", action="store_true")
    args = parser.parse_args()
    if args.from_fp32 and args.fp32_only:
        parser.error("--from-fp32 requires quantization")
    metadata = (requantize_export(args.checkpoint, args.from_fp32, args.output, recipe=args.quantization_recipe, threads=args.threads)
                if args.from_fp32 else export_checkpoint(args.checkpoint, args.output, quantize=not args.fp32_only,
                    threads=args.threads, quantization_recipe=args.quantization_recipe))
    if args.benchmark_development and args.development is None:
        parser.error("--benchmark-development requires --development")
    if args.development:
        report = compare_development(args.checkpoint, args.output, args.development, limit=args.development_limit,
                                     threads=args.threads, benchmark=args.benchmark_development,
                                     batch_size=args.development_batch_size, report_name=args.development_report_name)
        print(json.dumps({"development_fp32_exact_match": report["fp32_exact_prediction_match"],
                          "signature_disagreements_vs_torch": report["signature_disagreements_vs_torch"]}))
    print(json.dumps({"complete": metadata["complete"], "output": str(args.output),
                      "variants": {name: sum(graph["bytes"] for graph in graphs.values()) for name, graphs in metadata["variants"].items()},
                      "synthetic_fp32_parity": metadata["synthetic_parity"]["fp32_exact_prediction_match"]}))


if __name__ == "__main__":
    main()
