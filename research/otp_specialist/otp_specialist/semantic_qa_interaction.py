"""Final-query-block source memory using the pinned ModernBERT 5.17.0 weights.

Both modes have exactly QAModel's backbone.* / pointer.* state. Source encoding
is unchanged. Memory mode adds source K/V to the final query block's EXISTING
self-attention, then uses its existing output projection, residual and MLP.
The source and query retain independent zero-based token positions (including
every Unicode BPE piece); no token concatenation, offset remapping or gold input.

For the seven-layer Ettin, H6 is the state BEFORE layer index6. Source memory
is Wqkv(attn_norm(H6)), with the source's original rotary positions. Its live
gradient reaches the source prefix; no detach/cache across optimizer updates.
The source H7 is still the ordinary complete encoder output. This implementation
recomputes that one source QKV projection, not the source encoder. Query final
states are source-dependent and cannot be cached globally. Added parameters:0;
additional attention work is O(B * heads * query_length * source_length), with
an extra O(B * source_length * d^2) projection. This is not equal-FLOP training.
"""
from __future__ import annotations

from dataclasses import dataclass

import torch
from torch import nn
from transformers import AutoConfig, AutoModel
from transformers.masking_utils import create_bidirectional_mask, create_bidirectional_sliding_window_mask
from transformers.modeling_utils import ALL_ATTENTION_FUNCTIONS
from transformers.models.modernbert.modeling_modernbert import apply_rotary_pos_emb, eager_attention_forward

from .semantic_span_pointer import SemanticSpanPointer


MODEL_KIND = "semantic_qa_interaction_v1"


@dataclass(frozen=True)
class EncodedPair:
    source_final: torch.Tensor
    query_final: torch.Tensor
    source_penultimate: torch.Tensor


def _check_mask(mask, shape, device):
    if mask.shape != shape or mask.dtype != torch.bool or mask.device != device:
        raise ValueError("Expected matching bool attention mask on the input device")


def _setup(backbone, ids, mask):
    """Same embedding/mask/RoPE operations as the pinned native forward."""
    hidden = backbone.embeddings(input_ids=ids)
    arguments = {"config": backbone.config, "inputs_embeds": hidden, "attention_mask": mask}
    masks = {"full_attention": create_bidirectional_mask(**arguments),
             "sliding_attention": create_bidirectional_sliding_window_mask(**arguments)}
    positions = torch.arange(ids.shape[1], device=ids.device).unsqueeze(0)
    rotary = {kind: backbone.rotary_emb(hidden, positions, kind) for kind in set(backbone.config.layer_types)}
    return hidden, masks, rotary


def _prefix(backbone, ids, mask):
    hidden, masks, rotary = _setup(backbone, ids, mask)
    for layer in backbone.layers[:-1]:
        hidden = layer(hidden, attention_mask=masks[layer.attention_type],
                       position_embeddings=rotary[layer.attention_type])
    return hidden, masks, rotary


def _qkv(attention, hidden, rotary):
    shape = hidden.shape[:-1]
    q, k, v = attention.Wqkv(hidden).view(*shape, 3, -1, attention.head_dim).unbind(dim=-3)
    q, k, v = q.transpose(1, 2), k.transpose(1, 2), v.transpose(1, 2)
    q, k = apply_rotary_pos_emb(q, k, *rotary, unsqueeze_dim=1)
    return q, k, v


def memory_query_layer(layer, query_hidden, source_hidden, query_mask, source_memory_mask,
                       query_rotary, source_rotary, native_query_mask):
    """Use ONLY supplied hidden states and masks, never answers or source labels.

    An empty/all-masked MEMORY is legal and dispatches the native query layer
    exactly. A real query requires an active token; full encoder inputs are
    validated by encode_pair. Source padding is cleared before projection.
    """
    if layer.attn.config._attn_implementation != "sdpa" or layer.attn.attention_dropout != 0:
        raise ValueError("Memory attention requires SDPA with attention_dropout=0")
    if (query_hidden.ndim != 3 or source_hidden.ndim != 3
            or query_hidden.shape[0] != source_hidden.shape[0]
            or query_hidden.shape[-1] != source_hidden.shape[-1]
            or query_hidden.device != source_hidden.device or query_hidden.dtype != source_hidden.dtype):
        raise ValueError("Source and query states must share batch/width/device/dtype")
    _check_mask(query_mask, query_hidden.shape[:2], query_hidden.device)
    _check_mask(source_memory_mask, source_hidden.shape[:2], source_hidden.device)
    if not query_mask.numel() or not bool(query_mask.any(-1).all()):
        raise ValueError("Each query must have an active token")
    source = source_hidden.masked_fill(~source_memory_mask[..., None], 0)
    if (not bool(torch.isfinite(source).all())
            or not bool(torch.isfinite(query_hidden.masked_fill(~query_mask[..., None], 0)).all())):
        raise ValueError("Nonfinite active interaction states")
    if not bool(source_memory_mask.any()):
        return layer(query_hidden, attention_mask=native_query_mask, position_embeddings=query_rotary)
    if layer.attention_type != "full_attention" or layer.attn.sliding_window is not None:
        raise ValueError("Source memory requires the actual final global-attention layer")
    attention = layer.attn
    # Mask NaN padding before normalization; padding states never serve as keys.
    query = query_hidden.masked_fill(~query_mask[..., None], 0)
    q, query_k, query_v = _qkv(attention, layer.attn_norm(query), query_rotary)
    _, source_k, source_v = _qkv(attention, layer.attn_norm(source), source_rotary)
    key = torch.cat((query_k, source_k), dim=2)
    value = torch.cat((query_v, source_v), dim=2)
    # Query-self keys stay present, so no valid query faces an empty softmax.
    mask = torch.cat((query_mask, source_memory_mask), dim=-1)[:, None, None, :]
    interface = ALL_ATTENTION_FUNCTIONS.get_interface(attention.config._attn_implementation,
                                                     eager_attention_forward)
    attended, _ = interface(attention, q, key, value, mask, dropout=0.0,
                            scaling=attention.head_dim**-0.5, sliding_window=None,
                            deterministic=attention.deterministic_flash_attn)
    attended = attended.reshape(*query_hidden.shape[:-1], -1).contiguous()
    result = query + attention.out_drop(attention.Wo(attended))
    return result + layer.mlp(layer.mlp_norm(result))


class InteractionQAModel(nn.Module):
    def __init__(self, backbone_config, head_config, *, mode="independent"):
        super().__init__()
        if mode not in {"independent", "memory"}:
            raise ValueError("Unknown query interaction mode")
        config = dict(backbone_config)
        if config.pop("model_type") != "modernbert":
            raise ValueError("This intervention supports the pinned ModernBERT architecture only")
        self.backbone = AutoModel.from_config(AutoConfig.for_model("modernbert", **config),
                                              attn_implementation="sdpa")
        self.pointer = SemanticSpanPointer(**head_config)
        self.mode = mode
        final = self.backbone.layers[-1]
        if final.attention_type != "full_attention" or final.attn.sliding_window is not None:
            raise ValueError("Actual final layer must be global; never silently change the config")
        if (self.backbone.config.attention_dropout != 0 or
                any(isinstance(module, nn.Dropout) and module.p != 0 for module in self.backbone.modules())):
            raise ValueError("This matched intervention requires the original zero-dropout config")
        if self.pointer.input_dim != self.backbone.config.hidden_size:
            raise ValueError("Backbone and pointer widths differ")
        self.work_counts = {"pair_calls": 0, "source_rows": 0, "query_rows": 0,
                            "extra_source_qkv_padded_positions": 0,
                            "extra_attention_padded_pairs": 0, "extra_attention_active_pairs": 0}

    def encode_pair(self, inputs, source_memory_mask=None):
        source_ids, source_mask = inputs["source_ids"], inputs["source_mask"]
        query_ids, query_mask = inputs["query_ids"], inputs["query_mask"]
        for ids, mask in ((source_ids, source_mask), (query_ids, query_mask)):
            if ids.ndim != 2 or ids.dtype != torch.long or min(ids.shape) < 1:
                raise ValueError("Nonempty [batch,tokens] int64 IDs required")
            _check_mask(mask, ids.shape, ids.device)
            if not bool(mask.any(-1).all()):
                raise ValueError("Every source/query must contain an active token")
        if source_ids.shape[0] != query_ids.shape[0] or source_ids.device != query_ids.device:
            raise ValueError("Source/query batch and device must match")
        if source_memory_mask is None:
            source_memory_mask = source_mask
        _check_mask(source_memory_mask, source_mask.shape, source_mask.device)
        if bool((source_memory_mask & ~source_mask).any()):
            raise ValueError("Source memory cannot include original source padding")
        source_h6, source_masks, source_rotary = _prefix(self.backbone, source_ids, source_mask)
        layer = self.backbone.layers[-1]
        kind = layer.attention_type
        source_final = self.backbone.final_norm(layer(source_h6, attention_mask=source_masks[kind],
                                                      position_embeddings=source_rotary[kind]))
        query_h6, query_masks, query_rotary = _prefix(self.backbone, query_ids, query_mask)
        if self.mode == "independent":
            query_h7 = layer(query_h6, attention_mask=query_masks[kind], position_embeddings=query_rotary[kind])
        else:
            query_h7 = memory_query_layer(layer, query_h6, source_h6, query_mask, source_memory_mask,
                                          query_rotary[kind], source_rotary[kind], query_masks[kind])
        query_final = self.backbone.final_norm(query_h7)
        batch, length = source_ids.shape
        self.work_counts["pair_calls"] += 1
        self.work_counts["source_rows"] += batch
        self.work_counts["query_rows"] += batch
        if self.mode == "memory" and bool(source_memory_mask.any()):
            heads = self.backbone.config.num_attention_heads
            self.work_counts["extra_source_qkv_padded_positions"] += batch * length
            self.work_counts["extra_attention_padded_pairs"] += batch * heads * length * query_ids.shape[1]
            self.work_counts["extra_attention_active_pairs"] += int(
                (query_mask.sum(-1) * source_memory_mask.sum(-1)).sum()) * heads
        return EncodedPair(source_final, query_final, source_h6)

    def forward(self, inputs):
        pair = self.encode_pair(inputs)
        return self.pointer(pair.source_final, pair.query_final[:, None], inputs["source_mask"],
                            inputs["query_mask"][:, None], inputs["token_mask"], inputs["null_index"])
