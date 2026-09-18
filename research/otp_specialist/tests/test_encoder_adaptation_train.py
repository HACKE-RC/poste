"""Offline random-weight checks; no trained checkpoint or development fixture."""

import copy
import json
from pathlib import Path

import pytest
import torch
from transformers import ModernBertConfig

from otp_specialist.encoder_adaptation_train import (
    COUNTS, TRAINABLE_SHAPES, configure_trainable, forward_documents, full_batch,
    gradient_norms, initial_parity, read_cohorts, selected_state, training_mode, validate_protocol, verify_frozen,
)
import otp_specialist.encoder_adaptation_train as trainer
from otp_specialist.experiment import sha256
from otp_specialist.pretrained import EttinConfig, EttinOTPModel
from otp_specialist.retained_decoder_train import RetainedSpanHead, document_loss, tensor_hash
from otp_specialist.retained_decoder_data import encode_span_inputs
from otp_specialist.tokenization import ByteBPETokenizer


def row(identifier, text, codes):
    spans = []
    for code, purpose, status in codes:
        start = text.index(code)
        spans.append({"start": start, "end": start + len(code), "text": code,
                      "purpose": purpose, "status": status})
    return {"id": identifier, "text": text, "spans": spans}


@pytest.fixture
def setup():
    torch.set_num_threads(1)
    torch.manual_seed(17)
    rows = [row("unicode", "Use Å7 to sign in.", [("Å7", "auth", "current")]),
            row("empty", "No candidate here.", []),
            row("multiple", "Earlier 008, current ７A.",
                [("008", "reset", "old"), ("７A", "transaction", "current")])]
    tokenizer = ByteBPETokenizer.train([r["text"] for r in rows] * 3, vocab_size=300)
    # Shrink only the frozen vocabulary; retain the registered trainable shapes.
    hf = ModernBertConfig(vocab_size=tokenizer.vocab_size, hidden_size=256, intermediate_size=384,
        num_hidden_layers=7, num_attention_heads=4, global_attn_every_n_layers=3,
        local_attention=128, max_position_embeddings=1024, pad_token_id=0,
        cls_token_id=1, sep_token_id=2, embedding_dropout=0., attention_dropout=0., mlp_dropout=0.)
    model = EttinOTPModel(EttinConfig(byte_width=64, dropout=.1, hf_config=hf.to_dict()),
                         load_pretrained=False).eval()
    return model, tokenizer, rows


def test_exact_allowlist_online_gradients_and_frozen_export(setup):
    model, tokenizer, rows = setup
    original = {name: value.clone() for name, value in model.state_dict().items()}
    batch = full_batch(tokenizer, rows, "cpu")
    with torch.no_grad():
        expected = model.encode(batch).boundary_logits.clone()
    groups, names = configure_trainable(model)
    assert set(names) == set(TRAINABLE_SHAPES)
    assert sum(p.numel() for values in groups.values() for p in values) == COUNTS["trainable_parameters"]
    with torch.no_grad():
        assert torch.equal(model.encode(batch).boundary_logits, expected)
    training_mode(model)
    assert model.training and not model.backbone.training
    optimizer = torch.optim.AdamW([
        {"params": groups["encoder"], "lr": 1e-5}, {"params": groups["head"], "lr": .001}], weight_decay=.01)
    initial = tensor_hash(selected_state(original))
    loss, outputs = forward_documents(model, batch, rows)
    assert outputs[1] is None
    assert outputs[0]["purpose_logits"].shape == (1, 1, 7)
    assert outputs[2]["purpose_logits"].shape == (1, 2, 7)
    loss.backward()
    norms = gradient_norms({"block5": list(model.backbone.layers[5].parameters()),
                           "block6": list(model.backbone.layers[6].parameters()), "head": groups["head"]})
    assert all(value > 0 for value in norms.values())
    assert all(p.grad is None for p in model.parameters() if not p.requires_grad)
    optimizer.step()
    assert verify_frozen(original, model.state_dict()) == 49
    assert tensor_hash(selected_state(model.state_dict())) != initial
    corrupted = {name: value.clone() for name, value in model.state_dict().items()}
    corrupted["boundaries.bias"][0] += 1
    with pytest.raises(ValueError, match="Frozen"):
        verify_frozen(original, corrupted)


def test_document_means_and_dropout_draws_match_original_head(setup):
    model, tokenizer, rows = setup
    configure_trainable(model)
    training_mode(model)
    batch = full_batch(tokenizer, rows, "cpu")
    captured = []
    handle = model.span_hidden.register_forward_pre_hook(lambda _module, inputs: captured.append(inputs[0].detach()))
    torch.manual_seed(39)
    try:
        loss, outputs = forward_documents(model, batch, rows)
    finally:
        handle.remove()
    assert [tuple(value.shape) for value in captured] == [(1, 1, 256), (1, 2, 256)]
    head = RetainedSpanHead(model).train()
    records = [
        {"features": captured[0][0], "purpose": torch.tensor([0]), "status": torch.tensor([0])},
        {"features": torch.empty(0, 256), "purpose": torch.empty(0, dtype=torch.long),
         "status": torch.empty(0, dtype=torch.long)},
        {"features": captured[1][0], "purpose": torch.tensor([1, 2]), "status": torch.tensor([1, 0])},
    ]
    torch.manual_seed(39)
    reference = torch.stack([document_loss(head, record, "cpu") for record in records]).mean()
    torch.testing.assert_close(loss, reference, atol=0, rtol=0)
    # Loss is a mean over all documents, including the explicit zero term.
    assert outputs[1] is None and float(loss.detach()) > 0
    torch.manual_seed(39)
    without_empty, _ = forward_documents(model, full_batch(tokenizer, [rows[0], rows[2]], "cpu"), [rows[0], rows[2]])
    torch.testing.assert_close(loss * 3, without_empty * 2, atol=2e-6, rtol=2e-6)


def test_later_auxiliary_candidates_do_not_change_replay_dropout_masks(setup):
    model, tokenizer, rows = setup
    configure_trainable(model)
    training_mode(model)
    observations = []
    hook = model.purpose.register_forward_pre_hook(lambda _module, inputs: observations.append(inputs[0].detach() != 0))
    try:
        torch.manual_seed(71)
        forward_documents(model, full_batch(tokenizer, rows, "cpu"), rows)
        first = observations[0].clone()
        observations.clear()
        changed = copy.deepcopy(rows)
        changed[2]["spans"] = changed[2]["spans"][:1]
        torch.manual_seed(71)
        forward_documents(model, full_batch(tokenizer, changed, "cpu"), changed)
        assert torch.equal(first, observations[0])
    finally:
        hook.remove()


def test_full_source_and_unicode_annotations_are_not_cropped(setup):
    _, tokenizer, rows = setup
    batch = full_batch(tokenizer, rows, "cpu")
    assert batch["metadata"][0].byte_span(4, 6) == (4, 7)
    wrong = copy.deepcopy(rows)
    wrong[0]["spans"][0]["text"] = "A7"
    with pytest.raises(ValueError, match="exact source"):
        full_batch(tokenizer, wrong, "cpu")
    with pytest.raises(ValueError, match="512"):
        full_batch(tokenizer, [row("long", "未知" * 600, [])], "cpu")


def test_protocol_and_selection_hashes_fail_before_loading_any_model(tmp_path):
    protocol_path = Path(__file__).parents[1] / "experiments/encoder_adaptation_v5.json"
    protocol = json.loads(protocol_path.read_text())
    validate_protocol(protocol)
    altered = copy.deepcopy(protocol)
    altered["training"]["encoder_learning_rate"] = .001
    with pytest.raises(ValueError, match="constants"):
        validate_protocol(altered)
    selection = tmp_path / "selection.json"
    selection.write_text("{}")
    with pytest.raises(ValueError, match="selection-v2"):
        read_cohorts(selection, tmp_path / "not-loaded.pt", protocol)
    raw = tmp_path / "raw.jsonl"
    raw.write_text("original")
    selection.write_text(json.dumps({"full_context_gate_passed": True,
        "input_hashes": {"old_data": {"path": str(raw), "sha256": sha256(raw)}}}))
    altered["data"]["selection_sha256"] = sha256(selection)
    raw.write_text("changed")
    with pytest.raises(ValueError, match="Raw cohort"):
        read_cohorts(selection, tmp_path / "not-loaded.pt", altered)


def test_nonzero_encoder_dropout_or_nonfinite_gradient_fails_closed(setup):
    model, _, _ = setup
    model.backbone.config.attention_dropout = .1
    with pytest.raises(ValueError, match="dropout"):
        configure_trainable(model)
    parameter = torch.nn.Parameter(torch.ones(1))
    parameter.grad = torch.tensor([float("nan")])
    with pytest.raises(ValueError, match="nonfinite"):
        gradient_norms({"head": [parameter]})


def test_initial_live_reference_and_actual_proposals_match_without_gold_leakage(setup, monkeypatch):
    model, tokenizer, rows = setup
    reference, error = encode_span_inputs(model, tokenizer, rows)
    assert error == 0
    original_predict = trainer.predict_batch
    calls = []

    def source_only_predict(model, tokenizer, source_rows, device):
        assert all(set(row) == {"id", "text"} for row in source_rows)
        calls.append(len(source_rows))
        predictions = original_predict(model, tokenizer, source_rows, device)
        for prediction in predictions:
            prediction["latency_ms"] = 10. * len(calls)
            prediction["batch_latency_ms"] = 30. * len(calls)
        return predictions

    monkeypatch.setattr(trainer, "predict_batch", source_only_predict)
    groups, names, parity, logits, proposals = initial_parity(
        model, full_batch(tokenizer, rows, "cpu"), rows, {r["id"]: r for r in reference}, tokenizer, "cpu")
    assert calls == [3, 3]
    assert len(names) == 18 and set(groups) == {"encoder", "head"}
    assert parity["noop_forward_exact"] and parity["noop_actual_proposals_scores_exact"]
    assert parity["live_vs_cached_feature_max_abs_error"] == 0
    assert logits.shape[0] == len(proposals) == 3
    assert all("batch_latency_ms" not in p and "latency_ms" not in p for p in proposals)
