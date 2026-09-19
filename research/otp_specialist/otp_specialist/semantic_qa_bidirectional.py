"""Prospective full bidirectional FINAL block, with no new parameters.

Source/question layers0..5 remain independent. At layer6 both sides attend to
the same source+question K/V, preserving each side's separate zero-based RoPE.
This is not ordinary concatenated-input positional encoding. Source offsets,
token identities, original residual/norm/MLP and the native pointer are intact.

One question/source pair is implemented directly; nothing here caches a final
source state across questions or implements partitioned-attention optimization.
Relative to query-only memory, source-to-question attention is added. Same
parameters/exposures do not imply equal FLOPs or improved extraction quality.
"""
from __future__ import annotations

import torch
from transformers.modeling_utils import ALL_ATTENTION_FUNCTIONS
from transformers.models.modernbert.modeling_modernbert import eager_attention_forward

from .semantic_qa_interaction import EncodedPair, InteractionQAModel, _check_mask, _prefix, _qkv


MODEL_KIND = "semantic_qa_bidirectional_v1"


def bidirectional_layer(layer, source_hidden, query_hidden, source_mask, query_mask,
                        source_rotary, query_rotary):
    """Return full source/query block outputs from source-only states and masks.

    Masks mark valid tokens, not targets. Both sides must contain an active
    token. Padding is sanitized before normalization/projection and cannot
    supply keys; padded output values are unspecified and must stay masked.
    All cross-direction gradients remain live. No gold spans enter this call.
    """
    attention = layer.attn
    if (attention.config._attn_implementation != "sdpa" or attention.attention_dropout != 0
            or layer.attention_type != "full_attention" or attention.sliding_window is not None):
        raise ValueError("Bidirectional block requires global SDPA with attention_dropout=0")
    if (source_hidden.ndim != 3 or query_hidden.ndim != 3
            or source_hidden.shape[0] != query_hidden.shape[0]
            or source_hidden.shape[-1] != query_hidden.shape[-1]
            or source_hidden.dtype != query_hidden.dtype or source_hidden.device != query_hidden.device):
        raise ValueError("Source/query states must share batch, width, dtype and device")
    clean = []
    for hidden, mask in ((source_hidden, source_mask), (query_hidden, query_mask)):
        _check_mask(mask, hidden.shape[:2], hidden.device)
        if min(hidden.shape[:2]) < 1 or not bool(mask.any(-1).all()):
            raise ValueError("Each source and query requires an active token")
        safe = hidden.masked_fill(~mask[..., None], 0)
        if not bool(torch.isfinite(safe).all()):
            raise ValueError("Nonfinite active bidirectional state")
        clean.append(safe)
    source, query = clean
    sq, sk, sv = _qkv(attention, layer.attn_norm(source), source_rotary)
    qq, qk, qv = _qkv(attention, layer.attn_norm(query), query_rotary)
    queries, keys, values = [torch.cat(pair, dim=2) for pair in ((sq, qq), (sk, qk), (sv, qv))]
    allowed = torch.cat((source_mask, query_mask), dim=-1)[:, None, None, :]
    interface = ALL_ATTENTION_FUNCTIONS.get_interface(attention.config._attn_implementation,
                                                     eager_attention_forward)
    attended, _ = interface(attention, queries, keys, values, allowed, dropout=0.,
                            scaling=attention.head_dim**-.5, sliding_window=None,
                            deterministic=attention.deterministic_flash_attn)
    residual = torch.cat((source, query), dim=1)
    attended = attended.reshape_as(residual).contiguous()
    result = residual + attention.out_drop(attention.Wo(attended))
    result = result + layer.mlp(layer.mlp_norm(result))
    if not bool(torch.isfinite(result).all()):
        raise ValueError("Nonfinite bidirectional block output")
    return result[:, :source.shape[1]], result[:, source.shape[1]:]


class BidirectionalQAModel(InteractionQAModel):
    """Native backbone.* / pointer.* inventory; no pretrained loading on init."""
    def __init__(self, backbone_config, head_config):
        super().__init__(backbone_config, head_config, mode="independent")
        if len(self.backbone.layers) != 7:
            raise ValueError("Require the registered seven-layer backbone")
        self.mode = "bidirectional"
        self.head_config = dict(head_config)
        self.work_counts = {"pair_calls": 0, "source_rows": 0, "query_rows": 0,
                            "final_source_qkv_padded_positions": 0, "final_query_qkv_padded_positions": 0,
                            "joint_attention_padded_pairs": 0, "joint_attention_active_pairs": 0,
                            "cross_attention_padded_pairs": 0, "cross_attention_active_pairs": 0}

    def load_native_qa_weights(self, checkpoint):
        """Strict native final3000 import; driver must additionally bind file SHA.

        Reject architecture changes hidden by same-shaped tensors. This method
        imports no optimizer and does not admit a selected continuation final.
        """
        if (checkpoint.get("model_kind") != "semantic_qa_pointer_v1" or checkpoint.get("step") != 3000
                or checkpoint.get("null_index") != 0 or checkpoint.get("head_config") != self.head_config
                or checkpoint.get("backbone_config") != self.backbone.config.to_dict()):
            raise ValueError("Require matching native QA final3000 architecture and NULL")
        state, current = checkpoint["model_state"], self.state_dict()
        if set(state) != set(current):
            raise ValueError("Native QA tensor inventory differs")
        if any(v.shape != current[k].shape or v.dtype != current[k].dtype
               or not bool(torch.isfinite(v).all()) for k, v in state.items()):
            raise ValueError("Native QA tensor shape, dtype or finiteness differs")
        self.load_state_dict(state, strict=True)

    def forward(self, inputs):
        if bool((inputs["null_index"] != 0).any()):
            raise ValueError("Native QA NULL must remain original source BOS0")
        return super().forward(inputs)

    def encode_pair(self, inputs):
        source_ids, source_mask = inputs["source_ids"], inputs["source_mask"]
        query_ids, query_mask = inputs["query_ids"], inputs["query_mask"]
        for ids, mask in ((source_ids, source_mask), (query_ids, query_mask)):
            if ids.ndim != 2 or ids.dtype != torch.long or min(ids.shape) < 1:
                raise ValueError("Nonempty [batch,tokens] int64 IDs required")
            _check_mask(mask, ids.shape, ids.device)
            if not bool(mask.any(-1).all()):
                raise ValueError("Each source and query requires an active token")
        if source_ids.shape[0] != query_ids.shape[0] or source_ids.device != query_ids.device:
            raise ValueError("Source/query batch and device must match")
        source_h6, _, sr = _prefix(self.backbone, source_ids, source_mask)
        query_h6, _, qr = _prefix(self.backbone, query_ids, query_mask)
        layer = self.backbone.layers[-1]
        source_h7, query_h7 = bidirectional_layer(layer, source_h6, query_h6, source_mask, query_mask,
                                                 sr[layer.attention_type], qr[layer.attention_type])
        source_final, query_final = self.backbone.final_norm(source_h7), self.backbone.final_norm(query_h7)
        batch, source_length = source_ids.shape
        query_length, heads = query_ids.shape[1], self.backbone.config.num_attention_heads
        source_lengths, query_lengths = source_mask.sum(-1), query_mask.sum(-1)
        self.work_counts["pair_calls"] += 1
        self.work_counts["source_rows"] += batch
        self.work_counts["query_rows"] += batch
        self.work_counts["final_source_qkv_padded_positions"] += batch * source_length
        self.work_counts["final_query_qkv_padded_positions"] += batch * query_length
        self.work_counts["joint_attention_padded_pairs"] += batch * heads * (source_length + query_length)**2
        self.work_counts["joint_attention_active_pairs"] += heads * int(((source_lengths + query_lengths)**2).sum())
        self.work_counts["cross_attention_padded_pairs"] += 2 * batch * heads * source_length * query_length
        self.work_counts["cross_attention_active_pairs"] += 2 * heads * int((source_lengths * query_lengths).sum())
        return EncodedPair(source_final, query_final, source_h6)
