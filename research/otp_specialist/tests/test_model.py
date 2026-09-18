"""Semantic invariants of encoding/decoding; no task-quality claims."""

import itertools

import numpy as np
import pytest
import torch
from torch.nn import functional as F

from otp_specialist.decoding import build_boundary_targets, decode_spans
from otp_specialist.model import B, I, L, O, U, HybridOTPModel, ModelConfig
from otp_specialist.tokenization import ByteBPETokenizer, SourceMetadata


@pytest.fixture(scope="module")
def tokenizer():
    return ByteBPETokenizer.train(
        ["Your login code is 004219. A coupon is SAVE12.", "Use AB-CD to sign in."] * 4,
        vocab_size=320,
    )


@pytest.fixture
def model(tokenizer):
    torch.manual_seed(7)
    torch.set_num_threads(1)
    return HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=32,
                                      hidden=64, layers=2, heads=4, byte_width=16,
                                      dropout=0.0)).eval()


def test_utf8_roundtrip_full_coverage_and_serialization(tokenizer, tmp_path):
    text = "  Å🙂 e\u0301\t验证码: ٠٠٧-４２\n[PAD] <|pad|>\x00"
    row = tokenizer.encode(text)
    assert tokenizer.decode(row.input_ids) == text
    assert bytes(row.byte_ids) == text.encode("utf-8")
    assert len(row.byte_to_token) == len(row.byte_ids)
    assert all(0 <= index < len(row.input_ids) for index in row.byte_to_token)
    for char in range(len(text) + 1):
        assert row.metadata.byte_to_char[row.metadata.char_to_byte[char]] == char
    path = tmp_path / "tokenizer.json"
    tokenizer.save(path)
    assert ByteBPETokenizer.load(path).encode(text) == row


def test_padding_invariance_and_cached_span_classification(tokenizer, model):
    text = "Your code is 004219."
    one = tokenizer.encode_batch([text])
    many = tokenizer.encode_batch([text, "Longer mail with coupon references. " * 8, ""])
    with torch.inference_mode():
        alone = model.encode(one)
        padded = model.encode(many)
    size = len(text.encode())
    torch.testing.assert_close(alone.boundary_logits[0], padded.boundary_logits[0, :size],
                               atol=1e-5, rtol=1e-4)
    assert padded.byte_features[2].count_nonzero() == 0
    assert padded.semantic_features[2].count_nonzero() == 0
    start = text.index("004219")
    calls = []
    hook = model.blocks[0].register_forward_hook(lambda *args: calls.append(1))
    with torch.inference_mode():
        result = model.classify(alone, torch.tensor([[start]]), torch.tensor([[start + 6]]))
        repeated = model.classify(alone, torch.tensor([[start]]), torch.tensor([[start + 6]]))
        batched = model.classify(padded, torch.tensor([[start], [0], [0]]),
                                 torch.tensor([[start + 6], [2], [0]]),
                                 torch.tensor([[True], [True], [False]]))
    hook.remove()
    assert not calls, "Classifying a candidate must never rerun the semantic encoder"
    torch.testing.assert_close(result["purpose_logits"], repeated["purpose_logits"])
    torch.testing.assert_close(result["purpose_logits"][0], batched["purpose_logits"][0],
                               atol=1e-5, rtol=1e-4)


def test_targets_and_constrained_decode_exact_unicode(tokenizer):
    text = "Use 碼🙂 then 007-４２; coupon SAVE."
    metadata = [SourceMetadata.from_text(text), SourceMetadata.from_text("")]
    annotations = [[{"start": text.index(code), "end": text.index(code) + len(code), "text": code}
                    for code in ("碼🙂", "007-４２", "SAVE")], []]
    target = build_boundary_targets(metadata, annotations)
    logits = torch.full((*target.shape, 5), -20.0)
    logits.scatter_(2, target.clamp_min(0)[:, :, None], 20.0)
    result = decode_spans(logits, metadata)
    assert [span.text for span in result[0]] == ["碼🙂", "007-４２", "SAVE"]
    assert result[1] == []
    for span in result[0]:
        assert metadata[0].utf8_bytes[span.start_byte:span.end_byte].decode() == span.text
        assert text[span.start:span.end] == span.text
    single = build_boundary_targets([SourceMetadata.from_text("碼")], [[(0, 1)]])
    assert single.tolist() == [[B, I, L]]


def test_decoder_repairs_illegal_local_argmax():
    source = SourceMetadata.from_text("🙂 A")
    # Unconstrained choices start/end inside the emoji and leave a final B open.
    logits = np.zeros((1, len(source.utf8_bytes), 5), dtype=np.float32)
    logits[0, 1, U] = 50
    logits[0, -1, B] = 50
    spans = decode_spans(logits, [source])[0]
    for span in spans:
        assert source.byte_to_char[span.start_byte] >= 0
        assert source.byte_to_char[span.end_byte] >= 0
        assert span.text == source.utf8_bytes[span.start_byte:span.end_byte].decode()


def test_viterbi_matches_exhaustive_legal_paths():
    from otp_specialist.decoding import _viterbi

    source = SourceMetadata.from_text("éA")
    rng = np.random.default_rng(11)
    for _ in range(8):
        scores = rng.normal(size=(3, 5))
        actual = _viterbi(scores, source)
        valid_scores = []
        for path in itertools.product(range(5), repeat=3):
            previous = O
            valid = True
            for position, state in enumerate(path):
                if state in (O, B, U) and previous not in (O, L, U):
                    valid = False
                if state in (I, L) and previous not in (B, I):
                    valid = False
                if state in (B, U) and source.byte_to_char[position] < 0:
                    valid = False
                if state in (L, U) and source.byte_to_char[position + 1] < 0:
                    valid = False
                previous = state
            if valid and path[-1] in (O, L, U):
                valid_scores.append(sum(scores[index, tag] for index, tag in enumerate(path)))
        assert sum(scores[index, tag] for index, tag in enumerate(actual)) == pytest.approx(max(valid_scores))


def test_backward_reaches_semantic_byte_and_both_task_heads(tokenizer, model):
    model.train()
    text = "Your login code is 004219."
    batch = tokenizer.encode_batch([text])
    start = text.index("004219")
    target = build_boundary_targets(batch["metadata"], [[(start, start + 6)]])
    features = model.encode(batch)
    span = model.classify(features, torch.tensor([[start]]), torch.tensor([[start + 6]]))
    loss = F.cross_entropy(features.boundary_logits.flatten(0, 1), target.flatten())
    loss = loss + F.cross_entropy(span["purpose_logits"].flatten(0, 1), torch.tensor([0]))
    loss = loss + F.cross_entropy(span["status_logits"].flatten(0, 1), torch.tensor([0]))
    loss.backward()
    for parameter in (model.embedding.weight, model.byte_embedding.weight,
                      model.blocks[0].qkv.weight, model.boundaries.weight,
                      model.purpose.weight, model.status.weight):
        assert parameter.grad is not None and torch.isfinite(parameter.grad).all()
        assert parameter.grad.abs().sum() > 0


def test_empty_text_empty_candidates_and_invalid_inputs(tokenizer, model):
    batch = tokenizer.encode_batch([""])
    with torch.inference_mode():
        features = model.encode(batch)
        outputs = model.classify(features, torch.empty((1, 0), dtype=torch.long),
                                  torch.empty((1, 0), dtype=torch.long))
    assert outputs["purpose_logits"].shape == (1, 0, 7)
    assert outputs["status_logits"].shape == (1, 0, 4)
    assert decode_spans(features.boundary_logits, batch["metadata"], batch["byte_mask"]) == [[]]
    with pytest.raises(ValueError, match="invalid"):
        model.classify(features, torch.tensor([[0]]), torch.tensor([[1]]))
    with pytest.raises(ValueError, match="overlap"):
        build_boundary_targets([SourceMetadata.from_text("1234")], [[(0, 3), (2, 4)]])
    with pytest.raises(ValueError, match="exact"):
        build_boundary_targets([SourceMetadata.from_text("1234")], [[(0, 3, "xxx")]])


def test_geglu_and_maximum_length(tokenizer):
    config = ModelConfig(vocab_size=tokenizer.vocab_size, width=32, hidden=48,
                         layers=1, gated=True, max_positions=4, dropout=0)
    model = HybridOTPModel(config).eval()
    assert model.encode(tokenizer.encode_batch(["A"])).boundary_logits.shape == (1, 1, 5)
    with pytest.raises(ValueError, match="window"):
        model.encode(tokenizer.encode_batch(["abc xyz 0123456789 " * 4]))
