"""Training-only V11 occurrence/event selection and one-encoding source cache.

Gold nodes are auxiliary supervision, never inputs to the actual proposal path.
Selections and caches are immutable; this module does not train or evaluate.
"""

from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
from pathlib import Path
import random

from .experiment import sha256
from .schema import ELIGIBLE_PURPOSES, PURPOSES, STATUSES, validate_row


PARENT_SHA = "de5e0b22c7a8234aab1458aa42844d7f68e84b5186e5b29cc44e700f8c444e7a"
STRATA = {"old_first": 16, "current_first": 16, "both_current": 16,
          "both_old": 16, "repeated_current": 8, "repeated_old": 8}
BIO_NAMES = ("O", "B_issuance", "I_issuance", "B_event", "I_event")
SOURCE_FILES = ("binding_graph_data.py", "inference.py", "model.py", "pretrained.py",
                "tokenization.py", "source_alignment.py", "decoding.py", "tags.py",
                "schema.py", "experiment.py")


def digest_json(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True, ensure_ascii=False,
                                    separators=(",", ":"), allow_nan=False).encode()).hexdigest()


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_FILES}


def exact_span(text, span):
    start, end = span["start"], span["end"]
    if (type(start) is not int or type(end) is not int or
            not 0 <= start < end <= len(text) or text[start:end] != span["text"]):
        raise ValueError("Non-exact Unicode source span")
    return {"start": start, "end": end, "text": span["text"]}


def stratum(row):
    spans = sorted(row["spans"], key=lambda span: span["start"])
    if len(spans) != 2 or any(s["purpose"] not in ELIGIBLE_PURPOSES for s in spans):
        return None
    states = tuple(s["status"] for s in spans)
    if spans[0]["text"] == spans[1]["text"]:
        return {("current", "current"): "repeated_current",
                ("old", "old"): "repeated_old"}.get(states)
    return {("old", "current"): "old_first", ("current", "old"): "current_first",
            ("current", "current"): "both_current", ("old", "old"): "both_old"}.get(states)


def graph_record(row, sidecar):
    """Interpret only complete controlled V3 support[0]/decision annotations."""
    validate_row(row)
    if (row["split"] != "train" or sidecar.get("id") != row["id"] or
            sidecar.get("pair_id") != row["scene_id"] or
            sidecar.get("intervention") != row["variant"] or
            sidecar.get("candidate_annotations_complete") is not True):
        raise ValueError("Expected complete, identity-matched controlled training annotations")
    keys, evidence = sidecar["candidate_keys"], sidecar["evidence"]
    if len(keys) != len(row["spans"]) or len(evidence) != len(keys) or len(set(keys)) != len(keys):
        raise ValueError("Candidate occurrence keys must be complete and unique")
    issuance, events, assignments, links, candidates = {}, {}, [], [], []
    for candidate, item, key in zip(row["spans"], evidence, keys, strict=True):
        code = exact_span(row["text"], candidate)
        if exact_span(row["text"], item) != code:
            raise ValueError("Evidence occurrence differs from its candidate")
        if not item["support"]:
            raise ValueError("Missing issuance support[0]")
        issue = exact_span(row["text"], item["support"][0])
        if not issue["start"] <= code["start"] < code["end"] <= issue["end"]:
            raise ValueError("Candidate is outside its issuance clause")
        notes = [(slot, note) for slot, notes in
                 (("support", item["support"][1:]), ("contradiction", item["contradiction"]),
                  ("uncertainty", item["uncertainty"])) for note in notes]
        if len(notes) != 1:
            raise ValueError("Each occurrence requires exactly one later decision note")
        slot, note = notes[0]
        event = exact_span(row["text"], note)
        expected_slot = ("support" if candidate["status"] == "current" else
                         "uncertainty" if candidate["status"] == "unresolved" else "contradiction")
        if slot != expected_slot or event["start"] < issue["end"]:
            raise ValueError("Decision slot/status or later-source ordering conflicts")
        issue.update(kind="issuance", purpose=candidate["purpose"])
        event.update(kind="event", status=candidate["status"])
        issue_key, event_key = (issue["start"], issue["end"]), (event["start"], event["end"])
        for mapping, interval, node in ((issuance, issue_key, issue), (events, event_key, event)):
            if interval in mapping and mapping[interval] != node:
                raise ValueError("Shared source interval has conflicting typed targets")
            mapping[interval] = node
        assignments.append(issue_key)
        links.append((event_key, issue_key))
        candidates.append({**candidate, "key": key})
    issue_keys, event_keys = sorted(issuance), sorted(events)
    nodes = [issuance[k] for k in issue_keys] + [events[k] for k in event_keys]
    ordered = sorted(nodes, key=lambda node: (node["start"], node["end"]))
    if any(left["end"] > right["start"] for left, right in zip(ordered, ordered[1:])):
        raise ValueError("Distinct overlapping anchors cannot be represented by BIO5")
    targets = [[0] * (len(issue_keys) + 1) for _ in event_keys]
    for event, issue in links:
        targets[event_keys.index(event)][issue_keys.index(issue)] = 1
    for target in targets:
        target[-1] = int(not any(target[:-1]))
    return {"id": row["id"], "scene_id": row["scene_id"], "family": row["family"],
            "variant": row["variant"], "split": "train", "stratum": stratum(row),
            "text": row["text"], "tags": row["tags"],
            "source_sha256": hashlib.sha256(row["text"].encode()).hexdigest(),
            "row_sha256": digest_json(row), "sidecar_sha256": digest_json(sidecar),
            "candidates": candidates, "nodes": nodes, "issuance_count": len(issue_keys),
            "candidate_issuance": [issue_keys.index(k) for k in assignments],
            "event_targets": targets, "candidate_annotations_complete": True}


def select_rows(rows, sidecars, seed=17):
    """One fixed ordered RNG stream over sorted IDs; no replacement on errors."""
    if seed != 17:
        raise ValueError("V11 fixes the source-selection seed at17")
    if len(rows) != len(sidecars) or [r["id"] for r in rows] != [s["id"] for s in sidecars]:
        raise ValueError("Source and sidecar IDs must join exactly in original order")
    if len({r["id"] for r in rows}) != len(rows):
        raise ValueError("Duplicate source IDs")
    pools = {name: [] for name in STRATA}
    by_id = {}
    for row, side in zip(rows, sidecars, strict=True):
        validate_row(row)
        if row["split"] != "train":
            raise ValueError("No held-out data may enter this pilot")
        by_id[row["id"]] = row, side
        group = stratum(row)
        if group is not None:
            pools[group].append(row["id"])
    rng, records = random.Random(seed), []
    for name, count in STRATA.items():
        if len(pools[name]) < count:
            raise ValueError(f"Insufficient source stratum {name}")
        for row_id in rng.sample(sorted(pools[name]), count):
            records.append(graph_record(*by_id[row_id]))
    scene_counts = Counter(r["scene_id"] for r in records)
    manifest = {"seed": seed, "rows": len(records), "ids": [r["id"] for r in records],
                "records_sha256": digest_json(records), "pool_counts": {k: len(v) for k, v in pools.items()},
                "strata": dict(Counter(r["stratum"] for r in records)),
                "unique_scenes": len(scene_counts),
                "scene_multiplicity": {str(k): v for k, v in Counter(scene_counts.values()).items()},
                "families": dict(Counter(r["family"] for r in records)),
                "variants": dict(Counter(r["variant"] for r in records)),
                "source_hashes_by_id": {r["id"]: r["source_sha256"] for r in records},
                "correlation_disclosure": "Rows can share one latent scene through the four existing views;80 rows are not80 independent scenes.",
                "none_positive_targets": sum(row[-1] for r in records for row in r["event_targets"]),
                "model_calls": 0}
    return records, manifest


def token_targets(text, nodes, token_bounds, token_mask):
    """Preserve raw offsets; flag boundary spill, reject conflicts/coverage holes."""
    if len(token_bounds) != len(token_mask):
        raise ValueError("Token bounds/mask axes differ")
    if any(not 0 <= start <= end <= len(text) for start, end in token_bounds):
        raise ValueError("Tokenizer returned invalid Unicode offsets")
    active = [bool(mask) and 0 <= start < end <= len(text)
              for (start, end), mask in zip(token_bounds, token_mask, strict=True)]
    targets = [0 if enabled else -100 for enabled in active]
    exact, node_tokens = [], []
    for node in nodes:
        indices = [i for i, ((start, end), enabled) in enumerate(zip(token_bounds, active, strict=True))
                   if enabled and start < node["end"] and end > node["start"]]
        if not indices or any(targets[i] != 0 for i in indices):
            raise ValueError("Anchor missing token coverage or conflicting BIO token assignments")
        covered = set()
        for i in indices:
            start, end = token_bounds[i]
            covered.update(range(max(start, node["start"]), min(end, node["end"])))
        if len(covered) != node["end"] - node["start"]:
            raise ValueError("Anchor has a source coverage hole")
        begin = 1 if node["kind"] == "issuance" else 3
        for offset, i in enumerate(indices):
            targets[i] = begin if offset == 0 else begin + 1
        exact.append(min(token_bounds[i][0] for i in indices) == node["start"] and
                     max(token_bounds[i][1] for i in indices) == node["end"])
        node_tokens.append(indices)
    return {"bio_targets": targets, "token_mask": active, "node_token_indices": node_tokens,
            "anchor_exact_token_boundaries": exact}


def _classify(model, features, source, spans, device):
    import torch
    starts = torch.zeros((1, max(1, len(spans))), dtype=torch.long, device=device)
    ends, mask = torch.ones_like(starts), torch.zeros_like(starts, dtype=torch.bool)
    for index, span in enumerate(spans):
        starts[0, index], ends[0, index] = source.byte_span(span["start"], span["end"])
        mask[0, index] = True
    logits = model.classify(features, starts, ends, mask)
    return {name: value[0, :len(spans)].detach().float().cpu() for name, value in logits.items()}


def build_cache(model, tokenizer, records, device="cpu"):
    """Encode each entire source ONCE; source-only proposals never consult gold."""
    import torch
    from .decoding import decode_spans
    if not records or any(r["split"] != "train" for r in records):
        raise ValueError("Cache requires nonempty training-only selection")
    model.eval()
    cached = []
    with torch.no_grad():
        for record in records:
            text = record["text"]
            if hashlib.sha256(text.encode()).hexdigest() != record["source_sha256"]:
                raise ValueError("Selected source text changed")
            batch = tokenizer.encode_batch([text], device=device)
            count = int(batch["attention_mask"][0].sum())
            if count > 1024 or batch["input_ids"].shape[1] > 1024:
                raise ValueError("Full source exceeds1024; no truncation or cropped labels")
            source = batch["metadata"][0]
            if source.text != text or int(batch["byte_mask"].sum()) != len(text.encode()):
                raise ValueError("Incomplete source encoding")
            raw = tokenizer.tokenizer(text, add_special_tokens=True, truncation=False,
                                      padding=False, return_offsets_mapping=True)
            if raw["input_ids"] != batch["input_ids"][0, :count].tolist():
                raise ValueError("Official tokenizer offset IDs differ from encoder inputs")
            bounds = [list(pair) for pair in raw["offset_mapping"]]
            aligned = token_targets(text, record["nodes"], bounds, [True] * count)
            features = model.encode(batch)
            if features.semantic_features.shape != (1, count, 256):
                raise ValueError("Expected complete raw256 semantic states")
            decoded = decode_spans(features.boundary_logits, [source], batch["byte_mask"])[0]
            proposals = [{"start": p.start, "end": p.end, "text": p.text,
                          "boundary_confidence": p.confidence, "is_proposal": True} for p in decoded]
            actual = _classify(model, features, source, proposals, device)
            gold = _classify(model, features, source, record["candidates"], device)
            for stream, logits in ((proposals, actual), (record["candidates"], gold)):
                for span in stream:
                    exact_span(text, span)
                if any(not bool(torch.isfinite(value).all()) for value in logits.values()):
                    raise ValueError("Nonfinite original candidate logits")
            for i, proposal in enumerate(proposals):
                proposal.update({name: values[i].tolist() for name, values in actual.items()})
                proposal["start_byte"], proposal["end_byte"] = source.byte_span(proposal["start"], proposal["end"])
            gold_candidates = []
            for i, candidate in enumerate(record["candidates"]):
                match = next((p for p in proposals if (p["start"], p["end"]) ==
                              (candidate["start"], candidate["end"])), None)
                gold_candidates.append({**candidate, **{name: values[i].tolist() for name, values in gold.items()},
                                        "boundary_confidence": None if match is None else match["boundary_confidence"],
                                        "is_proposal": match is not None,
                                        "start_byte": source.char_to_byte[candidate["start"]],
                                        "end_byte": source.char_to_byte[candidate["end"]]})
            memory = features.semantic_features[0].detach().float().cpu()
            if not bool(torch.isfinite(memory).all()):
                raise ValueError("Nonfinite semantic states")
            cached.append({**record, **aligned, "memory_features": memory,
                           "token_bounds": torch.tensor(bounds, dtype=torch.long),
                           "token_mask": torch.tensor(aligned["token_mask"], dtype=torch.bool),
                           "bio_targets": torch.tensor(aligned["bio_targets"], dtype=torch.long),
                           "input_ids": batch["input_ids"][0].detach().cpu(),
                           "byte_to_token": batch["byte_to_token"][0, :len(source.utf8_bytes)].detach().cpu(),
                           "char_to_byte": list(source.char_to_byte), "gold_candidates": gold_candidates,
                           "proposals": proposals, "full_source_tokens": count, "encoder_calls": 1,
                           "classify_calls": 2})
    return cached


def _exclusive_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("x") as handle:
        json.dump(value, handle, ensure_ascii=False, sort_keys=True, indent=2, allow_nan=False)
        handle.write("\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, default=Path("artifacts/evidence-v3-canary-v2/train.jsonl"))
    parser.add_argument("--sidecar", type=Path, default=Path("artifacts/evidence-v3-canary-v2/train.evidence.jsonl"))
    parser.add_argument("--parent", type=Path, default=Path("runs/joint-context-v10-seed17/extra_common"))
    parser.add_argument("--selection-output", type=Path, required=True)
    parser.add_argument("--cache-output", type=Path)
    parser.add_argument("--protocol", type=Path)
    parser.add_argument("--protocol-sha256")
    parser.add_argument("--device", default="cpu")
    args = parser.parse_args()
    inputs = {str(path): sha256(path) for path in (args.data, args.sidecar, args.parent / "best.pt")}
    if inputs[str(args.parent / "best.pt")] != PARENT_SHA:
        raise ValueError("V11 frozen parent checkpoint differs")
    for path in sorted((args.parent / "tokenizer").rglob("*")):
        if path.is_file():
            inputs[str(path)] = sha256(path)
    sources = source_hashes()
    rows, sides = ([json.loads(line) for line in path.read_text().splitlines() if line.strip()]
                   for path in (args.data, args.sidecar))
    if len(rows) != 4000 or len({r["scene_id"] for r in rows}) != 1000:
        raise ValueError("Expected the frozen controlled4000-row/1000-scene training corpus")
    records, manifest = select_rows(rows, sides)
    manifest.update(inputs=inputs, parent_sha256=PARENT_SHA)
    if args.selection_output.exists():
        if json.loads(args.selection_output.read_text()) != manifest:
            raise ValueError("Frozen source selection changed")
    else:
        _exclusive_json(args.selection_output, manifest)
    if args.cache_output:
        if args.cache_output.exists() or not args.protocol or not args.protocol_sha256:
            raise ValueError("New cache requires a separately registered, hash-bound protocol")
        if sha256(args.protocol) != args.protocol_sha256:
            raise ValueError("Protocol digest differs")
        protocol = json.loads(args.protocol.read_text())
        data = protocol["data"]
        if (protocol["parent"]["sha256"] != PARENT_SHA or
                data["selection_sha256"] != sha256(args.selection_output) or
                data["source_sha256"] != sha256(args.data) or
                data["sidecar_sha256"] != sha256(args.sidecar) or
                data["rows"] != len(records) or data["strata"] != manifest["strata"]):
            raise ValueError("Cache source selection differs from registered protocol")
        inputs = {**inputs, str(args.protocol): args.protocol_sha256,
                  str(args.selection_output): sha256(args.selection_output)}
        import os
        import torch
        from .inference import load_checkpoint
        os.environ["POSTE_OTP_DECODER"] = "python"
        torch.set_num_threads(1)
        torch.set_float32_matmul_precision("highest")
        torch.backends.cuda.matmul.allow_tf32 = False
        torch.backends.cudnn.allow_tf32 = False
        model, tokenizer, checkpoint = load_checkpoint(args.parent, args.device)
        for key, value in model.state_dict().items():
            if not torch.equal(value.detach().cpu(), checkpoint["model_state"][key]):
                raise ValueError("Loaded model differs from frozen parent")
        cached = build_cache(model, tokenizer, records, args.device)
        if any(not torch.equal(value.detach().cpu(), checkpoint["model_state"][key])
               for key, value in model.state_dict().items()):
            raise ValueError("Parent weights changed during extraction")
        if source_hashes() != sources or any(sha256(path) != digest for path, digest in inputs.items()):
            raise ValueError("Source/input closure changed during extraction")
        payload = {"records": cached, "selection_sha256": sha256(args.selection_output),
                   "protocol_sha256": args.protocol_sha256, "parent_sha256": PARENT_SHA,
                   "input_sha256": inputs, "source_sha256": sources,
                   "encoder_calls": len(cached), "classify_calls": 2 * len(cached),
                   "gold_and_actual_streams_separate": True, "training_performed": False,
                   "device": args.device, "dtype": "float32", "decoder": "python",
                   "torch_version": str(torch.__version__)}
        args.cache_output.parent.mkdir(parents=True, exist_ok=True)
        with args.cache_output.open("xb") as handle:
            torch.save(payload, handle)
    if source_hashes() != sources or any(sha256(path) != digest for path, digest in inputs.items()):
        raise ValueError("Source/input changed during preparation")
    print(json.dumps({"selection": str(args.selection_output), "sha256": sha256(args.selection_output),
                      "rows": manifest["rows"], "unique_scenes": manifest["unique_scenes"],
                      "strata": manifest["strata"], "cache_written": bool(args.cache_output)}))


if __name__ == "__main__":
    main()
