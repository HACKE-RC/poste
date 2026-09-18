import copy

import pytest
import torch
from torch import nn
from torch.nn import functional as F

from otp_specialist.entity_binding_forward import forward_aligned_quartet
from otp_specialist.entity_binding_loss import paired_response_loss
from otp_specialist.entity_binding_train import (actual_metrics, capacity_gate, eligibility,
                                                 objective, pair_metrics, tensors, validate_cached_quartets)
from otp_specialist.entity_binding_cache import align_records, load_admission
from otp_specialist.schema import PURPOSES, STATUSES
from tests.test_entity_binding_cache import collection_fixture


class TinyHead(nn.Module):
    def __init__(self):
        super().__init__()
        self.span_hidden = nn.Sequential(nn.Linear(256, 64), nn.GELU())
        self.purpose = nn.Linear(64, 7)
        self.status = nn.Linear(64, 4)
        self.dropout = .1


def quartet(mode):
    p = [[0, 0], [0, 0]]
    s = [[0, 1], [1, 0]]
    if mode == "purpose_argument_swap":
        p, s = [[0, 3], [3, 0]], [[0, 0], [0, 0]]
    elif mode == "unrelated_status_change":
        p, s = [[0, 3, 4], [0, 3, 4]], [[0, 0, 1], [0, 1, 0]]
    keys = [f"entity_{i + 1}" for i in range(len(p[0]))]
    records, ids = [], []
    for view in range(4):
        identifier = f"{mode}-{view}"; ids.append(identifier)
        roles, states = p[view % 2], s[view % 2]
        values = [f"{'A' if view < 2 else 'Z'}{i}" for i in range(len(keys))]
        records.append({"id": identifier, "features": torch.randn(len(keys), 256), "candidate_keys": keys,
                        "purpose": torch.tensor(roles), "status": torch.tensor(states),
                        "source_spans": {key: {"start": i * 3, "end": i * 3 + 2, "text": values[i],
                            "purpose": PURPOSES[roles[i]], "status": STATUSES[states[i]],
                            "eligible": roles[i] in (0, 1, 2) and states[i] == 0} for i, key in enumerate(keys)}})
    return {"id": mode, "mode": mode, "candidate_keys": keys, "view_ids": ids, "records": records}


def perfect_oracle(quartets):
    result = {}
    for q in quartets:
        for row in q["records"]:
            expected = eligibility(row["purpose"], row["status"]).tolist()
            result[row["id"]] = {"accepted": expected[:], "gold_eligible": expected[:], "candidate_keys": q["candidate_keys"]}
    return result


def test_objective_matches_document_then_quartet_reductions_and_backpropagates():
    torch.set_num_threads(1); torch.manual_seed(17)
    head = TinyHead().eval()
    qs = [quartet(mode) for mode in ("status_referent_swap", "unrelated_status_change")]
    loss, details = objective(head, qs)
    documents, pairs = [], []
    for q in qs:
        features, purpose, status = tensors(q)
        p, s = forward_aligned_quartet(head, features)
        for view in range(4):
            documents.append(F.cross_entropy(p[view], purpose[view]) + .25 * F.cross_entropy(s[view], status[view]))
        pairs.append(paired_response_loss(p, s, purpose, status)["loss"])
    torch.testing.assert_close(loss, torch.stack(documents).mean() + .1 * torch.stack(pairs).mean())
    assert details["pair_comparison_counts"]["changed"] == 4
    loss.backward()
    assert all(p.grad is not None and bool(torch.isfinite(p.grad).all()) for p in head.parameters())
    assert sum(float(p.grad.abs().sum()) for p in head.parameters()) > 0
    with pytest.raises(ValueError, match="disable dropout"):
        objective(head.train(), qs)


def test_stability_is_reported_with_correctness_not_as_correctness():
    qs = [quartet(mode) for mode in ("status_referent_swap", "purpose_argument_swap", "unrelated_status_change")]
    decisions = perfect_oracle(qs)
    for identifier in qs[-1]["view_ids"]:
        decisions[identifier]["accepted"][0] = False
    result = pair_metrics(qs, decisions)
    assert result["changing_pair_accuracy"] == 1
    assert result["unnecessary_security_change_rate"] == 0
    assert result["unrelated_security_both_correct_rate"] == 0
    artificial_actual = {"pairs": result, "evaluation": {"summary": {"failure_messages": 0, "proposal_recall": 1.}}}
    assert not capacity_gate({"joint_purpose_status_accuracy": 1.}, result, artificial_actual)["passed"]
    with pytest.raises(ValueError, match="denominators"):
        pair_metrics(qs[:1], decisions)


def test_actual_proposal_miss_or_extra_blocks_gate_despite_perfect_oracle():
    qs = [quartet(mode) for mode in ("status_referent_swap", "purpose_argument_swap", "unrelated_status_change")]
    decisions = perfect_oracle(qs)
    oracle = {"joint_purpose_status_accuracy": 1., "per_view": decisions}
    rows, predictions = [], []
    for q in qs:
        for record in q["records"]:
            spans = list(record["source_spans"].values())
            text = " ".join(span["text"] for span in spans) + " XX"
            rows.append({"id": record["id"], "text": text, "spans": spans})
            predicted = [{**span, "score": 1.} for span in spans if span["eligible"]]
            predictions.append({"id": record["id"], "spans": predicted, "proposals": predicted})
    baseline = actual_metrics(rows, qs, predictions, oracle)
    oracle_pairs = pair_metrics(qs, decisions)
    assert capacity_gate(oracle, oracle_pairs, baseline)["passed"]
    with pytest.raises(ValueError, match="every attempted"):
        actual_metrics(rows, qs, predictions[:-1], oracle)
    # One whole pair now fails even though all oracle-candidate logits remain correct.
    predictions[0]["spans"] = []
    failed = actual_metrics(rows, qs, predictions, oracle)
    assert failed["pairs"]["changing_pair_accuracy"] == .75
    assert not capacity_gate(oracle, oracle_pairs, failed)["passed"]
    predictions[0]["spans"] = copy.deepcopy(predictions[0]["proposals"])
    start = rows[0]["text"].index("XX")
    predictions[0]["spans"].append({"start": start, "end": start + 2, "text": "XX", "score": 1.})
    extras = actual_metrics(rows, qs, predictions, oracle)
    assert extras["unannotated_accepted_values"] == 1
    assert not capacity_gate(oracle, oracle_pairs, extras)["passed"]


def test_incorrect_purpose_status_cannot_be_hidden_by_right_eligible_decisions():
    oracle = {"joint_purpose_status_accuracy": .94}
    pairs = {"changing_pair_accuracy": 1.}
    actual = {"pairs": {"changing_pair_accuracy": 1., "unnecessary_security_change_rate": 0.,
                         "unrelated_security_both_correct_rate": 1.},
              "evaluation": {"summary": {"failure_messages": 0, "proposal_recall": 1.}}}
    assert not capacity_gate(oracle, pairs, actual)["passed"]


def test_cached_targets_and_keys_are_rechecked_against_reviewed_source(tmp_path):
    path, _, _ = collection_fixture(tmp_path)
    reviewed = load_admission(path)["quartets"]
    captures = []
    for q in reviewed:
        for row in q["rows"]:
            captures.append({"id": row["id"], "features": torch.zeros(len(row["spans"]), 256),
                             "purpose": torch.tensor([PURPOSES.index(s["purpose"]) for s in row["spans"]]),
                             "status": torch.tensor([STATUSES.index(s["status"]) for s in row["spans"]])})
    cached = align_records(reviewed, captures)
    validate_cached_quartets(cached, reviewed)
    cached[0]["records"][1]["candidate_keys"] = list(reversed(cached[0]["candidate_keys"]))
    with pytest.raises(ValueError, match="stable keys"):
        validate_cached_quartets(cached, reviewed)
    cached = align_records(reviewed, captures)
    cached[0]["records"][0]["status"][0] = (cached[0]["records"][0]["status"][0] + 1) % 4
    with pytest.raises(ValueError, match="targets"):
        validate_cached_quartets(cached, reviewed)
