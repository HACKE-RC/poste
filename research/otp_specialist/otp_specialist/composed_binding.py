"""Widest-path bottleneck binding on learned, source-indexed primitive logits.

This is max-min semiring composition, not probability multiplication. A link
passes zero iff one whole route passes every head/head and tail/tail endpoint.
The module owns no model parameters and never reads source labels in inference.
"""
from __future__ import annotations

import torch
from torch.nn import functional as F


class BindingResourceError(ValueError):
    """The complete path calculation exceeds its explicit work budget."""


def compose_binding_scores(code_ref, same_request, evidence_ref, *,
                           max_path_checks=1_000_000, return_witness=False):
    """Compose [C,R], [R,R], [E,R]; return [C,E] raw bottleneck scores.

    The same-source-mention diagonal is +inf. Empty path sets score -inf;
    there is no normalization or required assignment to another node. Returned
    witnesses, when requested, have shape [C,E,2] containing owner/evidence
    referent indices (both -1 for absent paths). Max chooses the first tied
    winner; minimum uses Torch's tied subgradient. No CUDA-to-host checks occur.
    """
    tensors = (code_ref, same_request, evidence_ref)
    if any(t.ndim != 2 or not t.is_floating_point() for t in tensors):
        raise ValueError('Binding scores must be floating-point matrices')
    c, r = code_ref.shape
    e, r2 = evidence_ref.shape
    if same_request.shape != (r, r) or r2 != r:
        raise ValueError('Binding relation dimensions disagree')
    if any(t.device != code_ref.device or t.dtype != code_ref.dtype for t in tensors):
        raise ValueError('Binding matrices must share dtype and device')
    if type(max_path_checks) is not int or max_path_checks < 1:
        raise ValueError('Require a positive path-work budget')
    work = c*r*r + c*r*e if c and r and e else 0
    if work > max_path_checks:
        raise BindingResourceError(f'Binding needs {work} path checks, exceeding {max_path_checks}')
    zero = sum(t.reshape(-1)[:0].sum() for t in tensors)
    if not c or not e or not r:
        scores = code_ref.new_full((c, e), -torch.inf) + zero
        witnesses = torch.full((c, e, 2), -1, dtype=torch.long, device=code_ref.device)
    else:
        diagonal = torch.eye(r, dtype=torch.bool, device=code_ref.device)
        identity = same_request.masked_fill(diagonal, torch.inf)
        # Bounded broadcast intermediates: O(CR^2 + CRE), guarded above.
        first, first_owner = torch.minimum(code_ref[:, :, None], identity[None]).max(dim=1)
        scores, last_ref = torch.minimum(first[:, :, None], evidence_ref.T[None]).max(dim=1)
        owner = first_owner.gather(1, last_ref)
        witnesses = torch.stack((owner, last_ref), dim=-1)
        witnesses = torch.where(torch.isneginf(scores)[..., None], -1, witnesses)
    return (scores, witnesses) if return_witness else scores


def endpoint_pair_scores(endpoint_logits, relation, left_nodes, right_nodes):
    """Gather complete-span min(HH,TT) scores; node IDs/text never enter logits."""
    if endpoint_logits.ndim != 4 or endpoint_logits.shape[:2] != (4, 2):
        raise ValueError('Expected endpoint logits [4,2,L,L]')
    length = endpoint_logits.shape[-1]
    if endpoint_logits.shape[-2] != length or type(relation) is not int or not 0 <= relation < 4:
        raise ValueError('Invalid relation grid')
    for node in (*left_nodes, *right_nodes):
        a, b = node['token_start'], node['token_end']
        if type(a) is not int or type(b) is not int or not 0 <= a <= b < length:
            raise ValueError('Node token endpoints must be valid inclusive source indices')
    def indices(nodes, key):
        return torch.tensor([n[key] for n in nodes], device=endpoint_logits.device, dtype=torch.long)
    starts = endpoint_logits[relation, 0][indices(left_nodes,'token_start')[:,None], indices(right_nodes,'token_start')[None]]
    ends = endpoint_logits[relation, 1][indices(left_nodes,'token_end')[:,None], indices(right_nodes,'token_end')[None]]
    return torch.minimum(starts, ends)


def endpoint_binding_scores(endpoint_logits, nodes):
    """Accept predicted or diagnostic nodes, with identical source-only math."""
    codes, refs, evidence = (nodes[k] for k in ('codes','referents','evidence'))
    return {'code_ref': endpoint_pair_scores(endpoint_logits, 1, codes, refs),
            'same_request': endpoint_pair_scores(endpoint_logits, 3, refs, refs),
            'evidence_ref': endpoint_pair_scores(endpoint_logits, 2, evidence, refs)}


def _balanced_signed_loss(scores, labels):
    if scores.shape != labels.shape or labels.dtype != torch.bool:
        raise ValueError('Complete binary labels must match composed pairs')
    positive, negative = scores[labels], scores[~labels]
    if positive.numel() and not bool(torch.isfinite(positive).all()):
        raise ValueError('Annotated positive has no finite possible binding path')
    if negative.numel() and bool((torch.isnan(negative) | torch.isposinf(negative)).any()):
        raise ValueError('Invalid negative binding score')
    # softplus(-inf)=0 safely; generic BCEWithLogits(-inf,0) can produce NaN.
    terms = []
    if positive.numel(): terms.append(F.softplus(-positive.float()).mean())
    if negative.numel(): terms.append(F.softplus(negative.float()).mean())
    return torch.stack(terms).mean() if terms else scores.reshape(-1)[:0].sum()


def composed_binding_loss(outputs, records, *, annotations_complete, max_path_checks=1_000_000):
    """Balanced C×E path loss at GOLD indices after the source-only forward.

    This helper does not replace primitive-head losses: add it to their common
    objective. Explicit complete-annotation authority is required because every
    absent code-evidence edge becomes a negative. Every document stays in the
    outer mean, including no-code/no-evidence documents with zero pair loss.
    """
    logits = outputs['endpoint_logits']
    if annotations_complete is not True:
        raise ValueError('Composed pair negatives require explicitly complete annotations')
    if logits.ndim != 5 or logits.shape[0] != len(records) or not records:
        raise ValueError('Batch logits and nonempty record list must agree')
    losses = []
    for matrix, record in zip(logits, records, strict=True):
        parts = endpoint_binding_scores(matrix, record)
        scores = compose_binding_scores(**parts, max_path_checks=max_path_checks)
        codes = {n['id']:i for i,n in enumerate(record['codes'])}
        evidence = {n['id']:i for i,n in enumerate(record['evidence'])}
        if len(codes) != len(record['codes']) or len(evidence) != len(record['evidence']):
            raise ValueError('Duplicate supervised node identity')
        labels = torch.zeros(scores.shape, dtype=torch.bool, device=matrix.device)
        for edge in record['edges']:
            if edge['type'] == 'code_evidence':
                if edge['source'] not in codes or edge['target'] not in evidence:
                    raise ValueError('Gold code-evidence edge has missing endpoint')
                labels[codes[edge['source']], evidence[edge['target']]] = True
        losses.append(_balanced_signed_loss(scores, labels))
    return torch.stack(losses).mean()
