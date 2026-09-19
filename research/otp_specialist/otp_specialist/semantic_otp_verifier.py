"""Prospective OTP label ranking with the retained native-NLI verifier.

Source encoding and the exact byte boundary stack are inherited unchanged.
Eleven fixed text hypotheses use the SAME backbone. Their states are refreshed
with gradients once per training step; evaluation requires explicit refresh
after loading/moving weights. Only predicted source-byte spans enter actual
inference. Gold spans remain privileged teacher-forced training inputs.

This ranks each label by E-logsumexp(N,C); it does not relabel OTP annotations
as native NLI examples. Semantic verification is not an independent guarantee
of safe actions. Inference can be slower: head work is O(C*K*L*H*width), K=11,
despite one source encode and cached descriptors. No latency claim is made.
Query chunking bounds each call, not the aggregate training autograd graph.
The configurable cap is 128 queries; the default remains 32. Larger chunks
change batching only, but increase per-call activation storage proportionally.
Candidate indicators reuse the tokenizer's byte-owner mapping. Distinct byte
subspans inside one BPE token may share a semantic mask; copied spans stay exact.
"""

from __future__ import annotations

from contextlib import nullcontext
from dataclasses import dataclass
import hashlib
import json

import torch

from .model import EncodedFeatures, PURPOSES, STATUSES
from .pretrained import EttinConfig, EttinOTPModel
from .semantic_verifier import LABELS, SemanticVerifier


MODEL_KIND = "semantic_otp_verifier_v1"
DESCRIPTIONS = (
    "The selected code is used to sign in or verify a person's identity.",
    "The selected code is used to reset a password or recover account access.",
    "The selected code is used to approve a transaction or payment.",
    "The selected code is used to obtain a discount or promotion.",
    "The selected code identifies a record, order, case, or ticket rather than authorizing an action.",
    "The selected code has a stated purpose other than identity verification, account recovery, transaction approval, discounts, or record identification.",
    "The purpose of the selected code cannot be determined from this message.",
    "The selected code is currently valid and usable for its stated purpose.",
    "The selected code is expired, revoked, superseded, or otherwise no longer usable.",
    "The selected code is an illustration or sample rather than a live issued code.",
    "Whether the selected code is valid and usable cannot be determined from this message.",
)


@dataclass
class VerifierFeatures(EncodedFeatures):
    byte_to_token: torch.Tensor
    encoder_versions: tuple


class SemanticOTPVerifier(EttinOTPModel):
    def __init__(self, config: EttinConfig | None = None, *, verifier_config: dict | None = None,
                 load_pretrained: bool = False, query_batch_size: int = 32):
        super().__init__(config, load_pretrained=load_pretrained)
        if not 1 <= query_batch_size <= 128:
            raise ValueError("Query batch size must be between 1 and 128")
        self.verifier = SemanticVerifier(**(verifier_config or {"input_dim": self.backbone.config.hidden_size}))
        if self.verifier.input_dim != self.backbone.config.hidden_size:
            raise ValueError("Verifier input width must match the shared backbone")
        # These original random task heads have no route into the new scores.
        del self.span_hidden, self.purpose, self.status
        self.query_batch_size = query_batch_size
        self._descriptors = None
        self._work = {key: 0 for key in ("source_encoder_calls", "source_rows", "descriptor_encoder_calls",
                      "descriptor_rows", "classify_calls", "candidates", "verifier_calls",
                      "attempted_queries", "completed_queries", "padded_interaction_elements")}

    @property
    def prototype_spec(self):
        entries = [{"kind": "purpose" if i < len(PURPOSES) else "status", "label": label, "text": text}
                   for i, (label, text) in enumerate(zip(PURPOSES + STATUSES, DESCRIPTIONS, strict=True))]
        return {"entries": entries, "sha256": hashlib.sha256(json.dumps(entries, sort_keys=True).encode()).hexdigest(),
                "native_label_order": list(LABELS), "ranking": "E-logsumexp(N,C)"}

    @property
    def work_counts(self):
        return dict(self._work)

    def _encoder_versions(self):
        return tuple((name, id(p), p._version, p.device, p.dtype) for name, p in self.backbone.named_parameters())

    def clear_descriptor_cache(self):
        self._descriptors = None

    def train(self, mode=True):
        if mode != self.training:
            self.clear_descriptor_cache()
        return super().train(mode)

    def _apply(self, fn, recurse=True):
        self.clear_descriptor_cache()
        return super()._apply(fn, recurse=recurse)

    def load_state_dict(self, state_dict, strict=True, assign=False):
        self.clear_descriptor_cache()
        return super().load_state_dict(state_dict, strict=strict, assign=assign)

    def load_nli_weights(self, checkpoint):
        """Load retained NLI encoder+head; initial.pt is the no-NLI control.

        Every source-copy/boundary parameter is left unchanged. The caller owns
        checkpoint provenance and uses identical fresh byte heads across arms.
        """
        if (checkpoint.get("model_kind") != "semantic_nli_v1"
                or checkpoint.get("label_order") != list(LABELS)
                or checkpoint.get("head_config") != self.verifier.config):
            raise ValueError("Incompatible NLI checkpoint identity or verifier configuration")
        if checkpoint.get("backbone_config") != self.backbone.config.to_dict():
            raise ValueError("NLI backbone configuration differs; matching tensor shapes are insufficient")
        state = checkpoint["model_state"]
        expected = {"backbone." + k for k in self.backbone.state_dict()} | {"verifier." + k for k in self.verifier.state_dict()}
        if set(state) != expected or any(not torch.isfinite(v).all() for v in state.values()):
            raise ValueError("NLI checkpoint must contain exactly finite encoder and verifier tensors")
        current = self.state_dict()
        for key, value in state.items():
            if value.shape != current[key].shape or value.dtype != current[key].dtype:
                raise ValueError(f"NLI tensor shape/dtype differs: {key}")
        self.load_state_dict(current | state, strict=True)

    def refresh_descriptors(self, tokenizer, *, step: int | None = None):
        """One descriptor graph per optimizer step; one backward consumes it.

        Several classify chunks/batches may share it before a SINGLE backward.
        Microbatch backward calls require separate refreshes, not stale graphs.
        Evaluation refresh is explicit, detached and reusable until weights move.
        """
        if self.training and (type(step) is not int or step < 0 or not torch.is_grad_enabled()):
            raise ValueError("Training descriptor refresh needs a nonnegative step and gradients")
        if not self.training and step is not None:
            raise ValueError("Evaluation descriptor refresh has no training step")
        if self.training and self._descriptors is not None and self._descriptors["step"] == step:
            raise ValueError("Descriptors already refreshed for this training step")
        self.clear_descriptor_cache()
        encode = getattr(tokenizer, "tokenizer", tokenizer)
        tokens = encode(list(DESCRIPTIONS), add_special_tokens=True, padding=True,
                        truncation=False, return_tensors="pt")
        device = next(self.backbone.parameters()).device
        ids, mask = tokens["input_ids"].to(device), tokens["attention_mask"].to(device).bool()
        if (ids.ndim != 2 or ids.shape != mask.shape or ids.shape[0] != len(DESCRIPTIONS)
                or not mask.any(1).all() or ids.shape[1] > self.backbone.config.max_position_embeddings):
            raise ValueError("Invalid or overlength descriptor tokenization; never truncate")
        self._work["descriptor_encoder_calls"] += 1
        self._work["descriptor_rows"] += len(DESCRIPTIONS)
        with nullcontext() if self.training else torch.no_grad():
            hidden = self.backbone(input_ids=ids, attention_mask=mask).last_hidden_state
        if not torch.isfinite(hidden.masked_fill(~mask[:, :, None], 0)).all():
            raise ValueError("Nonfinite descriptor states")
        cache = {"hidden": hidden, "mask": mask, "versions": self._encoder_versions(),
                 "step": step, "consumed": False, "training": self.training}
        if self.training and hidden.requires_grad:
            def consumed(gradient):
                cache["consumed"] = True
                return gradient
            hidden.register_hook(consumed)
        self._descriptors = cache

    def encode(self, inputs):
        self._work["source_encoder_calls"] += 1
        self._work["source_rows"] += inputs["input_ids"].shape[0]
        features = super().encode(inputs)
        return VerifierFeatures(**vars(features), byte_to_token=inputs["byte_to_token"],
                                encoder_versions=self._encoder_versions())

    def classify(self, features, span_starts, span_ends, span_mask=None):
        if not isinstance(features, VerifierFeatures):
            raise ValueError("Use this model's source-encoded features")
        if (span_starts.ndim != 2 or span_starts.shape != span_ends.shape
                or span_starts.shape[0] != features.byte_mask.shape[0]
                or span_starts.dtype != torch.long or span_ends.dtype != torch.long):
            raise ValueError("Half-open byte coordinates must be matching long [batch,spans] tensors")
        mask = torch.ones_like(span_starts, dtype=torch.bool) if span_mask is None else span_mask
        if (mask.shape != span_starts.shape or mask.dtype != torch.bool
                or mask.device != features.semantic_features.device
                or span_starts.device != mask.device or span_ends.device != mask.device):
            raise ValueError("Span masks, coordinates and cached states must match")
        invalid = (span_starts < 0) | (span_ends <= span_starts) | (span_ends > features.byte_mask.sum(1)[:, None])
        if (invalid & mask).any():
            raise ValueError("Real candidate has invalid source-byte bounds")
        self._work["classify_calls"] += 1
        positions = mask.nonzero(as_tuple=False)
        count, labels = positions.shape[0], len(DESCRIPTIONS)
        self._work["candidates"] += count
        batch, slots = mask.shape
        # Empty/no-proposal documents stay present and require no query call.
        flat = features.semantic_features.sum() * 0 + features.semantic_features.new_zeros(batch * slots * labels)
        if count:
            cache = self._descriptors
            versions = self._encoder_versions()
            if (cache is None or cache["training"] != self.training or cache["versions"] != versions
                    or cache["consumed"] or features.encoder_versions != versions):
                raise ValueError("Missing/stale descriptor or source cache; refresh after step/load/move")
            byte_positions = torch.arange(features.byte_mask.shape[1], device=mask.device)
            for offset in range(0, count * labels, self.query_batch_size):
                query = torch.arange(offset, min(offset + self.query_batch_size, count * labels), device=mask.device)
                candidate, label = query // labels, query % labels
                doc, slot = positions[candidate].unbind(1)
                selected = ((byte_positions[None] >= span_starts[doc, slot, None])
                            & (byte_positions[None] < span_ends[doc, slot, None]) & features.byte_mask[doc])
                token_counts = torch.zeros((len(query), features.attention_mask.shape[1]), device=mask.device, dtype=torch.long)
                token_counts.scatter_add_(1, features.byte_to_token[doc], selected.long())
                candidate_mask = token_counts > 0
                self._work["verifier_calls"] += 1
                self._work["attempted_queries"] += len(query)
                self._work["padded_interaction_elements"] += len(query) * features.attention_mask.shape[1] * cache["mask"].shape[1]
                result = self.verifier(features.semantic_features[doc], cache["hidden"][label],
                                       features.attention_mask[doc], cache["mask"][label], candidate_mask)
                if not result.pair_valid.all() or not torch.isfinite(result.logits).all():
                    raise ValueError("Invalid NLI query; no candidate may be silently dropped")
                scores = result.logits[:, 0] - torch.logsumexp(result.logits[:, 1:], -1)
                destination = (doc * slots + slot) * labels + label
                flat = flat.index_copy(0, destination, scores)
                self._work["completed_queries"] += len(query)
        ranked = flat.reshape(batch, slots, labels)
        return {"purpose_logits": ranked[:, :, :len(PURPOSES)], "status_logits": ranked[:, :, len(PURPOSES):]}
