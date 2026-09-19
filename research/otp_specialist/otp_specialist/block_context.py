"""Independent source-block encoding with the original source grid and heads.

This prototype changes encoder context, not the tokenizer or source-copy policy.
Newlines always cut; .!?; cut only before whitespace/end. Colons and embedded
URL/literal punctuation do not cut. Cuts within a BPE token move past that
token. Long intervals cap at token boundaries without splitting Unicode groups.
No gold spans, relation labels, or named-request assumptions define the blocks.

With identical IDs, positions, padding and a deterministic encoder, a block's
semantic states depend only on that block (tested with a dummy encoder here).
This is NOT invariance of the complete model: raw-byte convolutions
still cross nearby boundaries, and graph heads compare blocks. Block order is
retained as metadata, not injected into hidden states; existing PairGrid heads
therefore cannot use ordinal order to interpret "former/latter". Punctuation
can split semantic scopes or keep unrelated text together. This does not make
the explicit-REF binding architecture complete for alias-free OTP messages.
"""
from __future__ import annotations

from bisect import bisect_left, bisect_right

import torch
from torch.nn import functional as F

from .joint_graph_model import JointGraphModel
from .model import EncodedFeatures


DELIMITERS = frozenset("\n\r.!?;")


def add_block_context(batch, *, bos_token_id, eos_token_id, pad_token_id, max_block_tokens=128):
    """Add a CPU-prepared partition to an existing, unmodified full-source batch.

    ``max_block_tokens`` includes two original special tokens per block. Every
    original active token, including byte-overlap pieces with no assigned byte,
    is scattered exactly once. Extra block BOS/EOS states are discarded. The
    original first BOS and final EOS use first/last block states respectively.
    Inputs are right-padded single sequences with one BOS and one EOS, as in
    the pinned Ettin tokenizer. Nonconforming formats fail rather than repair.
    """
    if type(max_block_tokens) is not int or max_block_tokens < 3:
        raise ValueError("A block requires BOS, at least one token slot, and EOS")
    if any(type(x) is not int or x < 0 for x in (bos_token_id,eos_token_id,pad_token_id)):
        raise ValueError("Explicit tokenizer special token IDs are required")
    ids, attention = batch['input_ids'], batch['attention_mask'].bool()
    if ids.device.type != 'cpu' or attention.device.type != 'cpu':
        raise ValueError("Prepare block indices once on CPU before device transfer")
    if ids.ndim != 2 or ids.shape != attention.shape or len(batch['metadata']) != len(ids):
        raise ValueError("Full-source batch dimensions disagree")
    full_length = ids.shape[1]
    token_blocks = torch.full_like(ids,-1)
    token_positions = torch.full_like(ids,-1)
    rows, destinations, info = [], [], []
    capacity = max_block_tokens - 2
    for doc, source in enumerate(batch['metadata']):
        count = int(attention[doc].sum())
        if count < 2 or not attention[doc,:count].all() or attention[doc,count:].any():
            raise ValueError("Blocks require right-padded BOS/source/EOS sequences")
        original = ids[doc,:count].tolist()
        if original[0] != bos_token_id or original[-1] != eos_token_id:
            raise ValueError("Original BOS/EOS tokens disagree with the tokenizer")
        size = len(source.utf8_bytes)
        if int(batch['byte_mask'][doc].sum()) != size:
            raise ValueError("Source bytes and original byte mask disagree")
        mapping = batch['byte_to_token'][doc,:size].tolist()
        if any(type(t) is not int or not 0 <= t < count for t in mapping):
            raise ValueError("Original byte mapping leaves active tokens")
        if any(left > right for left,right in zip(mapping,mapping[1:])):
            raise ValueError("Block cuts require a monotone original byte mapping")
        # A transition jumps past ALL unmapped overlapping pieces, retaining
        # them in the previous block. Never infer token count from byte owners.
        cuts = {count-1}
        for char, symbol in enumerate(source.text):
            if symbol in DELIMITERS and (symbol in '\n\r' or char+1 == len(source.text)
                                         or source.text[char+1].isspace()):
                end = source.char_to_byte[char+1]
                following = bisect_right(mapping, mapping[end-1])
                cut = mapping[following] if following < size else count-1
                if 1 < cut < count-1:
                    cuts.add(cut)
        # Also keep all overlapping tokens for one source character together
        # at forced caps. Byte ownership transitions identify safe cut points.
        safe_cuts = sorted(set(mapping) | {count-1})
        ranges, start = [], 1
        for cut in sorted(cuts):
            while cut-start > capacity:
                end = safe_cuts[bisect_right(safe_cuts,start+capacity)-1]
                if end <= start:
                    raise ValueError("Indivisible source-token group exceeds block capacity")
                ranges.append((start,end))
                start = end
            if start < cut:
                ranges.append((start,cut))
                start = cut
        if not ranges:  # Empty or whitespace-only sources still have specials.
            ranges = [(1,count-1)]
        for ordinal,(start,end) in enumerate(ranges):
            row = [bos_token_id,*original[start:end],eos_token_id]
            target = [-1,*range(start,end),-1]
            if ordinal == 0: target[0] = 0
            if ordinal == len(ranges)-1: target[-1] = count-1
            for local, token in enumerate(target):
                if token >= 0:
                    token_blocks[doc,token], token_positions[doc,token] = ordinal, local
            rows.append(row)
            destinations.append([doc*full_length+t if t >= 0 else -1 for t in target])
            info.append({'document_index':doc,'block_ordinal':ordinal,
                         'token_start':start,'token_end':end,
                         'byte_start':0 if ordinal == 0 else bisect_left(mapping,start),
                         'byte_end':size if ordinal == len(ranges)-1 else bisect_left(mapping,end)})
    width = max(map(len,rows))
    block_ids = torch.full((len(rows),width),pad_token_id,dtype=ids.dtype)
    block_attention = torch.zeros_like(block_ids,dtype=torch.bool)
    scatter = torch.full_like(block_ids,-1)
    for index,(row,target) in enumerate(zip(rows,destinations,strict=True)):
        block_ids[index,:len(row)] = torch.tensor(row,dtype=ids.dtype)
        block_attention[index,:len(row)] = True
        scatter[index,:len(row)] = torch.tensor(target,dtype=ids.dtype)
    scatter_from = (scatter.flatten() >= 0).nonzero().flatten()
    scatter_to = scatter.flatten()[scatter_from]
    expected = attention.flatten().nonzero().flatten()
    if not torch.equal(scatter_to.sort().values,expected):
        raise ValueError("Block scatter must cover every original active token exactly once")
    if not torch.equal(block_ids.flatten()[scatter_from],ids.flatten()[scatter_to]):
        raise ValueError("Block partition changed an original token")
    positions = torch.arange(width)[None].expand(len(rows),-1) * block_attention
    return {**batch,'block_input_ids':block_ids,'block_attention_mask':block_attention,
            'block_position_ids':positions,'block_scatter_indices':scatter,
            'block_scatter_from':scatter_from,'block_scatter_to':scatter_to,
            'token_block_ids':token_blocks,'token_block_positions':token_positions,
            'block_document_ids':torch.tensor([r['document_index'] for r in info]),
            'block_ordinals':torch.tensor([r['block_ordinal'] for r in info]),
            'block_metadata':info,
            'block_accounting':{'documents':len(ids),'blocks':len(rows),
                'original_active_tokens':int(attention.sum()),
                'original_padded_positions':ids.numel(),
                'block_active_tokens':int(block_attention.sum()),
                'block_special_tokens':2*len(rows),'block_padded_positions':block_ids.numel(),
                'extra_special_tokens':2*(len(rows)-len(ids)),
                'max_block_tokens':max_block_tokens}}


class BlockContextTokenizer:
    """Adapter around the existing full-source Ettin tokenizer; no refitting."""
    def __init__(self, tokenizer, *, max_block_tokens=128):
        self.base, self.max_block_tokens = tokenizer, max_block_tokens

    def encode_batch(self, texts, device=None):
        batch = self.base.encode_batch(texts)
        tokenizer = self.base.tokenizer
        bos = tokenizer.cls_token_id if tokenizer.cls_token_id is not None else tokenizer.bos_token_id
        eos = tokenizer.sep_token_id if tokenizer.sep_token_id is not None else tokenizer.eos_token_id
        result = add_block_context(batch,bos_token_id=bos,eos_token_id=eos,
                                   pad_token_id=tokenizer.pad_token_id,max_block_tokens=self.max_block_tokens)
        return {k:v.to(device) if isinstance(v,torch.Tensor) and device is not None else v
                for k,v in result.items()}


def scatter_block_states(hidden, batch):
    """Differentiable scatter, with no host synchronization in the forward path."""
    if hidden.ndim != 3 or hidden.shape[:2] != batch['block_input_ids'].shape:
        raise ValueError("Block encoder output dimensions disagree")
    selected = hidden.flatten(0,1).index_select(0,batch['block_scatter_from'])
    b,length = batch['input_ids'].shape
    restored = hidden.new_zeros((b*length,hidden.shape[-1]))
    return restored.index_copy(0,batch['block_scatter_to'],selected).reshape(b,length,-1)


def encode_block_semantics(backbone, batch):
    """One parallel backbone call; separate rows have no cross-block attention."""
    hidden = backbone(input_ids=batch['block_input_ids'],
                      attention_mask=batch['block_attention_mask'],
                      position_ids=batch['block_position_ids']).last_hidden_state
    return scatter_block_states(hidden,batch)


class LocalBlockJointGraph(JointGraphModel):
    """Identical parameters/state keys; only the semantic encoder context changes."""
    def encode(self, inputs):
        if inputs['block_input_ids'].shape[1] > self.backbone.config.max_position_embeddings:
            raise ValueError("Source block exceeds backbone position capacity")
        attention, byte_mask = inputs['attention_mask'].bool(), inputs['byte_mask'].bool()
        semantic = encode_block_semantics(self.backbone,inputs)
        projected = self.project(semantic) * attention[:,:,None]
        # Exact inherited restoration/byte-boundary path, on the FULL source.
        gather = inputs['byte_to_token'][:,:,None].expand(-1,-1,self.config.byte_width)
        aligned = projected.gather(1,gather)
        weights = byte_mask[:,None,:]
        local = self.byte_embedding(inputs['byte_ids']).transpose(1,2) * weights
        for block in self.local:
            local = (local + block(local)) * weights
        restored = self.byte_norm(F.gelu(self.restore(
            torch.cat((local.transpose(1,2),aligned),dim=-1)))) * byte_mask[:,:,None]
        logits = self.boundaries(restored) * byte_mask[:,:,None]
        return EncodedFeatures(logits,restored,semantic,projected,byte_mask,attention)
