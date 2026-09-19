"""Synthetic random tiny ModernBERT only: no pretrained weights/data/GPU."""
from copy import deepcopy
import io

import pytest
import torch
from transformers import ModernBertConfig

from otp_specialist.semantic_qa_interaction import InteractionQAModel, _setup, memory_query_layer


@pytest.fixture(autouse=True)
def single_thread():
    previous = torch.get_num_threads()
    torch.set_num_threads(1)
    yield
    torch.set_num_threads(previous)


def model(mode="independent", **overrides):
    torch.manual_seed(19)
    config = dict(vocab_size=32, hidden_size=16, intermediate_size=24, num_hidden_layers=7,
                  num_attention_heads=2, global_attn_every_n_layers=3, local_attention=4,
                  max_position_embeddings=64, pad_token_id=0, bos_token_id=1, eos_token_id=2,
                  attention_dropout=0., embedding_dropout=0., mlp_dropout=0.)
    config.update(overrides)
    return InteractionQAModel(ModernBertConfig(**config).to_dict(), {"input_dim": 16, "width": 8}, mode=mode)


def inputs():
    # Every ID, including adjacent pieces of a hypothetical Unicode glyph, stays
    # at its original sequential token position. Padding has unequal lengths.
    source = torch.tensor([[1, 3, 4, 5, 6, 7, 2], [1, 8, 9, 2, 0, 0, 0]])
    query = torch.tensor([[1, 10, 11, 2, 0], [1, 12, 13, 14, 2]])
    sm, qm = source != 0, query != 0
    tm = sm & (source != 1) & (source != 2)
    return {"source_ids": source, "source_mask": sm, "query_ids": query,
            "query_mask": qm, "token_mask": tm, "null_index": torch.zeros(2, dtype=torch.long)}


def native_pair(m, batch):
    s = m.backbone(input_ids=batch["source_ids"], attention_mask=batch["source_mask"]).last_hidden_state
    q = m.backbone(input_ids=batch["query_ids"], attention_mask=batch["query_mask"]).last_hidden_state
    return s, q


def loss(source, query):
    sw = torch.arange(source.numel(), dtype=source.dtype).reshape_as(source).sin()
    qw = torch.arange(query.numel(), dtype=query.dtype).reshape_as(query).cos()
    return (source * sw).sum() + (query * qw).sum()


def assert_grads_equal(a, b):
    for (an, ap), (bn, bp) in zip(a.named_parameters(), b.named_parameters(), strict=True):
        assert an == bn
        if ap.grad is None or bp.grad is None:
            assert ap.grad is bp.grad is None, an
        else:
            torch.testing.assert_close(ap.grad, bp.grad, rtol=0, atol=0, msg=an)


def test_independent_native_outputs_gradients_and_inventory_exact():
    original = model().train()
    intervention = deepcopy(original)
    batch = inputs()
    source, query = native_pair(original, batch)
    pair = intervention.encode_pair(batch)
    assert torch.equal(pair.source_final, source)
    assert torch.equal(pair.query_final, query)
    loss(source, query).backward()
    loss(pair.source_final, pair.query_final).backward()
    assert_grads_equal(original, intervention)
    assert set(original.state_dict()) == set(intervention.state_dict())
    assert all(key.startswith(("backbone.", "pointer.")) for key in intervention.state_dict())
    assert intervention.work_counts["extra_attention_padded_pairs"] == 0


def test_zero_source_memory_exact_native_parity_including_gradients():
    original = model()
    memory = deepcopy(original)
    memory.mode = "memory"
    batch = inputs()
    a = original.encode_pair(batch)
    b = memory.encode_pair(batch, source_memory_mask=torch.zeros_like(batch["source_mask"]))
    assert torch.equal(a.source_final, b.source_final)
    assert torch.equal(a.query_final, b.query_final)
    loss(a.source_final, a.query_final).backward()
    loss(b.source_final, b.query_final).backward()
    assert_grads_equal(original, memory)
    assert memory.work_counts["extra_source_qkv_padded_positions"] == 0


def test_memory_changes_only_query_final_and_has_live_source_prefix_gradient():
    independent = model()
    memory = deepcopy(independent)
    memory.mode = "memory"
    batch = inputs()
    a, b = independent.encode_pair(batch), memory.encode_pair(batch)
    assert torch.equal(a.source_final, b.source_final)
    assert torch.equal(a.source_penultimate, b.source_penultimate)
    assert not torch.equal(a.query_final[batch["query_mask"]], b.query_final[batch["query_mask"]])
    b.source_penultimate.retain_grad()
    # This loss uses query outputs ONLY; source-prefix gradients prove live KV.
    loss(torch.zeros_like(b.source_final), b.query_final).backward()
    grad = b.source_penultimate.grad
    assert grad is not None and bool(torch.isfinite(grad).all())
    assert float(grad[batch["source_mask"]].abs().sum()) > 0
    assert torch.count_nonzero(grad[~batch["source_mask"]]) == 0
    assert memory.work_counts == {"pair_calls": 1, "source_rows": 2, "query_rows": 2,
        "extra_source_qkv_padded_positions": 14, "extra_attention_padded_pairs": 140,
        "extra_attention_active_pairs": 96}


def test_pointer_output_and_roundtrip_have_no_added_parameters():
    independent, memory = model(), model("memory")
    assert sum(p.numel() for p in independent.parameters()) == sum(p.numel() for p in memory.parameters())
    memory.load_state_dict(independent.state_dict(), strict=True)
    out = memory(inputs())
    assert out.start.shape == out.end.shape == (2, 1, 7)
    assert bool(out.pair_valid.all())
    assert all(bool(torch.isfinite(t).all()) for t in (out.start, out.end, out.null))
    (out.null.sum() + out.start[0, 0, 1] + out.end[1, 0, 2]).backward()
    assert memory.pointer.start_key.weight.grad is not None
    buffer = io.BytesIO()
    torch.save(memory.state_dict(), buffer)
    buffer.seek(0)
    restored = model("memory")
    restored.load_state_dict(torch.load(buffer, weights_only=True), strict=True)
    again = restored(inputs())
    assert torch.equal(out.start, again.start) and torch.equal(out.null, again.null)


def test_source_padding_cannot_change_active_query_or_source_outputs():
    m = model("memory")
    batch = inputs()
    before = m.encode_pair(batch)
    altered = {k: v.clone() for k, v in batch.items()}
    altered["source_ids"][~batch["source_mask"]] = 23
    altered["query_ids"][~batch["query_mask"]] = 24
    after = m.encode_pair(altered)
    assert torch.equal(before.source_final[batch["source_mask"]], after.source_final[batch["source_mask"]])
    assert torch.equal(before.query_final[batch["query_mask"]], after.query_final[batch["query_mask"]])


def states_fixture():
    m, batch = model("memory"), inputs()
    _, masks, sr = _setup(m.backbone, batch["source_ids"], batch["source_mask"])
    _, qmasks, qr = _setup(m.backbone, batch["query_ids"], batch["query_mask"])
    s = torch.randn(2, 7, 16, requires_grad=True)
    q = torch.randn(2, 5, 16, requires_grad=True)
    args = (batch["query_mask"], batch["source_mask"], qr["full_attention"], sr["full_attention"],
            qmasks["full_attention"])
    return m.backbone.layers[-1], q, s, args


def test_memory_math_matches_manual_self_plus_source_attention_and_positions():
    layer, q, s, args = states_fixture()
    qm, sm, qr, sr, native_mask = args
    actual = memory_query_layer(layer, q, s, *args)
    cleanq, cleans = q.masked_fill(~qm[..., None], 0), s.masked_fill(~sm[..., None], 0)
    from otp_specialist.semantic_qa_interaction import _qkv
    query, qkey, qvalue = _qkv(layer.attn, layer.attn_norm(cleanq), qr)
    _, skey, svalue = _qkv(layer.attn, layer.attn_norm(cleans), sr)
    keys, values = torch.cat([qkey, skey], 2), torch.cat([qvalue, svalue], 2)
    allowed = torch.cat([qm, sm], -1)[:, None, None]
    weights = ((query @ keys.transpose(-1, -2)) / layer.attn.head_dim**.5).masked_fill(~allowed, -torch.inf).softmax(-1)
    attended = (weights @ values).transpose(1, 2).reshape_as(q)
    expected = cleanq + layer.attn.Wo(attended)
    expected = expected + layer.mlp(layer.mlp_norm(expected))
    torch.testing.assert_close(actual, expected, rtol=1e-6, atol=1e-6)
    actual[0, 0].mul(torch.arange(16)).sum().backward()
    assert float(q.grad[0, 2].abs().sum()) > 0  # other QUERY keys retained
    assert float(s.grad[0].abs().sum()) > 0
    assert torch.count_nonzero(q.grad[1]) == torch.count_nonzero(s.grad[1]) == 0
    assert qr[0].shape[1] == 5 and sr[0].shape[1] == 7  # independently indexed


def test_masked_source_nan_is_ignored_active_nan_rejected_and_empty_memory_legal():
    layer, q, s, args = states_fixture()
    sm = args[1]
    baseline = memory_query_layer(layer, q, s, *args)
    dirty = s.detach().clone().masked_fill(~sm[..., None], torch.nan)
    assert torch.equal(baseline, memory_query_layer(layer, q, dirty, *args))
    dirty[0, 0, 0] = torch.nan
    with pytest.raises(ValueError, match="Nonfinite"):
        memory_query_layer(layer, q, dirty, *args)
    empty = s[:, :0]
    empty_args = (args[0], sm[:, :0], args[2], tuple(x[:, :0] for x in args[3]), args[4])
    actual = memory_query_layer(layer, q, empty, *empty_args)
    expected = layer(q, attention_mask=args[4], position_embeddings=args[2])
    assert torch.equal(actual, expected) and bool(torch.isfinite(actual).all())


@pytest.mark.parametrize("which", ["source", "query"])
def test_empty_actual_sequences_fail_explicitly(which):
    batch = inputs()
    batch[which + "_mask"].zero_()
    with pytest.raises(ValueError, match="active token"):
        model().encode_pair(batch)
    batch[which + "_ids"] = batch[which + "_ids"][:, :0]
    batch[which + "_mask"] = batch[which + "_mask"][:, :0]
    with pytest.raises(ValueError, match="Nonempty"):
        model().encode_pair(batch)


def test_incompatible_configs_and_memory_padding_fail_instead_of_mutating():
    with pytest.raises(ValueError, match="final layer"):
        model(num_hidden_layers=6)
    with pytest.raises(ValueError, match="zero-dropout"):
        model(attention_dropout=.1)
    batch = inputs()
    with pytest.raises(ValueError, match="original source padding"):
        model("memory").encode_pair(batch, torch.ones_like(batch["source_mask"]))
    layer, query, source, args = states_fixture()
    layer.attn.config._attn_implementation = "eager"
    with pytest.raises(ValueError, match="SDPA"):
        memory_query_layer(layer, query, source, *args)
    layer.attn.config._attn_implementation = "sdpa"
    layer.attn.attention_dropout = .1
    with pytest.raises(ValueError, match="attention_dropout"):
        memory_query_layer(layer, query, source, *args)
