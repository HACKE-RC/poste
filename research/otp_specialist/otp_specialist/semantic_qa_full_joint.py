"""Prospective native QA control: the WHOLE encoder sees source and question.

Pack each original source stream followed by its original question stream,
including both streams' BOS/EOS. Remove only right padding between streams.
Positions are continuous in the packed input, unlike the separately reset
positions of the final-block controls. The original local/global attention
schedule stays unchanged: no special cross-stream barrier is introduced.

Gather final states back to the original source/question grids. Source offsets
and pointer targets never move; original source BOS0 is still NULL. No new
parameters, caches, extra label inputs, context truncation or speedup claim.
Source representations are query-dependent throughout the joint encoder and
cannot be reused across questions. This control prioritizes expressive access
over cached-source inference; attention patterns/positioning both differ from
the late-block intervention and must be disclosed in comparisons.
"""
from __future__ import annotations

from dataclasses import dataclass

import torch

from .semantic_qa_bidirectional import BidirectionalQAModel
from .semantic_qa_interaction import _check_mask


MODEL_KIND = "semantic_qa_full_joint_v1"


@dataclass(frozen=True)
class PackedPair:
    input_ids: torch.Tensor
    attention_mask: torch.Tensor
    source_indices: torch.Tensor  # Original grid -> packed grid; -1 for padding.
    query_indices: torch.Tensor


@dataclass(frozen=True)
class FullJointPair:
    source_final: torch.Tensor
    query_final: torch.Tensor


def pack_pair(inputs, *, pad_id, max_length):
    """Pure ID/mask packing, with complete exact-once active-token coverage."""
    s, q = inputs["source_ids"], inputs["query_ids"]
    sm, qm = inputs["source_mask"], inputs["query_mask"]
    if type(pad_id) is not int or type(max_length) is not int or max_length < 1:
        raise ValueError("Explicit pad ID and positive packed context limit required")
    for ids, mask in ((s,sm),(q,qm)):
        if ids.ndim != 2 or ids.dtype != torch.long or min(ids.shape) < 1:
            raise ValueError("Nonempty [batch,tokens] int64 IDs required")
        _check_mask(mask,ids.shape,ids.device)
        if not bool(mask.any(-1).all()) or bool((mask[:,1:] & ~mask[:,:-1]).any()):
            raise ValueError("Source/query masks must contain active tokens followed only by right padding")
    if s.shape[0] != q.shape[0] or s.device != q.device:
        raise ValueError("Source/query batch and device must match")
    sl, ql = sm.sum(-1), qm.sum(-1)
    lengths = sl + ql
    length = int(lengths.max())
    if length > max_length:
        raise ValueError("Packed source+question exceeds context limit; never truncate")
    si = torch.arange(s.shape[1],device=s.device)[None].expand_as(s).masked_fill(~sm,-1)
    qi = (sl[:,None]+torch.arange(q.shape[1],device=q.device)[None]).masked_fill(~qm,-1)
    packed = torch.full((s.shape[0],length),pad_id,dtype=torch.long,device=s.device)
    rows = torch.arange(s.shape[0],device=s.device)[:,None]
    packed[rows.expand_as(s)[sm],si[sm]] = s[sm]
    packed[rows.expand_as(q)[qm],qi[qm]] = q[qm]
    active = torch.arange(length,device=s.device)[None] < lengths[:,None]
    return PackedPair(packed,active,si,qi)


def gather_pair(hidden, packed):
    """Differentiable gather; discarded padding contributes no hidden gradient."""
    if hidden.ndim != 3 or hidden.shape[:2] != packed.input_ids.shape:
        raise ValueError("Hidden states must match the complete packed grid")
    result = []
    for indices in (packed.source_indices,packed.query_indices):
        if indices.device != hidden.device:
            raise ValueError("Gather indices and states must share a device")
        positions = indices.clamp_min(0)[...,None].expand(-1,-1,hidden.shape[-1])
        result.append(hidden.gather(1,positions).masked_fill((indices < 0)[...,None],0))
    return FullJointPair(*result)


class FullJointQAModel(BidirectionalQAModel):
    """Same native backbone/pointer tensors, checkpoint loader and forward API."""
    def __init__(self, backbone_config, head_config):
        super().__init__(backbone_config,head_config)
        self.mode = "full_joint"
        self.work_counts = {"pair_calls":0, "joint_encoder_calls":0, "source_rows":0, "query_rows":0,
                            "packed_active_positions":0, "packed_padded_positions":0,
                            "source_active_positions":0, "query_active_positions":0}

    def encode_pair(self, inputs):
        packed = pack_pair(inputs,pad_id=self.backbone.config.pad_token_id,
                           max_length=self.backbone.config.max_position_embeddings)
        hidden = self.backbone(input_ids=packed.input_ids,attention_mask=packed.attention_mask).last_hidden_state
        if not bool(torch.isfinite(hidden.masked_fill(~packed.attention_mask[...,None],0)).all()):
            raise ValueError("Nonfinite active full-joint encoder state")
        result = gather_pair(hidden,packed)
        self.work_counts["pair_calls"] += 1
        self.work_counts["joint_encoder_calls"] += 1
        self.work_counts["source_rows"] += packed.input_ids.shape[0]
        self.work_counts["query_rows"] += packed.input_ids.shape[0]
        self.work_counts["packed_active_positions"] += int(packed.attention_mask.sum())
        self.work_counts["packed_padded_positions"] += packed.input_ids.numel()
        self.work_counts["source_active_positions"] += int(inputs["source_mask"].sum())
        self.work_counts["query_active_positions"] += int(inputs["query_mask"].sum())
        return result
