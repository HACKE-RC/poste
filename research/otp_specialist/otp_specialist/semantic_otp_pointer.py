"""Retained QA occurrence pointer over independently encoded source/questions.

Eleven fixed questions share the source encoder. The retained head scores all
source tokens once per feature batch; source-byte proposals gather paired
endpoints minus source BOS NULL. No candidate count, literal or role filter is
used. Raw bytes/boundary decoding are unchanged. Subtoken proposals use covering
semantic token intervals, reported separately, without changing copied bytes.

Source-only content offsets trim only token-edge Unicode whitespace, matching
semantic_qa_data v2. Full overlapping Unicode-piece groups define endpoints;
historical byte_to_token FIRST owners remain exclusive to the byte feature path.
Whitespace-only predictions retain neutral zero logits; training rejects them.
Non-whitespace coverage gaps and invalid UTF8 endpoints are explicit failures.

Head work is O(B*L*d + B*11*H*d + B*11*L*d); endpoint lookup adds O(C*L),
and output gathering O(C*11). No CPU latency or transfer claim follows. Raw
query states cache across inference; training refreshes once per optimizer step
with gradients and requires one shared backward. No native QA labels are
invented from OTP labels: the eleven scores enter ordinary purpose/status CE.
"""
from __future__ import annotations

from contextlib import nullcontext
from dataclasses import dataclass
import hashlib
import json

import torch

from .model import EncodedFeatures, PURPOSES, STATUSES
from .pretrained import EttinConfig, EttinOTPModel, EttinTokenizer
from .semantic_qa_data import content_offsets
from .semantic_span_pointer import SemanticSpanPointer
from .source_alignment import align_source_bytes
from .tokenization import SourceMetadata


MODEL_KIND = "semantic_otp_pointer_v1"
QUESTIONS = (
    "Which code is used to sign in or verify a person's identity?",
    "Which code is used to reset a password or recover account access?",
    "Which code is used to approve a transaction or payment?",
    "Which code is used to obtain a discount or promotion?",
    "Which code identifies a record, order, case, or ticket rather than authorizing an action?",
    "Which code has a stated purpose other than identity verification, account recovery, transaction approval, discounts, or record identification?",
    "Which code has a purpose that cannot be determined from this message?",
    "Which code is currently valid and usable for its stated purpose?",
    "Which code is expired, revoked, superseded, or otherwise no longer usable?",
    "Which code is an illustration or sample rather than a live issued code?",
    "Which code has a validity status that cannot be determined from this message?",
)


class PointerTokenizer(EttinTokenizer):
    """Same pinned tokenizer/window interface, retaining source-only offsets."""
    def encode_batch(self, texts, device=None):
        if not texts:
            raise ValueError("encode_batch requires at least one message")
        encoded = self.tokenizer(list(texts), add_special_tokens=True, padding=True,
            truncation=False, return_offsets_mapping=True, return_special_tokens_mask=True, return_tensors="pt")
        sources = [SourceMetadata.from_text(text) for text in texts]
        raw = encoded["offset_mapping"].tolist()
        attention = encoded["attention_mask"].bool()
        specials = encoded["special_tokens_mask"].bool()
        if not bool((attention[:, 0] & specials[:, 0]).all()) or any(r[0] != [0, 0] for r in raw):
            raise ValueError("Pointer NULL requires original active source BOS at index zero")
        batch, length = attention.shape
        maximum = max(1, max(len(s.utf8_bytes) for s in sources))
        byte_ids = torch.zeros(batch, maximum, dtype=torch.long)
        byte_mask = torch.zeros_like(byte_ids, dtype=torch.bool)
        byte_to_token = torch.zeros_like(byte_ids)
        char_bounds = torch.zeros(batch, maximum+1, dtype=torch.bool)
        nonwhite = torch.zeros_like(byte_mask)
        covered = torch.zeros_like(byte_mask)
        content = torch.zeros(batch, length, 2, dtype=torch.long)
        content_bytes = torch.zeros_like(content)
        endpoints = torch.zeros_like(attention)
        for i, source in enumerate(sources):
            size = len(source.utf8_bytes)
            mapping = align_source_bytes(source, raw[i], attention[i].tolist())
            byte_ids[i, :size] = torch.tensor(list(source.utf8_bytes), dtype=torch.long)
            byte_mask[i, :size] = True
            byte_to_token[i, :size] = torch.tensor(mapping, dtype=torch.long)
            char_bounds[i, list(source.char_to_byte)] = True
            bounds = content_offsets(source.text, raw[i])
            content[i] = torch.tensor(bounds)
            for j, (start, end) in enumerate(bounds):
                a, b = source.char_to_byte[start], source.char_to_byte[end]
                content_bytes[i, j] = torch.tensor([a, b])
                if attention[i, j] and not specials[i, j] and start < end:
                    endpoints[i, j] = True
                    covered[i, a:b] = True
            for j, char in enumerate(source.text):
                if not char.isspace():
                    nonwhite[i, source.char_to_byte[j]:source.char_to_byte[j+1]] = True
        zero = torch.zeros(batch, 1, dtype=torch.long)
        result = {"input_ids": encoded["input_ids"], "attention_mask": attention,
            "byte_ids": byte_ids, "byte_mask": byte_mask, "byte_to_token": byte_to_token,
            "structure_ids": torch.zeros_like(encoded["input_ids"]),
            "source_token_offsets": encoded["offset_mapping"], "source_content_offsets": content,
            "source_content_byte_offsets": content_bytes, "source_endpoint_mask": endpoints,
            "byte_character_boundaries": char_bounds,
            "nonwhitespace_prefix": torch.cat((zero, nonwhite.long().cumsum(1)), 1),
            "uncovered_nonwhitespace_prefix": torch.cat((zero, (nonwhite & ~covered).long().cumsum(1)), 1)}
        if device is not None:
            result = {key: value.to(device) for key, value in result.items()}
        return result | {"metadata": sources}


@dataclass
class PointerFeatures(EncodedFeatures):
    content_bytes: torch.Tensor
    endpoint_mask: torch.Tensor
    char_boundaries: torch.Tensor
    nonwhite_prefix: torch.Tensor
    uncovered_prefix: torch.Tensor
    encoder_versions: tuple
    training_mode: bool
    consumed: bool = False
    scores: object = None
    score_versions: tuple | None = None
    query_cache: object = None


class SemanticOTPPointer(EttinOTPModel):
    def __init__(self, config: EttinConfig | None = None, *, pointer_config=None, load_pretrained=False):
        super().__init__(config, load_pretrained=load_pretrained)
        self.pointer = SemanticSpanPointer(**(pointer_config or {"input_dim": self.backbone.config.hidden_size}))
        if self.pointer.input_dim != self.backbone.config.hidden_size:
            raise ValueError("Pointer and shared backbone widths differ")
        del self.span_hidden, self.purpose, self.status
        self._descriptors = None
        self._work = {key: 0 for key in ("source_encoder_calls", "source_rows", "descriptor_encoder_calls",
            "descriptor_rows", "classify_calls", "candidates", "pointer_calls", "scored_source_rows",
            "attempted_queries", "completed_queries", "gathered_candidate_scores", "neutral_candidate_scores",
            "exact_candidates", "nonexact_covering_candidates", "whitespace_unrepresentable",
            "coverage_failures", "padded_source_question_positions")}

    @property
    def prototype_spec(self):
        entries = [{"kind": "purpose" if i < 7 else "status", "label": label, "text": text}
            for i, (label, text) in enumerate(zip(PURPOSES + STATUSES, QUESTIONS, strict=True))]
        return {"entries": entries, "sha256": hashlib.sha256(json.dumps(entries, sort_keys=True).encode()).hexdigest(),
                "ranking": "paired_start_plus_end_minus_source_BOS_NULL",
                "endpoint_policy": "v2_source_content_offsets_full_overlapping_group; nonexact_covering_tokens_counted"}

    @property
    def work_counts(self):
        return dict(self._work)

    @property
    def pointer_config(self):
        return {"input_dim": self.pointer.input_dim, "width": self.pointer.width}

    def _versions(self, include_pointer=False):
        modules = (("backbone", self.backbone), ("pointer", self.pointer)) if include_pointer else (("backbone", self.backbone),)
        return tuple((prefix, name, id(p), p._version, p.device, p.dtype)
            for prefix, module in modules for name, p in module.named_parameters())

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

    def load_qa_weights(self, checkpoint):
        if (checkpoint.get("model_kind") != "semantic_qa_pointer_v1"
                or checkpoint.get("head_config") != self.pointer_config or checkpoint.get("null_index") != 0
                or checkpoint.get("backbone_config") != self.backbone.config.to_dict()):
            raise ValueError("QA checkpoint kind, head/backbone configuration or NULL differs")
        state, current = checkpoint["model_state"], self.state_dict()
        expected = {k for k in current if k.startswith(("backbone.", "pointer."))}
        if set(state) != expected or any(not torch.isfinite(v).all() for v in state.values()):
            raise ValueError("QA checkpoint requires exactly finite encoder/pointer tensors")
        if any(v.shape != current[k].shape or v.dtype != current[k].dtype for k, v in state.items()):
            raise ValueError("QA checkpoint tensor shape/dtype differs")
        self.load_state_dict(current | state, strict=True)

    def refresh_descriptors(self, tokenizer, *, step=None):
        if self.training and (type(step) is not int or step < 0 or not torch.is_grad_enabled()):
            raise ValueError("Training refresh needs a nonnegative step with gradients")
        if not self.training and step is not None:
            raise ValueError("Evaluation refresh has no step")
        if self.training and self._descriptors is not None and self._descriptors["step"] == step:
            raise ValueError("Already refreshed this training step")
        self.clear_descriptor_cache()
        tokenize = getattr(tokenizer, "tokenizer", tokenizer)
        encoded = tokenize(list(QUESTIONS), add_special_tokens=True, padding=True, truncation=False, return_tensors="pt")
        device = next(self.backbone.parameters()).device
        ids, mask = encoded["input_ids"].to(device), encoded["attention_mask"].to(device).bool()
        if (ids.ndim != 2 or ids.shape != mask.shape or ids.shape[0] != 11 or not mask.any(1).all()
                or ids.shape[1] > self.backbone.config.max_position_embeddings):
            raise ValueError("Invalid/overlength question tokens; never truncate")
        self._work["descriptor_encoder_calls"] += 1
        self._work["descriptor_rows"] += 11
        with nullcontext() if self.training else torch.no_grad():
            hidden = self.backbone(input_ids=ids, attention_mask=mask).last_hidden_state
        if not torch.isfinite(hidden.masked_fill(~mask[:, :, None], 0)).all():
            raise ValueError("Nonfinite question states")
        cache = {"hidden": hidden, "mask": mask, "versions": self._versions(), "step": step,
                 "training": self.training, "consumed": False}
        if self.training and hidden.requires_grad:
            hidden.register_hook(lambda gradient: self._mark_consumed(cache, gradient))
        self._descriptors = cache

    @staticmethod
    def _mark_consumed(cache, gradient):
        if isinstance(cache, dict):
            cache["consumed"] = True
        else:
            cache.consumed = True
        return gradient

    def encode(self, inputs):
        required = ("source_content_byte_offsets", "source_endpoint_mask", "byte_character_boundaries",
                    "nonwhitespace_prefix", "uncovered_nonwhitespace_prefix")
        if any(key not in inputs for key in required):
            raise ValueError("Use PointerTokenizer: full source offsets are required")
        self._work["source_encoder_calls"] += 1
        self._work["source_rows"] += inputs["input_ids"].shape[0]
        base = super().encode(inputs)
        result = PointerFeatures(**vars(base), content_bytes=inputs[required[0]], endpoint_mask=inputs[required[1]],
            char_boundaries=inputs[required[2]], nonwhite_prefix=inputs[required[3]], uncovered_prefix=inputs[required[4]],
            encoder_versions=self._versions(), training_mode=self.training)
        if self.training and result.semantic_features.requires_grad:
            result.semantic_features.register_hook(lambda gradient: self._mark_consumed(result, gradient))
        return result

    def _scores(self, features):
        cache, versions = self._descriptors, self._versions()
        if (cache is None or cache["versions"] != versions or cache["training"] != self.training or cache["consumed"]
                or features.encoder_versions != versions or features.training_mode != self.training or features.consumed):
            raise ValueError("Missing/stale/consumed source or descriptor cache; refresh and re-encode")
        all_versions = self._versions(include_pointer=True)
        if features.scores is not None:
            if features.score_versions != all_versions or features.query_cache is not cache:
                raise ValueError("Stale pointer output; re-encode source after updates/refresh")
            return features.scores
        batch, length = features.attention_mask.shape
        self._work["pointer_calls"] += 1
        self._work["attempted_queries"] += batch * 11
        result = self.pointer(features.semantic_features, cache["hidden"][None].expand(batch, -1, -1, -1),
            features.attention_mask, cache["mask"][None].expand(batch, -1, -1), features.endpoint_mask,
            torch.zeros(batch, dtype=torch.long, device=features.attention_mask.device))
        if not result.pair_valid.all():
            raise ValueError("Invalid pointer query; no row may be dropped")
        features.scores, features.score_versions, features.query_cache = result, all_versions, cache
        if self.training and result.start.requires_grad:
            result.start.register_hook(lambda gradient: self._mark_consumed(features, gradient))
        self._work["scored_source_rows"] += batch
        self._work["completed_queries"] += batch * 11
        self._work["padded_source_question_positions"] += batch * 11 * length
        return result

    def classify(self, features, span_starts, span_ends, span_mask=None):
        if not isinstance(features, PointerFeatures):
            raise ValueError("Use this model's encoded features")
        mask = torch.ones_like(span_starts, dtype=torch.bool) if span_mask is None else span_mask
        if (span_starts.ndim != 2 or span_starts.shape != span_ends.shape or mask.shape != span_starts.shape
                or span_starts.shape[0] != features.byte_mask.shape[0] or mask.dtype != torch.bool
                or span_starts.dtype != torch.long or span_ends.dtype != torch.long
                or any(t.device != features.semantic_features.device for t in (span_starts, span_ends, mask))):
            raise ValueError("Matching source-byte long coordinates and bool mask required")
        invalid = (span_starts < 0) | (span_ends <= span_starts) | (span_ends > features.byte_mask.sum(1)[:, None])
        if (invalid & mask).any():
            raise ValueError("Invalid source-byte candidate")
        self._work["classify_calls"] += 1
        positions = mask.nonzero(as_tuple=False)
        self._work["candidates"] += len(positions)
        batch, slots = mask.shape
        ranked = features.semantic_features.new_zeros(batch * slots, 11)
        doc, slot = positions.unbind(1)
        starts, ends = span_starts[doc, slot], span_ends[doc, slot]
        if not (features.char_boundaries[doc, starts] & features.char_boundaries[doc, ends]).all():
            raise ValueError("Candidate splits a UTF8 character")
        gaps = features.uncovered_prefix[doc, ends] - features.uncovered_prefix[doc, starts]
        if (gaps > 0).any():
            self._work["coverage_failures"] += int((gaps > 0).sum())
            raise ValueError("Non-whitespace source bytes lack semantic token coverage")
        whitespace = features.nonwhite_prefix[doc, ends] == features.nonwhite_prefix[doc, starts]
        self._work["whitespace_unrepresentable"] += int(whitespace.sum())
        if self.training and whitespace.any():
            raise ValueError("Gold training candidates require non-whitespace semantic coverage")
        self._work["neutral_candidate_scores"] += int(whitespace.sum()) * 11
        doc, slot, starts, ends = (x[~whitespace] for x in (doc, slot, starts, ends))
        scores = self._scores(features)  # All eleven queries once, even for no proposals.
        if len(doc):
            bounds = features.content_bytes[doc]
            overlap = ((bounds[:, :, 0] < ends[:, None]) & (bounds[:, :, 1] > starts[:, None])
                       & features.endpoint_mask[doc])
            if not overlap.any(1).all():
                self._work["coverage_failures"] += int((~overlap.any(1)).sum())
                raise ValueError("Candidate has no content-token endpoint")
            indices = torch.arange(overlap.shape[1], device=mask.device)[None]
            first = indices.masked_fill(~overlap, overlap.shape[1]).min(1).values
            last = indices.masked_fill(~overlap, -1).max(1).values
            exact = (bounds[torch.arange(len(doc), device=mask.device), first, 0] == starts) & (
                     bounds[torch.arange(len(doc), device=mask.device), last, 1] == ends)
            self._work["exact_candidates"] += int(exact.sum())
            self._work["nonexact_covering_candidates"] += int((~exact).sum())
            labels = torch.arange(11, device=mask.device)[None]
            values = scores.start[doc[:, None], labels, first[:, None]] + scores.end[doc[:, None], labels, last[:, None]] - scores.null[doc]
            if not torch.isfinite(values).all():
                raise ValueError("Nonfinite candidate pointer score")
            ranked = ranked.to(values.dtype).index_copy(0, doc * slots + slot, values)
            self._work["gathered_candidate_scores"] += len(doc) * 11
        ranked = ranked.reshape(batch, slots, 11)
        return {"purpose_logits": ranked[:, :, :7], "status_logits": ranked[:, :, 7:]}
