"""Random tiny synthetic models only; no pretrained/data/GPU execution."""
from copy import deepcopy

import pytest
import torch
from transformers import ModernBertConfig

from otp_specialist.pretrained import EttinConfig, EttinOTPModel
from otp_specialist.semantic_otp_interaction import SemanticOTPInteraction, finish_memory_queries
from otp_specialist.semantic_otp_pointer import PointerTokenizer, SemanticOTPPointer
from otp_specialist.semantic_qa_interaction import _qkv, _setup, memory_query_layer
from test_semantic_otp_pointer import TokenizerStub, source, candidates


@pytest.fixture(autouse=True)
def one_thread():
    before = torch.get_num_threads()
    torch.set_num_threads(1)
    yield
    torch.set_num_threads(before)


def model(mode="memory", chunk=32):
    torch.manual_seed(91)
    config = ModernBertConfig(vocab_size=32, hidden_size=16, intermediate_size=24, num_hidden_layers=7,
        num_attention_heads=2, global_attn_every_n_layers=3, local_attention=4, max_position_embeddings=64,
        pad_token_id=0, bos_token_id=1, eos_token_id=2, attention_dropout=0., embedding_dropout=0., mlp_dropout=0.)
    return SemanticOTPInteraction(EttinConfig(byte_width=4, dropout=0., hf_config=config.to_dict()),
        pointer_config={"input_dim": 16, "width": 8}, mode=mode, query_chunk_size=chunk)


def test_independent_source_bytes_logits_queries_and_state_match_original_pointer():
    m = model("independent").eval()
    original = SemanticOTPPointer(m.config, pointer_config=m.pointer_config).eval()
    original.load_state_dict(deepcopy(m.state_dict()), strict=True)
    m.refresh_descriptors(TokenizerStub()); original.refresh_descriptors(TokenizerStub())
    batch = source()
    a, b = m.encode(batch), original.encode(batch)
    for key in ("boundary_logits", "byte_features", "semantic_features", "projected_semantic", "byte_mask", "attention_mask"):
        torch.testing.assert_close(getattr(a, key), getattr(b, key), atol=0, rtol=0)
    actual, expected = m.classify(a, *candidates()), original.classify(b, *candidates())
    for key in actual: torch.testing.assert_close(actual[key], expected[key], atol=0, rtol=0)
    assert m.state_dict().keys() == original.state_dict().keys()
    assert m.work_counts["memory_attention_chunk_calls"] == 0
    assert m.work_counts["query_final_rows"] == 11
    assert m.work_counts["query_qkv_projection_positions"] == 33


def test_factored_attention_matches_repeated_projection_outputs_and_all_gradients():
    m = model()
    layer = m.backbone.layers[-1]
    other = deepcopy(layer)
    source_ids = torch.tensor([[1, 3, 4, 2], [1, 6, 2, 0]])
    query_ids = torch.tensor([[1, 8, 2], [1, 9, 2], [1, 2, 0]])
    sm, qm = source_ids != 0, query_ids != 0
    _, _, sr = _setup(m.backbone, source_ids, sm)
    _, qmask, qr = _setup(m.backbone, query_ids, qm)
    sr, qr = sr["full_attention"], qr["full_attention"]
    s = torch.randn(2, 4, 16, requires_grad=True)
    q = torch.randn(3, 3, 16, requires_grad=True)
    s2, q2 = s.detach().clone().requires_grad_(), q.detach().clone().requires_grad_()
    qkv = _qkv(layer.attn, layer.attn_norm(q.masked_fill(~qm[..., None], 0)), qr)
    _, sk, sv = _qkv(layer.attn, layer.attn_norm(s.masked_fill(~sm[..., None], 0)), sr)
    actual = finish_memory_queries(layer, q, qm, qkv, (sk, sv), sm, chunk_size=2)
    docs = torch.arange(2).repeat_interleave(3)
    questions = torch.arange(3).repeat(2)
    # RoPE is position-only and has leading broadcast dimension1.
    expected = memory_query_layer(other, q2[questions], s2[docs], qm[questions], sm[docs], qr, sr, None).reshape(2, 3, 3, 16)
    torch.testing.assert_close(actual, expected, atol=1e-6, rtol=1e-6)
    weights = torch.arange(actual.numel()).reshape_as(actual).sin()
    (actual * weights).sum().backward(); (expected * weights).sum().backward()
    torch.testing.assert_close(s.grad, s2.grad, atol=2e-6, rtol=2e-5)
    torch.testing.assert_close(q.grad, q2.grad, atol=2e-6, rtol=2e-5)
    for (an, a), (bn, b) in zip(layer.named_parameters(), other.named_parameters(), strict=True):
        assert an == bn
        torch.testing.assert_close(a.grad, b.grad, atol=3e-6, rtol=3e-5, msg=an)


def test_memory_has_unchanged_byte_path_live_source_queries_and_shared_projection_work():
    m = model(chunk=4)
    m.refresh_descriptors(TokenizerStub(), step=0)
    batch = source()
    expected = EttinOTPModel.encode(m, batch)
    features = m.encode(batch)
    assert torch.equal(features.boundary_logits, expected.boundary_logits)
    features.source_prefix.retain_grad(); m._descriptors["prefix"].retain_grad()
    output = m.classify(features, *candidates())
    work = m.work_counts
    assert work["source_encoder_calls"] == 1 and work["descriptor_prefix_calls"] == 1
    assert work["source_qkv_projection_positions"] == 3 * 5  # Not33*5.
    assert work["query_qkv_projection_positions"] == 11 * 3
    assert work["memory_attention_chunk_calls"] == 9 and work["completed_queries"] == 33
    assert work["memory_attention_padded_pairs"] == 3 * 11 * 2 * 3 * 5
    before = deepcopy(m.work_counts)
    again = m.classify(features, *candidates())
    assert torch.equal(output["status_logits"], again["status_logits"])
    assert m.work_counts["source_qkv_projection_positions"] == before["source_qkv_projection_positions"]
    mask = candidates()[2]
    (output["purpose_logits"][mask].square().sum() + output["status_logits"][mask].square().sum()).backward()
    assert features.source_prefix.grad.abs().sum() > 0
    assert m._descriptors["prefix"].grad.abs().sum() > 0
    assert all(p.grad is not None and torch.isfinite(p.grad).all() and p.grad.abs().sum() > 0 for p in m.pointer.parameters())
    with pytest.raises(ValueError, match="consumed"): m.classify(features, *candidates())
    with pytest.raises(ValueError, match="Already refreshed"): m.refresh_descriptors(TokenizerStub(), step=0)


def test_chunking_outputs_and_gradients_match_without_query_or_candidate_caps():
    a, b = model(chunk=1), model(chunk=128)
    a.refresh_descriptors(TokenizerStub(), step=0); b.refresh_descriptors(TokenizerStub(), step=0)
    left, right = a.classify(a.encode(source()), *candidates()), b.classify(b.encode(source()), *candidates())
    for key in left: torch.testing.assert_close(left[key], right[key], atol=2e-6, rtol=2e-6)
    for output in (left, right): sum(value.square().sum() for value in output.values()).backward()
    for (an, ap), (bn, bp) in zip(a.named_parameters(), b.named_parameters(), strict=True):
        assert an == bn
        if ap.grad is None: assert bp.grad is None
        else: torch.testing.assert_close(ap.grad, bp.grad, atol=1e-4, rtol=1e-4, msg=an)
    a.eval(); a.refresh_descriptors(TokenizerStub())
    features = a.encode(PointerTokenizer(TokenizerStub()).encode_batch(["🌟 BASIL"]))
    out = a.classify(features, torch.full((1, 301), 5), torch.full((1, 301), 10))
    assert out["purpose_logits"].shape == (1, 301, 7)
    assert a.work_counts["completed_queries"] == 44


def test_eval_cache_invalidates_weights_refresh_mode_and_device():
    m = model().eval(); m.refresh_descriptors(TokenizerStub())
    features = m.encode(source()); m.classify(features, *candidates())
    with torch.no_grad(): m.pointer.start_key.weight.add_(.1)
    with pytest.raises(ValueError, match="Stale pointer"): m.classify(features, *candidates())
    m.classify(m.encode(source()), *candidates())
    with torch.no_grad(): next(m.backbone.parameters()).add_(.01)
    with pytest.raises(ValueError, match="stale"): m.classify(m.encode(source()), *candidates())
    m.refresh_descriptors(TokenizerStub())
    with pytest.raises(ValueError, match="stale"): m.classify(features, *candidates())
    m.load_state_dict(deepcopy(m.state_dict())); assert m._descriptors is None
    m.refresh_descriptors(TokenizerStub()); m.to("cpu"); assert m._descriptors is None
    m.refresh_descriptors(TokenizerStub()); m.train(); assert m._descriptors is None


def test_strict_interaction_qa_transplant_preserves_byte_heads_and_mode():
    m = model().eval()
    original = deepcopy(m.state_dict())
    state = {k: v + .01 for k, v in original.items() if k.startswith(("backbone.", "pointer."))}
    checkpoint = {"model_kind": "semantic_qa_interaction_v1", "mode": "memory", "model_state": state,
                  "head_config": m.pointer_config, "backbone_config": m.backbone.config.to_dict(), "null_index": 0}
    m.load_qa_weights(checkpoint)
    assert all(torch.equal(v, state.get(k, original[k])) for k, v in m.state_dict().items())
    for key, value in (("mode", "independent"), ("model_kind", "semantic_qa_pointer_v1"), ("null_index", 1)):
        with pytest.raises(ValueError): m.load_qa_weights(checkpoint | {key: value})
    bad = deepcopy(checkpoint); bad["model_state"]["pointer.start_key.weight"][0, 0] = torch.nan
    with pytest.raises(ValueError): m.load_qa_weights(bad)
    m.refresh_descriptors(TokenizerStub()); expected = m.classify(m.encode(source()), *candidates())
    other = model().eval(); other.load_state_dict(deepcopy(m.state_dict())); other.refresh_descriptors(TokenizerStub())
    actual = other.classify(other.encode(source()), *candidates())
    for key in expected: torch.testing.assert_close(expected[key], actual[key], atol=0, rtol=0)


def test_no_proposals_still_scores_all_questions_and_whitespace_stays_neutral():
    m = model().eval(); m.refresh_descriptors(TokenizerStub())
    f = m.encode(source())
    empty = torch.empty(3, 0, dtype=torch.long)
    out = m.classify(f, empty, empty)
    assert out["purpose_logits"].shape == (3, 0, 7) and m.work_counts["completed_queries"] == 33
    f = m.encode(PointerTokenizer(TokenizerStub()).encode_batch(["🌟 BASIL"]))
    out = m.classify(f, torch.tensor([[4]]), torch.tensor([[5]]))
    assert not out["purpose_logits"].any() and not out["status_logits"].any()
    assert m.work_counts["neutral_candidate_scores"] == 11
