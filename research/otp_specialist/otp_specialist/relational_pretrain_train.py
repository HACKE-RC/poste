"""Matched scratch output-only versus relational pretraining fit canary."""

from __future__ import annotations

import argparse
from dataclasses import asdict
import hashlib
import json
import math
from pathlib import Path
import random
import subprocess
import time

import torch
from torch.nn import functional as F

from .decoding import build_boundary_targets
from .experiment import sha256, write_json, write_rows
from .schema import PURPOSES, STATUSES


PROJECT = Path(__file__).resolve().parents[1]
ARMS = ("output_only", "relational")


def flatten_programs(programs):
    """Keep both views adjacent, with candidate columns aligned by occurrence key."""
    rows = []
    seen = set()
    for program in programs:
        views = {v["view"]: v for v in program["views"]}
        if set(views) != {"original", "renamed"} or len(program["views"]) != 2:
            raise ValueError("Every program requires exactly original and renamed views")
        pair = []
        for name in ("original", "renamed"):
            view = views[name]
            if view["id"] in seen:
                raise ValueError("Duplicate view ID")
            seen.add(view["id"])
            spans = sorted(view["candidates"], key=lambda x: x["key"])
            if len({s["key"] for s in spans}) != len(spans):
                raise ValueError("Duplicate occurrence key")
            for span in spans:
                if view["text"][span["start"]:span["end"]] != span["text"]:
                    raise ValueError("Candidate is not source exact")
                if span["eligible"] != (span["purpose"] in PURPOSES[:3] and span["status"] == "current"):
                    raise ValueError("Eligibility does not match purpose/status")
            pair.append({**view, "spans": spans, "family": program["family"],
                         "split": program["split"], "program_id": program["id"]})
        semantic = lambda v: [(s["key"], s["request_key"], s["purpose"], s["status"], s["eligible"])
                              for s in v["spans"]]
        if semantic(pair[0]) != semantic(pair[1]):
            raise ValueError("Renaming changed occurrence identities or gold decisions")
        rows.extend(pair)
    return rows


def scheduled_programs(count, steps=400, programs_per_step=8, seed=17):
    if count < programs_per_step or count % programs_per_step:
        raise ValueError("Canary program count must divide into complete matched batches")
    rng = random.Random(seed)
    schedule = []
    while len(schedule) < steps:
        order = list(range(count))
        rng.shuffle(order)
        schedule.extend(order[i:i + programs_per_step] for i in range(0, count, programs_per_step))
    return schedule[:steps]


def _intervals(rows, metadata, field):
    width = max(1, max(len(row[field]) for row in rows))
    start = torch.zeros((len(rows), width), dtype=torch.long)
    end = torch.ones_like(start)
    mask = torch.zeros_like(start, dtype=torch.bool)
    for i, (row, source) in enumerate(zip(rows, metadata, strict=True)):
        for j, span in enumerate(row[field]):
            if source.text[span["start"]:span["end"]] != span["text"]:
                raise ValueError("Auxiliary interval is not source exact")
            start[i, j], end[i, j] = source.byte_span(span["start"], span["end"])
            mask[i, j] = True
    return start, end, mask


def prepare_tensors(tokenizer, rows, device="cpu"):
    batch = tokenizer.encode_batch([r["text"] for r in rows])
    lengths = batch["attention_mask"].sum(1)
    if bool((lengths >= 256).any()):
        raise ValueError("Canary full source must have fewer than256 tokens; never truncate")
    targets = {"boundary": build_boundary_targets(batch["metadata"], [r["spans"] for r in rows])}
    for field, prefix in (("spans", "candidate"), ("issuances", "issuance"), ("events", "event")):
        starts, ends, mask = _intervals(rows, batch["metadata"], field)
        targets.update({prefix + "_starts": starts, prefix + "_ends": ends, prefix + "_mask": mask})
    targets["purpose"] = torch.full_like(targets["candidate_starts"], -100)
    targets["status"] = torch.full_like(targets["candidate_starts"], -100)
    rmax, emax = targets["issuance_mask"].shape[1], targets["event_mask"].shape[1]
    links = torch.zeros((len(rows), emax, rmax + 1))
    link_mask = torch.zeros_like(links, dtype=torch.bool)
    for i, row in enumerate(rows):
        for j, span in enumerate(row["spans"]):
            targets["purpose"][i, j] = PURPOSES.index(span["purpose"])
            targets["status"][i, j] = STATUSES.index(span["status"])
        r, e = len(row["issuances"]), len(row["events"])
        matrix = torch.tensor(row["target_matrix"], dtype=torch.float32)
        if e:
            if matrix.shape != (e, r + 1) or not bool(((matrix == 0) | (matrix == 1)).all()):
                raise ValueError("Invalid source relation target matrix")
            links[i, :e, :r] = matrix[:, :r]
            links[i, :e, -1] = matrix[:, -1]
            link_mask[i, :e, :r] = True
            link_mask[i, :e, -1] = True
        elif matrix.numel():
            raise ValueError("No-event source has nonempty link labels")
    targets.update(link_targets=links, link_mask=link_mask)
    return ({k: v.to(device) if isinstance(v, torch.Tensor) else v for k, v in batch.items()},
            {k: v.to(device) for k, v in targets.items()})


def select_batch(batch, targets, programs):
    indices = [2 * i + view for i in programs for view in (0, 1)]
    device = batch["input_ids"].device
    selected = torch.tensor(indices, device=device)
    result = {k: v.index_select(0, selected) if isinstance(v, torch.Tensor)
              else [v[i] for i in indices] for k, v in batch.items()}
    return result, {k: v.index_select(0, selected) for k, v in targets.items()}, indices


def document_mean(values, mask):
    masked = torch.where(mask, values, torch.zeros_like(values))
    return (masked.flatten(1).sum(1) / mask.flatten(1).sum(1).clamp_min(1)).mean()


def categorical_renaming_js(logits, mask):
    if logits.shape[0] % 2 or not torch.equal(mask[0::2], mask[1::2]):
        raise ValueError("Renaming consistency requires adjacent aligned view pairs")
    a, b = F.log_softmax(logits[0::2].float(), -1), F.log_softmax(logits[1::2].float(), -1)
    midpoint = torch.logaddexp(a, b) - math.log(2)
    js = .5 * ((a.exp() * (a - midpoint)).sum(-1) + (b.exp() * (b - midpoint)).sum(-1))
    return document_mean(js, mask[0::2])


def losses(boundary_logits, heads, targets, link_logits=None):
    boundary_valid = targets["boundary"] != -100
    boundary = document_mean(F.cross_entropy(boundary_logits.float().transpose(1, 2),
                             targets["boundary"], ignore_index=-100, reduction="none"), boundary_valid)
    terms = {"boundary_ce": boundary}
    for name in ("purpose", "status"):
        logits = heads[name + "_logits"].float()
        element = F.cross_entropy(logits.transpose(1, 2), targets[name], ignore_index=-100, reduction="none")
        terms[name + "_ce"] = document_mean(element, targets["candidate_mask"])
    total = sum(terms.values())
    terms["link_bce"] = total * 0
    terms["renaming_js"] = total * 0
    if link_logits is not None:
        terms["link_bce"] = document_mean(F.binary_cross_entropy_with_logits(
            link_logits.float(), targets["link_targets"], reduction="none"), targets["link_mask"])
        terms["renaming_js"] = .5 * sum(categorical_renaming_js(heads[name + "_logits"],
                          targets["candidate_mask"]) for name in ("purpose", "status"))
        total = total + terms["link_bce"] + .1 * terms["renaming_js"]
    return total, {**terms, "total": total}


def forward_loss(model, batch, targets, relational):
    features = model.encode(batch)
    heads = model.classify(features, targets["candidate_starts"], targets["candidate_ends"],
                           targets["candidate_mask"])
    link_logits = None
    if relational:
        relation = model.relations(features, batch, targets["issuance_starts"],
                    targets["issuance_ends"], targets["issuance_mask"], targets["event_starts"],
                    targets["event_ends"], targets["event_mask"])
        if not torch.equal(relation["link_mask"], targets["link_mask"]):
            raise ValueError("Model relation mask differs from real-target mask")
        link_logits = relation["link_logits"]
    return losses(features.boundary_logits, heads, targets, link_logits)


@torch.no_grad()
def gold_diagnostics(model, batch, targets, rows, programs_per_batch=8):
    """Oracle source intervals are used only in this named training-fit diagnostic."""
    model.eval()
    counts = {"views": 0, "candidates": 0, "purpose_correct": 0, "status_correct": 0,
              "link_entries": 0, "link_correct": 0, "positive_links": 0,
              "positive_links_recalled": 0, "events": 0, "exact_event_targets": 0}
    records = []
    for offset in range(0, len(rows) // 2, programs_per_batch):
        programs = list(range(offset, min(len(rows) // 2, offset + programs_per_batch)))
        inputs, labels, indices = select_batch(batch, targets, programs)
        features = model.encode(inputs)
        heads = model.classify(features, labels["candidate_starts"], labels["candidate_ends"], labels["candidate_mask"])
        relation = model.relations(features, inputs, labels["issuance_starts"], labels["issuance_ends"],
                    labels["issuance_mask"], labels["event_starts"], labels["event_ends"], labels["event_mask"])
        if not torch.equal(relation["link_mask"], labels["link_mask"]):
            raise ValueError("Oracle relation masks differ")
        predicted_link = relation["link_logits"] >= 0
        gold_link = labels["link_targets"].bool()
        for i, index in enumerate(indices):
            mask, lm = labels["candidate_mask"][i], labels["link_mask"][i]
            event_mask = labels["event_mask"][i]
            p = heads["purpose_logits"][i].argmax(-1)
            s = heads["status_logits"][i].argmax(-1)
            entry = {"id": rows[index]["id"], "candidates": int(mask.sum()),
                     "purpose_correct": int(((p == labels["purpose"][i]) & mask).sum()),
                     "status_correct": int(((s == labels["status"][i]) & mask).sum()),
                     "link_entries": int(lm.sum()),
                     "link_correct": int(((predicted_link[i] == gold_link[i]) & lm).sum()),
                     "positive_links": int((gold_link[i] & lm).sum()),
                     "positive_links_recalled": int((predicted_link[i] & gold_link[i] & lm).sum()),
                     "events": int(event_mask.sum()),
                     "exact_event_targets": int((((predicted_link[i] == gold_link[i]) | ~lm).all(-1) & event_mask).sum())}
            counts["views"] += 1
            for key in entry.keys() - {"id"}:
                counts[key] += entry[key]
            records.append(entry)
    for name in ("purpose", "status"):
        counts[name + "_accuracy"] = counts[name + "_correct"] / max(1, counts["candidates"])
    return {"scope": "Gold occurrence and relation endpoints; never operational model input",
            "summary": counts, "records": records}


def _hash_json(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True, separators=(",", ":"),
                                    ensure_ascii=False).encode()).hexdigest()


def _gpu_snapshot():
    try:
        result = subprocess.run(["nvidia-smi", "--query-gpu=name,memory.total,memory.used,utilization.gpu",
                                 "--format=csv,noheader,nounits"], text=True, capture_output=True, timeout=5)
        return {"returncode": result.returncode, "gpu": result.stdout.strip()}
    except (OSError, subprocess.TimeoutExpired) as error:
        return {"unavailable": type(error).__name__}


def _sources():
    names = ("relational_pretrain_train.py", "relational_pretrain_data.py", "relational_pretrain_model.py",
             "relational_pretrain_eval.py", "model.py", "tokenization.py", "inference.py",
             "decoding.py", "experiment.py", "schema.py", "tags.py", "pretrained.py", "source_alignment.py")
    return {name: sha256(Path(__file__).parent / name) for name in names}


def run(output, protocol_path, device="cuda", preflight_only=False):
    from .relational_pretrain_data import generate_programs, summarize_programs
    from .relational_pretrain_model import MODEL_KIND, ScratchConfig, ScratchModel, ScratchTokenizer
    from .relational_pretrain_eval import evaluate_views

    if output.exists():
        raise ValueError("Use a new output directory; prior attempts are immutable")
    output.mkdir(parents=True)
    protocol = json.loads(protocol_path.read_text())
    protocol_hash = sha256(protocol_path)
    if protocol["name"] != "relational_pretrain_canary_v1":
        raise ValueError("Unexpected experiment protocol")
    source_hashes = _sources()
    for name in source_hashes:
        (output / "sources").mkdir(exist_ok=True)
        (output / "sources" / name).write_bytes((Path(__file__).parent / name).read_bytes())
    seed = protocol["seed"]
    recipe = protocol["training"]
    train_programs = generate_programs(64, seed=seed, split="train")
    dev_programs = generate_programs(32, seed=seed, split="dev")
    train_rows, dev_rows = flatten_programs(train_programs), flatten_programs(dev_programs)
    if {r["family"] for r in train_rows} & {r["family"] for r in dev_rows}:
        raise ValueError("Training and exploratory families overlap")
    for split, programs, rows in (("train", train_programs, train_rows), ("dev", dev_programs, dev_rows)):
        write_rows(output / (split + ".programs.jsonl"), programs)
        write_rows(output / (split + ".jsonl"), rows)
    tokenizer = ScratchTokenizer.train((r["text"] for r in train_rows), vocab_size=8192)
    tokenizer.save(output / "tokenizer")
    train_batch, train_targets = prepare_tensors(tokenizer, train_rows)
    dev_batch, dev_targets = prepare_tensors(tokenizer, dev_rows)
    schedule = scheduled_programs(64, recipe["updates_per_arm"], recipe["programs_per_batch"], seed)
    write_rows(output / "schedule.jsonl", [{"step": i + 1, "program_indices": ids}
                                           for i, ids in enumerate(schedule)])
    artifacts = {str(p.relative_to(output)): sha256(p) for p in output.rglob("*")
                 if p.is_file() and "sources" not in p.relative_to(output).parts}
    config = {"protocol_sha256": protocol_hash, "source_sha256": source_hashes,
              "data_and_tokenizer_sha256": artifacts, "recipe": recipe,
              "schedule_sha256": _hash_json(schedule), "seed": seed, "device": device,
              "torch_version": str(torch.__version__), "gpu_before": _gpu_snapshot(),
              "contention": "Independent GPU work may overlap; elapsed time is not an isolated throughput benchmark",
              "train_programs": 64, "train_views": 128, "dev_programs": 32, "dev_views": 64,
              "max_train_tokens": int(train_batch["attention_mask"].sum(1).max()),
              "max_dev_tokens": int(dev_batch["attention_mask"].sum(1).max()),
              "tokenizer_fitted_on": "Training views only", "preflight_only": preflight_only,
              "data_summary": {"train": summarize_programs(train_programs), "dev": summarize_programs(dev_programs)},
              "checkpoint_contract": {"model_kind": MODEL_KIND,
                    "tokenizer_files": {k: v for k, v in artifacts.items() if k.startswith("tokenizer/")}}}
    write_json(output / "config.json", config)
    if preflight_only:
        return {"complete": True, "preflight_only": True, "model_calls": 0, **config}
    if device.startswith("cuda") and not torch.cuda.is_available():
        raise RuntimeError("CUDA unavailable; choose CPU explicitly without altering another process")
    torch.manual_seed(seed)
    model_config = ScratchConfig()
    initial_model = ScratchModel(model_config)
    initial_state = {k: v.detach().cpu().clone() for k, v in initial_model.state_dict().items()}
    torch.save({"model_state": initial_state, "model_config": asdict(model_config)}, output / "initial.pt")
    config.update(model_config=asdict(model_config), parameters=sum(p.numel() for p in initial_model.parameters()),
                  initial_sha256=sha256(output / "initial.pt"))
    write_json(output / "config.json", config)
    del initial_model
    train_batch = {k: v.to(device) if isinstance(v, torch.Tensor) else v for k, v in train_batch.items()}
    train_targets = {k: v.to(device) for k, v in train_targets.items()}
    results = {}
    for arm in ARMS:
        directory = output / arm
        directory.mkdir()
        torch.manual_seed(seed)
        model = ScratchModel(model_config).to(device)
        model.load_state_dict(initial_state, strict=True)
        if not all(p.requires_grad for p in model.parameters()):
            raise ValueError("All scratch parameters must remain trainable")
        model.train()
        optimizer = torch.optim.AdamW(model.parameters(), lr=recipe["learning_rate"],
                    betas=tuple(recipe["betas"]), eps=recipe["epsilon"], weight_decay=recipe["weight_decay"])
        if device.startswith("cuda"):
            torch.cuda.reset_peak_memory_stats()
            torch.cuda.synchronize()
        started = time.perf_counter()
        tokens_seen = 0
        first_gradients = None
        with (directory / "steps.jsonl").open("w") as trace:
            for step, programs in enumerate(schedule, 1):
                if time.perf_counter() - started >= recipe["wall_cap_seconds_per_arm"]:
                    raise TimeoutError(f"{arm} reached its wall budget before update{step}")
                batch, labels, indices = select_batch(train_batch, train_targets, programs)
                optimizer.zero_grad(set_to_none=True)
                total, terms = forward_loss(model, batch, labels, arm == "relational")
                total.backward()
                if step == 1:
                    first_gradients = {name: float(p.grad.norm()) if p.grad is not None else None
                                       for name, p in model.named_parameters()}
                norm = torch.nn.utils.clip_grad_norm_(model.parameters(), recipe["gradient_clip_norm"], error_if_nonfinite=True)
                optimizer.step()
                count = int(batch["attention_mask"].sum())
                tokens_seen += count
                record = {"step": step, "view_ids": [train_rows[i]["id"] for i in indices],
                          "source_tokens": count, "losses": {k: float(v.detach()) for k, v in terms.items()},
                          "gradient_norm_before_clip": float(norm)}
                trace.write(json.dumps(record, allow_nan=False) + "\n")
                trace.flush()
                if step == 1 or step % 50 == 0:
                    print(json.dumps({"arm": arm, "step": step, "loss": record["losses"]["total"]}), flush=True)
        if device.startswith("cuda"):
            torch.cuda.synchronize()
        elapsed = time.perf_counter() - started
        if elapsed > recipe["wall_cap_seconds_per_arm"]:
            raise TimeoutError(f"{arm} finished beyond its wall budget; no qualifying final")
        checkpoint = {**config["checkpoint_contract"],
                      "model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                      "model_config": asdict(model_config), "arm": arm, "step": len(schedule),
                      "protocol_sha256": protocol_hash}
        torch.save(checkpoint, directory / "final.pt")
        results[arm] = {"updates": len(schedule), "training_seconds": elapsed, "source_tokens": tokens_seen,
                        "source_tokens_per_second": tokens_seen / elapsed,
                        "peak_allocated_bytes": torch.cuda.max_memory_allocated() if device.startswith("cuda") else None,
                        "first_gradient_norms": first_gradients, "final_sha256": sha256(directory / "final.pt"),
                        "steps_sha256": sha256(directory / "steps.jsonl")}
        write_json(directory / "training.json", results[arm])
        del model, optimizer
    # Both finals are fixed before any train/dev action score is inspected.
    for arm in ARMS:
        checkpoint = torch.load(output / arm / "final.pt", map_location="cpu", weights_only=True)
        model = ScratchModel(model_config).to(device)
        model.load_state_dict(checkpoint["model_state"], strict=True)
        results[arm]["evaluation"] = {}
        for split, rows, batch, targets in (("train", train_rows, train_batch, train_targets),
                                            ("dev", dev_rows, dev_batch, dev_targets)):
            batch = {k: v.to(device) if isinstance(v, torch.Tensor) else v for k, v in batch.items()}
            targets = {k: v.to(device) for k, v in targets.items()}
            actual = evaluate_views(model, tokenizer, rows, device, batch_size=16, threshold=.5)
            oracle = gold_diagnostics(model, batch, targets, rows)
            write_json(output / arm / (split + ".actions.json"), actual)
            write_json(output / arm / (split + ".oracle.json"), oracle)
            results[arm]["evaluation"][split] = {"actual": actual["summary"], "oracle": oracle["summary"]}
        actual = results[arm]["evaluation"]["train"]["actual"]
        oracle = results[arm]["evaluation"]["train"]["oracle"]
        results[arm]["trainability_passed"] = (actual["both_view_exact_action_programs"] >= 61 and
                    oracle["purpose_accuracy"] >= .98 and oracle["status_accuracy"] >= .98 and actual["errors"] == 0)
        del model
    if _sources() != source_hashes or sha256(protocol_path) != protocol_hash:
        raise ValueError("Run source or protocol changed")
    for name, digest in source_hashes.items():
        if sha256(output / "sources" / name) != digest:
            raise ValueError("Saved run source snapshot changed")
    for name, digest in artifacts.items():
        if sha256(output / name) != digest:
            raise ValueError("Frozen training data or tokenizer changed")
    completion = {"complete": True, "results": results, "protocol_sha256": protocol_hash,
                  "source_inputs_unchanged": True, "gpu_after": _gpu_snapshot(),
                  "scope": "Scratch trainability canary; held-out32programs exploratory, no selection or adaptation"}
    write_json(output / "completion.json", completion)
    return completion


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--protocol", type=Path, default=PROJECT / "experiments/relational_pretrain_canary_v1.json")
    parser.add_argument("--device", choices=("cpu", "cuda"), default="cuda")
    parser.add_argument("--preflight-only", action="store_true")
    args = parser.parse_args()
    output = args.output if args.output.is_absolute() else PROJECT / args.output
    protocol = args.protocol if args.protocol.is_absolute() else PROJECT / args.protocol
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    try:
        result = run(output, protocol, args.device, args.preflight_only)
    except Exception as error:
        if output.exists() and not (output / "completion.json").exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__,
                        "message": str(error), "preserved_completed_checkpoints":
                        [str(p.relative_to(output)) for p in output.glob("*/final.pt")]})
        raise
    print(json.dumps({"complete": result["complete"], "output": str(output),
          "trainability": {arm: r["trainability_passed"] for arm, r in result.get("results", {}).items()}}), flush=True)


if __name__ == "__main__":
    main()
