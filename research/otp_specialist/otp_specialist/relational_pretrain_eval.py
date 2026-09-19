"""Source-only action scoring for the scratch relational pretraining canary."""

from __future__ import annotations

from collections import defaultdict
import math


ELIGIBLE = {"auth", "reset", "transaction"}


def score_predictions(rows: list[dict], predictions: list[dict], threshold: float = .5) -> dict:
    """Count every attempted view and compare occurrences, never just values."""
    if not 0 <= threshold <= 1:
        raise ValueError("Threshold must be a probability")
    if len(rows) != len(predictions):
        raise ValueError("Every attempted view needs a prediction or explicit error")
    if len({row["id"] for row in rows}) != len(rows):
        raise ValueError("Duplicate source IDs")
    records, groups, strata = [], defaultdict(list), defaultdict(list)
    for row, prediction in zip(rows, predictions, strict=True):
        if prediction["id"] != row["id"]:
            raise ValueError("Prediction order or identity changed")
        gold = {(s["start"], s["end"]): s for s in row["spans"]}
        if len(gold) != len(row["spans"]):
            raise ValueError("Duplicate gold occurrence intervals")
        expected = {key for key, s in gold.items()
                    if s["purpose"] in ELIGIBLE and s["status"] == "current"}
        expected_ids = {s["occurrence_id"] for key, s in gold.items() if key in expected}
        if expected_ids != set(row["expected_eligible_occurrence_ids"]):
            raise ValueError("Latent eligible set disagrees with annotated purpose/status")
        proposals = prediction.get("proposals", prediction.get("spans", []))
        predicted, accepted = {}, set()
        for proposal in proposals:
            start, end = proposal["start"], proposal["end"]
            if not 0 <= start < end <= len(row["text"]):
                raise ValueError("Prediction is outside source")
            if row["text"][start:end] != proposal["text"]:
                raise ValueError("Prediction did not copy the source exactly")
            if not math.isfinite(proposal["score"]):
                raise ValueError("Nonfinite action score")
            key = (start, end)
            if key in predicted:
                raise ValueError("Duplicate predicted occurrence")
            predicted[key] = proposal
            if proposal["score"] >= threshold:
                accepted.add(key)
        failed = bool(prediction.get("error"))
        exact = not failed and accepted == expected
        strict = not failed and predicted.keys() == gold.keys() and all(
            predicted[key]["purpose"] == s["purpose"] and
            predicted[key]["status"] == s["status"] for key, s in gold.items()
        )
        record = {"id": row["id"], "program_id": row["program_id"],
                  "view": row["view"], "kind": row["kind"], "error": prediction.get("error"),
                  "exact_action": exact, "strict_occurrences": strict,
                  "gold_occurrences": len(gold),
                  "recalled_occurrences": 0 if failed else len(gold.keys() & predicted.keys()),
                  "false_accepts": len(accepted - expected),
                  "missed_accepts": len(expected - accepted),
                  "expected_intervals": sorted(expected), "accepted_intervals": sorted(accepted),
                  "proposals": proposals}
        records.append(record)
        groups[row["program_id"]].append(record)
        strata[row["kind"]].append(record)
    if any(len(group) != 2 or {r["view"] for r in group} != {"original", "renamed"}
           for group in groups.values()):
        raise ValueError("Scoring requires exactly two corresponding views per program")

    def summarize(items):
        return {"attempted": len(items), "scored": sum(not r["error"] for r in items),
                "errors": sum(bool(r["error"]) for r in items),
                "exact_actions": sum(r["exact_action"] for r in items),
                "strict_occurrences": sum(r["strict_occurrences"] for r in items),
                "gold_occurrences": sum(r["gold_occurrences"] for r in items),
                "recalled_occurrences": sum(r["recalled_occurrences"] for r in items),
                "false_accepts": sum(r["false_accepts"] for r in items),
                "missed_accepts": sum(r["missed_accepts"] for r in items)}

    summary = summarize(records)
    summary.update(programs=len(groups),
                   both_view_exact_action_programs=sum(all(r["exact_action"] for r in group)
                                                       for group in groups.values()),
                   by_kind={kind: summarize(items) for kind, items in sorted(strata.items())})
    return {"threshold": threshold, "summary": summary, "records": records}


def evaluate_views(model, tokenizer, rows: list[dict], device: str,
                   batch_size: int = 16, threshold: float = .5) -> dict:
    """Gold labels enter scoring only; model inputs contain source text alone."""
    from .inference import predict_batch

    if batch_size < 1:
        raise ValueError("Batch size must be positive")
    model.eval()
    predictions = []
    for offset in range(0, len(rows), batch_size):
        part = rows[offset:offset + batch_size]
        source_only = [{"id": row["id"], "text": row["text"]} for row in part]
        try:
            predictions.extend(predict_batch(model, tokenizer, source_only, device))
        except (ValueError, RuntimeError) as error:
            predictions.extend({"id": row["id"], "spans": [],
                                "error": f"{type(error).__name__}: {error}"} for row in part)
    return score_predictions(rows, predictions, threshold)
