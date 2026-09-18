"""Typed, source-exact entity-binding quartets; no network or model execution."""
from __future__ import annotations

from collections import Counter
import hashlib
import random
import re
import string
import unicodedata

from .bedrock_render import PURPOSE_CONTRACTS, STATUS_CONTRACTS, accept_render
from .evidence_scenes import make_value, rename_value
from .schema import semantic_tags, validate_row

VIEWS = ('base', 'semantic_edit', 'base_value_renamed', 'semantic_edit_value_renamed')
MODES = ('status_referent_swap', 'purpose_argument_swap', 'unrelated_status_change')
MARKER = re.compile(r'\{\{(VALUE|ISSUANCE|ARG)_([1-3])\}\}')
TRAIN_BRIEFS = (
    'A brief service follow-up with the disposition in its closing paragraph.',
    'A mobile notification with short paragraphs and a compact subject.',
    'An administrative notice describing requests before their outcomes.',
    'A friendly support reply whose opening summarizes the outcomes.',
    'A service handoff note with distinct context and action paragraphs.',
    'A concise bulleted message without field-name or status tables.',
    'An account update using a contrastive sentence to distinguish requests.',
    'A helpdesk explanation with the purpose stated after each value.',
    'A formal confirmation with the outcome before the request details.',
    'A conversational reminder using full sentences and no headings.',
    'A short question-and-answer notice, each question naming its request.',
    'A process update with a short preamble and a separate final instruction.',
    'A service clarification that groups the values together in the middle.',
    'A compact request recap with the purpose woven into relative clauses.',
    'A support resolution that explains a correction without quoting old mail.',
    'A polite action reminder that puts the service details at the end.',
)
HELD_BRIEFS = (
    'A dispatch note with a parenthetical explanation attached to each request.',
    'An acknowledgement using parallel independent clauses joined by semicolons.',
    'A compact dialogue between an unnamed service and its recipient.',
    'A follow-up that embeds request details inside subordinate clauses.',
    'A service advisory that starts with a brief exception and ends with a recap.',
    'An informal postscript containing the request values after the main decision.',
    'A support note organised as observations followed by their implications.',
    'A short narrative describing two service events in reverse narrative order.',
)
ALPHABETS = (('latin_lower', string.ascii_lowercase), ('latin_upper', string.ascii_uppercase),
             ('ascii_decimal', string.digits), ('arabic_indic_decimal', '٠١٢٣٤٥٦٧٨٩'),
             ('greek_lower', 'αβγδεζηθ'))


def format_signature(value):
    def alphabet(char):
        return next((name for name, chars in ALPHABETS if char in chars),
                    'combining' if unicodedata.category(char).startswith('M') else 'separator')
    return {'codepoints': len(value), 'categories': [unicodedata.category(c) for c in value],
            'alphabets': [alphabet(c) for c in value],
            'separators': [(i, c) for i, c in enumerate(value)
                           if not c.isalnum() and not unicodedata.category(c).startswith('M')]}


def require_noncolliding(values, name):
    if any(not isinstance(v, str) or not v or '{{' in v or '}}' in v for v in values):
        raise ValueError(f'Invalid {name}')
    folded = [v.casefold() for v in values]
    if any(a in b or b in a for i, a in enumerate(folded) for b in folded[i + 1:]):
        raise ValueError(f'Substring or casefold collision among {name}')


def _block_modes(seed, block, version='v4'):
    rng = random.Random(f'entity-{version}:modes:{seed}:{block}')
    modes = [MODES[0]] * 8 + [MODES[1]] * 4 + [MODES[2]] * 4
    rng.shuffle(modes)
    return modes


def make_plan(index, seed=47, version='v4'):
    if version not in ('v4', 'v5'):
        raise ValueError('Unknown entity-binding recipe version')
    if not 0 <= index < 80:
        raise ValueError('The frozen collection contains exactly 80 context plans')
    split = 'train' if index < 64 else 'dev'
    local = index if split == 'train' else index - 64
    rng = random.Random(f'entity-{version}:{seed}:{index}')
    modes = _block_modes(seed, index // 16, version)
    mode = modes[index % 16]
    states = ['old'] * 4 + ['example'] * 2 + ['unresolved'] * 2
    random.Random(f'entity-{version}:states:{seed}:{index // 16}').shuffle(states)
    rank = sum(m == MODES[0] for m in modes[:index % 16])
    security = rng.choice(('auth', 'reset', 'transaction'))
    roles = ([security, security] if mode == MODES[0] else
             [security, rng.choice(('coupon', 'reference'))] if mode == MODES[1] else
             [security, 'coupon', 'reference'])
    status = ['current', states[rank]] if mode == MODES[0] else ['current'] * len(roles)
    if mode == MODES[2]:
        status[-1] = 'old'
    indices = list(range(len(roles)))
    rng.shuffle(indices)
    roles, status = [roles[i] for i in indices], [status[i] for i in indices]
    aliases = ('amber', 'silver', 'indigo', 'copper', 'violet', 'coral', 'jade', 'ivory') if split == 'train' else ('moss', 'pearl', 'ochre', 'plum', 'slate', 'umber', 'rust', 'teal')
    names = [f'the {word} request' for word in rng.sample(aliases, len(roles))]
    values = []
    while len(values) < len(roles):
        value = make_value(rng, rng.randrange(7))
        if rng.randrange(12) == 0:
            value = ''.join(rng.choice('abcde') + '\u0301' + rng.choice(string.digits) for _ in range(2))
        try:
            require_noncolliding(values + [value] + [rename_value(v) for v in values + [value]], 'values and renames')
        except ValueError:
            continue
        values.append(value)
    entities = [{'key': f'entity_{i + 1}', 'alias': names[i], 'value': values[i],
                 'renamed_value': rename_value(values[i]), 'purpose': roles[i], 'status': status[i]}
                for i in range(len(roles))]
    swappable = list(range(len(roles))) if mode != MODES[2] else [i for i, p in enumerate(roles) if p not in ('auth', 'reset', 'transaction')]
    bindings = list(range(len(roles)))
    left, right = swappable
    bindings[left], bindings[right] = bindings[right], bindings[left]
    briefs = TRAIN_BRIEFS if split == 'train' else HELD_BRIEFS
    return {'id': f'entity-binding-{version}-{seed}-{index:03d}', 'index': index, 'seed': seed,
            'split': split, 'family': f'entity_binding_{split}_{local % len(briefs):02d}',
            'brief': briefs[local % len(briefs)], 'mode': mode, 'entities': entities,
            'base_bindings': list(range(len(entities))), 'edit_bindings': bindings,
            'issuance_order': rng.sample(list(range(len(entities))), len(entities)),
            'decision_order': rng.sample(list(range(len(entities))), len(entities))}


def writer_payload(plan):
    """No concrete opaque values or aliases are needed by the writer."""
    entities = []
    for i, entity in enumerate(plan['entities'], 1):
        entities.append({'issuance_alias_slot': f'{{{{ISSUANCE_{i}}}}}', 'value_slot': f'{{{{VALUE_{i}}}}}',
                         'issuance_purpose': 'neutral; ALL purpose information belongs to the decision argument' if plan['mode'] == MODES[1] else PURPOSE_CONTRACTS[entity['purpose']],
                         'decision_argument_slot': f'{{{{ARG_{i}}}}}',
                         'decision_purpose': PURPOSE_CONTRACTS[entity['purpose']] if plan['mode'] == MODES[1] else 'Do not restate purpose here: the validity clause applies to whichever request this argument names.',
                         'decision_status': STATUS_CONTRACTS[entity['status']]})
    return {'construction_brief': plan['brief'], 'mode': plan['mode'], 'slots': entities,
            'issuance_order': [i + 1 for i in plan['issuance_order']],
            'decision_order': [i + 1 for i in plan['decision_order']]}


def validate_template(plan, written):
    if not isinstance(written, dict) or set(written) != {'subject', 'body'} or any(not isinstance(v, str) for v in written.values()):
        raise ValueError('Writer must return exactly subject/body strings')
    raw = written['subject'] + '\n' + written['body']
    if not written['body'].strip() or len(raw) > 12000:
        raise ValueError('Empty or oversized context')
    expected = {f'{kind}_{i + 1}' for i in range(len(plan['entities'])) for kind in ('VALUE', 'ISSUANCE', 'ARG')}
    found = [f'{m[0]}_{m[1]}' for m in MARKER.findall(raw)]
    if set(found) != expected or len(found) != len(expected):
        raise ValueError('Missing, repeated or unrecognized typed slot')
    residue = MARKER.sub('', raw)
    if '{{' in residue or '}}' in residue:
        raise ValueError('Unknown or malformed marker')
    aliases = [e['alias'] for e in plan['entities']]
    require_noncolliding(aliases, 'aliases')
    values = [e[k] for e in plan['entities'] for k in ('value', 'renamed_value')]
    require_noncolliding(values, 'values and renames')
    for value in aliases + values:
        if value.casefold() in residue.casefold():
            raise ValueError('Writer leaked a literal outside its declared slot')
    for field, order in (('VALUE', plan['issuance_order']), ('ARG', plan['decision_order'])):
        observed = [int(number) - 1 for kind, number in MARKER.findall(raw) if kind == field]
        if observed != order:
            raise ValueError('Writer did not preserve the declared independent orders')
    sequence = MARKER.findall(raw)
    for i in range(len(plan['entities'])):
        number = str(i + 1)
        if abs(sequence.index(('ISSUANCE', number)) - sequence.index(('VALUE', number))) != 1:
            raise ValueError('Each immutable issuance alias must be adjacent to its own value among slots')


def _fill(plan, written, view):
    edited, renamed = view.startswith('semantic_edit'), view.endswith('value_renamed')
    bindings = plan['edit_bindings'] if edited else plan['base_bindings']
    slots = []
    def replace(match):
        kind, number = match.groups(); index = int(number) - 1
        target = bindings[index] if kind == 'ARG' else index
        entity = plan['entities'][target]
        value = entity['renamed_value' if renamed else 'value'] if kind == 'VALUE' else entity['alias']
        slots.append({'marker': match.group(), 'kind': kind, 'entity_key': entity['key'], 'value': value})
        return value
    fields = {key: MARKER.sub(replace, written[key]) for key in ('subject', 'body')}
    return fields, slots


def render_quartet(plan, written, normalize, token_count):
    validate_template(plan, written)
    result, skeletons = [], []
    for view in VIEWS:
        fields, slots = _fill(plan, written, view)
        text = normalize(fields['subject'], fields['body'], '')
        if not isinstance(text, str) or not text or token_count(text) > 512:
            raise ValueError('Full normalized message exceeds the actual token gate')
        counts = Counter(slot['value'] for slot in slots)
        if any(text.count(value) != count for value, count in counts.items()):
            raise ValueError('Normalizer removed, duplicated or leaked a slot literal')
        cursor = 0
        for slot in slots:
            start = text.find(slot['value'], cursor)
            if start < 0:
                raise ValueError('Normalizer reordered source slots')
            slot.update(start=start, end=start + len(slot['value']))
            cursor = slot['end']
        skeleton = text
        for slot in reversed(slots):
            skeleton = skeleton[:slot['start']] + slot['marker'] + skeleton[slot['end']:]
        skeletons.append(skeleton)
        result.append({'view': view, **fields, 'text': text, 'slots': slots, 'tokens': token_count(text)})
    if len(set(skeletons)) != 1:
        raise ValueError('Normalization changed text outside the permitted source slots')
    source_order = {str(index + 1): str(rank + 1) for rank, index in enumerate(plan['issuance_order'])}
    canonical = MARKER.sub(lambda match: '{{' + match[1] + '_' + source_order[match[2]] + '}}', skeletons[0])
    kinds_only = MARKER.sub(lambda match: '{{' + match[1] + '}}', skeletons[0])
    for view in result:
        view['typed_skeleton_sha256'] = hashlib.sha256(canonical.encode()).hexdigest()
        view['slot_kind_skeleton_sha256'] = hashlib.sha256(kinds_only.encode()).hexdigest()
    for entity in plan['entities']:
        if format_signature(entity['value']) != format_signature(entity['renamed_value']):
            raise ValueError('Value renaming changed measured Unicode format')
    return result


def expected_candidates(plan, view):
    edited, renamed = view.startswith('semantic_edit'), view.endswith('value_renamed')
    bindings = plan['edit_bindings'] if edited else plan['base_bindings']
    inverse = {entity: clause for clause, entity in enumerate(bindings)}
    expected = []
    for i, entity in enumerate(plan['entities']):
        decision = plan['entities'][inverse[i]]
        purpose = decision['purpose'] if plan['mode'] == MODES[1] else entity['purpose']
        status = decision['status']
        expected.append({'value': entity['renamed_value' if renamed else 'value'], 'purpose': purpose, 'status': status})
    return expected


def admit_view(plan, rendered, judgment):
    view = rendered['view']; candidates = expected_candidates(plan, view)
    admission_plan = {'id': plan['id'] + '-' + view, 'family': plan['family'], 'candidates': candidates}
    row, sidecar = accept_render(admission_plan, {k: rendered[k] for k in ('subject', 'body')}, rendered['text'], judgment)
    row.update(scene_id=plan['id'], split=plan['split'], variant=view)
    version = plan['id'].split('-')[2]
    row['tags'] = sorted(set(['english', 'synthetic_binding_' + version, 'bedrock_weak_supervision', 'mode:' + plan['mode'], *semantic_tags(row['spans'])]))
    validate_row(row)
    values = {candidate['value']: entity['key'] for candidate, entity in zip(candidates, plan['entities'], strict=True)}
    sidecar.update(pair_id=plan['id'], intervention=view, candidate_keys=[values[s['text']] for s in row['spans']])
    return row, sidecar


def validate_pair_contract(plan, admitted):
    """Verify stable occurrence alignment and semantic intervention invariants."""
    if len(admitted) != 4 or tuple(row['variant'] for row, _ in admitted) != VIEWS:
        raise ValueError('A quartet must have the exact declared view order')
    key_order = admitted[0][1]['candidate_keys']
    expected_keys = {entity['key'] for entity in plan['entities']}
    if len(key_order) != len(set(key_order)) or set(key_order) != expected_keys:
        raise ValueError('Missing or duplicate stable candidate keys')
    keyed = []
    for (row, sidecar), view in zip(admitted, VIEWS, strict=True):
        validate_row(row)
        if (sidecar['candidate_keys'] != key_order or sidecar['id'] != row['id']
                or sidecar['pair_id'] != plan['id'] or sidecar['intervention'] != view
                or row['scene_id'] != plan['id'] or row['split'] != plan['split']
                or row['family'] != plan['family'] or len(row['spans']) != len(key_order)):
            raise ValueError('Quartet occurrence order or lineage changed')
        values = dict(zip(key_order, row['spans'], strict=True))
        expected = dict(zip([e['key'] for e in plan['entities']], expected_candidates(plan, view), strict=True))
        for key, span in values.items():
            want = expected[key]
            if (span['text'], span['purpose'], span['status']) != (want['value'], want['purpose'], want['status']):
                raise ValueError('Quartet labels or literals disagree with its semantic program')
        keyed.append(values)
    base, edit = keyed[:2]
    purpose_changes = sum(base[k]['purpose'] != edit[k]['purpose'] for k in key_order)
    status_changes = sum(base[k]['status'] != edit[k]['status'] for k in key_order)
    eligible_changes = sum(base[k]['eligible'] != edit[k]['eligible'] for k in key_order)
    expected = {'status_referent_swap': (0, 2, 2), 'purpose_argument_swap': (2, 0, 2),
                'unrelated_status_change': (0, 2, 0)}[plan['mode']]
    if (purpose_changes, status_changes, eligible_changes) != expected:
        raise ValueError('Declared changed/unchanged mode invariants failed')
    for before, after in ((keyed[0], keyed[2]), (keyed[1], keyed[3])):
        if any((before[k]['purpose'], before[k]['status'], before[k]['eligible']) !=
               (after[k]['purpose'], after[k]['status'], after[k]['eligible']) for k in key_order):
            raise ValueError('Value renaming changed a semantic label')
