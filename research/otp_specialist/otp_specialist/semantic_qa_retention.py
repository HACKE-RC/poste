"""Frozen QA readouts after OTP adaptation; diagnostic only, no optimization."""
from __future__ import annotations

import json
from pathlib import Path

import torch

from . import semantic_otp_transfer as base
from .experiment import read_rows, sha256, write_json
from .semantic_qa_train import MODEL_KIND, QAModel, evaluate


ARMS = ("original", "fresh_pointer", "retained_pointer")


def transplant(qa, post, *, adapted_pointer=False):
    """Preserve a native QA head unless the coupled-readout case is explicit."""
    if (qa.get("model_kind") != MODEL_KIND or post.get("model_kind") != "semantic_otp_pointer_v1"
            or post.get("transfer_arm") not in ARMS
            or post.get("model_config", {}).get("hf_config") != qa["backbone_config"]
            or post.get("pointer_config") != qa["head_config"]):
        raise ValueError("QA/OTP checkpoint architecture or identity differs")
    if adapted_pointer and post["transfer_arm"] != "retained_pointer":
        raise ValueError("Coupled readout is registered only for the retained pointer")
    initial = qa["model_state"]
    source = {k: v for k, v in post["model_state"].items() if k.startswith(("backbone.", "pointer."))}
    if set(source) != set(initial) or not any(k.startswith("pointer.") for k in initial):
        raise ValueError("Native QA encoder/head tensor inventory differs")
    for key in initial:
        a, b = initial[key], source[key]
        if (a.shape != b.shape or a.dtype != b.dtype
                or not torch.isfinite(a).all() or not torch.isfinite(b).all()):
            raise ValueError("Invalid retention source tensor: " + key)
    return {k: source[k] if k.startswith("backbone.") or adapted_pointer else v for k, v in initial.items()}


def paired(reference, current):
    if ([r["id"] for r in reference] != [r["id"] for r in current]
            or len({r["id"] for r in current}) != len(current)):
        raise ValueError("Native QA reference/prediction IDs do not join exactly")
    result = {}
    for label, indices in (("all", range(len(reference))),
                           ("answerable", [i for i, r in enumerate(reference) if not r["is_impossible"]]),
                           ("impossible", [i for i, r in enumerate(reference) if r["is_impossible"]])):
        attempted = scored = before = after = wins = losses = 0
        for i in indices:
            a, b = reference[i], current[i]
            if a["is_impossible"] != b["is_impossible"] or a["group_id"] != b["group_id"]:
                raise ValueError("Native QA labels or groups changed")
            attempted += 1
            if a.get("error") or b.get("error"):
                continue
            scored += 1
            left, right = bool(a["char_exact"]), bool(b["char_exact"])
            before += left
            after += right
            wins += right and not left
            losses += left and not right
        result[label] = {"attempted": attempted, "scored": scored, "unscored": attempted - scored,
                         "before_exact": before, "after_exact": after, "wins": wins, "losses": losses}
    return result


def run_retention(qa_checkpoint_path, qa_manifest_path, qa_dev_path, post_checkpoint_paths, output, *, qa_protocol_path):
    """Four GPU diagnostics on the same already-viewed native TRAIN-derived rows.

    Frozen-head changes measure readout compatibility, not information erasure.
    The fourth case measures the jointly adapted retained encoder and head.
    """
    paths = [Path(p) for p in (qa_checkpoint_path, qa_manifest_path, qa_dev_path, qa_protocol_path)]
    qa_checkpoint_path, qa_manifest_path, qa_dev_path, qa_protocol_path = paths
    output = Path(output)
    if output.exists() or not torch.cuda.is_available() or tuple(post_checkpoint_paths) != ARMS:
        raise ValueError("Require unused output, CUDA and the three registered ordered arms")
    manifest = json.loads(qa_manifest_path.read_text())
    protocol = json.loads(qa_protocol_path.read_text())
    if (manifest["protocol_sha256"] != sha256(qa_protocol_path)
            or manifest["input_sha256"].get(str(qa_dev_path)) != sha256(qa_dev_path)):
        raise ValueError("QA protocol/diagnostic data changed")
    base.verify(manifest["input_sha256"] | manifest["source_sha256"])
    completion_path = qa_checkpoint_path.parent / "completion.json"
    reference_path = qa_checkpoint_path.parent / "after" / "predictions.jsonl"
    completion = json.loads(completion_path.read_text())
    if (completion.get("complete") is not True or completion.get("smoke") is not False
            or completion["artifacts"].get("final.pt") != sha256(qa_checkpoint_path)
            or completion["artifacts"].get("after/predictions.jsonl") != sha256(reference_path)):
        raise ValueError("Require completed fixed native QA final and its saved reference predictions")
    bound = {str(p): sha256(p) for p in [*paths, completion_path, reference_path, *map(Path, post_checkpoint_paths.values())]}
    qa = torch.load(qa_checkpoint_path, map_location="cpu", weights_only=True)
    if qa["protocol_sha256"] != manifest["protocol_sha256"] or qa["step"] != protocol["training"]["updates"]:
        raise ValueError("QA checkpoint protocol or fixed step differs")
    rows, reference = read_rows(qa_dev_path), read_rows(reference_path)
    if len(rows) != protocol["evaluation"]["dev_rows"] or [r["id"] for r in rows] != [r["id"] for r in reference]:
        raise ValueError("Reference diagnostic row set differs")
    if any(r.get("error") for r in reference):
        raise ValueError("Native QA reference contains unscored predictions")
    output.mkdir(parents=True)
    results = {}
    cases = [(arm + "_frozen_qa_head", arm, False) for arm in ARMS]
    cases.append(("retained_pointer_adapted_qa_head", "retained_pointer", True))
    for name, arm, adapted in cases:
        post = torch.load(post_checkpoint_paths[arm], map_location="cpu", weights_only=True)
        if post["transfer_arm"] != arm:
            raise ValueError("Post-adaptation arm path has the wrong checkpoint")
        state = transplant(qa, post, adapted_pointer=adapted)
        model = QAModel(qa["backbone_config"], qa["head_config"])
        model.load_state_dict(state, strict=True)
        digests = {prefix: base.digest_state({k: v for k, v in state.items() if k.startswith(prefix + ".")})
                   for prefix in ("backbone", "pointer")}
        model.cuda()
        metrics = evaluate(model, rows, output / name, manifest, protocol)
        current = read_rows(output / name / "predictions.jsonl")
        results[name] = {"metrics": metrics, "paired": paired(reference, current), "state_sha256": digests,
                         "adapted_pointer": adapted, "encoder_source": str(post_checkpoint_paths[arm])}
        write_json(output / "results.json", results)
        del model, state, post
        torch.cuda.empty_cache()
    base.verify(bound)
    errors = sum(r["metrics"]["groups"]["all"]["errors"] for r in results.values())
    attempted = len(rows) * len(cases)
    result = {"complete": errors == 0, "evaluation_errors": errors, "attempted": attempted,
              "scored": attempted - errors, "cpu_model_calls": 0, "training_updates": 0,
              "baseline": {"path": str(reference_path), "rows": len(reference)}, "results": results,
              "input_sha256": bound, "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()},
              "limit": "Frozen readout compatibility and coupled QA retention, not proof of semantic information erasure or OTP generalization"}
    write_json(output / "completion.json", result)
    return result
