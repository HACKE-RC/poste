"""Matched data continuation of the original span decoder; no encoder updates."""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
import copy
import hashlib
import json
from pathlib import Path
import random
import shutil

import torch
from torch import nn
from torch.nn import functional as F

from .experiment import code_state, sha256, write_json
from .inference import load_checkpoint
from .retained_decoder_data import PARENT_SHA, source_hashes as data_source_hashes
from .schema import PURPOSES, STATUSES


PREFIXES = ("span_hidden.", "purpose.", "status.")
ARMS = ("old_auxiliary_control", "audited_teacher_auxiliary")
RECIPES = {
    "initial250": {"updates": 250, "learning_rate": .0001,
                   "protocol": "experiments/retained_decoder_data_v3.json"},
    "strong1000": {"updates": 1000, "learning_rate": .001,
                   "protocol": "experiments/retained_decoder_strong_v3.json"},
}


class RetainedSpanHead(nn.Module):
    def __init__(self, model):
        super().__init__()
        self.span_hidden = copy.deepcopy(model.span_hidden)
        self.purpose = copy.deepcopy(model.purpose)
        self.status = copy.deepcopy(model.status)
        self.dropout = model.config.dropout
        self.requires_grad_(True)

    def forward(self, features):
        hidden = F.dropout(self.span_hidden(features), self.dropout, self.training)
        return self.purpose(hidden), self.status(hidden)


def tensor_hash(state):
    digest = hashlib.sha256()
    for name, tensor in sorted(state.items()):
        value = tensor.detach().cpu().contiguous()
        digest.update(name.encode()); digest.update(str((value.dtype, tuple(value.shape))).encode())
        digest.update(value.numpy().tobytes())
    return digest.hexdigest()


def schedule(size, steps, per_step, seed):
    if min(size, steps, per_step) < 1:
        raise ValueError("Sampling dimensions must be positive")
    rng, sequence = random.Random(seed), []
    while len(sequence) < steps * per_step:
        order = list(range(size)); rng.shuffle(order); sequence.extend(order)
    return [sequence[i * per_step:(i + 1) * per_step] for i in range(steps)]


def document_loss(head, record, device):
    x = record["features"].to(device)
    if len(x) == 0:
        return head.purpose.weight.sum() * 0
    purpose, status = head(x)
    return F.cross_entropy(purpose, record["purpose"].to(device)) + .25 * F.cross_entropy(status, record["status"].to(device))


def replacement_state(original, head):
    updated = {**original}
    for name, value in head.state_dict().items():
        if name not in updated or not name.startswith(PREFIXES) or value.shape != updated[name].shape:
            raise ValueError("Retained head does not match original model state")
        updated[name] = value.detach().cpu().clone()
    frozen = [name for name in original if not name.startswith(PREFIXES)]
    if any(not torch.equal(original[name], updated[name]) for name in frozen):
        raise ValueError("A frozen original tensor changed")
    return updated, len(frozen)


def source_hashes():
    return {**data_source_hashes(), "retained_decoder_train.py": sha256(Path(__file__))}


def exposure(rows, indices):
    visits = Counter(index for batch in indices for index in batch)
    purpose, status = Counter(), Counter()
    purpose_mass, status_mass = defaultdict(float), defaultdict(float)
    for index, count in visits.items():
        span_count = len(rows[index]["purpose"])
        for label in rows[index]["purpose"].tolist():
            purpose[str(label)] += count
            purpose_mass[PURPOSES[label]] += count / span_count
        for label in rows[index]["status"].tolist():
            status[str(label)] += count
            status_mass[STATUSES[label]] += count / span_count
    return {"documents": sum(visits.values()), "unique_rows": len(visits), "unused_rows": len(rows) - len(visits),
            "row_visits": {row["id"]: visits[i] for i, row in enumerate(rows)},
            "purpose_document_mean_mass": dict(purpose_mass), "status_document_mean_mass": dict(status_mass),
            "document_mass_note": "Before common batch division; each nonempty visited document contributes one mass unit to each head, regardless of candidate count.",
            "purpose_occurrence_exposures_by_class_index": dict(purpose),
            "status_occurrence_exposures_by_class_index": dict(status)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--backbone", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--selection", type=Path, required=True)
    parser.add_argument("--cache", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--recipe", choices=tuple(RECIPES), default="initial250")
    parser.add_argument("--steps", type=int)
    parser.add_argument("--device", choices=("cpu", "cuda"), default="cpu")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve previous attempts; use a new output directory")
    recipe = RECIPES[args.recipe]
    args.steps = recipe["updates"] if args.steps is None else args.steps
    if args.steps not in (4, recipe["updates"]):
        parser.error("Use the registered final update count or an execution-only4-update canary")
    protocol = Path(recipe["protocol"])
    protocol_hash = sha256(protocol)
    registered = json.loads(protocol.read_text())
    if (registered["training"]["updates"] != recipe["updates"] or
            registered["training"]["learning_rate"] != recipe["learning_rate"]):
        raise ValueError("Training recipe does not match its declared protocol")
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    before = source_hashes()
    inputs = {"selection": sha256(args.selection), "cache": sha256(args.cache),
              "parent": sha256(args.backbone / "best.pt")}
    if inputs["parent"] != PARENT_SHA:
        raise ValueError("Initial model differs from the registered best specialist")
    cache = torch.load(args.cache, map_location="cpu", weights_only=True)
    selection = json.loads(args.selection.read_text())
    if cache["selection_sha256"] != inputs["selection"] or cache["source_sha256"] != data_source_hashes():
        raise ValueError("Frozen features differ from current source or cohort contract")
    if cache["inputs"] != selection["input_hashes"] or not selection["full_context_gate_passed"]:
        raise ValueError("Feature cache came from a different source or failed context gate")
    if any(sha256(info["path"]) != info["sha256"] for info in cache["inputs"].values()):
        raise ValueError("Raw cohort input changed after feature extraction")
    cohorts = cache["cohorts"]
    if ({name: len(rows) for name, rows in cohorts.items()} !=
            {"common_replay": 4000, "old_auxiliary_control": 79, "audited_teacher_auxiliary": 79}
            or set(cache["cached_decoder_max_abs_error"]) != set(cohorts)
            or any(value != 0. for value in cache["cached_decoder_max_abs_error"].values())):
        raise ValueError("Frozen cohort sizes or original decoder parity fail the protocol")
    for name, rows in cohorts.items():
        if [row["id"] for row in rows] != selection["cohorts"][name]["ids"]:
            raise ValueError("Cached row IDs differ from the frozen selection")
        for row in rows:
            if (row["features"].shape != (len(row["purpose"]), 256)
                    or row["purpose"].shape != row["status"].shape
                    or not bool(torch.isfinite(row["features"]).all())):
                raise ValueError("Malformed cached span feature or target dimensions")
    model, _, parent = load_checkpoint(args.backbone, "cpu")
    model.eval().requires_grad_(False)
    replay = cohorts["common_replay"]
    common_order = schedule(len(replay), args.steps, 12, 17)
    auxiliary_order = schedule(79, args.steps, 4, 29)
    order_hashes = {name: hashlib.sha256(json.dumps(order).encode()).hexdigest()
                    for name, order in (("common_indices", common_order), ("auxiliary_indices", auxiliary_order))}
    args.output.mkdir(parents=True)
    config = {"protocol": str(protocol), "protocol_sha256": protocol_hash,
              "recipe": args.recipe, "steps": args.steps,
              "execution_only_canary": args.steps != recipe["updates"], "device": args.device,
              "input_sha256": inputs, "source_sha256": before, "code_state": code_state(),
              "order_sha256": order_hashes, "learning_rate": recipe["learning_rate"], "weight_decay": .01,
              "loss": "Mean of16 document means: purpose CE +0.25status CE; empty rows explicitly zero",
              "reduction_change_from_original_training": "Original minibatches averaged candidate occurrences; this matched pair averages documents in both arms.",
              "checkpoint_selection": "Fixed final step only; no dev selection", "threshold": .5,
              "seed": 17, "frozen_feature_parity": cache["cached_decoder_max_abs_error"]}
    write_json(args.output / "config.json", config)
    summary = {}
    for arm in ARMS:
        torch.manual_seed(17)
        head = RetainedSpanHead(model).to(args.device).train()
        parameters = sum(p.numel() for p in head.parameters())
        if parameters != 17163:
            raise ValueError("Unexpected retained decoder size")
        untrained, _ = replacement_state(parent["model_state"], head)
        if any(not torch.equal(value, untrained[name]) for name, value in parent["model_state"].items()):
            raise ValueError("Untrained replacement changes original model tensors")
        initial = tensor_hash(head.state_dict())
        optimizer = torch.optim.AdamW(head.parameters(), lr=recipe["learning_rate"], weight_decay=.01)
        auxiliary, history = cohorts[arm], []
        for step, (common, aux) in enumerate(zip(common_order, auxiliary_order, strict=True)):
            # Replay precedes auxiliary data. Reset each update so differing
            # auxiliary candidate counts cannot perturb later replay dropout.
            torch.manual_seed(17 + step)
            documents = [replay[i] for i in common] + [auxiliary[i] for i in aux]
            loss = torch.stack([document_loss(head, row, args.device) for row in documents]).mean()
            if not bool(torch.isfinite(loss)):
                raise ValueError("Nonfinite continuation loss")
            optimizer.zero_grad(); loss.backward(); optimizer.step()
            history.append(float(loss.detach()))
        updated, frozen = replacement_state(parent["model_state"], head)
        record = {"steps": args.steps, "trainable_parameters": parameters, "initial_head_sha256": initial,
                  "final_head_sha256": tensor_hash(head.state_dict()), "frozen_tensors_unchanged": frozen,
                  "order_sha256": order_hashes, "common_exposure": exposure(replay, common_order),
                  "auxiliary_exposure": exposure(auxiliary, auxiliary_order), "training_loss": history}
        directory = args.output / arm
        directory.mkdir()
        checkpoint = {**parent, "model_state": updated, "retained_decoder_adaptation": {
            "parent_sha256": PARENT_SHA, "arm": arm, "config_sha256": sha256(args.output / "config.json"),
            "steps": args.steps, "checkpoint": "fixed final, stored as best.pt for original loader compatibility"}}
        torch.save(checkpoint, directory / "best.pt")
        for filename in parent["tokenizer_files"]:
            destination = directory / filename
            destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(args.backbone / filename, destination)
            if sha256(destination) != parent["tokenizer_files"][filename]:
                raise ValueError("Copied tokenizer differs from original pinned files")
        write_json(directory / "training.json", record)
        summary[arm] = {key: value for key, value in record.items()
                        if key not in {"training_loss", "common_exposure", "auxiliary_exposure"}}
        summary[arm]["checkpoint_sha256"] = sha256(directory / "best.pt")
    if summary[ARMS[0]]["initial_head_sha256"] != summary[ARMS[1]]["initial_head_sha256"]:
        raise ValueError("Matched arms have different initialization")
    after_inputs = {"selection": sha256(args.selection), "cache": sha256(args.cache),
                    "parent": sha256(args.backbone / "best.pt")}
    raw_unchanged = all(sha256(info["path"]) == info["sha256"] for info in cache["inputs"].values())
    protocol_unchanged = sha256(protocol) == protocol_hash
    complete = before == source_hashes() and inputs == after_inputs and raw_unchanged and protocol_unchanged
    write_json(args.output / "completion.json", {"complete": complete, "arms": summary,
                                                "inputs_unchanged": inputs == after_inputs,
                                                "raw_cohort_inputs_unchanged": raw_unchanged,
                                                "protocol_unchanged": protocol_unchanged,
                                                "sources_unchanged": before == source_hashes()})
    if not complete:
        raise ValueError("Continuation integrity check failed")
    print(summary)


if __name__ == "__main__":
    main()
