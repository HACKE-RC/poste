"""Frozen manifest and source checks for separately authored development mail.

This is synthetic development data for choosing future candidates, not a final
test or a risk certificate. The author also worked on training data. Two
messages share each family, and twelve long messages share a general appendix;
neither rows nor families are claimed to be statistically independent. No
locked challenge examples were consulted. No four-view expansion was used.

The fixture was normalized by cmd/otp-normalize. The executable digest records
the authoring run, while the optional live check below detects normalization
drift without requiring a platform-specific binary in version control.
"""

from collections import Counter
import hashlib
import os
from pathlib import Path

import pytest

from otp_specialist.data import CommandNormalizer
from otp_specialist.schema import audit_rows, read_jsonl


PROJECT = Path(__file__).resolve().parents[1]
FIXTURE = PROJECT / "fixtures" / "natural_development.jsonl"
MANIFEST = {
    "fixture_version": "natural-development-v1",
    "sha256": "47e3d4feca2753957dcc5b5ef15122c54c64eb633b74a9f477fdd1537cb63616",
    "bytes": 238824,
    "rows": 120,
    "source_scenes": 120,
    "families": 60,
    "action_counts": {"copy": 55, "picker": 17, "none": 48},
    "span_purposes": {"auth": 63, "reset": 31, "transaction": 33,
                      "reference": 20, "coupon": 12, "other": 8, "unresolved": 2},
    "span_statuses": {"current": 139, "old": 11, "example": 4, "unresolved": 15},
    "temporal_unclear_messages": 13,
    "long_messages": 12,
    "html_messages": 4,
    "normalizer_executable_sha256": "3c165c764b4ae4f3e04857e4c9c5b16039631d17c6c5935c404b56947a0f793e",
    "authoring_token_audit": {
        "saved_scratch192_full_v1": {"max_tokens": 2495, "multiwindow_messages": 12,
                                     "windows_per_long_message": 6},
        "saved_ettin17m_canary": {"max_tokens": 1066, "multiwindow_messages": 12,
                                 "windows_per_long_message": 3},
        "window_tokens": 512,
        "overlap_tokens": 64,
        "exact_masked_skeleton_matches_in_v2_train_dev": 0,
        "semantic_near_duplicate_audit": "not performed",
    },
}


def _rows():
    return list(read_jsonl(FIXTURE))


def _action(row):
    values = {span["text"] for span in row["spans"] if span["eligible"]}
    return "none" if not values else "copy" if len(values) == 1 else "picker"


def test_frozen_development_manifest_and_exact_source_annotations():
    raw = FIXTURE.read_bytes()
    assert len(raw) == MANIFEST["bytes"]
    assert hashlib.sha256(raw).hexdigest() == MANIFEST["sha256"]
    rows = _rows()  # Strict schema, eligibility, Unicode spans and slice tags.
    report = audit_rows(rows)
    assert report["rows"] == {"dev": MANIFEST["rows"]}
    assert report["source_scenes"] == {"dev": MANIFEST["source_scenes"]}
    assert report["families"] == {"dev": MANIFEST["families"]}
    assert report["variants"] == {"authored": 120}
    assert report["span_purposes"] == MANIFEST["span_purposes"]
    assert report["span_statuses"] == MANIFEST["span_statuses"]
    assert Counter(row["family"] for row in rows) == {
        f"natural_dev_{index:02d}": 2 for index in range(1, 61)
    }
    assert len({row["text"] for row in rows}) == 120
    assert all({"development_only", "shared_author", "correlated_family_pair"}
               <= set(row["tags"]) for row in rows)


def test_action_and_ambiguity_coverage_counts_distinct_values():
    rows = _rows()
    assert Counter(map(_action, rows)) == MANIFEST["action_counts"]
    assert sum(any(span["status"] == "unresolved" for span in row["spans"])
               for row in rows) == MANIFEST["temporal_unclear_messages"]
    by_id = {row["id"]: row for row in rows}
    # Repeating one value in two places still asks for one clipboard action.
    repeated = by_id["natural-dev-v1-081"]
    assert [span["text"] for span in repeated["spans"]] == ["570924", "570924"]
    assert _action(repeated) == "copy"
    # A repeated value and a second distinct challenge require a picker.
    assert _action(by_id["natural-dev-v1-091"]) == "picker"
    # Uncertain intent is separate from explicit temporal uncertainty.
    assert [(span["purpose"], span["status"]) for span in
            by_id["natural-dev-v1-113"]["spans"]] == [("unresolved", "current")]
    # An uncertain historical record does not invalidate another confirmed one.
    assert {span["text"] for span in by_id["natural-dev-v1-065"]["spans"]
            if span["eligible"]} == {"130649"}


def test_long_examples_preserve_distant_evidence_and_subject_values():
    rows = _rows()
    long_rows = [row for row in rows if "long_message" in row["tags"]]
    assert len(long_rows) == MANIFEST["long_messages"]
    assert all(len(row["text"]) > 5500 for row in long_rows)
    by_id = {row["id"]: row for row in rows}
    adjacent = by_id["natural-dev-v1-109"]
    assert adjacent["spans"][0]["start"] > 5500
    assert "identity challenge" in adjacent["text"][adjacent["spans"][0]["end"]:]
    revoked = by_id["natural-dev-v1-117"]
    assert revoked["text"].index("has been revoked") - revoked["spans"][0]["end"] > 5500
    assert revoked["spans"][0]["status"] == "old"
    # These labels use the whole message, even when an individual window lacks
    # the deciding evidence. Do not relabel cropped windows with these targets.
    subject_only = by_id["natural-dev-v1-119"]
    assert subject_only["spans"][0]["text"] in subject_only["subject"]
    assert subject_only["spans"][0]["text"] not in subject_only["body"]


def test_fixture_matches_production_normalization_when_available():
    command = os.environ.get("OTP_NORMALIZER")
    if command is None:
        executable = PROJECT / "artifacts" / "otp-normalize"
        if not executable.is_file():
            pytest.skip("build cmd/otp-normalize or set OTP_NORMALIZER for production parity")
        command = [str(executable)]
    rows = _rows()
    with CommandNormalizer(command) as normalize:
        for row in rows:
            assert normalize(row["subject"], row["body"], row["html"]) == row["text"], row["id"]
    assert sum(bool(row["html"]) for row in rows) == MANIFEST["html_messages"]
    for row in rows:
        if not row["html"]:
            continue
        assert "<span>" in row["html"]  # Actual split inline nodes were used.
        assert all(value not in row["text"] for value in ("991337", "882446", "773559", "664881"))
