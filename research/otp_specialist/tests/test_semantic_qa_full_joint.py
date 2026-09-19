"""Packing/scatter plus synthetic random tiny backbone tests; no real models."""
from copy import deepcopy

import pytest
import torch
from transformers import ModernBertConfig

from otp_specialist.semantic_qa_full_joint import FullJointQAModel, gather_pair, pack_pair
from otp_specialist.semantic_qa_interaction import InteractionQAModel


@pytest.fixture(autouse=True)
def one_thread():
    old = torch.get_num_threads()
    torch.set_num_threads(1)
    yield
    torch.set_num_threads(old)


def inputs():
    # IDs3,4,5 may be the adjacent pieces of a Unicode source character. No
    # decode/re-tokenization occurs and all original positions survive gather.
    s = torch.tensor([[1,3,4,5,6,2,0], [1,7,2,0,0,0,0]])
    q = torch.tensor([[1,8,2,0,0], [1,9,10,11,2]])
    sm,qm = s != 0,q != 0
    return {"source_ids":s,"source_mask":sm,"query_ids":q,"query_mask":qm,
            "token_mask":sm & (s != 1) & (s != 2),"null_index":torch.zeros(2,dtype=torch.long)}


def model():
    torch.manual_seed(399)
    config = ModernBertConfig(vocab_size=40,hidden_size=16,intermediate_size=24,num_hidden_layers=7,
        num_attention_heads=2,global_attn_every_n_layers=3,local_attention=4,max_position_embeddings=64,
        pad_token_id=0,bos_token_id=1,eos_token_id=2,attention_dropout=0.,embedding_dropout=0.,mlp_dropout=0.)
    return FullJointQAModel(config.to_dict(),{"input_dim":16,"width":8})


def test_pack_preserves_both_streams_specials_and_contiguous_positions():
    batch = inputs()
    packed = pack_pair(batch,pad_id=0,max_length=64)
    assert packed.input_ids.tolist() == [[1,3,4,5,6,2,1,8,2],[1,7,2,1,9,10,11,2,0]]
    assert packed.attention_mask.sum(1).tolist() == [9,8]
    assert packed.source_indices.tolist() == [[0,1,2,3,4,5,-1],[0,1,2,-1,-1,-1,-1]]
    assert packed.query_indices.tolist() == [[6,7,8,-1,-1],[3,4,5,6,7]]
    for row in range(2):
        positions = torch.cat((packed.source_indices[row],packed.query_indices[row]))
        assert sorted(positions[positions >= 0].tolist()) == list(range(int(packed.attention_mask[row].sum())))
    assert (packed.source_indices[:,0] == 0).all()  # original contextual NULL


def test_gather_gradients_exact_once_without_padding_overwriting_bos():
    packed = pack_pair(inputs(),pad_id=0,max_length=64)
    hidden = torch.arange(2*9*3,dtype=torch.float64).reshape(2,9,3).requires_grad_()
    pair = gather_pair(hidden,packed)
    assert torch.equal(pair.source_final[:,0],hidden[:,0])
    assert torch.count_nonzero(pair.source_final[packed.source_indices < 0]) == 0
    assert torch.count_nonzero(pair.query_final[packed.query_indices < 0]) == 0
    (pair.source_final.sum()+pair.query_final.sum()).backward()
    assert torch.equal(hidden.grad,packed.attention_mask[...,None].expand_as(hidden).double())


def test_full_model_equals_individual_unpadded_native_encoder_and_all_gradients():
    m, batch = model(), inputs()
    reference = deepcopy(m)
    got = m(batch)
    source = torch.zeros(2,7,16)
    query = torch.zeros(2,5,16)
    for i in range(2):
        s = batch["source_ids"][i][batch["source_mask"][i]]
        q = batch["query_ids"][i][batch["query_mask"][i]]
        joined = torch.cat((s,q))[None]
        hidden = reference.backbone(input_ids=joined,attention_mask=torch.ones_like(joined,dtype=torch.bool)).last_hidden_state[0]
        source[i,:len(s)] = hidden[:len(s)]
        query[i,:len(q)] = hidden[len(s):]
    expected = reference.pointer(source,query[:,None],batch["source_mask"],batch["query_mask"][:,None],
                                 batch["token_mask"],batch["null_index"])
    for key in ("start","end","null"):
        torch.testing.assert_close(getattr(got,key),getattr(expected,key),atol=1e-6,rtol=1e-5)
    for out in (got,expected):
        (out.start[:,:,1].sum()+out.end[:,:,1].sum()+out.null.sum()).backward()
    for (name,a),(other,b) in zip(m.named_parameters(),reference.named_parameters(),strict=True):
        assert name == other and a.grad is not None and b.grad is not None
        torch.testing.assert_close(a.grad,b.grad,atol=3e-5,rtol=3e-4,msg=name)
    assert m.work_counts == {"pair_calls":1,"joint_encoder_calls":1,"source_rows":2,"query_rows":2,
        "packed_active_positions":17,"packed_padded_positions":18,"source_active_positions":9,"query_active_positions":8}


def test_source_is_question_conditioned_and_query_is_source_conditioned():
    m,batch = model(),inputs()
    a = m.encode_pair(batch)
    other = {k:v.clone() for k,v in batch.items()}
    other["query_ids"][0,1] = 20
    b = m.encode_pair(other)
    assert not torch.equal(a.source_final[0],b.source_final[0])
    assert torch.equal(a.source_final[1],b.source_final[1])
    other = {k:v.clone() for k,v in batch.items()}
    other["source_ids"][0,1] = 21
    c = m.encode_pair(other)
    assert not torch.equal(a.query_final[0],c.query_final[0])
    # A source-only objective reaches the embedding of a query-only token.
    (a.source_final[0,1]*torch.arange(16)).sum().backward()
    assert m.backbone.embeddings.tok_embeddings.weight.grad[8].abs().sum() > 0


def test_padding_ids_do_not_change_active_outputs():
    m,batch = model(),inputs()
    a = m.encode_pair(batch)
    batch["source_ids"][~batch["source_mask"]] = 30
    batch["query_ids"][~batch["query_mask"]] = 31
    b = m.encode_pair(batch)
    assert torch.equal(a.source_final,b.source_final)
    assert torch.equal(a.query_final,b.query_final)


def test_no_new_state_and_strict_native_final_load():
    m = model()
    native = InteractionQAModel(m.backbone.config.to_dict(),m.head_config)
    checkpoint = {"model_kind":"semantic_qa_pointer_v1","step":3000,"null_index":0,
        "backbone_config":native.backbone.config.to_dict(),"head_config":m.head_config,"model_state":native.state_dict()}
    m.load_native_qa_weights(checkpoint)
    assert set(m.state_dict()) == set(native.state_dict())
    assert all(torch.equal(v,native.state_dict()[k]) for k,v in m.state_dict().items())
    restored = model()
    restored.load_state_dict(m.state_dict(),strict=True)
    assert torch.equal(restored(inputs()).start,m(inputs()).start)
    with pytest.raises(ValueError,match="final3000"):
        m.load_native_qa_weights(checkpoint | {"step":6000})


def test_empty_holey_and_overlength_inputs_fail_without_truncation():
    with pytest.raises(ValueError,match="never truncate"):
        pack_pair(inputs(),pad_id=0,max_length=8)
    batch = inputs()
    batch["query_mask"][0].zero_()
    with pytest.raises(ValueError,match="active tokens"):
        pack_pair(batch,pad_id=0,max_length=64)
    batch = inputs()
    batch["source_mask"][0,2] = False
    with pytest.raises(ValueError,match="right padding"):
        pack_pair(batch,pad_id=0,max_length=64)
