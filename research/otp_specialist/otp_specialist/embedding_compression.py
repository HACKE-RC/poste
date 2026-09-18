"""Isolated row-wise int8 embedding weights; all model activations stay FP32.

Gather quantized rows before Cast/scaling. This is an established weight-only
quantization technique, not a claim of a novel quantizer or learned method.
"""

from __future__ import annotations

import argparse
from collections import Counter
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

import numpy as np
import onnx
from onnx import TensorProto, helper, numpy_helper


VARIANT = "int8_embedding"


def sha256(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def write_json(path, value):
    Path(path).write_text(json.dumps(value, indent=2, allow_nan=False) + "\n")


def quantize_rows(values):
    values = np.asarray(values, dtype=np.float32)
    if values.ndim != 2 or not np.isfinite(values).all():
        raise ValueError("Embedding must be a finite float32 matrix")
    maxima = np.max(np.abs(values), axis=1)
    scales = np.where(maxima == 0, 1., np.maximum(maxima / 127., np.finfo(np.float32).tiny)).astype(np.float32)
    quantized = np.clip(np.rint(values / scales[:, None]), -127, 127).astype(np.int8)
    return quantized, scales


def compress_graph(source: Path, destination: Path, shape: tuple[int, int]) -> dict:
    graph = onnx.load(str(source))
    matches = [tensor for tensor in graph.graph.initializer if tuple(tensor.dims) == shape and tensor.data_type == TensorProto.FLOAT]
    if len(matches) != 1:
        raise ValueError("Expected exactly one FP32 semantic embedding initializer with the declared shape")
    original = matches[0]
    consumers = [node for node in graph.graph.node if original.name in node.input]
    if not consumers or any(node.op_type != "Gather" or node.input[0] != original.name or
        any(attribute.name == "axis" and attribute.i != 0 for attribute in node.attribute) for node in consumers):
        raise ValueError("Semantic embedding must only feed axis-zero Gather nodes")
    prefix = "poste_rowwise_embedding"
    names = {name for node in graph.graph.node for name in (*node.input, *node.output)} | {tensor.name for tensor in graph.graph.initializer}
    if any(name.startswith(prefix) for name in names):
        raise ValueError("Embedding compression names already exist")
    values = numpy_helper.to_array(original)
    quantized, scales = quantize_rows(values)
    q_name, scale_name, axes_name = prefix + "_weights", prefix + "_scales", prefix + "_axes"
    graph.graph.initializer.remove(original)
    graph.graph.initializer.extend([numpy_helper.from_array(quantized, q_name), numpy_helper.from_array(scales, scale_name),
                                   numpy_helper.from_array(np.array([-1], dtype=np.int64), axes_name)])
    replacements = []
    for index, node in enumerate(graph.graph.node):
        if node not in consumers:
            replacements.append(node)
            continue
        base = prefix + f"_{index}"
        replacements.extend([
            helper.make_node("Gather", [q_name, node.input[1]], [base + "_rows_int8"], name=base + "_gather_int8", axis=0),
            helper.make_node("Cast", [base + "_rows_int8"], [base + "_rows_fp32"], name=base + "_cast_rows", to=TensorProto.FLOAT),
            helper.make_node("Gather", [scale_name, node.input[1]], [base + "_row_scales"], name=base + "_gather_scales", axis=0),
            helper.make_node("Unsqueeze", [base + "_row_scales", axes_name], [base + "_broadcast_scales"], name=base + "_unsqueeze_scales"),
            helper.make_node("Mul", [base + "_rows_fp32", base + "_broadcast_scales"], list(node.output), name=base + "_dequantize_rows"),
        ])
    del graph.graph.node[:]
    graph.graph.node.extend(replacements)
    onnx.checker.check_model(graph)
    onnx.save(graph, str(destination))
    restored = quantized.astype(np.float32) * scales[:, None]
    return {"initializer": original.name, "shape": list(shape), "gather_consumers_replaced": len(consumers),
            "original_embedding_bytes": int(values.nbytes), "quantized_embedding_bytes": int(quantized.nbytes + scales.nbytes),
            "weight_max_abs_error": float(np.abs(restored - values).max()),
            "weight_mean_abs_error": float(np.abs(restored - values).mean()),
            "operation_order": "Gather int8 rows; Cast only selected rows; Gather row scales; broadcast multiply",
            "full_table_float_dequantization": False,
            "matmul_activations_quantized": False,
            "file": destination.name, "bytes": destination.stat().st_size, "sha256": sha256(destination),
            "operator_counts": dict(Counter(node.op_type for node in graph.graph.node)),
            "inputs": [value.name for value in graph.graph.input], "outputs": [value.name for value in graph.graph.output]}


def derive_bundle(source: Path, destination: Path) -> dict:
    if destination.exists() and any(destination.iterdir()):
        raise ValueError("Use a new empty directory; source bundles remain immutable")
    metadata = json.loads((source / "manifest.json").read_text())
    if not metadata.get("complete") or metadata.get("model_kind") != "ettin":
        raise ValueError("A completed native Ettin FP32 bundle is required")
    fp32 = metadata["variants"]["fp32"]
    files = {entry["file"]: entry["sha256"] for entry in fp32.values()} | metadata["tokenizer_files"]
    if any(sha256(source / name) != expected for name, expected in files.items()):
        raise ValueError("Original graph/tokenizer hash mismatch")
    source_manifest_hash = sha256(source / "manifest.json")
    destination.mkdir(parents=True, exist_ok=True)
    for name in [fp32["classify"]["file"], *metadata["tokenizer_files"]]:
        copied = destination / name
        copied.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source / name, copied)
    metadata.update(complete=False, created_utc=datetime.now(timezone.utc).isoformat(),
                    derivation={"source_manifest_sha256": source_manifest_hash, "source_files_sha256": files,
                                "compression_source_sha256": sha256(Path(__file__))})
    metadata.pop("synthetic_parity", None)
    metadata.pop("elapsed_seconds", None)
    metadata["protocol"]["quantization"] = "Only semantic embedding rows use symmetric int8 weights and per-row FP32 scales; other weights and all activations remain FP32"
    metadata["protocol"].pop("quantization_configuration", None)
    metadata["variants"] = {}
    write_json(destination / "manifest.json", metadata)
    try:
        hf = metadata["model_config"]["hf_config"]
        compressed = compress_graph(source / fp32["encode"]["file"], destination / "encode.int8-embedding.onnx",
                                    (hf["vocab_size"], hf["hidden_size"]))
        metadata["embedding_compression"] = compressed
        metadata["variants"][VARIANT] = {"encode": {key: compressed[key] for key in ("file", "bytes", "sha256", "operator_counts", "inputs", "outputs")},
                                         "classify": fp32["classify"]}
        metadata["complete"] = True
        write_json(destination / "manifest.json", metadata)
        if sha256(source / "manifest.json") != source_manifest_hash or any(sha256(source / name) != expected for name, expected in files.items()):
            raise ValueError("Original bundle changed during compression")
        return metadata
    except Exception as error:
        metadata.update(complete=False, error=f"{type(error).__name__}: {error}")
        write_json(destination / "manifest.json", metadata)
        raise


def compare_synthetic(source, compressed):
    from .deployed_tokenization import load_deployed_tokenizer
    from .onnx_inference import OnnxOTPModel, predict_rows

    tokenizer = load_deployed_tokenizer(source)
    runtimes = {"fp32": OnnxOTPModel(source, "fp32", 1), VARIANT: OnnxOTPModel(compressed, VARIANT, 1)}
    cases = [[""], ["🙂 Use Å7q2. Repeated Å7q2."], ["", "Your code is 063927.", "é 碼４２ [PAD]"],
             ["A service availability notice. " * 100 + "Use 061739.", "Short note."]]
    records = []
    for texts in cases:
        inputs = tokenizer.encode_numpy_batch(texts)
        features = {name: runtime.encode(inputs) for name, runtime in runtimes.items()}
        entry = {"batch": len(texts), "tokens": inputs["input_ids"].shape[1], "bytes": inputs["byte_ids"].shape[1], "outputs": {}}
        for name in ("boundary_logits", "byte_features", "projected_semantic"):
            reference, actual = getattr(features["fp32"], name), getattr(features[VARIANT], name)
            if reference.shape != actual.shape or not np.isfinite(actual).all():
                raise ValueError("Compressed graph changes shape or produces nonfinite outputs")
            entry["outputs"][name] = {"shape": list(actual.shape), "max_abs_error": float(np.max(np.abs(actual - reference)))}
        rows = [{"id": str(index), "text": text} for index, text in enumerate(texts)]
        predictions = {name: predict_rows(runtime, tokenizer, rows, batch_size=1) for name, runtime in runtimes.items()}
        if any(prediction.get("error") for values in predictions.values() for prediction in values):
            raise ValueError("Compressed synthetic complete-window inference failed")
        entry["action_set_disagreements"] = sum({s["text"] for s in a["spans"] if s["score"] >= .5} != {s["text"] for s in b["spans"] if s["score"] >= .5}
            for a, b in zip(predictions["fp32"], predictions[VARIANT], strict=True))
        records.append(entry)
    return {"scope": "Synthetic dynamic Unicode/empty/padded/multiple-position operation, not accuracy certification", "cases": records}


def compare_development(source, compressed, data, limit, name):
    from .deployed_tokenization import load_deployed_tokenizer
    from .onnx_inference import OnnxOTPModel, predict_rows
    from .evaluation import evaluate_predictions

    rows = [json.loads(line) for line in data.read_text().splitlines() if line.strip()]
    if any(row.get("split") not in ("dev", "development") for row in rows):
        raise ValueError("Compression comparison only accepts development rows")
    rows = rows[:limit]
    if len(rows) != limit:
        raise ValueError("Development comparison must retain its declared row count")
    predictions = {}
    for variant, directory in (("fp32", source), (VARIANT, compressed)):
        predictions[variant] = predict_rows(OnnxOTPModel(directory, variant, 1), load_deployed_tokenizer(directory), rows, batch_size=1)
    metrics = {variant: evaluate_predictions(rows, values, .5)["summary"] for variant, values in predictions.items()}
    signature = lambda row: [(span["start"], span["end"], span["text"]) for span in row.get("spans", [])]
    score_differences = [abs(a["score"] - b["score"]) for left, right in zip(predictions["fp32"], predictions[VARIANT], strict=True)
                         if signature(left) == signature(right) for a, b in zip(left["spans"], right["spans"], strict=True)]
    result = {"rows": len(rows), "data_sha256": sha256(data), "threshold": .5, "batch_size": 1,
              "timing_scope": "Quality pass; latency instrumentation unsuitable for CPU speed comparisons", "metrics": metrics,
              "source_span_disagreements": sum(signature(a) != signature(b) for a, b in zip(predictions["fp32"], predictions[VARIANT], strict=True)),
              "action_set_disagreements": sum({s["text"] for s in a["spans"] if s["score"] >= .5} != {s["text"] for s in b["spans"] if s["score"] >= .5} for a, b in zip(predictions["fp32"], predictions[VARIANT], strict=True)),
              "max_aligned_score_drift": max(score_differences, default=0.), "predictions": predictions}
    raw = compressed / f"{name}.json"
    write_json(raw, result)
    return {key: value for key, value in result.items() if key != "predictions"} | {"raw_report_sha256": sha256(raw)}


def fresh_memory(source, compressed, python):
    code = """
import json,sys
from pathlib import Path
from otp_specialist.onnx_inference import OnnxOTPModel,predict_rows
from otp_specialist.deployed_tokenization import load_deployed_tokenizer
def memory():
 d=dict(line.split(':',1) for line in Path('/proc/self/status').read_text().splitlines())
 return {'rss_bytes':int(d['VmRSS'].split()[0])*1024,'peak_rss_bytes':int(d['VmHWM'].split()[0])*1024,'resident_threads':int(d['Threads'])}
before=memory()
model=OnnxOTPModel(sys.argv[1],sys.argv[2],1,classifier_threads=1)
tokenizer=load_deployed_tokenizer(sys.argv[1])
loaded=memory()
rows=[{'id':'long','text':'A service availability notice. '*100+'Use 061739.'},{'id':'unicode','text':'🙂 Å7q2. 063927.'},{'id':'empty','text':''}]
predictions=predict_rows(model,tokenizer,rows,batch_size=1)
assert not any(row.get('error') for row in predictions)
print(json.dumps({'after_import':before,'after_load':loaded,'after_inference':memory(),'torch_imported':'torch' in sys.modules,'transformers_imported':'transformers' in sys.modules}))
"""
    environment = dict(os.environ, PYTHONPATH=str(Path(__file__).resolve().parents[1]), OMP_NUM_THREADS="1", OPENBLAS_NUM_THREADS="1", MKL_NUM_THREADS="1", TOKENIZERS_PARALLELISM="false", POSTE_OTP_DECODER="python")
    result = {}
    for variant, directory in (("fp32", source), (VARIANT, compressed)):
        output = subprocess.check_output([str(python), "-c", code, str(directory), variant], env=environment, text=True, timeout=90)
        result[variant] = json.loads(output)
        if result[variant]["torch_imported"] or result[variant]["transformers_imported"]:
            raise ValueError("Deployment memory process imported a training framework")
    return {"scope": "One fresh direct process per variant, identical synthetic long/Unicode/empty workload; no timing claims or full application memory guarantee", "variants": result}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--generated-dev", type=Path, required=True)
    parser.add_argument("--natural-dev", type=Path, required=True)
    parser.add_argument("--runtime-python", type=Path, required=True)
    parser.add_argument("--evidence", type=Path, required=True)
    args = parser.parse_args()
    metadata = derive_bundle(args.source, args.output)
    evidence = {"hypothesis": "Isolated embedding weight compression avoids activation-quantization regressions while reducing pretrained-model storage; not a novel quantizer",
        "scope": "One predeclared row-wise symmetric int8 recipe, generated1024 and natural120 development at0.5, no calibration/challenge/public evaluation",
        "checkpoint_sha256": metadata["checkpoint_sha256"], "source_manifest_sha256": metadata["derivation"]["source_manifest_sha256"],
        "compression_source_sha256": sha256(Path(__file__)), "embedding": metadata["embedding_compression"],
        "graph_bytes": sum(entry["bytes"] for entry in metadata["variants"][VARIANT].values())}
    evidence["synthetic"] = compare_synthetic(args.source, args.output)
    write_json(args.evidence, evidence)
    evidence["generated_dev1024"] = compare_development(args.source, args.output, args.generated_dev, 1024, "generated-dev")
    write_json(args.evidence, evidence)
    evidence["natural_dev120"] = compare_development(args.source, args.output, args.natural_dev, 120, "natural-dev")
    evidence["fresh_process_memory"] = fresh_memory(args.source, args.output, args.runtime_python)
    for key in ("generated_dev1024", "natural_dev120"):
        for metrics in evidence[key]["metrics"].values():
            metrics.pop("latency_ms", None)
            metrics.pop("single_action_zero_error_upper95", None)
    evidence["derived_manifest_sha256"] = sha256(args.output / "manifest.json")
    write_json(args.evidence, evidence)
    print(json.dumps({"graph_bytes": evidence["graph_bytes"], "action_disagreements": {key: evidence[key]["action_set_disagreements"] for key in ("generated_dev1024", "natural_dev120")}}))


if __name__ == "__main__":
    main()
