from copy import deepcopy
from types import SimpleNamespace
from unittest.mock import patch

import pytest
import torch
from torch import nn

from otp_specialist.pretrained import EttinConfig, EttinOTPModel, EttinTokenizer
from otp_specialist.semantic_otp_pointer import PointerTokenizer, QUESTIONS, SemanticOTPPointer


class TokenizerStub:
    is_fast = True
    pad_token_id = 0
    def __call__(self, texts, **kwargs):
        assert kwargs["truncation"] is False
        if texts == list(QUESTIONS):
            return {"input_ids": torch.tensor([[1, 8+i, 2] for i in range(11)]),
                    "attention_mask": torch.ones(11, 3, dtype=torch.long)}
        table = {
            "🌟 BASIL": ([1, 3, 4, 5, 2], [(0, 0), (0, 1), (0, 1), (1, 7), (0, 0)]),
            "AB 23": ([1, 6, 7, 2], [(0, 0), (0, 2), (2, 5), (0, 0)]),
            "": ([1, 2], [(0, 0), (0, 0)]),
            "   ": ([1, 3, 2], [(0, 0), (0, 3), (0, 0)]),
        }
        length = max(len(table[t][0]) for t in texts)
        ids, offsets, mask, specials = [], [], [], []
        for text in texts:
            row, bounds = table[text]
            pad = length-len(row)
            ids.append(row+[0]*pad); offsets.append(bounds+[(0, 0)]*pad)
            mask.append([1]*len(row)+[0]*pad)
            specials.append([1]+[0]*(len(row)-2)+[1]+[1]*pad)
        return {"input_ids": torch.tensor(ids), "attention_mask": torch.tensor(mask),
                "offset_mapping": torch.tensor(offsets), "special_tokens_mask": torch.tensor(specials)}


class LookupStub(nn.Module):
    """Tensor lookup only; no actual encoder or downloaded model runs."""
    def __init__(self):
        super().__init__()
        self.embedding = nn.Embedding(32, 8)
        self.config = SimpleNamespace(hidden_size=8, max_position_embeddings=64,
                                     to_dict=lambda: {"model_type": "modernbert", "hidden_size": 8})
        self.calls = 0
    def forward(self, input_ids, attention_mask):
        self.calls += 1
        return SimpleNamespace(last_hidden_state=self.embedding(input_ids)*attention_mask[:, :, None])


@pytest.fixture(autouse=True)
def one_thread():
    previous = torch.get_num_threads(); torch.set_num_threads(1)
    yield
    torch.set_num_threads(previous)


def make_model():
    torch.manual_seed(73)
    config = EttinConfig(byte_width=4, dropout=0., hf_config={"model_type": "modernbert", "hidden_size": 8})
    with patch("otp_specialist.pretrained.AutoModel.from_config", return_value=LookupStub()):
        return SemanticOTPPointer(config, pointer_config={"input_dim": 8, "width": 4})


def source():
    return PointerTokenizer(TokenizerStub()).encode_batch(["🌟 BASIL", "AB 23", ""])


def candidates():
    return (torch.tensor([[0, 5, 6], [3, 0, -7], [0, 0, 0]]),
            torch.tensor([[4, 10, 9], [5, 2, 999], [1, 1, 1]]),
            torch.tensor([[1, 1, 1], [1, 1, 0], [0, 0, 0]], dtype=torch.bool))


def test_tokenizer_preserves_original_byte_stack_and_full_unicode_offsets():
    texts = ["🌟 BASIL", "AB 23", "", "   "]
    old = EttinTokenizer(TokenizerStub()).encode_batch(texts)
    new = PointerTokenizer(TokenizerStub()).encode_batch(texts)
    for key, tensor in old.items():
        if key != "metadata":
            torch.testing.assert_close(new[key], tensor, rtol=0, atol=0)
    assert new["metadata"] == old["metadata"]
    assert new["source_content_byte_offsets"][0].tolist() == [[0, 0], [0, 4], [0, 4], [5, 10], [0, 0]]
    assert new["byte_to_token"][0, :4].tolist() == [1]*4  # Byte path remains FIRST owner.
    assert new["source_endpoint_mask"][0].tolist() == [False, True, True, True, False]
    assert not new["source_endpoint_mask"][2:].any()
    assert new["byte_character_boundaries"][0, :6].tolist() == [True, False, False, False, True, True]
    assert not new["uncovered_nonwhitespace_prefix"].any()
    assert PointerTokenizer(TokenizerStub()).encode("🌟 BASIL").metadata.text == "🌟 BASIL"


def test_inherited_boundary_parity_all_queries_once_and_canonical_endpoint_gather():
    model = make_model().eval(); batch = source()
    baseline = EttinOTPModel.encode(model, batch)
    features = model.encode(batch)
    for key, value in vars(baseline).items():
        torch.testing.assert_close(getattr(features, key), value, rtol=0, atol=0)
    model.refresh_descriptors(TokenizerStub())
    calls = model.backbone.calls
    output = model.classify(features, *candidates())
    p = features.scores
    # Full overlapping emoji group ends at token2, not first byte owner token1.
    expected = p.start[0, :, 1]+p.end[0, :, 2]-p.null[0]
    torch.testing.assert_close(torch.cat((output["purpose_logits"][0, 0], output["status_logits"][0, 0])), expected)
    # BASIL and inside-token ASI have the same semantic coverage, different copied bytes.
    torch.testing.assert_close(output["purpose_logits"][0, 1], output["purpose_logits"][0, 2], rtol=0, atol=0)
    again = model.classify(features, *candidates())
    assert model.backbone.calls == calls
    assert model.work_counts["pointer_calls"] == 1 and model.work_counts["completed_queries"] == 33
    assert model.work_counts["exact_candidates"] == 8 and model.work_counts["nonexact_covering_candidates"] == 2
    assert model.work_counts["gathered_candidate_scores"] == 110
    assert not output["purpose_logits"][~candidates()[2]].any()
    assert torch.equal(output["status_logits"], again["status_logits"])
    assert not any(k.startswith(("span_hidden.", "purpose.", "status.")) for k in model.state_dict())


def test_whitespace_prediction_is_neutral_retained_not_batch_failure_and_training_rejects():
    tokenizer = PointerTokenizer(TokenizerStub())
    model = make_model().eval(); model.refresh_descriptors(tokenizer)
    features = model.encode(tokenizer.encode_batch(["🌟 BASIL"]))
    starts, ends = torch.tensor([[4, 5]]), torch.tensor([[5, 10]])
    result = model.classify(features, starts, ends)
    assert not result["purpose_logits"][0, 0].any() and not result["status_logits"][0, 0].any()
    assert model.work_counts["whitespace_unrepresentable"] == 1
    assert model.work_counts["neutral_candidate_scores"] == 11
    assert model.work_counts["gathered_candidate_scores"] == 11
    score = result["purpose_logits"][0, 0].softmax(-1)[:3].sum()*result["status_logits"][0, 0].softmax(-1)[0]
    assert score.item() == pytest.approx(3/28)
    model.train(); model.refresh_descriptors(tokenizer, step=0)
    features = model.encode(tokenizer.encode_batch(["🌟 BASIL"]))
    with pytest.raises(ValueError, match="Gold training"):
        model.classify(features, starts, ends)


def test_gradients_reach_shared_source_query_and_retained_pointer_once():
    model = make_model(); model.refresh_descriptors(TokenizerStub(), step=0)
    features = model.encode(source()); output = model.classify(features, *candidates())
    loss = output["purpose_logits"][candidates()[2]].square().sum()+output["status_logits"][candidates()[2]].square().sum()
    loss.backward()
    grad = model.backbone.embedding.weight.grad
    assert torch.isfinite(grad).all() and grad[8:19].abs().sum() > 0 and grad[3:8].abs().sum() > 0
    assert all(p.grad is not None and torch.isfinite(p.grad).all() and p.grad.abs().sum() > 0 for p in model.pointer.parameters())
    with pytest.raises(ValueError, match="consumed"):
        model.classify(features, *candidates())
    with pytest.raises(ValueError, match="Already refreshed"):
        model.refresh_descriptors(TokenizerStub(), step=0)


def test_pointer_update_invalidates_projected_scores_but_not_raw_query_states():
    model = make_model().eval(); model.refresh_descriptors(TokenizerStub())
    features = model.encode(source()); model.classify(features, *candidates())
    cache = model._descriptors
    with torch.no_grad():
        model.pointer.start_key.weight.add_(.1)
    assert model._descriptors is cache
    with pytest.raises(ValueError, match="Stale pointer"):
        model.classify(features, *candidates())
    assert torch.isfinite(model.classify(model.encode(source()), *candidates())["purpose_logits"]).all()


def test_backbone_update_refresh_load_mode_and_device_invalidate_cache():
    model = make_model().eval(); model.refresh_descriptors(TokenizerStub())
    features = model.encode(source())
    with torch.no_grad(): model.backbone.embedding.weight.add_(.1)
    with pytest.raises(ValueError, match="stale"):
        model.classify(features, *candidates())
    model.refresh_descriptors(TokenizerStub())
    with pytest.raises(ValueError, match="stale"):
        model.classify(features, *candidates())
    model.load_state_dict(deepcopy(model.state_dict())); assert model._descriptors is None
    model.refresh_descriptors(TokenizerStub()); model.to("cpu"); assert model._descriptors is None
    model.refresh_descriptors(TokenizerStub()); model.train(); assert model._descriptors is None


def test_empty_slots_stay_zero_and_no_candidate_cap_or_regex_filter():
    model = make_model().eval(); model.refresh_descriptors(TokenizerStub())
    features = model.encode(source())
    for count in (0, 1):
        zeros = torch.zeros(3, count, dtype=torch.long)
        output = model.classify(features, zeros, zeros, torch.zeros_like(zeros, dtype=torch.bool))
        assert output["purpose_logits"].shape == (3, count, 7) and not output["purpose_logits"].any()
    assert model.work_counts["pointer_calls"] == 1 and model.work_counts["candidates"] == 0
    n = 301
    features = model.encode(PointerTokenizer(TokenizerStub()).encode_batch(["🌟 BASIL"]))
    result = model.classify(features, torch.full((1, n), 5), torch.full((1, n), 10))
    assert result["purpose_logits"].shape == (1, n, 7)
    assert model.work_counts["gathered_candidate_scores"] == n*11


def test_invalid_utf8_and_nonwhitespace_coverage_fail_explicitly():
    model = make_model().eval(); model.refresh_descriptors(TokenizerStub())
    inputs = PointerTokenizer(TokenizerStub()).encode_batch(["🌟 BASIL"])
    features = model.encode(inputs)
    with pytest.raises(ValueError, match="UTF8"):
        model.classify(features, torch.tensor([[1]]), torch.tensor([[4]]))
    inputs["uncovered_nonwhitespace_prefix"][:, 6:] = 1
    features = model.encode(inputs)
    with pytest.raises(ValueError, match="lack semantic"):
        model.classify(features, torch.tensor([[5]]), torch.tensor([[10]]))
    assert model.work_counts["coverage_failures"] == 1
    missing = dict(inputs); missing.pop("source_content_byte_offsets")
    with pytest.raises(ValueError, match="PointerTokenizer"):
        model.encode(missing)


def test_checkpoint_roundtrip_and_qa_transplant_preserve_all_byte_tensors():
    model = make_model().eval(); model.refresh_descriptors(TokenizerStub())
    old = deepcopy(model.state_dict())
    state = {k: v+.125 for k, v in old.items() if k.startswith(("backbone.", "pointer."))}
    payload = {"model_kind": "semantic_qa_pointer_v1", "model_state": state,
               "head_config": model.pointer_config, "backbone_config": model.backbone.config.to_dict(), "null_index": 0}
    model.load_qa_weights(payload); assert model._descriptors is None
    for key, value in model.state_dict().items():
        assert torch.equal(value, state.get(key, old[key]))
    changed = deepcopy(payload); changed["backbone_config"]["local_attention"] = 1
    with pytest.raises(ValueError, match="configuration"):
        model.load_qa_weights(changed)
    model.refresh_descriptors(TokenizerStub()); expected = model.classify(model.encode(source()), *candidates())
    other = make_model().eval(); other.load_state_dict(deepcopy(model.state_dict())); other.refresh_descriptors(TokenizerStub())
    actual = other.classify(other.encode(source()), *candidates())
    for key in expected: torch.testing.assert_close(expected[key], actual[key], rtol=0, atol=0)
    assert len(model.prototype_spec["entries"]) == 11 and len(model.prototype_spec["sha256"]) == 64
