"""Root-reviewed training quartets and exact frozen original span inputs.

Collection is weak supervision, not admission. A separate immutable manifest
must review every attempted quartet before this module loads any model. It
binds the full collector file closure, protocol, decisions, and source review.
No development data, cropped labels, or inferred negative proposals enter it.
"""
from __future__ import annotations

import argparse
from collections import Counter
import json
from pathlib import Path

import torch

from .entity_binding_scenes import VIEWS, validate_pair_contract
from .experiment import sha256, write_json
from .inference import load_checkpoint, predict_rows
from .retained_decoder_data import PARENT_SHA, encode_span_inputs, source_hashes as original_sources
from .schema import PURPOSES, STATUSES, validate_row

MODES = {"status_referent_swap": 8, "purpose_argument_swap": 4, "unrelated_status_change": 4}
MINIMUM = {"status_referent_swap": 4, "purpose_argument_swap": 2, "unrelated_status_change": 2}
REVIEW_CHECKS = {"source_offsets", "referents", "labels", "edit_locality", "rename_bijection"}


def source_hashes():
    names = ("entity_binding_cache.py", "entity_binding_scenes.py", "bedrock_render.py",
             "evidence_scenes.py", "data.py", "evaluation.py", "tags.py")
    return {**original_sources(), **{name: sha256(Path(__file__).with_name(name)) for name in names}}


def read_jsonl(path):
    return [json.loads(line) for line in Path(path).read_text().splitlines() if line.strip()]


def unique_index(rows, name):
    indexed = {row["id"]: row for row in rows}
    if len(indexed) != len(rows):
        raise ValueError(f"Duplicate {name} IDs")
    return indexed


def require_unchanged(inputs, sources):
    if (any(sha256(item["path"]) != item["sha256"] for item in inputs.values())
            or source_hashes() != sources):
        raise ValueError("Reviewed input or feature-capture source changed")


def load_admission(path):
    """Return admitted quartets only after the separate root review passes."""
    path = Path(path).resolve()
    manifest = json.loads(path.read_text())
    if (manifest.get("version") != "entity-binding-admission-v1"
            or manifest.get("scope") != "training_positive_control"
            or manifest.get("review_complete") is not True
            or manifest.get("reviewer") != {"kind": "root_agent", "id": "/root"}):
        raise ValueError("Require a completed independent root-agent admission review")
    collection = Path(manifest["collection"]["directory"]).resolve()
    bound = manifest["collection"]["files_sha256"]
    if "completion.json" not in bound or any(Path(name).name != name for name in bound):
        raise ValueError("Admission must bind the complete flat collector artifact closure")
    inputs = {"admission": {"path": str(path), "sha256": sha256(path)}}
    for name, digest in bound.items():
        item = collection / name
        if not item.is_file() or sha256(item) != digest:
            raise ValueError("Reviewed collector artifact hash differs")
        inputs["collection:" + name] = {"path": str(item), "sha256": digest}
    completion = json.loads((collection / "completion.json").read_text())
    if (completion.get("complete") is not True or completion.get("planned_contexts") != 16
            or completion.get("attempted_contexts") != 16
            or set(bound) != {"completion.json", *completion["files_sha256"]}
            or any(bound[name] != digest for name, digest in completion["files_sha256"].items())):
        raise ValueError("Require all 16 attempted contexts and their immutable collection closure")
    config = json.loads((collection / "config.json").read_text())
    if config.get("phase") != "canary" or config.get("prior_canary") is not None:
        raise ValueError("Only the first training-only canary collection is admitted")
    if (collection / "dev.jsonl").read_text().strip() or (collection / "dev.evidence.jsonl").read_text().strip():
        raise ValueError("Held rows must not enter the training-only canary")
    protocol = Path(manifest["protocol"]["path"]).resolve()
    if sha256(protocol) != manifest["protocol"]["sha256"] or sha256(protocol) != config["protocol_sha256"]:
        raise ValueError("Reviewed protocol differs from the collection protocol")
    inputs["protocol"] = {"path": str(protocol), "sha256": sha256(protocol)}
    plans = unique_index(read_jsonl(collection / "plans.jsonl"), "plan")
    decisions = unique_index(read_jsonl(collection / "decisions.jsonl"), "collector decision")
    reviews = unique_index(manifest["decisions"], "review")
    if set(plans) != set(decisions) or set(plans) != set(reviews) or len(plans) != 16:
        raise ValueError("Every attempted context requires an explicit review decision")
    if (any(plan["split"] != "train" for plan in plans.values())
            or Counter(plan["mode"] for plan in plans.values()) != MODES):
        raise ValueError("Require the declared 8/4/4 training attempt quotas")
    rows = unique_index(read_jsonl(collection / "train.jsonl"), "training")
    sides = unique_index(read_jsonl(collection / "train.evidence.jsonl"), "sidecar")
    bindings = unique_index(read_jsonl(collection / "bindings.jsonl"), "binding")
    if set(rows) != set(sides) or set(rows) != set(bindings):
        raise ValueError("Training rows, annotations and source bindings differ")
    model_accepted = {key for key, decision in decisions.items() if decision["model_accepted"]}
    expected_rows = {key + "-" + view for key in model_accepted for view in VIEWS}
    if set(rows) != expected_rows:
        raise ValueError("Collector accepted quartets must be complete and unique")
    quartets, retained_modes, alternatives = [], Counter(), set()
    for key, plan in plans.items():
        review = reviews[key]
        if (review.get("decision") not in {"admit", "quarantine"}
                or not isinstance(review.get("reason"), str) or not review["reason"].strip()):
            raise ValueError("Every review needs an explicit decision and reason")
        if review["decision"] == "quarantine":
            continue
        completeness = review.get("completeness", {})
        if (key not in model_accepted or review.get("reviewed_views") != list(VIEWS)
                or set(review.get("checks", {})) != REVIEW_CHECKS
                or any(value is not True for value in review["checks"].values())
                or type(completeness.get("exhaustive_source_review")) is not bool
                or type(completeness.get("candidate_annotations_complete")) is not bool
                or (completeness["candidate_annotations_complete"] and not completeness["exhaustive_source_review"])):
            raise ValueError("Admitted quartet lacks a complete independent source/semantic review")
        admitted = []
        for view in VIEWS:
            row, side = rows[key + "-" + view], sides[key + "-" + view]
            validate_row(row)
            if row["split"] != "train" or side.get("candidate_annotations_complete") is not False:
                raise ValueError("Require training rows and preserve incomplete teacher annotation flags")
            binding = bindings[row["id"]]
            if (binding["pair_id"] != key or binding["view_order"] != list(VIEWS)
                    or type(binding["tokens"]) is not int or not 1 <= binding["tokens"] <= 512):
                raise ValueError("Invalid complete-context binding metadata")
            values = {}
            for slot in binding["slots"]:
                start, end = slot["start"], slot["end"]
                if (slot["kind"] not in {"VALUE", "ISSUANCE", "ARG"}
                        or type(start) is not int or type(end) is not int
                        or not 0 <= start < end <= len(row["text"])
                        or row["text"][start:end] != slot["value"]):
                    raise ValueError("Source slot no longer matches normalized text")
                if slot["kind"] == "VALUE":
                    if slot["entity_key"] in values:
                        raise ValueError("Repeated value key is outside this canary contract")
                    values[slot["entity_key"]] = (start, end, slot["value"])
            for candidate_key, span in zip(side["candidate_keys"], row["spans"], strict=True):
                if values.get(candidate_key) != (span["start"], span["end"], span["text"]):
                    raise ValueError("Stable candidate key differs from the exact source value slot")
            if set(values) != set(side["candidate_keys"]):
                raise ValueError("Source value slots differ from the annotated candidate inventory")
            admitted.append((row, side))
        validate_pair_contract(plan, admitted)
        retained_modes[plan["mode"]] += 1
        if plan["mode"] == "status_referent_swap":
            alternatives.update(span["status"] for span in admitted[0][0]["spans"] if span["status"] != "current")
        quartets.append({"id": key, "mode": plan["mode"], "rows": [row for row, _ in admitted],
                         "sidecars": [side for _, side in admitted],
                         "tokens": [bindings[row["id"]]["tokens"] for row, _ in admitted],
                         "review_completeness": completeness})
    if (len(quartets) < 8 or any(retained_modes[mode] < count for mode, count in MINIMUM.items())
            or not {"old", "example", "unresolved"} <= alternatives):
        raise ValueError("Admission below frozen minimum: 8 total, 4/2/2 modes, old/example/unresolved status strata")
    return {"quartets": quartets, "inputs": inputs, "collector_tokenizer_files": config["tokenizer_files"],
            "accounting": {"attempted_quartets": 16, "model_accepted_quartets": len(model_accepted),
                           "admitted_quartets": len(quartets), "review_quarantined_quartets": 16 - len(quartets),
                           "admitted_modes": dict(retained_modes), "status_alternatives": sorted(alternatives)}}


def align_records(quartets, captured):
    """Reorder exact captured rows by stable keys, never by opaque values."""
    by_id = unique_index(captured, "captured feature")
    expected = {row["id"] for quartet in quartets for row in quartet["rows"]}
    if set(by_id) != expected:
        raise ValueError("Captured rows do not match every admitted view")
    result = []
    for quartet in quartets:
        keys = sorted(quartet["sidecars"][0]["candidate_keys"])
        records = []
        for row, side in zip(quartet["rows"], quartet["sidecars"], strict=True):
            capture = by_id[row["id"]]
            order = [side["candidate_keys"].index(key) for key in keys]
            if capture["features"].shape != (len(keys), 256):
                raise ValueError("Original span features or candidate count changed")
            if (capture["purpose"].tolist() != [PURPOSES.index(span["purpose"]) for span in row["spans"]]
                    or capture["status"].tolist() != [STATUSES.index(span["status"]) for span in row["spans"]]):
                raise ValueError("Captured candidate labels differ from source occurrence order")
            records.append({"id": row["id"], "candidate_keys": keys,
                            **{name: capture[name][order].clone() for name in ("features", "purpose", "status")}})
        result.append({"id": quartet["id"], "mode": quartet["mode"], "candidate_keys": keys,
                       "view_ids": [row["id"] for row in quartet["rows"]], "records": records,
                       "review_completeness": quartet["review_completeness"]})
    return result


def prediction_signature(predictions):
    """Discard timing only; exact span geometry, confidence and semantics remain."""
    ignored = {"latency_ms", "batch_latency_ms", "batch_size"}
    return [{key: value for key, value in row.items() if key not in ignored} for row in predictions]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--admission", type=Path, required=True)
    parser.add_argument("--parent", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve all earlier attempts; use a new output directory")
    admitted = load_admission(args.admission)
    sources = source_hashes()
    inputs = admitted["inputs"]
    if sha256(args.parent / "best.pt") != PARENT_SHA:
        raise ValueError("Canary parent differs from the frozen original checkpoint")
    inputs["parent"] = {"path": str((args.parent / "best.pt").resolve()), "sha256": PARENT_SHA}
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    model, tokenizer, checkpoint = load_checkpoint(args.parent, "cpu")
    for name, digest in checkpoint["tokenizer_files"].items():
        inputs["tokenizer:" + name] = {"path": str((args.parent / name).resolve()), "sha256": digest}
    original_tokenizer = {Path(name).name: digest for name, digest in checkpoint["tokenizer_files"].items()}
    collected_tokenizer = {Path(name).name: digest for name, digest in admitted["collector_tokenizer_files"].items()}
    if collected_tokenizer != original_tokenizer:
        raise ValueError("Collection did not use the same pinned official tokenizer")
    rows = [row for quartet in admitted["quartets"] for row in quartet["rows"]]
    lengths = [len(tokenizer.encode(row["text"]).input_ids) for row in rows]
    if lengths != [n for q in admitted["quartets"] for n in q["tokens"]] or max(lengths) > 512:
        raise ValueError("Official complete token lengths differ from the reviewed source bindings")
    require_unchanged(inputs, sources)
    args.output.mkdir(parents=True)
    metadata = {"scope": "Training-only reviewed quartet canary; not held-out evaluation",
                "complete": False, "inputs": inputs, "source_sha256": sources,
                "accounting": admitted["accounting"], "token_lengths": lengths,
                "candidate_annotations_complete": False, "full_context_gate_passed": True}
    write_json(args.output / "manifest.json", metadata)
    try:
        captured, error = encode_span_inputs(model, tokenizer, rows, device="cpu", batch_size=16)
        cached = align_records(admitted["quartets"], captured)
        # The source-only adapter cannot expose gold spans or pair labels to inference.
        baseline = prediction_signature(predict_rows(model, tokenizer,
                                      [{"id": row["id"], "text": row["text"]} for row in rows], "cpu", 16))
        if ([row["id"] for row in baseline] != [row["id"] for row in rows]
                or any(row.get("error") or row.get("window_count") != 1 for row in baseline)):
            raise ValueError("Original full-message inference failed on an admitted training view")
        require_unchanged(inputs, sources)
        torch.save({"quartets": cached, "inputs": inputs, "source_sha256": sources,
                    "accounting": admitted["accounting"], "cached_decoder_max_abs_error": error,
                    "full_context_gate_passed": True}, args.output / "features.pt")
        write_json(args.output / "original_predictions.json", baseline)
        metadata.update(complete=True, cached_decoder_max_abs_error=error,
                        artifacts_sha256={name: sha256(args.output / name)
                                          for name in ("features.pt", "original_predictions.json")})
        write_json(args.output / "manifest.json", metadata)
    except BaseException as exc:
        write_json(args.output / "aborted.json", {"complete": False, "error": type(exc).__name__, "reason": str(exc)})
        raise
    print(json.dumps({**admitted["accounting"], "max_tokens": max(lengths), "cached_decoder_max_abs_error": error}))


if __name__ == "__main__":
    main()
