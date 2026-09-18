"""Small bidirectional semantics with full-byte boundaries and cached span heads."""

from __future__ import annotations

from dataclasses import asdict, dataclass
from typing import Mapping

import torch
from torch import nn
from torch.nn import functional as F


PURPOSES = ("auth", "reset", "transaction", "coupon", "reference", "other", "unresolved")
STATUSES = ("current", "old", "example", "unresolved")
O, B, I, L, U = range(5)
TAG_NAMES = ("O", "B", "I", "L", "U")


@dataclass(frozen=True)
class ModelConfig:
    vocab_size: int = 8192
    width: int = 192
    hidden: int = 768
    layers: int = 4
    heads: int = 4
    gated: bool = False
    byte_width: int = 64
    dropout: float = 0.1
    max_positions: int = 8192
    structure_vocab_size: int = 8

    def __post_init__(self) -> None:
        if min(self.vocab_size, self.width, self.hidden, self.layers, self.heads,
               self.byte_width, self.max_positions, self.structure_vocab_size) < 1:
            raise ValueError("Model dimensions must be positive")
        if self.width % self.heads or (self.width // self.heads) % 2:
            raise ValueError("width/heads must be an even integer for rotary positions")
        if not 0 <= self.dropout < 1:
            raise ValueError("dropout must be in [0, 1)")

    def to_dict(self) -> dict:
        return asdict(self)


@dataclass
class EncodedFeatures:
    boundary_logits: torch.Tensor
    byte_features: torch.Tensor
    semantic_features: torch.Tensor
    projected_semantic: torch.Tensor
    byte_mask: torch.Tensor
    attention_mask: torch.Tensor


class Rotary(nn.Module):
    def __init__(self, head_dim: int, maximum: int):
        super().__init__()
        inverse = 1.0 / (10000 ** (torch.arange(0, head_dim, 2).float() / head_dim))
        angles = torch.arange(maximum).outer(inverse)
        self.register_buffer("cos", angles.cos()[None, None], persistent=False)
        self.register_buffer("sin", angles.sin()[None, None], persistent=False)

    def forward(self, x: torch.Tensor) -> torch.Tensor:
        length = x.shape[-2]
        cos, sin = self.cos[:, :, :length].to(x.dtype), self.sin[:, :, :length].to(x.dtype)
        even, odd = x[..., ::2], x[..., 1::2]
        return torch.stack((even * cos - odd * sin, even * sin + odd * cos), -1).flatten(-2)


class EncoderBlock(nn.Module):
    def __init__(self, config: ModelConfig):
        super().__init__()
        self.heads, self.gated = config.heads, config.gated
        self.dropout = config.dropout
        self.norm1 = nn.LayerNorm(config.width)
        self.qkv = nn.Linear(config.width, 3 * config.width)
        self.rotary = Rotary(config.width // config.heads, config.max_positions)
        self.out = nn.Linear(config.width, config.width)
        self.norm2 = nn.LayerNorm(config.width)
        self.up = nn.Linear(config.width, config.hidden * (2 if config.gated else 1))
        self.down = nn.Linear(config.hidden, config.width)

    def forward(self, x: torch.Tensor, mask: torch.Tensor) -> torch.Tensor:
        batch, length, width = x.shape
        q, k, v = self.qkv(self.norm1(x)).reshape(
            batch, length, 3, self.heads, width // self.heads
        ).permute(2, 0, 3, 1, 4).unbind(0)
        # Empty messages have one dummy storage position. Make attention finite
        # there, then explicitly zero every masked query after each residual.
        safe_mask = mask | ((~mask.any(1))[:, None] &
                            (torch.arange(length, device=x.device)[None] == 0))
        attended = F.scaled_dot_product_attention(
            self.rotary(q), self.rotary(k), v,
            attn_mask=safe_mask[:, None, None, :],
            dropout_p=self.dropout if self.training else 0.0,
        )
        projected = self.out(attended.transpose(1, 2).reshape(batch, length, width))
        x = x + F.dropout(projected, self.dropout, self.training)
        up = self.up(self.norm2(x))
        if self.gated:
            gate, value = up.chunk(2, dim=-1)
            up = F.gelu(gate) * value
        else:
            up = F.gelu(up)
        x = x + F.dropout(self.down(up), self.dropout, self.training)
        return x * mask[:, :, None]


class HybridOTPModel(nn.Module):
    def __init__(self, config: ModelConfig | None = None):
        super().__init__()
        self.config = config or ModelConfig()
        c = self.config
        self.embedding = nn.Embedding(c.vocab_size, c.width)
        self.structure = nn.Embedding(c.structure_vocab_size, c.width)
        self.blocks = nn.ModuleList(EncoderBlock(c) for _ in range(c.layers))
        self.semantic_norm = nn.LayerNorm(c.width)
        self.byte_embedding = nn.Embedding(256, c.byte_width)
        self.local = nn.ModuleList(nn.Sequential(
            nn.Conv1d(c.byte_width, c.byte_width, 5, padding=2, groups=c.byte_width),
            nn.GELU(), nn.Conv1d(c.byte_width, c.byte_width, 1),
        ) for _ in range(2))
        self.project = nn.Linear(c.width, c.byte_width)
        self.restore = nn.Linear(2 * c.byte_width, c.byte_width)
        self.byte_norm = nn.LayerNorm(c.byte_width)
        self.boundaries = nn.Linear(c.byte_width, len(TAG_NAMES))
        self.span_hidden = nn.Sequential(nn.Linear(4 * c.byte_width, c.byte_width), nn.GELU())
        self.purpose = nn.Linear(c.byte_width, len(PURPOSES))
        self.status = nn.Linear(c.byte_width, len(STATUSES))

    def encode(self, inputs: Mapping) -> EncodedFeatures:
        ids = inputs["input_ids"]
        token_mask, byte_mask = inputs["attention_mask"].bool(), inputs["byte_mask"].bool()
        if ids.shape[1] > self.config.max_positions:
            raise ValueError("Semantic input exceeds max_positions; window it without dropping text")
        if ids.shape[1] == 0 or inputs["byte_ids"].shape[1] == 0:
            raise ValueError("Use a masked storage position for empty sequences")
        structure = inputs.get("structure_ids", torch.zeros_like(ids))
        x = (self.embedding(ids) + self.structure(structure)) * token_mask[:, :, None]
        x = F.dropout(x, self.config.dropout, self.training)
        for block in self.blocks:
            x = block(x, token_mask)
        semantic = self.semantic_norm(x) * token_mask[:, :, None]
        projected = self.project(semantic) * token_mask[:, :, None]
        gather = inputs["byte_to_token"][:, :, None].expand(-1, -1, self.config.byte_width)
        aligned = torch.gather(projected, 1, gather)
        byte_weights = byte_mask[:, None, :]
        local = self.byte_embedding(inputs["byte_ids"]).transpose(1, 2) * byte_weights
        for block in self.local:
            # Mask after every block: biased convolutions must not let padded
            # states leak back into a real byte in the following block.
            local = (local + block(local)) * byte_weights
        restored = self.byte_norm(F.gelu(self.restore(
            torch.cat((local.transpose(1, 2), aligned), dim=-1)
        ))) * byte_mask[:, :, None]
        boundary_logits = self.boundaries(restored) * byte_mask[:, :, None]
        return EncodedFeatures(boundary_logits, restored, semantic, projected,
                               byte_mask, token_mask)

    def classify(
        self, features: EncodedFeatures, span_starts: torch.Tensor,
        span_ends: torch.Tensor, span_mask: torch.Tensor | None = None,
    ) -> dict[str, torch.Tensor]:
        """Classify half-open byte spans using cached encoder features only."""
        if span_starts.shape != span_ends.shape or span_starts.ndim != 2:
            raise ValueError("span_starts/span_ends must share shape [batch, spans]")
        if span_starts.shape[0] != features.byte_features.shape[0]:
            raise ValueError("Span batch does not match cached features")
        if span_mask is None:
            span_mask = torch.ones_like(span_starts, dtype=torch.bool)
        else:
            span_mask = span_mask.bool()
        if span_mask.shape != span_starts.shape:
            raise ValueError("span_mask must match span coordinates")
        lengths = features.byte_mask.sum(1)[:, None]
        invalid = (span_starts < 0) | (span_ends <= span_starts) | (span_ends > lengths)
        if bool((invalid & span_mask).any()):
            raise ValueError("A real candidate has invalid or padded byte coordinates")
        starts = torch.where(span_mask, span_starts, 0).long()
        ends = torch.where(span_mask, span_ends, 1).long()
        width = self.config.byte_width
        left = features.byte_features.gather(1, starts[:, :, None].expand(-1, -1, width))
        right = features.byte_features.gather(1, (ends - 1)[:, :, None].expand(-1, -1, width))
        # FP32 accumulation avoids cancellation in long mixed-precision spans.
        prefix = F.pad(features.byte_features.float().cumsum(1), (0, 0, 1, 0))
        span_sum = prefix.gather(1, ends[:, :, None].expand(-1, -1, width)) - prefix.gather(
            1, starts[:, :, None].expand(-1, -1, width)
        )
        mean = (span_sum / (ends - starts)[:, :, None]).to(left.dtype)
        context = features.projected_semantic.sum(1) / features.attention_mask.sum(1).clamp_min(1)[:, None]
        context = context[:, None, :].expand(-1, starts.shape[1], -1)
        hidden = self.span_hidden(torch.cat((left, right, mean, context), dim=-1))
        hidden = F.dropout(hidden, self.config.dropout, self.training)
        return {
            "purpose_logits": self.purpose(hidden) * span_mask[:, :, None],
            "status_logits": self.status(hidden) * span_mask[:, :, None],
        }

    def forward(
        self, inputs: Mapping, span_starts: torch.Tensor | None = None,
        span_ends: torch.Tensor | None = None, span_mask: torch.Tensor | None = None,
    ) -> dict[str, torch.Tensor]:
        features = self.encode(inputs)
        result = {"boundary_logits": features.boundary_logits}
        if span_starts is not None:
            if span_ends is None:
                raise ValueError("span_ends is required with span_starts")
            result.update(self.classify(features, span_starts, span_ends, span_mask))
        return result
