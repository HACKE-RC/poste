"""Prospective cohorts and exact frozen span inputs for retained-decoder tuning.

Only training rows enter this module. The original classifier's pre-hook captures
its actual byte/context pooling; no approximation or new crop labels are used.
"""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
import json
from pathlib import Path
import random

import torch

from .experiment import sha256, write_json
from .inference import load_checkpoint
from .schema import validate_row
from .train import span_targets


PARENT_SHA = "e95ba87a2761c91efc4093a8c29adc82930a6fdeeaeeae568a81c60c78215e00"
TEACHER_SHA = "ff3e0639ef06dbc5fa3b4e38b730bd902fa0e4da7030aff2066ca1a8d74d5da9"
SIDECAR_SHA = "dd01e4c902f84dab2f0708d89b570e85df096607e8799efe82d9b99d7aeebe19"
SOURCES = ("retained_decoder_data.py", "model.py", "pretrained.py", "inference.py", "schema.py",
           "source_alignment.py", "decoding.py", "windowing.py", "tokenization.py", "experiment.py", "train.py")


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in SOURCES}


def read_training(path):
    rows = [json.loads(line) for line in Path(path).read_text().splitlines() if line.strip()]
    for row in rows:
        validate_row(row)
        if row["split"] != "train":
            raise ValueError("Retained-decoder data must contain training rows only")
    if len({r["id"] for r in rows}) != len(rows):
        raise ValueError("Duplicate training IDs")
    return rows


def select_cohorts(old, teacher, *, groups=1000, auxiliary_rows=79):
    grouped = defaultdict(list)
    for row in old:
        grouped[row["scene_id"]].append(row)
    if any(len(rows) != 4 or {r["variant"] for r in rows} !=
           {"base", "value_substitution", "role_flip", "html"} for rows in grouped.values()):
        raise ValueError("Old training scenes must have all four original views")
    selected = random.Random(17).sample(sorted(grouped), groups)
    selected_set = set(selected)
    replay = [row for row in old if row["scene_id"] in selected_set]
    available = [row for row in old if row["scene_id"] not in selected_set and row["variant"] == "base" and row["spans"]]
    control = random.Random(29).sample(available, auxiliary_rows)
    admitted = [row for row in teacher if row["spans"]]
    if len(admitted) != auxiliary_rows:
        raise ValueError("Teacher nonempty cohort count differs from the protocol")
    result = {"common_replay": replay, "old_auxiliary_control": control, "audited_teacher_auxiliary": admitted}
    all_ids = [r["id"] for rows in result.values() for r in rows]
    if len(set(all_ids)) != len(all_ids):
        raise ValueError("Training cohorts overlap by ID")
    return result, selected


def cohort_summary(rows):
    return {"rows": len(rows), "empty_rows": sum(not row["spans"] for row in rows),
            "gold_spans": sum(len(row["spans"]) for row in rows),
            "purpose_counts": dict(Counter(span["purpose"] for row in rows for span in row["spans"])),
            "status_counts": dict(Counter(span["status"] for row in rows for span in row["spans"]))}


@torch.no_grad()
def encode_span_inputs(model, tokenizer, rows, *, device="cpu", batch_size=32):
    """Return exact original span_hidden inputs; encoder and old head stay eval."""
    if batch_size < 1:
        raise ValueError("Batch size must be positive")
    model.eval()
    result, maximum_error = [], 0.
    for start in range(0, len(rows), batch_size):
        batch_rows = rows[start:start + batch_size]
        batch = tokenizer.encode_batch([r["text"] for r in batch_rows], device=device)
        if bool((batch["attention_mask"].sum(1) > 512).any()):
            raise ValueError("Full training context exceeds the registered512-token limit")
        features = model.encode(batch)
        left, right, mask, purpose, status = span_targets(batch_rows, batch["metadata"], device)
        captured = []
        hook = model.span_hidden.register_forward_pre_hook(lambda _module, args: captured.append(args[0].detach()))
        try:
            actual = model.classify(features, left, right, mask)
        finally:
            hook.remove()
        if len(captured) != 1 or captured[0].shape[-1] != 256:
            raise ValueError("Expected one original256 span input capture")
        hidden = model.span_hidden(captured[0])
        for name, layer in (("purpose_logits", model.purpose), ("status_logits", model.status)):
            predicted = layer(hidden) * mask[:, :, None]
            difference = float((predicted - actual[name]).abs().max())
            maximum_error = max(maximum_error, difference)
            if difference != 0.:
                raise ValueError("Cached-input decoder differs from original classification")
        for index, row in enumerate(batch_rows):
            valid = mask[index]
            result.append({"id": row["id"], "features": captured[0][index, valid].float().cpu(),
                           "purpose": purpose[index, valid].cpu(), "status": status[index, valid].cpu()})
    return result, maximum_error


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--old-data", type=Path, default=Path("artifacts/dataset-v2/train.jsonl"))
    parser.add_argument("--teacher-data", type=Path, default=Path("artifacts/bedrock-render-admitted-v1/train.jsonl"))
    parser.add_argument("--backbone", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--protocol", type=Path, default=Path("experiments/retained_decoder_data_v3.json"))
    parser.add_argument("--selection", type=Path, required=True)
    parser.add_argument("--cache-output", type=Path)
    parser.add_argument("--device", default="cpu")
    args = parser.parse_args()
    torch.set_num_threads(4)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    inputs = {"old_data": {"path": str(args.old_data), "sha256": sha256(args.old_data)},
              "teacher_data": {"path": str(args.teacher_data), "sha256": sha256(args.teacher_data)},
              "teacher_sidecar": {"path": str(args.teacher_data.with_name("train.evidence.jsonl")),
                                  "sha256": sha256(args.teacher_data.with_name("train.evidence.jsonl"))},
              "protocol": {"path": str(args.protocol), "sha256": sha256(args.protocol)},
              "backbone": {"path": str(args.backbone / "best.pt"), "sha256": sha256(args.backbone / "best.pt")}}
    if (inputs["teacher_data"]["sha256"] != TEACHER_SHA or inputs["backbone"]["sha256"] != PARENT_SHA
            or inputs["teacher_sidecar"]["sha256"] != SIDECAR_SHA):
        raise ValueError("Registered teacher or initial model hash differs")
    before = source_hashes()
    teacher = read_training(args.teacher_data)
    annotations = [json.loads(line) for line in Path(inputs["teacher_sidecar"]["path"]).read_text().splitlines() if line.strip()]
    completeness = {r["id"]: r["candidate_annotations_complete"] for r in annotations}
    if (len(completeness) != len(annotations) or set(completeness) != {r["id"] for r in teacher}
            or any(value is not False for value in completeness.values())):
        raise ValueError("Teacher completeness contract differs; no annotation upgrades permitted")
    cohorts, groups = select_cohorts(read_training(args.old_data), teacher)
    model, tokenizer, checkpoint = load_checkpoint(args.backbone, args.device)
    for filename, expected in checkpoint["tokenizer_files"].items():
        inputs["tokenizer:" + filename] = {"path": str(args.backbone / filename), "sha256": expected}
    token_counts = {}
    for name, rows in cohorts.items():
        lengths = [len(tokenizer.encode(row["text"]).input_ids) for row in rows]
        token_counts[name] = {"max_tokens": max(lengths), "over512": sum(n > 512 for n in lengths)}
    selection = {"protocol": str(args.protocol), "input_hashes": inputs,
                 "source_sha256": before, "common_scene_ids": groups,
                 "teacher_annotation_completeness_by_id": completeness,
                 "cohorts": {name: {**cohort_summary(rows), "ids": [r["id"] for r in rows], **token_counts[name]}
                             for name, rows in cohorts.items()},
                 "full_context_gate_passed": not any(v["over512"] for v in token_counts.values()),
                 "training_or_evaluation_performed": False}
    if source_hashes() != before or any(sha256(info["path"]) != info["sha256"] for info in inputs.values()):
        raise ValueError("Source or input changed during preflight")
    if args.selection.exists():
        stored = json.loads(args.selection.read_text())
        if stored != selection:
            raise ValueError("Frozen cohort preflight differs; never overwrite it")
    else:
        write_json(args.selection, selection)
    if not selection["full_context_gate_passed"]:
        raise ValueError("Protocol needs amendment: at least one selected full message exceeds512tokens")
    if args.cache_output:
        if args.cache_output.exists():
            raise ValueError("Cache output exists")
        cached, errors = {}, {}
        for name, rows in cohorts.items():
            cached[name], errors[name] = encode_span_inputs(model, tokenizer, rows, device=args.device)
        if source_hashes() != before or any(sha256(info["path"]) != info["sha256"] for info in inputs.values()):
            raise ValueError("Source or input changed during extraction")
        args.cache_output.parent.mkdir(parents=True, exist_ok=True)
        torch.save({"selection_sha256": sha256(args.selection), "inputs": inputs, "source_sha256": before,
                    "cohorts": cached, "cached_decoder_max_abs_error": errors}, args.cache_output)
    print({name: {k: value for k, value in info.items() if k != "ids"} for name, info in selection["cohorts"].items()})


if __name__ == "__main__":
    main()
