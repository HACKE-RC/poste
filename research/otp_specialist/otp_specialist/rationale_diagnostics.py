"""Head-only reference diagnostics with explicit train/oracle development scope.

Gold source intervals select diagnostics, never prediction inputs. This command
does not load an encoder, train, tune thresholds or claim extraction accuracy.
"""

from __future__ import annotations

import argparse
from collections import defaultdict
import json
from pathlib import Path

import torch

from .evidence_diagnostics import binary_metrics
from .evidence_inference import classify_document
from .evidence_model import CandidateEvidenceHead, EvidenceConfig
from .evidence_train import SLOTS, load_examples, read_cache, source_hashes
from .experiment import sha256, write_json, write_rows
from .query_variants import source_hashes as query_source_hashes
from .rationale_loss import source_reference_masks


def diagnostic_hashes():
    return {**source_hashes(), **{name: sha256(Path(__file__).with_name(name)) for name in
            ("rationale_diagnostics.py", "evidence_diagnostics.py", "query_variants.py", "memory_variants.py")}}


def reference_observations(cache, row, annotation, log_attention):
    """Return scalar metadata; shared-value repeat occurrences are not competitors."""
    gold = {(s["start"], s["end"]): s for s in row["spans"]}
    evidence = {(s["start"], s["end"]): s for s in annotation["evidence"]}
    bounds, mask = cache["token_bounds"], cache["token_mask"]
    result = []
    for index, candidate in enumerate(cache["candidates"]):
        interval = candidate["start"], candidate["end"]
        if interval not in gold:
            continue
        target = gold[interval]
        item = {"id": row["id"], "start": interval[0], "end": interval[1],
                "eligible": target["eligible"], "status": target["status"], "purpose": target["purpose"],
                "references": [], "other_decision_mass_by_slot": {}}
        for slot_index, slot in enumerate(SLOTS):
            references = evidence.get(interval, {}).get(slot, [])
            masks = source_reference_masks(bounds, mask, references)
            for ref_index, selected in enumerate(masks):
                if not bool(selected.any()):
                    raise ValueError("Diagnostic reference has no source tokens")
                mass = torch.logsumexp(log_attention[index, slot_index][selected], dim=0)
                kind = ("issuance" if slot == "support" and ref_index == 0 else
                        "currentness" if slot == "support" and target["status"] == "current" else slot)
                reference = references[ref_index]
                own = cache["same_window"][index]
                item["references"].append({"slot": slot, "reference_index": ref_index, "kind": kind,
                    "log_mass": float(mass), "mass": float(mass.exp()),
                    "source_start": reference["start"], "source_end": reference["end"],
                    "reference_token_visits": int(selected.sum()),
                    "any_token_in_candidate_window": bool((selected & own).any())})
        others = []
        for other_interval, other in evidence.items():
            # Repeated occurrences of the same value may legitimately share a
            # decision clause; only distinct-valued candidates are competitors.
            if other_interval == interval or gold[other_interval]["text"] == target["text"]:
                continue
            others.extend(other.get("contradiction", []))
            others.extend(other.get("uncertainty", []))
            others.extend(other.get("support", [])[1:])
        if others:
            selected = source_reference_masks(bounds, mask, others).any(0)
            for slot_index, slot in enumerate(SLOTS):
                mass = torch.logsumexp(log_attention[index, slot_index][selected], dim=0)
                item["other_decision_mass_by_slot"][slot] = float(mass.exp())
        result.append(item)
    return result


def summarize_references(observations):
    groups = defaultdict(list)
    for candidate in observations:
        for reference in candidate["references"]:
            groups[reference["kind"]].append(reference["mass"])
            if candidate["eligible"]:
                groups["eligible_" + reference["kind"]].append(reference["mass"])
            if reference["kind"] == "currentness" and not reference["any_token_in_candidate_window"]:
                groups["locally_unreachable_currentness"].append(reference["mass"])
        for slot, mass in candidate["other_decision_mass_by_slot"].items():
            groups["other_candidate_decision_" + slot].append(mass)
            if candidate["eligible"]:
                groups["eligible_other_candidate_decision_" + slot].append(mass)
    return {name: {"references_or_candidate_slots": len(values), "mean_mass": sum(values) / len(values)}
            for name, values in sorted(groups.items())}


@torch.no_grad()
def diagnose(head, examples, directory, manifest, device):
    probabilities, observations = [], []
    labels, scores = [], []
    for record, (row, annotation) in zip(manifest["documents"], examples, strict=True):
        if record["id"] != row["id"] or sha256(directory / record["file"]) != record["sha256"]:
            raise ValueError("Diagnostic cache ID/hash mismatch")
        cache = read_cache(directory, record)
        outputs = classify_document(head, cache, mode="evidence", device=device, return_attention=True)
        indexed = {(s["start"], s["end"]): s for s in row["spans"]}
        for i, candidate in enumerate(cache["candidates"]):
            gold = indexed.get((candidate["start"], candidate["end"]))
            if gold is None:
                continue
            score = float(outputs["eligibility_logits"][i].sigmoid())
            labels.append(int(gold["eligible"])); scores.append(score)
            probabilities.append({"id": row["id"], "start": candidate["start"], "end": candidate["end"],
                                  "label": int(gold["eligible"]), "eligibility_probability": score})
        observations.extend(reference_observations(cache, row, annotation, outputs["log_attention"].cpu()))
    expected = sum(len(row["spans"]) for row, _ in examples)
    if len(probabilities) != expected:
        raise ValueError("Gold-injected diagnostic cache omitted a gold candidate")
    return {"messages": len(examples), "gold_candidate_occurrences": expected,
            "gold_candidate_eligibility": binary_metrics(labels, scores),
            "reference_attention": summarize_references(observations)}, probabilities, observations


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run", type=Path, required=True)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--oracle-cache", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", default="cuda")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve previous diagnostic attempts")
    torch.set_num_threads(4)
    torch.set_float32_matmul_precision("highest")
    source_before = diagnostic_hashes()
    cp = args.run / "last.pt"; checkpoint_hash = sha256(cp)
    checkpoint = torch.load(cp, map_location="cpu", weights_only=True)
    if (checkpoint["step"] != 1500 or checkpoint["epoch"] != 3 or checkpoint["ablation"] != "evidence"
            or checkpoint.get("query_variant") != "pretrained_raw256"
            or checkpoint.get("memory_variant") != "pretrained_raw256"):
        raise ValueError("Expected the fixed-final registered original-query/original-memory arm")
    head = CandidateEvidenceHead(EvidenceConfig(**checkpoint["head_config"]))
    head.load_state_dict(checkpoint["head_state"]); head.to(args.device).eval()
    completion = json.loads((args.run / "completion.json").read_text())
    train_ref = completion["cache_manifests"]["train"]
    train_path = Path(train_ref["path"])
    if not completion["complete"] or sha256(train_path) != train_ref["sha256"]:
        raise ValueError("Incomplete training or changed training cache")
    paths = {"train": train_path, "oracle_dev": args.oracle_cache / "manifest.json"}
    cache_hashes = {name: sha256(path) for name, path in paths.items()}
    inputs = {name + suffix: sha256(args.data / (name + suffix + ".jsonl"))
              for name in ("train", "dev") for suffix in ("", ".evidence")}
    args.output.mkdir(parents=True)
    report = {"complete": False, "scope": "Training and gold-injected development diagnostics only; not extraction accuracy",
              "rationale_objective": checkpoint.get("rationale_objective", "legacy_union"),
              "checkpoint_sha256": checkpoint_hash, "input_sha256": inputs,
              "source_sha256": source_before, "cache_manifest_sha256": cache_hashes, "splits": {}}
    write_json(args.output / "report.json", report)
    manifests = {}
    for name, path in paths.items():
        split = "dev" if name == "oracle_dev" else "train"
        manifest = json.loads(path.read_text()); manifests[name] = manifest
        contract = manifest["contract"]
        if (not contract["gold_injected"] or contract.get("input_sha256", contract.get("gold_sha256")) != inputs[split]
                or contract["backbone_sha256"] != checkpoint["backbone_sha256"]
                or contract.get("query_variant") != "pretrained_raw256" or contract.get("memory_variant") != "pretrained_raw256"
                or manifest["query_extension_identity"]["source_sha256"] != query_source_hashes()):
            raise ValueError("Diagnostic cache source/query/gold contract mismatch")
        examples = load_examples(args.data / (split + ".jsonl"), args.data / (split + ".evidence.jsonl"), split)
        summary, probabilities, references = diagnose(head, examples, path.parent, manifest, args.device)
        write_rows(args.output / (name + "-gold-probabilities.jsonl"), probabilities)
        write_rows(args.output / (name + "-reference-masses.jsonl"), references)
        report["splits"][name] = summary
        write_json(args.output / "report.json", report)
    unchanged = (source_before == diagnostic_hashes() and checkpoint_hash == sha256(cp)
                 and all(sha256(args.data / (name + ".jsonl")) == digest for name, digest in inputs.items())
                 and all(sha256(paths[name]) == digest for name, digest in cache_hashes.items())
                 and all(sha256(paths[name].parent / rec["file"]) == rec["sha256"]
                         for name, manifest in manifests.items() for rec in manifest["documents"]))
    report.update(complete=unchanged, outputs_sha256={p.name: sha256(p) for p in args.output.glob("*.jsonl")})
    write_json(args.output / "report.json", report)
    if not unchanged:
        raise RuntimeError("Diagnostic inputs changed; artifacts preserved")
    print(json.dumps(report["splits"], indent=2))


if __name__ == "__main__":
    main()
