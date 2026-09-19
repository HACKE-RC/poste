"""Pure token/label tensors and output scoring; no encoder or neural calls."""
from copy import deepcopy
import itertools

import pytest
import torch

from otp_specialist import semantic_qa_train as module
from otp_specialist.semantic_span_pointer import PointerOutput


def row(impossible=False):
    return {"id": "null" if impossible else "answer", "group_id": "g", "context": "éaa éaa",
            "question": "Which?", "is_impossible": impossible, "null_target": impossible,
            "source_input_ids": [1, 5, 6, 7, 8, 9, 10, 2], "query_input_ids": [1, 11, 12, 2],
            "source_token_offsets": [[0,0],[0,1],[0,1],[1,3],[4,5],[4,5],[5,7],[0,0]],
            "source_content_offsets": [[0,0],[0,1],[0,1],[1,3],[4,5],[4,5],[5,7],[0,0]],
            "source_endpoint_mask": [False,True,True,True,True,True,True,False],
            "query_token_offsets": [[0,0],[0,5],[5,6],[0,0]],
            "source_special_tokens_mask": [1,0,0,0,0,0,0,1], "query_special_tokens_mask": [1,0,0,1],
            "plausible_answers": [{"text": "éaa", "token_start": 1, "token_end_exclusive": 4}],
            "answers": [] if impossible else [{"text": "éaa", "answer_start": 4, "answer_end": 7,
              "byte_start": 5, "byte_end": 9, "token_boundary_exact": True, "token_start": 4, "token_end_exclusive": 7}]}


def test_full_unicode_group_endpoints_and_plausible_not_used_for_null():
    inputs, targets = module.collate([row(),row(True)], 0, bos_id=1, device="cpu")
    assert set(inputs) == {"source_ids", "source_mask", "query_ids", "query_mask", "token_mask", "null_index"}
    assert inputs["token_mask"].tolist() == [[False,True,True,True,True,True,True,False]] * 2
    assert targets["starts"].tolist() == [[[4]], [[0]]]
    assert targets["ends"].tolist() == [[[6]], [[0]]]
    assert targets["answer_mask"].tolist() == [[[True]], [[False]]]
    assert targets["is_impossible"].tolist() == [[False], [True]]
    assert "answers" not in inputs and "is_impossible" not in inputs


@pytest.mark.parametrize("defect", ["missing", "both", "unaligned", "duplicate", "special", "cap", "bos"])
def test_invalid_annotations_or_whole_source_gate_fail(defect):
    r = row()
    if defect == "missing": r["answers"] = []
    if defect == "both": r["is_impossible"] = r["null_target"] = True
    if defect == "unaligned": r["answers"][0]["token_boundary_exact"] = False
    if defect == "duplicate": r["answers"].append(deepcopy(r["answers"][0]))
    if defect == "special": r["source_special_tokens_mask"][4] = 1
    if defect == "bos": r["source_input_ids"][0] = 99
    with pytest.raises(ValueError): module.validate_pair(r, source_cap=7 if defect == "cap" else 512, bos_id=1)


def test_ordered_argmax_matches_brute_force_and_null_ties():
    torch.manual_seed(7)
    for length in (1, 4, 19):
        starts, ends, null = torch.randn(8, 1, length), torch.randn(8, 1, length), torch.randn(8, 1)
        mask = torch.rand(8, length) > .3
        o = PointerOutput(starts, ends, null, mask, torch.ones(8, 1, dtype=torch.bool))
        ns, ss, es, scores = module.ordered_argmax(o)
        for b in range(8):
            candidates = [(float(null[b,0]), True, None, None)]
            candidates += [(float(starts[b,0,i].double()+ends[b,0,j].double()), False, i, j)
                           for i,j in itertools.product(range(length),repeat=2) if i<=j and mask[b,i] and mask[b,j]]
            winner = max(candidates, key=lambda x:x[0])
            assert bool(ns[b,0]) == winner[1]
            if not winner[1]: assert (int(ss[b,0]),int(es[b,0])) == winner[2:]
            assert float(scores[b,0]) == winner[0]
    o = PointerOutput(torch.zeros(1,1,3),torch.zeros(1,1,3),torch.zeros(1,1),torch.ones(1,3,dtype=torch.bool),torch.ones(1,1,dtype=torch.bool))
    assert bool(module.ordered_argmax(o)[0][0,0])
    o = PointerOutput(o.start,o.end,torch.tensor([[-1.]]),o.token_mask,o.pair_valid)
    _, s, e, _ = module.ordered_argmax(o)
    assert (int(s[0,0]),int(e[0,0])) == (0,0)


def test_exact_occurrence_and_equal_text_are_reported_separately():
    r = row()
    wrong_occurrence = module.score_record(r, {"is_null": False, "token_start": 1, "token_end_inclusive": 3})
    assert wrong_occurrence["text_exact"]
    assert not wrong_occurrence["token_exact"] and not wrong_occurrence["char_exact"]
    correct = module.score_record(r, {"is_null": False, "token_start": 4, "token_end_inclusive": 6})
    assert correct["token_exact"] and correct["char_exact"] and correct["text_exact"]


def test_bytelevel_leading_whitespace_uses_source_content_not_raw_offsets():
    r = row()
    r["source_token_offsets"][4] = [3,5]
    r["source_token_offsets"][5] = [3,5]
    module.validate_pair(r,bos_id=1)
    result = module.score_record(r,{"is_null":False,"token_start":4,"token_end_inclusive":6})
    assert result["predicted"]["text"] == "éaa" and result["char_exact"]
    r["answers"][0]["token_start"] = 5
    with pytest.raises(ValueError): module.validate_pair(r,bos_id=1)


def test_failures_remain_in_impossible_denominator_not_correct_null():
    success = module.score_record(row(), {"is_null": False, "token_start": 4, "token_end_inclusive": 6})
    failure = {"id": "null", "is_impossible": True, "predicted": None, "error": "execution failed"}
    summary = module.summarize([success,failure],["answer","null"])
    assert summary["groups"]["all"] == {"attempted":2,"scored":1,"errors":1,"token_exact":1,"char_exact":1,"text_exact":1,"predicted_null":0}
    assert summary["groups"]["impossible"]["token_exact"] == 0
    with pytest.raises(ValueError): module.summarize([success],["answer","null"])


def test_existing_output_fails_without_model_or_cuda_access(monkeypatch,tmp_path):
    monkeypatch.setattr(torch.cuda,"is_available",lambda:pytest.fail("No CUDA access permitted"))
    with pytest.raises(ValueError): module.run(tmp_path/"none.json",tmp_path,True)
    assert not list(tmp_path.iterdir())
