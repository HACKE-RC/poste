"""Tokenizer/scatter tests only: no neural model construction or execution."""
from types import SimpleNamespace

import pytest
import torch
from tokenizers import Tokenizer, models, pre_tokenizers, processors
from transformers import PreTrainedTokenizerFast

from otp_specialist.block_context import (
    BlockContextTokenizer, add_block_context, encode_block_semantics, scatter_block_states,
)
from otp_specialist.pretrained import EttinTokenizer


def tokenizer(*, byte_bpe=False):
    special = {'[UNK]':0,'[PAD]':1,'[CLS]':2,'[SEP]':3}
    if byte_bpe:
        vocab = {**special,**{s:i+4 for i,s in enumerate(sorted(pre_tokenizers.ByteLevel.alphabet()))}}
        vocab['?!'] = len(vocab)
        vocab['ĊĊ'] = len(vocab)
        backend = Tokenizer(models.BPE(vocab,merges=[('?','!'),('Ċ','Ċ')],unk_token='[UNK]'))
        backend.pre_tokenizer = pre_tokenizers.ByteLevel(add_prefix_space=False)
    else:
        words = ('Purpose','login.','reset.','discount','redemption.','Target','BASIL','is','current.',
                 'Tail','unused.','alpha.beta','next','id','é','東京','🙂')
        vocab = {**special,**{s:i+4 for i,s in enumerate(words)}}
        backend = Tokenizer(models.WordLevel(vocab,unk_token='[UNK]'))
        backend.pre_tokenizer = pre_tokenizers.WhitespaceSplit()
    backend.post_processor = processors.TemplateProcessing(
        single='[CLS] $A [SEP]',special_tokens=[('[CLS]',2),('[SEP]',3)])
    return EttinTokenizer(PreTrainedTokenizerFast(tokenizer_object=backend,unk_token='[UNK]',
                         pad_token='[PAD]',cls_token='[CLS]',sep_token='[SEP]'))


class DummyBlockEncoder:
    """Each output explicitly depends on every input in its own block only."""
    def __init__(self): self.calls = 0

    def __call__(self, *, input_ids, attention_mask, position_ids):
        self.calls += 1
        ids = input_ids.float()
        context = (ids*attention_mask).sum(-1,keepdim=True).expand_as(ids)
        hidden = torch.stack((ids,position_ids.float(),context),-1)
        return SimpleNamespace(last_hidden_state=hidden)


def active_block(batch, index):
    mask = batch['block_attention_mask'][index]
    return batch['block_input_ids'][index,mask],batch['block_position_ids'][index,mask]


def test_identical_target_block_survives_unrelated_purpose_edit():
    base = tokenizer()
    adapter = BlockContextTokenizer(base)
    texts = ['Purpose login.\nTarget BASIL is current.\nTail unused.',
             'Purpose discount redemption.\nTarget BASIL is current.\nTail unused.']
    batch = adapter.encode_batch(texts)
    indices = [i for i,meta in enumerate(batch['block_metadata']) if meta['block_ordinal']==1]
    assert len(indices)==2
    left,right = (active_block(batch,i) for i in indices)
    assert all(torch.equal(a,b) for a,b in zip(left,right))
    encoder = DummyBlockEncoder()
    states = encode_block_semantics(encoder,batch)
    assert encoder.calls==1  # All blocks enter one parallel call.
    for doc in range(2):
        selected = batch['token_block_ids'][doc]==1
        if doc==0:
            target = states[doc,selected]
            positions = batch['token_block_positions'][doc,selected]
        else:
            assert torch.equal(states[doc,selected],target)
            assert torch.equal(batch['token_block_positions'][doc,selected],positions)
    # The changed first block really changes the dummy contextual states.
    assert not torch.equal(states[0,0],states[1,0])


def test_original_fields_and_unicode_token_coverage_unchanged():
    base = tokenizer(byte_bpe=True)
    texts = ['é🙂?!東京\nBASIL.', '', 'x']
    original = base.encode_batch(texts)
    blocked = BlockContextTokenizer(base,max_block_tokens=12).encode_batch(texts)
    for key,value in original.items():
        if isinstance(value,torch.Tensor): assert torch.equal(value,blocked[key])
        else: assert value==blocked[key]
    expected = original['attention_mask'].flatten().nonzero().flatten()
    assert torch.equal(blocked['block_scatter_to'].sort().values,expected)
    assert blocked['block_scatter_to'].unique().numel()==expected.numel()
    # Byte-level emoji pieces have overlapping offsets: some original tokens
    # own no byte but must still be encoded and scattered once.
    size = len(texts[0].encode())
    owners = set(original['byte_to_token'][0,:size].tolist())
    interior = set(range(1,int(original['attention_mask'][0].sum())-1))
    assert interior-owners
    scatter = blocked['block_scatter_indices'].flatten().tolist()
    assert all(scatter.count(index)==1 for index in interior)
    for doc,source in enumerate(original['metadata']):
        entries = [r for r in blocked['block_metadata'] if r['document_index']==doc]
        assert entries[0]['byte_start']==0 and entries[-1]['byte_end']==len(source.utf8_bytes)
        assert all(a['byte_end']==b['byte_start'] for a,b in zip(entries,entries[1:]))


def test_delimiter_inside_bpe_token_defers_cut_without_token_loss():
    base = tokenizer(byte_bpe=True)
    batch = BlockContextTokenizer(base).encode_batch(['Hi\n\n Target'])
    question = batch['metadata'][0].text.index('\n')
    mapping = batch['byte_to_token'][0]
    token = int(mapping[question])
    assert token==int(mapping[question+1])  # The actual BPE merges both newlines.
    assert batch['token_block_ids'][0,token] < batch['token_block_ids'][0,int(mapping[question+3])]
    assert batch['block_scatter_to'].numel()==int(batch['attention_mask'].sum())


def test_source_field_colon_and_embedded_punctuation_do_not_cut():
    texts = ['North: code BASIL.','https://example.com/path','ABC.DEF?!GHI;JKL',
             'First. Next! Last? Done; End']
    batch = BlockContextTokenizer(tokenizer(byte_bpe=True)).encode_batch(texts)
    assert [sum(r['document_index']==i for r in batch['block_metadata']) for i in range(4)]==[1,1,1,5]


def test_hard_cap_keeps_unicode_overlap_group_together_or_fails():
    base = tokenizer(byte_bpe=True)
    batch = BlockContextTokenizer(base,max_block_tokens=6).encode_batch(['abc🙂z'])
    start = int(batch['byte_to_token'][0,3])
    end = int(batch['byte_to_token'][0,7])
    assert end-start==4  # The four original byte-BPE pieces of one emoji.
    assert batch['token_block_ids'][0,start:end].unique().numel()==1
    assert batch['block_attention_mask'].sum(-1).max()<=6
    with pytest.raises(ValueError,match='Indivisible'):
        BlockContextTokenizer(base,max_block_tokens=5).encode_batch(['abc🙂z'])


def test_caps_and_resource_accounting_include_specials_and_padding():
    batch = BlockContextTokenizer(tokenizer(),max_block_tokens=128).encode_batch([' '.join(['id']*300),'id'])
    assert batch['block_attention_mask'].sum(-1).tolist()==[128,128,50,3]
    accounting = batch['block_accounting']
    assert accounting['blocks']==4 and accounting['documents']==2
    assert accounting['block_special_tokens']==8
    assert accounting['block_active_tokens']==309
    assert accounting['original_active_tokens']==305
    assert accounting['original_padded_positions']==604 and accounting['extra_special_tokens']==4
    assert accounting['block_padded_positions']==512
    assert all(int(row[0])==2 and int(row[int(mask.sum())-1])==3
               for row,mask in zip(batch['block_input_ids'],batch['block_attention_mask']))


def test_scatter_gradients_ignore_added_specials_and_padding():
    batch = BlockContextTokenizer(tokenizer()).encode_batch(['Purpose login. Target BASIL is current.',''])
    shape = (*batch['block_input_ids'].shape,3)
    hidden = torch.arange(torch.tensor(shape).prod().item(),dtype=torch.float32).reshape(shape).requires_grad_()
    restored = scatter_block_states(hidden,batch)
    assert restored.shape==(*batch['input_ids'].shape,3)
    assert (restored[~batch['attention_mask']]==0).all()
    restored.sum().backward()
    expected = (batch['block_scatter_indices']>=0)[...,None].expand_as(hidden)
    assert torch.equal(hidden.grad,expected.float())
    # Discarded extra BOS and padding must not overwrite the retained source BOS.
    assert torch.equal(restored[0,0],hidden[0,0])


def test_single_block_parity_including_empty_and_whitespace_sources():
    base = tokenizer()
    texts = ['Target BASIL is current','', '   ', 'id']
    original = base.encode_batch(texts)
    batch = BlockContextTokenizer(base).encode_batch(texts)
    encoder = DummyBlockEncoder()
    blocks = encode_block_semantics(encoder,batch)
    positions = torch.arange(original['input_ids'].shape[1])[None].expand_as(original['input_ids'])
    full = encoder(input_ids=original['input_ids'],attention_mask=original['attention_mask'],
                   position_ids=positions).last_hidden_state * original['attention_mask'][...,None]
    assert torch.equal(blocks,full)
    assert batch['byte_to_token'][2,:3].tolist()==[0,0,0]
    assert batch['block_accounting']['blocks']==len(texts)


def test_block_ordinals_are_metadata_not_hidden_position_features():
    adapter = BlockContextTokenizer(tokenizer())
    batch = adapter.encode_batch(['Purpose login. Target BASIL is current.',
                                 'Target BASIL is current. Purpose login.'])
    states = encode_block_semantics(DummyBlockEncoder(),batch)
    # Compare content states only: original full-source EOS belongs to the last block.
    a = (batch['token_block_ids'][0]==1) & (batch['input_ids'][0]!=3)
    b = (batch['token_block_ids'][1]==0) & (batch['input_ids'][1]!=2)
    assert torch.equal(states[0,a],states[1,b])
    assert batch['token_block_ids'][0,a].unique().tolist()==[1]
    assert batch['token_block_ids'][1,b].unique().tolist()==[0]


def test_invalid_specials_nonmonotone_mapping_and_budget_rejected():
    batch = tokenizer().encode_batch(['id id'])
    arguments = dict(bos_token_id=2,eos_token_id=3,pad_token_id=1)
    with pytest.raises(ValueError,match='BOS'):
        add_block_context(batch,**{**arguments,'bos_token_id':9})
    with pytest.raises(ValueError,match='block requires'):
        add_block_context(batch,**arguments,max_block_tokens=2)
    batch['byte_to_token'][0,0]=2
    with pytest.raises(ValueError,match='monotone'):
        add_block_context(batch,**arguments)
