"""Full-source annotated-span diagnostics, separate from V10 product selection.

Evidence4000 is trained only by extra_evidence. Gold-defined pair membership is
fixed before inference; repeated literal values keep occurrence-specific labels.
"""
from __future__ import annotations

from collections import Counter
import hashlib
import json
import math
from pathlib import Path

import torch
from torch.nn import functional as F

from .encoder_adaptation_train import forward_documents
from .schema import PURPOSES, STATUSES
from .status_weight_observe import summarize_training_fit

SECURITY = frozenset(('auth', 'reset', 'transaction'))
PAIR_STATUS = {'old_first': ('old', 'current'), 'current_first': ('current', 'old'),
               'both_current': ('current', 'current'), 'example_first': ('example', 'current'),
               'both_old': ('old', 'old')}
EXPECTED_PAIRS = {'old_first': 256, 'current_first': 192, 'both_current': 192,
                  'example_first': 64, 'both_old': 64, 'repeated_literal': 256}


def full_source_batch(tokenizer, rows, device, max_tokens=1024):
    # The data owner supplies the checked complete-source tokenizer adapter.
    from .joint_context_data import full_source_batch as build
    return build(tokenizer, rows, device, max_tokens=max_tokens)


def source_groups(rows):
    groups = {name: [] for name in EXPECTED_PAIRS}
    for row in rows:
        spans = sorted(row['spans'], key=lambda s: (s['start'], s['end']))
        if len(spans) != 2:
            continue
        if spans[0]['text'] == spans[1]['text']:
            groups['repeated_literal'].append(row)
        elif all(s['purpose'] in SECURITY for s in spans):
            statuses = tuple(s['status'] for s in spans)
            for name, expected in PAIR_STATUS.items():
                if statuses == expected:
                    groups[name].append(row)
    return groups


def binding_inventory(rows, *, enforce_registered=True):
    groups = source_groups(rows)
    inventory = {name: {'rows': len(part), 'latent_scenes': len({r['scene_id'] for r in part}),
                        'ids': [r['id'] for r in part],
                        'distance_tags': dict(Counter(t for r in part for t in ('adjacent', 'distant') if 'distance:'+t in r.get('tags', [])))}
                 for name, part in groups.items()}
    paired = groups['old_first'] + groups['current_first']
    if enforce_registered and (
            {name: item['rows'] for name, item in inventory.items()} != EXPECTED_PAIRS
            or len({r['scene_id'] for r in paired}) != 192
            or inventory['repeated_literal']['latent_scenes'] != 64
            or Counter(t for r in paired for t in ('adjacent','distant') if 'distance:'+t in r.get('tags',[])) != {'adjacent':224,'distant':224}
            or any(sum('distance:'+t in r.get('tags',[]) for t in ('adjacent','distant')) != 1 for r in paired)):
        raise ValueError('Registered full-source binding slice inventory differs before inference')
    return inventory


def summarize_records(records):
    complete = [r for r in records if r.get('error') is None]
    observed = summarize_training_fit(complete)
    annotated = sum(r['annotated_candidates'] for r in records)
    return {'documents': len(records), 'completed_documents': len(complete),
            'failed_documents': len(records)-len(complete),
            'failure_types': dict(Counter(r['error'] for r in records if r.get('error') is not None)),
            'annotated_candidates': annotated, 'scored_candidates': observed['purpose']['candidates'],
            'missing_candidate_predictions': annotated-observed['purpose']['candidates'],
            'all_annotated_eligibility_decisions_correct_documents': observed['all_annotated_eligibility_decisions_correct_documents'],
            'all_annotated_eligibility_decisions_correct_rate':
                observed['all_annotated_eligibility_decisions_correct_documents']/len(records) if records else None,
            'observed_fit': observed,
            'scope': 'All source rows remain in the attempted denominator; observed CE/confusions use only completed rows, with missing targets explicit.'}


def _row_record(row, output):
    candidates, pce, sce = [], 0., 0.
    if bool(row['spans']) != (output is not None):
        raise ValueError('Full-source fit changed annotated candidate presence')
    if output is not None:
        pl, sl = output['purpose_logits'][0].float().cpu(), output['status_logits'][0].float().cpu()
        if pl.shape != (len(row['spans']), len(PURPOSES)) or sl.shape != (len(row['spans']), len(STATUSES)):
            raise ValueError('Full-source fit omitted or padded annotated candidate outputs')
        if not bool(torch.isfinite(pl).all()) or not bool(torch.isfinite(sl).all()):
            raise ValueError('Nonfinite full-source fit logits')
        p, s = pl.softmax(-1), sl.softmax(-1)
        pce = float(F.cross_entropy(pl, torch.tensor([PURPOSES.index(c['purpose']) for c in row['spans']])))
        sce = float(F.cross_entropy(sl, torch.tensor([STATUSES.index(c['status']) for c in row['spans']])))
        for i, span in enumerate(row['spans']):
            score = float(p[i, :3].sum()*s[i, STATUSES.index('current')])
            if not math.isfinite(score) or not -5e-7 <= score <= 1+5e-7:
                raise ValueError('Materially invalid full-source oracle eligibility')
            candidates.append({'start': span['start'], 'end': span['end'], 'text': span['text'],
                'gold_purpose': span['purpose'], 'gold_status': span['status'],
                'gold_eligible': span['purpose'] in SECURITY and span['status']=='current',
                'purpose_probabilities': p[i].tolist(), 'status_probabilities': s[i].tolist(),
                'raw_eligibility_without_boundary': score})
    return {'id': row['id'], 'source_sha256': hashlib.sha256(row['text'].encode()).hexdigest(),
            'annotated_candidates': len(row['spans']), 'purpose_ce': pce, 'status_ce': sce,
            'candidates': candidates, 'error': None,
            'all_annotated_eligibility_decisions_correct':
                all((c['raw_eligibility_without_boundary'] >= .5) == c['gold_eligible'] for c in candidates)}


def _failed_record(row, error):
    return {'id': row['id'], 'source_sha256': hashlib.sha256(row['text'].encode()).hexdigest(),
            'annotated_candidates': len(row['spans']), 'purpose_ce': None, 'status_ce': None,
            'candidates': [], 'error': error, 'all_annotated_eligibility_decisions_correct': False}


def _accepted(record):
    return {c['text'] for c in record['candidates'] if c['raw_eligibility_without_boundary'] >= .5}


def _pair_metrics(rows, indexed):
    count = Counter()
    for row in rows:
        record = indexed[row['id']]
        current = {s['text'] for s in row['spans'] if s['purpose'] in SECURITY and s['status']=='current'}
        invalid = {s['text'] for s in row['spans'] if s['purpose'] in SECURITY and s['status']!='current'}
        count.update(messages=1, current_value_targets=len(current), invalid_value_targets=len(invalid))
        if record['error'] is not None:
            count['failed_messages'] += 1
            continue
        accepted = _accepted(record)
        count.update(completed_messages=1, joint_success=int(current <= accepted and not (invalid & accepted)),
                     current_values_retained=len(current & accepted), invalid_values_accepted=len(invalid & accepted),
                     both_rejected=int(not ((current | invalid) & accepted)),
                     current_and_invalid_accepted=int(bool(current & accepted) and bool(invalid & accepted)))
    result = {name: count[name] for name in ('messages', 'completed_messages', 'failed_messages', 'joint_success',
        'current_value_targets', 'current_values_retained', 'invalid_value_targets', 'invalid_values_accepted',
        'both_rejected', 'current_and_invalid_accepted')}
    ratio = lambda a, b: count[a]/count[b] if count[b] else None
    result['joint_rate'] = ratio('joint_success','messages')
    # Unknown failures cannot look like favorable invalid-value rejection.
    for kind, numerator in (('current','current_values_retained'),('invalid','invalid_values_accepted')):
        missing = sum(len({s['text'] for s in r['spans'] if s['purpose'] in SECURITY
                           and (s['status']=='current')==(kind=='current')})
                      for r in rows if indexed[r['id']]['error'] is not None)
        total = count[kind+'_value_targets']; observed = total-missing
        key = 'current_value_recall' if kind=='current' else 'invalid_value_acceptance_rate'
        result[kind+'_value_missing_targets'] = missing
        result[key] = count[numerator]/observed if observed else None
        result[key+'_lower_bound'] = count[numerator]/total if total else None
        result[key+'_upper_bound'] = (count[numerator]+missing)/total if total else None
    result['observed_occurrence_fit'] = summarize_records([indexed[r['id']] for r in rows])
    return result


def _slice_metrics(rows, indexed):
    result = {'all': _pair_metrics(rows, indexed)}
    for tag in ('adjacent', 'distant'):
        result[tag] = _pair_metrics([r for r in rows if 'distance:'+tag in r.get('tags', [])], indexed)
    return result


def _repeated_metrics(rows, indexed):
    count = Counter()
    for row in rows:
        record = indexed[row['id']]
        count['messages'] += 1
        if record['error'] is not None:
            count['failed_messages'] += 1
            continue
        candidates = record['candidates']
        pp = [PURPOSES[max(range(len(PURPOSES)), key=lambda i: c['purpose_probabilities'][i])] for c in candidates]
        ps = [STATUSES[max(range(len(STATUSES)), key=lambda i: c['status_probabilities'][i])] for c in candidates]
        accepted = [c['raw_eligibility_without_boundary'] >= .5 for c in candidates]
        gold_labels = [(c['gold_purpose'], c['gold_status']) for c in candidates]
        expected = {c['text'] for c in candidates if c['gold_eligible']}
        count.update(completed_messages=1, predicted_labels_consistent=int(len(set(zip(pp, ps)))==1),
            gold_labels_consistent=int(len(set(gold_labels))==1), predicted_acceptance_consistent=int(len(set(accepted))==1),
            every_occurrence_purpose_status_correct=int(list(zip(pp, ps))==gold_labels),
            every_occurrence_eligibility_correct=int(all(v==c['gold_eligible'] for v,c in zip(accepted,candidates,strict=True))),
            deduplicated_annotated_value_action_correct=int(_accepted(record)==expected))
    result = {k: count[k] for k in ('messages','completed_messages','failed_messages','predicted_labels_consistent',
        'gold_labels_consistent','predicted_acceptance_consistent','every_occurrence_purpose_status_correct',
        'every_occurrence_eligibility_correct','deduplicated_annotated_value_action_correct')}
    result['scope'] = 'Occurrence consistency is not correctness; deduplicated annotated-value actions are oracle diagnostics, not source-only product predictions.'
    result['observed_occurrence_fit'] = summarize_records([indexed[r['id']] for r in rows])
    return result


def binding_diagnostics(rows, records, *, enforce_registered=True):
    if [r['id'] for r in rows] != [r['id'] for r in records] or len({r['id'] for r in records}) != len(rows):
        raise ValueError('Binding fit source rows omitted, reordered or duplicated')
    inventory = binding_inventory(rows, enforce_registered=enforce_registered)
    indexed = {r['id']: r for r in records}; groups = source_groups(rows)
    a, b = (_slice_metrics(groups[name], indexed) for name in ('old_first','current_first'))
    macro = {}
    for tag in ('all','adjacent','distant'):
        rates = [a[tag]['joint_rate'], b[tag]['joint_rate']]
        macro[tag] = None if any(v is None for v in rates) else sum(rates)/2
    repeated = groups['repeated_literal']
    status_groups = sorted({'/'.join(s['status'] for s in sorted(r['spans'],key=lambda s:s['start'])) for r in repeated})
    return {'inventory': inventory,
        'old_current': {'old_first': a, 'current_first': b,
                        'pooled': _slice_metrics(groups['old_first']+groups['current_first'], indexed),
                        'equal_orientation_macro_joint_rate': macro},
        'controls': {name: _slice_metrics(groups[name], indexed) for name in ('both_current','example_first','both_old')},
        'repeated_literal': {'all': _repeated_metrics(repeated,indexed),
            'by_status': {key: _repeated_metrics([r for r in repeated if '/'.join(
                s['status'] for s in sorted(r['spans'],key=lambda s:s['start']))==key],indexed) for key in status_groups},
            'by_distance': {tag:_repeated_metrics([r for r in repeated if 'distance:'+tag in r.get('tags',[])],indexed) for tag in ('adjacent','distant')}},
        'scope': 'Gold-defined training-source diagnostic; equal orientation macro is separate from pooled rate; no effect on product selector.'}


@torch.inference_mode()
def training_fit(model, tokenizer, cohorts, *, cell, device='cuda', batch_size=16, trace_path=None):
    if cell not in ('extra_common','extra_evidence') or batch_size != 16:
        raise ValueError('Require one registered cell and diagnostic batch16')
    binding_inventory(cohorts['evidence_train'])  # Source-only membership gate before the first forward.
    model.eval(); result = {}
    stream = Path(trace_path).open('x') if trace_path is not None else None
    try:
        for name, rows in cohorts.items():
            records = []
            for offset in range(0,len(rows),batch_size):
                part = rows[offset:offset+batch_size]
                try:
                    batch = full_source_batch(tokenizer,part,device,max_tokens=1024)
                    _, outputs = forward_documents(model,batch,part)
                    if len(outputs) != len(part):
                        raise ValueError('Full-source fit output/source denominator differs')
                    current = [_row_record(row,output) for row,output in zip(part,outputs,strict=True)]
                except (ValueError,RuntimeError) as exc:
                    current = [_failed_record(row,type(exc).__name__) for row in part]
                records.extend(current)
                if stream is not None:
                    for record in current:
                        stream.write(json.dumps({'cohort':name,**record},ensure_ascii=False)+'\n')
                    stream.flush()
            result[name] = {'summary': summarize_records(records), 'records': records,
                'in_sample': name!='evidence_train' or cell=='extra_evidence',
                'scope': 'Untrained train-split diagnostic corpus' if name=='evidence_train' and cell=='extra_common' else 'In-sample annotated-span fit'}
        result['evidence_train']['binding'] = binding_diagnostics(cohorts['evidence_train'],result['evidence_train']['records'])
    finally:
        if stream is not None:
            stream.close()
    return result
