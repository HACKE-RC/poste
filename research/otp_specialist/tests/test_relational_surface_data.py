import copy
import unittest

from otp_specialist import relational_pretrain_data as v1
from otp_specialist.relational_surface_data import (
    HELD_ROLE_PAIRS, builtin_clause_bank, generate_fresh_programs, primitive_inventory,
    refresh_counterfactual_exposure, role_pair, summarize_corpus, validate_clause_bank,
)


class SurfaceCorpusTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.train = generate_fresh_programs(80, 17, "train")

    def test_counts_source_semantics_and_counterfactual_identity(self):
        self.assertEqual(len(self.train), 160)
        for base, changed in zip(self.train[::2], self.train[1::2], strict=True):
            self.assertEqual(base["root_program_id"], changed["root_program_id"])
            self.assertEqual(base["renaming"], changed["renaming"])
            self.assertEqual([(r["name"], r["value"], r["purpose"]) for r in base["requests"]],
                             [(r["name"], r["value"], r["purpose"]) for r in changed["requests"]])
            self.assertNotEqual([r["status"] for r in base["requests"]], [r["status"] for r in changed["requests"]])
            for program in (base, changed):
                self.assertTrue(v1.validate_program(program))
                self.assertNotIn(role_pair(program), HELD_ROLE_PAIRS)
                for view in program["views"]:
                    for event in view["events"]:
                        for target in event["targets"]:
                            index = int(target.rsplit("_", 1)[1])
                            self.assertEqual(event["status"], program["requests"][index]["status"])

    def test_local_flip_preserves_unaffected_request_and_target_swap_marginals(self):
        for base, changed in zip(self.train[::2], self.train[1::2], strict=True):
            before = [r["status"] for r in base["requests"]]
            after = [r["status"] for r in changed["requests"]]
            if before[0] != before[1]:
                self.assertEqual(sorted(before), sorted(after))
                if base["mode"] != "no_event":
                    self.assertEqual([e["status"] for e in base["event_program"]],
                                     [e["status"] for e in changed["event_program"]])
            else:
                self.assertEqual(sum(a != b for a, b in zip(before, after)), 1)

    def test_composition_uses_actual_seen_primitives_and_disjoint_role_pairs(self):
        held = generate_fresh_programs(32, 41, "held_composition", training_programs=self.train)
        seen, tested = primitive_inventory(self.train), primitive_inventory(held)
        for field in ("issuance_ids", "event_ids", "names", "purposes", "layouts"):
            self.assertTrue(set(tested[field]) <= set(seen[field]), field)
        self.assertTrue(all(role_pair(program) in HELD_ROLE_PAIRS for program in held))
        with self.assertRaisesRegex(ValueError, "actual training"):
            generate_fresh_programs(1, 17, "held_composition")

    def test_wording_holdout_does_not_also_change_role_support_or_name_pool(self):
        held = generate_fresh_programs(32, 41, "held_wording", training_programs=self.train)
        seen, tested = primitive_inventory(self.train), primitive_inventory(held)
        self.assertFalse(set(tested["issuance_ids"]) & set(seen["issuance_ids"]))
        self.assertFalse(set(tested["event_families"]) & set(seen["event_families"]))
        self.assertTrue(set(tested["names"]) <= set(seen["names"]))
        self.assertTrue(all(role_pair(program) not in HELD_ROLE_PAIRS for program in held))

    def test_external_bank_placeholders_and_complete_event_families(self):
        bank = builtin_clause_bank()
        self.assertTrue(validate_clause_bank(bank))
        bad = copy.deepcopy(bank)
        bad["events"].pop()
        with self.assertRaisesRegex(ValueError, "Incomplete"):
            validate_clause_bank(bad)
        bad = copy.deepcopy(bank)
        bad["issuance"][0]["template"] += " {status}"
        with self.assertRaisesRegex(ValueError, "placeholders"):
            validate_clause_bank(bad)
        bank["metadata"] = {"source_sha256": "a" * 64, "review_sha256": "b" * 64}
        generated = generate_fresh_programs(2, 17, "train", bank)
        self.assertEqual(generated[0]["surface"]["bank_metadata"], bank["metadata"])

    def test_summary_balance_independent_surfaces_and_fresh_refresh_compatibility(self):
        summary = summarize_corpus(self.train)
        self.assertEqual((summary["latent_roots"], summary["programs"], summary["views"]), (80, 160, 320))
        self.assertEqual(set(summary["status_by_position"].values()), {40})
        self.assertTrue(any(len(set(p["surface"]["issuance_ids"])) > 1 for p in self.train))
        self.assertTrue(any(len(set(p["surface"]["event_families"])) > 1 for p in self.train))
        self.assertEqual({p["surface"]["events_first"] for p in self.train}, {True, False})
        for program in refresh_counterfactual_exposure(self.train[:8], 3):
            self.assertTrue(v1.validate_program(program))

    def test_exposure_refresh_preserves_values_across_counterfactual_states(self):
        refreshed = refresh_counterfactual_exposure(self.train[:8], 3)
        for base, changed in zip(refreshed[::2], refreshed[1::2], strict=True):
            self.assertEqual(base["renaming"], changed["renaming"])
            self.assertEqual([r["value"] for r in base["requests"]], [r["value"] for r in changed["requests"]])
            for program in (base, changed):
                for view in program["views"]:
                    self.assertEqual(view["program_id"], program["id"])
        with self.assertRaisesRegex(ValueError, "complete"):
            refresh_counterfactual_exposure(self.train[:1], 3)


if __name__ == "__main__":
    unittest.main()
