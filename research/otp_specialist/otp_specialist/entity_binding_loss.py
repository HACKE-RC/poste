"""Response supervision for aligned four-view training quartets.

The caller aligns candidates by stable keys, never by their replaceable code
strings, and supplies views in base/edit/base-renamed/edit-renamed order.
This module changes no inference rule or model architecture.
"""

from __future__ import annotations

import math

import torch
from torch.nn import functional as F

from .schema import PURPOSES, STATUSES


ELIGIBLE_IDS = tuple(PURPOSES.index(name) for name in ("auth", "reset", "transaction"))
OTHER_IDS = tuple(index for index in range(len(PURPOSES)) if index not in ELIGIBLE_IDS)
CURRENT_ID = STATUSES.index("current")
NONCURRENT_IDS = tuple(index for index in range(len(STATUSES)) if index != CURRENT_ID)


def factorized_eligibility_logit(purpose_logits, status_logits):
    """Exact log odds of P(eligible purpose) * P(current), without clipping.

    Its complement is P(other purpose) + P(eligible purpose)P(noncurrent).
    Keeping both terms in log space avoids subtracting a rounded probability
    from one, preserving finite gradients at very confident finite logits.
    """
    purpose = purpose_logits.log_softmax(-1)
    status = status_logits.log_softmax(-1)
    eligible = torch.logsumexp(purpose[..., ELIGIBLE_IDS], -1)
    other = torch.logsumexp(purpose[..., OTHER_IDS], -1)
    current = status[..., CURRENT_ID]
    noncurrent = torch.logsumexp(status[..., NONCURRENT_IDS], -1)
    return eligible + current - torch.logaddexp(other, eligible + noncurrent)


def normalized_js(log_a, log_b):
    """Jensen-Shannon divergence / log(2), for normalized log distributions."""
    mixture = torch.logaddexp(log_a, log_b) - math.log(2)
    return .5 * ((log_a.exp() * (log_a - mixture)).sum(-1) +
                 (log_b.exp() * (log_b - mixture)).sum(-1)) / math.log(2)


def bernoulli_log_distribution(logit):
    return torch.stack((F.logsigmoid(-logit), F.logsigmoid(logit)), -1)


def paired_response_loss(purpose_logits, status_logits, purpose_targets, status_targets):
    """Return declared pair objective and separately inspectable term counts.

    Inputs are [4, candidates, classes] logits and [4, candidates] targets.
    Candidate counts may differ across quartets, but must align within one.
    Annotation completeness outside these candidates is not assumed.
    """
    if (purpose_logits.ndim != 3 or purpose_logits.shape[0] != 4 or
            purpose_logits.shape[1] < 1 or purpose_logits.shape[-1] != len(PURPOSES) or
            status_logits.shape != (*purpose_logits.shape[:2], len(STATUSES)) or
            purpose_targets.shape != purpose_logits.shape[:2] or
            status_targets.shape != purpose_logits.shape[:2]):
        raise ValueError("Expected one complete aligned four-view quartet")
    if purpose_targets.dtype != torch.long or status_targets.dtype != torch.long:
        raise ValueError("Purpose and status targets must be integer class indices")
    if (not bool(torch.isfinite(purpose_logits).all() & torch.isfinite(status_logits).all()) or
            bool((purpose_targets < 0).any() | (purpose_targets >= len(PURPOSES)).any()) or
            bool((status_targets < 0).any() | (status_targets >= len(STATUSES)).any())):
        raise ValueError("Nonfinite logits or invalid class targets")
    if (not torch.equal(purpose_targets[:2], purpose_targets[2:]) or
            not torch.equal(status_targets[:2], status_targets[2:])):
        raise ValueError("Value renaming must preserve purpose and status for each aligned candidate")

    eligible = torch.zeros_like(purpose_targets, dtype=torch.bool)
    for role in ELIGIBLE_IDS:
        eligible |= purpose_targets == role
    eligible &= status_targets == CURRENT_ID
    odds = factorized_eligibility_logit(purpose_logits, status_logits)
    bernoulli = bernoulli_log_distribution(odds)
    changed, unchanged = [], []
    for base, edit in ((0, 1), (2, 3)):
        difference = eligible[edit].to(odds.dtype) - eligible[base].to(odds.dtype)
        mask = difference != 0
        if bool(mask.any()):
            changed.append(F.softplus(1 - difference[mask] * (odds[edit, mask] - odds[base, mask])))
        if bool((~mask).any()):
            unchanged.append(normalized_js(bernoulli[base, ~mask], bernoulli[edit, ~mask]))

    purpose_log = purpose_logits.log_softmax(-1)
    status_log = status_logits.log_softmax(-1)
    nuisance = torch.stack([
        .5 * (normalized_js(purpose_log[base], purpose_log[renamed]) +
              normalized_js(status_log[base], status_log[renamed]))
        for base, renamed in ((0, 2), (1, 3))
    ]).reshape(-1)
    vectors = {"changed": torch.cat(changed) if changed else odds.new_empty(0),
               "unchanged": torch.cat(unchanged) if unchanged else odds.new_empty(0),
               "nuisance": nuisance}
    terms = {name: values.mean() for name, values in vectors.items() if values.numel()}
    return {"loss": torch.stack(list(terms.values())).mean(), "terms": terms,
            "counts": {name: values.numel() for name, values in vectors.items()},
            "eligibility_logits": odds}
