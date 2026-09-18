"""Prospective collection repair after the frozen v4 admission failure.

No relaxed labels, source matching, retries or added model calls. The original
v4 recipe remains available; v5 expansion needs a separately implemented gate.
"""
from __future__ import annotations

import unicodedata

from .entity_binding_scenes import MODES, render_quartet

WRITER = '''Write one original natural English service email. Return one JSON object with exactly subject and body strings, no extra fields.
Use every supplied {{VALUE_n}}, {{ISSUANCE_n}} and {{ARG_n}} marker exactly once and unchanged. Never invent another marker, identifier, date or link. ISSUANCE and ARG markers expand to complete noun phrases such as "the named request"; do not add an article or another "request" around them.
Bind each ISSUANCE marker unambiguously to its own adjacent VALUE marker. Preserve the requested issuance and decision orders, which are independent. Refer to requests only through the supplied markers, never by first/second or earlier/later.
Each slot specification gives facts to communicate, not sentences to copy. Write natural paraphrases of those facts. Do not include policy instructions, alternative possible purposes, conditional unknown-purpose caveats, label names, or statements about "the text" in the email. Every value's actual intended use must be clear. Avoid generic "verification" when the requested action is specifically password recovery or payment approval.
For status swaps and unrelated controls, the immutable issuance wording establishes each value's intended use, without asserting that it is usable now. Only the ARG clause establishes current validity. For purpose swaps, issuance wording is neutral; all action/purpose information belongs exclusively to the corresponding ARG clause.
The ARG marker is the sole named referent of its decision clause. Describe that request's code/value disposition, not the request itself as if it were a speaker. Its noun phrase can be exchanged with another ARG without changing any other wording. A noncurrent value retains its stated intended purpose. Uncertain validity means the service cannot confirm whether it works, not that its purpose is unknown.
Follow the construction brief, but facts and binding take priority. Keep the message concise, under 180 words. Do not use quoted old mail, HTML, a status table, or a plan. Return the complete JSON.'''

# These are instructions to paraphrase, not rendered sentence templates.
PURPOSE_FACTS = {
    'auth': 'Confirm an account sign-in using the value.',
    'reset': 'Choose a replacement password for a forgotten password using the value.',
    'transaction': 'Approve a bank transfer that is waiting for authorization using the value.',
    'coupon': 'Redeem a shopping discount using the value.',
    'reference': 'Identify a support ticket using the value as its reference.',
}
STATUS_FACTS = {
    'current': 'The value is usable now for the named purpose.',
    'old': 'The value has been revoked and can no longer be used.',
    'example': 'The value is only an illustration and cannot be used for a real action.',
    'unresolved': 'The service cannot confirm whether the value is still usable.',
}
JUDGE_ADDITION = '''
Return exactly an object with a candidates array, never a bare array. Each value must be copied exactly, including spaces, letter case, Unicode letters, digits and combining marks. Do not transliterate.
Follow each named request from its value assignment to its purpose and final validity clause. A revoked or illustrative value still has its stated intended purpose. An identifier can be assigned before its purpose is described later. Decide only from the message; do not invent a connection. Evidence must include the exact clause establishing the purpose and the exact clause establishing validity when they are separate, with the source linkage needed to identify the value. Quotes must occur uniquely; use a longer exact quote if a shorter one repeats.'''


def validate_runtime(protocol, *, seed, writer, judge, region, normalizer_sha256, tokenizer_files):
    """Reject a prospective protocol/runtime mismatch before client creation."""
    declared = protocol['collection_v5']
    actual = {'seed': seed, 'writer': writer, 'judge': judge, 'region': region,
              'tokenizer_files': tokenizer_files}
    if any(declared.get(key) != value for key, value in actual.items()):
        raise ValueError('Runtime does not match the frozen v5 collection protocol')
    if declared['normalizer']['sha256'] != normalizer_sha256:
        raise ValueError('Normalizer digest does not match the v5 source-fidelity protocol')
    if (declared['writer_max_tokens'], declared['judge_max_tokens']) != (2048, 1024):
        raise ValueError('Stage output limits differ from the frozen v5 recipe')


def writer_payload(plan):
    purpose_swap = plan['mode'] == MODES[1]
    slots = []
    for i, entity in enumerate(plan['entities'], 1):
        slots.append({
            'issuance_alias_slot': f'{{{{ISSUANCE_{i}}}}}',
            'value_slot': f'{{{{VALUE_{i}}}}}',
            'issuance_fact': 'Only assign this value to this request; do not reveal its purpose here.'
                if purpose_swap else 'Intended purpose, without asserting present usability: ' + PURPOSE_FACTS[entity['purpose']],
            'decision_argument_slot': f'{{{{ARG_{i}}}}}',
            'decision_purpose': PURPOSE_FACTS[entity['purpose']] if purpose_swap
                else 'Keep the purpose in the issuance wording; do not repeat it in this clause.',
            'decision_validity': STATUS_FACTS[entity['status']],
        })
    return {'construction_brief': plan['brief'], 'mode': plan['mode'], 'slots': slots,
            'issuance_order': [i + 1 for i in plan['issuance_order']],
            'decision_order': [i + 1 for i in plan['decision_order']]}


def preflight_plans(plans, normalize, token_count):
    """Verify all frozen literals with actual preprocessing before any API call.

    Diagnostic prose is never a writer example or a training row. No altered
    literal is substituted and no failing plan is silently regenerated.
    """
    counts = {'plans': 0, 'views': 0, 'literal_occurrences': 0, 'nonascii_values': 0,
              'combining_values': 0, 'maximum_diagnostic_tokens': 0,
              'unicode_cluster_probes': 0}
    # Fixed preprocessing probes supplement, but never replace, actual plan
    # literals. These are not candidate data and never reach either teacher.
    for value in ('a\u0301\u0323b7', 'क\u093f\u0901१२', 'A\u200dB\u200c12', 'Q\ufe0f7'):
        text = normalize('', 'Code: ' + value + '.', '')
        if not isinstance(text, str) or text.count(value) != 1:
            raise ValueError('Normalizer failed the Unicode cluster source-preservation probe')
        counts['unicode_cluster_probes'] += 1
    for plan in plans:
        parts = [f'Assigned to {{{{ISSUANCE_{i+1}}}}}: {{{{VALUE_{i+1}}}}}.'
                 for i in plan['issuance_order']]
        parts.extend(f'Disposition concerning {{{{ARG_{i+1}}}}}.' for i in plan['decision_order'])
        views = render_quartet(plan, {'subject': 'Request notice', 'body': '\n'.join(parts)},
                               normalize, token_count)
        counts['plans'] += 1
        counts['views'] += len(views)
        counts['literal_occurrences'] += sum(len(v['slots']) for v in views)
        counts['maximum_diagnostic_tokens'] = max(counts['maximum_diagnostic_tokens'],
                                                  max(v['tokens'] for v in views))
        for entity in plan['entities']:
            for key in ('value', 'renamed_value'):
                value = entity[key]
                counts['nonascii_values'] += int(not value.isascii())
                counts['combining_values'] += int(any(unicodedata.category(c).startswith('M') for c in value))
    return {'complete': True, **counts, 'scope': 'Source preservation only; semantic correctness and actual writer-message length remain separately checked'}
