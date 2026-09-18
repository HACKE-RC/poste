"""Oracle-candidate status prediction from character categories and geometry.

This deliberately excludes words, semantic encoders, rationale coordinates,
other candidate annotations and row metadata from the feature function. Strong
results expose structural shortcuts in the synthetic corpus, not OTP quality.
"""

from __future__ import annotations

import argparse
from collections import Counter
import hashlib
from importlib.metadata import version
import json
import math
from pathlib import Path
import pickle
import unicodedata

import torch

from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .representation_probe import fit_linear, status_metrics
from .schema import STATUSES


SCOPES = ("document", "candidate", "prefix", "suffix", "left32", "right32")
CATEGORIES = ("whitespace", "decimal", "uppercase", "lowercase", "other_letter",
              "punctuation", "symbol", "non_ascii", "newline")
SCALARS = ("log_document_characters", "log_document_utf8_bytes", "candidate_start_fraction",
           "candidate_end_fraction", "log_prefix_characters", "log_suffix_characters", "log_candidate_characters")
FEATURE_NAMES = SCALARS + tuple(f"{scope}.{stat}" for scope in SCOPES
                               for stat in ("log_characters",) + tuple(f"fraction_{c}" for c in CATEGORIES))
TREE_CONFIG = {"loss": "log_loss", "learning_rate": .1, "max_iter": 100, "max_leaf_nodes": 7,
               "max_depth": None, "min_samples_leaf": 20, "l2_regularization": 0., "max_features": 1.,
               "max_bins": 255, "categorical_features": None, "early_stopping": False,
               "class_weight": None, "random_state": 17}


def character_categories(char):
    category = unicodedata.category(char)
    return (char.isspace(), char.isdecimal(), char.isupper(), char.islower(),
            char.isalpha() and not (char.isupper() or char.islower()),
            category.startswith("P"), category.startswith("S"), ord(char) > 127, char == "\n")


def extract_features(text, start, end):
    """Only source text and one oracle interval enter; no word identities."""
    if not isinstance(text, str) or not 0 <= start < end <= len(text):
        raise ValueError("A nonempty exact Unicode candidate interval is required")
    n = len(text)
    features = [math.log1p(n), math.log1p(len(text.encode("utf-8"))), start / n, end / n,
                math.log1p(start), math.log1p(n - end), math.log1p(end - start)]
    scopes = (text, text[start:end], text[:start], text[end:], text[max(0, start - 32):start], text[end:end + 32])
    for scope in scopes:
        counts = [0] * len(CATEGORIES)
        for char in scope:
            for index, member in enumerate(character_categories(char)):
                counts[index] += int(member)
        features.append(math.log1p(len(scope)))
        features.extend(count / max(1, len(scope)) for count in counts)
    if len(features) != len(FEATURE_NAMES) or not all(math.isfinite(value) for value in features):
        raise ValueError("Structural feature contract failed")
    return features


def collect_occurrences(rows):
    """All gold occurrences retained; labels are targets, metadata is audit only."""
    features, labels, occurrences = [], [], []
    seen = set()
    for row in rows:
        if row["id"] in seen:
            raise ValueError("Duplicate message ID")
        seen.add(row["id"])
        intervals = set()
        for span in row["spans"]:
            start, end = span["start"], span["end"]
            if row["text"][start:end] != span["text"] or (start, end) in intervals:
                raise ValueError("Gold occurrence must be unique and source-exact")
            intervals.add((start, end))
            features.append(extract_features(row["text"], start, end))
            labels.append(STATUSES.index(span["status"]))
            occurrences.append({"id": row["id"], "start": start, "end": end})
    if not features:
        raise ValueError("At least one oracle occurrence is required")
    return torch.tensor(features, dtype=torch.float64), torch.tensor(labels), occurrences


def source_hashes():
    return {name: sha256(Path(__file__).with_name(name))
            for name in ("structural_probe.py", "representation_probe.py", "schema.py", "experiment.py")}


def protocol(data, output):
    """Freeze exact features/classifiers and input identities before any fit."""
    return {"scope": "Metadata-only status shortcut probe; gold candidate intervals are privileged, not extraction",
            "seed": 17, "feature_names": list(FEATURE_NAMES), "feature_count": len(FEATURE_NAMES),
            "feature_rules": "Seven scalars followed by each scope's log character length and category fractions; Unicode character offsets; local scopes have32characters; category memberships may overlap; empty scopes use denominator1.",
            "forbidden_inputs": ["word or exact character identity", "labels as features", "family", "scene", "view",
                                 "mode", "rationale locations", "number or positions of other gold candidates"],
            "linear": {"implementation": "representation_probe.fit_linear", "standardization": "train-only mean/std",
                       "initialization": "zero", "dtype": "float64", "optimizer": "full-batch LBFGS strong_wolfe",
                       "max_iter": 100, "regularization": .001, "class_weight": None},
            "boosted_tree": TREE_CONFIG, "baseline": "Most frequent training status; ties follow fixed class order",
            "class_order": list(STATUSES), "no_dev_tuning": True, "no_encoder_or_model_API_calls": True,
            "data_sha256": {split: sha256(data / f"{split}.jsonl") for split in ("train", "dev")},
            "source_sha256": source_hashes(), "output": str(output), "code_state": code_state(),
            "versions": {name: version(name) for name in ("torch", "scikit-learn", "numpy")},
            "correlation_note": "All four views and multiple occurrences retained. Samples are correlated by scene and phrase family; no iid confidence claim. The development phrase families differ but share generator mechanisms."}


def run_probe(data, output, *, expected_train=5536, expected_dev=592):
    from sklearn.ensemble import HistGradientBoostingClassifier
    from threadpoolctl import threadpool_limits

    data, output = Path(data), Path(output)
    if output.exists():
        raise ValueError("Preserve previous structural probe attempts")
    torch.set_num_threads(2); torch.manual_seed(17)
    frozen = protocol(data, output)
    frozen["expected_occurrences"] = {"train": expected_train, "dev": expected_dev}
    output.mkdir(parents=True)
    write_json(output / "protocol.json", frozen)
    protocol_hash = sha256(output / "protocol.json")
    # No fit has occurred above. Both splits retain every annotated occurrence.
    rows = {split: read_rows(data / f"{split}.jsonl", {split}) for split in ("train", "dev")}
    for key in ("id", "scene_id", "family"):
        if {row[key] for row in rows["train"]} & {row[key] for row in rows["dev"]}:
            raise ValueError("Training/development group overlap")
    tensors = {split: collect_occurrences(values) for split, values in rows.items()}
    if len(tensors["train"][1]) != expected_train or len(tensors["dev"][1]) != expected_dev:
        raise ValueError("All-occurrence denominator differs from the frozen contract")
    inventory = {split: {"messages": len(values), "occurrences": len(tensors[split][1]),
                         "scenes": len({row["scene_id"] for row in values}),
                         "families": len({row["family"] for row in values}),
                         "status_counts": dict(Counter(STATUSES[y] for y in tensors[split][1].tolist())),
                         "features_sha256": hashlib.sha256(tensors[split][0].numpy().tobytes()).hexdigest(),
                         "labels_sha256": hashlib.sha256(tensors[split][1].numpy().tobytes()).hexdigest()}
                 for split, values in rows.items()}
    write_json(output / "inventory-before-fit.json", inventory)
    train, labels, train_ids = tensors["train"]; dev, dev_labels, dev_ids = tensors["dev"]
    majority = int(torch.bincount(labels, minlength=len(STATUSES)).argmax())
    report = {"complete": False, "protocol_sha256": protocol_hash, "inventory": inventory,
              "majority_status": STATUSES[majority], "classifiers": {"majority": {
                  split: status_metrics(tensors[split][1].tolist(), [majority] * len(tensors[split][1]))
                  for split in ("train", "dev")}}}
    linear, state = fit_linear(train, labels, dev, dev_labels, regularization=.001, max_iter=100)
    linear_dev = linear.pop("dev_predictions")
    with torch.no_grad():
        standardized = (train - state["mean"]) / state["scale"]
        logits = standardized @ state["state_dict"]["weight"].T + state["state_dict"]["bias"]
        linear_train = logits.argmax(-1).tolist()
    report["classifiers"]["linear"] = linear
    torch.save(state, output / "linear-state.pt")
    with threadpool_limits(limits=2):
        tree = HistGradientBoostingClassifier(**TREE_CONFIG)
        tree.fit(train.numpy(), labels.numpy())
        tree_predictions = {"train": tree.predict(train.numpy()).tolist(), "dev": tree.predict(dev.numpy()).tolist()}
    report["classifiers"]["boosted_tree"] = {split: status_metrics(tensors[split][1].tolist(), prediction)
                                             for split, prediction in tree_predictions.items()}
    report["classifiers"]["boosted_tree"]["iterations"] = int(tree.n_iter_)
    with (output / "tree-state.pkl").open("wb") as handle:
        pickle.dump(tree, handle, protocol=5)
    for split, linear_predictions, identifiers in (("train", linear_train, train_ids), ("dev", linear_dev, dev_ids)):
        predictions = [{**item, "gold_status": STATUSES[int(tensors[split][1][i])],
                        "majority": STATUSES[majority], "linear": STATUSES[linear_predictions[i]],
                        "boosted_tree": STATUSES[tree_predictions[split][i]]}
                       for i, item in enumerate(identifiers)]
        write_rows(output / f"{split}-predictions.jsonl", predictions)
    report["complete"] = (source_hashes() == frozen["source_sha256"] and sha256(output / "protocol.json") == protocol_hash
                          and all(sha256(data / f"{split}.jsonl") == frozen["data_sha256"][split] for split in rows))
    report["artifacts_sha256"] = {name: sha256(output / name) for name in
                                 ("linear-state.pt", "tree-state.pkl", "train-predictions.jsonl", "dev-predictions.jsonl", "inventory-before-fit.json")}
    report["limitations"] = [frozen["correlation_note"],
                             "Gold candidate positions are privileged; this is not proposal generation or deployment performance.",
                             "Strong status prediction from these features demonstrates exploitable structural correlations, not their use by any trained OTP model.",
                             "Weak prediction would not prove absence of all shortcuts; only two fixed classifiers and these67features are tested.",
                             "No official/public/locked benchmark, weak teacher rows, semantic features or rationale locations were accessed."]
    write_json(output / "report.json", report)
    if not report["complete"]:
        raise RuntimeError("Structural probe provenance changed; all attempted artifacts preserved")
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    report = run_probe(args.data, args.output)
    print(json.dumps({name: {split: result[split] for split in ("train", "dev")}
                      for name, result in report["classifiers"].items()}))


if __name__ == "__main__":
    main()
