import copy
import json
from pathlib import Path

import pytest

from otp_specialist import encoder_expansion_evaluate as module
from otp_specialist.experiment import sha256


def protocol():
    return json.loads((Path(__file__).parents[1] / "experiments/encoder_expansion_v7.json").read_text())


def test_protocol_freezes_four_models_loss_weights_and_advancement_floors():
    item = protocol()
    module.validate_protocol(item)
    for section, key, value in (("evaluation", "expected_new_predictions", 3248),
                                ("training", "updates", 250), ("training", "purpose_kl_temperature", 1.)):
        bad = copy.deepcopy(item)
        bad[section][key] = value
        with pytest.raises(ValueError, match="contract"):
            module.validate_protocol(bad)
    for section, key in (("advancement_gate", "natural_actions_min"), ("advancement_gate", "paired_net_wins_min")):
        bad = copy.deepcopy(item)
        bad["evaluation"][section][key] -= 1
        with pytest.raises(ValueError, match="contract"):
            module.validate_protocol(bad)


def passing_summaries():
    summaries = {}
    for profile in module.PROFILES:
        summaries[profile] = {}
        for arm in module.ARMS:
            summaries[profile][arm] = {
                name: {"correct_actions": count, "correct_positive_actions": 60,
                       "wrong_nonempty_actions": 15, "no_code_false_positives": 10, "proposal_recall": 1.}
                for name, count in (("natural-dev", 98 if arm == module.ARMS[0] else 102),
                                    ("v2-dev1024", 1000), ("evidence-dev", 201), ("mechanism", 33))}
    return summaries, {name: {"proposal_recall": 1.} for name in module.DATASETS}


def test_no_retention_expanded_is_eligible_and_exact_tie_prefers_it():
    summaries, frozen = passing_summaries()
    result = module.advancement(summaries, frozen, True)
    assert result["passing_profiles"] == list(module.PROFILES)
    assert result["selected_development_profile"] == "no_retention"
    summaries["purpose_kl_boundary_ce"]["expanded_teacher"]["natural-dev"]["correct_actions"] = 103
    assert module.advancement(summaries, frozen, True)["selected_development_profile"] == "purpose_kl_boundary_ce"


@pytest.mark.parametrize("arm,dataset,key,value", [
    ("expanded_teacher", "natural-dev", "correct_actions", 101),
    ("old_teacher_control", "natural-dev", "correct_actions", 99),
    ("expanded_teacher", "natural-dev", "correct_positive_actions", 59),
    ("expanded_teacher", "natural-dev", "wrong_nonempty_actions", 16),
    ("expanded_teacher", "natural-dev", "no_code_false_positives", 11),
    ("old_teacher_control", "natural-dev", "wrong_nonempty_actions", 14),
    ("old_teacher_control", "natural-dev", "no_code_false_positives", 9),
    ("expanded_teacher", "v2-dev1024", "correct_actions", 999),
    ("expanded_teacher", "evidence-dev", "correct_actions", 200),
    ("expanded_teacher", "mechanism", "correct_actions", 32),
    ("old_teacher_control", "evidence-dev", "proposal_recall", .99),
    ("expanded_teacher", "mechanism", "proposal_recall", None),
])
def test_each_absolute_relative_and_both_arm_proposal_gate_blocks(arm, dataset, key, value):
    summaries, frozen = passing_summaries()
    for profile in module.PROFILES:
        summaries[profile][arm][dataset][key] = value
    result = module.advancement(summaries, frozen, True)
    assert result["passing_profiles"] == [] and result["selected_development_profile"] is None
    assert all(not item["all_passed"] for item in result["prospective_gates"].values())


def test_processing_failure_blocks_both_profiles_without_changing_scores():
    summaries, frozen = passing_summaries()
    before = copy.deepcopy(summaries)
    result = module.advancement(summaries, frozen, False)
    assert summaries == before
    assert result["selected_development_profile"] is None
    assert all(not v["gates"]["processing_complete"]["passed"] for v in result["prospective_gates"].values())


def test_factorial_uses_four_new_cells_and_exact_actions():
    span = {"start": 2, "end": 4, "text": "é９", "purpose": "auth", "status": "current", "eligible": True}
    row = {"id": "a", "text": "x é９ z", "spans": [span]}
    correct = [{"id": "a", "spans": [{**span, "score": .9}], "proposals": [{**span, "score": .9}]}]
    wrong = [{"id": "a", "spans": [], "proposals": [{**span, "score": .1}]}]
    datasets = {name: ([row], {}) for name in module.DATASETS}
    lengths = {name: {"a": 6} for name in datasets}
    predictions = {(p, a, d): copy.deepcopy(correct if p == "purpose_kl_boundary_ce" and a == "expanded_teacher" else wrong)
                   for p in module.PROFILES for a in module.ARMS for d in datasets}
    references = {"frozen": {("audited_teacher_auxiliary", d): correct for d in datasets}}
    result = module.aggregate(datasets, predictions, references, lengths, True)
    effect = result["factorial"]["natural-dev"]["correct_actions"]
    assert effect == {"data_main_difference": .5, "retention_main_difference": .5, "interaction_difference": 1}
    pair = result["matched_data_arms"]["purpose_kl_boundary_ce"]["natural-dev"]["all"]["paired"]
    assert pair["candidate_only_correct"] == 1 and pair["reference_only_correct"] == 0
    assert result["selected_development_profile"] is None


def test_preflight_never_loads_a_model(monkeypatch, tmp_path):
    monkeypatch.setattr(module, "prepare", lambda *args: ({}, dict.fromkeys(range(4)), {}, {}, {}))
    monkeypatch.setattr(module, "load_checkpoint", lambda *args: pytest.fail("preflight called model loader"))
    result = module.run(tmp_path, tmp_path / "out", tmp_path / "protocol", tmp_path / "training", preflight_only=True)
    assert result["model_calls"] == 0 and result["expected_new_predictions"] == 6496
    assert not (tmp_path / "out").exists()


def test_training_failure_prevents_any_development_read(monkeypatch, tmp_path):
    def fail(*args):
        raise ValueError("four finals incomplete")
    monkeypatch.setattr(module, "capture_training", fail)
    monkeypatch.setattr(module, "capture_controls", lambda *args: pytest.fail("development read before training gate"))
    with pytest.raises(ValueError, match="four finals"):
        module.run(tmp_path, tmp_path / "out", tmp_path / "protocol", tmp_path / "training", preflight_only=True)
    failure = json.loads((tmp_path / "out/preflight-failure.json").read_text())
    assert failure["model_calls"] == 0 and not failure["complete"]


def test_global_gate_rejects_partial_canary_or_unbound_models(tmp_path):
    pp, cp = tmp_path / "protocol.json", tmp_path / "config.json"
    pp.write_text(json.dumps(protocol()))
    config = {"recipe": module.data.RECIPE, "profiles": list(module.PROFILES), "arms": list(module.ARMS),
              "steps": 1000, "execution_only_canary": False, "training_budget_seconds": 1200,
              "protocol_sha256": sha256(pp), "determinism": module.retention.DETERMINISM}
    cp.write_text(json.dumps(config))
    complete = {"complete": True, "sources_unchanged": True, "inputs_unchanged": True,
                "execution_only_canary": False, "development_evaluation_performed": False,
                "config_sha256": sha256(cp), "protocol_sha256": sha256(pp), "completed_models": 4,
                "profiles": {p: {"checkpoints": {a: "bound" for a in module.ARMS}} for p in module.PROFILES},
                "training_seconds": 200., "determinism": module.retention.DETERMINISM}
    module.validate_global(config, complete, pp, cp)
    for field, value in (("complete", False), ("completed_models", 3), ("training_seconds", float("nan")),
                         ("training_seconds", 1200.), ("execution_only_canary", True),
                         ("protocol_sha256", "changed"), ("sources_unchanged", False)):
        with pytest.raises(ValueError, match="four"):
            module.validate_global(config, {**complete, field: value}, pp, cp)
    bad = copy.deepcopy(complete)
    bad["profiles"]["no_retention"]["checkpoints"].pop("expanded_teacher")
    with pytest.raises(ValueError, match="four"):
        module.validate_global(config, bad, pp, cp)


def step_records():
    common = [{"id": f"c{i}"} for i in range(12)]
    auxiliary = [{"id": f"a{i}"} for i in range(4)]
    cohorts = {"common_replay": common, "expanded_teacher": auxiliary}
    orders = {key: [list(range(len(rows))) for _ in range(1000)] for key, rows in cohorts.items()}
    norms = {"block5": .2, "block6": .3, "head": .5}
    steps = [{"step": i + 1, "source_ids": [r["id"] for r in common + auxiliary], "loss": .5,
              "gradient_norms": copy.deepcopy(norms),
              "components": {"task": .2, "purpose_kl": .1, "boundary_ce": .2, "weighted_total": .5}}
             for i in range(1000)]
    record = {"training_loss": [.5] * 1000, "gradient_norms": [copy.deepcopy(norms) for _ in range(1000)],
              "common_exposure": {"documents": 12000, "row_visits": {r["id"]: 1000 for r in common}},
              "auxiliary_exposure": {"documents": 4000, "row_visits": {r["id"]: 1000 for r in auxiliary}}}
    return record, steps, cohorts, orders


@pytest.mark.parametrize("mutation", ["missing", "source", "loss", "nonfinite", "gradient", "exposure"])
def test_full_history_source_exposure_and_objective_accounting(mutation):
    record, steps, cohorts, orders = step_records()
    module.validate_steps(record, steps, cohorts, orders, "purpose_kl_boundary_ce", "expanded_teacher")
    if mutation == "missing":
        steps.pop()
    elif mutation == "source":
        steps[500]["source_ids"][0] = "unadmitted"
    elif mutation == "loss":
        steps[500]["components"]["purpose_kl"] = .2
    elif mutation == "nonfinite":
        steps[500]["components"]["task"] = float("nan")
    elif mutation == "gradient":
        steps[500]["gradient_norms"]["block5"] = 0.
    else:
        record["auxiliary_exposure"]["row_visits"]["a0"] -= 1
    with pytest.raises(ValueError):
        module.validate_steps(record, steps, cohorts, orders, "purpose_kl_boundary_ce", "expanded_teacher")
