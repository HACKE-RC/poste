"""Registered V9 status-weight pair; historical training modules are unchanged."""
from __future__ import annotations

import argparse
import ast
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
from .encoder_expansion_data import (PROJECT, checked_file, load_anchor, load_data,
    read_json, target_records, verify_files)
from .encoder_retention import (DETERMINISM, TrainingBudget, boundary_ce, checked_common,
    configure_determinism, digest_json, purpose_kl, require_determinism)
from .experiment import code_state, sha256, write_json
from .pretrained import EttinTokenizer
from .retained_decoder_data import PARENT_SHA, encode_span_inputs
from .retained_decoder_train import exposure, tensor_hash
from .status_weight_loss import (document_losses, label_counts, named_groups,
    observe_gradients, parameter_snapshot, reweight_task, update_norms)

RECIPE = "last_two1000_status_weight_v9"
CELLS = {"status_025": .25, "status_100": 1.}
PROTOCOL_SHA = "cb41304d04453c49795671bfee39a17f2e6551bf3800de4c02d1dd3766e36396"
DIAGNOSTIC_STEPS = (1, 100, 500, 1000)
ARTIFACT_KEYS = {"best.pt": "checkpoint_sha256", "training.json": "training_sha256",
    "steps.jsonl": "steps_sha256", "initial_trainable.pt": "initial_tensor_file_sha256",
    "initialization.json": "initialization_sha256"}


def sources():
    """Static local import closure, including imports inside functions."""
    directory = Path(__file__).parent
    pending, seen = [Path(__file__).name, "__init__.py"], set()
    while pending:
        name = pending.pop()
        if name in seen:
            continue
        seen.add(name)
        for node in ast.walk(ast.parse((directory / name).read_text())):
            if isinstance(node, ast.ImportFrom) and node.level == 1:
                modules = [node.module.split('.')[0]] if node.module else [x.name for x in node.names]
                pending.extend(module + '.py' for module in modules if (directory / (module + '.py')).is_file())
    return {**v7.sources(), **{name: sha256(directory / name) for name in sorted(seen)}}


def snapshot_sources(output, expected, closure):
    destination = output / "sources"
    destination.mkdir()
    result = {}
    for name, digest in expected.items():
        original = Path(__file__).with_name(name)
        target = destination / name
        target.write_bytes(original.read_bytes())
        checked_file({"path": str(target), "sha256": digest}, closure)
        result[name] = {"path": str(target), "sha256": digest}
    return result


def validate_protocol(protocol):
    t = protocol["training"]
    expected = {"recipe": RECIPE, "steps_per_cell": 1000, "cells": 2, "batch_size": 16,
        "common_auxiliary_documents": [12, 4], "seed": 17, "auxiliary_seed": 29,
        "head_learning_rate": .001, "encoder_learning_rate": 1e-5, "parent_sha256": PARENT_SHA}
    if (protocol["recipe"] != RECIPE or protocol["cells"] != CELLS or
            any(t.get(k) != value for k, value in expected.items()) or
            protocol["execution_canary"]["steps_per_cell"] != 4 or
            protocol["execution_canary"]["cells"] != 2 or
            protocol["execution_canary"]["budget_seconds_per_model"] != 120 or
            protocol["full_run"]["training_wall_budget_seconds"] != 600 or
            protocol["full_run"]["order"] != list(CELLS) or
            protocol["gradient_diagnostics"]["steps"] != list(DIAGNOSTIC_STEPS)):
        raise ValueError("V9 constants differ from the registered two-cell recipe")


class Budget(TrainingBudget):
    def snapshot(self):
        return {**super().snapshot(), "limit_seconds": 120 if self.canary else 600,
                "scope": "Per-cell canary loops; sum of both full V9 training loops"}


def reference_bindings(protocol, steps, closure):
    spec = protocol["historical_replay"]["canary" if steps == 4 else "full"]
    bound = {path: checked_file({"path": path, "sha256": digest}, closure)
             for path, digest in spec["files"].items()}
    result = {Path(path).name: value for path, value in bound.items()}
    if result["best.pt"].parent != PROJECT / spec["directory"]:
        raise ValueError("Historical replay points at the wrong model")
    return result


def step_loss(model, batch, rows, weight, anchor, row_hashes, step, canary):
    common = checked_common(rows, row_hashes)
    legacy_task, outputs, features = base.forward_document_state(model, batch, rows)
    raw = document_losses(outputs, rows, model.purpose.weight.sum() * 0)
    task = reweight_task(legacy_task, raw["status"], weight)
    kl = purpose_kl(outputs[:12], [anchor[row["id"]] for row in common], task.new_zeros(()))
    boundary = boundary_ce(features.boundary_logits[:12], batch["metadata"][:12], common)
    total = task + 1. * kl
    total = total + 1. * boundary
    # Keep the historical control's four component values exactly comparable.
    detail = {"components": {name: float(value.detach()) for name, value in
        (("task", task), ("purpose_kl", kl), ("boundary_ce", boundary), ("weighted_total", total))},
        "source_ids": [row["id"] for row in rows],
        "task_terms": {"legacy_task": float(legacy_task.detach()),
            "purpose_ce": float(raw["purpose"].detach()), "status_ce": float(raw["status"].detach()),
            "status_ce_weight": weight, "status_addition": float((task - legacy_task).detach())}}
    if not all(math.isfinite(x) for x in [*detail["components"].values(), *detail["task_terms"].values()]):
        raise ValueError("Nonfinite V9 loss component")
    if step + 1 in DIAGNOSTIC_STEPS:
        detail["gradient_diagnostics"] = observe_gradients(total,
            {"purpose_ce": raw["purpose"], "status_ce": raw["status"],
             "purpose_kl": kl, "boundary_ce": boundary}, named_groups(model), weight,
            check_total=canary and step == 0)
        detail["label_counts"] = label_counts(rows)
    return total, detail


def validate_diagnostics(lines, steps, weight, canary):
    expected = {step for step in DIAGNOSTIC_STEPS if step <= steps}
    observed = {line["step"] for line in lines if "gradient_diagnostics" in line}
    if observed != expected:
        raise ValueError("Missing or unexpected registered gradient diagnostics")
    group_names = {"block5", "block6", "span_hidden", "purpose", "status"}
    components = {"purpose_ce", "status_ce", "purpose_kl", "boundary_ce"}
    for line in lines:
        if line["step"] not in expected:
            continue
        item = line["gradient_diagnostics"]
        check = canary and line["step"] == 1
        if (item["same_graph_total_checked"] is not check or
                item["total_gradients_exact"] is not (True if check else None) or
                item["rng_unchanged"] is not True or item["accumulated_grad_unchanged"] is not True or
                item["extra_forward_calls"] != 0 or set(item["groups"]) != group_names or
                set(item["optimizer_delta_l2"]) != group_names or
                any(not math.isfinite(x) or x < 0 for x in item["optimizer_delta_l2"].values()) or
                set(line["label_counts"]) != {"common", "auxiliary"}):
            raise ValueError("Invalid diagnostic observation or optimizer delta record")
        for group, record in item["groups"].items():
            if set(record["components"]) != components:
                raise ValueError("Incomplete diagnostic component set")
            for name, values in record["components"].items():
                norm = values["raw_l2"]
                if (not math.isfinite(norm) or norm < 0 or
                        values["weighted_l2"] != norm * (weight if name == "status_ce" else 1.) or
                        values["connected_tensors"] < 0):
                    raise ValueError("Diagnostic gradient scaling or finite check failed")
                if name == "status_ce" and (values["weight_025_l2"] != norm * .25 or values["weight_100_l2"] != norm):
                    raise ValueError("Both raw status scalings must be recorded")
                disconnected = ((name in {"purpose_ce", "purpose_kl"} and group == "status") or
                    (name == "status_ce" and group == "purpose") or
                    (name == "boundary_ce" and group in {"span_hidden", "purpose", "status"}))
                # Empty-document zeros retain the legacy purpose-weight edge;
                # a connected but exactly zero gradient carries no signal.
                if disconnected and norm != 0:
                    raise ValueError("Diagnostic gradient crossed a disconnected head")
            if group in {"block5", "block6", "span_hidden"}:
                if set(record["cosine"]) != {"purpose_status", "status_retention", "purpose_retention"}:
                    raise ValueError("Shared-group cosine set changed")
                if any(x is not None and (not math.isfinite(x) or not -1 <= x <= 1) for x in record["cosine"].values()):
                    raise ValueError("Invalid shared-group cosine")
            elif "cosine" in record:
                raise ValueError("Do not mix private heads into shared-gradient cosines")


def validate_cell(directory, cell, config, parent, info, cohorts=None):
    """Inspect actual saved states, full histories, schedules and diagnostics."""
    for filename, field in ARTIFACT_KEYS.items():
        if sha256(directory / filename) != info[field]:
            raise ValueError("Saved cell artifact changed")
    state = v7.validate_initial_and_final(directory, parent, info)
    record = read_json(directory / "training.json")
    meta = state["status_weight"]
    if (meta != record["status_weight"] or meta["cell"] != cell or meta["status_ce_weight"] != CELLS[cell] or
            meta["steps"] != config["steps"] or meta["protocol_sha256"] != config["protocol_sha256"] or
            meta["config_sha256"] != sha256(directory.parent / "config.json") or
            meta["shared_anchor_cache_sha256"] != config["anchor"]["cache_sha256"] or
            meta["shared_anchor_checkpoint_sha256"] != config["anchor"]["checkpoint_sha256"] or
            meta["purpose_kl_weight"] != 1. or meta["boundary_ce_weight"] != 1. or meta["temperature"] != 2. or
            meta["determinism"] != DETERMINISM or
            meta["cohort_ids_sha256"] != digest_json(config["cohorts"]["expanded_teacher"]["ids"])):
        raise ValueError("Cell data, loss, anchor or runtime metadata differs")
    ids = {name: value["ids"] for name, value in config["cohorts"].items()}
    orders, hashes = v7.schedules(ids, config["steps"])
    if hashes != config["orders"] or record["order_sha256"] != {
            "common_indices": hashes["common_replay"], "auxiliary_indices": hashes["expanded_teacher"]}:
        raise ValueError("Cell sampling schedules changed")
    expected_ids = [[ids["common_replay"][i] for i in a] + [ids["expanded_teacher"][i] for i in b]
                    for a, b in zip(orders["common_replay"], orders["expanded_teacher"], strict=True)]
    lines = [json.loads(x) for x in (directory / "steps.jsonl").read_text().splitlines()]
    if ([x["step"] for x in lines] != list(range(1, config["steps"] + 1)) or
            [x["source_ids"] for x in lines] != expected_ids or
            [x["loss"] for x in lines] != record["training_loss"]):
        raise ValueError("Saved cell history or actual source order changed")
    for line in lines:
        if (line["loss"] != line["components"]["weighted_total"] or
                any(not math.isfinite(x) for x in line["components"].values()) or
                line["task_terms"]["status_ce_weight"] != CELLS[cell] or
                any(not math.isfinite(x) or x <= 0 for x in line["gradient_norms"].values())):
            raise ValueError("Invalid cell loss or total gradients")
    validate_diagnostics(lines, config["steps"], CELLS[cell], config["execution_only_canary"])
    if cohorts is not None:
        by_id = {r["id"]: r for part in cohorts.values() for r in part}
        for line in lines:
            if "label_counts" in line and line["label_counts"] != label_counts([by_id[id] for id in line["source_ids"]]):
                raise ValueError("Diagnostic target counts differ from scheduled source")
        for name, field in (("common_replay", "common_exposure"), ("expanded_teacher", "auxiliary_exposure")):
            if record[field] != exposure(target_records(cohorts[name]), orders[name]):
                raise ValueError("Saved source exposure differs from actual schedule")
    return state


def validate_completed_canary(directory, protocol_hash, current_sources, parent):
    config = read_json(directory / "config.json")
    complete = read_json(directory / "completion.json")
    if (not complete.get("complete") or complete.get("execution_only_canary") is not True or
            config.get("execution_only_canary") is not True or config["steps"] != 4 or
            config["cells"] != CELLS or config["source_sha256"] != current_sources or
            config["protocol_sha256"] != protocol_hash or complete["protocol_sha256"] != protocol_hash or
            complete["config_sha256"] != sha256(directory / "config.json") or
            complete["completed_models"] != 2 or set(complete["cells"]) != set(CELLS) or
            config["determinism"] != DETERMINISM or complete["determinism"] != DETERMINISM):
        raise ValueError("Full V9 requires its complete source-matched two-cell canary")
    closure = dict(config["input_files"])
    verify_files(closure)
    if set(config["source_snapshots"]) != set(current_sources):
        raise ValueError("Canary is missing imported source snapshots")
    for name, digest in current_sources.items():
        spec = config["source_snapshots"][name]
        if spec["sha256"] != digest or Path(spec["path"]) != directory / "sources" / name:
            raise ValueError("Canary source snapshot identity differs")
        checked_file(spec, closure)
    cohort_ids = {name: value["ids"] for name, value in config["cohorts"].items()}
    orders, hashes = v7.schedules(cohort_ids, 4)
    if hashes != config["orders"]:
        raise ValueError("Canary schedule hashes changed")
    expected_ids = [[cohort_ids["common_replay"][i] for i in a] +
                    [cohort_ids["expanded_teacher"][i] for i in b]
                    for a, b in zip(orders["common_replay"], orders["expanded_teacher"], strict=True)]
    for cell, weight in CELLS.items():
        info = complete["cells"][cell]
        for filename, field in ARTIFACT_KEYS.items():
            closure[str(directory / cell / filename)] = info[field]
        verify_files(closure)
        state = v7.validate_initial_and_final(directory / cell, parent, info)
        validate_cell(directory / cell, cell, config, parent, info)
        training = read_json(directory / cell / "training.json")
        metadata = state["status_weight"]
        if (metadata["cell"] != cell or metadata["status_ce_weight"] != weight or
                metadata["protocol_sha256"] != protocol_hash or metadata["steps"] != 4 or
                metadata["determinism"] != DETERMINISM or metadata["config_sha256"] != complete["config_sha256"] or
                metadata["shared_anchor_cache_sha256"] != config["anchor"]["cache_sha256"] or
                metadata["shared_anchor_checkpoint_sha256"] != config["anchor"]["checkpoint_sha256"] or
                metadata != training["status_weight"] or not 0 < info["training_seconds"] <= 120):
            raise ValueError("Canary checkpoint metadata or resource use differs")
        lines = [json.loads(x) for x in (directory / cell / "steps.jsonl").read_text().splitlines()]
        if (len(lines) != 4 or [x["step"] for x in lines] != [1, 2, 3, 4] or
                [x["source_ids"] for x in lines] != expected_ids or
                [x["loss"] for x in lines] != training["training_loss"]):
            raise ValueError("Canary step history is incomplete")
        for line in lines:
            if (len(line["source_ids"]) != 16 or set(line["gradient_norms"]) != {"block5", "block6", "head"} or
                    any(not math.isfinite(x) or x <= 0 for x in line["gradient_norms"].values()) or
                    any(not math.isfinite(x) for x in line["components"].values()) or
                    line["loss"] != line["components"]["weighted_total"] or
                    line["task_terms"]["status_ce_weight"] != weight):
                raise ValueError("Canary step/gradient/loss contract differs")
        check = lines[0]["gradient_diagnostics"]
        if any(check.get(name) is not True for name in
               ("same_graph_total_checked", "total_gradients_exact", "rng_unchanged", "accumulated_grad_unchanged")):
            raise ValueError("Canary same-graph diagnostic invariant failed")
        for filename, digest in state["tokenizer_files"].items():
            checked_file({"path": str(directory / cell / filename), "sha256": digest}, closure)
    reference = {name: Path(path) for name, path in config["replay_references"].items()}
    replay = v7.compare_replay(directory / "status_025", reference, parent, 4)
    if replay != complete["control_replay"]:
        raise ValueError("Canary historical replay declaration differs from actual tensors")
    for name in ("config.json", "completion.json"):
        closure[str(directory / name)] = sha256(directory / name)
    return {"directory": str(directory), "config_sha256": sha256(directory / "config.json"),
            "completion_sha256": sha256(directory / "completion.json"), "closure": closure}


def prepare(args):
    if args.steps not in (4, 1000):
        raise ValueError("V9 allows exactly4 or1000 updates")
    if args.steps == 1000 and not args.preflight_only and args.canary is None:
        raise ValueError("Full execution requires a completed V9 canary before loading data or models")
    closure = {}
    protocol = read_json(checked_file({"path": str(args.protocol), "sha256": PROTOCOL_SHA}, closure))
    validate_protocol(protocol)
    inherited = read_json(checked_file(protocol["basis"]["protocol"], closure))
    v7.validate_protocol(inherited)
    for key in ("residual_analysis", "v7_recount"):
        checked_file(protocol["basis"][key], closure)
    if protocol["training"]["anchor"] != inherited["anchor"]:
        raise ValueError("V9 purpose anchor differs from frozen V7")
    selection, all_cohorts, cache, all_summaries = load_data(inherited, closure)
    cohorts = {name: all_cohorts[name] for name in ("common_replay", "expanded_teacher")}
    summaries = {name: all_summaries[name] for name in cohorts}
    parent_path = checked_file({"path": protocol["training"]["parent"], "sha256": PARENT_SHA}, closure)
    parent = torch.load(parent_path, map_location="cpu", weights_only=True)
    for filename, digest in parent["tokenizer_files"].items():
        checked_file({"path": str(parent_path.parent / filename), "sha256": digest}, closure)
    tokenizer = EttinTokenizer.load(parent_path.parent / "tokenizer")
    for name, rows in cohorts.items():
        lengths = [len(tokenizer.encode(row["text"]).input_ids) for row in rows]
        if max(lengths) > 512:
            raise ValueError("Full source exceeds512; cropping or dropping rows is forbidden")
        summaries[name].update(max_tokens=max(lengths), ids=[row["id"] for row in rows])
    orders, hashes = v7.schedules(cohorts, args.steps)
    _, full_hashes = v7.schedules(cohorts, 1000)
    if full_hashes != protocol["training"]["order_sha256"]:
        raise ValueError("Sampling schedules differ from the registered protocol")
    anchor, anchor_metadata = load_anchor(inherited, parent, cohorts["common_replay"], closure)
    references = reference_bindings(protocol, args.steps, closure)
    checked_file({"path": str(PROJECT / "uv.lock"), "sha256": sha256(PROJECT / "uv.lock")}, closure)
    return protocol, parent_path, parent, tokenizer, cohorts, cache, summaries, orders, hashes, anchor, anchor_metadata, references, closure


def train_cell(args, model, tokenizer, parent, cohorts, cache, orders, hashes, anchor,
               cell, config, closure, before, budget):
    directory = args.output / cell
    directory.mkdir()
    model.load_state_dict(parent["model_state"])
    model.zero_grad(set_to_none=True)
    torch.manual_seed(17)
    common, auxiliary = cohorts["common_replay"], cohorts["expanded_teacher"]
    first = [common[i] for i in orders["common_replay"][0]] + [auxiliary[i] for i in orders["expanded_teacher"][0]]
    reference = {row["id"]: row for values in cache["cohorts"].values() for row in values}
    missing = [row for row in first if row["id"] not in reference]
    if missing:
        extra, _ = encode_span_inputs(model, tokenizer, missing, device=args.device, batch_size=16)
        reference.update({row["id"]: row for row in extra})
    first_batch = base.full_batch(tokenizer, first, args.device)
    groups, names, parity, first_logits, first_predictions = base.initial_parity(
        model, first_batch, first, reference, tokenizer, args.device)
    initial = tensor_hash(base.selected_state(model.state_dict()))
    if initial != tensor_hash(base.selected_state(parent["model_state"])):
        raise ValueError("Cell did not restart from the original parent")
    initial_path = directory / "initial_trainable.pt"
    torch.save({name: value.detach().cpu().clone() for name, value in base.selected_state(model.state_dict()).items()}, initial_path)
    write_json(directory / "initialization.json", {"initial_trainable_sha256": initial,
        "initial_tensor_file_sha256": sha256(initial_path), "parity": parity, "trainable_names": names})
    base.training_mode(model)
    optimizer = torch.optim.AdamW([{"params": groups["encoder"], "lr": 1e-5},
        {"params": groups["head"], "lr": .001}], weight_decay=.01, betas=(.9, .999), eps=1e-8)
    gradient_groups = {"block5": list(model.backbone.layers[5].parameters()),
        "block6": list(model.backbone.layers[6].parameters()), "head": groups["head"]}
    diagnostic_groups = named_groups(model)
    row_hashes = {row["id"]: digest_json(row) for row in common}
    history, gradients = [], []
    started = time.perf_counter()
    torch.cuda.reset_peak_memory_stats()
    budget.begin(cell, "expanded_teacher")
    for step, (common_ids, aux_ids) in enumerate(zip(orders["common_replay"], orders["expanded_teacher"], strict=True)):
        require_determinism()
        budget.check()
        write_json(directory / "progress.json", {"steps_completed": step, "step_in_progress": step + 1})
        torch.manual_seed(17 + step)
        rows = [common[i] for i in common_ids] + [auxiliary[i] for i in aux_ids]
        batch = base.full_batch(tokenizer, rows, args.device)
        optimizer.zero_grad(set_to_none=True)
        loss, detail = step_loss(model, batch, rows, CELLS[cell], anchor, row_hashes, step, args.steps == 4)
        loss.backward()
        gradients.append(base.gradient_norms(gradient_groups))
        snapshot = parameter_snapshot(diagnostic_groups) if step + 1 in DIAGNOSTIC_STEPS else None
        optimizer.step()
        if snapshot is not None:
            detail["gradient_diagnostics"]["optimizer_delta_l2"] = update_norms(diagnostic_groups, snapshot)
        history.append(float(loss.detach()))
        with (directory / "steps.jsonl").open("a") as stream:
            stream.write(json.dumps({"step": step + 1, "loss": history[-1], "gradient_norms": gradients[-1],
                "training_seconds": time.perf_counter() - started, **detail}) + "\n")
    budget.finish()
    elapsed = time.perf_counter() - started
    updated = {name: value.detach().cpu().clone() for name, value in model.state_dict().items()}
    frozen = base.verify_frozen(parent["model_state"], updated)
    metadata = {"cell": cell, "status_ce_weight": CELLS[cell], "recipe": RECIPE,
        "protocol_sha256": config["protocol_sha256"], "config_sha256": sha256(args.output / "config.json"),
        "steps": args.steps, "purpose_kl_weight": 1., "boundary_ce_weight": 1., "temperature": 2.,
        "shared_anchor_cache_sha256": config["anchor"]["cache_sha256"],
        "shared_anchor_checkpoint_sha256": config["anchor"]["checkpoint_sha256"],
        "cohort_ids_sha256": digest_json([row["id"] for row in auxiliary]), "determinism": require_determinism()}
    record = {"steps": args.steps, **base.COUNTS, "frozen_tensors_unchanged": frozen,
        "initial_trainable_sha256": initial, "final_trainable_sha256": tensor_hash(base.selected_state(updated)),
        "changed_trainable_tensors": sum(not torch.equal(updated[name], parent["model_state"][name]) for name in names),
        "trainable_names": names, "order_sha256": {"common_indices": hashes["common_replay"], "auxiliary_indices": hashes["expanded_teacher"]},
        "common_exposure": exposure(target_records(common), orders["common_replay"]),
        "auxiliary_exposure": exposure(target_records(auxiliary), orders["expanded_teacher"]),
        "training_loss": history, "gradient_norms": gradients, "training_seconds": elapsed,
        "initial_parity": parity, "status_weight": metadata, "steps_sha256": sha256(directory / "steps.jsonl"),
        "initial_tensor_file_sha256": sha256(initial_path), "initialization_sha256": sha256(directory / "initialization.json"),
        "cuda_peak_allocated_bytes": torch.cuda.max_memory_allocated(), "cuda_peak_reserved_bytes": torch.cuda.max_memory_reserved(),
        "timing_scope": "Training loop including diagnostics; not inference latency"}
    if record["changed_trainable_tensors"] != 18:
        raise ValueError("Not all registered trainable tensors updated")
    if args.steps == 4:
        write_json(directory / "training_only_proposal_drift.json", base.canary_drift(
            model, tokenizer, first_batch, first, first_logits, first_predictions, args.device))
    saved = {**parent, "model_state": updated, "encoder_adaptation": {"parent_sha256": PARENT_SHA,
        "arm": cell, "config_sha256": metadata["config_sha256"], "steps": args.steps,
        "execution_only_canary": args.steps == 4}, "status_weight": metadata}
    torch.save(saved, directory / "best.pt")
    if tensor_hash(torch.load(directory / "best.pt", map_location="cpu", weights_only=True)["model_state"]) != tensor_hash(updated):
        raise ValueError("Serialized model state changed")
    for filename, expected in parent["tokenizer_files"].items():
        destination = directory / filename
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(args.backbone / filename, destination)
        if sha256(destination) != expected:
            raise ValueError("Copied original tokenizer changed")
    write_json(directory / "training.json", record)
    write_json(directory / "progress.json", {"steps_completed": args.steps, "complete": True})
    verify_files(closure)
    if sources() != before:
        raise ValueError("Training sources changed")
    result = {key: value for key, value in record.items()
              if key not in {"training_loss", "gradient_norms", "common_exposure", "auxiliary_exposure"}}
    return {**result, "checkpoint_sha256": sha256(directory / "best.pt"), "training_sha256": sha256(directory / "training.json")}


def campaign(args):
    before = sources()
    prepared = prepare(args)
    protocol, parent_path, parent, tokenizer, cohorts, cache, summaries, orders, hashes, anchor, anchor_meta, references, closure = prepared
    if sources() != before:
        raise ValueError("Sources changed during preparation")
    snapshots = snapshot_sources(args.output, before, closure)
    if args.preflight_only:
        verify_files(closure)
        result = {"complete": True, "preflight_only": True, "model_calls": 0, "optimizer_updates": 0,
            "cohorts": summaries, "orders": hashes, "anchor": anchor_meta,
            "source_sha256": before, "source_snapshots": snapshots, "input_files": closure, "protocol_sha256": sha256(args.protocol)}
        write_json(args.output / "preflight.json", result)
        return result
    flags = configure_determinism()
    os.environ["POSTE_OTP_DECODER"] = "python"
    prerequisite = validate_completed_canary(args.canary, sha256(args.protocol), before, parent["model_state"]) if args.steps == 1000 else None
    if prerequisite:
        closure.update(prerequisite["closure"])
    args.backbone = parent_path.parent
    model, tokenizer, loaded = base.load_checkpoint(args.backbone, "cpu")
    if tensor_hash(model.state_dict()) != tensor_hash(parent["model_state"]) or loaded["tokenizer_files"] != parent["tokenizer_files"]:
        raise ValueError("Loaded model differs from original checkpoint")
    config = {"recipe": RECIPE, "protocol": str(args.protocol), "protocol_sha256": sha256(args.protocol),
        "cells": CELLS, "steps": args.steps, "execution_only_canary": args.steps == 4,
        "source_sha256": before, "input_files": closure.copy(), "code_state": code_state(), "determinism": flags,
        "source_snapshots": snapshots,
        "orders": hashes, "cohorts": summaries, "anchor": anchor_meta, "canary_prerequisite": prerequisite,
        "replay_references": {name: str(path) for name, path in references.items()},
        "versions": {name: version(name) for name in ("torch", "transformers", "tokenizers")},
        "head_learning_rate": .001, "encoder_learning_rate": 1e-5, "threshold": .5,
        "training_budget_seconds": 120 if args.steps == 4 else 600,
        "cuda_device": torch.cuda.get_device_name(), "cuda_version": torch.version.cuda}
    write_json(args.output / "config.json", config)
    closure[str(args.output / "config.json")] = sha256(args.output / "config.json")
    complete = {"complete": False, "execution_only_canary": args.steps == 4, "cells": {},
        "config_sha256": sha256(args.output / "config.json"), "protocol_sha256": sha256(args.protocol),
        "completed_models": 0, "control_replay": None, "development_evaluation_performed": False}
    write_json(args.output / "completion.json", complete)
    budget = Budget(args.output / "training-budget.json", args.steps == 4)
    model.to(args.device)
    for cell in CELLS:
        record = train_cell(args, model, tokenizer, parent, cohorts, cache, orders, hashes, anchor,
                            cell, config, closure, before, budget)
        if tensor_hash(anchor) != anchor_meta["logits_sha256"]:
            raise ValueError("Detached purpose targets changed in memory")
        validate_cell(args.output / cell, cell, config, parent["model_state"], record, cohorts)
        complete["cells"][cell] = record
        if cell == "status_025":
            complete["control_replay"] = v7.compare_replay(args.output / cell, references, parent["model_state"], args.steps)
        complete["completed_models"] += 1
        for filename, field in ARTIFACT_KEYS.items():
            closure[str(args.output / cell / filename)] = record[field]
        for filename, digest in parent["tokenizer_files"].items():
            closure[str(args.output / cell / filename)] = digest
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
    parser.add_argument("--protocol", type=Path, default=Path("experiments/status_weight_v9.json"))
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
        parser.error("Preserve prior attempts; use a new output directory")
    args.output.mkdir(parents=True)
    try:
        result = campaign(args)
        print(json.dumps({key: value for key, value in result.items() if key not in {"cohorts", "input_files"}}), flush=True)
    except BaseException as error:
        write_json(args.output / "failure.json", {"complete": False, "error_type": type(error).__name__,
            "error": str(error), "steps": args.steps, "development_evaluation_performed": False})
        raise


if __name__ == "__main__":
    main()
