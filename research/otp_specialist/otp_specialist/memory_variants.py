"""Immutable raw256 whole-source memory extensions for matched evidence heads.

This is a diagnostic dual-encoder experiment. Existing V2 candidates, proposal
scores and candidate192 vectors stay fixed. No gold rationale or candidate field
is passed to either semantic encoder. Full cached windows are always preserved.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import shutil
import time

import torch
from torch.nn.utils.rnn import pad_sequence

from .evidence_inference import _token_coordinates
from .experiment import code_state, sha256, write_json
from .inference import load_checkpoint
from .pretrained import ETTIN_MODEL_ID, ETTIN_REVISION
from .representation_probe import _resolve, cached_pretrained_weights


VARIANTS = ("v2_raw256", "pretrained_raw256")
SOURCE_FILES = ("memory_variants.py", "representation_probe.py", "evidence_inference.py",
                "pretrained.py", "model.py", "inference.py", "tokenization.py",
                "source_alignment.py", "experiment.py")


def assert_same_metadata(parent, derived):
    """Recursive exact comparison of every field except memory_features."""
    def same(left, right):
        if isinstance(left, torch.Tensor):
            return (isinstance(right, torch.Tensor) and left.dtype == right.dtype
                    and left.shape == right.shape and torch.equal(left, right))
        if type(left) is not type(right):
            return False
        if isinstance(left, dict):
            return left.keys() == right.keys() and all(same(value, right[key]) for key, value in left.items())
        if isinstance(left, (tuple, list)):
            return len(left) == len(right) and all(same(a, b) for a, b in zip(left, right, strict=True))
        return left == right
    if parent.keys() != derived.keys() or not all(same(value, derived[key]) for key, value in parent.items()
                                                if key != "memory_features"):
        raise ValueError("Derived cache changed parent metadata or candidate features")


@torch.no_grad()
def encode_memories(parent, model, pretrained, tokenizer, *, device="cpu", window_batch_size=32,
                    check_projected=True):
    """Same full windows and source coordinates; no gold/sidecar model input."""
    if window_batch_size < 1:
        raise ValueError("Window batch size must be positive")
    text, windows = parent["text"], parent["windows"]
    vectors = {variant: [] for variant in VARIANTS}
    maximum_error = 0. if check_projected else None
    for offset in range(0, len(windows), window_batch_size):
        part = windows[offset:offset + window_batch_size]
        if any(not 0 <= w["start"] <= w["end"] <= len(text)
               or (w["start"] == w["end"] and text) for w in part):
            raise ValueError("Invalid stored source window")
        batch = tokenizer.encode_batch([text[w["start"]:w["end"]] for w in part], device=device)
        current = model.encode(batch)
        original = pretrained(input_ids=batch["input_ids"], attention_mask=batch["attention_mask"]).last_hidden_state
        for local, window in enumerate(part):
            index = offset + local
            source = batch["metadata"][local]
            # encode_document retains one masked storage position for empty
            # tokenizers without CLS/SEP, even though attention sums to zero.
            tokens = max(1, int(batch["attention_mask"][local].sum()))
            mapping = batch["byte_to_token"][local, :len(source.utf8_bytes)].cpu().tolist()
            positions, mask, bounds = _token_coordinates(source, mapping, tokens, window["start"], len(text))
            if (not torch.equal(mask, parent["token_mask"][index, :tokens])
                    or not torch.equal(bounds, parent["token_bounds"][index, :tokens])
                    or not torch.equal(positions, parent["token_positions"][index, :tokens])
                    or bool(parent["token_mask"][index, tokens:].any())):
                raise ValueError("Re-encoding changed source coordinates, positions or masks")
            if check_projected:
                actual = current.projected_semantic[local, :tokens].float().cpu()
                difference = float((actual[mask] - parent["memory_features"][index, :tokens][mask]).abs().max()) if mask.any() else 0.
                maximum_error = max(maximum_error, difference)
                if difference > .001:
                    raise ValueError("Cached64 parity exceeds 0.001 absolute error")
            for variant, tensor in zip(VARIANTS, (current.semantic_features, original), strict=True):
                vectors[variant].append(tensor[local, :tokens].detach().float().cpu())
    results = {variant: pad_sequence(values, batch_first=True) for variant, values in vectors.items()}
    for memory in results.values():
        if memory.shape != (*parent["token_mask"].shape, 256) or not torch.isfinite(memory).all():
            raise ValueError("Derived memory must be finite float32 [windows,tokens,256]")
    return results, maximum_error


def parent_manifests(cache_run, checkpoint_hash):
    completion = json.loads((Path(cache_run) / "completion.json").read_text())
    result = {}
    for split in ("train", "dev"):
        reference = completion["cache_manifests"][split]
        path = _resolve(reference["path"])
        if sha256(path) != reference["sha256"]:
            raise ValueError("Parent manifest hash mismatch")
        manifest = json.loads(path.read_text())
        if (manifest["contract"]["backbone_sha256"] != checkpoint_hash
                or manifest["contract"]["split"] != split):
            raise ValueError("Parent checkpoint/split mismatch")
        ids = [record["id"] for record in manifest["documents"]]
        if len(set(ids)) != len(ids):
            raise ValueError("Duplicate parent document ID")
        result[split] = (path, manifest)
    return result


def reuse_records(directory, variant, split, identity):
    if directory is None:
        return None, {}
    path = Path(directory) / variant / split / "manifest.json"
    manifest = json.loads(path.read_text())
    if manifest["extension_identity"] != identity or manifest["contract"]["memory_variant"] != variant:
        raise ValueError("Reusable cache has a different immutable extension identity")
    return path.parent, {record["id"]: record for record in manifest["documents"]}


def extend_split(split, parent_path, parent_manifest, selected, output, identity,
                 model, pretrained, tokenizer, *, reuse=None, device="cpu", window_batch_size=32,
                 parity_documents=2):
    directories, records, old = {}, {}, {}
    for variant in VARIANTS:
        directories[variant] = Path(output) / variant / split
        directories[variant].mkdir(parents=True, exist_ok=False)
        records[variant] = []
        old[variant] = reuse_records(reuse, variant, split, identity)
    counts = {"attempted_documents": len(selected), "encoded_documents": 0, "reused_documents": 0,
              "inherited_error_documents": 0, "source_windows": 0, "source_tokens": 0,
              "encoded_windows_per_encoder": 0, "forward_batches_per_encoder": 0,
              "parent_file_bytes": 0, "output_file_bytes": dict.fromkeys(VARIANTS, 0),
              "output_memory_tensor_bytes": dict.fromkeys(VARIANTS, 0), "parity_checked_documents": 0,
              "cached64_max_abs_error": 0.}
    started = time.perf_counter()
    for number, record in enumerate(selected):
        parent_file = parent_path.parent / record["file"]
        if sha256(parent_file) != record["sha256"]:
            raise ValueError("Parent document hash mismatch")
        parent = torch.load(parent_file, map_location="cpu", weights_only=True)
        counts["parent_file_bytes"] += parent_file.stat().st_size
        prior = [old[variant][1].get(record["id"]) for variant in VARIANTS]
        if any(prior) and not all(prior):
            raise ValueError("Both reusable variants must contain the same selected document")
        inherited_error = "error" in parent
        if prior[0]:
            derived = {}
            for variant, previous in zip(VARIANTS, prior, strict=True):
                path = old[variant][0] / previous["file"]
                if (previous["parent_sha256"] != record["sha256"] or sha256(path) != previous["sha256"]):
                    raise ValueError("Reusable derived document integrity mismatch")
                derived[variant] = torch.load(path, map_location="cpu", weights_only=True)
                assert_same_metadata(parent, derived[variant])
            counts["reused_documents"] += 1
        elif inherited_error:
            derived = {variant: dict(parent) for variant in VARIANTS}
        else:
            check = counts["parity_checked_documents"] < parity_documents
            memories, error = encode_memories(parent, model, pretrained, tokenizer, device=device,
                                              window_batch_size=window_batch_size, check_projected=check)
            derived = {variant: {**parent, "memory_features": memories[variant]} for variant in VARIANTS}
            counts["encoded_documents"] += 1
            counts["encoded_windows_per_encoder"] += len(parent["windows"])
            counts["forward_batches_per_encoder"] += (len(parent["windows"]) + window_batch_size - 1) // window_batch_size
            if check:
                counts["parity_checked_documents"] += 1
                counts["cached64_max_abs_error"] = max(counts["cached64_max_abs_error"], error)
        counts["inherited_error_documents"] += int(inherited_error)
        if not inherited_error:
            counts["source_windows"] += len(parent["windows"])
            counts["source_tokens"] += int(parent["token_mask"].sum())
        for variant, previous in zip(VARIANTS, prior, strict=True):
            value = derived[variant]
            assert_same_metadata(parent, value)
            path = directories[variant] / record["file"]
            if previous:
                shutil.copyfile(old[variant][0] / previous["file"], path)
                if sha256(path) != previous["sha256"]:
                    raise ValueError("Reusable file changed during copy")
            else:
                torch.save(value, path)
            if not inherited_error:
                memory = value["memory_features"]
                if memory.dtype != torch.float32 or memory.shape != (*parent["token_mask"].shape, 256):
                    raise ValueError("Unexpected derived memory shape or dtype")
                counts["output_memory_tensor_bytes"][variant] += memory.numel() * memory.element_size()
            counts["output_file_bytes"][variant] += path.stat().st_size
            records[variant].append({"id": record["id"], "file": path.name, "sha256": sha256(path),
                                     "parent_sha256": record["sha256"]})
        if sha256(parent_file) != record["sha256"]:
            raise ValueError("Parent document changed during extension")
        if (number + 1) % 100 == 0:
            print(json.dumps({"split": split, "completed_documents": number + 1}), flush=True)
    if device.startswith("cuda"):
        torch.cuda.synchronize()
    counts["encoding_copy_serialization_wall_seconds"] = time.perf_counter() - started
    manifests = {}
    for variant in VARIANTS:
        contract = {**parent_manifest["contract"], "rows": len(selected), "source_width": 256, "memory_variant": variant}
        path = directories[variant] / "manifest.json"
        write_json(path, {"contract": contract, "extension_identity": identity, "documents": records[variant],
                          "parent_manifest": {"path": str(parent_path), "sha256": identity["parent_manifests"][split]}})
        manifests[variant] = {"path": str(path), "sha256": sha256(path)}
    return counts, manifests


def main():
    from transformers import AutoModel

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--backbone", type=Path, required=True)
    parser.add_argument("--cache-run", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--reuse", type=Path)
    parser.add_argument("--train-limit", type=int, default=32)
    parser.add_argument("--dev-limit", type=int, default=16)
    parser.add_argument("--window-batch-size", type=int, default=32)
    parser.add_argument("--parity-documents", type=int, default=2)
    parser.add_argument("--device", default="cuda")
    args = parser.parse_args()
    if args.output.exists() or min(args.train_limit, args.dev_limit, args.window_batch_size, args.parity_documents) < 1:
        parser.error("Use a new output directory and positive limits")
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    checkpoint_hash = sha256(args.backbone / "best.pt")
    parents = parent_manifests(args.cache_run, checkpoint_hash)
    weights = cached_pretrained_weights()
    identity = {"format": 1, "checkpoint_sha256": checkpoint_hash,
                "pretrained_model_id": ETTIN_MODEL_ID, "pretrained_revision": ETTIN_REVISION,
                "pretrained_weights_sha256": sha256(weights),
                "parent_manifests": {split: sha256(path) for split, (path, _) in parents.items()},
                "source_sha256": {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_FILES}}
    selected = {split: manifest["documents"][:limit] for (split, (_, manifest)), limit
                in zip(parents.items(), (args.train_limit, args.dev_limit), strict=True)}
    args.output.mkdir(parents=True)
    write_json(args.output / "selection.json", {"created_utc": datetime.now(timezone.utc).isoformat(),
               "selection": "First declared manifest rows; fixed before model loading, no labels or model scores used",
               "selected": {split: [r["id"] for r in records] for split, records in selected.items()},
               "identity": identity})
    try:
        model, tokenizer, checkpoint = load_checkpoint(args.backbone, args.device)
        if (checkpoint.get("model_kind") != "ettin" or model.config.revision != ETTIN_REVISION
                or model.config.model_id != ETTIN_MODEL_ID):
            raise ValueError("Expected pinned V2 Ettin checkpoint")
        model.eval().requires_grad_(False)
        pretrained = AutoModel.from_pretrained(ETTIN_MODEL_ID, revision=ETTIN_REVISION, local_files_only=True,
                                               trust_remote_code=False, attn_implementation="sdpa")
        pretrained.to(args.device).eval().requires_grad_(False)
        if args.device.startswith("cuda"):
            torch.cuda.synchronize()
            torch.cuda.reset_peak_memory_stats()
        report = {"scope": "Whole-source memory-only diagnostic; fixed V2 candidates, dual-encoder original branch; no shipping/accuracy claim",
                  "code_state": code_state(), "identity": identity, "selection_sha256": sha256(args.output / "selection.json"),
                  "torch_version": str(torch.__version__), "device": args.device,
                  "window_batch_size": args.window_batch_size, "parity_documents_per_split": args.parity_documents,
                  "reuse": str(args.reuse) if args.reuse else None, "splits": {}, "manifests": {},
                  "timing_scope": "Encoding, validation, disk copies and serialization after model load; not an isolated deployment benchmark"}
        for split, (path, manifest) in parents.items():
            report["splits"][split], report["manifests"][split] = extend_split(
                split, path, manifest, selected[split], args.output, identity, model, pretrained, tokenizer,
                reuse=args.reuse, device=args.device, window_batch_size=args.window_batch_size,
                parity_documents=args.parity_documents)
            write_json(args.output / "progress.json", report)
        unchanged = (sha256(args.backbone / "best.pt") == checkpoint_hash and sha256(weights) == identity["pretrained_weights_sha256"]
                     and all(sha256(path) == identity["parent_manifests"][split] for split, (path, _) in parents.items())
                     and all(sha256(Path(__file__).with_name(name)) == digest for name, digest in identity["source_sha256"].items()))
        if not unchanged:
            raise ValueError("Source or parent manifest changed during extension")
        report["sources_and_parent_files_unchanged"] = True
        report["all_nonmemory_fields_equal"] = True
        report["peak_cuda_allocated_bytes"] = torch.cuda.max_memory_allocated() if args.device.startswith("cuda") else None
        report["peak_cuda_reserved_bytes"] = torch.cuda.max_memory_reserved() if args.device.startswith("cuda") else None
        write_json(args.output / "report.json", report)
        print(json.dumps(report["splits"], indent=2))
    except BaseException as error:
        write_json(args.output / "failure.json", {"type": type(error).__name__, "error": str(error)})
        raise


if __name__ == "__main__":
    main()
