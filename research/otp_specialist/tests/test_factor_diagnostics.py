import random
import unittest

from otp_specialist.factor_diagnostics import action_bounds, correction_interval, diagnose, factor_intervals


class FactorDiagnosticTests(unittest.TestCase):
    def test_bounds_contain_actual_latent_probabilities(self):
        rng = random.Random(17)
        roles = ("auth", "reset", "transaction", "coupon", "reference", "other", "unresolved")
        statuses = ("current", "old", "example", "unresolved")
        for _ in range(2000):
            p = [rng.random() ** 4 for _ in roles]; p = [x / sum(p) for x in p]
            c = [rng.random() ** 4 for _ in statuses]; c = [x / sum(c) for x in c]
            boundary = rng.random()
            span = {"boundary_score": boundary, "score": boundary * sum(p[:3]) * c[0],
                    "purpose": roles[max(range(7), key=p.__getitem__)], "status": statuses[max(range(4), key=c.__getitem__)]}
            bounds = factor_intervals(span)
            for name, actual in (("purpose", sum(p[:3])), ("currentness", c[0])):
                self.assertLessEqual(bounds[name][0], actual + 1e-12)
                self.assertGreaterEqual(bounds[name][1], actual - 1e-12)
            target = {"purpose": "auth", "status": "current"}
            for factor, actual in (("purpose", boundary*c[0]), ("currentness", boundary*sum(p[:3]))):
                lower, upper = correction_interval(span, target, factor)
                self.assertLessEqual(lower, actual + 1e-12)
                self.assertGreaterEqual(upper, actual - 1e-12)

    def test_zero_boundary_does_not_invent_a_product(self):
        span = {"boundary_score":0., "score":0., "purpose":"auth", "status":"current"}
        self.assertEqual(factor_intervals(span)["joint_semantic"], (0.,1.))

    def test_inconsistent_scores_fail(self):
        with self.assertRaises(ValueError):
            factor_intervals({"boundary_score":.2,"score":.3,"purpose":"auth","status":"current"})
        with self.assertRaises(ValueError):
            factor_intervals({"boundary_score":1.,"score":.9,"purpose":"coupon","status":"old"})

    def test_action_bounds_dedupe_values_and_handle_extras(self):
        result = action_bounds({"A"}, [("A",(.1,.2)),("A",(.8,.9)),("B",(.1,.4))])
        self.assertEqual(result, {"correct_guaranteed":True,"correct_possible":True})
        result = action_bounds({"A"}, [("A",(.1,.8)),("B",(.1,.8))])
        self.assertEqual(result, {"correct_guaranteed":False,"correct_possible":True})
        self.assertFalse(action_bounds({"A"}, [("A",(.8,.9)),("B",(.6,.8))])["correct_possible"])

    def test_currentness_correction_of_old_credential_is_distinct_from_purpose(self):
        target = {"start":0,"end":4,"text":"ABCD","purpose":"auth","status":"old","eligible":False}
        gold = {"id":"one","text":"ABCD","spans":[target]}
        span = {"start":0,"end":4,"text":"ABCD","boundary_score":1.,"score":.81,"purpose":"auth","status":"current"}
        result = diagnose([gold],[{"id":"one","spans":[span],"proposals":[span],"window_count":1}])
        corrections = result["counterfactual_bounds"]["single_window"]["corrections"]
        self.assertEqual(result["false_positive_value_gold_categories"], {"currentness:old":1})
        self.assertEqual(corrections["currentness"]["correct_actions_lower"],1)
        self.assertEqual(corrections["purpose"]["correct_actions_upper"],0)

    def test_unannotated_proposal_is_not_given_invented_semantic_labels(self):
        span = {"boundary_score":1.,"score":.81,"purpose":"auth","status":"current"}
        self.assertEqual(correction_interval(span,None,"purpose"),(.81,.81))
        self.assertEqual(correction_interval(span,None,"currentness"),(.81,.81))
        self.assertEqual(correction_interval(span,None,"boundary"),(0.,0.))

    def test_below_threshold_unresolved_observation_fails_closed(self):
        gold = {"id":"one","text":"ABCD","spans":[]}
        partial = {"start":0,"end":4,"text":"ABCD","score":.1}
        with self.assertRaisesRegex(ValueError, "unresolved"):
            diagnose([gold], [{"id":"one","spans":[],"unresolved":[partial]}])


if __name__ == "__main__":
    unittest.main()
