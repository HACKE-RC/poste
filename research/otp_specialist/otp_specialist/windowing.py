"""Complete codepoint-safe context windows and conservative span reconciliation.

Window budgets include actual special tokens. Overlap budgets count content
tokens (the encoded suffix length minus the empty-input special-token count).
Every returned slice is independently re-encoded and checked; original-message
BPE boundaries are only a proposal because slicing can change tokenization.
"""

from __future__ import annotations

from bisect import bisect_left, bisect_right
from dataclasses import asdict, dataclass, is_dataclass
import math
import operator
from typing import Mapping, Sequence

from .tokenization import SourceMetadata


@dataclass(frozen=True)
class TextWindow:
    text: str
    start: int
    end: int


@dataclass
class MergeResult:
    spans: list[dict]
    unresolved: list[dict]


class WindowingError(ValueError):
    """The requested budget/overlap cannot advance without dropping source."""


def _fitting_end(text: str, start: int, proposal: int, tokenizer, budget: int) -> int:
    cache: dict[int, int] = {}

    def count(end: int) -> int:
        if end not in cache:
            cache[end] = len(tokenizer.encode(text[start:end]).input_ids)
        return cache[end]

    if count(proposal) <= budget:
        return proposal
    # Token counts can be nonmonotone when BPE merges change. This search needs
    # a verified fitting prefix, not the mathematically longest fitting prefix.
    if count(start + 1) > budget:
        raise WindowingError("Cannot advance by one Unicode character within max_tokens")
    good, bad = start + 1, proposal
    while bad - good > 1:
        midpoint = (good + bad) // 2
        if count(midpoint) <= budget:
            good = midpoint
        else:
            bad = midpoint
    return good


def _overlap_start(
    text: str, earliest: int, end: int, tokenizer, budget: int, special_count: int
) -> int:
    """Find a checked suffix with at most the requested content-token overlap."""
    def count(start: int) -> int:
        return max(0, len(tokenizer.encode(text[start:end]).input_ids) - special_count)

    if count(earliest) <= budget:
        return earliest
    bad, good = earliest, end  # The empty suffix is always a valid zero overlap.
    while good - bad > 1:
        midpoint = (good + bad) // 2
        if count(midpoint) <= budget:
            good = midpoint
        else:
            bad = midpoint
    return good


def split_text(text: str, tokenizer, max_tokens: int = 512, overlap_tokens: int = 64) -> list[TextWindow]:
    if type(max_tokens) is not int or max_tokens < 1:
        raise WindowingError("max_tokens must be a positive integer")
    if type(overlap_tokens) is not int or overlap_tokens < 0:
        raise WindowingError("overlap_tokens must be a nonnegative integer")
    whole = tokenizer.encode(text)
    if len(whole.input_ids) <= max_tokens:
        return [TextWindow(text, 0, len(text))]
    empty_tokens = len(tokenizer.encode("").input_ids)
    capacity = max_tokens - empty_tokens
    if capacity < 1:
        raise WindowingError("max_tokens must leave capacity beyond special tokens")
    if overlap_tokens >= capacity:
        raise WindowingError("overlap_tokens must leave room to advance beyond the overlap")
    source = whole.metadata
    mapping = whole.byte_to_token
    if source.text != text or len(mapping) != len(source.utf8_bytes):
        raise WindowingError("Tokenizer metadata does not cover the complete source")
    if not mapping or any(a > b for a, b in zip(mapping, mapping[1:])):
        raise WindowingError("Windowing requires nondecreasing full-source token alignment")
    windows: list[TextWindow] = []
    start, previously_covered = 0, 0
    while start < len(text):
        first_byte = source.char_to_byte[start]
        first_token = mapping[first_byte]
        proposed_byte_end = bisect_left(mapping, first_token + capacity, lo=first_byte)
        proposal = bisect_right(source.char_to_byte, proposed_byte_end) - 1
        proposal = max(start + 1, min(len(text), proposal))
        end = _fitting_end(text, start, proposal, tokenizer, max_tokens)
        if end <= previously_covered:
            raise WindowingError("Re-tokenization plus overlap cannot advance; reduce overlap_tokens")
        windows.append(TextWindow(text[start:end], start, end))
        previously_covered = end
        if end == len(text):
            break
        if overlap_tokens == 0:
            next_start = end
        else:
            last_byte = source.char_to_byte[end] - 1
            earliest_token = mapping[last_byte] - overlap_tokens + 1
            earliest_byte = bisect_left(mapping, earliest_token, lo=first_byte, hi=last_byte + 1)
            earliest_char = bisect_left(source.char_to_byte, earliest_byte)
            # Strict progress also handles a single huge BPE token crossing an
            # overlap proposal. Actual re-encoding checks the overlap bound.
            earliest_char = min(end, max(start + 1, earliest_char))
            next_start = _overlap_start(text, earliest_char, end, tokenizer,
                                        overlap_tokens, empty_tokens)
        if not start < next_start <= end:
            raise WindowingError("Requested overlap cannot advance without a source gap")
        start = next_start
    return windows


def _source_from_windows(windows: Sequence[TextWindow]) -> str:
    if not windows:
        raise ValueError("At least one complete source window is required")
    first = windows[0]
    if first.start != 0 or first.end != len(first.text):
        raise ValueError("Windows must start at zero and contain exact source slices")
    pieces = [first.text]
    previous = first
    for window in windows[1:]:
        if (window.start <= previous.start or window.end <= previous.end or
                window.start > previous.end or len(window.text) != window.end - window.start):
            raise ValueError("Windows must advance with complete, non-gapped source coverage")
        overlap = previous.end - window.start
        if overlap and previous.text[-overlap:] != window.text[:overlap]:
            raise ValueError("Overlapping windows disagree about source text")
        pieces.append(window.text[overlap:])
        previous = window
    return "".join(pieces)


def _proposal_dict(span) -> dict:
    if isinstance(span, Mapping):
        return dict(span)
    if is_dataclass(span):
        return asdict(span)
    raise TypeError("Span proposals must be mappings or dataclass instances")


def _score(span: Mapping) -> float:
    value = float(span.get("score", span.get("confidence", span.get("boundary_score", 0.0))))
    if not math.isfinite(value):
        raise ValueError("A candidate score must be finite")
    return value


def merge_window_spans(
    windows: Sequence[TextWindow], spans_by_window: Sequence[Sequence]
) -> MergeResult:
    """Convert local spans to global Unicode offsets and quarantine fragments.

    Touching a source-document edge is allowed. Interior-window-edge observations
    cannot supply an accepted score or semantic labels. An interval is accepted
    only from complete observations; if none exist it is returned in `unresolved`,
    never guessed/stitched. Maximum-score selection among complete observations
    is a heuristic, not risk calibration. Complete windows can still disagree
    about purpose/status because their surrounding evidence differs; this merge
    does not adjudicate such semantic conflicts.
    """
    if len(windows) != len(spans_by_window):
        raise ValueError("Prediction windows do not match source windows")
    source_text = _source_from_windows(windows)
    source = SourceMetadata.from_text(source_text)
    grouped: dict[tuple[int, int, str], list[tuple[dict, bool, int]]] = {}
    for index, (window, predictions) in enumerate(zip(windows, spans_by_window, strict=True)):
        for prediction in predictions:
            span = _proposal_dict(prediction)
            try:
                local_start, local_end = operator.index(span["start"]), operator.index(span["end"])
            except (KeyError, TypeError) as error:
                raise ValueError("Span endpoints must be integer Unicode offsets") from error
            if not 0 <= local_start < local_end <= len(window.text):
                raise ValueError("Candidate is outside its source window")
            if span.get("text") != window.text[local_start:local_end]:
                raise ValueError("Candidate text differs from the exact window source")
            span["start"], span["end"] = window.start + local_start, window.start + local_end
            if "start_byte" in span or "end_byte" in span:
                span["start_byte"], span["end_byte"] = source.byte_span(span["start"], span["end"])
            _score(span)
            incomplete = ((local_start == 0 and window.start > 0) or
                          (local_end == len(window.text) and window.end < len(source_text)))
            key = (span["start"], span["end"], span["text"])
            grouped.setdefault(key, []).append((span, incomplete, index))
    accepted, unresolved = [], []
    for key in sorted(grouped):
        observations = grouped[key]
        complete = [observation for observation in observations if not observation[1]]
        best = dict(max(complete or observations,
                        key=lambda observation: _score(observation[0]))[0])
        if complete:
            accepted.append(best)
        else:
            best["reason"] = "interior_window_boundary"
            best["window_indices"] = [index for _, _, index in observations]
            unresolved.append(best)
    return MergeResult(accepted, unresolved)
