"""Immutable candidate-query extensions using source-aligned raw256 memories.

No encoder, label, or rationale is consulted. Both variants retain exactly the
same pretrained memory and inherited occurrence-specific candidate metadata.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
from types import SimpleNamespace

import torch

from .evidence_inference import _complete
from .experiment import code_state, sha256, write_json
from .memory_variants import assert_same_metadata


VARIANTS = ("v2_raw256", "pretrained_raw256")
RECIPE = "complete_windows/source_token_intersection/per_window_mean/equal_window_mean/v1"


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in
            ("query_variants.py", "memory_variants.py", "evidence_inference.py", "experiment.py")}


@torch.no_grad()
def pool_candidate_queries(cache):
    """Return [occurrences,256]; exclude every interior-edge observation.

    A token contributes once when its source interval intersects the candidate.
    This is a token mean, not a character-length weighted mean. Duplicate
    observations are first pooled per complete window, then averaged equally.
    """
    memory, mask, bounds = cache["memory_features"], cache["token_mask"], cache["token_bounds"]
    text, windows = cache["text"], cache["windows"]
    if (memory.shape != (*mask.shape, 256) or memory.dtype != torch.float32
            or mask.dtype != torch.bool or bounds.shape != (*mask.shape, 2)
            or len(windows) != len(memory) or not bool(torch.isfinite(memory).all())):
        raise ValueError("Invalid raw256 source memory, masks or bounds")
    for index, window in enumerate(windows):
        start, end = window["start"], window["end"]
        valid = bounds[index][mask[index]]
        if (not 0 <= start <= end <= len(text) or
                (len(valid) and not bool(((valid[:, 0] >= start) & (valid[:, 1] <= end)
                                         & (valid[:, 0] < valid[:, 1])).all()))):
            raise ValueError("Token bounds must refer to exact source windows")
    vectors = []
    for candidate in cache["candidates"]:
        start, end = candidate["start"], candidate["end"]
        if not 0 <= start < end <= len(text) or text[start:end] != candidate["text"]:
            raise ValueError("Candidate must be an exact nonempty source interval")
        observations = []
        for index, window in enumerate(windows):
            if not _complete(SimpleNamespace(**window), start, end, len(text)):
                continue
            selected = mask[index] & (bounds[index, :, 0] < end) & (bounds[index, :, 1] > start)
            if not bool(selected.any()):
                raise ValueError("Complete candidate window has no source-overlapping tokens")
            # An interval union check rejects silent holes even if one token
            # happens to intersect a small part of the candidate.
            covered = start
            for left, right in sorted(bounds[index][selected].tolist()):
                if left > covered:
                    raise ValueError("Candidate source token coverage has a hole")
                covered = max(covered, right)
            if covered < end:
                raise ValueError("Candidate source token coverage is incomplete")
            observations.append(memory[index][selected].mean(dim=0))
        if not observations:
            raise ValueError("Candidate has no complete source window")
        vectors.append(torch.stack(observations).mean(dim=0))
    return torch.stack(vectors) if vectors else memory.new_empty((0, 256))


def replace_queries(original_memory_cache, query_memory_cache):
    """Only candidate_features may change; both sources must share metadata."""
    assert_same_metadata(original_memory_cache, query_memory_cache)
    if "error" in original_memory_cache:
        return dict(original_memory_cache)
    return {**original_memory_cache, "candidate_features": pool_candidate_queries(query_memory_cache)}


def load_parents(root, splits):
    parents = {}
    for split in splits:
        parents[split] = {}
        for variant in VARIANTS:
            path = Path(root) / variant / split / "manifest.json"
            manifest = json.loads(path.read_text())
            if (manifest["contract"]["memory_variant"] != variant
                    or manifest["contract"]["source_width"] != 256):
                raise ValueError("Parent must identify its raw256 memory source")
            ids = [record["id"] for record in manifest["documents"]]
            if len(ids) != len(set(ids)):
                raise ValueError("Duplicate parent IDs")
            parents[split][variant] = (path, manifest)
        left, right = [parents[split][variant][1] for variant in VARIANTS]
        if (left["extension_identity"] != right["extension_identity"]
                or {k: v for k, v in left["contract"].items() if k != "memory_variant"}
                != {k: v for k, v in right["contract"].items() if k != "memory_variant"}
                or [(r["id"], r.get("parent_sha256")) for r in left["documents"]]
                != [(r["id"], r.get("parent_sha256")) for r in right["documents"]]):
            raise ValueError("Paired raw memories have different parent identity or order")
    return parents


def derive_caches(parent_root, output, *, limits=None, splits=("train", "dev")):
    """Derive both arms without inference. Immutable outputs retain failures."""
    output = Path(output)
    if output.exists():
        raise ValueError("Preserve existing query-cache attempts")
    parents = load_parents(parent_root, splits)
    before = source_hashes()
    identity = {"format": 1, "recipe": RECIPE, "source_sha256": before,
                "parent_manifests": {split: {variant: {"path": str(path), "sha256": sha256(path)}
                                             for variant, (path, _) in variants.items()}
                                     for split, variants in parents.items()}}
    output.mkdir(parents=True)
    write_json(output / "config.json", {"query_extension_identity": identity,
                                       "limits": limits, "code_state": code_state(), "no_encoder_forwards": True})
    report = {"complete": False, "query_extension_identity": identity, "splits": {}}
    consumed = []
    produced = []
    for split, variants in parents.items():
        count = len(variants["pretrained_raw256"][1]["documents"])
        if limits and limits.get(split) is not None:
            count = min(count, limits[split])
        if count < 1:
            raise ValueError("Cache split must contain at least one document")
        records = {variant: [] for variant in VARIANTS}
        candidates = failures = 0
        for index in range(count):
            caches = {}
            for variant, (path, manifest) in variants.items():
                record = manifest["documents"][index]
                source = path.parent / record["file"]
                if sha256(source) != record["sha256"]:
                    raise ValueError("Parent tensor hash mismatch")
                caches[variant] = torch.load(source, map_location="cpu", weights_only=True)
                consumed.append((source, record["sha256"]))
            base = caches["pretrained_raw256"]
            candidates += len(base.get("candidates", [])); failures += int("error" in base)
            for variant in VARIANTS:
                derived = replace_queries(base, caches[variant])
                # Verify every field other than the intentional query replacement.
                assert_same_metadata(base, {**derived, "candidate_features": base.get("candidate_features")}
                                     if "candidate_features" in base else derived)
                parent_record = variants["pretrained_raw256"][1]["documents"][index]
                destination = output / variant / split / parent_record["file"]
                destination.parent.mkdir(parents=True, exist_ok=True)
                torch.save(derived, destination)
                digest = sha256(destination); produced.append((destination, digest))
                records[variant].append({"id": parent_record["id"], "file": destination.name,
                                         "sha256": digest, "parent_sha256": parent_record["sha256"],
                                         "query_parent_sha256": variants[variant][1]["documents"][index]["sha256"]})
        report["splits"][split] = {"documents": count, "candidates": candidates, "inherited_failures": failures,
                                   "unchanged_fields_verified": True, "encoder_forwards": 0}
        original_path, original_manifest = variants["pretrained_raw256"]
        for variant in VARIANTS:
            manifest = {"contract": {**original_manifest["contract"], "rows": count,
                                     "candidate_width": 256, "query_variant": variant},
                        "extension_identity": original_manifest["extension_identity"],
                        "query_extension_identity": identity,
                        "parent_manifest": {"path": str(original_path), "sha256": sha256(original_path)},
                        "documents": records[variant]}
            write_json(output / variant / split / "manifest.json", manifest)
    report["complete"] = (before == source_hashes()
                          and all(sha256(path) == digest for path, digest in consumed + produced)
                          and all(sha256(ref["path"]) == ref["sha256"]
                                  for variants in identity["parent_manifests"].values() for ref in variants.values()))
    report["parent_and_output_tensors_rehashed"] = len(consumed) + len(produced)
    write_json(output / "report.json", report)
    if not report["complete"]:
        raise RuntimeError("Query cache provenance changed; attempted artifacts preserved")
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--parents", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--train-limit", type=int)
    parser.add_argument("--dev-limit", type=int)
    parser.add_argument("--oracle-dev-only", action="store_true", help="Diagnostic gold-injected cache only; never extraction evaluation")
    args = parser.parse_args()
    torch.set_num_threads(2)
    report = derive_caches(args.parents, args.output,
                           limits={"train": args.train_limit, "dev": args.dev_limit},
                           splits=("oracle_dev",) if args.oracle_dev_only else ("train", "dev"))
    print(json.dumps({"complete": report["complete"], "splits": report["splits"]}))


if __name__ == "__main__":
    main()
