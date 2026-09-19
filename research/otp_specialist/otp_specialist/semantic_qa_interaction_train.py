"""Matched QA continuation with independent versus source-memory questions.

Both arms continue the same fixed native-QA checkpoint on the exact next source
exposures. Fixed finals, native paired-answer loss, no OTP model calls.
"""
from __future__ import annotations

import argparse
from collections import Counter
from dataclasses import replace
from importlib.metadata import version
import json
from pathlib import Path
import shutil

import torch

from . import semantic_otp_transfer as base
from . import semantic_qa_train as qa
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .semantic_nli_train import select_exposures

PROJECT = base.PROJECT
ARMS = ("independent", "memory")
MODEL_KIND = "semantic_qa_interaction_v1"
SOURCES = tuple(dict.fromkeys((*qa.SOURCES, "semantic_qa_interaction_train.py", "semantic_qa_interaction.py")))


def continued_batches(rows, previous, *, updates, batch_size, seed):
    """Recreate the original generator exactly, verify prefix, then continue."""
    prefix = len(previous)
    if prefix < 1:
        raise ValueError("Continuation requires the frozen original exposure prefix")
    result = []
    for batch in select_exposures(rows, updates=prefix + updates, batch_size=batch_size, seed=seed):
        step = batch["step"]
        ids = [r["id"] for r in batch["rows"]]
        if step <= prefix:
            if previous[step - 1] != {"step": step, "ids": ids}:
                raise ValueError("Original exposure prefix does not replay exactly")
        else:
            result.append({"step": step - prefix, "original_step": step, "ids": ids})
    return result


def exposure_counts(batches, rows_by_id):
    labels, unique = Counter(), set()
    source_tokens = query_tokens = padded = active_memory = padded_memory = source_padded = 0
    for batch in batches:
        rows = [rows_by_id[key] for key in batch["ids"]]
        sources = [len(r["source_input_ids"]) for r in rows]
        queries = [len(r["query_input_ids"]) for r in rows]
        source_tokens += sum(sources)
        query_tokens += sum(queries)
        padded += len(rows) * (max(sources) + max(queries))
        source_padded += len(rows) * max(sources)
        active_memory += sum(s * q for s, q in zip(sources, queries, strict=True))
        padded_memory += len(rows) * max(sources) * max(queries)
        labels.update("impossible" if r["is_impossible"] else "answerable" for r in rows)
        unique.update(batch["ids"])
    return {"source_tokens": source_tokens, "query_tokens": query_tokens, "padded_tokens": padded,
            "padded_source_tokens": source_padded,
            "source_memory_pairs_per_attention_head": active_memory, "padded_source_memory_pairs_per_attention_head": padded_memory,
            "unique_training_pairs": len(unique), "label_counts": dict(labels)}


def prepare(protocol_path):
    protocol = json.loads(protocol_path.read_text())
    destination = PROJECT / protocol["prepared_path"]
    if destination.exists() or protocol["name"] != MODEL_KIND or protocol["arms"] != list(ARMS):
        raise ValueError("Require new registered matched-continuation preparation")
    inputs = {str(protocol_path): sha256(protocol_path)}
    for spec in protocol["inputs"].values():
        inputs[str(PROJECT / spec["path"])] = spec["sha256"]
    base.verify(inputs)
    prior = json.loads((PROJECT / protocol["inputs"]["prior_manifest"]["path"]).read_text())
    base.verify(prior["input_sha256"] | prior["source_sha256"])
    inputs.update(prior["input_sha256"])
    completion_path = PROJECT / protocol["inputs"]["completion"]["path"]
    complete = json.loads(completion_path.read_text())
    if (complete.get("complete") is not True or complete.get("smoke") is not False
            or complete["artifacts"]["final.pt"] != protocol["inputs"]["checkpoint"]["sha256"]):
        raise ValueError("Require completed fixed native-QA checkpoint")
    rows = read_rows(PROJECT / protocol["inputs"]["train"]["path"])
    previous = read_rows(PROJECT / protocol["inputs"]["prior_batches"]["path"])
    if len(previous) != protocol["prior_updates"]:
        raise ValueError("Warmup exposure count differs")
    recipe = protocol["training"]
    batches = continued_batches(rows, previous, updates=recipe["updates"], batch_size=recipe["batch_size"], seed=protocol["seed"])
    manifest = exposure_counts(batches, {r["id"]: r for r in rows})
    sources = {str(Path(__file__).with_name(n)): sha256(Path(__file__).with_name(n)) for n in SOURCES}
    base.verify(inputs | sources)
    manifest.update(protocol_sha256=sha256(protocol_path), input_sha256=inputs, source_sha256=sources,
                    versions={k: version(k) for k in prior["versions"]}, bos_id=prior["bos_id"], pad_id=prior["pad_id"],
                    scheduled_pairs=recipe["updates"] * recipe["batch_size"], diagnostic_pairs=prior["diagnostic_pairs"],
                    original_step_range=[len(previous) + 1, len(previous) + len(batches)], model_calls=0)
    if manifest["versions"] != prior["versions"]:
        raise ValueError("Runtime versions differ from native QA preparation")
    destination.mkdir(parents=True)
    write_rows(destination / "batches.jsonl", batches)
    manifest["input_sha256"][str(destination / "batches.jsonl")] = sha256(destination / "batches.jsonl")
    write_json(destination / "manifest.json", manifest)
    return manifest


def decode_both(scores, rows):
    """Normal and forced-nonNULL observations reuse exactly the same forward."""
    if not bool(scores.token_mask.any(-1).all()):
        raise ValueError("Forced ranking requires a legal content endpoint")
    decoded = []
    for view in (scores, replace(scores, null=torch.full_like(scores.null, -torch.inf))):
        nulls, starts, ends, values = [t[:, 0].cpu().tolist() for t in qa.ordered_argmax(view)]
        decoded.append([qa.score_record(row, {"is_null": null, "token_start": None if null else start,
                        "token_end_inclusive": None if null else end, "score": value})
                        for row, null, start, end, value in zip(rows, nulls, starts, ends, values, strict=True)])
    for row, null in zip(decoded[1], scores.null[:, 0].cpu().tolist(), strict=True):
        row["best_nonnull_minus_null"] = row["predicted"]["score"] - null
    return decoded


def evaluate(model, rows, output, manifest, protocol):
    """Native QA scoring with the frozen rank-probe calculation, one forward."""
    output.mkdir()
    model.eval()
    normal, forced = [], []
    with torch.inference_mode(), (output / "attempts.jsonl").open("x") as trace:
        for offset in range(0, len(rows), protocol["evaluation"]["batch_size"]):
            chunk = rows[offset:offset + protocol["evaluation"]["batch_size"]]
            trace.write(json.dumps({"event": "attempt", "ids": [r["id"] for r in chunk]}) + "\n")
            trace.flush()
            try:
                inputs, _ = qa.collate(chunk, manifest["pad_id"], bos_id=manifest["bos_id"])
                actual, ranked = decode_both(model(inputs), chunk)
            except Exception as exc:
                actual = [{"id": r["id"], "group_id": r["group_id"], "is_impossible": r["is_impossible"],
                           "predicted": None, "error": f"{type(exc).__name__}: {exc}"} for r in chunk]
                ranked = [dict(r) for r in actual]
            normal.extend(actual)
            forced.extend(ranked)
            trace.write(json.dumps({"event": "complete", "rows": len(chunk), "errors": sum(bool(r["error"]) for r in actual)}) + "\n")
            trace.flush()
    ids = [r["id"] for r in rows]
    result = {"normal": qa.summarize(normal, ids), "forced_nonnull": qa.summarize(forced, ids),
              "answerable_normal_null_but_correct_rank": sum(not n.get("error") and not f.get("error") and
                  not f["is_impossible"] and n["predicted"]["is_null"] and f["char_exact"] for n, f in zip(normal, forced, strict=True)),
              "additional_forced_model_calls": 0, "weights_or_thresholds_selected": False}
    write_rows(output / "predictions.jsonl", normal)
    write_rows(output / "forced_nonnull.jsonl", forced)
    write_json(output / "metrics.json", result)
    return result


def check_initial_state(model, checkpoint):
    expected, actual = checkpoint["model_state"], model.state_dict()
    if (checkpoint.get("model_kind") != qa.MODEL_KIND or checkpoint.get("null_index") != 0
            or checkpoint.get("step") != 3000 or set(actual) != set(expected)):
        raise ValueError("Require exact same native-QA final tensor architecture")
    for key, value in expected.items():
        if value.shape != actual[key].shape or value.dtype != actual[key].dtype or not torch.isfinite(value).all():
            raise ValueError("Invalid continuation tensor: " + key)
    model.load_state_dict(expected, strict=True)
    if base.digest_state(model.state_dict()) != base.digest_state(expected):
        raise ValueError("Actual initial full tensors differ")


def check_decision_parity(actual, expected):
    """Require every original decision; floating scores are not the gate."""
    ids = [r["id"] for r in expected]
    if not ids or len(set(ids)) != len(ids) or [r["id"] for r in actual] != ids:
        raise ValueError("Independent initial prediction inventory differs")
    keys = ("is_null", "token_start", "token_end_inclusive", "char_start", "char_end", "text")
    for a, e in zip(actual, expected, strict=True):
        if a.get("error") or e.get("error") or not a.get("predicted") or not e.get("predicted"):
            raise ValueError("Independent initial parity requires scored predictions")
        if (any(a["predicted"].get(k) != e["predicted"].get(k) for k in keys)
                or any(a[k] != e[k] for k in ("is_impossible", "token_exact", "char_exact", "text_exact"))):
            raise ValueError("Independent initial decision differs: " + a["id"])
    return {"exact_decisions": len(ids), "float_scores_compared": False}


def validate_work_delta(before, after, work, *, steps, pairs, heads, memory):
    delta = {key: value - before[key] for key, value in after.items()}
    expected = {"pair_calls": steps, "source_rows": pairs, "query_rows": pairs,
                "extra_source_qkv_padded_positions": work["padded_source_tokens"] if memory else 0,
                "extra_attention_padded_pairs": heads * work["padded_source_memory_pairs_per_attention_head"] if memory else 0,
                "extra_attention_active_pairs": heads * work["source_memory_pairs_per_attention_head"] if memory else 0}
    if delta != expected:
        raise ValueError("Actual training module work differs from scheduled exposure")
    return delta


def run(protocol_path, output, smoke=False):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require unused output path and CUDA")
    from .semantic_qa_interaction import InteractionQAModel
    protocol = json.loads(protocol_path.read_text())
    prepared = PROJECT / protocol["prepared_path"]
    manifest = json.loads((prepared / "manifest.json").read_text())
    if manifest["protocol_sha256"] != sha256(protocol_path): raise ValueError("Protocol changed after source freeze")
    frozen = manifest["input_sha256"] | manifest["source_sha256"] | {str(prepared / "manifest.json"): sha256(prepared / "manifest.json")}
    base.verify(frozen)
    if any(version(k) != v for k, v in manifest["versions"].items()): raise ValueError("Prepared runtime changed")
    checkpoint = torch.load(PROJECT / protocol["inputs"]["checkpoint"]["path"], map_location="cpu", weights_only=True)
    output.mkdir(parents=True)
    (output / "sources").mkdir()
    for path in manifest["source_sha256"]: shutil.copyfile(path, output / "sources" / Path(path).name)
    shutil.copytree(PROJECT / protocol["tokenizer_path"], output / "tokenizer")
    write_json(output / "config.json", {"protocol": protocol, "preparation": manifest, "code_state": code_state(), "smoke": smoke,
               "shared_initial_state_sha256": base.digest_state(checkpoint["model_state"]), "gpu": torch.cuda.get_device_name(),
               "cpu_model_calls": 0, "runtime": {"matmul_precision": torch.get_float32_matmul_precision(),
               "cuda_matmul_tf32": torch.backends.cuda.matmul.allow_tf32, "cudnn_tf32": torch.backends.cudnn.allow_tf32}})
    rows = read_rows(PROJECT / protocol["inputs"]["train"]["path"])
    by_id = {r["id"]: r for r in rows}
    batches = read_rows(prepared / "batches.jsonl")
    dev = [] if smoke else read_rows(PROJECT / protocol["inputs"]["dev"]["path"])
    if not smoke and len(dev) != protocol["evaluation"]["dev_rows"]: raise ValueError("Frozen diagnostic size differs")
    results = {}
    for arm in ARMS:
        arm_path = output / arm
        arm_path.mkdir()
        torch.manual_seed(protocol["seed"])
        model = InteractionQAModel(checkpoint["backbone_config"], checkpoint["head_config"], mode=arm)
        check_initial_state(model, checkpoint)
        write_json(arm_path / "initialization.json", {"state_sha256": base.digest_state(model.state_dict()),
                   "parameters": sum(p.numel() for p in model.parameters()), "mode": arm})
        model.cuda()
        results[arm] = {}
        if not smoke:
            results[arm]["initial"] = evaluate(model, dev, arm_path / "before", manifest, protocol)
            if arm == "independent":
                results[arm]["initial_decision_parity"] = check_decision_parity(
                    read_rows(arm_path / "before" / "predictions.jsonl"),
                    read_rows(PROJECT / protocol["inputs"]["prior_predictions"]["path"]))
        work_before = dict(model.work_counts)
        results[arm]["training"] = qa.train(model, batches, by_id, protocol["training"], manifest,
                                             arm_path, protocol["seed"], smoke)
        work = exposure_counts(batches[:2], by_id) if smoke else manifest
        steps = 2 if smoke else protocol["training"]["updates"]
        results[arm]["training"]["actual_module_work_delta"] = validate_work_delta(
            work_before, model.work_counts, work, steps=steps, pairs=steps * protocol["training"]["batch_size"],
            heads=checkpoint["backbone_config"]["num_attention_heads"], memory=arm == "memory")
        if not smoke:
            torch.save({"model_kind": MODEL_KIND, "mode": arm, "backbone_config": checkpoint["backbone_config"],
                        "head_config": checkpoint["head_config"], "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                        "step": protocol["training"]["updates"], "cumulative_step": protocol["prior_updates"] + protocol["training"]["updates"],
                        "initial_checkpoint_sha256": protocol["inputs"]["checkpoint"]["sha256"], "protocol_sha256": sha256(protocol_path),
                        "null_index": 0, "selection": "Fixed local3000 / cumulative6000; both finals before final diagnostics"}, arm_path / "final.pt")
            results[arm]["final_sha256"] = sha256(arm_path / "final.pt")
        write_json(arm_path / "training.json", results[arm]["training"])
        write_json(output / "results.json", results)
        del model
        torch.cuda.empty_cache()
    base.verify(frozen)
    if not smoke:
        for arm in ARMS:
            path = output / arm / "final.pt"
            base.verify({str(path): results[arm]["final_sha256"]})
            final = torch.load(path, map_location="cpu", weights_only=True)
            if final["model_kind"] != MODEL_KIND or final["mode"] != arm: raise ValueError("Final checkpoint mode differs")
            model = InteractionQAModel(final["backbone_config"], final["head_config"], mode=arm)
            model.load_state_dict(final["model_state"], strict=True)
            model.cuda()
            results[arm]["final"] = evaluate(model, dev, output / arm / "after", manifest, protocol)
            write_json(output / "results.json", results)
            print(json.dumps({"arm": arm, "final": results[arm]["final"]}), flush=True)
            del model
            torch.cuda.empty_cache()
    base.verify(frozen)
    base.verify({str(output / "sources" / Path(p).name): h for p, h in manifest["source_sha256"].items()})
    errors = sum(value[phase]["normal"]["groups"]["all"]["errors"] for value in results.values() for phase in ("initial", "final") if phase in value)
    rank_errors = sum(value[phase]["forced_nonnull"]["groups"]["all"]["errors"] for value in results.values() for phase in ("initial", "final") if phase in value)
    completion = {"complete": not (errors or rank_errors), "smoke": smoke, "arms": list(results), "evaluation_errors": errors,
                  "ranking_diagnostic_errors": rank_errors,
                  "cpu_model_calls": 0, "otp_transfer_measured": False, "source_inputs_unchanged": True,
                  "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", completion)
    return completion


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/semantic_qa_interaction_v1.json"))
    parser.add_argument("--prepare", action="store_true")
    parser.add_argument("--smoke", action="store_true")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    if args.prepare:
        result = prepare(PROJECT / args.protocol)
        print(json.dumps({k: result[k] for k in ("scheduled_pairs", "source_tokens", "query_tokens", "diagnostic_pairs", "model_calls")}))
        return
    if args.output is None: parser.error("--output is required")
    output = PROJECT / args.output
    if output.exists(): parser.error("Output exists; preserve the previous attempt")
    try:
        result = run(PROJECT / args.protocol, output, args.smoke)
    except Exception as exc:
        if output.exists(): write_json(output / "failure.json", {"complete": False, "smoke": args.smoke, "error": f"{type(exc).__name__}: {exc}"})
        raise
    print(json.dumps({k: result[k] for k in ("complete", "smoke", "evaluation_errors")}))
    if not result["complete"]: raise SystemExit(1)


if __name__ == "__main__":
    main()
