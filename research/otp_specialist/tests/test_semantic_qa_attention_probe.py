import torch

from otp_specialist.semantic_qa_attention_probe import source_mass


def test_source_mass_matches_joint_attention_including_unequal_masks():
    torch.manual_seed(87)
    q=torch.randn(2,4,5,8,dtype=torch.float64)
    own=torch.randn_like(q)
    source=torch.randn(2,4,7,8,dtype=torch.float64)
    qm=torch.tensor([[1,1,1,0,0],[1,1,1,1,1]],dtype=torch.bool)
    sm=torch.tensor([[1,1,0,0,0,0,0],[1,1,1,1,1,1,1]],dtype=torch.bool)
    actual=source_mass(q,own,source,qm,sm)
    logits=q @ torch.cat((own,source),2).transpose(-2,-1) / 8**.5
    mask=torch.cat((qm,sm),1)[:,None,None]
    expected=logits.masked_fill(~mask,-torch.inf).softmax(-1)[...,5:].sum(-1)
    torch.testing.assert_close(actual,expected,atol=1e-12,rtol=1e-12)
    subset=sm.clone()
    subset[:,:1]=False
    part=source_mass(q,own,source,qm,sm,subset)
    prob=logits.masked_fill(~mask,-torch.inf).softmax(-1)[...,5:]
    torch.testing.assert_close(part,(prob*subset[:,None,None]).sum(-1),atol=1e-12,rtol=1e-12)


def test_no_source_memory_has_zero_mass():
    q=torch.ones(2,4,5,8)
    actual=source_mass(q,q,q,torch.ones(2,5,dtype=torch.bool),torch.zeros(2,5,dtype=torch.bool))
    assert torch.equal(actual,torch.zeros_like(actual))
