from copy import deepcopy

import pytest
import torch

from otp_specialist.representation_probe import cached_pretrained_weights, clause_mask, fit_linear, select_clauses, status_metrics
from otp_specialist.schema import STATUSES


def example(status, scene="one", variant="base"):
    text = "🙂 Code 123456. A later note: " + status + "."
    start = text.index("123456")
    candidate = {"start": start, "end": start + 6, "status": status}
    note_start = text.index("A later")
    note = {"start": note_start, "end": len(text), "text": text[note_start:]}
    issue = {"start": 0, "end": note_start - 1, "text": text[:note_start - 1]}
    evidence = {**candidate, "support": [issue], "contradiction": [], "uncertainty": []}
    slot = "support" if status == "current" else "uncertainty" if status == "unresolved" else "contradiction"
    evidence[slot].append(note)
    return ({"id": f"{scene}-{status}-{variant}", "scene_id": scene, "family": "family-" + scene,
             "variant": variant, "text": text, "spans": [candidate]}, {"evidence": [evidence]})


def test_selection_uses_decision_clause_and_deduplicates_correlated_views():
    examples = [example(status, scene, variant) for status in STATUSES
                for scene in ("a", "b") for variant in ("base", "value_rename", "irrelevant_append")]
    selected, counts = select_clauses(examples, 8)
    assert selected == select_clauses(list(reversed(examples)), 8)[0]
    assert counts["selected_by_class"] == dict.fromkeys(STATUSES, 2)
    assert counts["available_by_class"] == dict.fromkeys(STATUSES, 2)
    assert counts["selected_scene_groups"] == 2
    for record in selected:
        assert record["id"].endswith("base")
        row = next(row for row, _ in examples if row["id"] == record["id"])
        assert row["text"][record["start"]:record["end"]].startswith("A later note:")
        assert "text" not in record


def test_selection_rejects_invalid_annotations_and_missing_classes():
    examples = [example(status) for status in STATUSES]
    bad = deepcopy(examples)
    bad[0][1]["evidence"][0]["support"][-1]["text"] = "wrong"
    with pytest.raises(ValueError, match="mismatch"):
        select_clauses(bad, 4)
    with pytest.raises(ValueError, match="Every status"):
        select_clauses(examples[:-1], 4)
    with pytest.raises(ValueError, match="multiple"):
        select_clauses(examples, 5)


def test_unicode_clause_intersection_ignores_padding_and_special_tokens():
    # Coordinates are Unicode characters: emoji occupies [0,1), not four bytes.
    bounds = torch.tensor([[[0, 0], [0, 1], [1, 3], [3, 5], [0, 0]],
                           [[0, 0], [3, 5], [5, 8], [0, 0], [0, 0]]])
    source_mask = torch.tensor([[False, True, True, True, False], [False, True, True, False, False]])
    mask = clause_mask(bounds, source_mask, 2, 5)
    assert mask.tolist() == [[False, False, True, True, False], [False, True, False, False, False]]
    with pytest.raises(ValueError, match="no source"):
        clause_mask(bounds, source_mask, 9, 10)


def test_linear_probe_standardizes_using_train_only_and_leaves_features_frozen():
    torch.set_num_threads(1)
    train = torch.eye(4).repeat(8, 1).requires_grad_()
    labels = torch.arange(4).repeat(8)
    dev = torch.eye(4) * 2
    report, fitted = fit_linear(train, labels, dev, torch.arange(4))
    assert report["dev"]["balanced_accuracy"] == 1
    assert report["train"]["accuracy"] == 1
    torch.testing.assert_close(fitted["mean"], train.detach().double().mean(0))
    torch.testing.assert_close(fitted["scale"], train.detach().double().std(0, unbiased=False))
    assert train.grad is None
    assert report["classifier_parameters"] == 20


def test_metrics_keep_every_class_and_reject_truncated_predictions():
    report = status_metrics([0, 0, 1, 2, 3], [0, 1, 1, 3, 3])
    assert report["examples"] == 5
    assert report["balanced_accuracy"] == pytest.approx(.625)
    assert report["per_class"]["example"]["recall"] == 0
    assert report["confusion_matrix"][2][3] == 1
    with pytest.raises(ValueError):
        status_metrics([0, 1], [0])
    with pytest.raises(ValueError, match="at least"):
        status_metrics([], [])


def test_cached_weight_provenance_handles_original_bin_release(monkeypatch, tmp_path):
    import huggingface_hub
    from huggingface_hub.errors import LocalEntryNotFoundError

    calls = []
    def resolve(model, filename, **kwargs):
        calls.append((filename, kwargs))
        if filename == "model.safetensors":
            raise LocalEntryNotFoundError("not cached")
        return str(tmp_path / filename)
    monkeypatch.setattr(huggingface_hub, "hf_hub_download", resolve)
    assert cached_pretrained_weights().name == "pytorch_model.bin"
    assert all(options["local_files_only"] for _, options in calls)
