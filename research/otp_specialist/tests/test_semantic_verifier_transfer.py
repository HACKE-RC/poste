"""Pure saved-tensor and bookkeeping tests; no pretrained/model forwards."""
from copy import deepcopy
import json

import pytest
import torch

from otp_specialist import semantic_verifier_transfer as module


def fixture():
    template = {"backbone.layer": torch.zeros(2, 3), "verifier.weight": torch.tensor([1., 2.]),
                "boundaries.weight": torch.tensor([7.]), "byte_embed.weight": torch.tensor([13.])}
    saved = {"model_kind": "semantic_nli_v1", "head_config": {"alignment": "softmax"},
             "label_order": ["entailment", "neutral", "contradiction"],
             "model_state": {"backbone.layer": torch.ones(2, 3), "verifier.weight": torch.tensor([9., 10.])}}
    return template, saved


def test_only_verifier_initialization_differs_and_template_is_unchanged():
    template, saved = fixture()
    before = deepcopy(template)
    fresh = module.initial_state(template, saved, False)
    retained = module.initial_state(template, saved, True)
    assert set(fresh) == set(retained) == set(template)
    differing = {k for k in fresh if not torch.equal(fresh[k], retained[k])}
    assert differing == {"verifier.weight"}
    assert torch.equal(fresh["backbone.layer"], saved["model_state"]["backbone.layer"])
    assert torch.equal(retained["verifier.weight"], saved["model_state"]["verifier.weight"])
    assert torch.equal(fresh["verifier.weight"], template["verifier.weight"])
    for key in template:
        assert torch.equal(before[key], template[key])
    a, b = module.state_groups(fresh), module.state_groups(retained)
    assert a["backbone"] == b["backbone"] and a["byte_heads"] == b["byte_heads"]
    assert a["verifier"] != b["verifier"]


@pytest.mark.parametrize("change", ["labels", "alignment", "extra", "missing", "shape", "dtype", "nan"])
def test_invalid_or_extra_nli_heads_fail_closed(change):
    template, saved = fixture()
    if change == "labels": saved["label_order"].reverse()
    if change == "alignment": saved["head_config"]["alignment"] = "uniform"
    if change == "extra": saved["model_state"]["purpose.weight"] = torch.zeros(3)
    if change == "missing": del saved["model_state"]["verifier.weight"]
    if change == "shape": saved["model_state"]["verifier.weight"] = torch.ones(3)
    if change == "dtype": saved["model_state"]["verifier.weight"] = torch.ones(2, dtype=torch.float64)
    if change == "nan": saved["model_state"]["backbone.layer"][0, 0] = float("nan")
    with pytest.raises(ValueError): module.initial_state(template, saved, True)


def test_query_accounting_requires_all_eleven_queries_and_one_source_encode():
    delta = {"source_encoder_calls": 1, "source_rows": 32, "descriptor_encoder_calls": 1,
             "descriptor_rows": 11, "classify_calls": 1, "candidates": 47,
             "attempted_queries": 517, "completed_queries": 517, "verifier_calls": 5,
             "padded_interaction_elements": 100}
    before = {k: 20 for k in delta}
    after = {k: v + 20 for k, v in delta.items()}
    assert module.work_delta(before, after, 47, 32) == delta
    for key in ("source_encoder_calls", "descriptor_rows", "completed_queries", "attempted_queries"):
        altered = dict(after)
        altered[key] -= 1
        with pytest.raises(ValueError): module.work_delta(before, altered, 47, 32)


def test_smoke_group_gradients_are_finite_positive_and_no_forward_needed():
    class SavedGradients:
        def __init__(self):
            self.params = {k: torch.nn.Parameter(torch.zeros(2)) for k in
                           ("backbone.weight", "verifier.weight", "boundaries.weight")}
            for p in self.params.values(): p.grad = torch.ones_like(p)
        def named_parameters(self): return self.params.items()
    model = SavedGradients()
    assert all(v > 0 for v in module.gradient_groups(model).values())
    model.params["verifier.weight"].grad.zero_()
    with pytest.raises(ValueError): module.gradient_groups(model)
    model.params["verifier.weight"].grad.fill_(float("nan"))
    with pytest.raises(ValueError): module.gradient_groups(model)


def test_existing_output_refused_before_any_cuda_or_model_access(tmp_path, monkeypatch):
    monkeypatch.setattr(torch.cuda, "is_available", lambda: pytest.fail("No CUDA access on path refusal"))
    with pytest.raises(ValueError): module.run(tmp_path / "absent.json", tmp_path, smoke=True)
    assert list(tmp_path.iterdir()) == []


def test_registered_recipe_matches_original_order_but_has_explicit_verifier_lr():
    protocol = json.loads((module.PROJECT / "experiments/semantic_verifier_transfer_v1.json").read_text())
    previous = json.loads((module.PROJECT / "experiments/semantic_otp_transfer_v1.json").read_text())
    assert protocol["arms"] == list(module.ARMS)
    assert protocol["seed"] == previous["seed"] == 239
    assert protocol["query_batch_size"] == 128
    assert protocol["training"]["verifier_learning_rate"] == .0003
    for key in ("batch_size", "updates", "max_tokens", "encoder_learning_rate", "head_learning_rate",
                "weight_decay", "gradient_clip_norm", "warmup_updates", "wall_cap_seconds"):
        assert protocol["training"][key] == previous["training"][key]
    assert protocol["evaluation"]["datasets"] == previous["evaluation"]["datasets"]
    assert sum(x["rows"] for x in protocol["evaluation"]["datasets"].values()) == 3576
