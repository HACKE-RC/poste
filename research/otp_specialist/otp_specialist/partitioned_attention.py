"""Exact reference attention states for a possible bidirectional late block.

This is a mathematical prototype, not a deployed kernel or a measured speedup.
If source queries/keys/values are question-independent at the input of a block,
their attention state can be computed once, then merged with each question's
keys/values. The result equals attention over concatenated keys. It does not
make later query-conditioned source layers reusable. Output projections and
MLPs still run per question. Zero attention dropout is required for equivalence.

The merge is the standard online-softmax identity (Milakov/Gimelshein 2018;
FlashAttention 2022), not a new attention operator. A future OTP experiment can
test whether restoring source-to-question attention improves transfer while
sharing the source-source quadratic work across eleven questions.
"""
from dataclasses import dataclass
import math

import torch


@dataclass(frozen=True)
class AttentionState:
    output: torch.Tensor
    log_normalizer: torch.Tensor


def attention_state(query, key, value, key_mask):
    """Reference [B,H,L,D] attention plus [B,H,L] log partition.

    All tensors must be float32/64, and masks boolean [B,S]. Masked K/V may
    contain nonfinite padding; active inputs may not. Empty key sets give zero
    output and -inf log partition. This implementation materializes logits.
    """
    if (query.ndim != 4 or key.ndim != 4 or value.shape != key.shape
            or query.shape[:2] != key.shape[:2] or query.shape[-1] != key.shape[-1]
            or query.shape[-1] < 1 or query.dtype not in (torch.float32, torch.float64)
            or any(t.dtype != query.dtype or t.device != query.device for t in (key, value))
            or key_mask.dtype != torch.bool or key_mask.device != query.device
            or key_mask.shape != (key.shape[0], key.shape[2])):
        raise ValueError("Expected compatible attention tensors and boolean key mask")
    active = key_mask[:, None, :, None]
    clean_key, clean_value = key.masked_fill(~active, 0), value.masked_fill(~active, 0)
    if not all(bool(torch.isfinite(t).all()) for t in (query, clean_key, clean_value)):
        raise ValueError("Active attention inputs must be finite")
    if key.shape[2] == 0:
        # Keep zero gradients connected to every input in this diagnostic.
        zero = query * 0 + (key.sum() + value.sum()) * 0
        return AttentionState(zero, query.new_full(query.shape[:-1], -torch.inf))
    scores = (query @ clean_key.transpose(-2, -1)) / math.sqrt(query.shape[-1])
    if not bool(torch.isfinite(scores).all()):
        raise ValueError("Attention score overflow")
    allowed = key_mask[:, None, None, :]
    scores = scores.masked_fill(~allowed, -torch.inf)
    any_key = key_mask.any(-1)[:, None, None]
    # Avoid undefined softmax and derivatives on all-masked rows.
    safe_scores = torch.where(any_key[..., None], scores, torch.zeros_like(scores))
    log_normalizer = torch.logsumexp(safe_scores, -1).masked_fill(~any_key, -torch.inf)
    weights = safe_scores.softmax(-1).masked_fill(~allowed, 0)
    return AttentionState(weights @ clean_value, log_normalizer)


def merge_attention_states(left, right):
    """Merge disjoint key partitions; leading dimensions may broadcast.

    Shared source state can have shape [B,1,H,L,D], while independent question
    states have shape [B,Q,H,L,D]. Neither partition's graph is detached.
    """
    for state in (left, right):
        if (state.output.shape[:-1] != state.log_normalizer.shape
                or state.output.dtype != state.log_normalizer.dtype
                or state.output.device != state.log_normalizer.device
                or not bool(torch.isfinite(state.output).all())
                or bool(torch.isnan(state.log_normalizer).any())
                or bool(torch.isposinf(state.log_normalizer).any())):
            raise ValueError("Malformed finite-output attention state")
    if (left.output.shape[-1] != right.output.shape[-1]
            or left.output.dtype != right.output.dtype or left.output.device != right.output.device):
        raise ValueError("Attention state widths, dtypes and devices must match")
    l, r = torch.broadcast_tensors(left.log_normalizer, right.log_normalizer)
    either = torch.isfinite(l) | torch.isfinite(r)
    safe_l, safe_r = torch.where(either, l, 0), torch.where(either, r, 0)
    total = torch.logaddexp(safe_l, safe_r)
    a = torch.exp(safe_l - total).masked_fill(~either, 0)
    b = torch.exp(safe_r - total).masked_fill(~either, 0)
    output = a[..., None] * left.output + b[..., None] * right.output
    return AttentionState(output, total.masked_fill(~either, -torch.inf))
