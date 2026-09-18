"""Evidence alignment and interventions must follow latent full-message truth."""

from dataclasses import replace
import json
from pathlib import Path

import pytest

from otp_specialist.data import CommandNormalizer
from otp_specialist.evidence_scenes import (
    DEV_FAMILIES, TRAIN_FAMILIES, STATES, VIEWS, add_filler, latent_scene,
    rename_value, render_scene, validate_evidence,
)
from otp_specialist.tokenization import ByteBPETokenizer


def plaintext(subject, body, html):
    assert not html
    return "\n\n".join(x for x in (subject, body) if x)


def decisions(row):
    return [(span["purpose"], span["status"], span["eligible"]) for span in row["spans"]]


def test_phrase_families_are_distinct_and_do_not_cross_splits():
    assert len(TRAIN_FAMILIES) >= 32 and len(DEV_FAMILIES) >= 8
    assert not ({family.name for family in TRAIN_FAMILIES} & {family.name for family in DEV_FAMILIES})
    train = {getattr(family, field) for family in TRAIN_FAMILIES for field in ("issue", *STATES)}
    dev = {getattr(family, field) for family in DEV_FAMILIES for field in ("issue", *STATES)}
    assert not train & dev


def test_declared_canary_covers_all_mechanisms_in_both_splits():
    required = {"single", "mixed", "old_new", "picker", "no_code", "other_target_refuted", "repeat"}
    for split, count in (("train", 1000), ("dev", 100)):
        assert {latent_scene(split, index, 17).mode for index in range(count)} == required


def test_value_rename_preserves_format_character_classes_and_equality():
    value = "aAzZ09-٠٩ αθ aa"
    renamed = rename_value(value)
    assert value != renamed and len(value) == len(renamed)
    for before, after in zip(value, renamed, strict=True):
        assert before.isdigit() == after.isdigit()
        assert before.isupper() == after.isupper()
        assert before.islower() == after.islower()
        if not before.isalnum():
            assert before == after
    for i, before in enumerate(value):
        for j, other in enumerate(value):
            assert (before == other) == (renamed[i] == renamed[j])


def test_four_interventions_preserve_occurrence_keys_and_change_only_declared_truth():
    for index in range(0, 32 * 16, 7):
        scene = latent_scene("train", index, 17)
        views = {view: render_scene(scene, view, plaintext) for view in VIEWS}
        base, sidecar = views["base"]
        renamed, renamed_evidence = views["value_rename"]
        appended, _ = views["irrelevant_append"]
        flipped, flip_evidence = views["status_flip"]
        assert decisions(base) == decisions(renamed) == decisions(appended)
        assert decisions(base) != decisions(flipped)
        assert sidecar["candidate_keys"] == renamed_evidence["candidate_keys"] == flip_evidence["candidate_keys"]
        assert [span["text"] for span in base["spans"]] == [span["text"] for span in flipped["spans"]]
        assert [rename_value(span["text"]) for span in base["spans"]] == [span["text"] for span in renamed["spans"]]
        for row, evidence in views.values():
            validate_evidence(row, evidence)


def test_repeat_occurrences_are_not_merged_and_other_target_refutation_stays_scoped():
    repeated, sidecar = render_scene(latent_scene("train", 32 * 6, 17), "base", plaintext)
    assert len(repeated["spans"]) == 2
    assert repeated["spans"][0]["text"] == repeated["spans"][1]["text"]
    assert repeated["spans"][0]["start"] != repeated["spans"][1]["start"]
    assert sidecar["candidate_keys"] == ["primary", "primary_repeat"]
    other, evidence = render_scene(latent_scene("train", 32 * 5, 17), "base", plaintext)
    assert other["spans"][0]["eligible"] is True
    assert other["spans"][1]["eligible"] is False
    assert not evidence["evidence"][0]["contradiction"]
    assert evidence["evidence"][1]["contradiction"]


def test_lost_value_or_evidence_fails_instead_of_relabelling():
    scene = latent_scene("dev", 0, 17)
    with pytest.raises(ValueError, match="annotation did not survive"):
        render_scene(scene, "base", lambda s, b, h: "removed")


def test_actual_normalizer_keeps_long_evidence_outside_local_window():
    root = Path(__file__).resolve().parents[1]
    normalizer = root / "artifacts/otp-normalize"
    tokenizer_path = root / "runs/scratch192-full-v2-seed17/tokenizer.json"
    if not normalizer.exists() or not tokenizer_path.exists():
        pytest.skip("requires the recorded production normalizer and existing V2 tokenizer")
    tokenizer = ByteBPETokenizer.load(tokenizer_path)
    with CommandNormalizer([str(normalizer)]) as normalize:
        for index in (0, 1, 2, 3, 32 * 5, 32 * 6):
            scene = add_filler(replace(latent_scene("train", index, 17), long=True), normalize, tokenizer)
            for view in VIEWS:
                row, sidecar = render_scene(scene, view, normalize)
                assert 768 <= len(tokenizer.tokenizer.encode(row["text"]).ids) <= 1200
                for entry in sidecar["evidence"]:
                    note = (entry["contradiction"] or entry["uncertainty"] or entry["support"][1:])[0]
                    gap = row["text"][entry["end"]:note["start"]]
                    assert len(tokenizer.tokenizer.encode(gap).ids) > 512
                validate_evidence(row, sidecar)
