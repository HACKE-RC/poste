"""Preregistered2048-token quality comparison against audited512 controls."""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path

import torch

from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json
from .inference import load_checkpoint
from .retained_decoder_evaluate import (DATASETS, accounting, capture_checkpoint, capture_dataset,
                                       digest_json, evaluate_dataset, runtime_hashes, verify_files)

AUDITS = {
    "artifacts/retained-decoder-strong-independent-recount.json": "2bb8c953d95adbdd75a4ea2f763f4139155b1c40e231e76bc24f9da84394543c",
    "artifacts/retained-decoder-strong-independent-source-audit-v3.json": "f87b1d1ab4c2f13f4fcc661c7f8b02336bf718b756fdec470eeaa59e09a29139",
}


def sources():
    return {**runtime_hashes(), Path(__file__).name: sha256(Path(__file__))}


def read_json(path):
    return json.loads(Path(path).read_text())


def validate_control_pass(campaign, item, directory, rows, metadata, model):
    """Bind all three saved outputs, source/model identity and original settings."""
    target = Path(directory) / item["model"] / item["dataset"]
    pred, metric, provenance = (target.with_suffix(s) for s in (".jsonl", ".metrics.json", ".provenance.json"))
    if (item["status"] != "complete" or sha256(pred) != item["predictions_sha256"]
            or sha256(provenance) != item["provenance_sha256"]):
        raise ValueError("Frozen control prediction/provenance differs from campaign")
    recorded = read_json(provenance)
    if (not recorded["complete"] or recorded["max_tokens"] != 512 or recorded["overlap_tokens"] != 64
            or recorded["threshold"] != .5 or recorded["batch_size"] != 16
            or recorded["dataset"] != metadata or recorded["model"] != model
            or recorded["runtime_before"] != campaign["runtime_before"]
            or recorded["runtime_after"] != campaign["runtime_after"]
            or recorded["frozen_artifacts"] != campaign["frozen_artifacts"]
            or recorded["predictions_sha256"] != sha256(pred) or recorded["metrics_sha256"] != sha256(metric)):
        raise ValueError("Frozen control metadata, metrics or512-token policy differs")
    predictions = read_rows(pred)
    if not accounting(rows, predictions)["complete"]:
        raise ValueError("Frozen control has incomplete prediction identities")
    metrics = evaluate_predictions(rows, predictions, threshold=.5)
    if metrics["summary"] != read_json(metric)["summary"] or metrics["summary"] != item["summary"]:
        raise ValueError("Frozen control metric recount disagrees")
    if metrics["run_errors"] or any(e["proposal_errors"] for e in metrics["examples"]):
        raise ValueError("Frozen control has invalid prediction/proposal records")
    return predictions, {str(p.resolve()): sha256(p) for p in (pred, metric, provenance)}


def prepare(root, protocol_path):
    root, protocol_path = Path(root), Path(protocol_path)
    protocol = read_json(protocol_path)
    settings = protocol["new_inference"]
    if (settings["window_cap"], settings["overlap_tokens"], settings["batch_size"], settings["threshold"]) != (2048, 64, 16, .5):
        raise ValueError("Unexpected context experiment settings")
    control_path = root / protocol["frozen_control"]["campaign"]
    if sha256(control_path) != protocol["frozen_control"]["sha256"]:
        raise ValueError("Frozen control campaign hash changed")
    control = read_json(control_path)
    if not control["complete"] or control["runtime_before"] != control["runtime_after"]:
        raise ValueError("Frozen control did not finish its source checks")
    files = {str(control_path.resolve()): sha256(control_path), str(protocol_path.resolve()): sha256(protocol_path)}
    files.update(control["frozen_artifacts"])
    for name, digest in AUDITS.items():
        files[str((root / name).resolve())] = digest
    verify_files(files)
    snapshot = read_json(root / "artifacts/retained-decoder-strong-independent-source-audit-v3.json")
    recount = read_json(root / "artifacts/retained-decoder-strong-independent-recount.json")
    if (not snapshot["complete"] or snapshot["campaign_sha256"] != sha256(control_path)
            or snapshot["runtime_sha256"] != control["runtime_before"]
            or recount["campaign_sha256"] != sha256(control_path)):
        raise ValueError("Independent audit does not bind this control runtime")
    # Only the evaluation adapter changed to accept the registered cap. Every
    # actual inference, model, tokenizer and scoring dependency must match.
    for name, digest in control["runtime_before"].items():
        if name != "retained_decoder_evaluate.py" and sha256(Path(__file__).with_name(name)) != digest:
            raise ValueError(f"Inference source differs from frozen control: {name}")
    datasets = {}
    if set(control["datasets"]) != set(DATASETS):
        raise ValueError("Frozen dataset set differs")
    for name, previous in control["datasets"].items():
        rows, metadata = capture_dataset(previous["path"], previous["sha256"], previous["source_rows"], previous["selected_rows"])
        if metadata != previous:
            raise ValueError("Ordered development selection changed")
        datasets[name] = (rows, metadata)
    models, predictions = {}, {}
    for name, expected in protocol["models"].items():
        old = control["models"][name]
        if Path(old["directory"]).resolve() != (root / expected["directory"]).resolve() or old["checkpoint_sha256"] != expected["sha256"]:
            raise ValueError("Model is not the fixed control checkpoint")
        adaptation = old["retained_decoder_adaptation"]
        record = capture_checkpoint(old["directory"], expected["sha256"], arm=name,
                                    parent_sha=adaptation["parent_sha256"] if adaptation else None,
                                    config_sha=adaptation["config_sha256"] if adaptation else None,
                                    expected_steps=old["adaptation_steps"])
        if record != old:
            raise ValueError("Model/tokenizer metadata changed")
        models[name] = record
        for dataset, (rows, metadata) in datasets.items():
            matches = [p for p in control["passes"] if p["model"] == name and p["dataset"] == dataset]
            if len(matches) != 1:
                raise ValueError("Missing or duplicate frozen control pass")
            predictions[name, dataset], bound = validate_control_pass(control, matches[0], control_path.parent, rows, metadata, old)
            files.update(bound)
    if sum(len(rows) for rows, _ in datasets.values()) * len(models) != protocol["evaluation"]["expected_new_predictions"]:
        raise ValueError("Expected prediction denominator differs")
    files.update({str(Path(__file__).with_name(name).resolve()): digest for name, digest in sources().items()})
    return protocol, models, datasets, predictions, files


def lengths_for(rows, tokenizer):
    result = {row["id"]: len(tokenizer.encode(row["text"]).input_ids) for row in rows}
    if any(count < 1 or count > 2048 for count in result.values()):
        raise ValueError("Registered complete-message2048-token feasibility gate failed")
    return result


def compare_predictions(rows, control, changed, lengths):
    """All gold rows remain in slices; interval comparisons preserve occurrences."""
    if set(lengths) != {row["id"] for row in rows}:
        raise ValueError("Token-length selection does not cover every gold row")
    control_index = {p["id"]: p for p in control}
    changed_index = {p["id"]: p for p in changed}
    summaries = {}
    for name, keep in (("all", lambda n: True), ("short_le512", lambda n: n <= 512), ("long_gt512", lambda n: n > 512)):
        subset = [r for r in rows if keep(lengths[r["id"]])]
        ids = {r["id"] for r in subset}
        before = evaluate_predictions(subset, [p for p in control if p["id"] in ids], threshold=.5)
        after = evaluate_predictions(subset, [p for p in changed if p["id"] in ids], threshold=.5)
        paired = {"candidate_only_correct": 0, "reference_only_correct": 0, "both_correct": 0, "both_wrong": 0,
                  "action_value_sets_changed": 0, "wrong_nonempty_removed": 0, "wrong_nonempty_introduced": 0,
                  "complete_candidate_intervals_changed_messages": 0, "complete_candidate_intervals_added": 0,
                  "complete_candidate_intervals_removed": 0, "all_proposal_intervals_changed_messages": 0,
                  "shared_complete_intervals": 0, "shared_complete_max_score_difference": 0.}
        for a, b in zip(before["examples"], after["examples"], strict=True):
            assert a["id"] == b["id"]
            paired["both_correct" if a["correct"] and b["correct"] else
                   "reference_only_correct" if a["correct"] else "candidate_only_correct" if b["correct"] else "both_wrong"] += 1
            paired["action_value_sets_changed"] += a["predicted_values"] != b["predicted_values"]
            aw, bw = bool(a["predicted_values"]) and not a["correct"], bool(b["predicted_values"]) and not b["correct"]
            paired["wrong_nonempty_removed"] += aw and not bw
            paired["wrong_nonempty_introduced"] += bw and not aw
            pa, pb = control_index.get(a["id"], {}), changed_index.get(a["id"], {})
            def intervals(prediction, field):
                return {(s["start"], s["end"], s["text"]): s for s in prediction.get(field, [])}
            ca, cb = intervals(pa, "spans"), intervals(pb, "spans")
            ka, kb = ca.keys(), cb.keys()
            paired["complete_candidate_intervals_changed_messages"] += ka != kb
            paired["complete_candidate_intervals_added"] += len(kb - ka)
            paired["complete_candidate_intervals_removed"] += len(ka - kb)
            paired["all_proposal_intervals_changed_messages"] += intervals(pa, "proposals").keys() != intervals(pb, "proposals").keys()
            paired["shared_complete_intervals"] += len(ka & kb)
            for key in ka & kb:
                paired["shared_complete_max_score_difference"] = max(paired["shared_complete_max_score_difference"], abs(ca[key]["score"] - cb[key]["score"]))
        summaries[name] = {"control": before["summary"], "changed": after["summary"], "paired": paired}
    return summaries


def run(root, output, protocol_path, *, device="cuda", threads=4):
    output = Path(output)
    if output.exists():
        raise ValueError("Preserve previous context experiment attempts")
    protocol, models, datasets, controls, frozen = prepare(root, protocol_path)
    runtime = sources()
    output.mkdir(parents=True)
    campaign = {"complete": False, "started_utc": datetime.now(timezone.utc).isoformat(), "code_state": code_state(),
                "protocol": str(Path(protocol_path).resolve()), "protocol_sha256": sha256(protocol_path),
                "runtime_before": runtime, "frozen_artifacts": frozen, "models": models,
                "datasets": {name: m for name, (_, m) in datasets.items()},
                "expected_new_predictions": 3248, "new_inference": protocol["new_inference"],
                "control_runtime_note": "Historical evaluator is audit-bound; only evaluation adapters differ. Actual inference dependencies match control.",
                "passes": [{"model": m, "dataset": d, "status": "pending", "expected_rows": len(rows)}
                           for m in models for d, (rows, _) in datasets.items()]}
    write_json(output / "campaign.json", campaign)
    try:
        reference_lengths = None
        for name, record in models.items():
            verify_files(frozen)
            model, tokenizer, _ = load_checkpoint(record["directory"], device)
            if any(p.is_floating_point() and p.dtype != torch.float32 for p in model.parameters()):
                raise ValueError("Only fixed FP32 inference is registered")
            if model.backbone.config.max_position_embeddings < 2048:
                raise ValueError("Model does not support the registered context")
            lengths = {d: lengths_for(rows, tokenizer) for d, (rows, _) in datasets.items()}
            if reference_lengths is not None and lengths != reference_lengths:
                raise ValueError("The two frozen tokenizers produce different length strata")
            # All length strata are persisted before this model's first prediction.
            length_path = output / "source-token-lengths.json"
            if reference_lengths is None:
                write_json(length_path, lengths)
                frozen[str(length_path.resolve())] = sha256(length_path)
            reference_lengths = lengths
            for dataset, (rows, metadata) in datasets.items():
                item = next(p for p in campaign["passes"] if p["model"] == name and p["dataset"] == dataset)
                item["status"] = "running"; write_json(output / "campaign.json", campaign)
                target = output / name / dataset
                item.update(evaluate_dataset(model, tokenizer, rows, metadata, record, target, frozen,
                                             device=device, threads=threads, max_tokens=2048, overlap_tokens=64))
                comparison = compare_predictions(rows, controls[name, dataset], read_rows(target.with_suffix(".jsonl")), lengths[dataset])
                comparison_path = target.with_suffix(".comparison.json")
                write_json(comparison_path, comparison)
                item.update(status="complete", comparison_sha256=sha256(comparison_path), source_token_lengths_sha256=sha256(length_path))
                write_json(output / "campaign.json", campaign)
                print(json.dumps({"model": name, "dataset": dataset, "summary": item["summary"], "paired": comparison["all"]["paired"]}), flush=True)
            del model, tokenizer
            if device.startswith("cuda"):
                torch.cuda.empty_cache()
        verify_files(frozen)
        campaign["runtime_after"] = sources()
        campaign["complete"] = campaign["runtime_after"] == runtime and all(p["status"] == "complete" for p in campaign["passes"])
        if not campaign["complete"]:
            raise RuntimeError("Source or completion checks failed")
    except BaseException as error:
        campaign.update(complete=False, error_type=type(error).__name__, error=str(error))
        for item in campaign["passes"]:
            if item["status"] == "running":
                item["status"] = "failed"
        raise
    finally:
        write_json(output / "campaign.json", campaign)
    return campaign


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path("research/otp_specialist"))
    parser.add_argument("--protocol", type=Path, default=Path("research/otp_specialist/experiments/context_window_v4.json"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--threads", type=int, default=4)
    args = parser.parse_args()
    if args.threads < 1:
        parser.error("Threads must be positive")
    os.environ["POSTE_OTP_DECODER"] = "python"; os.environ["TOKENIZERS_PARALLELISM"] = "false"
    torch.set_num_threads(args.threads); torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    if not torch.cuda.is_available():
        raise RuntimeError("Registered CUDA evaluation unavailable")
    existed = args.output.exists()
    try:
        run(args.root, args.output, args.protocol, threads=args.threads)
    except BaseException as error:
        if not existed and not (args.output / "campaign.json").exists():
            write_json(args.output / "preflight-failure.json", {"complete": False, "model_calls": 0,
                       "error_type": type(error).__name__, "error": str(error), "runtime": sources()})
        raise


if __name__ == "__main__":
    main()
