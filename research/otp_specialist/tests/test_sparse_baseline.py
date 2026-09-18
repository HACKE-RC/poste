import json

import numpy as np
import pytest
from scipy.special import expit

from otp_specialist.experiment import sha256
from otp_specialist.sparse_baseline import (
    FeatureConfig, LexicalFeatures, fit_control, load_eval_proposals,
    load_train_proposals, masked_contexts, predictions_from_probabilities,
    proposal_document, training_labels,
)


def candidate(text, value, boundary=.9):
    start = text.index(value)
    return dict(start=start, end=start + len(value), text=value, boundary_score=boundary)


def document(text, values, identifier="sample"):
    return dict(id=identifier, text=text, candidates=[candidate(text, value) for value in values],
                unresolved=[], window_count=1, error=None)


def test_alpha_renaming_and_length_changes_do_not_change_features():
    first = document("Use 0042 for sign-in; ticket XY-7 remains a reference.", ["0042", "XY-7"])
    second = document("Use 雨٩-abcdef for sign-in; ticket Q remains a reference.", ["雨٩-abcdef", "Q"])
    features = LexicalFeatures(FeatureConfig(hash_features=1024))
    a, refs_a = features.transform([first])
    b, refs_b = features.transform([second])
    assert refs_a == refs_b and (a != b).nnz == 0
    assert (a[0] != a[1]).nnz > 0  # Focal occurrence context still matters.


def test_neural_purpose_status_and_semantic_scores_are_not_features():
    text = "Sign in with 0042."
    row = {"id": "sample", "text": text}
    original = {"id": "sample", "spans": [candidate(text, "0042") | {
        "score": .999, "purpose": "auth", "status": "current"}]}
    changed = {"id": "sample", "spans": [candidate(text, "0042") | {
        "score": .001, "purpose": "coupon", "status": "old"}]}
    assert proposal_document(row, original) == proposal_document(row, changed)


def test_occurrence_labels_and_incomplete_annotation_do_not_create_fake_negatives():
    text = "Old 0042; current 0042; extra 9999."
    a = candidate(text, "0042")
    start = text.index("0042", a["end"])
    b = dict(a, start=start, end=start + 4)
    extra = candidate(text, "9999")
    rows = [{"spans": [a | {"eligible": False}, b | {"eligible": True}]}]
    docs = [{"candidates": [a, b, extra]}]
    labels, keep = training_labels(rows, [{"candidate_annotations_complete": False}], docs,
                                   [(0, 0), (0, 1), (0, 2)])
    assert labels.tolist() == [0, 1, 0]
    assert keep.tolist() == [True, True, False]


def test_unresolved_is_never_promoted_and_boundary_factor_is_preserved():
    doc = document("Code 0042 then 9999.", ["0042"])
    doc["candidates"][0]["boundary_score"] = .4
    doc["unresolved"] = [candidate(doc["text"], "9999") | {"score": .9}]
    result = predictions_from_probabilities([doc], [(0, 0)], [1.0])[0]
    assert result["spans"][0]["score"] == .4
    assert len(result["spans"]) == 1 and len(result["unresolved"]) == 1
    assert len(result["proposals"]) == 2


def test_corrupted_source_and_duplicate_intervals_fail_closed():
    row = {"id": "sample", "text": "Code 0042"}
    span = candidate(row["text"], "0042")
    with pytest.raises(ValueError, match="exact"):
        proposal_document(row, {"id": "sample", "spans": [span | {"text": "other"}]})
    with pytest.raises(ValueError, match="Duplicate"):
        proposal_document(row, {"id": "sample", "spans": [span, span]})


def test_missing_prediction_remains_in_denominator(tmp_path):
    path = tmp_path / "predictions.jsonl"
    path.write_text('{"id":"one","spans":[]}\n')
    docs = load_eval_proposals(path, [{"id": "one", "text": "Nothing"}, {"id": "two", "text": "Anything"}])
    assert len(docs) == 2 and docs[1]["error"] == "missing_prediction"


def test_train_cache_is_hash_bound_and_excludes_injected_gold(tmp_path):
    import torch
    text = "Sign in 0042; other 9999."
    row = {"id": "one", "text": text}
    path = tmp_path / "000000.pt"
    torch.save({"text": text, "candidates": [candidate(text, "0042") | {"is_proposal": True},
                 candidate(text, "9999") | {"is_proposal": False}], "unresolved": [], "windows": [{}]}, path)
    manifest = tmp_path / "manifest.json"
    manifest.write_text(json.dumps({"contract": {"split": "train", "input_sha256": "input-hash"},
        "documents": [{"id": "one", "file": path.name, "sha256": sha256(path)}]}))
    docs, counts = load_train_proposals(manifest, [row], "input-hash")
    assert len(docs[0]["candidates"]) == 1 and counts["gold_injected_candidates_excluded"] == 1
    with pytest.raises(ValueError, match="different data"):
        load_train_proposals(manifest, [row], "changed-input")
    path.write_bytes(b"corrupted cache")
    with pytest.raises(ValueError, match="hash mismatch"):
        load_train_proposals(manifest, [row], "input-hash")


@pytest.mark.parametrize("class_weight", [None, "balanced"])
def test_logistic_control_learns_context_with_values_fully_masked(class_weight):
    docs, labels = [], []
    for i in range(16):
        value = str(1000 + i)
        positive = i % 2 == 0
        text = f"Please sign in with {value}." if positive else f"The coupon {value} gives a discount."
        docs.append(document(text, [value], str(i)))
        labels.append(int(positive))
    config = FeatureConfig(hash_features=1024, regularization_c=100.)
    features = LexicalFeatures(config)
    matrix, _ = features.transform(docs)
    model, fit = fit_control(matrix, np.asarray(labels), config, class_weight)
    probe, _ = features.transform([document("Please sign in with 雨-ABC.", ["雨-ABC"]),
                                   document("The coupon α٩ gives a discount.", ["α٩"])])
    probabilities = expit(np.asarray(probe @ model.coef_.T).ravel() + model.intercept_[0])
    assert probabilities[0] > .9 and probabilities[1] < .1
    assert fit["iterations"][0] > 0
