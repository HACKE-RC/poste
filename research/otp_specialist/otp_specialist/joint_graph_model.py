"""Joint source-grid extraction with a mandatory evidence-to-code decision path.

All learned outputs are functions of source text alone. Gold spans only index
loss targets; they never condition a forward pass. Relation grids follow the
endpoint idea of TPLinker, using low-rank ordered scores rather than its
handshaking representation. This is a quality experiment, not a CPU backend.
"""
from __future__ import annotations

import math

import torch
from torch import nn
from torch.nn import functional as F

from .pretrained import EttinConfig, EttinOTPModel


SPAN_TYPES = ("referent", "evidence")
RELATIONS = ("code_evidence", "code_referent", "evidence_referent", "same_request")


class PairGrid(nn.Module):
    """Ordered endpoint scores without constructing an L x L x hidden tensor."""

    def __init__(self, width: int, channels: int, rank: int):
        super().__init__()
        if min(width, channels, rank) < 1:
            raise ValueError("Grid dimensions must be positive")
        self.channels, self.rank = channels, rank
        self.left = nn.Linear(width, channels * rank)
        self.right = nn.Linear(width, channels * rank)
        self.bias = nn.Parameter(torch.zeros(channels))

    def forward(self, hidden):
        b, length, _ = hidden.shape
        left = self.left(hidden).reshape(b, length, self.channels, self.rank).transpose(1, 2)
        right = self.right(hidden).reshape(b, length, self.channels, self.rank).transpose(1, 2)
        return (left @ right.transpose(-1, -2)) / math.sqrt(self.rank) + self.bias[None, :, None, None]


class JointGraphModel(EttinOTPModel):
    def __init__(self, config: EttinConfig | None = None, *, rank=32, load_pretrained=True):
        super().__init__(config, load_pretrained=load_pretrained)
        # No retained global classifier or late correction path can override
        # the evidence graph. Keep the exact byte boundary stack only.
        del self.span_hidden, self.purpose, self.status
        self.rank = rank
        width = self.backbone.config.hidden_size
        self.span_grid = PairGrid(width, len(SPAN_TYPES), rank)
        self.evidence_grid = PairGrid(width, 4, rank)
        self.purpose_grid = PairGrid(width, 7, rank)
        self.endpoint_grid = PairGrid(width, 2 * len(RELATIONS), rank)

    def classify(self, *args, **kwargs):
        raise RuntimeError("Joint graph actions must use evidence links, not the legacy classifier")

    def forward(self, inputs):
        features = self.encode(inputs)
        hidden = features.semantic_features
        endpoints = self.endpoint_grid(hidden)
        return {
            "boundary_logits": features.boundary_logits,
            "span_logits": self.span_grid(hidden),
            "evidence_status_logits": self.evidence_grid(hidden),
            "purpose_logits": self.purpose_grid(hidden),
            "endpoint_logits": endpoints.reshape(hidden.shape[0], len(RELATIONS), 2,
                                                   hidden.shape[1], hidden.shape[1]),
        }


def balanced_grid_bce(logits, targets, mask):
    """Equal positive/negative mass per document and channel when present.

    Separate typed-pair loss below prevents real alternative targets from
    disappearing among quadratic background negatives. These weighted sigmoid
    values are not calibrated probabilities.
    """
    if logits.shape != targets.shape or mask.shape != targets.shape:
        raise ValueError("Grid logits, labels and validity masks must agree")
    values = F.binary_cross_entropy_with_logits(logits.float(), targets.float(), reduction="none")
    flat, labels, active = (x.flatten(-2) for x in (values, targets, mask.bool()))
    positive, negative = active & (labels == 1), active & (labels == 0)
    counts = torch.stack((positive.sum(-1), negative.sum(-1)), -1)
    sums = torch.stack(((flat * positive).sum(-1), (flat * negative).sum(-1)), -1)
    means = sums / counts.clamp_min(1)
    per_channel = means.sum(-1) / (counts > 0).sum(-1).clamp_min(1)
    present = active.any(-1)
    return ((per_channel * present).flatten(1).sum(1) /
            present.flatten(1).sum(1).clamp_min(1)).mean()


def grid_ce(logits, targets):
    loss = F.cross_entropy(logits.float(), targets, ignore_index=-100, reduction="none")
    mask = targets != -100
    return ((loss * mask).flatten(1).sum(1) / mask.flatten(1).sum(1).clamp_min(1)).mean()


def boundary_ce(logits, targets):
    values = F.cross_entropy(logits.float().transpose(1, 2), targets,
                             ignore_index=-100, reduction="none")
    masks = torch.stack([targets == label for label in range(5)], 1)
    counts = masks.sum(-1)
    means = (values[:, None] * masks).sum(-1) / counts.clamp_min(1)
    return (means.sum(-1) / (counts > 0).sum(-1).clamp_min(1)).mean()


def joint_graph_loss(outputs, targets):
    terms = {
        "boundary_ce": boundary_ce(outputs["boundary_logits"], targets["boundary"]),
        "span_bce": balanced_grid_bce(outputs["span_logits"], targets["span_targets"], targets["span_mask"]),
        "evidence_status_ce": grid_ce(outputs["evidence_status_logits"], targets["evidence_status_targets"]),
        "purpose_ce": grid_ce(outputs["purpose_logits"], targets["purpose_grid"]),
        "endpoint_background_bce": balanced_grid_bce(outputs["endpoint_logits"], targets["endpoint_targets"],
                                                     targets["endpoint_mask"]),
        "endpoint_typed_bce": balanced_grid_bce(outputs["endpoint_logits"], targets["endpoint_targets"],
                                                targets["endpoint_hard_mask"]),
    }
    total = sum(value * (.25 if key == "endpoint_background_bce" else 1.)
                for key, value in terms.items())
    return total, {**terms, "total": total}
