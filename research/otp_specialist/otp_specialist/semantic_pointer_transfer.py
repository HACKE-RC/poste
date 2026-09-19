"""Matched clean/fresh-pointer/retained-pointer downstream OTP transfer.

Identical architecture, byte heads, source order, losses and updates across
three arms. Native QA warmup adds compute; it is not itself OTP transfer.
"""
from __future__ import annotations

import argparse
from dataclasses import asdict
from importlib.metadata import version
import json
import os
from pathlib import Path
import shutil
import time

import torch

from . import semantic_otp_transfer as base
from .decoding import build_boundary_targets
from .experiment import code_state, read_rows, sha256, write_json
from .pretrained import EttinConfig
from .train import span_targets, training_loss

PROJECT = base.PROJECT
ARMS = ("original", "fresh_pointer", "retained_pointer")
MODEL_KIND = "semantic_otp_pointer_v1"
SOURCES = (*base.SOURCES, "semantic_pointer_transfer.py", "semantic_otp_pointer.py", "semantic_span_pointer.py",
           "semantic_qa_data.py", "semantic_qa_train.py", "semantic_qa_retention.py", "semantic_nli_train.py", "semantic_verifier.py")


def initial_state(template, foundation, qa, arm):
    if arm not in ARMS:
        raise ValueError("Unknown registered pointer arm")
    if arm == "original":
        return base.transfer_backbone(foundation, template)
    if qa.get("model_kind") != "semantic_qa_pointer_v1" or qa.get("null_index") != 0:
        raise ValueError("Native QA pointer checkpoint identity differs")
    source = qa["model_state"]
    expected = {k for k in template if k.startswith(("backbone.", "pointer."))}
    if set(source) != expected:
        raise ValueError("QA tensor inventory must contain exactly encoder and pointer")
    for key, value in source.items():
        if value.shape != template[key].shape or value.dtype != template[key].dtype or not torch.isfinite(value).all():
            raise ValueError("Invalid QA tensor: " + key)
    return {k: source[k] if k.startswith("backbone.") or (arm == "retained_pointer" and k.startswith("pointer.")) else v
            for k, v in template.items()}


def state_groups(state):
    return {group: base.digest_state({k: v for k, v in state.items() if
            ("backbone" if k.startswith("backbone.") else "pointer" if k.startswith("pointer.") else "byte_heads") == group})
            for group in ("backbone", "pointer", "byte_heads")}


def work_delta(before, after, candidates, rows):
    delta = {key: after[key] - before[key] for key in before}
    expected = {"source_encoder_calls": 1, "source_rows": rows, "descriptor_encoder_calls": 1,
                "descriptor_rows": 11, "classify_calls": 1, "candidates": candidates,
                "pointer_calls": 1, "scored_source_rows": rows,
                "attempted_queries": 11 * rows, "completed_queries": 11 * rows, "gathered_candidate_scores": 11 * candidates,
                "neutral_candidate_scores": 0, "whitespace_unrepresentable": 0, "coverage_failures": 0}
    if (any(delta[k] != v for k, v in expected.items())
            or delta["exact_candidates"] + delta["nonexact_covering_candidates"] != candidates):
        raise ValueError("Incomplete live pointer work: " + str(delta))
    return delta


def prepare(protocol_path):
    protocol = json.loads(protocol_path.read_text())
    if protocol.get("execution_admission", {}).get("authorized") is not True:
        raise ValueError("Pointer transfer is held: native QA prerequisite insufficient; no preparation authorized")
    destination = PROJECT / protocol["prepared_path"]
    if destination.exists() or protocol["name"] != "semantic_pointer_transfer_v1" or protocol["arms"] != list(ARMS):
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
    if complete.get("complete") is not True or complete.get("smoke") is not False or complete["artifacts"]["final.pt"] != protocol["qa_checkpoint"]["sha256"]:
        raise ValueError("Require completed fixed native QA final")
    for name in ("config.json", "results.json", "initial.pt", "final.pt"):
        inputs[str(completion_path.parent / name)] = complete["artifacts"][name]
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
    manifest = {"protocol_sha256": sha256(protocol_path), "input_sha256": inputs, "source_sha256": sources,
                "versions": prior["versions"], "rows": len(rows), "source_tokens_per_arm": sum(schedule["token_lengths"]),
                "max_tokens": max(schedule["token_lengths"]), "model_calls": 0,
                "qa_warmup_compute": json.loads((completion_path.parent / "results.json").read_text())["training"]}
    destination.mkdir(parents=True)
    write_json(destination / "manifest.json", manifest)
    return manifest


def train_arm(model, tokenizer, rows, schedule, protocol, output, smoke):
    recipe = protocol["training"]
    updates = 2 if smoke else recipe["updates"]
    optimizer = torch.optim.AdamW([
        {"params": model.backbone.parameters(), "lr": recipe["encoder_learning_rate"]},
        {"params": [p for n, p in model.named_parameters() if not n.startswith(("backbone.", "pointer."))], "lr": recipe["head_learning_rate"]},
        {"params": model.pointer.parameters(), "lr": recipe["pointer_learning_rate"]}],
        betas=(.9, .999), eps=1e-8, weight_decay=recipe["weight_decay"])
    peaks = [g["lr"] for g in optimizer.param_groups]
    model.train()
    if not all(p.requires_grad for p in model.parameters()): raise ValueError("Every parameter must train")
    torch.cuda.reset_peak_memory_stats()
    torch.cuda.synchronize()
    started, tokens, nbytes, padded = time.perf_counter(), 0, 0, 0
    with (output / "steps.jsonl").open("x") as trace:
        for step in range(1, updates + 1):
            if time.perf_counter() - started > recipe["wall_cap_seconds"]:
                raise TimeoutError("Registered downstream wall cap exhausted")
            offset = (step - 1) * recipe["batch_size"]
            indices = schedule["order"][offset:offset + recipe["batch_size"]]
            chunk = [rows[i] for i in indices]
            trace.write(json.dumps({"event": "attempt", "step": step, "ids": [r["id"] for r in chunk]}) + "\n")
            trace.flush()
            batch = base.full_batch(tokenizer, chunk, [schedule["token_lengths"][i] for i in indices], recipe["max_tokens"])
            boundaries = build_boundary_targets(batch["metadata"], [r["spans"] for r in chunk], device="cuda")
            starts, ends, mask, purpose, status = span_targets(chunk, batch["metadata"], "cuda")
            torch.manual_seed(protocol["seed"] + step)
            scale = base.lr_scale(step, recipe["updates"], recipe["warmup_updates"])
            for group, peak in zip(optimizer.param_groups, peaks, strict=True): group["lr"] = peak * scale
            optimizer.zero_grad(set_to_none=True)
            before = model.work_counts
            model.refresh_descriptors(tokenizer, step=step)
            features = model.encode(batch)
            heads = model.classify(features, starts, ends, mask)
            loss, terms = training_loss(features.boundary_logits, boundaries, heads, purpose, status)
            if not torch.isfinite(loss): raise ValueError("Nonfinite OTP loss")
            loss.backward()
            gradients = {}
            if smoke:
                groups = {"backbone": [], "pointer": [], "byte_heads": []}
                for name, p in model.named_parameters():
                    if p.grad is not None:
                        groups["backbone" if name.startswith("backbone.") else "pointer" if name.startswith("pointer.") else "byte_heads"].append(p.grad.detach().float().square().sum())
                gradients = {k: float(torch.stack(v).sum().sqrt()) if v else 0. for k, v in groups.items()}
                if any(not 0 < v < float("inf") for v in gradients.values()): raise ValueError("Invalid smoke gradient groups")
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
            work = work_delta(before, model.work_counts, int(mask.sum()), len(chunk))
            optimizer.step()
            active, active_bytes = int(batch["attention_mask"].sum()), int(batch["byte_mask"].sum())
            tokens += active
            nbytes += active_bytes
            padded += batch["attention_mask"].numel()
            record = {"event": "complete", "step": step, "rows": len(chunk), "source_tokens": active,
                      "source_bytes": active_bytes, "loss": float(loss.detach()), "terms": terms, "work": work,
                      "gradient_norm": float(norm), "learning_rates": [g["lr"] for g in optimizer.param_groups]}
            if smoke: record["gradient_groups"] = gradients
            trace.write(json.dumps(record, allow_nan=False) + "\n")
            trace.flush()
            if step == 1 or smoke or step % 250 == 0: print(json.dumps({"arm": output.name, **record}), flush=True)
    torch.cuda.synchronize()
    elapsed = time.perf_counter() - started
    if elapsed > recipe["wall_cap_seconds"]: raise TimeoutError("Training exceeded registered wall cap")
    return {"completed_updates": updates, "attempted_rows": updates * recipe["batch_size"], "completed_rows": updates * recipe["batch_size"],
            "source_tokens": tokens, "source_bytes": nbytes, "padded_token_positions": padded, "work_counts": model.work_counts,
            "seconds": elapsed, "peak_allocated_bytes": torch.cuda.max_memory_allocated(), "peak_reserved_bytes": torch.cuda.max_memory_reserved()}


def run(protocol_path, output, smoke=False):
    if output.exists() or not torch.cuda.is_available(): raise ValueError("Require new output directory and CUDA")
    from .semantic_otp_pointer import SemanticOTPPointer, PointerTokenizer
    protocol = json.loads(protocol_path.read_text())
    if protocol.get("execution_admission", {}).get("authorized") is not True:
        raise ValueError("Pointer transfer is held: no model execution authorized")
    manifest_path = PROJECT / protocol["prepared_path"] / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    if manifest["protocol_sha256"] != sha256(protocol_path): raise ValueError("Protocol changed after preparation")
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python": raise ValueError("Require Python decoder")
    frozen = manifest["input_sha256"] | manifest["source_sha256"] | {str(manifest_path): sha256(manifest_path)}
    base.verify(frozen)
    if any(version(k) != v for k, v in manifest["versions"].items()): raise ValueError("Prepared runtime versions changed")
    tokenizer = PointerTokenizer.load(PROJECT / protocol["tokenizer_path"])
    foundation = torch.load(PROJECT / protocol["foundation"]["path"], map_location="cpu", weights_only=True)
    qa = torch.load(PROJECT / protocol["qa_checkpoint"]["path"], map_location="cpu", weights_only=True)
    config = EttinConfig(**(foundation["model_config"]["ettin"] | {"dropout": protocol["training"]["head_dropout"]}))
    if qa["initial_encoder_sha256"] != protocol["foundation"]["sha256"] or qa["step"] != 3000:
        raise ValueError("Native QA final/foundation identity differs")
    torch.manual_seed(protocol["seed"])
    model = SemanticOTPPointer(config, pointer_config=qa["head_config"], load_pretrained=False)
    if model.backbone.config.to_dict() != qa["backbone_config"]: raise ValueError("QA encoder config differs")
    template = {k: v.detach().clone() for k, v in model.state_dict().items()}
    states = {arm: initial_state(template, foundation, qa, arm) for arm in ARMS}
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
        model = SemanticOTPPointer(config, pointer_config=qa["head_config"], load_pretrained=False)
        model.load_state_dict(states[arm], strict=True)
        if state_groups(model.state_dict()) != groups[arm]: raise ValueError("Actual initial tensors differ")
        write_json(arm_path / "initialization.json", groups[arm])
        model.cuda()
        training = train_arm(model, tokenizer, rows, schedule, protocol, arm_path, smoke)
        if not smoke and training["source_tokens"] != manifest["source_tokens_per_arm"]: raise ValueError("Source exposure changed")
        write_json(arm_path / "training.json", training)
        results[arm] = {"training": training, "initialization": groups[arm]}
        if not smoke:
            torch.save({"model_kind": MODEL_KIND, "model_config": asdict(model.config), "pointer_config": qa["head_config"],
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
            if saved["model_kind"] != MODEL_KIND: raise ValueError("Wrong custom checkpoint kind")
            model = SemanticOTPPointer(EttinConfig(**saved["model_config"]), pointer_config=saved["pointer_config"], load_pretrained=False)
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
        from .semantic_qa_retention import run_retention
        native = protocol["retention"]["inputs"]
        retention = run_retention(PROJECT / protocol["qa_checkpoint"]["path"], PROJECT / native["manifest"]["path"],
            PROJECT / native["dev"]["path"], {arm: output / arm / "final.pt" for arm in ARMS},
            output / "qa_retention", qa_protocol_path=PROJECT / native["protocol"]["path"])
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
    parser.add_argument("--protocol", type=Path, default=Path("experiments/semantic_pointer_transfer_v1.json"))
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
