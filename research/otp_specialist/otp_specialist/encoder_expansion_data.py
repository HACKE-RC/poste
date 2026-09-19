"""Frozen V7 training cohorts and one historical purpose-logit anchor.

Rationale annotations are provenance only. Incomplete teacher documents never
receive background/negative candidate targets from this module.
"""
from __future__ import annotations

from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path

import torch

from . import encoder_adaptation_train as base
from .encoder_retention import TEMPERATURE, digest_json, validate_anchor_state
from .experiment import sha256
from .retained_decoder_data import cohort_summary, read_training
from .retained_decoder_train import tensor_hash
from .schema import PURPOSES, STATUSES

ARMS = ("old_teacher_control", "expanded_teacher")
PROFILES = ("no_retention", "purpose_kl_boundary_ce")
RECIPE = "last_two1000_expansion_v7"
PROJECT = Path(__file__).resolve().parents[1]
REPOSITORY = PROJECT.parent.parent


@contextmanager
def legacy_project_directory():
    previous = Path.cwd()
    try:
        os.chdir(PROJECT)
        yield
    finally:
        os.chdir(previous)


def read_json(path):
    return json.loads(Path(path).read_text())


def checked_file(spec, closure):
    path = Path(spec["path"])
    if not path.is_absolute():
        path = PROJECT / path
    if sha256(path) != spec["sha256"]:
        raise ValueError(f"Frozen artifact changed: {path}")
    closure[str(path)] = spec["sha256"]
    return path


def verify_files(closure):
    if any(sha256(path) != value for path, value in closure.items()):
        raise ValueError("Frozen V7 input/artifact closure changed")


def target_records(rows):
    """Minimal records for the established document-mass exposure accounting."""
    return [{"id": row["id"],
             "purpose": torch.tensor([PURPOSES.index(s["purpose"]) for s in row["spans"]], dtype=torch.long),
             "status": torch.tensor([STATUSES.index(s["status"]) for s in row["spans"]], dtype=torch.long)}
            for row in rows]


def join_new_rows(rows, originals, sidecars, decisions, expected):
    """Select all label-approved source objects, preserving order and flags."""
    by_id = {row["id"]: row for row in originals}
    labels = {row["id"]: row for row in decisions}
    sides = {row["id"]: row for row in sidecars}
    if (len(by_id) != len(originals) or len(labels) != len(decisions) or len(sides) != len(sidecars)
            or set(by_id) != set(labels) or set(by_id) != set(sides)):
        raise ValueError("Original source, sidecars and audit must join every unique source ID")
    if any(type(d.get("label_admission")) is not bool or type(d.get("rationale_admission")) is not bool
           or (d["rationale_admission"] and not d["label_admission"]) for d in decisions):
        raise ValueError("Audit decisions require strict, consistent booleans")
    admitted = [row for row in originals if labels[row["id"]]["label_admission"]]
    if rows != admitted or len(rows) != expected["source_rows"]:
        raise ValueError("Label-only corpus differs from all approved original source objects")
    if any(sides[row["id"]].get("candidate_annotations_complete") is not False for row in originals):
        raise ValueError("Teacher annotation completeness must remain false")
    for row in originals:
        evidence = sides[row["id"]]["evidence"]
        intervals = [(s["start"], s["end"], s["text"]) for s in row["spans"]]
        if intervals != [(s["start"], s["end"], s["text"]) for s in evidence]:
            raise ValueError("Original annotation occurrence axes changed")
        for item in evidence:
            for slot in ("support", "contradiction", "uncertainty"):
                for quote in item[slot]:
                    if row["text"][quote["start"]:quote["end"]] != quote["text"]:
                        raise ValueError("Original quote is no longer source-exact")
    nonempty = [row for row in rows if row["spans"]]
    if (len(nonempty) != expected["new_nonempty_rows"] or
            len(rows) - len(nonempty) != expected["excluded_empty_rows"]):
        raise ValueError("New nonempty/empty cohort sizes changed")
    return nonempty


def load_data(protocol, closure):
    data = protocol["data"]
    inherited = read_json(checked_file(protocol["base_protocol"], closure))
    parent_protocol = read_json(checked_file(protocol["parent_protocol"], closure))
    base.validate_protocol(inherited)
    selection_path = checked_file(data["selection"], closure)
    cache_path = checked_file(data["span_cache"], closure)
    with legacy_project_directory():
        selection, old, cache = base.read_cohorts(selection_path, cache_path, inherited)
    for spec in selection["input_hashes"].values():
        checked_file(spec, closure)
    for key, inherited_key in (("old_data", "old_data"), ("old_teacher_data", "teacher_data"),
                               ("old_teacher_sidecar", "teacher_sidecar")):
        if data[key] != inherited["data"][inherited_key]:
            raise ValueError("V7 changed the frozen common/old teacher cohort")
    if parent_protocol["initialization"] != protocol["initialization"]:
        raise ValueError("V7 initialization differs from the registered original architecture")
    admitted_path = checked_file(data["new_teacher"], closure)
    admission_path = checked_file(data["admission"], closure)
    sidecar_path = checked_file(data["new_source_sidecar"], closure)
    admission = read_json(admission_path)
    source_path = checked_file(data["new_source_data"], closure)
    audit_path = checked_file(data["audit"], closure)
    if ((REPOSITORY / admission["source_directory"]).resolve() != source_path.parent.resolve() or
            (REPOSITORY / admission["combined_audit"]["path"]).resolve() != audit_path.resolve() or
            admission["combined_audit"]["sha256"] != data["audit"]["sha256"]):
        raise ValueError("Admission repository-relative lineage differs from the frozen protocol")
    originals = read_training(source_path)
    audit = read_json(audit_path)
    if admission["source_artifact_sha256"] != audit["source_artifact_sha256"]:
        raise ValueError("Admission and semantic audit reference different original sources")
    for filename, expected in audit["source_artifact_sha256"].items():
        checked_file({"path": str(source_path.parent / filename), "sha256": expected}, closure)
    for record in audit["source_audits"]:
        checked_file({"path": str(REPOSITORY / record["path"]), "sha256": record["sha256"]}, closure)
    rows = read_training(admitted_path)
    sidecars = [json.loads(line) for line in sidecar_path.read_text().splitlines() if line]
    new = join_new_rows(rows, originals, sidecars, audit["decisions"], data)
    manifest_records = admission["decisions"]
    if (admission.get("rows") != len(rows) or admission.get("labels_repaired") != 0 or
            admission.get("annotation_completeness_changes") != 0 or
            admission.get("rationale_loss_allowed") is not False or
            admission.get("all_candidate_annotations_complete") is not False or
            admission.get("train_sha256") != data["new_teacher"]["sha256"] or
            [item["id"] for item in manifest_records] != [row["id"] for row in rows]):
        raise ValueError("Label admission manifest changed supervision scope or source IDs")
    audited = {item["id"]: item for item in audit["decisions"]}
    for row, record in zip(rows, manifest_records, strict=True):
        digest = hashlib.sha256(json.dumps(row, sort_keys=True, ensure_ascii=False,
                                          separators=(",", ":")).encode()).hexdigest()
        if (record["source_row_sha256"] != digest or record["label_admission"] is not True or
                record["rationale_admission"] != audited[row["id"]]["rationale_admission"] or
                record["candidate_annotations_complete"] is not False or
                record["has_annotated_spans"] is not bool(row["spans"])):
            raise ValueError("Per-row admission hash, completeness or decisions changed")
    common, teacher = old["common_replay"], old["audited_teacher_auxiliary"]
    if len({row["id"] for row in common + teacher + new}) != len(common) + len(teacher) + len(new):
        raise ValueError("New teacher data overlaps the existing source IDs")
    cohorts = {"common_replay": common, ARMS[0]: teacher, ARMS[1]: teacher + new}
    if {key: len(value) for key, value in cohorts.items()} != data["expected_rows"]:
        raise ValueError("V7 cohort counts differ from the prospective protocol")
    summaries = {key: cohort_summary(value) for key, value in cohorts.items()}
    return selection, cohorts, cache, summaries


def load_anchor(protocol, parent, common, closure):
    spec = protocol["anchor"]
    manifest = read_json(checked_file(spec["manifest"], closure))
    cache_path = checked_file(spec["cache"], closure)
    checkpoint_path = checked_file(spec["checkpoint"], closure)
    for path, expected in manifest["closure"].items():
        checked_file({"path": path, "sha256": expected}, closure)
    if (manifest["selection"] != protocol["data"]["selection"] or
            manifest["span_cache"] != protocol["data"]["span_cache"]):
        raise ValueError("Purpose anchor used a different common selection or original span cache")
    for info in manifest["raw_inputs"].values():
        checked_file(info, closure)
    metadata = manifest["anchors"][spec["arm"]]
    if (metadata["cache_sha256"] != spec["cache"]["sha256"] or
            metadata["checkpoint_sha256"] != spec["checkpoint"]["sha256"]):
        raise ValueError("Anchor manifest identity changed")
    checkpoint = torch.load(checkpoint_path, map_location="cpu", weights_only=True)
    head = validate_anchor_state(parent, checkpoint, spec["arm"], metadata["historical_config_sha256"])
    if tensor_hash(head) != metadata["head_sha256"]:
        raise ValueError("Historical anchor head differs from its frozen metadata")
    payload = torch.load(cache_path, map_location="cpu", weights_only=True)
    row_hashes = {row["id"]: digest_json(row) for row in common}
    if (len(row_hashes) != spec["common_documents"] or payload["arm"] != spec["arm"] or
            payload["temperature"] != TEMPERATURE or payload["checkpoint_sha256"] != spec["checkpoint"]["sha256"] or
            payload["tokenizer_files"] != parent["tokenizer_files"] or
            payload["span_cache"] != protocol["data"]["span_cache"] or
            payload["ordered_common_rows_sha256"] != digest_json(list(row_hashes.items())) or
            [row["id"] for row in payload["rows"]] != list(row_hashes)):
        raise ValueError("Frozen purpose cache source/order/tokenizer identity differs")
    logits = {}
    for row, record in zip(common, payload["rows"], strict=True):
        value = record["logits"]
        if (record["row_sha256"] != row_hashes[row["id"]] or
                value.shape != (len(row["spans"]), 7) or value.dtype != torch.float32 or
                value.requires_grad or not bool(torch.isfinite(value).all())):
            raise ValueError("Anchor target is not detached finite FP32 for every exact occurrence")
        logits[row["id"]] = value
    if (tensor_hash(logits) != metadata["logits_sha256"] or
            sum(len(value) for value in logits.values()) != spec["spans"]):
        raise ValueError("Purpose logit digest or span count changed")
    verify_files(closure)
    return logits, {**metadata, "upstream_source_sha256": payload["source_sha256"],
                    "upstream_input_sha256": payload["input_sha256"]}
