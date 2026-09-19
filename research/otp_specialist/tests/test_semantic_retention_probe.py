import pytest
import torch

from otp_specialist.semantic_retention_probe import paired, transplant


def fixtures():
    reference = {"model_kind": "semantic_nli_v1", "label_order": ["entailment", "neutral", "contradiction"],
                 "backbone_config": {"hidden_size": 2},
                 "model_state": {"backbone.weight": torch.zeros(2), "verifier.weight": torch.tensor([3.])}}
    adapted = {"model_kind": "ettin", "model_config": {"hf_config": {"hidden_size": 2}},
               "model_state": {"backbone.weight": torch.ones(2), "purpose.weight": torch.ones(7)}}
    return reference, adapted


def test_only_backbone_transfers_and_head_identity_is_retained():
    reference, adapted = fixtures()
    state = transplant(reference, adapted)
    assert set(state) == set(reference["model_state"])
    assert state["verifier.weight"] is reference["model_state"]["verifier.weight"]
    assert state["backbone.weight"] is adapted["model_state"]["backbone.weight"]


@pytest.mark.parametrize("mutation", ["configuration", "missing", "nonfinite", "dtype", "labels"])
def test_mismatched_inputs_fail(mutation):
    reference, adapted = fixtures()
    if mutation == "configuration": adapted["model_config"]["hf_config"]["hidden_size"] = 3
    if mutation == "missing": adapted["model_state"].pop("backbone.weight")
    if mutation == "nonfinite": adapted["model_state"]["backbone.weight"][0] = float("nan")
    if mutation == "dtype": adapted["model_state"]["backbone.weight"] = torch.ones(2, dtype=torch.float64)
    if mutation == "labels": reference["label_order"].reverse()
    with pytest.raises(ValueError): transplant(reference, adapted)


def test_paired_errors_are_unscored_not_abstention_success():
    before = [{"id": str(i), "group_id": str(i), "label": 0, "predicted": p}
              for i, p in enumerate([0, 1, 0])]
    after = [dict(before[0], predicted=1), dict(before[1], predicted=0), dict(before[2], error="failure")]
    assert paired(before, after) == {"attempted_pairs": 3, "scored_pairs": 2, "unscored_pairs": 1, "wins": 1, "losses": 1}
