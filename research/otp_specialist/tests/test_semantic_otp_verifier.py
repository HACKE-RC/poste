from copy import deepcopy
from types import SimpleNamespace
from unittest.mock import patch

import pytest
import torch
from torch import nn

from otp_specialist.pretrained import EttinConfig, EttinOTPModel
from otp_specialist.semantic_otp_verifier import DESCRIPTIONS, SemanticOTPVerifier
from otp_specialist.semantic_verifier import VerifierOutput


class StubBackbone(nn.Module):
    """Synthetic lookup only: no pretrained encoder or model download."""
    def __init__(self):
        super().__init__()
        self.embedding = nn.Embedding(32, 8)
        self.config = SimpleNamespace(hidden_size=8, max_position_embeddings=64,
                                      to_dict=lambda: {'model_type': 'modernbert', 'hidden_size': 8})
        self.calls = 0

    def forward(self, input_ids, attention_mask):
        self.calls += 1
        return SimpleNamespace(last_hidden_state=self.embedding(input_ids) * attention_mask[:, :, None])


class StubTokenizer:
    def __call__(self, texts, **kwargs):
        assert texts == list(DESCRIPTIONS)
        assert kwargs['truncation'] is False and kwargs['add_special_tokens'] is True
        # Distinct hypotheses, variable lengths and masked padding.
        ids = torch.zeros(11, 5, dtype=torch.long)
        mask = torch.zeros_like(ids)
        for i in range(11):
            seq = [1, 3 + i, 2] if i % 2 else [1, 3 + i, 20, 2]
            ids[i, :len(seq)] = torch.tensor(seq)
            mask[i, :len(seq)] = 1
        return {'input_ids': ids, 'attention_mask': mask}


@pytest.fixture(autouse=True)
def one_thread():
    previous = torch.get_num_threads()
    torch.set_num_threads(1)
    yield
    torch.set_num_threads(previous)


def make_model(chunk=32):
    torch.manual_seed(91)
    config = EttinConfig(byte_width=4, dropout=0., hf_config={'model_type': 'modernbert', 'hidden_size': 8})
    with patch('otp_specialist.pretrained.AutoModel.from_config', return_value=StubBackbone()):
        return SemanticOTPVerifier(config, verifier_config={'input_dim': 8, 'width': 4, 'alignment': 'softmax'},
                                   query_batch_size=chunk)


def batch():
    # One UTF-8 glyph uses several source bytes mapped to the SAME semantic
    # token; the second document includes padding. No entity/role gold fields.
    return {
        'input_ids': torch.tensor([[1, 3, 4, 5, 2], [1, 6, 7, 2, 0]]),
        'attention_mask': torch.tensor([[1, 1, 1, 1, 1], [1, 1, 1, 1, 0]], dtype=torch.bool),
        'byte_ids': torch.tensor([[240, 159, 140, 159, 32, 66, 65, 83, 73, 76],
                                  [65, 66, 32, 50, 51, 0, 0, 0, 0, 0]]),
        'byte_mask': torch.tensor([[1] * 10, [1] * 5 + [0] * 5], dtype=torch.bool),
        'byte_to_token': torch.tensor([[1, 1, 1, 1, 2, 3, 3, 3, 3, 3], [1, 1, 2, 2, 2, 0, 0, 0, 0, 0]]),
    }


def spans():
    return (torch.tensor([[0, 5], [3, 0]]), torch.tensor([[4, 10], [5, 1]]),
            torch.tensor([[True, True], [True, False]]))


def test_boundary_path_exact_and_classification_never_reencodes_source():
    model = make_model().eval()
    source = batch()
    expected = EttinOTPModel.encode(model, source)
    actual = model.encode(source)
    for key, value in vars(expected).items():
        torch.testing.assert_close(value, getattr(actual, key), rtol=0, atol=0)
    assert torch.equal(actual.byte_to_token, source['byte_to_token'])
    with pytest.raises(ValueError, match='Missing/stale'):
        model.classify(actual, *spans())
    model.refresh_descriptors(StubTokenizer())
    calls = model.backbone.calls
    result = model.classify(actual, *spans())
    assert model.backbone.calls == calls
    assert result['purpose_logits'].shape == (2, 2, 7)
    assert result['status_logits'].shape == (2, 2, 4)
    assert not result['purpose_logits'][1, 1].any()
    assert model.work_counts['completed_queries'] == 33
    assert model.work_counts['verifier_calls'] == 2
    assert model.work_counts['descriptor_rows'] == 11
    assert not any(k.startswith(('span_hidden.', 'purpose.', 'status.')) for k in model.state_dict())


def test_chunking_preserves_every_query_and_ranking_without_boundary_feedback():
    model = make_model(7).eval()
    model.refresh_descriptors(StubTokenizer())
    features = model.encode(batch())
    boundaries = features.boundary_logits.clone()
    seen = []
    class InspectVerifier(nn.Module):
        def forward(self, premise, hypothesis, p_mask, h_mask, candidates):
            assert len(premise) <= 7
            seen.extend(candidates.tolist())
            logits = premise.new_tensor([3., 1., -2.]).expand(len(premise), -1)
            return VerifierOutput(logits, p_mask.any(1) & h_mask.any(1), candidates.any(1))
    model.verifier = InspectVerifier()
    result = model.classify(features, *spans())
    expected = 3. - torch.logsumexp(torch.tensor([1., -2.]), 0)
    assert len(seen) == 33
    assert seen[:11] == [[False, True, False, False, False]] * 11
    assert seen[11:22] == [[False, False, False, True, False]] * 11
    assert seen[22:] == [[False, False, True, False, False]] * 11
    for key in ('purpose_logits', 'status_logits'):
        torch.testing.assert_close(result[key][spans()[2]], expected.expand_as(result[key][spans()[2]]))
    torch.testing.assert_close(features.boundary_logits, boundaries, rtol=0, atol=0)
    assert model.work_counts['attempted_queries'] == model.work_counts['completed_queries'] == 33


def test_real_verifier_chunk_invariance_and_finite_candidate_gradients():
    model = make_model(32)
    model.refresh_descriptors(StubTokenizer(), step=1)
    features = model.encode(batch())
    actual = model.classify(features, *spans())
    model.query_batch_size = 1
    reference = model.classify(features, *spans())
    for key in actual:
        torch.testing.assert_close(actual[key], reference[key], atol=2e-6, rtol=2e-6)
    loss = actual['purpose_logits'][spans()[2]].square().sum() + actual['status_logits'][spans()[2]].square().sum()
    loss.backward()
    assert torch.isfinite(model.backbone.embedding.weight.grad).all()
    assert model.backbone.embedding.weight.grad.abs().sum() > 0
    assert model.verifier.candidate_marker.grad.abs().sum() > 0
    with pytest.raises(ValueError, match='Missing/stale'):
        model.classify(features, *spans())


def test_chunk_128_matches_32_outputs_gradients_and_complete_query_accounting():
    # 15 candidates yield 165 queries: both settings cross chunk boundaries.
    # Backbone is only the synthetic lookup; no real encoder/model execution.
    source = {k: v.repeat(5, 1) for k, v in batch().items()}
    starts, ends, mask = (value.repeat(5, 1) for value in spans())
    results = []
    for chunk in (32, 128):
        model = make_model(chunk)
        model.refresh_descriptors(StubTokenizer(), step=0)
        features = model.encode(source)
        output = model.classify(features, starts, ends, mask)
        loss = sum(value[mask].square().sum() for value in output.values())
        loss.backward()
        results.append((output, {name: p.grad for name, p in model.named_parameters()}, model.work_counts))
    left, right = results
    for key in left[0]:
        torch.testing.assert_close(left[0][key], right[0][key], atol=2e-6, rtol=2e-6)
    for name, gradient in left[1].items():
        other = right[1][name]
        if gradient is None:
            assert other is None
        else:
            assert torch.isfinite(gradient).all() and torch.isfinite(other).all()
            torch.testing.assert_close(gradient, other, atol=2e-5, rtol=2e-5)
    for counts in (left[2], right[2]):
        assert counts['attempted_queries'] == counts['completed_queries'] == 165
        assert counts['source_encoder_calls'] == counts['descriptor_encoder_calls'] == 1
        assert counts['padded_interaction_elements'] == 165 * 5 * 5
    assert left[2]['verifier_calls'] == 6 and right[2]['verifier_calls'] == 2
    for invalid in (0, 129):
        with pytest.raises(ValueError, match='between 1 and 128'):
            make_model(invalid)


def test_training_cache_requires_refresh_per_step_and_detects_weight_changes():
    model = make_model()
    with pytest.raises(ValueError, match='nonnegative step'):
        model.refresh_descriptors(StubTokenizer())
    model.refresh_descriptors(StubTokenizer(), step=1)
    with pytest.raises(ValueError, match='already refreshed'):
        model.refresh_descriptors(StubTokenizer(), step=1)
    features = model.encode(batch())
    with torch.no_grad():
        model.backbone.embedding.weight.add_(.01)
    with pytest.raises(ValueError, match='Missing/stale'):
        model.classify(features, *spans())
    model.refresh_descriptors(StubTokenizer(), step=2)
    with pytest.raises(ValueError, match='Missing/stale'):
        model.classify(features, *spans())
    assert torch.isfinite(model.classify(model.encode(batch()), *spans())['purpose_logits']).all()


def test_eval_cache_invalidates_on_load_mode_and_device_apply():
    model = make_model().eval()
    model.refresh_descriptors(StubTokenizer())
    assert not model._descriptors['hidden'].requires_grad
    features = model.encode(batch())
    model.load_state_dict(deepcopy(model.state_dict()))
    with pytest.raises(ValueError, match='Missing/stale'):
        model.classify(features, *spans())
    model.refresh_descriptors(StubTokenizer())
    model.to('cpu')
    assert model._descriptors is None
    model.refresh_descriptors(StubTokenizer())
    model.train()
    assert model._descriptors is None


def test_failed_descriptor_refresh_cannot_fall_back_to_previous_cache():
    model = make_model().eval()
    model.refresh_descriptors(StubTokenizer())
    def empty(*args, **kwargs):
        return {'input_ids': torch.zeros(11, 1, dtype=torch.long),
                'attention_mask': torch.zeros(11, 1, dtype=torch.long)}
    with pytest.raises(ValueError, match='descriptor tokenization'):
        model.refresh_descriptors(empty)
    assert model._descriptors is None


def test_empty_candidates_have_zero_logits_without_descriptor_queries():
    model = make_model()
    features = model.encode(batch())
    for slots in (0, 1):
        starts = torch.zeros((2, slots), dtype=torch.long)
        result = model.classify(features, starts, starts, torch.zeros_like(starts, dtype=torch.bool))
        assert result['purpose_logits'].shape == (2, slots, 7)
        assert not result['purpose_logits'].any() and not result['status_logits'].any()
    assert model.work_counts['verifier_calls'] == 0


def test_invalid_coordinates_raise_and_masked_padding_never_becomes_query():
    model = make_model().eval()
    model.refresh_descriptors(StubTokenizer())
    features = model.encode(batch())
    starts, ends, mask = spans()
    starts[1, 1], ends[1, 1] = -9, 10000
    assert model.classify(features, starts, ends, mask)['purpose_logits'].shape == (2, 2, 7)
    mask[1, 1] = True
    with pytest.raises(ValueError, match='invalid source-byte'):
        model.classify(features, starts, ends, mask)


def test_nli_transplant_retains_only_encoder_and_verifier_and_resets_cache():
    model = make_model().eval()
    model.refresh_descriptors(StubTokenizer())
    original = deepcopy(model.state_dict())
    state = {k: v.clone() + .25 for k, v in original.items() if k.startswith(('backbone.', 'verifier.'))}
    payload = {'model_kind': 'semantic_nli_v1', 'label_order': ['entailment', 'neutral', 'contradiction'],
               'head_config': model.verifier.config, 'backbone_config': model.backbone.config.to_dict(),
               'model_state': state, 'step': 0}
    model.load_nli_weights(payload)
    assert model._descriptors is None
    for name, value in model.state_dict().items():
        assert torch.equal(value, state.get(name, original[name]))
    changed = deepcopy(payload)
    changed['backbone_config']['local_attention'] = 1
    with pytest.raises(ValueError, match='backbone configuration differs'):
        model.load_nli_weights(changed)
    payload['label_order'] = ['entailment', 'contradiction', 'neutral']
    with pytest.raises(ValueError, match='Incompatible NLI'):
        model.load_nli_weights(payload)
    assert len(model.prototype_spec['entries']) == 11
    assert len(model.prototype_spec['sha256']) == 64
