"""Native TRAIN-derived QA warmup with a cached-state paired-span pointer.

This is a capacity/transfer prerequisite, not official SQuAD evaluation or a
Splinter reproduction. No OTP targets enter the native QA objective.
"""
from __future__ import annotations

import argparse
from collections import Counter
import hashlib
from importlib.metadata import version
import json
from pathlib import Path
import shutil
import time

import torch
from torch import nn
from transformers import AutoConfig, AutoModel

from . import semantic_otp_transfer as base
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .pretrained import EttinTokenizer
from .semantic_nli_train import select_exposures
from .semantic_span_pointer import SemanticSpanPointer, marginal_nll

PROJECT = base.PROJECT
MODEL_KIND = "semantic_qa_pointer_v1"
SOURCES = (*base.SOURCES, "semantic_qa_train.py", "semantic_qa_data.py", "semantic_span_pointer.py",
           "semantic_nli_train.py", "semantic_verifier.py")


def validate_pair(row, source_cap=512, query_cap=128, bos_id=None):
    """Validate frozen exact pair labels, never promote plausible answers."""
    if type(row["is_impossible"]) is not bool or type(row["null_target"]) is not bool or row["null_target"] != row["is_impossible"]:
        raise ValueError("Explicit native impossible label required")
    for name, cap in (("source", source_cap), ("query", query_cap)):
        ids, offsets = row[name + "_input_ids"], row[name + "_token_offsets"]
        specials = row[name + "_special_tokens_mask"]
        if (not 2 <= len(ids) <= cap or len(ids) != len(offsets)
                or len(specials) != len(ids) or any(s not in (0, 1) for s in specials)
                or any(type(i) is not int or i < 0 for i in ids)):
            raise ValueError("Invalid whole-source/question tokenization")
    if (row["source_token_offsets"][0] != [0, 0] or row["source_special_tokens_mask"][0] != 1
            or (bos_id is not None and row["source_input_ids"][0] != bos_id)):
        raise ValueError("NULL must be contextual source BOS at index0")
    content, endpoints = row["source_content_offsets"], row["source_endpoint_mask"]
    expected_mask = [e > s and not special for (s, e), special in zip(content, row["source_special_tokens_mask"], strict=True)]
    if len(content) != len(row["source_input_ids"]) or endpoints != expected_mask:
        raise ValueError("Source-only content endpoint mask differs")
    if bool(row["answers"]) == row["is_impossible"]:
        raise ValueError("Require paired positive annotations XOR explicit impossible")
    seen = set()
    for answer in row["answers"]:
        start, end = answer["token_start"], answer["token_end_exclusive"]
        cs, ce = answer["answer_start"], answer["answer_end"]
        if (not answer["token_boundary_exact"] or not 0 < start < end <= len(row["source_input_ids"])
                or content[start][0] != cs or content[end - 1][1] != ce
                or any(row["source_special_tokens_mask"][start:end])
                or row["context"][cs:ce] != answer["text"] or (start, end) in seen):
            raise ValueError("Answer is not an exact distinct source-token interval")
        overlap = [i for i, (s, e) in enumerate(content) if endpoints[i] and s < ce and e > cs]
        if not overlap or (start, end) != (min(overlap), max(overlap) + 1):
            raise ValueError("Answer does not include its full overlapping Unicode piece group")
        seen.add((start, end))


def prepare(protocol_path):
    protocol = json.loads(protocol_path.read_text())
    destination = PROJECT / protocol["prepared_path"]
    if destination.exists():
        raise ValueError("Never replace registered QA preparation")
    inputs = {str(protocol_path): sha256(protocol_path)}
    for spec in (protocol["initialization"], *protocol["data"].values()):
        inputs[str(PROJECT / spec["path"])] = spec["sha256"]
    base.verify(inputs)
    data_manifest = json.loads((PROJECT / protocol["data"]["manifest"]["path"]).read_text())
    if data_manifest.get("complete") is not True or data_manifest["native_split"] != "train" or data_manifest["official_dev_test_read"]:
        raise ValueError("Require completed native TRAIN-only preparation")
    inputs.update(data_manifest["input_sha256"])
    for path in (PROJECT / protocol["tokenizer_path"]).rglob("*"):
        if path.is_file():
            if data_manifest["tokenizer"]["files_sha256"].get(str(path)) != sha256(path):
                raise ValueError("Tokenizer changed after native QA preparation")
            inputs[str(path)] = sha256(path)
    base.verify(inputs)
    token = EttinTokenizer.load(PROJECT / protocol["tokenizer_path"]).tokenizer
    bos_id = token.bos_token_id if token.bos_token_id is not None else token.cls_token_id
    if bos_id is None:
        raise ValueError("Pinned tokenizer lacks source BOS")
    train = read_rows(PROJECT / protocol["data"]["train"]["path"])
    dev = read_rows(PROJECT / protocol["data"]["dev"]["path"])
    for key in ("group_id", "source_article_index", "normalized_context_sha256"):
        if {r[key] for r in train} & {r[key] for r in dev}:
            raise ValueError("Native QA train/dev grouping overlap: " + key)
    if len({r["id"] for r in train + dev}) != len(train) + len(dev):
        raise ValueError("Duplicate train/dev source IDs")
    for row in train + dev:
        validate_pair(row, protocol["source_cap"], protocol["query_cap"], bos_id)
    dev = sorted(dev, key=lambda r: hashlib.sha256(f"{protocol['seed']}:{r['id']}".encode()).hexdigest())[:protocol["evaluation"]["dev_rows"]]
    if len(dev) != protocol["evaluation"]["dev_rows"]:
        raise ValueError("Insufficient native training-derived diagnostic pairs")
    recipe = protocol["training"]
    schedule = list(select_exposures(train, updates=recipe["updates"], batch_size=recipe["batch_size"], seed=protocol["seed"]))
    source_tokens = query_tokens = padded = 0
    labels, unique = Counter(), set()
    for batch in schedule:
        rows = batch["rows"]
        source_tokens += sum(len(r["source_input_ids"]) for r in rows)
        query_tokens += sum(len(r["query_input_ids"]) for r in rows)
        padded += len(rows) * sum(max(len(r[side + "_input_ids"]) for r in rows) for side in ("source", "query"))
        labels.update("impossible" if r["is_impossible"] else "answerable" for r in rows)
        unique.update(r["id"] for r in rows)
    sources = {str(Path(__file__).with_name(n)): sha256(Path(__file__).with_name(n)) for n in SOURCES}
    base.verify(inputs | sources)
    destination.mkdir(parents=True)
    write_rows(destination / "batches.jsonl", [{"step": b["step"], "ids": [r["id"] for r in b["rows"]]} for b in schedule])
    write_rows(destination / "dev.jsonl", dev)
    for name in ("batches.jsonl", "dev.jsonl"):
        inputs[str(destination / name)] = sha256(destination / name)
    manifest = {"protocol_sha256": sha256(protocol_path), "input_sha256": inputs, "source_sha256": sources,
                "versions": {k: version(k) for k in ("torch", "transformers", "tokenizers", "numpy")},
                "scheduled_pairs": recipe["updates"] * recipe["batch_size"], "unique_training_pairs": len(unique),
                "source_tokens": source_tokens, "query_tokens": query_tokens, "padded_tokens": padded,
                "label_counts": dict(labels), "diagnostic_pairs": len(dev), "bos_id": bos_id, "pad_id": token.pad_token_id,
                "license": data_manifest["license"], "model_calls": 0}
    write_json(destination / "manifest.json", manifest)
    return manifest


class QAModel(nn.Module):
    def __init__(self, backbone_config, head_config):
        super().__init__()
        config = dict(backbone_config)
        kind = config.pop("model_type")
        self.backbone = AutoModel.from_config(AutoConfig.for_model(kind, **config), attn_implementation="sdpa")
        self.pointer = SemanticSpanPointer(**head_config)

    def forward(self, inputs):
        source = self.backbone(input_ids=inputs["source_ids"], attention_mask=inputs["source_mask"]).last_hidden_state
        query = self.backbone(input_ids=inputs["query_ids"], attention_mask=inputs["query_mask"]).last_hidden_state
        return self.pointer(source, query[:, None], inputs["source_mask"], inputs["query_mask"][:, None],
                            inputs["token_mask"], inputs["null_index"])


def collate(rows, pad_id, *, source_cap=512, query_cap=128, bos_id=None, device="cuda"):
    if not rows:
        raise ValueError("Empty native QA batch")
    for row in rows:
        validate_pair(row, source_cap, query_cap, bos_id)
    inputs = {}
    for side in ("source", "query"):
        length = max(len(r[side + "_input_ids"]) for r in rows)
        ids = torch.full((len(rows), length), pad_id, dtype=torch.long)
        mask = torch.zeros_like(ids, dtype=torch.bool)
        for i, row in enumerate(rows):
            sequence = row[side + "_input_ids"]
            ids[i, :len(sequence)] = torch.tensor(sequence)
            mask[i, :len(sequence)] = True
        inputs[side + "_ids"], inputs[side + "_mask"] = ids.to(device), mask.to(device)
    token_mask = torch.zeros_like(inputs["source_mask"], device="cpu")
    for i, row in enumerate(rows):
        token_mask[i, :len(row["source_input_ids"])] = torch.tensor(row["source_endpoint_mask"])
    inputs["token_mask"] = token_mask.to(device)
    inputs["null_index"] = torch.zeros(len(rows), dtype=torch.long, device=device)
    count = max(len(r["answers"]) for r in rows)
    starts = torch.zeros(len(rows), 1, count, dtype=torch.long)
    ends, mask = torch.zeros_like(starts), torch.zeros_like(starts, dtype=torch.bool)
    for i, row in enumerate(rows):
        for j, answer in enumerate(row["answers"]):
            starts[i, 0, j], ends[i, 0, j], mask[i, 0, j] = answer["token_start"], answer["token_end_exclusive"] - 1, True
    targets = {"starts": starts.to(device), "ends": ends.to(device), "answer_mask": mask.to(device),
               "is_impossible": torch.tensor([[r["is_impossible"]] for r in rows], dtype=torch.bool, device=device)}
    return inputs, targets


def ordered_argmax(output):
    """O(L) exact ordered interval maximum. NULL wins ties; earliest endpoints."""
    if not bool(output.pair_valid.all()):
        raise ValueError("Invalid source/question pair")
    end = output.end.double().masked_fill(~output.token_mask[:, None], -torch.inf)
    start = output.start.double().masked_fill(~output.token_mask[:, None], -torch.inf)
    suffix, reverse_indices = end.flip(-1).cummax(-1)
    suffix, end_index = suffix.flip(-1), end.shape[-1] - 1 - reverse_indices.flip(-1)
    scores = start + suffix
    starts = scores.argmax(-1)
    best = scores.gather(-1, starts[..., None]).squeeze(-1)
    ends = end_index.gather(-1, starts[..., None]).squeeze(-1)
    null = output.null.double() >= best
    return null, starts, ends, torch.where(null, output.null.double(), best)


def score_record(row, predicted):
    record = {"id": row["id"], "group_id": row["group_id"], "is_impossible": row["is_impossible"],
              "gold_answers": row["answers"], "predicted": predicted, "error": None}
    if predicted["is_null"]:
        record.update(token_exact=row["is_impossible"], char_exact=row["is_impossible"], text_exact=row["is_impossible"])
    else:
        start, end = predicted["token_start"], predicted["token_end_inclusive"]
        cs, ce = row["source_content_offsets"][start][0], row["source_content_offsets"][end][1]
        if not 0 <= cs < ce <= len(row["context"]):
            raise ValueError("Predicted span cannot copy exact source text")
        predicted.update(char_start=cs, char_end=ce, text=row["context"][cs:ce])
        record.update(token_exact=any(start == a["token_start"] and end + 1 == a["token_end_exclusive"] for a in row["answers"]),
                      char_exact=any(cs == a["answer_start"] and ce == a["answer_end"] for a in row["answers"]),
                      text_exact=any(predicted["text"] == a["text"] for a in row["answers"]))
    return record


def summarize(records, expected_ids):
    if len(records) != len(expected_ids) or [r["id"] for r in records] != expected_ids or len(set(expected_ids)) != len(expected_ids):
        raise ValueError("Incomplete/duplicate native QA diagnostic accounting")
    groups = {}
    for key, subset in (("all", records), ("answerable", [r for r in records if not r["is_impossible"]]),
                        ("impossible", [r for r in records if r["is_impossible"]])):
        errors = sum(bool(r.get("error")) for r in subset)
        groups[key] = {"attempted": len(subset), "scored": len(subset) - errors, "errors": errors,
                       **{k: sum(not r.get("error") and bool(r.get(k)) for r in subset) for k in ("token_exact", "char_exact", "text_exact")},
                       "predicted_null": sum(not r.get("error") and r["predicted"]["is_null"] for r in subset)}
    return {"groups": groups, "scope": "Strict annotated occurrence/text and native NULL on TRAIN-derived held groups; not official SQuAD EM/F1"}


def evaluate(model, rows, output, manifest, protocol):
    output.mkdir()
    model.eval()
    records = []
    with (output / "attempts.jsonl").open("x") as trace, torch.inference_mode():
        for offset in range(0, len(rows), protocol["evaluation"]["batch_size"]):
            chunk = rows[offset:offset + protocol["evaluation"]["batch_size"]]
            trace.write(json.dumps({"event": "attempt", "ids": [r["id"] for r in chunk]}) + "\n")
            trace.flush()
            try:
                inputs, _ = collate(chunk, manifest["pad_id"], bos_id=manifest["bos_id"])
                result = model(inputs)
                nulls, starts, ends, scores = [t[:, 0].cpu().tolist() for t in ordered_argmax(result)]
                completed = [score_record(row, {"is_null": null, "token_start": None if null else start,
                             "token_end_inclusive": None if null else end, "score": score})
                             for row, null, start, end, score in zip(chunk, nulls, starts, ends, scores, strict=True)]
            except Exception as exc:
                completed = [{"id": r["id"], "group_id": r["group_id"], "is_impossible": r["is_impossible"],
                              "predicted": None, "error": f"{type(exc).__name__}: {exc}"} for r in chunk]
            records.extend(completed)
            trace.write(json.dumps({"event": "complete", "rows": len(chunk), "errors": sum(bool(r["error"]) for r in completed)}) + "\n")
            trace.flush()
    summary = summarize(records, [r["id"] for r in rows])
    write_rows(output / "predictions.jsonl", records)
    write_json(output / "metrics.json", summary)
    return summary


def train(model, batches, rows_by_id, recipe, manifest, output, seed, smoke):
    optimizer = torch.optim.AdamW([{"params": model.backbone.parameters(), "lr": recipe["encoder_learning_rate"]},
                                   {"params": model.pointer.parameters(), "lr": recipe["head_learning_rate"]}],
                                  betas=(.9, .999), eps=1e-8, weight_decay=recipe["weight_decay"])
    peaks = [g["lr"] for g in optimizer.param_groups]
    model.train()
    torch.cuda.reset_peak_memory_stats()
    torch.cuda.synchronize()
    started, completed, pairs, source_tokens, query_tokens, padded = time.perf_counter(), 0, 0, 0, 0, 0
    with (output / "steps.jsonl").open("x") as trace:
        for schedule in batches[:2] if smoke else batches:
            step = schedule["step"]
            if step != completed + 1 or time.perf_counter() - started > recipe["wall_cap_seconds"]:
                raise ValueError("Invalid schedule or exhausted registered train budget")
            rows = [rows_by_id[key] for key in schedule["ids"]]
            if len(rows) != recipe["batch_size"]:
                raise ValueError("Incomplete registered batch")
            trace.write(json.dumps({"event": "attempt", "step": step, "ids": schedule["ids"]}) + "\n")
            trace.flush()
            inputs, targets = collate(rows, manifest["pad_id"], bos_id=manifest["bos_id"])
            torch.manual_seed(seed + step)
            scale = base.lr_scale(step, recipe["updates"], recipe["warmup_updates"])
            for group, peak in zip(optimizer.param_groups, peaks, strict=True): group["lr"] = peak * scale
            optimizer.zero_grad(set_to_none=True)
            result = model(inputs)
            loss = marginal_nll(result, **targets)
            if not torch.isfinite(loss):
                raise ValueError("Nonfinite native QA objective")
            loss.backward()
            smoke_gradients = {}
            if smoke:
                for name, module in (("backbone", model.backbone), ("pointer", model.pointer)):
                    values = [p.grad.detach().float().square().sum() for p in module.parameters() if p.grad is not None]
                    magnitude = float(torch.stack(values).sum().sqrt()) if values else 0.
                    if not 0 < magnitude < float("inf"):
                        raise ValueError("Nonfinite/zero smoke gradient group: " + name)
                    smoke_gradients[name] = magnitude
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
            optimizer.step()
            active = {side: int(inputs[side + "_mask"].sum()) for side in ("source", "query")}
            capacity = sum(inputs[side + "_mask"].numel() for side in ("source", "query"))
            completed += 1
            pairs += len(rows)
            source_tokens += active["source"]
            query_tokens += active["query"]
            padded += capacity
            record = {"event": "complete", "step": step, "pairs": len(rows), "source_tokens": active["source"],
                      "query_tokens": active["query"], "padded_tokens": capacity, "loss": float(loss.detach()),
                      "gradient_norm": float(norm), "learning_rates": [g["lr"] for g in optimizer.param_groups]}
            if smoke: record["gradient_groups"] = smoke_gradients
            trace.write(json.dumps(record, allow_nan=False) + "\n")
            trace.flush()
            if step == 1 or smoke or step % 250 == 0: print(json.dumps(record), flush=True)
    torch.cuda.synchronize()
    elapsed = time.perf_counter() - started
    if completed != (2 if smoke else recipe["updates"]) or elapsed > recipe["wall_cap_seconds"]:
        raise ValueError("Incomplete or over-budget native QA training")
    if not smoke and any(actual != manifest[key] for key, actual in (("source_tokens", source_tokens), ("query_tokens", query_tokens), ("padded_tokens", padded))):
        raise ValueError("Registered source/question exposure changed")
    return {"completed_updates": completed, "attempted_pairs": pairs, "completed_pairs": pairs,
            "source_tokens": source_tokens, "query_tokens": query_tokens, "padded_tokens": padded,
            "source_encoder_calls": completed, "question_encoder_calls": completed, "head_calls": completed,
            "seconds": elapsed, "peak_allocated_bytes": torch.cuda.max_memory_allocated()}


def run(protocol_path, output, smoke=False):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require unused output path and CUDA, no CPU model inference")
    protocol = json.loads(protocol_path.read_text())
    prepared = PROJECT / protocol["prepared_path"]
    manifest = json.loads((prepared / "manifest.json").read_text())
    if manifest["protocol_sha256"] != sha256(protocol_path):
        raise ValueError("Protocol changed after data freeze")
    frozen = manifest["input_sha256"] | manifest["source_sha256"] | {str(prepared / "manifest.json"): sha256(prepared / "manifest.json")}
    base.verify(frozen)
    if any(version(k) != v for k, v in manifest["versions"].items()):
        raise ValueError("Prepared runtime versions differ")
    saved = torch.load(PROJECT / protocol["initialization"]["path"], map_location="cpu", weights_only=True)
    config = saved["model_config"]["ettin"]["hf_config"]
    original = {k.removeprefix("backbone."): v for k, v in saved["model_state"].items() if k.startswith("backbone.")}
    torch.manual_seed(protocol["seed"])
    model = QAModel(config, protocol["head"])
    model.backbone.load_state_dict(original, strict=True)
    if base.digest_state(model.backbone.state_dict()) != base.digest_state(original):
        raise ValueError("Actual initial encoder differs from clean foundation")
    output.mkdir(parents=True)
    (output / "sources").mkdir()
    for path in manifest["source_sha256"]: shutil.copyfile(path, output / "sources" / Path(path).name)
    shutil.copytree(PROJECT / protocol["tokenizer_path"], output / "tokenizer")
    write_json(output / "config.json", {"protocol": protocol, "preparation": manifest, "code_state": code_state(),
               "smoke": smoke, "initial_backbone_sha256": base.digest_state(original), "gpu": torch.cuda.get_device_name(),
               "parameters": sum(p.numel() for p in model.parameters()), "pointer_parameters": sum(p.numel() for p in model.pointer.parameters()),
               "cpu_model_calls": 0, "runtime": {"matmul_precision": torch.get_float32_matmul_precision(),
               "cuda_matmul_tf32": torch.backends.cuda.matmul.allow_tf32, "cudnn_tf32": torch.backends.cudnn.allow_tf32}})
    def checkpoint(step):
        return {"model_kind": MODEL_KIND, "backbone_config": config, "head_config": protocol["head"],
                "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()}, "step": step,
                "initial_encoder_sha256": protocol["initialization"]["sha256"], "protocol_sha256": sha256(protocol_path),
                "label_semantics": "Paired exact token answers; native explicit impossible only NULL", "null_index": 0}
    torch.save(checkpoint(0), output / "initial.pt")
    model.cuda()
    results = {}
    if not smoke:
        dev = read_rows(prepared / "dev.jsonl")
        results["initial"] = evaluate(model, dev, output / "before", manifest, protocol)
    rows = read_rows(PROJECT / protocol["data"]["train"]["path"])
    results["training"] = train(model, read_rows(prepared / "batches.jsonl"), {r["id"]: r for r in rows},
                                protocol["training"], manifest, output, protocol["seed"], smoke)
    if not smoke:
        torch.save(checkpoint(protocol["training"]["updates"]), output / "final.pt")
        results["final"] = evaluate(model, dev, output / "after", manifest, protocol)
    write_json(output / "results.json", results)
    base.verify(frozen)
    base.verify({str(output / "sources" / Path(p).name): h for p, h in manifest["source_sha256"].items()})
    errors = sum(results[key]["groups"]["all"]["errors"] for key in ("initial", "final") if key in results)
    completion = {"complete": not errors, "smoke": smoke, "evaluation_errors": errors, "cpu_model_calls": 0,
                  "otp_transfer_measured": False, "source_inputs_unchanged": True,
                  "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", completion)
    return completion


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/semantic_qa_warmup_v1.json"))
    parser.add_argument("--prepare", action="store_true")
    parser.add_argument("--smoke", action="store_true")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    if args.prepare:
        result = prepare(PROJECT / args.protocol)
        print(json.dumps({k: result[k] for k in ("scheduled_pairs", "source_tokens", "query_tokens", "diagnostic_pairs", "model_calls")}))
        return
    if args.output is None: parser.error("--output is required")
    output = PROJECT / args.output
    if output.exists(): parser.error("Output exists; preserve the previous attempt")
    try:
        result = run(PROJECT / args.protocol, output, args.smoke)
    except Exception as exc:
        if output.exists(): write_json(output / "failure.json", {"complete": False, "error": f"{type(exc).__name__}: {exc}"})
        raise
    print(json.dumps({k: result[k] for k in ("complete", "smoke", "evaluation_errors")}))
    if not result["complete"]: raise SystemExit(1)


if __name__ == "__main__":
    main()
