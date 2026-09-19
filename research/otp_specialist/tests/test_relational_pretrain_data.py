import copy
import unittest
from collections import Counter

from otp_specialist.relational_pretrain_data import (
    MODES, NAME_POOLS, generate_programs, summarize_programs, validate_program,
)


class RelationalProgramsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.programs = generate_programs(64, 17, "train")

    def test_deterministic_balanced_programs_and_paired_views(self):
        self.assertEqual(self.programs, generate_programs(64, 17, "train"))
        self.assertEqual(Counter(p["mode"] for p in self.programs), dict.fromkeys(MODES, 8))
        self.assertEqual(len({p["id"] for p in self.programs}), 64)
        self.assertEqual(sum(len(p["views"]) for p in self.programs), 128)
        self.assertNotEqual(self.programs, generate_programs(64, 18, "train"))

    def test_offsets_unicode_and_exact_containment(self):
        unicode_seen = False
        for program in self.programs:
            self.assertTrue(validate_program(program))
            for view in program["views"]:
                unicode_seen |= not view["text"].isascii()
                for candidate, issue in zip(view["spans"], view["issuances"], strict=True):
                    self.assertEqual(view["text"][candidate["start"]:candidate["end"]], candidate["text"])
                    self.assertGreaterEqual(candidate["start"], issue["start"])
                    self.assertLessEqual(candidate["end"], issue["end"])
        self.assertTrue(unicode_seen)

    def test_current_old_order_is_source_order_not_event_order(self):
        event_orders = set()
        for program in self.programs:
            view = program["views"][0]
            states = [span["status"] for span in view["spans"]]
            if program["mode"] == "old_first":
                self.assertEqual(states, ["old", "current"])
            elif program["mode"] == "current_first":
                self.assertEqual(states, ["current", "old"])
            elif program["mode"] == "both_old":
                self.assertEqual(view["expected_eligible_occurrence_ids"], [])
            elif program["mode"] == "both_current":
                self.assertEqual(states, ["current", "current"])
                self.assertEqual(view["expected_eligible_occurrence_ids"],
                                 [c["occurrence_id"] for c in view["spans"] if c["purpose"] in {"auth", "reset", "transaction"}])
            if len(view["events"]) == 2:
                event_orders.add(tuple(e["id"] for e in view["events"]))
        self.assertEqual(event_orders, {("event_0", "event_1"), ("event_1", "event_0")})

    def test_event_targets_match_named_source_and_candidate_status(self):
        for program in self.programs:
            view = program["views"][0]
            for event in view["events"]:
                for target in event["targets"]:
                    index = int(target.split("_")[-1])
                    self.assertIn(program["requests"][index]["name"], event["text"])
                    self.assertEqual(event["status"], view["spans"][index]["status"])
            if program["mode"] == "multi_target":
                self.assertEqual(view["target_matrix"], [[1, 1, 0]])

    def test_none_is_absent_request_and_no_event_is_empty_matrix(self):
        for program in self.programs:
            view = program["views"][0]
            if program["mode"] == "unbound_event":
                unbound = [(event, target) for event, target in zip(view["events"], view["target_matrix"], strict=True) if target[-1]]
                self.assertEqual(len(unbound), 1)
                event, target = unbound[0]
                self.assertEqual(target, [0, 0, 1])
                self.assertEqual(event["targets"], [])
                for request in program["requests"]:
                    self.assertNotIn(request["name"], event["text"])
            elif program["mode"] == "no_event":
                self.assertEqual(view["events"], [])
                self.assertEqual(view["target_matrix"], [])
                self.assertIn("currently usable", view["issuances"][0]["text"])
                self.assertIn("revoked", view["issuances"][1]["text"])

    def test_global_rename_preserves_repeated_occurrence_identity(self):
        for program in self.programs:
            original, renamed = program["views"]
            mapping = program["renaming"]
            for name, replacement in mapping["requests"].items():
                self.assertEqual(original["text"].count(name), renamed["text"].count(replacement))
                self.assertNotIn(name, renamed["text"])
            if program["mode"] == "repeated_value":
                for view in (original, renamed):
                    left, right = view["spans"]
                    self.assertEqual(left["text"], right["text"])
                    self.assertNotEqual(left["occurrence_id"], right["occurrence_id"])
                    self.assertNotEqual(left["start"], right["start"])
                self.assertNotEqual(original["spans"][0]["text"], renamed["spans"][0]["text"])

    def test_train_dev_surface_and_name_pools_are_disjoint(self):
        dev = generate_programs(32, 17, "dev")
        self.assertFalse(set(NAME_POOLS["train"]) & set(NAME_POOLS["dev"]))
        self.assertFalse({p["family"] for p in self.programs} & {p["family"] for p in dev})
        self.assertFalse({p["id"] for p in self.programs} & {p["id"] for p in dev})
        self.assertEqual(Counter(p["mode"] for p in dev), dict.fromkeys(MODES, 4))

    def test_invalid_offsets_and_targets_fail_closed(self):
        broken = copy.deepcopy(self.programs[0])
        broken["views"][0]["spans"][0]["end"] -= 1
        with self.assertRaisesRegex(ValueError, "exact source"):
            validate_program(broken)
        broken = copy.deepcopy(self.programs[0])
        broken["views"][0]["events"][0]["targets"] = ["missing"]
        with self.assertRaisesRegex(ValueError, "binding"):
            validate_program(broken)

    def test_summary_reports_program_and_view_denominators(self):
        summary = summarize_programs(self.programs)
        self.assertEqual((summary["programs"], summary["views"]), (64, 128))
        self.assertEqual(summary["none_positive_per_original"], 8)
        self.assertEqual(summary["multi_target_per_original"], 8)
        self.assertEqual(sum(summary["purpose_status"].values()), 128)
        self.assertEqual(sum(summary["family_mode"].values()), 64)
        self.assertEqual(len(summary["programs_sha256"]), 64)
        for position in (0, 1):
            self.assertGreater(len([key for key in summary["position_purpose"] if key.startswith(str(position) + "/")]), 1)


if __name__ == "__main__":
    unittest.main()
