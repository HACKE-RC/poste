"""Dataset-only postprocessing fixtures; no encoder or tokenizer inference."""
from copy import deepcopy

from otp_specialist.contextual_otp_data import generate_context_corpus
from otp_specialist.contextual_otp_evaluate import summarize_context
from otp_specialist.joint_graph_data import source_graph


def perfect(root_count=2):
    corpus = generate_context_corpus(root_count, seed=211)
    predictions, diagnostics, observations = [], [], []
    for row in corpus['rows']:
        proposals = [{k: span[k] for k in ('start', 'end', 'text', 'purpose', 'status')} | {'score': float(span['eligible'])}
                     for span in row['spans']]
        predictions.append({'id': row['id'], 'source_sha256': row['source_sha256'], 'proposals': proposals, 'error': None})
        diagnostics.append({'id': row['id'], 'source_sha256': row['source_sha256'], 'oracle_error': None})
        if row['program_id'] is not None:
            graph = source_graph(row)
            edges = {(e['source'],e['target']) for e in graph['edges'] if e['type'] == 'code_evidence'}
            pairs = [{'occurrence_id': c['occurrence_id'], 'evidence_id': e['id'],
                      'gold_link': (c['id'],e['id']) in edges,
                      'hh': 2. if (c['id'],e['id']) in edges else -2.,
                      'tt': 2. if (c['id'],e['id']) in edges else -2.}
                     for c in graph['codes'] for e in graph['evidence']]
            observations.append({'id': row['id'], 'source_sha256': row['source_sha256'], 'pairs': pairs, 'error': None})
    return corpus, predictions, diagnostics, observations


def test_perfect_context_requires_both_roles_and_keeps_prose_separate():
    result = summarize_context(*perfect())
    summary = result['summary']
    assert summary['all'] == {'attempted': 28, 'scored': 28, 'errors': 0,
                              'ui_exact_actions': 28, 'occurrence_exact_actions': 28,
                              'actionable': summary['all']['actionable'], 'actionable_correct': summary['all']['actionable'],
                              'no_action': summary['all']['no_action'], 'false_accepts': 0, 'no_action_errors': 0}
    assert summary['role_pairs']['attempted'] == summary['role_pairs']['both_ui_exact'] == 16
    assert summary['role_pairs']['both_edited_joint_correct'] == 16
    assert summary['role_pairs']['relation_invariant'] == summary['role_pairs']['both_relation_correct'] == 16
    assert summary['role_four_view_groups']['both_contexts_all_views_occurrence_exact'] == 4
    assert summary['prose']['no_boundary_proposals'] == 4
    assert sum(s['attempted'] for s in summary['by_shape'].values()) == 48
    assert all(s['joint_correct'] == s['attempted'] for s in summary['by_shape'].values())
    assert summary['integrity_pass']


def test_missing_failed_and_duplicate_outputs_are_not_correct_abstentions():
    corpus, predictions, diagnostics, observations = perfect()
    missing = corpus['standalone_rows'][0]['id']
    failed = corpus['standalone_rows'][1]['id']
    duplicate = corpus['programs'][0]['views'][0]['id']
    predictions = [p for p in predictions if p['id'] != missing]
    next(p for p in predictions if p['id'] == failed)['error'] = 'work guard'
    predictions.append(deepcopy(next(p for p in predictions if p['id'] == duplicate)))
    summary = summarize_context(corpus, predictions, diagnostics, observations)['summary']
    assert summary['all']['attempted'] == 28
    assert summary['all']['errors'] == 3
    assert summary['all']['ui_exact_actions'] == 25
    assert summary['prose']['errors'] == summary['prose']['no_action_errors'] == 2
    assert summary['prose']['no_boundary_proposals'] == 2
    assert summary['role_pairs']['attempted'] == 16
    assert summary['role_pairs']['unscored'] == 2
    assert not summary['integrity_pass']


def test_low_score_prose_proposal_still_fails_boundary_suppression():
    corpus, predictions, diagnostics, observations = perfect()
    row = corpus['standalone_rows'][0]
    value = row['matched_literals'][0]
    start = row['text'].index(value)
    next(p for p in predictions if p['id'] == row['id'])['proposals'].append(
        {'start': start, 'end': start + len(value), 'text': value, 'purpose': 'reference', 'status': 'current', 'score': 0.})
    summary = summarize_context(corpus, predictions, diagnostics, observations)['summary']
    assert summary['prose']['ui_exact_actions'] == 4
    assert summary['prose']['false_accepts'] == 0
    assert summary['prose']['boundary_false_positive_views'] == 1
    assert summary['prose']['matched_literal_false_positive_views'] == 1
    assert summary['candidate_boundary']['extra_proposals'] == 1


def test_unchanged_wrong_relations_are_not_correct_and_missing_observer_fails():
    corpus, predictions, diagnostics, observations = perfect()
    for observation in observations:
        for pair in observation['pairs']:
            pair['hh'] = pair['tt'] = -2.
    result = summarize_context(corpus, predictions, diagnostics, observations)
    pairs = result['summary']['role_pairs']
    assert pairs['relation_invariant'] == 16
    assert pairs['both_relation_correct'] == 0
    assert pairs['both_edited_joint_correct'] == 16
    summary = summarize_context(corpus, predictions, diagnostics, observations[1:])['summary']
    assert summary['all']['ui_exact_actions'] == 28  # Oracle accounting never changes actual output.
    assert summary['relation_observation_errors'] == 1
    assert summary['role_pairs']['relation_scored'] == 14
    assert not summary['integrity_pass']


def test_wrong_source_hash_and_missing_boundary_keep_shape_denominators():
    corpus, predictions, diagnostics, observations = perfect()
    row = corpus['programs'][0]['views'][0]
    next(p for p in predictions if p['id'] == row['id'])['source_sha256'] = 'wrong'
    other = corpus['programs'][0]['views'][1]
    next(p for p in predictions if p['id'] == other['id'])['proposals'].pop()
    summary = summarize_context(corpus, predictions, diagnostics, observations)['summary']
    assert summary['all']['errors'] == 1
    assert sum(s['attempted'] for s in summary['by_shape'].values()) == 48
    assert sum(s['scored'] for s in summary['by_shape'].values()) == 46
    assert sum(s['recovered'] for s in summary['by_shape'].values()) == 45
    assert not summary['integrity_pass']


def test_invariant_empty_actions_do_not_hide_wrong_role_purpose():
    corpus, predictions, diagnostics, observations = perfect()
    rows = {r['id']: r for r in corpus['rows']}
    row = next(r for r in corpus['rows'] if r.get('role_edited_request_index') is not None
               and r['spans'][r['role_edited_request_index']]['status'] != 'current')
    i = row['role_edited_request_index']
    old = rows[row['paired_baseline_id']]['spans'][i]['purpose']
    next(p for p in predictions if p['id'] == row['id'])['proposals'][i]['purpose'] = old
    result = summarize_context(corpus, predictions, diagnostics, observations)
    pair = next(r for r in result['role_pair_records'] if r['id'] == row['id'])
    assert pair['both_ui_exact']
    assert not pair['both_edited_purpose_correct']
    assert not pair['both_edited_joint_correct']
    observations[0]['source_sha256'] = 'wrong'
    assert not summarize_context(corpus, predictions, diagnostics, observations)['summary']['integrity_pass']


def test_empty_duplicate_wrong_membership_and_nonfinite_relation_records_fail_closed():
    for corrupt in ('empty', 'duplicate', 'wrong_gold', 'nonfinite'):
        corpus, predictions, diagnostics, observations = perfect()
        record = observations[0]
        if corrupt == 'empty':
            record['pairs'] = []
        elif corrupt == 'duplicate':
            record['pairs'][-1] = deepcopy(record['pairs'][0])
        elif corrupt == 'wrong_gold':
            record['pairs'][0]['gold_link'] = not record['pairs'][0]['gold_link']
        else:
            record['pairs'][0]['hh'] = float('nan')
        summary = summarize_context(corpus, predictions, diagnostics, observations)['summary']
        assert summary['all']['ui_exact_actions'] == 28
        assert summary['relation_observation_errors'] == 1
        assert summary['role_pairs']['attempted'] == 16
        assert summary['role_pairs']['relation_scored'] == 14
        assert summary['role_pairs']['both_relation_correct'] == 14
        assert not summary['integrity_pass']


def test_explicit_absent_paths_are_rejected_and_not_zero_logit_drift():
    corpus, predictions, diagnostics, observations = perfect()
    for observation in observations:
        for pair in observation['pairs']:
            pair.update(hh=None, tt=None, path_score=None, binding_path_exists=False,
                        binding_operator='widest_path_max_min')
    result = summarize_context(corpus, predictions, diagnostics, observations)
    summary = result['summary']
    assert summary['integrity_pass']
    assert summary['role_pairs']['relation_invariant'] == 16
    assert summary['role_pairs']['both_relation_correct'] == 0
    assert summary['role_pairs']['relation_logit_elements'] == 0
    assert summary['role_pairs']['relation_undefined_logit_elements'] > 0
    assert summary['role_pairs']['relation_mean_absolute_delta'] is None
