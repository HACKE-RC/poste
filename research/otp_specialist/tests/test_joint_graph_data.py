"""Offline source/tokenizer tests; no encoder construction or model inference."""
import copy
import hashlib

import pytest
import torch
from tokenizers import Tokenizer, models, pre_tokenizers, processors
from transformers import PreTrainedTokenizerFast

from otp_specialist.joint_graph_data import RELATIONS, make_graph_targets, source_graph
from otp_specialist.pretrained import EttinTokenizer
from otp_specialist.relational_surface_data import generate_fresh_programs
from otp_specialist.relational_transfer_data import _replace_view_literals
from otp_specialist.schema import PURPOSES, STATUSES


@pytest.fixture(scope="module")
def programs():
    return generate_fresh_programs(80, seed=17, split="train")


@pytest.fixture(scope="module")
def tokenizer():
    # Real fast-tokenizer offsets/postprocessor, entirely local. Unknown IDs
    # suffice: targets depend on exact offsets, never vocabulary identity.
    backend = Tokenizer(models.WordLevel({"[UNK]": 0, "[PAD]": 1, "[CLS]": 2, "[SEP]": 3},
                                        unk_token="[UNK]"))
    backend.pre_tokenizer = pre_tokenizers.Whitespace()
    backend.post_processor = processors.TemplateProcessing(
        single="[CLS] $A [SEP]", special_tokens=[("[CLS]", 2), ("[SEP]", 3)])
    return EttinTokenizer(PreTrainedTokenizerFast(tokenizer_object=backend, unk_token="[UNK]",
                                                  pad_token="[PAD]", cls_token="[CLS]", sep_token="[SEP]"))


def _row(programs, mode):
    return next(p["views"][0] for p in programs if p["mode"] == mode)


def _links(record, relation):
    return {(edge["source"], edge["target"]) for edge in record["edges"] if edge["type"] == relation}


def _endpoint(targets, index, relation, source_id, target_id, field="endpoint_targets"):
    record = targets["graph_records"][index]
    nodes = {n["id"]: n for key in ("codes", "referents", "evidence") for n in record[key]}
    left, right = nodes[source_id], nodes[target_id]
    channel = RELATIONS.index(relation)
    return [targets[field][index, channel, axis, left[end], right[end]].item()
            for axis, end in enumerate(("token_start", "token_end"))]


def test_shapes_source_masks_and_targets_never_mutate_batch(programs, tokenizer):
    rows = [_row(programs, "separate"), _row(programs, "multi_target")]
    batch = tokenizer.encode_batch([row["text"] for row in rows])
    before = {k: v.clone() if isinstance(v, torch.Tensor) else copy.deepcopy(v) for k, v in batch.items()}
    rows_before = copy.deepcopy(rows)
    labels = make_graph_targets(rows, batch)
    b, length = batch["input_ids"].shape
    assert labels["span_targets"].shape == (b, 2, length, length)
    assert labels["endpoint_targets"].shape == (b, 4, 2, length, length)
    assert labels["boundary"].shape == batch["byte_ids"].shape
    assert not labels["span_mask"].tril(-1).any()
    assert not (labels["endpoint_hard_mask"] & ~labels["endpoint_mask"]).any()
    assert not (labels["endpoint_targets"].bool() & ~labels["endpoint_hard_mask"]).any()
    for i in range(b):
        invalid = ~labels["source_token_mask"][i]
        assert invalid[0] and invalid[int(batch["attention_mask"][i].sum()) - 1]
        assert not labels["endpoint_mask"][i, :, :, invalid, :].any()
        assert not labels["endpoint_mask"][i, :, :, :, invalid].any()
        for code in labels["graph_records"][i]["codes"]:
            assert rows[i]["text"].encode()[code["byte_start"]:code["byte_end"]].decode() == code["text"]
            assert labels["purpose_grid"][i, code["token_start"], code["token_end"]] == PURPOSES.index(code["purpose"])
    assert rows == rows_before and batch.keys() == before.keys()
    for key in batch:
        assert torch.equal(batch[key], before[key]) if isinstance(batch[key], torch.Tensor) else batch[key] == before[key]
    assert not {"spans", "graph_records", "candidate_starts", "purpose_grid"} & batch.keys()


def test_counterfactual_changes_binding_endpoints_not_event_status(programs, tokenizer):
    changed_index = next(i for i, p in enumerate(programs) if p["counterfactual_kind"] == "event_target_swap")
    rows = [programs[changed_index - 1]["views"][0], programs[changed_index]["views"][0]]
    targets = make_graph_targets(rows, tokenizer.encode_batch([r["text"] for r in rows]))
    base, changed = targets["graph_records"]
    assert _links(base, "code_evidence") != _links(changed, "code_evidence")
    assert {e["id"]: e["status"] for e in base["evidence"]} == {e["id"]: e["status"] for e in changed["evidence"]}
    for code, event in _links(base, "code_evidence"):
        assert _endpoint(targets, 0, "code_evidence", code, event) == [1, 1]
        assert _endpoint(targets, 1, "code_evidence", code, event) == [0, 0]
        assert _endpoint(targets, 1, "code_evidence", code, event, "endpoint_hard_mask") == [True, True]


def test_equal_code_values_keep_distinct_nodes_and_bindings(programs, tokenizer):
    row = _row(programs, "repeated_value")
    labels = make_graph_targets([row], tokenizer.encode_batch([row["text"]]))
    record = labels["graph_records"][0]
    left, right = record["codes"]
    assert left["text"] == right["text"] and left["id"] != right["id"]
    assert (left["token_start"], left["token_end"]) != (right["token_start"], right["token_end"])
    assert len(_links(record, "code_evidence")) == 2
    assert len({target for _, target in _links(record, "code_referent")}) == 2
    for source, target in _links(record, "same_request"):
        assert source.startswith("referent:") and target.startswith("referent:") and source != target
        assert (target, source) in _links(record, "same_request")


def test_none_multitarget_and_inline_evidence(programs, tokenizer):
    rows = [_row(programs, mode) for mode in ("unbound_event", "multi_target", "no_event")]
    labels = make_graph_targets(rows, tokenizer.encode_batch([r["text"] for r in rows]))
    none, multi, inline = labels["graph_records"]
    event = next(e for e in none["evidence"] if not e["target_ids"])
    assert not any(target == event["id"] for _, target in _links(none, "code_evidence"))
    assert any(source == event["id"] for source, _ in _links(none, "evidence_referent"))
    for code in none["codes"]:
        assert _endpoint(labels, 0, "code_evidence", code["id"], event["id"]) == [0, 0]
        assert _endpoint(labels, 0, "code_evidence", code["id"], event["id"], "endpoint_hard_mask") == [True, True]
    assert len(multi["evidence"]) == 1 and len(_links(multi, "code_evidence")) == 2
    assert len(_links(multi, "evidence_referent")) == 2
    assert len(inline["evidence"]) == len(inline["codes"]) == 2
    for event in inline["evidence"]:
        assert event["inline"]
        assert labels["evidence_status_targets"][2, event["token_start"], event["token_end"]] == STATUSES.index(event["status"])
        issue = next(i for i in rows[2]["issuances"] if i["id"] == event["target_ids"][0])
        assert (event["start"], event["end"], event["text"]) == (issue["start"], issue["end"], issue["text"])


def test_unicode_byte_projection_and_boundary_labels(programs, tokenizer):
    original = _row(programs, "separate")
    names = dict.fromkeys(item["text"] for item in original["literals"] if item["kind"] == "request_name")
    name_map = dict(zip(names, ("紫苑", "Érable", "桜")))
    values = {c["text"]: value for c, value in zip(original["spans"], ("７🙂9", "éß２"))}
    row = _replace_view_literals(original, name_map, values)
    batch = tokenizer.encode_batch([row["text"]])
    targets = make_graph_targets([row], batch)
    for code in targets["graph_records"][0]["codes"]:
        a, z = code["byte_start"], code["byte_end"]
        assert z - a > code["end"] - code["start"]
        assert code["token_start"] == batch["byte_to_token"][0, a]
        assert code["token_end"] == batch["byte_to_token"][0, z - 1]
        assert targets["boundary"][0, a] == 1 and targets["boundary"][0, z - 1] == 3
        assert (targets["boundary"][0, a + 1:z - 1] == 2).all()


def test_fail_closed_on_collision_source_mismatch_and_incomplete_labels(programs, tokenizer):
    row = _row(programs, "separate")
    batch = tokenizer.encode_batch([row["text"]])
    collided = copy.deepcopy(batch)
    collided["byte_to_token"].fill_(1)
    with pytest.raises(ValueError, match="projection collision"):
        make_graph_targets([row], collided)
    bad = copy.deepcopy(row)
    bad["candidate_annotations_complete"] = False
    with pytest.raises(ValueError, match="complete controlled"):
        make_graph_targets([bad], batch)
    bad = copy.deepcopy(row)
    bad["source_sha256"] = "0" * 64
    with pytest.raises(ValueError, match="source hash"):
        make_graph_targets([bad], batch)
    batch["byte_mask"][0, -1] = False
    with pytest.raises(ValueError, match="every source byte"):
        make_graph_targets([row], batch)


def test_reject_wrong_target_even_when_matrix_matches(programs):
    row = copy.deepcopy(_row(programs, "separate"))
    row["events"][0]["target_ids"] = row["events"][1]["target_ids"].copy()
    row["events"][0]["targets"] = row["events"][0]["target_ids"].copy()
    row["target_matrix"][0] = row["target_matrix"][1].copy()
    with pytest.raises(ValueError, match="source aliases"):
        source_graph(row)


def test_empty_complete_source_has_no_graph_or_active_masks(tokenizer):
    row = {"id": "empty", "text": "", "source_sha256": hashlib.sha256(b"").hexdigest(),
           "spans": [], "issuances": [], "events": [], "literals": [], "target_matrix": [],
           "expected_eligible_occurrence_ids": [], "candidate_annotations_complete": True, "kind": "no_event"}
    labels = make_graph_targets([row], tokenizer.encode_batch([""]))
    assert not labels["span_mask"].any() and not labels["endpoint_mask"].any()
    assert not labels["candidate_mask"].any() and (labels["boundary"] == -100).all()
    assert (labels["purpose_grid"] == -100).all() and labels["graph_records"][0]["edges"] == []
