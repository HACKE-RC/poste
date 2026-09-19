"""otpformer-g1 model: bidirectional encoder + byte-resolution boundary path.

Design: research/otp_gpu/DESIGN.md (dossiers 01-04). Modern encoder block:
RoPE, GEGLU, no biases, pre-norm, post-embedding norm, alternating
local/global attention. A parallel byte path (embedding + local convs) keeps
full source-byte resolution; semantic features are projected once and aligned
to bytes. Heads: boundary (start/end/inside per byte), span rerank, purpose,
textual status.
"""

from __future__ import annotations

import math
from dataclasses import dataclass, asdict

import torch
import torch.nn as nn
import torch.nn.functional as F

NUM_BYTES = 256
NEG_INF = -math.inf
PURPOSES = ["otp", "decoy"]  # index 0 = otp (eligible copy target)
STATUSES = ["active", "expired", "uncertain"]


@dataclass
class ModelConfig:
    vocab_size: int = 8192
    width: int = 256
    layers: int = 6
    heads: int = 4
    geglu_inner: int = 512
    local_window: int | None = 128  # None = full attention everywhere
    global_every: int = 3           # every Nth layer is global
    max_seq: int = 1024
    byte_width: int = 128           # byte path feature width
    byte_kernel: int = 5
    dropout: float = 0.1

    def to_dict(self) -> dict:
        return asdict(self)

    @staticmethod
    def g1_small() -> ModelConfig:
        return ModelConfig()

    @staticmethod
    def g1_base() -> ModelConfig:
        return ModelConfig(width=384, layers=8, heads=6, geglu_inner=768)


class RoPE(nn.Module):
    cos: torch.Tensor
    sin: torch.Tensor

    def __init__(self, dim: int, max_seq: int, base: float = 10000.0):
        super().__init__()
        inv = 1.0 / (base ** (torch.arange(0, dim, 2).float() / dim))
        t = torch.arange(max_seq).float()
        freqs = torch.outer(t, inv)  # (max_seq, dim/2)
        self.register_buffer("cos", freqs.cos(), persistent=False)
        self.register_buffer("sin", freqs.sin(), persistent=False)

    def forward(self, x: torch.Tensor, positions: torch.Tensor) -> torch.Tensor:
        # x: (B, H, L, D); positions: (B, L)
        cos = self.cos[positions].unsqueeze(1)  # (B, 1, L, D/2)
        sin = self.sin[positions].unsqueeze(1)
        x1, x2 = x[..., : x.shape[-1] // 2], x[..., x.shape[-1] // 2 :]
        return torch.cat([x1 * cos - x2 * sin, x2 * cos + x1 * sin], dim=-1)


class Attention(nn.Module):
    def __init__(self, cfg: ModelConfig, layer_idx: int):
        super().__init__()
        self.heads = cfg.heads
        self.head_dim = cfg.width // cfg.heads
        self.qkv = nn.Linear(cfg.width, 3 * cfg.width, bias=False)
        self.out = nn.Linear(cfg.width, cfg.width, bias=False)
        self.rope = RoPE(self.head_dim, cfg.max_seq)
        self.is_global = cfg.local_window is None or (layer_idx % cfg.global_every == cfg.global_every - 1)
        self.window = cfg.local_window

    def forward(self, x: torch.Tensor, positions: torch.Tensor,
                attn_bias: torch.Tensor | None) -> torch.Tensor:
        B, L, W = x.shape
        qkv = self.qkv(x).view(B, L, 3, self.heads, self.head_dim).permute(2, 0, 3, 1, 4)
        q, k, v = qkv[0], qkv[1], qkv[2]
        q = self.rope(q, positions)
        k = self.rope(k, positions)
        bias = attn_bias
        if not self.is_global and self.window is not None:
            i = torch.arange(L, device=x.device)
            local_ok = (i[:, None] - i[None, :]).abs() <= self.window
            local_bias = torch.where(local_ok, 0.0, NEG_INF)
            bias = local_bias if bias is None else bias + local_bias
        o = F.scaled_dot_product_attention(q, k, v, attn_mask=bias)
        o = o.permute(0, 2, 1, 3).reshape(B, L, W)
        return self.out(o)


class Block(nn.Module):
    def __init__(self, cfg: ModelConfig, layer_idx: int):
        super().__init__()
        self.norm1 = nn.LayerNorm(cfg.width, bias=False)
        self.attn = Attention(cfg, layer_idx)
        self.norm2 = nn.LayerNorm(cfg.width, bias=False)
        self.w12 = nn.Linear(cfg.width, 2 * cfg.geglu_inner, bias=False)
        self.w3 = nn.Linear(cfg.geglu_inner, cfg.width, bias=False)
        self.drop = nn.Dropout(cfg.dropout)

    def forward(self, x, positions, attn_bias):
        x = x + self.drop(self.attn(self.norm1(x), positions, attn_bias))
        h = self.w12(self.norm2(x))
        a, b = h.chunk(2, dim=-1)
        x = x + self.drop(self.w3(F.gelu(a, approximate="tanh") * b))
        return x


class BytePath(nn.Module):
    """Full-resolution byte features: embedding + two local convolutions."""

    def __init__(self, cfg: ModelConfig):
        super().__init__()
        self.embed = nn.Embedding(NUM_BYTES, cfg.byte_width)
        k = cfg.byte_kernel
        self.conv1 = nn.Conv1d(cfg.byte_width, cfg.byte_width, k, padding=k // 2, bias=False)
        self.conv2 = nn.Conv1d(cfg.byte_width, cfg.byte_width, k, padding=k // 2, bias=False)
        self.norm = nn.LayerNorm(cfg.byte_width, bias=False)

    def forward(self, bytes_: torch.Tensor) -> torch.Tensor:
        # bytes_: (B, Nb) long
        h = self.embed(bytes_).transpose(1, 2)  # (B, C, Nb)
        h = F.gelu(self.conv1(h), approximate="tanh")
        h = F.gelu(self.conv2(h), approximate="tanh")
        return self.norm(h.transpose(1, 2))  # (B, Nb, C)


class OtpFormer(nn.Module):
    def __init__(self, cfg: ModelConfig):
        super().__init__()
        self.cfg = cfg
        self.tok_embed = nn.Embedding(cfg.vocab_size, cfg.width)
        self.embed_norm = nn.LayerNorm(cfg.width, bias=False)
        self.blocks = nn.ModuleList([Block(cfg, i) for i in range(cfg.layers)])
        self.final_norm = nn.LayerNorm(cfg.width, bias=False)
        self.drop = nn.Dropout(cfg.dropout)

        self.byte_path = BytePath(cfg)
        # Project semantic features once, then scatter to byte resolution.
        self.sem_to_byte = nn.Linear(cfg.width, cfg.byte_width, bias=False)
        fused = cfg.byte_width * 2
        self.boundary_norm = nn.LayerNorm(fused, bias=False)
        self.start_head = nn.Linear(fused, 1, bias=False)
        self.end_head = nn.Linear(fused, 1, bias=False)
        self.inside_head = nn.Linear(fused, 1, bias=False)
        # Span-level heads: pooled span features + boundary evidence.
        self.rerank_head = nn.Linear(fused, 1, bias=False)
        self.purpose_head = nn.Linear(fused, len(PURPOSES), bias=False)
        self.status_head = nn.Linear(fused, len(STATUSES), bias=False)
        # MLM head for pretraining.
        self.mlm_head = nn.Linear(cfg.width, cfg.vocab_size, bias=False)

        self.apply(self._init)

    @staticmethod
    def _init(m: nn.Module) -> None:
        if isinstance(m, (nn.Linear, nn.Embedding)):
            nn.init.normal_(m.weight, std=0.02)

    def encode(self, token_ids: torch.Tensor, positions: torch.Tensor,
               attn_bias: torch.Tensor | None) -> torch.Tensor:
        x = self.embed_norm(self.tok_embed(token_ids))
        x = self.drop(x)
        for blk in self.blocks:
            x = blk(x, positions, attn_bias)
        return self.final_norm(x)

    def byte_features(self, sem: torch.Tensor, bytes_: torch.Tensor,
                      token_byte_spans: torch.Tensor) -> torch.Tensor:
        """Fuse semantic + byte features at byte resolution.

        token_byte_spans: (B, L, 2) byte (start, end) per token, -1 padded.
        Returns (B, Nb, 2*byte_width).
        """
        B, Nb = bytes_.shape
        byte_h = self.byte_path(bytes_)
        sem_b = self.sem_to_byte(sem)  # (B, L, byte_width)
        # Mean-pool semantic features over each byte's token(s) via midpoint map.
        mid = (token_byte_spans[..., 0] + token_byte_spans[..., 1]) // 2  # (B, L)
        mid = mid.clamp(min=0)
        scatter = torch.zeros(B, Nb, sem_b.shape[-1], device=sem.device, dtype=sem_b.dtype)
        count = torch.zeros(B, Nb, 1, device=sem.device, dtype=sem_b.dtype)
        scatter.scatter_add_(1, mid.unsqueeze(-1).expand_as(sem_b), sem_b)
        count.scatter_add_(1, mid.unsqueeze(-1), torch.ones_like(sem_b[..., :1]))
        sem_at_byte = scatter / count.clamp(min=1.0)
        return self.boundary_norm(torch.cat([byte_h, sem_at_byte], dim=-1))

    def forward(self, token_ids: torch.Tensor, bytes_: torch.Tensor,
                token_byte_spans: torch.Tensor, positions: torch.Tensor,
                attn_bias: torch.Tensor | None = None) -> dict[str, torch.Tensor]:
        sem = self.encode(token_ids, positions, attn_bias)
        fused = self.byte_features(sem, bytes_, token_byte_spans)
        return {
            "sem": sem,
            "fused": fused,
            "start": self.start_head(fused).squeeze(-1),
            "end": self.end_head(fused).squeeze(-1),
            "inside": self.inside_head(fused).squeeze(-1),
            "mlm": self.mlm_head(sem),
        }

    def span_features(self, fused: torch.Tensor, spans: torch.Tensor) -> torch.Tensor:
        """Mean-pool fused byte features over candidate spans.

        spans: (B, S, 2) byte (start, end), end exclusive; -1 padded.
        Returns (B, S, 2*byte_width).
        """
        B, Nb, C = fused.shape
        s = spans[..., 0].clamp(min=0)
        e = spans[..., 1].clamp(min=0)
        valid = (spans[..., 0] >= 0) & (e > s)
        idx = torch.arange(Nb, device=fused.device)
        in_span = (idx[None, None, :] >= s[..., None]) & (idx[None, None, :] < e[..., None])
        in_span = in_span & valid[..., None]
        denom = in_span.sum(-1, keepdim=True).clamp(min=1).to(fused.dtype)
        pooled = (fused.unsqueeze(1) * in_span.unsqueeze(-1).to(fused.dtype)).sum(2) / denom
        return pooled

    def span_logits(self, pooled: torch.Tensor) -> dict[str, torch.Tensor]:
        return {
            "rerank": self.rerank_head(pooled).squeeze(-1),
            "purpose": self.purpose_head(pooled),
            "status": self.status_head(pooled),
        }

    def param_count(self) -> int:
        return sum(p.numel() for p in self.parameters())


def build_attention_bias(doc_ids: torch.Tensor) -> torch.Tensor:
    """Block-diagonal additive bias: tokens only attend within their document."""
    same = doc_ids[:, None, :] == doc_ids[:, :, None]
    return torch.where(same, 0.0, NEG_INF).unsqueeze(1)  # (B, 1, L, L) for SDPA
