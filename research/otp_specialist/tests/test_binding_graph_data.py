import copy
from collections import Counter
import json
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import torch

from otp_specialist.binding_graph_data import graph_record, select_rows, token_targets, build_cache
from otp_specialist.decoding import DecodedSpan
from otp_specialist.tokenization import SourceMetadata


def fixture(index=0, states=("old", "current"), repeated=False, shared_note=False):
    first, second = "１２AB", "１２AB" if repeated else "७८CD"
    issue1, issue2 = f"🙂 Earlier request uses {first}.", f"Later request uses {second}."
    notes = ([f"Both requests are {states[0]}."] if shared_note else
             [f"Earlier request is {states[0]}.", f"Later request is {states[1]}."])
    text = "\n".join((issue1, issue2, *notes))
    def span(value, start=0):
        left = text.index(value, start)
        return {"start": left, "end": left + len(value), "text": value}
    candidates = [dict(span(first), purpose="auth", status=states[0], eligible=states[0] == "current"),
                  dict(span(second, len(issue1)), purpose="auth", status=states[1], eligible=states[1] == "current")]
    row = {"id": f"train-{index}", "scene_id": f"scene-{index}", "family": "test_train",
           "split": "train", "variant": "base", "subject": "", "body": text[1:],
           "html": "", "text": text, "spans": candidates, "tags": ["distance:adjacent"]}
    evidence = []
    for i, candidate in enumerate(candidates):
        item = {key: candidate[key] for key in ("start", "end", "text")}
        item.update(support=[span((issue1, issue2)[i])], contradiction=[], uncertainty=[])
        slot = "support" if states[i] == "current" else "uncertainty" if states[i] == "unresolved" else "contradiction"
        item[slot].append(span(notes[0 if shared_note else i]))
        evidence.append(item)
    sidecar = {"id": row["id"], "pair_id": row["scene_id"], "intervention": "base",
               "candidate_annotations_complete": True, "candidate_keys": ["first", "second"],
               "evidence": evidence}
    return row, sidecar


class BindingGraphDataTests(unittest.TestCase):
    def test_repeated_values_remain_occurrences_shared_event_has_two_links(self):
        row, side = fixture(states=("current", "current"), repeated=True, shared_note=True)
        record = graph_record(row, side)
        self.assertEqual(len(record["candidates"]), 2)
        self.assertNotEqual(record["candidates"][0]["start"], record["candidates"][1]["start"])
        self.assertEqual(record["issuance_count"], 2)
        self.assertEqual(len(record["nodes"]), 3)
        self.assertEqual(record["event_targets"], [[1, 1, 0]])
        self.assertEqual(record["candidate_issuance"], [0, 1])
        for node in record["nodes"]:
            self.assertEqual(row["text"][node["start"]:node["end"]], node["text"])

    def test_same_event_cannot_have_conflicting_status_targets(self):
        row, side = fixture(states=("old", "current"), shared_note=True)
        with self.assertRaisesRegex(ValueError, "conflicting typed"):
            graph_record(row, side)

    def test_source_mismatch_and_extra_decision_are_not_repaired(self):
        row, side = fixture()
        side["evidence"][0]["support"][0]["start"] += 1
        with self.assertRaisesRegex(ValueError, "Non-exact"):
            graph_record(row, side)
        row, side = fixture()
        side["evidence"][0]["contradiction"] *= 2
        with self.assertRaisesRegex(ValueError, "exactly one"):
            graph_record(row, side)

    def test_issuance_overlap_is_flagged(self):
        row, side = fixture()
        end = side["evidence"][1]["support"][0]["end"]
        side["evidence"][0]["support"][0] = {"start": 0, "end": end, "text": row["text"][:end]}
        with self.assertRaisesRegex(ValueError, "overlapping anchors"):
            graph_record(row, side)

    def test_unicode_token_targets_preserve_specials_and_exact_boundaries(self):
        row, side = fixture(states=("current", "current"), repeated=True, shared_note=True)
        record = graph_record(row, side)
        offsets = [(0, 0)] + [(i, i + 1) for i in range(len(row["text"]))] + [(0, 0)]
        result = token_targets(row["text"], record["nodes"], offsets, [True] * len(offsets))
        self.assertEqual(result["bio_targets"][0], -100)
        self.assertEqual(result["bio_targets"][-1], -100)
        self.assertEqual(result["anchor_exact_token_boundaries"], [True, True, True])
        self.assertEqual(Counter(result["bio_targets"])[1], 2)
        self.assertEqual(Counter(result["bio_targets"])[3], 1)
        source = SourceMetadata.from_text(row["text"])
        left = record["candidates"][0]["start"]
        self.assertGreater(source.char_to_byte[left], left)

    def test_token_spill_is_reported_and_holes_conflicts_rejected(self):
        node = {"start": 1, "end": 3, "kind": "event"}
        result = token_targets(" ab ", [node], [(0, 4)], [True])
        self.assertEqual(result["anchor_exact_token_boundaries"], [False])
        with self.assertRaisesRegex(ValueError, "coverage hole"):
            token_targets(" ab ", [node], [(1, 2)], [True])
        with self.assertRaisesRegex(ValueError, "conflicting BIO"):
            token_targets(" ab ", [node, {"start": 3, "end": 4, "kind": "issuance"}], [(0, 4)], [True])

    def test_fixed_stratified_selection_uses_labels_not_source_order(self):
        pairs = []
        for states, repeated, count in ((("old", "current"), False, 20),
                                        (("current", "old"), False, 20),
                                        (("current", "current"), False, 20),
                                        (("old", "old"), False, 20),
                                        (("current", "current"), True, 10),
                                        (("old", "old"), True, 10)):
            for _ in range(count):
                pairs.append(fixture(len(pairs), states, repeated))
        rows, sides = map(list, zip(*pairs))
        records, manifest = select_rows(rows, sides)
        repeated_records, repeated_manifest = select_rows(rows[::-1], sides[::-1])
        self.assertEqual(records, repeated_records)
        self.assertEqual(manifest, repeated_manifest)
        self.assertEqual(manifest, json.loads(json.dumps(manifest)))
        self.assertEqual(len(set(manifest["ids"])), 80)
        self.assertEqual(manifest["strata"]["repeated_old"], 8)
        heldout = copy.deepcopy(rows)
        heldout[0]["split"] = "dev"
        with self.assertRaisesRegex(ValueError, "held-out"):
            select_rows(heldout, sides)

    def test_cache_encodes_once_and_never_adds_missing_gold_to_proposals(self):
        row, side = fixture()
        record = graph_record(row, side)
        source = SourceMetadata.from_text(row["text"])
        offsets = [(i, i + 1) for i in range(len(row["text"]))]
        class Tokenizer:
            def tokenizer(self, text, **_kwargs):
                return {"input_ids": list(range(len(text))), "offset_mapping": offsets}
            def encode_batch(self, texts, device):
                size = len(source.utf8_bytes)
                return {"input_ids": torch.arange(len(texts[0])).reshape(1, -1),
                        "attention_mask": torch.ones(1, len(texts[0]), dtype=torch.bool),
                        "byte_mask": torch.ones(1, size, dtype=torch.bool),
                        "byte_to_token": torch.zeros(1, size, dtype=torch.long), "metadata": [source]}
        class Model:
            calls = 0
            def eval(self):
                return self
            def encode(self, _batch):
                self.calls += 1
                return SimpleNamespace(semantic_features=torch.ones(1, len(row["text"]), 256),
                                       boundary_logits=torch.zeros(1, len(source.utf8_bytes), 5))
            def classify(self, _features, starts, _ends, _mask):
                return {"purpose_logits": torch.zeros(1, starts.shape[1], 7),
                        "status_logits": torch.zeros(1, starts.shape[1], 4)}
        candidate = row["spans"][1]
        left, right = source.byte_span(candidate["start"], candidate["end"])
        actual = DecodedSpan(left, right, candidate["start"], candidate["end"], candidate["text"], .75)
        model = Model()
        with patch("otp_specialist.decoding.decode_spans", return_value=[[actual]]):
            cached = build_cache(model, Tokenizer(), [record])[0]
        self.assertEqual(model.calls, 1)
        self.assertEqual(len(cached["proposals"]), 1)
        self.assertEqual(len(cached["gold_candidates"]), 2)
        self.assertIsNone(cached["gold_candidates"][0]["boundary_confidence"])
        self.assertFalse(cached["gold_candidates"][0]["is_proposal"])
        self.assertEqual(cached["proposals"][0]["start_byte"], left)
        self.assertEqual(cached["memory_features"].dtype, torch.float32)


if __name__ == "__main__":
    unittest.main()
