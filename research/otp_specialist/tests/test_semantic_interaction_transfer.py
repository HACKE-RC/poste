"""Pure checkpoint tensors and accounting; no encoder/model/device execution."""
from copy import deepcopy
import json

import pytest
import torch

from otp_specialist import semantic_interaction_transfer as module
from otp_specialist import semantic_interaction_retention as retention


def fixture():
    template = {"backbone.weight": torch.zeros(2), "pointer.weight": torch.tensor([1., 2.]),
                "boundaries.weight": torch.tensor([11.]), "byte_embedding.weight": torch.tensor([12.])}
    foundation = {"model_state": {"backbone.weight": torch.tensor([3., 4.]), "discarded.weight": torch.ones(1)}}
    qa = {"model_kind": "semantic_qa_interaction_v1", "mode": "memory", "step": 3000,
          "cumulative_step": 6000, "null_index": 0, "head_config": {"width": 8, "input_dim": 16},
          "backbone_config": {"model_type": "modernbert", "hidden_size": 16},
          "model_state": {"backbone.weight": torch.tensor([5., 6.]), "pointer.weight": torch.tensor([7., 8.])}}
    return template, foundation, qa


def test_three_arm_initializations_share_byte_heads_and_isolate_two_transfer_effects():
    template, foundation, qa = fixture()
    before = deepcopy(template)
    states = {arm: module.initial_state(template, foundation, qa, arm, "memory") for arm in module.ARMS}
    groups = {arm: module.state_groups(state) for arm, state in states.items()}
    assert len({g["byte_heads"] for g in groups.values()}) == 1
    assert groups["original"]["pointer"] == groups["fresh_pointer"]["pointer"]
    assert groups["fresh_pointer"]["pointer"] != groups["retained_pointer"]["pointer"]
    assert groups["fresh_pointer"]["backbone"] == groups["retained_pointer"]["backbone"]
    assert torch.equal(states["original"]["backbone.weight"], foundation["model_state"]["backbone.weight"])
    assert torch.equal(states["retained_pointer"]["pointer.weight"], qa["model_state"]["pointer.weight"])
    assert all(torch.equal(v, template[k]) for k, v in before.items())
    assert qa["model_kind"] == "semantic_qa_interaction_v1"  # Adapter leaves source metadata immutable.


@pytest.mark.parametrize("field,value", [("model_kind", "semantic_qa_pointer_v1"), ("mode", "independent"),
    ("null_index", 1), ("step", 2999), ("cumulative_step", 3000)])
def test_wrong_native_identity_or_mode_fails_for_every_arm(field, value):
    template, foundation, qa = fixture()
    qa[field] = value
    for arm in module.ARMS:
        with pytest.raises(ValueError): module.initial_state(template, foundation, qa, arm, "memory")


def test_checkpoint_inventory_and_nonfinite_transplant_rejected():
    template, foundation, qa = fixture()
    for defect in ("extra", "shape", "nan"):
        changed = deepcopy(qa)
        if defect == "extra": changed["model_state"]["verifier.weight"] = torch.zeros(1)
        if defect == "shape": changed["model_state"]["pointer.weight"] = torch.zeros(3)
        if defect == "nan": changed["model_state"]["pointer.weight"][0] = torch.nan
        with pytest.raises(ValueError): module.initial_state(template, foundation, changed, "retained_pointer", "memory")


def registration():
    return {"execution_admission": {"authorized": True}, "name": "semantic_interaction_transfer_v1",
            "arms": list(module.ARMS), "mode": "memory", "query_chunk_size": 32,
            "training": {"updates": 2500, "batch_size": 32, "max_tokens": 512,
                         "encoder_learning_rate": 2e-5, "head_learning_rate": 1e-3,
                         "pointer_learning_rate": 3e-4, "warmup_updates": 125}}


def test_registration_is_explicit_and_held_prepare_cannot_read_inputs(tmp_path, monkeypatch):
    protocol = registration()
    module.validate_registration(protocol)
    for key, value in (("mode", "mixed"), ("query_chunk_size", 0), ("arms", list(reversed(module.ARMS)))):
        with pytest.raises(ValueError): module.validate_registration(protocol | {key: value})
    changed = deepcopy(protocol); changed["training"]["encoder_learning_rate"] = 1e-4
    with pytest.raises(ValueError): module.validate_registration(changed)
    protocol["execution_admission"]["authorized"] = False
    path = tmp_path / "held.json"; path.write_text(json.dumps(protocol))
    monkeypatch.setattr(module.base, "verify", lambda *_: pytest.fail("No preparation while unregistered"))
    with pytest.raises(ValueError, match="held"): module.prepare(path)


def work_record(memory):
    work = {"source_encoder_calls": 1, "source_rows": 2, "descriptor_encoder_calls": 1,
            "descriptor_rows": 11, "classify_calls": 1, "candidates": 3, "pointer_calls": 1,
            "scored_source_rows": 2, "attempted_queries": 22, "completed_queries": 22,
            "gathered_candidate_scores": 33, "neutral_candidate_scores": 0, "whitespace_unrepresentable": 0,
            "coverage_failures": 0, "exact_candidates": 2, "nonexact_covering_candidates": 1,
            "descriptor_prefix_calls": 1, "descriptor_prefix_positions": 44,
            "query_qkv_projection_positions": 44, "source_qkv_projection_positions": 10 if memory else 0,
            "query_final_rows": 22 if memory else 11, "memory_attention_chunk_calls": 3 if memory else 0,
            "memory_attention_active_pairs": 2 * 8 * 34 if memory else 0,
            "memory_attention_padded_pairs": 2 * 11 * 2 * 5 * 4 if memory else 0}
    return {"event": "complete", "step": 1, "source_tokens": 8, "work": work}


def test_extra_work_checks_shared_projection_active_padding_and_chunk_denominators():
    schedule = {"order": [0, 1], "token_lengths": [3, 5]}
    manifest = {"question_token_lengths": [3] * 10 + [4]}
    for mode in ("independent", "memory"):
        record = work_record(mode == "memory")
        args = (schedule, manifest, {"updates": 1, "batch_size": 2}, mode, 8, 2)
        result = module.validate_extra_work([record], *args)
        assert result["source_qkv_projection_positions"] == (10 if mode == "memory" else 0)
        for key in ("source_qkv_projection_positions", "memory_attention_active_pairs", "memory_attention_chunk_calls",
                    "query_qkv_projection_positions", "completed_queries"):
            bad = deepcopy(record); bad["work"][key] += 1
            with pytest.raises(ValueError): module.validate_extra_work([bad], *args)
        with pytest.raises(ValueError): module.validate_extra_work([], *args)


def test_retention_uses_same_mode_and_frozen_or_adapted_head_exactly():
    template, _, qa = fixture()
    post = {"model_kind": module.MODEL_KIND, "mode": "memory", "transfer_arm": "retained_pointer",
            "model_config": {"hf_config": qa["backbone_config"]}, "pointer_config": qa["head_config"],
            "model_state": template}
    for adapted in (False, True):
        actual = retention.transplant(qa, post, adapted_pointer=adapted)
        assert set(actual) == set(qa["model_state"])
        assert torch.equal(actual["backbone.weight"], template["backbone.weight"])
        assert torch.equal(actual["pointer.weight"], template["pointer.weight"] if adapted else qa["model_state"]["pointer.weight"])
    with pytest.raises(ValueError): retention.transplant(qa, post | {"mode": "independent"})
    with pytest.raises(ValueError): retention.transplant(qa, post | {"transfer_arm": "fresh_pointer"}, adapted_pointer=True)
    changed = deepcopy(post); changed["model_config"]["hf_config"]["hidden_size"] += 1
    with pytest.raises(ValueError): retention.transplant(qa, changed)
    changed = deepcopy(post); changed["model_state"]["pointer.weight"][0] = torch.nan
    with pytest.raises(ValueError): retention.transplant(qa, changed)


def test_failed_retention_predictions_keep_denominator_and_are_not_null_success():
    reference = [{"id": "a", "group_id": "g", "is_impossible": True, "char_exact": True, "error": None}]
    current = [reference[0] | {"char_exact": False, "error": "failed"}]
    counts = retention.paired(reference, current)["impossible"]
    assert counts["attempted"] == counts["unscored"] == 1
    assert counts["scored"] == counts["after_exact"] == counts["wins"] == 0


def test_existing_output_refusal_cannot_touch_gpu_or_models(tmp_path, monkeypatch):
    monkeypatch.setattr(torch.cuda, "is_available", lambda: pytest.fail("No GPU access"))
    with pytest.raises(ValueError): module.run(tmp_path / "absent", tmp_path, True)
    with pytest.raises(ValueError):
        retention.run_retention("qa", "manifest", "dev", {}, tmp_path, qa_protocol_path="p", qa_completion_path="c", mode="memory")
    assert list(tmp_path.iterdir()) == []
