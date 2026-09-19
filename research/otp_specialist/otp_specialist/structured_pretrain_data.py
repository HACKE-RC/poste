"""Positive-only Re-DocRED training annotations in canonical source coordinates.

No tokenizer, model, inferred negative, or OTP label is involved. Token strings
are preserved; spaces join tokens and newlines join sentences. Original offsets
use sent_id + exclusive pos. The unrelated global_pos field is never consulted.
Ambiguous and duplicate annotations remain visible rather than silently merged.
"""
from __future__ import annotations

from collections import Counter, defaultdict
import hashlib
import json
import re


def _index(value, limit, label):
    if type(value) is not int or not 0 <= value < limit:
        raise ValueError(f"Invalid {label}")
    return value


def _source(sentences):
    if not isinstance(sentences, list) or not sentences:
        raise ValueError("Expected nonempty sentence list")
    parts, coordinates, spans = [], [], []
    cursor = 0
    for sentence in sentences:
        if not isinstance(sentence, list) or not sentence:
            raise ValueError("Expected nonempty tokenized sentence")
        if parts:
            parts.append("\n")
            cursor += 1
        start, tokens = cursor, []
        for index, token in enumerate(sentence):
            if not isinstance(token, str) or not token:
                raise ValueError("Tokens must be nonempty strings")
            if index:
                parts.append(" ")
                cursor += 1
            tokens.append((cursor, cursor + len(token)))
            parts.append(token)
            cursor += len(token)
        coordinates.append(tokens)
        spans.append({"start": start, "end": cursor})
    return "".join(parts), coordinates, spans


def convert_redocred_document(document, *, document_index, source_commit):
    """Convert one TRAIN document without mutating it or asserting completeness.

    Masks describe available positive labels and source-coordinate ambiguity;
    no row is filtered and they do not constitute training admission. Callers
    must separately bind the complete official training file and its license.
    """
    if type(document_index) is not int or document_index < 0:
        raise ValueError("Invalid training document index")
    if not isinstance(source_commit, str) or not re.fullmatch(r"[0-9a-f]{40}", source_commit):
        raise ValueError("Require a pinned upstream commit")
    if not isinstance(document.get("title"), str):
        raise ValueError("Document title must be a string")
    text, tokens, sentences = _source(document["sents"])
    clusters = document["vertexSet"]
    if not isinstance(clusters, list) or not isinstance(document["labels"], list):
        raise ValueError("Entity clusters and relation labels must be lists")
    mentions, entities = [], []
    locations = defaultdict(set)
    repetitions = Counter()
    for entity_index, cluster in enumerate(clusters):
        if not isinstance(cluster, list) or not cluster:
            raise ValueError("Entity clusters must be nonempty lists")
        entity_id = f"entity:{entity_index}"
        ids, types = [], set()
        for mention_index, annotation in enumerate(cluster):
            sid = _index(annotation["sent_id"], len(tokens), "mention sentence")
            pos = annotation["pos"]
            if (not isinstance(pos, list) or len(pos) != 2 or
                    any(type(v) is not int for v in pos) or
                    not 0 <= pos[0] < pos[1] <= len(tokens[sid])):
                raise ValueError("Invalid exclusive mention token interval")
            if any(not isinstance(annotation[k], str) or not annotation[k] for k in ("type", "name")):
                raise ValueError("Mention type and annotated name must be nonempty strings")
            start, end = tokens[sid][pos[0]][0], tokens[sid][pos[1] - 1][1]
            identifier = f"{entity_id}:mention:{mention_index}"
            ids.append(identifier)
            types.add(annotation["type"])
            locations[start, end].add(entity_id)
            repetitions[entity_id, start, end] += 1
            mentions.append({"id": identifier, "entity_id": entity_id,
                             "start": start, "end": end, "text": text[start:end],
                             "sent_id": sid, "token_pos": list(pos),
                             "type": annotation["type"], "annotated_name": annotation["name"]})
        entities.append({"id": entity_id, "mention_ids": ids,
                         "type_labels": sorted(types), "type_consistent": len(types) == 1})
    unambiguous = {entity["id"]: True for entity in entities}
    for mention in mentions:
        start, end, entity = mention["start"], mention["end"], mention["entity_id"]
        duplicate = repetitions[entity, start, end] > 1
        collision = len(locations[start, end]) > 1
        mention["masks"] = {"span_positive": True, "type_positive": True,
                            "duplicate_in_cluster": duplicate,
                            "cross_cluster_source_collision": collision,
                            "unambiguous_coreference_source": not (duplicate or collision)}
        unambiguous[entity] &= not (duplicate or collision)
    for entity in entities:
        entity["unambiguous_source_cluster"] = unambiguous[entity["id"]]

    relations, seen = [], set()
    for index, annotation in enumerate(document["labels"]):
        h = _index(annotation["h"], len(entities), "relation head entity")
        t = _index(annotation["t"], len(entities), "relation tail entity")
        kind = annotation["r"]
        if not isinstance(kind, str) or not kind:
            raise ValueError("Relation type must be a nonempty string")
        evidence = annotation.get("evidence", [])
        if not isinstance(evidence, list):
            raise ValueError("Evidence sentence indices must be a list")
        for sid in evidence:
            _index(sid, len(sentences), "evidence sentence")
        duplicate = (h, t, kind) in seen
        seen.add((h, t, kind))
        head, tail = entities[h]["id"], entities[t]["id"]
        relations.append({"id": f"relation:{index}", "head": head, "tail": tail, "type": kind,
                          "evidence_sentence_indices": list(evidence),
                          "evidence_spans": [dict(sentences[sid]) for sid in evidence],
                          "masks": {"relation_positive": True,
                                    "evidence_field_present": "evidence" in annotation,
                                    "evidence_positive_available": bool(evidence),
                                    "duplicate_relation": duplicate,
                                    "unambiguous_endpoint_clusters": unambiguous[head] and unambiguous[tail]}})
    return {
        "schema": "structured_source_positive_v1", "id": f"redocred:train:{document_index:05d}",
        "dataset": "Re-DocRED", "split": "train", "title": document["title"],
        "source_commit": source_commit,
        "input_record_sha256": hashlib.sha256(json.dumps(document, sort_keys=True, ensure_ascii=False,
                                                         separators=(",", ":")).encode()).hexdigest(),
        "text": text, "source_sha256": hashlib.sha256(text.encode()).hexdigest(),
        "canonicalization": "Literal token strings joined by U+0020; sentences joined by U+000A; character offsets, exclusive ends",
        "sentences": sentences, "entities": entities, "mentions": mentions, "relations": relations,
        "completeness_masks": {"unannotated_mentions_are_negative": False,
                               "unannotated_coreference_pairs_are_negative": False,
                               "unannotated_relation_pairs_are_negative": False,
                               "unannotated_evidence_is_negative": False},
        "issue_counts": {
            "duplicate_mention_excess": sum(count - 1 for count in repetitions.values()),
            "cross_cluster_source_intervals": sum(len(ids) > 1 for ids in locations.values()),
            "inconsistent_entity_types": sum(not e["type_consistent"] for e in entities),
            "names_differing_from_canonical_source": sum(m["text"] != m["annotated_name"] for m in mentions),
            "relations_without_positive_evidence": sum(not r["masks"]["evidence_positive_available"] for r in relations),
        },
    }
