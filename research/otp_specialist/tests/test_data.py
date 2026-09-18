"""Dataset invariants; synthetic examples are never an accuracy benchmark."""

from copy import deepcopy
import hashlib
import json
import os
from pathlib import Path
import sys

import pytest

from otp_specialist.data import CommandNormalizer, generate_dataset, normalize_view
from otp_specialist.scenes import FAMILIES, FORMATS, GENERATOR_VERSION, LEGACY_FAMILIES, NATURAL_FAMILIES, VARIANTS, iter_views, scene_views
from otp_specialist.schema import DatasetAudit, PURPOSES, SPLITS, STATUSES, ValidationError, audit_rows, read_jsonl, semantic_tags, validate_row


def fixture_normalizer(subject, body, html):
    """Test-only callback; deliberately makes no production HTML-parity claim."""
    return subject + "\n" + "\n".join(line for line in body.splitlines() if not line.lstrip().startswith(">"))


def sample_row():
    return normalize_view(next(scene_views(FAMILIES[0], 0, 17)), fixture_normalizer)


def test_schema_orders_and_manually_distinct_families():
    assert PURPOSES == ("auth", "reset", "transaction", "coupon", "reference", "other", "unresolved")
    assert STATUSES == ("current", "old", "example", "unresolved")
    assert GENERATOR_VERSION == "manual-scenes-v2"
    assert len(LEGACY_FAMILIES) == 64
    assert len(NATURAL_FAMILIES) >= 32
    assert {family.split for family in NATURAL_FAMILIES} == {"train"}
    assert len({family.body for family in FAMILIES}) == len(FAMILIES)
    assert {split: sum(family.split == split for family in LEGACY_FAMILIES) for split in SPLITS} == dict(train=32, dev=8, calibration=8, certification=8, test=8)
    assert all("{role}" not in family.body and "{action}" not in family.body for family in NATURAL_FAMILIES)


def test_family_cycles_through_formats_and_semantic_modes():
    stride = sum(family.split == "train" for family in FAMILIES)
    rows = [next(scene_views(FAMILIES[0], index * stride, 17)) for index in range(88)]
    assert {tag.removeprefix("format:") for row in rows for tag in row.tags if tag.startswith("format:")} == set(FORMATS)
    assert {row.slots[0].purpose for row in rows if row.slots} >= {"auth", "reset", "transaction", "other", "unresolved"}
    assert {tag for row in rows for tag in row.tags} >= {"scene_mode:no_code", "scene_mode:ambiguous", "scene_mode:multiple", "scene_mode:old_new", "scene_mode:mixed_intent", "scene_mode:example", "scene_mode:old_only"}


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
        if "scene_mode:no_code" in view.tags:
            assert not any(slot.purpose in {"auth", "reset", "transaction"} for slot in view.slots)
            assert "not yet issued" not in view.body
            assert "No code" not in view.body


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
    changed["tags"] = ["synthetic"] + semantic_tags(changed["spans"])
    with pytest.raises(ValidationError, match="conflicting labels"):
        audit_rows([row, changed])


def test_normalization_loss_or_duplicate_value_fails_loudly():
    view = next(scene_views(FAMILIES[0], 0, 17))
    with pytest.raises(ValidationError, match="must occur exactly"):
        normalize_view(view, lambda subject, body, html: subject)
    with pytest.raises(ValidationError, match="must occur exactly"):
        normalize_view(view, lambda subject, body, html: body + body)


def test_dataset_is_deterministic_audited_and_hashed(tmp_path):
    counts = dict(train=136, dev=16, calibration=16, certification=16, test=16)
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
        rows = [normalize_view(view, normalize) for view in iter_views(dict(train=136, dev=16, calibration=16, certification=16, test=16), 17)]
    assert len(rows) == 800
    assert audit_rows(rows)["cross_split_exact_masked_skeleton_leaks"] == 0
    assert any(any(ord(character) > 127 for character in span["text"]) for row in rows for span in row["spans"])
    assert sum(bool(row["html"]) for row in rows) == 200


def test_final_slice_tags_follow_role_flip_not_original_mode():
    rows = [normalize_view(view, fixture_normalizer) for view in scene_views(LEGACY_FAMILIES[4], 4, 17)]
    base, flipped = rows[0], rows[2]
    assert "multiple" in base["tags"]
    assert "scene_mode:multiple" in flipped["tags"]
    assert "multiple" not in flipped["tags"]
    assert "no_code" in flipped["tags"]
    stale = deepcopy(flipped)
    stale["tags"].append("multiple")
    with pytest.raises(ValidationError, match="slice tags"):
        validate_row(stale)


def test_unknown_intent_and_unknown_time_are_distinct_labels():
    ambiguous = next(scene_views(LEGACY_FAMILIES[7], 7, 17))
    assert ambiguous.slots[0].purpose == "unresolved"
    assert ambiguous.slots[0].status == "current"
    natural_unknown = next(scene_views(NATURAL_FAMILIES[27], 59, 17))
    assert natural_unknown.slots[0].purpose == "unresolved"
    assert natural_unknown.slots[0].status == "current"
    delayed = next(scene_views(NATURAL_FAMILIES[28], 60, 17))
    assert delayed.slots[0].purpose == "auth"
    assert delayed.slots[0].status == "unresolved"


def test_repeated_values_are_distinct_occurrences_of_one_eligible_code():
    views = list(scene_views(NATURAL_FAMILIES[19], 51, 17))
    base = normalize_view(views[0], fixture_normalizer)
    assert len(base["spans"]) == 2
    assert base["spans"][0]["start"] != base["spans"][1]["start"]
    assert len({span["text"] for span in base["spans"] if span["eligible"]}) == 1
    assert {"single", "repeated_eligible_value", "repeated_value"} <= set(base["tags"])
    substituted = normalize_view(views[1], fixture_normalizer)
    assert len(substituted["spans"]) == 2
    assert substituted["spans"][0]["text"] == substituted["spans"][1]["text"]
    assert base["spans"][0]["text"] != substituted["spans"][0]["text"]
    with pytest.raises(ValidationError, match="exactly 2"):
        normalize_view(views[0], lambda subject, body, html: subject + "\n" + body.replace(views[0].slots[0].value, "removed", 1))


def test_semantic_body_variants_include_distant_evidence_and_long_footer():
    distant = next(scene_views(NATURAL_FAMILIES[22], 54, 17))
    footer = next(scene_views(NATURAL_FAMILIES[35], 67, 17))
    assert len(distant.body) > 800
    assert distant.body.index(distant.slots[0].value) > 700
    assert len(footer.body) > 800
    assert footer.body.index(footer.slots[0].value) < 100


def test_excluded_source_values_must_be_removed_by_supplied_normalizer():
    quote = next(scene_views(NATURAL_FAMILIES[33], 65, 17))
    assert quote.excluded_values
    with pytest.raises(ValidationError, match="excluded hidden/quoted/link"):
        normalize_view(quote, lambda subject, body, html: subject + "\n" + body)
    actual = Path(os.environ.get("POSTE_OTP_NORMALIZER", Path(__file__).parents[1] / "artifacts" / "otp-normalize"))
    if not actual.is_file():
        pytest.skip("production normalizer unavailable")
    with CommandNormalizer([str(actual)]) as normalize:
        for family in NATURAL_FAMILIES[32:35]:
            for view in scene_views(family, 32 + int(family.id.rsplit("_", 1)[1]) - 1, 17):
                row = normalize_view(view, normalize)
                assert all(value not in row["text"] for value in view.excluded_values)
                assert row["spans"]
