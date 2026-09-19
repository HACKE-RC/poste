import copy
import itertools
import json
from unittest.mock import patch

import pytest
import torch

from otp_specialist.composed_binding import (
    BindingResourceError, _balanced_signed_loss, compose_binding_scores,
    composed_binding_loss, endpoint_binding_scores,
)
from otp_specialist.composed_binding_decode import decode_composed_graph


def test_matches_enumerated_paths_and_boolean_threshold():
    g = torch.Generator().manual_seed(91)
    for c,r,e in ((1,1,1),(2,3,4),(4,5,2)):
        a,s,b = (torch.randn(shape, generator=g, dtype=torch.double)
                 for shape in ((c,r),(r,r),(e,r)))
        original = s.clone()
        scores,witness = compose_binding_scores(a,s,b,return_witness=True)
        for i,j in itertools.product(range(c),range(e)):
            paths = [(min(a[i,x], torch.inf if x==y else s[x,y], b[j,y]),x,y)
                     for x,y in itertools.product(range(r),repeat=2)]
            expected = max(float(p[0]) for p in paths)
            assert scores[i,j].item() == expected
            assert bool(scores[i,j]>=0) == any(float(p[0])>=0 for p in paths)
            x,y = witness[i,j].tolist()
            assert min(float(a[i,x]),float('inf') if x==y else float(s[x,y]),float(b[j,y])) == expected
        assert torch.equal(s,original)


def test_duplicates_permutation_and_weak_paths_cannot_boost_score():
    a = torch.tensor([[.7,-.2]])
    s = torch.tensor([[-5.,.4],[.4,-5.]])
    b = torch.tensor([[-.3,.9]])
    expected = compose_binding_scores(a,s,b)
    order = torch.tensor([1,0])
    assert torch.equal(expected, compose_binding_scores(a[:,order],s[order][:,order],b[:,order]))
    # Duplicate referent1 and give copies identity-strength cross edges.
    idx = torch.tensor([0,1,1])
    duplicated = s[idx][:,idx].clone()
    duplicated[1,2] = duplicated[2,1] = torch.inf
    assert torch.equal(expected, compose_binding_scores(a[:,idx],duplicated,b[:,idx]))
    assert compose_binding_scores(torch.full((1,50),-.1),torch.ones(50,50),torch.ones(1,50)).item() < 0


def test_empty_nodes_none_and_work_guard():
    for c,r,e in ((0,2,3),(2,0,3),(2,3,0),(0,0,0)):
        scores,witness = compose_binding_scores(torch.zeros(c,r),torch.zeros(r,r),torch.zeros(e,r),return_witness=True)
        assert scores.shape == (c,e) and witness.shape == (c,e,2)
        if not r:
            assert torch.isneginf(scores).all() and (witness == -1).all()
    with pytest.raises(BindingResourceError):
        compose_binding_scores(torch.ones(2,3),torch.ones(3,3),torch.ones(2,3),max_path_checks=29)
    with pytest.raises(ValueError):
        compose_binding_scores(torch.ones(1,2),torch.ones(3,3),torch.ones(1,2))
    assert compose_binding_scores(torch.ones(20,30),torch.ones(30,30),
                                  torch.zeros(0,30),max_path_checks=1).shape == (20,0)


@pytest.mark.parametrize('bottleneck',range(3))
def test_true_path_gradient_updates_its_bottleneck(bottleneck):
    values = [1.3,1.2,1.1]
    values[bottleneck] = .2
    a = torch.tensor([[values[0],-3.]],requires_grad=True)
    s = torch.tensor([[-3.,values[1]],[-3.,-3.]],requires_grad=True)
    b = torch.tensor([[-3.,values[2]]],requires_grad=True)
    scores = compose_binding_scores(a,s,b)
    _balanced_signed_loss(scores,torch.ones_like(scores,dtype=torch.bool)).backward()
    grad = (a.grad[0,0],s.grad[0,1],b.grad[0,1])
    assert grad[bottleneck] < 0
    assert all(g == 0 for i,g in enumerate(grad) if i!=bottleneck)
    assert s.grad.diagonal().count_nonzero() == 0


def test_false_alternative_gradient_lowers_strongest_wrong_path():
    a = torch.tensor([[.9,.8]],requires_grad=True)
    s = torch.full((2,2),-3.,requires_grad=True)
    b = torch.tensor([[.4,.3]],requires_grad=True)
    scores = compose_binding_scores(a,s,b)
    _balanced_signed_loss(scores,torch.zeros_like(scores,dtype=torch.bool)).backward()
    assert b.grad[0,0] > 0 and b.grad[0,1] == 0


def record():
    def node(name,index):
        return {'id':name,'token_start':index,'token_end':index}
    return {'codes':[node('c0',0),node('c1',1)],'referents':[node('r0',2),node('r1',3)],
            'evidence':[node('e0',4),node('e1',5)],
            'edges':[{'type':'code_evidence','source':'c0','target':'e0'},
                     {'type':'code_evidence','source':'c1','target':'e1'}]}


def grid():
    logits = torch.full((4,2,6,6),-5.)
    for i in range(2):
        logits[1,:,i,2+i] = 3.
        logits[2,:,4+i,2+i] = 2.
    return logits


def test_endpoint_both_hh_tt_and_complete_loss_no_gold_forward():
    rec, logits = record(), grid()
    # Distinct tails verify each channel, not just a repeated single-token index.
    rec['codes'][0]['token_end']=1
    rec['referents'][0]['token_end']=3
    logits[1,0,0,2]=4.
    logits[1,1,1,3]=-.7
    parts = endpoint_binding_scores(logits,rec)
    assert parts['code_ref'][0,0] == -.7
    logits = grid().requires_grad_()
    loss = composed_binding_loss({'endpoint_logits':logits[None]},[record()],annotations_complete=True)
    assert torch.isfinite(loss)
    loss.backward()
    assert logits.grad.abs().sum()>0
    assert logits.grad[0].count_nonzero()==0  # direct codeE is not a path factor
    with pytest.raises(ValueError,match='complete'):
        composed_binding_loss({'endpoint_logits':logits[None]},[record()],annotations_complete=False)


def test_impossible_positive_and_empty_negative_reduction():
    rec = record()
    rec['referents'] = []
    with pytest.raises(ValueError,match='no finite'):
        composed_binding_loss({'endpoint_logits':grid()[None]},[rec],annotations_complete=True)
    rec['edges'] = []
    logits = grid().requires_grad_()
    loss = composed_binding_loss({'endpoint_logits':logits[None]},[rec],annotations_complete=True)
    assert loss == 0 and torch.isfinite(loss)
    loss.backward()
    assert logits.grad.count_nonzero()==0
    for empty in ('codes', 'evidence'):
        item = record()
        item[empty], item['edges'] = [], []
        logits = grid().requires_grad_()
        loss = composed_binding_loss({'endpoint_logits':logits[None]},[item],annotations_complete=True)
        assert loss == 0 and torch.isfinite(loss)
        loss.backward()
        assert torch.isfinite(logits.grad).all() and logits.grad.count_nonzero() == 0


def prediction():
    graph = record()
    graph['evidence'][0]['status']='current'
    graph['evidence'][1]['status']='old'
    graph['links']=[[[0,0],[0,1],[1,0],[1,1]],[],[],[]]
    return {'error':None,'graph':graph,'proposals':[
        {'purpose':'auth','status':'unresolved','score':0.,'linked_evidence_indices':[0,1]},
        {'purpose':'auth','status':'unresolved','score':0.,'linked_evidence_indices':[0,1]}]}


def decode(logits,pred=None,**kw):
    with patch('otp_specialist.composed_binding_decode.decode_graph',return_value=[copy.deepcopy(pred or prediction())]):
        return decode_composed_graph({'endpoint_logits':logits[None]}, {}, **kw)[0]


def test_decoder_uses_only_paths_and_preserves_multitarget_conflicts():
    logits = grid()
    actual = decode(logits)
    assert [p['status'] for p in actual['proposals']]==['current','old']
    assert actual['graph']['links'][0]==[[0,0],[1,1]]
    assert len(actual['graph']['binding_paths'])==2
    logits[0] = 1000.
    assert decode(logits) == actual  # arbitrarily strong direct codeE cannot override
    logits[2,:,4,3] = 3.  # same current event now applies to both codes
    assert [p['status'] for p in decode(logits)['proposals']]==['current','unresolved']
    pred = prediction()
    pred['graph']['evidence'][1]['status']='current'
    assert [p['score'] for p in decode(logits,pred)['proposals']]==[1.,1.]


def test_decoder_none_and_resource_failure_are_explicit():
    pred = prediction()
    pred['graph']['referents']=[]
    actual = decode(grid(),pred)
    assert [p['status'] for p in actual['proposals']]==['unresolved','unresolved']
    assert actual['graph']['code_evidence_scores']==[[None,None],[None,None]]
    json.dumps(actual, allow_nan=False)
    failed = decode(grid(),max_path_checks=1)
    assert failed['error'] and not failed['proposals']
    assert failed['proposal_counts_before_error']['codes']==2
