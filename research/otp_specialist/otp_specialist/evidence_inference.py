"""Frozen-window feature caches and occurrence-specific global OTP decisions.

No candidate pruning, source rewriting, or local-purpose veto is applied. Gold
candidate injection is training-only; prediction always filters to real boundary
proposals. Special tokens without source bytes are excluded from evidence memory.
"""

from __future__ import annotations

import argparse
from pathlib import Path

import numpy as np
import torch
from torch.nn.utils.rnn import pad_sequence

from .decoding import decode_spans
from .evidence_model import CandidateEvidenceHead, EvidenceConfig
from .experiment import read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint
from .schema import PURPOSES, STATUSES
from .windowing import merge_window_spans, split_text


def _complete(window, start, end, source_length):
    return (window.start <= start < end <= window.end
            and (start > window.start or window.start == 0)
            and (end < window.end or window.end == source_length))


def _token_coordinates(metadata, byte_to_token, token_count, offset, source_length):
    """Every byte contributes its character center; Unicode is never split."""
    lengths = np.diff(metadata.char_to_byte)
    chars = np.repeat(np.arange(len(metadata.text)), lengths) + offset
    mapping = np.asarray(byte_to_token, dtype=np.int64)
    counts = np.bincount(mapping, minlength=token_count)
    positions = np.bincount(mapping, weights=(chars + .5) / max(1, source_length),
                            minlength=token_count) / np.maximum(counts, 1)
    low, high = np.full(token_count, source_length, dtype=np.int64), np.zeros(token_count, dtype=np.int64)
    np.minimum.at(low, mapping, chars)
    np.maximum.at(high, mapping, chars + 1)
    low[counts == 0] = 0
    return (torch.from_numpy(positions).float(), torch.from_numpy(counts > 0),
            torch.from_numpy(np.stack((low, high), axis=-1)))


def _occurrences(text, value):
    # Literal substring incidence is a soft cue, not an entity-boundary rule.
    # A matching substring inside a longer reference can be ambiguous; the head
    # must use context. Duplicated overlap views also remain distinct memories.
    start = text.find(value)
    while start >= 0:
        yield start, start + len(value)
        start = text.find(value, start + 1)


@torch.no_grad()
def encode_document(backbone, tokenizer, text, gold_spans=None, *, device="cpu",
                    max_tokens=512, overlap_tokens=64, window_batch_size=32):
    """Encode each window once, returning a portable CPU tensor dictionary.

    Candidate vectors average only complete-window observations. Distinct source
    intervals remain distinct even when their literal values are equal. Frozen
    encoder outputs stay float32; no inference-mode tensors enter head training.
    """
    if window_batch_size < 1:
        raise ValueError("window_batch_size must be positive")
    backbone.eval()
    windows = split_text(text, tokenizer, max_tokens, overlap_tokens)
    memories, positions, masks, bounds, byte_features, metadata, proposals = [], [], [], [], [], [], []
    for offset in range(0, len(windows), window_batch_size):
        part = windows[offset:offset + window_batch_size]
        batch = tokenizer.encode_batch([window.text for window in part], device=device)
        features = backbone.encode(batch)
        decoded = decode_spans(features.boundary_logits, batch["metadata"], batch["byte_mask"])
        for index, window in enumerate(part):
            source = batch["metadata"][index]
            tokens = int(batch["attention_mask"][index].sum())
            tokens = max(1, tokens)
            mapping = batch["byte_to_token"][index, :len(source.utf8_bytes)].cpu().tolist()
            pos, valid, limits = _token_coordinates(source, mapping, tokens, window.start, len(text))
            memories.append(features.projected_semantic[index, :tokens].detach().float().cpu())
            positions.append(pos)
            masks.append(valid)
            bounds.append(limits)
            byte_features.append(features.byte_features[index, :max(1, len(source.utf8_bytes))].detach().float().cpu())
            metadata.append(source)
            proposals.append([{"start": span.start, "end": span.end, "text": span.text,
                               "score": span.confidence, "boundary_score": span.confidence}
                              for span in decoded[index]])
    merged = merge_window_spans(windows, proposals)
    proposed = {(span["start"], span["end"]): span for span in merged.spans}
    gold = {}
    for index, span in enumerate(gold_spans or []):
        start, end = span["start"], span["end"]
        if not 0 <= start < end <= len(text) or text[start:end] != span["text"]:
            raise ValueError("Gold candidate does not match the exact source")
        if (start, end) in gold:
            raise ValueError("Duplicate gold candidate interval")
        gold[(start, end)] = index
    intervals = sorted(set(proposed) | set(gold))
    candidates, vectors, same_windows = [], [], []
    for start, end in intervals:
        complete = [i for i, window in enumerate(windows) if _complete(window, start, end, len(text))]
        if not complete:
            raise ValueError("Gold candidate is not complete in any window; increase overlap")
        observations = []
        for index in complete:
            left, right = metadata[index].byte_span(start - windows[index].start, end - windows[index].start)
            features = byte_features[index]
            observations.append(torch.cat((features[left], features[right - 1], features[left:right].mean(0))))
        vectors.append(torch.stack(observations).mean(0))
        same_windows.append(complete)
        proposal = proposed.get((start, end))
        candidates.append({"start": start, "end": end, "text": text[start:end],
                           "boundary_score": proposal["score"] if proposal else 1.0,
                           "is_proposal": proposal is not None, "gold_index": gold.get((start, end), -1)})
    token_mask = pad_sequence(masks, batch_first=True)
    token_bounds = pad_sequence(bounds, batch_first=True)
    count, window_count, token_count = len(candidates), *token_mask.shape
    incidence = torch.zeros((count, window_count, token_count), dtype=torch.bool)
    same = torch.zeros_like(incidence)
    for index, (candidate, observed) in enumerate(zip(candidates, same_windows, strict=True)):
        for start, end in _occurrences(text, candidate["text"]):
            incidence[index] |= ((token_bounds[..., 0] < end) & (token_bounds[..., 1] > start) & token_mask)
        same[index, observed] = token_mask[observed]
    width = backbone.config.byte_width
    return {"text": text, "windows": [{"start": window.start, "end": window.end} for window in windows],
            "memory_features": pad_sequence(memories, batch_first=True), "token_mask": token_mask,
            "token_positions": pad_sequence(positions, batch_first=True), "token_bounds": token_bounds,
            "candidates": candidates, "candidate_features": torch.stack(vectors) if vectors else torch.empty((0, width * 3)),
            "candidate_positions": torch.tensor([(span["start"] + span["end"]) / (2 * max(1, len(text))) for span in candidates]),
            "value_incidence": incidence, "same_window": same, "unresolved": merged.unresolved}


def classify_document(head, cache, *, mode="evidence", device="cpu", return_attention=False):
    """Run the small head with gradients; the cached backbone is never called."""
    move = lambda key: cache[key].to(device)
    memory = head.prepare_memory(move("memory_features"), move("token_mask"), move("token_positions"))
    return head(move("candidate_features"), memory, move("candidate_positions"),
                move("value_incidence"), move("same_window"), mode=mode, return_attention=return_attention)


@torch.no_grad()
def prediction_from_cache(head, cache, identifier, *, mode="evidence", device="cpu"):
    if cache.get("error"):
        return {"id": identifier, "spans": [], "error": cache["error"]}
    head.eval()
    outputs = classify_document(head, cache, mode=mode, device=device)
    purposes = outputs["purpose_logits"].argmax(-1).cpu().tolist()
    statuses = outputs["status_logits"].argmax(-1).cpu().tolist()
    eligibility = outputs["eligibility_logits"].sigmoid().cpu().tolist()
    spans = []
    for index, candidate in enumerate(cache["candidates"]):
        if not candidate["is_proposal"]:
            continue
        spans.append({key: candidate[key] for key in ("start", "end", "text", "boundary_score")})
        spans[-1].update(score=candidate["boundary_score"] * eligibility[index],
                         purpose=PURPOSES[purposes[index]], status=STATUSES[statuses[index]])
    return {"id": identifier, "spans": spans, "proposals": spans + cache["unresolved"],
            "unresolved": cache["unresolved"], "window_count": len(cache["windows"]), "latency_ms": None}


def predict_documents(backbone, tokenizer, head, rows, *, mode="evidence", device="cpu", **window_options):
    predictions = []
    for row in rows:
        try:
            cache = encode_document(backbone, tokenizer, row["text"], device=device, **window_options)
            predictions.append(prediction_from_cache(head, cache, row["id"], mode=mode, device=device))
        except (ValueError, RuntimeError) as error:
            predictions.append({"id": row["id"], "spans": [], "error": type(error).__name__})
    return predictions


def load_evidence_checkpoint(directory, device="cpu", checkpoint_file="best.pt"):
    if checkpoint_file not in {"best.pt", "last.pt"}:
        raise ValueError("Select best.pt or last.pt explicitly")
    checkpoint = torch.load(Path(directory) / checkpoint_file, map_location="cpu", weights_only=True)
    backbone_path = Path(checkpoint["backbone_path"])
    if sha256(backbone_path / "best.pt") != checkpoint["backbone_sha256"]:
        raise ValueError("Frozen backbone checkpoint hash mismatch")
    backbone, tokenizer, _ = load_checkpoint(backbone_path, device)
    head = CandidateEvidenceHead(EvidenceConfig(**checkpoint["head_config"]))
    head.load_state_dict(checkpoint["head_state"])
    return backbone, tokenizer, head.to(device).eval(), checkpoint


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkpoint", type=Path, required=True)
    parser.add_argument("--checkpoint-file", choices=("best.pt", "last.pt"), default="best.pt")
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", default="cpu")
    parser.add_argument("--threads", type=int, default=4)
    args = parser.parse_args()
    if args.output.exists() or args.output.with_suffix(".metrics.json").exists():
        parser.error("Existing prediction artifacts cannot be overwritten")
    torch.set_num_threads(args.threads)
    backbone, tokenizer, head, checkpoint = load_evidence_checkpoint(args.checkpoint, args.device, args.checkpoint_file)
    rows = read_rows(args.data, {"dev", "test"})
    predictions = predict_documents(backbone, tokenizer, head, rows, mode=checkpoint["ablation"],
                                    device=args.device, **checkpoint["window_options"])
    write_rows(args.output, predictions)
    from .evaluation import evaluate_predictions
    report = evaluate_predictions(rows, predictions, threshold=.5)
    write_json(args.output.with_suffix(".metrics.json"), report)
    print(report["summary"])


if __name__ == "__main__":
    main()
