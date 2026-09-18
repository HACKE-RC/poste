"""Pinned Ettin quality control with the same byte and candidate task heads.

The upstream tokenizer, special tokens, positions, and local/global attention
are preserved. Only the language-model output head is replaced. Hub downloads
use the normal external cache; complete local task checkpoints load offline.
"""

from __future__ import annotations

from dataclasses import dataclass, replace
import json
from pathlib import Path
from typing import Mapping, Sequence

import torch
from torch import nn
from torch.nn import functional as F
from transformers import AutoConfig, AutoModel, AutoTokenizer

from .model import EncodedFeatures, HybridOTPModel, PURPOSES, STATUSES, TAG_NAMES
from .tokenization import EncodedText, SourceMetadata


ETTIN_MODEL_ID = "jhu-clsp/ettin-encoder-17m"
ETTIN_REVISION = "987607455c61e7a5bbc85f7758e0512ea6d0ae4c"


@dataclass(frozen=True)
class EttinConfig:
    model_id: str = ETTIN_MODEL_ID
    revision: str = ETTIN_REVISION
    byte_width: int = 64
    dropout: float = 0.1
    hf_config: dict | None = None

    def __post_init__(self):
        if len(self.revision) != 40 or any(c not in "0123456789abcdef" for c in self.revision):
            raise ValueError("Pin Ettin to a full hub commit SHA")
        if self.byte_width < 1 or not 0 <= self.dropout < 1:
            raise ValueError("Invalid task-head configuration")


def align_source_bytes(
    source: SourceMetadata, offsets: Sequence[Sequence[int]], active: Sequence[bool]
) -> tuple[int, ...]:
    """Map HF character offsets to every byte without modifying tokenization.

    Overlapping offsets (e.g. different byte tokens for one emoji) use the first
    covering semantic state. Uncovered bytes use the preceding covered state,
    or the following state for leading holes. All-empty offsets use the first
    active special token. Every raw byte still has its own local representation.
    """
    if len(offsets) != len(active):
        raise ValueError("Offsets and attention mask differ in length")
    mapping = [-1] * len(source.utf8_bytes)
    for token, ((start, end), enabled) in enumerate(zip(offsets, active, strict=True)):
        if not enabled:
            continue
        if not 0 <= start <= end <= len(source.text):
            raise ValueError("Tokenizer returned invalid Unicode source offsets")
        if start == end:  # Automatically inserted special token.
            continue
        for byte in range(source.char_to_byte[start], source.char_to_byte[end]):
            if mapping[byte] < 0:
                mapping[byte] = token
    previous = -1
    for byte, token in enumerate(mapping):
        if token >= 0:
            previous = token
        elif previous >= 0:
            mapping[byte] = previous
    following = -1
    for byte in range(len(mapping) - 1, -1, -1):
        if mapping[byte] >= 0:
            following = mapping[byte]
        elif following >= 0:
            mapping[byte] = following
    anchor = next((index for index, enabled in enumerate(active) if enabled), None)
    if mapping and anchor is None:
        raise ValueError("Nonempty source has no active semantic token")
    return tuple(anchor if token < 0 else token for token in mapping)


class EttinTokenizer:
    def __init__(self, tokenizer=None, *, model_id=ETTIN_MODEL_ID, revision=ETTIN_REVISION):
        self.model_id, self.revision = model_id, revision
        self.tokenizer = tokenizer if tokenizer is not None else AutoTokenizer.from_pretrained(
            model_id, revision=revision, use_fast=True, trust_remote_code=False
        )
        if not self.tokenizer.is_fast:
            raise ValueError("Exact source alignment requires the official fast tokenizer")

    @classmethod
    def from_pretrained(cls, model_id=ETTIN_MODEL_ID, revision=ETTIN_REVISION):
        return cls(model_id=model_id, revision=revision)

    @property
    def vocab_size(self):
        return len(self.tokenizer)

    @property
    def pad_token_id(self):
        return self.tokenizer.pad_token_id

    def encode_batch(self, texts: Sequence[str], device=None) -> dict:
        if not texts:
            raise ValueError("encode_batch requires at least one message")
        encoded = self.tokenizer(
            list(texts), add_special_tokens=True, padding=True, truncation=False,
            return_offsets_mapping=True, return_tensors="pt",
        )
        sources = [SourceMetadata.from_text(text) for text in texts]
        offsets = encoded.pop("offset_mapping").tolist()
        masks = encoded["attention_mask"].bool()
        maximum = max(1, max(len(source.utf8_bytes) for source in sources))
        byte_ids = torch.zeros((len(sources), maximum), dtype=torch.long)
        byte_mask = torch.zeros_like(byte_ids, dtype=torch.bool)
        byte_to_token = torch.zeros_like(byte_ids)
        for index, source in enumerate(sources):
            size = len(source.utf8_bytes)
            mapping = align_source_bytes(source, offsets[index], masks[index].tolist())
            byte_ids[index, :size] = torch.tensor(list(source.utf8_bytes), dtype=torch.long)
            byte_mask[index, :size] = True
            byte_to_token[index, :size] = torch.tensor(mapping, dtype=torch.long)
        result = {
            "input_ids": encoded["input_ids"], "attention_mask": masks,
            "byte_ids": byte_ids, "byte_mask": byte_mask,
            "byte_to_token": byte_to_token,
            "structure_ids": torch.zeros_like(encoded["input_ids"]),
        }
        if device is not None:
            result = {key: value.to(device) for key, value in result.items()}
        result["metadata"] = sources
        return result

    def encode(self, text: str) -> EncodedText:
        batch = self.encode_batch([text])
        token_count, byte_count = int(batch["attention_mask"].sum()), len(text.encode("utf-8"))
        return EncodedText(tuple(batch["input_ids"][0, :token_count].tolist()),
                           tuple(batch["byte_ids"][0, :byte_count].tolist()),
                           tuple(batch["byte_to_token"][0, :byte_count].tolist()),
                           batch["metadata"][0])

    def save(self, directory: str | Path) -> None:
        """Save the COMPLETE official tokenizer to a directory, not one JSON."""
        directory = Path(directory)
        directory.mkdir(parents=True, exist_ok=True)
        self.tokenizer.save_pretrained(directory)
        (directory / "poste_provenance.json").write_text(json.dumps(
            {"model_id": self.model_id, "revision": self.revision}, indent=2
        ) + "\n")

    @classmethod
    def load(cls, directory: str | Path):
        directory = Path(directory)
        provenance = json.loads((directory / "poste_provenance.json").read_text())
        tokenizer = AutoTokenizer.from_pretrained(
            directory, local_files_only=True, use_fast=True, trust_remote_code=False
        )
        return cls(tokenizer, **provenance)


class EttinOTPModel(HybridOTPModel):
    def __init__(self, config: EttinConfig | None = None, *, load_pretrained: bool = True):
        # Deliberately bypass HybridOTPModel.__init__: there is no unused scratch
        # encoder/embedding. Inherit only its cached span-classifier and forward.
        nn.Module.__init__(self)
        config = config or EttinConfig()
        if load_pretrained:
            self.backbone = AutoModel.from_pretrained(
                config.model_id, revision=config.revision, attn_implementation="sdpa",
                trust_remote_code=False,
            )
        else:
            if config.hf_config is None:
                raise ValueError("Offline checkpoint construction requires stored hf_config")
            specification = dict(config.hf_config)
            model_type = specification.pop("model_type")
            hf_config = AutoConfig.for_model(model_type, **specification)
            self.backbone = AutoModel.from_config(hf_config, attn_implementation="sdpa")
        self.config = replace(config, hf_config=self.backbone.config.to_dict())
        width, byte_width = self.backbone.config.hidden_size, config.byte_width
        self.byte_embedding = nn.Embedding(256, byte_width)
        self.local = nn.ModuleList(nn.Sequential(
            nn.Conv1d(byte_width, byte_width, 5, padding=2, groups=byte_width),
            nn.GELU(), nn.Conv1d(byte_width, byte_width, 1),
        ) for _ in range(2))
        self.project = nn.Linear(width, byte_width)
        self.restore = nn.Linear(2 * byte_width, byte_width)
        self.byte_norm = nn.LayerNorm(byte_width)
        self.boundaries = nn.Linear(byte_width, len(TAG_NAMES))
        self.span_hidden = nn.Sequential(nn.Linear(4 * byte_width, byte_width), nn.GELU())
        self.purpose = nn.Linear(byte_width, len(PURPOSES))
        self.status = nn.Linear(byte_width, len(STATUSES))

    def encode(self, inputs: Mapping) -> EncodedFeatures:
        ids, attention = inputs["input_ids"], inputs["attention_mask"].bool()
        byte_mask = inputs["byte_mask"].bool()
        if ids.shape[1] > self.backbone.config.max_position_embeddings:
            raise ValueError("Ettin input exceeds max positions; window without dropping text")
        if not bool(attention.any(dim=1).all()):
            raise ValueError("Use the official tokenizer, including empty-text special tokens")
        semantic = self.backbone(input_ids=ids, attention_mask=attention).last_hidden_state
        semantic = semantic * attention[:, :, None]
        projected = self.project(semantic) * attention[:, :, None]
        gather = inputs["byte_to_token"][:, :, None].expand(-1, -1, self.config.byte_width)
        aligned = projected.gather(1, gather)
        weights = byte_mask[:, None, :]
        local = self.byte_embedding(inputs["byte_ids"]).transpose(1, 2) * weights
        for block in self.local:
            local = (local + block(local)) * weights
        restored = self.byte_norm(F.gelu(self.restore(
            torch.cat((local.transpose(1, 2), aligned), dim=-1)
        ))) * byte_mask[:, :, None]
        logits = self.boundaries(restored) * byte_mask[:, :, None]
        return EncodedFeatures(logits, restored, semantic, projected, byte_mask, attention)
