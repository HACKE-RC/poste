"""Prospective cached-state question-to-occurrence pointer (no encoder inside).

The source and questions may be independently encoded by a shared backbone.
At width128/input256 this head has65,920 parameters. It is NOT a Splinter
reproduction: source representations here do not attend to question tokens.

Native QA uses a marginal likelihood over explicitly annotated answer intervals
or its explicit impossible label. Unannotated alternatives are not certified
false; this is an ordinary partial-answer likelihood, not exhaustive span BCE.
The source's contextual special-token state supplies a SOURCE-DEPENDENT null
score. At OTP inference, only already-predicted source occurrences are scored.
No architecture, throughput or semantic-transfer result follows from this file.
"""
from __future__ import annotations

from dataclasses import dataclass
import math

import torch
from torch import nn


@dataclass(frozen=True)
class PointerOutput:
    start: torch.Tensor                 # [batch, questions, source tokens]
    end: torch.Tensor
    null: torch.Tensor                  # [batch, questions]
    token_mask: torch.Tensor            # [batch, source tokens], no specials
    pair_valid: torch.Tensor            # [batch, questions]


class SemanticSpanPointer(nn.Module):
    def __init__(self, input_dim=256, width=128):
        super().__init__()
        if min(input_dim, width) < 1:
            raise ValueError("Positive pointer dimensions required")
        self.input_dim, self.width = input_dim, width
        self.project = nn.Sequential(nn.Linear(input_dim, width), nn.LayerNorm(width))
        self.start_key = nn.Linear(width, width, bias=False)
        self.end_key = nn.Linear(width, width, bias=False)

    def forward(self, source, questions, source_mask, question_mask, token_mask, null_index):
        """Score all questions at once; source includes its original special tokens.

        source:[B,L,D], questions:[B,Q,H,D], masks:matching bool prefix shapes.
        null_index:[B] identifies an ACTIVE contextual source special token;
        it must be excluded from token_mask. Question masks may be empty, but
        those outputs are explicitly invalid and cannot enter the loss.
        """
        if source.ndim != 3 or questions.ndim != 4 or source.shape[0] != questions.shape[0]:
            raise ValueError("Source[B,L,D] and questions[B,Q,H,D] required")
        if min(*source.shape[:2], *questions.shape[1:3]) < 1:
            raise ValueError("Source and question dimensions must be nonempty")
        if source.shape[-1] != self.input_dim or questions.shape[-1] != self.input_dim:
            raise ValueError("Pointer input width differs")
        if not source.is_floating_point() or source.dtype != questions.dtype or source.device != questions.device:
            raise ValueError("States must share floating dtype and device")
        for mask, shape in ((source_mask, source.shape[:2]), (question_mask, questions.shape[:3]),
                            (token_mask, source.shape[:2])):
            if mask.shape != shape or mask.dtype != torch.bool or mask.device != source.device:
                raise ValueError("Invalid state mask")
        batch, length = source.shape[:2]
        if (length < 1 or null_index.shape != (batch,) or null_index.dtype != torch.long
                or null_index.device != source.device or bool(((null_index < 0) | (null_index >= length)).any())):
            raise ValueError("Invalid source null-token index")
        if (bool((token_mask & ~source_mask).any()) or not bool(source_mask.gather(1, null_index[:, None]).all())
                or bool(token_mask.gather(1, null_index[:, None]).any())):
            raise ValueError("Null must be an active non-answer source position")
        clean_source = source.masked_fill(~source_mask[..., None], 0)
        clean_questions = questions.masked_fill(~question_mask[..., None], 0)
        if not bool(torch.isfinite(clean_source).all()) or not bool(torch.isfinite(clean_questions).all()):
            raise ValueError("Nonfinite active source/question states")
        keys = self.project(clean_source).masked_fill(~source_mask[..., None], 0)
        queries = self.project(clean_questions).masked_fill(~question_mask[..., None], 0)
        queries = queries.sum(2) / question_mask.sum(2).clamp_min(1)[..., None]
        # (source @ W.T) @ query.T == source @ (query @ W).T.
        # Transform the small question set rather than every source position.
        # Fixed-query deployment could cache these vectors while ALL relevant
        # encoder/head weights remain unchanged; this module owns no cache.
        start_query = queries @ self.start_key.weight
        end_query = queries @ self.end_key.weight
        start = torch.einsum("bld,bqd->bql", keys.float(), start_query.float()) / math.sqrt(self.width)
        end = torch.einsum("bld,bqd->bql", keys.float(), end_query.float()) / math.sqrt(self.width)
        null_pos = null_index[:, None, None].expand(-1, questions.shape[1], 1)
        null = start.gather(2, null_pos).squeeze(-1) + end.gather(2, null_pos).squeeze(-1)
        valid = question_mask.any(2)
        if not all(bool(torch.isfinite(t).all()) for t in (start, end, null)):
            raise ValueError("Nonfinite pointer logits")
        # Finite sentinel avoids undefined gradients in all-masked logcumsumexp
        # suffixes. Invalid token logits have zero derivative to model states.
        sentinel = torch.finfo(start.dtype).min
        return PointerOutput(start.masked_fill(~token_mask[:, None], sentinel),
                             end.masked_fill(~token_mask[:, None], sentinel),
                             null.masked_fill(~valid, 0), token_mask, valid)


def log_partition(output):
    """Exact ordered-span partition in O(B*Q*L), without a quadratic span grid.

    Z = exp(null) + sum_i exp(start_i) * sum_{j>=i} exp(end_j).
    No maximum answer length or independent start/end target cross-product.
    Invalid pairs are not predictions; all callers must inspect pair_valid.
    """
    # Promote before addition so two finite float32 mask sentinels cannot
    # overflow to -inf, which can yield undefined all-masked gradients.
    start, end, null = output.start.double(), output.end.double(), output.null.double()
    suffix = torch.logcumsumexp(end.flip(-1), dim=-1).flip(-1)
    spans = torch.logsumexp(start + suffix, dim=-1)
    return torch.logaddexp(null, spans).to(output.start.dtype)


def _check_intervals(output, starts, ends, mask):
    if (starts.shape != ends.shape or starts.shape != mask.shape or starts.ndim != 3
            or starts.shape[:2] != output.null.shape or starts.dtype != torch.long or ends.dtype != torch.long
            or mask.dtype != torch.bool or any(t.device != output.start.device for t in (starts, ends, mask))):
        raise ValueError("Matching [B,Q,A] interval indices and bool mask required")
    length = output.start.shape[-1]
    if bool((mask & ((starts < 0) | (ends < starts) | (ends >= length))).any()):
        raise ValueError("Invalid inclusive source interval")
    safe_start, safe_end = starts.masked_fill(~mask, 0), ends.masked_fill(~mask, 0)
    tokens = output.token_mask[:, None].expand(-1, output.null.shape[1], -1)
    if bool((mask & ~(tokens.gather(-1, safe_start) & tokens.gather(-1, safe_end))).any()):
        raise ValueError("Interval includes a non-answer endpoint")
    return safe_start, safe_end


def marginal_nll(output, starts, ends, answer_mask, is_impossible):
    """Mean native QA NLL, preserving annotated pairs and explicit NULL labels.

    Gold indices are inclusive token intervals; convert exact native source
    offsets outside this module. Duplicate pairs fail rather than adding mass.
    Native plausible_answers must never be passed as gold impossible answers.
    """
    if (is_impossible.shape != output.null.shape or is_impossible.dtype != torch.bool
            or is_impossible.device != output.null.device or not bool(output.pair_valid.all())):
        raise ValueError("Every supervised query requires an explicit valid native label")
    safe_start, safe_end = _check_intervals(output, starts, ends, answer_mask)
    has_answer = answer_mask.any(-1)
    if not bool((has_answer ^ is_impossible).all()):
        raise ValueError("Require either annotated answers or explicit impossible, never both/neither")
    length = output.start.shape[-1]
    identifiers = (safe_start * length + safe_end).masked_fill(~answer_mask, length * length)
    ordered = identifiers.sort(-1).values
    if ordered.shape[-1] > 1 and bool(((ordered[..., 1:] == ordered[..., :-1]) & (ordered[..., 1:] < length * length)).any()):
        raise ValueError("Duplicate annotated answer intervals")
    values = output.start.gather(-1, safe_start) + output.end.gather(-1, safe_end)
    # The null target occupies its own slot, avoiding all-masked answer rows.
    null_gold = output.null.masked_fill(~is_impossible, -torch.inf)[..., None]
    numerator = torch.logsumexp(torch.cat((values.masked_fill(~answer_mask, -torch.inf), null_gold), -1), -1)
    return (log_partition(output) - numerator).mean()


def candidate_log_odds(output, starts, ends, mask):
    """Paired occurrence score relative to NULL, [B,Q,C]; never mixes endpoints.

    Caller supplies predicted source occurrences at inference. Gold occurrences
    are permitted only for explicit supervised training or labelled diagnostics.
    No candidate-count cap, value regex or English vocabulary is imposed here.
    """
    safe_start, safe_end = _check_intervals(output, starts, ends, mask)
    if not bool(output.pair_valid.all()):
        raise ValueError("Cannot score invalid queries")
    scores = output.start.gather(-1, safe_start) + output.end.gather(-1, safe_end) - output.null[..., None]
    return scores.masked_fill(~mask, -torch.inf)
