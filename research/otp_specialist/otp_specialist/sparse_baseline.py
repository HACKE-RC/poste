"""Fixed-proposal lexical controls; no neural inference or held-out fitting.

Candidate values are masked before extracting separately namespaced left,
right, and whole-message character/word n-grams. Two declared logistic controls
differ only in class weighting. Scores retain boundary_score * eligibility;
they are experimental ranking scores, not calibrated copy-safety probabilities.
"""
from __future__ import annotations

import argparse
from collections import Counter
from dataclasses import asdict, dataclass
import json
import math
from pathlib import Path
import time
import warnings

import numpy as np
from scipy.sparse import csr_matrix, hstack
from scipy.special import expit
from sklearn.feature_extraction.text import HashingVectorizer
from sklearn.linear_model import LogisticRegression
from sklearn.preprocessing import normalize
from threadpoolctl import threadpool_limits

from .evaluation import evaluate_predictions
from .experiment import read_rows, sha256, write_json, write_rows
from .schema import validate_row


@dataclass(frozen=True)
class FeatureConfig:
    context_chars: int = 256
    hash_features: int = 32768
    regularization_c: float = 1.0
    max_iter: int = 300
    seed: int = 17


def exact_candidate(text, candidate):
    start, end = candidate.get("start"), candidate.get("end")
    if (type(start) is not int or type(end) is not int or
            not 0 <= start < end <= len(text) or text[start:end] != candidate.get("text")):
        raise ValueError("Candidate must be an exact nonempty Unicode source interval")
    score = candidate.get("boundary_score")
    if isinstance(score, bool) or not isinstance(score, (float, int)) or not math.isfinite(score) or not 0 <= score <= 1:
        raise ValueError("A finite boundary_score in [0,1] is required")
    return {"start": start, "end": end, "text": candidate["text"], "boundary_score": float(score)}


def proposal_document(row, prediction):
    """Discard all neural semantic labels/scores and retain complete proposals."""
    if row["id"] != prediction.get("id"):
        raise ValueError("Prediction ID does not match source")
    candidates = [exact_candidate(row["text"], x) for x in prediction.get("spans", [])]
    if len({(x["start"], x["end"]) for x in candidates}) != len(candidates):
        raise ValueError("Duplicate complete proposal interval")
    # Unresolved fragments are retained for conservative evaluation, never fitted
    # or promoted. Their old semantic scores are not inputs to this classifier.
    unresolved = []
    for original in prediction.get("unresolved", []):
        item = exact_candidate(row["text"], original)
        item.update(score=item["boundary_score"], reason=original.get("reason", "interior_window_boundary"))
        unresolved.append(item)
    return {"id": row["id"], "text": row["text"], "candidates": candidates,
            "unresolved": unresolved, "window_count": prediction.get("window_count"),
            "error": prediction.get("error")}


def masked_contexts(text, candidates, target, context_chars):
    """Mask source intervals first so changes in opaque-value length cannot leak.

    Overlapping non-target proposals are merged; proposals intersecting the
    target are omitted from that merge. The target is still masked exactly.
    No candidate gold labels, neural semantic scores, or value shapes are used.
    """
    focus = exact_candidate(text, target)
    intervals = []
    for candidate in candidates:
        item = exact_candidate(text, candidate)
        if item["start"] < focus["end"] and focus["start"] < item["end"]:
            continue
        intervals.append((item["start"], item["end"]))
    merged = []
    for start, end in sorted(intervals):
        if merged and start <= merged[-1][1]:
            merged[-1] = (merged[-1][0], max(end, merged[-1][1]))
        else:
            merged.append((start, end))
    parts, cursor, prefix_length = [], 0, None
    for start, end, is_focus in sorted([(s, e, False) for s, e in merged] +
                                     [(focus["start"], focus["end"], True)]):
        parts.append(text[cursor:start])
        if is_focus:
            prefix_length = sum(map(len, parts))
        parts.append(" FOCALVALUE " if is_focus else " OTHERVALUE ")
        cursor = end
    parts.append(text[cursor:])
    masked = "".join(parts)
    after = prefix_length + len(" FOCALVALUE ")
    return (masked[max(0, prefix_length - context_chars):prefix_length],
            masked[after:after + context_chars], masked)


class LexicalFeatures:
    def __init__(self, config=FeatureConfig()):
        if config.context_chars < 1 or config.hash_features < 1:
            raise ValueError("Feature budgets must be positive")
        self.config = config
        self.vectorizers = (
            HashingVectorizer(n_features=config.hash_features, analyzer="char", ngram_range=(3, 5),
                              alternate_sign=True, norm="l2", lowercase=True, dtype=np.float64),
            HashingVectorizer(n_features=config.hash_features, analyzer="word", ngram_range=(1, 2),
                              token_pattern=r"(?u)\b\w+\b", alternate_sign=True,
                              norm="l2", lowercase=True, dtype=np.float64),
        )

    def transform(self, documents):
        contexts, references = [], []
        for doc_index, document in enumerate(documents):
            if document.get("error"):
                continue
            for candidate_index, candidate in enumerate(document["candidates"]):
                contexts.append(masked_contexts(document["text"], document["candidates"], candidate,
                                                self.config.context_chars))
                references.append((doc_index, candidate_index))
        if not contexts:
            return csr_matrix((0, 6 * self.config.hash_features), dtype=np.float64), references
        # Each side/context and analyzer occupies its own feature namespace.
        matrix = hstack([vectorizer.transform([x[side] for x in contexts])
                         for side in range(3) for vectorizer in self.vectorizers], format="csr")
        return normalize(matrix, norm="l2", copy=False), references


def training_labels(rows, sidecars, documents, references):
    labels, keep = [], []
    gold = [{(x["start"], x["end"]): bool(x["eligible"]) for x in row["spans"]} for row in rows]
    for doc_index, candidate_index in references:
        span = documents[doc_index]["candidates"][candidate_index]
        key = (span["start"], span["end"])
        known = key in gold[doc_index] or sidecars[doc_index].get("candidate_annotations_complete") is True
        keep.append(known)
        labels.append(int(gold[doc_index].get(key, False)))
    return np.asarray(labels, dtype=np.int64), np.asarray(keep, dtype=bool)


def fit_control(matrix, labels, config, class_weight):
    if set(np.unique(labels)) != {0, 1}:
        raise ValueError("Both eligibility classes are required for this baseline")
    model = LogisticRegression(C=config.regularization_c, solver="liblinear", max_iter=config.max_iter,
                               tol=1e-4, random_state=config.seed, class_weight=class_weight)
    started = time.perf_counter()
    with threadpool_limits(limits=1), warnings.catch_warnings(record=True) as captured:
        warnings.simplefilter("always")
        model.fit(matrix, labels)
    return model, {"fit_seconds": time.perf_counter() - started,
                   "iterations": model.n_iter_.tolist(),
                   "warnings": [f"{x.category.__name__}: {x.message}" for x in captured]}


def predictions_from_probabilities(documents, references, probabilities):
    if len(references) != len(probabilities):
        raise ValueError("Candidate probability count mismatch")
    output = [{"id": doc["id"], "spans": [], "unresolved": doc["unresolved"],
               "window_count": doc["window_count"], "latency_ms": None,
               **({"error": doc["error"]} if doc.get("error") else {})} for doc in documents]
    for (doc_index, candidate_index), probability in zip(references, probabilities, strict=True):
        if not math.isfinite(float(probability)) or not 0 <= probability <= 1:
            raise ValueError("Eligibility probability must be finite in [0,1]")
        span = dict(documents[doc_index]["candidates"][candidate_index])
        span.update(eligibility_probability=float(probability), score=span["boundary_score"] * float(probability))
        output[doc_index]["spans"].append(span)
    for row in output:
        row["proposals"] = row["spans"] + row["unresolved"]
    return output


def checked_rows(path, split):
    rows = read_rows(path, {split})
    if not rows or len({x["id"] for x in rows}) != len(rows):
        raise ValueError("Rows must be nonempty with unique IDs")
    for row in rows:
        validate_row(row)
    return rows


def checked_sidecars(path, rows):
    sidecars = read_rows(path)
    by_id = {x["id"]: x for x in sidecars}
    if len(by_id) != len(sidecars) or set(by_id) != {x["id"] for x in rows}:
        raise ValueError("Evidence sidecars must join source IDs exactly")
    return [by_id[row["id"]] for row in rows]


def load_train_proposals(manifest_path, rows, data_sha256):
    import torch  # Deserializes existing CPU caches only; no model is loaded.
    manifest_path = Path(manifest_path)
    manifest = json.loads(manifest_path.read_text())
    contract = manifest["contract"]
    if contract["split"] != "train" or contract["input_sha256"] != data_sha256:
        raise ValueError("Frozen training cache is bound to a different data source")
    records = manifest["documents"]
    if len(records) != len(rows) or [x["id"] for x in records] != [x["id"] for x in rows]:
        raise ValueError("Frozen cache must match every ordered training ID")
    documents, counts = [], Counter()
    for index, (row, record) in enumerate(zip(rows, records, strict=True)):
        path = manifest_path.parent / record["file"]
        if path.parent != manifest_path.parent or sha256(path) != record["sha256"]:
            raise ValueError("Frozen training cache file hash mismatch")
        cache = torch.load(path, weights_only=True, map_location="cpu", mmap=True)
        if cache.get("error") or cache.get("text") != row["text"]:
            raise ValueError("Training cache failed or differs from the exact source")
        proposals = [x for x in cache["candidates"] if x.get("is_proposal") is True]
        counts["gold_injected_candidates_excluded"] += len(cache["candidates"]) - len(proposals)
        counts["complete_train_proposals"] += len(proposals)
        documents.append(proposal_document(row, {"id": row["id"], "spans": proposals,
            "unresolved": cache["unresolved"], "window_count": len(cache["windows"])}))
        if sha256(path) != record["sha256"]:
            raise ValueError("Frozen cache changed during loading")
        if (index + 1) % 1000 == 0:
            print(json.dumps({"loaded_cache_documents": index + 1}), flush=True)
    return documents, dict(counts)


def load_eval_proposals(path, rows):
    predictions = read_rows(path)
    by_id = {x["id"]: x for x in predictions}
    if len(by_id) != len(predictions) or set(by_id) - {x["id"] for x in rows}:
        raise ValueError("Duplicate or unexpected prediction IDs")
    return [proposal_document(row, by_id.get(row["id"],
                {"id": row["id"], "spans": [], "error": "missing_prediction"})) for row in rows]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--train", type=Path, required=True)
    parser.add_argument("--train-evidence", type=Path, required=True)
    parser.add_argument("--train-cache-manifest", type=Path, required=True)
    parser.add_argument("--eval", action="append", nargs=3, metavar=("NAME", "GOLD", "PROPOSALS"), required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    names = [x[0] for x in args.eval]
    if args.output.exists() or len(names) != len(set(names)) or any(not x.replace('-', '').replace('_', '').isalnum() for x in names):
        parser.error("Choose a new output directory and unique simple evaluation names")
    import sklearn
    config = FeatureConfig()
    frozen_paths = [args.train, args.train_evidence, args.train_cache_manifest, Path(__file__),
                    Path(__file__).with_name("evaluation.py"), Path(__file__).with_name("schema.py"),
                    *[Path(x) for _, gold, proposals in args.eval for x in (gold, proposals)]]
    frozen = {str(path): sha256(path) for path in frozen_paths}
    protocol = {"feature_config": asdict(config), "controls": ["unweighted", "balanced"],
                "threshold": .5, "score": "frozen boundary_score * logistic eligibility",
                "frozen_inputs": frozen, "sklearn_version": sklearn.__version__,
                "training_candidates": "Complete real frozen proposals only; injected gold candidates excluded",
                "comparison_limit": "Neural evidence heads also train on injected gold candidates; this baseline excludes those. Frozen encoder cost is shared, not eliminated.",
                "features": "Candidate-masked left/right256characters and entire message, separate char3-5 and word1-2 namespaces;32768hashed dimensions each, per-block and combined L2 normalization; no IDF or held-out fit",
                "limitations": "Lexical features do not explicitly bind distant statements to candidates; scores are not copy-risk calibration. One fixed setting; no development tuning. Raw inputs and predictions remain ignored."}
    write_json(args.output / "protocol.json", protocol)
    rows = checked_rows(args.train, "train")
    sidecars = checked_sidecars(args.train_evidence, rows)
    documents, counts = load_train_proposals(args.train_cache_manifest, rows, sha256(args.train))
    features = LexicalFeatures(config)
    matrix, references = features.transform(documents)
    labels, keep = training_labels(rows, sidecars, documents, references)
    matrix, labels = matrix[keep], labels[keep]
    counts.update(train_messages=len(rows), fitted_candidates=len(labels), positive_candidates=int(labels.sum()),
                  negative_candidates=int((labels == 0).sum()), unlabelled_candidates_excluded=int((~keep).sum()))
    write_json(args.output / "train-accounting.json", counts)
    models, fits = {}, {}
    for name, weight in [("unweighted", None), ("balanced", "balanced")]:
        models[name], fits[name] = fit_control(matrix, labels, config, weight)
        np.savez(args.output / f"{name}.npz", coefficients=models[name].coef_, intercept=models[name].intercept_, classes=models[name].classes_)
        print(json.dumps({"fit_control": name, **fits[name]}), flush=True)
    summaries = {}
    for name, gold_path, proposals_path in args.eval:
        eval_rows = checked_rows(gold_path, "dev")
        if {x["id"] for x in rows} & {x["id"] for x in eval_rows}:
            raise ValueError("Training and evaluation IDs overlap")
        eval_documents = load_eval_proposals(proposals_path, eval_rows)
        eval_matrix, eval_references = features.transform(eval_documents)
        summaries[name] = {}
        for control, model in models.items():
            probabilities = expit(np.asarray(eval_matrix @ model.coef_.T).ravel() + model.intercept_[0])
            predicted = predictions_from_probabilities(eval_documents, eval_references, probabilities)
            write_rows(args.output / f"{control}-{name}.jsonl", predicted)
            report = evaluate_predictions(eval_rows, predicted, threshold=.5)
            write_json(args.output / f"{control}-{name}.metrics.json", report)
            summaries[name][control] = report["summary"]
            print(json.dumps({"evaluation": name, "control": control, "summary": report["summary"]}), flush=True)
    if any(sha256(path) != expected for path, expected in frozen.items()):
        raise RuntimeError("A frozen source/input changed during the baseline run")
    write_json(args.output / "completion.json", {"complete": True, "source_and_inputs_unchanged": True,
               "training": counts, "fits": fits, "summaries": summaries,
               "model_hashes": {name: sha256(args.output / f"{name}.npz") for name in models}})


if __name__ == "__main__":
    main()
