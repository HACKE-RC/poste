"""Source-validated OTP action evaluation and explicitly empirical calibration.

Offsets are Python Unicode code-point offsets into each gold row's ``text``.
Every gold message stays in denominators, including missing/invalid predictions.
Calibration may only inspect the calibration split, never a development or test
split. Scores are rankings; this module does not turn them into probabilities.
"""

from __future__ import annotations

from collections import Counter, defaultdict
from collections.abc import Iterable, Mapping, Sequence
import json
import math
from pathlib import Path
import statistics
from typing import Any


PURPOSES = {"auth", "reset", "transaction", "coupon", "reference", "other", "unresolved"}
STATUSES = {"current", "old", "example", "unresolved"}
ELIGIBLE_PURPOSES = {"auth", "reset", "transaction"}


def _number(value: Any) -> bool:
    if not isinstance(value, (int, float)) or isinstance(value, bool):
        return False
    try:
        return math.isfinite(value)
    except OverflowError:
        return False


def _ratio(numerator: int, denominator: int) -> float | None:
    return numerator / denominator if denominator else None


def zero_error_binomial_upper(n: int, alpha: float = 0.05) -> float | None:
    """One-sided exact upper bound after zero errors in n independent trials.

    This is not a deployment certificate; correlated templates are not
    independent trials. With no trials there is no estimated bound.
    """
    if isinstance(n, bool) or not isinstance(n, int) or n < 0:
        raise ValueError("n must be a nonnegative integer")
    if not _number(alpha) or not 0 < alpha < 1:
        raise ValueError("alpha must be in (0, 1)")
    return -math.expm1(math.log(alpha) / n) if n else None


def _span_error(span: Any, text: str, *, require_score: bool) -> str | None:
    if not isinstance(span, Mapping):
        return "span_not_object"
    start, end = span.get("start"), span.get("end")
    if any(isinstance(v, bool) or not isinstance(v, int) for v in (start, end)):
        return "offset_not_integer"
    if not 0 <= start < end <= len(text):
        return "offset_out_of_range"
    value = span.get("text")
    if not isinstance(value, str) or not value or text[start:end] != value:
        return "source_text_mismatch"
    if require_score and not _number(span.get("score")):
        return "score_not_finite_number"
    return None


def _gold_spans(text: str, spans: Any, message_id: str) -> set[str]:
    if not isinstance(spans, list):
        raise ValueError(f"Gold {message_id}: spans must be a list")
    values = set()
    for span in spans:
        error = _span_error(span, text, require_score=False)
        if error:
            raise ValueError(f"Gold {message_id}: {error}")
        if span.get("purpose") not in PURPOSES or span.get("status") not in STATUSES:
            raise ValueError(f"Gold {message_id}: unknown purpose/status")
        eligible = span.get("eligible")
        expected = span["purpose"] in ELIGIBLE_PURPOSES and span["status"] == "current"
        if not isinstance(eligible, bool) or eligible != expected:
            raise ValueError(f"Gold {message_id}: inconsistent eligibility")
        if eligible:
            values.add(span["text"])
    return values


def _prepare_gold(rows: Iterable[Mapping[str, Any]]) -> list[dict[str, Any]]:
    prepared, seen = [], set()
    for row in rows:
        if not isinstance(row, Mapping):
            raise ValueError("Gold rows must be objects")
        message_id = row.get("id")
        if not isinstance(message_id, str) or not message_id or message_id in seen:
            raise ValueError("Gold IDs must be unique nonempty strings")
        seen.add(message_id)
        text = row.get("text")
        if not isinstance(text, str):
            raise ValueError(f"Gold {message_id}: text must be a string")
        values = _gold_spans(text, row.get("spans"), message_id)
        loss = row.get("normalization_loss")
        preprocessing_failure = False
        if loss is not None:
            if not isinstance(loss, Mapping) or not isinstance(loss.get("eligible_code_changed"), bool):
                raise ValueError(f"Gold {message_id}: malformed normalization_loss")
            original_text = loss.get("original_text")
            if not isinstance(original_text, str):
                raise ValueError(f"Gold {message_id}: missing original normalization text")
            original_values = _gold_spans(original_text, loss.get("original_spans"), message_id)
            supplied_values = loss.get("expected_eligible_values")
            if not isinstance(supplied_values, list) or not all(isinstance(v, str) for v in supplied_values):
                raise ValueError(f"Gold {message_id}: malformed original eligible values")
            if set(supplied_values) != original_values:
                raise ValueError(f"Gold {message_id}: original eligible values disagree with raw gold")
            preprocessing_failure = loss["eligible_code_changed"]
            if preprocessing_failure:
                values = original_values
        family = row.get("family", "unknown")
        tags = row.get("tags", [])
        if not isinstance(family, str) or not isinstance(tags, list) or not all(isinstance(t, str) for t in tags):
            raise ValueError(f"Gold {message_id}: malformed family/tags")
        prepared.append({"row": row, "values": values, "preprocessing_failure": preprocessing_failure})
    return prepared


def _prediction_index(rows: Iterable[Any], gold_ids: set[str]):
    indexed, run_errors = defaultdict(list), []
    for position, row in enumerate(rows):
        if not isinstance(row, Mapping) or not isinstance(row.get("id"), str) or not row.get("id"):
            run_errors.append({"row_index": position, "error": "missing_prediction_id"})
            continue
        if row["id"] not in gold_ids:
            run_errors.append({"row_index": position, "id": row["id"], "error": "unknown_prediction_id"})
            continue
        indexed[row["id"]].append(row)
    return indexed, run_errors


def _validate_predictions(rows: Sequence[Mapping[str, Any]], text: str, threshold: float):
    errors, accepted, proposals = [], [], None
    latency = None
    proposal_errors = []
    if len(rows) != 1:
        return [], ["missing_prediction" if not rows else "duplicate_prediction_id"], None, None, []
    row = rows[0]
    if row.get("error") not in (None, ""):
        errors.append("worker_error")
    unresolved = row.get("unresolved", [])
    if not isinstance(unresolved, list):
        errors.append("unresolved_not_list")
    else:
        for span in unresolved:
            error = _span_error(span, text, require_score=True)
            if error:
                errors.append(error)
            elif span["score"] >= threshold:
                errors.append("unresolved_window_boundary")
    if "latency_ms" in row and row["latency_ms"] is not None:
        if not _number(row["latency_ms"]) or row["latency_ms"] < 0:
            errors.append("invalid_latency")
        else:
            latency = float(row["latency_ms"])
    spans = row.get("spans")
    if not isinstance(spans, list):
        errors.append("spans_not_list")
    else:
        for span in spans:
            error = _span_error(span, text, require_score=True)
            if error:
                errors.append(error)
            elif span["score"] >= threshold:
                accepted.append({"start": span["start"], "end": span["end"], "text": span["text"], "score": float(span["score"])})
    if "proposals" in row:
        proposals = set()
        if not isinstance(row["proposals"], list):
            proposal_errors.append("proposals_not_list")
        else:
            for span in row["proposals"]:
                error = _span_error(span, text, require_score=False)
                if error:
                    proposal_errors.append(error)
                else:
                    proposals.add(span["text"])
    # Validate every returned span before filtering. A low score cannot hide a
    # malformed span, and a partially valid response is not silently accepted.
    return ([] if errors else accepted), sorted(set(errors)), latency, proposals, sorted(set(proposal_errors))


def _action(values: set[str]) -> str:
    return "no_result" if not values else "copy" if len(values) == 1 else "picker"


def _summary(examples: Sequence[Mapping[str, Any]]) -> dict[str, Any]:
    total = len(examples)
    positive = sum(bool(row["gold_values"]) for row in examples)
    single = [row for row in examples if row["action"] == "copy"]
    nonempty = [row for row in examples if row["action"] in ("copy", "picker")]
    wrong_single = sum(not row["correct"] for row in single)
    correct_positive = sum(row["correct"] and bool(row["gold_values"]) for row in examples)
    no_code_false_positives = sum(not row["gold_values"] for row in nonempty)
    tp = sum(row["true_positive_codes"] for row in examples)
    fp = sum(row["false_positive_codes"] for row in examples)
    fn = sum(row["false_negative_codes"] for row in examples)
    failures = sum(bool(row["prediction_errors"]) or row["preprocessing_failure"] for row in examples)
    prediction_failures = sum(bool(row["prediction_errors"]) for row in examples)
    times = sorted(row["latency_ms"] for row in examples if row["latency_ms"] is not None)
    proposal_present = any(row["proposal_values"] is not None for row in examples)
    proposal_tp = sum(len(set(row["gold_values"]) & set(row["proposal_values"] or [])) for row in examples)
    gold_code_count = tp + fn
    failure_types = Counter(error for row in examples for error in row["prediction_errors"])
    failure_types["normalization_loss"] += sum(row["preprocessing_failure"] for row in examples)
    return {
        "messages": total, "positive_messages": positive, "no_code_messages": total - positive,
        "correct_actions": sum(row["correct"] for row in examples),
        "exact_action_accuracy": _ratio(sum(row["correct"] for row in examples), total),
        "true_positive_codes": tp, "false_positive_codes": fp, "false_negative_codes": fn,
        "code_precision": _ratio(tp, tp + fp), "code_recall": _ratio(tp, tp + fn),
        "code_f1": _ratio(2 * tp, 2 * tp + fp + fn),
        "correct_positive_actions": correct_positive,
        "correct_positive_action_coverage": _ratio(correct_positive, positive),
        "accepted_nonempty_actions": len(nonempty),
        "wrong_nonempty_actions": sum(not row["correct"] for row in nonempty),
        "accepted_single_actions": len(single), "wrong_single_actions": wrong_single,
        "accepted_single_action_risk": _ratio(wrong_single, len(single)),
        "accepted_single_action_coverage": _ratio(len(single), total),
        "correct_single_action_coverage_of_positives": _ratio(sum(row["correct"] for row in single), positive),
        "single_action_zero_error_upper95": zero_error_binomial_upper(len(single)) if not wrong_single else None,
        "no_code_false_positives": no_code_false_positives,
        "no_code_false_positive_rate": _ratio(no_code_false_positives, total - positive),
        "failure_messages": failures, "prediction_failure_messages": prediction_failures,
        "preprocessing_loss_messages": sum(row["preprocessing_failure"] for row in examples),
        "completion_rate": _ratio(total - failures, total),
        "prediction_completion_rate": _ratio(total - prediction_failures, total),
        "failure_types": {key: value for key, value in sorted(failure_types.items()) if value},
        "proposal_recall": _ratio(proposal_tp, gold_code_count) if proposal_present else None,
        "proposal_reporting_messages": sum(row["proposal_values"] is not None for row in examples),
        "latency_ms": {
            "observed_messages": len(times), "missing_messages": total - len(times),
            "median": statistics.median(times) if times else None,
            "p95": times[math.ceil(.95 * len(times)) - 1] if times else None,
            "maximum": max(times) if times else None,
        },
    }


def evaluate_predictions(
    gold_rows: Iterable[Mapping[str, Any]], prediction_rows: Iterable[Any], threshold: float = 0.0,
) -> dict[str, Any]:
    """Evaluate exact UI actions after source validation and distinct-value dedupe."""
    if not _number(threshold):
        raise ValueError("threshold must be a finite number")
    gold = _prepare_gold(gold_rows)
    indexed, run_errors = _prediction_index(prediction_rows, {item["row"]["id"] for item in gold})
    examples = []
    for item in gold:
        row, expected = item["row"], item["values"]
        spans, errors, latency, proposals, proposal_errors = _validate_predictions(indexed[row["id"]], row["text"], threshold)
        values = {span["text"] for span in spans}
        action = "error" if errors else _action(values)
        correct = not errors and values == expected and not item["preprocessing_failure"]
        examples.append({
            "id": row["id"], "scene_id": row.get("scene_id"), "family": row.get("family", "unknown"),
            "split": row.get("split"), "variant": row.get("variant"), "tags": sorted(set(row.get("tags", []))),
            "gold_values": sorted(expected), "predicted_values": sorted(values),
            "gold_action": _action(expected), "action": action, "correct": correct,
            "true_positive_codes": len(values & expected), "false_positive_codes": len(values - expected),
            "false_negative_codes": len(expected - values), "accepted_spans": spans,
            "prediction_errors": errors, "preprocessing_failure": item["preprocessing_failure"],
            "proposal_values": sorted(proposals) if proposals is not None else None,
            "proposal_errors": proposal_errors, "latency_ms": latency,
        })
    families, tags = defaultdict(list), defaultdict(list)
    for example in examples:
        families[example["family"]].append(example)
        for tag in example["tags"]:
            tags[tag].append(example)
    return {
        "schema_version": 1, "threshold": float(threshold), "summary": _summary(examples),
        "slices": {"family": {k: _summary(v) for k, v in sorted(families.items())},
                   "tags": {k: _summary(v) for k, v in sorted(tags.items())}},
        "examples": examples, "run_errors": run_errors,
        "definitions": {
            "correct_action": "No-result, single-copy, or exact-set picker must equal the gold action; copying one valid code from a multi-code message is wrong.",
            "code_metrics": "Micro counts of exact distinct source strings per message; no whitespace/case/Unicode normalization of code values.",
            "single_action_risk": "Wrong accepted single-copy actions divided by all accepted single-copy actions; zero accepted actions gives null.",
            "positive_coverage": "Exactly correct nonempty UI actions divided by all gold-positive messages; negative no-result messages give no credit.",
            "errors": "Missing, duplicate, malformed, and worker-error predictions remain gold-message failures; invalid output is rejected before scoring.",
            "no_code_false_positive_rate": "Valid nonempty UI actions on gold-negative messages divided by all gold-negative messages, including failures; inspect failure rate alongside FPR.",
            "normalization_loss": "Original eligible values remain end-to-end targets when preprocessing changed a code; affected rows remain explicit failures.",
            "confidence_bound": "One-sided 95% zero-error binomial bound assumes independent trials; correlated synthetic families and threshold selection prevent a certification claim.",
        },
    }


def calibrate_threshold(
    gold_rows: Iterable[Mapping[str, Any]], prediction_rows: Iterable[Any], *, thresholds: Sequence[float],
    max_wrong_single_actions: int = 0, max_empirical_single_action_risk: float = 0.0,
    max_wrong_nonempty_actions: int = 0,
) -> dict[str, Any]:
    """Choose from a declared grid using calibration rows only; no certification."""
    gold, predictions = list(gold_rows), list(prediction_rows)
    if not gold or any(not isinstance(row, Mapping) or row.get("split") != "calibration" for row in gold):
        raise ValueError("Threshold calibration requires a nonempty calibration-only gold split")
    if not thresholds or any(not _number(value) for value in thresholds) or len(set(thresholds)) != len(thresholds):
        raise ValueError("Declare a nonempty grid of unique finite thresholds")
    if isinstance(max_wrong_single_actions, bool) or not isinstance(max_wrong_single_actions, int) or max_wrong_single_actions < 0:
        raise ValueError("max_wrong_single_actions must be a nonnegative integer")
    if isinstance(max_wrong_nonempty_actions, bool) or not isinstance(max_wrong_nonempty_actions, int) or max_wrong_nonempty_actions < 0:
        raise ValueError("max_wrong_nonempty_actions must be a nonnegative integer")
    if not _number(max_empirical_single_action_risk) or not 0 <= max_empirical_single_action_risk <= 1:
        raise ValueError("max_empirical_single_action_risk must be in [0,1]")
    candidates, best = [], None
    for threshold in thresholds:
        report = evaluate_predictions(gold, predictions, threshold)
        summary = report["summary"]
        reasons = []
        if summary["wrong_single_actions"] > max_wrong_single_actions:
            reasons.append("wrong_single_action_budget_exceeded")
        if summary["wrong_nonempty_actions"] > max_wrong_nonempty_actions:
            reasons.append("wrong_nonempty_action_budget_exceeded")
        risk = summary["accepted_single_action_risk"]
        if risk is not None and risk > max_empirical_single_action_risk:
            reasons.append("empirical_single_action_risk_exceeded")
        if not summary["accepted_nonempty_actions"] or not summary["correct_positive_actions"]:
            reasons.append("no_correct_positive_actions_accepted")
        if report["run_errors"]:
            reasons.append("prediction_run_integrity_errors")
        feasible = not reasons
        candidates.append({"threshold": float(threshold), "feasible": feasible, "reasons": reasons, "summary": summary})
        # Gold-positive count is fixed across the grid. Prioritize all positive
        # actions, including pickers; then single-copy utility, fewer wrong
        # nonempty actions, and the higher threshold as declared tie-breaks.
        rank = (summary["correct_positive_actions"],
                summary["accepted_single_actions"] - summary["wrong_single_actions"],
                -summary["wrong_nonempty_actions"], float(threshold))
        if feasible and (best is None or rank > best[0]):
            best = (rank, report)
    selected = best[1] if best is not None else None
    return {
        "schema_version": 1, "kind": "empirical_threshold_calibration", "split": "calibration",
        "certified": False, "threshold": selected["threshold"] if selected else None,
        "feasible": selected is not None, "declared_thresholds": [float(value) for value in thresholds],
        "objective": "maximize_correct_positive_action_coverage",
        "tie_breaks": ["more_correct_single_actions", "fewer_wrong_nonempty_actions", "higher_threshold"],
        "constraints": {"max_wrong_single_actions": max_wrong_single_actions,
                        "max_wrong_nonempty_actions": max_wrong_nonempty_actions,
                        "max_empirical_single_action_risk": float(max_empirical_single_action_risk)},
        "summary": selected["summary"] if selected else None, "selected_evaluation": selected,
        "candidates": candidates,
        "note": "Calibration-set empirical selection only. No certified deployment risk; final evaluation must remain untouched. All-abstain or zero-correct-positive choices are infeasible.",
    }


def read_jsonl(path: str | Path, *, tolerate_invalid: bool = False) -> list[Any]:
    """Malformed prediction lines become explicit orphan errors when requested."""
    rows = []
    with Path(path).open(encoding="utf-8") as handle:
        for line_number, line in enumerate(handle, 1):
            if not line.strip():
                continue
            try:
                rows.append(json.loads(line))
            except json.JSONDecodeError:
                if not tolerate_invalid:
                    raise
                rows.append({"error": "malformed_json", "line_number": line_number})
    return rows


def write_report(report: Mapping[str, Any], path: str | Path) -> None:
    Path(path).write_text(json.dumps(report, ensure_ascii=False, indent=2, allow_nan=False) + "\n", encoding="utf-8")
