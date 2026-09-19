"""Semantic-only source-span readout; a separate, unrun equality alternative.

The selected model removes the direct raw-byte classifier input while retaining
the learned byte extractor, source proposals and all original parameters.
Encoder tokens still contain values: this is not full identifier invariance.
The equality alternative is isolated and is not part of the selected model.
"""

from __future__ import annotations

from dataclasses import asdict, dataclass, replace
from pathlib import Path
import unicodedata

import torch
from torch import nn
from torch.nn import functional as F
from transformers.models.modernbert.modeling_modernbert import ModernBertAttention

from .model import EncodedFeatures
from .relational_pretrain_model import ScratchConfig, ScratchModel, ScratchTokenizer, _sha


MODEL_KIND = "relational_scratch_semantic_only_v1"
EQUALITY_MODEL_KIND = "relational_scratch_lexeme_equality_v1"


@dataclass
class SemanticFeatures(EncodedFeatures):
    semantic_byte_features: torch.Tensor


class TransferModel(ScratchModel):
    """Identical parameterization; semantic decisions bypass restored byte states."""

    def encode(self, inputs):
        features = super().encode(inputs)
        gather = inputs["byte_to_token"][:, :, None].expand(-1, -1, self.config.byte_width)
        aligned = features.projected_semantic.gather(1, gather) * features.byte_mask[:, :, None]
        return SemanticFeatures(**vars(features), semantic_byte_features=aligned)

    def classify(self, features, span_starts, span_ends, span_mask=None):
        if not isinstance(features, SemanticFeatures):
            raise ValueError("Semantic-only classifier requires its own encoded source features")
        # Reuse precisely the original left/right/mean/global pooling and decoder.
        # Only the source of the first three input slots differs.
        return super().classify(replace(features, byte_features=features.semantic_byte_features),
                                span_starts, span_ends, span_mask)


# Selected model needs no extra tokenizer features or preprocessing.
TransferTokenizer = ScratchTokenizer


def source_lexeme_ids(batch):
    """Assign every source BPE piece its intersecting whole-lexeme identity.

    Run on CPU immediately after reversible tokenization. Exact source spelling
    is used without normalization or case folding. A token spanning multiple
    lexemes fails explicitly instead of inventing an identity. Zero denotes
    punctuation, whitespace, reserved tokens or padding, never an equal entity.
    """
    starts, ends, mask = (batch[key] for key in
                         ("token_byte_starts", "token_byte_ends", "source_token_mask"))
    if starts.device.type != "cpu" or ends.device.type != "cpu" or mask.device.type != "cpu":
        raise ValueError("Construct source identities before moving tensors to the accelerator")
    if starts.ndim != 2 or starts.shape != ends.shape or starts.shape != mask.shape:
        raise ValueError("Token bounds and source mask must have matching batch/token shapes")
    identities = torch.zeros_like(starts)
    for row, source in enumerate(batch["metadata"]):
        lexemes, vocabulary = [], {}
        begin = None
        for index in range(len(source.text) + 1):
            lexical = index < len(source.text) and unicodedata.category(source.text[index])[0] in "LNM"
            if lexical and begin is None:
                begin = index
            if not lexical and begin is not None:
                value = source.text[begin:index]
                identity = vocabulary.setdefault(value, len(vocabulary) + 1)
                left, right = source.byte_span(begin, index)
                lexemes.append((left, right, identity))
                begin = None
        cursor = 0
        for token, (left, right, real) in enumerate(zip(starts[row].tolist(), ends[row].tolist(),
                                                       mask[row].tolist(), strict=True)):
            if not real:
                continue
            if not 0 <= left < right <= len(source.utf8_bytes):
                raise ValueError("Real token has invalid source byte bounds")
            while cursor < len(lexemes) and lexemes[cursor][1] <= left:
                cursor += 1
            overlapping = []
            index = cursor
            while index < len(lexemes) and lexemes[index][0] < right:
                overlapping.append(lexemes[index][2])
                index += 1
            if len(overlapping) > 1:
                raise ValueError("One source token intersects multiple whole lexemes")
            if overlapping:
                identities[row, token] = overlapping[0]
    return identities


class EqualityTokenizer(ScratchTokenizer):
    def encode_batch(self, texts, device=None):
        batch = super().encode_batch(texts)
        batch["lexeme_ids"] = source_lexeme_ids(batch)
        return {key: value.to(device=device) if isinstance(value, torch.Tensor) else value
                for key, value in batch.items()}


class EqualityAttention(ModernBertAttention):
    """Reuse the original attention tensors, adding four zero-initialized scalars."""

    def __init__(self, original):
        # No second random initialization, global monkeypatch, or wrapper prefix
        # on historical weights: every original parameter keeps its state key.
        nn.Module.__init__(self)
        for name in ("config", "layer_idx", "attention_dropout", "deterministic_flash_attn",
                     "head_dim", "sliding_window", "is_causal", "Wqkv", "Wo", "out_drop"):
            setattr(self, name, getattr(original, name))
        self.equality_scale = nn.Parameter(torch.zeros(self.config.num_attention_heads))

    def forward(self, hidden_states, position_embeddings=None, attention_mask=None,
                lexeme_equal=None, **kwargs):
        if lexeme_equal is not None:
            if lexeme_equal.shape != (hidden_states.shape[0], hidden_states.shape[1], hidden_states.shape[1]):
                raise ValueError("Source equality must have shape[batch,tokens,tokens]")
            bias = self.equality_scale[None, :, None, None].to(hidden_states.dtype) * lexeme_equal[:, None, :, :]
            if attention_mask is not None:
                if attention_mask.dtype == torch.bool:
                    # SDPA True means allowed; preserve every local/padding block.
                    attention_mask = torch.zeros_like(attention_mask, dtype=bias.dtype).masked_fill(
                        ~attention_mask, float("-inf"))
                bias = bias + attention_mask
            attention_mask = bias
        return super().forward(hidden_states, position_embeddings, attention_mask, **kwargs)


class EqualityTransferModel(ScratchModel):
    """Unrun source-incidence alternative, separate from semantic-only readout."""
    def __init__(self, config: ScratchConfig | None = None, *, equality_enabled=True):
        super().__init__(config)
        self.equality_enabled = bool(equality_enabled)
        for layer in self.backbone.layers:
            layer.attn = EqualityAttention(layer.attn)

    def encode(self, inputs):
        """Same source-copy operations as EttinOTPModel; pass incidence to attention."""
        ids, attention = inputs["input_ids"], inputs["attention_mask"].bool()
        byte_mask = inputs["byte_mask"].bool()
        if ids.shape[1] > self.backbone.config.max_position_embeddings:
            raise ValueError("Input exceeds max positions; never drop source context")
        if not bool(attention.any(dim=1).all()):
            raise ValueError("Every source requires an attended token")
        lexemes = inputs["lexeme_ids"]
        if lexemes.shape != ids.shape or lexemes.dtype != torch.long or bool((lexemes < 0).any()):
            raise ValueError("Invalid source lexeme identity tensor")
        if bool(((lexemes != 0) & ~inputs["source_token_mask"]).any()):
            raise ValueError("Reserved or padded tokens cannot carry source identity")
        equal = ((lexemes[:, :, None] == lexemes[:, None, :]) & (lexemes[:, :, None] > 0)
                 & (lexemes[:, None, :] > 0)) if self.equality_enabled else None
        semantic = self.backbone(input_ids=ids, attention_mask=attention, lexeme_equal=equal).last_hidden_state
        semantic = semantic * attention[:, :, None]
        projected = self.project(semantic) * attention[:, :, None]
        gather = inputs["byte_to_token"][:, :, None].expand(-1, -1, self.config.byte_width)
        aligned = projected.gather(1, gather)
        weights = byte_mask[:, None, :]
        local = self.byte_embedding(inputs["byte_ids"]).transpose(1, 2) * weights
        for block in self.local:
            local = (local + block(local)) * weights
        restored = self.byte_norm(F.gelu(self.restore(
            torch.cat((local.transpose(1, 2), aligned), dim=-1)))) * byte_mask[:, :, None]
        logits = self.boundaries(restored) * byte_mask[:, :, None]
        return EncodedFeatures(logits, restored, semantic, projected, byte_mask, attention)


def save_checkpoint(directory, model, tokenizer, *, metadata=None):
    directory = Path(directory)
    directory.mkdir(parents=True, exist_ok=False)
    tokenizer.save(directory / "tokenizer")
    files = {str(path.relative_to(directory)): _sha(path)
             for path in sorted((directory / "tokenizer").iterdir())}
    equality = isinstance(model, EqualityTransferModel)
    if not equality and not isinstance(model, TransferModel):
        raise ValueError("Expected an explicit transfer model variant")
    torch.save({"model_kind": EQUALITY_MODEL_KIND if equality else MODEL_KIND,
                "model_config": asdict(model.config),
                "equality_enabled": model.equality_enabled if equality else False,
                "model_state": model.state_dict(),
                "tokenizer_files": files, "metadata": metadata or {}}, directory / "best.pt")


def load_checkpoint(directory, device="cpu"):
    directory = Path(directory)
    saved = torch.load(directory / "best.pt", map_location="cpu", weights_only=True)
    if saved["model_kind"] not in (MODEL_KIND, EQUALITY_MODEL_KIND) or type(saved["equality_enabled"]) is not bool:
        raise ValueError("Not a recognized transfer checkpoint")
    equality = saved["model_kind"] == EQUALITY_MODEL_KIND
    if not equality and saved["equality_enabled"]:
        raise ValueError("Semantic-only checkpoint cannot enable equality routing")
    if set(saved["tokenizer_files"]) != {"tokenizer/tokenizer.json", "tokenizer/reserved.json"}:
        raise ValueError("Incomplete tokenizer binding")
    if any(_sha(directory / name) != digest for name, digest in saved["tokenizer_files"].items()):
        raise ValueError("Tokenizer hash changed")
    config = ScratchConfig(**saved["model_config"])
    model = (EqualityTransferModel(config, equality_enabled=saved["equality_enabled"])
             if equality else TransferModel(config))
    model.load_state_dict(saved["model_state"], strict=True)
    tokenizer = EqualityTokenizer if equality else TransferTokenizer
    return model.to(device).eval(), tokenizer.load(directory / "tokenizer"), saved
