"""Torch-free NumPy/ONNX inference with one encoder call and cached span heads."""

from __future__ import annotations

from dataclasses import dataclass
import hashlib
import json
from pathlib import Path
import time
from types import SimpleNamespace
from typing import Mapping

import numpy as np
import onnxruntime as ort


@dataclass(frozen=True)
class OnnxFeatures:
    boundary_logits: np.ndarray
    byte_features: np.ndarray
    projected_semantic: np.ndarray
    byte_mask: np.ndarray
    attention_mask: np.ndarray
    runtime_id: int


def _array(value, name: str, *, boolean: bool = False) -> np.ndarray:
    # Duck typing lets the research harness pass CPU torch tensors without
    # requiring torch in this module or in a native/NumPy caller.
    if hasattr(value, "detach"):
        value = value.detach().cpu().numpy()
    array = np.asarray(value)
    if boolean:
        if array.dtype != np.bool_:
            raise ValueError(f"{name} must contain boolean values")
        return np.ascontiguousarray(array, dtype=np.bool_)
    if array.dtype.kind not in "iu":
        raise ValueError(f"{name} must contain integer values")
    if array.dtype.kind == "u" and array.size and array.max() > np.iinfo(np.int64).max:
        raise ValueError(f"{name} exceeds int64 range")
    return np.ascontiguousarray(array, dtype=np.int64)


def _prefix_mask(mask: np.ndarray, name: str) -> None:
    if mask.ndim != 2 or (mask[:, 1:] & ~mask[:, :-1]).any():
        raise ValueError(f"{name} must be a right-padded prefix mask")


def _softmax(logits: np.ndarray) -> np.ndarray:
    shifted = logits - logits.max(axis=-1, keepdims=True)
    exp = np.exp(shifted)
    return exp / exp.sum(axis=-1, keepdims=True)


class OnnxOTPModel:
    def __init__(self, directory: str | Path, variant: str = "fp32", threads: int = 1,
                 *, classifier_threads: int | None = None, execution_mode: str = "sequential",
                 interop_threads: int = 1, verify_hashes: bool = True, _allow_incomplete: bool = False):
        directory = Path(directory)
        self.metadata = json.loads((directory / "manifest.json").read_text())
        if not self.metadata.get("complete") and not _allow_incomplete:
            raise ValueError("Export is incomplete or failed parity validation")
        if variant not in self.metadata["variants"]:
            raise ValueError(f"Unavailable export variant: {variant}")
        if isinstance(threads, bool) or not isinstance(threads, int) or threads < 1:
            raise ValueError("threads must be a positive integer")
        classifier_threads = threads if classifier_threads is None else classifier_threads
        if any(isinstance(value, bool) or not isinstance(value, int) or value < 1 for value in (classifier_threads, interop_threads)):
            raise ValueError("classifier/interop threads must be positive integers")
        if execution_mode not in ("sequential", "parallel"):
            raise ValueError("execution_mode must be sequential or parallel")
        self.model_kind = self.metadata.get("model_kind", "scratch")
        self.config = SimpleNamespace(**self.metadata.get("runtime_config", self.metadata["model_config"]))
        self.variant = variant
        self.purposes = tuple(self.metadata["labels"]["purposes"])
        self.statuses = tuple(self.metadata["labels"]["statuses"])
        self.runtime_configuration = {"encoder_intra_threads": threads, "classifier_intra_threads": classifier_threads,
                                      "encoder_execution_mode": execution_mode, "encoder_interop_threads": interop_threads,
                                      "classifier_execution_mode": "sequential", "classifier_interop_threads": 1,
                                      "session_pools": 2, "spinning": False}
        self.sessions = {}
        for graph in ("encode", "classify"):
            options = ort.SessionOptions()
            options.intra_op_num_threads = threads if graph == "encode" else classifier_threads
            options.inter_op_num_threads = interop_threads if graph == "encode" else 1
            options.execution_mode = ort.ExecutionMode.ORT_PARALLEL if graph == "encode" and execution_mode == "parallel" else ort.ExecutionMode.ORT_SEQUENTIAL
            options.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
            options.add_session_config_entry("session.intra_op.allow_spinning", "0")
            options.add_session_config_entry("session.inter_op.allow_spinning", "0")
            entry = self.metadata["variants"][variant][graph]
            path = directory / entry["file"]
            if verify_hashes and hashlib.sha256(path.read_bytes()).hexdigest() != entry["sha256"]:
                raise ValueError(f"Exported {graph} graph hash mismatch")
            self.sessions[graph] = ort.InferenceSession(str(path), options, providers=["CPUExecutionProvider"])
        self.runtime_id = id(self)
        self.input_names = {name: {value.name for value in session.get_inputs()} for name, session in self.sessions.items()}

    def eval(self):
        return self

    def encode(self, inputs: Mapping) -> OnnxFeatures:
        ids = _array(inputs["input_ids"], "input_ids")
        if ids.ndim != 2 or min(ids.shape) < 1 or ids.shape[1] > self.config.max_positions:
            raise ValueError("Use nonempty storage and window semantic sequences above max_positions")
        token_mask = _array(inputs["attention_mask"], "attention_mask", boolean=True)
        byte_ids = _array(inputs["byte_ids"], "byte_ids")
        byte_mask = _array(inputs["byte_mask"], "byte_mask", boolean=True)
        mapping = _array(inputs["byte_to_token"], "byte_to_token")
        structure = _array(inputs.get("structure_ids", np.zeros_like(ids)), "structure_ids")
        if token_mask.shape != ids.shape or structure.shape != ids.shape:
            raise ValueError("Token IDs, mask, and structure must share shape")
        if byte_ids.ndim != 2 or min(byte_ids.shape) < 1 or byte_ids.shape[0] != ids.shape[0]:
            raise ValueError("Byte storage must have shape [batch, nonzero padded bytes]")
        if byte_mask.shape != byte_ids.shape or mapping.shape != byte_ids.shape:
            raise ValueError("Byte IDs, mask, and token mapping must share shape")
        _prefix_mask(token_mask, "attention_mask")
        _prefix_mask(byte_mask, "byte_mask")
        if (ids < 0).any() or (ids >= self.config.vocab_size).any():
            raise ValueError("Token ID outside vocabulary")
        if (byte_ids < 0).any() or (byte_ids > 255).any():
            raise ValueError("Byte ID outside [0,255]")
        if (structure < 0).any() or (structure >= self.config.structure_vocab_size).any():
            raise ValueError("Structure ID outside vocabulary")
        if (mapping < 0).any() or (mapping >= ids.shape[1]).any():
            raise ValueError("Byte-to-token coordinate outside padded token storage")
        if (byte_mask & ~np.take_along_axis(token_mask, mapping, axis=1)).any():
            raise ValueError("A real byte maps to a padded token")
        if self.model_kind == "ettin" and not token_mask.any(axis=1).all():
            raise ValueError("Official Ettin tokenization retains active special tokens for empty text")
        if self.model_kind != "ettin" and (token_mask.any(axis=1) != byte_mask.any(axis=1)).any():
            raise ValueError("Empty text must have both token and byte masks empty")
        feed = {"input_ids": ids, "attention_mask": token_mask, "byte_ids": byte_ids,
                "byte_mask": byte_mask, "byte_to_token": mapping, "structure_ids": structure}
        outputs = self.sessions["encode"].run(None, {key: value for key, value in feed.items() if key in self.input_names["encode"]})
        if not all(np.isfinite(value).all() for value in outputs):
            raise RuntimeError("Nonfinite encoder outputs")
        return OnnxFeatures(*outputs, byte_mask.copy(), token_mask.copy(), self.runtime_id)

    def classify(self, features: OnnxFeatures, span_starts, span_ends, span_mask=None) -> dict:
        if features.runtime_id != self.runtime_id:
            raise ValueError("Cached features came from a different runtime")
        starts = _array(span_starts, "span_starts")
        ends = _array(span_ends, "span_ends")
        if starts.ndim != 2 or ends.shape != starts.shape or starts.shape[0] != features.byte_features.shape[0]:
            raise ValueError("Span starts/ends must share shape [cached batch, candidates]")
        mask = np.ones_like(starts, dtype=np.bool_) if span_mask is None else _array(span_mask, "span_mask", boolean=True)
        if mask.shape != starts.shape:
            raise ValueError("span_mask must match span coordinates")
        lengths = features.byte_mask.sum(axis=1)[:, None]
        invalid = (starts < 0) | (ends <= starts) | (ends > lengths)
        if (invalid & mask).any():
            raise ValueError("A real candidate has invalid or padded byte coordinates")
        if not starts.shape[1]:
            return {"purpose_logits": np.zeros((*starts.shape, len(self.purposes)), dtype=np.float32),
                    "status_logits": np.zeros((*starts.shape, len(self.statuses)), dtype=np.float32)}
        feed = {"byte_features": features.byte_features, "projected_semantic": features.projected_semantic,
                "attention_mask": features.attention_mask, "span_starts": starts,
                "span_ends": ends, "span_mask": mask}
        purpose, status = self.sessions["classify"].run(None, feed)
        if not np.isfinite(purpose).all() or not np.isfinite(status).all():
            raise RuntimeError("Nonfinite classification outputs")
        return {"purpose_logits": purpose, "status_logits": status}


def predict_batch(model: OnnxOTPModel, tokenizer, rows: list[dict], *, stage_times: dict | None = None) -> list[dict]:
    """Text-to-proposals adapter; the native byte-BPE path imports no Torch."""
    if not rows:
        return []
    started = time.perf_counter()
    texts = [row["text"] for row in rows]
    batch = tokenizer.encode_numpy_batch(texts) if hasattr(tokenizer, "encode_numpy_batch") else tokenizer.encode_batch(texts, device="cpu")
    if stage_times is not None:
        stage_times["tokenize_ms"] = (time.perf_counter() - started) * 1000
    result = predict_encoded_batch(model, batch, rows, stage_times=stage_times)
    elapsed_ms = (time.perf_counter() - started) * 1000
    for row in result:
        row["latency_ms"] = elapsed_ms if len(rows) == 1 else None
        row["batch_latency_ms"] = elapsed_ms
    return result


def predict_encoded_batch(model: OnnxOTPModel, batch: Mapping, rows: list[dict], *, stage_times: dict | None = None) -> list[dict]:
    """Run pretokenized requests through the same decoder and cached heads."""
    if not rows:
        return []
    from .decoding import decode_spans

    started = time.perf_counter()
    features = model.encode(batch)
    encoded_at = time.perf_counter()
    decoded = decode_spans(features.boundary_logits, batch["metadata"], features.byte_mask)
    count = max(map(len, decoded), default=0)
    starts = np.zeros((len(rows), count), dtype=np.int64)
    ends = np.ones_like(starts)
    mask = np.zeros_like(starts, dtype=np.bool_)
    for i, spans in enumerate(decoded):
        for j, span in enumerate(spans):
            starts[i, j], ends[i, j], mask[i, j] = span.start_byte, span.end_byte, True
    decoded_at = time.perf_counter()
    logits = model.classify(features, starts, ends, mask)
    purpose, status = _softmax(logits["purpose_logits"]), _softmax(logits["status_logits"])
    eligible = {"auth", "reset", "transaction"}
    eligible_ids = [i for i, name in enumerate(model.purposes) if name in eligible]
    current = model.statuses.index("current")
    classified_at = time.perf_counter()
    elapsed_ms = (time.perf_counter() - started) * 1000
    result = []
    for i, (row, spans) in enumerate(zip(rows, decoded, strict=True)):
        offered, proposals = [], []
        for j, span in enumerate(spans):
            role = model.purposes[int(purpose[i, j].argmax())]
            state = model.statuses[int(status[i, j].argmax())]
            score = float(np.float32(span.confidence) * purpose[i, j, eligible_ids].sum() * status[i, j, current])
            proposal = {"start": span.start, "end": span.end, "text": span.text,
                        "score": score, "purpose": role, "status": state,
                        "boundary_score": span.confidence}
            proposals.append(proposal)
            # Purpose/status argmax are diagnostics. Acceptance uses the joint
            # ranking score; splitting auth probability across eligible roles
            # must not cause an additional hard subtype veto.
            offered.append(proposal)
        result.append({"id": row["id"], "spans": offered, "proposals": proposals,
                       "latency_ms": elapsed_ms if len(rows) == 1 else None,
                       "batch_latency_ms": elapsed_ms, "batch_size": len(rows)})
    if stage_times is not None:
        stage_times.update({"encode_ms": (encoded_at - started) * 1000,
                            "decode_and_candidates_ms": (decoded_at - encoded_at) * 1000,
                            "classify_and_softmax_ms": (classified_at - decoded_at) * 1000,
                            "format_ms": (time.perf_counter() - classified_at) * 1000})
    return result


def predict_rows(model: OnnxOTPModel, tokenizer, rows, batch_size: int = 1,
                 max_tokens: int = 512, overlap_tokens: int = 64):
    """Cover every source window and use the shared conservative global merge."""
    from .windowing import merge_window_spans, split_text

    if isinstance(batch_size, bool) or not isinstance(batch_size, int) or batch_size < 1:
        raise ValueError("batch_size must be positive")
    if batch_size == 1 and len(rows) > 1:
        return [predict_rows(model, tokenizer, [row], 1, max_tokens, overlap_tokens)[0] for row in rows]
    predictions, windows_by_id, queued, results = [], {}, [], {}
    started = time.perf_counter()
    for row in rows:
        try:
            windows = split_text(row["text"], tokenizer, max_tokens, overlap_tokens)
            windows_by_id[row["id"]] = windows
            for index, window in enumerate(windows):
                queued.append({"id": (row["id"], index), "text": window.text})
        except Exception as error:
            results[(row["id"], 0)] = {"error": type(error).__name__}
    for offset in range(0, len(queued), batch_size):
        part = queued[offset:offset + batch_size]
        try:
            results.update((item["id"], item) for item in predict_batch(model, tokenizer, part))
        except Exception as error:
            results.update((item["id"], {"error": type(error).__name__}) for item in part)
    for row in rows:
        windows = windows_by_id.get(row["id"], [])
        parts = [results[(row["id"], index)] for index in range(max(1, len(windows)))]
        errors = [part["error"] for part in parts if part.get("error")]
        if errors:
            predictions.append({"id": row["id"], "spans": [], "error": errors[0]})
            continue
        try:
            merged = merge_window_spans(windows, [part["spans"] for part in parts])
            predictions.append({"id": row["id"], "spans": merged.spans,
                                "proposals": merged.spans + merged.unresolved,
                                "unresolved": merged.unresolved, "window_count": len(windows),
                                "latency_ms": None})
        except Exception as error:
            predictions.append({"id": row["id"], "spans": [], "error": type(error).__name__})
    if len(predictions) == 1:
        predictions[0]["latency_ms"] = (time.perf_counter() - started) * 1000
    return predictions
