"""Focused paired-supervision/reduction checks; synthetic CPU fixtures only."""

from copy import deepcopy
import json
from pathlib import Path

import pytest
import torch
from torch.nn import functional as F

from otp_specialist.relational_pretrain_data import generate_programs
from otp_specialist.relational_pretrain_model import ScratchModel, ScratchTokenizer
from otp_specialist.relational_pretrain_train import (
    categorical_renaming_js, document_mean, flatten_programs, forward_loss,
    losses, prepare_tensors, scheduled_programs, select_batch,
    run,
)


@pytest.fixture(autouse=True)
def one_cpu_thread():
    torch.set_num_threads(1)


def test_pair_alignment_uses_keys_and_rejects_semantic_changes():
    programs = generate_programs(1)
    expected = flatten_programs(programs)
    programs[0]["views"][1]["candidates"].reverse()
    assert flatten_programs(programs) == expected
    programs[0]["views"][1]["candidates"][0]["purpose"] = "reset" if expected[0]["spans"][0]["purpose"] != "reset" else "auth"
    # Force disagreement independently of the source-order reversal.
    programs[0]["views"][1]["candidates"][0]["status"] = "unresolved"
    programs[0]["views"][1]["candidates"][0]["eligible"] = False
    with pytest.raises(ValueError, match="Renaming"):
        flatten_programs(programs)


def test_schedule_preserves_pairs_and_equal_exposure():
    order = scheduled_programs(64)
    assert order == scheduled_programs(64) and len(order) == 400
    for offset in range(0, 400, 8):
        assert sorted(i for batch in order[offset:offset + 8] for i in batch) == list(range(64))


def test_unicode_targets_none_padding_and_no_event_are_real_source():
    programs = generate_programs(8)
    rows = flatten_programs(programs)
    tokenizer = ScratchTokenizer.train([r["text"] for r in rows])
    batch, targets = prepare_tensors(tokenizer, rows)
    for i, row in enumerate(rows):
        for j, span in enumerate(row["spans"]):
            start, end = int(targets["candidate_starts"][i, j]), int(targets["candidate_ends"][i, j])
            assert bytes(batch["byte_ids"][i, start:end].tolist()).decode() == span["text"]
        e, r = len(row["events"]), len(row["issuances"])
        assert int(targets["link_mask"][i].sum()) == e * (r + 1)
        if row["mode"] == "no_event":
            assert not targets["link_mask"][i].any()
        if row["mode"] == "unbound_event":
            assert targets["link_targets"][i, :, -1].sum() == 1
    _, selected, indices = select_batch(batch, targets, [6, 1])
    assert indices == [12, 13, 2, 3]
    assert torch.equal(selected["purpose"][0::2], selected["purpose"][1::2])


def test_document_reductions_ignore_padding_and_count_empty_documents():
    values = torch.tensor([[2., 4., 999.], [999., 999., 999.]], requires_grad=True)
    mask = torch.tensor([[1, 1, 0], [0, 0, 0]], dtype=torch.bool)
    result = document_mean(values, mask)
    assert result == 1.5
    result.backward()
    assert torch.equal(values.grad, torch.tensor([[.25, .25, 0], [0, 0, 0]]))
    torch.manual_seed(7)
    logits = torch.randn(2, 2, 7, requires_grad=True)
    identical = torch.stack((logits[0], logits[0]))
    paired_mask = torch.ones((2, 2), dtype=torch.bool)
    assert abs(float(categorical_renaming_js(identical, paired_mask).detach())) < 1e-7
    js = categorical_renaming_js(logits, paired_mask)
    assert js > 0
    js.backward()
    assert logits.grad[0].abs().sum() > 0 and logits.grad[1].abs().sum() > 0


def test_link_loss_is_document_mean_with_padding_and_zero_event_document():
    boundary = torch.zeros(2, 2, 5, requires_grad=True)
    heads = {"purpose_logits": torch.zeros(2, 1, 7, requires_grad=True),
             "status_logits": torch.zeros(2, 1, 4, requires_grad=True)}
    targets = {"boundary": torch.tensor([[0, -100], [0, 0]]),
               "purpose": torch.zeros(2, 1, dtype=torch.long),
               "status": torch.zeros(2, 1, dtype=torch.long),
               "candidate_mask": torch.ones(2, 1, dtype=torch.bool),
               "link_targets": torch.tensor([[[1., 0., 0.]], [[0., 0., 0.]]]),
               "link_mask": torch.tensor([[[1, 0, 1]], [[0, 0, 0]]], dtype=torch.bool)}
    links = torch.tensor([[[.5, 123., -.5]], [[99., 99., 99.]]], requires_grad=True)
    total, terms = losses(boundary, heads, targets, links)
    expected = F.binary_cross_entropy_with_logits(torch.tensor([.5, -.5]), torch.tensor([1., 0.])) / 2
    torch.testing.assert_close(terms["link_bce"], expected)
    core, _ = losses(boundary, heads, targets)
    torch.testing.assert_close(total - core, expected)
    total.backward()
    assert links.grad[0, 0, 1] == 0 and links.grad[1].count_nonzero() == 0


def test_real_shared_encoder_gets_relation_gradients_without_control_head_gradients():
    rows = flatten_programs(generate_programs(2))
    tokenizer = ScratchTokenizer.train([r["text"] for r in rows])
    batch, targets = prepare_tensors(tokenizer, rows)
    torch.manual_seed(17)
    model = ScratchModel().train()
    initial = deepcopy(model.state_dict())
    control, _ = forward_loss(model, batch, targets, False)
    control.backward()
    assert model.event_query.weight.grad is None
    assert model.backbone.get_input_embeddings().weight.grad.abs().sum() > 0
    model.zero_grad(set_to_none=True)
    relational, terms = forward_loss(model, batch, targets, True)
    relational.backward()
    for parameter in (model.event_query.weight, model.issuance_key.weight, model.none_link.weight,
                      model.backbone.get_input_embeddings().weight, model.boundaries.weight):
        assert parameter.grad is not None and torch.isfinite(parameter.grad).all() and parameter.grad.abs().sum() > 0
    assert terms["link_bce"] > 0 and relational > control
    assert all(torch.equal(value, initial[name]) for name, value in model.state_dict().items())


def test_preflight_saves_reconstructible_tokenizer_contract_without_model(tmp_path, monkeypatch):
    def forbidden(*args, **kwargs):
        raise AssertionError("Preflight constructed a model")
    monkeypatch.setattr("otp_specialist.relational_pretrain_model.ScratchModel", forbidden)
    protocol = Path(__file__).resolve().parents[1] / "experiments/relational_pretrain_canary_v1.json"
    directory = tmp_path / "preflight"
    result = run(directory, protocol, device="cpu", preflight_only=True)
    assert result["model_calls"] == 0
    assert set(result["checkpoint_contract"]["tokenizer_files"]) == {
        "tokenizer/tokenizer.json", "tokenizer/reserved.json"}
    tokenizer = ScratchTokenizer.load(directory / "tokenizer")
    row = json.loads((directory / "train.jsonl").read_text().splitlines()[0])
    assert tokenizer.decode(tokenizer.encode(row["text"]).input_ids) == row["text"]
    assert not (directory / "initial.pt").exists()
