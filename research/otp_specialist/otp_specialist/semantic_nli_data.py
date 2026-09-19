"""Prepare only the pinned native MNLI TRAIN split; no model execution.

Text is never normalized for learning. NFC/casefold/whitespace normalization
is used only for duplicate detection and connected-component grouping.
"""
from __future__ import annotations

import argparse
from collections import Counter, defaultdict
import hashlib
import importlib.metadata
import json
from pathlib import Path
import unicodedata

REVISION = "da70db2af9d09693783c3320c4249840212ee221"
SOURCE_SHA256 = "1c1de03640b168e410aabfca19e7cc2f3dfcd7f0e126e935674e56fb102c4529"
SOURCE_BYTES = 213961663
ETTIN_REVISION = "987607455c61e7a5bbc85f7758e0512ea6d0ae4c"
LABELS = {0: "entailment", 1: "neutral", 2: "contradiction"}
COLUMNS = ("premise", "hypothesis", "label", "genre", "pairID", "promptID")


def digest(value: str) -> str:
    return hashlib.sha256(value.encode("utf-8")).hexdigest()


def file_sha(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as stream:
        while chunk := stream.read(1 << 20):
            h.update(chunk)
    return h.hexdigest()


def normalized(text: str) -> str:
    return " ".join(unicodedata.normalize("NFC", text).casefold().split())


def prepare_rows(native_rows, *, seed=239, dev_fraction=.05):
    """Quarantine conflicts; split entire premise/prompt connected components.

    Union precedes label filtering and deduplication so discarded duplicates or
    invalid-label rows cannot silently break a premise/prompt bridge.
    """
    if not 0 < dev_fraction < 1:
        raise ValueError("Diagnostic fraction must be strictly between zero and one")
    rows, rejected, parents, owners = [], [], [], {}

    def find(i):
        while parents[i] != i:
            parents[i] = parents[parents[i]]
            i = parents[i]
        return i

    def union(a, b):
        a, b = find(a), find(b)
        if a != b:
            parents[max(a, b)] = min(a, b)

    count = 0
    for source_index, raw in enumerate(native_rows):
        count += 1
        identifier = f"mnli-train-{source_index:06d}"
        if (any(not isinstance(raw.get(k), str) for k in ("premise", "hypothesis", "genre", "pairID"))
                or type(raw.get("promptID")) not in (str, int)):
            rejected.append({"id": identifier, "source_row_index": source_index, "reason": "invalid_native_field_type"})
            continue
        premise, hypothesis = raw["premise"], raw["hypothesis"]
        np, nh = normalized(premise), normalized(hypothesis)
        if not np or not nh:
            rejected.append({"id": identifier, "source_row_index": source_index, "reason": "empty_source"})
            continue
        i = len(rows)
        parents.append(i)
        row = {"id": identifier, "premise": premise, "hypothesis": hypothesis,
               "label": raw["label"], "genre": raw["genre"],
               "source_pair_id": raw["pairID"], "source_prompt_id": raw["promptID"],
               "source_row_index": source_index, "native_split": "train",
               "premise_sha256": digest(premise), "hypothesis_sha256": digest(hypothesis),
               "normalized_premise_sha256": digest(np),
               "normalized_hypothesis_sha256": digest(nh), "source_sha256": SOURCE_SHA256}
        rows.append(row)
        keys = [("premise", row["normalized_premise_sha256"])]
        if type(raw["promptID"]) is int or raw["promptID"].strip():
            keys.append(("prompt", json.dumps(raw["promptID"], ensure_ascii=False)))
        for key in keys:
            if key in owners:
                union(i, owners[key])
            else:
                owners[key] = i

    components = defaultdict(list)
    for key, i in owners.items():
        components[find(i)].append(key)
    group_ids = {i: digest(json.dumps(sorted(keys), ensure_ascii=False, separators=(",", ":")))
                 for i, keys in components.items()}
    pairs, pair_ids = defaultdict(list), defaultdict(list)
    for i, row in enumerate(rows):
        pairs[(row["normalized_premise_sha256"], row["normalized_hypothesis_sha256"])].append(i)
        if row["source_pair_id"]:
            pair_ids[row["source_pair_id"]].append(i)
    reasons = {}
    for i, row in enumerate(rows):
        if type(row["label"]) is not int or row["label"] not in LABELS:
            reasons[i] = "invalid_native_label"
    conflict_groups = duplicate_groups = 0
    for indices in pairs.values():
        valid = [i for i in indices if i not in reasons]
        if len({rows[i]["label"] for i in valid}) > 1:
            conflict_groups += 1
            reasons.update((i, "conflicting_pair_labels") for i in valid)
        elif len(valid) > 1:
            duplicate_groups += 1
            reasons.update((i, "duplicate_pair") for i in valid[1:])
    for indices in pair_ids.values():
        signatures = {(rows[i]["normalized_premise_sha256"], rows[i]["normalized_hypothesis_sha256"])
                      for i in indices}
        if len(signatures) > 1:
            reasons.update((i, "conflicting_pair_id") for i in indices)
    splits = {"train": [], "dev": []}
    for i, row in enumerate(rows):
        group = group_ids[find(i)]
        row["group_id"] = group
        if i in reasons:
            rejected.append({**{k: row[k] for k in ("id", "source_row_index", "source_pair_id", "source_prompt_id", "label", "group_id")},
                             "reason": reasons[i]})
            continue
        dev = int(digest(f"{seed}:{group}"), 16) < int(dev_fraction * 2**256)
        row["split"] = "dev" if dev else "train"
        splits[row["split"]].append(row)
    assert sum(map(len, splits.values())) + len(rejected) == count
    summary = {"native_rows": count, "retained_rows": sum(map(len, splits.values())),
               "quarantined_rows": len(rejected), "quarantine_reasons": dict(Counter(r["reason"] for r in rejected)),
               "conflicting_pair_groups": conflict_groups, "duplicate_pair_groups": duplicate_groups,
               "structurally_valid_connected_components": len(group_ids)}
    return splits, sorted(rejected, key=lambda r: r["source_row_index"]), summary


def add_token_lengths(rows, tokenizer, *, cap=512, batch_size=1024):
    """Count original complete sentences including official special tokens."""
    if cap < 2 or batch_size < 1:
        raise ValueError("Invalid token-count configuration")
    for offset in range(0, len(rows), batch_size):
        batch = rows[offset:offset + batch_size]
        texts = [r[k] for r in batch for k in ("premise", "hypothesis")]
        encoded = tokenizer(texts, add_special_tokens=True, padding=False, truncation=False,
                            return_attention_mask=False, return_token_type_ids=False)
        lengths = [len(ids) for ids in encoded["input_ids"]]
        if len(lengths) != 2 * len(batch):
            raise ValueError("Tokenizer changed the number of sentences")
        for i, row in enumerate(batch):
            row["premise_tokens"], row["hypothesis_tokens"] = lengths[2*i:2*i+2]
            row["eligible_512"] = max(lengths[2*i:2*i+2]) <= cap


def summarize(splits):
    result = {}
    for split, rows in splits.items():
        eligible = [r for r in rows if r["eligible_512"]]
        result[split] = {"rows": len(rows), "groups": len({r["group_id"] for r in rows}),
                         "labels": dict(Counter(r["label"] for r in rows)),
                         "genres": dict(Counter(r["genre"] for r in rows)),
                         "eligible_512_rows": len(eligible),
                         "eligible_512_groups": len({r["group_id"] for r in eligible}),
                         "eligible_labels": dict(Counter(r["label"] for r in eligible)),
                         "overlength_rows": len(rows)-len(eligible),
                         "max_premise_tokens": max((r["premise_tokens"] for r in rows), default=0),
                         "max_hypothesis_tokens": max((r["hypothesis_tokens"] for r in rows), default=0)}
    for field in ("group_id", "normalized_premise_sha256", "source_prompt_id"):
        shared = ({r[field] for r in splits["train"] if r[field] not in ("", None)} &
                  {r[field] for r in splits["dev"] if r[field] not in ("", None)})
        if shared:
            raise ValueError(f"Cross-split component leakage: {field}")
    shared_h = ({r["normalized_hypothesis_sha256"] for r in splits["train"]} &
                {r["normalized_hypothesis_sha256"] for r in splits["dev"]})
    result["cross_split_normalized_hypotheses"] = {"distinct": len(shared_h),
        **{split + "_rows": sum(r["normalized_hypothesis_sha256"] in shared_h for r in rows)
           for split, rows in splits.items()},
        "policy": "Counted, not component-linked; diagnostic is premise/prompt-held, not hypothesis-disjoint."}
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--tokenizer", type=Path, required=True)
    parser.add_argument("--seed", type=int, default=239)
    args = parser.parse_args()
    if args.source.stat().st_size != SOURCE_BYTES or file_sha(args.source) != SOURCE_SHA256:
        raise ValueError("Only the pinned official native TRAIN parquet is authorized")
    import pyarrow.parquet as pq
    from transformers import AutoTokenizer
    provenance = json.loads((args.tokenizer / "poste_provenance.json").read_text())
    if provenance != {"model_id": "jhu-clsp/ettin-encoder-17m", "revision": ETTIN_REVISION}:
        raise ValueError("Wrong pinned Ettin tokenizer")
    token_files = {str(p.resolve()): file_sha(p) for p in sorted(args.tokenizer.rglob("*")) if p.is_file()}
    tokenizer = AutoTokenizer.from_pretrained(args.tokenizer, local_files_only=True,
                                            trust_remote_code=False, use_fast=True)
    if not tokenizer.is_fast:
        raise ValueError("Official fast tokenizer required")
    parquet = pq.ParquetFile(args.source)
    documents = {name: {"path": str((args.source.parent / name).resolve()),
                        "sha256": file_sha(args.source.parent / name)}
                 for name in ("README.md", "author-page.html", "paper.pdf", "source-downloads.json")
                 if (args.source.parent / name).is_file()}
    def native_rows():
        for batch in parquet.iter_batches(batch_size=4096, columns=list(COLUMNS)):
            yield from batch.to_pylist()
    splits, quarantine, summary = prepare_rows(native_rows(), seed=args.seed)
    print(json.dumps(summary), flush=True)
    args.output.mkdir(parents=True, exist_ok=True)
    outputs = {}
    def write_rows(name, rows):
        path = args.output / name
        with path.open("x") as stream:
            for row in rows:
                stream.write(json.dumps(row, ensure_ascii=False, separators=(",", ":")) + "\n")
        outputs[name] = {"sha256": file_sha(path), "bytes": path.stat().st_size}
    for split, rows in splits.items():
        add_token_lengths(rows, tokenizer)
        write_rows(split + ".jsonl", rows)
        write_rows(split + ".eligible.jsonl", (r for r in rows if r["eligible_512"]))
        print(json.dumps({"split": split, "rows": len(rows), "eligible": sum(r["eligible_512"] for r in rows)}), flush=True)
    write_rows("quarantine.jsonl", quarantine)
    assert file_sha(args.source) == SOURCE_SHA256
    assert all(file_sha(Path(p)) == sha for p, sha in token_files.items())
    manifest = {"complete": True, "source_repository": "nyu-mll/multi_nli", "source_revision": REVISION,
        "native_split": "train", "source_path": str(args.source.resolve()), "source_sha256": SOURCE_SHA256,
        "source_bytes": SOURCE_BYTES, "labels": LABELS, "seed": args.seed, "requested_dev_component_fraction": .05,
        "source_documentation": documents,
        "grouping": "Connected components sharing NFC+casefold+whitespace-normalized premise OR identical nonempty promptID; union before dedup/filter. Whole-component seeded hash split, not exact row fraction.",
        "text_policy": "Native premise/hypothesis strings preserved byte-exact in UTF-8. Normalization for grouping/dedup only.",
        "duplicate_policy": "Normalized pair duplicates retain first native occurrence; all label-conflicting pairs and conflicting source pairIDs quarantined; no labels repaired.",
        "cap_policy": "Count full premise and hypothesis separately with special tokens; *.eligible.jsonl retains only both<=512; no truncation. Full rows and raw source retained.",
        "summary": summary, "splits": summarize(splits), "outputs": outputs,
        "tokenizer": {"provenance": provenance, "files_sha256": token_files},
        "adapter_sha256": file_sha(Path(__file__)),
        "runtime": {name: importlib.metadata.version(name) for name in ("pyarrow", "transformers", "tokenizers")},
        "model_calls": 0, "official_dev_test_read": False,
        "license": {"card": f"https://huggingface.co/datasets/nyu-mll/multi_nli/raw/{REVISION}/README.md",
                    "author_page": "https://cims.nyu.edu/~sbowman/multinli/",
                    "paper": "https://aclanthology.org/N18-1101.pdf",
                    "scope": "Majority OANC permissive; Seven Swords CC BY-SA3.0; Living History/Password Incorrect CC BY3.0; other fiction public domain in US (may differ elsewhere). Card also lists MIT; not a blanket corpus license."}}
    path = args.output / "manifest.json"
    with path.open("x") as stream:
        stream.write(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
    print(json.dumps({"manifest_sha256": file_sha(path), "splits": manifest["splits"]}), flush=True)


if __name__ == "__main__":
    main()
