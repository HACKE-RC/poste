"""Frozen V8 sources and ID-only annotations; never automatic training admission."""
from __future__ import annotations

from collections import Counter
import hashlib
import json
from pathlib import Path

from .data import CommandNormalizer
from .experiment import read_rows, sha256
from .schema import PURPOSES, STATUSES, eligible, semantic_tags, validate_row

PROTOCOL_SHA256 = "05bc121f50d5501850371b1b11535dc7d72ddc12a3410cc01491fddfe4d03279"
PAYLOAD_KEYS = {"message_text", "occurrences", "source_chunks"}
EVIDENCE_KEYS = ("purpose_evidence_ids", "status_evidence_ids", "binding_evidence_ids")
CANDIDATE_KEYS = {"occurrence_id", "purpose", "status", "binding_ambiguous", *EVIDENCE_KEYS}


def digest_text(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def serialize_payload(payload):
    return json.dumps(payload, ensure_ascii=False, separators=(",", ":"), allow_nan=False)


def source_chunks(text):
    chunks, offset = [], 0
    for line in text.splitlines(keepends=True):
        content = line.rstrip("\r\n")
        if content.strip():
            chunks.append({"chunk_id": f"c{len(chunks):03}", "start": offset,
                           "end": offset + len(content), "text": content})
        offset += len(line)
    return chunks


def occurrence_payload(text, values):
    """Values locate occurrences only; no intended labels enter the payload."""
    if not values or len(values) != len(set(values)) or any(not isinstance(v, str) or not v for v in values):
        raise ValueError("Require distinct nonempty original literals")
    spans = []
    for value in values:
        offset = 0
        while (start := text.find(value, offset)) >= 0:
            spans.append((start, start + len(value)))
            offset = start + len(value)
        if not text.count(value):
            raise ValueError("Original literal is missing")
    spans.sort()
    occurrences = [{"occurrence_id": f"o{i:03}", "start": a, "end": b, "text": text[a:b]}
                   for i, (a, b) in enumerate(spans)]
    payload = {"message_text": text, "occurrences": occurrences, "source_chunks": source_chunks(text)}
    validate_payload(payload)
    return payload


def validate_payload(payload):
    if not isinstance(payload, dict) or set(payload) != PAYLOAD_KEYS or not isinstance(payload["message_text"], str):
        raise ValueError("Payload allowlist differs")
    text = payload["message_text"]
    if not text or not isinstance(payload["occurrences"], list) or not payload["occurrences"]:
        raise ValueError("Empty source or occurrence inventory")
    if payload["source_chunks"] != source_chunks(text):
        raise ValueError("Chunks differ from unchanged source lines")
    end = 0
    for i, span in enumerate(payload["occurrences"]):
        if (not isinstance(span, dict) or set(span) != {"occurrence_id", "start", "end", "text"}
                or span["occurrence_id"] != f"o{i:03}" or type(span["start"]) is not int
                or type(span["end"]) is not int or not end <= span["start"] < span["end"] <= len(text)
                or text[span["start"]:span["end"]] != span["text"]):
            raise ValueError("Occurrence ID or exact Unicode source interval differs")
        end = span["end"]
        if not any(c["start"] <= span["start"] < span["end"] <= c["end"] for c in payload["source_chunks"]):
            raise ValueError("Occurrence is not contained in a source chunk")


def original_written(attempt):
    response = attempt["writer"]["response"]
    if response.get("stopReason") != "end_turn":
        raise ValueError("Original writer did not finish")
    written = json.loads("".join(c["text"] for c in response["output"]["message"]["content"] if "text" in c))
    if (not isinstance(written, dict) or set(written) != {"subject", "body"}
            or any(not isinstance(v, str) for v in written.values()) or not written["body"].strip()
            or len(written["subject"] + "\n" + written["body"]) > 12000):
        raise ValueError("Original writer schema/length differs")
    return written


def verify_files(files):
    for path, expected in files.items():
        if sha256(path) != expected:
            raise ValueError(f"Frozen artifact changed: {path}")


def load_inputs(root, protocol_path):
    """No AWS client/model: rederive all28 from frozen writer traces and normalize."""
    root, protocol_path = Path(root).resolve(), Path(protocol_path).resolve()
    if sha256(protocol_path) != PROTOCOL_SHA256:
        raise ValueError("Require the prospectively registered V8 protocol")
    protocol = json.loads(protocol_path.read_text())
    files = {str(protocol_path): PROTOCOL_SHA256}
    scope = protocol["source_scope"]
    for key in ("inventory", "inventory_manifest"):
        item = scope[key]
        files[str(root / item["path"])] = item["sha256"]
    for name, digest in scope["parent_input_sha256"].items():
        files[str(root / name)] = digest
    v7 = scope["existing_v7_immutable"]
    files[str(root / v7["protocol_path"])] = v7["protocol_sha256"]
    verify_files(files)
    manifest = json.loads((root / scope["inventory_manifest"]["path"]).read_text())
    inventory = read_rows(root / scope["inventory"]["path"])
    plans = read_rows(root / scope["directory"] / "plans.jsonl")
    attempts = read_rows(root / scope["directory"] / "attempts.jsonl")
    indexed = {a["id"]: a for a in attempts}
    if len(indexed) != len(attempts) or len({p["id"] for p in plans}) != len(plans):
        raise ValueError("Parent source IDs are not unique")
    selected = []
    for plan in plans:
        attempt = indexed[plan["id"]]
        if attempt.get("rejected") != "Opaque value missing, modified or duplicated by writer":
            continue
        written = original_written(attempt)
        text = written["subject"] + "\n" + written["body"]
        counts = [text.count(c["value"]) for c in plan["candidates"]]
        if counts and min(counts) >= 1 and max(counts) > 1:
            if (attempt["stage_status"] != {"writer": "complete", "judge": "not_eligible"}
                    or "normalized_text" in attempt or "judge" in attempt):
                raise ValueError("Previously normalized/judged source entered selection")
            selected.append((plan, attempt, written))
    if (len(selected) != 28 or len(inventory) != 28
            or [p["id"] for p, _, _ in selected] != manifest["source_ids"]
            or [r["source_id"] for r in inventory] != manifest["source_ids"]
            or len({r["request_id"] for r in inventory}) != 28):
        raise ValueError("Frozen28-source selection changed")
    with CommandNormalizer([str(root / protocol["normalization"]["binary"])]) as normalize:
        for record, (plan, attempt, written) in zip(inventory, selected, strict=True):
            raw = {**written, "html": ""}
            text = normalize(**raw)
            expected = occurrence_payload(text, [c["value"] for c in plan["candidates"]])
            response_hash = digest_text(json.dumps(attempt["writer"]["response"], ensure_ascii=False, sort_keys=True))
            if (raw != record["raw_writer_input"] or expected != record["judge_payload"]
                    or text != written["subject"] + "\n" + written["body"]
                    or digest_text(text) != record["normalized_text_sha256"]
                    or digest_text(text) != record["raw_text_sha256"]
                    or response_hash != record["writer_response_sha256"]
                    or record["reporting_only_mode"] != plan["mode"]
                    or record["request_id"] != "v8_" + digest_text("occurrence-v8|" + plan["id"])[:16]
                    or record["candidate_annotations_complete"] is not False):
                raise ValueError("Normalized source, occurrence inventory or provenance differs")
    if (dict(Counter(r["reporting_only_mode"] for r in inventory)) != scope["reporting_strata"]
            or sum(len(r["judge_payload"]["occurrences"]) for r in inventory) != 70
            or sum(len(r["judge_payload"]["source_chunks"]) for r in inventory) != 170
            or digest_text(protocol["judge"]["system_prompt"]) != protocol["judge"]["system_prompt_sha256"]):
        raise ValueError("Fixed strata, cardinalities or prompt differ")
    verify_files(files)
    return protocol, inventory, files


def materialize(record, judgment):
    """Return unreviewed candidate wrappers; valid IDs are not semantic evidence."""
    payload = record["judge_payload"]
    validate_payload(payload)
    if not isinstance(judgment, dict) or set(judgment) != {"candidates"} or not isinstance(judgment["candidates"], list):
        raise ValueError("Judge root schema differs")
    occurrences = {s["occurrence_id"]: s for s in payload["occurrences"]}
    chunks = {c["chunk_id"]: c for c in payload["source_chunks"]}
    observed = {}
    for item in judgment["candidates"]:
        if not isinstance(item, dict) or set(item) != CANDIDATE_KEYS:
            raise ValueError("Judge candidate schema differs")
        key = item["occurrence_id"]
        if not isinstance(key, str) or key not in occurrences or key in observed:
            raise ValueError("Unknown or duplicate occurrence ID")
        if (item["purpose"] not in PURPOSES or item["status"] not in STATUSES
                or type(item["binding_ambiguous"]) is not bool):
            raise ValueError("Judge label or ambiguity type differs")
        evidence_ids = set()
        for field in EVIDENCE_KEYS:
            ids = item[field]
            if (not isinstance(ids, list) or any(not isinstance(i, str) or i not in chunks for i in ids)
                    or len(set(ids)) != len(ids) or (field != "binding_evidence_ids" and not ids)):
                raise ValueError("Missing, duplicate or unknown evidence ID")
            evidence_ids.update(ids)
        occurrence = occurrences[key]
        if not any(chunks[i]["start"] <= occurrence["start"] < occurrence["end"] <= chunks[i]["end"] for i in evidence_ids):
            raise ValueError("Evidence union must include this occurrence's containing chunk")
        observed[key] = item
    if set(observed) != set(occurrences):
        raise ValueError("Judge omitted source occurrences")
    spans, evidence = [], []
    for key, occurrence in occurrences.items():
        item = observed[key]
        span = {k: occurrence[k] for k in ("start", "end", "text")}
        spans.append({**span, "purpose": item["purpose"], "status": item["status"],
                      "eligible": eligible(item["purpose"], item["status"])})
        evidence.append({"occurrence_id": key, **span, "binding_ambiguous": item["binding_ambiguous"],
                         **{field: [{**chunks[i]} for i in item[field]] for field in EVIDENCE_KEYS}})
    row = {"id": record["request_id"], "scene_id": record["source_id"], "family": "bedrock-render-v3-training-only",
           "split": "train", "variant": "occurrence_reannotation_v8", **record["raw_writer_input"],
           "text": payload["message_text"], "spans": spans, "tags": semantic_tags(spans) + ["teacher_unreviewed"]}
    validate_row(row)
    flags = {"training_admitted": False, "candidate_annotations_complete": False,
             "label_admitted": False, "rationale_admitted": False}
    ambiguous = any(item["binding_ambiguous"] for item in observed.values())
    return {"row": row, **flags, "review_status": "binding_ambiguous" if ambiguous else "source_review_pending"}, {
        "id": row["id"], "scene_id": row["scene_id"], "candidate_keys": list(occurrences),
        "occurrence_evidence": evidence, **flags}
