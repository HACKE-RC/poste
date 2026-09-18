"""Accounted multi-dataset comparisons at a fixed operating threshold.

Example: python -m otp_specialist.benchmark_report --gold dev=gold.jsonl
  --predictions dev:baseline=baseline.jsonl --predictions dev:small=small.jsonl
  --reference baseline --group-field independent_group --output report.json

All gold messages remain in the denominator. Cluster bootstrap resamples paired
whole groups, never treating multiple views as independent observations by fiat.
Intervals describe the supplied groups under an independence assumption; they
are neither deployment-risk certification nor proof of benchmark superiority.
"""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from collections.abc import Mapping, Sequence
from pathlib import Path

import numpy as np

from .evaluation import evaluate_predictions, read_jsonl
from .experiment import sha256, write_json


def paired_cluster_difference(reference, candidate, groups, *, samples=2000,
                              seed=17, confidence=.95) -> dict:
    """Bootstrap message-weighted candidate-minus-reference action accuracy.

Every draw samples G entire clusters with replacement. The numerator is the
sum of paired correctness differences in sampled clusters; the denominator is
their total message count. Unequal cluster sizes are retained, not flattened.
"""
    if type(samples) is not int or samples < 1:
        raise ValueError("samples must be a positive integer")
    if type(seed) is not int or seed < 0:
        raise ValueError("seed must be a nonnegative integer")
    if isinstance(confidence, bool) or not 0 < confidence < 1:
        raise ValueError("confidence must lie strictly between zero and one")
    if not len(reference) == len(candidate) == len(groups):
        raise ValueError("Paired correctness arrays and groups must have equal lengths")
    if any(not isinstance(value, (bool, np.bool_)) for value in [*reference, *candidate]):
        raise ValueError("Correctness observations must be booleans, including failures")
    if any(not isinstance(group, str) or not group for group in groups):
        raise ValueError("Every message must have a nonempty cluster identifier")
    delta = np.asarray(candidate, dtype=np.int8) - np.asarray(reference, dtype=np.int8)
    unique, inverse = np.unique(np.asarray(groups, dtype=str), return_inverse=True)
    count = len(unique)
    result = {
        "estimand": "Message-weighted exact-action accuracy: candidate minus reference",
        "point_difference": float(delta.mean()) if len(delta) else None,
        "candidate_wins": int((delta == 1).sum()), "reference_wins": int((delta == -1).sum()),
        "paired_messages": len(delta), "clusters": count, "seed": seed,
        "requested_bootstrap_samples": samples, "bootstrap_samples": 0,
        "confidence_level": float(confidence), "interval": None,
        "interval_method": "Paired whole-cluster percentile bootstrap; linear quantiles",
        "resampling": "Sample G clusters uniformly with replacement; retain every paired message in each draw",
        "status": "no_groups" if count == 0 else "insufficient_groups" if count == 1 else "computed",
        "notes": ["Group independence is assumed, not demonstrated; author/template correlation across groups can invalidate interval coverage.",
                  "Intervals are unadjusted descriptive comparisons; no multiple-comparison superiority claim is made."],
    }
    if count < 2:
        result["notes"].append("At least two supplied groups are needed for a resampling interval.")
        return result
    if count < 10:
        result["notes"].append("Very few clusters: interval endpoints are unstable and should not support strong inference.")
    totals = np.bincount(inverse, weights=delta, minlength=count)
    sizes = np.bincount(inverse, minlength=count)
    result["cluster_size_range"] = [int(sizes.min()), int(sizes.max())]
    random = np.random.default_rng(seed)
    draws = np.empty(samples, dtype=np.float64)
    # Bound temporary index matrices for large public corpora.
    chunk = max(1, min(samples, 1_000_000 // count))
    for start in range(0, samples, chunk):
        sampled = random.integers(count, size=(min(chunk, samples - start), count))
        draws[start:start + len(sampled)] = totals[sampled].sum(1) / sizes[sampled].sum(1)
    alpha = (1 - confidence) / 2
    lower, upper = np.quantile(draws, [alpha, 1 - alpha], method="linear")
    result.update(bootstrap_samples=samples, interval=[float(lower), float(upper)],
                  degenerate=bool(lower == upper))
    if lower == upper:
        result["notes"].append("A degenerate observed bootstrap interval does not establish population equivalence or absence of future errors.")
    return result


def _group_ids(rows, requested):
    def usable(value):
        return (isinstance(value, str) and bool(value.strip())) or type(value) is int

    complete = bool(rows) and all(usable(row.get(requested)) for row in rows)
    field = requested if complete else "family"
    values = [row.get(field) for row in rows]
    # Missing families are one shared unknown cluster, never one independent
    # observation per row or per view. A dataset-level fallback avoids mixing
    # incompatible grouping units when only part of a column is populated.
    groups = [f"{type(value).__name__}:{value}" if usable(value) else "unknown_family"
              for value in values]
    metadata = {
        "requested_field": requested, "used_field": field,
        "fallback_to_family": not complete, "clusters": len(set(groups)),
        "messages": len(rows), "unknown_group_messages": sum(not usable(value) for value in values),
        "independence_established": False,
        "note": ("Supplied grouping field used; its interpretation/independence must come from dataset provenance."
                 if complete else "Requested grouping is absent/incomplete: family fallback used for the entire dataset. Families may share authors/templates; this is not evidence of independence."),
    }
    return groups, metadata


def _action_errors(examples):
    confusion = Counter((row["gold_action"], row["action"]) for row in examples)
    return {
        "wrong_copy_actions": sum(row["action"] == "copy" and not row["correct"] for row in examples),
        "accepted_picker_actions": sum(row["action"] == "picker" for row in examples),
        "wrong_picker_actions": sum(row["action"] == "picker" and not row["correct"] for row in examples),
        "gold_picker_messages": sum(row["gold_action"] == "picker" for row in examples),
        "gold_picker_errors": sum(row["gold_action"] == "picker" and not row["correct"] for row in examples),
        "copy_instead_of_picker": confusion[("picker", "copy")],
        "action_confusion": {gold: {predicted: confusion[(gold, predicted)]
                                   for predicted in ("no_result", "copy", "picker", "error")}
                             for gold in ("no_result", "copy", "picker")},
    }


def _compact_evaluation(evaluation, predictions, gold, available):
    examples = evaluation["examples"]
    def accounted_summary(metrics, members):
        # This evaluator field assumes independent action trials. Suppress it
        # here rather than attach an iid risk bound to correlated views.
        summary = {key: value for key, value in metrics.items()
                   if key != "single_action_zero_error_upper95"}
        return {**summary, **_action_errors(members)}

    summary = accounted_summary(evaluation["summary"], examples)
    buckets = {"family": defaultdict(list), "tags": defaultdict(list)}
    for example in examples:
        buckets["family"][example["family"]].append(example)
        for tag in example["tags"]:
            buckets["tags"][tag].append(example)
    slices = {kind: {name: accounted_summary(metrics, buckets[kind][name])
                     for name, metrics in values.items()}
              for kind, values in evaluation["slices"].items()}
    ids = [row.get("id") for row in predictions
           if isinstance(row, Mapping) and isinstance(row.get("id"), str)]
    gold_ids = {row["id"] for row in gold}
    return {
        "prediction_artifact_available": available,
        "accounting": {"gold_messages": len(gold), "supplied_prediction_rows": len(predictions),
                       "matched_gold_ids": len(gold_ids & set(ids)),
                       "missing_gold_ids": len(gold_ids - set(ids)),
                       "duplicate_gold_ids": sum(value > 1 for key, value in Counter(ids).items() if key in gold_ids)},
        "summary": summary, "slices": slices, "run_errors": evaluation["run_errors"],
    }


def generate_report(datasets: Mapping[str, Sequence[Mapping]], predictions: Mapping,
                    *, reference: str, models: Sequence[str] = (), group_field="independent_group",
                    threshold=.5, bootstrap_samples=2000, seed=17, confidence=.95) -> dict:
    """Compare supplied datasets without dropping unavailable model/dataset pairs."""
    if not datasets or not reference or not group_field:
        raise ValueError("Declare datasets, a reference model, and a grouping field")
    if isinstance(threshold, bool) or not 0 <= threshold <= 1:
        raise ValueError("threshold must lie in [0,1]")
    if set(predictions) - set(datasets):
        raise ValueError("Predictions name an undeclared dataset")
    names = set(models) | {reference}
    for per_model in predictions.values():
        names.update(per_model)
    if any(not isinstance(name, str) or not name for name in names):
        raise ValueError("Model names must be nonempty strings")
    # Validate bootstrap settings even for a single-model/empty dataset report.
    paired_cluster_difference([], [], [], samples=bootstrap_samples, seed=seed, confidence=confidence)
    result = {
        "schema_version": 1, "kind": "paired_dataset_benchmark", "reference": reference,
        "operating_point": {"threshold": float(threshold), "primary_fixed_half": threshold == .5,
                            "calibrated": False, "selection": "Supplied fixed threshold; no threshold search performed"},
        "models": sorted(names), "datasets": {},
        "omitted_evaluator_fields": ["single_action_zero_error_upper95"],
        "notes": ["Missing/invalid predictions are failures in every gold-message denominator.",
                  "The evaluator's iid zero-error action-risk bound is omitted: independent action trials are not established. Cluster intervals concern paired accuracy differences only.",
                  "Supplied labels define the task; a classification dataset does not automatically supply OTP span/currentness gold.",
                  "Dataset results are reported separately; no pooled leaderboard or state-of-the-art claim is inferred.",
                  "No examples or raw source text are embedded in this report. Subgroups overlap and are descriptive."],
    }
    for dataset_name, source_rows in datasets.items():
        gold = list(source_rows)
        groups, grouping = _group_ids(gold, group_field)
        evaluated, compact = {}, {}
        for name in sorted(names):
            supplied = predictions.get(dataset_name, {}).get(name)
            rows = [] if supplied is None else list(supplied)
            evaluated[name] = evaluate_predictions(gold, rows, threshold)
            compact[name] = _compact_evaluation(evaluated[name], rows, gold, supplied is not None)
        comparisons = []
        for name in sorted(names - {reference}):
            comparison = paired_cluster_difference(
                [row["correct"] for row in evaluated[reference]["examples"]],
                [row["correct"] for row in evaluated[name]["examples"]], groups,
                samples=bootstrap_samples, seed=seed, confidence=confidence)
            comparison.update(reference=reference, candidate=name,
                              both_prediction_artifacts_available=all(compact[model]["prediction_artifact_available"]
                                                                      for model in (reference, name)),
                              reference_prediction_failures=compact[reference]["summary"]["prediction_failure_messages"],
                              candidate_prediction_failures=compact[name]["summary"]["prediction_failure_messages"])
            comparisons.append(comparison)
        result["datasets"][dataset_name] = {
            "messages": len(gold), "splits": dict(Counter(row.get("split", "unknown") for row in gold)),
            "grouping": grouping, "models": compact, "comparisons": comparisons,
        }
    return result


def _named_path(value):
    name, separator, filename = value.partition("=")
    if not separator or not name or not filename:
        raise argparse.ArgumentTypeError("Use NAME=PATH")
    return name, Path(filename)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--gold", action="append", required=True, type=_named_path, metavar="DATASET=PATH")
    parser.add_argument("--predictions", action="append", default=[], type=_named_path, metavar="DATASET:MODEL=PATH")
    parser.add_argument("--model", action="append", default=[], help="Declare a model even if its predictions are absent")
    parser.add_argument("--reference", required=True)
    parser.add_argument("--group-field", default="independent_group")
    parser.add_argument("--threshold", type=float, default=.5)
    parser.add_argument("--bootstrap-samples", type=int, default=2000)
    parser.add_argument("--seed", type=int, default=17)
    parser.add_argument("--confidence", type=float, default=.95)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.resolve() in {path.resolve() for _, path in args.gold + args.predictions}:
        parser.error("The report output must not overwrite a gold or prediction input")
    datasets, predictions, sources = {}, {}, {"gold": {}, "predictions": {}}
    for name, path in args.gold:
        if name in datasets or ":" in name:
            parser.error("Dataset names must be unique and cannot contain ':'")
        datasets[name] = read_jsonl(path)
        sources["gold"][name] = {"path": str(path), "sha256": sha256(path)}
    for pair, path in args.predictions:
        dataset, separator, model = pair.partition(":")
        if not separator or not model or dataset not in datasets:
            parser.error("Predictions require a declared DATASET:MODEL=PATH")
        per_model = predictions.setdefault(dataset, {})
        if model in per_model:
            parser.error("Each dataset/model prediction artifact must be declared only once")
        exists = path.is_file()
        per_model[model] = read_jsonl(path, tolerate_invalid=True) if exists else None
        sources["predictions"][pair] = {"path": str(path), "available": exists,
                                         "sha256": sha256(path) if exists else None}
    report = generate_report(datasets, predictions, reference=args.reference, models=args.model,
                             group_field=args.group_field, threshold=args.threshold,
                             bootstrap_samples=args.bootstrap_samples, seed=args.seed,
                             confidence=args.confidence)
    report["provenance"] = {"sources": sources, "reporter_sha256": sha256(Path(__file__)),
                            "evaluator_sha256": sha256(Path(__file__).with_name("evaluation.py")),
                            "numpy_version": np.__version__}
    write_json(args.output, report)
    print({"output": str(args.output), "datasets": len(datasets), "models": report["models"]})


if __name__ == "__main__":
    main()
