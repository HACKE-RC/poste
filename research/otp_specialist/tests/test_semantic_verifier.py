import io

import pytest
import torch

from otp_specialist.semantic_verifier import LABELS, SemanticVerifier, _masked_softmax


@pytest.fixture(autouse=True)
def one_thread():
    previous = torch.get_num_threads()
    torch.set_num_threads(1)
    yield
    torch.set_num_threads(previous)


def inputs():
    gen = torch.Generator().manual_seed(239)
    p = torch.randn(2, 5, 8, generator=gen)
    h = torch.randn(2, 3, 8, generator=gen)
    pm = torch.tensor([[True] * 5, [True, True, False, False, False]])
    hm = torch.tensor([[True] * 3, [True, False, False]])
    return p, h, pm, hm


def test_masked_padding_cannot_change_outputs_or_receive_gradients():
    torch.manual_seed(4)
    model = SemanticVerifier(8, 4)
    p, h, pm, hm = inputs()
    clean = model(p, h, pm, hm)
    p[~pm] = float('nan')
    h[~hm] = float('inf')
    p.requires_grad_()
    h.requires_grad_()
    result = model(p, h, pm, hm)
    torch.testing.assert_close(result.logits, clean.logits, rtol=0, atol=0)
    result.logits.square().sum().backward()
    assert torch.isfinite(p.grad).all() and torch.isfinite(h.grad).all()
    assert not p.grad[~pm].any() and not h.grad[~hm].any()
    assert p.grad[pm].abs().sum() > 0 and h.grad[hm].abs().sum() > 0
    assert result.pair_valid.tolist() == [True, True]
    assert result.candidate_present.tolist() == [False, False]


def test_batch_matches_individual_pairs_and_checkpoint_roundtrip():
    torch.manual_seed(18)
    model = SemanticVerifier(8, 4)
    args = inputs()
    batched = model(*args).logits
    individual = torch.cat([model(*(x[i:i + 1] for x in args)).logits for i in range(2)])
    torch.testing.assert_close(batched, individual)
    checkpoint = io.BytesIO()
    torch.save({'config': model.config, 'state': model.state_dict()}, checkpoint)
    checkpoint.seek(0)
    saved = torch.load(checkpoint, weights_only=True)
    restored = SemanticVerifier(**saved['config'])
    restored.load_state_dict(saved['state'], strict=True)
    torch.testing.assert_close(restored(*args).logits, batched, rtol=0, atol=0)


def test_uniform_is_valid_token_mean_and_all_masked_is_zero():
    scores = torch.tensor([[[100., -20., 3.], [1., 2., 3.]]])
    mask = torch.tensor([[True, False, True]])
    weights = _masked_softmax(scores * 0, mask)
    assert weights.tolist() == [[[.5, 0., .5], [.5, 0., .5]]]
    assert not _masked_softmax(scores, torch.zeros_like(mask)).any()
    assert torch.isfinite(_masked_softmax(scores, torch.zeros_like(mask))).all()


def test_same_inventory_uniform_zero_alignment_grad_softmax_learns():
    torch.manual_seed(11)
    soft = SemanticVerifier(8, 4)
    uniform = SemanticVerifier(8, 4, alignment='uniform')
    uniform.load_state_dict(soft.state_dict())
    for a, b in zip(soft.parameters(), uniform.parameters(), strict=True):
        assert torch.equal(a, b)
    args = inputs()
    for model in (soft, uniform):
        torch.nn.functional.cross_entropy(model(*args).logits, torch.tensor([0, 2])).backward()
        assert all(p.grad is not None and torch.isfinite(p.grad).all() for p in model.parameters())
    assert any(p.grad.abs().sum() > 0 for p in soft.attend.parameters())
    assert all(not p.grad.any() for p in uniform.attend.parameters())
    assert any(p.grad.abs().sum() > 0 for p in uniform.compare.parameters())
    assert not torch.equal(soft(*args).logits, uniform(*args).logits)


@pytest.mark.parametrize('p_length,h_length', [(0, 3), (4, 0), (0, 0)])
def test_zero_length_inputs_are_explicit_invalid_with_finite_zero_gradients(p_length, h_length):
    model = SemanticVerifier(8, 4)
    p = torch.empty(2, p_length, 8, requires_grad=True)
    h = torch.empty(2, h_length, 8, requires_grad=True)
    result = model(p, h, torch.zeros(2, p_length, dtype=torch.bool),
                   torch.zeros(2, h_length, dtype=torch.bool))
    assert not result.pair_valid.any() and not result.logits.any()
    result.logits.sum().backward()
    assert p.grad is not None and torch.isfinite(p.grad).all()
    assert h.grad is not None and torch.isfinite(h.grad).all()
    assert all(param.grad is not None and torch.isfinite(param.grad).all() for param in model.parameters())


def test_all_masked_row_does_not_contaminate_other_pair():
    model = SemanticVerifier(8, 4)
    p, h, pm, hm = inputs()
    expected = model(p[:1], h[:1], pm[:1], hm[:1]).logits
    pm[1] = False
    p[1] = float('nan')
    result = model(p, h, pm, hm)
    assert result.pair_valid.tolist() == [True, False]
    assert not result.logits[1].any()
    torch.testing.assert_close(result.logits[:1], expected)


def test_optional_candidate_is_local_condition_with_no_empty_fallback():
    model = SemanticVerifier(8, 4)
    p, h, pm, hm = inputs()
    candidate = torch.zeros_like(pm)
    candidate[:, 0] = True
    before = p.clone()
    unconditioned = model(p, h, pm, hm).logits
    result = model(p, h, pm, hm, candidate)
    assert result.candidate_present.tolist() == [True, True]
    assert not torch.equal(result.logits, unconditioned)
    assert torch.equal(p, before)
    result.logits.sum().backward()
    assert model.candidate_marker.grad.abs().sum() > 0
    with pytest.raises(ValueError, match='each supplied candidate'):
        model(p, h, pm, hm, torch.zeros_like(pm))
    candidate[1, 4] = True
    with pytest.raises(ValueError, match='each supplied candidate'):
        model(p, h, pm, hm, candidate)


def test_directional_output_not_symmetric_and_context_is_used():
    torch.manual_seed(1)
    model = SemanticVerifier(8, 4)
    p, h, pm, hm = inputs()
    actual = model(p, h, pm, hm).logits
    assert not torch.equal(actual, model(h, p, hm, pm).logits)
    assert not torch.equal(actual, model(p.flip(0), h, pm.flip(0), hm).logits)
    # Token permutations of already-contextualized states preserve pooling;
    # sentence-order understanding must come from the contextual encoder.
    torch.testing.assert_close(actual, model(p.flip(1), h, pm.flip(1), hm).logits)


def test_invalid_shapes_masks_and_active_nonfinite_fail():
    model = SemanticVerifier(8, 4)
    p, h, pm, hm = inputs()
    for bad in (float('nan'), float('inf'), -float('inf')):
        changed = p.clone()
        changed[0, 0, 0] = bad
        with pytest.raises(ValueError, match='nonfinite active'):
            model(changed, h, pm, hm)
    with pytest.raises(ValueError, match='matching bool mask'):
        model(p, h, pm.long(), hm)
    with pytest.raises(ValueError, match='batch, dtype and device'):
        model(p, h[:1], pm, hm[:1])
    with pytest.raises(ValueError, match='positive dimensions'):
        SemanticVerifier(alignment='unknown')


def test_default_parameter_budget_and_native_label_order():
    model = SemanticVerifier()
    assert sum(p.numel() for p in model.parameters()) == 231043
    assert LABELS == ('entailment', 'neutral', 'contradiction')
    assert model.config == {'input_dim': 256, 'width': 128, 'alignment': 'softmax'}
