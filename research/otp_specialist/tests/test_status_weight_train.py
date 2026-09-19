"""Offline loss/integrity tests; no trained checkpoints or held sources."""
import copy
import json
from pathlib import Path
from types import SimpleNamespace

import pytest
import torch
from torch.nn import functional as F

from otp_specialist import encoder_adaptation_train as base
from otp_specialist import encoder_expansion_train as v7
from otp_specialist import status_weight_train as train
from otp_specialist.encoder_expansion_data import PROJECT
from otp_specialist.encoder_retention import digest_json
from otp_specialist.status_weight_loss import (cosine, document_losses, named_groups,
    observe_gradients, parameter_snapshot, reweight_task, rng_state, same_tensors, update_norms)
from test_encoder_adaptation_train import setup  # random offline model fixture


def batch_fixture(setup):
    model, tokenizer, templates = setup
    rows = []
    for i in range(16):
        row = copy.deepcopy(templates[i % len(templates)])
        row["id"] = f"row-{i}"
        rows.append(row)
    batch = base.full_batch(tokenizer, rows, "cpu")
    base.configure_trainable(model)
    base.training_mode(model)
    anchor = {row["id"]: torch.randn(len(row["spans"]), 7) for row in rows[:12]}
    hashes = {row["id"]: digest_json(row) for row in rows[:12]}
    return model, rows, batch, anchor, hashes


def test_document_mean_is_not_candidate_mean_and_keeps_empty_zero():
    p = torch.tensor([[[2., 0, 0, 0, 0, 0, 0]]], requires_grad=True)
    s = torch.tensor([[[0., 2., 0., 0.]]], requires_grad=True)
    outputs = [{"purpose_logits": p, "status_logits": s}, None,
               {"purpose_logits": p.expand(1, 3, 7), "status_logits": -s.expand(1, 3, 4)}]
    row = {"spans": [{"purpose": "auth", "status": "old"}]}
    rows = [row, {"spans": []}, {"spans": row["spans"] * 3}]
    result = document_losses(outputs, rows, p.sum() * 0)
    expected_status = (F.cross_entropy(s[0], torch.tensor([1])) +
                       F.cross_entropy(-s[0], torch.tensor([1]))) / 3
    assert torch.equal(result["status"], expected_status)
    assert torch.allclose(result["purpose"], F.cross_entropy(p[0], torch.tensor([0])) * 2 / 3)
    weighted = (F.cross_entropy(s[0], torch.tensor([1])) +
                3 * F.cross_entropy(-s[0], torch.tensor([1]))) / 4
    assert not torch.allclose(result["status"], weighted)


@pytest.mark.parametrize("mutation", ["padding", "missing", "empty_output", "row_count"])
def test_document_axes_fail_closed(mutation):
    output = {"purpose_logits": torch.zeros(1, 1, 7), "status_logits": torch.zeros(1, 1, 4)}
    rows = [{"spans": [{"purpose": "reset", "status": "current"}]}]
    if mutation == "padding": output["status_logits"] = torch.zeros(1, 2, 4)
    elif mutation == "missing": output = None
    elif mutation == "empty_output": rows[0]["spans"] = []
    elif mutation == "row_count": rows = []
    with pytest.raises(ValueError):
        document_losses([output], rows, torch.tensor(0.))


def test_registered_addition_and_control_object_identity():
    task = torch.tensor(2., requires_grad=True)
    status = torch.tensor(.4, requires_grad=True)
    assert reweight_task(task, status, .25) is task
    candidate = reweight_task(task, status, 1.)
    assert torch.equal(candidate, task + .75 * status)
    assert torch.autograd.grad(candidate, (task, status)) == (torch.tensor(1.), torch.tensor(.75))
    with pytest.raises(ValueError): reweight_task(task, status, .5)


def test_control_loss_gradient_rng_exactly_match_v7_with_diagnostics(setup):
    model, rows, batch, anchor, hashes = batch_fixture(setup)
    reference = copy.deepcopy(model)
    groups = {"block5": list(reference.backbone.layers[5].parameters()),
              "block6": list(reference.backbone.layers[6].parameters()),
              "head": [p for n, p in reference.named_parameters() if n.startswith(base.HEAD_PREFIXES)]}
    torch.manual_seed(39)
    actual, detail = train.step_loss(model, batch, rows, .25, anchor, hashes, 0, True)
    actual.backward()
    after = rng_state()
    torch.manual_seed(39)
    expected, old = v7.step_loss(reference, batch, rows, "purpose_kl_boundary_ce", anchor, hashes, groups, 0, True)
    expected.backward()
    assert torch.equal(actual, expected) and detail["components"] == old["components"]
    assert detail["source_ids"] == old["source_ids"] and same_tensors(after, rng_state())
    assert detail["gradient_diagnostics"]["same_graph_total_checked"] is True
    for (name, p), (_, q) in zip(model.named_parameters(), reference.named_parameters(), strict=True):
        assert same_tensors([p.grad], [q.grad]), name


def test_candidate_has_one_encoding_and_no_resampled_dropout(setup):
    model, rows, batch, anchor, hashes = batch_fixture(setup)
    reference = copy.deepcopy(model)
    calls = []
    hook = model.backbone.register_forward_hook(lambda *args: calls.append(1))
    try:
        torch.manual_seed(71)
        actual, detail = train.step_loss(model, batch, rows, 1., anchor, hashes, 1, False)
        actual.backward(); after = rng_state()
    finally:
        hook.remove()
    torch.manual_seed(71)
    task, outputs, features = base.forward_document_state(reference, batch, rows)
    raw = document_losses(outputs, rows, reference.purpose.weight.sum() * 0)
    kl = train.purpose_kl(outputs[:12], [anchor[r["id"]] for r in rows[:12]], task.new_zeros(()))
    boundary = train.boundary_ce(features.boundary_logits[:12], batch["metadata"][:12], rows[:12])
    expected = task + .75 * raw["status"]
    expected = expected + 1. * kl
    expected = expected + 1. * boundary
    expected.backward()
    assert calls == [1] and torch.equal(actual, expected) and same_tensors(after, rng_state())
    assert "gradient_diagnostics" not in detail
    for (_, p), (_, q) in zip(model.named_parameters(), reference.named_parameters(), strict=True):
        assert same_tensors([p.grad], [q.grad])


def test_observation_preserves_existing_accumulated_grad_and_shared_cosines():
    shared = torch.nn.Parameter(torch.tensor([1., 2.]))
    private = torch.nn.Parameter(torch.tensor([3.]))
    shared.grad = torch.tensor([7., 8.]); private.grad = torch.tensor([9.])
    components = {"purpose_ce": shared.sum() + private.sum(), "status_ce": -shared.sum(),
                  "purpose_kl": shared.square().sum(), "boundary_ce": shared.sum() * 0}
    total = sum(components.values())
    report = observe_gradients(total, components, {"span_hidden": [shared], "purpose": [private]}, .25, True)
    assert report["total_gradients_exact"] and report["accumulated_grad_unchanged"]
    assert torch.equal(shared.grad, torch.tensor([7., 8.]))
    assert report["groups"]["span_hidden"]["cosine"]["purpose_status"] == pytest.approx(-1.)
    assert "cosine" not in report["groups"]["purpose"]
    assert report["groups"]["purpose"]["components"]["status_ce"]["connected_tensors"] == 0
    z = report["groups"]["span_hidden"]["components"]["status_ce"]
    assert z["weight_100_l2"] == 4 * z["weight_025_l2"]
    assert cosine([None], [torch.ones(1)]) is None


def test_actual_update_norms_are_separate_from_gradient_norms():
    p = torch.nn.Parameter(torch.tensor([3., 4.]))
    before = parameter_snapshot({"status": [p]})
    with torch.no_grad(): p.add_(torch.tensor([0., 2.]))
    assert update_norms({"status": [p]}, before) == {"status": 2.}


def test_budget_is_shared_across_both_cells(tmp_path):
    clock = [0.]
    budget = train.Budget(tmp_path / "budget.json", False, lambda: clock[0])
    budget.begin("status_025", "expanded_teacher");clock[0] = 310;budget.finish()
    budget.begin("status_100", "expanded_teacher");clock[0] = 600
    with pytest.raises(TimeoutError): budget.check()
    assert budget.snapshot()["training_seconds"] == 600 and budget.snapshot()["limit_seconds"] == 600


@pytest.mark.parametrize("key,value", [("steps_per_cell", 250), ("seed", 18), ("head_learning_rate", .01)])
def test_protocol_mutation_rejected(key, value):
    protocol = json.loads((PROJECT / "experiments/status_weight_v9.json").read_text())
    train.validate_protocol(protocol)
    protocol["training"][key] = value
    with pytest.raises(ValueError): train.validate_protocol(protocol)


def test_full_without_canary_rejected_before_any_input_access():
    args = SimpleNamespace(steps=1000, preflight_only=False, canary=None)
    with pytest.raises(ValueError, match="before loading"):
        train.prepare(args)


def test_source_closure_contains_live_loss_and_alignment_dependencies():
    observed = train.sources()
    assert {"status_weight_train.py", "status_weight_loss.py", "encoder_expansion_train.py",
            "encoder_expansion_data.py", "encoder_retention.py", "encoder_adaptation_train.py",
            "source_alignment.py", "model.py", "pretrained.py"} <= observed.keys()
    assert all(len(value) == 64 for value in observed.values())


def test_source_snapshot_is_exact_and_immutable(tmp_path):
    expected = {"status_weight_loss.py": train.sources()["status_weight_loss.py"]}
    closure = {}
    result = train.snapshot_sources(tmp_path, expected, closure)
    snapshot = Path(result["status_weight_loss.py"]["path"])
    assert snapshot.parent.name == "sources"
    assert snapshot.read_bytes() == (PROJECT / "otp_specialist/status_weight_loss.py").read_bytes()
    train.verify_files(closure)
    snapshot.write_text("Changed after hashing")
    with pytest.raises(ValueError): train.verify_files(closure)


@pytest.mark.parametrize("mutation", [None, "missing_step", "weight", "private_cosine", "rng", "disconnected"])
def test_final_diagnostic_schedule_and_invariants_are_enforced(setup, mutation):
    model, rows, batch, anchor, hashes = batch_fixture(setup)
    _, detail = train.step_loss(model, batch, rows, .25, anchor, hashes, 0, False)
    detail["gradient_diagnostics"]["optimizer_delta_l2"] = {name: 0. for name in named_groups(model)}
    lines = [{"step": step, **copy.deepcopy(detail)} for step in (1, 100, 500, 1000)]
    if mutation == "missing_step": lines.pop()
    elif mutation == "weight": lines[0]["gradient_diagnostics"]["groups"]["status"]["components"]["status_ce"]["weighted_l2"] = -1.
    elif mutation == "private_cosine": lines[0]["gradient_diagnostics"]["groups"]["purpose"]["cosine"] = {}
    elif mutation == "rng": lines[0]["gradient_diagnostics"]["rng_unchanged"] = False
    elif mutation == "disconnected":
        lines[0]["gradient_diagnostics"]["groups"]["purpose"]["components"]["status_ce"].update(
            raw_l2=1., weighted_l2=.25, weight_025_l2=.25, weight_100_l2=1., connected_tensors=1)
    if mutation is None:
        train.validate_diagnostics(lines, 1000, .25, False)
    else:
        with pytest.raises(ValueError): train.validate_diagnostics(lines, 1000, .25, False)
