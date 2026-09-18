"""Dataset invariants; synthetic examples are never an accuracy benchmark."""

from copy import deepcopy
import hashlib
import json
import os
from pathlib import Path
import sys

import pytest

from otp_specialist.data import CommandNormalizer, generate_dataset, normalize_view
from otp_specialist.scenes import FAMILIES, FORMATS, VARIANTS, iter_views, scene_views
from otp_specialist.schema import DatasetAudit, PURPOSES, SPLITS, STATUSES, ValidationError, audit_rows, read_jsonl, validate_row


def fixture_normalizer(subject, body, html):
    """Test-only callback; deliberately makes no production HTML-parity claim."""
    return subject + "\n" + body


def sample_row():
    return normalize_view(next(scene_views(FAMILIES[0], 0, 17)), fixture_normalizer)


def test_schema_orders_and_manually_distinct_families():
    assert PURPOSES == ("auth", "reset", "transaction", "coupon", "reference", "other", "unresolved")
    assert STATUSES == ("current", "old", "example", "unresolved")
    assert len(FAMILIES) == 64
    assert len({family.body for family in FAMILIES}) == 64
    assert {split: sum(family.split == split for family in FAMILIES) for split in SPLITS} == dict(train=32, dev=8, calibration=8, certification=8, test=8)


def test_family_cycles_through_formats_and_semantic_modes():
    rows = [next(scene_views(FAMILIES[0], index * 32, 17)) for index in range(88)]
    assert {tag.removeprefix("format:") for row in rows for tag in row.tags if tag.startswith("format:")} == set(FORMATS)
    assert {row.slots[0].purpose for row in rows if row.slots} >= {"auth", "reset", "transaction", "other", "unresolved"}
    assert {tag for row in rows for tag in row.tags} >= {"no_code", "ambiguous", "multiple", "old_new", "mixed_intent", "example", "old_only"}


def test_value_changes_preserve_labels_and_role_changes_preserve_values():
    views = {view.variant: view for view in scene_views(FAMILIES[0], 0, 17)}
    assert tuple(views) == VARIANTS
    base = normalize_view(views["base"], fixture_normalizer)
    values = normalize_view(views["value_substitution"], fixture_normalizer)
    roles = normalize_view(views["role_flip"], fixture_normalizer)
    assert [(span["purpose"], span["status"], span["eligible"]) for span in base["spans"]] == [(span["purpose"], span["status"], span["eligible"]) for span in values["spans"]]
    assert all(left["text"] != right["text"] for left, right in zip(base["spans"], values["spans"], strict=True))
    assert [span["text"] for span in base["spans"]] == [span["text"] for span in roles["spans"]]
    assert [span["purpose"] for span in base["spans"]] != [span["purpose"] for span in roles["spans"]]
    assert {view.scene_id for view in views.values()} == {base["scene_id"]}


def test_no_code_role_variant_does_not_contradict_absence_statement():
    for view in iter_views({"train": 64}, 17):
        if "no_code" in view.tags:
            assert not any(slot.purpose in {"auth", "reset", "transaction"} for slot in view.slots)


def test_unicode_offsets_are_characters_not_utf8_bytes():
    row = sample_row()
    old = row["spans"][0]["text"]
    new = "٠٠٧４２９"
    position = row["text"].index(old)
    row["text"] = "🙂 " + row["text"].replace(old, new)
    for span in row["spans"]:
        span["start"] += 2
        span["end"] += 2
    row["spans"][0]["text"] = new
    assert row["spans"][0]["start"] == position + 2
    validate_row(row)
    bad = deepcopy(row)
    bad["spans"][0]["start"] = len(row["text"][:position + 2].encode())
    with pytest.raises(ValidationError):
        validate_row(bad)


@pytest.mark.parametrize("mutation", [
    lambda row: row["spans"][0].update(eligible=False),
    lambda row: row["spans"][0].update(start=True),
    lambda row: row["spans"][0].update(end=100000),
    lambda row: row["spans"][0].update(text="wrong"),
    lambda row: row["spans"].append(deepcopy(row["spans"][0])),
    lambda row: row.update(split="validation"),
    lambda row: row.update(extra_field="typo"),
])
def test_invalid_labels_and_offsets_are_rejected(mutation):
    row = sample_row()
    mutation(row)
    with pytest.raises(ValidationError):
        validate_row(row)


def test_family_and_scene_leakage_is_rejected():
    row = sample_row()
    for same_family in (True, False):
        changed = deepcopy(row)
        changed.update(id="changed", split="test")
        if not same_family:
            changed["family"] = "other_family"
        audit = DatasetAudit()
        audit.add(row)
        with pytest.raises(ValidationError, match="crosses"):
            audit.add(changed)


def test_masked_value_duplicate_cannot_cross_splits():
    views = list(scene_views(FAMILIES[0], 0, 17))
    row = normalize_view(views[0], fixture_normalizer)
    changed = normalize_view(views[1], fixture_normalizer)
    changed.update(id="changed", scene_id="other_scene", family="other_family", split="test")
    with pytest.raises(ValidationError, match="skeleton crosses"):
        audit_rows([row, changed])


def test_identical_text_cannot_have_conflicting_semantics():
    row = sample_row()
    changed = deepcopy(row)
    changed.update(id="changed", scene_id="other_scene")
    changed["spans"][0].update(purpose="coupon", eligible=False)
    with pytest.raises(ValidationError, match="conflicting labels"):
        audit_rows([row, changed])


def test_normalization_loss_or_duplicate_value_fails_loudly():
    view = next(scene_views(FAMILIES[0], 0, 17))
    with pytest.raises(ValidationError, match="exactly once"):
        normalize_view(view, lambda subject, body, html: subject)
    with pytest.raises(ValidationError, match="exactly once"):
        normalize_view(view, lambda subject, body, html: body + body)


def test_dataset_is_deterministic_audited_and_hashed(tmp_path):
    counts = dict(train=64, dev=16, calibration=16, certification=16, test=16)
    left = generate_dataset(tmp_path / "left", normalize=fixture_normalizer, seed=17, split_scene_counts=counts)
    right = generate_dataset(tmp_path / "right", normalize=fixture_normalizer, seed=17, split_scene_counts=counts)
    assert left == right
    assert left["audit"]["source_scenes"] == counts
    assert left["audit"]["rows"] == {split: count * 4 for split, count in counts.items()}
    rows = []
    for split in SPLITS:
        path = tmp_path / "left" / f"{split}.jsonl"
        assert hashlib.sha256(path.read_bytes()).hexdigest() == left["files"][split]["sha256"]
        assert path.read_bytes() == (tmp_path / "right" / f"{split}.jsonl").read_bytes()
        rows.extend(read_jsonl(path))
    assert audit_rows(rows) == left["audit"]
    assert left["normalizer"]["equivalence_claim"] == "none"
    with pytest.raises(FileExistsError):
        generate_dataset(tmp_path / "left", normalize=fixture_normalizer)


def test_failure_does_not_leave_a_partial_dataset(tmp_path):
    with pytest.raises(ValidationError):
        generate_dataset(tmp_path / "failed", normalize=lambda *args: "lost all content", train_scenes=1)
    assert list(tmp_path.iterdir()) == []


def test_jsonl_reports_bad_record_line_number(tmp_path):
    path = tmp_path / "broken.jsonl"
    path.write_text(json.dumps(sample_row()) + "\n{}\n")
    with pytest.raises(ValidationError, match=r"broken.jsonl:2"):
        list(read_jsonl(path))


def test_normalizer_process_is_persistent_and_checks_protocol():
    script = "import json,os,sys\nfor line in sys.stdin:\n x=json.loads(line); print(json.dumps({'text':str(os.getpid())+' '+x['subject']}),flush=True)"
    with CommandNormalizer([sys.executable, "-u", "-c", script]) as normalize:
        first = normalize("first", "", "")
        second = normalize("second", "", "")
        assert first.split()[0] == second.split()[0]
        assert first.endswith("first") and second.endswith("second")
    script = "import sys\nfor line in sys.stdin: print('not-json',flush=True)"
    with CommandNormalizer([sys.executable, "-u", "-c", script]) as normalize:
        with pytest.raises(RuntimeError, match="invalid JSON"):
            normalize("subject", "body", "")


def test_real_go_normalizer_preserves_annotated_html_and_unicode():
    executable = Path(os.environ.get("POSTE_OTP_NORMALIZER", Path(__file__).parents[1] / "artifacts" / "otp-normalize"))
    if not executable.is_file():
        pytest.skip("build cmd/otp-normalize or set POSTE_OTP_NORMALIZER for production-normalizer integration")
    with CommandNormalizer([str(executable)]) as normalize:
        rows = [normalize_view(view, normalize) for view in iter_views(dict(train=64, dev=16, calibration=16, certification=16, test=16), 17)]
    assert len(rows) == 512
    assert audit_rows(rows)["cross_split_exact_masked_skeleton_leaks"] == 0
    assert any(any(ord(character) > 127 for character in span["text"]) for row in rows for span in row["spans"])
    assert sum(bool(row["html"]) for row in rows) == 128
