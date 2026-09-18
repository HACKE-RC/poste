"""Train matched small evidence heads on frozen whole-message feature caches.

The first experiment updates no encoder or boundary parameters. Development
cache construction sees text only; gold candidates/rationales are training-only.
Local, uniform, and evidence modes have identical parameters/data/initial seed.
"""

from __future__ import annotations

import argparse
from dataclasses import asdict
import hashlib
from importlib.metadata import version
import json
import math
import os
from pathlib import Path
import random
import time

import torch
from torch.nn import functional as F

from .evidence_inference import encode_document, classify_document, prediction_from_cache
from .evidence_model import CandidateEvidenceHead, EvidenceConfig
from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint
from .rationale_loss import OBJECTIVES, reference_slot_loss, source_reference_masks
from .schema import PURPOSES, STATUSES, validate_row


SLOTS = ("support", "contradiction", "uncertainty")
SOURCE_FILES = ("evidence_train.py", "evidence_inference.py", "evidence_model.py", "model.py",
                "pretrained.py", "tokenization.py", "decoding.py", "windowing.py", "tags.py",
                "schema.py", "source_alignment.py", "evaluation.py", "experiment.py", "inference.py", "rationale_loss.py")


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_FILES}


def _exact_span(span, text):
    if not isinstance(span, dict):
        raise ValueError("Evidence span must be an object")
    start, end = span.get("start"), span.get("end")
    if (type(start) is not int or type(end) is not int or not 0 <= start < end <= len(text)
            or span.get("text") != text[start:end]):
        raise ValueError("Evidence coordinates/text do not match the exact source")
    return start, end


def load_examples(base_path, sidecar_path, split, limit=None):
    rows = read_rows(base_path, {split})
    for row in rows:
        validate_row(row)
    ids = [row["id"] for row in rows]
    if len(set(ids)) != len(ids):
        raise ValueError("Duplicate base row ID")
    sidecars = [json.loads(line) for line in Path(sidecar_path).read_text().splitlines() if line.strip()]
    indexed = {}
    for sidecar in sidecars:
        identifier = sidecar.get("id")
        if not isinstance(identifier, str) or identifier in indexed:
            raise ValueError("Missing or duplicate sidecar ID")
        indexed[identifier] = sidecar
    if set(indexed) != set(ids):
        raise ValueError("Sidecar IDs must exactly match base row IDs")
    for row in rows:
        sidecar = indexed[row["id"]]
        if type(sidecar.get("candidate_annotations_complete")) is not bool:
            raise ValueError("Sidecar must explicitly declare candidate annotation completeness")
        for field in ("pair_id", "intervention"):
            if not isinstance(sidecar.get(field), str) or not sidecar[field]:
                raise ValueError("Sidecar pair_id/intervention must be nonempty strings")
        keys = sidecar.get("candidate_keys")
        if (not isinstance(keys, list) or len(keys) != len(row["spans"])
                or any(not isinstance(key, str) or not key for key in keys) or len(set(keys)) != len(keys)):
            raise ValueError("Candidate keys must uniquely align with gold occurrences")
        gold = {(span["start"], span["end"]): span for span in row["spans"]}
        evidence, seen = sidecar.get("evidence"), set()
        if not isinstance(evidence, list):
            raise ValueError("Sidecar evidence must be a list")
        for item in evidence:
            interval = _exact_span(item, row["text"])
            if interval not in gold or interval in seen:
                raise ValueError("Evidence candidate must identify one unique gold occurrence")
            seen.add(interval)
            for slot in SLOTS:
                references = item.get(slot, [])
                if not isinstance(references, list):
                    raise ValueError("Evidence slots must be span lists")
                for reference in references:
                    _exact_span(reference, row["text"])
    if limit is not None and limit < 1:
        raise ValueError("Example limit must be positive")
    selected = rows[:limit] if limit is not None else rows
    return [(row, indexed[row["id"]]) for row in selected]


def _binary_targets(cache, row, sidecar):
    return [(index, float(row["spans"][candidate["gold_index"]]["eligible"]) if candidate["gold_index"] >= 0 else 0.)
            for index, candidate in enumerate(cache["candidates"])
            if candidate["gold_index"] >= 0 or sidecar["candidate_annotations_complete"]]


def eligibility_weighting(documents, mode="unweighted"):
    """Balance the actual document-mean loss, using training annotations only.

    Each supervised document contributes one unit of unweighted BCE mass,
    regardless of its candidate count. Normalized weights preserve total mass
    while equalizing the two classes; they change the learned probability prior.
    """
    if mode not in {"unweighted", "balanced"}:
        raise ValueError("Unknown eligibility weighting mode")
    positive_mass, negative_mass = [], []
    positives = negatives = empty = 0
    for cache, row, sidecar in documents:
        labels = [label for _, label in _binary_targets(cache, row, sidecar)]
        if not labels:
            empty += 1
            continue
        positive = int(sum(labels)); negative = len(labels) - positive
        positives += positive; negatives += negative
        positive_mass.append(positive / len(labels)); negative_mass.append(negative / len(labels))
    mp, mn = math.fsum(positive_mass), math.fsum(negative_mass)
    if mode == "balanced" and (mp <= 0 or mn <= 0):
        raise ValueError("Balanced eligibility loss requires both positive and negative training mass")
    wp, wn = ((mp + mn) / (2 * mp), (mp + mn) / (2 * mn)) if mode == "balanced" else (1., 1.)
    return {"mode": mode, "positive_candidates": positives, "negative_candidates": negatives,
            "supervised_documents": len(positive_mass), "unsupervised_documents": empty,
            "positive_document_mass": mp, "negative_document_mass": mn,
            "positive_weight": wp, "negative_weight": wn,
            "positive_to_negative_weight_ratio": wp / wn,
            "scope": "Training-only, admitted candidates; unknown proposals excluded unless annotations are complete",
            "reduction": "Candidate mean within each document, then mean of supervised documents; normalized class weights preserve total eligibility-loss mass",
            "probability_note": "Weighted sigmoid outputs reflect a changed class prior, not calibrated eligibility probabilities. No threshold tuning or prior correction is applied."}


def training_loss(head, cache, row, sidecar, *, mode="evidence", device="cpu", rationale_weight=.2,
                  eligibility_class_weights=None, rationale_objective="legacy_union"):
    """Global labels never supervise local crops. Empty rationale slots are ignored."""
    if rationale_objective not in OBJECTIVES:
        raise ValueError("Unknown rationale objective")
    outputs = classify_document(head, cache, mode=mode, device=device, return_attention=True)
    gold_indices, candidate_indices = [], []
    binary_targets = _binary_targets(cache, row, sidecar)
    binary_indices = [index for index, _ in binary_targets]
    binary_labels = [label for _, label in binary_targets]
    for index, candidate in enumerate(cache["candidates"]):
        gold_index = candidate["gold_index"]
        if gold_index >= 0:
            gold_indices.append(gold_index); candidate_indices.append(index)
    zero = outputs["eligibility_logits"].sum() * 0
    purpose_loss = status_loss = binary_loss = rationale_loss = zero
    if candidate_indices:
        purpose_targets = torch.tensor([PURPOSES.index(row["spans"][i]["purpose"]) for i in gold_indices], device=device)
        status_targets = torch.tensor([STATUSES.index(row["spans"][i]["status"]) for i in gold_indices], device=device)
        purpose_loss = F.cross_entropy(outputs["purpose_logits"][candidate_indices], purpose_targets)
        status_loss = F.cross_entropy(outputs["status_logits"][candidate_indices], status_targets)
    if binary_indices:
        targets = torch.tensor(binary_labels, device=device)
        weights = None
        if eligibility_class_weights is not None:
            if (len(eligibility_class_weights) != 2
                    or any(not math.isfinite(value) or value <= 0 for value in eligibility_class_weights)):
                raise ValueError("Eligibility class weights must be finite positive (negative, positive) values")
            negative_weight, positive_weight = eligibility_class_weights
            weights = torch.where(targets.bool(), targets.new_tensor(positive_weight), targets.new_tensor(negative_weight))
        binary_loss = F.binary_cross_entropy_with_logits(outputs["eligibility_logits"][binary_indices],
                                                         targets, weight=weights)
    evidence = {(item["start"], item["end"]): item for item in sidecar["evidence"]}
    rationale_losses, unreachable = [], 0
    bounds, mask = cache["token_bounds"].to(device), cache["token_mask"].to(device)
    for index in candidate_indices:
        candidate = cache["candidates"][index]
        annotation = evidence.get((candidate["start"], candidate["end"]), {})
        for slot_index, slot in enumerate(SLOTS):
            references = annotation.get(slot, [])
            if not references:
                continue
            target = torch.zeros_like(mask)
            for reference in references:
                target |= (bounds[..., 0] < reference["end"]) & (bounds[..., 1] > reference["start"]) & mask
            if not bool(target.any()):
                raise ValueError("A nonempty rationale has no source-aligned memory tokens")
            if rationale_objective == "legacy_union":
                mass = outputs["attention"][index, slot_index][target].sum()
                unreachable += int(float(mass.detach()) == 0.)
                rationale_losses.append(-mass.clamp_min(1e-8).log())
            else:
                masks = source_reference_masks(bounds, mask, references)
                log_attention = outputs["log_attention"][index, slot_index]
                unreachable += int(not bool(torch.isfinite(log_attention[target]).any()))
                rationale_losses.append(reference_slot_loss(log_attention, masks, rationale_objective))
    if rationale_losses:
        rationale_loss = torch.stack(rationale_losses).mean()
    loss = binary_loss + purpose_loss + .25 * status_loss + rationale_weight * rationale_loss
    return loss, {"gold_candidates": len(candidate_indices), "binary_candidates": len(binary_indices),
                  "rationale_slots": len(rationale_losses), "unreachable_rationale_slots": unreachable,
                  "purpose_loss": float(purpose_loss.detach()), "status_loss": float(status_loss.detach()),
                  "eligibility_loss": float(binary_loss.detach()), "rationale_loss": float(rationale_loss.detach())}


def prepare_cache(backbone, tokenizer, examples, directory, contract, *, device, training, window_options):
    """Content-addressed, immutable per-document cache shared by matched ablations."""
    digest = hashlib.sha256(json.dumps(contract, sort_keys=True).encode()).hexdigest()
    directory = Path(directory) / digest
    manifest_path = directory / "manifest.json"
    if manifest_path.exists():
        manifest = json.loads(manifest_path.read_text())
        if manifest["contract"] != contract or len(manifest["documents"]) != len(examples):
            raise ValueError("Feature-cache contract mismatch")
        for record, (row, _) in zip(manifest["documents"], examples, strict=True):
            if record["id"] != row["id"] or sha256(directory / record["file"]) != record["sha256"]:
                raise ValueError("Feature-cache document integrity mismatch")
        return directory, manifest
    directory.mkdir(parents=True, exist_ok=False)
    records = []
    for index, (row, _) in enumerate(examples):
        # Crucially, development cache inputs contain neither gold positions nor
        # the evidence sidecar. Gold remains in the evaluator only.
        try:
            cache = encode_document(backbone, tokenizer, row["text"], row["spans"] if training else None,
                                    device=device, **window_options)
        except (ValueError, RuntimeError) as error:
            if training:
                raise
            cache = {"error": type(error).__name__}
        path = directory / f"{index:06d}.pt"
        torch.save(cache, path)
        records.append({"id": row["id"], "file": path.name, "sha256": sha256(path)})
        if (index + 1) % 100 == 0:
            print(json.dumps({"cache_documents": index + 1, "training": training}), flush=True)
    manifest = {"contract": contract, "documents": records}
    write_json(manifest_path, manifest)
    return directory, manifest


def read_cache(directory, record):
    return torch.load(directory / record["file"], map_location="cpu", weights_only=True)


def load_feature_cache(directory, examples, expected_contract):
    """Admit immutable memory extensions only with the exact parent contract."""
    directory = Path(directory)
    manifest = json.loads((directory / "manifest.json").read_text())
    contract = manifest["contract"]
    if any(contract.get(key) != value for key, value in expected_contract.items()):
        raise ValueError("External feature-cache parent contract mismatch")
    if contract.get("source_width") != 256 or contract.get("memory_variant") not in {"v2_raw256", "pretrained_raw256"}:
        raise ValueError("Expected an explicit supported raw256 memory variant")
    if not manifest.get("extension_identity") or len(manifest["documents"]) != len(examples):
        raise ValueError("Missing external cache provenance or wrong document count")
    candidate_width = contract.get("candidate_width", 192)
    if candidate_width not in (192, 256):
        raise ValueError("Unsupported declared candidate width")
    if candidate_width == 256:
        from .query_variants import RECIPE, source_hashes as query_source_hashes
        identity = manifest.get("query_extension_identity", {})
        if (contract.get("memory_variant") != "pretrained_raw256"
                or contract.get("query_variant") not in {"v2_raw256", "pretrained_raw256"}
                or identity.get("recipe") != RECIPE or identity.get("source_sha256") != query_source_hashes()):
            raise ValueError("Raw256 queries require exact source recipe and original-memory provenance")
    inspected = False
    for record, (row, _) in zip(manifest["documents"], examples, strict=True):
        if record["id"] != row["id"] or sha256(directory / record["file"]) != record["sha256"]:
            raise ValueError("External feature-cache document identity/hash mismatch")
        if not inspected:
            cache = read_cache(directory, record)
            if cache.get("error"):
                if expected_contract["split"] == "train":
                    raise ValueError("Training feature-cache error cannot be discarded")
                continue
            memory = cache["memory_features"]
            if (memory.shape != (*cache["token_mask"].shape, 256) or memory.dtype != torch.float32
                    or not bool(torch.isfinite(memory).all())):
                raise ValueError("External memory tensor disagrees with declared source width/dtype")
            if candidate_width == 256:
                queries = cache["candidate_features"]
                if (queries.shape != (len(cache["candidates"]), 256) or queries.dtype != torch.float32
                        or not bool(torch.isfinite(queries).all())):
                    raise ValueError("External query tensor disagrees with declared candidate width/dtype")
            inspected = True
    if not inspected:
        raise ValueError("External cache must contain at least one valid memory tensor")
    return directory, manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--backbone", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--cache", type=Path, default=Path("research/otp_specialist/artifacts/evidence-cache"))
    parser.add_argument("--feature-cache", type=Path,
                        help="Immutable raw256 variant directory containing train/dev manifests; uses memory_evidence_inference for later text inference")
    parser.add_argument("--ablation", choices=("local", "uniform", "evidence"), required=True)
    parser.add_argument("--device", default="cuda")
    parser.add_argument("--epochs", type=int, default=3)
    parser.add_argument("--batch-size", type=int, default=8, help="Documents per optimizer update")
    parser.add_argument("--learning-rate", type=float, default=3e-4)
    parser.add_argument("--rationale-weight", type=float, default=.2)
    parser.add_argument("--rationale-objective", choices=OBJECTIVES, default="legacy_union")
    parser.add_argument("--eligibility-weighting", choices=("unweighted", "balanced"), default="unweighted")
    parser.add_argument("--seed", type=int, default=17)
    parser.add_argument("--threads", type=int, default=4)
    parser.add_argument("--train-limit", type=int)
    parser.add_argument("--dev-limit", type=int)
    parser.add_argument("--max-tokens", type=int, default=512)
    parser.add_argument("--overlap-tokens", type=int, default=64)
    parser.add_argument("--window-batch-size", type=int, default=32)
    args = parser.parse_args()
    if (min(args.epochs, args.batch_size, args.threads) < 1 or args.learning_rate <= 0 or args.rationale_weight < 0
            or not all(math.isfinite(value) for value in (args.learning_rate, args.rationale_weight))):
        parser.error("Training dimensions/rate must be positive and rationale weight nonnegative")
    if args.output.exists():
        parser.error("Preserve previous attempts: choose a new output directory")
    if args.rationale_objective != "legacy_union" and args.ablation != "evidence":
        parser.error("Stable reference objectives require the declared whole-message evidence mode")
    torch.set_num_threads(args.threads)
    os.environ["POSTE_OTP_DECODER"] = "python"
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    paths = {f"{split}{suffix}": args.data / f"{split}{suffix}.jsonl"
             for split in ("train", "dev") for suffix in ("", ".evidence")}
    input_hashes = {name: sha256(path) for name, path in paths.items()}
    examples = {split: load_examples(paths[split], paths[split + ".evidence"], split,
                                     args.train_limit if split == "train" else args.dev_limit)
                for split in ("train", "dev")}
    if not all(examples.values()):
        parser.error("Training and development sets must be nonempty")
    for field in ("id", "scene_id", "family"):
        if ({row[field] for row, _ in examples["train"]}
                & {row[field] for row, _ in examples["dev"]}):
            parser.error(f"Training/development {field} overlap is forbidden")
    if ({sidecar["pair_id"] for _, sidecar in examples["train"]}
            & {sidecar["pair_id"] for _, sidecar in examples["dev"]}):
        parser.error("Training/development intervention pairs must remain disjoint")
    frozen_sha = sha256(args.backbone / "best.pt")
    backbone = tokenizer = None
    if args.feature_cache is None:
        backbone, tokenizer, _ = load_checkpoint(args.backbone, args.device)
        backbone.requires_grad_(False)
    if sha256(args.backbone / "best.pt") != frozen_sha:
        raise RuntimeError("Backbone checkpoint changed while loading")
    source_before = source_hashes()
    options = {key: getattr(args, key) for key in ("max_tokens", "overlap_tokens", "window_batch_size")}
    config = {key: str(value) if isinstance(value, Path) else value for key, value in vars(args).items()}
    config.update(input_sha256=input_hashes, source_sha256=source_before, backbone_sha256=frozen_sha,
                  code_state=code_state(), train_rows=len(examples["train"]), dev_rows=len(examples["dev"]),
                  objective="eligibility BCE + purpose CE + .25 status CE + rationale_weight * mean per-candidate-slot rationale objective",
                  checkpoint_selection="maximum dev correct actions; then fewer wrong nonempty actions; then fewer failures; earliest tie",
                  frozen_backbone=True, threshold=.5, decoder="python", value_consistency_weight=0.,
                  versions={name: version(name) for name in ("torch", "numpy", "transformers", "tokenizers")},
                  rationale_note="Absent slots receive no loss. Local unreachable slots and uniform attention can incur constant rationale loss; no gold evidence enters dev features.")
    args.output.mkdir(parents=True)
    write_json(args.output / "config.json", config)
    started = time.perf_counter()
    caches = {}
    for split in ("train", "dev"):
        contract = {"format": 1, "split": split, "rows": len(examples[split]),
                    "input_sha256": input_hashes[split], "backbone_sha256": frozen_sha,
                    "source_sha256": {key: value for key, value in source_before.items()
                                      if key not in ("evidence_train.py", "evidence_model.py", "evaluation.py", "rationale_loss.py")},
                    "gold_injected": split == "train", "window_options": options}
        if args.feature_cache is None:
            caches[split] = prepare_cache(backbone, tokenizer, examples[split], args.cache, contract,
                                          device=args.device, training=split == "train", window_options=options)
        else:
            caches[split] = load_feature_cache(args.feature_cache / split, examples[split], contract)
    source_width = 64 if args.feature_cache is None else 256
    memory_variant = "projected64" if args.feature_cache is None else caches["train"][1]["contract"]["memory_variant"]
    extension_identity = None if args.feature_cache is None else caches["train"][1]["extension_identity"]
    candidate_width = caches["train"][1]["contract"].get("candidate_width", 192)
    query_variant = caches["train"][1]["contract"].get("query_variant", "byte192")
    query_identity = caches["train"][1].get("query_extension_identity")
    if args.feature_cache is not None and any(
            manifest["extension_identity"] != extension_identity or manifest["contract"]["memory_variant"] != memory_variant
            for _, manifest in caches.values()):
        raise ValueError("Training/development memory extensions must share the same variant and provenance")
    if any(manifest["contract"].get("candidate_width", 192) != candidate_width
           or manifest["contract"].get("query_variant", "byte192") != query_variant
           or manifest.get("query_extension_identity") != query_identity for _, manifest in caches.values()):
        raise ValueError("Training/development query extensions must share width, source and provenance")
    config.update(source_width=source_width, memory_variant=memory_variant, memory_extension_identity=extension_identity,
                  candidate_width=candidate_width, query_variant=query_variant, query_extension_identity=query_identity,
                  feature_cache_manifests={split: {"path": str(directory / "manifest.json"),
                                                   "sha256": sha256(directory / "manifest.json")}
                                           for split, (directory, _) in caches.items()})
    del backbone, tokenizer
    if args.device.startswith("cuda"):
        torch.cuda.empty_cache()
    directory, manifest = caches["train"]
    weighting = eligibility_weighting(
        ((read_cache(directory, record), row, sidecar)
         for record, (row, sidecar) in zip(manifest["documents"], examples["train"], strict=True)),
        args.eligibility_weighting)
    class_weights = ((weighting["negative_weight"], weighting["positive_weight"])
                     if args.eligibility_weighting == "balanced" else None)
    config["eligibility_weight_calculation"] = weighting
    write_json(args.output / "eligibility-weighting.json", weighting)
    write_json(args.output / "config.json", config)
    # Reset after model construction/cache work: every arm starts from the same
    # head weights and dropout RNG, independent of cache hits.
    torch.manual_seed(args.seed)
    randomizer = random.Random(args.seed)
    head_config = EvidenceConfig(source_width=source_width, candidate_width=candidate_width)
    head = CandidateEvidenceHead(head_config).to(args.device)
    torch.save({"head_config": asdict(head_config),
                "head_state": {key: value.detach().cpu() for key, value in head.state_dict().items()}},
               args.output / "initial.pt")
    config["initial_head_sha256"] = sha256(args.output / "initial.pt")
    write_json(args.output / "config.json", config)
    optimizer = torch.optim.AdamW(head.parameters(), lr=args.learning_rate, weight_decay=.01)
    history, best, step = [], None, 0
    for epoch in range(args.epochs):
        head.train()
        order = list(range(len(examples["train"]))); randomizer.shuffle(order)
        order_hash = hashlib.sha256(json.dumps([examples["train"][index][0]["id"] for index in order],
                                               ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()
        epoch_loss, measured, diagnostics = 0., 0, {key: 0 for key in ("gold_candidates", "binary_candidates", "rationale_slots", "unreachable_rationale_slots")}
        directory, manifest = caches["train"]
        for offset in range(0, len(order), args.batch_size):
            optimizer.zero_grad(set_to_none=True)
            losses = []
            for index in order[offset:offset + args.batch_size]:
                row, sidecar = examples["train"][index]
                loss, counts = training_loss(head, read_cache(directory, manifest["documents"][index]), row, sidecar,
                                             mode=args.ablation, device=args.device, rationale_weight=args.rationale_weight,
                                             eligibility_class_weights=class_weights, rationale_objective=args.rationale_objective)
                if not bool(torch.isfinite(loss)):
                    raise RuntimeError("Nonfinite training loss; run artifacts preserved")
                for key in diagnostics:
                    diagnostics[key] += counts[key]
                if counts["binary_candidates"]:
                    losses.append(loss)
                    epoch_loss += float(loss.detach()); measured += 1
            if losses:
                torch.stack(losses).mean().backward()
                torch.nn.utils.clip_grad_norm_(head.parameters(), 1.)
                optimizer.step(); step += 1
        if not step:
            raise RuntimeError("No supervised candidate update occurred; refusing an untrained result")
        head.eval()
        directory, manifest = caches["dev"]
        predictions = []
        for index, (row, _) in enumerate(examples["dev"]):
            try:
                prediction = prediction_from_cache(head, read_cache(directory, manifest["documents"][index]), row["id"],
                                                    mode=args.ablation, device=args.device)
            except (ValueError, RuntimeError) as error:
                prediction = {"id": row["id"], "spans": [], "error": type(error).__name__}
            predictions.append(prediction)
        report = evaluate_predictions([row for row, _ in examples["dev"]], predictions, threshold=.5)
        summary = report["summary"]
        item = {"epoch": epoch + 1, "step": step, "loss": epoch_loss / max(1, measured),
                "ordered_training_ids_sha256": order_hash,
                "loss_documents": measured, "train_documents": len(order), "diagnostics": diagnostics,
                "dev": summary}
        history.append(item)
        rank = (summary["correct_actions"], -summary["wrong_nonempty_actions"], -summary["failure_messages"])
        checkpoint = {"format": 1, "head_config": asdict(head_config),
                      "head_state": {key: value.detach().cpu() for key, value in head.state_dict().items()},
                      "backbone_path": str(args.backbone.resolve()), "backbone_sha256": frozen_sha,
                      "memory_variant": memory_variant, "memory_extension_identity": extension_identity,
                      "query_variant": query_variant, "query_extension_identity": query_identity,
                      "rationale_objective": args.rationale_objective,
                      "inference_entrypoint": "otp_specialist.evidence_inference" if source_width == 64 else "otp_specialist.memory_evidence_inference",
                      "ablation": args.ablation, "window_options": options, "epoch": epoch + 1, "step": step,
                      "config_sha256": sha256(args.output / "config.json")}
        torch.save({**checkpoint, "optimizer_state": optimizer.state_dict()}, args.output / "last.pt")
        write_rows(args.output / f"dev-epoch{epoch + 1}.jsonl", predictions)
        if best is None or rank > best:
            best = rank
            torch.save(checkpoint, args.output / "best.pt")
            write_rows(args.output / "best-dev.jsonl", predictions)
            write_json(args.output / "best-dev-metrics.json", report)
        write_json(args.output / "history.json", history)
        print(json.dumps(item), flush=True)
    cache_files_unchanged = all(sha256(directory / record["file"]) == record["sha256"]
                                for directory, manifest in caches.values() for record in manifest["documents"])
    after = source_hashes()
    query_sources_unchanged = True
    if query_identity is not None:
        from .query_variants import source_hashes as query_source_hashes
        query_sources_unchanged = query_source_hashes() == query_identity["source_sha256"]
    unchanged = (after == source_before and sha256(args.backbone / "best.pt") == frozen_sha
                 and {name: sha256(path) for name, path in paths.items()} == input_hashes
                 and all(sha256(reference["path"]) == reference["sha256"]
                         for reference in config["feature_cache_manifests"].values()) and cache_files_unchanged
                 and query_sources_unchanged)
    completion = {"complete": unchanged, "epochs": args.epochs, "steps": step,
                  "trainable_parameters": sum(p.numel() for p in head.parameters()),
                  "elapsed_seconds": time.perf_counter() - started, "source_after": after,
                  "cache_files_unchanged": cache_files_unchanged,
                  "query_sources_unchanged": query_sources_unchanged,
                  "backbone_unchanged": True if unchanged else None,
                  "cache_manifests": {split: {"path": str(directory / "manifest.json"),
                                               "sha256": sha256(directory / "manifest.json")}
                                      for split, (directory, _) in caches.items()},
                  "best_checkpoint_sha256": sha256(args.output / "best.pt")}
    completion["initial_head_sha256"] = sha256(args.output / "initial.pt")
    write_json(args.output / "completion.json", completion)
    if not unchanged:
        raise RuntimeError("Experiment inputs or implementation changed during training; artifacts preserved")


if __name__ == "__main__":
    main()
