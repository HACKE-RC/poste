"""V7 integrity/math checks on synthetic objects and random-weight encoders."""
import copy
import json
from types import SimpleNamespace

import pytest
import torch

from otp_specialist import encoder_adaptation_train as base
from otp_specialist.encoder_expansion_data import (ARMS, PROJECT, join_new_rows,
    target_records, verify_files)
from otp_specialist.encoder_expansion_train import (Budget, schedules, step_loss,
    validate_initial_and_final, validate_protocol)
from otp_specialist.encoder_retention import Retention, digest_json
from otp_specialist.experiment import sha256, write_json
from otp_specialist.retained_decoder_train import exposure, tensor_hash
from test_encoder_adaptation_train import setup  # random, offline shared fixture


def source(identifier, code=None):
    text = f"Code {code} remains active." if code else "Preferences saved."
    spans = [] if not code else [{"start": 5, "end": 5 + len(code), "text": code,
                                 "purpose": "auth", "status": "current"}]
    row = {"id": identifier, "text": text, "spans": spans}
    evidence = [{**{k: span[k] for k in ("start", "end", "text")},
                 "support": [{"start": 0, "end": len(text), "text": text}],
                 "contradiction": [], "uncertainty": []} for span in spans]
    return row, {"id": identifier, "candidate_annotations_complete": False, "evidence": evidence}


@pytest.fixture
def admission():
    pairs = [source("one", "雨-7"), source("two", "e\u0301A"), source("empty"), source("quarantine", "42")]
    rows, sides = map(list, zip(*pairs))
    decisions = [{"id": row["id"], "label_admission": i != 3, "rationale_admission": i not in (1, 3)}
                 for i, row in enumerate(rows)]
    counts = {"source_rows": 3, "new_nonempty_rows": 2, "excluded_empty_rows": 1}
    return rows, sides, decisions, counts


def test_label_only_admission_keeps_valid_labels_without_using_rationales(admission):
    rows, sides, decisions, counts = admission
    selected = join_new_rows(rows[:3], rows, sides, decisions, counts)
    assert selected == rows[:2]  # second row has an insufficient rationale
    assert all(item["candidate_annotations_complete"] is False for item in sides)


@pytest.mark.parametrize("mutation", ["source", "order", "completeness", "audit_boolean", "quote", "missing", "duplicates"])
def test_source_admission_changes_fail_closed(admission, mutation):
    rows, sides, decisions, counts = admission
    admitted = copy.deepcopy(rows[:3])
    if mutation == "source": admitted[0]["spans"][0]["purpose"] = "reset"
    elif mutation == "order": admitted.reverse()
    elif mutation == "completeness": sides[0]["candidate_annotations_complete"] = True
    elif mutation == "audit_boolean": decisions[0]["label_admission"] = 1
    elif mutation == "quote": sides[0]["evidence"][0]["support"][0]["text"] = "Changed"
    elif mutation == "missing": decisions.pop()
    elif mutation == "duplicates": sides.append(sides[0])
    with pytest.raises(ValueError):
        join_new_rows(admitted, rows, sides, decisions, counts)


def test_registered_schedules_and_document_mass_exposure():
    protocol = json.loads((PROJECT / "experiments/encoder_expansion_v7.json").read_text())
    cohorts = {name: [source(f"{name}-{i}", "42")[0] for i in range(size)]
               for name, size in protocol["data"]["expected_rows"].items()}
    order, hashes = schedules(cohorts, 1000)
    assert hashes == protocol["training"]["expected_order_sha256"]
    for arm, minimum, maximum in ((ARMS[0], 50, 51), (ARMS[1], 26, 27)):
        actual = exposure(target_records(cohorts[arm]), order[arm])
        assert actual["documents"] == 4000
        assert set(actual["row_visits"].values()) == {minimum, maximum}
        assert actual["purpose_document_mean_mass"] == {"auth": 4000.}


@pytest.mark.parametrize("field,value", [("recipe", "different"), ("updates", 100),
    ("head_learning_rate", .01), ("purpose_kl_temperature", 1.), ("boundary_weights", [1.] * 5)])
def test_protocol_changes_rejected(field, value):
    protocol = json.loads((PROJECT / "experiments/encoder_expansion_v7.json").read_text())
    validate_protocol(protocol)
    protocol["training"][field] = value
    with pytest.raises(ValueError): validate_protocol(protocol)


@pytest.mark.parametrize("profile", ["no_retention", "purpose_kl_boundary_ce"])
def test_graph_loss_rng_and_gradients_exactly_match_v6b(setup, profile):
    model, tokenizer, templates = setup
    rows = []
    for i in range(16):
        item = copy.deepcopy(templates[i % len(templates)])
        item["id"] = f"row-{i}"
        rows.append(item)
    batch = base.full_batch(tokenizer, rows, "cpu")
    base.configure_trainable(model)
    base.training_mode(model)
    reference = copy.deepcopy(model)
    row_hashes = {row["id"]: digest_json(row) for row in rows[:12]}
    anchor = {row["id"]: torch.randn(len(row["spans"]), 7) for row in rows[:12]}
    groups = {"block5": list(model.backbone.layers[5].parameters()),
              "block6": list(model.backbone.layers[6].parameters()),
              "head": [p for n, p in model.named_parameters() if n.startswith(base.HEAD_PREFIXES)]}
    torch.manual_seed(39)
    result, detail = step_loss(model, batch, rows, profile, anchor, row_hashes, groups, 1, False)
    result.backward()
    random_after = torch.get_rng_state().clone()
    torch.manual_seed(39)
    if profile == "no_retention":
        expected, _ = base.forward_documents(reference, batch, rows)
    else:
        task, outputs, features = base.forward_document_state(reference, batch, rows)
        extension = Retention(profile, SimpleNamespace(records={"shared": anchor}), None)
        extension.row_hashes = row_hashes
        expected, _ = extension.loss("shared", task, outputs, features, batch, rows, groups, 1, False)
    expected.backward()
    assert torch.equal(result, expected) and torch.equal(random_after, torch.get_rng_state())
    assert detail["source_ids"] == [row["id"] for row in rows]
    assert detail["components"]["weighted_total"] == float(expected.detach())
    for (name, actual), (_, old) in zip(model.named_parameters(), reference.named_parameters(), strict=True):
        if actual.grad is None:
            assert old.grad is None, name
        else:
            assert torch.equal(actual.grad, old.grad), name


def test_shared_budget_does_not_reset_for_expanded_cell(tmp_path):
    now = [0.]
    budget = Budget(tmp_path / "budget.json", False, lambda: now[0])
    budget.begin("no_retention", ARMS[0]); now[0] = 700; budget.finish()
    budget.begin("no_retention", ARMS[1]); now[0] = 1200
    with pytest.raises(TimeoutError): budget.check()
    assert budget.snapshot()["training_seconds"] == 1200


@pytest.mark.parametrize("mutation", ["none", "no_update", "changed_frozen", "changed_initial"])
def test_actual_initial_and_final_tensors_are_audited(tmp_path, mutation):
    parent = {name: torch.zeros(1) for name in base.TRAINABLE_SHAPES}
    parent.update({f"frozen_{i}": torch.zeros(1) for i in range(49)})
    initial = {k: v.clone() for k, v in base.selected_state(parent).items()}
    final = {k: v + (1 if k in initial else 0) for k, v in parent.items()}
    record = {"initial_trainable_sha256": tensor_hash(initial),
              "final_trainable_sha256": tensor_hash(base.selected_state(final)), "changed_trainable_tensors": 18}
    if mutation == "changed_initial": next(iter(initial.values()))[0] = 5
    if mutation == "no_update": final[next(iter(initial))][0] = 0
    if mutation == "changed_frozen": final["frozen_0"][0] = 2
    torch.save(initial, tmp_path / "initial_trainable.pt")
    torch.save({"model_state": final}, tmp_path / "best.pt")
    write_json(tmp_path / "initialization.json", {"initial_tensor_file_sha256": sha256(tmp_path / "initial_trainable.pt"),
               "initial_trainable_sha256": record["initial_trainable_sha256"]})
    if mutation == "none": validate_initial_and_final(tmp_path, parent, record)
    else:
        with pytest.raises(ValueError): validate_initial_and_final(tmp_path, parent, record)


def test_input_mutation_cannot_hide_behind_cached_closure(tmp_path):
    path = tmp_path / "source"
    path.write_text("frozen")
    closure = {str(path): sha256(path)}
    verify_files(closure)
    path.write_text("edited")
    with pytest.raises(ValueError): verify_files(closure)
