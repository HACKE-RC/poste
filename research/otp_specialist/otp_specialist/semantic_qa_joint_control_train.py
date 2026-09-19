"""Native QA source-conditioning controls on the same frozen next96k pairs."""
from __future__ import annotations

import argparse
from importlib.metadata import version
import json
from pathlib import Path
import shutil

import torch

from . import semantic_otp_transfer as base
from . import semantic_qa_train as qa
from . import semantic_qa_interaction_train as shared
from .experiment import code_state, read_rows, sha256, write_json

PROJECT = base.PROJECT
ARMS = ("final_bidirectional", "full_joint")
MODEL_KIND = "semantic_qa_joint_control_v1"
SOURCES = tuple(dict.fromkeys((*shared.SOURCES, "semantic_qa_joint_control_train.py",
    "semantic_qa_bidirectional.py", "semantic_qa_full_joint.py", "semantic_qa_rows.py")))


def check_schedule(batches, protocol):
    recipe = protocol["training"]
    if len(batches) != recipe["updates"]:
        raise ValueError("Continuation schedule length differs")
    for index, batch in enumerate(batches, 1):
        if (batch["step"] != index or batch["original_step"] != protocol["prior_updates"] + index
                or len(batch["ids"]) != recipe["batch_size"]):
            raise ValueError("Registered continuation positions or source counts differ")


def prepare(protocol_path):
    """Hash existing preparation; do not parse the874MB training corpus again."""
    protocol = json.loads(protocol_path.read_text())
    destination = PROJECT / protocol["prepared_path"]
    if destination.exists() or protocol["name"] != MODEL_KIND or protocol["arms"] != list(ARMS):
        raise ValueError("Require new registered joint-control preparation")
    bound = {str(protocol_path): sha256(protocol_path)}
    for spec in protocol["inputs"].values(): bound[str(PROJECT / spec["path"])] = spec["sha256"]
    base.verify(bound)
    prior = json.loads((PROJECT / protocol["inputs"]["continuation_manifest"]["path"]).read_text())
    base.verify(prior["input_sha256"] | prior["source_sha256"])
    batches_path = PROJECT / protocol["inputs"]["batches"]["path"]
    if (prior["input_sha256"].get(str(batches_path)) != sha256(batches_path)
            or prior["original_step_range"] != [3001, 6000]):
        raise ValueError("Frozen continuation schedule binding differs")
    batches = read_rows(batches_path)
    check_schedule(batches, protocol)
    completion = json.loads((PROJECT / protocol["inputs"]["completion"]["path"]).read_text())
    if (completion.get("complete") is not True or completion.get("smoke") is not False
            or completion["artifacts"].get("final.pt") != protocol["inputs"]["checkpoint"]["sha256"]):
        raise ValueError("Require completed native QA final3000")
    bound.update(prior["input_sha256"])
    sources = {str(Path(__file__).with_name(n)): sha256(Path(__file__).with_name(n)) for n in SOURCES}
    versions = {name: version(name) for name in prior["versions"]}
    if versions != prior["versions"]: raise ValueError("Native preparation versions changed")
    keys = ("source_tokens", "query_tokens", "padded_tokens", "padded_source_tokens", "scheduled_pairs",
            "source_memory_pairs_per_attention_head", "padded_source_memory_pairs_per_attention_head",
            "unique_training_pairs", "label_counts", "original_step_range", "bos_id", "pad_id", "diagnostic_pairs")
    manifest = {k: prior[k] for k in keys}
    manifest.update(protocol_sha256=sha256(protocol_path), input_sha256=bound, source_sha256=sources,
                    versions=versions, model_calls=0, training_json_rows_parsed=0,
                    schedule_reused_byte_for_byte=True)
    base.verify(bound | sources)
    destination.mkdir(parents=True)
    write_json(destination / "manifest.json", manifest)
    return manifest


def model_for(arm, checkpoint):
    from .semantic_qa_bidirectional import BidirectionalQAModel
    from .semantic_qa_full_joint import FullJointQAModel
    classes = {"final_bidirectional": BidirectionalQAModel, "full_joint": FullJointQAModel}
    if arm not in classes: raise ValueError("Unknown registered joint-control arm")
    return classes[arm](checkpoint["backbone_config"], checkpoint["head_config"])


def training_accounting(training, before, after, expected, *, arm, heads):
    """Distinguish logical input batches/padding from actual encoder operations."""
    result = dict(training)
    for old, new in (("source_encoder_calls", "logical_source_batches"),
                     ("question_encoder_calls", "logical_question_batches"),
                     ("head_calls", "pointer_head_calls"),
                     ("padded_tokens", "logical_separate_padded_positions")):
        result[new] = result.pop(old)
    delta = {key: value - before[key] for key, value in after.items()}
    if (delta["pair_calls"] != training["completed_updates"]
            or delta["source_rows"] != training["completed_pairs"]
            or delta["query_rows"] != training["completed_pairs"]):
        raise ValueError("Actual model pair accounting differs")
    if arm == "final_bidirectional":
        checks = {"final_source_qkv_padded_positions": expected["padded_source_tokens"],
                  "final_query_qkv_padded_positions": expected["padded_tokens"] - expected["padded_source_tokens"],
                  "cross_attention_active_pairs": 2 * heads * expected["source_memory_pairs_per_attention_head"],
                  "cross_attention_padded_pairs": 2 * heads * expected["padded_source_memory_pairs_per_attention_head"]}
        if any(delta[k] != v for k, v in checks.items()):
            raise ValueError("Bidirectional projection/cross-attention work differs")
        if (delta["joint_attention_active_pairs"] < delta["cross_attention_active_pairs"]
                or delta["joint_attention_padded_pairs"] < delta["joint_attention_active_pairs"]):
            raise ValueError("Joint attention work is inconsistent")
    elif arm == "full_joint":
        if (delta["packed_active_positions"] != expected["source_tokens"] + expected["query_tokens"]
                or delta["source_active_positions"] != expected["source_tokens"]
                or delta["query_active_positions"] != expected["query_tokens"]):
            raise ValueError("Packed encoder dropped or duplicated source/question tokens")
        if delta["joint_encoder_calls"] != training["completed_updates"]:
            raise ValueError("Require one actual packed backbone call per update")
        if not delta["packed_active_positions"] <= delta["packed_padded_positions"] <= expected["padded_tokens"]:
            raise ValueError("Packed padding differs from the complete native sequences")
    else:
        raise ValueError("Unknown training accounting arm")
    result["actual_model_work_delta"] = delta
    result["accounting_scope"] = "Logical source/question counts preserve the same exposure; actual_model_work_delta describes physical packing/attention. No equal-FLOP claim."
    return result


def run(protocol_path, output, smoke=False):
    if output.exists() or not torch.cuda.is_available(): raise ValueError("Require unused output and CUDA")
    from .semantic_qa_rows import load_scheduled_rows
    protocol = json.loads(protocol_path.read_text())
    if protocol["name"] != MODEL_KIND or protocol["arms"] != list(ARMS): raise ValueError("Registered arms differ")
    prepared = PROJECT / protocol["prepared_path"] / "manifest.json"
    manifest = json.loads(prepared.read_text())
    if manifest["protocol_sha256"] != sha256(protocol_path): raise ValueError("Protocol changed after preparation")
    frozen = manifest["input_sha256"] | manifest["source_sha256"] | {str(prepared): sha256(prepared)}
    base.verify(frozen)
    if any(version(k) != v for k, v in manifest["versions"].items()): raise ValueError("Prepared runtime changed")
    checkpoint = torch.load(PROJECT / protocol["inputs"]["checkpoint"]["path"], map_location="cpu", weights_only=True)
    if len(checkpoint["model_state"]) != 50: raise ValueError("Registered native QA tensor count differs")
    batches = read_rows(PROJECT / protocol["inputs"]["batches"]["path"])
    check_schedule(batches, protocol)
    by_id, loader = load_scheduled_rows(PROJECT / protocol["inputs"]["train"]["path"], batches[:2] if smoke else batches)
    expected = shared.exposure_counts(batches[:2], by_id) if smoke else manifest
    output.mkdir(parents=True)
    (output / "sources").mkdir()
    for path in manifest["source_sha256"]: shutil.copyfile(path, output / "sources" / Path(path).name)
    shutil.copytree(PROJECT / protocol["tokenizer_path"], output / "tokenizer")
    write_json(output / "config.json", {"protocol": protocol, "preparation": manifest, "code_state": code_state(),
        "smoke": smoke, "loader": loader, "shared_initial_state_sha256": base.digest_state(checkpoint["model_state"]),
        "gpu": torch.cuda.get_device_name(), "cpu_model_calls": 0,
        "trace_padded_tokens_scope": "qa.train steps.jsonl padded_tokens is separate input collation bookkeeping; actual packed work saved in training.json",
        "runtime": {"matmul_precision": torch.get_float32_matmul_precision(),
                    "cuda_matmul_tf32": torch.backends.cuda.matmul.allow_tf32, "cudnn_tf32": torch.backends.cudnn.allow_tf32}})
    results = {}
    for arm in ARMS:
        arm_path = output / arm; arm_path.mkdir()
        torch.manual_seed(protocol["seed"])
        model = model_for(arm, checkpoint)
        model.load_native_qa_weights(checkpoint)
        shared.check_initial_state(model, checkpoint)
        write_json(arm_path / "initialization.json", {"state_sha256": base.digest_state(model.state_dict()),
                   "tensors": len(model.state_dict()), "parameters": sum(p.numel() for p in model.parameters()), "arm": arm})
        model.cuda()
        before = dict(model.work_counts)
        training = qa.train(model, batches, by_id, protocol["training"], manifest, arm_path, protocol["seed"], smoke)
        training = training_accounting(training, before, model.work_counts, expected,
                                       arm=arm, heads=checkpoint["backbone_config"]["num_attention_heads"])
        results[arm] = {"training": training}
        write_json(arm_path / "training.json", training)
        if not smoke:
            torch.save({"model_kind": MODEL_KIND, "arm": arm, "backbone_config": checkpoint["backbone_config"],
                "head_config": checkpoint["head_config"], "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                "step": protocol["training"]["updates"], "cumulative_step": 6000, "null_index": 0,
                "initial_checkpoint_sha256": protocol["inputs"]["checkpoint"]["sha256"], "protocol_sha256": sha256(protocol_path),
                "selection": "Fixed local3000/cumulative6000, both finals before any quality evaluation"}, arm_path / "final.pt")
            results[arm]["final_sha256"] = sha256(arm_path / "final.pt")
        write_json(output / "results.json", results)
        del model; torch.cuda.empty_cache()
    base.verify(frozen)
    if not smoke:
        rows = read_rows(PROJECT / protocol["inputs"]["dev"]["path"])
        if len(rows) != protocol["evaluation"]["dev_rows"]: raise ValueError("Native dev inventory differs")
        for arm in ARMS:
            path = output / arm / "final.pt"
            base.verify({str(path): results[arm]["final_sha256"]})
            final = torch.load(path, map_location="cpu", weights_only=True)
            if final["model_kind"] != MODEL_KIND or final["arm"] != arm: raise ValueError("Final arm identity differs")
            model = model_for(arm, final); model.load_state_dict(final["model_state"], strict=True); model.cuda()
            results[arm]["final"] = shared.evaluate(model, rows, output / arm / "after", manifest, protocol)
            results[arm]["evaluation_model_work"] = dict(model.work_counts)
            write_json(output / "results.json", results)
            print(json.dumps({"arm": arm, "final": results[arm]["final"]}), flush=True)
            del model; torch.cuda.empty_cache()
    base.verify(frozen)
    base.verify({str(output / "sources" / Path(p).name): h for p, h in manifest["source_sha256"].items()})
    errors = sum(r["final"]["normal"]["groups"]["all"]["errors"] for r in results.values() if "final" in r)
    rank_errors = sum(r["final"]["forced_nonnull"]["groups"]["all"]["errors"] for r in results.values() if "final" in r)
    result = {"complete": not (errors or rank_errors), "smoke": smoke, "arms": list(results),
        "evaluation_errors": errors, "ranking_diagnostic_errors": rank_errors, "otp_transfer_measured": False,
        "cpu_model_calls": 0, "source_inputs_unchanged": True,
        "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", result)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/semantic_qa_joint_control_v1.json"))
    parser.add_argument("--prepare", action="store_true"); parser.add_argument("--smoke", action="store_true")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    torch.set_num_threads(1); torch.set_num_interop_threads(1); torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False; torch.backends.cudnn.allow_tf32 = False
    if args.prepare:
        result = prepare(PROJECT / args.protocol)
        print(json.dumps({k: result[k] for k in ("scheduled_pairs", "source_tokens", "query_tokens", "model_calls")})); return
    if args.output is None: parser.error("--output is required")
    output = PROJECT / args.output
    if output.exists(): parser.error("Output exists; preserve prior attempt")
    try: result = run(PROJECT / args.protocol, output, args.smoke)
    except Exception as exc:
        if output.exists(): write_json(output / "failure.json", {"complete": False, "smoke": args.smoke, "error": f"{type(exc).__name__}: {exc}"})
        raise
    print(json.dumps({k: result[k] for k in ("complete", "smoke", "evaluation_errors")}))
    if not result["complete"]: raise SystemExit(1)


if __name__ == "__main__":
    main()
