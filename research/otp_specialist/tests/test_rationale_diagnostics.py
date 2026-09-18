import torch

from otp_specialist.rationale_diagnostics import reference_observations, summarize_references


def test_reference_report_separates_currentness_and_competing_decision_mass():
    a = {"start": 0, "end": 1, "text": "A", "purpose": "auth", "status": "current", "eligible": True}
    b = {"start": 1, "end": 2, "text": "B", "purpose": "auth", "status": "old", "eligible": False}
    row = {"id": "example", "spans": [a, b]}
    note = lambda start: {"start": start, "end": start + 1}
    sidecar = {"evidence": [{**a, "support": [note(0), note(2)], "contradiction": [], "uncertainty": []},
                            {**b, "support": [note(1)], "contradiction": [note(3)], "uncertainty": []}]}
    cache = {"candidates": [a, b], "token_bounds": torch.tensor([[[0, 1], [1, 2], [2, 3], [3, 4]]]),
             "token_mask": torch.ones(1, 4, dtype=torch.bool),
             "same_window": torch.zeros(2, 1, 4, dtype=torch.bool)}
    probabilities = torch.tensor([[[[.5, .1, .3, .1]], [[.1, .1, .1, .7]], [[.25, .25, .25, .25]]],
                                  [[[.1, .5, .1, .3]], [[.1, .1, .1, .7]], [[.25, .25, .25, .25]]]])
    observed = reference_observations(cache, row, sidecar, probabilities.log())
    assert [r["kind"] for r in observed[0]["references"]] == ["issuance", "currentness"]
    assert abs(observed[0]["references"][0]["mass"] - .5) < 1e-6
    assert abs(observed[0]["references"][1]["mass"] - .3) < 1e-6
    assert abs(observed[0]["other_decision_mass_by_slot"]["contradiction"] - .7) < 1e-6
    summary = summarize_references(observed)
    assert summary["currentness"]["references_or_candidate_slots"] == 1
    assert summary["locally_unreachable_currentness"]["references_or_candidate_slots"] == 1
    assert summary["eligible_other_candidate_decision_support"]["references_or_candidate_slots"] == 1
    # Repeated occurrences of the same literal cannot be labeled as evidence
    # about a competing distinct-valued candidate merely due to their offsets.
    b["text"] = "A"
    observed = reference_observations(cache, row, sidecar, probabilities.log())
    assert all(not candidate["other_decision_mass_by_slot"] for candidate in observed)
