import pytest

from otp_specialist.evidence_control import balanced_status_pairs


def row(pair, intervention, status, value="12é", purpose="auth"):
    return ({"spans": [{"text": value, "purpose": purpose, "status": status,
                         "eligible": purpose == "auth" and status == "current"}]},
            {"pair_id": pair, "intervention": intervention})


def test_balanced_pairs_preserve_same_value_and_exclude_irrelevant_or_changed_values():
    examples = [row("coupon", "base", "old", purpose="coupon"),
                row("coupon", "status_flip", "current", purpose="coupon"),
                row("renamed", "base", "old", "111"), row("renamed", "status_flip", "current", "222"),
                row("valid", "base", "old"), row("valid", "status_flip", "current"),
                row("valid", "value_rename", "old", "different")]
    assert balanced_status_pairs(examples, pairs=1) == [4, 5]
    with pytest.raises(ValueError, match="Not enough"):
        balanced_status_pairs(examples, pairs=2)
