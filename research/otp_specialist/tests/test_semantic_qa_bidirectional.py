"""Tiny synthetic random states/backbone only; no data or pretrained calls."""
from copy import deepcopy

import pytest
import torch
from transformers import ModernBertConfig

from otp_specialist.semantic_qa_bidirectional import BidirectionalQAModel, bidirectional_layer
from otp_specialist.semantic_qa_interaction import InteractionQAModel, _prefix, _setup


@pytest.fixture(autouse=True)
def one_thread():
    previous = torch.get_num_threads()
    torch.set_num_threads(1)
    yield
    torch.set_num_threads(previous)


def make_model(**overrides):
    torch.manual_seed(873)
    cfg = dict(vocab_size=40, hidden_size=16, intermediate_size=24, num_hidden_layers=7,
               num_attention_heads=2, global_attn_every_n_layers=3, local_attention=4,
               max_position_embeddings=64, pad_token_id=0, bos_token_id=1, eos_token_id=2,
               attention_dropout=0., embedding_dropout=0., mlp_dropout=0.)
    cfg.update(overrides)
    return BidirectionalQAModel(ModernBertConfig(**cfg).to_dict(), {"input_dim":16, "width":8})


def inputs():
    s = torch.tensor([[1,3,4,5,6,2], [1,7,8,2,0,0]])
    q = torch.tensor([[1,9,10,2,0], [1,11,12,13,2]])
    sm, qm = s != 0, q != 0
    return {"source_ids":s, "query_ids":q, "source_mask":sm, "query_mask":qm,
            "token_mask":sm & (s != 1) & (s != 2), "null_index":torch.zeros(2,dtype=torch.long)}


def block_fixture():
    m, batch = make_model().double(), inputs()
    _, _, sr = _setup(m.backbone,batch["source_ids"],batch["source_mask"])
    _, _, qr = _setup(m.backbone,batch["query_ids"],batch["query_mask"])
    s = torch.randn(2,6,16,dtype=torch.float64,requires_grad=True)
    q = torch.randn(2,5,16,dtype=torch.float64,requires_grad=True)
    args = (batch["source_mask"],batch["query_mask"],sr["full_attention"],qr["full_attention"])
    return m.backbone.layers[-1],s,q,args


def explicit_joint(layer,s,q,sm,qm,sr,qr):
    # Native layer is an independent reference: ONE combined Wqkv call and
    # separately reset RoPE joined at the same source/query token boundary.
    h = torch.cat((s.masked_fill(~sm[...,None],0),q.masked_fill(~qm[...,None],0)),1)
    mask = torch.cat((sm,qm),1)[:,None,None]
    rotary = tuple(torch.cat((a,b),1) for a,b in zip(sr,qr,strict=True))
    out = layer(h, attention_mask=mask, position_embeddings=rotary)
    return out[:,:s.shape[1]],out[:,s.shape[1]:]


def objective(s,q):
    sw = torch.arange(s.numel(),dtype=s.dtype).reshape_as(s).sin()
    qw = torch.arange(q.numel(),dtype=q.dtype).reshape_as(q).cos()
    return (s*sw).sum()+(q*qw).sum()


def test_full_block_outputs_and_all_parameter_input_gradients_match_native_joint_reference():
    layer,s,q,args = block_fixture()
    ref = deepcopy(layer)
    rs,rq = s.detach().clone().requires_grad_(),q.detach().clone().requires_grad_()
    actual = bidirectional_layer(layer,s,q,*args)
    expected = explicit_joint(ref,rs,rq,*args)
    for a,b in zip(actual,expected,strict=True):
        torch.testing.assert_close(a,b,atol=1e-12,rtol=1e-12)
    objective(*actual).backward()
    objective(*expected).backward()
    for a,b in zip((s,q,*layer.parameters()),(rs,rq,*ref.parameters()),strict=True):
        assert a.grad is not None and b.grad is not None
        torch.testing.assert_close(a.grad,b.grad,atol=1e-11,rtol=1e-11)
    assert torch.count_nonzero(s.grad[~args[0]]) == torch.count_nonzero(q.grad[~args[1]]) == 0


def test_both_cross_directions_and_self_keys_have_live_gradients():
    layer,s,q,args = block_fixture()
    so,qo = bidirectional_layer(layer,s,q,*args)
    weights = torch.arange(16,dtype=s.dtype)
    gs,gq = torch.autograd.grad((so[0,1]*weights).sum(),(s,q),retain_graph=True)
    assert gs[0,2].abs().sum() > 0 and gq[0].abs().sum() > 0
    gs,gq = torch.autograd.grad((qo[0,1]*weights).sum(),(s,q))
    assert gq[0,2].abs().sum() > 0 and gs[0].abs().sum() > 0
    assert torch.count_nonzero(gs[1]) == torch.count_nonzero(gq[1]) == 0


def test_question_changes_source_final_but_not_independent_source_prefix():
    m,batch = make_model(),inputs()
    a = m.encode_pair(batch)
    changed = {k:v.clone() for k,v in batch.items()}
    changed["query_ids"][0,1:3] = torch.tensor([21,22])
    b = m.encode_pair(changed)
    assert torch.equal(a.source_penultimate,b.source_penultimate)
    assert not torch.equal(a.source_final[0],b.source_final[0])
    assert torch.equal(a.source_final[1],b.source_final[1])
    m.zero_grad()
    a.source_penultimate.retain_grad()
    objective(torch.zeros_like(a.source_final),a.query_final).backward()
    assert a.source_penultimate.grad[batch["source_mask"]].abs().sum() > 0
    assert m.work_counts["cross_attention_padded_pairs"] == 480
    assert m.work_counts["cross_attention_active_pairs"] == 352


def test_full_model_pointer_outputs_and_all_gradients_match_explicit_joint_block():
    actual, batch = make_model(), inputs()
    reference = deepcopy(actual)
    sh,_,sr = _prefix(reference.backbone,batch["source_ids"],batch["source_mask"])
    qh,_,qr = _prefix(reference.backbone,batch["query_ids"],batch["query_mask"])
    s,q = explicit_joint(reference.backbone.layers[-1],sh,qh,batch["source_mask"],batch["query_mask"],
                         sr["full_attention"],qr["full_attention"])
    expected = reference.pointer(reference.backbone.final_norm(s),reference.backbone.final_norm(q)[:,None],
        batch["source_mask"],batch["query_mask"][:,None],batch["token_mask"],batch["null_index"])
    got = actual(batch)
    for name in ("start","end","null"):
        torch.testing.assert_close(getattr(got,name),getattr(expected,name),atol=1e-6,rtol=1e-5)
    for out in (got,expected):
        (out.start[:,:,1].sum()+out.end[:,:,2].sum()+out.null.sum()).backward()
    for (name,a),(other,b) in zip(actual.named_parameters(),reference.named_parameters(),strict=True):
        assert name == other and a.grad is not None and b.grad is not None
        torch.testing.assert_close(a.grad,b.grad,atol=2e-5,rtol=2e-4,msg=name)


def test_padding_nonfinite_safety_and_invalid_active_states():
    layer,s,q,args = block_fixture()
    baseline = bidirectional_layer(layer,s,q,*args)
    ds = s.detach().clone().masked_fill(~args[0][...,None],torch.nan)
    dq = q.detach().clone().masked_fill(~args[1][...,None],torch.inf)
    dirty = bidirectional_layer(layer,ds,dq,*args)
    for a,b in zip(baseline,dirty,strict=True): assert torch.equal(a,b)
    ds[0,1,0] = torch.nan
    with pytest.raises(ValueError,match="Nonfinite"):
        bidirectional_layer(layer,ds,dq,*args)
    batch = inputs()
    m = make_model()
    a = m.encode_pair(batch)
    batch["source_ids"][~batch["source_mask"]] = 30
    batch["query_ids"][~batch["query_mask"]] = 31
    b = m.encode_pair(batch)
    assert torch.equal(a.source_final[batch["source_mask"]],b.source_final[batch["source_mask"]])
    assert torch.equal(a.query_final[batch["query_mask"]],b.query_final[batch["query_mask"]])


def test_native_checkpoint_strict_load_inventory_and_roundtrip():
    m = make_model()
    native = InteractionQAModel(m.backbone.config.to_dict(),m.head_config)
    checkpoint = {"model_kind":"semantic_qa_pointer_v1", "step":3000, "null_index":0,
        "backbone_config":native.backbone.config.to_dict(),"head_config":m.head_config,"model_state":native.state_dict()}
    m.load_native_qa_weights(checkpoint)
    assert set(m.state_dict()) == set(native.state_dict())
    assert all(torch.equal(v,native.state_dict()[k]) for k,v in m.state_dict().items())
    another = make_model()
    another.load_state_dict(m.state_dict(),strict=True)
    assert torch.equal(m(inputs()).start,another(inputs()).start)
    for change in ({"step":2999},{"model_kind":"semantic_qa_interaction_v1"},{"null_index":1},
                   {"backbone_config":checkpoint["backbone_config"] | {"global_attn_every_n_layers":2}}):
        with pytest.raises(ValueError,match="native QA final3000"):
            m.load_native_qa_weights(checkpoint | change)
    bad = dict(checkpoint["model_state"])
    key = next(iter(bad))
    bad[key] = bad[key].double()
    with pytest.raises(ValueError,match="dtype"):
        m.load_native_qa_weights(checkpoint | {"model_state":bad})
    invalid_null = inputs()
    invalid_null["null_index"] = torch.tensor([5,3])  # EOS is also a non-answer special.
    with pytest.raises(ValueError,match="BOS0"):
        m(invalid_null)


@pytest.mark.parametrize("side",["source","query"])
def test_empty_side_rejected(side):
    batch = inputs()
    batch[side+"_mask"].zero_()
    with pytest.raises(ValueError,match="active token"):
        make_model().encode_pair(batch)
    batch[side+"_mask"] = batch[side+"_mask"][:,:0]
    batch[side+"_ids"] = batch[side+"_ids"][:,:0]
    with pytest.raises(ValueError,match="Nonempty"):
        make_model().encode_pair(batch)


def test_unsupported_attention_configuration_rejected():
    with pytest.raises(ValueError,match="zero-dropout"):
        make_model(attention_dropout=.1)
    with pytest.raises(ValueError,match="final layer"):
        make_model(num_hidden_layers=6)
    layer,s,q,args = block_fixture()
    layer.attn.config._attn_implementation = "eager"
    with pytest.raises(ValueError,match="global SDPA"):
        bidirectional_layer(layer,s,q,*args)
