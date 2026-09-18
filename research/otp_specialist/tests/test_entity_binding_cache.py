import copy
import json
from pathlib import Path

import pytest
import torch

from otp_specialist.entity_binding_cache import (REVIEW_CHECKS, align_records,
                                                 load_admission)
from otp_specialist.entity_binding_scenes import VIEWS, expected_candidates, make_plan, render_quartet
from otp_specialist.experiment import sha256
from otp_specialist.schema import PURPOSES, STATUSES


def write_json(path, value):
    path.write_text(json.dumps(value) + "\n")


def write_rows(path, values):
    path.write_text("".join(json.dumps(value, ensure_ascii=False) + "\n" for value in values))


def collection_fixture(tmp_path):
    """Synthetic source-slot objects only; no hosted call or trained model."""
    directory = tmp_path / "collection"; directory.mkdir()
    protocol = tmp_path / "protocol.json"; write_json(protocol, {"test_protocol": True})
    plans = [make_plan(i, 47) for i in range(16)]
    rows, sides, bindings = [], [], []
    for plan in plans:
        body = "\n".join("{{ISSUANCE_%d}}: {{VALUE_%d}}" % (i + 1, i + 1) for i in plan["issuance_order"])
        body += "\n" + "\n".join("Decision for {{ARG_%d}}." % (i + 1) for i in plan["decision_order"])
        rendered = render_quartet(plan, {"subject": "Synthetic test", "body": body},
                                  lambda s, b, h: s + "\n" + b, lambda text: 100)
        for view in rendered:
            targets = dict(zip([e["key"] for e in plan["entities"]], expected_candidates(plan, view["view"]), strict=True))
            slots = [slot for slot in view["slots"] if slot["kind"] == "VALUE"]
            spans = [{"start": slot["start"], "end": slot["end"], "text": slot["value"],
                      "purpose": targets[slot["entity_key"]]["purpose"], "status": targets[slot["entity_key"]]["status"],
                      "eligible": targets[slot["entity_key"]]["purpose"] in ("auth", "reset", "transaction")
                          and targets[slot["entity_key"]]["status"] == "current"} for slot in slots]
            identifier = plan["id"] + "-" + view["view"]
            rows.append({"id": identifier, "scene_id": plan["id"], "family": plan["family"], "split": "train",
                         "variant": view["view"], "subject": view["subject"], "body": view["body"], "html": "",
                         "text": view["text"], "spans": spans, "tags": []})
            sides.append({"id": identifier, "pair_id": plan["id"], "intervention": view["view"],
                          "candidate_keys": [slot["entity_key"] for slot in slots], "candidate_annotations_complete": False})
            bindings.append({"id": identifier, "pair_id": plan["id"], "view_order": list(VIEWS),
                             "tokens": 100, "slots": view["slots"]})
    files = {"plans.jsonl": plans, "train.jsonl": rows, "train.evidence.jsonl": sides,
             "bindings.jsonl": bindings, "dev.jsonl": [], "dev.evidence.jsonl": [],
             "decisions.jsonl": [{"id": p["id"], "model_accepted": True} for p in plans]}
    for name, records in files.items():
        write_rows(directory / name, records)
    write_json(directory / "config.json", {"phase": "canary", "prior_canary": None,
               "protocol_sha256": sha256(protocol), "tokenizer_files": {"tokenizer.json": "test"}})
    completion = {"complete": True, "planned_contexts": 16, "attempted_contexts": 16,
                  "files_sha256": {p.name: sha256(p) for p in directory.iterdir()}}
    write_json(directory / "completion.json", completion)
    manifest = {"version": "entity-binding-admission-v1", "scope": "training_positive_control",
                "reviewer": {"kind": "root_agent", "id": "/root"}, "review_complete": True,
                "protocol": {"path": str(protocol), "sha256": sha256(protocol)},
                "collection": {"directory": str(directory), "files_sha256": {p.name: sha256(p) for p in directory.iterdir()}},
                "decisions": [{"id": p["id"], "decision": "admit", "reason": "Synthetic unit-test source audit",
                               "reviewed_views": list(VIEWS), "checks": dict.fromkeys(REVIEW_CHECKS, True),
                               "completeness": {"exhaustive_source_review": False, "candidate_annotations_complete": False}}
                              for p in plans]}
    path = tmp_path / "admission.json"; write_json(path, manifest)
    return path, manifest, plans


def test_model_acceptance_needs_a_separate_full_root_review_and_hash_closure(tmp_path):
    path, manifest, _ = collection_fixture(tmp_path)
    accepted = load_admission(path)
    assert accepted["accounting"]["admitted_quartets"] == 16
    assert len(accepted["quartets"]) == 16
    damaged = copy.deepcopy(manifest); damaged["review_complete"] = False; write_json(path, damaged)
    with pytest.raises(ValueError, match="root-agent"):
        load_admission(path)
    damaged = copy.deepcopy(manifest); damaged["decisions"][0]["reviewed_views"] = ["base"]; write_json(path, damaged)
    with pytest.raises(ValueError, match="independent"):
        load_admission(path)
    write_json(path, manifest)
    (Path(manifest["collection"]["directory"]) / "train.jsonl").write_text("changed")
    with pytest.raises(ValueError, match="hash"):
        load_admission(path)


def test_minimum_counts_and_all_status_alternatives_are_mandatory(tmp_path):
    path, manifest, plans = collection_fixture(tmp_path)
    admitted = set()
    statuses = {}
    for plan in plans:
        if plan["mode"] == "status_referent_swap":
            state = next(e["status"] for e in plan["entities"] if e["status"] != "current")
            statuses.setdefault(state, []).append(plan["id"])
    admitted.update([statuses["old"][0], statuses["old"][1], statuses["example"][0], statuses["unresolved"][0]])
    for mode in ("purpose_argument_swap", "unrelated_status_change"):
        admitted.update([p["id"] for p in plans if p["mode"] == mode][:2])
    for decision in manifest["decisions"]:
        if decision["id"] not in admitted:
            decision.update(decision="quarantine", reviewed_views=[], checks={})
    write_json(path, manifest)
    assert load_admission(path)["accounting"]["admitted_quartets"] == 8
    for decision in manifest["decisions"]:
        if decision["id"] == statuses["unresolved"][0]:
            decision["decision"] = "quarantine"
    write_json(path, manifest)
    with pytest.raises(ValueError, match="minimum"):
        load_admission(path)


def test_completeness_requires_separate_exhaustive_source_review(tmp_path):
    path, manifest, _ = collection_fixture(tmp_path)
    manifest["decisions"][0]["completeness"]["candidate_annotations_complete"] = True
    write_json(path, manifest)
    with pytest.raises(ValueError, match="independent"):
        load_admission(path)


def test_capture_alignment_uses_stable_keys_despite_source_order_and_unicode(tmp_path):
    path, _, _ = collection_fixture(tmp_path)
    source = load_admission(path)["quartets"]
    captures = []
    for quartet in source:
        for row, side in zip(quartet["rows"], quartet["sidecars"], strict=True):
            captures.append({"id": row["id"],
                "features": torch.stack([torch.full((256,), float(key.rsplit("_", 1)[1])) for key in side["candidate_keys"]]),
                "purpose": torch.tensor([PURPOSES.index(s["purpose"]) for s in row["spans"]]),
                "status": torch.tensor([STATUSES.index(s["status"]) for s in row["spans"]])})
    aligned = align_records(source, captures)
    for quartet in aligned:
        for row in quartet["records"]:
            assert row["features"][:, 0].tolist() == list(range(1, len(quartet["candidate_keys"]) + 1))
    captures[0]["purpose"][0] = (captures[0]["purpose"][0] + 1) % 7
    with pytest.raises(ValueError, match="source occurrence"):
        align_records(source, captures)
