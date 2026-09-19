"""Matched contextual evaluation with predicted paths and a labeled gold oracle."""
from __future__ import annotations

import torch

from .composed_binding import compose_binding_scores, endpoint_binding_scores
from .composed_binding_decode import decode_composed_graph
from .contextual_otp_evaluate import evaluate_context_corpus
from .joint_graph_decode import compose_status
from .joint_graph_evaluate import evaluate_graph, inspect_graph


OPERATOR = 'widest_path_max_min'


def _gold_scores(output, graph, *, max_path_checks=1_000_000):
    scores = compose_binding_scores(**endpoint_binding_scores(output['endpoint_logits'], graph),
                                    max_path_checks=max_path_checks)
    if bool((torch.isnan(scores) | torch.isposinf(scores)).any()):
        raise ValueError('Invalid gold-node composed binding scores')
    return scores.detach().float().cpu()


def composed_relation_pairs(output, graph):
    """Same-forward gold endpoints only; never an input to actual decoding.

    hh=tt=P preserves the observer's fixed AND-sign comparison interface. These
    are composed path scores, not learned primitive HH/TT logits. An empty path
    is serialized as null with an explicit absence flag and remains rejected.
    """
    scores = _gold_scores(output, graph)
    links = {(e['source'], e['target']) for e in graph['edges'] if e['type'] == 'code_evidence'}
    pairs = []
    for c, code in enumerate(graph['codes']):
        for e, event in enumerate(graph['evidence']):
            value = float(scores[c,e])
            exists = value != -float('inf')
            score = value if exists else None
            pairs.append({'occurrence_id': code['occurrence_id'], 'evidence_id': event['id'],
                          'gold_link': (code['id'], event['id']) in links,
                          'hh': score, 'tt': score, 'path_score': score,
                          'binding_operator': OPERATOR, 'binding_path_exists': exists})
    return pairs


def inspect_composed_graph(output, prediction, gold):
    """Actual metrics use predicted-node paths; only oracle fields use gold REF."""
    result = inspect_graph(output, prediction, gold)
    scores = _gold_scores(output, gold)
    expected = {(edge['source'],edge['target']) for edge in gold['edges'] if edge['type'] == 'code_evidence'}
    accepted = {(code['id'],event['id']) for c,code in enumerate(gold['codes'])
                for e,event in enumerate(gold['evidence']) if scores[c,e] >= 0}
    result['oracle_links']['code_evidence'] = {'predicted': len(accepted), 'gold': len(expected),
                                               'correct': len(accepted & expected)}
    statuses = {event['id']: event['status'] for event in result['evidence']}
    codes = {code['occurrence_id']: code for code in gold['codes']}
    for candidate in result['candidates']:
        code = codes[candidate['occurrence_id']]
        attached = [event['id'] for event in gold['evidence'] if (code['id'], event['id']) in accepted]
        candidate['oracle_linked_evidence'] = attached
        candidate['oracle_status'] = compose_status([statuses[key] for key in attached])
    result['oracle_binding_operator'] = OPERATOR
    result['oracle_node_source'] = 'gold_code_referent_evidence_endpoints'
    result['actual_binding_operator'] = OPERATOR
    result['oracle_binding_scores'] = [[None if value == -float('inf') else value for value in row]
                                       for row in scores.tolist()]
    return result


def evaluate_composed_context_corpus(model, tokenizer, corpus, *, batch_size=16):
    result = evaluate_context_corpus(model, tokenizer, corpus, batch_size=batch_size,
                                    decoder=decode_composed_graph, inspector=inspect_composed_graph,
                                    relation_scorer=composed_relation_pairs)
    result['summary']['binding_operator'] = OPERATOR
    result['summary']['oracle_node_source'] = 'gold_code_referent_evidence_endpoints'
    result['summary']['relation_observation_semantics'] = 'hh=tt=path_score; null explicitly means no available path'
    return result


def evaluate_composed_graph(model, tokenizer, programs, *, batch_size=16):
    """Paired-program diagnostics using the same predicted/oracle path split."""
    result = evaluate_graph(model, tokenizer, programs, batch_size=batch_size,
                            decoder=decode_composed_graph, inspector=inspect_composed_graph)
    result['summary']['binding_operator'] = OPERATOR
    result['summary']['oracle_node_source'] = 'gold_code_referent_evidence_endpoints'
    return result
