import copy
import json
from types import SimpleNamespace

import pytest
import torch

from otp_specialist import joint_context_fit as module


def row(name, statuses=('old', 'current'), *, repeated=False, distance='adjacent'):
    values = ('é９', 'é９' if repeated else 'A7')
    text = ' / '.join(values)
    start = len(values[0])+3
    spans = [{'start': begin, 'end': begin+len(value), 'text': value,
              'purpose': 'auth', 'status': status, 'eligible': status == 'current'}
             for begin, value, status in zip((0, start), values, statuses, strict=True)]
    return {'id': name, 'scene_id': name, 'text': text, 'spans': spans,
            'tags': ['distance:'+distance]}


def record(source, accepted):
    pl = torch.full((1, 2, 7), -20.)
    sl = torch.full((1, 2, 4), -20.)
    pl[:, :, 0] = 20.
    for i, decision in enumerate(accepted):
        sl[0, i, 0 if decision else 1] = 20.
    return module._row_record(source, {'purpose_logits': pl, 'status_logits': sl})


def test_source_order_distinct_security_and_repeated_membership_are_gold_defined():
    first = row('a'); first['spans'].reverse()
    second = row('b', ('current', 'old'))
    repeated = row('r', repeated=True)
    other = row('other'); other['spans'][0]['purpose'] = 'reference'
    three = row('three'); three['spans'].append(copy.deepcopy(three['spans'][0]))
    groups = module.source_groups([first, second, repeated, other, three])
    assert [x['id'] for x in groups['old_first']] == ['a']
    assert [x['id'] for x in groups['current_first']] == ['b']
    assert [x['id'] for x in groups['repeated_literal']] == ['r']
    assert sum(map(len, groups.values())) == 3


def test_prefixed_distance_tags_and_equal_orientation_macro_are_distinct_from_pooling():
    rows = [row('a'), row('b'), row('c', ('current', 'old'))]
    records = [record(rows[0], [False, True]), record(rows[1], [False, True]),
               record(rows[2], [False, False])]
    result = module.binding_diagnostics(rows, records, enforce_registered=False)
    old_current = result['old_current']
    assert result['inventory']['old_first']['distance_tags'] == {'adjacent': 2}
    assert old_current['pooled']['adjacent']['messages'] == 3
    assert old_current['pooled']['distant']['messages'] == 0
    assert old_current['pooled']['all']['joint_rate'] == pytest.approx(2/3)
    assert old_current['equal_orientation_macro_joint_rate']['all'] == .5
    assert old_current['equal_orientation_macro_joint_rate']['adjacent'] == .5
    assert old_current['equal_orientation_macro_joint_rate']['distant'] is None


def test_registered_source_inventory_requires_224_rows_per_distance():
    rows = []
    for group, count in module.EXPECTED_PAIRS.items():
        statuses = module.PAIR_STATUS.get(group, ('current', 'current'))
        for i in range(count):
            source = row(f'{group}-{i}', statuses, repeated=group == 'repeated_literal',
                         distance='adjacent' if i % 2 == 0 else 'distant')
            source['scene_id'] = f'pair-{i % 192}' if group in ('old_first', 'current_first') else f'{group}-{i % 64}'
            rows.append(source)
    inventory = module.binding_inventory(rows)
    assert sum(inventory[k]['distance_tags']['adjacent'] for k in ('old_first', 'current_first')) == 224
    rows[0]['tags'] = ['adjacent']
    with pytest.raises(ValueError, match='inventory'):
        module.binding_inventory(rows)


def test_failed_invalid_target_is_unknown_not_a_favorable_rejection():
    rows = [row('failed'), row('scored')]
    records = [module._failed_record(rows[0], 'RuntimeError'), record(rows[1], [True, True])]
    result = module.binding_diagnostics(rows, records, enforce_registered=False)['old_current']['pooled']['all']
    assert result['messages'] == 2 and result['failed_messages'] == 1
    assert result['invalid_value_acceptance_rate'] == 1.
    assert result['invalid_value_missing_targets'] == 1
    assert result['invalid_value_acceptance_rate_lower_bound'] == .5
    assert result['invalid_value_acceptance_rate_upper_bound'] == 1.
    assert result['current_value_recall'] == 1.
    assert result['current_value_recall_lower_bound'] == .5
    assert result['joint_rate'] == 0.
    observed = result['observed_occurrence_fit']
    assert observed['documents'] == 2 and observed['scored_candidates'] == 2
    assert observed['missing_candidate_predictions'] == 2


def test_all_missing_invalid_predictions_have_no_observed_rate():
    source = row('failed')
    result = module._pair_metrics([source], {'failed': module._failed_record(source, 'RuntimeError')})
    assert result['invalid_value_acceptance_rate'] is None
    assert result['invalid_value_acceptance_rate_lower_bound'] == 0.
    assert result['invalid_value_acceptance_rate_upper_bound'] == 1.
    assert result['joint_rate'] == 0.


def test_both_current_and_invalid_controls_require_every_value_decision():
    rows = [row('two', ('current', 'current')), row('example', ('example', 'current')),
            row('old', ('old', 'old'))]
    records = [record(rows[0], [True, False]), record(rows[1], [False, True]), record(rows[2], [False, False])]
    result = module.binding_diagnostics(rows, records, enforce_registered=False)['controls']
    assert result['both_current']['all']['joint_success'] == 0
    assert result['both_current']['all']['current_value_recall'] == .5
    assert result['example_first']['all']['joint_success'] == 1
    assert result['both_old']['all']['joint_success'] == 1


def test_repeat_stable_false_suppression_is_consistent_but_incorrect():
    rows = [row('current', ('current', 'current'), repeated=True),
            row('old', ('old', 'old'), repeated=True, distance='distant')]
    records = [record(r, [False, False]) for r in rows]
    repeat = module.binding_diagnostics(rows, records, enforce_registered=False)['repeated_literal']
    assert repeat['all']['predicted_acceptance_consistent'] == 2
    assert repeat['all']['deduplicated_annotated_value_action_correct'] == 1
    assert repeat['by_status']['current/current']['every_occurrence_eligibility_correct'] == 0
    assert repeat['by_status']['old/old']['every_occurrence_eligibility_correct'] == 1
    assert repeat['by_distance']['adjacent']['messages'] == 1
    assert repeat['by_distance']['distant']['messages'] == 1


def test_source_identity_join_rejects_duplicates_and_reordering():
    rows = [row('a'), row('b')]
    records = [record(r, [False, True]) for r in rows]
    for bad in (records[::-1], records[:1], [records[0], records[0]]):
        with pytest.raises(ValueError, match='omitted, reordered or duplicated'):
            module.binding_diagnostics(rows, bad, enforce_registered=False)


def test_oracle_record_keeps_unicode_offsets_and_empty_rows():
    source = row('unicode')
    result = record(source, [False, True])
    assert [(c['start'], c['end'], c['text']) for c in result['candidates']] == [(0, 2, 'é９'), (5, 7, 'A7')]
    assert result['all_annotated_eligibility_decisions_correct']
    empty = {**source, 'spans': []}
    assert module._row_record(empty, None)['purpose_ce'] == 0.
    with pytest.raises(ValueError, match='presence'):
        module._row_record(source, None)
    with pytest.raises(ValueError, match='omitted or padded'):
        module._row_record(source, {'purpose_logits': torch.zeros(1, 3, 7), 'status_logits': torch.zeros(1, 3, 4)})


def test_full_source_fit_keeps_entire_failed_batch_and_durable_trace(monkeypatch, tmp_path):
    cohorts = {'common_replay': [row('c0'), row('c1')], 'expanded_teacher': [row('a')],
               'evidence_train': [row('e')]}
    monkeypatch.setattr(module, 'binding_inventory', lambda *args, **kwargs: {})
    monkeypatch.setattr(module, 'binding_diagnostics', lambda *args, **kwargs: {})
    called = []
    def batch(tokenizer, rows, device, max_tokens):
        called.append(([r['id'] for r in rows], max_tokens))
        return rows
    def forward(model, batch, rows):
        if rows[0]['id'] == 'c0':
            raise RuntimeError('mock batch failure')
        return None, [{'purpose_logits': torch.zeros(1, 2, 7), 'status_logits': torch.zeros(1, 2, 4)} for r in rows]
    monkeypatch.setattr(module, 'full_source_batch', batch)
    monkeypatch.setattr(module, 'forward_documents', forward)
    trace = tmp_path/'trace.jsonl'
    result = module.training_fit(SimpleNamespace(eval=lambda: None), object(), cohorts,
                                 cell='extra_common', device='cpu', trace_path=trace)
    assert all(cap == 1024 for _, cap in called)
    summary = result['common_replay']['summary']
    assert summary['documents'] == summary['failed_documents'] == 2
    assert summary['missing_candidate_predictions'] == 4
    assert summary['all_annotated_eligibility_decisions_correct_rate'] == 0.
    assert result['evidence_train']['in_sample'] is False
    assert result['expanded_teacher']['in_sample'] is True
    saved = [json.loads(line) for line in trace.read_text().splitlines()]
    assert [r['id'] for r in saved] == ['c0', 'c1', 'a', 'e']
    assert [r['error'] for r in saved[:2]] == ['RuntimeError', 'RuntimeError']
    with pytest.raises(FileExistsError):
        module.training_fit(SimpleNamespace(eval=lambda: None), object(), cohorts,
                            cell='extra_common', device='cpu', trace_path=trace)
