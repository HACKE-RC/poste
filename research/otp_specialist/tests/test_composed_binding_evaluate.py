"""Synthetic output-grid tests only; no neural model construction or calls."""
import copy
import json
from unittest.mock import patch

import torch
from tokenizers import Tokenizer, models, pre_tokenizers, processors
from transformers import PreTrainedTokenizerFast

from otp_specialist.composed_binding_evaluate import composed_relation_pairs, inspect_composed_graph
from otp_specialist.contextual_otp_data import generate_context_corpus
from otp_specialist.contextual_otp_evaluate import direct_relation_pairs
from otp_specialist.joint_graph_data import make_graph_targets
from otp_specialist.joint_graph_decode import decode_graph
from otp_specialist.joint_graph_evaluate import evaluate_graph, inspect_graph
from otp_specialist.pretrained import EttinTokenizer


def fixture():
    output = {'span_logits': torch.full((2, 7, 7), -5.),
              'purpose_logits': torch.full((7, 7, 7), -5.),
              'evidence_status_logits': torch.full((4, 7, 7), -5.),
              'endpoint_logits': torch.full((4, 2, 7, 7), -5.)}
    output['purpose_logits'][0, 0, 0] = 5
    output['evidence_status_logits'][0, 4, 4] = 5
    output['evidence_status_logits'][1, 5, 5] = 5
    output['endpoint_logits'][0, :, 0, 4:6] = 5  # Bad direct linking conflicts.
    output['endpoint_logits'][1, :, 0, 1] = 4
    output['endpoint_logits'][3, :, 1, 2] = 3
    output['endpoint_logits'][2, :, 4, 2] = 2
    gold = {'id': 'row', 'source_sha256': 'source',
            'codes': [{'id': 'c', 'occurrence_id': 'occurrence_0', 'start': 0, 'end': 1,
                       'token_start': 0, 'token_end': 0, 'purpose': 'auth', 'status': 'current'}],
            'referents': [{'id': 'r0', 'token_start': 1, 'token_end': 1},
                          {'id': 'r1', 'token_start': 2, 'token_end': 2}],
            'evidence': [{'id': 'e0', 'token_start': 4, 'token_end': 4, 'status': 'current'},
                         {'id': 'e1', 'token_start': 5, 'token_end': 5, 'status': 'old'}],
            'edges': [{'type': 'code_evidence', 'source': 'c', 'target': 'e0'}]}
    prediction = {'proposals': [], 'graph': {'codes': [], 'referents': [], 'evidence': [], 'links': [[], [], [], []]},
                  'error': None}
    return output, prediction, gold


def test_gold_path_oracle_overrides_direct_links_without_repairing_actual():
    output, prediction, gold = fixture()
    before = copy.deepcopy(prediction)
    direct = inspect_graph(output, prediction, gold)
    result = inspect_composed_graph(output, prediction, gold)
    assert direct['candidates'][0]['oracle_status'] == 'unresolved'
    assert result['candidates'][0]['oracle_status'] == 'current'
    assert result['candidates'][0]['oracle_linked_evidence'] == ['e0']
    assert result['candidates'][0]['actual_status'] is None
    assert result['oracle_links']['code_evidence'] == {'predicted': 1, 'gold': 1, 'correct': 1}
    assert result['links'] == direct['links']
    assert result['oracle_node_source'] == 'gold_code_referent_evidence_endpoints'
    assert prediction == before
    pairs = composed_relation_pairs(output, gold)
    assert pairs[0]['hh'] == pairs[0]['tt'] == pairs[0]['path_score'] == 2.
    assert pairs[1]['path_score'] < 0
    output['endpoint_logits'][0].fill_(-1000)
    assert composed_relation_pairs(output, gold) == pairs


def test_missing_gold_referents_serialize_no_path_without_infinity():
    output, prediction, gold = fixture()
    gold['referents'] = []
    pairs = composed_relation_pairs(output, gold)
    assert all(p['path_score'] is None and p['hh'] is None and p['tt'] is None
               and not p['binding_path_exists'] for p in pairs)
    result = inspect_composed_graph(output, prediction, gold)
    assert result['oracle_links']['code_evidence']['predicted'] == 0
    assert result['candidates'][0]['oracle_status'] == 'unresolved'
    json.dumps({'pairs': pairs, 'diagnostic': result}, allow_nan=False)


def test_direct_relation_callback_matches_original_indexing_exactly():
    output, _, gold = fixture()
    pairs = direct_relation_pairs(output, gold)
    assert pairs == [{'occurrence_id': 'occurrence_0', 'evidence_id': 'e0', 'gold_link': True, 'hh': 5., 'tt': 5.},
                     {'occurrence_id': 'occurrence_0', 'evidence_id': 'e1', 'gold_link': False, 'hh': 5., 'tt': 5.}]


def test_default_and_explicit_baseline_callbacks_have_exact_output_parity():
    backend = Tokenizer(models.WordLevel({'[UNK]': 0, '[PAD]': 1, '[CLS]': 2, '[SEP]': 3}, unk_token='[UNK]'))
    backend.pre_tokenizer = pre_tokenizers.Whitespace()
    backend.post_processor = processors.TemplateProcessing(single='[CLS] $A [SEP]', special_tokens=[('[CLS]', 2), ('[SEP]', 3)])
    tokenizer = EttinTokenizer(PreTrainedTokenizerFast(tokenizer_object=backend, unk_token='[UNK]',
                              pad_token='[PAD]', cls_token='[CLS]', sep_token='[SEP]'))
    programs = generate_context_corpus(1, seed=211)['programs'][:2]
    rows = [v for p in programs for v in p['views']]
    batch = tokenizer.encode_batch([r['text'] for r in rows])
    target = make_graph_targets(rows, batch)
    b, length = batch['input_ids'].shape
    output = {'boundary_logits': torch.full((*batch['byte_ids'].shape, 5), -10.),
              'span_logits': target['span_targets'].float() * 20 - 10,
              'purpose_logits': torch.full((b, 7, length, length), -10.),
              'evidence_status_logits': torch.full((b, 4, length, length), -10.),
              'endpoint_logits': target['endpoint_targets'].float() * 20 - 10}
    output['boundary_logits'].scatter_(2, target['boundary'].clamp_min(0)[..., None], 10.)
    output['purpose_logits'].scatter_(1, target['purpose_grid'].clamp_min(0)[:, None], 10.)
    output['evidence_status_logits'].scatter_(1, target['evidence_status_targets'].clamp_min(0)[:, None], 10.)
    class SavedGrids:
        def eval(self): return self
        def __call__(self, supplied):
            assert set(supplied) == set(batch)  # Targets never enter the supplied source batch.
            return output
    # The stub only returns synthetic grids; .cuda identity permits pure decoder
    # regression checks without constructing or forwarding any neural model.
    with patch.object(torch.Tensor, 'cuda', lambda self: self):
        implicit = evaluate_graph(SavedGrids(), tokenizer, programs)
        explicit = evaluate_graph(SavedGrids(), tokenizer, programs, decoder=decode_graph, inspector=inspect_graph)
    assert implicit == explicit
    assert implicit['summary']['errors'] == implicit['summary']['oracle_errors'] == 0
    assert implicit['actions']['summary']['occurrence_exact_actions'] == 4


def test_paired_program_entrypoint_wires_predicted_decoder_and_labeled_oracle():
    from otp_specialist import composed_binding_evaluate as module
    with patch.object(module, 'evaluate_graph', return_value={'summary': {}}) as evaluate:
        result = module.evaluate_composed_graph('model', 'tokenizer', ['program'], batch_size=7)
    assert evaluate.call_args.args == ('model', 'tokenizer', ['program'])
    assert evaluate.call_args.kwargs == {'batch_size': 7, 'decoder': module.decode_composed_graph,
                                        'inspector': module.inspect_composed_graph}
    assert result['summary']['binding_operator'] == 'widest_path_max_min'
    assert result['summary']['oracle_node_source'] == 'gold_code_referent_evidence_endpoints'
