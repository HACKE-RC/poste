"""Verify fixed-source annotation provenance, without downloading or training."""

from copy import deepcopy
import hashlib
import json
from pathlib import Path

import pytest

from otp_specialist.public_email_data import (
    REVIEW_PATH, SOURCE_SHA256, adapt_source, build_dataset, encode_rows,
)
from otp_specialist.schema import validate_row


SOURCE = Path(__file__).resolve().parents[1] / "artifacts/public-data/email-intent/source-test.json"


@pytest.fixture
def review():
    return json.loads(REVIEW_PATH.read_text())


@pytest.fixture
def raw():
    if not SOURCE.exists():
        pytest.skip("public source is intentionally not tracked; retrieve pinned source to run integration checks")
    return SOURCE.read_bytes()


def test_ledger_covers_each_native_position_without_source_text(review):
    assert len(review["reviewed_rows"]) == 100
    assert [x["source_index"] for x in review["reviewed_rows"]] == list(range(100))
    assert len({x["input_sha256"] for x in review["reviewed_rows"]}) == 100
    assert review["annotation_provenance"]["prediction_blind"] is True
    assert review["grouping"]["groups"] == 1
    for row in review["reviewed_rows"]:
        assert set(row) == {"source_index", "input_sha256", "native_intent", "decision", "review_reason"}


def test_changed_source_cannot_inherit_negative_gold(review):
    with pytest.raises(ValueError, match="individually reviewed snapshot"):
        adapt_source(b'{"data":[{"input":"Enter 483920 to finish signing in."}]}', review)


def test_original_unicode_and_pinned_action_gold(raw, review):
    assert hashlib.sha256(raw).hexdigest() == SOURCE_SHA256
    native = json.loads(raw)["data"]
    rows = adapt_source(raw, review)
    assert len(rows) == 100
    assert hashlib.sha256(encode_rows(rows)).hexdigest() == review["gold_sha256"]
    assert len({row["id"] for row in rows}) == 100
    for row, original in zip(rows, native, strict=True):
        validate_row(row)
        assert row["text"] == row["body"] == original["input"]
        assert row["subject"] == row["html"] == ""
        assert all(not span["eligible"] for span in row["spans"])
    assert any(ord(character) > 127 for row in rows for character in row["text"])
    # A reset request without a value must remain a no-code example.
    assert rows[79]["spans"] == []
    assert sum(len(row["spans"]) for row in rows) == 54


@pytest.mark.parametrize("corruption", ["missing", "reordered", "changed_hash", "unreviewed"])
def test_incomplete_or_misaligned_review_is_rejected(raw, review, corruption):
    damaged = deepcopy(review)
    if corruption == "missing":
        damaged["reviewed_rows"].pop()
    elif corruption == "reordered":
        damaged["reviewed_rows"].reverse()
    elif corruption == "changed_hash":
        damaged["reviewed_rows"][79]["input_sha256"] = "0" * 64
    else:
        damaged["reviewed_rows"][79]["decision"] = "unreviewed"
    with pytest.raises(ValueError):
        adapt_source(raw, damaged)


def test_artifact_reproduction_and_overwrite_guard(raw, tmp_path):
    source = tmp_path / "source.json"
    source.write_bytes(raw)
    output = tmp_path / "adapted"
    first = build_dataset(source, output)
    assert first == build_dataset(source, output)
    assert first["rows"] == 100 and first["eligible_rows"] == 0
    assert hashlib.sha256((output / "test.jsonl").read_bytes()).hexdigest() == first["gold_sha256"]
    (output / "test.jsonl").write_text("a different prior artifact")
    with pytest.raises(ValueError, match="refusing to overwrite"):
        build_dataset(source, output)
