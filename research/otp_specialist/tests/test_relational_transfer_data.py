import unittest
from collections import Counter

from otp_specialist import relational_pretrain_data as v1
from otp_specialist.relational_transfer_data import (
    CONDITIONS, generate_transfer_programs, render_views,
)


def masked(view):
    text = view["text"]
    for span in reversed(view["literals"]):
        text = text[:span["start"]] + "<" + span["kind"] + ">" + text[span["end"]:]
    return text


class TransferDataTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.programs = v1.generate_programs(64, 17, "train")
        cls.transfers = generate_transfer_programs(cls.programs)

    def test_exact_original_and_renderer_parity(self):
        self.assertEqual(self.transfers["original"], self.programs)
        for program in self.programs:
            family = int(program["family"].rsplit("_", 1)[1])
            self.assertEqual(render_views(program,
                issue_forms=[v1.ISSUE["train"][family]] * 2,
                event_forms=[v1.DECISION["train"][family]] * len(program["event_program"]),
                subject="Request update"), program["views"])

    def test_every_condition_keeps_graph_and_exact_sources(self):
        self.assertEqual(tuple(self.transfers), CONDITIONS)
        self.assertEqual(sum(len(p["views"]) for rows in self.transfers.values() for p in rows), 1152)
        for condition, programs in self.transfers.items():
            for before, after in zip(self.programs, programs, strict=True):
                self.assertTrue(v1.validate_program(after))
                for left, right in zip(before["views"], after["views"], strict=True):
                    self.assertEqual(left["target_matrix"], right["target_matrix"])
                    self.assertEqual(left["expected_eligible_occurrence_ids"], right["expected_eligible_occurrence_ids"])
                    self.assertEqual([(c["occurrence_id"], c["purpose"], c["status"]) for c in left["spans"]],
                                     [(c["occurrence_id"], c["purpose"], c["status"]) for c in right["spans"]])
                    if condition in {"values_only", "train_names_only", "dev_names_only", "values_train_names", "values_dev_names"}:
                        self.assertEqual(masked(left), masked(right))

    def test_literal_interventions_are_isolated_and_bijective(self):
        for before, values, names in zip(self.programs, self.transfers["values_only"], self.transfers["train_names_only"], strict=True):
            self.assertEqual([r["name"] for r in before["requests"]], [r["name"] for r in values["requests"]])
            self.assertEqual([r["value"] for r in before["requests"]], [r["value"] for r in names["requests"]])
            for a, b in zip(before["views"], values["views"], strict=True):
                for x, y in zip(a["spans"], b["spans"], strict=True):
                    self.assertNotEqual(x["text"], y["text"])
                    self.assertEqual(len(x["text"]), len(y["text"]))
                self.assertEqual(len({x["text"] for x in a["spans"]}), len({x["text"] for x in b["spans"]}))
        for program in self.transfers["dev_names_only"]:
            all_names = set(program["renaming"]["requests"]) | set(program["renaming"]["requests"].values())
            self.assertTrue(all_names <= set(v1.NAME_POOLS["dev"]))

    def test_wording_and_subject_changes_preserve_other_clauses(self):
        for condition in ("issue_wording_only", "event_wording_only", "subject_only"):
            for before, after in zip(self.programs, self.transfers[condition], strict=True):
                for left, right in zip(before["views"], after["views"], strict=True):
                    if condition != "issue_wording_only":
                        self.assertEqual([c["text"] for c in left["issuances"]], [c["text"] for c in right["issuances"]])
                    if condition != "event_wording_only":
                        self.assertEqual([c["text"] for c in left["events"]], [c["text"] for c in right["events"]])
                    if condition != "subject_only":
                        self.assertEqual(left["subject"], right["subject"])


if __name__ == "__main__":
    unittest.main()
