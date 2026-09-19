"""CUDA quality-contract checks; no CPU model inference or latency tests."""
import pytest
import torch

from otp_specialist.decoding import build_boundary_targets
from otp_specialist.joint_graph_decode import compose_status, decode_graph, source_token_mask
from otp_specialist.joint_graph_model import JointGraphModel, PairGrid, balanced_grid_bce
from otp_specialist.model import STATUSES
from otp_specialist.pretrained import EttinConfig, EttinTokenizer


@pytest.fixture(autouse=True)
def cuda_only():
    if not torch.cuda.is_available():
        pytest.skip("CUDA required; no CPU model fallback")
    torch.set_num_threads(1)


def test_ordered_low_rank_grid_and_gradient():
    module = PairGrid(12, 3, 4).cuda()
    hidden = torch.randn(2, 7, 12, device="cuda", requires_grad=True)
    logits = module(hidden)
    assert logits.shape == (2, 3, 7, 7)
    assert not torch.equal(logits, logits.transpose(-1, -2))
    logits.square().mean().backward()
    assert hidden.grad.abs().sum() > 0
    assert all(p.grad is not None and torch.isfinite(p.grad).all() for p in module.parameters())


def test_hard_pair_negatives_keep_gradient_despite_background():
    logits = torch.zeros(1, 1, 1, 30, 30, device="cuda", requires_grad=True)
    targets = torch.zeros_like(logits)
    targets[0, 0, 0, 1, 2] = 1
    hard = torch.zeros_like(logits, dtype=torch.bool)
    hard[0, 0, 0, 1, 2:4] = True
    balanced_grid_bce(logits, targets, hard).backward()
    assert logits.grad[0, 0, 0, 1, 2] == -.25
    assert logits.grad[0, 0, 0, 1, 3] == .25
    assert torch.count_nonzero(logits.grad) == 2
    empty = torch.zeros_like(hard)
    assert balanced_grid_bce(logits, targets, empty) == 0


def _source_case():
    text = "Alpha code α١٢٣٤٥٦. Beta code α١٢٣٤٥٦. Alpha is usable. Beta was revoked."
    tokenizer = EttinTokenizer.from_pretrained()
    batch = tokenizer.encode_batch([text, ""], device="cuda")
    value = "α١٢٣٤٥٦"
    positions = (text.index(value), text.rindex(value))
    codes = [{"start": start, "end": start + len(value), "text": value} for start in positions]
    evidence = [(text.index("Alpha is"), text.index(" Beta was")), (text.index("Beta was"), len(text))]
    n, length = batch["byte_ids"].shape[1], batch["input_ids"].shape[1]
    outputs = {"boundary_logits": torch.full((2, n, 5), -10., device="cuda"),
               "span_logits": torch.full((2, 2, length, length), -10., device="cuda"),
               "evidence_status_logits": torch.zeros((2, 4, length, length), device="cuda"),
               "purpose_logits": torch.zeros((2, 7, length, length), device="cuda"),
               "endpoint_logits": torch.full((2, 4, 2, length, length), -10., device="cuda")}
    boundary = build_boundary_targets(batch["metadata"], [codes, []], device="cuda")
    outputs["boundary_logits"].scatter_(2, boundary.clamp_min(0)[:, :, None], 10.)
    source = batch["metadata"][0]
    def tokens(start, end):
        left, right = source.byte_span(start, end)
        return int(batch["byte_to_token"][0, left]), int(batch["byte_to_token"][0, right - 1])
    code_tokens = [tokens(c["start"], c["end"]) for c in codes]
    event_tokens = [tokens(*e) for e in evidence]
    for i, (start, end) in enumerate(event_tokens):
        outputs["span_logits"][0, 1, start, end] = 10
        outputs["evidence_status_logits"][0, i, start, end] = 10
    for start, end in code_tokens:
        outputs["purpose_logits"][0, 0, start, end] = 10
    return outputs, batch, code_tokens, event_tokens


def _link(outputs, code, event):
    outputs["endpoint_logits"][0, 0, 0, code[0], event[0]] = 10
    outputs["endpoint_logits"][0, 0, 1, code[1], event[1]] = 10


def test_source_copy_and_link_intervention_are_required_for_status():
    outputs, batch, codes, events = _source_case()
    _link(outputs, codes[0], events[0]); _link(outputs, codes[1], events[1])
    predicted = decode_graph(outputs, batch)
    assert [p["status"] for p in predicted[0]["proposals"]] == ["current", "old"]
    assert [p["text"] for p in predicted[0]["proposals"]] == ["α١٢٣٤٥٦"] * 2
    assert predicted[0]["proposals"][0]["start"] != predicted[0]["proposals"][1]["start"]
    assert predicted[1]["proposals"] == [] and predicted[1]["graph"]["evidence"] == []
    assert source_token_mask(batch)[1].count_nonzero() == 0
    # Preserve source, boundaries, purposes and evidence labels; swap only links.
    outputs["endpoint_logits"].fill_(-10)
    _link(outputs, codes[0], events[1]); _link(outputs, codes[1], events[0])
    flipped = decode_graph(outputs, batch)[0]
    assert [p["status"] for p in flipped["proposals"]] == ["old", "current"]
    outputs["endpoint_logits"].fill_(-10)
    assert all(p["status"] == "unresolved" and p["score"] == 0
               for p in decode_graph(outputs, batch)[0]["proposals"])


def test_conflicts_multitarget_and_incomplete_endpoint_links():
    outputs, batch, codes, events = _source_case()
    _link(outputs, codes[0], events[0]); _link(outputs, codes[1], events[0])
    assert [p["status"] for p in decode_graph(outputs, batch)[0]["proposals"]] == ["current"] * 2
    _link(outputs, codes[0], events[1])
    assert decode_graph(outputs, batch)[0]["proposals"][0]["status"] == "unresolved"
    outputs["endpoint_logits"].fill_(-10)
    outputs["endpoint_logits"][0, 0, 0, codes[0][0], events[0][0]] = 10
    assert decode_graph(outputs, batch)[0]["proposals"][0]["status"] == "unresolved"
    assert compose_status([]) == "unresolved"
    assert compose_status(["current", "unresolved"]) == "unresolved"
    with pytest.raises(ValueError):
        compose_status(["invented"])


def test_nonfinite_and_excess_work_are_errors_not_successful_abstention():
    outputs, batch, _, _ = _source_case()
    limited = decode_graph(outputs, batch, max_pair_checks=1)
    assert limited[0]["error"] and limited[0]["proposals"] == []
    assert limited[1]["error"] is None
    outputs["endpoint_logits"][0, 0, 0, 0, 0] = float("nan")
    invalid = decode_graph(outputs, batch)
    assert "Nonfinite" in invalid[0]["error"]
    assert invalid[1]["error"] is None


def test_full_encoder_joint_gradients_and_offline_reload():
    torch.manual_seed(17)
    model = JointGraphModel(EttinConfig(dropout=0.), rank=8).cuda()
    tokenizer = EttinTokenizer.from_pretrained()
    batch = tokenizer.encode_batch(["Request Alpha supplies 123456. Alpha remains usable."], device="cuda")
    assert not hasattr(model, "status") and not hasattr(model, "span_hidden")
    outputs = model(batch)
    sum(value.square().mean() for value in outputs.values()).backward()
    for p in (model.backbone.get_input_embeddings().weight, model.backbone.layers[0].attn.Wqkv.weight,
              model.endpoint_grid.left.weight, model.evidence_grid.left.weight, model.boundaries.weight):
        assert p.grad is not None and torch.isfinite(p.grad).all() and p.grad.abs().sum() > 0
    with pytest.raises(RuntimeError):
        model.classify(None)
    restored = JointGraphModel(model.config, rank=8, load_pretrained=False).cuda().eval()
    restored.load_state_dict(model.state_dict(), strict=True)
    with torch.no_grad():
        first, second = model.eval()(batch), restored(batch)
    for key in first:
        torch.testing.assert_close(first[key], second[key], atol=0, rtol=0)
