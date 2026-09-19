"""Registered V10 core16 plus extra4 training; original model and decoder retained."""
from __future__ import annotations

import argparse
import ast
from collections import Counter
from importlib.metadata import version
import json
import math
import os
from pathlib import Path
import shutil
import time

import torch

from . import encoder_adaptation_train as base
from . import encoder_expansion_train as v7
from .encoder_expansion_data import PROJECT, checked_file, read_json, target_records, verify_files
from .encoder_retention import (DETERMINISM, TrainingBudget, boundary_ce, checked_common,
    configure_determinism, digest_json, purpose_kl, require_determinism)
from .experiment import code_state, sha256, write_json
from .joint_context_data import (CELLS, PROTOCOL_SHA, RECIPE, Prepared, batch_tokens,
    full_source_batch, prepare, scheduled_rows, schedules, validate_protocol)
from .retained_decoder_data import PARENT_SHA, encode_span_inputs
from .retained_decoder_train import exposure, tensor_hash
from .status_weight_loss import document_losses, rng_state, same_tensors
from .status_weight_train import ARTIFACT_KEYS as PREVIOUS_KEYS, snapshot_sources

ARTIFACT_KEYS = {**PREVIOUS_KEYS, "first_core_parity.pt": "first_core_parity_sha256"}


def sources():
    directory = Path(__file__).parent
    pending, seen = [Path(__file__).name, "__init__.py"], set()
    while pending:
        name = pending.pop()
        if name in seen:
            continue
        seen.add(name)
        for node in ast.walk(ast.parse((directory / name).read_text())):
            if isinstance(node, ast.ImportFrom) and node.level == 1:
                names = [node.module.split(".")[0]] if node.module else [x.name for x in node.names]
                pending.extend(n + ".py" for n in names if (directory / (n + ".py")).is_file())
    return {**v7.sources(), **{name: sha256(directory / name) for name in sorted(seen)}}


class Budget(TrainingBudget):
    def snapshot(self):
        return {**super().snapshot(), "limit_seconds": 120 if self.canary else 600,
                "scope": "Per-cell canary loops; sum of both full V10 training loops"}


def core_snapshot(loss, outputs):
    result = {"loss": loss.detach().cpu().clone()}
    for index, output in enumerate(outputs):
        if output is not None:
            result.update({f"row{index}/{name}": value.detach().cpu().clone() for name, value in output.items()})
    result.update({f"rng{index}": state.cpu().clone() for index, state in enumerate(rng_state())})
    return result


def first_core_reference(model, batch, rows):
    """One discarded same-mode forward, restoring RNG and leaving weights/grad alone."""
    before_rng = rng_state()
    before_state = tensor_hash(model.state_dict())
    grads = [p.grad.detach().clone() if p.grad is not None else None for p in model.parameters()]
    try:
        torch.manual_seed(17)
        loss, outputs, _ = base.forward_document_state(model, batch, rows)
        result = core_snapshot(loss, outputs)
    finally:
        torch.set_rng_state(before_rng[0])
        if len(before_rng) > 1:
            torch.cuda.set_rng_state_all(before_rng[1:])
    if (tensor_hash(model.state_dict()) != before_state or
            not same_tensors(grads, [p.grad for p in model.parameters()]) or
            not same_tensors(before_rng, rng_state())):
        raise ValueError("First-core reference changed weights, gradients or RNG")
    return result


def target_counts(rows):
    return {"documents": len(rows), "empty_documents": sum(not r["spans"] for r in rows),
        "occurrences": sum(len(r["spans"]) for r in rows),
        "purpose_status": dict(Counter(s["purpose"] + "/" + s["status"] for r in rows for s in r["spans"]))}


def step_loss(model, core_batch, core, extra_batch, extra, anchor, row_hashes,
              reference=None, parity_path=None):
    common = checked_common(core, row_hashes)
    if len(extra) != 4:
        raise ValueError("The extra task denominator must remain four documents")
    core_task, outputs, features = base.forward_document_state(model, core_batch, core)
    parity = None
    if reference is not None:
        observed = core_snapshot(core_task, outputs)
        if set(reference) != set(observed) or any(not torch.equal(v, observed[k]) for k, v in reference.items()):
            raise ValueError("Actual first core loss/logits/RNG differ from the unchanged reference")
        parity = {"loss_logits_rng_exact": True, "reference_noop": True,
                  "reference_sha256": tensor_hash(reference), "observed_sha256": tensor_hash(observed)}
        if parity_path is not None:
            torch.save({"reference": reference, "observed": observed,
                        "source_ids": [r["id"] for r in core]}, parity_path)
    # No reseeding between these two forwards; no extra encoding for retention.
    extra_task, extra_outputs, _ = base.forward_document_state(model, extra_batch, extra)
    kl = purpose_kl(outputs[:12], [anchor[r["id"]] for r in common], core_task.new_zeros(()))
    boundary = boundary_ce(features.boundary_logits[:12], core_batch["metadata"][:12], common)
    total = core_task + .25 * extra_task
    total = total + kl
    total = total + boundary
    zero = model.purpose.weight.sum() * 0
    core_terms, extra_terms = document_losses(outputs, core, zero), document_losses(extra_outputs, extra, zero)
    detail = {"source_ids": [r["id"] for r in core], "extra_source_ids": [r["id"] for r in extra],
        "components": {name: float(value.detach()) for name, value in
            (("core_task", core_task), ("extra_task", extra_task), ("weighted_extra", .25 * extra_task),
             ("purpose_kl", kl), ("boundary_ce", boundary), ("weighted_total", total))},
        "task_terms": {group: {name: float(value.detach()) for name, value in terms.items()}
            for group, terms in (("core", core_terms), ("extra", extra_terms))},
        "target_counts": {"core": target_counts(core), "extra": target_counts(extra)},
        "tokens": {"core": batch_tokens(core_batch), "extra": batch_tokens(extra_batch)}}
    if parity is not None:
        detail["first_core_parity"] = parity
    if not all(math.isfinite(v) for v in detail["components"].values()):
        raise ValueError("Nonfinite joint-context loss")
    return total, detail


def cell_metadata(cell, config, config_hash):
    return {"cell": cell, "recipe": RECIPE, "steps": config["steps"],
        "protocol_sha256": config["protocol_sha256"], "config_sha256": config_hash,
        "status_ce_weight": .25, "extra_task_weight": .25, "core_max_tokens": 512, "extra_max_tokens": 1024,
        "purpose_kl_weight": 1., "boundary_ce_weight": 1., "temperature": 2.,
        "shared_anchor_cache_sha256": config["anchor"]["cache_sha256"],
        "shared_anchor_checkpoint_sha256": config["anchor"]["checkpoint_sha256"],
        "extra_cohort": CELLS[cell],
        "cohort_ids_sha256": {name: digest_json(value["ids"]) for name, value in config["cohorts"].items()},
        "determinism": DETERMINISM}


def validate_cell(directory, cell, config, parent, info, cohorts=None):
    for filename, field in ARTIFACT_KEYS.items():
        if sha256(directory / filename) != info[field]:
            raise ValueError("Saved V10 cell artifact changed")
    state = v7.validate_initial_and_final(directory, parent, info)
    record = read_json(directory / "training.json")
    expected_meta = cell_metadata(cell, config, sha256(directory.parent / "config.json"))
    if (state["joint_context"] != expected_meta or record["joint_context"] != expected_meta or
            info["joint_context"] != expected_meta or record["steps"] != config["steps"] or
            info["steps"] != config["steps"] or record["frozen_tensors_unchanged"] != 49):
        raise ValueError("Saved V10 recipe, cohort, anchor or context differs")
    if state["encoder_adaptation"] != {"parent_sha256": PARENT_SHA, "arm": cell,
            "config_sha256": expected_meta["config_sha256"], "steps": config["steps"],
            "execution_only_canary": config["execution_only_canary"]}:
        raise ValueError("Original adapted-checkpoint metadata changed")
    ids = {name: data["ids"] for name, data in config["cohorts"].items()}
    orders, hashes = schedules(ids, config["steps"])
    if config["orders"] != hashes or record["order_sha256"] != hashes:
        raise ValueError("Core/extra sampling schedule changed")
    lines = [json.loads(x) for x in (directory / "steps.jsonl").read_text().splitlines()]
    if ([x["step"] for x in lines] != list(range(1, config["steps"] + 1)) or
            [x["loss"] for x in lines] != record["training_loss"]):
        raise ValueError("V10 loss history or step denominator changed")
    lengths_by_id = {id: n for data in config["cohorts"].values()
                     for id, n in zip(data["ids"], data["token_lengths"], strict=True)}
    for step, line in enumerate(lines):
        core_ids, extra_ids = scheduled_rows(ids, orders, cell, step)
        if line["source_ids"] != core_ids or line["extra_source_ids"] != extra_ids:
            raise ValueError("V10 source exposure differs from its schedule")
        c = line["components"]
        if set(c) != {"core_task", "extra_task", "weighted_extra", "purpose_kl", "boundary_ce", "weighted_total"}:
            raise ValueError("Missing registered V10 loss component")
        expected = torch.tensor(c["core_task"], dtype=torch.float32) + .25 * torch.tensor(c["extra_task"], dtype=torch.float32)
        expected = expected + torch.tensor(c["purpose_kl"], dtype=torch.float32)
        expected = expected + torch.tensor(c["boundary_ce"], dtype=torch.float32)
        if (line["loss"] != c["weighted_total"] or float(expected) != line["loss"] or
                c["weighted_extra"] != .25 * c["extra_task"] or
                set(line["gradient_norms"]) != {"block5", "block6", "head"} or
                any(not math.isfinite(v) or v <= 0 for v in line["gradient_norms"].values()) or
                not all(math.isfinite(v) for v in c.values())):
            raise ValueError("Invalid V10 reduction, loss or gradient")
        for group, names, maximum in (("core", core_ids, 512), ("extra", extra_ids, 1024)):
            lengths = [lengths_by_id[id] for id in names]
            expected_tokens = {"documents": len(names), "nonpadding_tokens": sum(lengths),
                "padded_tokens": len(names) * max(lengths), "max_tokens": max(lengths), "per_document_tokens": lengths}
            if line["tokens"][group] != expected_tokens or max(lengths) > maximum:
                raise ValueError("Full-source token/padding accounting changed")
        if cohorts is not None:
            core, extra = scheduled_rows(cohorts, orders, cell, step)
            if line["target_counts"] != {"core": target_counts(core), "extra": target_counts(extra)}:
                raise ValueError("Per-step target occurrence accounting changed")
    proof = torch.load(directory / "first_core_parity.pt", map_location="cpu", weights_only=True)
    if (proof["source_ids"] != lines[0]["source_ids"] or
            set(proof["reference"]) != set(proof["observed"]) or
            any(not torch.equal(value, proof["observed"][name]) for name, value in proof["reference"].items()) or
            float(proof["observed"]["loss"]) != lines[0]["components"]["core_task"] or
            lines[0]["first_core_parity"] != {"loss_logits_rng_exact": True, "reference_noop": True,
                "reference_sha256": tensor_hash(proof["reference"]), "observed_sha256": tensor_hash(proof["observed"])}):
        raise ValueError("Saved actual first-core tensors or RNG do not establish parity")
    if any("first_core_parity" in line for line in lines[1:]):
        raise ValueError("Unexpected extra first-core reference")
    if cohorts is not None:
        for name, order, field in (("common_replay", "common_replay", "common_exposure"),
                ("expanded_teacher", "expanded_teacher", "auxiliary_exposure"), (CELLS[cell], "extra", "extra_exposure")):
            if record[field] != exposure(target_records(cohorts[name]), orders[order]):
                raise ValueError("Final source exposure differs from scheduled examples")
    return state


def validate_completed_canary(directory, protocol_hash, current_sources, parent):
    config, complete = read_json(directory / "config.json"), read_json(directory / "completion.json")
    if (complete.get("complete") is not True or complete.get("execution_only_canary") is not True or
            config.get("execution_only_canary") is not True or config["steps"] != 4 or
            config["cells"] != CELLS or set(complete["cells"]) != set(CELLS) or complete["completed_models"] != 2 or
            config["source_sha256"] != current_sources or config["protocol_sha256"] != protocol_hash or
            complete["protocol_sha256"] != protocol_hash or complete["config_sha256"] != sha256(directory / "config.json") or
            config["determinism"] != DETERMINISM or complete["determinism"] != DETERMINISM):
        raise ValueError("Full V10 requires its complete source-matched two-cell canary")
    closure = dict(config["input_files"])
    if set(config["source_snapshots"]) != set(current_sources):
        raise ValueError("Missing imported-source snapshots")
    for name, digest in current_sources.items():
        spec = config["source_snapshots"][name]
        if spec != {"path": str(directory / "sources" / name), "sha256": digest}:
            raise ValueError("Canary source snapshot identity differs")
        checked_file(spec, closure)
    for cell, info in complete["cells"].items():
        state = validate_cell(directory / cell, cell, config, parent, info)
        if not 0 < info["training_seconds"] <= 120:
            raise ValueError("Canary exceeded its per-cell loop budget")
        for filename, field in ARTIFACT_KEYS.items():
            closure[str(directory / cell / filename)] = info[field]
        for filename, digest in state["tokenizer_files"].items():
            checked_file({"path": str(directory / cell / filename), "sha256": digest}, closure)
    for name in ("config.json", "completion.json"):
        closure[str(directory / name)] = sha256(directory / name)
    verify_files(closure)
    return {"directory": str(directory), "config_sha256": sha256(directory / "config.json"),
            "completion_sha256": sha256(directory / "completion.json"), "closure": closure}


def train_cell(args, model, p: Prepared, cell, config, closure, before, budget):
    directory = args.output / cell
    directory.mkdir()
    model.load_state_dict(p.parent["model_state"])
    model.zero_grad(set_to_none=True)
    torch.manual_seed(17)
    first, _ = scheduled_rows(p.cohorts, p.orders, cell, 0)
    reference = {row["id"]: row for values in p.cache["cohorts"].values() for row in values}
    missing = [row for row in first if row["id"] not in reference]
    if missing:
        encoded, _ = encode_span_inputs(model, p.tokenizer, missing, device=args.device, batch_size=16)
        reference.update({row["id"]: row for row in encoded})
    first_batch = base.full_batch(p.tokenizer, first, args.device)
    groups, names, parity, _, _ = base.initial_parity(model, first_batch, first, reference, p.tokenizer, args.device)
    initial = tensor_hash(base.selected_state(model.state_dict()))
    if tensor_hash(model.state_dict()) != tensor_hash(p.parent["model_state"]):
        raise ValueError("Cell did not restart from all67 original tensors")
    initial_path = directory / "initial_trainable.pt"
    torch.save({name: value.detach().cpu().clone() for name, value in base.selected_state(model.state_dict()).items()}, initial_path)
    write_json(directory / "initialization.json", {"initial_trainable_sha256": initial,
        "initial_tensor_file_sha256": sha256(initial_path), "parity": parity, "trainable_names": names})
    base.training_mode(model)
    core_reference = first_core_reference(model, first_batch, first)
    optimizer = torch.optim.AdamW([{"params": groups["encoder"], "lr": 1e-5},
        {"params": groups["head"], "lr": .001}], weight_decay=.01, betas=(.9, .999), eps=1e-8)
    gradient_groups = {"block5": list(model.backbone.layers[5].parameters()),
        "block6": list(model.backbone.layers[6].parameters()), "head": groups["head"]}
    row_hashes = {r["id"]: digest_json(r) for r in p.cohorts["common_replay"]}
    history, gradients = [], []
    started = time.perf_counter()
    torch.cuda.reset_peak_memory_stats()
    budget.begin(cell, CELLS[cell])
    for step in range(args.steps):
        require_determinism()
        budget.check()
        write_json(directory / "progress.json", {"steps_completed": step, "step_in_progress": step + 1})
        core, extra = scheduled_rows(p.cohorts, p.orders, cell, step)
        core_batch = base.full_batch(p.tokenizer, core, args.device)
        extra_batch = full_source_batch(p.tokenizer, extra, args.device)
        optimizer.zero_grad(set_to_none=True)
        torch.manual_seed(17 + step)
        loss, detail = step_loss(model, core_batch, core, extra_batch, extra, p.anchor, row_hashes,
            core_reference if step == 0 else None, directory / "first_core_parity.pt" if step == 0 else None)
        loss.backward()
        gradients.append(base.gradient_norms(gradient_groups))
        optimizer.step()
        history.append(float(loss.detach()))
        with (directory / "steps.jsonl").open("a") as stream:
            stream.write(json.dumps({"step": step + 1, "loss": history[-1], "gradient_norms": gradients[-1],
                "training_seconds": time.perf_counter() - started, **detail}) + "\n")
    budget.finish()
    elapsed = time.perf_counter() - started
    updated = {name: value.detach().cpu().clone() for name, value in model.state_dict().items()}
    frozen = base.verify_frozen(p.parent["model_state"], updated)
    meta = cell_metadata(cell, config, sha256(args.output / "config.json"))
    record = {"steps": args.steps, **base.COUNTS, "frozen_tensors_unchanged": frozen,
        "initial_trainable_sha256": initial, "final_trainable_sha256": tensor_hash(base.selected_state(updated)),
        "changed_trainable_tensors": sum(not torch.equal(updated[name], p.parent["model_state"][name]) for name in names),
        "trainable_names": names, "order_sha256": p.order_hashes,
        "common_exposure": exposure(target_records(p.cohorts["common_replay"]), p.orders["common_replay"]),
        "auxiliary_exposure": exposure(target_records(p.cohorts["expanded_teacher"]), p.orders["expanded_teacher"]),
        "extra_exposure": exposure(target_records(p.cohorts[CELLS[cell]]), p.orders["extra"]),
        "training_loss": history, "gradient_norms": gradients, "training_seconds": elapsed,
        "initial_parity": parity, "joint_context": meta, "steps_sha256": sha256(directory / "steps.jsonl"),
        "parity_forward_accounting": {"discarded_training_mode_core_reference_forwards": 1,
            "actual_first_core_included_in_training_steps": True,
            "scope": "Additional to inherited eval/source/cached-feature initialization checks; not zero model calls"},
        "initial_tensor_file_sha256": sha256(initial_path), "initialization_sha256": sha256(directory / "initialization.json"),
        "first_core_parity_sha256": sha256(directory / "first_core_parity.pt"),
        "cuda_peak_allocated_bytes": torch.cuda.max_memory_allocated(), "cuda_peak_reserved_bytes": torch.cuda.max_memory_reserved(),
        "timing_scope": "Two-forward training loop including logging; not inference latency"}
    if record["changed_trainable_tensors"] != 18:
        raise ValueError("Not all registered trainable tensors updated")
    torch.save({**p.parent, "model_state": updated, "joint_context": meta,
        "encoder_adaptation": {"parent_sha256": PARENT_SHA, "arm": cell, "config_sha256": meta["config_sha256"],
            "steps": args.steps, "execution_only_canary": args.steps == 4}}, directory / "best.pt")
    for filename, digest in p.parent["tokenizer_files"].items():
        destination = directory / filename
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(p.parent_path.parent / filename, destination)
        checked_file({"path": str(destination), "sha256": digest}, closure)
    write_json(directory / "training.json", record)
    write_json(directory / "progress.json", {"steps_completed": args.steps, "complete": True})
    verify_files(closure)
    if sources() != before:
        raise ValueError("Training sources changed")
    result = {k: v for k, v in record.items() if k not in
        {"training_loss", "gradient_norms", "common_exposure", "auxiliary_exposure", "extra_exposure"}}
    return {**result, "checkpoint_sha256": sha256(directory / "best.pt"), "training_sha256": sha256(directory / "training.json")}


def campaign(args):
    before = sources()
    p = prepare(args)
    closure = p.closure
    checked_file({"path": str(PROJECT / "uv.lock"), "sha256": sha256(PROJECT / "uv.lock")}, closure)
    if sources() != before:
        raise ValueError("Sources changed during preparation")
    snapshots = snapshot_sources(args.output, before, closure)
    if args.preflight_only:
        verify_files(closure)
        result = {"complete": True, "preflight_only": True, "model_calls": 0, "optimizer_updates": 0,
            "cohorts": p.summaries, "orders": p.order_hashes, "anchor": p.anchor_metadata,
            "source_sha256": before, "source_snapshots": snapshots, "input_files": closure, "protocol_sha256": PROTOCOL_SHA}
        write_json(args.output / "preflight.json", result)
        return result
    flags = configure_determinism()
    os.environ["POSTE_OTP_DECODER"] = "python"
    prerequisite = validate_completed_canary(args.canary, PROTOCOL_SHA, before, p.parent["model_state"]) if args.steps == 1000 else None
    if prerequisite:
        closure.update(prerequisite["closure"])
        canary_config = read_json(args.canary / "config.json")
        if canary_config["cohorts"] != p.summaries or canary_config["anchor"] != p.anchor_metadata:
            raise ValueError("Canary source selection or detached anchor differs from prepared full inputs")
    model, tokenizer, loaded = base.load_checkpoint(p.parent_path.parent, "cpu")
    if tensor_hash(model.state_dict()) != tensor_hash(p.parent["model_state"]) or loaded["tokenizer_files"] != p.parent["tokenizer_files"]:
        raise ValueError("Loaded model differs from original parent")
    p.tokenizer = tokenizer
    config = {"recipe": RECIPE, "protocol": str(args.protocol), "protocol_sha256": PROTOCOL_SHA,
        "cells": CELLS, "steps": args.steps, "execution_only_canary": args.steps == 4,
        "source_sha256": before, "source_snapshots": snapshots, "input_files": closure.copy(),
        "code_state": code_state(), "determinism": flags, "orders": p.order_hashes,
        "cohorts": p.summaries, "anchor": p.anchor_metadata, "canary_prerequisite": prerequisite,
        "versions": {name: version(name) for name in ("torch", "transformers", "tokenizers")},
        "head_learning_rate": .001, "encoder_learning_rate": 1e-5,
        "training_budget_seconds": 120 if args.steps == 4 else 600,
        "cuda_device": torch.cuda.get_device_name(), "cuda_version": torch.version.cuda}
    write_json(args.output / "config.json", config)
    closure[str(args.output / "config.json")] = sha256(args.output / "config.json")
    complete = {"complete": False, "execution_only_canary": args.steps == 4, "cells": {},
        "config_sha256": sha256(args.output / "config.json"), "protocol_sha256": PROTOCOL_SHA,
        "completed_models": 0, "development_evaluation_performed": False}
    write_json(args.output / "completion.json", complete)
    budget = Budget(args.output / "training-budget.json", args.steps == 4)
    model.to(args.device)
    for cell in CELLS:
        record = train_cell(args, model, p, cell, config, closure, before, budget)
        if tensor_hash(p.anchor) != p.anchor_metadata["logits_sha256"]:
            raise ValueError("Detached purpose targets changed in memory")
        validate_cell(args.output / cell, cell, config, p.parent["model_state"], record, p.cohorts)
        complete["cells"][cell] = record
        complete["completed_models"] += 1
        for filename, key in ARTIFACT_KEYS.items():
            closure[str(args.output / cell / filename)] = record[key]
        write_json(args.output / "completion.json", complete)
    verify_files(closure)
    if sources() != before:
        raise ValueError("Sources changed before completion")
    complete.update(complete=True, determinism=require_determinism(), sources_unchanged=True,
        inputs_unchanged=True, training_seconds=budget.snapshot()["training_seconds"])
    write_json(args.output / "completion.json", complete)
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/joint_context_v10.json"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--steps", type=int, choices=(4, 1000), default=1000)
    parser.add_argument("--canary", type=Path)
    parser.add_argument("--preflight-only", action="store_true")
    parser.add_argument("--device", choices=("cuda",), default="cuda")
    args = parser.parse_args()
    for name in ("protocol", "output", "canary"):
        path = getattr(args, name)
        if path is not None:
            setattr(args, name, path if path.is_absolute() else PROJECT / path)
    if args.output.exists():
        parser.error("Preserve previous attempts; use a new output directory")
    args.output.mkdir(parents=True)
    try:
        result = campaign(args)
        print(json.dumps({k: v for k, v in result.items() if k not in {"cohorts", "input_files"}}), flush=True)
    except BaseException as error:
        write_json(args.output / "failure.json", {"complete": False, "error_type": type(error).__name__,
            "error": str(error), "steps": args.steps, "development_evaluation_performed": False})
        raise


if __name__ == "__main__":
    main()
