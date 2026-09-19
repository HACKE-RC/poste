"""Four fixed V7 continuations: old/expanded teacher data by retention.

The historical trainer and loss modules stay unchanged. Only full training
sources are read; execution canaries are never development candidates.
"""
from __future__ import annotations

import argparse
import hashlib
from importlib.metadata import version
import json
import math
import os
from pathlib import Path
import shutil
import time

import torch

from . import encoder_adaptation_train as base
from .encoder_expansion_data import (ARMS, PROFILES, RECIPE, PROJECT, checked_file,
    load_anchor, load_data, read_json, target_records, verify_files)
from .encoder_retention import (DETERMINISM, PROFILES as ALL_PROFILES, TEMPERATURE,
    TrainingBudget, boundary_ce, checked_common, component_gradients,
    configure_determinism, digest_json, purpose_kl, require_determinism)
from .experiment import code_state, sha256, write_json
from .retained_decoder_data import PARENT_SHA, encode_span_inputs
from .retained_decoder_train import exposure, schedule, tensor_hash


def sources():
    return {**base.source_hashes(), **{name: sha256(Path(__file__).with_name(name)) for name in
        ("encoder_retention.py", "encoder_expansion_data.py", "encoder_expansion_train.py")}}


def validate_protocol(protocol):
    expected = {"recipe": RECIPE, "seed": 17, "updates": 1000, "batch_size": 16,
        "common_documents_per_update": 12, "auxiliary_documents_per_update": 4,
        "head_learning_rate": .001, "encoder_learning_rate": 1e-5, "optimizer": "AdamW",
        "betas": [.9, .999], "epsilon": 1e-8, "weight_decay": .01,
        **base.COUNTS, "head_dropout": .1, "common_seed": 17, "auxiliary_seed": 29,
        "purpose_kl_temperature": 2., "boundary_weights": [.15, 1., 1., 1., 1.]}
    if (tuple(protocol["arms"]) != ARMS or tuple(protocol["profiles"]) != PROFILES or
            protocol["profiles"] != {name: ALL_PROFILES[name] for name in PROFILES} or
            any(protocol["training"].get(key) != value for key, value in expected.items()) or
            protocol["initialization"]["sha256"] != PARENT_SHA or
            tuple(protocol["initialization"]["trainable_prefixes"]) != base.TRAINABLE_PREFIXES):
        raise ValueError("V7 model, loss, arms or optimizer contract changed")
    flags = {key: value for key, value in DETERMINISM.items()
             if key not in {"cuda_matmul_allow_tf32", "cudnn_allow_tf32"}}
    flags["tf32"] = False
    if any(protocol["training"]["determinism"].get(k) != v for k, v in flags.items()):
        raise ValueError("Strict deterministic runtime is mandatory")
    data = protocol["data"]
    if (data["expected_rows"] != {"common_replay": 4000, ARMS[0]: 79, ARMS[1]: 152} or
            (data["source_rows"], data["new_nonempty_rows"], data["excluded_empty_rows"]) != (83, 73, 10) or
            protocol["full_run"]["training_wall_budget_seconds"] != 1200 or
            protocol["full_run"]["models"] != 4 or protocol["full_run"]["steps_per_model"] != 1000 or
            protocol["execution_canary"]["steps_per_model"] != 4 or
            protocol["execution_canary"]["models"] != 4 or
            protocol["execution_canary"]["budget_seconds_per_model"] != 120 or
            set(protocol["historical_canary"]) != set(PROFILES)):
        raise ValueError("V7 cohort or execution budget differs from its fixed contract")


def schedules(cohorts, steps):
    order = {name: schedule(len(rows), steps, 12 if name == "common_replay" else 4,
                           17 if name == "common_replay" else 29) for name, rows in cohorts.items()}
    return order, {name: hashlib.sha256(json.dumps(indices).encode()).hexdigest()
                   for name, indices in order.items()}


def step_loss(model, batch, rows, profile, anchor, row_hashes, groups, step, canary):
    if profile == "no_retention":
        task, _ = base.forward_documents(model, batch, rows)
        return task, {"components": {"task": float(task.detach()), "purpose_kl": 0.,
            "boundary_ce": 0., "weighted_total": float(task.detach())},
            "source_ids": [row["id"] for row in rows]}
    if profile != "purpose_kl_boundary_ce":
        raise ValueError("Unexpected V7 retention profile")
    common = checked_common(rows, row_hashes)
    task, outputs, features = base.forward_document_state(model, batch, rows)
    kl = purpose_kl(outputs[:12], [anchor[row["id"]] for row in common], task.new_zeros(()))
    boundary = boundary_ce(features.boundary_logits[:12], batch["metadata"][:12], common)
    # Preserve V6b's exact graph/order, including its explicit active weights.
    total = task + 1. * kl
    total = total + 1. * boundary
    report = {"components": {name: float(value.detach()) for name, value in
              (("task", task), ("purpose_kl", kl), ("boundary_ce", boundary), ("weighted_total", total))},
              "source_ids": [row["id"] for row in rows]}
    if not all(math.isfinite(value) for value in report["components"].values()):
        raise ValueError("Nonfinite V7 loss component")
    if canary and step == 0:
        report["component_gradient_paths"] = {
            "purpose_kl": component_gradients(kl, groups, True),
            "boundary_ce": component_gradients(boundary, groups, False)}
    return total, report


class Budget(TrainingBudget):
    def snapshot(self):
        return {**super().snapshot(), "scope": "Per-model canary loops; sum of all four full training loops"}


def reference_bindings(protocol, steps, closure):
    if steps == 4:
        result = {p: {name: checked_file(info, closure) for name, info in spec.items()
                      if isinstance(info, dict) and "sha256" in info}
                  for p, spec in protocol["historical_canary"].items()}
    else:
        spec = protocol["historical_full"]
        complete = read_json(checked_file(spec["completion"], closure))
        if not complete["complete"] or complete["execution_only_canary"]:
            raise ValueError("Historical full retention reference is incomplete")
        result = {}
        for profile in PROFILES:
            child = PROJECT / spec["directory"] / profile
            binding = complete["profiles"][profile]
            result[profile] = {f"{key}.json": checked_file({"path": str(child / f"{key}.json"),
                "sha256": binding[f"{key}_sha256"]}, closure) for key in ("config", "completion")}
            arm = child / "audited_teacher_auxiliary"
            info = read_json(result[profile]["completion.json"])["arms"]["audited_teacher_auxiliary"]
            result[profile]["best.pt"] = checked_file({"path": str(arm / "best.pt"),
                "sha256": binding["checkpoints"]["audited_teacher_auxiliary"]}, closure)
            result[profile]["steps.jsonl"] = checked_file({"path": str(arm / "steps.jsonl"),
                "sha256": info["steps_sha256"]}, closure)
            for name in ("training.json", "initial_trainable.pt"):
                result[profile][name] = checked_file({"path": str(arm / name), "sha256": sha256(arm / name)}, closure)
    return result


def compare_replay(directory, reference, parent, steps):
    old = torch.load(reference["best.pt"], map_location="cpu", weights_only=True)
    new = torch.load(directory / "best.pt", map_location="cpu", weights_only=True)
    old_record, new_record = read_json(reference["training.json"]), read_json(directory / "training.json")
    old_lines = [json.loads(x) for x in reference["steps.jsonl"].read_text().splitlines()]
    new_lines = [json.loads(x) for x in (directory / "steps.jsonl").read_text().splitlines()]
    old_config = read_json(reference["config.json"])
    if (old_config["determinism"] != DETERMINISM or old_record["steps"] != steps or
            new_record["steps"] != steps or len(old_lines) != steps or len(new_lines) != steps):
        raise ValueError("Old-control replay reference has wrong runtime or update count")
    for checkpoint in (old, new):
        base.verify_frozen(parent, checkpoint["model_state"])
    if any(not torch.equal(tensor, new["model_state"][name]) for name, tensor in old["model_state"].items()):
        raise ValueError("Old79 control failed exact historical67-tensor replay")
    for key in ("training_loss", "order_sha256", "initial_trainable_sha256", "final_trainable_sha256"):
        if old_record[key] != new_record[key]:
            raise ValueError(f"Old79 control replay differs in {key}")
    for old_step, new_step in zip(old_lines, new_lines, strict=True):
        if any(old_step[key] != new_step[key] for key in ("step", "loss", "components", "source_ids")):
            raise ValueError("Old79 per-step source/loss replay differs")
    initial = torch.load(directory / "initial_trainable.pt", map_location="cpu", weights_only=True)
    old_initial = torch.load(reference["initial_trainable.pt"], map_location="cpu", weights_only=True)
    if tensor_hash(initial) != tensor_hash(old_initial):
        raise ValueError("Replay original initialization differs")
    return {"all_67_tensors_exact": True, "all_losses_exact": True, "steps": steps,
            "orders_exact": True, "source_ids_exact": True,
            "reference_checkpoint_sha256": sha256(reference["best.pt"]),
            "checkpoint_sha256": sha256(directory / "best.pt")}


def validate_initial_and_final(directory, parent, record):
    initial = torch.load(directory / "initial_trainable.pt", map_location="cpu", weights_only=True)
    info = read_json(directory / "initialization.json")
    expected = base.selected_state(parent)
    if (set(initial) != set(expected) or any(not torch.equal(initial[k], v) for k, v in expected.items()) or
            info["initial_tensor_file_sha256"] != sha256(directory / "initial_trainable.pt") or
            record["initial_trainable_sha256"] != tensor_hash(expected) or
            info["initial_trainable_sha256"] != tensor_hash(expected)):
        raise ValueError("Saved initial tensors differ from original parent")
    state = torch.load(directory / "best.pt", map_location="cpu", weights_only=True)
    base.verify_frozen(parent, state["model_state"])
    changed = sum(not torch.equal(state["model_state"][name], value) for name, value in expected.items())
    if (changed != 18 or record["changed_trainable_tensors"] != changed or
            record["final_trainable_sha256"] != tensor_hash(base.selected_state(state["model_state"]))):
        raise ValueError("Actual final trainable tensors or digest differ from the registered update")
    return state


def validate_completed_canary(directory, protocol, current_sources, parent):
    config, complete = read_json(directory / "config.json"), read_json(directory / "completion.json")
    if (not complete.get("complete") or complete.get("execution_only_canary") is not True or
            config["source_sha256"] != current_sources or config["protocol_sha256"] != protocol or
            config["profiles"] != list(PROFILES) or config["arms"] != list(ARMS) or config["steps"] != 4 or
            config["determinism"] != DETERMINISM or complete["determinism"] != DETERMINISM or
            complete["config_sha256"] != sha256(directory / "config.json") or
            complete["completed_models"] != 4 or set(complete["profiles"]) != set(PROFILES)):
        raise ValueError("Full V7 requires its complete source-matched four-model execution canary")
    closure = dict(config["input_files"])
    verify_files(closure)
    reference = {p: {name: Path(value) for name, value in spec.items()} for p, spec in config["replay_references"].items()}
    for profile in PROFILES:
        child = directory / profile
        binding = complete["profiles"][profile]
        if (sha256(child / "config.json") != binding["config_sha256"] or
                sha256(child / "completion.json") != binding["completion_sha256"]):
            raise ValueError("Canary profile records changed")
        closure[str(child / "config.json")] = binding["config_sha256"]
        closure[str(child / "completion.json")] = binding["completion_sha256"]
        child_complete = read_json(child / "completion.json")
        if not child_complete["complete"] or set(child_complete["arms"]) != set(ARMS):
            raise ValueError("Canary profile is incomplete")
        for arm in ARMS:
            record = child_complete["arms"][arm]
            for filename, key in (("best.pt", "checkpoint_sha256"), ("training.json", "training_sha256"),
                                   ("steps.jsonl", "steps_sha256"), ("initial_trainable.pt", "initial_tensor_file_sha256"),
                                   ("initialization.json", "initialization_sha256")):
                closure[str(child / arm / filename)] = record[key]
            verify_files(closure)
            state = validate_initial_and_final(child / arm, parent, record)
            metadata = state["encoder_expansion"]
            if (metadata["profile"] != profile or metadata["arm"] != arm or metadata["protocol_sha256"] != protocol or
                    metadata["steps"] != 4 or metadata["determinism"] != DETERMINISM or
                    record["changed_trainable_tensors"] != 18 or
                    not math.isfinite(record["training_seconds"]) or not 0 < record["training_seconds"] <= 120):
                raise ValueError("Canary checkpoint/resource contract differs")
            lines = [json.loads(x) for x in (child / arm / "steps.jsonl").read_text().splitlines()]
            if (len(lines) != 4 or [x["step"] for x in lines] != [1, 2, 3, 4] or
                    any(len(x["source_ids"]) != 16 or set(x["gradient_norms"]) != {"block5", "block6", "head"} or
                        set(x["components"]) != {"task", "purpose_kl", "boundary_ce", "weighted_total"} or
                        any(not math.isfinite(v) or v <= 0 for v in x["gradient_norms"].values()) or
                        not all(math.isfinite(v) for v in x["components"].values()) for x in lines)):
                raise ValueError("Canary step history is incomplete")
            if profile != "no_retention":
                paths = lines[0]["component_gradient_paths"]
                for component in ("purpose_kl", "boundary_ce"):
                    for group in ("block5", "block6", "head"):
                        item = paths[component][group]
                        expected_zero = component == "boundary_ce" and group == "head"
                        if (not math.isfinite(item["l2"]) or
                                (item["l2"] != 0 if expected_zero else item["l2"] <= 0)):
                            raise ValueError("Canary retention gradient path failed")
        actual = compare_replay(child / ARMS[0], reference[profile], parent, 4)
        if actual != complete["old_control_replay"][profile]:
            raise ValueError("Canary exact old79 replay metadata differs")
    closure.update({str(directory / "config.json"): sha256(directory / "config.json"),
                    str(directory / "completion.json"): sha256(directory / "completion.json")})
    return {"directory": str(directory), "config_sha256": sha256(directory / "config.json"),
            "completion_sha256": sha256(directory / "completion.json"), "closure": closure}


def train_cell(args, model, tokenizer, parent, cohorts, cache, orders, hashes, anchor,
               profile, arm, profile_config, closure, before, budget):
    directory = args.output / profile / arm
    directory.mkdir()
    model.load_state_dict(parent["model_state"])
    model.zero_grad(set_to_none=True)
    torch.manual_seed(17)
    common, auxiliary = cohorts["common_replay"], cohorts[arm]
    first = [common[i] for i in orders["common_replay"][0]] + [auxiliary[i] for i in orders[arm][0]]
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
    torch.save({name: tensor.detach().cpu().clone() for name, tensor in base.selected_state(model.state_dict()).items()}, initial_path)
    write_json(directory / "initialization.json", {"initial_trainable_sha256": initial,
        "initial_tensor_file_sha256": sha256(initial_path), "parity": parity, "trainable_names": names})
    base.training_mode(model)
    optimizer = torch.optim.AdamW([{"params": groups["encoder"], "lr": 1e-5},
        {"params": groups["head"], "lr": .001}], weight_decay=.01, betas=(.9, .999), eps=1e-8)
    gradient_groups = {"block5": list(model.backbone.layers[5].parameters()),
        "block6": list(model.backbone.layers[6].parameters()), "head": groups["head"]}
    row_hashes = {row["id"]: digest_json(row) for row in common}
    history, gradients = [], []
    started = time.perf_counter()
    torch.cuda.reset_peak_memory_stats()
    budget.begin(profile, arm)
    for step, (common_ids, aux_ids) in enumerate(zip(orders["common_replay"], orders[arm], strict=True)):
        require_determinism()
        budget.check()
        write_json(directory / "progress.json", {"steps_completed": step, "step_in_progress": step + 1})
        torch.manual_seed(17 + step)
        rows = [common[i] for i in common_ids] + [auxiliary[i] for i in aux_ids]
        batch = base.full_batch(tokenizer, rows, args.device)
        optimizer.zero_grad(set_to_none=True)
        loss, detail = step_loss(model, batch, rows, profile, anchor, row_hashes,
                                 gradient_groups, step, args.steps == 4)
        if not bool(torch.isfinite(loss)):
            raise ValueError("Nonfinite continuation loss")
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
    frozen = base.verify_frozen(parent["model_state"], updated)
    metadata = {"profile": profile, "arm": arm, "recipe": RECIPE,
        "protocol_sha256": profile_config["protocol_sha256"], "config_sha256": sha256(args.output / profile / "config.json"),
        "steps": args.steps, **ALL_PROFILES[profile], "temperature": TEMPERATURE,
        "shared_anchor_cache_sha256": profile_config["anchor"]["cache_sha256"],
        "shared_anchor_checkpoint_sha256": profile_config["anchor"]["checkpoint_sha256"],
        "cohort_ids_sha256": digest_json([row["id"] for row in auxiliary]), "determinism": require_determinism()}
    record = {"steps": args.steps, **base.COUNTS, "frozen_tensors_unchanged": frozen,
        "initial_trainable_sha256": initial, "final_trainable_sha256": tensor_hash(base.selected_state(updated)),
        "changed_trainable_tensors": sum(not torch.equal(updated[name], parent["model_state"][name]) for name in names),
        "trainable_names": names, "order_sha256": {"common_indices": hashes["common_replay"], "auxiliary_indices": hashes[arm]},
        "common_exposure": exposure(target_records(common), orders["common_replay"]),
        "auxiliary_exposure": exposure(target_records(auxiliary), orders[arm]),
        "training_loss": history, "gradient_norms": gradients, "training_seconds": elapsed,
        "initial_parity": parity, "encoder_expansion": metadata, "steps_sha256": sha256(directory / "steps.jsonl"),
        "initial_tensor_file_sha256": sha256(initial_path),
        "initialization_sha256": sha256(directory / "initialization.json"),
        "cuda_peak_allocated_bytes": torch.cuda.max_memory_allocated(),
        "cuda_peak_reserved_bytes": torch.cuda.max_memory_reserved(), "timing_scope": "Training loop, not inference latency"}
    if record["changed_trainable_tensors"] != 18:
        raise ValueError("Not all registered trainable tensors updated")
    if args.steps == 4:
        write_json(directory / "training_only_proposal_drift.json", base.canary_drift(
            model, tokenizer, first_batch, first, first_logits, first_predictions, args.device))
    saved = {**parent, "model_state": updated, "encoder_adaptation": {"parent_sha256": PARENT_SHA,
        "arm": arm, "config_sha256": metadata["config_sha256"], "steps": args.steps,
        "execution_only_canary": args.steps == 4}, "encoder_expansion": metadata}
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
    if args.device != "cuda" or args.steps not in (4, 1000):
        raise ValueError("Registered execution uses CUDA FP32 and exactly4 or1000 updates")
    protocol = read_json(args.protocol)
    validate_protocol(protocol)
    flags = configure_determinism()
    os.environ["POSTE_OTP_DECODER"] = "python"
    before, closure = sources(), {str(args.protocol): sha256(args.protocol)}
    selection, cohorts, cache, summaries = load_data(protocol, closure)
    args.backbone = checked_file({"path": protocol["initialization"]["checkpoint"], "sha256": PARENT_SHA}, closure).parent
    model, tokenizer, parent = base.load_checkpoint(args.backbone, "cpu")
    if tensor_hash(model.state_dict()) != tensor_hash(parent["model_state"]):
        raise ValueError("Loaded model differs from original checkpoint")
    for filename, expected in parent["tokenizer_files"].items():
        checked_file({"path": str(args.backbone / filename), "sha256": expected}, closure)
    for name, rows in cohorts.items():
        lengths = [len(tokenizer.encode(row["text"]).input_ids) for row in rows]
        if max(lengths) > 512:
            raise ValueError("Full source exceeds512; cropping or dropping rows is forbidden")
        summaries[name].update(max_tokens=max(lengths), ids=[row["id"] for row in rows])
    orders, hashes = schedules(cohorts, args.steps)
    if args.steps == 1000 and hashes != protocol["training"]["expected_order_sha256"]:
        raise ValueError("Sampling schedules differ from the registered protocol")
    anchor, anchor_metadata = load_anchor(protocol, parent, cohorts["common_replay"], closure)
    references = reference_bindings(protocol, args.steps, closure)
    prerequisite = None
    if args.steps == 1000:
        if args.canary is None:
            raise ValueError("Full execution requires a completed V7 canary")
        prerequisite = validate_completed_canary(args.canary, sha256(args.protocol), before, parent["model_state"])
        closure.update(prerequisite["closure"])
    config = {"recipe": RECIPE, "protocol": str(args.protocol), "protocol_sha256": sha256(args.protocol),
        "profiles": list(PROFILES), "arms": list(ARMS), "steps": args.steps, "execution_only_canary": args.steps == 4,
        "source_sha256": before, "input_files": closure.copy(), "code_state": code_state(), "determinism": flags,
        "orders": hashes, "cohorts": summaries, "anchor": anchor_metadata, "canary_prerequisite": prerequisite,
        "replay_references": {p: {name: str(path) for name, path in spec.items()} for p, spec in references.items()},
        "versions": {name: version(name) for name in ("torch", "transformers", "tokenizers")},
        "head_learning_rate": .001, "encoder_learning_rate": 1e-5, "threshold": .5,
        "training_budget_seconds": 120 if args.steps == 4 else 1200,
        "cuda_device": torch.cuda.get_device_name(), "cuda_version": torch.version.cuda,
        "label_only_scope": "Annotated purpose/status CE only; common replay exclusively supplies retention targets"}
    write_json(args.output / "config.json", config)
    closure[str(args.output / "config.json")] = sha256(args.output / "config.json")
    complete = {"complete": False, "execution_only_canary": args.steps == 4, "profiles": {},
        "config_sha256": sha256(args.output / "config.json"), "protocol_sha256": sha256(args.protocol),
        "completed_models": 0, "old_control_replay": {}, "development_evaluation_performed": False}
    write_json(args.output / "completion.json", complete)
    budget = Budget(args.output / "training-budget.json", args.steps == 4)
    model.to(args.device)
    for profile in PROFILES:
        child_config = {**config, "profile": profile, "weights": ALL_PROFILES[profile]}
        write_json(args.output / profile / "config.json", child_config)
        closure[str(args.output / profile / "config.json")] = sha256(args.output / profile / "config.json")
        child_complete = {"complete": False, "config_sha256": sha256(args.output / profile / "config.json"),
            "arms": {}, "determinism": flags}
        write_json(args.output / profile / "completion.json", child_complete)
        for arm in ARMS:
            record = train_cell(args, model, tokenizer, parent, cohorts, cache, orders, hashes, anchor,
                profile, arm, child_config, closure, before, budget)
            if tensor_hash(anchor) != anchor_metadata["logits_sha256"]:
                raise ValueError("Detached purpose targets changed in memory")
            child_complete["arms"][arm] = record
            if arm == ARMS[0]:
                complete["old_control_replay"][profile] = compare_replay(
                    args.output / profile / arm, references[profile], parent["model_state"], args.steps)
            complete["completed_models"] += 1
            for filename, key in (("best.pt", "checkpoint_sha256"), ("training.json", "training_sha256"),
                                   ("steps.jsonl", "steps_sha256"), ("initial_trainable.pt", "initial_tensor_file_sha256"),
                                   ("initialization.json", "initialization_sha256")):
                closure[str(args.output / profile / arm / filename)] = record[key]
            write_json(args.output / profile / "completion.json", child_complete)
            write_json(args.output / "completion.json", complete)
        child_complete["complete"] = True
        write_json(args.output / profile / "completion.json", child_complete)
        closure[str(args.output / profile / "completion.json")] = sha256(args.output / profile / "completion.json")
        complete["profiles"][profile] = {"config_sha256": sha256(args.output / profile / "config.json"),
            "completion_sha256": sha256(args.output / profile / "completion.json"),
            "checkpoints": {arm: info["checkpoint_sha256"] for arm, info in child_complete["arms"].items()}}
    verify_files(closure)
    if sources() != before:
        raise ValueError("Training source changed before completion")
    complete.update(complete=True, determinism=require_determinism(), sources_unchanged=True,
                    inputs_unchanged=True, training_seconds=budget.snapshot()["training_seconds"])
    write_json(args.output / "completion.json", complete)
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/encoder_expansion_v7.json"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--steps", type=int, choices=(4, 1000), default=1000)
    parser.add_argument("--canary", type=Path)
    parser.add_argument("--device", choices=("cuda",), default="cuda")
    args = parser.parse_args()
    for key in ("protocol", "output", "canary"):
        path = getattr(args, key)
        if path is not None:
            setattr(args, key, path if path.is_absolute() else PROJECT / path)
    if args.output.exists():
        parser.error("Preserve all previous attempts; use a new output directory")
    args.output.mkdir(parents=True)
    try:
        print(json.dumps(campaign(args)), flush=True)
    except BaseException as error:
        write_json(args.output / "failure.json", {"complete": False, "error_type": type(error).__name__,
            "error": str(error), "steps": args.steps, "development_evaluation_performed": False})
        raise


if __name__ == "__main__":
    main()
