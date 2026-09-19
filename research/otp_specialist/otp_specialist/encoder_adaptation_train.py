"""Matched full-context continuation of Ettin's final two blocks and original head.

Only the frozen training selection is admitted. Cached features are an initial
numerical reference, never inputs to an optimization update. The four-step mode
is disposable execution validation; this module performs no development scoring.
"""

from __future__ import annotations

import argparse
from dataclasses import fields
import hashlib
from importlib.metadata import version
import json
import math
import os
from pathlib import Path
import shutil
import time

import torch
from torch.nn import functional as F

from .experiment import code_state, sha256, write_json
from .inference import load_checkpoint, predict_batch
from .model import EncodedFeatures
from .retained_decoder_data import (
    PARENT_SHA, cohort_summary, read_training, select_cohorts,
    source_hashes as data_source_hashes,
)
from .retained_decoder_train import ARMS, PREFIXES as HEAD_PREFIXES, exposure, schedule, tensor_hash
from .schema import PURPOSES, STATUSES
from .train import span_targets


ENCODER_PREFIXES = ("backbone.layers.5.", "backbone.layers.6.")
TRAINABLE_PREFIXES = ENCODER_PREFIXES + HEAD_PREFIXES
COUNTS = {"trainable_parameters": 1132299, "trainable_tensors": 18, "frozen_tensors": 49}
SIZES = {"common_replay": 4000, ARMS[0]: 79, ARMS[1]: 79}
RECIPE = "last_two1000"
ENCODER_SHAPES = {"attn_norm.weight": (256,), "attn.Wqkv.weight": (768, 256),
                  "attn.Wo.weight": (256, 256), "mlp_norm.weight": (256,),
                  "mlp.Wi.weight": (768, 256), "mlp.Wo.weight": (256, 384)}
TRAINABLE_SHAPES = {**{prefix + name: shape for prefix in ENCODER_PREFIXES
                      for name, shape in ENCODER_SHAPES.items()},
    "span_hidden.0.weight": (64, 256), "span_hidden.0.bias": (64,),
    "purpose.weight": (7, 64), "purpose.bias": (7,), "status.weight": (4, 64), "status.bias": (4,)}


def source_hashes():
    names = ("encoder_adaptation_train.py", "retained_decoder_train.py", "tags.py")
    return {**data_source_hashes(), **{name: sha256(Path(__file__).with_name(name)) for name in names}}


def runtime_flags():
    """Observe runtime settings without changing legacy training behavior."""
    return {"algorithms": torch.are_deterministic_algorithms_enabled(),
            "warn_only": torch.is_deterministic_algorithms_warn_only_enabled(),
            "cublas_workspace_config": os.environ.get("CUBLAS_WORKSPACE_CONFIG"),
            "cudnn_deterministic": torch.backends.cudnn.deterministic,
            "cudnn_benchmark": torch.backends.cudnn.benchmark,
            "cuda_matmul_allow_tf32": torch.backends.cuda.matmul.allow_tf32,
            "cudnn_allow_tf32": torch.backends.cudnn.allow_tf32,
            "matmul_precision": torch.get_float32_matmul_precision(),
            "torch_threads": torch.get_num_threads()}


def selected_state(state):
    return {name: value for name, value in state.items() if name.startswith(TRAINABLE_PREFIXES)}


def configure_trainable(model):
    """Fail closed on architecture changes; keep every original parameter object."""
    model.requires_grad_(False)
    groups = {"encoder": [], "head": []}
    names = []
    for name, parameter in model.named_parameters():
        if name.startswith(TRAINABLE_PREFIXES):
            parameter.requires_grad_(True)
            groups["encoder" if name.startswith(ENCODER_PREFIXES) else "head"].append(parameter)
            names.append(name)
    counts = {"trainable_parameters": sum(p.numel() for values in groups.values() for p in values),
              "trainable_tensors": len(names),
              "frozen_tensors": len(model.state_dict()) - len(names)}
    if counts != COUNTS or set(names) != set(selected_state(model.state_dict())):
        raise ValueError(f"Registered trainable parameter contract differs: {counts}")
    if {name: tuple(value.shape) for name, value in selected_state(model.state_dict()).items()} != TRAINABLE_SHAPES:
        raise ValueError("Trainable parameter names/shapes differ from the registered blocks/head")
    if model.config.dropout != .1:
        raise ValueError("Retain the original0.1 span-head dropout")
    for name in ("embedding_dropout", "attention_dropout", "mlp_dropout"):
        if getattr(model.backbone.config, name, None) != 0:
            raise ValueError(f"Encoder {name} must remain zero for matched dropout order")
    return groups, names


def training_mode(model):
    # The original classifier's functional dropout checks the parent flag.
    # The encoder is deterministic but remains differentiable in eval mode.
    model.train()
    model.backbone.eval()


def row_features(features, index):
    return EncodedFeatures(**{field.name: getattr(features, field.name)[index:index + 1]
                              for field in fields(EncodedFeatures)})


def full_batch(tokenizer, rows, device):
    batch = tokenizer.encode_batch([row["text"] for row in rows], device=device)
    if (batch["input_ids"].shape[1] > 512 or
            bool((batch["attention_mask"].sum(1) > 512).any())):
        raise ValueError("Full training context exceeds512 tokens; no cropping is allowed")
    for row, source in zip(rows, batch["metadata"], strict=True):
        if source.text != row["text"]:
            raise ValueError("Tokenizer metadata changed the original Unicode source")
        for span in row["spans"]:
            if source.text[span["start"]:span["end"]] != span["text"]:
                raise ValueError("Training span does not match its exact source")
    return batch


def forward_documents(model, batch, rows):
    """One online encoding, exact per-document candidate axes and RNG order."""
    loss, outputs, _ = forward_document_state(model, batch, rows)
    return loss, outputs


def forward_document_state(model, batch, rows):
    """Expose the same live encoding to an explicitly registered auxiliary loss."""
    features = model.encode(batch)
    device = features.byte_features.device
    starts, ends, mask, purpose, status = span_targets(rows, batch["metadata"], device)
    losses, outputs = [], []
    for index, row in enumerate(rows):
        count = len(row["spans"])
        if count == 0:
            losses.append(model.purpose.weight.sum() * 0)
            outputs.append(None)
            continue
        result = model.classify(row_features(features, index), starts[index:index + 1, :count],
                                ends[index:index + 1, :count], mask[index:index + 1, :count])
        losses.append(F.cross_entropy(result["purpose_logits"][0], purpose[index, :count]) +
                      .25 * F.cross_entropy(result["status_logits"][0], status[index, :count]))
        outputs.append(result)
    return torch.stack(losses).mean(), outputs, features


def verify_frozen(original, current):
    if set(current) != set(original):
        raise ValueError("Export changed the original model tensor keys")
    frozen = [name for name in original if not name.startswith(TRAINABLE_PREFIXES)]
    for name, value in current.items():
        if value.shape != original[name].shape or value.dtype != original[name].dtype:
            raise ValueError(f"Original tensor shape or dtype changed: {name}")
        if not bool(torch.isfinite(value).all()):
            raise ValueError(f"Nonfinite model tensor: {name}")
        if name in frozen and not torch.equal(value.detach().cpu(), original[name]):
            raise ValueError(f"Frozen original tensor changed: {name}")
    if len(frozen) != COUNTS["frozen_tensors"]:
        raise ValueError("Unexpected frozen tensor count")
    return len(frozen)


def validate_protocol(protocol):
    training = protocol["training"]
    expected = {"recipe": RECIPE, "updates": 1000, "head_learning_rate": .001,
                "encoder_learning_rate": .00001, "weight_decay": .01, "seed": 17,
                "trainable_parameters": COUNTS["trainable_parameters"], "trainable_tensors": 18,
                "frozen_tensors": 49, "head_dropout": .1, "batch_size": 16,
                "common_documents_per_update": 12, "auxiliary_documents_per_update": 4,
                "optimizer": "AdamW", "betas": [.9, .999], "epsilon": 1e-8}
    if any(training.get(name) != value for name, value in expected.items()):
        raise ValueError("Training constants differ from the prospective protocol")
    if tuple(protocol["arms"]) != ARMS or protocol["initialization"]["sha256"] != PARENT_SHA:
        raise ValueError("Arms or parent differ from the prospective protocol")
    if tuple(protocol["initialization"]["trainable_prefixes"]) != TRAINABLE_PREFIXES:
        raise ValueError("Prospective parameter allowlist differs")


def read_cohorts(selection_path, cache_path, protocol):
    if sha256(selection_path) != protocol["data"]["selection_sha256"]:
        raise ValueError("Require the exact prospectively frozen selection-v2")
    selection = json.loads(selection_path.read_text())
    if not selection["full_context_gate_passed"]:
        raise ValueError("Frozen training selection failed its full-context gate")
    if any(sha256(info["path"]) != info["sha256"] for info in selection["input_hashes"].values()):
        raise ValueError("Raw cohort input changed after the frozen selection")
    cache = torch.load(cache_path, map_location="cpu", weights_only=True)
    if (cache["selection_sha256"] != sha256(selection_path) or
            cache["inputs"] != selection["input_hashes"] or
            cache["source_sha256"] != selection["source_sha256"] or
            cache["source_sha256"] != data_source_hashes()):
        raise ValueError("Initial feature reference differs from source or selection provenance")
    inputs = selection["input_hashes"]
    for name in ("old_data", "teacher_data", "teacher_sidecar"):
        if inputs[name] != protocol["data"][name]:
            raise ValueError("Raw cohort differs from the prospective input binding")
    cohorts, groups = select_cohorts(read_training(inputs["old_data"]["path"]),
                                     read_training(inputs["teacher_data"]["path"]))
    if groups != selection["common_scene_ids"] or {name: len(rows) for name, rows in cohorts.items()} != SIZES:
        raise ValueError("Reconstructed training cohorts differ from the frozen contract")
    sidecars = [json.loads(line) for line in Path(inputs["teacher_sidecar"]["path"]).read_text().splitlines() if line]
    completeness = {row["id"]: row["candidate_annotations_complete"] for row in sidecars}
    if (len(completeness) != len(sidecars) or any(flag is not False for flag in completeness.values()) or
            completeness != selection["teacher_annotation_completeness_by_id"]):
        raise ValueError("Teacher annotation completeness was changed")
    if set(cache["cohorts"]) != set(SIZES) or set(cache["cached_decoder_max_abs_error"]) != set(SIZES):
        raise ValueError("Initial reference is missing a cohort")
    for name, rows in cohorts.items():
        reference = cache["cohorts"][name]
        if ([row["id"] for row in rows] != selection["cohorts"][name]["ids"] or
                [row["id"] for row in reference] != [row["id"] for row in rows] or
                cache["cached_decoder_max_abs_error"][name] != 0.):
            raise ValueError("Training row order or original cached parity differs")
        if any(selection["cohorts"][name][key] != value for key, value in cohort_summary(rows).items()):
            raise ValueError("Frozen cohort label/count metadata changed")
        for row, record in zip(rows, reference, strict=True):
            count = len(row["spans"])
            if (record["features"].shape != (count, 256) or
                    not bool(torch.isfinite(record["features"]).all()) or
                    record["purpose"].tolist() != [PURPOSES.index(span["purpose"]) for span in row["spans"]] or
                    record["status"].tolist() != [STATUSES.index(span["status"]) for span in row["spans"]]):
                raise ValueError("Reference features or occurrence targets differ from selected training source")
    return selection, cohorts, cache


@torch.no_grad()
def initial_parity(model, batch, rows, reference, tokenizer, device):
    model.eval()
    starts, ends, mask, _, _ = span_targets(rows, batch["metadata"], batch["input_ids"].device)
    before = model(batch, starts, ends, mask)
    source_only = [{"id": row["id"], "text": row["text"]} for row in rows]
    predictions_before = observed_predictions(model, tokenizer, source_only, device)
    groups, names = configure_trainable(model)
    after = model(batch, starts, ends, mask)
    if any(not torch.equal(value, after[name]) for name, value in before.items()):
        raise ValueError("Selecting trainable tensors changed original eval forward outputs")
    if observed_predictions(model, tokenizer, source_only, device) != predictions_before:
        raise ValueError("No-op parameter selection changed actual source-only proposals/scores")
    captured = []
    hook = model.span_hidden.register_forward_pre_hook(lambda _module, args: captured.append(args[0].detach()))
    try:
        _, actual = forward_documents(model, batch, rows)
    finally:
        hook.remove()
    if len(captured) != sum(bool(row["spans"]) for row in rows):
        raise ValueError("Online classifier did not consume exact nonempty document axes")
    maximum, feature_error, capture_index = 0., 0., 0
    for row, output in zip(rows, actual, strict=True):
        record = reference[row["id"]]
        if record["features"].shape != (len(row["spans"]), 256):
            raise ValueError("Initial reference span axis changed")
        if output is None:
            continue
        cached = record["features"].to(batch["input_ids"].device)
        live = captured[capture_index][0]
        capture_index += 1
        feature_error = max(feature_error, float((cached - live).abs().max()))
        if not torch.allclose(cached, live, atol=1e-4, rtol=1e-4):
            raise ValueError(f"Initial live/cached span inputs exceed declared tolerance: {feature_error}")
        hidden = model.span_hidden(cached)
        for key, layer in (("purpose_logits", model.purpose), ("status_logits", model.status)):
            expected, observed = layer(hidden), output[key][0]
            maximum = max(maximum, float((expected - observed).abs().max()))
            if not torch.allclose(expected, observed, atol=1e-4, rtol=1e-4):
                raise ValueError(f"Initial live/cached logits exceed declared FP32 tolerance: {maximum}")
    return groups, names, {"noop_forward_exact": True, "live_vs_cached_max_abs_error": maximum,
                            "live_vs_cached_feature_max_abs_error": feature_error,
                            "noop_actual_proposals_scores_exact": True,
                            "atol": 1e-4, "rtol": 1e-4, "training_rows": [r["id"] for r in rows]}, \
        before["boundary_logits"].detach().cpu(), predictions_before


def observed_predictions(model, tokenizer, source_only, device):
    return [{key: value for key, value in row.items() if key not in {"latency_ms", "batch_latency_ms"}}
            for row in predict_batch(model, tokenizer, source_only, device)]


def canary_drift(model, tokenizer, batch, rows, before_logits, before_predictions, device):
    model.eval()
    with torch.no_grad():
        after = model.encode(batch).boundary_logits.detach().cpu()
    predictions = observed_predictions(model, tokenizer,
        [{"id": row["id"], "text": row["text"]} for row in rows], device)
    changes = []
    for before, after_prediction in zip(before_predictions, predictions, strict=True):
        old = {(span["start"], span["end"]) for span in before["proposals"]}
        new = {(span["start"], span["end"]) for span in after_prediction["proposals"]}
        changes.append({"id": before["id"], "added": sorted(new - old), "removed": sorted(old - new)})
    return {"scope": "First scheduled training batch; unscored observations, not a quality stop gate",
            "boundary_max_abs_error": float((after - before_logits).abs().max()),
            "interval_changes": changes, "initial_predictions": before_predictions, "final_predictions": predictions}


def gradient_norms(groups):
    norms = {}
    for name, parameters in groups.items():
        if any(p.grad is None or not bool(torch.isfinite(p.grad).all()) for p in parameters):
            raise ValueError(f"Missing or nonfinite {name} gradient")
        norms[name] = float(torch.stack([p.grad.float().square().sum() for p in parameters]).sum().sqrt())
    if any(not math.isfinite(value) or value <= 0 for value in norms.values()):
        raise ValueError("A trainable parameter group received no finite nonzero gradient")
    return norms


def snapshot_inputs(args, selection):
    return {"selection": sha256(args.selection), "cache": sha256(args.cache),
            "parent": sha256(args.backbone / "best.pt"), "protocol": sha256(args.protocol),
            "raw": {name: sha256(info["path"]) for name, info in selection["input_hashes"].items()}}


def train(args, extension=None):
    os.environ["POSTE_OTP_DECODER"] = "python"
    protocol = json.loads(args.protocol.read_text())
    (validate_protocol if extension is None else extension.validate_protocol)(protocol)
    def current_sources():
        return {**source_hashes(), **({} if extension is None else extension.source_hashes())}
    before = current_sources()
    selection, cohorts, cache = read_cohorts(args.selection, args.cache, protocol)
    inputs = snapshot_inputs(args, selection)
    if inputs["parent"] != PARENT_SHA:
        raise ValueError("Only the original registered specialist may initialize either arm")
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    torch.backends.cuda.matmul.allow_tf32 = False
    model, tokenizer, parent = load_checkpoint(args.backbone, "cpu")
    if any(not torch.equal(value, model.state_dict()[name]) for name, value in parent["model_state"].items()):
        raise ValueError("Initial model parameters differ from original checkpoint")
    token_counts = {}
    for name, rows in cohorts.items():
        lengths = [len(tokenizer.encode(row["text"]).input_ids) for row in rows]
        token_counts[name] = {"max_tokens": max(lengths), "over512": sum(value > 512 for value in lengths)}
        if token_counts[name]["over512"] or any(selection["cohorts"][name][key] != value for key, value in token_counts[name].items()):
            raise ValueError("Original full-context token lengths differ from the frozen preflight")
    common_order = schedule(4000, args.steps, 12, 17)
    auxiliary_order = schedule(79, args.steps, 4, 29)
    order_hashes = {name: hashlib.sha256(json.dumps(order).encode()).hexdigest()
                    for name, order in (("common_indices", common_order), ("auxiliary_indices", auxiliary_order))}
    if args.steps == 1000 and order_hashes != protocol["training"]["expected_order_sha256"]:
        raise ValueError("Sampling schedules differ from the registered strong1000 schedules")
    if extension is not None:
        extension.prepare(args, protocol, parent, model, cohorts, cache, inputs)
    config = {"protocol": str(args.protocol), "protocol_sha256": inputs["protocol"], "recipe": RECIPE,
              "steps": args.steps, "execution_only_canary": args.steps == 4, "device": args.device,
              "input_sha256": inputs, "source_sha256": before, "code_state": code_state(),
              "order_sha256": order_hashes, "head_learning_rate": .001, "encoder_learning_rate": .00001,
              "weight_decay": .01, "seed": 17, "threshold": .5, "token_counts": token_counts,
              "loss": "Mean of16 document means: purposeCE+0.25statusCE; empty rows zero",
              "dropout": "Only original0.1 head; per-document exact candidate count, replay first, seed17+step",
              "feature_reference": "Frozen cache only for initial parity; optimization recomputes full input online",
              "checkpoint_selection": "Fixed final step; no development or training-metric selection",
              "proposal_warning": "Boundary weights are frozen but encoder-dependent boundary outputs may drift"}
    config["versions"] = {name: version(name) for name in ("torch", "transformers", "tokenizers")}
    config["cuda"] = {"version": torch.version.cuda, "device_name": torch.cuda.get_device_name(),
                      "free_total_bytes": list(torch.cuda.mem_get_info())} if args.device == "cuda" else None
    config["optimizer_groups"] = {"encoder": {"lr": .00001, "parameters": 1115136},
                                   "head": {"lr": .001, "parameters": 17163}}
    config["optimizer"] = {"name": "AdamW", "betas": [.9, .999], "eps": 1e-8, "weight_decay": .01}
    config["determinism"] = runtime_flags()
    if extension is not None:
        config.update(extension.config_fields())
    write_json(args.output / "config.json", config)
    summary = {}
    previous_training_seconds = 0.
    model.to(args.device)
    for arm in ARMS:
        directory = args.output / arm
        directory.mkdir()
        model.load_state_dict(parent["model_state"])
        model.zero_grad(set_to_none=True)
        torch.manual_seed(17)
        replay, auxiliary = cohorts["common_replay"], cohorts[arm]
        first = [replay[i] for i in common_order[0]] + [auxiliary[i] for i in auxiliary_order[0]]
        reference = {row["id"]: row for name in ("common_replay", arm) for row in cache["cohorts"][name]}
        first_batch = full_batch(tokenizer, first, args.device)
        groups, names, parity, first_logits, first_predictions = initial_parity(
            model, first_batch, first, reference, tokenizer, args.device)
        initial = tensor_hash(selected_state(model.state_dict()))
        if initial != tensor_hash(selected_state(parent["model_state"])):
            raise ValueError("Arm trainable initialization differs from the original parent")
        verify_frozen(parent["model_state"], model.state_dict())
        initial_path = directory / "initial_trainable.pt"
        torch.save({name: value.detach().cpu().clone() for name, value in selected_state(model.state_dict()).items()}, initial_path)
        write_json(directory / "initialization.json", {"initial_trainable_sha256": initial,
            "initial_tensor_file_sha256": sha256(initial_path), "parity": parity, "trainable_names": names})
        training_mode(model)
        optimizer = torch.optim.AdamW([
            {"params": groups["encoder"], "lr": .00001}, {"params": groups["head"], "lr": .001},
        ], weight_decay=.01, betas=(.9, .999), eps=1e-8)
        gradient_groups = {"block5": list(model.backbone.layers[5].parameters()),
                           "block6": list(model.backbone.layers[6].parameters()), "head": groups["head"]}
        history, gradients, updates = [], [], []
        started = time.perf_counter()
        if args.device == "cuda":
            torch.cuda.reset_peak_memory_stats()
        if extension is not None:
            extension.begin_arm(arm)
        for step, (common, aux) in enumerate(zip(common_order, auxiliary_order, strict=True)):
            if extension is not None:
                extension.check_budget()
            elapsed_now = time.perf_counter() - started
            if (args.steps == 4 and elapsed_now >= 120) or (args.steps == 1000 and previous_training_seconds + elapsed_now >= 2700):
                raise TimeoutError("Registered training wall-time cap reached; preserve attempt without changing recipe")
            write_json(directory / "progress.json", {"steps_completed": step, "step_in_progress": step + 1})
            torch.manual_seed(17 + step)
            documents = [replay[i] for i in common] + [auxiliary[i] for i in aux]
            batch = full_batch(tokenizer, documents, args.device)
            optimizer.zero_grad(set_to_none=True)
            step_metadata = {}
            if extension is None or not extension.active:
                loss, _ = forward_documents(model, batch, documents)
                if extension is not None:
                    step_metadata = extension.zero_step(loss, documents)
            else:
                task_loss, outputs, features = forward_document_state(model, batch, documents)
                loss, step_metadata = extension.loss(arm, task_loss, outputs, features, batch, documents,
                                                     gradient_groups, step, args.steps == 4)
            if not bool(torch.isfinite(loss)):
                raise ValueError("Nonfinite full-forward continuation loss")
            loss.backward()
            gradients.append(gradient_norms(gradient_groups))
            observed_step = args.steps == 4 or step in (0, args.steps - 1)
            previous = {name: p.detach().clone() for name, p in model.named_parameters()
                        if p.requires_grad} if observed_step else {}
            optimizer.step()
            if observed_step:
                delta = {group: 0. for group in groups}
                for name, value in model.named_parameters():
                    if name in previous:
                        group = "encoder" if name.startswith(ENCODER_PREFIXES) else "head"
                        difference = (value.detach() - previous[name]).float()
                        if not bool(torch.isfinite(difference).all()):
                            raise ValueError("Nonfinite parameter update")
                        delta[group] += float(difference.square().sum())
                if any(value <= 0 for value in delta.values()):
                    raise ValueError("A trainable group did not update")
                updates.append({"step": step + 1, "l2": {name: value ** .5 for name, value in delta.items()}})
            history.append(float(loss.detach()))
            with (directory / "steps.jsonl").open("a") as stream:
                stream.write(json.dumps({"step": step + 1, "loss": history[-1], "gradient_norms": gradients[-1],
                                         "training_seconds": time.perf_counter() - started, **step_metadata}) + "\n")
            if (step + 1) % 100 == 0 or step + 1 == args.steps:
                write_json(directory / "progress.json", {"steps_completed": step + 1, "training_loss": history,
                    "gradient_norms": gradients, "observed_parameter_updates": updates})
        elapsed = time.perf_counter() - started
        if extension is not None:
            extension.finish_arm()
        previous_training_seconds += elapsed
        if (args.steps == 4 and elapsed > 120) or (args.steps == 1000 and previous_training_seconds > 2700):
            raise TimeoutError("Registered training wall-time cap exceeded during final in-flight update")
        updated = {name: value.detach().cpu().clone() for name, value in model.state_dict().items()}
        frozen = verify_frozen(parent["model_state"], updated)
        record = {"steps": args.steps, **COUNTS, "frozen_tensors_unchanged": frozen,
                  "trainable_names": names, "initial_trainable_sha256": initial,
                  "final_trainable_sha256": tensor_hash(selected_state(updated)),
                  "changed_trainable_tensors": sum(not torch.equal(updated[name], parent["model_state"][name]) for name in names),
                  "order_sha256": order_hashes, "initial_parity": parity,
                  "common_exposure": exposure(cache["cohorts"]["common_replay"], common_order),
                  "auxiliary_exposure": exposure(cache["cohorts"][arm], auxiliary_order),
                  "training_loss": history, "gradient_norms": gradients, "observed_parameter_updates": updates,
                  "training_seconds": elapsed, "timing_scope": "Training execution telemetry, not inference benchmark",
                  "cuda_peak_allocated_bytes": torch.cuda.max_memory_allocated() if args.device == "cuda" else None}
        record["cuda_peak_reserved_bytes"] = torch.cuda.max_memory_reserved() if args.device == "cuda" else None
        if args.steps == 4:
            write_json(directory / "training_only_proposal_drift.json", canary_drift(
                model, tokenizer, first_batch, first, first_logits, first_predictions, args.device))
        checkpoint = {**parent, "model_state": updated, "encoder_adaptation": {
            "parent_sha256": PARENT_SHA, "arm": arm, "config_sha256": sha256(args.output / "config.json"),
            "steps": args.steps, "execution_only_canary": args.steps == 4}}
        if extension is not None:
            checkpoint["encoder_retention"] = extension.checkpoint_metadata(arm)
            record["encoder_retention"] = checkpoint["encoder_retention"]
            record["steps_sha256"] = sha256(directory / "steps.jsonl")
        torch.save(checkpoint, directory / "best.pt")
        saved = torch.load(directory / "best.pt", map_location="cpu", weights_only=True)
        if tensor_hash(saved["model_state"]) != tensor_hash(updated):
            raise ValueError("Serialized checkpoint tensors changed")
        for filename, expected in parent["tokenizer_files"].items():
            destination = directory / filename
            destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(args.backbone / filename, destination)
            if sha256(destination) != expected:
                raise ValueError("Exported tokenizer differs from original")
        write_json(directory / "training.json", record)
        summary[arm] = {key: value for key, value in record.items()
                        if key not in ("training_loss", "gradient_norms", "common_exposure", "auxiliary_exposure")}
        summary[arm]["checkpoint_sha256"] = sha256(directory / "best.pt")
        if extension is not None:
            extension.verify()
        if snapshot_inputs(args, selection) != inputs or current_sources() != before:
            raise ValueError("Source/input integrity changed before completing this arm")
        del optimizer, saved, updated
    if summary[ARMS[0]]["initial_trainable_sha256"] != summary[ARMS[1]]["initial_trainable_sha256"]:
        raise ValueError("Matched arms did not start from the same trainable tensors")
    after_inputs = snapshot_inputs(args, selection)
    complete = inputs == after_inputs and before == current_sources()
    write_json(args.output / "completion.json", {"complete": complete, "arms": summary,
        "inputs_unchanged": inputs == after_inputs, "sources_unchanged": before == current_sources(),
        "execution_only_canary": args.steps == 4, "development_evaluation_performed": False,
        "determinism": runtime_flags()})
    if not complete:
        raise ValueError("Training source or input integrity changed")
    print(json.dumps({"complete": True, "steps": args.steps, "arms": list(summary)}))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--backbone", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--selection", type=Path, default=Path("artifacts/retained-decoder-data-v3/selection-v2.json"))
    parser.add_argument("--cache", type=Path, default=Path("artifacts/retained-decoder-data-v3/span-cache.pt"))
    parser.add_argument("--protocol", type=Path, default=Path("experiments/encoder_adaptation_v5.json"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--steps", type=int, choices=(4, 1000), default=1000)
    parser.add_argument("--device", choices=("cpu", "cuda"), default="cuda")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve prior attempts; use a new output directory")
    args.output.mkdir(parents=True)
    try:
        train(args)
    except Exception as error:
        write_json(args.output / "failure.json", {"complete": False, "error_type": type(error).__name__,
                                                  "error": str(error), "steps": args.steps})
        raise


if __name__ == "__main__":
    main()
