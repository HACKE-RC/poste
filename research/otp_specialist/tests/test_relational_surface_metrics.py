import copy
import unittest

from otp_specialist.relational_surface_data import generate_fresh_programs
from otp_specialist.relational_surface_metrics import compare_predictions, score_predictions


def perfect(programs):
    return [{"id": view["id"], "spans": [{"start": span["start"], "end": span["end"],
              "text": span["text"], "score": 1.0} for span in view["spans"] if span["eligible"]]}
            for program in programs for view in program["views"]]


class SurfaceMetricsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.programs = generate_fresh_programs(80, 17, "train")

    def test_perfect_scores_and_missing_predictions_stay_in_denominator(self):
        predictions = perfect(self.programs)
        scored = score_predictions(self.programs, predictions)
        self.assertEqual(scored["summary"]["ui_exact_actions"], 320)
        self.assertEqual(scored["summary"]["root_metrics"]["all"]["all_four_ui_exact_roots"], 80)
        missing = score_predictions(self.programs, predictions[:-1])
        self.assertEqual(missing["summary"]["attempted_views"], 320)
        self.assertEqual(missing["summary"]["error_views"], 1)
        self.assertEqual(missing["summary"]["ui_exact_actions"], 319)
        self.assertFalse(missing["integrity"]["valid"])

    def test_abstention_does_not_hide_actionable_denominators(self):
        empty = [{"id": view["id"], "spans": []} for p in self.programs for view in p["views"]]
        scored = score_predictions(self.programs, empty)["summary"]
        self.assertEqual(scored["ui_exact_actions"], scored["no_action_views"])
        self.assertEqual(scored["actionable_ui_exact_actions"], 0)
        self.assertEqual(scored["actionable_accuracy"], 0)
        self.assertEqual(scored["root_metrics"]["action_changing"]["all_four_ui_exact_roots"], 0)

    def test_repeated_value_ui_copy_differs_from_occurrence_correctness(self):
        for offset in range(0, len(self.programs), 2):
            pair = self.programs[offset:offset + 2]
            if pair[0]["mode"] != "repeated_value":
                continue
            target = next((v for p in pair for v in p["views"]
                           if sum(s["eligible"] for s in v["spans"]) == 1), None)
            if target is None:
                continue
            predictions = perfect(pair)
            wrong = next(s for s in target["spans"] if not s["eligible"])
            record = next(p for p in predictions if p["id"] == target["id"])
            record["spans"] = [{"start": wrong["start"], "end": wrong["end"], "text": wrong["text"], "score": .9}]
            result = score_predictions(pair, predictions)
            observed = next(r for r in result["records"] if r["id"] == target["id"])
            self.assertTrue(observed["ui_exact_action"])
            self.assertFalse(observed["occurrence_exact_action"])
            return
        self.fail("Fixture must contain a repeated-value singleton action")

    def test_root_membership_uses_occurrence_identity_across_shifted_offsets(self):
        result = score_predictions(self.programs, perfect(self.programs))
        self.assertTrue(any(r["occurrence_eligibility_changing"] and not r["action_changing"] for r in result["roots"]))
        strata = result["summary"]["root_metrics"]
        changing = strata["occurrence_eligibility_changing"]
        self.assertGreater(changing["roots"], strata["action_changing"]["roots"])
        self.assertEqual(changing["roots"], changing["all_four_occurrence_exact_roots"])
        for root in result["roots"]:
            self.assertEqual(len(root["view_ids"]), 4)
        permuted = score_predictions(self.programs, list(reversed(perfect(self.programs))))
        self.assertEqual(result["summary"], permuted["summary"])

    def test_errors_duplicates_bad_offsets_and_unknown_ids_are_visible(self):
        predictions = perfect(self.programs)
        predictions[0] = {"id": predictions[0]["id"], "error": "timeout", "spans": []}
        predictions[1] = {"id": predictions[1]["id"], "spans": [{"start": 0, "end": 1, "text": "wrong", "score": .8}]}
        predictions.append(copy.deepcopy(predictions[2]))
        predictions.append({"id": "unknown", "spans": []})
        result = score_predictions(self.programs, predictions)
        self.assertEqual(result["summary"]["error_views"], 3)
        self.assertEqual(result["integrity"]["unexpected_prediction_ids"], ["unknown"])
        self.assertEqual(result["summary"]["ui_exact_actions"], 317)

    def test_all_failed_empty_and_paired_wins(self):
        empty = score_predictions([], [])
        self.assertIsNone(empty["summary"]["actionable_accuracy"])
        failed = score_predictions(self.programs, [])
        self.assertEqual(failed["summary"]["ui_exact_actions"], 0)
        self.assertEqual(failed["summary"]["no_action_false_accept_rate_bounds"], [0.0, 1.0])
        comparison = compare_predictions(self.programs, [], perfect(self.programs))
        self.assertEqual(comparison["raw_to_equality"]["ui_exact_actions"]["wins"], 320)
        self.assertEqual(comparison["raw_to_equality"]["ui_exact_actions"]["losses"], 0)
        roots = comparison["raw_to_equality"]["all_four_occurrence_changing_roots"]
        self.assertEqual(roots["wins"], roots["attempted"])


if __name__ == "__main__":
    unittest.main()
