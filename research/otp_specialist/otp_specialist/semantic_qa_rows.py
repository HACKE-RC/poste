"""Load frozen QA rows without retaining repeated source arrays per question.

This only changes in-memory ownership. Every selected row remains value-equal
to its JSON source, including every annotation and provenance field. Identical
contexts share the five exactly equal source arrays; question/answer fields
never share by this operation. Callers must treat loaded rows as read-only and
verify the full input file hash before and after use. No model/tokenizer calls.
"""
from __future__ import annotations

import json
from pathlib import Path


SOURCE_FIELDS = ("source_input_ids", "source_token_offsets", "source_special_tokens_mask",
                 "source_content_offsets", "source_endpoint_mask")


def load_scheduled_rows(path, batches):
    scheduled = [key for batch in batches for key in batch["ids"]]
    if not scheduled or any(type(key) is not str or not key for key in scheduled):
        raise ValueError("Require nonempty exact scheduled string IDs")
    needed = set(scheduled)
    rows, seen, contexts = {}, set(), {}
    reused = 0
    with Path(path).open() as stream:
        for line in stream:
            if not line.strip():
                raise ValueError("Blank row in frozen native QA JSONL")
            row = json.loads(line)
            key = row["id"]
            if type(key) is not str or not key or key in seen:
                raise ValueError("Invalid/duplicate native QA row ID")
            seen.add(key)
            if key not in needed:
                continue
            context = row["context"]
            if type(context) is not str:
                raise ValueError("Exact source text must be a string")
            values = tuple(row[field] for field in SOURCE_FIELDS)
            if any(not isinstance(v, list) for v in values):
                raise ValueError("Native source fields must retain original JSON arrays")
            previous = contexts.get(context)
            if previous is None:
                contexts[context] = context, values
            else:
                original_context, canonical = previous
                if values != canonical:
                    raise ValueError("Same exact context has differing source token arrays")
                row["context"] = original_context
                for field, value in zip(SOURCE_FIELDS, canonical, strict=True):
                    row[field] = value
                reused += 1
            rows[key] = row
    if set(rows) != needed:
        raise ValueError(f"Missing scheduled QA rows: {len(needed - set(rows))}")
    return rows, {"rows_read":len(seen), "scheduled_exposures":len(scheduled), "selected_rows":len(rows),
                  "unique_exact_contexts":len(contexts), "source_bundles_reused":reused,
                  "interned_fields":list(SOURCE_FIELDS), "model_calls":0,
                  "semantics":"Exact value-preserving in-memory source sharing; no tokenization, filtering of scheduled rows, or annotation changes"}
