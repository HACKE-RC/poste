import copy
import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from otp_specialist import joint_context_evaluate as module
from otp_specialist.experiment import sha256, write_json, write_rows


def protocol():
    return json.loads((Path(__file__).parents[1]/'experiments/joint_context_v10.json').read_text())


def test_protocol_freezes_context_matrix_full_fit_and_gates():
    item = protocol()
    module.validate_protocol(item)
    for section, key, value in [('evaluation', 'window_max_tokens', [512]),
                                ('evaluation', 'expected_new_predictions', 3248),
                                ('evaluation', 'threshold', .4), ('training', 'extra_batch_documents', 0)]:
        bad = copy.deepcopy(item); bad[section][key] = value
        with pytest.raises(ValueError, match='contract'):
            module.validate_protocol(bad)
    bad = copy.deepcopy(item)
    bad['evaluation']['training_fit']['total_messages'] = 8304
    with pytest.raises(ValueError, match='contract'):
        module.validate_protocol(bad)


def passing_summaries():
    summaries = {cell: {} for cell in module.CELLS}
    for cell in module.CELLS:
        for cap in module.CONTEXTS:
            summaries[cell][str(cap)] = {
                name: {'correct_actions': count, 'correct_positive_actions': 60,
                       'wrong_nonempty_actions': 15, 'no_code_false_positives': 10, 'proposal_recall': 1.}
                for name, count in [('natural-dev', 98 if cell == 'extra_common' else 102),
                                    ('v2-dev1024', 1000), ('evidence-dev', 201), ('mechanism', 33)]}
    return summaries, {name: {'proposal_recall': 1.} for name in module.DATASETS}


def test_only_2048_candidate_can_pass_and_512_floors_are_descriptive():
    summaries, frozen = passing_summaries()
    for cell in module.CELLS:
        for dataset in module.DATASETS:
            summaries[cell]['512'][dataset]['correct_actions'] = 0
            summaries[cell]['512'][dataset]['proposal_recall'] = 0.
    result = module.advancement(summaries, frozen, True)
    assert result['selected_development_candidate'] == {'cell': 'extra_evidence', 'max_tokens': 2048}
    summaries['extra_evidence']['2048']['natural-dev']['correct_actions'] = 101
    summaries['extra_evidence']['512']['natural-dev']['correct_actions'] = 120
    assert module.advancement(summaries, frozen, True)['selected_development_candidate'] is None


@pytest.mark.parametrize('cell,dataset,key,value', [
    ('extra_evidence', 'natural-dev', 'correct_actions', 101),
    ('extra_common', 'natural-dev', 'correct_actions', 99),
    ('extra_evidence', 'natural-dev', 'correct_positive_actions', 59),
    ('extra_evidence', 'natural-dev', 'wrong_nonempty_actions', 16),
    ('extra_common', 'natural-dev', 'wrong_nonempty_actions', 14),
    ('extra_evidence', 'natural-dev', 'no_code_false_positives', 11),
    ('extra_common', 'natural-dev', 'no_code_false_positives', 9),
    ('extra_evidence', 'v2-dev1024', 'correct_actions', 999),
    ('extra_evidence', 'evidence-dev', 'correct_actions', 200),
    ('extra_evidence', 'mechanism', 'correct_actions', 32),
    ('extra_common', 'evidence-dev', 'proposal_recall', .99),
    ('extra_evidence', 'mechanism', 'proposal_recall', None),
])
def test_each_2048_absolute_relative_and_both_cell_proposal_gate(cell, dataset, key, value):
    summaries, frozen = passing_summaries()
    summaries[cell]['2048'][dataset][key] = value
    result = module.advancement(summaries, frozen, True)
    assert not result['all_passed'] and result['selected_development_candidate'] is None


def test_any_processing_failure_blocks_selection_without_altering_scores():
    summaries, frozen = passing_summaries(); before = copy.deepcopy(summaries)
    result = module.advancement(summaries, frozen, False)
    assert summaries == before
    assert not result['gates']['processing_complete']['passed']
    assert result['selected_development_candidate'] is None


def test_global_gate_requires_both_final_cells_and_finite_shared_budget(tmp_path):
    pp, cp = tmp_path/'protocol.json', tmp_path/'config.json'
    pp.write_text(json.dumps(protocol()))
    config = {'recipe': module.RECIPE, 'cells': {'extra_common': 'common_replay', 'extra_evidence': 'evidence_train'},
              'steps': 1000, 'execution_only_canary': False, 'training_budget_seconds': 600,
              'head_learning_rate': .001, 'encoder_learning_rate': 1e-5,
              'protocol_sha256': sha256(pp), 'determinism': module.retention.DETERMINISM}
    cp.write_text(json.dumps(config))
    complete = {'complete': True, 'sources_unchanged': True, 'inputs_unchanged': True,
                'execution_only_canary': False, 'development_evaluation_performed': False,
                'config_sha256': sha256(cp), 'protocol_sha256': sha256(pp), 'completed_models': 2,
                'cells': {cell: {} for cell in module.CELLS}, 'training_seconds': 100.,
                'determinism': module.retention.DETERMINISM}
    module.validate_global(config, complete, pp, cp)
    for field, value in [('complete', False), ('completed_models', 1), ('training_seconds', float('nan')),
                         ('training_seconds', 600.1), ('execution_only_canary', True),
                         ('protocol_sha256', 'changed'), ('sources_unchanged', False), ('cells', {'extra_evidence': {}})]:
        with pytest.raises(ValueError, match='both completed'):
            module.validate_global(config, {**complete, field: value}, pp, cp)
    bad = copy.deepcopy(config); bad['cells']['extra_common'] = 'evidence_train'
    with pytest.raises(ValueError, match='both completed'):
        module.validate_global(bad, complete, pp, cp)


def test_checkpoint_schema_exactly_matches_training_owner():
    from otp_specialist.joint_context_train import cell_metadata
    cohorts = {name: [{'id': name+'-1'}] for name in module.FIT_COHORTS}
    anchor = {'cache_sha256': 'cache', 'checkpoint_sha256': 'anchor'}
    config = {'recipe': module.RECIPE, 'steps': 1000, 'protocol_sha256': module.PROTOCOL_SHA,
              'anchor': anchor, 'cohorts': {name: {'ids': [r['id'] for r in rows]} for name, rows in cohorts.items()}}
    for cell in module.CELLS:
        assert module.checkpoint_metadata(cell, module.PROTOCOL_SHA, 'config', cohorts, anchor) == cell_metadata(cell, config, 'config')


def test_preflight_never_loads_model_or_creates_success_directory(monkeypatch, tmp_path):
    monkeypatch.setattr(module, 'prepare', lambda *args: ({}, {}, {}, {}, {}, {}, {}, {}))
    monkeypatch.setattr(module, 'load_checkpoint', lambda *args: pytest.fail('preflight loaded model'))
    result = module.run(tmp_path, tmp_path/'out', tmp_path/'protocol', tmp_path/'training', preflight_only=True)
    assert result['model_calls'] == 0 and result['expected_new_predictions'] == 6496
    assert result['training_fit_messages'] == 16304
    assert not (tmp_path/'out').exists()


def test_incomplete_training_prevents_any_development_read(monkeypatch, tmp_path):
    def fail(*args):
        raise ValueError('both finals incomplete')
    monkeypatch.setattr(module, 'capture_training', fail)
    monkeypatch.setattr(module, 'capture_controls', lambda *args: pytest.fail('development read before training gate'))
    with pytest.raises(ValueError, match='both finals'):
        module.run(tmp_path, tmp_path/'out', tmp_path/'protocol', tmp_path/'training', preflight_only=True)
    failure = json.loads((tmp_path/'out/preflight-failure.json').read_text())
    assert failure['model_calls'] == 0 and not failure['complete']


def test_full_source_context_gate_rejects_2049_without_truncation():
    tokenizer = SimpleNamespace(encode=lambda text: SimpleNamespace(input_ids=list(range(len(text)))))
    datasets = {'test': ([{'id': 'within', 'text': 'x'*2048}], {})}
    assert module.source_lengths(datasets, tokenizer) == {'test': {'within': 2048}}
    datasets['test'][0].append({'id': 'overflow', 'text': 'x'*2049})
    with pytest.raises(ValueError, match='exceeds2048'):
        module.source_lengths(datasets, tokenizer)
    assert len(datasets['test'][0][1]['text']) == 2049


def test_matched_data_and_within_checkpoint_context_comparisons_are_separate():
    span = {'start': 0, 'end': 2, 'text': 'é９', 'purpose': 'auth', 'status': 'current', 'eligible': True}
    row = {'id': 'a', 'text': 'é９', 'spans': [span]}
    correct = [{'id': 'a', 'spans': [{**span, 'score': .9}], 'proposals': [{**span, 'score': .9}]}]
    wrong = [{'id': 'a', 'spans': [], 'proposals': [{**span, 'score': .1}]}]
    datasets = {name: ([row], {}) for name in module.DATASETS}
    lengths = {name: {'a': 6} for name in datasets}
    predictions = {(cell, cap, name): copy.deepcopy(correct if cell == 'extra_evidence' and cap == 2048 else wrong)
                   for cell in module.CELLS for cap in module.CONTEXTS for name in datasets}
    frozen = {('audited_teacher_auxiliary', name): correct for name in datasets}
    result = module.aggregate(datasets, predictions, frozen, lengths, True)
    assert result['matched_extra_data']['2048']['natural-dev']['all']['paired']['candidate_only_correct'] == 1
    assert result['matched_extra_data']['512']['natural-dev']['all']['paired']['candidate_only_correct'] == 0
    assert result['within_checkpoint_context']['extra_evidence']['natural-dev']['all']['paired']['candidate_only_correct'] == 1
    assert result['advancement']['selected_development_candidate'] is None


def test_observer_preserves_partial_failure_and_receives_actual_context(monkeypatch, tmp_path):
    seen = []
    class Proxy:
        batches = ['attempted']
        def __init__(self, *args, **kwargs):
            seen.append(kwargs)
        def partial_snapshot(self):
            return {'attempted': 1}
    def fail(*args, **kwargs):
        assert kwargs['max_tokens'] == 2048 and kwargs['overlap_tokens'] == 64
        raise RuntimeError('mock inference failure')
    monkeypatch.setattr(module, 'ObservationProxy', Proxy)
    monkeypatch.setattr(module, 'evaluate_dataset', fail)
    item = {}
    with pytest.raises(RuntimeError, match='mock inference'):
        module.evaluate_pass(object(), object(), [], {}, {}, tmp_path/'attempt', {},
                             cap=2048, device='cpu', threads=1, item=item)
    assert seen == [{'max_tokens': 2048, 'overlap_tokens': 64}]
    assert json.loads((tmp_path/'attempt.observations-partial.json').read_text()) == {'attempted': 1}
    assert item['observation_encode_batches'] == 1


def test_2048_success_requires_one_whole_source_window(monkeypatch, tmp_path):
    class Proxy:
        batches = []
        def __init__(self, *args, **kwargs):
            pass
        def partial_snapshot(self):
            return {}
        def finalize(self, predictions):
            return [{'id': 'a', 'windows': [{}, {}]}]
    monkeypatch.setattr(module, 'ObservationProxy', Proxy)
    monkeypatch.setattr(module, 'evaluate_dataset', lambda *args, **kwargs: {})
    rows = [{'id': 'a', 'text': 'source', 'spans': []}]
    predictions = [{'id': 'a', 'spans': [], 'window_count': 2}]
    target = tmp_path/'attempt'
    write_rows(target.with_suffix('.jsonl'), predictions)
    write_json(target.with_suffix('.metrics.json'), module.retention.validate_source_records(rows, predictions))
    with pytest.raises(ValueError, match='unexpectedly split'):
        module.evaluate_pass(object(), object(), rows, {}, {}, target, {},
                             cap=2048, device='cpu', threads=1, item={})
