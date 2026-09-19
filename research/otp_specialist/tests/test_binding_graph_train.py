from copy import deepcopy

import torch
from torch.nn import functional as F

from otp_specialist.binding_graph_data import token_targets
from otp_specialist.binding_graph_model import BindingGraphModel
from otp_specialist.binding_graph_train import (
    batch_losses, document_losses, macro_anchor_ce, prepare_training_batch,
    score_record, summarize, total_loss, train_updates,
)


def record(one=False):
    text = "α7 login. revoked." if one else "α7 login. Z3 reset. revoked. current."
    values = [("α7 login", "auth", "old", "revoked")]
    if not one:
        values.append(("Z3 reset", "reset", "current", "current"))
    candidates, nodes = [], []
    for i, (clause, purpose, status, event) in enumerate(values):
        start = text.index(clause)
        candidates.append({"start": start, "end": start + 2, "text": text[start:start + 2],
            "key": str(i), "purpose": purpose, "status": status, "eligible": status == "current",
            "purpose_logits": [1.0, 0., 0., 0., 0., 0., 0.],
            "status_logits": [2.0, 0., 0., 0.], "boundary_confidence": .99})
        nodes.append({"start": start, "end": start + len(clause), "text": clause,
                      "kind": "issuance", "purpose": purpose})
        start = text.index(event)
        nodes.append({"start": start, "end": start + len(event), "text": event,
                      "kind": "event", "status": status})
    bounds = torch.tensor([[i, i + 1] for i in range(len(text))])
    mask = torch.ones(len(text), dtype=torch.bool)
    targets = token_targets(text, nodes, bounds.tolist(), mask.tolist())
    r = len(values)
    return {"id": "one" if one else "two", "stratum": "both_old" if one else "old_first",
        "text": text, "candidates": candidates, "gold_candidates": deepcopy(candidates),
        "proposals": deepcopy(candidates), "nodes": nodes,
        "event_targets": [[int(i == j) for j in range(r)] + [0] for i in range(r)],
        "memory_features": torch.randn(len(text), 256), "token_bounds": bounds,
        "token_mask": mask, "bio_targets": torch.tensor(targets["bio_targets"])}


def test_macro_anchor_classes_ignore_padding_and_repeated_filler():
    logits = torch.randn(3, 5, requires_grad=True)
    target = torch.tensor([0, 1, -100])
    expected = F.cross_entropy(logits[:2], target[:2])
    torch.testing.assert_close(macro_anchor_ce(logits, target), expected)
    expanded = torch.cat((logits[:1].expand(40, -1), logits[1:]))
    labels = torch.tensor([0] * 40 + [1, -100])
    torch.testing.assert_close(macro_anchor_ce(expanded, labels), expected)
    macro_anchor_ce(logits, target).backward()
    assert torch.count_nonzero(logits.grad[2]) == 0


def test_batched_reductions_and_gradients_match_document_means_with_none_padding():
    torch.set_num_threads(1)
    torch.manual_seed(17)
    rows = [record(), record(True)]
    rows[1]["event_targets"] = [[0, 1]]  # Synthetic positive NONE checks column movement.
    model = BindingGraphModel()
    other = deepcopy(model)
    batch, targets = prepare_training_batch(rows, "cpu")
    assert targets["links"][1, 0].tolist() == [0., 0., 1.]
    assert targets["link_mask"][1, 0].tolist() == [True, False, True]
    losses, _ = batch_losses(model, batch, targets)
    references = [document_losses(other, row)[0] for row in rows]
    for key, value in losses.items():
        torch.testing.assert_close(value, torch.stack([x[key] for x in references]).mean(), rtol=1e-5, atol=1e-6)
    total_loss(losses).backward()
    torch.stack([total_loss(x) for x in references]).mean().backward()
    for a, b in zip(model.parameters(), other.parameters(), strict=True):
        if a.grad is not None:
            torch.testing.assert_close(a.grad, b.grad, rtol=1e-4, atol=2e-6)


def test_control_corrections_stay_zero_while_auxiliary_parameters_train():
    torch.manual_seed(17)
    rows = [record(), record(True)]
    batch, targets = prepare_training_batch(rows, "cpu")
    model = BindingGraphModel(correction_enabled=False)
    initial = model.project.weight.detach().clone()
    traces = train_updates(model, batch, targets, rows, 2)
    assert len(traces) == 2
    assert not torch.equal(model.project.weight, initial)
    assert all(not p.requires_grad and torch.count_nonzero(p) == 0
               for n, p in model.named_parameters() if n.startswith(("purpose_delta.", "status_delta.")))
    output = model.forward_gold_batch(batch)
    assert torch.equal(output["purpose_logits"], batch["original_purpose_logits"])
    assert torch.equal(output["status_logits"], batch["original_status_logits"])


def test_missing_old_occurrence_stays_joint_failure_despite_correct_empty_action():
    row = record(True)
    summary = summarize([row], [{"id": row["id"], "spans": []}])["all"]
    assert summary["exact_actions"] == 1
    assert summary["missing_occurrences"] == 1
    assert summary["joint_success"] == 0


def test_oracle_ignores_absent_boundary_confidence_without_repairing_actual_proposals():
    row = record(True)
    row["gold_candidates"][0]["boundary_confidence"] = None
    row["proposals"] = []
    model = BindingGraphModel()
    oracle = score_record(model, row, oracle=True)
    actual = score_record(model, row)
    assert len(oracle["spans"]) == 1 and oracle["boundary_confidence_ignored"]
    assert actual["spans"] == [] and not actual["oracle_gold_anchors_and_candidates"]
