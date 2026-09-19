"""Offline observation parity and coordinate checks; no trained model calls."""
import copy
from types import SimpleNamespace

import numpy as np
import pytest
import torch

from otp_specialist.decoding import decode_spans
from otp_specialist.inference import predict_rows
from otp_specialist.status_weight_observe import (
    ObservationProxy, boundary_confidence, reconcile_observations, stripped_predictions, verify_winners,
)
from otp_specialist.tags import B, I, L, O, U
from otp_specialist.tokenization import ByteBPETokenizer, SourceMetadata
from test_encoder_adaptation_train import setup


class SyntheticModel:
    def __init__(self):
        self.calls = 0
        self.last_result = None

    def eval(self):
        return self

    def encode(self, inputs):
        self.calls += 1
        scores = torch.full((*inputs['byte_ids'].shape, 5), -8.)
        scores[..., O] = 8.
        for i, source in enumerate(inputs['metadata']):
            start = None
            for position, char in enumerate(source.text + ' '):
                if char.isdigit() or char == 'é':
                    if start is None:
                        start = position
                elif start is not None:
                    left, right = source.byte_span(start, position)
                    scores[i, left:right] = -8.
                    scores[i, left:right, I] = 8.
                    if right - left == 1:
                        scores[i, left, U] = 9.
                    else:
                        scores[i, left, B] = scores[i, right-1, L] = 9.
                    start = None
        return SimpleNamespace(boundary_logits=scores, sources=inputs['metadata'])

    def classify(self, features, starts, ends, mask):
        shape = starts.shape
        purpose, status = torch.zeros(*shape, 7), torch.zeros(*shape, 4)
        purpose[..., 0], status[..., 0] = 4., 3.
        for i, source in enumerate(features.sources):
            if source.text.startswith('old'):
                status[i, :, 1] = 8.
        self.last_result = {'purpose_logits': purpose, 'status_logits': status}
        return self.last_result


def test_random_model_same_product_rng_state_and_parameter_tensors(setup):
    model, tokenizer, rows = setup
    state = {k: v.clone() for k, v in model.state_dict().items()}
    torch.manual_seed(91)
    original = predict_rows(model, tokenizer, rows, batch_size=2)
    expected_rng = torch.get_rng_state().clone()
    torch.manual_seed(91)
    proxy = ObservationProxy(model, tokenizer, rows)
    observed = predict_rows(proxy, tokenizer, rows, batch_size=2)
    assert stripped_predictions(observed) == stripped_predictions(original)
    assert torch.equal(torch.get_rng_state(), expected_rng)
    assert all(torch.equal(v, state[k]) for k, v in model.state_dict().items())
    records = proxy.finalize(observed)
    assert [r['id'] for r in records] == [r['id'] for r in rows]
    assert all(len(o['purpose_probabilities']) == 7 and len(o['status_probabilities']) == 4
               for r in records for w in r['windows'] for o in w['observations'])


def test_unicode_repeats_empty_source_multiple_windows_and_original_objects():
    rows = [{'id': 'repeat', 'text': 'aaaaa é９ bbbbb 1234 ccccc é９ ddddd'},
            {'id': 'same', 'text': 'aaaaa é９ bbbbb 1234 ccccc é９ ddddd'},
            {'id': 'empty', 'text': ''}, {'id': 'none', 'text': 'nothing'}]
    tokenizer = ByteBPETokenizer.train([r['text'] for r in rows], vocab_size=256)
    model = SyntheticModel()
    before = predict_rows(model, tokenizer, rows, batch_size=2, max_tokens=16, overlap_tokens=8)
    calls = model.calls
    proxy = ObservationProxy(model, tokenizer, rows, 16, 8)
    after = predict_rows(proxy, tokenizer, rows, batch_size=2, max_tokens=16, overlap_tokens=8)
    assert model.calls == 2*calls and stripped_predictions(after) == stripped_predictions(before)
    output = proxy.finalize(after)
    for row, record in zip(rows, output, strict=True):
        assert record['windows'][0]['start'] == 0 and record['windows'][-1]['end'] == len(row['text'])
        for window in record['windows']:
            for item in window['observations']:
                assert row['text'][item['start']:item['end']] == item['text']
    values = [w for w in output[0]['winners'] if w['text'] == 'é９' and w['complete']]
    assert len(values) == 2 and values[0]['start'] != values[1]['start']
    assert not output[2]['winners'] and not output[3]['winners']
    # A direct proxy call returns the exact original classifier dictionary.
    single = ObservationProxy(model, tokenizer, [rows[3]])
    batch = tokenizer.encode_batch([rows[3]['text']])
    features = single.encode(batch)
    result = single.classify(features, torch.zeros(1,1,dtype=torch.long), torch.ones(1,1,dtype=torch.long),
                             torch.zeros(1,1,dtype=torch.bool))
    assert result is model.last_result


def test_boundary_confidence_exactly_matches_decoder_for_utf8_and_single_byte():
    source = SourceMetadata.from_text('é９ 8')
    logits = np.full((1, len(source.utf8_bytes), 5), -5., dtype=np.float32)
    logits[..., O] = 4.
    for start, end in [(0,2),(3,4)]:
        a,b = source.byte_span(start,end)
        logits[0,a:b] = -5.
        logits[0,a:b,I] = 6.
        if b-a == 1:
            logits[0,a,U] = 9.
        else:
            logits[0,a,B] = logits[0,b-1,L] = 9.
    spans = decode_spans(logits, [source])[0]
    assert len(spans) == 2
    for s in spans:
        assert boundary_confidence(logits[0], s.start_byte, s.end_byte) == s.confidence


def test_interior_edge_cannot_supply_score_role_or_probabilities_and_ties_keep_first():
    old = {'start': 4, 'end': 8, 'text': '1234', 'purpose': 'auth', 'status': 'old',
           'score': .1, 'boundary_score': .8, 'complete': True, 'purpose_probabilities': [1.]*7}
    edge = {**old, 'score': .99, 'status': 'current', 'complete': False, 'purpose_probabilities': [0.]*7}
    windows = [{'window_index': 0, 'observations': [edge]}, {'window_index': 1, 'observations': [old]},
               {'window_index': 2, 'observations': [{**old, 'status': 'example'}]}]
    result = reconcile_observations(windows)
    assert result[0]['window_index'] == 1 and result[0]['status'] == 'old' and result[0]['score'] == .1
    only_partial = reconcile_observations(windows[:1])
    assert only_partial[0]['merge_disposition'] == 'unresolved' and only_partial[0]['window_indices'] == [0]
    accepted = {k: old[k] for k in ('start','end','text','purpose','status','score','boundary_score')}
    verify_winners(result, {'spans': [accepted], 'proposals': [accepted], 'unresolved': []})
    with pytest.raises(ValueError, match='score'):
        verify_winners(result, {'spans': [{**accepted, 'score': .99}], 'proposals': [accepted], 'unresolved': []})


def test_queue_mismatch_missing_windows_and_duplicate_ids_fail_closed():
    tokenizer = ByteBPETokenizer.train(['1234'], vocab_size=256)
    row = {'id': 'a', 'text': '1234'}
    with pytest.raises(ValueError, match='unique'):
        ObservationProxy(SyntheticModel(), tokenizer, [row,row])
    proxy = ObservationProxy(SyntheticModel(), tokenizer, [row])
    with pytest.raises(ValueError, match='queue'):
        proxy.encode(tokenizer.encode_batch(['5678']))
    with pytest.raises(ValueError, match='Incomplete'):
        proxy.finalize([{'id':'a','spans':[]}])


def test_worker_failure_is_recorded_with_whole_source_denominator():
    class Broken(SyntheticModel):
        def classify(self, *args):
            raise RuntimeError('synthetic worker failure')
    rows = [{'id': 'x', 'text': '1234'}, {'id': 'y', 'text': ''}]
    tokenizer = ByteBPETokenizer.train(['1234'], vocab_size=256)
    proxy = ObservationProxy(Broken(), tokenizer, rows)
    predictions = predict_rows(proxy, tokenizer, rows, batch_size=2)
    records = proxy.finalize(predictions)
    assert len(records) == 2 and all(r['errors'] == ['RuntimeError'] for r in records)
    assert all(p['error'] == 'RuntimeError' for p in predictions)


def test_decoder_failure_between_encode_classify_does_not_poison_next_batch(monkeypatch):
    import otp_specialist.inference as inference
    rows = [{'id': str(i), 'text': '1234'} for i in range(4)]
    tokenizer = ByteBPETokenizer.train(['1234'], vocab_size=256)
    original = inference.decode_spans
    calls = 0
    def fail_first(*args, **kwargs):
        nonlocal calls
        calls += 1
        if calls == 1:
            raise ValueError('synthetic decoder failure')
        return original(*args, **kwargs)
    monkeypatch.setattr(inference, 'decode_spans', fail_first)
    proxy = ObservationProxy(SyntheticModel(), tokenizer, rows)
    predictions = inference.predict_rows(proxy, tokenizer, rows, batch_size=2)
    observed = proxy.finalize(predictions)
    assert all(p.get('error') == 'ValueError' for p in predictions[:2])
    assert all(not p.get('error') and p['spans'] for p in predictions[2:])
    assert all(r['errors'] == ['unclassified_after_encode'] for r in observed[:2])
    assert all(not r['errors'] for r in observed[2:])


def test_training_oracle_fit_preserves_all_rows_and_has_no_product_boundary_score(setup):
    from otp_specialist.status_weight_observe import training_fit
    model, tokenizer, rows = setup
    fitted = training_fit(model, tokenizer, {'common_replay': rows}, device='cpu', batch_size=2)['common_replay']
    assert len(fitted['records']) == 3 and fitted['summary']['empty_trivially_correct'] == 1
    assert fitted['summary']['purpose']['candidates'] == fitted['summary']['status']['candidates'] == 3
    assert all('boundary_score' not in c for r in fitted['records'] for c in r['candidates'])
    assert all(r['purpose_ce'] >= 0 and r['status_ce'] >= 0 for r in fitted['records'])
