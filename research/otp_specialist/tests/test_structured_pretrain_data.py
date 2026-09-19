"""Source coordinates and partial-label semantics; no models or tokenizers."""
from copy import deepcopy

import pytest

from otp_specialist.structured_pretrain_data import convert_redocred_document


COMMIT = "a" * 40


def fixture():
    return {"title": "Synthetic Unicode",
            "sents": [["Café", "owns", "星空", "."], ["Café", "waits", "\u00a0today"]],
            "vertexSet": [
                [{"sent_id": 0, "pos": [0, 1], "type": "ORG", "name": "Café", "global_pos": [999, 999]},
                 {"sent_id": 1, "pos": [0, 1], "type": "ORG", "name": "Café"}],
                [{"sent_id": 0, "pos": [2, 3], "type": "ORG", "name": "星空"}]],
            "labels": [{"h": 1, "t": 0, "r": "P127", "evidence": [0]},
                       {"h": 0, "t": 1, "r": "P355", "evidence": []}]}


def test_unicode_repeats_direction_and_unknown_negatives():
    doc = fixture()
    before = deepcopy(doc)
    result = convert_redocred_document(doc, document_index=7, source_commit=COMMIT)
    assert doc == before
    assert result["text"] == "Café owns 星空 .\nCafé waits \u00a0today"
    assert len(result["entities"][0]["mention_ids"]) == 2
    first, second, third = result["mentions"]
    assert first["text"] == second["text"] == "Café" and first["start"] != second["start"]
    assert third["text"] == "星空"
    for mention in result["mentions"]:
        assert result["text"][mention["start"]:mention["end"]] == mention["text"]
    assert result["relations"][0]["head"] == "entity:1"
    assert result["relations"][0]["tail"] == "entity:0"
    assert result["relations"][0]["type"] == "P127"
    assert result["relations"][0]["masks"]["evidence_positive_available"]
    assert not result["relations"][1]["masks"]["evidence_positive_available"]
    assert not any(result["completeness_masks"].values())
    assert all("purpose" not in m and "status" not in m for m in result["mentions"])


def test_conflicting_records_preserved_and_masked_without_merging():
    doc = fixture()
    doc["vertexSet"][0].append(deepcopy(doc["vertexSet"][0][0]))
    doc["vertexSet"][1].append({"sent_id": 0, "pos": [0, 1], "type": "PER", "name": "Café"})
    result = convert_redocred_document(doc, document_index=0, source_commit=COMMIT)
    assert len(result["mentions"]) == 5 and len(result["entities"]) == 2
    assert result["issue_counts"]["duplicate_mention_excess"] == 1
    assert result["issue_counts"]["cross_cluster_source_intervals"] == 1
    assert result["issue_counts"]["inconsistent_entity_types"] == 1
    ambiguous = [m for m in result["mentions"] if m["start"] == 0]
    assert len(ambiguous) == 3
    assert all(not m["masks"]["unambiguous_coreference_source"] for m in ambiguous)
    assert all(not r["masks"]["unambiguous_endpoint_clusters"] for r in result["relations"])


@pytest.mark.parametrize("change", [
    lambda d: d["vertexSet"][0][0].update(pos=[0, 99]),
    lambda d: d["vertexSet"][0][0].update(sent_id=True),
    lambda d: d["labels"][0].update(h=99),
    lambda d: d["labels"][0].update(evidence=[2]),
    lambda d: d["sents"][0].append(""),
])
def test_invalid_offsets_and_references_fail(change):
    doc = fixture()
    change(doc)
    with pytest.raises(ValueError):
        convert_redocred_document(doc, document_index=0, source_commit=COMMIT)


def test_partial_evidence_multilabel_and_names_do_not_repair_text():
    doc = fixture()
    doc["vertexSet"][0][0].update(name="Café, Inc.")
    doc["labels"][0].pop("evidence")
    doc["labels"].append({"h": 1, "t": 0, "r": "P749", "evidence": []})
    result = convert_redocred_document(doc, document_index=0, source_commit=COMMIT)
    assert result["mentions"][0]["text"] == "Café"
    assert result["mentions"][0]["annotated_name"] == "Café, Inc."
    assert not result["relations"][0]["masks"]["evidence_field_present"]
    assert len(result["relations"]) == 3
    assert {r["type"] for r in result["relations"]} == {"P127", "P355", "P749"}
