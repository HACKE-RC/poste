"""Cached-state, directional NLI verification; no tokenizer, encoder, or labels.

The caller independently encodes both strings with one shared backbone. Position
information comes from those contextual states. This is late attend/compare/
aggregate interaction, not a joint-encoder NLI reproduction. Source states and
fixed textual hypotheses can be reused only while encoder weights are unchanged.
Pairwise alignment still costs O(B*L*H*width), with O(B*L*H) score storage.

Public NLI uses candidate_mask=None. Downstream candidate masks must come from
predicted source spans for actual inference; gold masks are privileged training
or oracle inputs. This module neither proposes spans nor maps NLI to OTP status.
"""

from __future__ import annotations

from dataclasses import dataclass
import math

import torch
from torch import nn


LABELS = ("entailment", "neutral", "contradiction")


@dataclass(frozen=True)
class VerifierOutput:
    logits: torch.Tensor
    pair_valid: torch.Tensor
    candidate_present: torch.Tensor


def _masked_softmax(scores: torch.Tensor, key_mask: torch.Tensor) -> torch.Tensor:
    if scores.shape[-1] == 0:
        return scores
    mask = key_mask[:, None, :]
    weights = scores.masked_fill(~mask, torch.finfo(scores.dtype).min).softmax(-1)
    # All-masked rows become exactly zero, never uniform invented evidence.
    return weights.masked_fill(~mask, 0)


def _pool(states: torch.Tensor, mask: torch.Tensor) -> tuple[torch.Tensor, torch.Tensor]:
    states = states.masked_fill(~mask.unsqueeze(-1), 0)
    mean = states.sum(1) / mask.sum(1, keepdim=True).clamp_min(1)
    if states.shape[1] == 0:
        return mean, mean
    maximum = states.masked_fill(~mask.unsqueeze(-1), torch.finfo(states.dtype).min).amax(1)
    maximum = torch.where(mask.any(1, keepdim=True), maximum, torch.zeros_like(maximum))
    return mean, maximum


class SemanticVerifier(nn.Module):
    """A 231,043-parameter head at input_dim=256 and width=128.

    ``alignment='uniform'`` preserves all tensors and operations through the
    attention MLP, then zeros its scores before masked softmax. Its alignment
    parameters therefore have explicit zero gradients. Other modules, optional
    candidate conditioning and final directional aggregation are identical.

    Empty source/hypothesis inputs produce zero logits and pair_valid=False.
    Callers must report/exclude them; zero logits are not a prediction. An
    explicitly supplied empty candidate mask raises rather than pretending that
    a missing candidate is the valid public-NLI no-candidate mode.
    """

    def __init__(self, input_dim: int = 256, width: int = 128, *, alignment: str = "softmax"):
        super().__init__()
        if input_dim < 1 or width < 1 or alignment not in ("softmax", "uniform"):
            raise ValueError("positive dimensions and softmax/uniform alignment required")
        self.input_dim, self.width, self.alignment = input_dim, width, alignment
        self.project = nn.Sequential(nn.Linear(input_dim, width), nn.LayerNorm(width))
        self.attend = nn.Sequential(nn.Linear(width, width), nn.GELU(), nn.Linear(width, width))
        self.compare = nn.Sequential(nn.Linear(4 * width, width), nn.GELU(), nn.Linear(width, width))
        self.candidate_marker = nn.Parameter(torch.zeros(width))
        # Four directional mean/max vectors, candidate mean, presence flag.
        self.aggregate = nn.Sequential(nn.Linear(5 * width + 1, width), nn.GELU(), nn.Linear(width, 3))

    @property
    def config(self) -> dict:
        return {"input_dim": self.input_dim, "width": self.width, "alignment": self.alignment}

    def _validate(self, hidden: torch.Tensor, mask: torch.Tensor, name: str) -> torch.Tensor:
        if hidden.ndim != 3 or hidden.shape[-1] != self.input_dim:
            raise ValueError(f"{name} hidden must have shape [B, tokens, {self.input_dim}]")
        if not hidden.is_floating_point() or mask.dtype != torch.bool or mask.shape != hidden.shape[:2]:
            raise ValueError(f"{name} requires floating hidden states and matching bool mask")
        if hidden.device != mask.device:
            raise ValueError(f"{name} hidden and mask devices differ")
        clean = hidden.masked_fill(~mask.unsqueeze(-1), 0)
        if not torch.isfinite(clean).all():
            raise ValueError(f"{name} contains nonfinite active hidden states")
        return clean

    def forward(
        self, premise_hidden: torch.Tensor, hypothesis_hidden: torch.Tensor,
        premise_mask: torch.Tensor, hypothesis_mask: torch.Tensor,
        candidate_mask: torch.Tensor | None = None,
    ) -> VerifierOutput:
        premise_hidden = self._validate(premise_hidden, premise_mask, "premise")
        hypothesis_hidden = self._validate(hypothesis_hidden, hypothesis_mask, "hypothesis")
        if (premise_hidden.shape[0] != hypothesis_hidden.shape[0]
                or premise_hidden.device != hypothesis_hidden.device
                or premise_hidden.dtype != hypothesis_hidden.dtype):
            raise ValueError("premise/hypothesis batch, dtype and device must match")
        if candidate_mask is not None:
            if (candidate_mask.shape != premise_mask.shape or candidate_mask.dtype != torch.bool
                    or candidate_mask.device != premise_mask.device):
                raise ValueError("candidate mask must match premise bool mask and device")
            if (candidate_mask & ~premise_mask).any() or not candidate_mask.any(1).all():
                raise ValueError("each supplied candidate must contain active premise tokens")
        else:
            candidate_mask = torch.zeros_like(premise_mask)

        present = candidate_mask.any(1)
        valid = premise_mask.any(1) & hypothesis_mask.any(1)
        premise = self.project(premise_hidden).masked_fill(~premise_mask.unsqueeze(-1), 0)
        hypothesis = self.project(hypothesis_hidden).masked_fill(~hypothesis_mask.unsqueeze(-1), 0)
        candidate, _ = _pool(premise, candidate_mask)
        premise = premise + candidate_mask.unsqueeze(-1) * self.candidate_marker
        scores = self.attend(premise).float() @ self.attend(hypothesis).float().transpose(1, 2)
        scores = scores / math.sqrt(self.width)
        if not torch.isfinite(scores).all():
            raise ValueError("nonfinite alignment scores")
        if self.alignment == "uniform":
            scores = scores * 0
        p_aligned = _masked_softmax(scores, hypothesis_mask).to(hypothesis.dtype) @ hypothesis
        h_aligned = _masked_softmax(scores.transpose(1, 2), premise_mask).to(premise.dtype) @ premise
        p = self.compare(torch.cat((premise, p_aligned, premise - p_aligned, premise * p_aligned), -1))
        h = self.compare(torch.cat((hypothesis, h_aligned, hypothesis - h_aligned, hypothesis * h_aligned), -1))
        p_mean, p_max = _pool(p, premise_mask)
        h_mean, h_max = _pool(h, hypothesis_mask)
        features = torch.cat((p_mean, p_max, h_mean, h_max, candidate, present[:, None].to(p.dtype)), -1)
        logits = self.aggregate(features)
        if not torch.isfinite(logits).all():
            raise ValueError("nonfinite verifier logits")
        return VerifierOutput(logits.masked_fill(~valid[:, None], 0), valid, present)
