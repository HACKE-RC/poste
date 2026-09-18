import pytest

from otp_specialist.experiment import sha256, write_json, write_rows
from otp_specialist.render_admission import audit_decisions, collect_source


def audited_source(tmp_path):
    rows, sidecars, decisions = [], [], []
    for identifier, admitted in (("kept", True), ("quarantined", False)):
        rows.append({"id": identifier, "scene_id": identifier, "family": "generated",
                     "split": "train", "variant": "base", "subject": "", "body": "Settings saved.",
                     "html": "", "text": "Settings saved.", "spans": [], "tags": []})
        sidecars.append({"id": identifier, "pair_id": identifier, "intervention": "base",
                         "candidate_annotations_complete": False, "candidate_keys": [], "evidence": []})
        decisions.append({"id": identifier, "label_admission": admitted, "rationale_admission": admitted})
    write_rows(tmp_path / "train.jsonl", rows)
    write_rows(tmp_path / "train.evidence.jsonl", sidecars)
    audit = {"decisions": decisions, "source_artifact_sha256": {
        name: sha256(tmp_path / name) for name in ("train.jsonl", "train.evidence.jsonl")}}
    write_json(tmp_path / "audit.json", audit)
    return rows, sidecars, audit


def test_admission_preserves_objects_and_does_not_upgrade_negative_completeness(tmp_path):
    rows, sidecars, _ = audited_source(tmp_path)
    admitted, provenance = collect_source(tmp_path, tmp_path / "audit.json")
    assert admitted == [(rows[0], sidecars[0])]
    assert provenance["quarantined_ids"] == ["quarantined"]
    assert admitted[0][1]["candidate_annotations_complete"] is False


def test_changed_source_invalidates_prior_admission(tmp_path):
    audited_source(tmp_path)
    with (tmp_path / "train.jsonl").open("a") as stream:
        stream.write("\n")
    with pytest.raises(ValueError, match="Audited input changed"):
        collect_source(tmp_path, tmp_path / "audit.json")


def test_audit_cannot_omit_quarantines_or_override_semantic_rejection(tmp_path):
    _, _, audit = audited_source(tmp_path)
    audit["decisions"][1]["rationale_admission"] = True
    with pytest.raises(ValueError, match="semantic quarantine"):
        audit_decisions(audit)
    audit["decisions"] = audit["decisions"][:1]
    write_json(tmp_path / "audit.json", audit)
    with pytest.raises(ValueError, match="cover exactly"):
        collect_source(tmp_path, tmp_path / "audit.json")


def test_label_only_v2_admission_is_not_rationale_admission():
    decision, _ = audit_decisions({"kind": "bedrock_synthetic_render_v2_semantic_audit", "schema_version": 1,
                                  "rows": [{"id": "x", "disposition": "admit_labels_only"}],
                                  "input_hashes": {"train.jsonl": "x", "train.evidence.jsonl": "y"}})
    assert decision == {"x": False}
