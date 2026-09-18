"""Text-only quality evaluation of explicit raw256 evidence-memory variants.

Candidates always come from the frozen V2 extractor. The pretrained-memory arm
uses a second encoder; this diagnostic path makes no deployment latency claim.
"""

from __future__ import annotations

import argparse
from pathlib import Path
import time

import torch
from torch.nn.utils.rnn import pad_sequence

from .evidence_inference import _token_coordinates, encode_document, load_evidence_checkpoint, prediction_from_cache
from .evidence_train import source_hashes
from .evaluation import evaluate_predictions
from .experiment import read_rows, sha256, write_json, write_rows
from .pretrained import ETTIN_MODEL_ID, ETTIN_REVISION
from .representation_probe import cached_pretrained_weights
from .query_variants import RECIPE, pool_candidate_queries


def runtime_hashes():
    return {**source_hashes(), **{name: sha256(Path(__file__).with_name(name))
                                 for name in ("memory_evidence_inference.py", "representation_probe.py", "query_variants.py", "memory_variants.py")}}


@torch.no_grad()
def replace_memory(cache, source_model, tokenizer, variant, *, device="cpu", window_batch_size=32):
    """Re-encode exact full source windows and preserve every candidate field."""
    if variant not in {"v2_raw256", "pretrained_raw256"} or window_batch_size < 1:
        raise ValueError("Explicit supported memory variant and positive batch size required")
    memories = []
    for offset in range(0, len(cache["windows"]), window_batch_size):
        windows = cache["windows"][offset:offset + window_batch_size]
        batch = tokenizer.encode_batch([cache["text"][w["start"]:w["end"]] for w in windows], device=device)
        semantic = (source_model.encode(batch).semantic_features if variant == "v2_raw256" else
                    source_model(input_ids=batch["input_ids"], attention_mask=batch["attention_mask"]).last_hidden_state)
        for local, window in enumerate(windows):
            index = offset + local
            metadata = batch["metadata"][local]
            tokens = max(1, int(batch["attention_mask"][local].sum()))
            mapping = batch["byte_to_token"][local, :len(metadata.utf8_bytes)].cpu().tolist()
            positions, mask, bounds = _token_coordinates(metadata, mapping, tokens, window["start"], len(cache["text"]))
            if (not torch.equal(mask, cache["token_mask"][index, :tokens])
                    or not torch.equal(bounds, cache["token_bounds"][index, :tokens])
                    or not torch.equal(positions, cache["token_positions"][index, :tokens])
                    or bool(cache["token_mask"][index, tokens:].any())):
                raise ValueError("Raw memory changed source coordinates or coverage")
            memories.append(semantic[local, :tokens].detach().float().cpu())
    memory = pad_sequence(memories, batch_first=True)
    if memory.shape != (*cache["token_mask"].shape, 256) or not bool(torch.isfinite(memory).all()):
        raise ValueError("Expected finite raw256 memory matching every source window")
    return {**cache, "memory_features": memory}


def query_memory_cache(backbone, tokenizer, source_model, text, *, variant, query_variant="byte192", device="cpu", **options):
    """All inputs are source text/models; labels and rationales are excluded."""
    if query_variant not in {"byte192", "v2_raw256", "pretrained_raw256"}:
        raise ValueError("Unsupported explicit query source")
    if query_variant != "byte192" and variant != "pretrained_raw256":
        raise ValueError("Raw query comparison requires fixed original memory")
    base = encode_document(backbone, tokenizer, text, device=device, **options)
    cache = replace_memory(base, source_model, tokenizer, variant, device=device,
                           window_batch_size=options.get("window_batch_size", 32))
    if query_variant != "byte192":
        query_cache = (cache if query_variant == "pretrained_raw256" else
                       replace_memory(base, backbone, tokenizer, "v2_raw256", device=device,
                                      window_batch_size=options.get("window_batch_size", 32)))
        cache = {**cache, "candidate_features": pool_candidate_queries(query_cache)}
    return cache


def predict_memory_documents(backbone, tokenizer, head, source_model, rows, *, variant, query_variant="byte192", device="cpu", **options):
    predictions = []
    for row in rows:
        try:
            # Deliberately pass only source text: gold spans and evidence are not
            # inputs to proposal generation or memory construction.
            cache = query_memory_cache(backbone, tokenizer, source_model, row["text"], variant=variant,
                                       query_variant=query_variant, device=device, **options)
            predictions.append(prediction_from_cache(head, cache, row["id"], mode="evidence", device=device))
        except (ValueError, RuntimeError) as error:
            predictions.append({"id": row["id"], "spans": [], "error": type(error).__name__})
    return predictions


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkpoint", type=Path, required=True)
    parser.add_argument("--checkpoint-file", choices=("best.pt", "last.pt"), default="last.pt")
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", default="cuda")
    args = parser.parse_args()
    if any(path.exists() for path in (args.output, args.output.with_suffix(".metrics.json"), args.output.with_suffix(".provenance.json"))):
        parser.error("Preserve existing prediction artifacts")
    torch.set_num_threads(4)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cudnn.allow_tf32 = False
    before = runtime_hashes(); input_hash = sha256(args.data)
    checkpoint_path = args.checkpoint / args.checkpoint_file
    checkpoint_hash = sha256(checkpoint_path)
    backbone, tokenizer, head, checkpoint = load_evidence_checkpoint(args.checkpoint, args.device, args.checkpoint_file)
    variant = checkpoint.get("memory_variant")
    if head.config.source_width != 256 or variant not in {"v2_raw256", "pretrained_raw256"} or checkpoint["ablation"] != "evidence":
        parser.error("This entrypoint requires an explicit global raw256 memory checkpoint")
    query_variant = checkpoint.get("query_variant", "byte192")
    query_identity = checkpoint.get("query_extension_identity")
    if head.config.candidate_width == 256:
        from .query_variants import source_hashes as query_source_hashes
        if (query_variant not in {"v2_raw256", "pretrained_raw256"} or variant != "pretrained_raw256"
                or not query_identity or query_identity.get("recipe") != RECIPE
                or query_identity.get("source_sha256") != query_source_hashes()):
            raise ValueError("Raw256 query checkpoint lacks matching source recipe/provenance")
    elif head.config.candidate_width != 192 or query_variant != "byte192":
        raise ValueError("Checkpoint query width and source disagree")
    original_path = None
    source_model = backbone
    if variant == "pretrained_raw256":
        from transformers import AutoModel
        identity = checkpoint["memory_extension_identity"]
        original_path = cached_pretrained_weights()
        if (identity["pretrained_model_id"] != ETTIN_MODEL_ID or identity["pretrained_revision"] != ETTIN_REVISION
                or sha256(original_path) != identity["pretrained_weights_sha256"]):
            raise ValueError("Pinned original pretrained weights differ from the training cache")
        source_model = AutoModel.from_pretrained(ETTIN_MODEL_ID, revision=ETTIN_REVISION, local_files_only=True,
                                                trust_remote_code=False, attn_implementation="sdpa")
        source_model.to(args.device).eval().requires_grad_(False)
    rows = read_rows(args.data, {"dev", "test"})
    provenance = {"complete": False, "scope": "Whole-source quality diagnostic; fixed threshold .5; no CPU/deployment latency claim",
                  "input_sha256": input_hash, "checkpoint_sha256": checkpoint_hash, "checkpoint_file": args.checkpoint_file,
                  "memory_variant": variant, "source_sha256": before, "attempted": len(rows), "threshold": .5,
                  "query_variant": query_variant, "query_extension_identity": query_identity,
                  "backbone_sha256": checkpoint["backbone_sha256"], "memory_extension_identity": checkpoint["memory_extension_identity"],
                  "compute_note": "V2 candidate pass plus full-window memory pass; task raw256 queries add a V2 semantic pass. Original query reuses original memory. This diagnostic repeats frozen encoders and makes no deployment cost claim."}
    write_json(args.output.with_suffix(".provenance.json"), provenance)
    started = time.perf_counter()
    predictions = predict_memory_documents(backbone, tokenizer, head, source_model, rows, variant=variant,
                                           query_variant=query_variant,
                                           device=args.device, **checkpoint["window_options"])
    report = evaluate_predictions(rows, predictions, threshold=.5)
    write_rows(args.output, predictions); write_json(args.output.with_suffix(".metrics.json"), report)
    ids = [row["id"] for row in predictions]
    complete = (runtime_hashes() == before and sha256(args.data) == input_hash and sha256(checkpoint_path) == checkpoint_hash
                and sha256(Path(checkpoint["backbone_path"]) / "best.pt") == checkpoint["backbone_sha256"]
                and len(ids) == len(set(ids)) == len(rows) and set(ids) == {row["id"] for row in rows}
                and (original_path is None or sha256(original_path) == checkpoint["memory_extension_identity"]["pretrained_weights_sha256"]))
    provenance.update(complete=complete, elapsed_seconds=time.perf_counter() - started, prediction_rows=len(predictions),
                      predictions_sha256=sha256(args.output), metrics_sha256=sha256(args.output.with_suffix(".metrics.json")))
    write_json(args.output.with_suffix(".provenance.json"), provenance)
    if not complete:
        raise RuntimeError("Evaluation integrity changed; all artifacts preserved")
    print(report["summary"])


if __name__ == "__main__":
    main()
