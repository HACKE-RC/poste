"""Read-only diagnosis of fixed evidence-head checkpoints; never tunes thresholds.

Oracle development caches deliberately include gold candidate positions to
isolate eligibility learning. They are distinct from deployment caches/results.
Gradients are measured in evaluation mode without any optimizer or weight update.
"""

from __future__ import annotations

import argparse
from collections import defaultdict
import itertools
import json
import math
from pathlib import Path

import torch

from .evidence_inference import classify_document, prediction_from_cache
from .evidence_model import CandidateEvidenceHead, EvidenceConfig
from .evidence_train import load_examples, prepare_cache, read_cache, training_loss, SLOTS, source_hashes
from .evaluation import evaluate_predictions
from .experiment import read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint
from .schema import PURPOSES, STATUSES


def binary_metrics(labels, probabilities):
    """Exact tie-aware rank AUC plus the fixed0.5 confusion matrix."""
    pairs = list(zip(labels, probabilities, strict=True))
    if any(label not in (0, 1, False, True) or not math.isfinite(p) or not 0 <= p <= 1 for label, p in pairs):
        raise ValueError("Binary diagnostic inputs must be finite probabilities and binary labels")
    positives = sum(label for label, _ in pairs); negatives = len(pairs) - positives
    negative_before, concordant = 0, 0.
    for _, group in itertools.groupby(sorted(pairs, key=lambda pair: pair[1]), key=lambda pair: pair[1]):
        group = list(group); positive_count = sum(label for label, _ in group); negative_count = len(group) - positive_count
        concordant += positive_count * (negative_before + .5 * negative_count)
        negative_before += negative_count
    tp = sum(label and probability >= .5 for label, probability in pairs)
    tn = sum(not label and probability < .5 for label, probability in pairs)
    return {"candidates": len(pairs), "positive_candidates": positives, "negative_candidates": negatives,
            "threshold": .5, "true_positive": tp, "false_negative": positives - tp,
            "true_negative": tn, "false_positive": negatives - tn,
            "accuracy": (tp + tn) / len(pairs) if pairs else None,
            "positive_recall": tp / positives if positives else None,
            "negative_specificity": tn / negatives if negatives else None,
            "roc_auc": concordant / (positives * negatives) if positives and negatives else None,
            "mean_positive_probability": sum(p for label, p in pairs if label) / positives if positives else None,
            "mean_negative_probability": sum(p for label, p in pairs if not label) / negatives if negatives else None}


def categorical_metrics(labels, predictions, classes):
    """Confusion rows are gold and columns predicted; absent classes stay visible."""
    matrix = [[0] * len(classes) for _ in classes]
    for gold, predicted in zip(labels, predictions, strict=True):
        matrix[classes.index(gold)][classes.index(predicted)] += 1
    total = sum(map(sum, matrix)); correct = sum(matrix[index][index] for index in range(len(classes)))
    return {"classes": list(classes), "confusion_gold_rows_prediction_columns": matrix,
            "candidates": total, "correct": correct, "accuracy": correct / total if total else None}


def boundary_ceiling(rows, predictions):
    """Optimistic perfect-eligibility ceiling, retaining missing/error rows."""
    indexed = defaultdict(list)
    for prediction in predictions:
        indexed[prediction.get("id")].append(prediction)
    positive, values, recovered_values, recoverable, failures, blocked = 0, 0, 0, 0, 0, 0
    for row in rows:
        gold = {span["text"] for span in row["spans"] if span["eligible"]}
        positive += bool(gold); values += len(gold)
        entries = indexed[row["id"]]
        if len(entries) != 1 or entries[0].get("error"):
            failures += 1; continue
        entry, possible, invalid = entries[0], set(), False
        for span in entry.get("spans", []):
            start, end, score = span.get("start"), span.get("end"), span.get("boundary_score")
            if (type(start) is not int or type(end) is not int or not 0 <= start < end <= len(row["text"])
                    or row["text"][start:end] != span.get("text") or not isinstance(score, (int, float))
                    or not math.isfinite(score) or not 0 <= score <= 1):
                invalid = True; break
            if score >= .5:
                possible.add(span["text"])
        if invalid:
            failures += 1; continue
        unresolved = any(span.get("score", 0) >= .5 for span in entry.get("unresolved", []))
        blocked += bool(gold and unresolved)
        recovered_values += len(gold & possible)
        recoverable += bool(gold and gold <= possible and not unresolved)
    return {"messages": len(rows), "positive_messages": positive, "eligible_distinct_values": values,
            "boundary_recoverable_values": recovered_values,
            "operational_recoverable_positive_messages": recoverable,
            "positive_action_coverage_upper_bound": recoverable / positive if positive else None,
            "positive_messages_blocked_by_unresolved": blocked, "input_failure_messages": failures,
            "threshold": .5, "note": "Perfect eligibility could reject nongold proposals; missing/invalid output or high-scoring unresolved fragments cannot become valid positive actions."}


def _mean(values):
    return sum(values) / len(values) if values else None


def summarize_attention(cache, annotation, attention, mode):
    """Per-annotated-slot statistics; absent slots never become false targets."""
    by_interval = {(item["start"], item["end"]): item for item in annotation["evidence"]}
    bounds, mask = cache["token_bounds"], cache["token_mask"]
    rows = []
    for index, candidate in enumerate(cache["candidates"]):
        if candidate["gold_index"] < 0:
            continue
        evidence = by_interval.get((candidate["start"], candidate["end"]), {})
        allowed = mask & cache["same_window"][index] if mode == "local" else mask
        for slot_index, slot in enumerate(SLOTS):
            if not evidence.get(slot):
                continue
            target = torch.zeros_like(mask)
            for span in evidence[slot]:
                target |= (bounds[..., 0] < span["end"]) & (bounds[..., 1] > span["start"]) & mask
            weights = attention[index, slot_index]
            entropy = float(-(weights * weights.clamp_min(1e-30).log()).sum())
            count = int(allowed.sum())
            rows.append({"slot": slot, "annotated_mass": float(weights[target].sum()),
                         "uniform_global_mass": float(target.sum()) / max(1, int(mask.sum())),
                         "uniform_allowed_mass": float((target & allowed).sum()) / max(1, count),
                         "entropy": entropy, "normalized_entropy": entropy / math.log(count) if count > 1 else 0.,
                         "unreachable": not bool((target & allowed).any())})
    return rows


@torch.no_grad()
def diagnose_split(head, examples, cache_dir, manifest, *, mode, device, actual_training=False):
    labels, probabilities, observations, slot_stats, predictions = [], [], [], [], []
    gold_purposes, predicted_purposes, gold_statuses, predicted_statuses, factorized = [], [], [], [], []
    head.eval()
    for index, (row, annotation) in enumerate(examples):
        cache = read_cache(cache_dir, manifest["documents"][index])
        output = classify_document(head, cache, mode=mode, device=device, return_attention=True)
        scores = output["eligibility_logits"].sigmoid().cpu().tolist()
        purpose_scores = output["purpose_logits"].softmax(-1).cpu()
        status_scores = output["status_logits"].softmax(-1).cpu()
        for candidate_index, candidate in enumerate(cache["candidates"]):
            gold_index = candidate["gold_index"]
            if gold_index < 0:
                continue
            gold_span = row["spans"][gold_index]
            label = int(gold_span["eligible"])
            labels.append(label); probabilities.append(scores[candidate_index])
            predicted_purpose = PURPOSES[int(purpose_scores[candidate_index].argmax())]
            predicted_status = STATUSES[int(status_scores[candidate_index].argmax())]
            gold_purposes.append(gold_span["purpose"]); predicted_purposes.append(predicted_purpose)
            gold_statuses.append(gold_span["status"]); predicted_statuses.append(predicted_status)
            factorized_probability = float(purpose_scores[candidate_index, :3].sum()
                                           * status_scores[candidate_index, STATUSES.index("current")])
            factorized.append(factorized_probability)
            observations.append({"id": row["id"], "start": candidate["start"], "end": candidate["end"],
                                 "label": label, "eligibility_probability": scores[candidate_index],
                                 "gold_purpose": gold_span["purpose"], "predicted_purpose": predicted_purpose,
                                 "gold_status": gold_span["status"], "predicted_status": predicted_status,
                                 "factorized_eligibility_probability": factorized_probability,
                                 "is_boundary_proposal": candidate["is_proposal"],
                                 "boundary_score": candidate["boundary_score"] if candidate["is_proposal"] else None})
        slot_stats.extend(summarize_attention(cache, annotation, output["attention"].cpu(), mode))
        if actual_training:
            predictions.append(prediction_from_cache(head, cache, row["id"], mode=mode, device=device))
    summaries = {}
    for slot in SLOTS:
        items = [item for item in slot_stats if item["slot"] == slot]
        summaries[slot] = {"annotated_slots": len(items), "unreachable_slots": sum(item["unreachable"] for item in items),
                           **{key: _mean([item[key] for item in items]) for key in
                              ("annotated_mass", "uniform_global_mass", "uniform_allowed_mass", "entropy", "normalized_entropy")}}
    report = {"gold_binary_before_boundary": binary_metrics(labels, probabilities), "attention": summaries,
              "gold_purpose": categorical_metrics(gold_purposes, predicted_purposes, PURPOSES),
              "gold_status": categorical_metrics(gold_statuses, predicted_statuses, STATUSES),
              "factorized_eligibility_oracle_diagnostic_only": binary_metrics(labels, factorized),
              "factorization_note": "P(auth/reset/transaction) * P(current), evaluated only on gold candidate occurrences before boundary confidence; not a selected deployment score or calibrated posterior."}
    if actual_training:
        report["actual_actions"] = evaluate_predictions([row for row, _ in examples], predictions, threshold=.5)["summary"]
    return report, observations, predictions


def gradient_probe(head, examples, cache_dir, manifest, *, mode, device, per_class=16):
    """Balanced-by-gold-message selection, independent of model predictions."""
    groups = {True: [], False: []}
    for index, (row, _) in enumerate(examples):
        category = any(span["eligible"] for span in row["spans"])
        if len(groups[category]) < per_class:
            groups[category].append(index)
    stats = []
    head.eval()
    for index in groups[True] + groups[False]:
        row, annotation = examples[index]; cache = read_cache(cache_dir, manifest["documents"][index]); captured = {}
        def capture(module, inputs):
            captured["input"] = inputs[0]
            inputs[0].retain_grad()
        handle = head.output.register_forward_pre_hook(capture)
        try:
            head.zero_grad(set_to_none=True)
            # End-task losses only: keep the pooled-vs-candidate branch comparison
            # separate from the rationale arm's direct attention supervision.
            loss, _ = training_loss(head, cache, row, annotation, mode=mode, device=device, rationale_weight=0.)
            loss.backward()
            gradient = captured["input"].grad
            if gradient is None or not gradient.numel():
                continue
            width = head.config.width
            entry = {"candidate_concat_gradient_rms": float(gradient[:, :width].square().mean().sqrt()),
                     "pooled_concat_gradient_rms": float(gradient[:, width:].square().mean().sqrt())}
            for name in ("query", "key", "value"):
                grad = getattr(head, name).weight.grad
                entry[name + "_parameter_gradient_rms"] = float(grad.square().mean().sqrt()) if grad is not None else 0.
            stats.append(entry)
        finally:
            handle.remove()
    return {"selected_positive_messages": len(groups[True]), "selected_negative_messages": len(groups[False]),
            "measured_messages": len(stats), "mode": "eval; end-task loss only; no optimizer",
            "means": {key: _mean([entry[key] for entry in stats]) for key in stats[0]} if stats else {}}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runs", type=Path, action="append", required=True)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--cache", type=Path, default=Path("research/otp_specialist/artifacts/evidence-oracle-cache"))
    parser.add_argument("--device", default="cuda")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve prior diagnostic artifacts; choose a new output directory")
    torch.set_num_threads(4)
    torch.set_float32_matmul_precision("highest")
    examples = {split: load_examples(args.data / f"{split}.jsonl", args.data / f"{split}.evidence.jsonl", split)
                for split in ("train", "dev")}
    first = torch.load(args.runs[0] / "last.pt", map_location="cpu", weights_only=True)
    backbone, tokenizer, _ = load_checkpoint(first["backbone_path"], args.device)
    contract = {"scope": "oracle_development_diagnostic_only", "gold_injected": True,
                "not_deployment": True, "source_sha256": source_hashes(), "diagnostic_source_sha256": sha256(__file__),
                "gold_sha256": sha256(args.data / "dev.jsonl"), "backbone_sha256": first["backbone_sha256"],
                "window_options": first["window_options"]}
    oracle_dir, oracle_manifest = prepare_cache(backbone, tokenizer, examples["dev"], args.cache, contract,
                                               device=args.device, training=True, window_options=first["window_options"])
    del backbone, tokenizer
    args.output.mkdir(parents=True)
    report = {"scope": "Read-only fixed-final diagnosis; oracle gold positions only in clearly separated development diagnostics; no weight updates or threshold search",
              "oracle_cache": str(oracle_dir / "manifest.json"), "oracle_cache_sha256": sha256(oracle_dir / "manifest.json"),
              "inputs": {name: sha256(args.data / f"{name}.jsonl") for name in ("train", "dev", "train.evidence", "dev.evidence")},
              "source_sha256": source_hashes(), "diagnostic_source_sha256": sha256(__file__), "models": []}
    for directory in args.runs:
        checkpoint_path = directory / "last.pt"; before = sha256(checkpoint_path)
        checkpoint = torch.load(checkpoint_path, map_location="cpu", weights_only=True)
        if checkpoint["backbone_sha256"] != first["backbone_sha256"] or checkpoint["window_options"] != first["window_options"]:
            raise ValueError("Diagnostic model comparisons require the same frozen backbone/windows")
        head = CandidateEvidenceHead(EvidenceConfig(**checkpoint["head_config"]))
        head.load_state_dict(checkpoint["head_state"]); head.to(args.device).eval()
        completion = json.loads((directory / "completion.json").read_text())
        manifest_path = Path(completion["cache_manifests"]["train"]["path"])
        if sha256(manifest_path) != completion["cache_manifests"]["train"]["sha256"]:
            raise ValueError("Training cache manifest changed")
        train_manifest = json.loads(manifest_path.read_text()); mode = checkpoint["ablation"]
        result = {"model": directory.name, "checkpoint_sha256": before, "epoch": checkpoint["epoch"]}
        for split, (cache_dir, manifest) in {"train": (manifest_path.parent, train_manifest), "oracle_dev": (oracle_dir, oracle_manifest)}.items():
            selected = examples["train" if split == "train" else "dev"]
            summary, observations, predictions = diagnose_split(head, selected, cache_dir, manifest, mode=mode,
                                                                 device=args.device, actual_training=split == "train")
            result[split] = summary
            write_rows(args.output / directory.name / f"{split}-gold-probabilities.jsonl", observations)
            if predictions:
                write_rows(args.output / directory.name / "train-predictions.jsonl", predictions)
        dev_predictions = read_rows(directory / f"dev-epoch{checkpoint['epoch']}.jsonl")
        result["actual_dev"] = evaluate_predictions([row for row, _ in examples["dev"]], dev_predictions, threshold=.5)["summary"]
        result["boundary_ceiling_dev"] = boundary_ceiling([row for row, _ in examples["dev"]], dev_predictions)
        result["gradient_probe"] = gradient_probe(head, examples["train"], manifest_path.parent, train_manifest,
                                                  mode=mode, device=args.device)
        result["checkpoint_unchanged"] = sha256(checkpoint_path) == before
        report["models"].append(result)
        write_json(args.output / "report.json", report)
        print(json.dumps({"model": directory.name, "train": result["train"]["gold_binary_before_boundary"],
                          "oracle_dev": result["oracle_dev"]["gold_binary_before_boundary"],
                          "ceiling": result["boundary_ceiling_dev"]}), flush=True)
        del head, checkpoint
    report["runtime_sources_unchanged"] = source_hashes() == report["source_sha256"]
    write_json(args.output / "report.json", report)


if __name__ == "__main__":
    main()
