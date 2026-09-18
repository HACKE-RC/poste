"""Stable reference-mass objectives for the controlled conjunctive-rationale test.

Reference lists in general datasets may be alternatives, not conjunctions. The
equal-reference objective is registered only for this controlled corpus. It
changes no model parameters, candidate labels, source masks or window copies.
"""

from __future__ import annotations

import math

import torch


OBJECTIVES = ("legacy_union", "stable_union", "stable_equal_reference")


def stable_log_attention(scores: torch.Tensor, allowed: torch.Tensor) -> torch.Tensor:
    """Normalize the final axis; an all-masked row has log mass -inf and mass0.

    Replacing an all-masked row before logsumexp avoids its undefined backward
    derivative. Its masked result still contributes zero attention and gradient.
    """
    if scores.shape != allowed.shape or allowed.dtype != torch.bool or scores.ndim < 1:
        raise ValueError("Attention scores and boolean masks must have identical shapes")
    if not scores.is_floating_point() or scores.shape[-1] < 1:
        raise ValueError("Attention needs floating scores and a nonempty token axis")
    if not bool(torch.isfinite(scores[allowed]).all()):
        raise ValueError("Allowed attention scores must be finite")
    masked = scores.float().masked_fill(~allowed, -torch.inf)
    present = allowed.any(-1, keepdim=True)
    safe = torch.where(present, masked, torch.zeros_like(masked))
    result = safe - torch.logsumexp(safe, dim=-1, keepdim=True)
    return result.masked_fill(~allowed, -torch.inf)


def source_reference_masks(bounds, source_mask, references):
    """Keep every existing window copy of a reference; never add source tokens."""
    if bounds.shape != (*source_mask.shape, 2) or source_mask.dtype != torch.bool:
        raise ValueError("Source bounds and boolean memory masks must align")
    masks = []
    for reference in references:
        start, end = reference["start"], reference["end"]
        if type(start) is not int or type(end) is not int or not 0 <= start < end:
            raise ValueError("A reference needs nonempty source coordinates")
        masks.append((bounds[..., 0] < end) & (bounds[..., 1] > start) & source_mask)
    return (torch.stack(masks) if masks else
            torch.empty((0, *source_mask.shape), dtype=torch.bool, device=source_mask.device))


def reference_log_masses(log_attention, masks):
    """Log mass per nonempty, disjoint reference, summed over all window copies."""
    if (masks.dtype != torch.bool or masks.ndim != log_attention.ndim + 1
            or masks.shape[1:] != log_attention.shape or not len(masks)):
        raise ValueError("Reference masks must be a nonempty aligned boolean stack")
    if bool(torch.isnan(log_attention).any()) or bool(torch.isposinf(log_attention).any()):
        raise ValueError("Log attention contains an invalid value")
    if bool((masks.sum(0) > 1).any()):
        raise ValueError("The registered reference objectives require disjoint masks")
    if not bool(masks.flatten(1).any(1).all()):
        raise ValueError("Every annotated reference needs source-aligned tokens")
    masses = torch.stack([torch.logsumexp(log_attention[mask], dim=0) for mask in masks])
    if not bool(torch.isfinite(masses).all()):
        raise ValueError("An annotated reference has no allowed attention location")
    return masses


def reference_slot_loss(log_attention, masks, objective):
    """One scalar per annotated candidate-slot; caller preserves the outer mean.

    Centering equal coverage by log(K) changes no gradient. The minimum is0 at
    mass1/K on each disjoint reference. K1 is identical across both objectives.
    """
    if objective not in {"stable_union", "stable_equal_reference"}:
        raise ValueError("Expected an explicitly selected stable rationale objective")
    masses = reference_log_masses(log_attention, masks)
    if objective == "stable_union":
        return -torch.logsumexp(masses, dim=0)
    return -masses.mean() - math.log(len(masses))
