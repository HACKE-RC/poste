"""Registered CUDA graph evaluation on previously viewed natural development.

Gold annotations are partial: only existing action labels and explicitly
annotated occurrences are scored. No graph targets, inferred negatives, gold
nodes, aliases, or fallback classifier enter a forward or decoder.
"""
from __future__ import annotations

import argparse
import ast
from collections import Counter
from copy import deepcopy
import hashlib
import importlib.metadata
import json
from pathlib import Path
import shutil
import time

from .evaluation import PURPOSES, STATUSES, _span_error, evaluate_predictions


PROJECT = Path(__file__).resolve().parents[1]
MAX_TOKENS = 2048
THRESHOLD = 0.5
WORK_LIMIT = 1_000_000
READOUTS = {
    "direct": ("full", "direct"),
    "widest_path_max_min": ("full", "composed"),
    "independent_blocks_direct": ("block", "direct"),
    "independent_blocks_widest_path_max_min": ("block", "composed"),
}
LIMITATION = (
    "Previously viewed development, not a release or independent generalization test. "
    "Partial candidate annotations support the existing action score and annotated-"
    "occurrence diagnostics only. Unannotated proposals are not fabricated negatives; "
    "no complete candidate precision, graph accuracy, or gold-node oracle is reported."
)


def sha256(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def write_json(path, value):
    Path(path).write_text(json.dumps(value, ensure_ascii=False, indent=2, allow_nan=False) + "\n")


def read_rows(path):
    rows = [json.loads(line) for line in Path(path).read_text().splitlines() if line.strip()]
    # Reuse the action evaluator's strict gold validation without model calls.
    evaluate_predictions(rows, [], threshold=THRESHOLD)
    if not rows:
        raise ValueError("An empty evaluation is not permitted")
    return rows


def select_readout(saved, override=None):
    selected = saved.get("readout")
    if selected is not None and override is not None and selected != override:
        raise ValueError("Readout override contradicts checkpoint metadata")
    selected = selected if selected is not None else override
    if selected not in READOUTS:
        raise ValueError("Unknown/missing readout; historical initial checkpoints require a registered override")
    return selected


def source_files():
    """Static local imported-source closure, including selected model/decoders."""
    root = Path(__file__).parent
    pending = [Path(__file__).stem, "joint_graph_model", "joint_graph_decode",
               "composed_binding_decode", "block_context", "__init__"]
    found = {}
    while pending:
        name = pending.pop()
        if name in found:
            continue
        path = root / f"{name}.py"
        found[name] = path
        for node in ast.walk(ast.parse(path.read_text())):
            if isinstance(node, ast.ImportFrom) and node.level == 1:
                modules = [node.module.split(".")[0]] if node.module else [a.name for a in node.names]
                pending.extend(m for m in modules if (root / f"{m}.py").is_file())
    return {str(p.resolve()): sha256(p) for p in sorted(found.values())}


def verify_files(files):
    changed = [path for path, digest in files.items() if not Path(path).is_file() or sha256(path) != digest]
    if changed:
        raise ValueError(f"Frozen files changed: {changed}")


def validate_provenance(run, checkpoint, tokenizer, saved):
    """Bind completed training provenance and actual saved source/tokenizer bytes."""
    run, checkpoint, tokenizer = (Path(p).resolve() for p in (run, checkpoint, tokenizer))
    config_path, completion_path = run / "config.json", run / "completion.json"
    config, completion = (json.loads(p.read_text()) for p in (config_path, completion_path))
    if completion.get("complete") is not True or completion.get("config_sha256") != sha256(config_path):
        raise ValueError("Require a completed, config-bound training run")
    relative = str(checkpoint.relative_to(run))
    files = completion.get("files_sha256", {})
    expected = files.get(relative)
    if expected is None and relative == "final.pt":
        expected = completion.get("training", {}).get("final_sha256")
    if expected != sha256(checkpoint):
        raise ValueError("Checkpoint is not bound by the supplied training completion")
    if saved.get("model_kind") != "joint_graph_v1":
        raise ValueError("Unsupported model kind")
    if saved.get("protocol_sha256", config["protocol_sha256"]) != config["protocol_sha256"]:
        raise ValueError("Checkpoint/training protocol mismatch")
    bound = {str(config_path): sha256(config_path), str(completion_path): sha256(completion_path),
             str(checkpoint): expected}
    for name, digest in config["source_sha256"].items():
        bound[str(run / "sources" / name)] = digest
    tokenizer_files = [p for p in tokenizer.rglob("*") if p.is_file()]
    if not tokenizer_files:
        raise ValueError("Missing tokenizer files")
    expected_tokenizer = {name for name in (files or config.get("tokenizer_files", {}))
                          if name.startswith("tokenizer/")}
    if {"tokenizer/" + str(p.relative_to(tokenizer)) for p in tokenizer_files} != expected_tokenizer:
        raise ValueError("Tokenizer file inventory differs from training")
    for path in tokenizer_files:
        name = "tokenizer/" + str(path.relative_to(tokenizer))
        expected = files.get(name, config.get("tokenizer_files", {}).get(name))
        if expected is None:
            raise ValueError(f"Tokenizer file is not bound by training: {name}")
        bound[str(path)] = expected
    verify_files(bound)
    return bound, config


def checked_source_batch(tokenizer, texts, expected_lengths=None):
    """Full source only; explicitly detect truncation, byte loss, and overflow."""
    batch = tokenizer.encode_batch(texts)
    lengths = batch["attention_mask"].sum(1).tolist()
    if len(batch["metadata"]) != len(texts) or len(lengths) != len(texts):
        raise ValueError("Tokenizer batch cardinality mismatch")
    for i, (source, text, length) in enumerate(zip(batch["metadata"], texts, lengths)):
        if source.text != text or bytes(source.utf8_bytes) != text.encode("utf-8"):
            raise ValueError("Tokenizer changed the original source")
        if int(batch["byte_mask"][i].sum()) != len(text.encode("utf-8")):
            raise ValueError("Tokenizer dropped source bytes")
        if length > MAX_TOKENS:
            raise ValueError(f"Full source exceeds {MAX_TOKENS} tokens: {length}")
    if expected_lengths is not None and lengths != expected_lengths:
        raise ValueError("Token lengths changed from the frozen full-source preflight")
    return batch, lengths


def freeze(*, checkpoint, training_run, tokenizer, dataset, manifest, readout_override=None, batch_size=1):
    """Data/tokenizer/checkpoint inspection only; never constructs a neural model."""
    import torch
    from .pretrained import EttinTokenizer

    if Path(manifest).exists() or not 1 <= batch_size <= 16:
        raise ValueError("Require a new manifest and batch size in [1,16]")
    checkpoint, dataset, tokenizer = (Path(p).resolve() for p in (checkpoint, dataset, tokenizer))
    saved = torch.load(checkpoint, map_location="cpu", weights_only=True)
    readout = select_readout(saved, readout_override)
    bound, config = validate_provenance(training_run, checkpoint, tokenizer, saved)
    encoder, _ = READOUTS[readout]
    block_size = config.get("protocol", {}).get("block_encoder", {}).get("max_block_tokens", 128)
    if encoder == "block" and saved.get("readout") and "block_encoder" not in config.get("protocol", {}):
        raise ValueError("Block checkpoint lacks its registered block policy")
    rows = read_rows(dataset)
    base = EttinTokenizer.load(tokenizer)
    inventory = []
    for row in rows:
        try:
            _, lengths = checked_source_batch(base, [row["text"]])
            tokens, error = lengths[0], None
        except Exception as exc:
            tokens, error = None, f"{type(exc).__name__}: {exc}"
        inventory.append({"id": row["id"], "source_sha256": hashlib.sha256(row["text"].encode()).hexdigest(),
                          "tokens": tokens, "preflight_error": error})
    bound[str(dataset)] = sha256(dataset)
    sources = source_files()
    lengths = [r["tokens"] for r in inventory if r["tokens"] is not None]
    result = {"name": "graph_natural_evaluation_v1", "dataset": str(dataset), "checkpoint": str(checkpoint),
              "tokenizer": str(tokenizer), "training_run": str(Path(training_run).resolve()),
              "readout": readout, "checkpoint_readout": saved.get("readout"),
              "registered_readout_override": readout_override, "block_max_tokens": block_size,
              "max_tokens": MAX_TOKENS, "threshold": THRESHOLD, "work_limit": WORK_LIMIT,
              "batch_size": batch_size, "device": "cuda", "inventory": inventory,
              "coverage": {"rows": len(rows), "max_tokens": max(lengths, default=0),
                           "over_1024": sum(n > 1024 for n in lengths),
                           "preflight_errors": sum(r["preflight_error"] is not None for r in inventory)},
              "input_sha256": bound, "source_sha256": sources, "limitations": LIMITATION,
              "versions": {n: importlib.metadata.version(n) for n in ("torch", "transformers", "tokenizers", "numpy")},
              "model_calls": 0}
    verify_files(bound | sources)
    Path(manifest).parent.mkdir(parents=True, exist_ok=True)
    write_json(manifest, result)
    return result


def prediction_record(row, decoded):
    """Preserve distinct decoded occurrences and the exact original source."""
    result = deepcopy(decoded)
    result.update(id=row["id"], source_sha256=hashlib.sha256(row["text"].encode()).hexdigest())
    try:
        proposals = result["proposals"]
        if not isinstance(proposals, list):
            raise ValueError("Proposals must be a list")
        for p in proposals:
            error = _span_error(p, row["text"], require_score=True)
            if error or p.get("purpose") not in PURPOSES or p.get("status") not in STATUSES:
                raise ValueError(error or "Unknown purpose/status")
        keys = [(p["start"], p["end"]) for p in proposals]
        if len(keys) != len(set(keys)):
            raise ValueError("Duplicate proposed source interval")
        result["spans"] = deepcopy(proposals)
        json.dumps(result, allow_nan=False)
    except (KeyError, TypeError, ValueError) as exc:
        return {"id": row["id"], "source_sha256": result["source_sha256"], "spans": [], "proposals": [],
                "error": f"Invalid decoded output: {exc}"}
    return result


def summarize(rows, predictions):
    action = evaluate_predictions(rows, predictions, threshold=THRESHOLD)
    grouped = {}
    for p in predictions:
        grouped.setdefault(p["id"], []).append(p)
    counts = Counter({k: 0 for k in ("annotated_occurrences", "scored_annotated_occurrences", "recovered",
                                      "purpose_correct", "status_correct", "joint_correct", "unscored_occurrences")})
    records = []
    for row in rows:
        matches = grouped.get(row["id"], [])
        p = matches[0] if len(matches) == 1 else None
        valid = p is not None and not p.get("error") and p.get("source_sha256") == hashlib.sha256(row["text"].encode()).hexdigest()
        actual = {(s["start"], s["end"], s["text"]): s for s in p["proposals"]} if valid else {}
        for gold in row["spans"]:
            observed = actual.get((gold["start"], gold["end"], gold["text"]))
            purpose = observed is not None and observed["purpose"] == gold["purpose"]
            status = observed is not None and observed["status"] == gold["status"]
            counts.update(annotated_occurrences=1, scored_annotated_occurrences=int(valid),
                          recovered=int(observed is not None), purpose_correct=int(purpose), status_correct=int(status),
                          joint_correct=int(purpose and status), unscored_occurrences=int(not valid))
            records.append({"id": row["id"], "gold": gold, "observed": observed, "scored": valid})
    return {"actions": action, "annotated_occurrences": dict(counts), "occurrence_records": records,
            "limitations": LIMITATION}


def run(manifest, manifest_sha256, output):
    import torch
    from .block_context import BlockContextTokenizer, LocalBlockJointGraph
    from .composed_binding_decode import decode_composed_graph
    from .joint_graph_decode import decode_graph
    from .joint_graph_model import JointGraphModel
    from .pretrained import EttinConfig, EttinTokenizer

    if sha256(manifest) != manifest_sha256:
        raise ValueError("Prospectively registered manifest hash mismatch")
    spec = json.loads(Path(manifest).read_text())
    output = Path(output)
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new output directory and CUDA; no CPU inference fallback")
    if (spec["name"], spec["max_tokens"], spec["threshold"], spec["work_limit"], spec["device"]) != (
            "graph_natural_evaluation_v1", MAX_TOKENS, THRESHOLD, WORK_LIMIT, "cuda"):
        raise ValueError("Unsupported evaluation contract")
    frozen = spec["input_sha256"] | spec["source_sha256"] | {str(Path(manifest).resolve()): sha256(manifest)}
    verify_files(frozen)
    if any(importlib.metadata.version(name) != version for name, version in spec["versions"].items()):
        raise ValueError("Registered dependency versions changed")
    if source_files() != spec["source_sha256"]:
        raise ValueError("Evaluation source closure changed")
    rows = read_rows(spec["dataset"])
    if [r["id"] for r in rows] != [r["id"] for r in spec["inventory"]]:
        raise ValueError("Registered source order changed")
    saved = torch.load(spec["checkpoint"], map_location="cpu", weights_only=True)
    if select_readout(saved, spec["registered_readout_override"]) != spec["readout"]:
        raise ValueError("Registered readout changed")
    encoder, readout = READOUTS[spec["readout"]]
    tokenizer = EttinTokenizer.load(spec["tokenizer"])
    if encoder == "block":
        tokenizer = BlockContextTokenizer(tokenizer, max_block_tokens=spec["block_max_tokens"])
    cls = LocalBlockJointGraph if encoder == "block" else JointGraphModel
    config = saved["model_config"]
    model = cls(EttinConfig(**config["ettin"]), rank=config["rank"], load_pretrained=False)
    model.load_state_dict(saved["model_state"], strict=True)
    model.cuda().eval()
    del saved
    decoder = decode_composed_graph if readout == "composed" else decode_graph
    output.mkdir(parents=True)
    shutil.copyfile(manifest, output / "manifest.json")
    (output / "sources").mkdir()
    for path in spec["source_sha256"]:
        shutil.copyfile(path, output / "sources" / Path(path).name)
    predictions, calls, work = [], 0, Counter()
    start = time.perf_counter()
    with (output / "predictions.jsonl").open("w") as sink, torch.inference_mode():
        for offset in range(0, len(rows), spec["batch_size"]):
            group = rows[offset:offset + spec["batch_size"]]
            inventory = spec["inventory"][offset:offset + len(group)]
            ready = [(row, item) for row, item in zip(group, inventory) if not item["preflight_error"]]
            outputs = {}
            if ready:
                try:
                    batch, _ = checked_source_batch(tokenizer, [r["text"] for r, _ in ready],
                                                     [i["tokens"] for _, i in ready])
                    mask = batch.get("block_attention_mask", batch["attention_mask"])
                    work.update(source_tokens=int(batch["attention_mask"].sum()), encoder_tokens=int(mask.sum()),
                                encoder_padded_positions=mask.numel(), encoder_sequences=mask.shape[0])
                    batch = {k: v.cuda() if isinstance(v, torch.Tensor) else v for k, v in batch.items()}
                    calls += 1
                    decoded = decoder(model(batch), batch)
                    if len(decoded) != len(ready):
                        raise ValueError("Decoder returned wrong number of rows")
                    outputs = {r["id"]: d for (r, _), d in zip(ready, decoded)}
                except Exception as exc:
                    outputs = {r["id"]: {"proposals": [], "error": f"{type(exc).__name__}: {exc}"} for r, _ in ready}
            for row, item in zip(group, inventory):
                decoded = outputs.get(row["id"], {"proposals": [], "error": item["preflight_error"]})
                record = prediction_record(row, decoded)
                predictions.append(record)
                sink.write(json.dumps(record, ensure_ascii=False, allow_nan=False) + "\n")
                sink.flush()
    torch.cuda.synchronize()
    summary = summarize(rows, predictions)
    write_json(output / "metrics.json", summary)
    changed = None
    try:
        verify_files(frozen)
        verify_files({str(output / "sources" / Path(p).name): digest
                      for p, digest in spec["source_sha256"].items()})
    except ValueError as exc:
        changed = str(exc)
    errors = sum(bool(p.get("error")) for p in predictions)
    complete = {"complete": not errors and changed is None, "attempted": len(rows), "scored": len(rows) - errors,
                "errors": errors, "model_calls": calls, "cpu_model_calls": 0, "seconds": time.perf_counter() - start,
                "work": dict(work), "source_input_error": changed, "readout": spec["readout"],
                "manifest_sha256": sha256(manifest), "checkpoint_sha256": spec["input_sha256"][spec["checkpoint"]],
                "files_sha256": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", complete)
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    prepare = commands.add_parser("freeze", help="Freeze prospective inputs/policy; zero model calls")
    prepare.add_argument("--checkpoint", type=Path, required=True)
    prepare.add_argument("--training-run", type=Path, required=True)
    prepare.add_argument("--tokenizer", type=Path, required=True)
    prepare.add_argument("--dataset", type=Path, default=PROJECT / "fixtures/natural_development.jsonl")
    prepare.add_argument("--manifest", type=Path, required=True)
    prepare.add_argument("--readout-override", choices=sorted(READOUTS))
    prepare.add_argument("--batch-size", type=int, default=1)
    execute = commands.add_parser("run", help="Run only a previously frozen manifest, CUDA only")
    execute.add_argument("--manifest", type=Path, required=True)
    execute.add_argument("--manifest-sha256", required=True)
    execute.add_argument("--output", type=Path, required=True)
    args = vars(parser.parse_args())
    command = args.pop("command")
    result = freeze(**args) if command == "freeze" else run(**args)
    print(json.dumps(result.get("coverage", result), allow_nan=False), flush=True)
    if command == "run" and not result["complete"]:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
