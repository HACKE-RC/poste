"""Cross-component training/inference checks, using only local authored rows.

The minibatch overfit check is a wiring diagnostic, never held-out evidence.
No independent challenge data is accessed by this module.
"""

from collections import Counter
from copy import deepcopy
from types import SimpleNamespace

import pytest
import torch

from otp_specialist.decoding import build_boundary_targets
from otp_specialist.evaluation import evaluate_predictions
from otp_specialist.inference import predict_batch
from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.schema import PURPOSES, STATUSES, eligible, validate_row
from otp_specialist.tokenization import ByteBPETokenizer
from otp_specialist.train import shuffled_roles, span_targets, training_loss


def make_row(identifier, text, annotations):
    spans = []
    for value, purpose, status in annotations:
        start = text.index(value)
        spans.append(dict(start=start, end=start + len(value), text=value,
                          purpose=purpose, status=status, eligible=eligible(purpose, status)))
    row = dict(id=identifier, scene_id=identifier, family="unit_authored",
               split="train", variant="unit", subject="", body=text, html="",
               text=text, spans=sorted(spans, key=lambda span: span["start"]), tags=["unit_fixture"])
    validate_row(row)
    return row


@pytest.fixture
def one_cpu_thread():
    previous = torch.get_num_threads()
    torch.set_num_threads(1)
    try:
        yield
    finally:
        torch.set_num_threads(previous)


def empty_heads(batch, candidates=1):
    return {
        "purpose_logits": torch.zeros(batch, candidates, len(PURPOSES), requires_grad=True),
        "status_logits": torch.zeros(batch, candidates, len(STATUSES), requires_grad=True),
    }


def test_boundary_loss_is_per_message_and_padding_has_zero_gradient():
    torch.manual_seed(3)
    logits = torch.randn(2, 7, 5, requires_grad=True)
    targets = torch.tensor([[0, 1, 3, -100, -100, -100, -100], [0, 0, 1, 2, 2, 3, 0]])
    no_spans = torch.full((2, 1), -100)
    loss, _ = training_loss(logits, targets, empty_heads(2), no_spans, no_spans)
    individual = []
    for index, length in enumerate((3, 7)):
        item, _ = training_loss(logits[index:index + 1, :length], targets[index:index + 1, :length],
                                empty_heads(1), no_spans[:1], no_spans[:1])
        individual.append(item)
    torch.testing.assert_close(loss, torch.stack(individual).mean())

    padded = torch.cat([logits.detach(), torch.randn(2, 19, 5) * 100], dim=1).requires_grad_()
    padded_targets = torch.cat([targets, torch.full((2, 19), -100)], dim=1)
    padded_loss, _ = training_loss(padded, padded_targets, empty_heads(2), no_spans, no_spans)
    torch.testing.assert_close(loss, padded_loss)
    padded_loss.backward()
    assert padded.grad[:, 7:].count_nonzero() == 0
    assert padded.grad[0, 3:7].count_nonzero() == 0
    assert padded.grad[:, :3].count_nonzero() > 0


def test_padded_candidate_logits_cannot_change_purpose_or_status_loss():
    torch.manual_seed(4)
    logits = torch.randn(1, 3, 5)
    targets = torch.tensor([[1, 2, 3]])
    heads = {"purpose_logits": torch.randn(1, 1, len(PURPOSES)),
             "status_logits": torch.randn(1, 1, len(STATUSES))}
    purpose, status = torch.tensor([[0]]), torch.tensor([[0]])
    loss, parts = training_loss(logits, targets, heads, purpose, status)
    padded_heads = {key: torch.cat([value, torch.randn(1, 5, value.shape[-1]) * 100], dim=1)
                    for key, value in heads.items()}
    padded_loss, padded_parts = training_loss(logits, targets, padded_heads,
        torch.cat([purpose, torch.full((1, 5), -100)], dim=1),
        torch.cat([status, torch.full((1, 5), -100)], dim=1))
    torch.testing.assert_close(loss, padded_loss)
    assert parts == padded_parts


def test_corrupted_candidates_keep_unicode_geometry_but_are_negative():
    rows = [make_row("unicode", "Code: ٠٠٧-２３. Other code: 7.",
                     [("٠٠٧-２３", "auth", "current"), ("7", "reset", "current")]),
            make_row("empty", "A notification with no code.", [])]
    tokenizer = ByteBPETokenizer.train([row["text"] for row in rows], vocab_size=320)
    batch = tokenizer.encode_batch([row["text"] for row in rows])
    starts, ends, mask, purpose, status = span_targets(rows, batch["metadata"], "cpu", True)
    assert mask.sum(1).tolist() == [3, 0]
    source = batch["metadata"][0]
    start, end = source.character_span(int(starts[0, 2]), int(ends[0, 2]))
    assert (start, end) == (rows[0]["spans"][0]["start"] + 1, rows[0]["spans"][0]["end"])
    assert source.text[start:end] == "٠٧-２３"
    assert purpose[0, 2] == PURPOSES.index("other")
    assert status[0, 2] == STATUSES.index("unresolved")
    assert (purpose[1] == -100).all() and (status[1] == -100).all()


def test_shuffled_supervision_preserves_source_and_joint_shape_strata():
    rows = []
    for index in range(28):
        role = PURPOSES[index % len(PURPOSES)]
        status = STATUSES[index % len(STATUSES)]
        value = f"{index:06d}"
        rows.append(make_row(f"row-{index}", f"Supplied value: {value}.", [(value, role, status)]))
    original = deepcopy(rows)
    changed = shuffled_roles(rows, 18)
    assert rows == original
    assert changed == shuffled_roles(rows, 18)
    assert Counter((span["purpose"], span["status"]) for row in changed for span in row["spans"]) == Counter((span["purpose"], span["status"]) for row in rows for span in row["spans"])
    assert any(left["spans"] != right["spans"] for left, right in zip(rows, changed, strict=True))
    for left, right in zip(rows, changed, strict=True):
        validate_row(right)
        assert left["text"] == right["text"]
        assert [(span["start"], span["end"], span["text"]) for span in left["spans"]] == [(span["start"], span["end"], span["text"]) for span in right["spans"]]


class OracleModel:
    """Supply independently authored correct logits to test real decoding flow."""

    def __init__(self, rows):
        self.rows = rows
        self.calls = 0

    def encode(self, batch):
        self.calls += 1
        targets = build_boundary_targets(batch["metadata"], [row["spans"] for row in self.rows])
        logits = torch.full((*targets.shape, 5), -15.0)
        logits.scatter_(2, targets.clamp_min(0).unsqueeze(-1), 15.0)
        return SimpleNamespace(boundary_logits=logits, metadata=batch["metadata"])

    def classify(self, features, starts, ends, mask):
        purposes = torch.full((*starts.shape, len(PURPOSES)), -15.0)
        statuses = torch.full((*starts.shape, len(STATUSES)), -15.0)
        for index, row in enumerate(self.rows):
            expected = {(span["start"], span["end"]): span for span in row["spans"]}
            for candidate in range(starts.shape[1]):
                if mask[index, candidate]:
                    coordinates = features.metadata[index].character_span(int(starts[index, candidate]), int(ends[index, candidate]))
                    span = expected[coordinates]
                    purposes[index, candidate, PURPOSES.index(span["purpose"])] = 15
                    statuses[index, candidate, STATUSES.index(span["status"])] = 15
        return {"purpose_logits": purposes, "status_logits": statuses}


def test_oracle_inference_uses_exact_sources_and_filters_purpose_and_status():
    rows = [
        make_row("one", "Login code 007421. Coupon 991233. Old login 123456.",
                 [("007421", "auth", "current"), ("991233", "coupon", "current"), ("123456", "auth", "old")]),
        make_row("two", "Reset ٠٠١-２３; payment A9Z-7Q.",
                 [("٠٠١-２３", "reset", "current"), ("A9Z-7Q", "transaction", "current")]),
        make_row("none", "A notification only.", []),
    ]
    tokenizer = ByteBPETokenizer.train([row["text"] for row in rows], vocab_size=320)
    model = OracleModel(rows)
    predictions = predict_batch(model, tokenizer, rows)
    assert model.calls == 1
    assert len(predictions[0]["proposals"]) == 3
    assert [span["text"] for span in predictions[0]["spans"] if span["score"] >= .5] == ["007421"]
    assert [span["text"] for span in predictions[1]["spans"] if span["score"] >= .5] == ["٠٠١-２３", "A9Z-7Q"]
    assert predictions[2]["spans"] == []
    report = evaluate_predictions(rows, predictions, threshold=.5)
    assert report["summary"]["correct_actions"] == 3
    assert [row["action"] for row in report["examples"]] == ["copy", "picker", "no_result"]


def test_single_minibatch_can_learn_opposite_roles_for_the_same_value(one_cpu_thread):
    # This explicitly checks trainability only, with two memorized source rows.
    torch.manual_seed(7)
    rows = [make_row("login", "Login code: 004219.", [("004219", "auth", "current")]),
            make_row("coupon", "Coupon code: 004219.", [("004219", "coupon", "current")])]
    tokenizer = ByteBPETokenizer.train([row["text"] for row in rows], vocab_size=320)
    batch = tokenizer.encode_batch([row["text"] for row in rows])
    targets = build_boundary_targets(batch["metadata"], [row["spans"] for row in rows])
    starts, ends, mask, purpose, status = span_targets(rows, batch["metadata"], "cpu")
    model = HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=32, hidden=64,
                                      layers=1, heads=4, byte_width=16, dropout=0.0))
    optimizer = torch.optim.AdamW(model.parameters(), lr=.01, weight_decay=0)
    initial = None
    for _ in range(100):
        optimizer.zero_grad(set_to_none=True)
        features = model.encode(batch)
        heads = model.classify(features, starts, ends, mask)
        loss, _ = training_loss(features.boundary_logits, targets, heads, purpose, status)
        if initial is None:
            initial = float(loss.detach())
        assert torch.isfinite(loss)
        loss.backward()
        optimizer.step()
    assert float(loss.detach()) < initial * .1
    model.eval()
    report = evaluate_predictions(rows, predict_batch(model, tokenizer, rows), threshold=.5)
    assert report["summary"]["correct_actions"] == 2


def test_checkpoint_rejects_a_different_tokenizer(tmp_path):
    from dataclasses import asdict
    from otp_specialist.experiment import sha256
    from otp_specialist.inference import load_checkpoint
    tokenizer = ByteBPETokenizer.train(["Login code 001234"], vocab_size=300)
    tokenizer.save(tmp_path / "tokenizer.json")
    config = ModelConfig(vocab_size=300, width=32, hidden=64, layers=1, heads=4)
    model = HybridOTPModel(config)
    torch.save({"model_config": asdict(config), "model_state": model.state_dict(),
                "tokenizer_sha256": sha256(tmp_path / "tokenizer.json")}, tmp_path / "best.pt")
    loaded, restored, _ = load_checkpoint(tmp_path)
    assert restored.decode(restored.encode("001234").input_ids) == "001234"
    assert loaded.config == config
    with (tmp_path / "tokenizer.json").open("a") as changed:
        changed.write(" ")
    with pytest.raises(ValueError, match="tokenizer hash"):
        load_checkpoint(tmp_path)


def test_grouped_authentication_probability_is_not_suppressed_by_subtype_argmax():
    rows = [make_row("grouped", "Enter 004219.", [("004219", "auth", "current")])]
    tokenizer = ByteBPETokenizer.train([rows[0]["text"]], vocab_size=300)

    class UncertainSubtype(OracleModel):
        def classify(self, features, starts, ends, span_mask):
            heads = super().classify(features, starts, ends, span_mask)
            probabilities = torch.tensor([.24, .24, .24, .25, .01, .01, .01])
            heads["purpose_logits"][:] = probabilities.log()
            return heads

    predictions = predict_batch(UncertainSubtype(rows), tokenizer, rows)
    assert predictions[0]["spans"][0]["purpose"] == "coupon"
    assert predictions[0]["spans"][0]["score"] > .5
    assert evaluate_predictions(rows, predictions, threshold=.5)["summary"]["correct_actions"] == 1
