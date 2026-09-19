"""Source-only contextual graph evaluation with paired role and prose checks."""
from __future__ import annotations

from collections import Counter, defaultdict
import math

import torch

from .joint_graph_data import source_graph
from .joint_graph_decode import decode_graph
from .joint_graph_evaluate import evaluate_graph, failed_diagnostic, inspect_graph, summarize_diagnostics, swap_summary
from .relational_surface_metrics import _accepted, score_predictions


def _ratio(numerator, denominator):
    return numerator / denominator if denominator else None


def direct_relation_pairs(output, graph):
    """Raw direct HH/TT observations indexed after the source forward."""
    links = {(e['source'], e['target']) for e in graph['edges'] if e['type'] == 'code_evidence'}
    grid = output['endpoint_logits'][0].detach().float().cpu()
    return [{'occurrence_id': code['occurrence_id'], 'evidence_id': event['id'],
             'gold_link': (code['id'], event['id']) in links,
             'hh': float(grid[0, code['token_start'], event['token_start']]),
             'tt': float(grid[1, code['token_end'], event['token_end']])}
            for code in graph['codes'] for event in graph['evidence']]


def _empty_path(pair):
    return (pair.get('binding_operator') == 'widest_path_max_min' and pair.get('binding_path_exists') is False
            and all(pair.get(k, 'missing') is None for k in ('hh', 'tt', 'path_score')))


def _relation_accepted(pair):
    return not _empty_path(pair) and pair['hh'] >= 0 and pair['tt'] >= 0


class _RelationObserver:
    """Index gold endpoints only after the unchanged source-only forward."""
    def __init__(self, model, rows, relation_scorer=direct_relation_pairs):
        self.model, self.rows, self.offset = model, rows, 0
        self.relation_scorer = relation_scorer
        self.records = []
        self.calls = 0

    def eval(self):
        self.model.eval()
        return self

    def __call__(self, batch):
        size = len(batch['metadata'])
        current = self.rows[self.offset:self.offset + size]
        self.offset += size
        self.calls += 1
        output = self.model(batch)
        for i, (row, metadata) in enumerate(zip(current, batch['metadata'], strict=True)):
            try:
                if metadata.text != row['text']:
                    raise ValueError('Observer source order changed')
                graph = source_graph(row)
                mapping = batch['byte_to_token'][i].detach().cpu().tolist()
                for field in ('codes', 'referents', 'evidence'):
                    for node in graph[field]:
                        start, end = metadata.byte_span(node['start'], node['end'])
                        node.update(token_start=mapping[start], token_end=mapping[end - 1])
                pairs = self.relation_scorer({k: value[i] for k,value in output.items()}, graph)
                if any(not _empty_path(p) and any(not math.isfinite(p[k]) for k in ('hh', 'tt')) for p in pairs):
                    raise ValueError('Nonfinite observed relation logits')
                record = {'id': row['id'], 'source_sha256': row['source_sha256'], 'pairs': pairs, 'error': None}
            except Exception as error:
                record = {'id': row['id'], 'error': type(error).__name__ + ': ' + str(error), 'pairs': []}
            self.records.append(record)
        return output


def _index(rows, expected):
    indexed, duplicates, unexpected = {}, set(), []
    for row in rows:
        identifier = row.get('id')
        if identifier not in expected:
            unexpected.append(identifier)
        elif identifier in indexed:
            duplicates.add(identifier)
        else:
            indexed[identifier] = row
    return indexed, duplicates, unexpected


def _valid_relation_record(row, record):
    if record is None or record.get('error') or record.get('source_sha256') != row['source_sha256']:
        return False
    graph = source_graph(row)
    links = {(e['source'], e['target']) for e in graph['edges'] if e['type'] == 'code_evidence'}
    expected = {(c['occurrence_id'], e['id']): (c['id'], e['id']) in links
                for c in graph['codes'] for e in graph['evidence']}
    pairs = record.get('pairs')
    if not isinstance(pairs, list) or len(pairs) != len(expected):
        return False
    seen = set()
    for pair in pairs:
        if not isinstance(pair, dict):
            return False
        key = pair.get('occurrence_id'), pair.get('evidence_id')
        if key not in expected or key in seen or type(pair.get('gold_link')) is not bool or pair['gold_link'] != expected[key]:
            return False
        if not _empty_path(pair) and any(type(pair.get(k)) not in (int, float) or not math.isfinite(pair[k]) for k in ('hh', 'tt')):
            return False
        seen.add(key)
    return seen == expected.keys()


def _candidate(row, occurrence_id, prediction, error):
    gold = next(c for c in row['spans'] if c['occurrence_id'] == occurrence_id)
    candidates = prediction.get('proposals', []) if prediction is not None and not error else []
    proposal = next((p for p in candidates if (p['start'], p['end']) == (gold['start'], gold['end'])), None)
    recovered = proposal is not None
    purpose = proposal.get('purpose') if recovered else None
    status = proposal.get('status') if recovered else None
    return {'occurrence_id': occurrence_id, 'scored': error is None, 'recovered': recovered,
            'gold_purpose': gold['purpose'], 'gold_status': gold['status'],
            'purpose': purpose, 'status': status,
            'purpose_correct': recovered and purpose == gold['purpose'],
            'status_correct': recovered and status == gold['status'],
            'joint_correct': recovered and purpose == gold['purpose'] and status == gold['status']}


def _count_pairs(records):
    result = {'attempted': len(records), 'scored': sum(r['scored'] for r in records)}
    result['unscored'] = result['attempted'] - result['scored']
    for key in ('both_ui_exact', 'both_occurrence_exact', 'both_edited_purpose_correct',
                'both_edited_status_correct', 'both_edited_joint_correct',
                'both_unrelated_joint_correct', 'unrelated_status_invariant',
                'relation_invariant', 'both_relation_correct'):
        count = sum(r[key] for r in records)
        result[key] = count
        result[key + '_rate'] = _ratio(count, len(records))
    result['relation_scored'] = sum(r['relation_scored'] for r in records)
    deltas = [d for r in records for d in r['relation_absolute_deltas']]
    result['relation_logit_elements'] = len(deltas)
    result['relation_undefined_logit_elements'] = sum(r['relation_undefined_logit_elements'] for r in records)
    result['relation_mean_absolute_delta'] = sum(deltas) / len(deltas) if deltas else None
    result['relation_threshold_changes'] = sum(r['relation_threshold_changes'] for r in records)
    return result


def summarize_context(corpus, predictions, diagnostics, relation_observations):
    """Pure postprocessing; missing rows remain in every attempted denominator."""
    rows = corpus['rows']
    sources = {r['id']: r for r in rows}
    if len(sources) != len(rows):
        raise ValueError('Duplicate corpus source IDs')
    inventory = [v for p in corpus['programs'] for v in p['views']] + corpus['standalone_rows']
    if len(inventory) != len(rows) or {r['id'] for r in inventory} != sources.keys() or any(sources[r['id']] != r for r in inventory):
        raise ValueError('Corpus programs and standalone source inventory differ')
    indexed, duplicates, unexpected = _index(predictions, sources)
    observed, duplicate_observations, unexpected_observations = _index(relation_observations, sources)
    diagnostics_by_id, duplicate_diagnostics, unexpected_diagnostics = _index(diagnostics, sources)
    invalid_observations = {row['id'] for row in inventory if row.get('program_id') is not None
                            and (row['id'] in duplicate_observations or not _valid_relation_record(row, observed.get(row['id'])))}
    actions, candidate_records, checked_predictions = [], [], []
    shape_counts = defaultdict(Counter)
    boundary = Counter()
    errors = {}
    for row in rows:
        prediction = indexed.get(row['id'])
        accepted, error = _accepted(prediction, row['text'], .5)
        if row['id'] in duplicates:
            error = 'duplicate_prediction_id'
        if prediction is not None and prediction.get('source_sha256') != row['source_sha256']:
            error = 'prediction_source_hash_mismatch'
        if error:
            accepted = []
        errors[row['id']] = error
        gold = [c for c in row['spans'] if c['eligible']]
        values, intervals = {p['text'] for p in accepted}, {(p['start'], p['end']) for p in accepted}
        action = {'id': row['id'], 'error': error, 'actionable': bool(gold), 'accepted_values': len(values),
                  'ui_exact_action': error is None and values == {c['text'] for c in gold},
                  'occurrence_exact_action': error is None and intervals == {(c['start'], c['end']) for c in gold}}
        actions.append(action)
        checked_predictions.append({**(prediction or {}), 'id': row['id'], 'error': error})
        proposals = prediction.get('proposals', []) if prediction is not None and not error else []
        gold_intervals = {(c['start'], c['end']) for c in row['spans']}
        boundary['attempted_gold'] += len(gold_intervals)
        boundary['scored_gold'] += len(gold_intervals) if not error else 0
        boundary['predicted'] += len(proposals)
        boundary['correct'] += sum((p['start'], p['end']) in gold_intervals for p in proposals)
        boundary['extra_proposals'] += sum((p['start'], p['end']) not in gold_intervals for p in proposals)
        for i, gold_candidate in enumerate(row['spans']):
            candidate = _candidate(row, gold_candidate['occurrence_id'], prediction, error)
            candidate.update(id=row['id'], shape=row['value_shapes'][i])
            candidate_records.append(candidate)
            counts = shape_counts[candidate['shape']]
            counts['attempted'] += 1
            for field in ('scored', 'recovered', 'purpose_correct', 'status_correct', 'joint_correct'):
                counts[field] += candidate[field]
    by_action = {r['id']: r for r in actions}
    role_pairs = []
    for row in rows:
        edited = row.get('role_edited_request_index')
        if edited is None:
            continue
        baseline = sources[row['paired_baseline_id']]
        left, right = by_action[baseline['id']], by_action[row['id']]
        target = row['spans'][edited]['occurrence_id']
        other = row['spans'][1 - edited]['occurrence_id']
        a, b = (_candidate(r, target, indexed.get(r['id']), errors[r['id']]) for r in (baseline, row))
        oa, ob = (_candidate(r, other, indexed.get(r['id']), errors[r['id']]) for r in (baseline, row))
        ra, rb = observed.get(baseline['id']), observed.get(row['id'])
        relation_scored = not bool({baseline['id'], row['id']} & invalid_observations)
        deltas, flips, invariant, relation_correct = [], 0, False, False
        undefined_elements = 0
        if relation_scored:
            pa, pb = ({(p['occurrence_id'], p['evidence_id']): p for p in r['pairs']} for r in (ra, rb))
            if pa.keys() != pb.keys() or any(pa[k]['gold_link'] != pb[k]['gold_link'] for k in pa):
                raise ValueError('Paired role edit changed annotated relation identity')
            deltas = [abs(pa[k][field] - pb[k][field]) for k in pa for field in ('hh', 'tt')
                      if not _empty_path(pa[k]) and not _empty_path(pb[k])]
            undefined_elements = 2 * len(pa) - len(deltas)
            accepted_a = {k for k,p in pa.items() if _relation_accepted(p)}
            accepted_b = {k for k,p in pb.items() if _relation_accepted(p)}
            expected = {k for k,p in pa.items() if p['gold_link']}
            flips = len(accepted_a ^ accepted_b)
            invariant, relation_correct = accepted_a == accepted_b, accepted_a == accepted_b == expected
        role_pairs.append({'id': row['id'], 'baseline_id': baseline['id'], 'context_group_id': row['context_group_id'],
            'role_condition': row['role_condition'], 'view': row['view'], 'semantic_state': row['semantic_state'],
            'shape': row['value_shapes'][edited], 'gold_status': a['gold_status'],
            'eligibility_changes': baseline['spans'][edited]['eligible'] != row['spans'][edited]['eligible'],
            'scored': not left['error'] and not right['error'],
            'both_ui_exact': left['ui_exact_action'] and right['ui_exact_action'],
            'both_occurrence_exact': left['occurrence_exact_action'] and right['occurrence_exact_action'],
            'both_edited_purpose_correct': a['purpose_correct'] and b['purpose_correct'],
            'both_edited_status_correct': a['status_correct'] and b['status_correct'],
            'both_edited_joint_correct': a['joint_correct'] and b['joint_correct'],
            'both_unrelated_joint_correct': oa['joint_correct'] and ob['joint_correct'],
            'unrelated_status_invariant': oa['recovered'] and ob['recovered'] and oa['status'] == ob['status'],
            'relation_scored': bool(relation_scored), 'relation_invariant': bool(invariant),
            'both_relation_correct': bool(relation_correct), 'relation_absolute_deltas': deltas,
            'relation_undefined_logit_elements': undefined_elements,
            'relation_threshold_changes': flips})
    prose = []
    for row in corpus['standalone_rows']:
        action = by_action[row['id']]
        prediction = indexed.get(row['id'])
        proposals = prediction.get('proposals', []) if prediction is not None and not action['error'] else []
        prose.append({**action, 'boundary_proposals': len(proposals),
                      'matched_literal_proposals': sum(p['text'] in row['matched_literals'] for p in proposals),
                      'no_boundary_proposals': not action['error'] and not proposals})
    program_ids = {v['id'] for p in corpus['programs'] for v in p['views']}
    program_actions = score_predictions(corpus['programs'], [p for p in checked_predictions if p['id'] in program_ids])
    groups = defaultdict(list)
    for row in role_pairs:
        groups[row['context_group_id'], row['role_condition']].append(row)
    if any(len(items) != 4 for items in groups.values()):
        raise ValueError('Each role pair requires both semantic states and renamed views')
    shape_summary = {shape: {**dict(c), 'unscored': c['attempted'] - c['scored'],
                            **{k + '_rate': _ratio(c[k], c['attempted'])
                               for k in ('recovered', 'purpose_correct', 'status_correct', 'joint_correct')}}
                     for shape,c in sorted(shape_counts.items())}
    def action_counts(items):
        scored = sum(not r['error'] for r in items)
        positive = [r for r in items if r['actionable']]
        negative = [r for r in items if not r['actionable']]
        return {'attempted': len(items), 'scored': scored, 'errors': len(items) - scored,
                'ui_exact_actions': sum(r['ui_exact_action'] for r in items),
                'occurrence_exact_actions': sum(r['occurrence_exact_action'] for r in items),
                'actionable': len(positive), 'actionable_correct': sum(r['ui_exact_action'] for r in positive),
                'no_action': len(negative), 'false_accepts': sum(not r['error'] and r['accepted_values'] > 0 for r in negative),
                'no_action_errors': sum(bool(r['error']) for r in negative)}
    oracle_errors = sum(r['id'] in duplicate_diagnostics or r['id'] not in diagnostics_by_id
                        or bool(diagnostics_by_id[r['id']].get('oracle_error'))
                        or diagnostics_by_id[r['id']].get('source_sha256') != r['source_sha256']
                        for r in rows if r['id'] in program_ids)
    observation_errors = len(invalid_observations)
    summary = {'all': action_counts(actions), 'programs': action_counts([r for r in actions if r['id'] in program_ids]),
               'prose': {**action_counts(prose), 'no_boundary_proposals': sum(r['no_boundary_proposals'] for r in prose),
                         'boundary_false_positive_views': sum(not r['error'] and r['boundary_proposals'] > 0 for r in prose),
                         'matched_literal_false_positive_views': sum(not r['error'] and r['matched_literal_proposals'] > 0 for r in prose)},
               'candidate_boundary': dict(boundary), 'by_shape': shape_summary,
               'role_pairs': _count_pairs(role_pairs),
               'eligibility_changing_role_pairs': _count_pairs([r for r in role_pairs if r['eligibility_changes']]),
               'role_pairs_by_status': {s: _count_pairs([r for r in role_pairs if r['gold_status'] == s])
                                       for s in sorted({r['gold_status'] for r in role_pairs})},
               'role_pairs_by_shape': {s: _count_pairs([r for r in role_pairs if r['shape'] == s])
                                      for s in sorted({r['shape'] for r in role_pairs})},
               'role_four_view_groups': {'attempted': len(groups),
                   'both_contexts_all_views_ui_exact': sum(all(r['both_ui_exact'] for r in items) for items in groups.values()),
                   'both_contexts_all_views_occurrence_exact': sum(all(r['both_occurrence_exact'] for r in items) for items in groups.values())},
               'oracle_errors': oracle_errors, 'relation_observation_errors': observation_errors,
               'invalid_relation_observation_ids': sorted(invalid_observations),
               'unexpected_prediction_ids': unexpected, 'unexpected_diagnostic_ids': unexpected_diagnostics,
               'unexpected_observation_ids': unexpected_observations, 'duplicate_prediction_ids': sorted(duplicates),
               'diagnostic_scope': 'Relation invariance is measured at all aligned gold endpoints; actual actions and source-proposal labels are separate.'}
    summary['integrity_pass'] = not (summary['all']['errors'] or oracle_errors or observation_errors or unexpected
                                     or unexpected_diagnostics or unexpected_observations or duplicate_diagnostics or duplicate_observations)
    return {'summary': summary, 'actions': actions, 'candidate_records': candidate_records,
            'role_pair_records': role_pairs, 'prose_records': prose, 'program_actions': program_actions}


@torch.inference_mode()
def evaluate_context_corpus(model, tokenizer, corpus, *, batch_size=16, decoder=decode_graph,
                            inspector=inspect_graph, relation_scorer=direct_relation_pairs):
    """One CUDA source forward per row; no labels are inputs to either decoder."""
    if not torch.cuda.is_available() or batch_size < 1:
        raise ValueError('CUDA and a positive batch size are required')
    program_rows = [v for p in corpus['programs'] for v in p['views']]
    observer = _RelationObserver(model, program_rows, relation_scorer)
    try:
        evaluation = evaluate_graph(observer, tokenizer, corpus['programs'], batch_size=batch_size,
                                    decoder=decoder, inspector=inspector)
    except Exception as error:
        # The historical evaluator exposes no partial result on a preprocessing
        # exception. Account for every program row as unscored; never rerun it.
        message = type(error).__name__ + ': ' + str(error)
        failed_predictions = [{'id': r['id'], 'source_sha256': r['source_sha256'], 'proposals': [], 'error': message}
                              for r in program_rows]
        failed_diagnostics = [failed_diagnostic(source_graph(r), message) for r in program_rows]
        evaluation = {'predictions': failed_predictions, 'diagnostics': failed_diagnostics,
                      'summary': summarize_diagnostics(failed_diagnostics),
                      'swap': {field: swap_summary(corpus['programs'], failed_diagnostics, field)
                               for field in ('actual_status', 'oracle_status', 'oracle_status_gold_edges')}}
    predictions = list(evaluation['predictions'])
    diagnostics = list(evaluation['diagnostics'])
    standalone_calls = 0
    model.eval()
    for start in range(0, len(corpus['standalone_rows']), batch_size):
        rows = corpus['standalone_rows'][start:start + batch_size]
        try:
            batch = tokenizer.encode_batch([r['text'] for r in rows])
            if int(batch['attention_mask'].sum(1).max()) > 512:
                raise ValueError('Complete standalone source exceeds 512 tokens')
            batch = {k: v.cuda() if isinstance(v, torch.Tensor) else v for k,v in batch.items()}
            standalone_calls += 1
            output = model(batch)
            decoded = decoder(output, batch)
        except Exception as error:
            message = type(error).__name__ + ': ' + str(error)
            decoded = [{'proposals': [], 'error': message} for _ in rows]
        for row, prediction in zip(rows, decoded, strict=True):
            prediction.update(id=row['id'], source_sha256=row['source_sha256'])
            predictions.append(prediction)
            diagnostics.append({'id': row['id'], 'source_sha256': row['source_sha256'],
                                'error': prediction.get('error'), 'oracle_error': None,
                                'standalone_no_code': True, 'candidates': []})
    result = summarize_context(corpus, predictions, diagnostics, observer.records)
    result.update(predictions=predictions, diagnostics=diagnostics, relation_observations=observer.records,
                  encoder_calls=observer.calls + standalone_calls,
                  swap_records={k: v['records'] for k,v in evaluation['swap'].items()},
                  program_evaluation={'summary': evaluation['summary'],
                                      'swap': {k: {a:b for a,b in v.items() if a != 'records'} for k,v in evaluation['swap'].items()}})
    result['summary']['swap'] = result['program_evaluation']['swap']
    return result
