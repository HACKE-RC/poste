"""Predicted-node widest-path decoder; historical graph decoder stays unchanged."""
from __future__ import annotations

import torch

from .composed_binding import BindingResourceError, compose_binding_scores, endpoint_binding_scores
from .joint_graph_decode import compose_status, decode_graph
from .schema import PURPOSES


def decode_composed_graph(outputs, batch, *, max_pair_checks=1_000_000, max_path_checks=1_000_000):
    """One supplied source forward, predicted nodes only, no annotation access.

    Original source proposals/unary heads/resource accounting are reused. Direct
    code-evidence predictions are replaced completely in graph.links[0], action
    status, and score. Paths and raw scores are exposed for diagnostics. None in
    the serialized score matrix denotes the mathematical empty-path score -inf.
    The historical inspect_graph oracle still uses direct relation 0 and must
    not be described as an oracle for this composed decoder.
    """
    decoded = decode_graph(outputs, batch, max_pair_checks=max_pair_checks)
    for i, prediction in enumerate(decoded):
        if prediction.get('error'):
            continue
        graph = prediction['graph']
        try:
            parts = endpoint_binding_scores(outputs['endpoint_logits'][i], graph)
            scores, witnesses = compose_binding_scores(**parts, max_path_checks=max_path_checks, return_witness=True)
            if bool((torch.isnan(scores) | torch.isposinf(scores)).any()):
                raise ValueError('Invalid composed binding scores')
            values = scores.detach().float().cpu()
            paths = witnesses.detach().cpu().tolist()
            selected = (values >= 0).nonzero().tolist()
            graph['links'][0] = selected
            graph['binding_operator'] = 'widest_path_max_min'
            graph['code_evidence_scores'] = [[None if value == -float('inf') else value for value in row]
                                             for row in values.tolist()]
            graph['binding_paths'] = [
                {'code_index': c, 'evidence_index': e, 'owner_referent_index': paths[c][e][0],
                 'evidence_referent_index': paths[c][e][1], 'bottleneck_score': float(values[c,e])}
                for c,e in selected]
            for c, proposal in enumerate(prediction['proposals']):
                linked = [e for left,e in selected if left == c]
                status = compose_status([graph['evidence'][e]['status'] for e in linked])
                proposal.update(status=status, score=float(proposal['purpose'] in PURPOSES[:3] and status == 'current'),
                                linked_evidence_indices=linked)
        except (BindingResourceError, ValueError) as exc:
            # Preserve denominator/error, never present failure as correct empty action.
            prediction['error'] = str(exc)
            prediction['proposal_counts_before_error'] = {k:len(graph[k]) for k in ('codes','referents','evidence')}
            prediction['proposals'] = []
            prediction['graph'] = {'codes': [], 'referents': [], 'evidence': [], 'links': [[],[],[],[]]}
    return decoded
