from collections import Counter

import torch

from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.retained_decoder_train import (
    RetainedSpanHead, document_loss, replacement_state, schedule, tensor_hash,
)


def model():
    torch.manual_seed(7)
    torch.set_num_threads(1)
    return HybridOTPModel(ModelConfig(vocab_size=280, width=32, hidden=64, layers=1,
                                       heads=4, byte_width=64, dropout=0.)).eval().requires_grad_(False)


def test_original_head_parity_and_only_allowed_tensors_change():
    original = model()
    before = {k: v.clone() for k, v in original.state_dict().items()}
    head = RetainedSpanHead(original).eval()
    assert sum(p.numel() for p in head.parameters()) == 17163
    features = torch.randn(3, 256)
    purpose, status = head(features)
    assert torch.equal(purpose, original.purpose(original.span_hidden(features)))
    assert torch.equal(status, original.status(original.span_hidden(features)))
    initial = tensor_hash(head.state_dict())
    optimizer = torch.optim.AdamW(head.parameters(), lr=.001)
    record = {"features": features, "purpose": torch.zeros(3, dtype=torch.long),
              "status": torch.ones(3, dtype=torch.long)}
    document_loss(head, record, "cpu").backward(); optimizer.step()
    updated, frozen = replacement_state(before, head)
    assert tensor_hash(head.state_dict()) != initial
    assert frozen > 0
    assert all(torch.equal(value, original.state_dict()[name]) for name, value in before.items())
    assert all(torch.equal(value, before[name]) for name, value in updated.items()
               if not name.startswith(("span_hidden.", "purpose.", "status.")))


def test_document_mean_is_invariant_to_repeating_its_candidate_and_empty_is_zero():
    head = RetainedSpanHead(model()).eval()
    one = {"features": torch.randn(1, 256), "purpose": torch.tensor([2]), "status": torch.tensor([1])}
    many = {key: value.repeat((4, 1) if key == "features" else (4,)) for key, value in one.items()}
    torch.testing.assert_close(document_loss(head, one, "cpu"), document_loss(head, many, "cpu"))
    empty = {key: value[:0] for key, value in one.items()}
    loss = document_loss(head, empty, "cpu")
    assert loss.item() == 0 and loss.requires_grad


def test_sampling_exposure_matches_fixed_protocol():
    common = schedule(4000, 250, 12, 17)
    auxiliary = schedule(79, 250, 4, 29)
    assert common == schedule(4000, 250, 12, 17)
    assert len({i for batch in common for i in batch}) == 3000
    counts = Counter(i for batch in auxiliary for i in batch)
    assert len(counts) == 79 and sum(counts.values()) == 1000
    assert set(counts.values()) == {12, 13}
