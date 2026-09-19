"""Pure counting seams, with no model inference or training."""

import pytest

from otp_specialist.relational_pretrain_transfer_probe import same_actions, summarize_oracle


def test_serialized_source_intervals_compare_by_coordinates():
    archived = [{"id": "a", "accepted_intervals": [[3, 7], [9, 12]], "error": None}]
    live = [{"id": "a", "accepted_intervals": [(9, 12), (3, 7)], "error": None}]
    assert same_actions(archived, live)
    live[0]["accepted_intervals"] = [(3, 8), (9, 12)]
    assert not same_actions(archived, live)
    with pytest.raises(ValueError, match="IDs"):
        same_actions(archived, [])


def test_oracle_failures_remain_in_attempted_denominator():
    valid = {"error": None, "candidates": 2, "purpose_correct": 1, "status_correct": 2,
             "events": 1, "exact_event_targets": 0, "link_entries": 3, "link_correct": 2,
             "positive_links": 1, "positive_links_recalled": 0, "source_tokens": 12}
    result = summarize_oracle([valid, {"id": "failed", "error": "RuntimeError"}])
    assert result["attempted"] == 2 and result["scored"] == 1 and result["errors"] == 1
    assert result["candidates"] == 2 and result["positive_links_recalled"] == 0
