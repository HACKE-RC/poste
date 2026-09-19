"""Continuation bookkeeping and saved-score tensors; no encoder calls."""
from copy import deepcopy
import json
from pathlib import Path

import pytest
import torch

from otp_specialist import semantic_qa_interaction_train as module
from otp_specialist.semantic_nli_train import select_exposures
from otp_specialist.semantic_span_pointer import PointerOutput


def rows():
    return [{"id": str(i), "source_input_ids": [1] * (i + 2),
             "query_input_ids": [1] * (i + 1), "is_impossible": bool(i % 2)} for i in range(5)]


def test_exact_continuation_crosses_shuffle_boundary_without_reset():
    data = rows()
    full = [{"step": b["step"], "ids": [r["id"] for r in b["rows"]]}
            for b in select_exposures(data, updates=7, batch_size=2, seed=239)]
    continuation = module.continued_batches(data, full[:3], updates=4, batch_size=2, seed=239)
    assert continuation == [{"step": i + 1, "original_step": i + 4, "ids": b["ids"]}
                            for i, b in enumerate(full[3:])]
    bad = deepcopy(full[:3])
    bad[1]["ids"].reverse()
    with pytest.raises(ValueError, match="prefix"):
        module.continued_batches(data, bad, updates=4, batch_size=2, seed=239)
    with pytest.raises(ValueError, match="prefix"):
        module.continued_batches(data, [], updates=4, batch_size=2, seed=239)


def test_exposure_and_attention_work_counts_padding_separately():
    data = {r["id"]: r for r in rows()}
    work = module.exposure_counts([{"ids": ["0", "2"]}, {"ids": ["0", "1"]}], data)
    assert work == {"source_tokens": 11, "query_tokens": 7, "padded_tokens": 24,
                    "padded_source_tokens": 14, "source_memory_pairs_per_attention_head": 22,
                    "padded_source_memory_pairs_per_attention_head": 36,
                    "unique_training_pairs": 3, "label_counts": {"answerable": 3, "impossible": 1}}
    before = {k: 13 for k in ("pair_calls", "source_rows", "query_rows", "extra_source_qkv_padded_positions",
                             "extra_attention_padded_pairs", "extra_attention_active_pairs")}
    for memory in (False, True):
        delta = {"pair_calls": 2, "source_rows": 4, "query_rows": 4,
                 "extra_source_qkv_padded_positions": 14 if memory else 0,
                 "extra_attention_padded_pairs": 144 if memory else 0,
                 "extra_attention_active_pairs": 88 if memory else 0}
        after = {k: before[k] + v for k, v in delta.items()}
        assert module.validate_work_delta(before, after, work, steps=2, pairs=4, heads=4, memory=memory) == delta
        after["pair_calls"] += 1
        with pytest.raises(ValueError, match="work"):
            module.validate_work_delta(before, after, work, steps=2, pairs=4, heads=4, memory=memory)


def scoring_row():
    return {"id": "r", "group_id": "g", "context": "aa bb aa", "is_impossible": False,
            "source_content_offsets": [[0, 0], [0, 2], [3, 5], [6, 8], [0, 0]],
            "answers": [{"text": "aa", "answer_start": 6, "answer_end": 8,
                         "token_start": 3, "token_end_exclusive": 4}]}


def test_same_scores_normal_null_and_forced_exact_occurrence():
    mask = torch.tensor([[False, True, True, True, False]])
    scores = PointerOutput(torch.tensor([[[0., 1., 0., 3., 0.]]]),
                           torch.tensor([[[0., 1., 0., 4., 0.]]]), torch.tensor([[8.]]),
                           mask, torch.ones(1, 1, dtype=torch.bool))
    actual, forced = module.decode_both(scores, [scoring_row()])
    assert actual[0]["predicted"]["is_null"] and not actual[0]["char_exact"]
    assert forced[0]["char_exact"] and forced[0]["token_exact"]
    assert forced[0]["best_nonnull_minus_null"] == -1
    assert scores.null.item() == 8  # Diagnostic cannot modify actual logits.
    scores.start[0, 0, 1], scores.end[0, 0, 1] = 9, 9
    _, forced = module.decode_both(scores, [scoring_row()])
    assert forced[0]["text_exact"] and not forced[0]["char_exact"]
    scores.token_mask[:] = False
    with pytest.raises(ValueError, match="endpoint"):
        module.decode_both(scores, [scoring_row()])


def prediction():
    return module.qa.score_record(scoring_row(), {"is_null": False, "token_start": 3,
                                                 "token_end_inclusive": 3, "score": 1.})


def test_initial_parity_ignores_score_roundoff_but_not_any_decision():
    original = prediction()
    current = deepcopy(original)
    current["predicted"]["score"] += 1e-5
    assert module.check_decision_parity([current], [original])["exact_decisions"] == 1
    for field, value in (("is_null", True), ("token_start", 1), ("token_end_inclusive", 4),
                         ("char_start", 0), ("text", "bb")):
        changed = deepcopy(current)
        changed["predicted"][field] = value
        with pytest.raises(ValueError): module.check_decision_parity([changed], [original])
    for changed in ([], [current, current], [dict(current, id="different")], [dict(current, error="failed")]):
        with pytest.raises(ValueError): module.check_decision_parity(changed, [original])


class StateOnly:
    """No module/forward: test exact checkpoint transplant with saved tensors."""
    def __init__(self): self.state = {"backbone.a": torch.zeros(2), "pointer.b": torch.zeros(3)}
    def state_dict(self): return self.state
    def load_state_dict(self, state, strict):
        assert strict
        self.state = {k: v.clone() for k, v in state.items()}


def test_complete_parent_tensor_transplant_and_invalid_checkpoint():
    saved = {"model_kind": module.qa.MODEL_KIND, "null_index": 0, "step": 3000,
             "model_state": {"backbone.a": torch.tensor([1., 2.]), "pointer.b": torch.tensor([3., 4., 5.])}}
    model = StateOnly()
    module.check_initial_state(model, saved)
    assert all(torch.equal(model.state_dict()[k], v) for k, v in saved["model_state"].items())
    for bad in (dict(saved, step=2999), dict(saved, null_index=1), dict(saved, model_kind="different")):
        with pytest.raises(ValueError): module.check_initial_state(StateOnly(), bad)
    saved["model_state"]["pointer.b"][0] = float("nan")
    with pytest.raises(ValueError): module.check_initial_state(StateOnly(), saved)


def test_existing_output_preserved_before_cuda_or_model(monkeypatch, tmp_path):
    monkeypatch.setattr(torch.cuda, "is_available", lambda: pytest.fail("No CUDA access"))
    with pytest.raises(ValueError): module.run(tmp_path / "missing.json", tmp_path, True)
    assert not list(tmp_path.iterdir())


def test_protocol_preserves_recipe_caps_and_fixed_final_contract():
    root = Path(__file__).resolve().parents[1]
    current = json.loads((root / "experiments/semantic_qa_interaction_v1.json").read_text())
    prior = json.loads((root / "experiments/semantic_qa_warmup_v1.json").read_text())
    for key in ("updates", "batch_size", "encoder_learning_rate", "head_learning_rate", "weight_decay",
                "gradient_clip_norm", "warmup_updates", "wall_cap_seconds", "loss"):
        assert current["training"][key] == prior["training"][key]
    assert current["arms"] == ["independent", "memory"]
    assert current["prior_updates"] == 3000 and current["seed"] == 239
    assert current["evaluation"]["attempted_total"] == 4096
    assert current["inputs"]["train"] == prior["data"]["train"]
