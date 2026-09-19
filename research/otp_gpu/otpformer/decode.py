"""Deterministic decoding: boundary scores -> validated source spans.

Pair starts with the next unpaired end (in byte order), require inside
coverage, snap to UTF-8 character boundaries, and validate every returned
span against the source bytes. Threshold 0.5 default per the campaign's
selection contract.
"""

from __future__ import annotations

from dataclasses import dataclass

import torch

from .model import PURPOSES, STATUSES, OtpFormer


@dataclass
class Candidate:
    start_byte: int
    end_byte: int
    start_char: int
    end_char: int
    text: str
    boundary_score: float
    rerank: float
    purpose: str
    status: str


def _char_span_for_bytes(text: str, b0: int, b1: int) -> tuple[int, int] | None:
    """Snap a byte span to character boundaries; None if mid-character."""
    raw = text.encode("utf-8")
    if b0 < 0 or b1 > len(raw) or b0 >= b1:
        return None
    # A byte position is a char boundary iff the byte is not a continuation.
    def is_boundary(pos: int) -> bool:
        return pos >= len(raw) or (raw[pos] & 0xC0) != 0x80

    if not is_boundary(b0) or not is_boundary(b1):
        return None
    prefix = raw[:b0].decode("utf-8")
    seg = raw[b0:b1].decode("utf-8")
    return len(prefix), len(prefix) + len(seg)


@torch.no_grad()
def decode(model: OtpFormer, out: dict[str, torch.Tensor], text: str,
           threshold: float = 0.5) -> list[Candidate]:
    """Decode one message's outputs into validated candidates.

    out: model.forward result with batch size 1.
    """
    fused = out["fused"][:1]
    start_p = torch.sigmoid(out["start"][0])
    end_p = torch.sigmoid(out["end"][0])
    inside_p = torch.sigmoid(out["inside"][0])

    starts = (start_p > threshold).nonzero(as_tuple=True)[0].tolist()
    ends = (end_p > threshold).nonzero(as_tuple=True)[0].tolist()

    spans: list[tuple[int, int]] = []
    used_ends: set[int] = set()
    for s in starts:
        nxt = [e for e in ends if e >= s and e not in used_ends]
        if not nxt:
            continue
        e = min(nxt)
        if (inside_p[s : e + 1].mean() < threshold).item():
            continue  # insufficient inside coverage: not a coherent span
        used_ends.add(e)
        spans.append((s, e + 1))  # end byte inclusive -> exclusive

    cands: list[Candidate] = []
    if not spans:
        return cands
    span_t = torch.tensor([spans], device=fused.device)
    pooled = model.span_features(fused, span_t)[0]
    logits = model.span_logits(pooled)
    rerank = torch.sigmoid(logits["rerank"])
    purpose = logits["purpose"].softmax(-1)
    status = logits["status"].softmax(-1)

    for i, (b0, b1) in enumerate(spans):
        cs = _char_span_for_bytes(text, b0, b1)
        if cs is None:
            continue
        c0, c1 = cs
        span_text = text[c0:c1]
        try:
            score = float(start_p[b0] * end_p[b1 - 1])
            cand = Candidate(
                start_byte=b0, end_byte=b1, start_char=c0, end_char=c1,
                text=span_text, boundary_score=score,
                rerank=float(rerank[i]),
                purpose=PURPOSES[int(purpose[i].argmax())],
                status=STATUSES[int(status[i].argmax())],
            )
        except (ValueError, IndexError, RuntimeError):
            continue  # malformed candidate; dropped from output, stays in denominators
        cands.append(cand)
    return cands


def action_for(cands: list[Candidate]) -> tuple[str, list[Candidate]]:
    """Map candidates to the product action: none/copy/picker."""
    otps = [c for c in cands if c.purpose == "otp" and c.status == "active"]
    if not otps:
        return "none", []
    if len(otps) == 1:
        return "copy", otps
    return "picker", otps
