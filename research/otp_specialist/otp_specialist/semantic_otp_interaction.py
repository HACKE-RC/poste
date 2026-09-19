"""Retain native QA late interaction for source-only OTP span classification.

All eleven unchanged questions score every source. The source encoder runs once;
question prefixes and their QKV run once per descriptor refresh. Memory K/V run
once per encoded source, then source×question attention is chunked without any
candidate-dependent masking, truncation or caps. Chunks bound a single attention
call, not the total autograd graph. Source/query states remain live in training.

Byte heads, canonical token coverage, NULL subtraction and 7/4 CE interface are
inherited from SemanticOTPPointer. No frozen model or evaluator is modified.
"""
from __future__ import annotations

from contextlib import nullcontext
from dataclasses import dataclass

import torch
from torch import nn
from torch.nn import functional as F

from .semantic_otp_pointer import PointerFeatures, PointerTokenizer, QUESTIONS, SemanticOTPPointer
from .semantic_qa_interaction import _prefix, _qkv, ALL_ATTENTION_FUNCTIONS, eager_attention_forward

MODEL_KIND = "semantic_otp_interaction_v1"
InteractionTokenizer = PointerTokenizer


def finish_memory_queries(layer, query_hidden, query_mask, query_qkv, source_kv, source_mask,
                          *, chunk_size=32):
    """Same final layer as memory_query_layer, with projections shared exactly.

Inputs are already validated source-only prefixes/projections. Return [B,Q,H,D].
No detach: repeated indexing accumulates gradients into each shared K/V tensor.
"""
    if type(chunk_size) is not int or not 1 <= chunk_size <= 128:
        raise ValueError("Attention chunk size must be in1..128; no rows are dropped")
    attention = layer.attn
    if (attention.config._attn_implementation != "sdpa" or attention.attention_dropout != 0
            or layer.attention_type != "full_attention" or attention.sliding_window is not None):
        raise ValueError("Require the original global SDPA layer with zero dropout")
    if query_mask.dtype != torch.bool or source_mask.dtype != torch.bool:
        raise ValueError("Attention masks must be boolean")
    queries, length, width = query_hidden.shape
    batch = source_mask.shape[0]
    if (query_mask.shape != (queries, length) or not bool(query_mask.any(-1).all())
            or not bool(source_mask.any(-1).all()) or min(batch, queries, length) < 1):
        raise ValueError("Each source and question requires active tokens")
    interface = ALL_ATTENTION_FUNCTIONS.get_interface("sdpa", eager_attention_forward)
    outputs = []
    for offset in range(0, batch * queries, chunk_size):
        index = torch.arange(offset, min(offset + chunk_size, batch * queries), device=query_hidden.device)
        doc, query = index // queries, index % queries
        q, qk, qv = (value[query] for value in query_qkv)
        sk, sv = (value[doc] for value in source_kv)
        allowed = torch.cat((query_mask[query], source_mask[doc]), -1)[:, None, None]
        attended, _ = interface(attention, q, torch.cat((qk, sk), 2), torch.cat((qv, sv), 2),
            allowed, dropout=0., scaling=attention.head_dim ** -.5, sliding_window=None,
            deterministic=attention.deterministic_flash_attn)
        attended = attended.reshape(len(index), length, width).contiguous()
        residual = query_hidden[query].masked_fill(~query_mask[query, :, None], 0)
        hidden = residual + attention.out_drop(attention.Wo(attended))
        outputs.append(hidden + layer.mlp(layer.mlp_norm(hidden)))
    return torch.cat(outputs).reshape(batch, queries, length, width)


@dataclass
class InteractionFeatures(PointerFeatures):
    source_prefix: object = None
    source_rotary: object = None
    source_kv: object = None
    query_final: object = None


class SemanticOTPInteraction(SemanticOTPPointer):
    def __init__(self, config=None, *, pointer_config=None, mode="independent", query_chunk_size=32,
                 load_pretrained=False):
        if mode not in ("independent", "memory"):
            raise ValueError("Unknown QA interaction mode")
        if type(query_chunk_size) is not int or not 1 <= query_chunk_size <= 128:
            raise ValueError("Query chunk size must be in1..128")
        super().__init__(config, pointer_config=pointer_config, load_pretrained=load_pretrained)
        self._interaction_mode = mode
        self.query_chunk_size = query_chunk_size
        layer = self.backbone.layers[-1]
        if (self.backbone.config.model_type != "modernbert" or len(self.backbone.layers) != 7
                or layer.attention_type != "full_attention" or layer.attn.sliding_window is not None
                or self.backbone.config._attn_implementation != "sdpa"):
            raise ValueError("Require pinned seven-layer ModernBERT with global final SDPA layer")
        if (self.backbone.config.attention_dropout != 0 or
                any(isinstance(m, nn.Dropout) and m.p != 0 for m in self.backbone.modules())):
            raise ValueError("Matched interaction requires zero backbone dropout")
        self._work.update({key: 0 for key in ("descriptor_prefix_calls", "descriptor_prefix_positions",
            "query_qkv_projection_positions", "source_qkv_projection_positions", "query_final_rows",
            "memory_attention_chunk_calls", "memory_attention_active_pairs", "memory_attention_padded_pairs")})

    @property
    def mode(self):
        return self._interaction_mode

    @property
    def prototype_spec(self):
        return super().prototype_spec | {"interaction_mode": self.mode,
            "query_chunk_size": self.query_chunk_size, "query_prefix_cache": "layers0..5; live per training step",
            "source_memory": "normalized sourceH6 K/V; final question self-attention retained",
            "work_scope": "query_qkv counts question final-layer projections in both modes; source_qkv and memory_attention count additional memory-route work only; base source-layer work excluded"}

    def load_qa_weights(self, checkpoint):
        if checkpoint.get("model_kind") != "semantic_qa_interaction_v1" or checkpoint.get("mode") != self.mode:
            raise ValueError("Require matching-mode native QA interaction checkpoint")
        # Reuse exact configuration/state/finite checks and byte-head preservation.
        super().load_qa_weights(checkpoint | {"model_kind": "semantic_qa_pointer_v1"})

    def refresh_descriptors(self, tokenizer, *, step=None):
        if self.training and (type(step) is not int or step < 0 or not torch.is_grad_enabled()):
            raise ValueError("Training refresh needs nonnegative step with gradients")
        if not self.training and step is not None:
            raise ValueError("Evaluation refresh has no step")
        if self.training and self._descriptors is not None and self._descriptors["step"] == step:
            raise ValueError("Already refreshed this training step")
        self.clear_descriptor_cache()
        tokenize = getattr(tokenizer, "tokenizer", tokenizer)
        batch = tokenize(list(QUESTIONS), add_special_tokens=True, padding=True,
                         truncation=False, return_tensors="pt")
        device = next(self.backbone.parameters()).device
        ids, mask = batch["input_ids"].to(device), batch["attention_mask"].to(device).bool()
        if (ids.ndim != 2 or ids.shape != mask.shape or ids.shape[0] != 11 or not bool(mask.any(1).all())
                or ids.shape[1] > self.backbone.config.max_position_embeddings):
            raise ValueError("Invalid question tokens; never truncate")
        layer = self.backbone.layers[-1]
        kind = layer.attention_type
        with nullcontext() if self.training else torch.no_grad():
            prefix, masks, rotary = _prefix(self.backbone, ids, mask)
            if not bool(torch.isfinite(prefix.masked_fill(~mask[..., None], 0)).all()):
                raise ValueError("Nonfinite question prefix")
            if self.mode == "independent":
                hidden = self.backbone.final_norm(layer(prefix, attention_mask=masks[kind], position_embeddings=rotary[kind]))
                qkv = None
            else:
                hidden = None
                qkv = _qkv(layer.attn, layer.attn_norm(prefix.masked_fill(~mask[..., None], 0)), rotary[kind])
        cache = {"hidden": hidden, "prefix": prefix, "qkv": qkv, "mask": mask, "versions": self._versions(),
                 "step": step, "training": self.training, "consumed": False}
        if self.training and prefix.requires_grad:
            prefix.register_hook(lambda gradient: self._mark_consumed(cache, gradient))
        self._descriptors = cache
        self._work["descriptor_encoder_calls"] += 1
        self._work["descriptor_rows"] += 11
        self._work["descriptor_prefix_calls"] += 1
        self._work["descriptor_prefix_positions"] += ids.numel()
        self._work["query_qkv_projection_positions"] += ids.numel()
        if self.mode == "independent":
            self._work["query_final_rows"] += 11

    def encode(self, inputs):
        required = ("source_content_byte_offsets", "source_endpoint_mask", "byte_character_boundaries",
                    "nonwhitespace_prefix", "uncovered_nonwhitespace_prefix")
        if any(key not in inputs for key in required):
            raise ValueError("Use PointerTokenizer: full source offsets are required")
        ids, attention = inputs["input_ids"], inputs["attention_mask"].bool()
        byte_mask = inputs["byte_mask"].bool()
        if ids.ndim != 2 or ids.shape[1] > self.backbone.config.max_position_embeddings or not attention.any(1).all():
            raise ValueError("Require whole source within encoder positions and original special tokens")
        prefix, masks, rotary = _prefix(self.backbone, ids, attention)
        layer = self.backbone.layers[-1]
        semantic = self.backbone.final_norm(layer(prefix, attention_mask=masks[layer.attention_type],
                                                  position_embeddings=rotary[layer.attention_type]))
        # Exact inherited source-to-byte operations; no second source encode.
        semantic = semantic * attention[:, :, None]
        projected = self.project(semantic) * attention[:, :, None]
        gather = inputs["byte_to_token"][:, :, None].expand(-1, -1, self.config.byte_width)
        aligned = projected.gather(1, gather)
        weights = byte_mask[:, None, :]
        local = self.byte_embedding(inputs["byte_ids"]).transpose(1, 2) * weights
        for block in self.local:
            local = (local + block(local)) * weights
        restored = self.byte_norm(F.gelu(self.restore(torch.cat((local.transpose(1, 2), aligned), -1)))) * byte_mask[:, :, None]
        logits = self.boundaries(restored) * byte_mask[:, :, None]
        result = InteractionFeatures(logits, restored, semantic, projected, byte_mask, attention,
            content_bytes=inputs[required[0]], endpoint_mask=inputs[required[1]], char_boundaries=inputs[required[2]],
            nonwhite_prefix=inputs[required[3]], uncovered_prefix=inputs[required[4]],
            encoder_versions=self._versions(), training_mode=self.training,
            source_prefix=prefix, source_rotary=rotary[layer.attention_type])
        if self.training and semantic.requires_grad:
            semantic.register_hook(lambda gradient: self._mark_consumed(result, gradient))
        if self.training and prefix.requires_grad:
            prefix.register_hook(lambda gradient: self._mark_consumed(result, gradient))
        self._work["source_encoder_calls"] += 1
        self._work["source_rows"] += ids.shape[0]
        return result

    def _scores(self, features):
        if not isinstance(features, InteractionFeatures):
            raise ValueError("Use interaction model source features")
        cache, versions = self._descriptors, self._versions()
        if (cache is None or cache["versions"] != versions or cache["training"] != self.training or cache["consumed"]
                or features.encoder_versions != versions or features.training_mode != self.training or features.consumed):
            raise ValueError("Missing/stale/consumed source or descriptor cache; refresh and re-encode")
        all_versions = self._versions(include_pointer=True)
        if features.scores is not None:
            if features.score_versions != all_versions or features.query_cache is not cache:
                raise ValueError("Stale pointer output; re-encode source after updates/refresh")
            return features.scores
        if self.mode == "independent":
            return super()._scores(features)
        batch, length = features.attention_mask.shape
        layer = self.backbone.layers[-1]
        clean = features.source_prefix.masked_fill(~features.attention_mask[..., None], 0)
        if not bool(torch.isfinite(clean).all()):
            raise ValueError("Nonfinite source memory")
        _, key, value = _qkv(layer.attn, layer.attn_norm(clean), features.source_rotary)
        features.source_kv = key, value
        query = finish_memory_queries(layer, cache["prefix"], cache["mask"], cache["qkv"],
            features.source_kv, features.attention_mask, chunk_size=self.query_chunk_size)
        query = self.backbone.final_norm(query)
        features.query_final = query
        self._work["source_qkv_projection_positions"] += batch * length
        self._work["query_final_rows"] += batch * 11
        self._work["memory_attention_chunk_calls"] += (batch * 11 + self.query_chunk_size - 1) // self.query_chunk_size
        heads, qlength = self.backbone.config.num_attention_heads, cache["mask"].shape[1]
        self._work["memory_attention_padded_pairs"] += batch * 11 * heads * qlength * length
        self._work["memory_attention_active_pairs"] += int(features.attention_mask.sum() * cache["mask"].sum()) * heads
        self._work["pointer_calls"] += 1
        self._work["attempted_queries"] += batch * 11
        scores = self.pointer(features.semantic_features, query, features.attention_mask,
            cache["mask"][None].expand(batch, -1, -1), features.endpoint_mask,
            torch.zeros(batch, dtype=torch.long, device=query.device))
        if not bool(scores.pair_valid.all()):
            raise ValueError("Invalid pointer question; no row may be dropped")
        features.scores, features.score_versions, features.query_cache = scores, all_versions, cache
        if self.training and scores.start.requires_grad:
            scores.start.register_hook(lambda gradient: self._mark_consumed(features, gradient))
        self._work["scored_source_rows"] += batch
        self._work["completed_queries"] += batch * 11
        self._work["padded_source_question_positions"] += batch * 11 * length
        return scores
