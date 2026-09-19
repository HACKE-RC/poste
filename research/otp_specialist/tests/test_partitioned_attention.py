import pytest
import torch

from otp_specialist.partitioned_attention import AttentionState, attention_state, merge_attention_states


def inputs(dtype=torch.float64):
    torch.manual_seed(711)
    return [torch.randn(shape, dtype=dtype, requires_grad=True) for shape in
            ((2, 3, 5, 4), (2, 3, 7, 4), (2, 3, 7, 4), (2, 3, 3, 4), (2, 3, 3, 4))]


@pytest.mark.parametrize("empty_first,empty_second", [(False, False), (True, False), (False, True), (True, True)])
def test_concatenated_outputs_and_all_input_gradients(empty_first, empty_second):
    q, k, v, kq, vq = inputs()
    a = torch.tensor([[1, 1, 1, 0, 0, 0, 0], [1, 1, 1, 1, 1, 1, 1]], dtype=torch.bool)
    b = torch.tensor([[1, 0, 0], [1, 1, 1]], dtype=torch.bool)
    if empty_first: a.zero_()
    if empty_second: b.zero_()
    merged = merge_attention_states(attention_state(q, k, v, a), attention_state(q, kq, vq, b))
    joined = attention_state(q, torch.cat((k, kq), 2), torch.cat((v, vq), 2), torch.cat((a, b), 1))
    torch.testing.assert_close(merged.output, joined.output, atol=1e-12, rtol=1e-12)
    torch.testing.assert_close(merged.log_normalizer, joined.log_normalizer, atol=1e-12, rtol=1e-12)
    params = (q, k, v, kq, vq)
    gm = torch.autograd.grad(merged.output.square().sum(), params, retain_graph=True)
    gj = torch.autograd.grad(joined.output.square().sum(), params)
    for x, y in zip(gm, gj, strict=True):
        assert torch.isfinite(x).all()
        torch.testing.assert_close(x, y, atol=1e-12, rtol=1e-12)


def test_shared_source_broadcast_accumulates_question_gradients():
    q, k, v, kq, vq = inputs()
    a, b = torch.ones(2, 7, dtype=torch.bool), torch.ones(2, 3, dtype=torch.bool)
    source = attention_state(q, k, v, a)
    parts = [attention_state(q, kq * scale, vq * scale, b) for scale in (0.5, 1.0, 2.0)]
    shared = AttentionState(source.output[:, None], source.log_normalizer[:, None])
    questions = AttentionState(torch.stack([s.output for s in parts], 1), torch.stack([s.log_normalizer for s in parts], 1))
    result = merge_attention_states(shared, questions)
    repeated = torch.stack([attention_state(q, torch.cat((k, kq*s), 2), torch.cat((v, vq*s), 2), torch.cat((a,b), 1)).output
                            for s in (0.5, 1.0, 2.0)], 1)
    torch.testing.assert_close(result.output, repeated, atol=1e-12, rtol=1e-12)
    gm = torch.autograd.grad(result.output.square().sum(), (q,k,v,kq,vq), retain_graph=True)
    gj = torch.autograd.grad(repeated.square().sum(), (q,k,v,kq,vq))
    for x, y in zip(gm, gj, strict=True):
        torch.testing.assert_close(x, y, atol=1e-11, rtol=1e-11)


def test_masked_nonfinite_values_are_safe_and_active_are_rejected():
    q,k,v,kq,vq = [x.detach() for x in inputs(torch.float32)]
    mask = torch.ones(2,7,dtype=torch.bool)
    mask[:, -1] = False
    k[:, :, -1] = torch.nan
    v[:, :, -1] = torch.inf
    state = attention_state(q,k,v,mask)
    assert torch.isfinite(state.output).all()
    mask[:, -1] = True
    with pytest.raises(ValueError, match="finite"):
        attention_state(q,k,v,mask)


def test_zero_length_partition_and_extreme_normalizers():
    q,k,v,kq,vq = inputs()
    empty = attention_state(q,k[:, :, :0],v[:, :, :0],torch.zeros(2,0,dtype=torch.bool))
    right = attention_state(q,kq,vq,torch.ones(2,3,dtype=torch.bool))
    merged = merge_attention_states(empty,right)
    torch.testing.assert_close(merged.output,right.output,atol=0,rtol=0)
    x = AttentionState(torch.ones(1,2),torch.tensor([10000.]))
    y = AttentionState(torch.full((1,2),3.),torch.tensor([-10000.]))
    torch.testing.assert_close(merge_attention_states(x,y).output,x.output,atol=0,rtol=0)


def test_finite_inputs_with_overflowing_dot_product_fail_explicitly():
    q = torch.full((1,1,1,4), 1e30)
    with pytest.raises(ValueError, match="overflow"):
        attention_state(q,q,q,torch.ones(1,1,dtype=torch.bool))
