"""Gold-rationale oracle probe of status information in frozen representations.

All three arms pool the SAME annotated clause tokens in the SAME cached source
windows. Only a small CPU linear classifier is fitted. No encoder, OTP head,
threshold, challenge set, or public benchmark is trained/tuned here.
"""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path

import torch
from torch import nn
from torch.nn import functional as F

from .evidence_train import load_examples
from .evidence_inference import _token_coordinates
from .experiment import code_state, sha256, write_json
from .inference import load_checkpoint
from .pretrained import ETTIN_MODEL_ID, ETTIN_REVISION
from .schema import STATUSES


ARMS = ("v2_projected64", "v2_semantic256", "pretrained_semantic256")
SOURCE_FILES = ("representation_probe.py", "pretrained.py", "model.py", "inference.py",
                "tokenization.py", "source_alignment.py", "evidence_train.py", "schema.py",
                "evidence_inference.py", "experiment.py")


def select_clauses(examples, cap, seed=17):
    """Status-balanced selection using annotations only, before reading features.

    De-duplicate the same clause/status within a scene across correlated views.
    Prefer base then status_flip; repeated values do not inflate sample counts.
    Round-robin phrase families inside each class before deterministic sampling.
    """
    if cap < len(STATUSES) or cap % len(STATUSES):
        raise ValueError("Cap must be a positive multiple of the status count")
    candidates, seen = [], set()
    priorities = {"base": 0, "status_flip": 1, "value_rename": 2, "irrelevant_append": 3}
    ordered = sorted(examples, key=lambda pair: (priorities.get(pair[0]["variant"], 4), pair[0]["id"]))
    for row, sidecar in ordered:
        annotations = {(s["start"], s["end"]): s for s in sidecar["evidence"]}
        for candidate in row["spans"]:
            evidence = annotations.get((candidate["start"], candidate["end"]), {})
            references = evidence.get("contradiction", []) + evidence.get("uncertainty", [])
            if not references and evidence.get("support"):
                references = [max(evidence["support"], key=lambda span: (span["start"], span["end"]))]
            for reference in references:
                start, end = reference["start"], reference["end"]
                if not 0 <= start < end <= len(row["text"]) or row["text"][start:end] != reference["text"]:
                    raise ValueError("Rationale text/offset mismatch")
                if start <= candidate["start"] and end >= candidate["end"]:
                    # An issuance-only span does not reveal the later status.
                    continue
                key = (row["scene_id"], reference["text"], candidate["status"])
                if key in seen:
                    continue
                seen.add(key)
                candidates.append({"id": row["id"], "scene_id": row["scene_id"],
                    "family": row["family"], "status": candidate["status"],
                    "start": start, "end": end, "text_sha256": hashlib.sha256(reference["text"].encode()).hexdigest()})
    by_status = {status: defaultdict(list) for status in STATUSES}
    for item in candidates:
        by_status[item["status"]][item["family"]].append(item)
    per_class = min(cap // len(STATUSES), *(sum(map(len, families.values())) for families in by_status.values()))
    if per_class < 1:
        raise ValueError("Every status class needs at least one annotated clause")
    def order(item):
        return hashlib.sha256((str(seed) + json.dumps(item, sort_keys=True)).encode()).hexdigest()
    selected = []
    for status in STATUSES:
        families = {name: sorted(items, key=order) for name, items in by_status[status].items()}
        count = 0
        while count < per_class:
            for name in sorted(families):
                if families[name] and count < per_class:
                    selected.append(families[name].pop(0)); count += 1
    return selected, {"available_by_class": dict(Counter(c["status"] for c in candidates)),
                      "selected_by_class": dict(Counter(c["status"] for c in selected)),
                      "selected_scene_groups": len({c["scene_id"] for c in selected}),
                      "selected_families": sorted({c["family"] for c in selected})}


def clause_mask(bounds, source_mask, start, end):
    mask = (bounds[..., 0] < end) & (bounds[..., 1] > start) & source_mask.bool()
    if not bool(mask.any()):
        raise ValueError("Gold clause has no source-aligned token observations")
    return mask


def status_metrics(labels, predictions):
    if not labels:
        raise ValueError("Metrics require at least one labeled clause")
    matrix = [[0] * len(STATUSES) for _ in STATUSES]
    for target, predicted in zip(labels, predictions, strict=True):
        if not 0 <= target < len(STATUSES) or not 0 <= predicted < len(STATUSES):
            raise ValueError("Unknown status index")
        matrix[target][predicted] += 1
    classes = {}
    for index, name in enumerate(STATUSES):
        support, proposed, correct = sum(matrix[index]), sum(row[index] for row in matrix), matrix[index][index]
        recall = correct / support if support else None
        precision = correct / proposed if proposed else 0.
        classes[name] = {"support": support, "precision": precision, "recall": recall,
                         "f1": 2 * correct / (support + proposed) if support + proposed else None}
    recalls = [item["recall"] for item in classes.values() if item["recall"] is not None]
    return {"examples": len(labels), "accuracy": sum(matrix[i][i] for i in range(len(STATUSES))) / len(labels),
            "balanced_accuracy": sum(recalls) / len(recalls), "confusion_matrix": matrix,
            "class_order": list(STATUSES), "per_class": classes}


def fit_linear(train, labels, dev, dev_labels, *, regularization=.001, max_iter=100):
    """Fixed full-batch multinomial logistic probe; train-only standardization."""
    if regularization <= 0 or max_iter < 1:
        raise ValueError("Positive regularization and iteration budget required")
    train, dev = train.detach().double().cpu(), dev.detach().double().cpu()
    labels, dev_labels = labels.long().cpu(), dev_labels.long().cpu()
    if not torch.isfinite(train).all() or not torch.isfinite(dev).all():
        raise ValueError("Non-finite representation")
    mean, scale = train.mean(0), train.std(0, unbiased=False).clamp_min(1e-4)
    train, dev = (train - mean) / scale, (dev - mean) / scale
    head = nn.Linear(train.shape[1], len(STATUSES), dtype=torch.float64)
    nn.init.zeros_(head.weight); nn.init.zeros_(head.bias)
    optimizer = torch.optim.LBFGS(head.parameters(), max_iter=max_iter, line_search_fn="strong_wolfe")
    evaluations = 0
    def closure():
        nonlocal evaluations
        optimizer.zero_grad()
        loss = F.cross_entropy(head(train), labels) + regularization * head.weight.square().sum()
        loss.backward(); evaluations += 1
        return loss
    optimizer.step(closure)
    with torch.no_grad():
        train_pred, dev_pred = head(train).argmax(-1), head(dev).argmax(-1)
    return {"train": status_metrics(labels.tolist(), train_pred.tolist()),
            "dev": status_metrics(dev_labels.tolist(), dev_pred.tolist()),
            "classifier_parameters": sum(p.numel() for p in head.parameters()),
            "optimizer_closure_evaluations": evaluations,
            "dev_predictions": dev_pred.tolist()}, {"mean": mean, "scale": scale, "state_dict": head.state_dict()}


def _resolve(path):
    path = Path(path)
    if path.exists():
        return path.resolve()
    return (Path(__file__).resolve().parents[3] / path).resolve()


def _cache_manifests(run_directory, hashes, checkpoint_hash):
    completion = json.loads((Path(run_directory) / "completion.json").read_text())
    result = {}
    for split in ("train", "dev"):
        record = completion["cache_manifests"][split]
        path = _resolve(record["path"])
        if sha256(path) != record["sha256"]:
            raise ValueError("Cache manifest integrity mismatch")
        manifest = json.loads(path.read_text())
        if (manifest["contract"]["input_sha256"] != hashes[split]
                or manifest["contract"]["backbone_sha256"] != checkpoint_hash):
            raise ValueError("Cache data/checkpoint differs from the declared source")
        result[split] = (path, manifest)
    return result


def cached_pretrained_weights():
    """The pinned upstream release may use either supported weight container."""
    from huggingface_hub import hf_hub_download
    from huggingface_hub.errors import LocalEntryNotFoundError

    for filename in ("model.safetensors", "pytorch_model.bin"):
        try:
            return Path(hf_hub_download(ETTIN_MODEL_ID, filename, revision=ETTIN_REVISION, local_files_only=True))
        except LocalEntryNotFoundError:
            continue
    raise FileNotFoundError("Pinned pretrained weights are absent from the local cache")


@torch.no_grad()
def encode_selected(selected, examples, manifests, model, pretrained, tokenizer, device):
    matrices, integrity, parity_max = {}, [], 0.
    for split in ("train", "dev"):
        rows = {row["id"]: row for row, _ in examples[split]}
        path, manifest = manifests[split]
        records = {r["id"]: r for r in manifest["documents"]}
        if len(records) != len(manifest["documents"]):
            raise ValueError("Duplicate cache document ID")
        by_id = defaultdict(list)
        for index, clause in enumerate(selected[split]):
            by_id[clause["id"]].append((index, clause))
        vectors = {arm: [None] * len(selected[split]) for arm in ARMS}
        for identifier, clauses in by_id.items():
            cache_path = path.parent / records[identifier]["file"]
            if sha256(cache_path) != records[identifier]["sha256"]:
                raise ValueError("Cached document integrity mismatch")
            cache = torch.load(cache_path, map_location="cpu", weights_only=True)
            row = rows[identifier]
            if cache["text"] != row["text"]:
                raise ValueError("Cache/source text mismatch")
            bounds, mask = cache["token_bounds"], cache["token_mask"]
            source_windows = [row["text"][w["start"]:w["end"]] for w in cache["windows"]]
            batch = tokenizer.encode_batch(source_windows, device=device)
            for index, window in enumerate(cache["windows"]):
                source = batch["metadata"][index]
                tokens = int(batch["attention_mask"][index].sum())
                mapping = batch["byte_to_token"][index, :len(source.utf8_bytes)].cpu().tolist()
                _, current_mask, current_bounds = _token_coordinates(source, mapping, tokens, window["start"], len(row["text"]))
                if (not torch.equal(current_mask, mask[index, :tokens])
                        or not torch.equal(current_bounds, bounds[index, :tokens])
                        or bool(mask[index, tokens:].any())):
                    raise ValueError("Re-encoded source coordinates/masks differ from cache")
            current = model.encode(batch)
            before = pretrained(input_ids=batch["input_ids"], attention_mask=batch["attention_mask"]).last_hidden_state
            current64, current256, before256 = (tensor.detach().float().cpu() for tensor in
                (current.projected_semantic, current.semantic_features, before))
            # Different outer batching may trim padding, but real source tokens
            # must have the identical coordinate/mask shapes and representations.
            if current64.shape[:2] != mask.shape or before256.shape[:2] != mask.shape:
                raise ValueError("Re-encoded cache window/token shape mismatch")
            difference = float((current64[mask] - cache["memory_features"][mask]).abs().max())
            parity_max = max(parity_max, difference)
            if difference > .001:
                raise ValueError("Cached64 parity exceeds the predeclared 0.001 absolute tolerance")
            for index, clause in clauses:
                selected_mask = clause_mask(bounds, mask, clause["start"], clause["end"])
                for arm, tensor in zip(ARMS, (cache["memory_features"], current256, before256), strict=True):
                    vectors[arm][index] = tensor[selected_mask].mean(0)
            integrity.append({"split": split, "id": identifier, "cache_sha256": records[identifier]["sha256"],
                              "windows": len(source_windows), "source_tokens": int(mask.sum())})
        matrices[split] = {arm: torch.stack(values) for arm, values in vectors.items()}
    return matrices, integrity, parity_max


def main():
    from transformers import AutoModel

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--backbone", type=Path, required=True)
    parser.add_argument("--cache-run", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--train-cap", type=int, default=256)
    parser.add_argument("--dev-cap", type=int, default=128)
    parser.add_argument("--seed", type=int, default=17)
    parser.add_argument("--device", default="cuda")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve prior attempts; choose a new output directory")
    torch.set_num_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    paths = {split + suffix: args.data / f"{split}{suffix}.jsonl"
             for split in ("train", "dev") for suffix in ("", ".evidence")}
    input_hashes = {name: sha256(path) for name, path in paths.items()}
    source_hashes = {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_FILES}
    examples = {split: load_examples(paths[split], paths[split + ".evidence"], split) for split in ("train", "dev")}
    for field in ("id", "scene_id", "family"):
        if {row[field] for row, _ in examples["train"]} & {row[field] for row, _ in examples["dev"]}:
            raise ValueError(f"Training/development {field} overlap")
    selected, counts = {}, {}
    for split, cap in (("train", args.train_cap), ("dev", args.dev_cap)):
        selected[split], counts[split] = select_clauses(examples[split], cap, args.seed)
    checkpoint_hash = sha256(args.backbone / "best.pt")
    manifests = _cache_manifests(args.cache_run, input_hashes, checkpoint_hash)
    args.output.mkdir(parents=True)
    selection = {"created_utc": datetime.now(timezone.utc).isoformat(),
                 "protocol": "Gold status clause; contradiction/uncertainty else latest support; equal class caps and round-robin families; no model scores used",
                 "selected": selected, "counts": counts, "inputs": input_hashes, "seed": args.seed,
                 "context": "Exact cached full source windows, same token masks; mean includes duplicated overlap observations in every arm",
                 "classifier": "Train-only standardization; zero-initialized linear4-way classifier; full-batch float64 LBFGS100; L2sum(weight^2)*0.001; no dev tuning"}
    write_json(args.output / "selection.json", selection)  # Freeze BEFORE loading any encoder.
    try:
        model, tokenizer, checkpoint = load_checkpoint(args.backbone, args.device)
        if (checkpoint.get("model_kind") != "ettin" or model.config.revision != ETTIN_REVISION
                or model.config.model_id != ETTIN_MODEL_ID):
            raise ValueError("Expected the declared pinned Ettin task checkpoint")
        model.requires_grad_(False).eval()
        weights = cached_pretrained_weights()
        pretrained_hash = sha256(weights)
        pretrained = AutoModel.from_pretrained(ETTIN_MODEL_ID, revision=ETTIN_REVISION, local_files_only=True,
                                               trust_remote_code=False, attn_implementation="sdpa")
        pretrained.to(args.device).eval().requires_grad_(False)
        if pretrained.config.hidden_size != 256 or pretrained.config.vocab_size != model.backbone.config.vocab_size:
            raise ValueError("Original pretrained backbone dimensions differ from the expected Ettin architecture")
        features, integrity, parity = encode_selected(selected, examples, manifests, model, pretrained, tokenizer, args.device)
        del model, pretrained
        if args.device.startswith("cuda"):
            torch.cuda.empty_cache()
        labels = {split: torch.tensor([STATUSES.index(c["status"]) for c in selected[split]]) for split in selected}
        report = {"scope": "Gold-rationale oracle linear status probe, not OTP extraction accuracy; narrow generated phrase families",
                  "selection_sha256": sha256(args.output / "selection.json"), "counts": counts,
                  "inputs": input_hashes, "source_hashes": source_hashes, "code_state": code_state(),
                  "task_checkpoint_sha256": checkpoint_hash, "pretrained_model_id": ETTIN_MODEL_ID,
                  "pretrained_revision": ETTIN_REVISION, "pretrained_weights_sha256": pretrained_hash,
                  "pretrained_weights_filename": weights.name,
                  "cached64_reencoding_max_abs_error": parity, "cache_integrity": integrity,
                  "cache_manifests": {split: {"path": str(path), "sha256": sha256(path), "contract": manifest["contract"]}
                                      for split, (path, manifest) in manifests.items()},
                  "torch_version": str(torch.__version__), "arms": {},
                  "caveats": ["Gold status clause selection is privileged; no slot labels or presence flags enter the classifier.",
                              "A linear probe establishes recoverability under this protocol, not all information content.",
                              "64D and256D readouts have different capacities; poor64D recovery does not prove a uniquely bad projection.",
                              "Repeated scene views and shared templates are not independent linguistic examples."]}
        probe_states = {}
        for arm in ARMS:
            report["arms"][arm], probe_states[arm] = fit_linear(features["train"][arm], labels["train"], features["dev"][arm], labels["dev"])
        torch.save({"features": features, "labels": labels, "probe_states": probe_states}, args.output / "features-and-probes.pt")
        report["features_and_probes_sha256"] = sha256(args.output / "features-and-probes.pt")
        report["sources_unchanged"] = (sha256(args.backbone / "best.pt") == checkpoint_hash and sha256(weights) == pretrained_hash
            and input_hashes == {name: sha256(path) for name, path in paths.items()}
            and source_hashes == {name: sha256(Path(__file__).with_name(name)) for name in SOURCE_FILES})
        if not report["sources_unchanged"]:
            raise ValueError("Source changed during probe")
        write_json(args.output / "report.json", report)
        print(json.dumps({arm: report["arms"][arm]["dev"] for arm in ARMS}, indent=2))
    except BaseException as error:
        write_json(args.output / "failure.json", {"error_type": type(error).__name__, "error": str(error),
                                                  "selection_sha256": sha256(args.output / "selection.json")})
        raise


if __name__ == "__main__":
    main()
