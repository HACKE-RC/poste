"""Gold-informed factor bounds from existing scored proposals; no model calls.

The saved score is B*P*C, with P the grouped eligible-purpose mass. Individual
P and C were not saved. We bound them using probability-simplex constraints and
their recorded argmax labels; we never replace missing probabilities by labels.
"""
from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
import math
from pathlib import Path

from .evaluation import evaluate_predictions

ELIGIBLE = {"auth", "reset", "transaction"}
PURPOSES = ELIGIBLE | {"coupon", "reference", "other", "unresolved"}
STATUSES = {"current", "old", "example", "unresolved"}
NATURAL_SHA = "47e3d4feca2753957dcc5b5ef15122c54c64eb633b74a9f477fdd1537cb63616"
PREDICTIONS_SHA = "25ff578b1f46bb62eea2a8c5284e8e70f974eb31883f5ce3e057ad703f13c008"
MODEL_SHA = "e95ba87a2761c91efc4093a8c29adc82930a6fdeeaeeae568a81c60c78215e00"
TOLERANCE = 1e-6


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def factor_intervals(span):
    """Bounds for P,C consistent with B*P*C and both argmax labels.

    Seven purpose classes, three eligible: eligible argmax implies P>=1/5;
    ineligible argmax implies P<=3/4. Four statuses: current argmax implies
    C>=1/4; another argmax implies C<=1/2. Bounds conservatively include ties.
    """
    boundary, score = span["boundary_score"], span["score"]
    if (span["purpose"] not in PURPOSES or span["status"] not in STATUSES
            or not all(isinstance(v, (int, float)) and math.isfinite(v) for v in (boundary, score))
            or not 0 <= boundary <= 1 or not 0 <= score <= boundary + TOLERANCE):
        raise ValueError("Invalid recorded factor metadata")
    pl, pu = (1 / 5, 1.) if span["purpose"] in ELIGIBLE else (0., 3 / 4)
    cl, cu = (1 / 4, 1.) if span["status"] == "current" else (0., 1 / 2)
    if boundary == 0:
        return {"purpose": (pl, pu), "currentness": (cl, cu), "joint_semantic": (0., 1.)}
    q = score / boundary
    ql, qu = max(0., q - TOLERANCE), min(1., q + TOLERANCE)
    purpose = (max(pl, ql / cu), min(pu, qu / cl if cl else 1.))
    currentness = (max(cl, ql / pu), min(cu, qu / pl if pl else 1.))
    if purpose[0] > purpose[1] + TOLERANCE or currentness[0] > currentness[1] + TOLERANCE:
        raise ValueError("Recorded product conflicts with recorded argmax labels")
    return {"purpose": purpose, "currentness": currentness, "joint_semantic": (ql, qu)}


def correction_interval(span, gold_span, correction):
    """Unannotated proposals retain their original score under semantic fixes."""
    factors = factor_intervals(span)
    if correction == "boundary":
        return factors["joint_semantic"] if gold_span else (0., 0.)
    if gold_span is None:
        return (span["score"], span["score"])
    purpose = float(gold_span["purpose"] in ELIGIBLE)
    current = float(gold_span["status"] == "current")
    boundary = span["boundary_score"]
    if correction == "purpose":
        return tuple(boundary * purpose * value for value in factors["currentness"])
    if correction == "currentness":
        return tuple(boundary * current * value for value in factors["purpose"])
    if correction == "purpose_and_currentness":
        score = boundary * purpose * current
        return (score, score)
    raise ValueError("Unknown factor correction")


def action_bounds(expected, values_and_intervals, threshold=.5):
    guaranteed = {value for value, (lower, _) in values_and_intervals if lower >= threshold}
    possible = {value for value, (_, upper) in values_and_intervals if upper >= threshold}
    return {"correct_guaranteed": expected <= guaranteed and possible <= expected,
            "correct_possible": expected <= possible and guaranteed <= expected}


def diagnose(gold, predictions, threshold=.5):
    if any(row.get("unresolved") for row in predictions):
        raise ValueError("Counterfactuals require no unresolved window observations, even below threshold")
    evaluation = evaluate_predictions(gold, predictions, threshold)
    if evaluation["summary"]["failure_messages"] or evaluation.get("run_errors"):
        raise ValueError("This factor diagnostic requires complete valid archived predictions")
    examples = {item["id"]: item for item in evaluation["examples"]}
    indexed = {row["id"]: row for row in predictions}
    if len(indexed) != len(predictions) or set(indexed) != {row["id"] for row in gold}:
        raise ValueError("Prediction IDs must exactly match all gold messages")
    records, summary = [], Counter()
    fp_categories, fn_argmax, wrong_signatures = Counter(), Counter(), Counter()
    for row in gold:
        prediction, example = indexed[row["id"]], examples[row["id"]]
        spans = prediction["spans"]
        labels = {(s["start"], s["end"], s["text"]): s for s in row["spans"]}
        if len(labels) != len(row["spans"]):
            raise ValueError("Duplicate gold source intervals")
        offered = {(s["start"], s["end"], s["text"]) for s in spans}
        summary["saved_complete_proposals"] += len(spans)
        summary["exact_annotated_proposals"] += sum(key in labels for key in offered)
        summary["unannotated_proposals"] += sum(key not in labels for key in offered)
        summary["eligible_gold_occurrences"] += sum(s["eligible"] for s in row["spans"])
        summary["eligible_gold_occurrence_misses"] += sum(s["eligible"] and key not in offered for key, s in labels.items())
        expected, accepted = set(example["gold_values"]), set(example["predicted_values"])
        issues, false_positive, missing = set(), [], []
        for value in sorted(accepted - expected):
            categories = set()
            for span in spans:
                if span["text"] != value or span["score"] < threshold:
                    continue
                target = labels.get((span["start"], span["end"], span["text"]))
                if target is None:
                    category = "proposal_or_boundary_unannotated"
                elif target["purpose"] not in ELIGIBLE:
                    category = "purpose:" + target["purpose"]
                elif target["status"] != "current":
                    category = "currentness:" + target["status"]
                else:
                    raise ValueError("Accepted eligible source value missing from gold action")
                categories.add(category); issues.add(category.split(":")[0])
            signature = "+".join(sorted(categories)); fp_categories[signature] += 1
            false_positive.append({"value_sha256": hashlib.sha256(value.encode()).hexdigest(), "gold_categories": sorted(categories)})
        for value in sorted(expected - accepted):
            candidates = [s for s in spans if s["text"] == value and (s["start"], s["end"], s["text"]) in labels
                          and labels[(s["start"], s["end"], s["text"])]["eligible"]]
            flags = []
            if not candidates:
                flags.append("proposal_or_boundary_missing")
            else:
                best = max(candidates, key=lambda s: s["score"])
                if max(s["boundary_score"] for s in candidates) < threshold:
                    flags.append("boundary_score_below_threshold")
                if best["purpose"] not in ELIGIBLE:
                    flags.append("purpose_argmax_noneligible")
                if best["status"] != "current":
                    flags.append("status_argmax_noncurrent")
                if not flags:
                    flags.append("eligible_current_argmax_low_joint_score")
            signature = "+".join(flags); fn_argmax[signature] += 1; issues.add("miss:" + signature)
            missing.append({"value_sha256": hashlib.sha256(value.encode()).hexdigest(), "diagnostic_flags": flags})
        corrections = {}
        for factor in ("boundary", "purpose", "currentness", "purpose_and_currentness"):
            intervals = [(span["text"], correction_interval(span, labels.get((span["start"], span["end"], span["text"])), factor)) for span in spans]
            corrections[factor] = action_bounds(expected, intervals, threshold)
        if not example["correct"]:
            wrong_signatures["+".join(sorted(issues))] += 1
        windows = prediction.get("window_count", 1)
        records.append({"id": row["id"], "baseline_correct": example["correct"], "windows": windows,
                        "tags": row.get("tags", []), "false_positive_values": false_positive,
                        "missing_values": missing, "issues": sorted(issues), "factor_bounds": corrections})
    bounds = {}
    for scope, selected in (("all_retained_observations", records), ("single_window", [r for r in records if r["windows"] == 1]),
                            ("multiple_window", [r for r in records if r["windows"] > 1])):
        bounds[scope] = {"messages": len(selected), "baseline_correct": sum(r["baseline_correct"] for r in selected), "corrections": {}}
        for factor in ("boundary", "purpose", "currentness", "purpose_and_currentness"):
            info = {"correct_actions_lower": sum(r["factor_bounds"][factor]["correct_guaranteed"] for r in selected),
                    "correct_actions_upper": sum(r["factor_bounds"][factor]["correct_possible"] for r in selected),
                    "wrong_actions_repaired_lower": sum(not r["baseline_correct"] and r["factor_bounds"][factor]["correct_guaranteed"] for r in selected),
                    "wrong_actions_repaired_upper": sum(not r["baseline_correct"] and r["factor_bounds"][factor]["correct_possible"] for r in selected),
                    "previously_correct_broken_lower": sum(r["baseline_correct"] and not r["factor_bounds"][factor]["correct_possible"] for r in selected),
                    "previously_correct_broken_upper": sum(r["baseline_correct"] and not r["factor_bounds"][factor]["correct_guaranteed"] for r in selected)}
            bounds[scope]["corrections"][factor] = info
    return {"baseline": evaluation["summary"], "proposal_audit": dict(summary),
            "false_positive_value_gold_categories": dict(fp_categories), "missing_value_argmax_flags": dict(fn_argmax),
            "wrong_message_issue_signatures": dict(wrong_signatures), "counterfactual_bounds": bounds, "per_message": records}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--gold", type=Path, default=Path("fixtures/natural_development.jsonl"))
    parser.add_argument("--predictions", type=Path, default=Path("runs/ettin17m-full-v2-seed17/natural_development.jsonl"))
    parser.add_argument("--provenance", type=Path, default=Path("runs/ettin17m-full-v2-seed17/natural_development.provenance.json"))
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve previous diagnostic attempts")
    paths = {"gold": args.gold, "predictions": args.predictions, "original_provenance": args.provenance,
             "diagnostic_source": Path(__file__), "evaluation_source": Path(__file__).with_name("evaluation.py")}
    hashes = {name: sha(path) for name, path in paths.items()}
    provenance = json.loads(args.provenance.read_text())
    if (hashes["gold"] != NATURAL_SHA or hashes["predictions"] != PREDICTIONS_SHA
            or provenance["fixture_sha256"] != NATURAL_SHA or provenance["checkpoint_sha256"] != MODEL_SHA):
        raise ValueError("Only the authorized unchanged Ettin natural-development artifact is admitted")
    gold = [json.loads(line) for line in args.gold.read_text().splitlines()]
    predictions = [json.loads(line) for line in args.predictions.read_text().splitlines()]
    result = diagnose(gold, predictions)
    if result["baseline"]["messages"] != 120 or result["baseline"]["correct_actions"] != 89:
        raise ValueError("Archived baseline does not reproduce the expected denominator/result")
    result.update({"scope": "Gold-informed retrospective diagnosis of reused natural development only; no training, model calls, or threshold search.",
                   "hashes": hashes, "checkpoint_sha256": MODEL_SHA, "threshold": .5, "ratio_tolerance": TOLERANCE,
                   "archived_output_provenance": "Historical provenance binds fixture/checkpoint but has no output hash. This retrospective diagnostic prospectively pins the existing prediction file SHA; it does not reconstruct missing historical attestation.",
                   "probability_information": "Only B, B*P*C, purpose argmax and status argmax are observed. Individual P and C are interval-bounded, never estimated as point probabilities.",
                   "counterfactual_definition": "Oracle replacement of one factor by its exact gold indicator; all other factors retain recorded or interval-constrained values. Boundary oracle sets B=1 on annotated existing proposals and removes unannotated proposals; no new proposal is inserted. Semantic fixes leave unannotated proposals unchanged.",
                   "limitations": ["Argmax error flags are descriptive, not proof of which grouped probability caused a missed action.",
                                   "Bounds are deterministic information bounds over unknown saved probabilities, not statistical confidence intervals or achievable model improvements.",
                                   "Any unresolved window observation is rejected, even below threshold; otherwise correcting a factor could cause a whole-message failure that the complete-span bounds omit.",
                                   "Multiple-window rows keep the archived highest-joint-score observation. Unretained window observations could win after a factor correction, so these are not full-pipeline counterfactual guarantees for those rows.",
                                   "Oracle labels and source intervals are privileged. These upper bounds are not deployment performance and do not establish state of the art."]})
    if hashes != {name: sha(path) for name, path in paths.items()}:
        raise ValueError("Diagnostic input or source changed")
    args.output.parent.mkdir(parents=True, exist_ok=True)
    with args.output.open("x") as stream:
        json.dump(result, stream, indent=2); stream.write("\n")
    print(json.dumps({key: value for key, value in result.items() if key not in ("per_message", "baseline")}, indent=2))


if __name__ == "__main__":
    main()
