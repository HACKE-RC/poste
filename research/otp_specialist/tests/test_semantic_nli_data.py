import unittest

from otp_specialist.semantic_nli_data import add_token_lengths, normalized, prepare_rows, summarize


def native(p, h, label, prompt, pair):
    return dict(premise=p, hypothesis=h, label=label, promptID=prompt, pairID=pair, genre="fiction")


class SemanticNLIDataTest(unittest.TestCase):
    def test_native_integer_prompt_zero_is_preserved_and_grouped(self):
        rows = [native("a", "x", 0, 0, "0"), native("b", "y", 1, 0, "1")]
        splits, rejected, _ = prepare_rows(rows)
        kept = splits["train"] + splits["dev"]
        self.assertFalse(rejected)
        self.assertEqual(len({r["group_id"] for r in kept}), 1)
        self.assertEqual([r["source_prompt_id"] for r in kept], [0, 0])

    def test_transitive_grouping_and_source_preservation(self):
        raw = [native("  Café\nexists.", "One", 0, "a", "p0"),
               native("Cafe\u0301 exists.", "Two", 1, "b", "p1"),
               native("A different premise", "Three", 2, "b", "p2")]
        splits, rejected, _ = prepare_rows(raw)
        rows = sorted(splits["train"] + splits["dev"], key=lambda r: r["source_row_index"])
        self.assertFalse(rejected)
        self.assertEqual(len({r["group_id"] for r in rows}), 1)
        self.assertEqual(len({r["split"] for r in rows}), 1)
        self.assertEqual([r["premise"] for r in rows], [r["premise"] for r in raw])
        self.assertEqual([r["label"] for r in rows], [0, 1, 2])

    def test_duplicates_conflicts_and_invalid_labels_remain_accounted(self):
        raw = [native("same", "one", 0, "a", "0"), native("SAME", "one", 0, "b", "1"),
               native("same", "conflict", 0, "a", "2"), native("same", "conflict", 2, "a", "3"),
               native("invalid", "label", -1, "c", "4")]
        splits, rejected, summary = prepare_rows(raw)
        self.assertEqual(sum(map(len, splits.values())), 1)
        self.assertEqual(summary["quarantine_reasons"], {"duplicate_pair": 1, "conflicting_pair_labels": 2, "invalid_native_label": 1})
        self.assertEqual(len(rejected) + summary["retained_rows"], len(raw))

    def test_discarded_duplicate_still_connects_prompt_component(self):
        raw = [native("one", "x", 0, "a", "0"), native("one", "x", 0, "b", "1"),
               native("two", "y", 2, "b", "2")]
        splits, _, _ = prepare_rows(raw)
        rows = splits["train"] + splits["dev"]
        self.assertEqual(len(rows), 2)
        self.assertEqual(len({r["group_id"] for r in rows}), 1)

    def test_pair_id_conflict_quarantines_both(self):
        splits, _, s = prepare_rows([native("a", "b", 0, "p", "dup"), native("c", "d", 0, "q", "dup")])
        self.assertEqual(sum(map(len, splits.values())), 0)
        self.assertEqual(s["quarantine_reasons"], {"conflicting_pair_id": 2})

    def test_length_gate_preserves_whole_source_and_separate_sentences(self):
        rows = [{"premise": "x" * 510, "hypothesis": "y" * 511}]
        def tokenizer(texts, **options):
            self.assertIs(options["truncation"], False)
            self.assertIs(options["padding"], False)
            return {"input_ids": [[0] * (len(t) + 2) for t in texts]}
        add_token_lengths(rows, tokenizer)
        self.assertEqual((rows[0]["premise_tokens"], rows[0]["hypothesis_tokens"]), (512, 513))
        self.assertFalse(rows[0]["eligible_512"])
        self.assertEqual(len(rows[0]["hypothesis"]), 511)

    def test_reproducible_nonleaking_partition_and_hypothesis_overlap(self):
        raw = [native(f"Premise {i}", "Repeated hypothesis", i % 3, f"prompt{i}", str(i)) for i in range(200)]
        a, _, _ = prepare_rows(raw, seed=239)
        b, _, _ = prepare_rows(raw, seed=239)
        self.assertEqual(a, b)
        self.assertTrue(a["train"] and a["dev"])
        for rows in a.values():
            for row in rows:
                row.update(premise_tokens=8, hypothesis_tokens=5, eligible_512=True)
        self.assertEqual(summarize(a)["cross_split_normalized_hypotheses"]["distinct"], 1)
        a["dev"][0]["group_id"] = a["train"][0]["group_id"]
        with self.assertRaises(ValueError):
            summarize(a)
        self.assertEqual(normalized(" A\tB\n"), "a b")


if __name__ == "__main__":
    unittest.main()
