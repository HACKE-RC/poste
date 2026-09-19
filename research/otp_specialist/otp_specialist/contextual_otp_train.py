"""Matched CUDA continuation controls for context-over-shape OTP learning."""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import random
import shutil
import time

import torch

from .contextual_otp_data import refresh_context_exposure
from .contextual_otp_loss import relation_alignment, relation_invariance_loss
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .joint_graph_data import make_graph_targets
from .joint_graph_evaluate import evaluate_graph
from .joint_graph_model import JointGraphModel, joint_graph_loss
from .joint_graph_train import SOURCE_NAMES as GRAPH_SOURCES, lr_scale, move
from .pretrained import EttinConfig, EttinTokenizer

PROJECT = Path(__file__).resolve().parents[1]
SOURCE_NAMES = sorted(set(GRAPH_SOURCES) | {
    "__init__.py", "tags.py", "contextual_otp_train.py", "contextual_otp_loss.py",
    "contextual_otp_data.py", "contextual_otp_evaluate.py", "relational_surface_data.py",
    "relational_transfer_data.py", "relational_pretrain_data.py",
})


def checked(path, digest):
    path = PROJECT / path
    if sha256(path) != digest:
        raise ValueError(f"Frozen input changed: {path}")
    return path


def prepare(protocol_path):
    """Freeze complete shuffled-root batches before any experimental model call."""
    protocol = json.loads(protocol_path.read_text())
    corpus_path = checked(protocol["corpora"]["train"]["path"], protocol["corpora"]["train"]["sha256"])
    corpus = json.loads(corpus_path.read_text())
    destination = PROJECT / protocol["fresh_batches_path"]
    if destination.exists():
        raise ValueError("Fresh batches already exist; never overwrite prospective exposures")
    destination.parent.mkdir(parents=True, exist_ok=True)
    rng = random.Random(protocol["seed"])
    groups, order, exposure_counts = corpus["program_groups"], [], {}
    started = time.perf_counter()
    with destination.open("x") as stream:
        for step in range(1, protocol["training"]["updates"] + 1):
            if not order:
                order = list(range(len(groups)))
                rng.shuffle(order)
            index = order.pop()
            fresh = refresh_context_exposure([groups[index]], step, protocol["seed"])
            rows = fresh["rows"]
            if len(rows) != protocol["training"]["views_per_batch"]:
                raise ValueError("Incomplete contextual batch")
            exposure_counts[str(index)] = exposure_counts.get(str(index), 0) + 1
            stream.write(json.dumps({"step": step, "root_index": index, "rows": rows},
                                    ensure_ascii=False, allow_nan=False) + "\n")
            if step == 1 or step % 250 == 0:
                print(json.dumps({"prepared_step": step}), flush=True)
    result = {"fresh_batches_path": str(destination.relative_to(PROJECT)),
              "fresh_batches_sha256": sha256(destination), "steps": protocol["training"]["updates"],
              "root_exposure_counts": exposure_counts, "preparation_seconds": time.perf_counter() - started,
              "model_calls": 0, "corpus_sha256": sha256(corpus_path),
              "generator_sha256": sha256(Path(__file__).with_name("contextual_otp_data.py"))}
    write_json(destination.with_suffix(".manifest.json"), result)
    return result


def load_initial(protocol):
    path = checked(protocol["initialization"]["path"], protocol["initialization"]["sha256"])
    saved = torch.load(path, map_location="cpu", weights_only=True)
    config = saved["model_config"]
    torch.manual_seed(protocol["seed"])
    model = JointGraphModel(EttinConfig(**config["ettin"]), rank=config["rank"], load_pretrained=False)
    model.load_state_dict(saved["model_state"], strict=True)
    if not all(torch.equal(value, saved["model_state"][key]) for key, value in model.state_dict().items()):
        raise ValueError("Continuation initialization differs from the fixed checkpoint")
    return model.cuda(), config


def train_arm(model, model_config, tokenizer, protocol, fresh_path, output, weight, *,
              loss_function=joint_graph_loss, readout="direct"):
    recipe = protocol["training"]
    output.mkdir()
    encoder = [p for name, p in model.named_parameters() if name.startswith("backbone.")]
    heads = [p for name, p in model.named_parameters() if not name.startswith("backbone.")]
    peaks = [recipe["encoder_learning_rate"], recipe["head_learning_rate"]]
    optimizer = torch.optim.AdamW([{"params": encoder, "lr": peaks[0]}, {"params": heads, "lr": peaks[1]}],
                                 betas=tuple(recipe["betas"]), eps=recipe["epsilon"], weight_decay=recipe["weight_decay"])
    model.train()
    torch.cuda.reset_peak_memory_stats()
    torch.cuda.synchronize()
    started = time.perf_counter()
    source_tokens = source_bytes = attempted = completed = 0
    encoder_tokens = encoder_padded_tokens = encoder_sequences = 0
    with fresh_path.open() as batches, (output / "steps.jsonl").open("x") as trace:
        for step, line in enumerate(batches, 1):
            if time.perf_counter() - started >= recipe["wall_cap_seconds"]:
                raise TimeoutError("Registered contextual training-loop cap reached")
            record = json.loads(line)
            if record["step"] != step or len(record["rows"]) != recipe["views_per_batch"] or step > recipe["updates"]:
                raise ValueError("Frozen batch sequence/count changed")
            cpu_batch = tokenizer.encode_batch([row["text"] for row in record["rows"]])
            if int(cpu_batch["attention_mask"].sum(1).max()) > 512:
                raise ValueError("Complete source exceeds the token cap")
            cpu_targets = make_graph_targets(record["rows"], cpu_batch)
            alignment = relation_alignment(record["rows"], cpu_targets)
            alignment = {key: value.cuda() if isinstance(value, torch.Tensor) else value for key, value in alignment.items()}
            batch, targets = move(cpu_batch), move(cpu_targets)
            scale = lr_scale(step, recipe["updates"], recipe["warmup_updates"])
            for group, peak in zip(optimizer.param_groups, peaks, strict=True):
                group["lr"] = peak * scale
            optimizer.zero_grad(set_to_none=True)
            trace.write(json.dumps({"event": "attempt", "step": step, "root_index": record["root_index"],
                                    "view_ids": [row["id"] for row in record["rows"]]}) + "\n")
            trace.flush()
            attempted += 1
            outputs = model(batch)
            supervised, terms = loss_function(outputs, targets)
            consistency = relation_invariance_loss(outputs, alignment)
            loss = supervised + weight * consistency
            loss.backward()
            norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
            optimizer.step()
            completed += 1
            ntokens, nbytes = int(cpu_batch["attention_mask"].sum()), int(cpu_batch["byte_mask"].sum())
            encoder_mask = cpu_batch.get("block_attention_mask", cpu_batch["attention_mask"])
            model_tokens, padded_tokens, sequences = int(encoder_mask.sum()), encoder_mask.numel(), encoder_mask.shape[0]
            source_tokens += ntokens
            source_bytes += nbytes
            encoder_tokens += model_tokens
            encoder_padded_tokens += padded_tokens
            encoder_sequences += sequences
            item = {"event": "complete", "step": step, "source_tokens": ntokens, "source_bytes": nbytes,
                    "encoder_tokens": model_tokens, "encoder_padded_tokens": padded_tokens, "encoder_sequences": sequences,
                    "learning_rates": [group["lr"] for group in optimizer.param_groups], "gradient_norm": float(norm),
                    "aligned_scores": alignment["score_count"], "aligned_row_pairs": len(alignment["pairs"]),
                    "losses": {key: float(value.detach()) for key, value in terms.items()},
                    "relation_invariance": float(consistency.detach()), "optimized_total": float(loss.detach())}
            trace.write(json.dumps(item, allow_nan=False) + "\n")
            trace.flush()
            if step == 1 or step % 100 == 0:
                print(json.dumps({"arm": output.name, **item}), flush=True)
    torch.cuda.synchronize()
    elapsed = time.perf_counter() - started
    if completed != recipe["updates"] or elapsed > recipe["wall_cap_seconds"]:
        raise ValueError("Training did not complete the registered schedule within its cap")
    torch.save({"model_kind": "joint_graph_v1", "model_config": model_config,
                "model_state": {key: value.detach().cpu() for key, value in model.state_dict().items()},
                "step": completed, "initial_sha256": protocol["initialization"]["sha256"],
                "invariance_weight": weight, "readout": readout}, output / "final.pt")
    result = {"attempted_updates": attempted, "completed_updates": completed,
              "source_tokens": source_tokens, "source_bytes": source_bytes,
              "encoder_tokens": encoder_tokens, "encoder_padded_tokens": encoder_padded_tokens,
              "encoder_sequences": encoder_sequences,
              "training_seconds": elapsed, "peak_allocated_bytes": torch.cuda.max_memory_allocated(),
              "final_sha256": sha256(output / "final.pt"), "steps_sha256": sha256(output / "steps.jsonl"),
              "invariance_weight": weight}
    write_json(output / "training.json", result)
    del optimizer
    return result


def save_evaluation(output, name, result):
    for field in ("predictions", "diagnostics", "relation_observations", "role_pair_records"):
        if field in result:
            write_rows(output / f"{name}.{field}.jsonl", result.pop(field))
    write_json(output / f"{name}.metrics.json", result)
    print(json.dumps({"evaluation": name, "summary": result["summary"]}), flush=True)
    return result


def compact_result(evaluated, prior):
    contextual = {}
    for split, result in evaluated.items():
        summary = result["summary"]
        contextual[split] = {key: summary[key] for key in
            ("all", "prose", "by_shape", "eligibility_changing_role_pairs", "role_pairs", "integrity_pass")}
    old = {name: {"actions": result["actions"]["summary"], "diagnostics": result["summary"],
                  "swap": {k: {f: v for f, v in value.items() if f != "records"}
                           for k, value in result["swap"].items()}}
           for name, result in prior.items()}
    checks = {}
    for split, minimum in (("train", .95), ("held_wording", .8)):
        summary = evaluated[split]["summary"]
        pairs = summary["eligibility_changing_role_pairs"]
        prose = summary["prose"]
        checks[split + "_integrity"] = summary["integrity_pass"]
        checks[split + "_role_flip"] = pairs["attempted"] > 0 and pairs["both_occurrence_exact"] / pairs["attempted"] >= minimum
        checks[split + "_prose"] = prose["attempted"] > 0 and prose["no_boundary_proposals"] / prose["attempted"] >= .99
    for name, result in prior.items():
        checks["prior_" + name + "_errors"] = result["actions"]["summary"]["error_views"] == result["summary"]["oracle_errors"] == 0
    for split, minimum in (("train", .95), ("held-composition", .8)):
        swap = prior[split]["swap"]["actual_status"]
        checks["prior_" + split + "_binding"] = swap["pairs"] > 0 and swap["correct"] / swap["pairs"] >= minimum
    return {"contextual": contextual, "prior_diagnostics": old, "gate_checks": checks,
            "controlled_gate_passed": all(checks.values()), "deployment_or_sota_claim": False}


def run(protocol_path, output, *, expected_name="contextual_otp_training_v1", loss_functions=None,
        context_evaluators=None, graph_evaluators=None, extra_sources=(), model_loader=None,
        tokenizer_transform=None):
    from .contextual_otp_evaluate import evaluate_context_corpus

    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new output directory and CUDA; no CPU model fallback")
    protocol = json.loads(protocol_path.read_text())
    if protocol["name"] != expected_name:
        raise ValueError("Unexpected prospective protocol")
    fresh_path = checked(protocol["fresh_batches_path"], protocol["fresh_batches_sha256"])
    inputs = {str(protocol_path): sha256(protocol_path), str(fresh_path): protocol["fresh_batches_sha256"]}
    initial = checked(protocol["initialization"]["path"], protocol["initialization"]["sha256"])
    inputs[str(initial)] = protocol["initialization"]["sha256"]
    corpora = {}
    for name, spec in protocol["corpora"].items():
        path = checked(spec["path"], spec["sha256"])
        inputs[str(path)] = spec["sha256"]
        corpora[name] = json.loads(path.read_text())
    diagnostics = {}
    for name, spec in protocol["prior_diagnostics"].items():
        path = checked(spec["path"], spec["sha256"])
        inputs[str(path)] = spec["sha256"]
        diagnostics[name] = read_rows(path)
    tokenizer_path = PROJECT / protocol["initialization"]["tokenizer_path"]
    for path in tokenizer_path.rglob("*"):
        if path.is_file(): inputs[str(path)] = sha256(path)
    tokenizer = EttinTokenizer.load(tokenizer_path)
    if tokenizer_transform is not None:
        tokenizer = tokenizer_transform(tokenizer)
    output.mkdir(parents=True)
    shutil.copytree(tokenizer_path, output / "tokenizer")
    (output / "sources").mkdir()
    sources = {name: sha256(Path(__file__).with_name(name)) for name in sorted(set(SOURCE_NAMES) | set(extra_sources))}
    for name in sources:
        shutil.copyfile(Path(__file__).with_name(name), output / "sources" / name)
    config = {"protocol": protocol, "protocol_sha256": sha256(protocol_path), "source_sha256": sources,
              "input_sha256": inputs, "code_state": code_state(), "cpu_model_calls": 0,
              "gpu": {"name": torch.cuda.get_device_name(), "free_total_bytes": list(torch.cuda.mem_get_info())}}
    write_json(output / "config.json", config)
    results = {}
    # Fixed before/after comparison. No intermediate evaluation or checkpoint selection.
    for arm in protocol["arms"]:
        name, weight = arm["name"], arm["invariance_weight"]
        model, model_config = (model_loader or load_initial)(protocol)
        arm_output = output / name
        if not arm.get("train", name != "initial"):
            arm_output.mkdir()
            training = None
        else:
            training = train_arm(model, model_config, tokenizer, protocol, fresh_path, arm_output, weight,
                                 loss_function=(loss_functions or {}).get(name, joint_graph_loss),
                                 readout=arm.get("readout", "direct"))
        context_evaluator = (context_evaluators or {}).get(name, evaluate_context_corpus)
        graph_evaluator = (graph_evaluators or {}).get(name, evaluate_graph)
        evaluated = {key: save_evaluation(arm_output, key, context_evaluator(model, tokenizer, corpus))
                     for key, corpus in corpora.items()}
        old = {}
        for key, programs in diagnostics.items():
            result = graph_evaluator(model, tokenizer, programs)
            old[key] = save_evaluation(arm_output, protocol["diagnostic_file_prefix"] + key, result)
        results[name] = {"training": training, **compact_result(evaluated, old)}
        write_json(output / "results.json", results)
        write_json(output / "progress.json", {"completed_arms": list(results), "cpu_model_calls": 0})
        del model
        torch.cuda.empty_cache()
    unchanged = all(sha256(Path(path)) == digest for path, digest in inputs.items())
    unchanged &= all(sha256(Path(__file__).with_name(name)) == digest == sha256(output / "sources" / name)
                     for name, digest in sources.items())
    # Keep large per-example metrics in their dedicated files; this is a result index.
    complete = {"complete": unchanged, "inputs_sources_unchanged": unchanged, "cpu_model_calls": 0,
                "completed_arms": list(results), "config_sha256": sha256(output / "config.json"),
                "files_sha256": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*")
                                 if p.is_file() and p.name != "completion.json"}}
    write_json(output / "completion.json", complete)
    if not unchanged:
        raise ValueError("Frozen source/input closure changed")
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, required=True)
    parser.add_argument("--prepare", action="store_true")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    protocol = PROJECT / args.protocol
    output = PROJECT / args.output if args.output else None
    try:
        if args.prepare:
            result = prepare(protocol)
        elif output is not None:
            result = run(protocol, output)
        else:
            parser.error("--output is required for CUDA execution")
    except Exception as error:
        if output is not None and output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error)})
        raise
    print(json.dumps(result), flush=True)


if __name__ == "__main__":
    main()
