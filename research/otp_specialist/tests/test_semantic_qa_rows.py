import copy
import json

import pytest
import torch

from otp_specialist.semantic_qa_rows import SOURCE_FIELDS, load_scheduled_rows
from otp_specialist.semantic_qa_train import collate


def row(key, impossible=False):
    return {"id":key, "context":"red cat", "question":"Who?", "group_id":"g1",
        "is_impossible":impossible, "null_target":impossible,
        "answers":[] if impossible else [{"text":"cat", "answer_start":4, "answer_end":7,
              "token_start":2, "token_end_exclusive":3, "token_boundary_exact":True}],
        "source_input_ids":[0,11,12,2], "source_token_offsets":[[0,0],[0,3],[4,7],[0,0]],
        "source_special_tokens_mask":[1,0,0,1], "source_content_offsets":[[0,0],[0,3],[4,7],[0,0]],
        "source_endpoint_mask":[False,True,True,False],
        "query_input_ids":[0,13,2], "query_token_offsets":[[0,0],[0,3],[0,0]],
        "query_special_tokens_mask":[1,0,1], "provenance":{"question_id":key}}


def write(tmp_path, rows):
    path=tmp_path/'rows.jsonl'
    path.write_text(''.join(json.dumps(r)+'\n' for r in rows))
    return path


def test_exact_rows_annotations_and_collation_unchanged(tmp_path):
    original=[row('a'),row('b',True),row('c')]
    schedule=[{'ids':['b','a','b']}]
    actual,stats=load_scheduled_rows(write(tmp_path,original),schedule)
    assert actual=={r['id']:r for r in original[:2]}
    assert stats['rows_read']==3 and stats['selected_rows']==2 and stats['scheduled_exposures']==3
    assert stats['source_bundles_reused']==1 and stats['unique_exact_contexts']==1
    for field in SOURCE_FIELDS:
        assert actual['a'][field] is actual['b'][field]
    assert actual['a']['answers'] is not actual['b']['answers']
    full={r['id']:r for r in original}
    expected=collate([full[k] for k in schedule[0]['ids']],2,bos_id=0,device='cpu')
    got=collate([actual[k] for k in schedule[0]['ids']],2,bos_id=0,device='cpu')
    for a,b in zip(expected,got,strict=True):
        assert set(a)==set(b)
        for key in a: assert torch.equal(a[key],b[key])


def test_duplicate_even_unscheduled_and_missing_fail(tmp_path):
    path=write(tmp_path,[row('a'),row('b'),row('b')])
    with pytest.raises(ValueError,match='duplicate'):
        load_scheduled_rows(path,[{'ids':['a']}])
    path=write(tmp_path,[row('a')])
    with pytest.raises(ValueError,match='Missing'):
        load_scheduled_rows(path,[{'ids':['z']}])


def test_same_context_different_source_arrays_rejected(tmp_path):
    a,b=row('a'),row('b')
    b['source_input_ids'][1]=44
    with pytest.raises(ValueError,match='differing'):
        load_scheduled_rows(write(tmp_path,[a,b]),[{'ids':['a','b']}])


def test_distinct_exact_text_not_normalized_or_interned(tmp_path):
    a,b=row('a'),row('b')
    b['context']='RED CAT'
    original=copy.deepcopy([a,b])
    got,stats=load_scheduled_rows(write(tmp_path,[a,b]),[{'ids':['a','b']}])
    assert list(got.values())==original
    assert stats['unique_exact_contexts']==2 and stats['source_bundles_reused']==0
    assert got['a']['source_input_ids'] is not got['b']['source_input_ids']
