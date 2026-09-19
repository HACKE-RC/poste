"""Parameter-free global communication between distinct equal source lexemes."""
from __future__ import annotations

import unicodedata

import torch
from torch import nn
from torch.nn import functional as F
from transformers.models.modernbert.modeling_modernbert import ModernBertAttention

from .model import EncodedFeatures
from .relational_pretrain_model import ScratchConfig, ScratchModel
from .relational_transfer_model import EqualityTokenizer

MODEL_KIND = "relational_scratch_occurrence_broadcast_v1"
BLOCKS = (1, 4)
STRENGTH = 0.5
EPSILON = 1e-5


def source_occurrence_ids(batch):
    """Separate whole-word occurrences, including adjacent identical words."""
    starts, ends, mask = (batch[k] for k in ("token_byte_starts", "token_byte_ends", "source_token_mask"))
    if starts.device.type != "cpu":
        raise ValueError("Source occurrence grouping precedes accelerator transfer")
    result = torch.zeros_like(starts)
    for row, source in enumerate(batch["metadata"]):
        intervals, begin = [], None
        for index in range(len(source.text) + 1):
            lexical = index < len(source.text) and unicodedata.category(source.text[index])[0] in "LNM"
            if lexical and begin is None:
                begin = index
            if not lexical and begin is not None:
                intervals.append((*source.byte_span(begin, index), len(intervals) + 1))
                begin = None
        cursor = 0
        for token, (left, right, real) in enumerate(zip(starts[row].tolist(), ends[row].tolist(), mask[row].tolist(), strict=True)):
            if not real:
                continue
            while cursor < len(intervals) and intervals[cursor][1] <= left:
                cursor += 1
            if cursor < len(intervals) and intervals[cursor][0] < right:
                if cursor + 1 < len(intervals) and intervals[cursor + 1][0] < right:
                    raise ValueError("One token intersects multiple source occurrences")
                result[row, token] = intervals[cursor][2]
    if not torch.equal(result > 0, batch["lexeme_ids"] > 0):
        raise ValueError("Lexeme identities and occurrence coverage disagree")
    return result


class BroadcastTokenizer(EqualityTokenizer):
    def encode_batch(self, texts, device=None):
        batch = super().encode_batch(texts)
        batch["lexeme_occurrence_ids"] = source_occurrence_ids(batch)
        return {key: value.to(device=device) if isinstance(value, torch.Tensor) else value for key, value in batch.items()}


def other_occurrence_mean(hidden, lexemes, occurrences):
    """Occurrence-balanced peer mean, O(batch * tokens * width) storage/work.

    Average subtokens inside each occurrence FIRST. Aggregate these vectors by
    exact lexeme, remove the receiver's entire occurrence, then average peers.
    Thus different segmentations never give one occurrence extra voting weight.
    """
    if hidden.ndim != 3 or lexemes.shape != hidden.shape[:2] or occurrences.shape != lexemes.shape:
        raise ValueError("Hidden vectors and source grouping shapes disagree")
    if lexemes.dtype != torch.long or occurrences.dtype != torch.long:
        raise ValueError("Source grouping requires int64 IDs")
    batch, length, width = hidden.shape
    if bool(((lexemes < 0) | (lexemes > length) | (occurrences < 0) | (occurrences > length)).any()):
        raise ValueError("Source grouping IDs exceed token-bound capacity")
    if bool(((lexemes == 0) != (occurrences == 0)).any()):
        raise ValueError("Padding/lexeme occurrence masks disagree")
    real = (occurrences > 0).to(hidden.dtype)
    occurrence_sum = hidden.new_zeros(batch, length + 1, width).scatter_add(
        1, occurrences[..., None].expand(-1, -1, width), hidden * real[..., None])
    occurrence_count = hidden.new_zeros(batch, length + 1).scatter_add(1, occurrences, real)
    occurrence_mean = occurrence_sum / occurrence_count.clamp_min(1)[..., None]
    occurrence_lexeme = torch.zeros(batch, length + 1, dtype=torch.long, device=hidden.device)
    occurrence_lexeme.scatter_reduce_(1, occurrences, lexemes, reduce="amax", include_self=True)
    valid = (occurrence_count > 0).to(hidden.dtype)
    lexeme_sum = hidden.new_zeros(batch, length + 1, width).scatter_add(
        1, occurrence_lexeme[..., None].expand(-1, -1, width), occurrence_mean)
    lexeme_count = hidden.new_zeros(batch, length + 1).scatter_add(1, occurrence_lexeme, valid)
    peer_sum = lexeme_sum.gather(1, occurrence_lexeme[..., None].expand(-1, -1, width)) - occurrence_mean
    peer_count = lexeme_count.gather(1, occurrence_lexeme) - valid
    means = torch.where((peer_count > 0)[..., None], peer_sum / peer_count.clamp_min(1)[..., None], 0)
    means = means * valid[..., None]
    return means.gather(1, occurrences[..., None].expand(-1, -1, width))


def broadcast_delta(hidden, lexemes, occurrences):
    mean = other_occurrence_mean(hidden, lexemes, occurrences)
    scale = torch.rsqrt(mean.float().square().mean(dim=-1, keepdim=True) + EPSILON).to(mean.dtype)
    return STRENGTH * mean * scale


class BroadcastAttention(ModernBertAttention):
    """Unchanged attention/masks plus explicit global source-equality side path."""
    def __init__(self, original):
        nn.Module.__init__(self)
        for name in ("config", "layer_idx", "attention_dropout", "deterministic_flash_attn",
                     "head_dim", "sliding_window", "is_causal", "Wqkv", "Wo", "out_drop"):
            setattr(self, name, getattr(original, name))

    def forward(self, hidden_states, position_embeddings=None, attention_mask=None,
                broadcast_lexemes=None, broadcast_occurrences=None, **kwargs):
        output, weights = super().forward(hidden_states, position_embeddings, attention_mask, **kwargs)
        if broadcast_lexemes is not None:
            if broadcast_occurrences is None:
                raise ValueError("Broadcast requires distinct source occurrences")
            output = output + broadcast_delta(hidden_states, broadcast_lexemes, broadcast_occurrences)
        return output, weights


class BroadcastModel(ScratchModel):
    def __init__(self, config: ScratchConfig | None = None, *, broadcast_enabled=True):
        super().__init__(config)
        self.broadcast_enabled = bool(broadcast_enabled)
        for index in BLOCKS:
            self.backbone.layers[index].attn = BroadcastAttention(self.backbone.layers[index].attn)

    def encode(self, inputs):
        if not self.broadcast_enabled:
            return super().encode(inputs)
        ids, attention = inputs["input_ids"], inputs["attention_mask"].bool()
        byte_mask = inputs["byte_mask"].bool()
        if ids.shape[1] > self.backbone.config.max_position_embeddings or not bool(attention.any(dim=1).all()):
            raise ValueError("Require complete attended source within model context")
        lexemes, occurrences = inputs["lexeme_ids"], inputs["lexeme_occurrence_ids"]
        if lexemes.shape != ids.shape or occurrences.shape != ids.shape:
            raise ValueError("Source equality group shape mismatch")
        if bool((((lexemes != 0) | (occurrences != 0)) & ~inputs["source_token_mask"]).any()):
            raise ValueError("Reserved/padding positions cannot send or receive broadcast")
        semantic = self.backbone(input_ids=ids, attention_mask=attention,
            broadcast_lexemes=lexemes, broadcast_occurrences=occurrences).last_hidden_state
        semantic = semantic * attention[:, :, None]
        projected = self.project(semantic) * attention[:, :, None]
        gather = inputs["byte_to_token"][:, :, None].expand(-1, -1, self.config.byte_width)
        aligned = projected.gather(1, gather)
        weights = byte_mask[:, None, :]
        local = self.byte_embedding(inputs["byte_ids"]).transpose(1, 2) * weights
        for block in self.local:
            local = (local + block(local)) * weights
        restored = self.byte_norm(F.gelu(self.restore(torch.cat((local.transpose(1, 2), aligned), dim=-1)))) * byte_mask[:, :, None]
        return EncodedFeatures(self.boundaries(restored) * byte_mask[:, :, None], restored, semantic,
                               projected, byte_mask, attention)
