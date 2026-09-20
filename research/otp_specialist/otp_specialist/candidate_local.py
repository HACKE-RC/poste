"""Candidate-specific local attention over frozen OTP encoder features.

The existing boundary decoder still proposes exact source spans. This head only
changes semantic classification: every candidate gets its own bounded context
query, while the frozen classifier supplies a no-op residual baseline.
"""

from __future__ import annotations

import math
from dataclasses import asdict, dataclass
from pathlib import Path

import torch
from torch import nn
from torch.nn import functional as F

from .decoding import decode_spans
from .experiment import sha256
from .inference import ELIGIBLE_PURPOSES, load_checkpoint
from .model import EncodedFeatures
from .schema import PURPOSES, STATUSES


@dataclass(frozen=True)
class CandidateLocalConfig:
    source_width: int = 256
    byte_width: int = 64
    width: int = 64
    heads: int = 4
    radius: int = 64
    dropout: float = 0.1

    def __post_init__(self):
        if min(self.source_width, self.byte_width, self.width, self.heads, self.radius) < 1:
            raise ValueError("Candidate-local dimensions and radius must be positive")
        if self.width % self.heads:
            raise ValueError("Attention width must be divisible by the head count")
        if not 0 <= self.dropout < 1:
            raise ValueError("Dropout must be in [0, 1)")


class CandidateLocalHead(nn.Module):
    """A zero-initialized residual classifier with per-candidate local memory."""

    def __init__(self, config: CandidateLocalConfig):
        super().__init__()
        self.config = config
        candidate_width = 3 * config.byte_width + 2
        self.candidate = nn.Sequential(
            nn.LayerNorm(candidate_width),
            nn.Linear(candidate_width, config.width),
            nn.GELU(),
        )
        self.query = nn.Linear(config.width, config.width)
        self.key = nn.Linear(config.source_width, config.width, bias=False)
        self.value = nn.Linear(config.source_width, config.width, bias=False)
        self.relative_bias = nn.Linear(2, config.heads, bias=False)
        self.combine = nn.Sequential(
            nn.LayerNorm(2 * config.width),
            nn.Linear(2 * config.width, config.width),
            nn.GELU(),
            nn.Dropout(config.dropout),
        )
        self.purpose_delta = nn.Linear(config.width, len(PURPOSES))
        self.status_delta = nn.Linear(config.width, len(STATUSES))
        nn.init.zeros_(self.purpose_delta.weight)
        nn.init.zeros_(self.purpose_delta.bias)
        nn.init.zeros_(self.status_delta.weight)
        nn.init.zeros_(self.status_delta.bias)

    def _candidate_features(self, features, byte_ids, starts, ends):
        _, byte_count, width = features.byte_features.shape
        safe_starts = starts.clamp(0, max(0, byte_count - 1))
        safe_ends = ends.clamp(1, byte_count)
        left = features.byte_features.gather(1, safe_starts[..., None].expand(-1, -1, width))
        right = features.byte_features.gather(1, (safe_ends - 1)[..., None].expand(-1, -1, width))
        prefix = F.pad(features.byte_features.cumsum(1), (0, 0, 1, 0))
        total = prefix.gather(1, safe_ends[..., None].expand(-1, -1, width))
        total = total - prefix.gather(1, safe_starts[..., None].expand(-1, -1, width))
        length = (safe_ends - safe_starts).clamp_min(1)
        mean = total / length[..., None]
        normalized_length = length.float().log1p() / math.log1p(max(1, byte_count))
        digits = ((byte_ids >= ord("0")) & (byte_ids <= ord("9"))).float()
        digit_prefix = F.pad(digits.cumsum(1), (1, 0))
        digit_count = digit_prefix.gather(1, safe_ends) - digit_prefix.gather(1, safe_starts)
        digit_fraction = digit_count / length
        return torch.cat((left, right, mean, normalized_length[..., None], digit_fraction[..., None]), -1)

    def _local_context(self, candidate, memory, attention_mask, byte_to_token, starts, ends, span_mask):
        batch, candidates, _ = candidate.shape
        tokens = memory.shape[1]
        heads, head_width = self.config.heads, self.config.width // self.config.heads
        start_token = byte_to_token.gather(1, starts.clamp(0, byte_to_token.shape[1] - 1))
        end_token = byte_to_token.gather(1, (ends - 1).clamp(0, byte_to_token.shape[1] - 1))
        center = (start_token + end_token).float() / 2
        positions = torch.arange(tokens, device=memory.device).view(1, 1, tokens)
        distance = positions - center[..., None]
        allowed = attention_mask[:, None, :] & (distance.abs() <= self.config.radius)
        candidate_tokens = (positions >= start_token[..., None]) & (positions <= end_token[..., None])
        allowed &= ~candidate_tokens
        allowed &= span_mask[..., None]
        has_context = allowed.any(-1, keepdim=True)
        fallback = torch.zeros_like(allowed)
        first_token = attention_mask.long().argmax(-1)
        fallback.scatter_(2, first_token[:, None, None].expand(-1, candidates, 1), True)
        safe_allowed = allowed | (~has_context & fallback)

        query = self.query(candidate).view(batch, candidates, heads, head_width)
        key = self.key(memory).view(batch, tokens, heads, head_width)
        value = self.value(memory).view(batch, tokens, heads, head_width)
        scores = torch.einsum("bchd,bthd->bcht", query, key) / math.sqrt(head_width)
        relative = torch.stack((
            (distance / self.config.radius).clamp(-1, 1),
            (distance.abs() / self.config.radius).clamp(0, 1),
        ), -1)
        scores = scores + self.relative_bias(relative).permute(0, 1, 3, 2)
        scores = scores.masked_fill(~safe_allowed[:, :, None, :], torch.finfo(scores.dtype).min)
        weights = scores.softmax(-1) * span_mask[:, :, None, None] * has_context[:, :, None, :]
        context = torch.einsum("bcht,bthd->bchd", weights, value)
        return context.reshape(batch, candidates, self.config.width)

    def forward(self, parent, features: EncodedFeatures, batch, starts, ends, span_mask):
        if starts.shape != ends.shape or starts.shape != span_mask.shape or starts.ndim != 2:
            raise ValueError("Candidate starts, ends, and mask must be matching rank-2 tensors")
        if features.semantic_features.shape[-1] != self.config.source_width:
            raise ValueError("Frozen semantic width differs from candidate-local configuration")
        if features.byte_features.shape[-1] != self.config.byte_width:
            raise ValueError("Frozen byte width differs from candidate-local configuration")
        valid = span_mask & (starts >= 0) & (ends > starts) & (ends <= features.byte_features.shape[1])
        if not torch.equal(valid, span_mask):
            raise ValueError("An active candidate has invalid byte endpoints")
        base = parent.classify(features, starts, ends, span_mask)
        candidate = self.candidate(self._candidate_features(features, batch["byte_ids"], starts, ends))
        context = self._local_context(candidate, features.semantic_features, batch["attention_mask"],
                                      batch["byte_to_token"], starts, ends, span_mask)
        hidden = self.combine(torch.cat((candidate, context), -1))
        mask = span_mask[..., None]
        return {
            "purpose_logits": (base["purpose_logits"] + self.purpose_delta(hidden)) * mask,
            "status_logits": (base["status_logits"] + self.status_delta(hidden)) * mask,
        }


def load_candidate_local(parent_directory: str | Path, head_checkpoint: str | Path, device="cpu"):
    parent_directory, head_checkpoint = Path(parent_directory), Path(head_checkpoint)
    parent, tokenizer, parent_record = load_checkpoint(parent_directory, device)
    record = torch.load(head_checkpoint, map_location="cpu", weights_only=True)
    expected = record["parent_sha256"]
    if sha256(parent_directory / "best.pt") != expected:
        raise ValueError("Candidate-local head does not match its frozen parent checkpoint")
    head = CandidateLocalHead(CandidateLocalConfig(**record["config"]))
    head.load_state_dict(record["head_state"])
    head.to(device).eval()
    parent.requires_grad_(False).eval()
    return parent, head, tokenizer, parent_record, record


@torch.inference_mode()
def predict_batch(parent, head, tokenizer, rows: list[dict], device="cpu") -> list[dict]:
    if not rows:
        return []
    batch = tokenizer.encode_batch([row["text"] for row in rows], device=device)
    features = parent.encode(batch)
    decoded = decode_spans(features.boundary_logits, batch["metadata"], batch["byte_mask"])
    count = max(1, max(map(len, decoded)))
    starts = torch.zeros((len(rows), count), dtype=torch.long, device=device)
    ends = torch.ones_like(starts)
    mask = torch.zeros_like(starts, dtype=torch.bool)
    for index, spans in enumerate(decoded):
        for candidate, span in enumerate(spans):
            starts[index, candidate], ends[index, candidate] = span.start_byte, span.end_byte
            mask[index, candidate] = True
    classified = head(parent, features, batch, starts, ends, mask)
    purpose = classified["purpose_logits"].float().softmax(-1).cpu()
    status = classified["status_logits"].float().softmax(-1).cpu()
    eligible = [index for index, name in enumerate(PURPOSES) if name in ELIGIBLE_PURPOSES]
    current = STATUSES.index("current")
    predictions = []
    for index, (row, spans) in enumerate(zip(rows, decoded, strict=True)):
        proposals = []
        for candidate, span in enumerate(spans):
            proposals.append({
                "start": span.start,
                "end": span.end,
                "text": span.text,
                "score": float(span.confidence * purpose[index, candidate, eligible].sum() *
                               status[index, candidate, current]),
                "purpose": PURPOSES[int(purpose[index, candidate].argmax())],
                "status": STATUSES[int(status[index, candidate].argmax())],
                "boundary_score": span.confidence,
            })
        predictions.append({"id": row["id"], "spans": proposals, "proposals": proposals})
    return predictions


def predict_rows(parent, head, tokenizer, rows, device="cpu", batch_size=16,
                 max_tokens=512, overlap_tokens=64):
    """Scan complete sources with the same window/reconciliation contract as the parent."""
    from .windowing import merge_window_spans, split_text
    if batch_size < 1:
        raise ValueError("batch_size must be positive")
    predictions, windows_by_id, queued, results = [], {}, [], {}
    parent.eval()
    head.eval()
    for row in rows:
        try:
            windows = split_text(row["text"], tokenizer, max_tokens, overlap_tokens)
            windows_by_id[row["id"]] = windows
            queued.extend({"id": (row["id"], index), "text": window.text}
                          for index, window in enumerate(windows))
        except (ValueError, RuntimeError) as error:
            results[(row["id"], 0)] = {"error": type(error).__name__}
    for offset in range(0, len(queued), batch_size):
        part = queued[offset:offset + batch_size]
        try:
            results.update((item["id"], item)
                           for item in predict_batch(parent, head, tokenizer, part, device))
        except (ValueError, RuntimeError) as error:
            results.update((item["id"], {"error": type(error).__name__}) for item in part)
    for row in rows:
        windows = windows_by_id.get(row["id"], [])
        parts = [results[(row["id"], index)] for index in range(max(1, len(windows)))]
        errors = [part["error"] for part in parts if part.get("error")]
        if errors:
            predictions.append({"id": row["id"], "spans": [], "error": errors[0]})
            continue
        merged = merge_window_spans(windows, [part["spans"] for part in parts])
        predictions.append({"id": row["id"], "spans": merged.spans,
                            "proposals": merged.spans + merged.unresolved,
                            "unresolved": merged.unresolved,
                            "window_count": len(windows)})
    return predictions


def checkpoint_record(head, parent_sha256, **metadata):
    return {"format": "candidate-local-v1", "config": asdict(head.config),
            "parent_sha256": parent_sha256,
            "head_state": {name: value.detach().cpu() for name, value in head.state_dict().items()},
            **metadata}
