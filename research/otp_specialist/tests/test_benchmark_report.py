import json
import subprocess
import sys

import pytest

from otp_specialist.benchmark_report import generate_report, paired_cluster_difference


def gold(identifier, *, codes=("1234",), group="a"):
    text = "Codes 1234 and 5678"
    spans = [dict(start=text.index(code), end=text.index(code) + len(code), text=code,
                  purpose="auth", status="current", eligible=True) for code in codes]
    return dict(id=identifier, text=text, spans=spans, family=group, split="dev", tags=["unit"])


def prediction(row, codes=("1234",)):
    return dict(id=row["id"], spans=[dict(start=row["text"].index(code),
                                        end=row["text"].index(code) + len(code), text=code, score=.9)
                                   for code in codes])


def test_identical_pairs_have_zero_observed_difference_without_equivalence_claim():
    correct = [True, False, True, False]
    result = paired_cluster_difference(correct, correct, ["a", "a", "b", "b"], samples=200, seed=31)
    assert result["point_difference"] == 0
    assert result["interval"] == [0, 0]
    assert result["candidate_wins"] == result["reference_wins"] == 0
    assert result["paired_messages"] == 4 and result["clusters"] == 2
    assert result["degenerate"]
    assert any("does not establish" in note for note in result["notes"])
    assert result == paired_cluster_difference(correct, correct, ["a", "a", "b", "b"], samples=200, seed=31)


def test_correlated_views_are_resampled_together_not_as_independent_rows():
    reference, candidate = [False] * 40, [True] * 20 + [False] * 20
    clustered = paired_cluster_difference(reference, candidate, ["a"] * 20 + ["b"] * 20, samples=4000)
    rowwise = paired_cluster_difference(reference, candidate, [str(i) for i in range(40)], samples=4000)
    assert clustered["point_difference"] == rowwise["point_difference"] == .5
    assert clustered["interval"] == [0, 1]
    assert rowwise["interval"][1] - rowwise["interval"][0] < 1
    assert clustered["clusters"] == 2


def test_unequal_clusters_keep_message_weighted_estimand():
    result = paired_cluster_difference([False] * 10, [True] * 9 + [False], ["large"] * 9 + ["small"], samples=500)
    assert result["point_difference"] == .9  # Not the unweighted cluster mean .5.
    assert result["cluster_size_range"] == [1, 9]


def test_missing_rows_models_and_prediction_order_keep_complete_denominator():
    rows = [gold("positive", group="a"), gold("negative", codes=(), group="b")]
    preds = {"dev": {"reference": [prediction(rows[1], ()), prediction(rows[0])],
                     "partial": [prediction(rows[0])]}}
    result = generate_report({"dev": rows}, preds, reference="reference", models=["absent"], bootstrap_samples=100)
    models = result["datasets"]["dev"]["models"]
    assert models["reference"]["summary"]["correct_actions"] == 2
    assert "single_action_zero_error_upper95" not in models["reference"]["summary"]
    assert models["partial"]["summary"]["messages"] == 2
    assert models["partial"]["summary"]["correct_actions"] == 1
    assert models["partial"]["summary"]["failure_messages"] == 1
    assert models["partial"]["accounting"]["missing_gold_ids"] == 1
    assert models["absent"]["summary"]["correct_actions"] == 0
    assert models["absent"]["summary"]["failure_messages"] == 2
    assert not models["absent"]["prediction_artifact_available"]
    differences = {item["candidate"]: item for item in result["datasets"]["dev"]["comparisons"]}
    assert differences["partial"]["point_difference"] == -.5
    assert differences["absent"]["point_difference"] == -1


def test_partial_group_column_falls_back_for_entire_dataset_and_discloses_limits():
    rows = [gold("x", group="same-family"), gold("y", group="same-family")]
    rows[0]["independent_group"] = "one-view"
    result = generate_report({"dev": rows}, {}, reference="none", models=["also-none"], bootstrap_samples=20)
    dataset = result["datasets"]["dev"]
    assert dataset["grouping"]["used_field"] == "family"
    assert dataset["grouping"]["fallback_to_family"]
    assert dataset["comparisons"][0]["clusters"] == 1
    assert dataset["comparisons"][0]["interval"] is None
    assert not dataset["grouping"]["independence_established"]


def test_supplied_groups_and_separate_datasets_preserve_pair_availability():
    rows = [gold("same-id", group="shared-family"), gold("second", group="shared-family")]
    for index, row in enumerate(rows):
        row["source_conversation"] = index
    result = generate_report({"first": rows, "second": rows},
                             {"first": {"m": [prediction(row) for row in rows]}},
                             reference="m", group_field="source_conversation", bootstrap_samples=20)
    first, second = result["datasets"]["first"], result["datasets"]["second"]
    assert first["grouping"]["clusters"] == 2
    assert first["grouping"]["used_field"] == "source_conversation"
    assert not first["grouping"]["fallback_to_family"]
    assert first["models"]["m"]["summary"]["correct_actions"] == 2
    assert second["models"]["m"]["summary"]["failure_messages"] == 2


def test_zero_groups_produce_no_inference_and_invalid_pairing_fails():
    result = paired_cluster_difference([], [], [], samples=20)
    assert result["status"] == "no_groups" and result["interval"] is None
    assert result["point_difference"] is None and result["bootstrap_samples"] == 0
    result = generate_report({"empty": []}, {}, reference="a", models=["b"], bootstrap_samples=20)
    assert result["datasets"]["empty"]["models"]["a"]["summary"]["messages"] == 0
    with pytest.raises(ValueError, match="equal lengths"):
        paired_cluster_difference([True], [], ["a"])
    with pytest.raises(ValueError, match="booleans"):
        paired_cluster_difference([True], [float("nan")], ["a"])


def test_copy_picker_errors_and_orphan_predictions_are_reported():
    rows = [gold("multi", codes=("1234", "5678")), gold("single", group="b")]
    preds = [prediction(rows[0]), prediction(rows[1], ("1234", "5678")), {"id": "orphan", "spans": []}]
    result = generate_report({"dev": rows}, {"dev": {"m": preds}}, reference="m", bootstrap_samples=20)
    model = result["datasets"]["dev"]["models"]["m"]
    assert model["summary"]["wrong_copy_actions"] == 1
    assert model["summary"]["wrong_picker_actions"] == 1
    assert model["summary"]["gold_picker_errors"] == 1
    assert model["summary"]["copy_instead_of_picker"] == 1
    assert model["slices"]["tags"]["unit"]["wrong_picker_actions"] == 1
    assert model["run_errors"][0]["error"] == "unknown_prediction_id"


def test_cli_missing_file_counts_as_failed_model_and_saves_hashes(tmp_path):
    gold_path, predictions_path, output = [tmp_path / name for name in ("gold.jsonl", "predictions.jsonl", "report.json")]
    row = gold("one")
    gold_path.write_text(json.dumps(row) + "\n")
    predictions_path.write_text(json.dumps(prediction(row)) + "\n")
    subprocess.run([sys.executable, "-m", "otp_specialist.benchmark_report",
                    "--gold", f"dev={gold_path}", "--predictions", f"dev:good={predictions_path}",
                    "--predictions", f"dev:missing={tmp_path / 'absent.jsonl'}", "--reference", "good",
                    "--bootstrap-samples", "20", "--output", str(output)], check=True)
    result = json.loads(output.read_text())
    assert result["datasets"]["dev"]["models"]["missing"]["summary"]["failure_messages"] == 1
    assert result["provenance"]["sources"]["gold"]["dev"]["sha256"]
    assert not result["provenance"]["sources"]["predictions"]["dev:missing"]["available"]
    before = gold_path.read_bytes()
    attempted_overwrite = subprocess.run(
        [sys.executable, "-m", "otp_specialist.benchmark_report", "--gold", f"dev={gold_path}",
         "--reference", "good", "--output", str(gold_path)], capture_output=True, text=True)
    assert attempted_overwrite.returncode != 0
    assert "must not overwrite" in attempted_overwrite.stderr
    assert gold_path.read_bytes() == before
