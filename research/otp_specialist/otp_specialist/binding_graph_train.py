"""Bounded cached-feature binding-head pilot; never loads or updates an encoder."""

from __future__ import annotations

import argparse
from collections import Counter
from copy import deepcopy
from dataclasses import asdict
import hashlib
import json
from pathlib import Path
import time
import torch
from torch.nn import functional as F

from .binding_graph_data import PARENT_SHA, STRATA, digest_json
from .binding_graph_model import BindingGraphModel, prepare_gold_batch
from .experiment import sha256
from .schema import PURPOSES, STATUSES


ROOT = Path(__file__).resolve().parents[1]
CELLS = ("control", "binding")
PROTOCOL_SHA = "3fb61c4f5dbe05a775d0461cf62aa77343f23b46ae00e08be4857a369aeb9146"
RECIPE = {"steps": 200, "seed": 17, "documents_per_update": 80,
          "optimizer": "AdamW", "branch_lr": 0.003, "correction_lr": 0.05,
          "betas": [0.9, 0.999], "eps": 1e-8, "weight_decay": 0.0,
          "dropout": 0.0, "status_ce_weight": 0.25,
          "auxiliary_weights": {"anchor_ce": 1.0, "issuance_ce": 1.0,
                                "event_ce": 1.0, "link_bce": 1.0}}


def macro_anchor_ce(logits, targets):
    """Equal mass for each present BIO class; ignored positions contribute zero."""
    valid = targets != -100
    if not bool(valid.any()):
        raise ValueError("No source token targets")
    losses = F.cross_entropy(logits, targets, ignore_index=-100, reduction="none")
    return torch.stack([losses[targets == label].mean()
                        for label in targets[valid].unique()]).mean()


def forward_record(model, record, *, stream="gold_candidates", gold_anchors=False,
                   intervention="none"):
    """Keep auxiliary gold and actual source-proposal inputs explicitly separate."""
    if stream not in {"gold_candidates", "proposals"}:
        raise ValueError("Unknown candidate stream")
    candidates = record[stream]
    device = next(model.parameters()).device
    bounds = torch.tensor([[s["start"], s["end"]] for s in candidates],
                          dtype=torch.long, device=device).reshape(-1, 2)
    purpose = torch.tensor([s["purpose_logits"] for s in candidates],
                           dtype=torch.float32, device=device).reshape(-1, 7)
    status = torch.tensor([s["status_logits"] for s in candidates],
                          dtype=torch.float32, device=device).reshape(-1, 4)
    return model(record["memory_features"].to(device), record["token_bounds"].to(device),
                 record["token_mask"].to(device), record["text"], bounds, purpose, status,
                 nodes=record["nodes"] if gold_anchors else None,
                 intervention=intervention)


def document_losses(model, record):
    """One mean per labelled task within a document; no proposal-negative labels."""
    output = forward_record(model, record, gold_anchors=True)
    device = output["anchor_logits"].device
    issuances = sorted((n for n in record["nodes"] if n["kind"] == "issuance"),
                       key=lambda n: (n["start"], n["end"]))
    events = sorted((n for n in record["nodes"] if n["kind"] == "event"),
                    key=lambda n: (n["start"], n["end"]))
    if (output["explicit_issuance_count"] != len(issuances)
            or len(output["issuance_nodes"]) != len(issuances)
            or len(output["event_nodes"]) != len(events)):
        raise ValueError("Gold graph unexpectedly created implicit or missing nodes")
    identity = lambda n: (n["start"], n["end"], n["kind"])
    if ([identity(n) for n in output["issuance_nodes"]] != [identity(n) for n in issuances]
            or [identity(n) for n in output["event_nodes"]] != [identity(n) for n in events]):
        raise ValueError("Gold auxiliary node ordering changed")
    targets = torch.as_tensor(record["event_targets"], dtype=torch.float32, device=device)
    if targets.shape != output["link_logits"].shape:
        raise ValueError("Complete event-link labels must match explicit nodes plus NONE")
    if not bool(((targets == 0) | (targets == 1)).all()):
        raise ValueError("Event links require binary complete labels")
    bio = record["bio_targets"].to(device)
    if not bool((bio != -100).any()):
        raise ValueError("No source token targets")
    gold = record["gold_candidates"]
    if not gold or not issuances or not events:
        raise ValueError("The bounded pilot requires nonempty candidate and typed-node labels")
    purpose_target = torch.tensor([PURPOSES.index(s["purpose"]) for s in gold], device=device)
    status_target = torch.tensor([STATUSES.index(s["status"]) for s in gold], device=device)
    issuance_target = torch.tensor([PURPOSES.index(n["purpose"]) for n in issuances], device=device)
    event_target = torch.tensor([STATUSES.index(n["status"]) for n in events], device=device)
    losses = {
        "purpose_ce": F.cross_entropy(output["purpose_logits"], purpose_target),
        "status_ce": F.cross_entropy(output["status_logits"], status_target),
        "anchor_ce": macro_anchor_ce(output["anchor_logits"], bio),
        "issuance_ce": F.cross_entropy(output["issuance_logits"], issuance_target),
        "event_ce": F.cross_entropy(output["event_logits"], event_target),
        "link_bce": F.binary_cross_entropy_with_logits(output["link_logits"], targets),
    }
    return losses, output


def total_loss(losses):
    value = losses["purpose_ce"] + 0.25 * losses["status_ce"]
    for name in RECIPE["auxiliary_weights"]:
        value = value + losses[name]
    return value


def make_optimizer(model):
    corrections, branch = [], []
    for name, parameter in model.named_parameters():
        if parameter.requires_grad:
            (corrections if name.startswith(("purpose_delta.", "status_delta."))
             else branch).append(parameter)
    groups = [{"params": branch, "lr": RECIPE["branch_lr"]}]
    if corrections:
        groups.append({"params": corrections, "lr": RECIPE["correction_lr"]})
    return torch.optim.AdamW(groups, betas=tuple(RECIPE["betas"]),
                             eps=RECIPE["eps"], weight_decay=RECIPE["weight_decay"])


def prepare_training_batch(records, device):
    documents = []
    for record in records:
        gold = record["gold_candidates"]
        documents.append({"memory_features": record["memory_features"],
            "token_bounds": record["token_bounds"], "token_mask": record["token_mask"],
            "text": record["text"], "nodes": record["nodes"],
            "candidate_bounds": torch.tensor([[s["start"], s["end"]] for s in gold], dtype=torch.long),
            "original_purpose_logits": torch.tensor([s["purpose_logits"] for s in gold]),
            "original_status_logits": torch.tensor([s["status_logits"] for s in gold])})
    batch = prepare_gold_batch(documents)
    b, n = batch["token_mask"].shape
    r, e, c = (batch[name].shape[1] for name in ["issuance_mask", "event_mask", "candidate_mask"])
    targets = {name: torch.full((b, width), -100, dtype=torch.long) for name, width in
               [("bio", n), ("purpose", c), ("status", c), ("issuance", r), ("event", e)]}
    targets["links"] = torch.zeros((b, e, r + 1))
    for i, record in enumerate(records):
        gold = record["gold_candidates"]
        issues = sorted((x for x in record["nodes"] if x["kind"] == "issuance"), key=lambda x: (x["start"], x["end"]))
        events = sorted((x for x in record["nodes"] if x["kind"] == "event"), key=lambda x: (x["start"], x["end"]))
        if len(batch["issuance_nodes"][i]) != len(issues):
            raise ValueError("Gold source unexpectedly needs an implicit issuance")
        targets["bio"][i, :len(record["bio_targets"])] = record["bio_targets"]
        for name, source, labels, field in [("purpose", gold, PURPOSES, "purpose"),
                ("status", gold, STATUSES, "status"), ("issuance", issues, PURPOSES, "purpose"),
                ("event", events, STATUSES, "status")]:
            targets[name][i, :len(source)] = torch.tensor([labels.index(s[field]) for s in source])
        links = torch.as_tensor(record["event_targets"], dtype=torch.float32)
        if links.shape != (len(events), len(issues) + 1) or not bool(((links == 0) | (links == 1)).all()):
            raise ValueError("Complete event link target shape/value mismatch")
        targets["links"][i, :len(events), :len(issues)] = links[:, :-1]
        targets["links"][i, :len(events), -1] = links[:, -1]
    targets["link_mask"] = batch["event_mask"][:, :, None] & torch.cat(
        (batch["issuance_mask"], torch.ones((b, 1), dtype=torch.bool)), dim=1)[:, None, :]
    return ({key: value.to(device) if isinstance(value, torch.Tensor) else value for key, value in batch.items()},
            {key: value.to(device) for key, value in targets.items()})


def batch_losses(model, batch, targets):
    output = model.forward_gold_batch(batch)
    losses = {}
    for name, key in [("purpose", "purpose_logits"), ("status", "status_logits"),
                      ("issuance", "issuance_logits"), ("event", "event_logits")]:
        y, x = targets[name], output[key]
        per_target = F.cross_entropy(x.flatten(0, 1), y.flatten(), ignore_index=-100,
                                     reduction="none").reshape_as(y)
        losses[name + "_ce"] = (per_target.sum(1) / (y != -100).sum(1).clamp_min(1)).mean()
    y = targets["bio"]
    anchor = F.cross_entropy(output["anchor_logits"].flatten(0, 1), y.flatten(),
                             ignore_index=-100, reduction="none").reshape_as(y)
    counts = torch.stack([(y == k).sum(1) for k in range(5)], dim=1)
    class_means = torch.stack([(anchor * (y == k)).sum(1) for k in range(5)], dim=1) / counts.clamp_min(1)
    losses["anchor_ce"] = (class_means.sum(1) / (counts > 0).sum(1).clamp_min(1)).mean()
    link = F.binary_cross_entropy_with_logits(output["link_logits"], targets["links"], reduction="none")
    mask = targets["link_mask"]
    losses["link_bce"] = ((link * mask).sum((1, 2)) / mask.sum((1, 2)).clamp_min(1)).mean()
    return losses, output


def train_updates(model, batch, targets, records, steps, trace_handle=None):
    """One full cached batch and document-mean backward per update."""
    optimizer = make_optimizer(model)
    model.train()
    traces = []
    order_sha = digest_json([row["id"] for row in records])
    for step in range(steps):
        optimizer.zero_grad(set_to_none=True)
        losses, _ = batch_losses(model, batch, targets)
        loss = total_loss(losses)
        if not bool(torch.isfinite(loss)):
            raise ValueError("Nonfinite binding loss")
        loss.backward()
        parameters = [p for p in model.parameters() if p.requires_grad]
        if not any(p.grad is not None for p in parameters) or any(
                p.grad is not None and not bool(torch.isfinite(p.grad).all()) for p in parameters):
            raise ValueError("Missing or nonfinite total gradients")
        optimizer.step()
        if any(not bool(torch.isfinite(p).all()) for p in parameters):
            raise ValueError("Nonfinite binding parameters")
        trace = {"step": step + 1, "documents": len(records), "ordered_ids_sha256": order_sha,
                 "losses": {key: float(value.detach()) for key, value in {**losses, "total": loss}.items()}}
        traces.append(trace)
        if trace_handle:
            trace_handle.write(json.dumps(trace, allow_nan=False) + "\n")
            trace_handle.flush()
    return traces


@torch.no_grad()
def score_record(model, record, *, oracle=False, intervention="none"):
    """Oracle ignores boundary confidence; product uses only cached real proposals."""
    stream = "gold_candidates" if oracle else "proposals"
    output = forward_record(model, record, stream=stream, gold_anchors=oracle,
                            intervention=intervention)
    purpose = output["purpose_logits"].softmax(-1)
    status = output["status_logits"].softmax(-1)
    semantic = purpose[:, :3].sum(-1) * status[:, 0]
    predictions = []
    for index, candidate in enumerate(record[stream]):
        factor = 1.0 if oracle else candidate["boundary_confidence"]
        if factor is None or not 0 <= factor <= 1:
            raise ValueError("Actual proposal requires its measured boundary confidence")
        predictions.append({"start": candidate["start"], "end": candidate["end"],
            "text": candidate["text"], "score": float(semantic[index]) * factor,
            "purpose_logits": output["purpose_logits"][index].detach().cpu().tolist(),
            "status_logits": output["status_logits"][index].detach().cpu().tolist(),
            "purpose": PURPOSES[int(purpose[index].argmax())],
            "status": STATUSES[int(status[index].argmax())]})
    return {"id": record["id"], "stratum": record["stratum"], "spans": predictions,
        "oracle_gold_anchors_and_candidates": oracle,
        "boundary_confidence_ignored": oracle, "intervention": intervention,
        "issuance_nodes": output["issuance_nodes"], "event_nodes": output["event_nodes"],
        "issuance_logits": output["issuance_logits"].detach().cpu().tolist(),
        "event_logits": output["event_logits"].detach().cpu().tolist(),
        "link_logits": output["link_logits"].detach().cpu().tolist(),
        "anchor_bio_correct": int(((output["anchor_logits"].argmax(-1).cpu() == record["bio_targets"])
                                   & (record["bio_targets"] != -100)).sum()),
        "anchor_bio_total": int((record["bio_targets"] != -100).sum()),
        "decode_stats": output["decode_stats"],
        "resource_failure_count": output["resource_failure_count"]}


def summarize(records, predictions):
    if [r["id"] for r in records] != [p["id"] for p in predictions]:
        raise ValueError("Prediction order must preserve every attempted source")
    groups = {name: Counter() for name in [*STRATA, "repeated", "all"]}
    purpose_confusion, status_confusion = Counter(), Counter()
    for row, prediction in zip(records, predictions, strict=True):
        failed = bool(prediction.get("error"))
        expected = {c["text"] for c in row["candidates"] if c["eligible"]}
        offered = {c["text"] for c in prediction["spans"] if c["score"] >= 0.5}
        actual = {(c["start"], c["end"], c["text"]): c for c in prediction["spans"]}
        missing, correct, purpose, status = 0, 0, 0, 0
        for gold in row["candidates"]:
            observed = actual.get((gold["start"], gold["end"], gold["text"]))
            missing += observed is None
            if observed:
                correct += (observed["score"] >= 0.5) == gold["eligible"]
                purpose += observed["purpose"] == gold["purpose"]
                status += observed["status"] == gold["status"]
                purpose_confusion[(gold["purpose"], observed["purpose"])] += 1
                status_confusion[(gold["status"], observed["status"])] += 1
        action_correct = not failed and offered == expected
        occurrence_correct = not failed and missing == 0 and correct == len(row["candidates"])
        counters = {"messages": 1, "failed_messages": int(failed),
                    "exact_actions": int(action_correct), "gold_occurrences": len(row["candidates"]),
                    "missing_occurrences": missing, "correct_occurrence_eligibility": correct,
                    "purpose_correct": purpose, "status_correct": status,
                    "all_occurrences_correct": int(occurrence_correct),
                    "joint_success": int(action_correct and occurrence_correct)}
        names = [row["stratum"], "all"]
        if row["stratum"].startswith("repeated_"):
            names.append("repeated")
        for name in names:
            groups[name].update(counters)
    result = {name: dict(counts) for name, counts in groups.items() if counts}
    for name, counts in [("purpose_confusion", purpose_confusion), ("status_confusion", status_confusion)]:
        result["all"][name] = [{"gold": gold, "predicted": predicted, "count": count}
                               for (gold, predicted), count in sorted(counts.items())]
    return result


@torch.no_grad()
def evaluate_records(model, records, *, oracle=False, intervention="none"):
    model.eval()
    predictions = []
    for record in records:
        try:
            predictions.append(score_record(model, record, oracle=oracle, intervention=intervention))
        except (ValueError, RuntimeError) as exc:
            predictions.append({"id": record["id"], "stratum": record["stratum"],
                                "spans": [], "error": type(exc).__name__,
                                "resource_failure_count": getattr(exc, "resource_failure_count", 0)})
    return predictions, summarize(records, predictions)


def _write(path, value):
    path.write_text(json.dumps(value, indent=2, allow_nan=False) + "\n")


def _resolve(path):
    path = Path(path)
    return path if path.is_absolute() else ROOT / path


def run(cache_path, output, protocol_path, device):
    if output.exists():
        raise ValueError("Pilot output must be a new directory; no automatic retries")
    if sha256(protocol_path) != PROTOCOL_SHA:
        raise ValueError("Frozen V11 protocol mismatch")
    protocol = json.loads(protocol_path.read_text())
    cache = torch.load(cache_path, map_location="cpu", weights_only=True)
    if (cache["protocol_sha256"] != PROTOCOL_SHA or cache["parent_sha256"] != PARENT_SHA
            or cache["selection_sha256"] != protocol["data"]["selection_sha256"]
            or cache["gold_and_actual_streams_separate"] is not True):
        raise ValueError("Cache parent/protocol/selection or stream separation differs")
    records = cache["records"]
    selection = json.loads(_resolve(protocol["data"]["selection"]).read_text())
    if ([r["id"] for r in records] != selection["ids"] or len(records) != 80
            or dict(Counter(r["stratum"] for r in records)) != STRATA
            or any(r["split"] != "train" or not r["candidate_annotations_complete"] for r in records)):
        raise ValueError("The registered complete training selection changed")
    for row in records:
        if hashlib.sha256(row["text"].encode()).hexdigest() != row["source_sha256"]:
            raise ValueError("Cached source text mismatch")
    inputs = {**cache["input_sha256"], str(cache_path): sha256(cache_path),
              str(protocol_path): PROTOCOL_SHA}
    sources = {**cache["source_sha256"], **{name: sha256(Path(__file__).with_name(name))
               for name in ["binding_graph_train.py", "binding_graph_model.py"]}}

    def unchanged():
        return (all(sha256(_resolve(path)) == digest for path, digest in inputs.items())
                and all(sha256(Path(__file__).with_name(name)) == digest for name, digest in sources.items()))

    if not unchanged():
        raise ValueError("Cache input/source closure changed")
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    torch.manual_seed(17)
    initial_model = BindingGraphModel()
    initial = deepcopy(initial_model.state_dict())
    if sum(p.numel() for p in initial_model.parameters()) != 25966:
        raise ValueError("Registered branch parameter count differs")
    batch, targets = prepare_training_batch(records, device)
    output.mkdir(parents=True)
    config = {"protocol_sha256": PROTOCOL_SHA, "cache_sha256": sha256(cache_path),
        "parent_sha256": PARENT_SHA, "selection_sha256": cache["selection_sha256"],
        "recipe": RECIPE, "device": str(device), "torch_version": str(torch.__version__),
        "ordered_ids": [r["id"] for r in records], "source_sha256": sources,
        "input_sha256": inputs, "gold_anchors_training_only": True,
        "encoder_calls_during_training": 0, "shared_cache_encoder_calls": cache["encoder_calls"]}
    _write(output / "config.json", config)
    torch.save(initial, output / "initial.pt")
    results = {}
    started = time.monotonic()
    try:
        for cell in CELLS:
            directory = output / cell
            directory.mkdir()
            model = BindingGraphModel(correction_enabled=cell == "binding").to(device)
            model.load_state_dict(initial, strict=True)
            with torch.no_grad():
                initial_output = model.forward_gold_batch(batch)
                for key in ["purpose_logits", "status_logits"]:
                    if not torch.equal(initial_output[key], batch["original_" + key]):
                        raise ValueError("Zero corrections changed original class logits")
            train_started = time.monotonic()
            with (directory / "losses.jsonl").open("x") as trace:
                losses = train_updates(model, batch, targets, records, 200, trace)
            seconds = time.monotonic() - train_started
            if cell == "control" and any(torch.count_nonzero(v) for k, v in model.state_dict().items()
                    if k.startswith(("purpose_delta.", "status_delta."))):
                raise ValueError("Control corrections changed")
            torch.save({"model_state": {k: v.detach().cpu() for k, v in model.state_dict().items()},
                "config": asdict(model.config), "correction_enabled": model.correction_enabled,
                "protocol_sha256": PROTOCOL_SHA, "cache_sha256": config["cache_sha256"],
                "parent_sha256": PARENT_SHA, "steps": 200}, directory / "final.pt")
            cell_result = {"training_seconds": seconds, "updates": 200,
                "trainable_parameters": sum(p.numel() for p in model.parameters() if p.requires_grad),
                "first_loss": losses[0], "final_loss": losses[-1], "paths": {}}
            for name, oracle, intervention in [("predicted", False, "none"),
                    ("oracle", True, "none"), ("shuffle", False, "shuffle"), ("erase", False, "erase")]:
                predictions, summary = evaluate_records(model, records, oracle=oracle, intervention=intervention)
                path = directory / f"{name}.jsonl"
                with path.open("x") as handle:
                    for prediction in predictions:
                        handle.write(json.dumps(prediction, ensure_ascii=False, allow_nan=False) + "\n")
                cell_result["paths"][name] = {"summary": summary, "sha256": sha256(path)}
            cell_result["final_sha256"] = sha256(directory / "final.pt")
            results[cell] = cell_result
            _write(directory / "summary.json", cell_result)
            print(json.dumps({"cell": cell, "training_seconds": seconds,
                              "predicted": cell_result["paths"]["predicted"]["summary"]["all"]}), flush=True)
        binding = results["binding"]["paths"]
        gates = {name: binding["predicted"]["summary"][name]["joint_success"] /
                      binding["predicted"]["summary"][name]["messages"] >= 0.95 for name in STRATA}
        mixed = lambda path: sum(binding[path]["summary"][name]["joint_success"]
                                 for name in ["old_first", "current_first"])
        gates["shuffle_reduces_mixed_joint"] = mixed("shuffle") < mixed("predicted")
        gates["erase_reduces_mixed_joint"] = mixed("erase") < mixed("predicted")
        if not unchanged():
            raise ValueError("Sources or immutable inputs changed during pilot")
        completion = {"complete": True, "results": results, "gates": gates,
            "all_gates_passed": all(gates.values()), "elapsed_seconds": time.monotonic() - started,
            "protocol_sha256": PROTOCOL_SHA, "cache_sha256": config["cache_sha256"],
            "sources_inputs_unchanged": True, "encoder_calls": 0, "optimizer_updates": 400,
            "scope": "Training learnability only; no development evaluation or adoption."}
        _write(output / "completion.json", completion)
        return completion
    except Exception as exc:
        _write(output / "failure.json", {"complete": False, "error": type(exc).__name__,
            "message": str(exc), "completed_cells": list(results), "encoder_calls": 0,
            "elapsed_seconds": time.monotonic() - started})
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, default=Path("artifacts/binding-graph-v11-cache.pt"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--protocol", type=Path, default=Path("experiments/binding_graph_v11.json"))
    parser.add_argument("--device", default="cuda" if torch.cuda.is_available() else "cpu")
    args = parser.parse_args()
    run(_resolve(args.cache), _resolve(args.output), _resolve(args.protocol), args.device)


if __name__ == "__main__":
    main()
