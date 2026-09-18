"""Adapt one individually reviewed public email test snapshot, without training.

The upstream intent labels do not imply OTP absence. The tracked review ledger
binds all 100 separately inspected messages to their input hashes. This adapter
rejects any changed source instead of extending those annotations to new mail.
"""

from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
from pathlib import Path
import re
from typing import Any
import urllib.request

from .schema import Row, semantic_tags, validate_row

DATASET = "b4b4yg4/email-intent"
REVISION = "196351c43c865618995ed8360924b9d8ca87b208"
SOURCE_URL = f"https://huggingface.co/datasets/{DATASET}/resolve/{REVISION}/test.json"
SOURCE_SHA256 = "3ae93943702c52f61e266a76ff5f4b2e02db86dcdc3e92faedc9b298011d818b"
REVIEW_PATH = Path(__file__).resolve().parents[1] / "evidence/public-email-intent-manifest.json"


def _digest(raw: bytes) -> str:
    return hashlib.sha256(raw).hexdigest()


def _reference_spans(text: str, labels: dict[str, Any]) -> list[dict[str, Any]]:
    """Only native exact order/SKU values; this is not exhaustive candidate gold."""
    spans = []
    seen = set()
    for field in ("order_id", "sku"):
        value = labels.get(field)
        if value is None:
            continue
        if not isinstance(value, str) or not value:
            raise ValueError("unexpected native reference label")
        matches = list(re.finditer(r"(?<!\w)" + re.escape(value) + r"(?!\w)", text))
        if not matches:
            raise ValueError("native reference does not occur exactly in its input")
        for match in matches:
            bounds = match.span()
            if bounds in seen:
                continue
            seen.add(bounds)
            spans.append({"start": bounds[0], "end": bounds[1], "text": value,
                          "purpose": "reference", "status": "current", "eligible": False})
    return sorted(spans, key=lambda span: (span["start"], span["end"]))


def adapt_source(raw: bytes, review: dict[str, Any]) -> list[Row]:
    """Validate a fixed source and its complete blind review before applying gold."""
    if _digest(raw) != SOURCE_SHA256 or review.get("source_sha256") != SOURCE_SHA256:
        raise ValueError("source differs from the individually reviewed snapshot")
    if review.get("dataset") != DATASET or review.get("revision") != REVISION:
        raise ValueError("review identifies a different public source")
    native = json.loads(raw)
    items = native.get("data") if isinstance(native, dict) else None
    ledger = review.get("reviewed_rows")
    if not isinstance(items, list) or len(items) != 100 or not isinstance(ledger, list) or len(ledger) != len(items):
        raise ValueError("expected all 100 native test rows and their review decisions")
    rows: list[Row] = []
    for index, (item, decision) in enumerate(zip(items, ledger, strict=True)):
        text = item.get("input")
        labels = item.get("output")
        if not isinstance(text, str) or not text or not isinstance(labels, dict):
            raise ValueError("invalid native test row")
        intent = labels.get("intent")
        if (decision.get("source_index") != index
                or decision.get("input_sha256") != _digest(text.encode("utf-8"))
                or decision.get("native_intent") != intent
                or decision.get("decision") != "no_eligible_code"
                or not decision.get("review_reason")):
            raise ValueError("native row lacks its exact individual review")
        row_id = f"public-email-intent-test-{index:03d}"
        spans = _reference_spans(text, labels)
        row: Row = {
            "id": row_id, "scene_id": row_id,
            "family": "public_email_intent_shared_synthetic_source", "split": "test",
            "variant": "original", "subject": "", "body": text, "html": "", "text": text,
            "spans": spans,
            "tags": ["public_data", "language:en", f"dataset:{DATASET}",
                     "native_split:test", f"native_intent:{intent}", f"source_index:{index}",
                     "annotation:agent_reviewed_no_eligible_code", "input:source_exact_plaintext",
                     "candidate_gold:partial_native_references", *semantic_tags(spans)],
        }
        validate_row(row)
        rows.append(row)
    return rows


def encode_rows(rows: list[Row]) -> bytes:
    return b"".join((json.dumps(row, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n").encode("utf-8") for row in rows)


def build_dataset(source: Path, output: Path, review_path: Path = REVIEW_PATH) -> dict[str, Any]:
    raw = source.read_bytes()
    review = json.loads(review_path.read_text(encoding="utf-8"))
    rows = adapt_source(raw, review)
    encoded = encode_rows(rows)
    if review.get("gold_sha256") is not None and _digest(encoded) != review["gold_sha256"]:
        raise ValueError("adapted gold differs from the frozen annotation artifact")
    output.mkdir(parents=True, exist_ok=True)
    target = output / "test.jsonl"
    if target.exists() and target.read_bytes() != encoded:
        raise ValueError("refusing to overwrite a different adapted test artifact")
    target.write_bytes(encoded)
    manifest = {
        "dataset": DATASET, "revision": REVISION, "source_url": SOURCE_URL,
        "source_sha256": _digest(raw), "gold_sha256": _digest(encoded),
        "review_ledger_sha256": _digest(review_path.read_bytes()),
        "adapter_sha256": _digest(Path(__file__).read_bytes()),
        "rows": len(rows), "eligible_rows": 0,
        "annotated_reference_spans": sum(len(row["spans"]) for row in rows),
        "native_intents": dict(Counter(item["output"]["intent"] for item in json.loads(raw)["data"])),
        "normalization": "source-exact plain text; production normalization excluded",
        "annotation": "all rows individually reviewed by an agent blind to predictions; no independent human adjudication",
        "scope": "supplementary false-positive evaluation, not positive OTP recall or exhaustive candidate extraction",
        "grouping": "one shared synthetic source; intent categories are not independent template groups",
    }
    (output / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return manifest


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--download", action="store_true", help="fetch the fixed public test snapshot if source does not exist")
    args = parser.parse_args()
    if args.download and not args.source.exists():
        raw = urllib.request.urlopen(SOURCE_URL, timeout=30).read()
        if _digest(raw) != SOURCE_SHA256:
            raise ValueError("download checksum differs from the reviewed snapshot")
        args.source.parent.mkdir(parents=True, exist_ok=True)
        args.source.write_bytes(raw)
    print(json.dumps(build_dataset(args.source, args.output), sort_keys=True))


if __name__ == "__main__":
    main()
