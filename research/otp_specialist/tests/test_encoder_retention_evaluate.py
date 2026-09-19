import copy
import json
from pathlib import Path

import pytest

from otp_specialist import encoder_retention_evaluate as module
from otp_specialist.experiment import sha256


def protocol():
    return json.loads((Path(__file__).parents[1] / 'experiments/encoder_retention_v6b.json').read_text())


def test_exact_registered_profile_and_operating_contract():
    item = protocol()
    module.validate_protocol(item)
    item['profiles']['purpose_kl']['purpose_kl_weight'] = .5
    with pytest.raises(ValueError, match='contract'):
        module.validate_protocol(item)


def test_outer_extra_wrappers_are_checked_without_requiring_inner_equality(monkeypatch):
    monkeypatch.setattr(module, 'runtime_hashes', lambda: {'inference.py': 'i', 'model.py': 'm'})
    inner = {'inference.py': 'i', 'model.py': 'm'}
    outer = {**inner, 'wrapper.py': 'w'}
    campaign = {'runtime_before': outer, 'runtime_after': outer, 'preserved': 123}
    provenance = {'runtime_before': inner, 'runtime_after': inner}
    view = module.projected_runtime(campaign, provenance, {**outer, 'new.py': 'n'})
    assert view['runtime_before'] == inner
    assert view['preserved'] == 123 and campaign['runtime_before'] == outer
    for name in outer:
        bad = {**outer, name: 'changed'}
        with pytest.raises(ValueError, match='runtime layer'):
            module.projected_runtime(campaign, provenance, bad)
    with pytest.raises(ValueError, match='runtime layer'):
        module.projected_runtime(campaign, {'runtime_before': {'inference.py': 'i'},
                                           'runtime_after': {'inference.py': 'i'}}, outer)


def gold_and_prediction():
    span = {'start': 2, 'end': 4, 'text': 'é９', 'purpose': 'auth', 'status': 'current', 'eligible': True}
    gold = [{'id': 'a', 'text': 'a é９ z', 'spans': [span]}]
    predicted = {'start': 2, 'end': 4, 'text': 'é９', 'score': .8, 'boundary_score': .95,
                 'purpose': 'auth', 'status': 'current'}
    return gold, [{'id': 'a', 'spans': [predicted], 'proposals': [predicted], 'unresolved': []}]


def test_failed_rows_stay_in_accounting_and_source_spans_are_unicode_exact():
    rows, predictions = gold_and_prediction()
    assert module.validate_source_records(rows, predictions)['summary']['correct_actions'] == 1
    failed = [{'id': 'a', 'spans': [], 'error': 'device failed'}]
    summary = module.validate_source_records(rows, failed)['summary']
    assert summary['messages'] == summary['failure_messages'] == summary['false_negative_codes'] == 1
    for field in ('spans', 'proposals', 'unresolved'):
        invalid = copy.deepcopy(predictions)
        invalid[0][field] = [{'start': 2, 'end': 3, 'text': 'é９', 'score': .8}]
        with pytest.raises(ValueError, match='Source-invalid'):
            module.validate_source_records(rows, invalid)


@pytest.mark.parametrize('change', ['missing', 'duplicate', 'unknown', 'bad_score'])
def test_incomplete_or_malformed_output_never_drops_rows(change):
    rows, predictions = gold_and_prediction()
    if change == 'missing':
        predictions = []
    elif change == 'duplicate':
        predictions *= 2
    elif change == 'unknown':
        predictions[0]['id'] = 'other'
    else:
        predictions[0]['spans'][0]['score'] = float('nan')
    with pytest.raises(ValueError):
        module.validate_source_records(rows, predictions)


def profile_contract(tmp_path, profile='purpose_kl'):
    item = protocol()
    path = tmp_path / 'protocol.json'
    path.write_text(json.dumps(item))
    config = {'determinism': module.DETERMINISM, 'recipe': module.RECIPE, 'steps': 1000, 'execution_only_canary': False, 'seed': 17,
              'threshold': .5, 'head_learning_rate': .001, 'encoder_learning_rate': .00001,
              'weight_decay': .01, 'protocol_sha256': sha256(path),
              'order_sha256': item['training']['expected_order_sha256'],
              'encoder_retention': {'determinism': module.DETERMINISM, 'profile': profile, **item['profiles'][profile], 'temperature': 2.,
                                    'protocol_sha256': sha256(path),
                                    'anchors': {arm: {} for arm in module.ADAPTED_ARMS}}}
    arm = {'steps': 1000, 'trainable_parameters': module.PARAMETERS, 'trainable_tensors': 18,
           'frozen_tensors_unchanged': 49, 'initial_trainable_sha256': 'parent',
           'order_sha256': item['training']['expected_order_sha256']}
    completion = {'determinism': module.DETERMINISM, 'complete': True, 'execution_only_canary': False, 'development_evaluation_performed': False,
                  'inputs_unchanged': True, 'sources_unchanged': True,
                  'arms': {name: copy.deepcopy(arm) for name in module.ADAPTED_ARMS}}
    return path, item, config, completion


def test_each_pair_requires_final_parent_order_and_both_completed_arms(tmp_path):
    path, item, config, completion = profile_contract(tmp_path)
    module.validate_profile_config(path, item, 'purpose_kl', config, completion, 'parent')
    for field, value in [('steps', 4), ('execution_only_canary', True), ('head_learning_rate', .0001),
                         ('order_sha256', {'shared': 'wrong'}), ('protocol_sha256', 'other')]:
        bad = {**config, field: value}
        with pytest.raises(ValueError, match='fixed-final'):
            module.validate_profile_config(path, item, 'purpose_kl', bad, completion, 'parent')
    changed = copy.deepcopy(completion)
    changed['arms'][module.ADAPTED_ARMS[1]]['initial_trainable_sha256'] = 'other'
    with pytest.raises(ValueError, match='initialization'):
        module.validate_profile_config(path, item, 'purpose_kl', config, changed, 'parent')
    changed['arms'].pop(module.ADAPTED_ARMS[0])
    with pytest.raises(ValueError, match='fixed-final'):
        module.validate_profile_config(path, item, 'purpose_kl', config, changed, 'parent')


def test_profile_identity_and_temperature_are_not_user_tunable(tmp_path):
    path, item, config, completion = profile_contract(tmp_path)
    for field, value in [('profile', 'boundary_ce'), ('temperature', 1.), ('purpose_kl_weight', 0.)]:
        bad = copy.deepcopy(config)
        bad['encoder_retention'][field] = value
        with pytest.raises(ValueError, match='Profile configuration'):
            module.validate_profile_config(path, item, 'purpose_kl', bad, completion, 'parent')


def test_factorial_effects_use_four_fixed_cells_and_keep_null_recall():
    values = dict(zip(module.PROFILES, (10., 14., 16., 24.)))
    cells = {name: {metric: value for metric in module.METRICS} for name, value in values.items()}
    effects = module.factorial_effects(cells)['effects']['correct_actions']
    assert effects['purpose_main_difference'] == 6.
    assert effects['boundary_main_difference'] == 8.
    assert effects['interaction_difference'] == 4.
    cells['no_retention']['proposal_recall'] = None
    assert module.factorial_effects(cells)['effects']['proposal_recall'] is None
    cells.pop('boundary_ce')
    with pytest.raises(ValueError, match='four cells'):
        module.factorial_effects(cells)


def test_actual_boundary_confidence_is_validated():
    rows, predictions = gold_and_prediction()
    predictions[0]['spans'][0]['boundary_confidence'] = float('inf')
    with pytest.raises(ValueError, match='score'):
        module.validate_source_records(rows, predictions)


def test_boundary_only_has_no_unused_anchor(tmp_path):
    path, item, config, completion = profile_contract(tmp_path, 'boundary_ce')
    config['encoder_retention']['anchors'] = {}
    module.validate_profile_config(path, item, 'boundary_ce', config, completion, 'parent')
    metadata = module.expected_retention(item, sha256(path), 'boundary_ce', module.ADAPTED_ARMS[0], {})
    assert metadata['anchor_checkpoint_sha256'] is metadata['anchor_cache_sha256'] is None
    config['encoder_retention']['anchors'] = {arm: {} for arm in module.ADAPTED_ARMS}
    with pytest.raises(ValueError, match='anchor'):
        module.validate_profile_config(path, item, 'boundary_ce', config, completion, 'parent')


def global_contract(tmp_path):
    path = tmp_path / 'protocol.json'
    path.write_text(json.dumps(protocol()))
    config = {'determinism': module.DETERMINISM, 'mode': 'full', 'profiles': list(module.PROFILES), 'steps_per_arm': 1000,
              'execution_only_canary': False, 'protocol_sha256': sha256(path),
              'training_budget_seconds': 1200, 'development_evaluation_performed': False}
    config_path = tmp_path / 'config.json'
    config_path.write_text(json.dumps(config))
    completion = {'determinism': module.DETERMINISM, 'complete': True, 'execution_only_canary': False, 'config_sha256': sha256(config_path),
                  'protocol_sha256': sha256(path), 'sources_unchanged': True, 'inputs_unchanged': True,
                  'development_evaluation_performed': False, 'completed_training_arms': 8,
                  'training_seconds': 240., 'profiles': {name: {'checkpoints': {arm: 'sha' for arm in module.ADAPTED_ARMS}}
                                                        for name in module.PROFILES}}
    return path, config_path, config, completion


def test_global_gate_requires_all_eight_finals_before_inference(tmp_path):
    path, cp, config, complete = global_contract(tmp_path)
    module.validate_global_config(path, cp, config, complete)
    for field, value in [('complete', False), ('execution_only_canary', True), ('completed_training_arms', 5),
                         ('training_seconds', 1201), ('training_seconds', float('nan')),
                         ('sources_unchanged', False), ('config_sha256', 'other')]:
        with pytest.raises(ValueError, match='eight-model'):
            module.validate_global_config(path, cp, config, {**complete, field: value})
    bad = copy.deepcopy(complete)
    bad['profiles']['boundary_ce']['checkpoints'].pop(module.ADAPTED_ARMS[1])
    with pytest.raises(ValueError, match='All eight'):
        module.validate_global_config(path, cp, config, bad)


def test_detached_anchor_logits_are_bound_to_temperature_order_and_source():
    import hashlib
    import torch
    rows = [{'id': 'first', 'row_sha256': 'r1', 'logits': torch.ones(1, 7)},
            {'id': 'second', 'row_sha256': 'r2', 'logits': torch.empty(0, 7)}]
    ordered = hashlib.sha256(json.dumps([(r['id'], r['row_sha256']) for r in rows], sort_keys=True, ensure_ascii=False).encode()).hexdigest()
    anchor = {'checkpoint_sha256': 'checkpoint', 'spans': 1, 'ordered_common_rows_sha256': ordered,
              'logits_sha256': module.tensor_hash({r['id']: r['logits'] for r in rows})}
    payload = {'arm': 'arm', 'temperature': 2., 'checkpoint_sha256': 'checkpoint', 'input_sha256': {'raw': 'source'},
               'tokenizer_files': {'tokenizer.json': 'tokenizer'}, 'rows': rows, 'ordered_common_rows_sha256': ordered}
    args = (anchor, 'arm', {'raw': 'source'}, ['first', 'second'], {'tokenizer.json': 'tokenizer'})
    module.validate_anchor_payload(payload, *args)
    for field, value in [('temperature', 1.), ('input_sha256', {'raw': 'changed'}), ('rows', list(reversed(rows)))]:
        with pytest.raises(ValueError, match='payload'):
            module.validate_anchor_payload({**payload, field: value}, *args)
    changed = copy.deepcopy(payload)
    changed['rows'][0]['logits'][0, 0] = 2.
    with pytest.raises(ValueError, match='target tensors'):
        module.validate_anchor_payload(changed, *args)


def test_preflight_failure_preserves_state_and_never_loads_a_model(tmp_path, monkeypatch):
    output = tmp_path / 'evaluation'
    def fail(*args):
        raise ValueError('eighth final checkpoint absent')
    monkeypatch.setattr(module, 'prepare', fail)
    monkeypatch.setattr(module, 'load_checkpoint', lambda *args: pytest.fail('model load occurred before all eight finals'))
    with pytest.raises(ValueError, match='eighth'):
        module.run(tmp_path, output, tmp_path / 'protocol.json', tmp_path / 'train')
    saved = json.loads((output / 'preflight-failure.json').read_text())
    assert saved['model_calls'] == 0 and saved['complete'] is False
    before = (output / 'preflight-failure.json').read_bytes()
    with pytest.raises(ValueError):
        module.run(tmp_path, output, tmp_path / 'protocol.json', tmp_path / 'train')
    assert (output / 'preflight-failure.json').read_bytes() == before


def test_failed_prediction_pass_preserves_pending_rows_and_partial_outputs(tmp_path, monkeypatch):
    rows, predictions = gold_and_prediction()
    p = tmp_path / 'protocol.json'
    p.write_text('{}')
    record = {'directory': 'dummy', 'profile': 'purpose_kl', 'arm': module.ADAPTED_ARMS[0], 'adaptation_steps': 1000}
    models = {'purpose_kl/old_auxiliary_control': record}
    datasets = {'first': (rows, {}), 'second': (rows, {})}
    monkeypatch.setattr(module, 'prepare', lambda *args: ({'training': {'recipe': module.RECIPE}}, models, datasets, {}, {}))
    monkeypatch.setattr(module, 'sources', lambda: {'same': 'hash'})
    monkeypatch.setattr(module, 'verify_files', lambda files: None)
    class Model:
        def parameters(self):
            return []
    class Encoded:
        input_ids = [1, 2, 3]
    class Tokenizer:
        def encode(self, text):
            return Encoded()
    monkeypatch.setattr(module, 'load_checkpoint', lambda *args: (Model(), Tokenizer(), {}))
    def failure(model, tokenizer, gold, metadata, model_record, target, files, **kwargs):
        target.parent.mkdir(parents=True, exist_ok=True)
        target.with_suffix('.jsonl').write_text(json.dumps(predictions[0]) + '\n')
        raise RuntimeError('interrupted after partial output')
    monkeypatch.setattr(module, 'evaluate_dataset', failure)
    output = tmp_path / 'evaluation'
    with pytest.raises(RuntimeError, match='partial'):
        module.run(tmp_path, output, p, tmp_path / 'train', device='cpu', threads=1)
    saved = json.loads((output / 'campaign.json').read_text())
    assert saved['complete'] is False
    assert [item['status'] for item in saved['passes']] == ['failed', 'pending']
    assert [item['expected_rows'] for item in saved['passes']] == [1, 1]
    assert (output / 'purpose_kl/old_auxiliary_control/first.jsonl').exists()


def test_training_source_order_and_row_exposure_are_rederived(tmp_path):
    arm, profile = module.ADAPTED_ARMS[0], 'purpose_kl'
    common = [f'common-{i}' for i in range(4000)]
    auxiliary = [f'auxiliary-{i}' for i in range(79)]
    cohorts = {'common_replay': common, arm: auxiliary}
    common_order, aux_order = module.schedule(4000, 1000, 12, 17), module.schedule(79, 1000, 4, 29)
    steps = [{'step': i + 1, 'source_ids': [common[x] for x in common_order[i]] + [auxiliary[x] for x in aux_order[i]],
              'loss': 3., 'components': {'task': 1., 'purpose_kl': 2., 'boundary_ce': 0., 'weighted_total': 3.}}
             for i in range(1000)]
    step_path = tmp_path / 'steps.jsonl'
    def write_steps():
        step_path.write_text(''.join(json.dumps(row) + '\n' for row in steps))
    write_steps()
    visits = lambda ids, order: {'row_visits': {name: module.Counter(i for row in order for i in row)[index]
                                              for index, name in enumerate(ids)},
                                 'documents': sum(map(len, order))}
    expected = {'profile': profile}
    record = {'encoder_retention': expected, 'training_loss': [3.] * 1000,
              'steps_sha256': sha256(step_path), 'common_exposure': visits(common, common_order),
              'auxiliary_exposure': visits(auxiliary, aux_order),
              'initial_parity': {'noop_forward_exact': True, 'noop_actual_proposals_scores_exact': True,
                                 'atol': 1e-4, 'rtol': 1e-4}}
    module.validate_training_record(tmp_path, record, {}, cohorts, profile, arm, expected, {})
    steps[20]['source_ids'][0], steps[20]['source_ids'][1] = steps[20]['source_ids'][1], steps[20]['source_ids'][0]
    write_steps()
    record['steps_sha256'] = sha256(step_path)
    with pytest.raises(ValueError, match='Step data order'):
        module.validate_training_record(tmp_path, record, {}, cohorts, profile, arm, expected, {})
    steps[20]['source_ids'][0], steps[20]['source_ids'][1] = steps[20]['source_ids'][1], steps[20]['source_ids'][0]
    write_steps()
    record['steps_sha256'] = sha256(step_path)
    record['common_exposure']['row_visits']['common-0'] += 1
    with pytest.raises(ValueError, match='per-document training exposure'):
        module.validate_training_record(tmp_path, record, {}, cohorts, profile, arm, expected, {})


@pytest.mark.parametrize('field', list(module.DETERMINISM))
def test_every_actual_deterministic_flag_is_required(field):
    changed = dict(module.DETERMINISM)
    value = changed[field]
    changed[field] = not value if isinstance(value, bool) else 'changed'
    with pytest.raises(ValueError, match='actual deterministic'):
        module.validate_determinism(changed)


def test_factorial_never_overwrites_contemporary_zero_with_historical_outputs():
    rows, correct = gold_and_prediction()
    wrong = [{'id': 'a', 'spans': [], 'proposals': []}]
    predictions = {(profile, arm, 'dataset'): (wrong if profile == 'no_retention' else correct)
                   for profile in module.PROFILES for arm in module.ADAPTED_ARMS}
    historical = {'v5': {(arm, 'dataset'): correct for arm in module.ADAPTED_ARMS}}
    result = module.aggregate_comparisons({'dataset': (rows, {})}, predictions, historical, {'dataset': {'a': 10}})
    for arm in module.ADAPTED_ARMS:
        cell = result['factorial'][arm]['dataset']
        assert cell['cells']['no_retention']['correct_actions'] == 0
        assert cell['effects']['correct_actions']['interaction_difference'] == -1
        assert cell['baseline_reused'] is False
        assert result['versus_contemporary_zero']['purpose_kl'][arm]['dataset']['all']['paired']['candidate_only_correct'] == 1
    assert result['retention_selection_eligible_profiles'] == list(module.ACTIVE_PROFILES)
    assert 'no_retention' not in result['retention_selection_eligible_profiles']
    assert set(result['matched_data_arms']) == set(module.PROFILES)


def canary_parent():
    import torch
    return {'model_kind': 'ettin', 'model_config': {'size': 'test-only'}, 'tokenizer_files': {}, 'tokenizer_sha256': 'same',
            'model_state': {**{f'span_hidden.test{i}': torch.zeros(1) for i in range(18)},
                            **{f'frozen{i}': torch.zeros(1) for i in range(49)}}}


def test_canary_bitexact_gate_rejects_even_a_tiny_trainable_difference():
    parent = canary_parent()
    base, zero = copy.deepcopy(parent), copy.deepcopy(parent)
    module.validate_canary_tensor_parity(parent, base, zero)
    zero['model_state']['span_hidden.test0'][0] = 1e-9
    with pytest.raises(ValueError, match='not exactly equal'):
        module.validate_canary_tensor_parity(parent, base, zero)
    zero = copy.deepcopy(base)
    zero['model_state']['frozen0'][0] = 1e-9
    with pytest.raises(ValueError, match='frozen tensors'):
        module.validate_canary_tensor_parity(parent, base, zero)


def contemporary_fixture(tmp_path):
    import hashlib
    import torch
    root = tmp_path
    item = protocol()
    protocol_path = root / 'protocol.json'
    protocol_path.write_text(json.dumps(item))
    parent = canary_parent()
    initial = module.tensor_hash({name: t for name, t in parent['model_state'].items() if name.startswith(module.PREFIXES)})
    canary = root / 'canary'
    orders = {key: hashlib.sha256(json.dumps(module.schedule(size, 4, count, seed)).encode()).hexdigest()
              for key, size, count, seed in [('common_indices', 4000, 12, 17), ('auxiliary_indices', 79, 4, 29)]}
    configs, bindings, completions = {}, {}, {}
    for name in ('base_reference', 'no_retention'):
        directory = canary / name
        directory.mkdir(parents=True)
        base = name == 'base_reference'
        spec = item['base_protocol']
        phash = spec['sha256'] if base else sha256(protocol_path)
        config = {'determinism': module.DETERMINISM, 'steps': 4, 'execution_only_canary': True,
                  'recipe': 'last_two1000' if base else module.RECIPE,
                  'protocol_sha256': phash, 'protocol': spec['path'] if base else str(protocol_path),
                  'order_sha256': orders, 'input_sha256': {'protocol': phash, 'parent': 'fixed'},
                  'source_sha256': {'common.py': 'same'}}
        if not base:
            config['encoder_retention'] = {'profile': 'no_retention', 'determinism': module.DETERMINISM}
        (directory / 'config.json').write_text(json.dumps(config))
        binding = {'directory': str(directory), 'config_sha256': sha256(directory / 'config.json'),
                   'checkpoints': {}, 'training_records': {}, 'determinism': module.DETERMINISM}
        complete = {'determinism': module.DETERMINISM, 'complete': True, 'execution_only_canary': True,
                    'sources_unchanged': True, 'inputs_unchanged': True, 'development_evaluation_performed': False, 'arms': {}}
        for arm in module.ADAPTED_ARMS:
            sub = directory / arm
            sub.mkdir()
            checkpoint = copy.deepcopy(parent)
            checkpoint['encoder_adaptation'] = {'parent_sha256': item['initialization']['sha256'], 'arm': arm,
                'config_sha256': binding['config_sha256'], 'steps': 4, 'execution_only_canary': True}
            if not base:
                checkpoint['encoder_retention'] = module.expected_retention(item, sha256(protocol_path), 'no_retention', arm, {})
            torch.save(checkpoint, sub / 'best.pt')
            record = {'steps': 4, 'initial_trainable_sha256': initial, 'final_trainable_sha256': initial,
                      'order_sha256': orders, 'training_loss': [1., 2., 3., 4.]}
            (sub / 'training.json').write_text(json.dumps(record))
            binding['checkpoints'][arm] = sha256(sub / 'best.pt')
            binding['training_records'][arm] = sha256(sub / 'training.json')
            complete['arms'][arm] = {'checkpoint_sha256': binding['checkpoints'][arm]}
        (directory / 'completion.json').write_text(json.dumps(complete))
        binding['completion_sha256'] = sha256(directory / 'completion.json')
        bindings[name] = binding
    report = {arm: {'all_67_tensors_exact': True, 'four_losses_exact': True, 'order_exact': True,
                   'final_trainable_sha256': initial, 'reference_checkpoint_sha256': bindings['base_reference']['checkpoints'][arm],
                   'new_checkpoint_sha256': bindings['no_retention']['checkpoints'][arm]} for arm in module.ADAPTED_ARMS}
    completion = {'base_reference': bindings['base_reference'], 'profiles': {'no_retention': bindings['no_retention']},
                  'zero_retention_parity': report}
    prerequisite = {'base_reference': bindings['base_reference']}
    return root, item, protocol_path, canary, prerequisite, completion, parent


def test_contemporary_canary_checks_actual_files_and_exact_losses(tmp_path):
    root, item, path, canary, pre, complete, parent = contemporary_fixture(tmp_path)
    files = {}
    module.validate_contemporary_canary(root, item, path, canary, pre, complete, files, parent)
    assert len(files) == 12
    record_path = canary / 'base_reference' / module.ADAPTED_ARMS[0] / 'training.json'
    original = record_path.read_bytes()
    record = json.loads(original)
    record['training_loss'][3] += 1e-9
    record_path.write_text(json.dumps(record))
    with pytest.raises(ValueError, match='Frozen artifact'):
        module.validate_contemporary_canary(root, item, path, canary, pre, complete, {}, parent)
    # Even a consistently rebound training record cannot hide a numeric mismatch.
    complete['base_reference']['training_records'][module.ADAPTED_ARMS[0]] = sha256(record_path)
    with pytest.raises(ValueError, match='Exact contemporary canary losses'):
        module.validate_contemporary_canary(root, item, path, canary, pre, complete, {}, parent)
    record_path.write_bytes(original)


def test_historical_checkpoint_cannot_be_substituted_as_contemporary_reference(tmp_path):
    root, item, path, canary, pre, complete, parent = contemporary_fixture(tmp_path)
    complete['base_reference']['directory'] = str(root / 'historical-v5')
    with pytest.raises(ValueError, match='not historical V5'):
        module.validate_contemporary_canary(root, item, path, canary, pre, complete, {}, parent)
