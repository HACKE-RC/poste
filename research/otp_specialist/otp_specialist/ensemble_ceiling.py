"""Oracle bounds for selecting or filtering two existing accepted output sets.

These use gold labels to calculate impossibility bounds, not predictions from a
deployable ensemble. Rejected proposals cannot be recovered by either operation.
"""

from __future__ import annotations

import argparse
from collections import Counter
from pathlib import Path

from .evaluation import evaluate_predictions, read_jsonl
from .experiment import sha256, write_json


def bounds(gold, left, right, threshold=.5):
    reports = [evaluate_predictions(gold, rows, threshold) for rows in (left, right)]
    counts = Counter()
    for a, b in zip(*(report["examples"] for report in reports), strict=True):
        if a["id"] != b["id"] or a["gold_values"] != b["gold_values"]:
            raise ValueError("Evaluators returned incompatible message order or gold")
        valid = [not (row["prediction_errors"] or row["preprocessing_failure"]) for row in (a, b)]
        values = [set(row["predicted_values"]) if okay else set()
                  for row, okay in zip((a, b), valid, strict=True)]
        target = set(a["gold_values"])
        counts["messages"] += 1
        counts["left_failures"] += not valid[0]
        counts["right_failures"] += not valid[1]
        counts["both_correct" if a["correct"] and b["correct"] else
               "left_only_correct" if a["correct"] else
               "right_only_correct" if b["correct"] else "both_wrong"] += 1
        counts["oracle_whole_output_correct"] += a["correct"] or b["correct"]
        # A valid source response is still required; an entirely failed input
        # pair is not silently converted into a correct empty decision.
        can_filter = any(valid) and not a["preprocessing_failure"] and target <= (values[0] | values[1])
        counts["oracle_filter_union_correct"] += can_filter
        counts["gold_missing_from_accepted_union"] += bool(target - (values[0] | values[1]))
    for name in ("messages", "left_failures", "right_failures", "both_correct", "left_only_correct",
                 "right_only_correct", "both_wrong", "oracle_whole_output_correct",
                 "oracle_filter_union_correct", "gold_missing_from_accepted_union"):
        counts.setdefault(name, 0)
    return {"counts": dict(counts), "threshold": threshold,
            "kind": "gold-informed bound, not deployable ensemble accuracy",
            "scope": "Select one complete accepted output, or remove any values from the union of accepted outputs. No new/rejected values may be added.",
            "limitations": ["Gold-dependent oracle has unavailable information at inference.",
                            "This does not bound a new scoring head over all proposals.",
                            "Reused development data provides diagnosis, not independent confirmation."]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("gold", "left", "right", "output"):
        parser.add_argument(f"--{name}", type=Path, required=True)
    parser.add_argument("--threshold", type=float, default=.5)
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Output already exists")
    paths = {name: getattr(args, name) for name in ("gold", "left", "right")}
    inputs = {name: {"path": str(path), "sha256": sha256(path)} for name, path in paths.items()}
    result = bounds(*(read_jsonl(paths[name]) for name in ("gold", "left", "right")), args.threshold)
    if any(sha256(paths[name]) != info["sha256"] for name, info in inputs.items()):
        raise ValueError("Input changed during analysis")
    result.update(inputs=inputs, source_sha256=sha256(Path(__file__)))
    write_json(args.output, result)
    print(result["counts"])


if __name__ == "__main__":
    main()
