"""Pure-Python saved-prediction metrics for paired counterfactual source roots.

UI actions deduplicate literal values. The historical scratch scorer instead
matches accepted occurrence intervals; both definitions are reported explicitly.
No model, tokenizer, threshold search or training artifact is loaded here.
"""
from __future__ import annotations

from collections import Counter, defaultdict
import math

ELIGIBLE = {"auth", "reset", "transaction"}


def _ratio(numerator, denominator):
    return numerator / denominator if denominator else None


def _inventory(programs):
    rows, grouped, seen_programs = {}, defaultdict(list), set()
    for program in programs:
        if program["id"] in seen_programs:
            raise ValueError("Duplicate program ID")
        seen_programs.add(program["id"])
        if len(program["views"]) != 2 or {v["view"] for v in program["views"]} != {"original", "renamed"}:
            raise ValueError("Each program requires both renamed views")
        for view in program["views"]:
            if view["id"] in rows or view["program_id"] != program["id"]:
                raise ValueError("Duplicate source ID or changed program correspondence")
            ids = [span["occurrence_id"] for span in view["spans"]]
            if len(ids) != len(set(ids)):
                raise ValueError("Duplicate source occurrence IDs")
            for span in view["spans"]:
                if (not 0 <= span["start"] < span["end"] <= len(view["text"])
                        or view["text"][span["start"]:span["end"]] != span["text"]
                        or span["eligible"] != (span["purpose"] in ELIGIBLE and span["status"] == "current")):
                    raise ValueError("Invalid source annotation or eligibility")
            eligible_ids = {s["occurrence_id"] for s in view["spans"] if s["eligible"]}
            if eligible_ids != set(view["expected_eligible_occurrence_ids"]):
                raise ValueError("Gold eligible occurrence inventory differs")
            rows[view["id"]] = (view, program)
        grouped[program["root_program_id"]].append(program)
    roots = {}
    for root_id, pair in grouped.items():
        bases = [p for p in pair if p["counterfactual_kind"] == "base"]
        if len(pair) != 2 or len(bases) != 1:
            raise ValueError("Each root requires exactly one base and one counterfactual state")
        base = bases[0]
        counter = next(p for p in pair if p is not base)
        ordered = [next(v for v in p["views"] if v["view"] == variant)
                   for p in (base, counter) for variant in ("original", "renamed")]
        partitions, signatures, occurrence_sets = [], [], []
        for view in ordered:
            equal_values = defaultdict(list)
            for span in view["spans"]:
                equal_values[span["text"]].append(span["occurrence_id"])
            # Name each equal-value group by its smallest stable occurrence ID.
            # This preserves UI deduplication without matching changing offsets
            # or interpreting a renamed literal as a semantic action change.
            partition = {occurrence: min(members) for members in equal_values.values() for occurrence in members}
            eligible_ids = set(view["expected_eligible_occurrence_ids"])
            partitions.append(partition)
            signatures.append({partition[key] for key in eligible_ids})
            occurrence_sets.append(eligible_ids)
        if any(partition != partitions[0] for partition in partitions):
            raise ValueError("Value equality or occurrence identity changed across a root")
        if signatures[0] != signatures[1] or signatures[2] != signatures[3]:
            raise ValueError("Renaming changed the expected action")
        roots[root_id] = {"root_program_id": root_id, "view_ids": [v["id"] for v in ordered],
                          "action_changing": signatures[0] != signatures[2],
                          "occurrence_eligibility_changing": occurrence_sets[0] != occurrence_sets[2],
                          "any_actionable": bool(signatures[0] or signatures[2]),
                          "all_four_actionable": bool(signatures[0] and signatures[2])}
    return rows, roots


def _accepted(prediction, source, threshold):
    if prediction is None:
        return [], "missing_prediction"
    if prediction.get("error"):
        return [], "prediction_error"
    proposals = prediction.get("spans", prediction.get("proposals"))
    if not isinstance(proposals, list):
        return [], "proposals_not_list"
    accepted, seen = [], set()
    for span in proposals:
        if not isinstance(span, dict):
            return [], "malformed_proposal"
        start, end, score = span.get("start"), span.get("end"), span.get("score")
        if (type(start) is not int or type(end) is not int
                or not 0 <= start < end <= len(source)
                or source[start:end] != span.get("text")):
            return [], "proposal_not_source_exact"
        # The upper allowance covers ordinary FP32 probability roundoff only;
        # raw scores still decide the fixed threshold, with no numerical repair.
        if type(score) not in (float, int) or not math.isfinite(score) or not 0 <= score <= 1 + 4 * 2**-23:
            return [], "invalid_score"
        if (start, end) in seen:
            return [], "duplicate_proposal"
        seen.add((start, end))
        if score >= threshold:
            accepted.append(span)
    unresolved = prediction.get("unresolved", [])
    if not isinstance(unresolved, list):
        return [], "malformed_unresolved"
    for span in unresolved:
        if not isinstance(span, dict) or type(span.get("score")) not in (float, int) or not math.isfinite(span["score"]):
            return [], "malformed_unresolved"
        if span["score"] >= threshold:
            return [], "unresolved_source_boundary"
    return accepted, None


def _view_summary(records):
    positive = [r for r in records if r["actionable"]]
    negative = [r for r in records if not r["actionable"]]
    failures = sum(r["error"] is not None for r in records)
    negative_failures = sum(r["error"] is not None for r in negative)
    false_accepts = sum(not r["error"] and r["accepted_values"] > 0 for r in negative)
    correct = sum(r["ui_exact_action"] for r in records)
    positive_correct = sum(r["ui_exact_action"] for r in positive)
    return {"attempted_views": len(records), "scored_views": len(records) - failures,
            "error_views": failures, "ui_exact_actions": correct,
            "ui_exact_action_accuracy": _ratio(correct, len(records)),
            "occurrence_exact_actions": sum(r["occurrence_exact_action"] for r in records),
            "actionable_views": len(positive), "actionable_ui_exact_actions": positive_correct,
            "actionable_accuracy": _ratio(positive_correct, len(positive)),
            "no_action_views": len(negative), "no_action_false_accept_views": false_accepts,
            "no_action_error_views": negative_failures,
            "no_action_false_accept_rate_observed": _ratio(false_accepts, len(negative) - negative_failures),
            "no_action_false_accept_rate_bounds": [_ratio(false_accepts, len(negative)),
                                                    _ratio(false_accepts + negative_failures, len(negative))]}


def _root_summary(roots):
    def count(items):
        correct = sum(r["all_four_ui_exact"] for r in items)
        return {"roots": len(items), "all_four_ui_exact_roots": correct,
                "all_four_ui_accuracy": _ratio(correct, len(items)),
                "all_four_occurrence_exact_roots": sum(r["all_four_occurrence_exact"] for r in items)}
    return {"all": count(roots),
            "action_changing": count([r for r in roots if r["action_changing"]]),
            "occurrence_eligibility_changing": count([r for r in roots if r["occurrence_eligibility_changing"]]),
            "any_actionable": count([r for r in roots if r["any_actionable"]]),
            "binding_changing_action_invariant": count([r for r in roots if
                r["occurrence_eligibility_changing"] and not r["action_changing"]])}


def score_predictions(programs, predictions, threshold=.5):
    """Missing/duplicate/failed predictions never disappear from denominators."""
    if type(threshold) not in (float, int) or not math.isfinite(threshold) or not 0 <= threshold <= 1:
        raise ValueError("Invalid fixed threshold")
    sources, roots = _inventory(programs)
    indexed, duplicate_ids, unexpected_ids = {}, set(), []
    for prediction in predictions:
        identifier = prediction.get("id") if isinstance(prediction, dict) else None
        if not isinstance(identifier, str) or identifier not in sources:
            unexpected_ids.append(identifier)
        elif identifier in indexed:
            duplicate_ids.add(identifier)
        else:
            indexed[identifier] = prediction
    records = []
    for identifier, (view, program) in sources.items():
        accepted, error = _accepted(indexed.get(identifier), view["text"], threshold)
        if identifier in duplicate_ids:
            accepted, error = [], "duplicate_prediction_id"
        values = {span["text"] for span in accepted}
        intervals = {(span["start"], span["end"]) for span in accepted}
        gold = [span for span in view["spans"] if span["eligible"]]
        records.append({"id": identifier, "root_program_id": program["root_program_id"],
                        "program_id": program["id"], "view": view["view"],
                        "state": "base" if program["counterfactual_kind"] == "base" else "counterfactual",
                        "error": error, "actionable": bool(gold), "accepted_values": len(values),
                        "ui_exact_action": error is None and values == {span["text"] for span in gold},
                        "occurrence_exact_action": error is None and intervals == {(s["start"], s["end"]) for s in gold}})
    by_id = {record["id"]: record for record in records}
    for group in roots.values():
        members = [by_id[identifier] for identifier in group["view_ids"]]
        group["all_four_ui_exact"] = all(item["ui_exact_action"] for item in members)
        group["all_four_occurrence_exact"] = all(item["occurrence_exact_action"] for item in members)
    root_records = list(roots.values())
    summary = _view_summary(records)
    summary["by_state"] = {state: _view_summary([r for r in records if r["state"] == state])
                           for state in ("base", "counterfactual")}
    summary["root_metrics"] = _root_summary(root_records)
    return {"threshold": threshold, "summary": summary, "records": records, "roots": root_records,
            "integrity": {"valid": not unexpected_ids and not duplicate_ids and not summary["error_views"],
                          "unexpected_prediction_ids": unexpected_ids,
                          "duplicate_prediction_ids": sorted(duplicate_ids),
                          "errors": dict(Counter(r["error"] for r in records if r["error"]))}}


def compare_predictions(programs, raw_predictions, equality_predictions, threshold=.5):
    raw = score_predictions(programs, raw_predictions, threshold)
    equality = score_predictions(programs, equality_predictions, threshold)

    def paired(left, right, key):
        if len(left) != len(right):
            raise ValueError("Paired comparison denominator differs")
        counts = Counter("wins" if not a[key] and b[key] else "losses" if a[key] and not b[key]
                         else "both_correct" if a[key] else "both_wrong"
                         for a, b in zip(left, right, strict=True))
        return {"attempted": len(left), **{name: counts[name] for name in ("wins", "losses", "both_correct", "both_wrong")},
                "net_gain": counts["wins"] - counts["losses"]}

    changes = {"ui_exact_actions": paired(raw["records"], equality["records"], "ui_exact_action"),
               "occurrence_exact_actions": paired(raw["records"], equality["records"], "occurrence_exact_action"),
               "actionable_ui_actions": paired([r for r in raw["records"] if r["actionable"]],
                                                 [r for r in equality["records"] if r["actionable"]], "ui_exact_action"),
               "all_four_roots": paired(raw["roots"], equality["roots"], "all_four_ui_exact"),
               "all_four_action_changing_roots": paired([r for r in raw["roots"] if r["action_changing"]],
                                                        [r for r in equality["roots"] if r["action_changing"]], "all_four_ui_exact"),
               "all_four_occurrence_changing_roots": paired(
                   [r for r in raw["roots"] if r["occurrence_eligibility_changing"]],
                   [r for r in equality["roots"] if r["occurrence_eligibility_changing"]],
                   "all_four_occurrence_exact")}
    return {"raw": raw, "equality": equality, "raw_to_equality": changes}
