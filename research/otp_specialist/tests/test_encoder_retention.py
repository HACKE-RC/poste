"""Retention mathematics and isolation; random weights, no trained inference."""

import copy
import json
from pathlib import Path
from types import SimpleNamespace

import pytest
import torch
from torch.nn import functional as F

from test_encoder_adaptation_train import setup, row
from otp_specialist.encoder_adaptation_train import (
    configure_trainable, forward_document_state, forward_documents, full_batch, training_mode,
)
from otp_specialist.encoder_retention import (
    AnchorStore, COMMON, PROFILES, Retention, TrainingBudget, boundary_ce, checked_common,
    component_gradients, digest_json, purpose_kl, validate_anchor_state, validate_protocol,
    DETERMINISM, configure_determinism, require_determinism,
)
from otp_specialist.retained_decoder_data import PARENT_SHA
from otp_specialist.retained_decoder_train import ARMS


def test_kl_direction_temperature_and_document_denominator():
    student = torch.tensor([[1., -1., .1, .2, .3, .4, .5]], requires_grad=True)
    teacher = torch.tensor([[.1, .2, 1., .4, -.5, .2, .3]])
    outputs = [{"purpose_logits": student[None]}] + [None] * 11
    targets = [teacher] + [torch.empty(0, 7)] * 11
    actual = purpose_kl(outputs, targets, student.new_zeros(()))
    p, q = (teacher / 2).softmax(-1), (student / 2).softmax(-1)
    expected = (p * (p.log() - q.log())).sum() * 4 / 12
    torch.testing.assert_close(actual, expected)
    duplicated = [{"purpose_logits": student.repeat(9, 1)[None]}] + [None] * 11
    torch.testing.assert_close(purpose_kl(duplicated, [teacher.repeat(9, 1), *targets[1:]],
                                         student.new_zeros(())), actual)
    actual.backward()
    assert student.grad.abs().sum() > 0
    assert teacher.grad is None
    with pytest.raises(ValueError, match="denominator"):
        purpose_kl(outputs[:-1], targets[:-1], student.new_zeros(()))
    with pytest.raises(ValueError, match="detached"):
        purpose_kl(outputs, [teacher.requires_grad_(), *targets[1:]], student.new_zeros(()))


def test_boundary_unicode_padding_all_o_and_count_reduction(setup):
    _, tokenizer, _ = setup
    rows = [row("multibyte", "Å7", [("Å7", "auth", "current")])]
    rows += [row(f"negative-{i}", "x", []) for i in range(11)]
    batch = full_batch(tokenizer, rows, "cpu")
    logits = torch.zeros(12, 5, 5, requires_grad=True)
    actual = boundary_ce(logits, batch["metadata"], rows)
    # Three source bytes are B-I-L; the other 11 documents each contain one O.
    expected = torch.log(torch.tensor(5.)) * (1 + 11 * .15) / 12
    torch.testing.assert_close(actual, expected)
    actual.backward()
    assert torch.count_nonzero(logits.grad[0, 3:]) == 0
    assert torch.count_nonzero(logits.grad[1:, 1:]) == 0
    assert logits.grad[1, 0, 0] < 0  # Empty-candidate common rows retain all-O supervision.
    with pytest.raises(ValueError, match="denominator"):
        boundary_ce(logits[:11], batch["metadata"][:11], rows[:11])


def batch_rows(rows):
    common = [dict(copy.deepcopy(rows[i % len(rows)]), id=f"common-{i}") for i in range(COMMON)]
    aux = [dict(copy.deepcopy(rows[0]), id=f"aux-{i}") for i in range(4)]
    return common + aux


def test_common_whitelist_rejects_missing_edited_and_auxiliary_rows(setup):
    _, _, examples = setup
    rows = batch_rows(examples)
    admitted = {r["id"]: digest_json(r) for r in rows[:12]}
    assert checked_common(rows, admitted) == rows[:12]
    for changed in (rows[:-1], rows[1:] + rows[:1]):
        with pytest.raises(ValueError, match="12 common|admitted"):
            checked_common(changed, admitted)
    changed = copy.deepcopy(rows)
    changed[0]["spans"][0]["status"] = "old"
    with pytest.raises(ValueError, match="admitted"):
        checked_common(changed, admitted)


def test_live_outputs_reused_without_extra_rng_and_component_paths(setup, tmp_path):
    model, tokenizer, examples = setup
    groups, _ = configure_trainable(model)
    training_mode(model)
    rows = batch_rows(examples)
    batch = full_batch(tokenizer, rows, "cpu")
    counts = {"encode": 0, "classify": 0}
    handles = [model.backbone.register_forward_hook(lambda *_: counts.__setitem__("encode", counts["encode"] + 1)),
               model.purpose.register_forward_hook(lambda *_: counts.__setitem__("classify", counts["classify"] + 1))]
    try:
        torch.manual_seed(71)
        task, outputs, features = forward_document_state(model, batch, rows)
        rng = torch.get_rng_state().clone()
        anchor = SimpleNamespace(records={ARMS[0]: {r["id"]: torch.zeros(len(r["spans"]), 7) for r in rows[:12]}})
        extension = Retention("purpose_kl_boundary_ce", anchor, TrainingBudget(tmp_path / "budget.json", True))
        extension.row_hashes = {r["id"]: digest_json(r) for r in rows[:12]}
        gradient_groups = {"block5": list(model.backbone.layers[5].parameters()),
                           "block6": list(model.backbone.layers[6].parameters()), "head": groups["head"]}
        total, report = extension.loss(ARMS[0], task, outputs, features, batch, rows, gradient_groups, 0, True)
        assert torch.equal(rng, torch.get_rng_state())
        assert counts == {"encode": 1, "classify": sum(bool(r["spans"]) for r in rows)}
        assert report["component_gradient_paths"]["boundary_ce"]["head"] == {"l2": 0., "connected_tensors": 0}
        assert report["component_gradient_paths"]["purpose_kl"]["head"]["l2"] > 0
        assert all(p.grad is None for p in model.parameters())  # Probe does not accumulate into .grad.
        total.backward()
        assert all(p.grad is None for p in model.parameters() if not p.requires_grad)
        # Auxiliary tensors are never read by either retention component.
        changed = list(outputs)
        changed[12:] = [None] * 4
        kl_a = purpose_kl(outputs[:12], list(anchor.records[ARMS[0]].values()), task.new_zeros(()))
        kl_b = purpose_kl(changed[:12], list(anchor.records[ARMS[0]].values()), task.new_zeros(()))
        assert torch.equal(kl_a, kl_b)
    finally:
        for handle in handles:
            handle.remove()


def test_zero_hook_preserves_four_updates_loss_tensors_and_rng(setup, tmp_path):
    original, tokenizer, rows = setup
    def execute(extended):
        model = copy.deepcopy(original)
        groups, _ = configure_trainable(model)
        training_mode(model)
        optimizer = torch.optim.AdamW([{"params": groups["encoder"], "lr": 1e-5},
                                       {"params": groups["head"], "lr": .001}], weight_decay=.01)
        batch = full_batch(tokenizer, rows, "cpu")
        extension = Retention("no_retention", AnchorStore(tmp_path / "unused"),
                              TrainingBudget(tmp_path / "unused-budget.json", True))
        losses = []
        for step in range(4):
            torch.manual_seed(17 + step)
            optimizer.zero_grad(set_to_none=True)
            loss, _ = forward_documents(model, batch, rows)
            if extended:
                assert not extension.active
                extension.zero_step(loss, rows)
            loss.backward()
            optimizer.step()
            losses.append(float(loss.detach()))
        return losses, model.state_dict(), torch.get_rng_state()
    old, new = execute(False), execute(True)
    assert old[0] == new[0]
    assert all(torch.equal(value, new[1][name]) for name, value in old[1].items())
    assert torch.equal(old[2], new[2])
    assert not (tmp_path / "unused").exists()


def test_anchor_validates_actual_61_frozen_tensors_and_metadata(setup):
    model, _, _ = setup
    parent = {"model_state": copy.deepcopy(model.state_dict()), "model_config": {"test": "random"},
              "tokenizer_files": {"tokenizer.json": "example"}}
    anchor = {**copy.deepcopy(parent), "retained_decoder_adaptation": {
        "parent_sha256": PARENT_SHA, "arm": ARMS[0], "config_sha256": "config", "steps": 1000}}
    anchor["model_state"]["purpose.bias"][0] += 1
    state = validate_anchor_state(parent, anchor, ARMS[0], "config")
    assert len(state) == 6
    for mutate in (lambda x: x["model_state"]["backbone.layers.6.mlp.Wo.weight"].add_(.01),
                   lambda x: x["model_config"].update(test="changed"),
                   lambda x: x["retained_decoder_adaptation"].update(arm=ARMS[1])):
        changed = copy.deepcopy(anchor)
        mutate(changed)
        with pytest.raises(ValueError):
            validate_anchor_state(parent, changed, ARMS[0], "config")


def test_budget_accumulates_across_profiles_and_in_flight_update(tmp_path):
    now = [0.]
    budget = TrainingBudget(tmp_path / "budget.json", False, clock=lambda: now[0])
    budget.begin("purpose_kl", ARMS[0])
    now[0] = 700.
    budget.finish()
    budget.begin("boundary_ce", ARMS[0])
    now[0] = 1201.
    with pytest.raises(TimeoutError, match="campaign"):
        budget.finish()
    saved = json.loads((tmp_path / "budget.json").read_text())
    assert saved["training_seconds"] == 1201. and saved["active_seconds"] == 501.
    assert len(saved["completed"]) == 1
    canary = TrainingBudget(tmp_path / "canary.json", True, clock=lambda: now[0])
    canary.begin("a", ARMS[0])
    now[0] += 100.
    canary.finish()
    canary.begin("b", ARMS[1])
    now[0] += 100.
    canary.finish()
    assert canary.snapshot()["training_seconds"] == 200.


def test_registered_protocol_constants_and_scope():
    path = Path(__file__).parents[1] / "experiments/encoder_retention_v6b.json"
    protocol = json.loads(path.read_text())
    validate_protocol(protocol)
    changed = copy.deepcopy(protocol)
    changed["purpose_retention"]["temperature"] = 1.
    with pytest.raises(ValueError, match="constants"):
        validate_protocol(changed)
    changed = copy.deepcopy(protocol)
    changed["data"]["common_replay"]["rows"] = 3999
    with pytest.raises(ValueError, match="cohort"):
        validate_protocol(changed)


def test_strict_runtime_flags_and_preinitialization_gate(monkeypatch):
    import os
    from otp_specialist.encoder_adaptation_train import runtime_flags
    before = runtime_flags()
    monkeypatch.setenv("CUBLAS_WORKSPACE_CONFIG", "previous-test-value")
    monkeypatch.setattr(torch.cuda, "is_initialized", lambda: True)
    with pytest.raises(ValueError, match="fresh process"):
        configure_determinism()
    assert os.environ["CUBLAS_WORKSPACE_CONFIG"] == "previous-test-value"
    monkeypatch.setattr(torch.cuda, "is_initialized", lambda: False)
    try:
        assert configure_determinism() == DETERMINISM
        assert require_determinism() == DETERMINISM
        torch.use_deterministic_algorithms(True, warn_only=True)
        with pytest.raises(ValueError, match="runtime changed"):
            require_determinism()
    finally:
        torch.use_deterministic_algorithms(before["algorithms"], warn_only=before["warn_only"])
        torch.backends.cudnn.deterministic = before["cudnn_deterministic"]
        torch.backends.cudnn.benchmark = before["cudnn_benchmark"]
        torch.set_float32_matmul_precision(before["matmul_precision"])
        torch.backends.cuda.matmul.allow_tf32 = before["cuda_matmul_allow_tf32"]
        torch.backends.cudnn.allow_tf32 = before["cudnn_allow_tf32"]
        torch.set_num_threads(before["torch_threads"])
