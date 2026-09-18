"""Versioned synthetic-data contract; offsets are Unicode characters, not bytes."""

from __future__ import annotations

import hashlib
import json
from collections import Counter
from pathlib import Path
import re
from typing import Any, Iterable, Iterator, TypedDict

SCHEMA_VERSION = "poste.otp.scenes.v1"
PURPOSES = ("auth", "reset", "transaction", "coupon", "reference", "other", "unresolved")
STATUSES = ("current", "old", "example", "unresolved")
SPLITS = ("train", "dev", "calibration", "certification", "test")
ELIGIBLE_PURPOSES = frozenset(("auth", "reset", "transaction"))


class Span(TypedDict):
    start: int
    end: int
    text: str
    purpose: str
    status: str
    eligible: bool


class Row(TypedDict):
    id: str
    scene_id: str
    family: str
    split: str
    variant: str
    subject: str
    body: str
    html: str
    text: str
    spans: list[Span]
    tags: list[str]


class ValidationError(ValueError):
    """A malformed row or forbidden cross-split lineage was found."""


def eligible(purpose: str, status: str) -> bool:
    return purpose in ELIGIBLE_PURPOSES and status == "current"


def validate_row(row: dict[str, Any]) -> None:
    required = set(Row.__annotations__)
    if not isinstance(row, dict) or set(row) != required:
        present = set(row) if isinstance(row, dict) else set()
        raise ValidationError(f"row fields differ: missing={required - present}, extra={present - required}")
    for key in required - {"spans", "tags"}:
        if not isinstance(row[key], str):
            raise ValidationError(f"{key} must be a string")
    for key in ("id", "scene_id", "family", "variant", "text"):
        if not row[key]:
            raise ValidationError(f"{key} must not be empty")
    if row["split"] not in SPLITS:
        raise ValidationError(f"unknown split: {row['split']!r}")
    if not isinstance(row["tags"], list) or any(not isinstance(tag, str) or not tag for tag in row["tags"]):
        raise ValidationError("tags must be nonempty strings in a list")
    if len(row["tags"]) != len(set(row["tags"])):
        raise ValidationError("duplicate tags")
    if not isinstance(row["spans"], list):
        raise ValidationError("spans must be a list")
    previous_end = 0
    for span in row["spans"]:
        if not isinstance(span, dict) or set(span) != set(Span.__annotations__):
            raise ValidationError("span fields differ from the schema")
        start, end = span["start"], span["end"]
        if type(start) is not int or type(end) is not int:
            raise ValidationError("span offsets must be integers, not booleans")
        if not 0 <= start < end <= len(row["text"]) or start < previous_end:
            raise ValidationError("spans must be ordered, non-overlapping, and inside the source")
        if not isinstance(span["text"], str) or row["text"][start:end] != span["text"]:
            raise ValidationError("span text does not equal the exact Unicode source substring")
        if span["purpose"] not in PURPOSES or span["status"] not in STATUSES:
            raise ValidationError("unknown span purpose or status")
        if type(span["eligible"]) is not bool or span["eligible"] != eligible(span["purpose"], span["status"]):
            raise ValidationError("eligibility must equal an authentication purpose with current status")
        previous_end = end


def masked_skeleton(row: Row) -> str:
    """A measured duplicate check, not proof against semantic contamination."""
    text = row["text"]
    for span in reversed(row["spans"]):
        text = text[: span["start"]] + " <value> " + text[span["end"] :]
    text = re.sub(r"\d+", "<number>", text)
    return " ".join(text.casefold().split())


class DatasetAudit:
    """Streaming lineage and exact masked-skeleton audit across all splits."""

    def __init__(self) -> None:
        self.ids: set[str] = set()
        self.family_splits: dict[str, str] = {}
        self.scene_lineage: dict[str, tuple[str, str]] = {}
        self.scene_variants: set[tuple[str, str]] = set()
        self.skeleton_splits: dict[str, str] = {}
        self.text_annotations: dict[str, str] = {}
        self.counts: Counter[str] = Counter()
        self.variants: Counter[str] = Counter()
        self.purposes: Counter[str] = Counter()
        self.statuses: Counter[str] = Counter()
        self.eligible_rows: Counter[str] = Counter()

    def add(self, row: Row) -> None:
        validate_row(row)
        if row["id"] in self.ids:
            raise ValidationError(f"duplicate row id: {row['id']}")
        self.ids.add(row["id"])
        family, split, scene = row["family"], row["split"], row["scene_id"]
        if self.family_splits.setdefault(family, split) != split:
            raise ValidationError(f"family crosses splits: {family}")
        if self.scene_lineage.setdefault(scene, (family, split)) != (family, split):
            raise ValidationError(f"scene crosses family/split: {scene}")
        scene_variant = (scene, row["variant"])
        if scene_variant in self.scene_variants:
            raise ValidationError(f"duplicate variant for scene: {scene_variant}")
        self.scene_variants.add(scene_variant)
        text_hash = hashlib.sha256(row["text"].encode()).hexdigest()
        annotations = hashlib.sha256(json.dumps(row["spans"], sort_keys=True).encode()).hexdigest()
        if self.text_annotations.setdefault(text_hash, annotations) != annotations:
            raise ValidationError(f"identical text has conflicting labels: {row['id']}")
        skeleton = hashlib.sha256(masked_skeleton(row).encode()).hexdigest()
        if self.skeleton_splits.setdefault(skeleton, split) != split:
            raise ValidationError(f"masked text skeleton crosses splits: {row['id']}")
        self.counts[split] += 1
        self.variants[row["variant"]] += 1
        for span in row["spans"]:
            self.purposes[span["purpose"]] += 1
            self.statuses[span["status"]] += 1
        self.eligible_rows[split] += any(span["eligible"] for span in row["spans"])

    def summary(self) -> dict[str, Any]:
        families = Counter(self.family_splits.values())
        scenes = Counter(split for _, split in self.scene_lineage.values())
        return {
            "rows": dict(self.counts),
            "source_scenes": dict(scenes),
            "families": dict(families),
            "variants": dict(self.variants),
            "span_purposes": dict(self.purposes),
            "span_statuses": dict(self.statuses),
            "rows_with_eligible_codes": dict(self.eligible_rows),
            "cross_split_family_leaks": 0,
            "cross_split_scene_leaks": 0,
            "cross_split_exact_masked_skeleton_leaks": 0,
            "identical_text_label_conflicts": 0,
            "semantic_near_duplicate_audit": "not performed; exact masked skeletons only",
        }


def audit_rows(rows: Iterable[Row]) -> dict[str, Any]:
    audit = DatasetAudit()
    for row in rows:
        audit.add(row)
    return audit.summary()


def read_jsonl(path: str | Path) -> Iterator[Row]:
    with Path(path).open(encoding="utf-8") as source:
        for line_number, line in enumerate(source, 1):
            if not line.strip():
                raise ValidationError(f"{path}:{line_number}: blank JSONL record")
            try:
                row = json.loads(line)
                validate_row(row)
            except (ValueError, TypeError) as error:
                raise ValidationError(f"{path}:{line_number}: {error}") from error
            yield row
