import pytest

from otp_specialist.relational_clause_bank import judge_items, plans, validate_template


def test_templates_cannot_change_slots_or_add_values():
    assert validate_template("The code for {name} was revoked.", "event")
    for text in ("{name} has code 123456.", "For {name} and {name}, use it.",
                 "Use {value} for {name}.", "Use {name!r}."):
        with pytest.raises(ValueError):
            validate_template(text, "event")


def test_judge_cannot_read_labels_from_ids():
    entries = [{"id": "contains_current_label", "kind": "event", "status": "current",
                "template": "The code for {name} remains usable."}]
    inputs, expected, mapping = judge_items(entries)
    assert len(inputs) == len(expected) == 2
    assert all(len(item["id"]) == 20 and "current" not in item["id"] for item in inputs)
    assert set(mapping[entries[0]["id"]]) == set(expected)
    assert {tuple(item["requests"]) for item in expected.values()} == {("Amber",), ("Amber", "Birch")}


def test_bounded_bank_includes_all_purpose_substitutions():
    assert len(plans()) == 6
    entry = {"id": "issuer", "kind": "issuance", "template": "For {name}, use {value} to {action}."}
    inputs, expected, _ = judge_items([entry])
    assert len(inputs) == 5
    assert {item["purpose"] for item in expected.values()} == {"auth", "reset", "transaction", "coupon", "reference"}
