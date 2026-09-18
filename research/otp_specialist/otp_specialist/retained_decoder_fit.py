"""Read-only training fit at oracle spans in the retained-decoder experiment.

These diagnostics omit boundary confidence and proposal failures. They cannot
be compared with actual extraction accuracy and are not checkpoint selection.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path

import torch
from torch.nn import functional as F

from .evidence_diagnostics import binary_metrics, categorical_metrics
from .experiment import sha256, write_json
from .inference import load_checkpoint
from .retained_decoder_train import ARMS, RetainedSpanHead
from .schema import PURPOSES, STATUSES


def bound_probability_roundoff(values):
    """Summed FP32 softmax entries can exceed one by a few ulps.

    Clamp only tiny numerical excursions for probability-metric validation;
    fail on material range errors. This never changes a0.5 acceptance action.
    """
    tolerance = 4 * torch.finfo(values.dtype).eps
    if (not bool(torch.isfinite(values).all()) or bool((values < -tolerance).any())
            or bool((values > 1 + tolerance).any())):
        raise ValueError("Materially invalid eligibility probability")
    return values.clamp(0, 1)


@torch.inference_mode()
def score_cohort(head, records):
    roles, states, role_predictions, state_predictions, labels, probabilities = [], [], [], [], [], []
    documents, correct_documents, nonempty_documents = [], 0, 0
    losses = []
    excursions, raw_extrema = 0, []
    eligible_ids = [PURPOSES.index(name) for name in ("auth", "reset", "transaction")]
    current = STATUSES.index("current")
    for row in records:
        n = len(row["purpose"])
        if n:
            purpose, status = head(row["features"])
            score = purpose.softmax(-1)[:, eligible_ids].sum(-1) * status.softmax(-1)[:, current]
            excursions += int(((score < 0) | (score > 1)).sum())
            raw_extrema.extend((float(score.min()), float(score.max())))
            score = bound_probability_roundoff(score)
            target = torch.tensor([int(p) in eligible_ids and int(s) == current
                                   for p, s in zip(row["purpose"], row["status"], strict=True)])
            correct = bool(((score >= .5) == target).all())
            roles.extend(row["purpose"].tolist()); states.extend(row["status"].tolist())
            role_predictions.extend(purpose.argmax(-1).tolist()); state_predictions.extend(status.argmax(-1).tolist())
            labels.extend(target.tolist()); probabilities.extend(score.tolist())
            loss = F.cross_entropy(purpose, row["purpose"]) + .25 * F.cross_entropy(status, row["status"])
            losses.append(float(loss))
            nonempty_documents += 1
            documents.append({"id": row["id"], "candidate_count": n, "all_gold_span_decisions_correct": correct,
                              "purpose_predictions": purpose.argmax(-1).tolist(),
                              "status_predictions": status.argmax(-1).tolist(),
                              "eligibility_probabilities_without_boundary": score.tolist()})
        else:
            # Empty oracle span lists are trivially correct, not evidence that
            # a model abstains on all real proposals in the message.
            correct = True
            losses.append(0.)
            documents.append({"id": row["id"], "candidate_count": 0,
                              "all_gold_span_decisions_correct": True})
        correct_documents += correct
    return {"documents": len(records), "nonempty_documents": nonempty_documents,
            "empty_documents_trivially_correct": len(records) - nonempty_documents,
            "all_gold_span_decisions_correct_documents": correct_documents,
            "mean_document_training_objective_in_eval_mode": sum(losses) / len(losses),
            "probability_roundoff_clamps": excursions,
            "raw_probability_range": [min(raw_extrema), max(raw_extrema)] if raw_extrema else None,
            "purpose": categorical_metrics(roles, role_predictions, list(range(len(PURPOSES)))),
            "status": categorical_metrics(states, state_predictions, list(range(len(STATUSES)))),
            "eligibility_without_boundary": binary_metrics(labels, probabilities),
            "per_document": documents}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    parser.add_argument("--parent", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--pair", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Use a new output file; preserve earlier diagnostics")
    torch.set_num_threads(1)
    sources = [Path(__file__), *[Path(__file__).with_name(name) for name in (
        "retained_decoder_train.py", "inference.py", "model.py", "pretrained.py",
        "evidence_diagnostics.py", "schema.py", "experiment.py")]]
    checkpoints = {"unchanged_seed": args.parent, **{arm: args.pair / arm for arm in ARMS}}
    files = [args.cache, args.pair / "completion.json", *sources]
    for path in checkpoints.values():
        files.extend([path / "best.pt", *sorted((path / "tokenizer").glob("*"))])
    hashes = {str(path): sha256(path) for path in files if path.is_file()}
    completion = json.loads((args.pair / "completion.json").read_text())
    if not completion["complete"]:
        raise ValueError("The source training pair did not complete integrity checks")
    cache = torch.load(args.cache, weights_only=True, map_location="cpu")
    if any(value != 0. for value in cache["cached_decoder_max_abs_error"].values()):
        raise ValueError("Cached training features do not reproduce the original head")
    result = {"scope": "Exploratory training-only oracle-span fit; no model updates or threshold selection.",
              "limitations": "Boundary confidence and unannotated/false proposals are absent. Teacher annotations remain incomplete. Empty rows are trivially correct.",
              "hashes_before": hashes, "purpose_classes": PURPOSES, "status_classes": STATUSES,
              "arms": {}, "complete": False}
    write_json(args.output, result)
    for arm, path in checkpoints.items():
        model, _, checkpoint = load_checkpoint(path)
        head = RetainedSpanHead(model).eval()
        result["arms"][arm] = {"adaptation": checkpoint.get("retained_decoder_adaptation"),
                               "cohorts": {name: score_cohort(head, rows)
                                           for name, rows in cache["cohorts"].items()}}
        write_json(args.output, result)
        del model, head
    result["hashes_unchanged"] = all(Path(path).is_file() and sha256(path) == digest
                                      for path, digest in hashes.items())
    result["complete"] = result["hashes_unchanged"]
    write_json(args.output, result)
    if not result["complete"]:
        raise ValueError("An input or source changed during the diagnostic")
    for arm, value in result["arms"].items():
        print(arm, {name: {"documents_correct": item["all_gold_span_decisions_correct_documents"],
                          "documents": item["documents"], "purpose_correct": item["purpose"]["correct"],
                          "status_correct": item["status"]["correct"],
                          "candidates": item["purpose"]["candidates"]}
                    for name, item in value["cohorts"].items()})


if __name__ == "__main__":
    main()
