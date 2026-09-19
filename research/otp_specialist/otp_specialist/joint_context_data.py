"""Frozen V10 cohorts and full-source batches; no new annotation or admission."""
from __future__ import annotations

from dataclasses import dataclass
import hashlib
import json

import torch

from . import encoder_expansion_train as v7
from .encoder_expansion_data import checked_file, load_anchor, load_data, read_json
from .evidence_scenes import validate_evidence
from .pretrained import EttinTokenizer
from .retained_decoder_data import PARENT_SHA, cohort_summary, read_training
from .retained_decoder_train import schedule
from .schema import validate_row

CELLS = {"extra_common": "common_replay", "extra_evidence": "evidence_train"}
RECIPE = "last_two1000_joint_context_v10"
PROTOCOL_SHA = "51091c0ec24e89d6fddbc355dd83860b0144b34370fb4fe9bb2d86d7610bfb4a"


@dataclass
class Prepared:
    protocol: dict
    parent_path: object
    parent: dict
    tokenizer: object
    cohorts: dict
    cache: dict
    summaries: dict
    orders: dict
    order_hashes: dict
    anchor: dict
    anchor_metadata: dict
    closure: dict


def validate_protocol(protocol):
    t = protocol["training"]
    expected = {"steps_per_cell": 1000, "seed": 17, "head_learning_rate": .001,
        "encoder_learning_rate": .00001, "trainable_tensors": 18, "frozen_tensors": 49,
        "trainable_parameters": 1132299, "core_batch_documents": {"common_replay": 12, "expanded_teacher": 4},
        "extra_batch_documents": 4}
    if (protocol["recipe"] != RECIPE or
            {key: value["extra_cohort"] for key, value in protocol["cells"].items()} != CELLS or
            any(t.get(key) != value for key, value in expected.items()) or
            protocol["initialization"]["sha256"] != PARENT_SHA or
            protocol["execution_canary"]["models"] != 2 or
            protocol["execution_canary"]["steps_per_model"] != 4 or
            protocol["execution_canary"]["budget_seconds_per_model"] != 120 or
            protocol["full_run"]["order"] != list(CELLS) or
            protocol["full_run"]["training_wall_budget_seconds"] != 600 or
            protocol["data"]["core_max_tokens"] != 512 or
            protocol["data"]["evidence_context_gate"]["max_full_tokens"] != 1024 or
            any(t["sampling"][key] != seed for key, seed in
                (("common_seed", 17), ("teacher_seed", 29), ("extra_seed", 43)))):
        raise ValueError("V10 differs from the registered fixed two-cell contract")


def join_evidence(rows, sidecars):
    """Validate all occurrences without exposing rationale features to training."""
    if (len({r["id"] for r in rows}) != len(rows) or
            [r["id"] for r in rows] != [r["id"] for r in sidecars]):
        raise ValueError("Evidence source/sidecar IDs must join exactly in source order")
    for row, side in zip(rows, sidecars, strict=True):
        validate_row(row)
        if (row["split"] != "train" or side.get("candidate_annotations_complete") is not True or
                side.get("pair_id") != row["scene_id"] or side.get("intervention") != row["variant"]):
            raise ValueError("Evidence train membership, completeness or paired identity changed")
        validate_evidence(row, side)
    return rows


def full_source_batch(tokenizer, rows, device, max_tokens=1024):
    """Wider V10 path; the historical core512 helper is left unchanged."""
    if max_tokens != 1024 or not rows:
        raise ValueError("V10 extra/fit batches require nonempty full1024 source batches")
    batch = tokenizer.encode_batch([row["text"] for row in rows], device=device)
    if (batch["input_ids"].shape[1] > max_tokens or
            bool((batch["attention_mask"].sum(1) > max_tokens).any())):
        raise ValueError("Full source exceeds1024; no truncation or cropped labels are allowed")
    for index, (row, source) in enumerate(zip(rows, batch["metadata"], strict=True)):
        if (source.text != row["text"] or
                int(batch["attention_mask"][index].sum()) != len(tokenizer.encode(row["text"]).input_ids) or
                int(batch["byte_mask"][index].sum()) != len(source.utf8_bytes)):
            raise ValueError("Tokenizer source or complete token axis changed")
        for span in row["spans"]:
            if row["text"][span["start"]:span["end"]] != span["text"]:
                raise ValueError("Candidate differs from its exact Unicode source")
    return batch


def batch_tokens(batch):
    counts = batch["attention_mask"].sum(1).detach().cpu().tolist()
    return {"documents": len(counts), "nonpadding_tokens": sum(counts),
            "padded_tokens": batch["input_ids"].numel(), "max_tokens": batch["input_ids"].shape[1],
            "per_document_tokens": counts}


def schedules(cohorts, steps):
    core = {name: cohorts[name] for name in ("common_replay", "expanded_teacher")}
    order, hashes = v7.schedules(core, steps)
    order["extra"] = schedule(4000, steps, 4, 43)
    hashes["extra"] = hashlib.sha256(json.dumps(order["extra"]).encode()).hexdigest()
    return order, hashes


def scheduled_rows(cohorts, orders, cell, step):
    core = ([cohorts["common_replay"][i] for i in orders["common_replay"][step]] +
            [cohorts["expanded_teacher"][i] for i in orders["expanded_teacher"][step]])
    extra = [cohorts[CELLS[cell]][i] for i in orders["extra"][step]]
    # A source can appear in both groups: these are two intentional exposures.
    return core, extra


def prepare(args):
    if args.steps not in (4, 1000):
        raise ValueError("V10 allows exactly4 or1000 updates")
    if args.steps == 1000 and not args.preflight_only and args.canary is None:
        raise ValueError("Full execution requires a completed V10 canary before loading inputs")
    closure = {}
    protocol = read_json(checked_file({"path": str(args.protocol), "sha256": PROTOCOL_SHA}, closure))
    validate_protocol(protocol)
    for spec in protocol["basis"].values():
        if isinstance(spec, dict) and "path" in spec:
            checked_file(spec, closure)
    inherited = read_json(checked_file(protocol["data"]["core_protocol"], closure))
    v7.validate_protocol(inherited)
    if (protocol["initialization"] != inherited["initialization"] or
            protocol["training"]["anchor"] != inherited["anchor"]):
        raise ValueError("V10 parent or anchor differs from immutable V7")
    _, original, cache, summaries = load_data(inherited, closure)
    cohorts = {name: original[name] for name in ("common_replay", "expanded_teacher")}
    evidence = read_training(checked_file(protocol["data"]["extra_evidence"], closure))
    sides = [json.loads(line) for line in checked_file(protocol["data"]["extra_evidence_sidecar"], closure).read_text().splitlines()]
    cohorts["evidence_train"] = join_evidence(evidence, sides)
    if (len(evidence) != 4000 or sum(len(r["spans"]) for r in evidence) != 5536 or
            len({r["scene_id"] for r in evidence}) != 1000 or len({r["family"] for r in evidence}) != 32 or
            any(not row["spans"] for row in evidence)):
        raise ValueError("Evidence corpus membership or occurrence counts changed")
    if len({r["id"] for rows in cohorts.values() for r in rows}) != 8152:
        raise ValueError("Distinct base cohorts overlap or changed count")
    summaries = {name: summaries[name] for name in ("common_replay", "expanded_teacher")}
    summaries["evidence_train"] = cohort_summary(evidence)
    parent_path = checked_file({"path": protocol["initialization"]["checkpoint"], "sha256": PARENT_SHA}, closure)
    parent = torch.load(parent_path, map_location="cpu", weights_only=True)
    for filename, digest in parent["tokenizer_files"].items():
        checked_file({"path": str(parent_path.parent / filename), "sha256": digest}, closure)
    tokenizer = EttinTokenizer.load(parent_path.parent / "tokenizer")
    for name, rows in cohorts.items():
        lengths = [len(tokenizer.encode(row["text"]).input_ids) for row in rows]
        if max(lengths) > (1024 if name == "evidence_train" else 512):
            raise ValueError("Complete source exceeds its registered context limit")
        summaries[name].update(ids=[r["id"] for r in rows], max_tokens=max(lengths),
            token_lengths=lengths, total_tokens=sum(lengths), over512=sum(n > 512 for n in lengths))
    if summaries["evidence_train"]["max_tokens"] != 604 or summaries["evidence_train"]["over512"] != 1884:
        raise ValueError("Evidence tokenization differs from the registered source preflight")
    orders, hashes = schedules(cohorts, args.steps)
    _, full_hashes = schedules(cohorts, 1000)
    sampling = protocol["training"]["sampling"]
    if ({k: full_hashes[k] for k in ("common_replay", "expanded_teacher")} != sampling["core_full_order_sha256"] or
            hashes["extra"] != sampling["extra_schedule_sha256"][f"{args.steps}_steps"]):
        raise ValueError("Core or extra sampling differs from the registered order")
    anchor, anchor_metadata = load_anchor(inherited, parent, cohorts["common_replay"], closure)
    return Prepared(protocol, parent_path, parent, tokenizer, cohorts, cache, summaries,
                    orders, hashes, anchor, anchor_metadata, closure)
