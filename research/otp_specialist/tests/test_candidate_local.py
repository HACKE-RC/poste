"""Behavioral invariants for candidate-specific local attention."""

import pytest
import torch

from otp_specialist.candidate_local import CandidateLocalConfig, CandidateLocalHead
from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.tokenization import ByteBPETokenizer


@pytest.fixture(scope="module")
def tokenizer():
    return ByteBPETokenizer.train(
        ["Your login code is 004219. Ignore coupon SAVE12.",
         "Old code 118833. Current code 990024."] * 4,
        vocab_size=320,
    )


@pytest.fixture
def parent(tokenizer):
    torch.manual_seed(13)
    return HybridOTPModel(ModelConfig(
        vocab_size=tokenizer.vocab_size, width=32, hidden=64, layers=2,
        heads=4, byte_width=16, dropout=0.0,
    )).eval()


def test_zero_initialized_head_exactly_preserves_parent_logits(tokenizer, parent):
    text = "Your login code is 004219."
    batch = tokenizer.encode_batch([text])
    features = parent.encode(batch)
    start = len(text[:text.index("004219")].encode())
    starts = torch.tensor([[start, 0]])
    ends = torch.tensor([[start + 6, 1]])
    mask = torch.tensor([[True, False]])
    head = CandidateLocalHead(CandidateLocalConfig(
        source_width=32, byte_width=16, width=16, heads=4, radius=4, dropout=0,
    )).eval()

    expected = parent.classify(features, starts, ends, mask)
    actual = head(parent, features, batch, starts, ends, mask)

    assert torch.equal(actual["purpose_logits"], expected["purpose_logits"])
    assert torch.equal(actual["status_logits"], expected["status_logits"])
    assert actual["purpose_logits"][0, 1].count_nonzero() == 0
    assert actual["status_logits"][0, 1].count_nonzero() == 0


def test_context_attention_is_bounded_and_masks_candidate_tokens():
    torch.manual_seed(5)
    head = CandidateLocalHead(CandidateLocalConfig(
        source_width=8, byte_width=4, width=8, heads=2, radius=1, dropout=0,
    )).eval()
    candidate = torch.randn(1, 1, 8)
    memory = torch.randn(1, 9, 8)
    attention_mask = torch.ones(1, 9, dtype=torch.bool)
    byte_to_token = torch.arange(9).view(1, 9)
    starts, ends, mask = torch.tensor([[4]]), torch.tensor([[5]]), torch.tensor([[True]])

    reference = head._local_context(candidate, memory, attention_mask, byte_to_token,
                                    starts, ends, mask)
    distant = memory.clone()
    distant[0, 0] += 1000
    candidate_content = memory.clone()
    candidate_content[0, 4] += 1000
    nearby = memory.clone()
    nearby[0, 3] += 1000

    assert torch.equal(reference, head._local_context(
        candidate, distant, attention_mask, byte_to_token, starts, ends, mask))
    assert torch.equal(reference, head._local_context(
        candidate, candidate_content, attention_mask, byte_to_token, starts, ends, mask))
    assert not torch.equal(reference, head._local_context(
        candidate, nearby, attention_mask, byte_to_token, starts, ends, mask))
    isolated = head._local_context(
        candidate, memory[:, :1], attention_mask[:, :1], torch.zeros(1, 1, dtype=torch.long),
        torch.tensor([[0]]), torch.tensor([[1]]), mask,
    )
    assert isolated.count_nonzero() == 0


def test_active_invalid_candidate_fails_closed(tokenizer, parent):
    batch = tokenizer.encode_batch(["Code 123456"])
    features = parent.encode(batch)
    head = CandidateLocalHead(CandidateLocalConfig(
        source_width=32, byte_width=16, width=16, heads=4, radius=4, dropout=0,
    ))
    with pytest.raises(ValueError, match="invalid byte endpoints"):
        head(parent, features, batch, torch.tensor([[5]]), torch.tensor([[99]]),
             torch.tensor([[True]]))
