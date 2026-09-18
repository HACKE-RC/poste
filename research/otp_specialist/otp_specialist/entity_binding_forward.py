"""Original classifier with candidate-aligned dropout for training quartets."""

from __future__ import annotations

import torch
from torch.nn import functional as F


def forward_aligned_quartet(head, features):
    """Share a hidden dropout mask across the four views of each candidate.

    Candidate keys must already align along dimension1. Masks are independent
    across candidates, hidden coordinates and calls. Both compared training
    arms use this rule, so a renamed-view loss does not penalize independent
    mask noise. Evaluation is the unmodified deterministic classifier.
    """
    if features.ndim != 3 or features.shape[0] != 4 or features.shape[1] < 1:
        raise ValueError("Expected four views with aligned nonempty candidate axes")
    hidden = head.span_hidden(features)
    if head.training and head.dropout:
        mask = F.dropout(torch.ones_like(hidden[:1]), p=head.dropout, training=True)
        hidden = hidden * mask
    return head.purpose(hidden), head.status(hidden)
