"""Fixed four-cell CUDA experiment: readout route crossed with fresh values."""
from __future__ import annotations

import argparse
from dataclasses import asdict
import json
from pathlib import Path
import time

import torch

from .experiment import read_rows, sha256, write_json, write_rows
from .relational_pretrain_model import MODEL_KIND as RAW_KIND, ScratchConfig, ScratchModel, ScratchTokenizer
from .relational_transfer_model import MODEL_KIND as SEMANTIC_KIND, TransferModel
from .relational_transfer_data import fresh_exposure_programs
from .relational_pretrain_train import (
    PROJECT, _gpu_snapshot, _sources, flatten_programs, forward_loss,
    prepare_tensors, scheduled_programs, select_batch,
)
from .relational_pretrain_transfer_probe import evaluate_condition, summarize_oracle

ARMS = ("raw_fixed", "raw_fresh", "semantic_fixed", "semantic_fresh")


def move(batch, device="cuda"):
    return {k: v.to(device) if isinstance(v, torch.Tensor) else v for k, v in batch.items()}


def gate_results(results):
    data = {}
    for readout in ("raw", "semantic"):
        fixed, fresh = (results[readout + "_" + exposure]["evaluation"] for exposure in ("fixed", "fresh"))
        gain = fresh["values_only"]["actual"]["exact_actions"] - fixed["values_only"]["actual"]["exact_actions"]
        errors = sum(r["actual"]["errors"] + r["oracle"]["errors"] for r in fresh.values())
        data[readout] = {"values_gain": gain, "original_retained": fresh["original"]["actual"]["exact_actions"],
                         "errors": errors, "passed": gain >= 16 and fresh["original"]["actual"]["exact_actions"] >= 120 and errors == 0}
    raw, semantic = results["raw_fresh"]["evaluation"], results["semantic_fresh"]["evaluation"]
    differences = {key: semantic[key]["actual"]["exact_actions"] - raw[key]["actual"]["exact_actions"]
                   for key in ("values_only", "original", "dev")}
    errors = sum(r["actual"]["errors"] + r["oracle"]["errors"] for r in semantic.values())
    return {"data": data, "architecture": {"semantic_minus_raw_fresh": differences, "errors": errors,
             "passed": differences["values_only"] > 0 and differences["original"] >= -2 and differences["dev"] >= -2 and errors == 0}}


def paired_differences(left, right):
    a, b = {r["id"]: r for r in left}, {r["id"]: r for r in right}
    if len(a) != len(left) or len(b) != len(right) or a.keys() != b.keys():
        raise ValueError("Paired diagnostic IDs differ")
    return {"attempted": len(a), "wins": sum(not a[k]["exact_action"] and b[k]["exact_action"] for k in a),
            "losses": sum(a[k]["exact_action"] and not b[k]["exact_action"] for k in a)}


def run(output):
    if output.exists():
        raise ValueError("Output exists; preserve previous attempts")
    if not torch.cuda.is_available():
        raise RuntimeError("CUDA required; no CPU fallback")
    output.mkdir(parents=True)
    protocol_path = PROJECT / "experiments/relational_transfer_factorial_v2.json"
    protocol = json.loads(protocol_path.read_text())
    recipe = protocol["training"]
    if protocol["name"] != "relational_transfer_factorial_v2" or tuple(protocol["arms"]) != ARMS:
        raise ValueError("Unexpected fixed factorial protocol")
    parent = PROJECT / "runs/relational-pretrain-v1-canary"
    probes = PROJECT / "runs/relational-pretrain-v1-transfer"
    parent_config = json.loads((parent / "config.json").read_text())
    input_hashes = {str(protocol_path): sha256(protocol_path), str(parent / "config.json"): sha256(parent / "config.json")}
    for name, digest in parent_config["data_and_tokenizer_sha256"].items():
        if sha256(parent / name) != digest:
            raise ValueError("Frozen v1 source or tokenizer changed")
        input_hashes[str(parent / name)] = digest
    if sha256(parent / "initial.pt") != parent_config["initial_sha256"]:
        raise ValueError("Random initialization changed")
    input_hashes[str(parent / "initial.pt")] = parent_config["initial_sha256"]
    sources = _sources()
    for name in ("relational_transfer_train.py", "relational_transfer_data.py", "relational_transfer_model.py",
                 "relational_pretrain_transfer_probe.py"):
        sources[name] = sha256(Path(__file__).parent / name)
    (output / "sources").mkdir()
    for name in sources:
        (output / "sources" / name).write_bytes((Path(__file__).parent / name).read_bytes())
    programs = read_rows(parent / "train.programs.jsonl")
    if len(programs) != 64:
        raise ValueError("Expected64 frozen programs")
    rows = flatten_programs(programs)
    tokenizer = ScratchTokenizer.load(parent / "tokenizer")
    schedule = scheduled_programs(64, 400, 8, 17)
    if [r["program_indices"] for r in read_rows(parent / "schedule.jsonl")] != schedule:
        raise ValueError("V1 program schedule differs")
    # Materialize every actual fresh realization before any model construction.
    fresh_rows = []
    with (output / "fresh-batches.jsonl").open("w") as stream:
        for step, indices in enumerate(schedule, 1):
            changed = fresh_exposure_programs([programs[i] for i in indices], step=step, seed=17)
            current = flatten_programs(changed)
            fresh_rows.append(current)
            stream.write(json.dumps({"step": step, "program_indices": indices, "rows": current}, ensure_ascii=False) + "\n")
    fixed_batch, fixed_targets = prepare_tensors(tokenizer, rows)
    # Source preprocessing is outside both paired training timings.
    fresh_prepared = [prepare_tensors(tokenizer, batch_rows) for batch_rows in fresh_rows]
    fresh_hash = sha256(output / "fresh-batches.jsonl")
    config = {"protocol_sha256": sha256(protocol_path), "input_sha256": input_hashes, "source_sha256": sources,
              "fresh_batches_sha256": fresh_hash, "schedule": schedule, "gpu_before": _gpu_snapshot(),
              "precision": "FP32", "device": "cuda", "recipe": recipe, "equality_model_used": False,
              "source_matching": "Same semantic programs/steps; exact paired fresh realizations shared. Token counts/FLOPs differ.",
              "model_config": asdict(ScratchConfig()), "cpu_inference": False}
    write_json(output / "config.json", config)
    initial = torch.load(parent / "initial.pt", map_location="cpu", weights_only=True)["model_state"]
    results = {}
    for arm in ARMS:
        directory = output / arm
        directory.mkdir()
        torch.manual_seed(17)
        factory = TransferModel if arm.startswith("semantic") else ScratchModel
        model = factory(ScratchConfig()).to("cuda").train()
        model.load_state_dict(initial, strict=True)
        if not all(p.requires_grad for p in model.parameters()):
            raise ValueError("All model parameters must remain trainable")
        optimizer = torch.optim.AdamW(model.parameters(), lr=recipe["learning_rate"], betas=tuple(recipe["betas"]),
                                      eps=recipe["epsilon"], weight_decay=recipe["weight_decay"])
        fixed_gpu = move(fixed_batch), move(fixed_targets)
        tokens, bytes_seen = 0, 0
        torch.cuda.reset_peak_memory_stats()
        torch.cuda.synchronize()
        started = time.perf_counter()
        with (directory / "steps.jsonl").open("w") as trace:
            for step, indices in enumerate(schedule, 1):
                if time.perf_counter() - started >= recipe["wall_cap_seconds_per_arm"]:
                    raise TimeoutError(f"{arm} wall budget reached")
                if arm.endswith("fresh"):
                    batch, labels = (move(item) for item in fresh_prepared[step - 1])
                    ids = [r["id"] for r in fresh_rows[step - 1]]
                else:
                    batch, labels, row_indices = select_batch(*fixed_gpu, indices)
                    ids = [rows[i]["id"] for i in row_indices]
                optimizer.zero_grad(set_to_none=True)
                total, terms = forward_loss(model, batch, labels, relational=False)
                total.backward()
                norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
                optimizer.step()
                ntokens, nbytes = int(batch["attention_mask"].sum()), int(batch["byte_mask"].sum())
                tokens += ntokens
                bytes_seen += nbytes
                record = {"step": step, "view_ids": ids, "source_tokens": ntokens, "source_bytes": nbytes,
                          "losses": {k: float(v.detach()) for k, v in terms.items()}, "gradient_norm": float(norm)}
                trace.write(json.dumps(record, allow_nan=False) + "\n")
                trace.flush()
                if step == 1 or step % 100 == 0:
                    print(json.dumps({"arm": arm, "step": step, "loss": record["losses"]["total"]}), flush=True)
        torch.cuda.synchronize()
        elapsed = time.perf_counter() - started
        if elapsed > recipe["wall_cap_seconds_per_arm"]:
            raise TimeoutError(f"{arm} exceeded its wall budget")
        torch.save({"model_kind": SEMANTIC_KIND if arm.startswith("semantic") else RAW_KIND,
                    "model_config": asdict(model.config), "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                    "arm": arm, "step": 400, "protocol_sha256": config["protocol_sha256"],
                    "initial_sha256": parent_config["initial_sha256"]}, directory / "final.pt")
        results[arm] = {"steps": 400, "parameters": sum(p.numel() for p in model.parameters()),
                        "training_seconds": elapsed, "source_tokens": tokens, "source_bytes": bytes_seen,
                        "peak_allocated_bytes": torch.cuda.max_memory_allocated(), "final_sha256": sha256(directory / "final.pt"),
                        "steps_sha256": sha256(directory / "steps.jsonl"), "evaluation": {}}
        write_json(directory / "training.json", results[arm])
        del model, optimizer, fixed_gpu
    # Every finalist is now fixed. Reuse identical, already viewed diagnostic sources.
    probe_plan = json.loads((probes / "plan.json").read_text())
    condition_rows = {}
    for condition, digest in probe_plan["condition_sha256"].items():
        path = probes / (condition + ".jsonl")
        if sha256(path) != digest:
            raise ValueError("Frozen diagnostic source changed")
        input_hashes[str(path)] = digest
        condition_rows[condition] = read_rows(path)
    condition_rows["dev"] = read_rows(parent / "dev.jsonl")
    if sum(map(len, condition_rows.values())) != 1216:
        raise ValueError("Expected1216 diagnostic source views per arm")
    for arm in ARMS:
        factory = TransferModel if arm.startswith("semantic") else ScratchModel
        model = factory(ScratchConfig()).to("cuda").eval()
        saved = torch.load(output / arm / "final.pt", map_location="cpu", weights_only=True)
        model.load_state_dict(saved["model_state"], strict=True)
        for condition, diagnostic_rows in condition_rows.items():
            actual, oracle, calls = evaluate_condition(model, tokenizer, diagnostic_rows)
            write_json(output / arm / (condition + ".actions.json"), actual)
            write_rows(output / arm / (condition + ".oracle.jsonl"), oracle)
            summary = {"actual": actual["summary"], "oracle": summarize_oracle(oracle), "encoder_batches": calls}
            results[arm]["evaluation"][condition] = summary
            print(json.dumps({"arm": arm, "condition": condition, "actions": actual["summary"]["exact_actions"],
                  "purpose": summary["oracle"]["purpose_correct"], "status": summary["oracle"]["status_correct"],
                  "errors": actual["summary"]["errors"]}), flush=True)
        del model
    pairs = {}
    for left, right in (("raw_fixed", "raw_fresh"), ("semantic_fixed", "semantic_fresh"), ("raw_fresh", "semantic_fresh")):
        pairs[left + "_to_" + right] = {}
        for condition in condition_rows:
            records = [json.loads((output / arm / (condition + ".actions.json")).read_text())["records"] for arm in (left, right)]
            pairs[left + "_to_" + right][condition] = paired_differences(*records)
    for name, digest in input_hashes.items():
        if sha256(Path(name)) != digest:
            raise ValueError("Frozen input changed")
    for name, digest in sources.items():
        if sha256(Path(__file__).parent / name) != digest or sha256(output / "sources" / name) != digest:
            raise ValueError("Source changed")
    if sha256(output / "fresh-batches.jsonl") != fresh_hash:
        raise ValueError("Frozen fresh batches changed")
    completion = {"complete": True, "results": results, "gates": gate_results(results), "paired": pairs,
                  "input_sha256": input_hashes, "source_inputs_unchanged": True, "protocol_sha256": config["protocol_sha256"],
                  "gpu_after": _gpu_snapshot(), "expected_source_views": 4864,
                  "scope": "One-seed reused transfer diagnostics; no untouched benchmark or CPU deployment claim"}
    write_json(output / "completion.json", completion)
    return completion


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    output = args.output if args.output.is_absolute() else PROJECT / args.output
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    try:
        result = run(output)
    except Exception as error:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error),
                "completed_checkpoints": [str(p.relative_to(output)) for p in output.glob("*/final.pt")]})
        raise
    print(json.dumps({"complete": True, "gates": result["gates"]}), flush=True)


if __name__ == "__main__":
    main()
