"""Materialize an immutable training-only subset from explicit AI audit decisions.

Admission preserves the original rows and rationale sidecars verbatim as JSON
objects. It does not repair labels, declare complete negative annotations, or
turn model agreement/AI review into human ground truth.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path

from .evidence_train import load_examples
from .experiment import sha256, write_json, write_rows


def audit_decisions(audit):
    if audit.get("kind") == "bedrock_synthetic_render_v2_semantic_audit" and audit.get("schema_version") == 1:
        decisions = [(row["id"], row["disposition"] == "admit_labels_and_existing_rationale")
                     for row in audit["rows"]]
        hashes = audit["input_hashes"]
    elif "source_artifact_sha256" in audit and "decisions" in audit:
        decisions = []
        for row in audit["decisions"]:
            if type(row["label_admission"]) is not bool or type(row["rationale_admission"]) is not bool:
                raise ValueError("Audit admission decisions must be explicit booleans")
            if row["rationale_admission"] and not row["label_admission"]:
                raise ValueError("Rationale admission cannot override a semantic quarantine")
            decisions.append((row["id"], row["label_admission"] and row["rationale_admission"]))
        hashes = audit["source_artifact_sha256"]
    else:
        raise ValueError("Unsupported audit schema; do not infer approval from aggregate counts")
    indexed = dict(decisions)
    if len(indexed) != len(decisions) or any(not isinstance(key, str) or not key for key in indexed):
        raise ValueError("Audit IDs must be unique nonempty strings")
    if not {"train.jsonl", "train.evidence.jsonl"} <= set(hashes):
        raise ValueError("Audit must bind both original data files")
    return indexed, hashes


def collect_source(directory, audit_path):
    directory, audit_path = Path(directory), Path(audit_path)
    audit_sha = sha256(audit_path)
    decisions, hashes = audit_decisions(json.loads(audit_path.read_text()))
    for name, expected in hashes.items():
        if Path(name).name != name or sha256(directory / name) != expected:
            raise ValueError("Audited input changed or has an invalid artifact name")
    examples = load_examples(directory / "train.jsonl", directory / "train.evidence.jsonl", "train")
    if set(decisions) != {row["id"] for row, _ in examples}:
        raise ValueError("Audit IDs must cover exactly the source rows, including quarantines")
    admitted = [(row, sidecar) for row, sidecar in examples if decisions[row["id"]]]
    # Recheck after reading; no source/audit mutation is tolerated mid-admission.
    if sha256(audit_path) != audit_sha or any(sha256(directory / name) != expected for name, expected in hashes.items()):
        raise RuntimeError("Audited inputs changed during admission")
    return admitted, {"source": str(directory), "audit": str(audit_path), "audit_sha256": audit_sha,
                      "input_sha256": hashes, "source_rows": len(examples), "admitted_rows": len(admitted),
                      "quarantined_ids": [identifier for identifier, allowed in decisions.items() if not allowed]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, action="append", required=True)
    parser.add_argument("--audit", type=Path, action="append", required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists() or len(args.source) != len(args.audit):
        parser.error("Provide one audit per source and a new output directory")
    examples, provenance = [], []
    for source, audit in zip(args.source, args.audit, strict=True):
        selected, record = collect_source(source, audit)
        examples.extend(selected); provenance.append(record)
    ids = [row["id"] for row, _ in examples]
    if not examples or len(set(ids)) != len(ids):
        raise ValueError("Admission must be nonempty and contain no duplicate IDs")
    for record in provenance:
        if (sha256(record["audit"]) != record["audit_sha256"] or any(
                sha256(Path(record["source"]) / name) != expected
                for name, expected in record["input_sha256"].items())):
            raise RuntimeError("An earlier source changed while assembling later sources")
    args.output.mkdir(parents=True)
    write_rows(args.output / "train.jsonl", [row for row, _ in examples])
    write_rows(args.output / "train.evidence.jsonl", [sidecar for _, sidecar in examples])
    summary = {"format": 1, "sources": provenance, "rows": len(examples), "split": "train",
               "source_sha256": {name: sha256(Path(__file__).with_name(name))
                                 for name in ("render_admission.py", "evidence_train.py", "schema.py", "experiment.py")},
               "output_sha256": {name: sha256(args.output / name) for name in ("train.jsonl", "train.evidence.jsonl")},
               "complete_candidate_annotations": sum(sidecar["candidate_annotations_complete"] for _, sidecar in examples),
               "rows_without_gold_candidates": sum(not row["spans"] for row, _ in examples),
               "label_repairs": 0, "annotation_completeness_changes": 0,
               "human_reviewed": False, "benchmark_inputs": False,
               "limitation": "AI-reviewed weak synthetic supervision. No-value rows with incomplete annotations contribute no negative-proposal BCE; original writer style and semantic correlations remain."}
    write_json(args.output / "manifest.json", summary)
    print({key: summary[key] for key in ("rows", "split", "complete_candidate_annotations", "rows_without_gold_candidates", "output_sha256")})


if __name__ == "__main__":
    main()
