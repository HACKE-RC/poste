"""Frozen QA readouts after OTP adaptation; diagnostic only, no optimization."""
from __future__ import annotations

import json
from pathlib import Path

import torch

from . import semantic_otp_transfer as base
from .experiment import read_rows, sha256, write_json
from .semantic_qa_interaction import MODEL_KIND, InteractionQAModel
from .semantic_qa_interaction_train import evaluate
from .semantic_qa_retention import paired


ARMS = ("original", "fresh_pointer", "retained_pointer")


def transplant(qa, post, *, adapted_pointer=False):
    """Preserve a native QA head unless the coupled-readout case is explicit."""
    if (qa.get("model_kind") != MODEL_KIND or post.get("model_kind") != "semantic_otp_interaction_v1"
            or qa.get("mode") not in ("independent", "memory") or post.get("mode") != qa["mode"]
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


def run_retention(qa_checkpoint_path, qa_manifest_path, qa_dev_path, post_checkpoint_paths, output, *, qa_protocol_path, qa_completion_path, mode):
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
    completion_path = Path(qa_completion_path)
    if mode not in ("independent", "memory"):
        raise ValueError("Require explicit registered native interaction mode")
    reference_path = qa_checkpoint_path.parent / "after" / "predictions.jsonl"
    ranked_path = qa_checkpoint_path.parent / "after" / "forced_nonnull.jsonl"
    completion = json.loads(completion_path.read_text())
    if (completion.get("complete") is not True or completion.get("smoke") is not False
            or completion["artifacts"].get(mode + "/final.pt") != sha256(qa_checkpoint_path)
            or completion["artifacts"].get(mode + "/after/predictions.jsonl") != sha256(reference_path)
            or completion["artifacts"].get(mode + "/after/forced_nonnull.jsonl") != sha256(ranked_path)):
        raise ValueError("Require completed fixed native QA final and its saved reference predictions")
    bound = {str(p): sha256(p) for p in [*paths, completion_path, reference_path, ranked_path, *map(Path, post_checkpoint_paths.values())]}
    qa = torch.load(qa_checkpoint_path, map_location="cpu", weights_only=True)
    if (qa["protocol_sha256"] != manifest["protocol_sha256"] or qa["step"] != protocol["training"]["updates"]
            or qa.get("cumulative_step") != 6000 or qa.get("mode") != mode or qa.get("null_index") != 0):
        raise ValueError("QA checkpoint protocol or fixed step differs")
    rows, reference = read_rows(qa_dev_path), read_rows(reference_path)
    ranked_reference = read_rows(ranked_path)
    if [r["id"] for r in ranked_reference] != [r["id"] for r in reference] or any(r.get("error") for r in ranked_reference):
        raise ValueError("Native QA forced-ranking reference is incomplete")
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
        model = InteractionQAModel(qa["backbone_config"], qa["head_config"], mode=mode)
        model.load_state_dict(state, strict=True)
        digests = {prefix: base.digest_state({k: v for k, v in state.items() if k.startswith(prefix + ".")})
                   for prefix in ("backbone", "pointer")}
        model.cuda()
        metrics = evaluate(model, rows, output / name, manifest, protocol)
        current = read_rows(output / name / "predictions.jsonl")
        results[name] = {"metrics": metrics, "paired": paired(reference, current),
                         "forced_paired": paired(ranked_reference, read_rows(output / name / "forced_nonnull.jsonl")),
                         "state_sha256": digests, "mode": mode,
                         "adapted_pointer": adapted, "encoder_source": str(post_checkpoint_paths[arm])}
        write_json(output / "results.json", results)
        del model, state, post
        torch.cuda.empty_cache()
    base.verify(bound)
    errors = sum(r["metrics"]["normal"]["groups"]["all"]["errors"] for r in results.values())
    rank_errors = sum(r["metrics"]["forced_nonnull"]["groups"]["all"]["errors"] for r in results.values())
    attempted = len(rows) * len(cases)
    result = {"complete": errors == 0 and rank_errors == 0, "evaluation_errors": errors, "ranking_errors": rank_errors, "attempted": attempted,
              "scored": attempted - errors, "cpu_model_calls": 0, "training_updates": 0,
              "baseline": {"path": str(reference_path), "forced_path": str(ranked_path), "rows": len(reference), "mode": mode}, "results": results,
              "input_sha256": bound, "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()},
              "limit": "Frozen readout compatibility and coupled QA retention, not proof of semantic information erasure or OTP generalization"}
    write_json(output / "completion.json", result)
    return result
