"""Pure fixed-gate and paired-accounting checks; no model calls."""
import pytest
from otp_specialist.relational_transfer_train import gate_results, paired_differences


def test_paired_denominator_includes_all_ids():
    a = [{"id": "x", "exact_action": True}, {"id": "y", "exact_action": False}]
    b = [{"id": "y", "exact_action": True}, {"id": "x", "exact_action": False}]
    assert paired_differences(a, b) == {"attempted": 2, "wins": 1, "losses": 1}
    with pytest.raises(ValueError):
        paired_differences(a, b[:1])


def test_declared_data_and_architecture_gates_are_distinct():
    def arm(values, original, dev):
        return {"evaluation": {name: {"actual": {"exact_actions": n, "errors": 0}, "oracle": {"errors": 0}}
                               for name, n in (("values_only", values), ("original", original), ("dev", dev))}}
    rows = {"raw_fixed": arm(65, 128, 15), "raw_fresh": arm(90, 128, 22),
            "semantic_fixed": arm(80, 128, 20), "semantic_fresh": arm(91, 126, 20)}
    result = gate_results(rows)
    assert result["data"]["raw"]["passed"]
    assert not result["data"]["semantic"]["passed"]  # Gain11, not16.
    assert result["architecture"]["passed"]
    rows["semantic_fresh"]["evaluation"]["dev"]["actual"]["exact_actions"] = 19
    assert not gate_results(rows)["architecture"]["passed"]
