import copy

import pytest
import torch

from otp_specialist.semantic_qa_retention import paired, transplant


def checkpoints():
    qa = {"model_kind": "semantic_qa_pointer_v1", "backbone_config": {"hidden_size": 2},
          "head_config": {"width": 1}, "model_state": {"backbone.weight": torch.tensor([1.]), "pointer.weight": torch.tensor([2.])}}
    post = {"model_kind": "semantic_otp_pointer_v1", "transfer_arm": "retained_pointer",
            "model_config": {"hf_config": qa["backbone_config"]}, "pointer_config": qa["head_config"],
            "model_state": {"backbone.weight": torch.tensor([3.]), "pointer.weight": torch.tensor([4.]),
                            "boundaries.weight": torch.tensor([5.])}}
    return qa, post


def test_exact_frozen_and_coupled_transplants():
    qa, post = checkpoints()
    frozen = transplant(qa, post)
    coupled = transplant(qa, post, adapted_pointer=True)
    assert frozen["backbone.weight"].item() == coupled["backbone.weight"].item() == 3
    assert frozen["pointer.weight"].item() == 2
    assert coupled["pointer.weight"].item() == 4
    assert qa["model_state"]["backbone.weight"].item() == 1
    assert set(frozen) == set(qa["model_state"])


@pytest.mark.parametrize("change", ["config", "missing", "nan", "shape", "dtype", "wrong_arm"])
def test_rejects_incompatible_transplants(change):
    qa, post = checkpoints()
    if change == "config": post["model_config"] = {"hf_config": {"hidden_size": 3}}
    elif change == "missing": del post["model_state"]["pointer.weight"]
    elif change == "nan": post["model_state"]["pointer.weight"][0] = float("nan")
    elif change == "shape": post["model_state"]["pointer.weight"] = torch.zeros(2)
    elif change == "dtype": post["model_state"]["pointer.weight"] = torch.zeros(1, dtype=torch.float64)
    elif change == "wrong_arm": post["transfer_arm"] = "fresh_pointer"
    with pytest.raises(ValueError): transplant(qa, post, adapted_pointer=True)


def test_errors_preserve_paired_denominators():
    before = [{"id": str(i), "group_id": "g", "is_impossible": i == 1, "char_exact": i == 0,
               "error": None} for i in range(3)]
    after = copy.deepcopy(before)
    after[0]["char_exact"] = False
    after[1]["char_exact"] = True
    after[2]["error"] = "failed"
    result = paired(before, after)
    assert result["all"] == {"attempted": 3, "scored": 2, "unscored": 1, "before_exact": 1,
                             "after_exact": 1, "wins": 1, "losses": 1}
    with pytest.raises(ValueError): paired(before, after[::-1])
    after[0]["is_impossible"] = True
    with pytest.raises(ValueError): paired(before, after)
