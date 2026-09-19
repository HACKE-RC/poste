"""Four fixed V7 finals on reused development, after training/provenance gates."""
from __future__ import annotations

import argparse
from collections import Counter
from contextlib import chdir
import json
import math
import os
from pathlib import Path

import torch

from . import encoder_expansion_data as data
from . import encoder_retention_evaluate as retention
from .context_window_evaluate import compare_predictions, validate_control_pass
from .encoder_adaptation_evaluate import PREFIXES, PARAMETERS, capture_adapted, capture_controls
from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json
from .inference import load_checkpoint
from .pretrained import EttinTokenizer
from .retained_decoder_evaluate import DATASETS, evaluate_dataset, verify_files
from .retained_decoder_train import tensor_hash

ARMS = ("old_teacher_control", "expanded_teacher")
PROFILES = {"no_retention": {"purpose_kl_weight": 0., "boundary_ce_weight": 0.},
            "purpose_kl_boundary_ce": {"purpose_kl_weight": 1., "boundary_ce_weight": 1.}}
EXPECTED_ROWS = 6496
GATES = {"natural_actions_min": 102, "paired_net_wins_min": 4, "natural_positive_min": 60,
         "natural_wrong_nonempty_max": 15, "natural_nocode_fp_max": 10,
         "v2_actions_min": 1000, "controlled_actions_min": 201, "mechanism_actions_min": 33}
read_json, bind, resolve = retention.read_json, retention.bind, retention.resolve


def sources():
    names = (Path(__file__).name, "encoder_expansion_data.py", "encoder_expansion_train.py",
             "encoder_adaptation_train.py", "encoder_retention.py", "retained_decoder_data.py")
    return {**retention.sources(), **{name: sha256(Path(__file__).with_name(name)) for name in names}}


def validate_protocol(protocol):
    evaluation, training = protocol["evaluation"], protocol["training"]
    expected = {"recipe": data.RECIPE, "updates": 1000, "seed": 17, "head_learning_rate": .001,
                "encoder_learning_rate": .00001, "weight_decay": .01, "trainable_parameters": PARAMETERS,
                "trainable_tensors": 18, "frozen_tensors": 49, "batch_size": 16,
                "common_documents_per_update": 12, "auxiliary_documents_per_update": 4}
    flags = training["determinism"]
    actual = {k: flags[k] for k in retention.DETERMINISM if k not in {"cuda_matmul_allow_tf32", "cudnn_allow_tf32"}}
    actual.update(cuda_matmul_allow_tf32=flags["tf32"], cudnn_allow_tf32=flags["tf32"])
    retention.validate_determinism(actual)
    if (protocol["profiles"] != PROFILES or protocol["arms"] != list(ARMS)
            or any(training.get(k) != v for k, v in expected.items())
            or tuple(protocol["initialization"]["trainable_prefixes"]) != PREFIXES
            or training["purpose_kl_temperature"] != 2. or training["boundary_weights"] != [.15, 1., 1., 1., 1.]
            or evaluation["advancement_gate"] != GATES
            or (evaluation["expected_new_predictions"], evaluation["models"], evaluation["window_max_tokens"],
                evaluation["window_overlap_tokens"], evaluation["threshold"], evaluation["batch_size"])
            != (EXPECTED_ROWS, 4, 512, 64, .5, 16)
            or evaluation["datasets"] != {name: item[3] for name, item in DATASETS.items()}):
        raise ValueError("V7 fixed training/evaluation/gate contract differs")


def capture_v6b(root, protocol, datasets):
    files = {}
    path = resolve(root, protocol["comparison_campaign"]["path"])
    bind(files, path, protocol["comparison_campaign"]["sha256"])
    audit_path = resolve(root, protocol["comparison_recount"]["path"])
    bind(files, audit_path, protocol["comparison_recount"]["sha256"])
    campaign, audit = read_json(path), read_json(audit_path)
    if (not campaign.get("complete") or not campaign.get("processing_complete") or not audit.get("checks_passed")
            or audit["campaign_sha256"] != sha256(path) or audit["counts"]["new_rows"] != 12992
            or campaign["datasets"] != {name: metadata for name, (_, metadata) in datasets.items()}):
        raise ValueError("V6b reference campaign or independent recount differs")
    files.update(campaign["frozen_artifacts"])
    verify_files(files)
    predictions = {}
    for profile in PROFILES:
        name = profile + "/audited_teacher_auxiliary"
        for dataset, (rows, metadata) in datasets.items():
            items = [p for p in campaign["passes"] if p["model"] == name and p["dataset"] == dataset]
            if len(items) != 1:
                raise ValueError("Missing or duplicate V6b reference pass")
            target = path.parent / name / dataset
            provenance = read_json(target.with_suffix(".provenance.json"))
            view = retention.projected_runtime(campaign, provenance, sources())
            if provenance.get("decoder") != "python":
                raise ValueError("Historical V6b decoder differs")
            result, closure = validate_control_pass(view, items[0], path.parent, rows, metadata, campaign["models"][name])
            retention.validate_source_records(rows, result)
            predictions[profile, dataset] = result
            files.update(closure)
    for name, digest in campaign["runtime_before"].items():
        bind(files, Path(__file__).with_name(name), digest)
    return predictions, files


def advancement(summaries, frozen, processing_complete):
    """Only expanded arms can advance; every failure remains explicit."""
    result = {}
    for profile in PROFILES:
        old, new = summaries[profile][ARMS[0]], summaries[profile][ARMS[1]]
        natural, control = new["natural-dev"], old["natural-dev"]
        checks = {}
        def check(name, actual, operator, required):
            passed = actual is not None and required is not None and ({">=": lambda: actual >= required, "<=": lambda: actual <= required,
                                              "==": lambda: actual == required}[operator]())
            checks[name] = {"actual": actual, "operator": operator, "required": required, "passed": bool(passed)}
        for field, threshold, operator in (("correct_actions", 102, ">="), ("correct_positive_actions", 60, ">="),
                                           ("wrong_nonempty_actions", 15, "<="), ("no_code_false_positives", 10, "<=")):
            check("natural_" + field, natural[field], operator, threshold)
        check("natural_net_wins", natural["correct_actions"] - control["correct_actions"], ">=", 4)
        for key in ("wrong_nonempty_actions", "no_code_false_positives"):
            check("risk_vs_control_" + key, natural[key], "<=", control[key])
        for dataset, minimum in (("v2-dev1024", 1000), ("evidence-dev", 201), ("mechanism", 33)):
            check("expanded_" + dataset, new[dataset]["correct_actions"], ">=", minimum)
        for arm in ARMS:
            for dataset in DATASETS:
                check("proposal_" + arm + "_" + dataset, summaries[profile][arm][dataset]["proposal_recall"],
                      ">=", frozen[dataset]["proposal_recall"])
        check("processing_complete", processing_complete, "==", True)
        result[profile] = {"eligible_arm": ARMS[1], "gates": checks,
                           "all_passed": all(item["passed"] for item in checks.values())}
    passing = [p for p in PROFILES if result[p]["all_passed"]]
    def key(profile):
        s = summaries[profile][ARMS[1]]
        n = s["natural-dev"]
        return (-n["correct_actions"], n["wrong_nonempty_actions"], n["no_code_false_positives"],
                -s["v2-dev1024"]["correct_actions"], profile != "no_retention")
    return {"prospective_gates": result, "passing_profiles": passing,
            "selected_development_profile": min(passing, key=key) if passing else None}


def aggregate(datasets, predictions, references, lengths, processing_complete):
    comparisons, summaries = {}, {}
    for profile in PROFILES:
        comparisons[profile] = {name: compare_predictions(rows, predictions[profile, ARMS[0], name],
                                            predictions[profile, ARMS[1], name], lengths[name])
                                for name, (rows, _) in datasets.items()}
        summaries[profile] = {arm: {name: evaluate_predictions(rows, predictions[profile, arm, name], threshold=.5)["summary"]
                                   for name, (rows, _) in datasets.items()} for arm in ARMS}
    effects = {}
    for name in datasets:
        effects[name] = {}
        for metric in retention.METRICS:
            a, b, c, d = [summaries[p][arm][name][metric] for p in PROFILES for arm in ARMS]
            effects[name][metric] = None if any(v is None for v in (a, b, c, d)) else {
                "data_main_difference": ((b - a) + (d - c)) / 2,
                "retention_main_difference": ((c - a) + (d - b)) / 2,
                "interaction_difference": d - c - b + a}
    frozen = {name: evaluate_predictions(rows, references["frozen"]["audited_teacher_auxiliary", name], threshold=.5)["summary"]
              for name, (rows, _) in datasets.items()}
    return {"matched_data_arms": comparisons, "summaries": summaries, "factorial": effects,
            "scope": "One-seed descriptive differences on reused development with correlated views; no significance claim",
            **advancement(summaries, frozen, processing_complete)}


def validate_steps(record, steps, cohorts, orders, profile, arm):
    if len(steps) != 1000 or len(record["training_loss"]) != 1000 or len(record["gradient_norms"]) != 1000:
        raise ValueError("Incomplete fixed-final optimizer history")
    for index, step in enumerate(steps):
        ids = [cohorts[name][i]["id"] for name in ("common_replay", arm) for i in orders[name][index]]
        components = step.get("components", {})
        if (step.get("step") != index + 1 or step.get("source_ids") != ids
                or set(components) != {"task", "purpose_kl", "boundary_ce", "weighted_total"}
                or any(type(v) not in (int, float) or not math.isfinite(v) for v in components.values())
                or set(step.get("gradient_norms", {})) != {"block5", "block6", "head"}):
            raise ValueError("Step source order or component accounting differs")
        total = components["task"] + sum(PROFILES[profile][key + "_weight"] * components[key]
                                         for key in ("purpose_kl", "boundary_ce"))
        if (not math.isclose(components["weighted_total"], total, rel_tol=1e-5, abs_tol=1e-6)
                or step["loss"] != components["weighted_total"] or step["loss"] != record["training_loss"][index]
                or step["gradient_norms"] != record["gradient_norms"][index]
                or any(not math.isfinite(v) or v <= 0 for v in step["gradient_norms"].values())
                or (profile == "no_retention" and any(components[k] != 0 for k in ("purpose_kl", "boundary_ce")))):
            raise ValueError("Loss history or finite nonzero gradients differ")
    for name, key in (("common_replay", "common_exposure"), (arm, "auxiliary_exposure")):
        visits = Counter(i for batch in orders[name] for i in batch)
        expected = {row["id"]: visits[i] for i, row in enumerate(cohorts[name])}
        if record[key]["row_visits"] != expected or record[key]["documents"] != sum(visits.values()):
            raise ValueError("Per-row exposure differs from the registered schedule")


def validate_global(config, complete, protocol_path, config_path):
    retention.validate_determinism(config.get("determinism"))
    retention.validate_determinism(complete.get("determinism"))
    if (config.get("recipe") != data.RECIPE or config.get("profiles") != list(PROFILES)
            or config.get("arms") != list(ARMS) or config.get("steps") != 1000
            or config.get("execution_only_canary") is not False or config.get("training_budget_seconds") != 1200
            or config.get("protocol_sha256") != sha256(protocol_path)
            or complete.get("protocol_sha256") != sha256(protocol_path)
            or complete.get("config_sha256") != sha256(config_path)
            or any(complete.get(k) is not True for k in ("complete", "sources_unchanged", "inputs_unchanged"))
            or complete.get("execution_only_canary") is not False or complete.get("development_evaluation_performed") is not False
            or complete.get("completed_models") != 4 or set(complete.get("profiles", {})) != set(PROFILES)
            or not isinstance(complete.get("training_seconds"), (int, float))
            or not math.isfinite(complete["training_seconds"]) or not 0 < complete["training_seconds"] < 1200):
        raise ValueError("Require all four completed fixed finals within the shared budget")
    if any(set(item.get("checkpoints", {})) != set(ARMS) for item in complete["profiles"].values()):
        raise ValueError("All four checkpoint bindings are required")


def capture_training(root, protocol_path, directory):
    from . import encoder_expansion_train as training
    protocol, files = read_json(protocol_path), {}
    validate_protocol(protocol)
    training.validate_protocol(protocol)
    config_path, completion_path = directory / "config.json", directory / "completion.json"
    config, complete = read_json(config_path), read_json(completion_path)
    validate_global(config, complete, protocol_path, config_path)
    for path in (protocol_path, config_path, completion_path):
        bind(files, path)
    if config["source_sha256"] != training.sources():
        raise ValueError("Current training closure differs from completed sources")
    for name, digest in config["source_sha256"].items():
        bind(files, Path(__file__).with_name(name), digest)
    for path, digest in config["input_files"].items():
        bind(files, resolve(root, path), digest)
    closure = {}
    _, cohorts, _, summaries = data.load_data(protocol, closure)
    orders, hashes = training.schedules(cohorts, 1000)
    if hashes != protocol["training"]["expected_order_sha256"] or config["orders"] != hashes:
        raise ValueError("Actual source schedules differ from preregistration")
    for name, rows in cohorts.items():
        saved = config["cohorts"][name]
        if (any(saved.get(k) != v for k, v in summaries[name].items())
                or saved["ids"] != [row["id"] for row in rows] or not 0 < saved["max_tokens"] <= 512):
            raise ValueError("Full-source cohort selection or context gate differs")
    parent_path = resolve(root, protocol["initialization"]["checkpoint"])
    parent_sha = bind(files, parent_path, protocol["initialization"]["sha256"])
    parent = torch.load(parent_path, map_location="cpu", weights_only=True)
    for name, digest in parent["tokenizer_files"].items():
        bind(files, parent_path.parent / name, digest)
    tokenizer = EttinTokenizer.load(parent_path.parent / "tokenizer")
    for name, rows in cohorts.items():
        maximum = max(len(tokenizer.encode(row["text"]).input_ids) for row in rows)
        if maximum != config["cohorts"][name]["max_tokens"] or maximum > 512:
            raise ValueError("Actual complete-source tokenization differs from training context gate")
    initial = {name: value for name, value in parent["model_state"].items() if name.startswith(PREFIXES)}
    _, anchor = data.load_anchor(protocol, parent, cohorts["common_replay"], closure)
    if config["anchor"] != anchor:
        raise ValueError("Shared historical teacher anchor metadata differs")
    prerequisite = config["canary_prerequisite"]
    canary = training.validate_completed_canary(resolve(root, prerequisite["directory"]), sha256(protocol_path),
                                               config["source_sha256"], parent["model_state"])
    if canary != prerequisite:
        raise ValueError("Source-matched canary binding differs")
    closure.update(canary["closure"])
    references = training.reference_bindings(protocol, 1000, closure)
    if config["replay_references"] != {p: {k: str(v) for k, v in paths.items()} for p, paths in references.items()}:
        raise ValueError("Historical full tensor-replay references differ")
    models = {}
    for profile, binding in complete["profiles"].items():
        child = directory / profile
        pc_sha = bind(files, child / "config.json", binding["config_sha256"])
        bind(files, child / "completion.json", binding["completion_sha256"])
        pc, done = read_json(child / "config.json"), read_json(child / "completion.json")
        if (pc != {**config, "profile": profile, "weights": PROFILES[profile]} or done.get("complete") is not True
                or done["config_sha256"] != pc_sha or done["determinism"] != retention.DETERMINISM
                or set(done["arms"]) != set(ARMS)):
            raise ValueError("Profile configuration or final arm inventory differs")
        for arm in ARMS:
            target, summary = child / arm, done["arms"][arm]
            if summary["checkpoint_sha256"] != binding["checkpoints"][arm]:
                raise ValueError("Profile checkpoint binding differs")
            record = capture_adapted(target, summary["checkpoint_sha256"], arm=arm, parent=parent,
                                     parent_sha=parent_sha, config_sha=pc_sha)
            files.update(record["files"])
            bind(files, target / "training.json", summary["training_sha256"])
            bind(files, target / "steps.jsonl", summary["steps_sha256"])
            bind(files, target / "initial_trainable.pt", summary["initial_tensor_file_sha256"])
            bind(files, target / "initialization.json", summary["initialization_sha256"])
            trained = read_json(target / "training.json")
            state = torch.load(target / "best.pt", map_location="cpu", weights_only=True)
            start = torch.load(target / "initial_trainable.pt", map_location="cpu", weights_only=True)
            selected = {name: state["model_state"][name] for name in initial}
            expected = {"profile": profile, "arm": arm, "recipe": data.RECIPE, "protocol_sha256": sha256(protocol_path),
                        "config_sha256": pc_sha, "steps": 1000, **PROFILES[profile], "temperature": 2.,
                        "shared_anchor_cache_sha256": anchor["cache_sha256"], "shared_anchor_checkpoint_sha256": anchor["checkpoint_sha256"],
                        "cohort_ids_sha256": training.digest_json([r["id"] for r in cohorts[arm]]), "determinism": retention.DETERMINISM}
            if (state["encoder_expansion"] != expected or trained["encoder_expansion"] != expected
                    or any(trained.get(k) != v for k, v in summary.items() if k not in {"checkpoint_sha256", "training_sha256"})
                    or (trained["steps"], trained["trainable_parameters"], trained["trainable_tensors"],
                        trained["frozen_tensors_unchanged"], trained["changed_trainable_tensors"]) != (1000, PARAMETERS, 18, 49, 18)
                    or trained["order_sha256"] != {"common_indices": hashes["common_replay"], "auxiliary_indices": hashes[arm]}
                    or tensor_hash(start) != tensor_hash(initial) or trained["initial_trainable_sha256"] != tensor_hash(initial)
                    or trained["final_trainable_sha256"] != tensor_hash(selected)
                    or sum(not torch.equal(selected[n], initial[n]) for n in initial) != 18):
                raise ValueError("Actual initialization, movement or checkpoint training metadata differs")
            parity = trained["initial_parity"]
            if (not parity.get("noop_forward_exact") or not parity.get("noop_actual_proposals_scores_exact")
                    or parity.get("atol") != 1e-4 or parity.get("rtol") != 1e-4):
                raise ValueError("Original initialization forward/proposal parity did not pass")
            validate_steps(trained, read_rows(target / "steps.jsonl"), cohorts, orders, profile, arm)
            models[profile + "/" + arm] = {**record, "profile": profile, "arm": arm, "encoder_expansion": expected}
        if training.compare_replay(child / ARMS[0], references[profile], parent["model_state"], 1000) != complete["old_control_replay"][profile]:
            raise ValueError("Historical all67-tensor and1000-loss replay differs")
    for path, digest in closure.items():
        bind(files, resolve(root, path), digest)
    for name, digest in sources().items():
        bind(files, Path(__file__).with_name(name), digest)
    verify_files(files)
    return protocol, models, files


def prepare(root, output, protocol_path, training_run):
    root, output = Path(root).resolve(), Path(output).resolve()
    protocol_path, training_run = Path(protocol_path).resolve(), Path(training_run).resolve()
    if output.exists():
        raise ValueError("Preserve existing evaluation attempts")
    # The existing training readers resolve their frozen project-relative paths.
    with chdir(root):
        protocol, models, files = capture_training(root, protocol_path, training_run)
        # No development source is read until all four fixed finals pass.
        datasets, frozen, closure, _ = capture_controls(root, protocol)
        files.update(closure)
        v6b, closure = capture_v6b(root, protocol, datasets)
        files.update(closure)
    if len(models) != 4 or sum(len(rows) for rows, _ in datasets.values()) * len(models) != EXPECTED_ROWS:
        raise ValueError("Registered prediction denominator differs")
    verify_files(files)
    return protocol, models, datasets, {"frozen": frozen, "v6b": v6b}, files


def run(root, output, protocol_path, training_run, *, device="cuda", threads=4, preflight_only=False):
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python" or threads < 1:
        raise ValueError("Require the Python decoder and positive thread count")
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
        return {"preflight_passed": True, "new_models": 4, "expected_new_predictions": EXPECTED_ROWS,
                "frozen_artifacts": len(files), "model_calls": 0}
    torch.set_num_threads(threads)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = torch.backends.cudnn.allow_tf32 = False
    output.mkdir(parents=True)
    runtime = sources()
    campaign = {"complete": False, "processing_complete": False, "code_state": code_state(),
                "scope": "Four fixed V7 finals; reused development, no timing/holdout/SOTA claim",
                "runtime_before": runtime, "frozen_artifacts": files,
                "protocol": str(Path(protocol_path).resolve()), "protocol_sha256": sha256(protocol_path),
                "training_run": str(Path(training_run).resolve()), "training_recipe": data.RECIPE,
                "models": models, "expected_new_predictions": EXPECTED_ROWS,
                "datasets": {name: metadata for name, (_, metadata) in datasets.items()},
                "passes": [{"model": name, "profile": m["profile"], "arm": m["arm"], "dataset": d,
                            "status": "pending", "expected_rows": len(rows)}
                           for name, m in models.items() for d, (rows, _) in datasets.items()]}
    predictions, lengths, output_files = {}, None, {}
    write_json(output / "campaign.json", campaign)
    try:
        for name, record in models.items():
            verify_files(files)
            model, tokenizer, _ = load_checkpoint(record["directory"], device)
            if any(p.is_floating_point() and p.dtype != torch.float32 for p in model.parameters()):
                raise ValueError("Require original FP32 inference")
            current = {key: {row["id"]: len(tokenizer.encode(row["text"]).input_ids) for row in rows}
                       for key, (rows, _) in datasets.items()}
            if lengths is None:
                lengths = current
                path = output / "source-token-lengths.json"
                write_json(path, lengths)
                bind(files, path)
                campaign["source_token_lengths"] = {"path": str(path), "sha256": sha256(path)}
            elif current != lengths:
                raise ValueError("Frozen tokenizer produced different source lengths")
            for dataset, (rows, metadata) in datasets.items():
                item = next(p for p in campaign["passes"] if p["model"] == name and p["dataset"] == dataset)
                item["status"] = "running"
                write_json(output / "campaign.json", campaign)
                target = output / name / dataset
                item.update(evaluate_dataset(model, tokenizer, rows, metadata, record, target, files,
                                             device=device, threads=threads, max_tokens=512, overlap_tokens=64))
                result = read_rows(target.with_suffix(".jsonl"))
                metrics = retention.validate_source_records(rows, result)
                if metrics != read_json(target.with_suffix(".metrics.json")):
                    raise ValueError("Saved metrics differ from full prediction recount")
                profile, arm = record["profile"], record["arm"]
                predictions[profile, arm, dataset] = result
                comparisons = {"frozen_teacher": compare_predictions(rows, references["frozen"]["audited_teacher_auxiliary", dataset], result, lengths[dataset]),
                               "v6b_teacher": compare_predictions(rows, references["v6b"][profile, dataset], result, lengths[dataset])}
                path = target.with_suffix(".comparison.json")
                write_json(path, comparisons)
                item.update(status="complete", source_records_valid=True, metrics_sha256=sha256(target.with_suffix(".metrics.json")),
                            comparison=str(path), comparison_sha256=sha256(path))
                for suffix in (".jsonl", ".metrics.json", ".provenance.json", ".comparison.json"):
                    bind(output_files, target.with_suffix(suffix))
                campaign["output_artifacts"] = output_files
                write_json(output / "campaign.json", campaign)
                print(json.dumps({"model": name, "dataset": dataset, "summary": item["summary"]}), flush=True)
            del model, tokenizer
            if device.startswith("cuda"):
                torch.cuda.empty_cache()
        processing = all(p["summary"]["failure_messages"] == 0 for p in campaign["passes"])
        comparisons = aggregate(datasets, predictions, references, lengths, processing)
        path = output / "comparisons.json"
        write_json(path, comparisons)
        bind(output_files, path)
        campaign["comparisons"] = {"path": str(path), "sha256": sha256(path)}
        verify_files(files)
        verify_files(output_files)
        campaign["runtime_after"] = sources()
        if campaign["runtime_after"] != runtime:
            raise ValueError("Evaluation source changed")
        campaign.update(complete=True, processing_complete=processing,
                        selected_development_profile=comparisons["selected_development_profile"])
    except BaseException as exc:
        for item in campaign["passes"]:
            if item["status"] == "running":
                item.update(status="failed", error_type=type(exc).__name__, error=str(exc))
        campaign.update(complete=False, error_type=type(exc).__name__, error=str(exc))
        raise
    finally:
        campaign["pass_status_counts"] = dict(Counter(p["status"] for p in campaign["passes"]))
        campaign["completed_prediction_rows"] = sum(p.get("accounting", {}).get("prediction_rows", 0) for p in campaign["passes"])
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
    os.environ["POSTE_OTP_DECODER"] = "python"
    result = run(args.root, args.output, args.protocol or args.root / "experiments/encoder_expansion_v7.json",
                 args.training_run, device=args.device, threads=args.threads, preflight_only=args.preflight_only)
    print(json.dumps({key: value for key, value in result.items() if key in
                     ("complete", "processing_complete", "preflight_passed", "expected_new_predictions", "model_calls")}), flush=True)


if __name__ == "__main__":
    main()
