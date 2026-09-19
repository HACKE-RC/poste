"""Matched CUDA-only raw/equality training on fresh counterfactual roots."""
from __future__ import annotations

import argparse
from dataclasses import asdict
import hashlib
import json
from pathlib import Path
import shutil
import time

import torch

from .experiment import read_rows, sha256, write_json, write_rows
from .relational_pretrain_model import MODEL_KIND, ScratchConfig, ScratchModel
from .relational_pretrain_train import PROJECT, _sources, _gpu_snapshot, flatten_programs, scheduled_programs, prepare_tensors, forward_loss
from .relational_pretrain_transfer_probe import evaluate_condition, summarize_oracle
from .relational_transfer_model import EqualityTransferModel, EqualityTokenizer, EQUALITY_MODEL_KIND
from .relational_transfer_train import move, paired_differences
from .relational_surface_data import refresh_counterfactual_exposure
from .relational_broadcast_model import BroadcastModel, BroadcastTokenizer, MODEL_KIND as BROADCAST_KIND

ARMS = ("raw_fresh", "equality_fresh")
EQUALITY_KEYS = {f"backbone.layers.{i}.attn.equality_scale" for i in range(6)}


def initialized_model(arm, initial, *, broadcast_control=False):
    torch.manual_seed(17)
    if arm == "broadcast_fresh" or broadcast_control:
        model = BroadcastModel(broadcast_enabled=arm == "broadcast_fresh").cuda()
    else:
        model = (ScratchModel() if arm == ARMS[0] else EqualityTransferModel(equality_enabled=True)).cuda()
    loaded = model.load_state_dict(initial, strict=arm != "equality_fresh")
    if loaded.unexpected_keys or set(loaded.missing_keys) != (EQUALITY_KEYS if arm == "equality_fresh" else set()):
        raise ValueError("Unexpected initialization keys")
    state = model.state_dict()
    if any(not torch.equal(state[k].cpu(), value) for k, value in initial.items()):
        raise ValueError("Common initialization changed")
    if any(bool(state[k].count_nonzero()) for k in loaded.missing_keys):
        raise ValueError("Equality bias must start at zero")
    return model


def run(output, protocol_path=None):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require a new output directory and CUDA; no CPU fallback")
    output.mkdir(parents=True)
    protocol_path = protocol_path or PROJECT / "experiments/relational_surface_generalization_v3.json"
    protocol = json.loads(protocol_path.read_text())
    recipe = protocol["training"]
    broadcast = protocol["name"] == "relational_broadcast_v5"
    arms = ("raw_fresh", "broadcast_fresh") if broadcast else ARMS
    if protocol["name"] not in ("relational_surface_generalization_v3", "relational_surface_duration_v4", "relational_broadcast_v5") or tuple(protocol["arms"]) != arms:
        raise ValueError("Unexpected registered protocol")
    data = PROJECT / "artifacts/relational-surface-v3-data"
    if sha256(data / "manifest.json") != protocol["data_manifest_sha256"]:
        raise ValueError("Registered data manifest changed")
    manifest = json.loads((data / "manifest.json").read_text())
    inputs = {str(data / k): v for k, v in manifest["files_sha256"].items()}
    inputs.update({str(data / "manifest.json"): sha256(data / "manifest.json"), str(protocol_path): sha256(protocol_path)})
    dev = PROJECT / "runs/relational-pretrain-v1-canary/dev.jsonl"
    inputs[str(dev)] = sha256(dev)
    if any(sha256(Path(k)) != v for k, v in inputs.items()):
        raise ValueError("Frozen data changed")
    sources = _sources()
    for name in ("relational_surface_train.py", "relational_surface_data.py", "relational_transfer_train.py",
                 "relational_transfer_data.py", "relational_transfer_model.py", "relational_pretrain_transfer_probe.py", "relational_broadcast_model.py"):
        sources[name] = sha256(Path(__file__).parent / name)
    if any(sources[k] != v for k, v in manifest["source_sha256"].items()):
        raise ValueError("Data generator sources changed")
    (output / "sources").mkdir()
    for name in sources:
        (output / "sources" / name).write_bytes((Path(__file__).parent / name).read_bytes())
    programs = read_rows(data / "train.programs.jsonl")
    roots = [programs[i:i + 2] for i in range(0, len(programs), 2)]
    if len(roots) != 512 or any(len(r) != 2 or r[0]["root_program_id"] != r[1]["root_program_id"] for r in roots):
        raise ValueError("Require512 complete counterfactual roots")
    tokenizer = (BroadcastTokenizer if broadcast else EqualityTokenizer).load(data / "tokenizer")
    schedule = scheduled_programs(512, recipe["updates_per_arm"], 4, 17)
    prepared, batches = [], []
    if "fresh_batches_path" in protocol:
        frozen = PROJECT / protocol["fresh_batches_path"]
        inputs[str(frozen)] = protocol["fresh_batches_sha256"]
        if sha256(frozen) != inputs[str(frozen)]:
            raise ValueError("Frozen exposure batches changed")
        shutil.copyfile(frozen, output / "fresh-batches.jsonl")
        with frozen.open() as stream:
            for step, line in enumerate(stream, 1):
                record = json.loads(line)
                if step > len(schedule) or record["step"] != step or record["root_indices"] != schedule[step - 1]:
                    raise ValueError("Frozen source schedule mismatch")
                prepared.append(prepare_tensors(tokenizer, record["rows"]))
                batches.append([r["id"] for r in record["rows"]])
        if len(prepared) != len(schedule):
            raise ValueError("Missing frozen exposure batches")
    else:
        with (output / "fresh-batches.jsonl").open("w") as stream:
            for step, indices in enumerate(schedule, 1):
                rows = flatten_programs(refresh_counterfactual_exposure([p for i in indices for p in roots[i]], step, 17))
                stream.write(json.dumps({"step": step, "root_indices": indices, "rows": rows}, ensure_ascii=False) + "\n")
                prepared.append(prepare_tensors(tokenizer, rows))
                batches.append([r["id"] for r in rows])
    inputs[str(output / "fresh-batches.jsonl")] = sha256(output / "fresh-batches.jsonl")
    if "initialization_path" in protocol:
        parent_initial = PROJECT / protocol["initialization_path"]
        inputs[str(parent_initial)] = protocol["initialization_sha256"]
        if sha256(parent_initial) != inputs[str(parent_initial)]:
            raise ValueError("Saved V3 initialization changed")
        if "fresh_prefix_path" in protocol:
            old_batches = PROJECT / protocol["fresh_prefix_path"]
            inputs[str(old_batches)] = protocol["fresh_prefix_sha256"]
            if sha256(old_batches) != inputs[str(old_batches)]:
                raise ValueError("Saved fresh prefix changed")
            with (output / "fresh-batches.jsonl").open("rb") as stream:
                prefix = hashlib.sha256(b"".join(next(stream) for _ in range(protocol["fresh_prefix_steps"]))).hexdigest()
            if prefix != protocol["fresh_prefix_sha256"]:
                raise ValueError("Initial1000 fresh realizations differ from V3")
        initial = torch.load(parent_initial, map_location="cpu", weights_only=True)["model_state"]
    else:
        torch.manual_seed(17)
        initial_model = ScratchModel().cuda()
        initial = {k: v.detach().cpu().clone() for k, v in initial_model.state_dict().items()}
        del initial_model
    torch.save({"model_config": asdict(ScratchConfig()), "model_state": initial}, output / "initial.pt")
    config = {"protocol_sha256": sha256(protocol_path), "input_sha256": inputs, "source_sha256": sources,
              "initial_sha256": sha256(output / "initial.pt"), "recipe": recipe, "root_schedule": schedule,
              "gpu_before": _gpu_snapshot(), "cpu_model_calls": 0, "model_config": asdict(ScratchConfig())}
    write_json(output / "config.json", config)
    # Two discarded CUDA forwards on the identical first batch, with no updates.
    parity, reference = {}, None
    for index, arm in enumerate(("raw_fresh", "raw_fresh") if broadcast else arms):
        model = initialized_model(arm, initial, broadcast_control=broadcast and index == 1).eval()
        batch, labels = (move(x) for x in prepared[0])
        with torch.inference_mode():
            features = model.encode(batch)
            heads = model.classify(features, labels["candidate_starts"], labels["candidate_ends"], labels["candidate_mask"])
            observed = {"boundary": features.boundary_logits, **heads}
            if reference is None:
                reference = {k: v.clone() for k, v in observed.items()}
            else:
                parity = {k: float((v - reference[k]).abs().max()) for k, v in observed.items()}
        del model
    write_json(output / "initial-parity.json", {"encoder_calls": 2, "max_abs": parity, "tolerance": 1e-5})
    if max(parity.values()) > 1e-5:
        raise ValueError("Zero-bias CUDA parity failed")
    del reference, features, heads, observed, batch, labels
    results = {}
    for arm in arms:
        directory = output / arm
        directory.mkdir()
        model = initialized_model(arm, initial, broadcast_control=broadcast).train()
        optimizer = torch.optim.AdamW(model.parameters(), lr=recipe["learning_rate"], betas=tuple(recipe["betas"]),
                                      eps=recipe["epsilon"], weight_decay=recipe["weight_decay"])
        tokens = byte_count = 0
        torch.cuda.reset_peak_memory_stats()
        torch.cuda.synchronize()
        started = time.perf_counter()
        with (directory / "steps.jsonl").open("w") as trace:
            for step, source in enumerate(prepared, 1):
                if time.perf_counter() - started >= recipe["wall_cap_seconds_per_arm"]:
                    raise TimeoutError(f"{arm} wall cap reached")
                batch, labels = (move(x) for x in source)
                optimizer.zero_grad(set_to_none=True)
                loss, terms = forward_loss(model, batch, labels, relational=False)
                loss.backward()
                norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
                optimizer.step()
                ntokens, nbytes = int(batch["attention_mask"].sum()), int(batch["byte_mask"].sum())
                tokens += ntokens
                byte_count += nbytes
                record = {"step": step, "view_ids": batches[step - 1], "root_indices": schedule[step - 1],
                          "source_tokens": ntokens, "source_bytes": nbytes, "gradient_norm": float(norm),
                          "losses": {k: float(v.detach()) for k, v in terms.items()}}
                trace.write(json.dumps(record, allow_nan=False) + "\n")
                trace.flush()
                if step == 1 or step % 100 == 0:
                    print(json.dumps({"arm": arm, "step": step, "loss": record["losses"]["total"]}), flush=True)
        torch.cuda.synchronize()
        elapsed = time.perf_counter() - started
        if elapsed > recipe["wall_cap_seconds_per_arm"]:
            raise TimeoutError("Training exceeded wall cap")
        torch.save({"model_kind": MODEL_KIND if arm == "raw_fresh" else BROADCAST_KIND if broadcast else EQUALITY_MODEL_KIND,
                    "model_config": asdict(model.config), "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                    "equality_enabled": arm == "equality_fresh", "broadcast_enabled": arm == "broadcast_fresh", "arm": arm, "step": step,
                    "initial_sha256": config["initial_sha256"], "protocol_sha256": config["protocol_sha256"]}, directory / "final.pt")
        results[arm] = {"steps": step, "parameters": sum(p.numel() for p in model.parameters()), "training_seconds": elapsed,
                        "source_tokens": tokens, "source_bytes": byte_count, "final_sha256": sha256(directory / "final.pt"),
                        "steps_sha256": sha256(directory / "steps.jsonl"), "peak_allocated_bytes": torch.cuda.max_memory_allocated(),
                        "equality_scales": {k: v.tolist() for k, v in model.state_dict().items() if k in EQUALITY_KEYS}, "evaluation": {}}
        write_json(directory / "training.json", results[arm])
        del model, optimizer
    evaluation = {name: read_rows(data / (name + ".jsonl")) for name in ("train", "held-composition", "held-wording")}
    evaluation["v1-dev"] = read_rows(dev)
    if sum(map(len, evaluation.values())) != 3136:
        raise ValueError("Expected3136 source views per arm")
    pairs = {}
    for arm in arms:
        model = initialized_model(arm, initial, broadcast_control=broadcast).eval()
        model.load_state_dict(torch.load(output / arm / "final.pt", weights_only=True, map_location="cpu")["model_state"])
        for name, rows in evaluation.items():
            actual, oracle, calls = evaluate_condition(model, tokenizer, rows)
            write_json(output / arm / (name + ".actions.json"), actual)
            write_rows(output / arm / (name + ".oracle.jsonl"), oracle)
            actual["summary"]["actionable_views"] = sum(bool(r["expected_intervals"]) for r in actual["records"])
            actual["summary"]["actionable_exact"] = sum(bool(r["expected_intervals"]) and r["exact_action"] for r in actual["records"])
            actual["summary"]["no_action_false_accept_views"] = sum(not r["expected_intervals"] and bool(r["accepted_intervals"]) for r in actual["records"])
            results[arm]["evaluation"][name] = {"actual": actual["summary"], "oracle": summarize_oracle(oracle), "encoder_batches": calls}
            print(json.dumps({"arm": arm, "split": name, "actions": actual["summary"]["exact_actions"], "errors": actual["summary"]["errors"]}), flush=True)
        del model
    for name in evaluation:
        pairs[name] = paired_differences(*(json.loads((output / arm / (name + ".actions.json")).read_text())["records"] for arm in arms))
    errors = sum(v["actual"]["errors"] + v["oracle"]["errors"] for r in results.values() for v in r["evaluation"].values())
    differences = {name: results[arms[1]]["evaluation"][name]["actual"]["exact_actions"] - results[arms[0]]["evaluation"][name]["actual"]["exact_actions"] for name in evaluation}
    conditional = {name: {key: results[arms[1]]["evaluation"][name]["actual"][key] - results[arms[0]]["evaluation"][name]["actual"][key]
                   for key in ("actionable_exact", "no_action_false_accept_views")} for name in ("held-composition", "held-wording")}
    if any(sha256(Path(k)) != v for k, v in inputs.items()) or any(sha256(Path(__file__).parent / k) != v or sha256(output / "sources" / k) != v for k, v in sources.items()):
        raise ValueError("Bound source/input changed")
    complete = {"complete": True, "results": results, "paired": pairs, "source_inputs_unchanged": True,
                "protocol_sha256": config["protocol_sha256"], "gpu_after": _gpu_snapshot(), "expected_source_views": 6272,
                "gate": {"errors": errors, "equality_minus_raw": differences, "conditional_differences": conditional,
                         "passed": errors == 0 and differences["train"] >= 0 and all(differences[name] > 0 and v["actionable_exact"] > 0 and v["no_action_false_accept_views"] <= 0 for name, v in conditional.items())}}
    if broadcast:
        complete["gate"]["broadcast_minus_raw"] = complete["gate"].pop("equality_minus_raw")
        complete["gate"]["action_gate_passed"] = complete["gate"]["passed"]
        complete["gate"].update(passed=None, swap_gate="pending saved-output postprocessing")
    write_json(output / "completion.json", complete)
    return complete


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--protocol", type=Path)
    args = parser.parse_args()
    output = args.output if args.output.is_absolute() else PROJECT / args.output
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    try:
        protocol_path = args.protocol if args.protocol is None or args.protocol.is_absolute() else PROJECT / args.protocol
        result = run(output, protocol_path)
    except Exception as error:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error)})
        raise
    print(json.dumps({"complete": True, "gate": result["gate"]}), flush=True)


if __name__ == "__main__":
    main()
