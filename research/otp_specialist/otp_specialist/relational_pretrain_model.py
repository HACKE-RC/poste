"""Small scratch encoder, lossless reserved-token adapter, and training-only links.

No upstream weights are loaded. Product prediction uses the inherited byte
decoder; supplied relation endpoints are auxiliary supervision, never inputs to
the encoder or to product classification.
"""

from __future__ import annotations

from dataclasses import asdict, dataclass
import hashlib
import json
from pathlib import Path
from typing import Iterable

import numpy as np
import torch
from torch import nn
from transformers import ModernBertConfig

from .pretrained import EttinConfig, EttinOTPModel
from .tokenization import ByteBPETokenizer, EncodedText


MODEL_KIND = "relational_scratch_modernbert_rms_v1"
PAD, MASK, EMPTY = 0, 1, 2


@dataclass(frozen=True)
class ScratchConfig:
    vocab_size: int = 8192
    width: int = 128
    hidden: int = 352
    layers: int = 6
    heads: int = 4
    byte_width: int = 64
    dropout: float = 0.0
    max_positions: int = 256
    local_attention: int = 128
    relation_width: int = 64
    normalization: str = "rmsnorm"
    norm_eps: float = 1e-5

    def __post_init__(self):
        expected = (8192, 128, 352, 6, 4, 64, 0.0, 256, 128, 64, "rmsnorm", 1e-5)
        if tuple(asdict(self).values()) != expected:
            raise ValueError("Scratch architecture differs from the fixed pretraining contract")


class ScratchTokenizer:
    """Three source-less reserved IDs plus reversible ByteLevel BPE IDs+3.

    Reserved strings are NOT recognized inside source text. Input corruption
    must modify a cloned input_ids tensor after source alignment has been made.
    Unused lexical vocabulary slots are allowed for tiny synthetic fixtures.
    """

    pad_token_id, mask_token_id, empty_token_id = PAD, MASK, EMPTY

    def __init__(self, base: ByteBPETokenizer, vocab_size: int = 8192):
        if vocab_size != 8192 or base.vocab_size > vocab_size - 3:
            raise ValueError("Reserved-token vocabulary exceeds the fixed8192 budget")
        self.base, self.vocab_size = base, vocab_size

    @classmethod
    def train(cls, texts: Iterable[str], vocab_size: int = 8192, min_frequency: int = 2):
        if vocab_size != 8192:
            raise ValueError("Expected8192 total vocabulary slots including reserved IDs")
        return cls(ByteBPETokenizer.train(texts, vocab_size - 3, min_frequency), vocab_size)

    def encode(self, text: str) -> EncodedText:
        row = self.base.encode(text)
        ids = tuple(i + 3 for i in row.input_ids) if row.input_ids else (EMPTY,)
        return EncodedText(ids, row.byte_ids, row.byte_to_token, row.metadata)

    def encode_batch(self, texts, device=None):
        batch = self.base.encode_numpy_batch(texts)
        source_mask = batch["attention_mask"].copy()
        batch["input_ids"] = np.where(source_mask, batch["input_ids"] + 3, PAD)
        empty = ~source_mask.any(1)
        batch["input_ids"][empty, 0] = EMPTY
        batch["attention_mask"][empty, 0] = True
        batch["source_token_mask"] = source_mask
        starts = np.zeros_like(batch["input_ids"])
        ends = np.zeros_like(starts)
        for i, source in enumerate(batch["metadata"]):
            size = len(source.utf8_bytes)
            if not size:
                continue
            mapping = batch["byte_to_token"][i, :size]
            first = np.r_[0, np.flatnonzero(mapping[1:] != mapping[:-1]) + 1]
            last = np.r_[first[1:], size]
            starts[i, mapping[first]], ends[i, mapping[first]] = first, last
        batch["token_byte_starts"], batch["token_byte_ends"] = starts, ends
        metadata = batch.pop("metadata")
        return {**{k: torch.from_numpy(v).to(device=device) for k, v in batch.items()},
                "metadata": metadata}

    def decode(self, ids):
        ids = list(ids)
        if ids == [EMPTY]:
            return ""
        if any(i < 3 or i >= self.base.vocab_size + 3 for i in ids):
            raise ValueError("Reserved or unused IDs are not source bytes")
        return self.base.decode([i - 3 for i in ids])

    def save(self, directory):
        directory = Path(directory)
        directory.mkdir(parents=True, exist_ok=True)
        self.base.save(directory / "tokenizer.json")
        (directory / "reserved.json").write_text(json.dumps({
            "kind": MODEL_KIND, "vocab_size": self.vocab_size,
            "lexical_vocab_size": self.base.vocab_size, "id_shift": 3,
            "pad": PAD, "mask": MASK, "empty": EMPTY,
        }, sort_keys=True) + "\n")

    @classmethod
    def load(cls, directory):
        directory = Path(directory)
        spec = json.loads((directory / "reserved.json").read_text())
        base = ByteBPETokenizer.load(directory / "tokenizer.json")
        expected = {"kind": MODEL_KIND, "vocab_size": 8192,
                    "lexical_vocab_size": base.vocab_size, "id_shift": 3,
                    "pad": PAD, "mask": MASK, "empty": EMPTY}
        if spec != expected:
            raise ValueError("Scratch tokenizer reserved-ID contract changed")
        return cls(base)


class ScratchModel(EttinOTPModel):
    def __init__(self, config: ScratchConfig | None = None):
        config = config or ScratchConfig()
        hf = ModernBertConfig(
            vocab_size=config.vocab_size, hidden_size=config.width,
            intermediate_size=config.hidden, num_hidden_layers=config.layers,
            num_attention_heads=config.heads, hidden_activation="silu",
            max_position_embeddings=config.max_positions,
            local_attention=config.local_attention,
            layer_types=["full_attention", "sliding_attention", "sliding_attention"] * 2,
            norm_eps=config.norm_eps, norm_bias=False, attention_bias=False, mlp_bias=False,
            attention_dropout=0.0, embedding_dropout=0.0, mlp_dropout=0.0,
            pad_token_id=PAD, bos_token_id=None, eos_token_id=None,
            cls_token_id=None, sep_token_id=None,
            rope_parameters={
                "full_attention": {"rope_type": "default", "rope_theta": 160000.0},
                "sliding_attention": {"rope_type": "default", "rope_theta": 10000.0},
            },
        )
        super().__init__(EttinConfig(byte_width=config.byte_width, dropout=config.dropout,
                                   hf_config=hf.to_dict()), load_pretrained=False)
        # Instance-local replacements: never modify installed Transformers or
        # global class definitions. Repeated at checkpoint reconstruction.
        slots = [(self.backbone.embeddings, "norm"), (self.backbone, "final_norm")]
        for i, layer in enumerate(self.backbone.layers):
            if i:
                slots.append((layer, "attn_norm"))
            elif not isinstance(layer.attn_norm, nn.Identity):
                raise RuntimeError("Installed ModernBERT first-layer contract changed")
            slots.append((layer, "mlp_norm"))
        if len(slots) != 13:
            raise RuntimeError("Expected13 encoder normalization sites")
        for module, name in slots:
            old = getattr(module, name)
            if not isinstance(old, nn.LayerNorm) or old.bias is not None:
                raise RuntimeError("Installed ModernBERT normalization contract changed")
            setattr(module, name, nn.RMSNorm(config.width, eps=config.norm_eps))
        self.config = config
        self.event_query = nn.Linear(config.width, config.relation_width, bias=False)
        self.issuance_key = nn.Linear(config.width, config.relation_width, bias=False)
        self.none_link = nn.Linear(config.width, 1)

    def pool_source_spans(self, features, batch, starts, ends, mask):
        """Mean of unique source tokens intersecting each half-open BYTE span.

        Byte-BPE pieces may divide Unicode characters; any intersecting source
        bytes select that piece. PAD/MASK/EMPTY have no invented source bounds.
        Supplied endpoints are external training targets or source predictions,
        never encoder inputs. Padding returns zero and cannot select tokens.
        """
        if starts.ndim != 2 or starts.shape != ends.shape or mask.shape != starts.shape:
            raise ValueError("Span coordinates and mask must have shape[batch,spans]")
        if starts.shape[0] != features.semantic_features.shape[0]:
            raise ValueError("Span batch differs from encoded sources")
        mask = mask.bool()
        sizes = features.byte_mask.sum(1)[:, None]
        if bool((((starts < 0) | (ends <= starts) | (ends > sizes)) & mask).any()):
            raise ValueError("Invalid real source byte span")
        selected = ((batch["token_byte_starts"][:, None, :] < ends[:, :, None]) &
                    (batch["token_byte_ends"][:, None, :] > starts[:, :, None]) &
                    batch["source_token_mask"][:, None, :] & mask[:, :, None])
        counts = selected.sum(-1, keepdim=True)
        if bool(((counts.squeeze(-1) == 0) & mask).any()):
            raise ValueError("Real source span has no token coverage")
        weights = selected.to(features.semantic_features.dtype) / counts.clamp_min(1)
        return torch.bmm(weights.to(features.semantic_features.dtype), features.semantic_features)

    def relations(self, features, batch, issuance_starts, issuance_ends, issuance_mask,
                  event_starts, event_ends, event_mask):
        """Independent link logits[B,E,R+1], with final column NONE.

        Sigmoid/BCE supports multiple targets. This head never modifies product
        purpose/status logits; both experimental arms instantiate it identically.
        """
        issuance = self.pool_source_spans(features, batch, issuance_starts, issuance_ends, issuance_mask)
        events = self.pool_source_spans(features, batch, event_starts, event_ends, event_mask)
        links = torch.bmm(self.event_query(events), self.issuance_key(issuance).transpose(1, 2))
        links = links / self.config.relation_width ** 0.5
        logits = torch.cat((links, self.none_link(events)), dim=-1)
        valid_targets = torch.cat((issuance_mask.bool(), torch.ones(
            (issuance_mask.shape[0], 1), dtype=torch.bool, device=issuance_mask.device)), dim=1)
        valid = event_mask.bool()[:, :, None] & valid_targets[:, None, :]
        return {"link_logits": logits.masked_fill(~valid, 0), "link_mask": valid}


def _sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def save_checkpoint(directory, model, tokenizer, *, metadata=None):
    """Save one new scratch checkpoint; refuse to replace an existing path."""
    directory = Path(directory)
    directory.mkdir(parents=True, exist_ok=False)
    tokenizer.save(directory / "tokenizer")
    files = {str(p.relative_to(directory)): _sha(p) for p in sorted((directory / "tokenizer").iterdir())}
    torch.save({"model_kind": MODEL_KIND, "model_config": asdict(model.config),
                "model_state": model.state_dict(), "tokenizer_files": files,
                "metadata": metadata or {}}, directory / "best.pt")


def load_checkpoint(directory, device="cpu"):
    directory = Path(directory)
    saved = torch.load(directory / "best.pt", map_location="cpu", weights_only=True)
    if saved["model_kind"] != MODEL_KIND:
        raise ValueError("Not a scratch RMSNorm checkpoint")
    expected_files = {"tokenizer/tokenizer.json", "tokenizer/reserved.json"}
    if set(saved["tokenizer_files"]) != expected_files:
        raise ValueError("Incomplete scratch tokenizer binding")
    for name, digest in saved["tokenizer_files"].items():
        if _sha(directory / name) != digest:
            raise ValueError("Scratch tokenizer hash changed")
    model = ScratchModel(ScratchConfig(**saved["model_config"]))
    model.load_state_dict(saved["model_state"], strict=True)
    return model.to(device).eval(), ScratchTokenizer.load(directory / "tokenizer"), saved
