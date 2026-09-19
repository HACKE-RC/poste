"""Matched one-epoch OTP transfer of clean versus NLI-warmed encoder weights.

Only backbone tensors transfer. All byte/span heads are freshly and identically
initialized. This does not reproduce the historical three-epoch-plus-teacher
98/120 recipe. Evaluation is source-only, on already viewed development sets.
"""
from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from dataclasses import asdict
import hashlib
from importlib.metadata import version
import json
import os
from pathlib import Path
import random
import shutil
import time

import torch

from .decoding import build_boundary_targets
from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint, predict_rows
from .pretrained import EttinConfig, EttinOTPModel, EttinTokenizer
from .schema import validate_row
from .train import span_targets, training_loss

PROJECT = Path(__file__).resolve().parents[1]
ARMS = ("original", "nli_uniform", "nli_softmax")
SOURCES = ("semantic_otp_transfer.py", "train.py", "pretrained.py", "inference.py", "model.py",
           "decoding.py", "windowing.py", "tokenization.py", "source_alignment.py",
           "evaluation.py", "schema.py", "tags.py", "experiment.py", "__init__.py", "native_decoding.py")


def digest_state(state):
    result = hashlib.sha256()
    for name, value in sorted(state.items()):
        value = value.detach().cpu().contiguous()
        result.update(name.encode())
        result.update(str((tuple(value.shape), value.dtype)).encode())
        result.update(value.numpy().tobytes())
    return result.hexdigest()


def one_epoch_order(count, batch_size, seed):
    if count < 1 or batch_size < 1 or count % batch_size:
        raise ValueError("The registered epoch must contain complete batches")
    order = list(range(count))
    random.Random(seed).shuffle(order)
    return order


def lr_scale(step, updates, warmup):
    if not 1 <= step <= updates or not 0 < warmup < updates:
        raise ValueError("Invalid schedule position")
    return max(0., min(step / warmup, (updates - step) / (updates - warmup)))


def transfer_backbone(saved, template, *, alignment=None):
    """Strict tensor compatibility; ignore every source task/verifier head."""
    if alignment is not None:
        if (saved.get("model_kind") != "semantic_nli_v1" or
                saved.get("head_config", {}).get("alignment") != alignment or
                saved.get("label_order") != ["entailment", "neutral", "contradiction"]):
            raise ValueError("NLI checkpoint identity/label order differs")
    state = {k: v for k, v in saved["model_state"].items() if k.startswith("backbone.")}
    expected = {k: v for k, v in template.items() if k.startswith("backbone.")}
    if not state or set(state) != set(expected):
        raise ValueError("Encoder tensor keys differ")
    for key, value in state.items():
        if value.shape != expected[key].shape or value.dtype != expected[key].dtype or not torch.isfinite(value).all():
            raise ValueError(f"Invalid encoder tensor: {key}")
    return {**template, **state}


def verify(files):
    for path, digest in files.items():
        if not Path(path).is_file() or sha256(path) != digest:
            raise ValueError(f"Frozen artifact changed: {path}")


def prepare(protocol_path):
    """Zero model calls; freeze completed upstream weights, order, and lengths."""
    protocol = json.loads(protocol_path.read_text())
    if protocol["evaluation"]["decoder_backend"] != "python" or os.environ.get("POSTE_OTP_DECODER", "python") != "python":
        raise ValueError("Preparation requires POSTE_OTP_DECODER=python")
    if protocol["name"] != "semantic_otp_transfer_v1" or protocol["arms"] != list(ARMS):
        raise ValueError("Unexpected transfer protocol")
    output = PROJECT / protocol["prepared_path"]
    if output.exists():
        raise ValueError("Never replace a registered preparation")
    inputs = {str(protocol_path): sha256(protocol_path)}
    for spec in (protocol["foundation"], protocol["training_data"], *protocol["evaluation"]["datasets"].values()):
        path = PROJECT / spec["path"]
        inputs[str(path)] = spec["sha256"]
    verify(inputs)
    upstream = PROJECT / protocol["nli_run"]
    completion = json.loads((upstream / "completion.json").read_text())
    if completion.get("complete") is not True:
        raise ValueError("NLI warmup must finish before transfer registration")
    inputs[str(upstream / "completion.json")] = sha256(upstream / "completion.json")
    for name in ("config.json", "results.json", "uniform/final.pt", "softmax/final.pt"):
        inputs[str(upstream / name)] = completion["artifacts"][name]
    verify(inputs)
    foundation = torch.load(PROJECT / protocol["foundation"]["path"], map_location="cpu", weights_only=True)
    upstream_config = json.loads((upstream / "config.json").read_text())["protocol"]
    if upstream_config["initialization"]["sha256"] != protocol["foundation"]["sha256"]:
        raise ValueError("NLI used a different clean foundation")
    for alignment in ("uniform", "softmax"):
        saved = torch.load(upstream / alignment / "final.pt", map_location="cpu", weights_only=True)
        if (saved["initial_encoder_sha256"] != protocol["foundation"]["sha256"] or
                saved["backbone_config"] != foundation["model_config"]["ettin"]["hf_config"] or
                saved["step"] != upstream_config["training"]["updates"]):
            raise ValueError("NLI final initialization/config/update count differs")
        transfer_backbone(saved, foundation["model_state"], alignment=alignment)
    del saved, foundation
    token_path = PROJECT / protocol["tokenizer_path"]
    for path in token_path.rglob("*"):
        if path.is_file(): inputs[str(path)] = sha256(path)
    tokenizer = EttinTokenizer.load(token_path)
    train = read_rows(PROJECT / protocol["training_data"]["path"], {"train"})
    if len(train) != protocol["training_data"]["rows"] or len({r["id"] for r in train}) != len(train):
        raise ValueError("Training row count/IDs differ")
    for row in train:
        validate_row(row)
    lengths = []
    for offset in range(0, len(train), 512):
        encoded = tokenizer.tokenizer([r["text"] for r in train[offset:offset+512]],
                                       add_special_tokens=True, truncation=False, padding=False)
        lengths.extend(len(ids) for ids in encoded["input_ids"])
    if len(lengths) != len(train) or max(lengths) > protocol["training"]["max_tokens"]:
        raise ValueError("Whole training source exceeds the token cap; no truncation")
    order = one_epoch_order(len(train), protocol["training"]["batch_size"], protocol["seed"])
    if len(order) // protocol["training"]["batch_size"] != protocol["training"]["updates"]:
        raise ValueError("Epoch/update count differs")
    sources = {str(Path(__file__).with_name(n)): sha256(Path(__file__).with_name(n)) for n in SOURCES}
    verify(inputs | sources)
    output.mkdir(parents=True)
    write_json(output / "schedule.json", {"order": order, "token_lengths": lengths,
                                         "ordered_ids": [train[i]["id"] for i in order]})
    inputs[str(output / "schedule.json")] = sha256(output / "schedule.json")
    manifest = {"protocol_sha256": sha256(protocol_path), "input_sha256": inputs, "source_sha256": sources,
                "rows": len(train), "source_tokens_per_arm": sum(lengths), "max_tokens": max(lengths),
                "model_calls": 0, "upstream_compute": json.loads((upstream / "results.json").read_text()),
                "versions": {name: version(name) for name in ("torch", "transformers", "tokenizers", "numpy")},
                "note": "Only downstream exposure is matched; NLI arms have additional warmup compute."}
    write_json(output / "manifest.json", manifest)
    return manifest


def full_batch(tokenizer, rows, expected_lengths, cap):
    batch = tokenizer.encode_batch([r["text"] for r in rows])
    lengths = batch["attention_mask"].sum(1).tolist()
    if lengths != expected_lengths or max(lengths) > cap:
        raise ValueError("Full source token lengths changed or exceed cap")
    for i, (row, source) in enumerate(zip(rows, batch["metadata"], strict=True)):
        if source.text != row["text"] or int(batch["byte_mask"][i].sum()) != len(row["text"].encode()):
            raise ValueError("Full source text/bytes changed")
    return {k: v.cuda() if isinstance(v, torch.Tensor) else v for k, v in batch.items()}


def train_epoch(model, tokenizer, rows, schedule, recipe, seed, output):
    optimizer = torch.optim.AdamW([
        {"params": model.backbone.parameters(), "lr": recipe["encoder_learning_rate"]},
        {"params": [p for n, p in model.named_parameters() if not n.startswith("backbone.")],
         "lr": recipe["head_learning_rate"]}], betas=(.9, .999), eps=1e-8, weight_decay=recipe["weight_decay"])
    peaks = [g["lr"] for g in optimizer.param_groups]
    model.train()
    if not all(p.requires_grad for p in model.parameters()):
        raise ValueError("Every encoder and task parameter must train")
    torch.cuda.reset_peak_memory_stats()
    torch.cuda.synchronize()
    started, completed, source_tokens, source_bytes, padded = time.perf_counter(), 0, 0, 0, 0
    with (output / "steps.jsonl").open("x") as trace:
        for offset in range(0, len(rows), recipe["batch_size"]):
            step = completed + 1
            if time.perf_counter() - started > recipe["wall_cap_seconds"]:
                raise TimeoutError("Registered downstream wall budget exhausted")
            indices = schedule["order"][offset:offset+recipe["batch_size"]]
            chunk = [rows[i] for i in indices]
            trace.write(json.dumps({"event": "attempt", "step": step, "ids": [r["id"] for r in chunk]}) + "\n")
            trace.flush()
            batch = full_batch(tokenizer, chunk, [schedule["token_lengths"][i] for i in indices], recipe["max_tokens"])
            torch.manual_seed(seed + step)
            scale = lr_scale(step, recipe["updates"], recipe["warmup_updates"])
            for group, peak in zip(optimizer.param_groups, peaks, strict=True): group["lr"] = peak * scale
            optimizer.zero_grad(set_to_none=True)
            boundaries = build_boundary_targets(batch["metadata"], [r["spans"] for r in chunk], device="cuda")
            starts, ends, mask, purpose, status = span_targets(chunk, batch["metadata"], "cuda")
            features = model.encode(batch)
            heads = model.classify(features, starts, ends, mask)
            loss, terms = training_loss(features.boundary_logits, boundaries, heads, purpose, status)
            if not torch.isfinite(loss): raise ValueError("Nonfinite downstream loss")
            loss.backward()
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
            optimizer.step()
            completed += 1
            active, nbytes = int(batch["attention_mask"].sum()), int(batch["byte_mask"].sum())
            source_tokens += active
            source_bytes += nbytes
            padded += batch["attention_mask"].numel()
            record = {"event": "complete", "step": step, "rows": len(chunk), "source_tokens": active,
                      "source_bytes": nbytes, "loss": float(loss.detach()), "terms": terms,
                      "gradient_norm": float(norm), "learning_rates": [g["lr"] for g in optimizer.param_groups]}
            trace.write(json.dumps(record, allow_nan=False) + "\n")
            trace.flush()
            if step == 1 or step % 250 == 0: print(json.dumps({"arm": output.name, **record}), flush=True)
    torch.cuda.synchronize()
    elapsed = time.perf_counter() - started
    if completed != recipe["updates"] or elapsed > recipe["wall_cap_seconds"]:
        raise ValueError("Epoch incomplete or over budget")
    return {"completed_updates": completed, "attempted_rows": len(rows), "completed_rows": len(rows),
            "source_tokens": source_tokens, "source_bytes": source_bytes, "padded_token_positions": padded,
            "seconds": elapsed, "peak_allocated_bytes": torch.cuda.max_memory_allocated()}


def shape(value):
    if value.isdecimal(): return f"digits{len(value)}"
    if value.isalpha(): return "upper_letters" if value.isupper() else "letters"
    if value.isalnum(): return "mixed_alnum"
    return "other"


def diagnostics(rows, predictions):
    """Annotated occurrence diagnostics only; missing proposals stay failures."""
    by_id = defaultdict(list)
    for prediction in predictions: by_id[prediction["id"]].append(prediction)
    groups, records = defaultdict(Counter), []
    for row in rows:
        entries = by_id[row["id"]]
        good = len(entries) == 1 and not entries[0].get("error")
        predicted = {(p["start"], p["end"], p["text"]): p for p in entries[0].get("proposals", [])} if good else {}
        for span in row["spans"]:
            actual = predicted.get((span["start"], span["end"], span["text"]))
            counts = {"attempted": 1, "scored": int(good), "recovered": int(actual is not None),
                      "purpose_correct": int(actual is not None and actual.get("purpose") == span["purpose"]),
                      "status_correct": int(actual is not None and actual.get("status") == span["status"])}
            for key in ("all", "shape:" + shape(span["text"]), "status:" + span["status"]): groups[key].update(counts)
            records.append({"id": row["id"], "gold": span, "actual": actual, "scored": good})
    return {"groups": dict(groups), "records": records, "scope": "Actual predicted source spans; no gold proposal injection or graph gold."}


def evaluate(model, tokenizer, rows, output, name, spec):
    predictions = []
    with (output / f"{name}.attempts.jsonl").open("x") as trace:
        for offset in range(0, len(rows), spec["batch_size"]):
            chunk = rows[offset:offset+spec["batch_size"]]
            trace.write(json.dumps({"event": "attempt", "ids": [r["id"] for r in chunk]}) + "\n")
            trace.flush()
            try:
                # Strip annotations before the source-only inference API.
                actual = predict_rows(model, tokenizer, [{"id": r["id"], "text": r["text"]} for r in chunk],
                                      "cuda", spec["batch_size"], spec["max_tokens"], spec["overlap_tokens"])
                if [r["id"] for r in actual] != [r["id"] for r in chunk]:
                    raise ValueError("Prediction IDs/order differ")
            except Exception as exc:
                actual = [{"id": r["id"], "spans": [], "proposals": [], "error": f"{type(exc).__name__}: {exc}"} for r in chunk]
            predictions.extend(actual)
            trace.write(json.dumps({"event": "complete", "rows": len(chunk), "errors": sum(bool(r.get("error")) for r in actual)}) + "\n")
            trace.flush()
    write_rows(output / f"{name}.predictions.jsonl", predictions)
    report = evaluate_predictions(rows, predictions, threshold=.5)
    report["annotated_occurrences"] = diagnostics(rows, predictions)
    write_json(output / f"{name}.metrics.json", report)
    return report["summary"]


def run(protocol_path, output):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new output directory and CUDA; no CPU inference")
    protocol = json.loads(protocol_path.read_text())
    if protocol["evaluation"]["decoder_backend"] != "python" or os.environ.get("POSTE_OTP_DECODER", "python") != "python":
        raise ValueError("This transfer protocol requires POSTE_OTP_DECODER=python")
    prepared = PROJECT / protocol["prepared_path"]
    manifest = json.loads((prepared / "manifest.json").read_text())
    if manifest["protocol_sha256"] != sha256(protocol_path): raise ValueError("Protocol changed after preparation")
    frozen = manifest["input_sha256"] | manifest["source_sha256"] | {str(prepared / "manifest.json"): sha256(prepared / "manifest.json")}
    verify(frozen)
    if any(version(name) != pinned for name, pinned in manifest["versions"].items()):
        raise ValueError("Prepared dependency versions changed")
    tokenizer = EttinTokenizer.load(PROJECT / protocol["tokenizer_path"])
    foundation = torch.load(PROJECT / protocol["foundation"]["path"], map_location="cpu", weights_only=True)
    config = EttinConfig(**(foundation["model_config"]["ettin"] | {"dropout": protocol["training"]["head_dropout"]}))
    torch.manual_seed(protocol["seed"])
    model = EttinOTPModel(config, load_pretrained=False)
    template = {k: v.detach().clone() for k, v in model.state_dict().items()}
    heads = {k: v for k, v in template.items() if not k.startswith("backbone.")}
    head_digest = digest_state(heads)
    output.mkdir(parents=True)
    (output / "sources").mkdir()
    for path in manifest["source_sha256"]: shutil.copyfile(path, output / "sources" / Path(path).name)
    torch.save(heads, output / "initial_task_heads.pt")
    write_json(output / "config.json", {"protocol": protocol, "preparation": manifest, "code_state": code_state(),
                                        "head_sha256": head_digest, "gpu": torch.cuda.get_device_name(),
                                        "parameters": sum(p.numel() for p in model.parameters()), "cpu_model_calls": 0,
                                        "runtime": {"decoder_backend": os.environ.get("POSTE_OTP_DECODER", "python"),
                                                    "cuda_matmul_tf32": torch.backends.cuda.matmul.allow_tf32,
                                                    "cudnn_tf32": torch.backends.cudnn.allow_tf32,
                                                    "matmul_precision": torch.get_float32_matmul_precision(),
                                                    "torch_threads": torch.get_num_threads()}})
    train_rows = read_rows(PROJECT / protocol["training_data"]["path"], {"train"})
    schedule = json.loads((prepared / "schedule.json").read_text())
    results = {}
    for arm in ARMS:
        arm_path = output / arm
        arm_path.mkdir()
        shutil.copytree(PROJECT / protocol["tokenizer_path"], arm_path / "tokenizer")
        saved = foundation if arm == "original" else torch.load(
            PROJECT / protocol["nli_run"] / arm.removeprefix("nli_") / "final.pt", map_location="cpu", weights_only=True)
        if arm != "original" and saved["backbone_config"] != config.hf_config:
            raise ValueError("NLI and original encoder configurations differ")
        model.load_state_dict(transfer_backbone(saved, template, alignment=None if arm == "original" else arm.removeprefix("nli_")), strict=True)
        if digest_state({k: v for k, v in model.state_dict().items() if not k.startswith("backbone.")}) != head_digest:
            raise ValueError("Task initialization changed across arms")
        initialization = {"task_heads_sha256": head_digest,
                          "backbone_sha256": digest_state({k: v for k, v in model.state_dict().items() if k.startswith("backbone.")})}
        write_json(arm_path / "initialization.json", initialization)
        model.cuda()
        training = train_epoch(model, tokenizer, train_rows, schedule, protocol["training"], protocol["seed"], arm_path)
        if training["source_tokens"] != manifest["source_tokens_per_arm"]: raise ValueError("Source exposure drift")
        files = {str(p.relative_to(arm_path)): sha256(p) for p in (arm_path / "tokenizer").rglob("*") if p.is_file()}
        torch.save({"model_kind": "ettin", "model_config": asdict(model.config),
                    "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                    "step": training["completed_updates"], "epoch": 1, "seed": protocol["seed"],
                    "tokenizer_files": files, "tokenizer_sha256": files["tokenizer/tokenizer.json"],
                    "transfer_arm": arm, "protocol_sha256": sha256(protocol_path),
                    "selection": "fixed final epoch; no development selection"}, arm_path / "final.pt")
        os.link(arm_path / "final.pt", arm_path / "best.pt")
        write_json(arm_path / "training.json", training)
        results[arm] = {"training": training, "initialization": initialization, "final_sha256": sha256(arm_path / "final.pt")}
        write_json(output / "results.json", results)
        model.cpu()
    del model
    verify(frozen)
    # All three fixed finals now exist before any quality predictions.
    for arm in ARMS:
        model, token, _ = load_checkpoint(output / arm, "cuda")
        results[arm]["evaluation"] = {}
        for name, spec in protocol["evaluation"]["datasets"].items():
            path = PROJECT / spec["path"]
            rows = json.loads(path.read_text())["rows"] if spec.get("format") == "context_corpus" else read_rows(path)
            rows = rows[:spec["rows"]]
            if len(rows) != spec["rows"]: raise ValueError("Diagnostic row count differs")
            results[arm]["evaluation"][name] = evaluate(model, token, rows, output / arm, name, protocol["evaluation"])
            print(json.dumps({"arm": arm, "evaluation": name, "summary": results[arm]["evaluation"][name]}), flush=True)
        write_json(output / "results.json", results)
        del model
    verify(frozen)
    verify({str(output / "sources" / Path(p).name): h for p, h in manifest["source_sha256"].items()})
    errors = sum(s["failure_messages"] for r in results.values() for s in r["evaluation"].values())
    complete = {"complete": not errors, "arms": list(results), "evaluation_errors": errors,
                "cpu_model_calls": 0, "source_inputs_unchanged": True,
                "warmup_compute_is_additional": True,
                "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", complete)
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/semantic_otp_transfer_v1.json"))
    parser.add_argument("--prepare", action="store_true")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    if args.prepare:
        result = prepare(PROJECT / args.protocol)
        print(json.dumps({k: result[k] for k in ("rows", "source_tokens_per_arm", "max_tokens", "model_calls")}), flush=True)
        return
    if args.output is None: parser.error("--output is required")
    output = PROJECT / args.output
    if output.exists(): parser.error("Output already exists; preserve the previous attempt")
    try:
        result = run(PROJECT / args.protocol, output)
    except Exception as exc:
        if output.exists(): write_json(output / "failure.json", {"complete": False, "error": f"{type(exc).__name__}: {exc}"})
        raise
    print(json.dumps({"complete": result["complete"], "evaluation_errors": result["evaluation_errors"]}), flush=True)
    if not result["complete"]: raise SystemExit(1)


if __name__ == "__main__":
    main()
