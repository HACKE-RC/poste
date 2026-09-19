"""Factorial CUDA-only transfer diagnosis of two immutable scratch finals.

No fitting or CPU model inference. Each source-only encoder result is reused
after product prediction for explicitly gold-conditioned oracle diagnostics.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import time

import torch

from .experiment import read_rows, sha256, write_json, write_rows
from .inference import predict_batch
from .relational_pretrain_eval import score_predictions
from .relational_pretrain_model import MODEL_KIND, ScratchConfig, ScratchModel, ScratchTokenizer
from .relational_pretrain_train import _intervals
from .schema import PURPOSES, STATUSES


PROJECT = Path(__file__).resolve().parents[1]


class Capture:
    """Observe an unchanged source-only encode; never supply supervision to it."""

    def __init__(self, model):
        self.model = model
        self.calls = 0
        self.batch = self.features = None

    def encode(self, batch):
        self.calls += 1
        self.batch = batch
        self.features = self.model.encode(batch)
        return self.features

    def classify(self, *args, **kwargs):
        return self.model.classify(*args, **kwargs)


@torch.inference_mode()
def oracle_from_same_features(capture, rows):
    batch, features, model = capture.batch, capture.features, capture.model
    device = features.boundary_logits.device
    intervals = {}
    for field in ("spans", "issuances", "events"):
        intervals[field] = tuple(t.to(device) for t in _intervals(rows, batch["metadata"], field))
    heads = model.classify(features, *intervals["spans"])
    relation = model.relations(features, batch, *intervals["issuances"], *intervals["events"])
    purpose = heads["purpose_logits"].float().cpu()
    status = heads["status_logits"].float().cpu()
    links = relation["link_logits"].float().cpu()
    records = []
    for i, row in enumerate(rows):
        c, r, e = len(row["spans"]), len(row["issuances"]), len(row["events"])
        link = torch.cat((links[i, :e, :r], links[i, :e, -1:]), dim=-1)
        gold = torch.tensor(row["target_matrix"], dtype=torch.bool).reshape(e, r + 1)
        predicted = link >= 0
        records.append({"id": row["id"], "program_id": row["program_id"],
                        "view": row["view"], "kind": row["kind"], "error": None,
                        "candidates": c, "candidate_keys": [s["key"] for s in row["spans"]],
                        "purpose_correct": sum(PURPOSES[int(purpose[i, j].argmax())] == s["purpose"]
                                               for j, s in enumerate(row["spans"])),
                        "status_correct": sum(STATUSES[int(status[i, j].argmax())] == s["status"]
                                              for j, s in enumerate(row["spans"])),
                        "purpose_logits": purpose[i, :c].tolist(), "status_logits": status[i, :c].tolist(),
                        "link_logits": link.tolist(), "events": e, "exact_event_targets": int((predicted == gold).all(-1).sum()),
                        "link_entries": e * (r + 1), "link_correct": int((predicted == gold).sum()),
                        "positive_links": int(gold.sum()), "positive_links_recalled": int((predicted & gold).sum()),
                        "source_tokens": int(batch["attention_mask"][i].sum())})
    return records


def summarize_oracle(records):
    keys = ("candidates", "purpose_correct", "status_correct", "events", "exact_event_targets",
            "link_entries", "link_correct", "positive_links", "positive_links_recalled", "source_tokens")
    valid = [r for r in records if not r.get("error")]
    return {"attempted": len(records), "scored": len(valid), "errors": len(records) - len(valid),
            **{key: sum(r[key] for r in valid) for key in keys}}


def same_actions(left, right):
    """Compare exact interval actions after source-only decoding, ignoring timing."""
    left_by_id = {r["id"]: r for r in left}
    right_by_id = {r["id"]: r for r in right}
    if len(left_by_id) != len(left) or len(right_by_id) != len(right) or left_by_id.keys() != right_by_id.keys():
        raise ValueError("Baseline prediction IDs differ")
    return all(sorted(map(tuple, left_by_id[key]["accepted_intervals"])) == sorted(map(tuple, right_by_id[key]["accepted_intervals"]))
               and left_by_id[key]["error"] == right_by_id[key]["error"] for key in left_by_id)


@torch.inference_mode()
def evaluate_condition(model, tokenizer, rows):
    predictions, oracle = [], []
    capture = Capture(model)
    for offset in range(0, len(rows), 16):
        part = rows[offset:offset + 16]
        source_only = [{"id": r["id"], "text": r["text"]} for r in part]
        try:
            predictions.extend(predict_batch(capture, tokenizer, source_only, "cuda"))
        except (ValueError, RuntimeError) as error:
            predictions.extend({"id": r["id"], "spans": [], "error": type(error).__name__} for r in part)
            oracle.extend({"id": r["id"], "error": "source_prediction_failed"} for r in part)
            continue
        try:
            oracle.extend(oracle_from_same_features(capture, part))
        except (ValueError, RuntimeError) as error:
            oracle.extend({"id": r["id"], "error": type(error).__name__} for r in part)
    return score_predictions(rows, predictions, .5), oracle, capture.calls


def run(checkpoint_root, output):
    from .relational_transfer_data import generate_transfer_programs

    if output.exists():
        raise ValueError("Diagnostic output exists; preserve it and use a new path")
    if not torch.cuda.is_available():
        raise RuntimeError("CUDA is required; no CPU fallback")
    output.mkdir(parents=True)
    config = json.loads((checkpoint_root / "config.json").read_text())
    completion = json.loads((checkpoint_root / "completion.json").read_text())
    if not completion["complete"]:
        raise ValueError("Both fixed final checkpoints must be complete")
    frozen = {"config.json": sha256(checkpoint_root / "config.json"),
              "completion.json": sha256(checkpoint_root / "completion.json")}
    for path, expected in config["data_and_tokenizer_sha256"].items():
        if sha256(checkpoint_root / path) != expected:
            raise ValueError("Frozen training source/tokenizer changed")
        frozen[path] = expected
    for arm in ("output_only", "relational"):
        final = arm + "/final.pt"
        expected = completion["results"][arm]["final_sha256"]
        if sha256(checkpoint_root / final) != expected:
            raise ValueError("Frozen final checkpoint changed")
        frozen[final] = expected
        original_predictions = arm + "/train.actions.json"
        frozen[original_predictions] = sha256(checkpoint_root / original_predictions)
    programs = read_rows(checkpoint_root / "train.programs.jsonl")
    if len(programs) != 64:
        raise ValueError("Expected64 frozen training programs")
    conditions = generate_transfer_programs(programs, seed=29)
    rows_by_condition = {name: [view for program in group for view in program["views"]]
                         for name, group in conditions.items()}
    if len(conditions) != 9 or sum(map(len, rows_by_condition.values())) > 1500:
        raise ValueError("Exceeded the fixed9-condition/1500view budget per model")
    for name, rows in rows_by_condition.items():
        if len(rows) != 128 or len({r["id"] for r in rows}) != 128:
            raise ValueError("Every condition requires128 unique paired views")
        write_rows(output / (name + ".jsonl"), rows)
    names = ("relational_pretrain_transfer_probe.py", "relational_transfer_data.py", "relational_pretrain_data.py",
             "relational_pretrain_eval.py", "relational_pretrain_train.py", "relational_pretrain_model.py",
             "inference.py", "model.py", "pretrained.py", "source_alignment.py", "decoding.py",
             "tokenization.py", "experiment.py", "schema.py", "tags.py")
    sources = {name: sha256(Path(__file__).parent / name) for name in names}
    row_hashes = {name: sha256(output / (name + ".jsonl")) for name in conditions}
    tokenizer = ScratchTokenizer.load(checkpoint_root / "tokenizer")
    lengths = {name: [len(tokenizer.encode(r["text"]).input_ids) for r in rows]
               for name, rows in rows_by_condition.items()}
    if max(max(v) for v in lengths.values()) > 256:
        raise ValueError("Full-source context exceeds256; no truncation")
    write_json(output / "plan.json", {"seed": 29, "conditions": list(conditions),
        "views_per_arm": sum(map(len, rows_by_condition.values())), "batch_size": 16,
        "device": "cuda", "threshold": .5, "optimizer_updates": 0,
        "source_sha256": sources, "frozen_run_files": frozen, "condition_sha256": row_hashes,
        "token_lengths": {k: {"min": min(v), "max": max(v), "total": sum(v)} for k, v in lengths.items()},
        "scope": "Viewed diagnostic training programs, not a new benchmark or selection set",
        "encoder_reuse": "Source-only predictions first; same cachedfeatures then goldclass/link diagnostics"})
    results = {}
    started = time.perf_counter()
    for arm in ("output_only", "relational"):
        path = checkpoint_root / arm / "final.pt"
        if sha256(path) != completion["results"][arm]["final_sha256"]:
            raise ValueError("Frozen final checkpoint changed")
        frozen[arm + "/final.pt"] = sha256(path)
        checkpoint = torch.load(path, map_location="cpu", weights_only=True)
        if checkpoint["model_kind"] != MODEL_KIND:
            raise ValueError("Not the fixed scratch model")
        model = ScratchModel(ScratchConfig(**checkpoint["model_config"])).to("cuda").eval()
        model.load_state_dict(checkpoint["model_state"], strict=True)
        results[arm] = {}
        for name, rows in rows_by_condition.items():
            actual, oracle, calls = evaluate_condition(model, tokenizer, rows)
            directory = output / arm
            directory.mkdir(exist_ok=True)
            write_json(directory / (name + ".actions.json"), actual)
            write_rows(directory / (name + ".oracle.jsonl"), oracle)
            result = {"actual": actual["summary"], "oracle": summarize_oracle(oracle), "encoder_batches": calls,
                      "actions_sha256": sha256(directory / (name + ".actions.json")),
                      "oracle_sha256": sha256(directory / (name + ".oracle.jsonl"))}
            if name == "original":
                baseline = json.loads((checkpoint_root / arm / "train.actions.json").read_text())
                result["original_cuda_actions_reproduced"] = same_actions(baseline["records"], actual["records"])
                if not result["original_cuda_actions_reproduced"]:
                    write_json(output / "baseline_mismatch.json", {"arm": arm, "result": result})
                    raise ValueError("Original CUDA actions did not reproduce")
            results[arm][name] = result
            print(json.dumps({"arm": arm, "condition": name, "actions": result["actual"]["exact_actions"],
                  "pairs": result["actual"]["both_view_exact_action_programs"],
                  "purpose": result["oracle"]["purpose_correct"], "status": result["oracle"]["status_correct"],
                  "recalled": result["actual"]["recalled_occurrences"], "errors": result["actual"]["errors"]}), flush=True)
        del model
    for name, digest in frozen.items():
        if sha256(checkpoint_root / name) != digest:
            raise ValueError("Frozen checkpoint or input changed")
    for name, digest in sources.items():
        if sha256(Path(__file__).parent / name) != digest:
            raise ValueError("Probe source changed")
    for name, digest in row_hashes.items():
        if sha256(output / (name + ".jsonl")) != digest:
            raise ValueError("Diagnostic source changed")
    report = {"complete": True, "source_inputs_unchanged": True, "results": results,
              "elapsed_seconds": time.perf_counter() - started, "optimizer_updates": 0,
              "device": "cuda", "views_per_arm": sum(map(len, rows_by_condition.values())),
              "frozen_checkpoint_and_input_sha256": frozen, "scope": "Diagnostic only; no arm selection"}
    write_json(output / "completion.json", report)
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkpoint-root", type=Path, default=PROJECT / "runs/relational-pretrain-v1-canary")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    output = args.output if args.output.is_absolute() else PROJECT / args.output
    checkpoint_root = args.checkpoint_root if args.checkpoint_root.is_absolute() else PROJECT / args.checkpoint_root
    try:
        run(checkpoint_root, output)
    except Exception as error:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error)})
        raise


if __name__ == "__main__":
    main()
