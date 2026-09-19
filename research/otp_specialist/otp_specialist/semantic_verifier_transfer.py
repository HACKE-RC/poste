"""Matched OTP transfer of retained versus fresh NLI comparison-head weights.

Both arms start from the same softmax-NLI encoder and fresh byte heads. The
only initial tensor difference is verifier.*. No quality selection or CPU
model forwards; smoke mode uses only the first two scheduled training batches.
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
from .pretrained import EttinConfig, EttinTokenizer
from .semantic_otp_verifier import DESCRIPTIONS, MODEL_KIND, SemanticOTPVerifier
from .train import span_targets, training_loss

PROJECT = base.PROJECT
ARMS = ("fresh_verifier", "retained_verifier")
SOURCES = (*base.SOURCES, "semantic_verifier_transfer.py", "semantic_otp_verifier.py", "semantic_verifier.py")


def initial_state(template, checkpoint, retained):
    """Require identical architecture; transplant only the declared tensors."""
    if (checkpoint.get("model_kind") != "semantic_nli_v1"
            or checkpoint.get("label_order") != ["entailment", "neutral", "contradiction"]
            or checkpoint.get("head_config", {}).get("alignment") != "softmax"):
        raise ValueError("Expected the preselected native softmax NLI checkpoint")
    source = checkpoint["model_state"]
    expected = {k for k in template if k.startswith(("backbone.", "verifier."))}
    if set(source) != expected:
        raise ValueError("NLI encoder/verifier tensor inventory differs")
    for key, value in source.items():
        if value.shape != template[key].shape or value.dtype != template[key].dtype or not torch.isfinite(value).all():
            raise ValueError(f"Invalid NLI tensor: {key}")
    return {k: source[k] if k.startswith("backbone.") or (retained and k.startswith("verifier.")) else v
            for k, v in template.items()}


def state_groups(state):
    return {group: base.digest_state({k: v for k, v in state.items() if
            ("backbone" if k.startswith("backbone.") else "verifier" if k.startswith("verifier.") else "byte_heads") == group})
            for group in ("backbone", "verifier", "byte_heads")}


def work_delta(before, after, candidates, rows):
    delta = {k: after[k] - before[k] for k in before}
    expected = {"source_encoder_calls": 1, "source_rows": rows,
                "descriptor_encoder_calls": 1, "descriptor_rows": len(DESCRIPTIONS),
                "classify_calls": 1, "candidates": candidates,
                "attempted_queries": candidates * len(DESCRIPTIONS),
                "completed_queries": candidates * len(DESCRIPTIONS)}
    if any(delta[key] != value for key, value in expected.items()):
        raise ValueError(f"Incomplete source/descriptor/query work: {delta}")
    return delta


def gradient_groups(model):
    totals = {k: [] for k in ("backbone", "verifier", "byte_heads")}
    for name, param in model.named_parameters():
        if param.grad is None:
            continue
        key = "backbone" if name.startswith("backbone.") else "verifier" if name.startswith("verifier.") else "byte_heads"
        totals[key].append(param.grad.detach().float().square().sum())
    result = {k: float(torch.stack(values).sum().sqrt()) if values else 0. for k, values in totals.items()}
    if any(not (0 < value < float("inf")) for value in result.values()):
        raise ValueError(f"Nonfinite/zero smoke gradient group: {result}")
    return result


def prepare(protocol_path):
    """Bind existing validated whole-source order without re-tokenizing 80k rows."""
    protocol = json.loads(protocol_path.read_text())
    if protocol["name"] != "semantic_verifier_transfer_v1" or protocol["arms"] != list(ARMS):
        raise ValueError("Unexpected retained-head protocol")
    if protocol["query_batch_size"] != 128 or protocol["evaluation"]["decoder_backend"] != "python":
        raise ValueError("Registered query cap/decoder differs")
    output = PROJECT / protocol["prepared_path"]
    if output.exists():
        raise ValueError("Never replace a registered preparation")
    inputs = {str(protocol_path): sha256(protocol_path)}
    for spec in (protocol["prior_preparation"], protocol["schedule"], protocol["nli_checkpoint"],
                 protocol["nli_completion"], protocol["foundation"], protocol["training_data"],
                 *protocol["evaluation"]["datasets"].values()):
        inputs[str(PROJECT / spec["path"])] = spec["sha256"]
    base.verify(inputs)
    prior = json.loads((PROJECT / protocol["prior_preparation"]["path"]).read_text())
    base.verify(prior["input_sha256"] | prior["source_sha256"])
    if any(version(k) != v for k, v in prior["versions"].items()):
        raise ValueError("Dependency versions differ from the shared source preparation")
    completion = json.loads((PROJECT / protocol["nli_completion"]["path"]).read_text())
    if completion.get("complete") is not True or completion["artifacts"]["softmax/final.pt"] != protocol["nli_checkpoint"]["sha256"]:
        raise ValueError("Softmax checkpoint is not the completed fixed NLI final")
    schedule = json.loads((PROJECT / protocol["schedule"]["path"]).read_text())
    rows = read_rows(PROJECT / protocol["training_data"]["path"], {"train"})
    expected = base.one_epoch_order(len(rows), protocol["training"]["batch_size"], protocol["seed"])
    if (len(rows) != 80000 or schedule["order"] != expected
            or schedule["ordered_ids"] != [rows[i]["id"] for i in expected]
            or len(schedule["token_lengths"]) != len(rows)
            or max(schedule["token_lengths"]) > protocol["training"]["max_tokens"]
            or len(expected) // protocol["training"]["batch_size"] != protocol["training"]["updates"]):
        raise ValueError("Shared complete one-epoch source schedule differs")
    token_path = PROJECT / protocol["tokenizer_path"]
    for path in token_path.rglob("*"):
        if path.is_file():
            if prior["input_sha256"].get(str(path)) != sha256(path):
                raise ValueError("Tokenizer differs from the original shared preparation")
            inputs[str(path)] = sha256(path)
    # The old manifest transitively binds upstream config/results and source data.
    inputs.update(prior["input_sha256"])
    sources = {str(Path(__file__).with_name(n)): sha256(Path(__file__).with_name(n)) for n in SOURCES}
    base.verify(inputs | sources)
    manifest = {"protocol_sha256": sha256(protocol_path), "input_sha256": inputs, "source_sha256": sources,
                "versions": prior["versions"], "rows": len(rows), "source_tokens_per_arm": sum(schedule["token_lengths"]),
                "max_tokens": max(schedule["token_lengths"]), "model_calls": 0,
                "nli_warmup_compute": prior["upstream_compute"], "query_batch_size": 128}
    output.mkdir(parents=True)
    write_json(output / "manifest.json", manifest)
    return manifest


def train_arm(model, tokenizer, rows, schedule, protocol, output, smoke):
    recipe = protocol["training"]
    updates = 2 if smoke else recipe["updates"]
    optimizer = torch.optim.AdamW([
        {"params": model.backbone.parameters(), "lr": recipe["encoder_learning_rate"]},
        {"params": [p for n, p in model.named_parameters() if not n.startswith(("backbone.", "verifier."))],
         "lr": recipe["head_learning_rate"]},
        {"params": model.verifier.parameters(), "lr": recipe["verifier_learning_rate"]}],
        betas=tuple(recipe["betas"]), eps=recipe["epsilon"], weight_decay=recipe["weight_decay"])
    peaks = [g["lr"] for g in optimizer.param_groups]
    model.train()
    if not all(p.requires_grad for p in model.parameters()):
        raise ValueError("Every parameter must remain trainable")
    torch.cuda.reset_peak_memory_stats()
    torch.cuda.synchronize()
    started, tokens, nbytes, padded = time.perf_counter(), 0, 0, 0
    with (output / "steps.jsonl").open("x") as trace:
        for step in range(1, updates + 1):
            if time.perf_counter() - started > recipe["wall_cap_seconds"]:
                raise TimeoutError("Registered per-arm wall budget exhausted")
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
            for group, peak in zip(optimizer.param_groups, peaks, strict=True):
                group["lr"] = peak * scale
            optimizer.zero_grad(set_to_none=True)
            before = model.work_counts
            model.refresh_descriptors(tokenizer, step=step)
            features = model.encode(batch)
            heads = model.classify(features, starts, ends, mask)
            loss, terms = training_loss(features.boundary_logits, boundaries, heads, purpose, status)
            if not torch.isfinite(loss):
                raise ValueError("Nonfinite downstream loss")
            loss.backward()
            grads = gradient_groups(model) if smoke else None
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
            work = work_delta(before, model.work_counts, int(mask.sum()), len(chunk))
            optimizer.step()
            active, active_bytes = int(batch["attention_mask"].sum()), int(batch["byte_mask"].sum())
            tokens += active
            nbytes += active_bytes
            padded += batch["attention_mask"].numel()
            record = {"event": "complete", "step": step, "rows": len(chunk), "source_tokens": active,
                      "source_bytes": active_bytes, "loss": float(loss.detach()), "terms": terms,
                      "gradient_norm": float(norm), "work": work, "learning_rates": [g["lr"] for g in optimizer.param_groups]}
            if smoke:
                record["gradient_groups"] = grads
            trace.write(json.dumps(record, allow_nan=False) + "\n")
            trace.flush()
            if step == 1 or smoke or step % 250 == 0:
                print(json.dumps({"arm": output.name, **record}), flush=True)
    torch.cuda.synchronize()
    elapsed = time.perf_counter() - started
    if elapsed > recipe["wall_cap_seconds"]:
        raise TimeoutError("Completed updates exceeded registered wall budget")
    return {"completed_updates": updates, "attempted_rows": updates * recipe["batch_size"],
            "completed_rows": updates * recipe["batch_size"], "source_tokens": tokens, "source_bytes": nbytes,
            "padded_token_positions": padded, "work_counts": model.work_counts, "seconds": elapsed,
            "peak_allocated_bytes": torch.cuda.max_memory_allocated(), "peak_reserved_bytes": torch.cuda.max_memory_reserved()}


def load_final(path):
    saved = torch.load(path, map_location="cpu", weights_only=True)
    if saved["model_kind"] != MODEL_KIND or saved["query_batch_size"] != 128:
        raise ValueError("Custom verifier checkpoint identity differs")
    model = SemanticOTPVerifier(EttinConfig(**saved["model_config"]), verifier_config=saved["verifier_config"],
                                load_pretrained=False, query_batch_size=saved["query_batch_size"])
    if model.prototype_spec != saved["prototype_spec"]:
        raise ValueError("Fixed descriptor specification changed")
    model.load_state_dict(saved["model_state"], strict=True)
    return model.cuda(), saved


def run(protocol_path, output, *, smoke=False):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require unused output path and CUDA")
    protocol = json.loads(protocol_path.read_text())
    manifest_path = PROJECT / protocol["prepared_path"] / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    if manifest["protocol_sha256"] != sha256(protocol_path):
        raise ValueError("Protocol differs from preparation")
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python":
        raise ValueError("Require the registered Python decoder")
    frozen = manifest["input_sha256"] | manifest["source_sha256"] | {str(manifest_path): sha256(manifest_path)}
    base.verify(frozen)
    if any(version(k) != v for k, v in manifest["versions"].items()):
        raise ValueError("Prepared dependency versions changed")
    tokenizer = EttinTokenizer.load(PROJECT / protocol["tokenizer_path"])
    foundation = torch.load(PROJECT / protocol["foundation"]["path"], map_location="cpu", weights_only=True)
    checkpoint = torch.load(PROJECT / protocol["nli_checkpoint"]["path"], map_location="cpu", weights_only=True)
    config = EttinConfig(**(foundation["model_config"]["ettin"] | {"dropout": protocol["training"]["head_dropout"]}))
    torch.manual_seed(protocol["seed"])
    model = SemanticOTPVerifier(config, verifier_config=checkpoint["head_config"], load_pretrained=False,
                                query_batch_size=protocol["query_batch_size"])
    if model.backbone.config.to_dict() != checkpoint["backbone_config"]:
        raise ValueError("NLI and task encoder configurations differ")
    template = {k: v.detach().clone() for k, v in model.state_dict().items()}
    fresh = initial_state(template, checkpoint, False)
    retained = initial_state(template, checkpoint, True)
    groups = {"fresh_verifier": state_groups(fresh), "retained_verifier": state_groups(retained)}
    if any(groups[ARMS[0]][k] != groups[ARMS[1]][k] for k in ("backbone", "byte_heads")):
        raise ValueError("Matched initial encoder/byte heads differ")
    output.mkdir(parents=True)
    (output / "sources").mkdir()
    for path in manifest["source_sha256"]:
        shutil.copyfile(path, output / "sources" / Path(path).name)
    shutil.copytree(PROJECT / protocol["tokenizer_path"], output / "tokenizer")
    torch.save({k: v for k, v in template.items() if not k.startswith("backbone.")}, output / "initial_heads.pt")
    write_json(output / "config.json", {"protocol": protocol, "preparation": manifest, "code_state": code_state(),
               "smoke": smoke, "initialization": groups, "model_config": asdict(model.config),
               "verifier_config": model.verifier.config, "prototype_spec": model.prototype_spec,
               "parameters": sum(p.numel() for p in model.parameters()), "cpu_model_calls": 0,
               "gpu": torch.cuda.get_device_name(), "runtime": {"decoder_backend": "python",
               "cuda_matmul_tf32": torch.backends.cuda.matmul.allow_tf32, "cudnn_tf32": torch.backends.cudnn.allow_tf32,
               "matmul_precision": torch.get_float32_matmul_precision(), "torch_threads": torch.get_num_threads()}})
    del model
    rows = read_rows(PROJECT / protocol["training_data"]["path"], {"train"})
    schedule = json.loads((PROJECT / protocol["schedule"]["path"]).read_text())
    results = {}
    for arm in ARMS:
        arm_path = output / arm
        arm_path.mkdir()
        model = SemanticOTPVerifier(config, verifier_config=checkpoint["head_config"], load_pretrained=False, query_batch_size=128)
        model.load_state_dict(fresh if arm == "fresh_verifier" else retained, strict=True)
        if state_groups(model.state_dict()) != groups[arm]:
            raise ValueError("Actual initial arm tensors differ")
        write_json(arm_path / "initialization.json", groups[arm])
        model.cuda()
        training = train_arm(model, tokenizer, rows, schedule, protocol, arm_path, smoke)
        if not smoke and training["source_tokens"] != manifest["source_tokens_per_arm"]:
            raise ValueError("Downstream source exposure differs")
        write_json(arm_path / "training.json", training)
        results[arm] = {"training": training, "initialization": groups[arm]}
        if not smoke:
            torch.save({"model_kind": MODEL_KIND, "model_config": asdict(model.config), "verifier_config": model.verifier.config,
                        "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                        "prototype_spec": model.prototype_spec, "query_batch_size": 128, "step": training["completed_updates"],
                        "transfer_arm": arm, "protocol_sha256": sha256(protocol_path), "training": training,
                        "tokenizer_files": {str(p.relative_to(output)): sha256(p) for p in (output / "tokenizer").rglob("*") if p.is_file()},
                        "selection": "Fixed final2500; both finals before evaluation"}, arm_path / "final.pt")
            results[arm]["final_sha256"] = sha256(arm_path / "final.pt")
        write_json(output / "results.json", results)
        del model
        torch.cuda.empty_cache()
    base.verify(frozen)
    if not smoke:
        # Reconstruct from both fixed finals; descriptor states refresh detached once per arm.
        for arm in ARMS:
            base.verify({str(output / arm / "final.pt"): results[arm]["final_sha256"]})
            model, _ = load_final(output / arm / "final.pt")
            model.eval()
            model.refresh_descriptors(tokenizer)
            results[arm]["evaluation"] = {}
            for name, spec in protocol["evaluation"]["datasets"].items():
                path = PROJECT / spec["path"]
                evaluation_rows = json.loads(path.read_text())["rows"] if spec.get("format") == "context_corpus" else read_rows(path)
                evaluation_rows = evaluation_rows[:spec["rows"]]
                if len(evaluation_rows) != spec["rows"]:
                    raise ValueError("Evaluation source count differs")
                results[arm]["evaluation"][name] = base.evaluate(model, tokenizer, evaluation_rows, output / arm, name, protocol["evaluation"])
                print(json.dumps({"arm": arm, "evaluation": name, "summary": results[arm]["evaluation"][name]}), flush=True)
            results[arm]["evaluation_work"] = model.work_counts
            write_json(output / "results.json", results)
            del model
            torch.cuda.empty_cache()
    base.verify(frozen)
    base.verify({str(output / "sources" / Path(p).name): h for p, h in manifest["source_sha256"].items()})
    errors = sum(s["failure_messages"] for r in results.values() for s in r.get("evaluation", {}).values())
    complete = {"complete": not errors, "smoke": smoke, "quality_evaluation_performed": not smoke,
                "arms": list(results), "evaluation_errors": errors, "cpu_model_calls": 0, "source_inputs_unchanged": True,
                "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", complete)
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/semantic_verifier_transfer_v1.json"))
    parser.add_argument("--prepare", action="store_true")
    parser.add_argument("--smoke", action="store_true")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    if os.environ.get("POSTE_OTP_DECODER", "python") != "python":
        parser.error("Set POSTE_OTP_DECODER=python")
    os.environ["POSTE_OTP_DECODER"] = "python"
    if args.prepare:
        result = prepare(PROJECT / args.protocol)
        print(json.dumps({k: result[k] for k in ("rows", "source_tokens_per_arm", "max_tokens", "model_calls")}))
        return
    if args.output is None:
        parser.error("--output is required")
    output = PROJECT / args.output
    if output.exists():
        parser.error("Output already exists; preserve the previous attempt")
    try:
        result = run(PROJECT / args.protocol, output, smoke=args.smoke)
    except Exception as exc:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "smoke": args.smoke, "error": f"{type(exc).__name__}: {exc}"})
        raise
    print(json.dumps({k: result[k] for k in ("complete", "smoke", "evaluation_errors")}))
    if not result["complete"]:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
