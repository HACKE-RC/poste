"""Source-exact graph targets for the complete controlled relational generator.

Gold is returned separately from the tokenizer batch. Alias equality is used
only to convert this generator's annotations, never as an inference rule.
Character/byte intervals are half-open; token endpoint intervals are inclusive.
"""
from __future__ import annotations

import hashlib
from itertools import product

import torch

from .decoding import build_boundary_targets
from .schema import PURPOSES, STATUSES, eligible

SPAN_TYPES = ("referent", "evidence")
RELATIONS = ("code_evidence", "code_referent", "evidence_referent", "same_request")


def _source_span(item, text):
    start, end = item["start"], item["end"]
    if (type(start) is not int or type(end) is not int or
            not 0 <= start < end <= len(text) or text[start:end] != item["text"]):
        raise ValueError("Graph annotation must match its exact nonempty source interval")
    return {"start": start, "end": end, "text": item["text"]}


def _inside(inner, outer):
    return outer["start"] <= inner["start"] < inner["end"] <= outer["end"]


def source_graph(row):
    """Convert a fully annotated generator view, without reading token/model scores."""
    text = row["text"]
    digest = hashlib.sha256(text.encode()).hexdigest()
    if row.get("source_sha256") != digest:
        raise ValueError("Graph row source hash mismatch")
    if row.get("candidate_annotations_complete") is not True:
        raise ValueError("Dense graph negatives require complete controlled annotations")
    if row.get("candidates", row["spans"]) != row["spans"]:
        raise ValueError("Candidate and span annotations disagree")
    issuances = {item["id"]: {**item, **_source_span(item, text)} for item in row["issuances"]}
    if len(issuances) != len(row["issuances"]):
        raise ValueError("Duplicate issuance IDs")
    referents = [{"id": f"referent:{index}", **_source_span(item, text)}
                 for index, item in enumerate(sorted(
                     (item for item in row["literals"] if item["kind"] == "request_name"),
                     key=lambda item: (item["start"], item["end"])))]
    if len({(r["start"], r["end"]) for r in referents}) != len(referents):
        raise ValueError("Duplicate referent source intervals")
    own_referent = {}
    for key, issuance in issuances.items():
        contained = [r for r in referents if _inside(r, issuance)]
        if len(contained) != 1:
            raise ValueError("Each controlled issuance requires exactly one annotated referent")
        own_referent[key] = contained[0]
    aliases = [r["text"] for r in own_referent.values()]
    if len(aliases) != len(set(aliases)):
        raise ValueError("Ambiguous generator aliases: distinct requests share an issuance name")
    codes = []
    for index, item in enumerate(row["spans"]):
        _source_span(item, text)
        containers = [key for key, issue in issuances.items() if _inside(item, issue)]
        if len(containers) != 1:
            raise ValueError("Each code must belong to exactly one source issuance")
        key = containers[0]
        if (item["request_key"] != issuances[key]["request_key"] or
                item["purpose"] != issuances[key]["purpose"] or
                item["purpose"] not in PURPOSES or item["status"] not in STATUSES or
                item["eligible"] != eligible(item["purpose"], item["status"])):
            raise ValueError("Code purpose/status or request identity contradicts its issuance")
        if "candidate_issuance" in row and row["candidate_issuance"][index] != list(issuances).index(key):
            raise ValueError("Candidate issuance index disagrees with exact containment")
        codes.append({"id": "code:" + item["occurrence_id"], **_source_span(item, text),
                      "occurrence_id": item["occurrence_id"], "issuance_id": key,
                      "purpose": item["purpose"], "status": item["status"],
                      "eligible": item["eligible"]})
    if len({c["id"] for c in codes}) != len(codes):
        raise ValueError("Code occurrence IDs must remain distinct")
    if sorted(c["issuance_id"] for c in codes) != sorted(issuances):
        raise ValueError("Each controlled issuance requires exactly one code occurrence")
    expected = [c["occurrence_id"] for c in codes if c["eligible"]]
    if row.get("expected_eligible_occurrence_ids") != expected:
        raise ValueError("Expected eligible occurrences contradict source candidate annotations")

    evidence = []
    for event in row["events"]:
        targets = event["target_ids"]
        if (event["status"] not in STATUSES or event["type"] != event["status"] or
                event["targets"] != targets or len(set(targets)) != len(targets) or
                not set(targets) <= set(issuances)):
            raise ValueError("Invalid event status or issuance targets")
        node = {"id": "evidence:" + event["id"], **_source_span(event, text),
                "status": event["status"], "target_ids": list(targets), "inline": False}
        local_names = {r["text"] for r in referents if _inside(r, node)}
        resolved = {key for key, ref in own_referent.items() if ref["text"] in local_names}
        if not local_names or resolved != set(targets):
            raise ValueError("Event targets disagree with annotated source aliases")
        evidence.append(node)
    expected_matrix = [[int(key in event["target_ids"]) for key in issuances] +
                       [int(not event["target_ids"])] for event in row["events"]]
    if row.get("target_matrix") != expected_matrix:
        raise ValueError("Event target matrix disagrees with source targets/NONE")
    if row["kind"] == "no_event":
        if evidence:
            raise ValueError("No-event rows cannot contain separate events")
        for code in codes:
            key = code["issuance_id"]
            evidence.append({"id": "evidence:inline:" + key, **_source_span(issuances[key], text),
                             "status": code["status"], "target_ids": [key], "inline": True})
    elif codes and not evidence:
        raise ValueError("Missing events outside explicitly annotated no-event mode")
    if len({e["id"] for e in evidence}) != len(evidence):
        raise ValueError("Duplicate evidence IDs")
    for code in codes:
        attached = [e for e in evidence if code["issuance_id"] in e["target_ids"]]
        if len(attached) != 1 or attached[0]["status"] != code["status"]:
            raise ValueError("Controlled code requires one decisive evidence annotation with matching status")
    if any(not any(_inside(ref, node) for node in (*issuances.values(), *evidence)) for ref in referents):
        raise ValueError("Referent annotation lies outside an issuance/evidence clause")

    edges = []
    def edge(kind, source, target):
        edges.append({"type": kind, "source": source["id"], "target": target["id"]})
    for code in codes:
        edge("code_referent", code, own_referent[code["issuance_id"]])
        for event in evidence:
            if code["issuance_id"] in event["target_ids"]:
                edge("code_evidence", code, event)
    for event, ref in product(evidence, referents):
        if _inside(ref, event):
            edge("evidence_referent", event, ref)
    for left, right in product(referents, repeat=2):
        if left["id"] != right["id"] and left["text"] == right["text"]:
            edge("same_request", left, right)
    return {"id": row["id"], "source_sha256": digest, "codes": codes,
            "referents": referents, "evidence": evidence, "edges": edges}


def _project(record, source, mapping):
    for field in ("codes", "referents", "evidence"):
        occupied = {}
        for node in record[field]:
            start, end = source.byte_span(node["start"], node["end"])
            first, last = mapping[start], mapping[end - 1]
            if first > last:
                raise ValueError("Nonmonotone source-to-token projection")
            pair = (first, last)
            if pair in occupied:
                raise ValueError(f"Source projection collision for {field}: {occupied[pair]} and {node['id']}")
            occupied[pair] = node["id"]
            node.update(byte_start=start, byte_end=end, token_start=first, token_end=last)


def make_graph_targets(rows, batch):
    """Return dense training targets and graph records without mutating inputs.

    Span masks are upper-triangular source-token grids. Relation masks allow both
    source directions. Hard masks mark all typed annotated pairs (including
    positives), not just gold links. Background negatives are justified only by
    this converter's complete controlled-generator annotation contract.
    """
    b, length = batch["input_ids"].shape
    if not rows or b != len(rows) or len(batch["metadata"]) != b:
        raise ValueError("Rows must match a nonempty tokenizer batch")
    device = batch["input_ids"].device
    nbytes = batch["byte_ids"].shape[1]
    source_tokens = torch.zeros((b, length), dtype=torch.bool)
    mappings = []
    for i, (row, source) in enumerate(zip(rows, batch["metadata"], strict=True)):
        count = len(source.utf8_bytes)
        active = batch["byte_mask"][i].detach().cpu().bool()
        if (source.text != row["text"] or count > nbytes or
                not bool(active[:count].all()) or bool(active[count:].any()) or
                bytes(batch["byte_ids"][i, :count].detach().cpu().tolist()) != source.utf8_bytes):
            raise ValueError("Tokenizer batch must preserve every source byte without truncation")
        mapping = batch["byte_to_token"][i, :count].detach().cpu().tolist()
        attention = batch["attention_mask"][i].detach().cpu().bool()
        if any(not 0 <= t < length or not attention[t] for t in mapping):
            raise ValueError("A source byte maps to padding or an invalid token")
        source_tokens[i, mapping] = True
        mappings.append(mapping)
    valid = source_tokens[:, :, None] & source_tokens[:, None, :]
    span_mask = valid.triu()[:, None].expand(-1, 2, -1, -1).clone()
    endpoint_mask = valid[:, None, None].expand(-1, 4, 2, -1, -1).clone()
    cmax = max(1, max(len(row["spans"]) for row in rows))
    targets = {"span_targets": torch.zeros((b, 2, length, length)), "span_mask": span_mask,
               "endpoint_targets": torch.zeros((b, 4, 2, length, length)),
               "endpoint_mask": endpoint_mask, "endpoint_hard_mask": torch.zeros_like(endpoint_mask),
               "evidence_status_targets": torch.full((b, length, length), -100, dtype=torch.long),
               "purpose_grid": torch.full((b, length, length), -100, dtype=torch.long),
               "source_token_mask": source_tokens,
               "candidate_mask": torch.zeros((b, cmax), dtype=torch.bool)}
    for name in ("candidate_starts", "candidate_ends", "candidate_token_starts", "candidate_token_ends"):
        targets[name] = torch.zeros((b, cmax), dtype=torch.long)
    for name in ("purpose", "status"):
        targets[name] = torch.full((b, cmax), -100, dtype=torch.long)
    records = []
    for i, (row, source, mapping) in enumerate(zip(rows, batch["metadata"], mappings, strict=True)):
        record = source_graph(row)
        _project(record, source, mapping)
        records.append(record)
        nodes = {node["id"]: node for field in ("codes", "referents", "evidence") for node in record[field]}
        for channel, field in enumerate(("referents", "evidence")):
            for node in record[field]:
                targets["span_targets"][i, channel, node["token_start"], node["token_end"]] = 1
        for node in record["evidence"]:
            targets["evidence_status_targets"][i, node["token_start"], node["token_end"]] = STATUSES.index(node["status"])
        for j, code in enumerate(record["codes"]):
            for name, field in (("candidate_starts", "byte_start"), ("candidate_ends", "byte_end"),
                                ("candidate_token_starts", "token_start"), ("candidate_token_ends", "token_end")):
                targets[name][i, j] = code[field]
            targets["candidate_mask"][i, j] = True
            targets["purpose"][i, j] = PURPOSES.index(code["purpose"])
            targets["status"][i, j] = STATUSES.index(code["status"])
            targets["purpose_grid"][i, code["token_start"], code["token_end"]] = PURPOSES.index(code["purpose"])
        for relation, (left, right) in enumerate((("codes", "evidence"), ("codes", "referents"),
                                                  ("evidence", "referents"), ("referents", "referents"))):
            for head, tail in product(record[left], record[right]):
                if relation == 3 and head["id"] == tail["id"]:
                    continue
                for endpoint, field in enumerate(("token_start", "token_end")):
                    targets["endpoint_hard_mask"][i, relation, endpoint, head[field], tail[field]] = True
        for edge in record["edges"]:
            relation = RELATIONS.index(edge["type"])
            head, tail = nodes[edge["source"]], nodes[edge["target"]]
            for endpoint, field in enumerate(("token_start", "token_end")):
                targets["endpoint_targets"][i, relation, endpoint, head[field], tail[field]] = 1
    targets["boundary"] = build_boundary_targets(batch["metadata"], [row["spans"] for row in rows],
                                                  max_bytes=nbytes)
    targets = {name: value.to(device) for name, value in targets.items()}
    targets["graph_records"] = records
    return targets
