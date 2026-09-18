"""Legal byte BILOU decoding and exact candidate-span supervision.

Boundaries describe every annotated candidate role, not only accepted OTPs.
Purpose/status classification and calibrated acceptance happen after decoding.
"""

from __future__ import annotations

from dataclasses import dataclass
import os
from typing import TYPE_CHECKING, Mapping, Sequence

import numpy as np
if TYPE_CHECKING:
    import torch

from .tags import B, I, L, O, U
from .tokenization import SourceMetadata


IGNORE_INDEX = -100


@dataclass(frozen=True)
class DecodedSpan:
    start_byte: int
    end_byte: int
    start: int
    end: int
    text: str
    # Geometric mean of local selected-tag probabilities, NOT calibrated risk.
    confidence: float


def _numpy(value) -> np.ndarray:
    if hasattr(value, "detach"):
        return value.detach().float().cpu().numpy()
    return np.asarray(value)


def _viterbi(scores: np.ndarray, metadata: SourceMetadata) -> np.ndarray:
    """Five-state dynamic program with two predecessor groups, O(n) storage."""
    size = len(metadata.utf8_bytes)
    if size == 0:
        return np.empty(0, dtype=np.uint8)
    closed_predecessor = np.empty(size, dtype=np.uint8)
    open_predecessor = np.empty(size, dtype=np.uint8)
    # O is the virtual closed state before the first source byte.
    old_o, old_b, old_i, old_l, old_u = 0.0, -np.inf, -np.inf, -np.inf, -np.inf
    endpoints = metadata.byte_to_char
    # Python floats and two backpointer arrays avoid tiny torch/numpy kernels
    # inside the recurrence. Copy the score matrix once, never once per byte.
    for position, (s_o, s_b, s_i, s_l, s_u) in enumerate(scores[:size].tolist()):
        best_closed, closed_tag = old_o, O
        if old_l > best_closed:
            best_closed, closed_tag = old_l, L
        if old_u > best_closed:
            best_closed, closed_tag = old_u, U
        if old_b >= old_i:
            best_open, open_tag = old_b, B
        else:
            best_open, open_tag = old_i, I
        closed_predecessor[position], open_predecessor[position] = closed_tag, open_tag
        starts_character = endpoints[position] >= 0
        ends_character = endpoints[position + 1] >= 0
        old_o = best_closed + s_o
        old_b = best_closed + s_b if starts_character else -np.inf
        old_i = best_open + s_i
        old_l = best_open + s_l if ends_character else -np.inf
        old_u = best_closed + s_u if starts_character and ends_character else -np.inf
    _, state = max((old_o, O), (old_l, L), (old_u, U), key=lambda pair: pair[0])
    path = np.empty(size, dtype=np.uint8)
    for position in range(size - 1, -1, -1):
        path[position] = state
        state = int(open_predecessor[position] if state in (I, L)
                    else closed_predecessor[position])
    return path


def decode_spans(
    logits: torch.Tensor | np.ndarray,
    metadata: Sequence[SourceMetadata],
    byte_mask: torch.Tensor | np.ndarray | None = None,
    min_confidence: float = 0.0,
) -> list[list[DecodedSpan]]:
    """Decode legal, non-overlapping source spans; endpoints are half-open.

    `min_confidence` is only a boundary-score filter. It is not the final
    action threshold and must not be interpreted as calibrated correctness.
    """
    if not 0 <= min_confidence <= 1:
        raise ValueError("min_confidence must lie in [0, 1]")
    scores = _numpy(logits)
    if scores.ndim != 3 or scores.shape[0] != len(metadata) or scores.shape[2] != 5:
        raise ValueError("logits must have shape [len(metadata), padded_bytes, 5]")
    mask = None if byte_mask is None else _numpy(byte_mask).astype(bool)
    if mask is not None and mask.shape != scores.shape[:2]:
        raise ValueError("byte_mask shape does not match logits")
    output: list[list[DecodedSpan]] = []
    for index, source in enumerate(metadata):
        size = len(source.utf8_bytes)
        if size > scores.shape[1]:
            raise ValueError("Logits omit source bytes; truncation is not allowed")
        if mask is not None and (not mask[index, :size].all() or mask[index, size:].any()):
            raise ValueError("byte_mask must cover exactly the complete source")
        row = scores[index, :size].astype(np.float64, copy=False)
        if not np.isfinite(row).all():
            raise ValueError("Boundary logits must be finite")
        backend = os.environ.get("POSTE_OTP_DECODER", "python")
        if backend == "python":
            path = _viterbi(row, source)
        elif backend == "native":
            from .native_decoding import viterbi
            path = viterbi(row, source)
        else:
            raise ValueError("POSTE_OTP_DECODER must be 'python' or 'native'")
        if not size:
            output.append([])
            continue
        centered = row - row.max(axis=1, keepdims=True)
        log_probs = centered - np.log(np.exp(centered).sum(axis=1, keepdims=True))
        selected = log_probs[np.arange(size), path]
        spans: list[DecodedSpan] = []
        start: int | None = None
        for position, tag in enumerate(path):
            if tag == B:
                start = position
            elif tag == U:
                start = position
            if tag in (L, U):
                if start is None:
                    raise RuntimeError("Invalid BILOU path escaped the constrained decoder")
                end = position + 1
                char_start, char_end = source.character_span(start, end)
                confidence = float(np.exp(selected[start:end].mean()))
                if confidence >= min_confidence:
                    spans.append(DecodedSpan(start, end, char_start, char_end,
                                             source.text[char_start:char_end], confidence))
                start = None
        output.append(spans)
    return output


def _annotation(span) -> tuple[int, int, str | None]:
    if isinstance(span, Mapping):
        return int(span["start"]), int(span["end"]), span.get("text")
    if hasattr(span, "start") and hasattr(span, "end"):
        return int(span.start), int(span.end), getattr(span, "text", None)
    if len(span) in (2, 3):
        return int(span[0]), int(span[1]), span[2] if len(span) == 3 else None
    raise ValueError("Span must contain Unicode start/end coordinates and optional text")


def build_boundary_targets(
    metadata: Sequence[SourceMetadata],
    spans_by_message: Sequence[Sequence],
    max_bytes: int | None = None,
    device: torch.device | str | None = None,
) -> torch.Tensor:
    """Label ALL annotated candidate spans; Unicode offsets are converted here.

    O=0, B=1, I=2, L=3, U=4. A singleton means ONE BYTE. A single three-byte
    Unicode codepoint is B-I-L. Padded bytes use -100 for cross-entropy ignore.
    """
    import torch
    if len(metadata) != len(spans_by_message):
        raise ValueError("Annotation batch does not match metadata")
    required = max((len(source.utf8_bytes) for source in metadata), default=0)
    length = max(1, required) if max_bytes is None else max_bytes
    if length < required or length < 1:
        raise ValueError("max_bytes cannot truncate source text")
    targets = torch.full((len(metadata), length), IGNORE_INDEX, dtype=torch.long)
    for index, (source, annotations) in enumerate(zip(metadata, spans_by_message, strict=True)):
        targets[index, :len(source.utf8_bytes)] = O
        previous_end = 0
        parsed = sorted((_annotation(span) for span in annotations), key=lambda span: span[:2])
        for start, end, expected_text in parsed:
            if start < previous_end:
                raise ValueError("Candidate spans overlap or are duplicated")
            byte_start, byte_end = source.byte_span(start, end)
            if expected_text is not None and source.text[start:end] != expected_text:
                raise ValueError("Annotation text does not match its exact source span")
            previous_end = end
            if byte_end - byte_start == 1:
                targets[index, byte_start] = U
            else:
                targets[index, byte_start:byte_end] = I
                targets[index, byte_start], targets[index, byte_end - 1] = B, L
    return targets.to(device) if device is not None else targets
