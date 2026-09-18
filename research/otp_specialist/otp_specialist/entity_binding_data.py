"""Bounded Bedrock collection of complete, blind-adjudicated binding quartets.

This collector produces weak-supervision candidates, never automatic training
admission. Requests and completions are flushed incrementally; interrupted runs
are preserved, not resumed or retried. Only the parent-approved CLI launches
network calls; importing and testing the renderer is offline.
"""
from __future__ import annotations

import argparse
from collections import Counter
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess

from . import bedrock_render
from .data import CommandNormalizer
from .entity_binding_scenes import VIEWS, admit_view, make_plan, render_quartet, validate_pair_contract, writer_payload
from .experiment import sha256
from .schema import DatasetAudit

WRITER = '''Write an original, natural English transactional message as JSON with exactly subject and body strings.
Follow the construction brief and the supplied typed slot specifications. Every VALUE, ISSUANCE and ARG marker must appear exactly once, unchanged. Do not invent other markers, opaque values, identifiers, dates or links.
Each ISSUANCE and ARG marker expands to a complete noun phrase including its article and noun, such as 'the named request'. Do not precede these markers with 'your' or 'the', or follow them with another 'request'.
An ISSUANCE marker names the request permanently associated with its adjacent VALUE marker. Keep each such alias and value unambiguously associated, in the requested issuance order. All validity statements belong in clauses with ARG markers, never beside immutable issuance aliases. Each ARG marker supplies the sole named referent of its decision clause; its argument can be exchanged with another request name without changing the rest of the text.
For purpose_argument_swap, issuance material must be neutral about purpose; ALL purpose-bearing action descriptions belong to the ARG clauses. Otherwise, issuance material establishes purpose and ARG clauses establish validity without repeating purpose.
Order decision clauses as requested, independently of issuance order. Do not use first/second, earlier/later or code shape as the referent. Preserve the same grammatical role for exchanged argument names. Some requests are current without requiring a repetitive status field; all labels must nevertheless be established by the visible final message.
Do not output a status table, plan, annotation, quoted old email, HTML, placeholders other than the supplied markers, or a list of latent labels. The text should read naturally after ordinary request descriptions and values are substituted.'''
JUDGE = bedrock_render.JUDGE + '\nNatural-language request descriptions identify entities; do not mistake those descriptions themselves for opaque codes. Resolve the stated purpose and validity separately for each exact value.'
ROOT = Path(__file__).resolve().parents[1]
SOURCE_NAMES = ('entity_binding_data.py', 'entity_binding_scenes.py', 'entity_binding_recipe_v5.py', 'bedrock_render.py',
                'evidence_scenes.py', 'data.py', 'schema.py', 'experiment.py',
                'deployed_tokenization.py', 'tokenization.py', 'source_alignment.py')


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_NAMES}


def _default(value):
    if isinstance(value, datetime):
        return value.isoformat()
    raise TypeError(f'Unsupported trace metadata type: {type(value).__name__}')


def _json(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, default=_default)


def write_json(path, value):
    with path.open('w') as stream:
        stream.write(_json(value) + '\n'); stream.flush(); os.fsync(stream.fileno())


def append_rows(path, values):
    with path.open('a') as stream:
        for value in values:
            stream.write(_json(value) + '\n')
        stream.flush(); os.fsync(stream.fileno())


def read_rows(path):
    return [json.loads(line) for line in path.read_text().splitlines() if line.strip()]


class Journal:
    def __init__(self, directory, limit, inherited_calls=0):
        self.path = directory/'attempts.jsonl'
        self.limit, self.inherited_calls = limit, inherited_calls
        self.started = self.finished = 0
        self.usage = Counter()
        self.stage_calls = Counter()
        self.outcomes = Counter()
        self.last_outcome = None
        self.transport_error_streak = 0

    def call(self, invoke, stage, identifier, model, system, payload):
        if self.started >= self.limit or self.inherited_calls + self.started >= 400:
            raise RuntimeError('Declared cumulative Bedrock call budget exhausted')
        self.started += 1
        self.stage_calls[stage] += 1
        call_id = self.started
        append_rows(self.path, [{'event': 'call_started', 'call_id': call_id, 'stage': stage,
                                'id': identifier, 'model': model, 'request': payload}])
        answer, trace = invoke(model, system, payload)
        # Preserve both the parsed result and original response even on failure.
        append_rows(self.path, [{'event': 'call_completed', 'call_id': call_id, 'stage': stage,
                                'id': identifier, 'answer': answer, 'trace': trace}])
        self.finished += 1
        for key, value in (trace.get('response') or {}).get('usage', {}).items():
            if isinstance(value, (int, float)):
                self.usage[key] += value
        # call_json also labels JSON/schema/stop-reason errors. An actual
        # response proves transport succeeded even when its content is unusable.
        transport_failed = bool(trace.get('error')) and trace.get('response') is None
        stop = (trace.get('response') or {}).get('stopReason')
        self.last_outcome = ('transport_client_error' if transport_failed else
                             'stop:' + stop if stop and stop != 'end_turn' else
                             'invalid_response' if trace.get('error') else 'response_received')
        self.outcomes[stage + ':' + self.last_outcome] += 1
        self.transport_error_streak = self.transport_error_streak + 1 if transport_failed else 0
        if self.transport_error_streak >= 3:
            raise RuntimeError('Three consecutive transport/client errors; collection circuit open')
        return answer


def _prior_state(path, config, plans):
    if path is None:
        return [], [], [], 0
    previous = json.loads((path/'completion.json').read_text())
    prior_config = json.loads((path/'config.json').read_text())
    if not previous['complete'] or prior_config['phase'] != 'canary' or previous['planned_contexts'] != 16:
        raise ValueError('Expansion requires a completed 16-context canary, not a partial run')
    for key in ('seed', 'writer', 'judge', 'region', 'source_sha256', 'normalizer_sha256',
                'tokenizer_files', 'protocol_sha256', 'full_plans_sha256'):
        if prior_config[key] != config[key]:
            raise ValueError(f'Canary/expansion contract changed: {key}')
    for filename, digest in previous['files_sha256'].items():
        if sha256(path/filename) != digest:
            raise ValueError('Prior canary artifact changed')
    old_plans = read_rows(path/'plans.jsonl')
    if old_plans != plans[:16] or previous['calls_started'] > 80:
        raise ValueError('Prior canary plans or call accounting are invalid')
    started = [r for r in read_rows(path/'attempts.jsonl') if r['event'] == 'call_started']
    if len(started) != previous['calls_started']:
        raise ValueError('Prior request journal and summary differ')
    inherited = read_rows(path/'train.jsonl')
    sidecars = read_rows(path/'train.evidence.jsonl')
    bindings = read_rows(path/'bindings.jsonl')
    if read_rows(path/'dev.jsonl') or read_rows(path/'dev.evidence.jsonl'):
        raise ValueError('Training-only canary unexpectedly contains held rows')
    if [r['id'] for r in inherited] != [r['id'] for r in sidecars]:
        raise ValueError('Prior row/sidecar identity mismatch')
    return inherited, sidecars, bindings, previous['calls_started']


def collect(*, output, phase, seed, writer, judge, region, normalize, token_count,
            invoke, normalizer_sha256, tokenizer_files, protocol_sha256, prior_canary=None,
            recipe='v4'):
    """Dependency-injected offline-testable collector. invoke is the sole API boundary."""
    output = Path(output)
    if output.exists() or phase not in ('canary', 'remaining') or writer == judge:
        raise ValueError('Use a fresh output, valid phase and distinct writer/judge models')
    if (phase == 'remaining') != (prior_canary is not None):
        raise ValueError('Only expansion requires a completed prior canary')
    if recipe not in ('v4', 'v5'):
        raise ValueError('Unknown collection recipe')
    if recipe == 'v5' and phase != 'canary':
        raise ValueError('V5 expansion is disabled until independent admission and fit artifact gates are implemented')
    sources = source_hashes()
    plans = [make_plan(i, seed, recipe) for i in range(80)]
    writer_prompt, judge_prompt, payload_for = WRITER, JUDGE, writer_payload
    if recipe == 'v5':
        from . import entity_binding_recipe_v5 as revised
        writer_prompt, judge_prompt = revised.WRITER, JUDGE + revised.JUDGE_ADDITION
        payload_for = revised.writer_payload
    import hashlib
    plan_sha = hashlib.sha256(_json(plans).encode()).hexdigest()
    config = {'version': 'entity-binding-' + recipe, 'phase': phase, 'seed': seed, 'writer': writer, 'judge': judge,
              'region': region, 'source_sha256': sources, 'normalizer_sha256': normalizer_sha256,
              'tokenizer_files': tokenizer_files, 'protocol_sha256': protocol_sha256,
              'full_plans_sha256': plan_sha, 'writer_prompt': writer_prompt, 'judge_prompt': judge_prompt,
              'started_utc': datetime.now(timezone.utc),
              'max_output_tokens': {'writer': 2048, 'judge': 1024} if recipe == 'v5' else 1024,
              'call_limit': 80 if phase == 'canary' else 320, 'max_cumulative_calls': 400,
              'automatic_retries': 0, 'admission': 'Model-filtered synthetic candidates only; independent quartet audit required before training'}
    old_rows, old_sidecars, old_bindings, prior_calls = _prior_state(Path(prior_canary) if prior_canary else None, config, plans)
    selected = plans[:16] if phase == 'canary' else plans[16:]
    output.mkdir(parents=True)
    config['prior_canary'] = None if prior_canary is None else {'path': str(prior_canary), 'completion_sha256': sha256(Path(prior_canary)/'completion.json')}
    write_json(output/'config.json', config)
    append_rows(output/'plans.jsonl', selected)
    # Every planned future context is bound before any request, without rendering
    # or revealing held text to a training-time model.
    append_rows(output/'full-plans.jsonl', plans)
    for split in ('train', 'dev'):
        append_rows(output/(split+'.jsonl'), old_rows if split == 'train' else [])
        append_rows(output/(split+'.evidence.jsonl'), old_sidecars if split == 'train' else [])
    append_rows(output/'bindings.jsonl', old_bindings)
    journal = Journal(output, config['call_limit'], prior_calls)
    audit = DatasetAudit()
    for row in old_rows:
        audit.add(row)
    skeleton_splits = {item['slot_kind_skeleton_sha256']: 'train' for item in old_bindings}
    decisions, accepted = [], 0
    try:
        if recipe == 'v5':
            write_json(output/'preflight.json', revised.preflight_plans(plans, normalize, token_count))
        for plan in selected:
            written = journal.call(invoke, 'writer', plan['id'], writer, writer_prompt, payload_for(plan))
            reasons, admitted = [], []
            try:
                if recipe == 'v5' and written is None:
                    raise ValueError('Writer did not produce usable JSON: ' + str(journal.last_outcome))
                rendered = render_quartet(plan, written, normalize, token_count)
            except (ValueError, RuntimeError, TypeError) as error:
                reasons.append({'stage': 'render', 'error': type(error).__name__, 'reason': str(error)})
                rendered = []
            for view in rendered:
                identifier = plan['id'] + '-' + view['view']
                judgment = journal.call(invoke, 'judge', identifier, judge, judge_prompt, {'message_text': view['text']})
                try:
                    admitted.append(admit_view(plan, view, judgment))
                except (ValueError, TypeError, KeyError) as error:
                    reasons.append({'stage': 'judge', 'view': view['view'], 'error': type(error).__name__, 'reason': str(error)})
            if not reasons and len(admitted) == 4:
                # Audit a copy before committing any part of the quartet.
                import copy
                trial = copy.deepcopy(audit)
                try:
                    validate_pair_contract(plan, admitted)
                    skeleton = rendered[0]['slot_kind_skeleton_sha256']
                    if skeleton in skeleton_splits and skeleton_splits[skeleton] != plan['split']:
                        raise ValueError('Normalized typed-slot skeleton reused across train/held splits')
                    for row, _ in admitted:
                        trial.add(row)
                except ValueError as error:
                    reasons.append({'stage': 'dataset', 'error': type(error).__name__, 'reason': str(error)})
                if not reasons:
                    audit = trial
                    skeleton_splits[skeleton] = plan['split']
                    append_rows(output/(plan['split']+'.jsonl'), [row for row, _ in admitted])
                    append_rows(output/(plan['split']+'.evidence.jsonl'), [side for _, side in admitted])
                    append_rows(output/'bindings.jsonl', [{'id': row['id'], 'pair_id': plan['id'], 'view_order': list(VIEWS),
                        'tokens': view['tokens'], 'slots': view['slots'],
                        'typed_skeleton_sha256': view['typed_skeleton_sha256'],
                        'slot_kind_skeleton_sha256': view['slot_kind_skeleton_sha256']}
                        for (row, _), view in zip(admitted, rendered, strict=True)])
                    accepted += 1
            decision = {'id': plan['id'], 'split': plan['split'], 'mode': plan['mode'],
                        'model_accepted': not reasons and len(admitted) == 4, 'reasons': reasons}
            decisions.append(decision)
            append_rows(output/'decisions.jsonl', [decision])
            write_json(output/'progress.json', {'complete': False, 'attempted_contexts': len(decisions),
                'model_accepted_quartets': accepted, 'calls_started': journal.started,
                'calls_completed': journal.finished, 'inherited_calls': prior_calls})
            print(json.dumps({'contexts': len(decisions), 'accepted_quartets': accepted, 'calls': journal.started}), flush=True)
        if source_hashes() != sources:
            raise RuntimeError('Collector or shared helper sources changed during collection')
        counts = Counter((r['mode'], r['model_accepted']) for r in decisions)
        summary = {'complete': True, 'planned_contexts': len(selected), 'attempted_contexts': len(decisions),
                   'model_accepted_quartets': accepted, 'quarantined_quartets': len(selected)-accepted,
                   'calls_started': journal.started, 'calls_completed': journal.finished,
                   'inherited_calls': prior_calls, 'cumulative_calls': prior_calls + journal.started,
                   'usage': dict(journal.usage), 'dataset_audit': audit.summary(),
                   'response_outcomes': dict(journal.outcomes),
                   'usage_scope': 'Current phase calls only; prior token usage remains in the bound prior canary completion',
                   'per_mode': {m: {'attempted': sum(v for (mode, _), v in counts.items() if mode == m),
                                    'model_accepted': counts[m, True]} for m in sorted({r['mode'] for r in decisions})},
                   'independent_human_audit': False, 'training_admitted': False,
                   'candidate_annotations_complete': False,
                   'cross_split_typed_slot_skeleton_audit': 'Exact normalized prose with value/alias slots masked by kind; collisions rejected, semantic near-duplicates not established independent',
                   'files_sha256': {p.name: sha256(p) for p in output.iterdir() if p.is_file()}}
        write_json(output/'completion.json', summary)
        return summary
    except BaseException as error:
        write_json(output/'aborted.json', {'complete': False, 'error': type(error).__name__,
                   'reason': str(error), 'planned_contexts': len(selected),
                   'attempted_contexts_completed': len(decisions), 'calls_started': journal.started,
                   'calls_completed': journal.finished, 'cumulative_calls_started': prior_calls + journal.started,
                   'calls_started_by_stage': dict(journal.stage_calls),
                   'response_outcomes': dict(journal.outcomes),
                   'transport_error_streak': journal.transport_error_streak,
                   'preserved_model_accepted_quartets': accepted, 'automatic_retry': False})
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--phase', choices=('canary', 'remaining'), required=True)
    parser.add_argument('--recipe', choices=('v4', 'v5'), default='v4')
    parser.add_argument('--prior-canary', type=Path)
    parser.add_argument('--normalizer', type=Path, required=True)
    parser.add_argument('--tokenizer', type=Path, required=True, help='Hash-bound deployed Ettin bundle')
    parser.add_argument('--writer', required=True)
    parser.add_argument('--judge', required=True)
    parser.add_argument('--seed', type=int)
    parser.add_argument('--region', default='us-east-1')
    args = parser.parse_args()
    if args.seed is None:
        args.seed = 53 if args.recipe == 'v5' else 47
    if args.recipe == 'v5' and args.phase != 'canary':
        parser.error('V5 expansion is disabled pending audited admission and fit artifact gates')
    # Raw synthetic model outputs stay in ignored research artifacts.
    if not args.output.resolve().is_relative_to((ROOT/'artifacts').resolve()):
        parser.error('Collection output must be inside the ignored research artifacts directory')
    ignored = subprocess.run(['git', 'check-ignore', '--quiet', str(args.output.resolve())], cwd=ROOT)
    if ignored.returncode != 0:
        parser.error('Output directory must be ignored by Git')
    from .deployed_tokenization import load_deployed_tokenizer
    tokenizer = load_deployed_tokenizer(args.tokenizer)
    manifest = json.loads((args.tokenizer/'manifest.json').read_text())
    files = manifest.get('tokenizer_files')
    if manifest.get('model_kind') != 'ettin' or not isinstance(files, dict) or not files:
        parser.error('Require the official pinned Ettin tokenizer bundle')
    files = {name: sha256(args.tokenizer/name) for name in files}
    normalizer_hash = sha256(args.normalizer)
    protocol = ROOT/('experiments/entity_binding_curriculum_' + args.recipe + '.json')
    protocol_hash = sha256(protocol)
    if args.recipe == 'v5':
        from .entity_binding_recipe_v5 import validate_runtime
        validate_runtime(json.loads(protocol.read_text()), seed=args.seed, writer=args.writer,
                         judge=args.judge, region=args.region, normalizer_sha256=normalizer_hash,
                         tokenizer_files=files)
    import boto3
    from botocore.config import Config
    client = boto3.client('bedrock-runtime', region_name=args.region,
        config=Config(connect_timeout=10, read_timeout=120, retries={'total_max_attempts': 1}))
    def invoke(model, system, payload):
        limit = 2048 if args.recipe == 'v5' and model == args.writer else 1024
        return bedrock_render.call_json(client, model, system, payload, max_tokens=limit)
    with CommandNormalizer([str(args.normalizer.resolve())]) as normalize:
        result = collect(output=args.output, phase=args.phase, seed=args.seed, writer=args.writer, judge=args.judge,
            region=args.region, normalize=normalize, token_count=lambda text: len(tokenizer.encode(text).input_ids),
            invoke=invoke, normalizer_sha256=normalizer_hash, tokenizer_files=files,
            protocol_sha256=protocol_hash, prior_canary=args.prior_canary, recipe=args.recipe)
    if sha256(args.normalizer) != normalizer_hash or sha256(protocol) != protocol_hash or any(sha256(args.tokenizer/name) != digest for name, digest in files.items()):
        result['complete'] = False; result['integrity_error'] = 'Normalizer, tokenizer or protocol changed'
        write_json(args.output/'completion.json', result)
        raise RuntimeError(result['integrity_error'])
    print(json.dumps(result, indent=2))


if __name__ == '__main__':
    main()
