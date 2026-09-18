"""Candidate-conditioned whole-message evidence over parallel window encodings.

The learned queries have separate support, contradiction, and uncertainty slots.
Their semantics require evidence supervision; an attention head's name alone
does not make it an explanation. This is an experimental head, not a release.

Per-window softmax sufficient statistics can be reduced in any tree order. The
reduction is the known online-softmax identity, not a claimed novel algorithm.
No model decision or candidate is dropped before all source windows contribute.
"""

from __future__ import annotations

from dataclasses import dataclass
import math

import torch
from torch import nn

from .rationale_loss import stable_log_attention


@dataclass(frozen=True)
class EvidenceConfig:
    source_width: int = 64
    candidate_width: int = 192
    width: int = 128
    slots: int = 3
    dropout: float = .1
    purposes: int = 7
    statuses: int = 4

    def __post_init__(self):
        if min(self.source_width, self.candidate_width, self.width, self.slots,
               self.purposes, self.statuses) < 1 or not 0 <= self.dropout < 1:
            raise ValueError("Invalid evidence-head dimensions or dropout")


def merge_softmax_states(left, right):
    """Merge (..., 1) maxima/masses and (..., width) weighted sums.

Zero mass represents an empty partition, whose stored maximum may be zero.
This state operation is associative in exact arithmetic; floating point tree
orders agree to tolerance. Gradients flow through both partitions.
"""
    lm, lz, lv = left
    rm, rz, rv = right
    minus_inf = torch.full_like(lm, -torch.inf)
    maximum = torch.maximum(torch.where(lz > 0, lm, minus_inf),
                            torch.where(rz > 0, rm, minus_inf))
    maximum = torch.where(torch.isfinite(maximum), maximum, torch.zeros_like(maximum))
    la = torch.exp(torch.where(lz > 0, lm - maximum, minus_inf))
    ra = torch.exp(torch.where(rz > 0, rm - maximum, minus_inf))
    return maximum, la * lz + ra * rz, la * lv + ra * rv


def window_softmax_states(scores, values, mask):
    """Scores [candidate, slot, window, token]; values [window, token, width]."""
    if scores.ndim != 4 or values.ndim != 3 or mask.shape != values.shape[:2]:
        raise ValueError("Evidence scores, values, and window masks have invalid dimensions")
    if scores.shape[2:] != mask.shape:
        raise ValueError("Evidence scores and memory must share windows and tokens")
    valid = mask[None, None].bool()
    masked = scores.float().masked_fill(~valid, -torch.inf)
    maximum = masked.amax(-1, keepdim=True)
    maximum = torch.where(torch.isfinite(maximum), maximum, torch.zeros_like(maximum))
    weights = torch.exp(masked - maximum)
    mass = weights.sum(-1, keepdim=True)
    weighted = torch.einsum("cswt,wtd->cswd", weights, values.float())
    return maximum, mass, weighted


def reduce_window_states(state):
    """Parallel reduction of all windows, without a recurrent window encoder."""
    maxima, masses, sums = state
    safe = maxima.masked_fill(masses == 0, -torch.inf)
    maximum = safe.amax(-2, keepdim=True)
    maximum = torch.where(torch.isfinite(maximum), maximum, torch.zeros_like(maximum))
    scales = torch.exp(torch.where(masses > 0, maxima - maximum,
                                  torch.full_like(maxima, -torch.inf)))
    mass = (scales * masses).sum(-2)
    total = (scales * sums).sum(-2)
    return total / mass.clamp_min(torch.finfo(total.dtype).tiny)


class CandidateEvidenceHead(nn.Module):
    """Small learned decision head; shared token memory is never re-encoded.

Candidates are occurrence-specific exact source spans. Literal value-match
incidence and source positions help bind distant evidence to the right span;
they contain no purpose/status labels and no English keyword rules.
"""

    def __init__(self, config: EvidenceConfig | None = None):
        super().__init__()
        self.config = config or EvidenceConfig()
        c = self.config
        self.candidate = nn.Sequential(nn.LayerNorm(c.candidate_width),
                                       nn.Linear(c.candidate_width, c.width), nn.GELU())
        self.slot = nn.Parameter(torch.randn(c.slots, c.width) * .02)
        self.query = nn.Linear(c.width, c.width, bias=False)
        self.key = nn.Linear(c.source_width, c.width, bias=False)
        self.value = nn.Linear(c.source_width, c.width, bias=False)
        # Signed/absolute normalized source distance, literal value incidence,
        # and same-window membership. Zero initialization starts without a
        # handcrafted preference for any of these structural cues.
        self.position_bias = nn.Linear(4, c.slots, bias=False)
        nn.init.zeros_(self.position_bias.weight)
        self.output = nn.Sequential(nn.LayerNorm(c.width * (c.slots + 1)),
                                    nn.Linear(c.width * (c.slots + 1), c.width),
                                    nn.GELU(), nn.Dropout(c.dropout))
        self.purpose = nn.Linear(c.width, c.purposes)
        self.status = nn.Linear(c.width, c.statuses)
        self.eligibility = nn.Linear(c.width, 1)

    def prepare_memory(self, token_features, token_mask, token_positions):
        if token_features.ndim != 3 or token_mask.shape != token_features.shape[:2]:
            raise ValueError("Token memory must have shape [window, token, width]")
        if token_positions.shape != token_mask.shape or token_mask.dtype != torch.bool:
            raise ValueError("Source positions and boolean masks must align with token memory")
        return (self.key(token_features), self.value(token_features), token_mask, token_positions)

    def forward(self, candidate_features, memory, candidate_positions,
                value_incidence, same_window, *, mode="evidence", return_attention=False):
        keys, values, token_mask, positions = memory
        count = candidate_features.shape[0]
        expected = (count, *token_mask.shape)
        if (candidate_features.ndim != 2 or candidate_positions.shape != (count,)
                or value_incidence.shape != expected or same_window.shape != expected):
            raise ValueError("Candidates and source-aligned evidence features have incompatible shapes")
        if mode not in {"evidence", "uniform", "local"}:
            raise ValueError("Unknown evidence ablation")
        candidates = self.candidate(candidate_features)
        queries = self.query(candidates[:, None] + self.slot[None])
        scores = torch.einsum("csd,wtd->cswt", queries, keys) / math.sqrt(self.config.width)
        distance = positions[None] - candidate_positions[:, None, None]
        relation = torch.stack((distance, distance.abs(), value_incidence.to(distance.dtype),
                                same_window.to(distance.dtype)), dim=-1)
        scores = scores + self.position_bias(relation).permute(0, 3, 1, 2)
        allowed = token_mask[None, None].expand_as(scores)
        if mode == "local":
            allowed = allowed & same_window[:, None].bool()
        if mode == "uniform":
            scores = scores * 0
        masked_scores = scores.masked_fill(~allowed, -torch.inf)
        # Per-candidate local masks are handled as score exclusions. The common
        # memory mask still protects padding in every mode.
        pooled = reduce_window_states(window_softmax_states(masked_scores, values, token_mask))
        hidden = self.output(torch.cat((candidates, pooled.flatten(1).to(candidates.dtype)), dim=-1))
        result = {"purpose_logits": self.purpose(hidden), "status_logits": self.status(hidden),
                  "eligibility_logits": self.eligibility(hidden).squeeze(-1)}
        if return_attention:
            # Finite all-masked behavior is needed for empty inputs or ablated
            # windows. Such candidates cannot arise from a valid real span.
            flat = masked_scores.float().flatten(2)
            max_score = flat.amax(-1, keepdim=True)
            max_score = torch.where(torch.isfinite(max_score), max_score, torch.zeros_like(max_score))
            weight = torch.exp(flat - max_score)
            result["attention"] = (weight / weight.sum(-1, keepdim=True).clamp_min(1e-30)).reshape_as(scores)
            result["log_attention"] = stable_log_attention(scores.flatten(2), allowed.flatten(2)).reshape_as(scores)
        return result
