from copy import deepcopy
import json
import math

import pytest
import torch

from otp_specialist.experiment import write_rows
from otp_specialist.structural_probe import FEATURE_NAMES, collect_occurrences, extract_features, run_probe


def test_categories_unicode_offsets_and_empty_prefix_are_finite():
    text = "é2 Α!\n"
    result = dict(zip(FEATURE_NAMES, extract_features(text, 0, 2), strict=True))
    assert len(result) == 67
    assert all(math.isfinite(value) for value in result.values())
    assert result["candidate.fraction_non_ascii"] == .5
    assert result["candidate.fraction_decimal"] == .5
    assert result["prefix.log_characters"] == 0
    assert result["prefix.fraction_whitespace"] == 0
    assert result["candidate_end_fraction"] == 2 / len(text)
    assert result["log_document_utf8_bytes"] == math.log1p(len(text.encode()))


def test_no_word_identity_and_no_candidate_literal_identity():
    # Every replacement retains length, character category and UTF8 length.
    left, right = "Code α12 is old!", "Abcd β98 uv xyz!"
    assert extract_features(left, 5, 8) == extract_features(right, 5, 8)


def test_labels_metadata_rationales_and_other_candidate_count_do_not_enter_features():
    row = {"id": "one", "text": "Code12 and34", "spans": [{"start": 4, "end": 6, "text": "12", "status": "old"}],
           "family": "train", "variant": "base", "scene_id": "scene"}
    features, targets, _ = collect_occurrences([row])
    changed = deepcopy(row)
    changed.update(family="dev", variant="status_flip", scene_id="unrelated", rationale=[{"start": 0, "end": 4}])
    changed["spans"][0].update(status="current", purpose="reference", eligible=False)
    changed["spans"].append({"start": 10, "end": 12, "text": "34", "status": "example"})
    other, new_targets, _ = collect_occurrences([changed])
    torch.testing.assert_close(features[0], other[0], rtol=0, atol=0)
    assert targets[0] != new_targets[0]


def test_invalid_or_duplicate_gold_is_not_silently_dropped():
    with pytest.raises(ValueError):
        extract_features("code", 1, 1)
    with pytest.raises(ValueError):
        collect_occurrences([])
    row = {"id": "one", "text": "12", "spans": [{"start": 0, "end": 2, "text": "wrong", "status": "old"}]}
    with pytest.raises(ValueError, match="source-exact"):
        collect_occurrences([row])
    row["spans"][0]["text"] = "12"
    with pytest.raises(ValueError, match="Duplicate"):
        collect_occurrences([row, row])


def test_exact_protocol_and_inventory_exist_before_first_fit(tmp_path, monkeypatch):
    pytest.importorskip("sklearn", reason="The optional baseline extra supplies the tree classifier")
    from otp_specialist.structural_probe import fit_linear
    data = tmp_path / "data"; data.mkdir()
    for split in ("train", "dev"):
        rows = [{"id": f"{split}{i}", "scene_id": f"{split}{i}", "family": split, "split": split,
                 "text": f"Code {i}.", "spans": [{"start": 5, "end": 6, "text": str(i), "status": status}]}
                for i, status in enumerate(("current", "old", "example", "unresolved"))]
        write_rows(data / f"{split}.jsonl", rows)
    output = tmp_path / "run"
    def checked(*args, **kwargs):
        protocol = json.loads((output / "protocol.json").read_text())
        assert protocol["feature_names"] == list(FEATURE_NAMES)
        assert protocol["boosted_tree"]["early_stopping"] is False
        assert protocol["expected_occurrences"] == {"train": 4, "dev": 4}
        assert (output / "inventory-before-fit.json").exists()
        return fit_linear(*args, **kwargs)
    monkeypatch.setattr("otp_specialist.structural_probe.fit_linear", checked)
    result = run_probe(data, output, expected_train=4, expected_dev=4)
    assert result["complete"]
    assert result["classifiers"]["majority"]["dev"]["balanced_accuracy"] == .25
    assert result["classifiers"]["boosted_tree"]["iterations"] == 100
    assert len((output / "dev-predictions.jsonl").read_text().splitlines()) == 4
    with pytest.raises(ValueError, match="Preserve"):
        run_probe(data, output)
