"""Native SQuAD2 TRAIN preparation: exact spans, partial labels, no model calls.

Grouping uses article identity/title and normalized paragraph connectivity before
any row is filtered. Native text is never normalized or truncated for learning.
Only explicit native is_impossible=True supplies the NULL target.
"""
from __future__ import annotations

import argparse
from collections import Counter, defaultdict
import hashlib
import importlib.metadata
import json
from pathlib import Path
import random
import unicodedata

REVISION = "240e165ab706d95bd4323653bb92421f446208cf"
SOURCE_URL = f"https://raw.githubusercontent.com/rajpurkar/SQuAD-explorer/{REVISION}/dataset/train-v2.0.json"
SOURCE_SHA256 = "68dcfbb971bd3e96d5b46c7177b16c1a4e7d4bdef19fb204502738552dede002"
SOURCE_BYTES = 42123633
ETTIN_REVISION = "987607455c61e7a5bbc85f7758e0512ea6d0ae4c"


def digest(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def file_sha(path):
    result = hashlib.sha256()
    with Path(path).open("rb") as stream:
        while chunk := stream.read(1 << 20):
            result.update(chunk)
    return result.hexdigest()


def normalized(text):
    return " ".join(unicodedata.normalize("NFC", text).casefold().split())


def exact_answers(context, answers):
    """Validate EVERY native item, then deduplicate identical alternatives."""
    if not isinstance(answers, list):
        raise ValueError("answers_not_list")
    unique = {}
    for answer in answers:
        if (not isinstance(answer, dict) or type(answer.get("answer_start")) is not int
                or not isinstance(answer.get("text"), str) or not answer["text"]):
            raise ValueError("invalid_answer_fields")
        start, text = answer["answer_start"], answer["text"]
        end = start + len(text)
        if start < 0 or end > len(context) or context[start:end] != text:
            raise ValueError("answer_source_mismatch")
        byte_start = len(context[:start].encode("utf-8"))
        byte_end = byte_start + len(text.encode("utf-8"))
        if context.encode("utf-8")[byte_start:byte_end].decode("utf-8") != text:
            raise ValueError("answer_utf8_mismatch")
        unique[start, end, text] = {"text": text, "answer_start": start, "answer_end": end,
                                  "byte_start": byte_start, "byte_end": byte_end}
    return sorted(unique.values(), key=lambda answer: (answer["answer_start"], answer["answer_end"]))


def prepare_rows(dataset, *, seed=239, dev_fraction=.05):
    if dataset.get("version") != "v2.0" or not isinstance(dataset.get("data"), list):
        raise ValueError("Expected native SQuAD2 dataset structure")
    if not 0 < dev_fraction < 1:
        raise ValueError("Invalid diagnostic group fraction")
    parents, owners, records = [], {}, []

    def find(index):
        while parents[index] != index:
            parents[index] = parents[parents[index]]
            index = parents[index]
        return index

    def union(left, right):
        left, right = find(left), find(right)
        if left != right:
            parents[max(left, right)] = min(left, right)

    for article_index, article in enumerate(dataset["data"]):
        title = article.get("title")
        if not isinstance(article.get("paragraphs"), list):
            raise ValueError("Malformed native article paragraphs")
        for paragraph_index, paragraph in enumerate(article["paragraphs"]):
            context = paragraph.get("context")
            if not isinstance(paragraph.get("qas"), list):
                raise ValueError("Malformed native question list")
            node = len(parents)
            parents.append(node)
            keys = [("article", str(article_index))]
            if isinstance(title, str) and normalized(title):
                keys.append(("title", normalized(title)))
            if isinstance(context, str) and normalized(context):
                keys.append(("paragraph", digest(normalized(context))))
            for key in keys:
                if key in owners:
                    union(node, owners[key])
                else:
                    owners[key] = node
            for question_index, qa in enumerate(paragraph["qas"]):
                if not isinstance(qa, dict):
                    raise ValueError("Malformed native QA object")
                records.append({"id": f"squad2-train-{len(records):06d}", "native_split": "train",
                    "source_article_index": article_index, "source_paragraph_index": paragraph_index,
                    "source_question_index": question_index, "source_qa_id": qa.get("id"),
                    "title": title, "context": context, "question": qa.get("question"),
                    "is_impossible": qa.get("is_impossible"), "native_answers": qa.get("answers"),
                    "native_plausible_answers": qa.get("plausible_answers", []), "_node": node})
    components = defaultdict(list)
    for key, node in owners.items():
        components[find(node)].append(key)
    groups = {root: digest(json.dumps(sorted(keys), ensure_ascii=False)) for root, keys in components.items()}
    group_order = sorted(groups.values())
    random.Random(seed).shuffle(group_order)
    ndev = max(1, round(len(group_order) * dev_fraction)) if len(group_order) > 1 else 0
    dev_groups = set(group_order[:ndev])
    reasons, by_pair, by_id = defaultdict(list), defaultdict(list), defaultdict(list)
    answer_counts = Counter()
    for index, row in enumerate(records):
        row["group_id"] = groups[find(row.pop("_node"))]
        row["split"] = "dev" if row["group_id"] in dev_groups else "train"
        for key in ("title", "context", "question", "source_qa_id"):
            if not isinstance(row[key], str) or not row[key].strip():
                reasons[index].append("invalid_" + key)
        if type(row["is_impossible"]) is not bool:
            reasons[index].append("missing_or_invalid_native_label")
        if isinstance(row["context"], str):
            row["context_sha256"] = digest(row["context"])
            row["normalized_context_sha256"] = digest(normalized(row["context"]))
            for source, target in (("native_answers", "answers"), ("native_plausible_answers", "plausible_answers")):
                try:
                    row[target] = exact_answers(row["context"], row[source])
                    answer_counts[source + "_items"] += len(row[source])
                    answer_counts[target + "_unique_intervals"] += len(row[target])
                except ValueError as error:
                    reasons[index].append(target + ":" + str(error))
            if isinstance(row["question"], str):
                by_pair[row["context"], row["question"]].append(index)
        if isinstance(row["source_qa_id"], str):
            by_id[row["source_qa_id"]].append(index)
        if "answers" in row and type(row["is_impossible"]) is bool:
            if row["is_impossible"] and row["answers"]:
                reasons[index].append("impossible_has_positive_answers")
            elif not row["is_impossible"] and not row["answers"]:
                reasons[index].append("answerable_missing_answers")
    for indices in by_pair.values():
        labels = {records[i]["is_impossible"] for i in indices if type(records[i]["is_impossible"]) is bool}
        if len(labels) > 1:
            for index in indices:
                reasons[index].append("contradictory_native_pair_labels")
    for indices in by_id.values():
        signatures = {(r["context"], r["question"], json.dumps(r["is_impossible"]))
                      for i in indices if (r := records[i]) and isinstance(r["context"], str)
                      and isinstance(r["question"], str)}
        if len(signatures) > 1:
            for index in indices:
                reasons[index].append("conflicting_native_id")
    splits, rejected = {"train": [], "dev": []}, []
    for index, row in enumerate(records):
        if reasons[index]:
            rejected.append(row | {"reasons": sorted(set(reasons[index])), "loss_eligible": False})
            continue
        row.update(null_target=row["is_impossible"],
                   answer_annotation_complete=False, unannotated_spans_are_negative=False,
                   plausible_answers_are_positive=False)
        splits[row["split"]].append(row)
    assert len(records) == sum(map(len, splits.values())) + len(rejected)
    summary = {"native_rows": len(records), "native_articles": len(dataset["data"]),
        "native_paragraphs": len(parents), "groups_before_filtering": len(groups),
        "dev_groups_before_filtering": ndev, "semantic_valid_rows": sum(map(len, splits.values())),
        "quarantined_rows": len(rejected), "quarantine_reasons": dict(Counter(x for r in rejected for x in r["reasons"])),
        "native_labels": dict(Counter("impossible" if r["is_impossible"] is True else
                                      "answerable" if r["is_impossible"] is False else "missing_or_invalid" for r in records)),
        "native_answer_items": sum(len(r["native_answers"]) for r in records if isinstance(r["native_answers"], list)),
        "native_plausible_answer_items": sum(len(r["native_plausible_answers"]) for r in records if isinstance(r["native_plausible_answers"], list)),
        "validated_interval_counts": dict(answer_counts)}
    return splits, rejected, summary


def align_answer(answer, offsets):
    """Exact native boundaries only; retain every overlapping Unicode BPE piece."""
    start, end = answer["answer_start"], answer["answer_end"]
    owners = [i for i, (left, right) in enumerate(offsets) if left < end and right > start and left < right]
    exact = bool(owners) and offsets[owners[0]][0] == start and offsets[owners[-1]][1] == end
    exact = exact and all(start <= offsets[i][0] < offsets[i][1] <= end for i in owners)
    exact = exact and all(start <= a <= b <= end for a, b in offsets[owners[0]:owners[-1]+1] if a < b)
    return answer | {"token_boundary_exact": bool(exact), "token_start": owners[0] if exact else None,
                     "token_end_exclusive": owners[-1] + 1 if exact else None}


def content_offsets(text, offsets):
    """Source-only endpoint coordinates: remove Unicode edge whitespace only.

    Token IDs/states and raw offsets remain unchanged. Empty content intervals
    are not legal pointer endpoints; interior whitespace still belongs to spans.
    """
    result = []
    for left, right in offsets:
        while left < right and text[left].isspace():
            left += 1
        while left < right and text[right-1].isspace():
            right -= 1
        result.append([left, right])
    return result


def tokenize_rows(rows, tokenizer, *, source_cap=512, query_cap=128, batch_size=512):
    """CPU tokenization only, including pinned special tokens, no truncation."""
    if source_cap < 2 or query_cap < 2 or batch_size < 1:
        raise ValueError("Invalid tokenization limits")
    for offset in range(0, len(rows), batch_size):
        batch = rows[offset:offset + batch_size]
        encoded = tokenizer([r[k] for r in batch for k in ("context", "question")],
                            add_special_tokens=True, padding=False, truncation=False,
                            return_attention_mask=False, return_token_type_ids=False,
                            return_offsets_mapping=True, return_special_tokens_mask=True)
        lengths = [len(ids) for ids in encoded["input_ids"]]
        if any(len(encoded[k]) != 2 * len(batch) for k in ("input_ids", "offset_mapping", "special_tokens_mask")):
            raise ValueError("Tokenizer output count differs")
        for i, row in enumerate(batch):
            for j, (prefix, key) in enumerate((("source", "context"), ("query", "question"))):
                index = 2 * i + j
                ids, bounds, special = (encoded[k][index] for k in ("input_ids", "offset_mapping", "special_tokens_mask"))
                if len(ids) != len(bounds) or len(ids) != len(special):
                    raise ValueError("Tokenizer alignment length differs")
                if any(type(a) is not int or type(b) is not int or not 0 <= a <= b <= len(row[key]) for a, b in bounds):
                    raise ValueError("Tokenizer offsets outside original source")
                if any(x not in (0, 1) for x in special):
                    raise ValueError("Invalid tokenizer special mask")
                row[prefix + "_input_ids"] = ids
                row[prefix + "_token_offsets"] = [list(bound) for bound in bounds]
                row[prefix + "_special_tokens_mask"] = special
            raw = row["source_token_offsets"]
            row["source_content_offsets"] = content_offsets(row["context"], raw)
            row["source_endpoint_mask"] = [not special and a < b for (a, b), special in
                zip(row["source_content_offsets"], row["source_special_tokens_mask"], strict=True)]
            for key in ("answers", "plausible_answers"):
                aligned = []
                for answer in row[key]:
                    before = align_answer(answer, raw)
                    after = align_answer(answer, row["source_content_offsets"])
                    first = [i for i, (a, b) in enumerate(raw) if a <= answer["answer_start"] < b]
                    last = [i for i, (a, b) in enumerate(raw) if a < answer["answer_end"] <= b]
                    after.update(raw_token_boundary_exact=before["token_boundary_exact"],
                        raw_token_start=before["token_start"], raw_token_end_exclusive=before["token_end_exclusive"],
                        whitespace_trim_only_rescue=after["token_boundary_exact"] and not before["token_boundary_exact"],
                        native_answer_edge_whitespace=answer["text"][0].isspace() or answer["text"][-1].isspace(),
                        overlapping_endpoint_offsets=len(first) > 1 or len(last) > 1,
                        canonical_differs_from_first_cover=after["token_boundary_exact"] and bool(first) and bool(last)
                            and (after["token_start"], after["token_end_exclusive"]-1) != (first[0], last[0]))
                    aligned.append(after)
                row[key] = aligned
            row["source_tokens"], row["query_tokens"] = lengths[2*i:2*i+2]
            row["exclusion_reasons"] = (["source_overlength"] if row["source_tokens"] > source_cap else []) + (
                ["query_overlength"] if row["query_tokens"] > query_cap else [])
            if any(not answer["token_boundary_exact"] for answer in row["answers"]):
                row["exclusion_reasons"].append("answer_token_boundary_unaligned")
            row["loss_eligible"] = not row["exclusion_reasons"]


def summarize(splits):
    result = {}
    for split, rows in splits.items():
        eligible = [r for r in rows if r["loss_eligible"]]
        result[split] = {"semantic_valid_rows": len(rows), "eligible_rows": len(eligible),
            "groups": len({r["group_id"] for r in rows}), "eligible_groups": len({r["group_id"] for r in eligible}),
            "eligible_native_labels": dict(Counter("impossible" if r["is_impossible"] else "answerable" for r in eligible)),
            "excluded_rows": len(rows) - len(eligible),
            "overlength_rows": sum(any(x.endswith("overlength") for x in r["exclusion_reasons"]) for r in rows),
            "alignment_excluded_rows": sum("answer_token_boundary_unaligned" in r["exclusion_reasons"] for r in rows),
            "exclusion_reasons": dict(Counter(x for r in rows for x in r["exclusion_reasons"])),
            "interval_alignment": {key: dict(Counter("exact" if a.get("token_boundary_exact", False) else "unaligned"
                for r in rows for a in r[key])) for key in ("answers", "plausible_answers")},
            "endpoint_diagnostics": {key: {flag: sum(a.get(flag, False) for r in rows for a in r[key])
                for flag in ("raw_token_boundary_exact", "whitespace_trim_only_rescue", "native_answer_edge_whitespace",
                             "overlapping_endpoint_offsets", "canonical_differs_from_first_cover")}
                for key in ("answers", "plausible_answers")},
            "native_edge_whitespace_excluded_rows": sum(any(a["native_answer_edge_whitespace"]
                and not a["token_boundary_exact"] for a in r["answers"]) for r in rows),
            "max_source_tokens": max((r["source_tokens"] for r in rows), default=0),
            "max_query_tokens": max((r["query_tokens"] for r in rows), default=0),
            "eligible_answer_intervals": sum(len(r["answers"]) for r in eligible),
            "eligible_plausible_intervals": sum(len(r["plausible_answers"]) for r in eligible)}
    for key in ("group_id", "source_article_index", "normalized_context_sha256"):
        if {r[key] for r in splits["train"]} & {r[key] for r in splits["dev"]}:
            raise ValueError("Cross-split source leakage: " + key)
    if {normalized(r["title"]) for r in splits["train"]} & {normalized(r["title"]) for r in splits["dev"]}:
        raise ValueError("Cross-split normalized title leakage")
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--tokenizer", type=Path, required=True)
    parser.add_argument("--seed", type=int, default=239)
    args = parser.parse_args()
    directory = args.directory
    if (directory / "manifest.json").exists() or any(directory.glob("*.jsonl")):
        raise ValueError("Refuse to overwrite preparation outputs")
    downloads = json.loads((directory / "source-downloads.json").read_text())
    source = directory / "train-v2.0.json"
    if (downloads["revision"] != REVISION or downloads["native_split"] != "train"
            or downloads["files"][source.name]["url"] != SOURCE_URL
            or source.stat().st_size != SOURCE_BYTES or file_sha(source) != SOURCE_SHA256):
        raise ValueError("Only the pinned official TRAIN source is authorized")
    bindings = {str(directory / name): item["sha256"] for name, item in downloads["files"].items()}
    bindings[str(directory / "source-downloads.json")] = file_sha(directory / "source-downloads.json")
    bindings[str(Path(__file__).resolve())] = file_sha(__file__)
    for path, expected in bindings.items():
        if file_sha(path) != expected:
            raise ValueError("Input hash differs: " + path)
    provenance = json.loads((args.tokenizer / "poste_provenance.json").read_text())
    if provenance != {"model_id": "jhu-clsp/ettin-encoder-17m", "revision": ETTIN_REVISION}:
        raise ValueError("Pinned Ettin tokenizer required")
    token_files = {str(p.resolve()): file_sha(p) for p in sorted(args.tokenizer.rglob("*")) if p.is_file()}
    bindings.update(token_files)
    from transformers import AutoTokenizer
    tokenizer = AutoTokenizer.from_pretrained(args.tokenizer, local_files_only=True, trust_remote_code=False, use_fast=True)
    if not tokenizer.is_fast:
        raise ValueError("Official fast tokenizer required")
    splits, rejected, summary = prepare_rows(json.loads(source.read_text()), seed=args.seed)
    outputs = {}

    def write_rows(name, rows):
        path = directory / name
        with path.open("x") as stream:
            for row in rows:
                stream.write(json.dumps(row, ensure_ascii=False, allow_nan=False, separators=(",", ":")) + "\n")
        outputs[name] = {"sha256": file_sha(path), "bytes": path.stat().st_size}

    for split, rows in splits.items():
        tokenize_rows(rows, tokenizer)
        write_rows(split + ".all.jsonl", rows)
        write_rows(split + ".jsonl", (r for r in rows if r["loss_eligible"]))
    write_rows("quarantine.jsonl", rejected)
    write_rows("excluded.jsonl", (r for rows in splits.values() for r in rows if not r["loss_eligible"]))
    write_rows("overlength.jsonl", (r for rows in splits.values() for r in rows
                                  if any(x.endswith("overlength") for x in r["exclusion_reasons"])))
    write_rows("alignment-excluded.jsonl", (r for rows in splits.values() for r in rows
                                           if "answer_token_boundary_unaligned" in r["exclusion_reasons"]))
    counts = summarize(splits)
    eligible = sum(s["eligible_rows"] for s in counts.values())
    overlength = sum(s["overlength_rows"] for s in counts.values())
    excluded = sum(s["excluded_rows"] for s in counts.values())
    alignment = sum(s["alignment_excluded_rows"] for s in counts.values())
    assert summary["native_rows"] == eligible + len(rejected) + excluded
    for path, expected in bindings.items():
        if file_sha(path) != expected:
            raise ValueError("Source/tokenizer changed during preparation: " + path)
    manifest = {"schema_version": 2, "complete": True, "native_split": "train", "source_url": SOURCE_URL,
        "source_revision": REVISION, "source_sha256": file_sha(source), "seed": args.seed,
        "dev_fraction": .05, "grouping": "Article identity OR NFC/casefold/whitespace-normalized title OR normalized paragraph connected components, formed before any filtering. Sorted group hashes shuffled with seed; rounded5% groups held out (at least1 when >1).",
        "summary": summary, "splits": counts, "outputs": outputs, "input_sha256": bindings,
        "accounting": {"attempted_native_rows": summary["native_rows"], "eligible_loss_rows": eligible,
                       "quarantined_rows": len(rejected), "excluded_rows": excluded,
                       "overlength_rows": overlength, "alignment_excluded_rows": alignment,
                       "overlength_and_alignment_rows": overlength + alignment - excluded, "unaccounted_rows": 0},
        "tokenizer": {"provenance": provenance, "files_sha256": token_files, "source_cap": 512, "query_cap": 128,
                      "special_tokens_included": True, "truncation": False,
                      "offsets": "Raw source_token_offsets preserved. source_content_offsets trims ONLY Unicode whitespace at EACH token's edges, without using labels; empty intervals cannot be endpoints. Native answers never trimmed. Exact full overlapping-piece group boundaries against content offsets only; no non-whitespace rounding. token_end_exclusive minus1 is inclusive end. Decode using content offsets and exact original source slice, NEVER historical first-cover byte_to_token alone."},
        "annotation_policy": "Preserve native text/questions/labels. NULL only explicit is_impossible. Plausible answers separate, never positive and their alignment does not gate NULL. Exact interval alternatives deduplicated, raw lists retained. ANY unaligned positive alternative excludes the entire row; unannotated spans never receive exhaustive binary negatives. No OTP purpose/status labels.",
        "license": {"id": "CC-BY-SA-4.0", "source": "https://rajpurkar.github.io/SQuAD-explorer/",
                    "legalcode": "https://creativecommons.org/licenses/by-sa/4.0/legalcode.txt",
                    "evidence": {name: item for name, item in downloads["files"].items() if name != source.name}},
        "adapter_sha256": file_sha(__file__), "runtime": {name: importlib.metadata.version(name) for name in ("transformers", "tokenizers")},
        "model_calls": 0, "official_dev_test_read": False}
    with (directory / "manifest.json").open("x") as stream:
        stream.write(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
    print(json.dumps({"manifest_sha256": file_sha(directory / "manifest.json"), "accounting": manifest["accounting"], "splits": counts}), flush=True)


if __name__ == "__main__":
    main()
