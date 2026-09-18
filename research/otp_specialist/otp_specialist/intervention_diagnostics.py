"""Offline, source-validated response analysis for aligned scene interventions.

Reports existing fixed-threshold predictions. Invariance can be consistently
wrong, so pair agreement and joint gold correctness are always kept separate.
"""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from pathlib import Path

from .evaluation import evaluate_predictions, read_jsonl
from .experiment import sha256, write_json


def summarize(gold, sidecars, predictions, threshold=.5):
    evaluated = evaluate_predictions(gold, predictions, threshold)
    if evaluated["run_errors"]:
        raise ValueError("Prediction run errors require resolution before paired diagnostics")
    examples = {row["id"]: row for row in evaluated["examples"]}
    annotation = {row["id"]: row for row in sidecars}
    if len(annotation) != len(sidecars) or set(annotation) != set(examples):
        raise ValueError("Unique sidecars must exactly cover evaluated IDs")
    groups = defaultdict(dict)
    for row in gold:
        meta = annotation[row["id"]]
        view = meta["intervention"]
        keys = meta["candidate_keys"]
        if len(keys) != len(row["spans"]) or len(set(keys)) != len(keys):
            raise ValueError("Candidate keys must uniquely align to gold occurrences")
        if view in groups[meta["pair_id"]]:
            raise ValueError("Duplicate intervention in scene")
        groups[meta["pair_id"]][view] = (row, meta, examples[row["id"]])
    counts = defaultdict(Counter)
    for views in groups.values():
        if set(views) != {"base", "value_rename", "status_flip", "irrelevant_append"}:
            raise ValueError("Every scene must contain all four declared views")
        base, base_meta, base_eval = views["base"]
        for view, (edited, edit_meta, edit_eval) in views.items():
            if view == "base":
                continue
            bucket = counts[view]
            bucket["message_pairs"] += 1
            valid = not any(r["prediction_errors"] or r["preprocessing_failure"] for r in (base_eval, edit_eval))
            bucket["valid_pairs"] += valid
            bucket["failed_pairs"] += not valid
            bucket["both_actions_correct"] += base_eval["correct"] and edit_eval["correct"]
            base_keys = dict(zip(base_meta["candidate_keys"], base["spans"], strict=True))
            edit_keys = dict(zip(edit_meta["candidate_keys"], edited["spans"], strict=True))
            if base_keys.keys() != edit_keys.keys():
                raise ValueError("Interventions must preserve occurrence identities")
            pair_gold_changes = any(base_keys[k]["eligible"] != edit_keys[k]["eligible"] for k in base_keys)
            bucket["gold_eligibility_changing_pairs"] += pair_gold_changes
            bucket["changing_pairs_both_actions_correct"] += pair_gold_changes and base_eval["correct"] and edit_eval["correct"]
            if not valid:
                continue
            # Value-level product acceptance is applied to each aligned gold
            # occurrence; repeated values are explicitly correlated observations.
            acceptance = []
            for key, original in base_keys.items():
                target = edit_keys[key]
                before = original["text"] in base_eval["predicted_values"]
                after = target["text"] in edit_eval["predicted_values"]
                changed = original["eligible"] != target["eligible"]
                prefix = "changed" if changed else "unchanged"
                bucket[prefix + "_gold_occurrences"] += 1
                bucket[prefix + "_acceptance_changed"] += before != after
                bucket[prefix + "_both_decisions_correct"] += before == original["eligible"] and after == target["eligible"]
                acceptance.append(before == after)
                proposals = (base_eval["proposal_values"], edit_eval["proposal_values"])
                bucket["occurrences_with_proposal_in_both"] += all(
                    values is not None and span["text"] in values
                    for span, values in zip((original, target), proposals, strict=True))
            # Do not let an extra wrongly accepted value disappear from the
            # invariant action signature merely because it lacks a gold key.
            extras = [set(e["predicted_values"]) - {span["text"] for span in r["spans"]}
                      for r, e in ((base, base_eval), (edited, edit_eval))]
            bucket["pairs_with_unannotated_accepted_values"] += any(extras)
            bucket["same_annotated_acceptance_no_extras"] += all(acceptance) and not any(extras)
    return {"scene_groups": len(groups), "threshold": threshold,
            "views": {view: dict(bucket) for view, bucket in sorted(counts.items())},
            "notes": ["No model calls, threshold search, or new training; only recorded predictions.",
                      "Repeated values and scene views are correlated; occurrence counts are not independent trials.",
                      "Acceptance invariance alone can be consistently wrong; joint correctness is reported separately.",
                      "Proposal availability is value-level diagnostic coverage, including recorded unresolved proposals.",
                      "Status edits can preserve eligibility; changed and unchanged gold decisions are reported separately."]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--gold", type=Path, required=True)
    parser.add_argument("--sidecar", type=Path, required=True)
    parser.add_argument("--prediction", action="append", required=True, help="name=path")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Output already exists")
    supplied = [item.split("=", 1) for item in args.prediction]
    if any(len(item) != 2 or not item[0] for item in supplied) or len({item[0] for item in supplied}) != len(supplied):
        parser.error("Predictions require unique name=path pairs")
    paths = {"gold": args.gold, "sidecar": args.sidecar, **{name: Path(path) for name, path in supplied}}
    inputs = {name: {"path": str(path), "sha256": sha256(path)} for name, path in paths.items()}
    gold, sidecars = read_jsonl(args.gold), read_jsonl(args.sidecar)
    reports = {name: summarize(gold, sidecars, read_jsonl(path)) for name, path in supplied}
    if any(sha256(paths[name]) != value["sha256"] for name, value in inputs.items()):
        raise ValueError("Input changed during diagnostics")
    write_json(args.output, {"inputs": inputs, "source_sha256": sha256(Path(__file__)), "models": reports})
    print({name: report["views"] for name, report in reports.items()})


if __name__ == "__main__":
    main()
