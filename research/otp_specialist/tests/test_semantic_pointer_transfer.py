"""Pure tensor joins/work contracts; no encoder, head, or GPU calls."""
from copy import deepcopy
import json

import pytest
import torch

from otp_specialist import semantic_pointer_transfer as module


def fixture():
    template = {"backbone.weight": torch.zeros(2), "pointer.weight": torch.tensor([1.,2.]),
                "boundaries.weight": torch.tensor([11.]), "byte_embedding.weight": torch.tensor([12.])}
    foundation = {"model_state": {"backbone.weight": torch.tensor([3.,4.]), "old_graph.weight": torch.tensor([99.])}}
    qa = {"model_kind":"semantic_qa_pointer_v1", "null_index":0,
          "model_state":{"backbone.weight":torch.tensor([5.,6.]),"pointer.weight":torch.tensor([7.,8.])}}
    return template,foundation,qa


def test_three_arm_state_join_is_exact_and_changes_only_registered_groups():
    template, foundation, qa = fixture()
    previous = deepcopy(template)
    states = {arm:module.initial_state(template,foundation,qa,arm) for arm in module.ARMS}
    groups = {arm:module.state_groups(state) for arm,state in states.items()}
    assert len({g["byte_heads"] for g in groups.values()}) == 1
    assert groups["original"]["pointer"] == groups["fresh_pointer"]["pointer"]
    assert groups["fresh_pointer"]["pointer"] != groups["retained_pointer"]["pointer"]
    assert groups["original"]["backbone"] != groups["fresh_pointer"]["backbone"]
    assert groups["fresh_pointer"]["backbone"] == groups["retained_pointer"]["backbone"]
    assert torch.equal(states["original"]["backbone.weight"], foundation["model_state"]["backbone.weight"])
    assert torch.equal(states["retained_pointer"]["pointer.weight"], qa["model_state"]["pointer.weight"])
    assert all(set(s)==set(template) for s in states.values())
    assert all(torch.equal(v,template[k]) for k,v in previous.items())


@pytest.mark.parametrize("defect",["kind","null","extra","missing","shape","dtype","nan"])
def test_wrong_qa_checkpoint_inventory_fails_closed(defect):
    template,foundation,qa=fixture()
    if defect=="kind":qa["model_kind"]="semantic_nli_v1"
    if defect=="null":qa["null_index"]=1
    if defect=="extra":qa["model_state"]["verifier.weight"]=torch.zeros(1)
    if defect=="missing":del qa["model_state"]["pointer.weight"]
    if defect=="shape":qa["model_state"]["pointer.weight"]=torch.zeros(3)
    if defect=="dtype":qa["model_state"]["pointer.weight"]=torch.zeros(2,dtype=torch.float64)
    if defect=="nan":qa["model_state"]["pointer.weight"][0]=float("nan")
    with pytest.raises(ValueError):module.initial_state(template,foundation,qa,"retained_pointer")


def test_work_is_document_times_eleven_and_each_candidate_keeps_separate_scores():
    delta={"source_encoder_calls":1,"source_rows":32,"descriptor_encoder_calls":1,"descriptor_rows":11,
           "classify_calls":1,"candidates":47,"pointer_calls":1,"scored_source_rows":32,
           "attempted_queries":352,"completed_queries":352,"gathered_candidate_scores":517,
           "neutral_candidate_scores":0,"whitespace_unrepresentable":0,"coverage_failures":0,
           "exact_candidates":40,"nonexact_covering_candidates":7,"padded_source_question_positions":1000}
    before={k:100 for k in delta}; after={k:v+100 for k,v in delta.items()}
    assert module.work_delta(before,after,47,32)==delta
    for key in ("pointer_calls","completed_queries","gathered_candidate_scores","neutral_candidate_scores","coverage_failures","exact_candidates"):
        altered=dict(after);altered[key]+=1
        with pytest.raises(ValueError):module.work_delta(before,altered,47,32)
    delta.update(candidates=0,gathered_candidate_scores=0,exact_candidates=0,nonexact_covering_candidates=0)
    assert module.work_delta({k:0 for k in delta},delta,0,32)["completed_queries"]==352


def test_registered_sources_and_eval_sets_match_existing_one_epoch_control():
    protocol=json.loads((module.PROJECT/"experiments/semantic_pointer_transfer_v1.json").read_text())
    parent=json.loads((module.PROJECT/"experiments/semantic_verifier_transfer_v1.json").read_text())
    assert protocol["arms"]==list(module.ARMS)
    for key in ("seed","training_data","schedule","tokenizer_path"):
        assert protocol[key]==parent[key]
    for key in ("updates","batch_size","encoder_learning_rate","head_learning_rate","max_tokens","warmup_updates","weight_decay"):
        assert protocol["training"][key]==parent["training"][key]
    assert protocol["training"]["pointer_learning_rate"]==.0003
    assert protocol["evaluation"]["datasets"]==parent["evaluation"]["datasets"]
    assert protocol["retention"]["attempted_total"]==4096


def test_existing_output_refusal_never_accesses_models_or_gpu(tmp_path,monkeypatch):
    monkeypatch.setattr(torch.cuda,"is_available",lambda:pytest.fail("No GPU access on refusal"))
    with pytest.raises(ValueError):module.run(tmp_path/"absent",tmp_path,True)
    assert list(tmp_path.iterdir())==[]


def test_insufficient_native_qa_registration_refuses_any_preparation(monkeypatch):
    monkeypatch.setattr(module.base,"verify",lambda *_:pytest.fail("No input preparation while held"))
    with pytest.raises(ValueError,match="held"):
        module.prepare(module.PROJECT/"experiments/semantic_pointer_transfer_v1.json")
