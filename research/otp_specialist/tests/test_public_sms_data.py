import pytest

from otp_specialist.public_sms_data import TEMPLATES, adapt_record, prepare


def test_external_delivery_and_classifier_labels_cannot_change_extraction_gold():
    record = {"sms_text": "Your verification code is 004219.", "label": "not valid", "status": "expired"}
    a = adapt_record(record, 0)
    record.update(label="valid", status="delivered")
    assert adapt_record(record, 0) == a
    assert a["spans"][0]["text"] == "004219"
    assert a["spans"][0]["eligible"]
    assert "annotation_scope:conventional_verification" in a["tags"]


def test_all_audited_patterns_preserve_values_and_expose_uncertainty():
    rows = [adapt_record({"sms_text": text.replace("<N>", "004219")}, index)
            for index, text in enumerate(TEMPLATES)]
    assert sum(row["spans"][0]["eligible"] for row in rows) == 5
    assert all(row["text"][row["spans"][0]["start"]:row["spans"][0]["end"]] == "004219" for row in rows)
    uncertain = [row for row in rows if "annotation_scope:purpose_uncertain" in row["tags"]]
    assert len(uncertain) == 1 and not uncertain[0]["spans"][0]["eligible"]


@pytest.mark.parametrize("text", ["Use 12 to verify your account.", "Use 004219 and 887766 to verify your account.", "New unknown template 004219."])
def test_new_source_patterns_require_new_annotation_review(text):
    with pytest.raises(ValueError, match="Unaudited"):
        adapt_record({"sms_text": text}, 0)


def test_changed_pinned_source_cannot_silently_change_gold(tmp_path):
    source = tmp_path / "source.csv"
    source.write_text("sms_text,label\nchanged,valid\n")
    with pytest.raises(ValueError, match="hash changed"):
        prepare(source, tmp_path / "test.jsonl")
    assert not (tmp_path / "test.jsonl").exists()
