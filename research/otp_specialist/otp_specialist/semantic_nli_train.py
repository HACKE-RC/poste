"""Broad NLI warmup with a retained attention verifier and frozen transfer inputs.

Public training-derived diagnostics test warmup integrity, not OTP transfer.
The decisive downstream experiment restores identical OTP heads and changes
only the encoder initialization; that experiment has its own frozen protocol.
"""
from __future__ import annotations

import argparse
from collections import Counter
import importlib.metadata
import json
from pathlib import Path
import random
import shutil
import time

import torch
from torch import nn
from torch.nn import functional as F
from transformers import AutoConfig, AutoModel

from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .pretrained import EttinTokenizer

PROJECT = Path(__file__).resolve().parents[1]
SOURCES = ("semantic_nli_train.py", "semantic_verifier.py", "semantic_nli_data.py",
           "experiment.py", "pretrained.py", "source_alignment.py", "tokenization.py",
           "model.py", "schema.py", "tags.py")


def checked(spec):
    path = PROJECT / spec["path"]
    if sha256(path) != spec["sha256"]:
        raise ValueError(f"Frozen input changed: {path}")
    return path


def select_exposures(rows, *, updates, batch_size, seed):
    """Shuffle without replacement within cycles, retaining every final batch."""
    if not rows or min(updates, batch_size) < 1:
        raise ValueError("Require nonempty training rows and positive schedule")
    if len({r["id"] for r in rows}) != len(rows):
        raise ValueError("Duplicate training IDs")
    rng, order = random.Random(seed), []
    for step in range(1, updates + 1):
        batch = []
        for _ in range(batch_size):
            if not order:
                order = list(range(len(rows)))
                rng.shuffle(order)
            batch.append(rows[order.pop()])
        yield {"step": step, "rows": batch}


def tokenize_rows(rows, tokenizer, cap):
    result = []
    for offset in range(0, len(rows), 512):
        chunk = rows[offset:offset + 512]
        premises = tokenizer([r["premise"] for r in chunk], truncation=False)["input_ids"]
        hypotheses = tokenizer([r["hypothesis"] for r in chunk], truncation=False)["input_ids"]
        for row, premise, hypothesis in zip(chunk, premises, hypotheses, strict=True):
            if (type(row["label"]) is not int or row["label"] not in (0, 1, 2)
                    or min(len(premise), len(hypothesis)) < 2
                    or max(len(premise), len(hypothesis)) > cap):
                raise ValueError(f"Ineligible prepared NLI pair: {row['id']}")
            result.append({"id": row["id"], "group_id": row["group_id"],
                           "genre": row["genre"], "label": row["label"],
                           "premise_ids": premise, "hypothesis_ids": hypothesis})
    return result


def prepare(protocol_path):
    protocol = json.loads(protocol_path.read_text())
    destination = PROJECT / protocol["prepared_path"]
    if destination.exists():
        raise ValueError("Never overwrite a frozen warmup preparation")
    train = read_rows(checked(protocol["data"]["train"]))
    dev = read_rows(checked(protocol["data"]["dev"]))
    if {r["group_id"] for r in train} & {r["group_id"] for r in dev}:
        raise ValueError("Premise groups cross train and development")
    # The public adapter has already established premise/prompt connected groups.
    # The diagnostic subsample is fixed without reading labels or model results.
    import hashlib
    dev = sorted(dev, key=lambda r: hashlib.sha256(
        f"{protocol['seed']}:{r['id']}".encode()).hexdigest())[:protocol["evaluation"]["dev_rows"]]
    if len(dev) != protocol["evaluation"]["dev_rows"]:
        raise ValueError("Insufficient registered diagnostic pairs")
    tokenizer = EttinTokenizer.load(PROJECT / protocol["tokenizer_path"]).tokenizer
    recipe = protocol["training"]
    # Tokenize only scheduled rows, once per distinct pair. Original strings stay
    # in the hash-bound corpus; pair IDs join every prepared exposure back to it.
    schedule = list(select_exposures(train, updates=recipe["updates"],
                                    batch_size=recipe["batch_size"], seed=protocol["seed"]))
    selected = {row["id"]: row for batch in schedule for row in batch["rows"]}
    encoded = {r["id"]: r for r in tokenize_rows(list(selected.values()), tokenizer, protocol["token_cap"])}
    diagnostic = tokenize_rows(dev, tokenizer, protocol["token_cap"])
    destination.mkdir(parents=True)
    with (destination / "batches.jsonl").open("x") as stream:
        for batch in schedule:
            rows = [encoded[r["id"]] for r in batch["rows"]]
            stream.write(json.dumps({"step": batch["step"], "rows": rows}, allow_nan=False) + "\n")
    write_rows(destination / "dev.jsonl", diagnostic)
    counts = Counter(row["label"] for batch in schedule for row in batch["rows"])
    result = {"model_calls": 0, "scheduled_updates": recipe["updates"],
              "scheduled_pairs": recipe["updates"] * recipe["batch_size"],
              "unique_training_pairs": len(encoded), "train_label_counts": dict(counts),
              "diagnostic_pairs": len(diagnostic),
              "diagnostic_labels": dict(Counter(r["label"] for r in diagnostic)),
              "train_source_sha256": protocol["data"]["train"]["sha256"],
              "dev_source_sha256": protocol["data"]["dev"]["sha256"],
              "batches_sha256": sha256(destination / "batches.jsonl"),
              "dev_sha256": sha256(destination / "dev.jsonl"),
              "preparer_sha256": sha256(Path(__file__))}
    write_json(destination / "manifest.json", result)
    return result


class NLIModel(nn.Module):
    def __init__(self, backbone_config, head_config):
        super().__init__()
        from .semantic_verifier import SemanticVerifier
        config = dict(backbone_config)
        kind = config.pop("model_type")
        self.backbone = AutoModel.from_config(AutoConfig.for_model(kind, **config),
                                             attn_implementation="sdpa")
        self.verifier = SemanticVerifier(**head_config)

    def forward(self, batch):
        premise = self.backbone(input_ids=batch["premise_ids"],
                                attention_mask=batch["premise_mask"]).last_hidden_state
        hypothesis = self.backbone(input_ids=batch["hypothesis_ids"],
                                   attention_mask=batch["hypothesis_mask"]).last_hidden_state
        return self.verifier(premise, hypothesis, batch["premise_mask"], batch["hypothesis_mask"])


def collate(rows, pad_id, cap, *, device="cuda"):
    if not rows:
        raise ValueError("Empty NLI batch")
    result = {}
    for side in ("premise", "hypothesis"):
        sequences = [r[side + "_ids"] for r in rows]
        if any(not ids or len(ids) > cap or any(type(i) is not int or i < 0 for i in ids) for ids in sequences):
            raise ValueError("Invalid or overlength token sequence; no truncation")
        length = max(map(len, sequences))
        ids = torch.full((len(rows), length), pad_id, dtype=torch.long)
        mask = torch.zeros_like(ids, dtype=torch.bool)
        for i, sequence in enumerate(sequences):
            ids[i, :len(sequence)] = torch.tensor(sequence)
            mask[i, :len(sequence)] = True
        result[side + "_ids"], result[side + "_mask"] = ids.to(device), mask.to(device)
    labels = [r["label"] for r in rows]
    if any(type(label) is not int or label not in (0, 1, 2) for label in labels):
        raise ValueError("NLI labels must use native E/N/C order")
    result["labels"] = torch.tensor(labels, device=device)
    return result


def summarize(predictions, expected_ids):
    if len({r["id"] for r in predictions}) != len(predictions):
        raise ValueError("Duplicate diagnostic predictions")
    if {r["id"] for r in predictions} != set(expected_ids):
        raise ValueError("Incomplete diagnostic accounting")
    confusion = [[0] * 3 for _ in range(3)]
    per_genre = {}
    correct = errors = 0
    for row in predictions:
        group = per_genre.setdefault(row["genre"], {"attempted": 0, "correct": 0, "errors": 0})
        group["attempted"] += 1
        if row.get("error"):
            errors += 1
            group["errors"] += 1
        else:
            confusion[row["label"]][row["predicted"]] += 1
            hit = row["label"] == row["predicted"]
            correct += hit
            group["correct"] += hit
    total = len(predictions)
    return {"attempted": total, "scored": total - errors, "errors": errors,
            "correct": correct, "accuracy_all_attempts": correct / total if total else None,
            "confusion_scored": confusion, "per_genre": per_genre,
            "label_order": ["entailment", "neutral", "contradiction"],
            "scope": "native-training-derived premise-disjoint diagnostic, not official NLI test or OTP transfer"}


def evaluate(model, rows, output, *, pad_id, cap, batch_size):
    model.eval()
    predictions = []
    with (output / "evaluation-attempts.jsonl").open("x") as trace, torch.inference_mode():
        for offset in range(0, len(rows), batch_size):
            chunk = rows[offset:offset + batch_size]
            trace.write(json.dumps({"event": "attempt", "ids": [r["id"] for r in chunk]}) + "\n")
            trace.flush()
            try:
                result = model(collate(chunk, pad_id, cap))
                if (result.logits.shape != (len(chunk), 3) or result.pair_valid.shape != (len(chunk),)
                        or not bool(result.pair_valid.all()) or not bool(torch.isfinite(result.logits).all())):
                    raise ValueError("Invalid/empty/nonfinite NLI output")
                logits = result.logits.float().cpu()
                predicted = logits.argmax(-1).tolist()
                for row, label, scores in zip(chunk, predicted, logits.tolist(), strict=True):
                    predictions.append({"id": row["id"], "group_id": row["group_id"], "genre": row["genre"],
                                        "label": row["label"], "predicted": label, "logits": scores})
                trace.write(json.dumps({"event": "complete", "ids": [r["id"] for r in chunk]}) + "\n")
            except Exception as error:
                for row in chunk:
                    predictions.append({"id": row["id"], "group_id": row["group_id"], "genre": row["genre"],
                                        "label": row["label"], "error": f"{type(error).__name__}: {error}"})
                trace.write(json.dumps({"event": "failed", "ids": [r["id"] for r in chunk],
                                        "error": str(error)}) + "\n")
            trace.flush()
    summary = summarize(predictions, [r["id"] for r in rows])
    write_rows(output / "predictions.jsonl", predictions)
    write_json(output / "metrics.json", summary)
    return summary


def train(model, batches, recipe, output, *, pad_id, cap):
    optimizer = torch.optim.AdamW([
        {"params": model.backbone.parameters(), "lr": recipe["encoder_learning_rate"]},
        {"params": model.verifier.parameters(), "lr": recipe["head_learning_rate"]}],
        betas=(.9, .999), eps=1e-8, weight_decay=recipe["weight_decay"])
    peaks = [group["lr"] for group in optimizer.param_groups]
    model.train()
    torch.cuda.reset_peak_memory_stats()
    torch.cuda.synchronize()
    started = time.perf_counter()
    attempted = completed = pairs = tokens = padded = 0
    with batches.open() as source, (output / "steps.jsonl").open("x") as trace:
        for step, line in enumerate(source, 1):
            record = json.loads(line)
            rows = record["rows"]
            if step != record["step"] or step > recipe["updates"] or len(rows) != recipe["batch_size"]:
                raise ValueError("Frozen NLI schedule changed")
            if time.perf_counter() - started > recipe["wall_cap_seconds"]:
                raise TimeoutError("Registered warmup budget reached")
            batch = collate(rows, pad_id, cap)
            scale = max(0., min(step / recipe["warmup_updates"],
                               (recipe["updates"] - step) / (recipe["updates"] - recipe["warmup_updates"])))
            for group, peak in zip(optimizer.param_groups, peaks, strict=True):
                group["lr"] = peak * scale
            optimizer.zero_grad(set_to_none=True)
            trace.write(json.dumps({"event": "attempt", "step": step, "ids": [r["id"] for r in rows]}) + "\n")
            trace.flush()
            attempted += 1
            result = model(batch)
            if (result.logits.shape != (len(rows), 3) or result.pair_valid.shape != (len(rows),)
                    or not bool(result.pair_valid.all()) or not bool(torch.isfinite(result.logits).all())):
                raise ValueError("Invalid warmup output")
            loss = F.cross_entropy(result.logits.float(), batch["labels"])
            loss.backward()
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
            optimizer.step()
            completed += 1
            pairs += len(rows)
            active = sum(int(batch[side + "_mask"].sum()) for side in ("premise", "hypothesis"))
            capacity = sum(batch[side + "_mask"].numel() for side in ("premise", "hypothesis"))
            tokens += active
            padded += capacity
            item = {"event": "complete", "step": step, "pairs": len(rows), "active_tokens": active,
                    "padded_tokens": capacity, "loss": float(loss.detach()), "gradient_norm": float(norm),
                    "learning_rates": [g["lr"] for g in optimizer.param_groups]}
            trace.write(json.dumps(item, allow_nan=False) + "\n")
            trace.flush()
            if step == 1 or step % 250 == 0:
                print(json.dumps({"arm": output.name, **item}), flush=True)
    torch.cuda.synchronize()
    elapsed = time.perf_counter() - started
    if completed != recipe["updates"] or elapsed > recipe["wall_cap_seconds"]:
        raise ValueError("Warmup did not finish the registered budget")
    return {"attempted_updates": attempted, "completed_updates": completed, "pairs": pairs,
            "active_tokens": tokens, "padded_tokens": padded, "training_seconds": elapsed,
            "peak_allocated_bytes": torch.cuda.max_memory_allocated()}


def run(protocol_path, output):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new run directory and CUDA; no CPU inference fallback")
    protocol = json.loads(protocol_path.read_text())
    if protocol["name"] != "semantic_nli_warmup_v1":
        raise ValueError("Unexpected warmup protocol")
    inputs = {str(protocol_path): sha256(protocol_path)}
    for spec in (protocol["initialization"], *protocol["data"].values(), *protocol["prepared"].values()):
        path = checked(spec)
        inputs[str(path)] = spec["sha256"]
    tokenizer_path = PROJECT / protocol["tokenizer_path"]
    for path in tokenizer_path.rglob("*"):
        if path.is_file(): inputs[str(path)] = sha256(path)
    tokenizer = EttinTokenizer.load(tokenizer_path).tokenizer
    saved = torch.load(checked(protocol["initialization"]), map_location="cpu", weights_only=True)
    backbone_config = saved["model_config"]["ettin"]["hf_config"]
    original = {key.removeprefix("backbone."): value for key, value in saved["model_state"].items()
                if key.startswith("backbone.")}
    torch.manual_seed(protocol["seed"])
    model = NLIModel(backbone_config, {**protocol["head"], "alignment": "softmax"})
    model.backbone.load_state_dict(original, strict=True)
    initial = {key: value.detach().clone() for key, value in model.state_dict().items()}
    del model
    output.mkdir(parents=True)
    shutil.copytree(tokenizer_path, output / "tokenizer")
    (output / "sources").mkdir()
    sources = {name: sha256(Path(__file__).with_name(name)) for name in SOURCES}
    for name in sources: shutil.copyfile(Path(__file__).with_name(name), output / "sources" / name)
    write_json(output / "config.json", {"protocol": protocol, "input_sha256": inputs,
               "source_sha256": sources, "code_state": code_state(), "cpu_model_calls": 0,
               "gpu": torch.cuda.get_device_name(), "torch": torch.__version__,
               "runtime_versions": {name: importlib.metadata.version(name) for name in ("transformers", "tokenizers")},
               "float32_matmul_precision": torch.get_float32_matmul_precision(),
               "cuda_allow_tf32": torch.backends.cuda.matmul.allow_tf32,
               "cudnn_allow_tf32": torch.backends.cudnn.allow_tf32})
    checkpoint_config = {"model_kind": "semantic_nli_v1", "backbone_config": backbone_config,
                         "initial_encoder_sha256": protocol["initialization"]["sha256"],
                         "label_order": ["entailment", "neutral", "contradiction"]}
    torch.save({**checkpoint_config, "head_config": {**protocol["head"], "alignment": "softmax"},
                "model_state": initial, "step": 0}, output / "initial.pt")
    rows = read_rows(checked(protocol["prepared"]["dev"]))
    results = {}
    for arm in protocol["arms"]:
        name, alignment = arm["name"], arm["alignment"]
        arm_path = output / name
        arm_path.mkdir()
        head_config = {**protocol["head"], "alignment": alignment}
        torch.manual_seed(protocol["seed"])
        model = NLIModel(backbone_config, head_config)
        model.load_state_dict(initial, strict=True)
        model.cuda()
        before = arm_path / "before"
        before.mkdir()
        initial_metrics = evaluate(model, rows, before, pad_id=tokenizer.pad_token_id,
                                   cap=protocol["token_cap"], batch_size=protocol["evaluation"]["batch_size"])
        if initial_metrics["errors"]:
            raise ValueError("Initial NLI diagnostic had errors")
        training = train(model, checked(protocol["prepared"]["batches"]), protocol["training"], arm_path,
                         pad_id=tokenizer.pad_token_id, cap=protocol["token_cap"])
        torch.save({**checkpoint_config, "head_config": head_config,
                    "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                    "step": protocol["training"]["updates"]}, arm_path / "final.pt")
        after = arm_path / "after"
        after.mkdir()
        final_metrics = evaluate(model, rows, after, pad_id=tokenizer.pad_token_id,
                                 cap=protocol["token_cap"], batch_size=protocol["evaluation"]["batch_size"])
        results[name] = {"initial": initial_metrics, "final": final_metrics, "training": training,
                         "parameter_count": sum(p.numel() for p in model.parameters()),
                         "head_parameters": sum(p.numel() for p in model.verifier.parameters()),
                         "final_sha256": sha256(arm_path / "final.pt"), "otp_transfer_measured": False}
        write_json(output / "results.json", results)
        print(json.dumps({"arm": name, "result": results[name]}), flush=True)
        if final_metrics["errors"]:
            raise ValueError("Final NLI diagnostic had errors")
        del model
        torch.cuda.empty_cache()
    for path, digest in inputs.items():
        if sha256(path) != digest: raise ValueError(f"Input changed during warmup: {path}")
    for name, digest in sources.items():
        if sha256(Path(__file__).with_name(name)) != digest: raise ValueError(f"Source changed during warmup: {name}")
    result = {"complete": True, "arms": list(results), "input_sha256": inputs,
              "source_sha256": sources, "cpu_model_calls": 0, "otp_transfer_measured": False,
              "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", result)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, required=True)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--prepare", action="store_true")
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    if args.prepare:
        print(json.dumps(prepare(PROJECT / args.protocol)), flush=True)
        return
    if args.output is None: parser.error("--output is required for training")
    output = PROJECT / args.output
    if output.exists():
        raise ValueError("Run directory already exists; leave prior artifacts untouched")
    try:
        result = run(PROJECT / args.protocol, output)
    except Exception as error:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error)})
        raise
    print(json.dumps({"complete": result["complete"], "arms": result["arms"]}), flush=True)


if __name__ == "__main__":
    main()
