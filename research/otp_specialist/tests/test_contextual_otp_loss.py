import copy

import pytest
import torch

from otp_specialist.contextual_otp_data import generate_context_corpus
from otp_specialist.contextual_otp_loss import relation_alignment, relation_invariance_loss
from otp_specialist.joint_graph_data import make_graph_targets
from otp_specialist.pretrained import EttinTokenizer


@pytest.fixture(scope="module")
def case():
    rows = generate_context_corpus(1, seed=211)["rows"]
    batch = EttinTokenizer.from_pretrained().encode_batch([row["text"] for row in rows])
    targets = make_graph_targets(rows, batch)
    return rows, targets


def test_alignment_preserves_gold_edges_and_separates_states(case):
    rows, targets = case
    alignment = relation_alignment(rows, targets)
    assert len(alignment["pairs"]) == 8
    assert alignment["score_count"] > 0
    labels = targets["endpoint_targets"]
    assert torch.equal(labels[tuple(alignment["left"])], labels[tuple(alignment["right"])])
    assert set(labels[tuple(alignment["left"])].tolist()) == {0., 1.}
    values = (labels * 2 - 1).requires_grad_()
    assert relation_invariance_loss({"endpoint_logits": values}, alignment) == 0
    mutated = copy.deepcopy(rows)
    changed = next(row for row in mutated if row["role_condition"] == "role_0")
    changed["semantic_state"] = "counterfactual" if changed["semantic_state"] == "base" else "base"
    with pytest.raises(ValueError, match="semantic state"):
        relation_alignment(mutated, targets)


def test_consistency_gradient_updates_both_contexts_only_selected_scores(case):
    rows, targets = case
    alignment = relation_alignment(rows, targets)
    values = torch.zeros_like(targets["endpoint_targets"], requires_grad=True)
    with torch.no_grad():
        values[tuple(alignment["left"])] = 2
    loss = relation_invariance_loss({"endpoint_logits": values}, alignment)
    assert loss.item() == pytest.approx(1.5)
    loss.backward()
    assert (values.grad[tuple(alignment["left"])] > 0).all()
    assert (values.grad[tuple(alignment["right"])] < 0).all()
    assert not values.grad[:, 1:].any()
    prose = [i for i, row in enumerate(rows) if row["role_condition"] == "prose_only"]
    assert not values.grad[prose].any()


def test_changed_targets_are_not_mislabelled_as_invariant(case):
    rows, targets = case
    changed = copy.deepcopy(targets)
    index = next(i for i, row in enumerate(rows) if row["role_condition"] == "role_0")
    changed["graph_records"][index]["edges"].pop()
    with pytest.raises(ValueError, match="supervised relation"):
        relation_alignment(rows, changed)
