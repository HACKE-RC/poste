"""Fixed eight-model deterministic retention evaluation with audited, reused development controls.

No training or threshold selection occurs here. Every final training arm must
pass provenance and actual frozen-tensor checks before the first model forward.
"""
from __future__ import annotations

import argparse
from collections import Counter
import json
import hashlib
import math
import os
from pathlib import Path

import torch

from .context_window_evaluate import compare_predictions, validate_control_pass
from .encoder_adaptation_evaluate import PREFIXES, PARAMETERS, capture_adapted, capture_controls, validate_parent_metadata
from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json
from .inference import load_checkpoint
from .retained_decoder_evaluate import ADAPTED_ARMS, DATASETS, accounting, evaluate_dataset, runtime_hashes, verify_files
from .retained_decoder_train import schedule, tensor_hash

PROFILES = {"no_retention": {"purpose_kl_weight": 0., "boundary_ce_weight": 0.},
            "purpose_kl": {"purpose_kl_weight": 1., "boundary_ce_weight": 0.},
            "boundary_ce": {"purpose_kl_weight": 0., "boundary_ce_weight": 1.},
            "purpose_kl_boundary_ce": {"purpose_kl_weight": 1., "boundary_ce_weight": 1.}}
ACTIVE_PROFILES = tuple(name for name in PROFILES if name != "no_retention")
RECIPE = "last_two1000_retention_v6b"
EXPECTED_ROWS = 12992
DETERMINISM = {"algorithms": True, "warn_only": False, "cublas_workspace_config": ":4096:8",
               "cudnn_deterministic": True, "cudnn_benchmark": False,
               "cuda_matmul_allow_tf32": False, "cudnn_allow_tf32": False,
               "matmul_precision": "highest", "torch_threads": 1}
METRICS = ("correct_actions", "correct_positive_actions", "wrong_nonempty_actions", "no_code_false_positives",
           "true_positive_codes", "false_positive_codes", "false_negative_codes", "proposal_recall")


def read_json(path):
    return json.loads(Path(path).read_text())


def sources():
    names = ("encoder_retention_evaluate.py", "encoder_adaptation_evaluate.py",
             "context_window_evaluate.py", "retained_decoder_train.py")
    return {**runtime_hashes(), **{name: sha256(Path(__file__).with_name(name)) for name in names}}


def resolve(root, path):
    path = Path(path)
    return path.resolve() if path.is_absolute() else (Path(root) / path).resolve()


def bind(files, path, expected=None):
    path = Path(path).resolve()
    actual = sha256(path)
    if expected is not None and actual != expected:
        raise ValueError(f"Frozen artifact changed: {path}")
    if str(path) in files and files[str(path)] != actual:
        raise ValueError(f"Conflicting artifact identity: {path}")
    files[str(path)] = actual
    return actual


def validate_determinism(actual):
    if (actual != DETERMINISM or any(type(actual[key]) is not type(value) for key, value in DETERMINISM.items())):
        raise ValueError("Recorded actual deterministic training flags differ from the strict V6b contract")


def validate_protocol(protocol):
    evaluation, training = protocol["evaluation"], protocol["training"]
    flags = training["determinism"]
    declared = {key: flags[key] for key in DETERMINISM if key not in {"cuda_matmul_allow_tf32", "cudnn_allow_tf32"}}
    declared.update(cuda_matmul_allow_tf32=flags["tf32"], cudnn_allow_tf32=flags["tf32"])
    validate_determinism(declared)
    expected = {"recipe": RECIPE, "updates": 1000, "seed": 17, "head_learning_rate": .001,
                "encoder_learning_rate": .00001, "trainable_parameters": PARAMETERS,
                "trainable_tensors": 18, "frozen_tensors": 49, "batch_size": 16,
                "common_documents_per_update": 12, "auxiliary_documents_per_update": 4}
    if (protocol["profiles"] != PROFILES or protocol["arms"] != list(ADAPTED_ARMS)
            or any(training.get(key) != value for key, value in expected.items())
            or protocol["purpose_retention"]["temperature"] != 2.
            or tuple(protocol["initialization"]["trainable_prefixes"]) != PREFIXES
            or (evaluation["expected_new_predictions"], evaluation["models"], evaluation["window_max_tokens"],
                evaluation["window_overlap_tokens"], evaluation["threshold"], evaluation["batch_size"])
            != (EXPECTED_ROWS, 8, 512, 64, .5, 16)
            or evaluation["datasets"] != {name: item[3] for name, item in DATASETS.items()}):
        raise ValueError("Unexpected retention profile, training or fixed evaluation contract")


def projected_runtime(campaign, provenance, current):
    """Validate both historical layers, then project the outer layer for reuse.

    V5 bound additional wrapper files in the outer campaign. Inner passes bind
    precisely the core inference closure. All hashes in both layers are checked;
    projection does not waive the additional outer source checks.
    """
    outer = campaign["runtime_before"]
    inner = provenance["runtime_before"]
    if (outer != campaign["runtime_after"] or inner != provenance["runtime_after"]
            or set(inner) != set(runtime_hashes()) or not set(inner) <= set(outer)
            or any(current.get(name) != digest for name, digest in outer.items())
            or any(outer[name] != digest for name, digest in inner.items())):
        raise ValueError("Historical outer/inner runtime layer or current source hash differs")
    return {**campaign, "runtime_before": inner, "runtime_after": inner}


def validate_source_records(rows, predictions):
    """Failed rows remain measurable; malformed source entries fail integrity."""
    if not accounting(rows, predictions)["complete"]:
        raise ValueError("Prediction identities missing, duplicated or unexpected")
    texts = {row["id"]: row["text"] for row in rows}
    for prediction in predictions:
        text = texts[prediction["id"]]
        for field in ("spans", "proposals", "unresolved"):
            entries = prediction.get(field, [])
            if not isinstance(entries, list):
                raise ValueError("Source prediction field must be a list")
            for span in entries:
                if not isinstance(span, dict):
                    raise ValueError("Source entry must be an object")
                start, end = span.get("start"), span.get("end")
                if (type(start) is not int or type(end) is not int or not 0 <= start < end <= len(text)
                        or text[start:end] != span.get("text")):
                    raise ValueError("Source-invalid prediction or proposal interval/text")
                for key in ("score", "boundary_confidence", "boundary_score"):
                    if key in span and (isinstance(span[key], bool) or not isinstance(span[key], (int, float))
                                        or not math.isfinite(span[key]) or not 0 <= span[key] <= 1):
                        raise ValueError("Source entry score is not finite and within [0,1]")
    metrics = evaluate_predictions(rows, predictions, threshold=.5)
    if metrics["run_errors"] or any(item["proposal_errors"] for item in metrics["examples"]):
        raise ValueError("Invalid prediction/proposal records")
    return metrics


def capture_v5_controls(root, protocol, datasets):
    reference = protocol["baseline"]
    path = resolve(root, reference["reuse_campaign"])
    files = {}
    bind(files, path, reference["campaign_sha256"])
    campaign = read_json(path)
    audit_path = resolve(root, reference["independent_recount"]["path"])
    bind(files, audit_path, reference["independent_recount"]["sha256"])
    audit = read_json(audit_path)
    if (campaign.get("complete") is not True or campaign.get("processing_complete") is not True
            or audit.get("checks_passed") is not True or audit.get("campaign_sha256") != sha256(path)
            or audit.get("control_campaign_sha256") != protocol["frozen_control"]["campaign_sha256"]
            or audit.get("new_prediction_rows") != 3248
            or set(campaign["models"]) != set(ADAPTED_ARMS)
            or campaign["datasets"] != {name: m for name, (_, m) in datasets.items()}
            or len(campaign["passes"]) != 8):
        raise ValueError("V5 audited controls do not bind the expected completed models and selections")
    files.update(campaign["frozen_artifacts"])
    verify_files(files)
    current = sources()
    predictions = {}
    for name, (rows, metadata) in datasets.items():
        for arm in ADAPTED_ARMS:
            matches = [item for item in campaign["passes"] if item["model"] == arm and item["dataset"] == name]
            if len(matches) != 1:
                raise ValueError("Missing or duplicate V5 control pass")
            item = matches[0]
            target = path.parent / arm / name
            provenance = read_json(target.with_suffix(".provenance.json"))
            view = projected_runtime(campaign, provenance, current)
            if provenance.get("decoder") != "python":
                raise ValueError("Historical decoder differs")
            prediction, bound = validate_control_pass(view, item, path.parent, rows, metadata, campaign["models"][arm])
            validate_source_records(rows, prediction)
            predictions[arm, name] = prediction
            files.update(bound)
            if "comparison_sha256" in item:
                bind(files, target.with_suffix(".comparison.json"), item["comparison_sha256"])
    for name, digest in campaign["runtime_before"].items():
        bind(files, Path(__file__).with_name(name), digest)
    return predictions, files, campaign


def expected_retention(protocol, protocol_sha, profile, arm, anchor):
    return {"profile": profile, "protocol_sha256": protocol_sha, "determinism": DETERMINISM,
            **protocol["profiles"][profile], "temperature": protocol["purpose_retention"]["temperature"],
            "anchor_checkpoint_sha256": anchor.get("checkpoint_sha256"),
            "anchor_cache_sha256": anchor.get("cache_sha256")}


def validate_profile_config(protocol_path, protocol, profile, config, completion, initial_sha):
    validate_determinism(config.get("determinism"))
    validate_determinism(completion.get("determinism"))
    training = protocol["training"]
    expected = {"recipe": RECIPE, "steps": 1000, "execution_only_canary": False, "seed": 17,
                "threshold": .5, "head_learning_rate": .001, "encoder_learning_rate": .00001,
                "weight_decay": .01, "protocol_sha256": sha256(protocol_path),
                "order_sha256": training["expected_order_sha256"]}
    if (any(config.get(key) != value for key, value in expected.items())
            or completion.get("complete") is not True or completion.get("execution_only_canary") is not False
            or completion.get("development_evaluation_performed") is not False
            or completion.get("inputs_unchanged") is not True or completion.get("sources_unchanged") is not True
            or set(completion.get("arms", {})) != set(ADAPTED_ARMS)):
        raise ValueError("Require each completed fixed-final retention pair with unchanged inputs and sources")
    retention = config.get("encoder_retention", {})
    validate_determinism(retention.get("determinism"))
    if (retention.get("profile") != profile
            or any(retention.get(key) != value for key, value in protocol["profiles"][profile].items())
            or retention.get("temperature") != 2. or retention.get("protocol_sha256") != sha256(protocol_path)
            or set(retention.get("anchors", {})) != (set(ADAPTED_ARMS) if PROFILES[profile]["purpose_kl_weight"] else set())):
        raise ValueError("Profile configuration changes retention weights, temperature or anchor arms")
    for arm, item in completion["arms"].items():
        if (item.get("steps") != 1000 or item.get("trainable_parameters") != PARAMETERS
                or item.get("trainable_tensors") != 18 or item.get("frozen_tensors_unchanged") != 49
                or item.get("initial_trainable_sha256") != initial_sha
                or item.get("order_sha256") != training["expected_order_sha256"]):
            raise ValueError("Final arms differ in parameters, parent initialization or registered sampling")


def factorial_effects(cells):
    """Descriptive differences, never a seed-level significance estimate."""
    if set(cells) != set(PROFILES):
        raise ValueError("The descriptive 2x2 requires all four cells")
    result = {}
    for metric in METRICS:
        values = [cells[name][metric] for name in ("no_retention", "purpose_kl", "boundary_ce", "purpose_kl_boundary_ce")]
        if any(value is None for value in values):
            result[metric] = None
            continue
        base, purpose, boundary, both = values
        result[metric] = {"purpose_main_difference": ((purpose - base) + (both - boundary)) / 2,
                          "boundary_main_difference": ((boundary - base) + (both - purpose)) / 2,
                          "interaction_difference": both - purpose - boundary + base,
                          "units": "recall fraction" if metric == "proposal_recall" else "messages or code values (count)"}
    return {"scope": "Descriptive one-seed differences on repeatedly used development; correlated views; no significance claim",
            "baseline_reused": False, "zero_cell": "contemporary deterministic no_retention", "effects": result}


def validate_global_config(protocol_path, config_path, config, completion):
    validate_determinism(config.get("determinism"))
    validate_determinism(completion.get("determinism"))
    if (config.get("mode") != "full" or config.get("profiles") != list(PROFILES)
            or config.get("steps_per_arm") != 1000 or config.get("execution_only_canary") is not False
            or config.get("protocol_sha256") != sha256(protocol_path)
            or config.get("training_budget_seconds") != 1200
            or config.get("development_evaluation_performed") is not False
            or completion.get("complete") is not True or completion.get("execution_only_canary") is not False
            or completion.get("config_sha256") != sha256(config_path)
            or completion.get("protocol_sha256") != sha256(protocol_path)
            or completion.get("sources_unchanged") is not True or completion.get("inputs_unchanged") is not True
            or completion.get("development_evaluation_performed") is not False
            or completion.get("completed_training_arms") != 8 or set(completion.get("profiles", {})) != set(PROFILES)
            or completion.get("base_reference") is not None
            or not isinstance(completion.get("training_seconds"), (int, float))
            or not math.isfinite(completion["training_seconds"]) or not 0 < completion["training_seconds"] <= 1200):
        raise ValueError("Require the complete eight-model fixed-final campaign within the shared budget")
    for record in completion["profiles"].values():
        if set(record.get("checkpoints", {})) != set(ADAPTED_ARMS):
            raise ValueError("All eight fixed-final checkpoints must be declared before inference")


def validate_canary_tensor_parity(parent, base, zero):
    original = parent["model_state"]
    if (len(original) != 67 or set(base["model_state"]) != set(original)
            or set(zero["model_state"]) != set(original)):
        raise ValueError("Contemporary canary tensor inventory differs from the pinned parent")
    for checkpoint in (base, zero):
        validate_parent_metadata(checkpoint, parent)
        for name, value in checkpoint["model_state"].items():
            if (value.shape != original[name].shape or value.dtype != original[name].dtype
                    or not bool(torch.isfinite(value).all())
                    or (not name.startswith(PREFIXES) and not torch.equal(value, original[name]))):
                raise ValueError("Contemporary canary changed frozen tensors or their shape/dtype")
    if any(not torch.equal(value, zero["model_state"][name]) for name, value in base["model_state"].items()):
        raise ValueError("Contemporary base and inactive extension are not exactly equal")


def validate_contemporary_canary(root, protocol, protocol_path, canary, prerequisite, completion, files, parent):
    """Recheck the actual four-step parity artifacts, not a truthy pass marker."""
    base_binding = completion.get("base_reference")
    if not base_binding or prerequisite.get("base_reference") != base_binding:
        raise ValueError("Full run does not bind its contemporary base-reference canary")
    validate_determinism(base_binding.get("determinism"))
    if set(base_binding.get("training_records", {})) != set(ADAPTED_ARMS):
        raise ValueError("Contemporary base-reference training records are not hash-bound")
    base_directory = resolve(root, base_binding["directory"])
    if base_directory != (canary / "base_reference").resolve():
        raise ValueError("Contemporary reference must belong to this canary, not historical V5")
    zero_directory = canary / "no_retention"
    zero_binding = completion["profiles"]["no_retention"]
    configs, completions = {}, {}
    for name, directory, binding in (("base", base_directory, base_binding), ("zero", zero_directory, zero_binding)):
        for kind in ("config", "completion"):
            bind(files, directory / f"{kind}.json", binding[f"{kind}_sha256"])
        configs[name], completions[name] = read_json(directory / "config.json"), read_json(directory / "completion.json")
        validate_determinism(configs[name].get("determinism"))
        validate_determinism(completions[name].get("determinism"))
        if (configs[name].get("steps") != 4 or configs[name].get("execution_only_canary") is not True
                or completions[name].get("complete") is not True
                or completions[name].get("execution_only_canary") is not True
                or completions[name].get("sources_unchanged") is not True
                or completions[name].get("inputs_unchanged") is not True
                or completions[name].get("development_evaluation_performed") is not False
                or set(completions[name].get("arms", {})) != set(ADAPTED_ARMS)
                or set(binding.get("checkpoints", {})) != set(ADAPTED_ARMS)):
            raise ValueError("Contemporary reference/inactive canary is incomplete or not four steps")
    validate_determinism(configs["zero"].get("encoder_retention", {}).get("determinism"))
    base_spec = protocol["base_protocol"]
    if (configs["base"].get("recipe") != "last_two1000"
            or configs["base"].get("protocol_sha256") != base_spec["sha256"]
            or resolve(root, configs["base"]["protocol"]) != resolve(root, base_spec["path"])
            or configs["zero"].get("recipe") != RECIPE
            or configs["zero"].get("protocol_sha256") != sha256(protocol_path)
            or resolve(root, configs["zero"]["protocol"]) != protocol_path.resolve()
            or configs["zero"].get("encoder_retention", {}).get("profile") != "no_retention"
            or configs["base"].get("input_sha256") != {**configs["zero"]["input_sha256"], "protocol": base_spec["sha256"]}
            or any(configs["zero"]["source_sha256"].get(name) != digest for name, digest in configs["base"]["source_sha256"].items())):
        raise ValueError("Contemporary canary protocols, common sources or input identity differ")
    orders = {key: hashlib.sha256(json.dumps(schedule(size, 4, count, seed)).encode()).hexdigest()
              for key, size, count, seed in (("common_indices", 4000, 12, 17), ("auxiliary_indices", 79, 4, 29))}
    initial = tensor_hash({name: value for name, value in parent["model_state"].items() if name.startswith(PREFIXES)})
    for arm in ADAPTED_ARMS:
        loaded, records, hashes = {}, {}, {}
        for name, directory, binding in (("base", base_directory, base_binding), ("zero", zero_directory, zero_binding)):
            hashes[name] = bind(files, directory / arm / "best.pt", binding["checkpoints"][arm])
            bind(files, directory / arm / "training.json", binding.get("training_records", {}).get(arm))
            loaded[name] = torch.load(directory / arm / "best.pt", weights_only=True, map_location="cpu")
            records[name] = read_json(directory / arm / "training.json")
            expected = {"parent_sha256": protocol["initialization"]["sha256"], "arm": arm,
                        "config_sha256": binding["config_sha256"], "steps": 4, "execution_only_canary": True}
            adaptation = loaded[name].get("encoder_adaptation", {})
            if (any(adaptation.get(key) != value for key, value in expected.items())
                    or records[name].get("steps") != 4 or records[name].get("initial_trainable_sha256") != initial
                    or records[name].get("order_sha256") != orders or configs[name].get("order_sha256") != orders
                    or len(records[name].get("training_loss", [])) != 4
                    or any(not math.isfinite(value) for value in records[name]["training_loss"])
                    or completions[name]["arms"][arm]["checkpoint_sha256"] != hashes[name]):
                raise ValueError("Contemporary four-step source/order/checkpoint identity differs")
        validate_canary_tensor_parity(parent, loaded["base"], loaded["zero"])
        if "encoder_retention" in loaded["base"] or loaded["zero"].get("encoder_retention") != expected_retention(
                protocol, sha256(protocol_path), "no_retention", arm, {}):
            raise ValueError("Contemporary comparison is not base-only versus inactive retention")
        final = tensor_hash({name: value for name, value in loaded["zero"]["model_state"].items() if name.startswith(PREFIXES)})
        report = completion["zero_retention_parity"][arm]
        if (records["base"]["training_loss"] != records["zero"]["training_loss"]
                or any(records[name].get("final_trainable_sha256") != final for name in ("base", "zero"))
                or report.get("all_67_tensors_exact") is not True or report.get("four_losses_exact") is not True
                or report.get("order_exact") is not True or report.get("final_trainable_sha256") != final
                or report.get("reference_checkpoint_sha256") != hashes["base"]
                or report.get("new_checkpoint_sha256") != hashes["zero"]):
            raise ValueError("Exact contemporary canary losses/tensors do not support its reported gate")


def capture_training_inputs(root, protocol, protocol_path, directory, config, files, parent):
    """Resolve recorded paths, preserving the historical source snapshot as well."""
    if resolve(root, config["protocol"]) != protocol_path.resolve():
        raise ValueError("Global training protocol path differs")
    for path, digest in config["input_files"].items():
        bind(files, resolve(root, path), digest)
    for name, digest in config["source_sha256"].items():
        if Path(name).name != name:
            raise ValueError("Training source name must be a module filename")
        bind(files, Path(__file__).with_name(name), digest)
        bind(files, directory / "source-snapshot" / name, digest)
    selection_path = resolve(root, protocol["data"]["selection"])
    bind(files, selection_path, protocol["data"]["selection_sha256"])
    if (config["selection"].get("sha256") != sha256(selection_path)
            or resolve(root, config["selection"]["path"]) != selection_path):
        raise ValueError("Global training selection differs from the registered source")
    selection = read_json(selection_path)
    if not selection.get("full_context_gate_passed"):
        raise ValueError("Whole-source training context gate did not pass")
    raw = {}
    for name, item in selection["input_hashes"].items():
        raw[name] = bind(files, resolve(root, item["path"]), item["sha256"])
    for name in ("old_data", "teacher_data", "teacher_sidecar"):
        if selection["input_hashes"][name] != protocol["data"][name]:
            raise ValueError("Frozen raw training cohort or annotation-completeness sidecar differs")
    cache_path = resolve(root, config["span_cache"]["path"])
    bind(files, cache_path, config["span_cache"]["sha256"])
    prerequisites = config.get("canary_prerequisite") or {}
    canary = resolve(root, prerequisites["directory"])
    bind(files, canary / "config.json", prerequisites["config_sha256"])
    bind(files, canary / "completion.json", prerequisites["completion_sha256"])
    completed_canary = read_json(canary / "completion.json")
    canary_config = read_json(canary / "config.json")
    validate_determinism(canary_config.get("determinism"))
    validate_determinism(completed_canary.get("determinism"))
    if (completed_canary.get("complete") is not True or completed_canary.get("execution_only_canary") is not True
            or completed_canary.get("protocol_sha256") != sha256(protocol_path)
            or set(completed_canary.get("profiles", {})) != set(PROFILES)
            or set(completed_canary.get("zero_retention_parity") or {}) != set(ADAPTED_ARMS)):
        raise ValueError("Full training does not bind a successful zero-plus-three-profile canary")
    validate_contemporary_canary(root, protocol, protocol_path, canary, prerequisites, completed_canary, files, parent)
    manifest_binding = prerequisites["anchor_manifest"]
    if completed_canary["anchor_manifest"] != manifest_binding:
        raise ValueError("Canary anchor binding differs from the validated prerequisite")
    bind(files, resolve(root, manifest_binding["path"]), manifest_binding["sha256"])
    canary_manifest = read_json(resolve(root, manifest_binding["path"]))
    if prerequisites["anchor_logits_sha256"] != {arm: info["logits_sha256"] for arm, info in canary_manifest["anchors"].items()}:
        raise ValueError("Canary target logits differ from the validated prerequisite")
    for path, digest in canary_manifest["closure"].items():
        bind(files, resolve(root, path), digest)
    inputs = {"selection": sha256(selection_path), "cache": sha256(cache_path), "parent": protocol["initialization"]["sha256"],
              "protocol": sha256(protocol_path), "raw": raw}
    return selection, inputs


def validate_training_record(directory, record, summary, cohort_ids, profile, arm, expected, files):
    for key, value in summary.items():
        if key != "checkpoint_sha256" and record.get(key) != value:
            raise ValueError("Training record and hash-bound completion disagree")
    parity = record.get("initial_parity", {})
    if (parity.get("noop_forward_exact") is not True or parity.get("noop_actual_proposals_scores_exact") is not True
            or parity.get("atol") != 1e-4 or parity.get("rtol") != 1e-4):
        raise ValueError("Original no-op training initialization parity did not pass")
    if record.get("encoder_retention") != expected or len(record.get("training_loss", [])) != 1000:
        raise ValueError("Training retention metadata or fixed update history differs")
    steps_path = directory / "steps.jsonl"
    bind(files, steps_path, record["steps_sha256"])
    steps = read_rows(steps_path)
    orders = {"common_replay": schedule(4000, 1000, 12, 17), arm: schedule(79, 1000, 4, 29)}
    if len(steps) != 1000:
        raise ValueError("Every fixed optimizer update must be accounted")
    for index, step in enumerate(steps):
        ids = [cohort_ids[name][i] for name in ("common_replay", arm) for i in orders[name][index]]
        components = step.get("components", {})
        if (step.get("step") != index + 1 or step.get("source_ids") != ids
                or set(components) != {"task", "purpose_kl", "boundary_ce", "weighted_total"}
                or any(not isinstance(value, (float, int)) or not math.isfinite(value) for value in components.values())):
            raise ValueError("Step data order or finite component accounting differs")
        total = components["task"] + sum(PROFILES[profile][key + "_weight"] * components[key] for key in ("purpose_kl", "boundary_ce"))
        if (not math.isclose(components["weighted_total"], total, rel_tol=1e-5, abs_tol=1e-6)
                or step["loss"] != components["weighted_total"] or step["loss"] != record["training_loss"][index]):
            raise ValueError("Saved objective components do not match the declared weighted loss")
    for name, field in (("common_replay", "common_exposure"), (arm, "auxiliary_exposure")):
        visits = Counter(i for batch in orders[name] for i in batch)
        expected_visits = {identifier: visits[i] for i, identifier in enumerate(cohort_ids[name])}
        if record[field]["row_visits"] != expected_visits or record[field]["documents"] != sum(visits.values()):
            raise ValueError("Reported per-document training exposure differs")


def validate_anchor_payload(payload, anchor, arm, inputs, ids, tokenizer_files):
    rows = payload.get("rows", [])
    if (payload.get("arm") != arm or payload.get("temperature") != 2.
            or payload.get("checkpoint_sha256") != anchor["checkpoint_sha256"]
            or payload.get("input_sha256") != inputs or payload.get("tokenizer_files") != tokenizer_files
            or [row.get("id") for row in rows] != ids):
        raise ValueError("Detached target payload changed source, temperature or candidate order")
    logits = {row["id"]: row["logits"] for row in rows}
    if (any(not isinstance(value, torch.Tensor) or value.dtype != torch.float32 or value.ndim != 2
            or value.shape[1] != 7 or value.requires_grad or not bool(torch.isfinite(value).all())
            for value in logits.values()) or sum(len(value) for value in logits.values()) != anchor["spans"]
            or tensor_hash(logits) != anchor["logits_sha256"]):
        raise ValueError("Detached purpose target tensors differ from their immutable cache")
    row_hashes = [(row["id"], row["row_sha256"]) for row in rows]
    ordered = hashlib.sha256(json.dumps(row_hashes, sort_keys=True, ensure_ascii=False).encode()).hexdigest()
    if payload.get("ordered_common_rows_sha256") != ordered or anchor["ordered_common_rows_sha256"] != ordered:
        raise ValueError("Target cache ordered source-row identity differs")


def capture_anchor_manifest(root, protocol, directory, files, inputs, ids, tokenizer_files, binding):
    path = directory / "anchors" / "manifest.json"
    if resolve(root, binding["path"]) != path.resolve():
        raise ValueError("Global completion binds a different anchor manifest")
    bind(files, path, binding["sha256"])
    manifest = read_json(path)
    if set(manifest["anchors"]) != set(ADAPTED_ARMS):
        raise ValueError("Both independent historical purpose anchors are required")
    if (manifest["selection"] != {"path": protocol["data"]["selection"], "sha256": inputs["selection"]}
            or manifest["span_cache"]["sha256"] != inputs["cache"]
            or manifest["raw_inputs"] != {name: protocol["data"][name] for name in ("old_data", "teacher_data", "teacher_sidecar")}):
        raise ValueError("Target cache original feature/source lineage differs")
    bind(files, resolve(root, manifest["span_cache"]["path"]), inputs["cache"])
    for path, digest in manifest["closure"].items():
        bind(files, resolve(root, path), digest)
    for arm, anchor in manifest["anchors"].items():
        spec = protocol["anchors"][arm]
        if (resolve(root, anchor["checkpoint"]) != resolve(root, spec["directory"]) / "best.pt"
                or anchor["checkpoint_sha256"] != spec["checkpoint_sha256"]
                or anchor.get("documents") != 4000 or anchor.get("spans") != 5544
                or anchor.get("frozen_tensors_verified") != 61
                or resolve(root, anchor["cache"]) != (directory / "anchors" / f"{arm}.pt").resolve()):
            raise ValueError("Purpose target cache uses the wrong historical arm or common cohort")
        bind(files, resolve(root, anchor["checkpoint"]), anchor["checkpoint_sha256"])
        cache_path = resolve(root, anchor["cache"])
        bind(files, cache_path, anchor["cache_sha256"])
        payload = torch.load(cache_path, weights_only=True, map_location="cpu")
        validate_anchor_payload(payload, anchor, arm, inputs, ids, tokenizer_files)
    return manifest["anchors"]


def prepare(root, output, protocol_path, training_run):
    root, output, protocol_path, training_run = map(lambda p: Path(p).resolve(), (root, output, protocol_path, training_run))
    if output.exists():
        raise ValueError("Preserve earlier evaluation attempts")
    protocol = read_json(protocol_path)
    validate_protocol(protocol)
    config_path, completion_path = training_run / "config.json", training_run / "completion.json"
    config, completion = read_json(config_path), read_json(completion_path)
    validate_global_config(protocol_path, config_path, config, completion)
    datasets, controls, files, frozen_campaign = capture_controls(root, protocol)
    v5_controls, v5_files, v5_campaign = capture_v5_controls(root, protocol, datasets)
    files.update(v5_files)
    for path in (protocol_path, config_path, completion_path):
        bind(files, path)
    bind(files, resolve(root, protocol["base_protocol"]["path"]), protocol["base_protocol"]["sha256"])
    parent_path = resolve(root, protocol["initialization"]["checkpoint"])
    parent_sha = bind(files, parent_path, protocol["initialization"]["sha256"])
    if parent_sha != frozen_campaign["models"]["unchanged"]["checkpoint_sha256"]:
        raise ValueError("Initialization changed from the unchanged historical reference")
    parent = torch.load(parent_path, weights_only=True, map_location="cpu")
    initial = tensor_hash({name: value for name, value in parent["model_state"].items() if name.startswith(PREFIXES)})
    selection, inputs = capture_training_inputs(root, protocol, protocol_path, training_run, config, files, parent)
    cohort_ids = {name: selection["cohorts"][name]["ids"] for name in ("common_replay", *ADAPTED_ARMS)}
    if any(len(ids) != (4000 if name == "common_replay" else 79) or len(ids) != len(set(ids)) for name, ids in cohort_ids.items()):
        raise ValueError("Training cohort occurrence identity changed")
    anchors = capture_anchor_manifest(root, protocol, training_run, files, inputs, cohort_ids["common_replay"],
                                      parent["tokenizer_files"], completion["anchor_manifest"])
    if config["canary_prerequisite"]["anchor_logits_sha256"] != {arm: info["logits_sha256"] for arm, info in anchors.items()}:
        raise ValueError("Full-run targets differ from the checked canary targets")
    models = {}
    for profile in PROFILES:
        directory = training_run / profile
        binding = completion["profiles"][profile]
        profile_config_path, profile_complete_path = directory / "config.json", directory / "completion.json"
        config_sha = bind(files, profile_config_path, binding["config_sha256"])
        bind(files, profile_complete_path, binding["completion_sha256"])
        child, complete = read_json(profile_config_path), read_json(profile_complete_path)
        validate_profile_config(protocol_path, protocol, profile, child, complete, initial)
        if (resolve(root, child["protocol"]) != protocol_path or child["input_sha256"] != inputs
                or child["source_sha256"] != config["source_sha256"]
                or child["encoder_retention"]["anchors"] != (anchors if PROFILES[profile]["purpose_kl_weight"] else {})):
            raise ValueError("Profile source/input/anchor identity differs from the full campaign")
        for arm in ADAPTED_ARMS:
            summary = complete["arms"][arm]
            if summary["checkpoint_sha256"] != binding["checkpoints"][arm]:
                raise ValueError("Global/profile checkpoint hash differs")
            target = directory / arm
            record = capture_adapted(target, summary["checkpoint_sha256"], arm=arm, parent=parent,
                                     parent_sha=parent_sha, config_sha=config_sha)
            files.update(record["files"])
            checkpoint = torch.load(target / "best.pt", weights_only=True, map_location="cpu")
            anchor = anchors[arm] if PROFILES[profile]["purpose_kl_weight"] else {}
            expected = expected_retention(protocol, sha256(protocol_path), profile, arm, anchor)
            if checkpoint.get("encoder_retention") != expected:
                raise ValueError("Checkpoint profile/temperature/anchor metadata differs")
            actual = {name: value for name, value in checkpoint["model_state"].items() if name.startswith(PREFIXES)}
            if tensor_hash(actual) != summary["final_trainable_sha256"]:
                raise ValueError("Actual final trainable tensor hash differs from completion")
            del checkpoint
            bind(files, target / "training.json")
            training = read_json(target / "training.json")
            validate_training_record(target, training, summary, cohort_ids, profile, arm, expected, files)
            initial_info = read_json(target / "initialization.json")
            bind(files, target / "initialization.json")
            bind(files, target / "initial_trainable.pt", initial_info["initial_tensor_file_sha256"])
            initial_state = torch.load(target / "initial_trainable.pt", weights_only=True, map_location="cpu")
            if tensor_hash(initial_state) != initial or initial_info["initial_trainable_sha256"] != initial:
                raise ValueError("Saved initial tensor bytes differ from the registered parent")
            record.update(profile=profile, arm=arm, encoder_retention=expected)
            models[f"{profile}/{arm}"] = record
    if len(models) != 8 or sum(len(rows) for rows, _ in datasets.values()) * len(models) != EXPECTED_ROWS:
        raise ValueError("Unexpected complete prediction denominator")
    for name, digest in sources().items():
        bind(files, Path(__file__).with_name(name), digest)
    verify_files(files)
    references = {"frozen": controls, "v5": v5_controls}
    return protocol, models, datasets, references, files


def aggregate_comparisons(datasets, predictions, references, lengths):
    """Contemporary four-cell contrasts; historical outputs never supply a cell."""
    report = {"matched_data_arms": {}, "factorial": {}, "versus_contemporary_zero": {},
              "retention_selection_eligible_profiles": list(ACTIVE_PROFILES),
              "zero_profile_role": "Contemporary comparison only; ineligible for retention-profile selection"}
    for profile in PROFILES:
        report["matched_data_arms"][profile] = {
            name: compare_predictions(rows, predictions[profile, ADAPTED_ARMS[0], name],
                                      predictions[profile, ADAPTED_ARMS[1], name], lengths[name])
            for name, (rows, _) in datasets.items()}
    for profile in ACTIVE_PROFILES:
        report["versus_contemporary_zero"][profile] = {
            arm: {name: compare_predictions(rows, predictions["no_retention", arm, name],
                                           predictions[profile, arm, name], lengths[name])
                  for name, (rows, _) in datasets.items()} for arm in ADAPTED_ARMS}
    for arm in ADAPTED_ARMS:
        report["factorial"][arm] = {}
        for name, (rows, _) in datasets.items():
            cells = {profile: evaluate_predictions(rows, predictions[profile, arm, name], threshold=.5)["summary"]
                     for profile in PROFILES}
            report["factorial"][arm][name] = {"cells": cells, **factorial_effects(cells)}
    return report


def run(root, output, protocol_path, training_run, *, device="cuda", threads=4, preflight_only=False):
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python":
        raise ValueError("This registered comparison requires the Python decoder")
    output = Path(output).resolve()
    try:
        protocol, models, datasets, references, files = prepare(root, output, protocol_path, training_run)
    except Exception as exc:
        if not output.exists():
            output.mkdir(parents=True)
            write_json(output / "preflight-failure.json", {"complete": False, "model_calls": 0,
                        "error_type": type(exc).__name__, "error": str(exc)})
        raise
    if preflight_only:
        return {"preflight_passed": True, "new_models": len(models), "expected_new_predictions": EXPECTED_ROWS,
                "reused_frozen_passes": len(references["frozen"]), "reused_v5_passes": len(references["v5"]),
                "frozen_artifacts": len(files), "model_calls": 0}
    torch.set_num_threads(threads)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    runtime = sources()
    output.mkdir(parents=True)
    campaign = {"complete": False, "processing_complete": False, "code_state": code_state(),
                "scope": "Eight fixed-final profiles/data arms on reused development; no latency, holdout or SOTA claim",
                "runtime_before": runtime, "frozen_artifacts": files,
                "protocol": str(Path(protocol_path).resolve()), "protocol_sha256": sha256(protocol_path),
                "training_run": str(Path(training_run).resolve()), "training_recipe": protocol["training"]["recipe"],
                "retention_selection_eligible_profiles": list(ACTIVE_PROFILES),
                "training_determinism": DETERMINISM,
                "zero_cell": "New deterministic no_retention checkpoints, not historical V5",
                "models": models, "expected_new_predictions": EXPECTED_ROWS,
                "datasets": {name: metadata for name, (_, metadata) in datasets.items()},
                "passes": [{"model": name, "profile": record["profile"], "arm": record["arm"], "dataset": dataset,
                            "status": "pending", "expected_rows": len(rows)}
                           for name, record in models.items() for dataset, (rows, _) in datasets.items()]}
    write_json(output / "campaign.json", campaign)
    predictions, lengths, output_files = {}, None, {}
    try:
        for name, record in models.items():
            verify_files(files)
            model, tokenizer, _ = load_checkpoint(record["directory"], device)
            if any(p.is_floating_point() and p.dtype != torch.float32 for p in model.parameters()):
                raise ValueError("Only FP32 original architecture inference is registered")
            current_lengths = {key: {row["id"]: len(tokenizer.encode(row["text"]).input_ids) for row in rows}
                               for key, (rows, _) in datasets.items()}
            if lengths is None:
                lengths = current_lengths
                length_path = output / "source-token-lengths.json"
                write_json(length_path, lengths)
                bind(files, length_path)
                campaign["source_token_lengths"] = {"path": str(length_path), "sha256": sha256(length_path)}
            elif lengths != current_lengths:
                raise ValueError("Identical frozen tokenizers produced different length selections")
            for dataset, (rows, metadata) in datasets.items():
                item = next(item for item in campaign["passes"] if item["model"] == name and item["dataset"] == dataset)
                item["status"] = "running"
                write_json(output / "campaign.json", campaign)
                target = output / name / dataset
                item.update(evaluate_dataset(model, tokenizer, rows, metadata, record, target, files,
                                             device=device, threads=threads, max_tokens=512, overlap_tokens=64))
                result = read_rows(target.with_suffix(".jsonl"))
                metrics = validate_source_records(rows, result)
                if metrics != read_json(target.with_suffix(".metrics.json")):
                    raise ValueError("Saved full metric accounting differs from the recount")
                profile, arm = record["profile"], record["arm"]
                predictions[profile, arm, dataset] = result
                comparison = {"own_frozen": compare_predictions(rows, references["frozen"][arm, dataset], result, lengths[dataset]),
                              "own_v5": compare_predictions(rows, references["v5"][arm, dataset], result, lengths[dataset]),
                              "unchanged": compare_predictions(rows, references["frozen"]["unchanged", dataset], result, lengths[dataset])}
                if profile != "no_retention":
                    comparison["own_contemporary_zero"] = compare_predictions(
                        rows, predictions["no_retention", arm, dataset], result, lengths[dataset])
                comparison_path = target.with_suffix(".comparison.json")
                write_json(comparison_path, comparison)
                item.update(status="complete", source_records_valid=True, metrics_sha256=sha256(target.with_suffix(".metrics.json")),
                            comparison=str(comparison_path), comparison_sha256=sha256(comparison_path))
                for suffix in (".jsonl", ".metrics.json", ".provenance.json", ".comparison.json"):
                    bind(output_files, target.with_suffix(suffix))
                campaign["output_artifacts"] = output_files
                write_json(output / "campaign.json", campaign)
                print(json.dumps({"model": name, "dataset": dataset, "summary": item["summary"]}), flush=True)
            del model, tokenizer
            if device.startswith("cuda"):
                torch.cuda.empty_cache()
        aggregate_path = output / "comparisons.json"
        write_json(aggregate_path, aggregate_comparisons(datasets, predictions, references, lengths))
        campaign["comparisons"] = {"path": str(aggregate_path), "sha256": sha256(aggregate_path)}
        bind(output_files, aggregate_path)
        verify_files(output_files)
        verify_files(files)
        campaign["runtime_after"] = sources()
        campaign["complete"] = campaign["runtime_after"] == runtime and all(item["status"] == "complete" for item in campaign["passes"])
        campaign["processing_complete"] = all(item["summary"]["failure_messages"] == 0 for item in campaign["passes"])
        if not campaign["complete"]:
            raise ValueError("Source or pass accounting changed during the evaluation")
    except BaseException as exc:
        for item in campaign["passes"]:
            if item["status"] == "running":
                item.update(status="failed", error_type=type(exc).__name__, error=str(exc))
        campaign.update(complete=False, error_type=type(exc).__name__, error=str(exc))
        raise
    finally:
        write_json(output / "campaign.json", campaign)
    return campaign


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument("--protocol", type=Path)
    parser.add_argument("--training-run", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", choices=("cpu", "cuda"), default="cuda")
    parser.add_argument("--threads", type=int, default=4)
    parser.add_argument("--preflight-only", action="store_true")
    args = parser.parse_args()
    if args.threads < 1:
        parser.error("threads must be positive")
    os.environ["POSTE_OTP_DECODER"] = "python"
    protocol_path = args.protocol or args.root / "experiments/encoder_retention_v6b.json"
    result = run(args.root, args.output, protocol_path, args.training_run,
                 device=args.device, threads=args.threads, preflight_only=args.preflight_only)
    print(json.dumps({key: value for key, value in result.items() if key in
                      ("complete", "processing_complete", "preflight_passed", "expected_new_predictions", "model_calls")}), flush=True)


if __name__ == "__main__":
    main()
