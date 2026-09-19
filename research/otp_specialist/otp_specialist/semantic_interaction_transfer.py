"""Matched OTP transfer from a fixed, source-mode-bound QA interaction final.

Protocol is supplied only after native QA selection; this module alone grants no
execution. All three arms use the same interaction mode and task architecture.
"""
from __future__ import annotations

import argparse
from dataclasses import asdict
from importlib.metadata import version
import json
import os
from pathlib import Path
import shutil

import torch

from . import semantic_otp_transfer as base
from .experiment import code_state, read_rows, sha256, write_json
from .pretrained import EttinConfig
from . import semantic_pointer_transfer as ptr

PROJECT = base.PROJECT
ARMS = ("original", "fresh_pointer", "retained_pointer")
MODEL_KIND = "semantic_otp_interaction_v1"
SOURCES = tuple(dict.fromkeys((*ptr.SOURCES, "semantic_interaction_transfer.py", "semantic_interaction_retention.py",
    "semantic_otp_interaction.py", "semantic_qa_interaction.py", "semantic_qa_interaction_train.py")))


def validate_qa(qa, mode):
    if (mode not in ("independent", "memory") or qa.get("model_kind") != "semantic_qa_interaction_v1"
            or qa.get("mode") != mode or qa.get("null_index") != 0
            or qa.get("step") != 3000 or qa.get("cumulative_step") != 6000):
        raise ValueError("Require matching-mode fixed QA interaction cumulative6000 checkpoint")


def initial_state(template, foundation, qa, arm, mode):
    validate_qa(qa, mode)
    return ptr.initial_state(template, foundation, qa | {"model_kind": "semantic_qa_pointer_v1"}, arm)


state_groups = ptr.state_groups


def validate_registration(protocol):
    if protocol.get("execution_admission", {}).get("authorized") is not True:
        raise ValueError("Interaction transfer is held: no registered native branch selection")
    if (protocol["name"] != "semantic_interaction_transfer_v1" or protocol["arms"] != list(ARMS)
            or protocol["mode"] not in ("independent", "memory")
            or type(protocol["query_chunk_size"]) is not int or not 1 <= protocol["query_chunk_size"] <= 128):
        raise ValueError("Require one explicit matched architecture/mode and ordered three arms")
    expected = {"updates": 2500, "batch_size": 32, "max_tokens": 512, "encoder_learning_rate": 2e-5,
                "head_learning_rate": 1e-3, "pointer_learning_rate": 3e-4, "warmup_updates": 125}
    if any(protocol["training"].get(k) != v for k, v in expected.items()):
        raise ValueError("Registered shared one-epoch transfer recipe differs")


def validate_extra_work(trace, schedule, manifest, recipe, mode, chunk_size, heads, *, smoke=False):
    """Recount observed per-step work against independently frozen token lengths."""
    count = 2 if smoke else recipe["updates"]
    records = [r for r in trace if r.get("event") == "complete"]
    if len(records) != count or [r["step"] for r in records] != list(range(1, count + 1)):
        raise ValueError("Incomplete training-work trace")
    qlengths = manifest["question_token_lengths"]
    if len(qlengths) != 11 or min(qlengths) < 1:
        raise ValueError("Require all11 source-independent question lengths")
    totals = {}
    for record in records:
        offset = (record["step"] - 1) * recipe["batch_size"]
        indices = schedule["order"][offset:offset + recipe["batch_size"]]
        lengths = [schedule["token_lengths"][i] for i in indices]
        rows, length, qlength = len(indices), max(lengths), max(qlengths)
        work = record["work"]
        ptr.work_delta({k: 0 for k in work}, work, work["candidates"], rows)
        expected = {"descriptor_prefix_calls": 1, "descriptor_prefix_positions": 11 * qlength,
            "query_qkv_projection_positions": 11 * qlength,
            "source_qkv_projection_positions": rows * length if mode == "memory" else 0,
            "query_final_rows": rows * 11 if mode == "memory" else 11,
            "memory_attention_chunk_calls": (rows * 11 + chunk_size - 1) // chunk_size if mode == "memory" else 0,
            "memory_attention_active_pairs": heads * sum(lengths) * sum(qlengths) if mode == "memory" else 0,
            "memory_attention_padded_pairs": rows * 11 * heads * length * qlength if mode == "memory" else 0}
        if record["source_tokens"] != sum(lengths) or any(work.get(k) != v for k, v in expected.items()):
            raise ValueError("Observed interaction projection/attention work differs from frozen exposure")
        for k, v in expected.items(): totals[k] = totals.get(k, 0) + v
    return totals


def prepare(protocol_path):
    protocol = json.loads(protocol_path.read_text())
    validate_registration(protocol)
    destination = PROJECT / protocol["prepared_path"]
    if destination.exists() or protocol["name"] != "semantic_interaction_transfer_v1" or protocol["arms"] != list(ARMS):
        raise ValueError("Require new preparation and registered three-arm protocol")
    inputs = {str(protocol_path): sha256(protocol_path)}
    for spec in (protocol["foundation"], protocol["qa_checkpoint"], protocol["qa_completion"], protocol["prior_preparation"],
                 protocol["schedule"], protocol["training_data"], *protocol["evaluation"]["datasets"].values(),
                 *protocol["retention"]["inputs"].values()):
        inputs[str(PROJECT / spec["path"])] = spec["sha256"]
    base.verify(inputs)
    prior = json.loads((PROJECT / protocol["prior_preparation"]["path"]).read_text())
    base.verify(prior["input_sha256"] | prior["source_sha256"])
    completion_path = PROJECT / protocol["qa_completion"]["path"]
    complete = json.loads(completion_path.read_text())
    if complete.get("complete") is not True or complete.get("smoke") is not False or complete["artifacts"].get(protocol["mode"] + "/final.pt") != protocol["qa_checkpoint"]["sha256"]:
        raise ValueError("Require completed fixed native QA final")
    for name in ("config.json", "results.json", protocol["mode"] + "/final.pt",
                 protocol["mode"] + "/after/predictions.jsonl", protocol["mode"] + "/after/forced_nonnull.jsonl"):
        inputs[str(completion_path.parent / name)] = complete["artifacts"][name]
    native = protocol["retention"]["inputs"]
    qa_preparation = json.loads((PROJECT / native["manifest"]["path"]).read_text())
    if (qa_preparation["protocol_sha256"] != native["protocol"]["sha256"]
            or qa_preparation["input_sha256"].get(str(PROJECT / native["dev"]["path"])) != native["dev"]["sha256"]):
        raise ValueError("Native QA diagnostic/protocol binding differs")
    base.verify(qa_preparation["input_sha256"] | qa_preparation["source_sha256"])
    inputs.update(qa_preparation["input_sha256"])
    inputs.update(prior["input_sha256"])
    token_path = PROJECT / protocol["tokenizer_path"]
    for path in token_path.rglob("*"):
        if path.is_file():
            if prior["input_sha256"].get(str(path)) != sha256(path):
                raise ValueError("Shared tokenizer changed")
            inputs[str(path)] = sha256(path)
    rows = read_rows(PROJECT / protocol["training_data"]["path"], {"train"})
    schedule = json.loads((PROJECT / protocol["schedule"]["path"]).read_text())
    expected = base.one_epoch_order(len(rows), protocol["training"]["batch_size"], protocol["seed"])
    if (len(rows) != 80000 or schedule["order"] != expected or len(schedule["token_lengths"]) != len(rows)
            or schedule["ordered_ids"] != [rows[i]["id"] for i in expected]
            or max(schedule["token_lengths"]) > protocol["training"]["max_tokens"]):
        raise ValueError("Shared complete source schedule changed")
    if any(version(k) != v for k, v in prior["versions"].items()):
        raise ValueError("Runtime versions differ from shared preparation")
    sources = {str(Path(__file__).with_name(n)): sha256(Path(__file__).with_name(n)) for n in SOURCES}
    base.verify(inputs | sources)
    from .semantic_otp_interaction import InteractionTokenizer
    from .semantic_otp_pointer import QUESTIONS
    tokenizer = InteractionTokenizer.load(token_path)
    questions = tokenizer.tokenizer(list(QUESTIONS), add_special_tokens=True, padding=False, truncation=False)
    question_lengths = [len(ids) for ids in questions["input_ids"]]
    if len(question_lengths) != 11 or max(question_lengths) > 128:
        raise ValueError("Question inventory/whole-source cap differs")
    manifest = {"question_token_lengths": question_lengths, "protocol_sha256": sha256(protocol_path), "input_sha256": inputs, "source_sha256": sources,
                "versions": prior["versions"], "rows": len(rows), "source_tokens_per_arm": sum(schedule["token_lengths"]),
                "max_tokens": max(schedule["token_lengths"]), "model_calls": 0,
                "qa_continuation_compute": {arm: value["training"] for arm, value in json.loads((completion_path.parent / "results.json").read_text()).items()}}
    destination.mkdir(parents=True)
    write_json(destination / "manifest.json", manifest)
    return manifest


def run(protocol_path, output, smoke=False):
    if output.exists() or not torch.cuda.is_available(): raise ValueError("Require new output directory and CUDA")
    from .semantic_otp_interaction import SemanticOTPInteraction, InteractionTokenizer
    protocol = json.loads(protocol_path.read_text())
    validate_registration(protocol)
    manifest_path = PROJECT / protocol["prepared_path"] / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    if manifest["protocol_sha256"] != sha256(protocol_path): raise ValueError("Protocol changed after preparation")
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python": raise ValueError("Require Python decoder")
    frozen = manifest["input_sha256"] | manifest["source_sha256"] | {str(manifest_path): sha256(manifest_path)}
    base.verify(frozen)
    if any(version(k) != v for k, v in manifest["versions"].items()): raise ValueError("Prepared runtime versions changed")
    tokenizer = InteractionTokenizer.load(PROJECT / protocol["tokenizer_path"])
    foundation = torch.load(PROJECT / protocol["foundation"]["path"], map_location="cpu", weights_only=True)
    qa = torch.load(PROJECT / protocol["qa_checkpoint"]["path"], map_location="cpu", weights_only=True)
    config = EttinConfig(**(foundation["model_config"]["ettin"] | {"dropout": protocol["training"]["head_dropout"]}))
    validate_qa(qa, protocol["mode"])
    if qa["protocol_sha256"] != protocol["retention"]["inputs"]["protocol"]["sha256"]:
        raise ValueError("Selected native QA protocol differs")
    torch.manual_seed(protocol["seed"])
    model = SemanticOTPInteraction(config, pointer_config=qa["head_config"], mode=protocol["mode"], query_chunk_size=protocol["query_chunk_size"], load_pretrained=False)
    if model.backbone.config.to_dict() != qa["backbone_config"]: raise ValueError("QA encoder config differs")
    template = {k: v.detach().clone() for k, v in model.state_dict().items()}
    states = {arm: initial_state(template, foundation, qa, arm, protocol["mode"]) for arm in ARMS}
    groups = {arm: state_groups(state) for arm, state in states.items()}
    if (len({g["byte_heads"] for g in groups.values()}) != 1
            or groups["original"]["pointer"] != groups["fresh_pointer"]["pointer"]
            or groups["fresh_pointer"]["backbone"] != groups["retained_pointer"]["backbone"]):
        raise ValueError("Matched arm initialization differs")
    output.mkdir(parents=True)
    (output / "sources").mkdir()
    for path in manifest["source_sha256"]: shutil.copyfile(path, output / "sources" / Path(path).name)
    shutil.copytree(PROJECT / protocol["tokenizer_path"], output / "tokenizer")
    torch.save({k: v for k, v in template.items() if not k.startswith("backbone.")}, output / "initial_heads.pt")
    write_json(output / "config.json", {"protocol": protocol, "preparation": manifest, "code_state": code_state(), "smoke": smoke,
               "initialization": groups, "model_config": asdict(model.config), "pointer_config": qa["head_config"],
               "prototype_spec": model.prototype_spec, "parameters": sum(p.numel() for p in model.parameters()), "cpu_model_calls": 0,
               "gpu": torch.cuda.get_device_name(), "runtime": {"decoder_backend": "python", "matmul_precision": torch.get_float32_matmul_precision(),
               "cuda_matmul_tf32": torch.backends.cuda.matmul.allow_tf32, "cudnn_tf32": torch.backends.cudnn.allow_tf32}})
    del model
    rows = read_rows(PROJECT / protocol["training_data"]["path"], {"train"})
    schedule = json.loads((PROJECT / protocol["schedule"]["path"]).read_text())
    results = {}
    for arm in ARMS:
        arm_path = output / arm
        arm_path.mkdir()
        model = SemanticOTPInteraction(config, pointer_config=qa["head_config"], mode=protocol["mode"], query_chunk_size=protocol["query_chunk_size"], load_pretrained=False)
        model.load_state_dict(states[arm], strict=True)
        if state_groups(model.state_dict()) != groups[arm]: raise ValueError("Actual initial tensors differ")
        write_json(arm_path / "initialization.json", groups[arm])
        model.cuda()
        training = ptr.train_arm(model, tokenizer, rows, schedule, protocol, arm_path, smoke)
        if not smoke and training["source_tokens"] != manifest["source_tokens_per_arm"]: raise ValueError("Source exposure changed")
        training["verified_extra_work"] = validate_extra_work(read_rows(arm_path / "steps.jsonl"), schedule, manifest,
            protocol["training"], protocol["mode"], protocol["query_chunk_size"], qa["backbone_config"]["num_attention_heads"], smoke=smoke)
        write_json(arm_path / "training.json", training)
        results[arm] = {"training": training, "initialization": groups[arm]}
        if not smoke:
            torch.save({"model_kind": MODEL_KIND, "mode": protocol["mode"], "query_chunk_size": protocol["query_chunk_size"], "model_config": asdict(model.config), "pointer_config": qa["head_config"],
                        "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()}, "prototype_spec": model.prototype_spec,
                        "step": training["completed_updates"], "transfer_arm": arm, "protocol_sha256": sha256(protocol_path),
                        "training": training, "tokenizer_files": {str(p.relative_to(output)): sha256(p) for p in (output / "tokenizer").rglob("*") if p.is_file()},
                        "selection": "Fixed final2500, all three finals before evaluation"}, arm_path / "final.pt")
            results[arm]["final_sha256"] = sha256(arm_path / "final.pt")
        write_json(output / "results.json", results)
        del model
        torch.cuda.empty_cache()
    base.verify(frozen)
    if not smoke:
        for arm in ARMS:
            path = output / arm / "final.pt"
            base.verify({str(path): results[arm]["final_sha256"]})
            saved = torch.load(path, map_location="cpu", weights_only=True)
            if saved["model_kind"] != MODEL_KIND or saved["mode"] != protocol["mode"] or saved["transfer_arm"] != arm: raise ValueError("Wrong custom checkpoint identity")
            model = SemanticOTPInteraction(EttinConfig(**saved["model_config"]), pointer_config=saved["pointer_config"], mode=saved["mode"], query_chunk_size=saved["query_chunk_size"], load_pretrained=False)
            if model.prototype_spec != saved["prototype_spec"]: raise ValueError("Descriptor specification changed")
            model.load_state_dict(saved["model_state"], strict=True)
            model.cuda().eval()
            model.refresh_descriptors(tokenizer)
            results[arm]["evaluation"] = {}
            for name, spec in protocol["evaluation"]["datasets"].items():
                path = PROJECT / spec["path"]
                data = json.loads(path.read_text())["rows"] if spec.get("format") == "context_corpus" else read_rows(path)
                data = data[:spec["rows"]]
                if len(data) != spec["rows"]: raise ValueError("Development source count differs")
                results[arm]["evaluation"][name] = base.evaluate(model, tokenizer, data, output / arm, name, protocol["evaluation"])
                print(json.dumps({"arm": arm, "evaluation": name, "summary": results[arm]["evaluation"][name]}), flush=True)
            results[arm]["evaluation_work"] = model.work_counts
            write_json(output / "results.json", results)
            del model
            torch.cuda.empty_cache()
    retention = None
    if not smoke:
        from .semantic_interaction_retention import run_retention
        native = protocol["retention"]["inputs"]
        retention = run_retention(PROJECT / protocol["qa_checkpoint"]["path"], PROJECT / native["manifest"]["path"],
            PROJECT / native["dev"]["path"], {arm: output / arm / "final.pt" for arm in ARMS},
            output / "qa_retention", qa_protocol_path=PROJECT / native["protocol"]["path"],
            qa_completion_path=PROJECT / protocol["qa_completion"]["path"], mode=protocol["mode"])
    base.verify(frozen)
    base.verify({str(output / "sources" / Path(p).name): h for p, h in manifest["source_sha256"].items()})
    errors = sum(s["failure_messages"] for r in results.values() for s in r.get("evaluation", {}).values())
    complete = {"complete": not errors and (retention is None or retention["complete"]), "smoke": smoke,
                "quality_evaluation_performed": not smoke, "arms": list(results), "retention": retention,
                "evaluation_errors": errors, "retention_errors": retention["evaluation_errors"] if retention else 0,
                "cpu_model_calls": 0, "source_inputs_unchanged": True,
                "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", complete)
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, required=True)
    parser.add_argument("--prepare", action="store_true")
    parser.add_argument("--smoke", action="store_true")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python": parser.error("Require POSTE_OTP_DECODER=python")
    os.environ["POSTE_OTP_DECODER"] = "python"
    if args.prepare:
        result = prepare(PROJECT / args.protocol)
        print(json.dumps({k: result[k] for k in ("rows", "source_tokens_per_arm", "max_tokens", "model_calls")}))
        return
    if args.output is None: parser.error("--output is required")
    output = PROJECT / args.output
    if output.exists(): parser.error("Output exists; preserve previous attempt")
    try:
        result = run(PROJECT / args.protocol, output, args.smoke)
    except Exception as exc:
        if output.exists(): write_json(output / "failure.json", {"complete": False, "smoke": args.smoke, "error": f"{type(exc).__name__}: {exc}"})
        raise
    print(json.dumps({k: result[k] for k in ("complete", "smoke", "evaluation_errors")}))
    if not result["complete"]: raise SystemExit(1)


if __name__ == "__main__":
    main()
