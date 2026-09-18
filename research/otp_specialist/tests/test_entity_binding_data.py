"""Offline source/program and request-accounting tests; no hosted model calls."""
from collections import Counter
import copy
import json
from pathlib import Path

import pytest

from otp_specialist.entity_binding_data import Journal, collect, read_rows
from otp_specialist.entity_binding_scenes import (
    MODES, VIEWS, admit_view, expected_candidates, format_signature, make_plan,
    render_quartet, validate_pair_contract, validate_template, writer_payload,
)


def normalizer(subject, body, html):
    assert not html
    return subject + '\n\n' + body


def template(plan, body_first=False):
    # Synthetic test fixture only; not a teacher-generation template.
    statements = [f'For {{{{ISSUANCE_{i + 1}}}}}, the assigned value is {{{{VALUE_{i + 1}}}}}.'
                  for i in plan['issuance_order']]
    statements.extend(f'The action concerning {{{{ARG_{i + 1}}}}} has a separately described disposition.'
                      for i in plan['decision_order'])
    fields = {'subject': 'Résumé 🔑', 'body': '\n'.join(statements)}
    return {'body': fields['body'], 'subject': fields['subject']} if body_first else fields


def quartet(plan, written=None, normalize=normalizer):
    return render_quartet(plan, written or template(plan), normalize, lambda text: len(text.split()))


def judgment(plan, rendered):
    return {'candidates': [{**c, 'evidence': [rendered['text']]} for c in expected_candidates(plan, rendered['view'])]}


def admitted(plan):
    return [admit_view(plan, r, judgment(plan, r)) for r in quartet(plan)]


def test_plan_quota_split_and_format_are_deterministic():
    plans = [make_plan(i, 47) for i in range(80)]
    assert plans == [make_plan(i, 47) for i in range(80)]
    assert Counter(p['mode'] for p in plans[:16]) == dict(zip(MODES, (8, 4, 4)))
    assert Counter(p['mode'] for p in plans[:64]) == dict(zip(MODES, (32, 16, 16)))
    train_families = {p['family'] for p in plans[:64]}
    held_families = {p['family'] for p in plans[64:]}
    assert len(train_families) == 16 and len(held_families) == 8 and not train_families & held_families
    status = Counter(e['status'] for p in plans[:16] if p['mode'] == MODES[0] for e in p['entities'])
    assert status == {'current': 8, 'old': 4, 'example': 2, 'unresolved': 2}
    assert any(not e['value'].isascii() for p in plans for e in p['entities'])
    for plan in plans:
        for e in plan['entities']:
            assert e['value'] != e['renamed_value']
            assert format_signature(e['value']) == format_signature(e['renamed_value'])


@pytest.mark.parametrize('mode', MODES)
def test_semantic_swap_changes_only_declared_entity_decisions(mode):
    plan = next(make_plan(i) for i in range(16) if make_plan(i)['mode'] == mode)
    rows = admitted(plan)
    validate_pair_contract(plan, rows)
    assert tuple(r['variant'] for r, _ in rows) == VIEWS
    before, after = rows[0][0]['spans'], rows[1][0]['spans']
    assert [r['text'] for r in before] == [r['text'] for r in after]
    changes = sum(a['eligible'] != b['eligible'] for a, b in zip(before, after))
    assert changes == (0 if mode == MODES[2] else 2)
    if mode == MODES[2]:
        assert all(a['eligible'] == b['eligible'] for a, b in zip(before, after))
        assert sum(a['status'] != b['status'] for a, b in zip(before, after)) == 2


def test_body_first_writer_key_order_does_not_reorder_slots():
    plan = make_plan(0)
    assert quartet(plan, template(plan, body_first=True)) == quartet(plan, template(plan))
    # Put a real slot in the subject, preserving declared VALUE order.
    first = plan['issuance_order'][0] + 1
    body = template(plan)['body']; first_line, body = body.split('\n', 1)
    rendered = quartet(plan, {'body': body, 'subject': first_line})
    assert rendered[0]['slots'][0]['marker'] == f'{{{{ISSUANCE_{first}}}}}'


@pytest.mark.parametrize('extra', ['{{UNKNOWN_1}}', '{{VALUE_9}}', '{{ARG_1}', '}}'])
def test_unknown_or_malformed_marker_is_rejected(extra):
    plan = make_plan(0); written = template(plan); written['body'] += extra
    with pytest.raises(ValueError):
        validate_template(plan, written)


def test_duplicate_marker_and_substring_aliases_are_rejected():
    plan = make_plan(0); written = template(plan)
    written['body'] += ' {{VALUE_1}}'
    with pytest.raises(ValueError): validate_template(plan, written)
    plan['entities'][0]['alias'] = 'the cedar'
    plan['entities'][1]['alias'] = 'the cedar request'
    with pytest.raises(ValueError, match='collision'): validate_template(plan, template(plan))


def test_wrong_issuance_alias_pairing_is_rejected():
    plan = make_plan(0); written = template(plan)
    written['body'] = written['body'].replace('{{ISSUANCE_1}}', '{{TEMP}}').replace('{{ISSUANCE_2}}', '{{ISSUANCE_1}}').replace('{{TEMP}}', '{{ISSUANCE_2}}')
    with pytest.raises(ValueError, match='adjacent'):
        validate_template(plan, written)


def test_typed_skeleton_masks_alias_vocabulary_and_entity_numbering():
    plan = make_plan(0); changed = copy.deepcopy(plan)
    for i, entity in enumerate(changed['entities']):
        entity['alias'] = ('the new cedar request', 'the new ash request', 'the new fir request')[i]
    a, b = quartet(plan)[0], quartet(changed)[0]
    assert a['text'] != b['text']
    assert a['slot_kind_skeleton_sha256'] == b['slot_kind_skeleton_sha256']


def test_value_renaming_cannot_change_unicode_format():
    plan = make_plan(0)
    plan['entities'][0]['value'] = '١٢٣٤٥٦'
    plan['entities'][0]['renamed_value'] = '654321'
    with pytest.raises(ValueError, match='Unicode format'):
        quartet(plan)


def test_unicode_offsets_and_immutable_issuance_aliases():
    plan = make_plan(0)
    plan['entities'][0]['value'] = 'e\u03011a\u03012'
    plan['entities'][0]['renamed_value'] = 'h\u03014d\u03015'
    rendered = quartet(plan)
    for view in rendered:
        for slot in view['slots']:
            assert view['text'][slot['start']:slot['end']] == slot['value']
    old = {s['marker']:s for s in rendered[0]['slots']}
    new = {s['marker']:s for s in rendered[1]['slots']}
    for marker in old:
        if not marker.startswith('{{ARG_'):
            assert old[marker]['value'] == new[marker]['value']
    assert sum(old[k]['value'] != new[k]['value'] for k in old) == 2


def test_accidental_nonargument_edit_or_normalizer_loss_rejects_quartet():
    plan = make_plan(0); count = 0
    def changed(subject, body, html):
        nonlocal count
        count += 1
        return normalizer(subject, body, html) + (' accidental prose' if count == 2 else '')
    with pytest.raises(ValueError, match='outside the permitted'):
        quartet(plan, normalize=changed)
    def removed(subject, body, html):
        return normalizer(subject, body, html).replace(plan['entities'][0]['alias'], '')
    with pytest.raises(ValueError, match='Normalizer'):
        quartet(plan, normalize=removed)


def test_complete_token_gate_rejects_instead_of_cropping():
    plan = make_plan(0)
    with pytest.raises(ValueError, match='token gate'):
        render_quartet(plan, template(plan), normalizer, lambda text: 513)


def test_stable_keys_and_labels_are_checked_at_quartet_boundary():
    plan = make_plan(0); rows = admitted(plan)
    rows[1][1]['candidate_keys'] = list(reversed(rows[1][1]['candidate_keys']))
    with pytest.raises(ValueError, match='order or lineage'):
        validate_pair_contract(plan, rows)
    rows = admitted(plan); rows[2][1]['candidate_keys'][0] = rows[2][1]['candidate_keys'][1]
    with pytest.raises(ValueError): validate_pair_contract(plan, rows)


def _collector_args(output, invoke, phase='canary', prior=None):
    return dict(output=output, phase=phase, seed=47, writer='offline-writer', judge='offline-judge',
                region='offline', normalize=normalizer, token_count=lambda text: len(text.split()),
                invoke=invoke, normalizer_sha256='test-normalizer', tokenizer_files={'test': 'digest'},
                protocol_sha256='test-protocol', prior_canary=prior)


class OfflineModels:
    def __init__(self, fail_view=None, recipe='v4', seed=47):
        self.index = 0; self.view = 0; self.plan = None; self.rendered = None
        self.fail_view = fail_view
        self.recipe, self.seed = recipe, seed

    def __call__(self, model, system, payload):
        if model == 'offline-writer':
            # Find the immutable training plan from the source-independent payload.
            get_payload = writer_payload
            if self.recipe == 'v5':
                from otp_specialist.entity_binding_recipe_v5 import writer_payload as get_payload
            self.plan = next(make_plan(i, self.seed, self.recipe) for i in range(80)
                             if get_payload(make_plan(i, self.seed, self.recipe)) == payload)
            written = template(self.plan, body_first=True)
            written['subject'] += ' ' + self.plan['brief']
            self.rendered = quartet(self.plan, written); self.view = 0
            return written, {'response': {'usage': {'inputTokens': 1, 'outputTokens': 1}}}
        assert set(payload) == {'message_text'} and payload['message_text'] == self.rendered[self.view]['text']
        answer = judgment(self.plan, self.rendered[self.view])
        if self.fail_view == self.view:
            answer['candidates'][0]['status'] = 'impossible'
        self.view += 1
        return answer, {'response': {'usage': {'inputTokens': 1, 'outputTokens': 1}}}


def test_one_bad_judge_view_quarantines_all_four_and_preserves_calls(tmp_path):
    output = tmp_path/'rejected'
    result = collect(**_collector_args(output, OfflineModels(fail_view=2)))
    assert result['complete'] and result['calls_started'] == result['calls_completed'] == 80
    assert result['model_accepted_quartets'] == 0 and result['quarantined_quartets'] == 16
    assert read_rows(output/'train.jsonl') == [] and len(read_rows(output/'decisions.jsonl')) == 16
    journal = read_rows(output/'attempts.jsonl')
    assert len([r for r in journal if r['event'] == 'call_started']) == 80
    assert len([r for r in journal if r['event'] == 'call_completed']) == 80


def test_interrupted_call_is_preserved_before_completion(tmp_path):
    output = tmp_path/'interrupted'
    def interrupt(*args): raise KeyboardInterrupt()
    with pytest.raises(KeyboardInterrupt): collect(**_collector_args(output, interrupt))
    aborted = json.loads((output/'aborted.json').read_text())
    assert aborted['calls_started'] == 1 and aborted['calls_completed'] == 0
    assert not (output/'completion.json').exists()
    assert read_rows(output/'attempts.jsonl')[0]['event'] == 'call_started'


def test_call_budget_enforced_before_request(tmp_path):
    journal = Journal(tmp_path, 1, inherited_calls=399); calls = []
    def invoke(*args): calls.append(args); return {}, {}
    journal.call(invoke, 'writer', 'one', 'offline', 'system', {})
    with pytest.raises(RuntimeError, match='budget'):
        journal.call(invoke, 'judge', 'two', 'offline', 'system', {})
    assert len(calls) == 1


def test_transport_breaker_preserves_exact_started_and_unattempted_counts(tmp_path):
    output = tmp_path/'dead-transport'
    def broken(*args): return None, {'response': None, 'error': 'ReadTimeoutError'}
    with pytest.raises(RuntimeError, match='Three consecutive'):
        collect(**_collector_args(output, broken))
    info = json.loads((output/'aborted.json').read_text())
    assert info['planned_contexts'] == 16
    assert info['calls_started'] == info['calls_completed'] == 3
    assert info['calls_started_by_stage'] == {'writer': 3}
    assert info['attempted_contexts_completed'] == 2  # third call tripped before semantic admission
    assert info['transport_error_streak'] == 3 and not info['automatic_retry']
    assert len(read_rows(output/'attempts.jsonl')) == 6
    assert not (output/'completion.json').exists()


def test_transport_success_resets_breaker_even_when_model_output_is_invalid(tmp_path):
    journal = Journal(tmp_path, 10)
    bad = lambda *args: (None, {'response': None, 'error': 'ClientError'})
    semantic_failure = lambda *args: (None, {'response': {'stopReason': 'content_filtered'}, 'error': 'ValueError'})
    for _ in range(2): journal.call(bad, 'writer', 'x', 'offline', '', {})
    journal.call(semantic_failure, 'writer', 'x', 'offline', '', {})
    assert journal.transport_error_streak == 0
    for _ in range(2): journal.call(bad, 'writer', 'x', 'offline', '', {})
    assert journal.transport_error_streak == 2 and journal.finished == 5


def test_expansion_binds_prior_and_never_retries_canary(tmp_path):
    canary = tmp_path/'canary'; rest = tmp_path/'remaining'
    first = collect(**_collector_args(canary, OfflineModels()))
    assert first['model_accepted_quartets'] == 16
    second = collect(**_collector_args(rest, OfflineModels(), 'remaining', canary))
    assert second['calls_started'] == 320 and second['cumulative_calls'] == 400
    assert len(read_rows(rest/'train.jsonl')) == 256 and len(read_rows(rest/'dev.jsonl')) == 64
    assert all(r['index'] >= 16 for r in read_rows(rest/'plans.jsonl'))
    (canary/'train.jsonl').write_text('tampered\n')
    with pytest.raises(ValueError, match='changed'):
        collect(**_collector_args(tmp_path/'bad', OfflineModels(), 'remaining', canary))


def test_actual_normalizer_and_official_tokenizer_when_bundle_available():
    root = Path(__file__).resolve().parents[1]
    executable = root/'artifacts/otp-normalize'; bundle = root/'runs/ettin17m-full-v2-seed17/onnx'
    if not executable.is_file() or not (bundle/'manifest.json').is_file():
        pytest.skip('Optional production-normalizer/tokenizer smoke bundle unavailable')
    from otp_specialist.data import CommandNormalizer
    from otp_specialist.deployed_tokenization import load_deployed_tokenizer
    tokenizer = load_deployed_tokenizer(bundle)
    plan = make_plan(0)
    with CommandNormalizer([str(executable)]) as normalize:
        result = render_quartet(plan, template(plan, body_first=True), normalize,
                                lambda text: len(tokenizer.encode(text).input_ids))
    assert len(result) == 4 and all(r['tokens'] <= 512 for r in result)
    validate_pair_contract(plan, [admit_view(plan, r, judgment(plan, r)) for r in result])


def test_v4_plan_generation_matches_frozen_original_hash():
    import hashlib
    encoded = json.dumps([make_plan(i, 47) for i in range(80)], ensure_ascii=False, sort_keys=True)
    # config.json binds the canonical array; full-plans.jsonl has a different
    # byte serialization. This is the original canonical-array digest.
    assert hashlib.sha256(encoded.encode()).hexdigest() == '29eab2eadf154cf62d6b5347df9fa3e56a951d59f30f4114baad714c874e4cb1'


def test_v5_preflights_all_plans_before_first_call_and_binds_stage_limits(tmp_path):
    from otp_specialist.entity_binding_recipe_v5 import writer_payload as revised_payload
    output = tmp_path/'revised'; models = OfflineModels(recipe='v5', seed=53)
    def invoke(*args):
        preflight = json.loads((output/'preflight.json').read_text())
        assert preflight['plans'] == 80 and preflight['views'] == 320
        assert preflight['combining_values'] > 0 and preflight['nonascii_values'] > preflight['combining_values']
        return models(*args)
    args = _collector_args(output, invoke); args.update(recipe='v5', seed=53)
    result = collect(**args)
    config = json.loads((output/'config.json').read_text())
    assert config['max_output_tokens'] == {'writer': 2048, 'judge': 1024}
    assert result['calls_started'] == 80 and result['model_accepted_quartets'] == 16
    assert 'preflight.json' in result['files_sha256'] and not result['training_admitted']
    assert all(row['id'].startswith('entity-binding-v5-53-') for row in read_rows(output/'train.jsonl'))
    payload = revised_payload(make_plan(0, 53, 'v5'))
    assert not any(e['value'] in json.dumps(payload) for e in make_plan(0, 53, 'v5')['entities'])
    assert result['response_outcomes'] == {'writer:response_received': 16, 'judge:response_received': 64}


def test_v5_normalizer_literal_failure_spends_zero_calls(tmp_path):
    import unicodedata
    output = tmp_path/'preflight-failed'; calls = []
    def destructive(subject, body, html):
        return ''.join(c for c in normalizer(subject, body, html) if not unicodedata.category(c).startswith('M'))
    args = _collector_args(output, lambda *a: calls.append(a))
    args.update(recipe='v5', seed=53, normalize=destructive)
    with pytest.raises(ValueError, match='Normalizer'):
        collect(**args)
    aborted = json.loads((output/'aborted.json').read_text())
    assert not calls and aborted['calls_started'] == aborted['calls_completed'] == 0
    assert not (output/'completion.json').exists()


def test_v5_preflight_rejects_loss_of_a_second_combining_mark():
    from otp_specialist.entity_binding_recipe_v5 import preflight_plans
    def loses_second_mark(subject, body, html):
        return normalizer(subject, body, html).replace('\u0301\u0323', '\u0301')
    with pytest.raises(ValueError, match='Unicode cluster'):
        preflight_plans([make_plan(0, 53, 'v5')], loses_second_mark, lambda text: len(text.split()))


def test_v5_expansion_fails_before_any_call_or_output(tmp_path):
    output = tmp_path/'blocked'; calls = []
    args = _collector_args(output, lambda *a: calls.append(a), phase='remaining', prior=tmp_path/'canary')
    args['recipe'] = 'v5'
    with pytest.raises(ValueError, match='admission and fit'):
        collect(**args)
    assert not calls and not output.exists()


def test_v5_runtime_rejects_wrong_normalizer_or_stage_limits():
    from otp_specialist.entity_binding_recipe_v5 import validate_runtime
    protocol = {'collection_v5': {'seed': 53, 'writer': 'writer', 'judge': 'judge',
                'region': 'offline', 'tokenizer_files': {'tokenizer': 'digest'},
                'normalizer': {'sha256': 'new-normalizer'},
                'writer_max_tokens': 2048, 'judge_max_tokens': 1024}}
    args = dict(seed=53, writer='writer', judge='judge', region='offline',
                tokenizer_files={'tokenizer': 'digest'}, normalizer_sha256='new-normalizer')
    validate_runtime(protocol, **args)
    with pytest.raises(ValueError, match='Normalizer digest'):
        validate_runtime(protocol, **{**args, 'normalizer_sha256': 'old-normalizer'})
    protocol['collection_v5']['writer_max_tokens'] = 1024
    with pytest.raises(ValueError, match='output limits'):
        validate_runtime(protocol, **args)


def test_v5_actual_unicode_preflight_when_bundle_available():
    root = Path(__file__).resolve().parents[1]
    protocol = json.loads((root/'experiments/entity_binding_curriculum_v5.json').read_text())
    executable = root.parents[1]/protocol['collection_v5']['normalizer']['path']
    bundle = root/'runs/ettin17m-full-v2-seed17/onnx'
    if not executable.is_file() or not (bundle/'manifest.json').is_file():
        pytest.skip('Optional corrected production-normalizer bundle unavailable')
    from otp_specialist.entity_binding_recipe_v5 import preflight_plans
    from otp_specialist.data import CommandNormalizer
    from otp_specialist.deployed_tokenization import load_deployed_tokenizer
    tokenizer = load_deployed_tokenizer(bundle)
    with CommandNormalizer([str(executable)]) as normalize:
        result = preflight_plans([make_plan(i, 53, 'v5') for i in range(80)], normalize,
                                 lambda text: len(tokenizer.encode(text).input_ids))
    assert result['complete'] and result['views'] == 320 and result['combining_values'] > 0
