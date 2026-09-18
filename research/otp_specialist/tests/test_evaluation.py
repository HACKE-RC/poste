import copy
import json
import math
from pathlib import Path
import tempfile
import unittest

from otp_specialist.evaluation import (
    calibrate_threshold,
    evaluate_predictions,
    read_jsonl,
    write_report,
    zero_error_binomial_upper,
)


def gold(message_id, text, codes=(), *, split="development", family="unit", tags=()):
    spans, cursor = [], 0
    for entry in codes:
        value, purpose, status = (entry, "auth", "current") if isinstance(entry, str) else entry
        start = text.index(value, cursor)
        end = start + len(value)
        spans.append({"start": start, "end": end, "text": value, "purpose": purpose,
                      "status": status, "eligible": purpose in {"auth", "reset", "transaction"} and status == "current"})
        cursor = end
    return {"id": message_id, "scene_id": message_id, "family": family, "split": split,
            "variant": "original", "subject": "", "body": text, "html": "", "text": text,
            "spans": spans, "tags": list(tags)}


def prediction(row, values=(), *, latency=2.0):
    spans, cursor = [], 0
    for entry in values:
        value, score = (entry, .9) if isinstance(entry, str) else entry
        start = row["text"].index(value, cursor)
        spans.append({"start": start, "end": start + len(value), "text": value, "score": score})
        cursor = start + len(value)
    return {"id": row["id"], "spans": spans, "latency_ms": latency}


class ActionEvaluationTests(unittest.TestCase):
    def test_exact_actions_penalize_missing_second_code_and_false_copy(self):
        rows = [gold("n", "Reference 3300", [("3300", "reference", "current")]),
                gold("s", "Use 1100", ["1100"]),
                gold("m", "Use 2200 and 4400", ["2200", "4400"]),
                gold("miss", "Use 5500", ["5500"])]
        preds = [prediction(rows[0], ["3300"]), prediction(rows[1], ["1100"]),
                 prediction(rows[2], ["2200"]), prediction(rows[3])]
        report = evaluate_predictions(rows, preds)
        summary = report["summary"]
        self.assertEqual(summary["messages"], 4)
        self.assertEqual(summary["exact_action_accuracy"], .25)
        self.assertEqual(summary["wrong_single_actions"], 2)
        self.assertAlmostEqual(summary["accepted_single_action_risk"], 2 / 3)
        self.assertEqual(summary["accepted_single_action_coverage"], .75)
        self.assertAlmostEqual(summary["correct_positive_action_coverage"], 1 / 3)
        self.assertEqual(summary["no_code_false_positive_rate"], 1)
        self.assertAlmostEqual(summary["code_precision"], 2 / 3)
        self.assertEqual(summary["code_recall"], .5)
        self.assertAlmostEqual(summary["code_f1"], 4 / 7)
        self.assertFalse(report["examples"][2]["correct"])
        self.assertEqual(report["examples"][2]["gold_action"], "picker")

    def test_exact_picker_and_distinct_value_dedupe(self):
        row = gold("repeat", "Use 0012; again 0012; also Q7w9", ["0012", "0012", "Q7w9"])
        pred = prediction(row, ["0012", "0012", "Q7w9"])
        report = evaluate_predictions([row], [pred])
        self.assertEqual(report["summary"]["true_positive_codes"], 2)
        self.assertEqual(report["summary"]["exact_action_accuracy"], 1)
        self.assertEqual(report["examples"][0]["action"], "picker")
        self.assertEqual(report["summary"]["accepted_single_actions"], 0)
        self.assertIsNone(report["summary"]["accepted_single_action_risk"])

    def test_duplicate_mentions_of_one_value_copy_once(self):
        row = gold("repeat", "Use 0012; repeat 0012", ["0012", "0012"])
        report = evaluate_predictions([row], [prediction(row, ["0012", "0012"])])
        self.assertEqual(report["examples"][0]["action"], "copy")
        self.assertEqual(report["summary"]["true_positive_codes"], 1)

    def test_unicode_offsets_and_exact_format(self):
        row = gold("unicode", "🔑 Enter Å7\u00a0M2, exactly.", ["Å7\u00a0M2"])
        pred = prediction(row, ["Å7\u00a0M2"])
        self.assertEqual(evaluate_predictions([row], [pred])["summary"]["exact_action_accuracy"], 1)
        bad = copy.deepcopy(pred)
        bad["spans"][0]["start"] += 3  # UTF-8-byte offset is not a code-point offset.
        bad["spans"][0]["end"] += 3
        report = evaluate_predictions([row], [bad])
        self.assertEqual(report["summary"]["failure_messages"], 1)
        self.assertEqual(report["summary"]["false_negative_codes"], 1)
        bad = copy.deepcopy(pred)
        bad["spans"][0]["text"] = "Å7 M2"
        self.assertEqual(evaluate_predictions([row], [bad])["summary"]["failure_messages"], 1)

    def test_missing_duplicate_timeout_and_malformed_stay_in_denominator(self):
        rows = [gold(str(i), "Use 4400", ["4400"]) for i in range(5)]
        pred = prediction(rows[1], ["4400"])
        timeout = {"id": "2", "spans": [], "error": "timeout", "latency_ms": 900}
        invalid = prediction(rows[3], ["4400"])
        invalid["spans"][0]["score"] = math.nan
        negative = gold("4", "No active request")
        rows[4] = negative
        report = evaluate_predictions(rows, [pred, pred, timeout, invalid, {"id": "4", "spans": None}])
        summary = report["summary"]
        self.assertEqual(summary["messages"], 5)
        self.assertEqual(summary["failure_messages"], 5)
        self.assertEqual(summary["exact_action_accuracy"], 0)
        self.assertEqual(summary["completion_rate"], 0)
        self.assertEqual(summary["false_negative_codes"], 4)
        self.assertEqual(summary["no_code_messages"], 1)
        self.assertEqual(summary["no_code_false_positive_rate"], 0)
        self.assertEqual(summary["latency_ms"]["maximum"], 900)
        self.assertEqual(summary["failure_types"]["missing_prediction"], 1)
        self.assertEqual(summary["failure_types"]["duplicate_prediction_id"], 1)

    def test_low_score_cannot_hide_invalid_span(self):
        row = gold("bad", "Use 1234", ["1234"])
        pred = prediction(row, [("1234", .99)])
        pred["spans"].append({"start": -1, "end": 2, "text": "xx", "score": .01})
        report = evaluate_predictions([row], [pred], threshold=.9)
        self.assertEqual(report["examples"][0]["action"], "error")
        self.assertEqual(report["summary"]["false_negative_codes"], 1)

    def test_oversized_integer_score_is_a_failure_not_an_evaluator_crash(self):
        row = gold("huge", "Use 1234", ["1234"])
        pred = prediction(row, [("1234", 10 ** 400)])
        report = evaluate_predictions([row], [pred])
        self.assertEqual(report["summary"]["failure_messages"], 1)
        self.assertIn("score_not_finite_number", report["examples"][0]["prediction_errors"])

    def test_score_boundary_is_inclusive_and_not_assumed_probability(self):
        row = gold("threshold", "Use 1234", ["1234"])
        pred = prediction(row, [("1234", 2.5)])
        self.assertEqual(evaluate_predictions([row], [pred], 2.5)["summary"]["exact_action_accuracy"], 1)
        self.assertEqual(evaluate_predictions([row], [pred], 2.6)["summary"]["exact_action_accuracy"], 0)

    def test_old_and_non_auth_values_are_not_eligible(self):
        row = gold("mixed", "Old 1234; coupon 5555; use 7788", [("1234", "auth", "old"),
                   ("5555", "coupon", "current"), ("7788", "transaction", "current")])
        report = evaluate_predictions([row], [prediction(row, ["1234", "5555", "7788"])])
        self.assertEqual(report["summary"]["false_positive_codes"], 2)
        self.assertEqual(report["summary"]["wrong_nonempty_actions"], 1)
        self.assertEqual(report["summary"]["code_recall"], 1)

    def test_gold_annotation_errors_fail_loudly(self):
        row = gold("badgold", "Use 1234", ["1234"])
        row["spans"][0]["end"] -= 1
        with self.assertRaises(ValueError):
            evaluate_predictions([row], [])
        row = gold("badgold", "Reference 1234", [("1234", "reference", "current")])
        row["spans"][0]["eligible"] = True
        with self.assertRaises(ValueError):
            evaluate_predictions([row], [])
        with self.assertRaises(ValueError):
            evaluate_predictions([gold("same", "One"), gold("same", "Two")], [])

    def test_auxiliary_proposal_recall_keeps_unreported_messages(self):
        rows = [gold("a", "Use 1111", ["1111"]), gold("b", "Use 2222", ["2222"])]
        preds = [prediction(rows[0]), prediction(rows[1])]
        preds[0]["proposals"] = prediction(rows[0], ["1111"])["spans"]
        report = evaluate_predictions(rows, preds)
        self.assertEqual(report["summary"]["proposal_recall"], .5)
        self.assertEqual(report["summary"]["proposal_reporting_messages"], 1)
        self.assertEqual(report["summary"]["code_recall"], 0)

    def test_family_tag_slices_and_orphan_errors_are_explicit(self):
        rows = [gold("a", "No code", family="left", tags=["negative"]),
                gold("b", "Use 0012", ["0012"], family="right", tags=["positive", "zero"])]
        preds = [prediction(row, ["0012"] if row["id"] == "b" else []) for row in rows]
        report = evaluate_predictions(rows, preds + [{"id": "unknown", "spans": []}, "invalid"])
        self.assertEqual(len(report["run_errors"]), 2)
        self.assertEqual(report["slices"]["family"]["left"]["messages"], 1)
        self.assertEqual(report["slices"]["tags"]["zero"]["code_recall"], 1)

    def test_normalization_loss_preserves_raw_target_and_denominator(self):
        original = gold("accent", "Use e\u0301A7", ["e\u0301A7"])
        row = gold("accent", "Use eA7", ["eA7"])
        row["normalization_loss"] = {"eligible_code_changed": True,
            "original_text": original["text"], "original_spans": original["spans"],
            "expected_eligible_values": ["e\u0301A7"]}
        report = evaluate_predictions([row], [prediction(row, ["eA7"])])
        self.assertEqual(report["examples"][0]["gold_values"], ["e\u0301A7"])
        self.assertEqual(report["summary"]["exact_action_accuracy"], 0)
        self.assertEqual(report["summary"]["false_negative_codes"], 1)
        self.assertEqual(report["summary"]["false_positive_codes"], 1)
        self.assertEqual(report["summary"]["preprocessing_loss_messages"], 1)
        self.assertEqual(report["summary"]["prediction_completion_rate"], 1)
        self.assertEqual(report["summary"]["accepted_single_action_risk"], 1)

    def test_empty_report_does_not_invent_perfect_rates(self):
        report = evaluate_predictions([], [])
        self.assertIsNone(report["summary"]["exact_action_accuracy"])
        self.assertIsNone(report["summary"]["accepted_single_action_risk"])
        self.assertIsNone(report["summary"]["code_f1"])


class CalibrationTests(unittest.TestCase):
    def test_requires_calibration_only_split(self):
        for split in ("development", "test", "independent_test"):
            row = gold("a", "Use 1234", ["1234"], split=split)
            with self.assertRaises(ValueError):
                calibrate_threshold([row], [prediction(row, ["1234"])], thresholds=[.5])

    def test_declared_grid_selects_positive_coverage_without_negative_credit(self):
        rows = [gold("a", "Use 1234", ["1234"], split="calibration")]
        rows.extend(gold(f"n{i}", "No active request", split="calibration") for i in range(20))
        preds = [prediction(rows[0], [("1234", .7)])] + [prediction(r) for r in rows[1:]]
        result = calibrate_threshold(rows, preds, thresholds=[.5, .9])
        self.assertTrue(result["feasible"])
        self.assertEqual(result["threshold"], .5)
        self.assertFalse(result["certified"])
        self.assertEqual(result["summary"]["correct_positive_action_coverage"], 1)
        self.assertFalse(result["candidates"][1]["feasible"])

    def test_high_threshold_can_create_unsafe_single_from_correct_picker(self):
        row = gold("multi", "Use 1234 and 5678", ["1234", "5678"], split="calibration")
        pred = prediction(row, [("1234", .95), ("5678", .7)])
        result = calibrate_threshold([row], [pred], thresholds=[0, .5, .9])
        self.assertEqual(result["threshold"], .5)
        self.assertEqual(result["candidates"][2]["summary"]["wrong_single_actions"], 1)
        self.assertFalse(result["candidates"][2]["feasible"])
        self.assertEqual(result["summary"]["correct_positive_actions"], 1)

    def test_no_feasible_acceptance_returns_none_not_all_abstain_success(self):
        row = gold("bad", "Use 1234; reference 9999", ["1234", ("9999", "reference", "current")], split="calibration")
        result = calibrate_threshold([row], [prediction(row, [("9999", .9)])], thresholds=[.5, .95])
        self.assertFalse(result["feasible"])
        self.assertIsNone(result["threshold"])
        self.assertIsNone(result["selected_evaluation"])
        self.assertIsNone(result["summary"])

    def test_wrong_single_budget_and_risk_both_apply(self):
        a = gold("a", "Use 1234", ["1234"], split="calibration")
        b = gold("b", "Reference 9999", [("9999", "reference", "current")], split="calibration")
        preds = [prediction(a, ["1234"]), prediction(b, ["9999"])]
        strict = calibrate_threshold([a, b], preds, thresholds=[.5], max_wrong_single_actions=1)
        loose = calibrate_threshold([a, b], preds, thresholds=[.5], max_wrong_single_actions=1,
                                    max_empirical_single_action_risk=.5, max_wrong_nonempty_actions=1)
        self.assertFalse(strict["feasible"])
        self.assertTrue(loose["feasible"])

    def test_wrong_picker_is_not_a_way_around_single_copy_budget(self):
        a = gold("a", "Use 1234", ["1234"], split="calibration")
        b = gold("b", "References 9999 and 8888", [("9999", "reference", "current"),
                                                  ("8888", "reference", "current")], split="calibration")
        preds = [prediction(a, ["1234"]), prediction(b, ["9999", "8888"])]
        report = calibrate_threshold([a, b], preds, thresholds=[.5])
        self.assertFalse(report["feasible"])
        self.assertIn("wrong_nonempty_action_budget_exceeded", report["candidates"][0]["reasons"])

    def test_invalid_grid_and_orphan_rows_cannot_hide_during_calibration(self):
        row = gold("a", "Use 1234", ["1234"], split="calibration")
        for grid in ([], [.5, .5], [math.nan], [True]):
            with self.assertRaises(ValueError):
                calibrate_threshold([row], [prediction(row, ["1234"])], thresholds=grid)
        result = calibrate_threshold([row], [prediction(row, ["1234"]), {"id": "orphan", "spans": []}], thresholds=[.5])
        self.assertFalse(result["feasible"])


class ArtifactAndBoundTests(unittest.TestCase):
    def test_zero_error_bound_matches_exact_binomial_formula(self):
        self.assertIsNone(zero_error_binomial_upper(0))
        self.assertAlmostEqual(zero_error_binomial_upper(1), .95)
        self.assertAlmostEqual(zero_error_binomial_upper(100), 1 - .05 ** .01)
        self.assertLess(zero_error_binomial_upper(10000), zero_error_binomial_upper(100))
        for n in (-1, True, 1.5):
            with self.assertRaises(ValueError):
                zero_error_binomial_upper(n)

    def test_json_artifacts_keep_malformed_lines_visible(self):
        row = gold("a", "Use 1234", ["1234"])
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "predictions.jsonl"
            path.write_text('{broken\n' + json.dumps(prediction(row, ["1234"])) + '\n', encoding="utf-8")
            with self.assertRaises(json.JSONDecodeError):
                read_jsonl(path)
            report = evaluate_predictions([row], read_jsonl(path, tolerate_invalid=True))
            self.assertEqual(len(report["run_errors"]), 1)
            output = Path(directory) / "report.json"
            write_report(report, output)
            loaded = json.loads(output.read_text())
            self.assertEqual(loaded["examples"][0]["id"], "a")
            self.assertTrue(loaded["examples"][0]["correct"])


if __name__ == "__main__":
    unittest.main()
