import copy

import pytest
import torch
from torch.nn import functional as F

from otp_specialist.binding_graph_model import (
    BindingGraphConfig, BindingGraphModel, BindingResourceError,
    compose_paths, decode_anchors, prepare_gold_batch,
)


def example():
    text = "é1 login; é1 reset; old; current"
    bounds = torch.tensor([[i, i + 1] for i in range(len(text))])
    mask = torch.ones(len(text), dtype=torch.bool)
    memory = torch.randn(len(text), 8)
    def node(value, kind):
        start = text.index(value)
        return {"start": start, "end": start + len(value), "text": value, "kind": kind}
    nodes = [node("é1 login", "issuance"), node("é1 reset", "issuance"),
             node("old", "event"), node("current", "event")]
    candidates = torch.tensor([[0, 2], [text.index("é1 reset"), text.index("é1 reset") + 2]])
    pp, ps = torch.randn(2, 7), torch.randn(2, 4)
    return (memory, bounds, mask, text, candidates, pp, ps), nodes


def small(**kwargs):
    return BindingGraphModel(BindingGraphConfig(source_width=8, width=6), **kwargs)


def test_exact_parameter_budget_and_zero_initialization_preserve_original_logits():
    model = BindingGraphModel()
    assert sum(p.numel() for p in model.parameters()) == 25966
    control = BindingGraphModel(correction_enabled=False)
    assert sum(p.numel() for p in control.parameters() if p.requires_grad) == 25966 - 88
    args, nodes = example()
    a = small()(*args, nodes=nodes)
    assert torch.equal(a["purpose_logits"], args[-2])
    assert torch.equal(a["status_logits"], args[-1])
    assert a["gold_anchors_supplied"] and a["resource_failure_count"] == 0


def test_source_containment_preserves_repeated_unicode_occurrences_and_label_independence():
    args, nodes = example()
    model = small()
    output = model(*args, nodes=nodes)
    assert output["issuance_nodes"][0]["start"] != output["issuance_nodes"][1]["start"]
    torch.testing.assert_close(output["assignment"], torch.eye(2))
    assert output["anchor_exact_token_boundaries"] == {"issuance": [True, True], "event": [True, True]}
    poisoned = [{**node, "purpose": "invented", "status": "invented"} for node in nodes]
    alternate = model(*args, nodes=poisoned)
    for key in ("anchor_logits", "link_logits", "event_logits", "issuance_logits", "status_features"):
        assert torch.equal(output[key], alternate[key])


def test_multiple_current_none_and_link_interventions_have_the_declared_meaning():
    assignment = torch.eye(2)
    purposes = F.one_hot(torch.tensor([0, 1]), 7).float()
    types = F.one_hot(torch.tensor([1, 0]), 5).float()
    links = torch.tensor([[1., 0., 0.], [0., 1., 0.]])
    _, status = compose_paths(links, types, purposes, assignment)
    assert status[0, 1] == 1 and status[0, 0] == 0
    assert status[1, 0] == 1 and status[1, 1] == 0
    _, swapped = compose_paths(links, types, purposes, assignment, intervention="shuffle")
    torch.testing.assert_close(swapped[:, :5], status.flip(0)[:, :5])
    for probability, mode in ((links, "erase"), (torch.tensor([[0., 0., 1.], [0., 0., 1.]]), "none")):
        _, absent = compose_paths(probability, types, purposes, assignment, intervention=mode)
        assert torch.equal(absent[:, :5], torch.zeros(2, 5))
        assert torch.equal(absent[:, 5], torch.ones(2))
    _, both = compose_paths(torch.tensor([[1., 1., 0.]]), types[1:], purposes, assignment)
    assert torch.equal(both[:, 0], torch.ones(2))
    _, conflict = compose_paths(torch.tensor([[1., 1., 0.], [1., 1., 0.]]), types, purposes, assignment)
    assert torch.equal(conflict[:, 6], torch.ones(2))


def test_predicted_path_never_injects_supplied_source_annotations():
    args, nodes = example()
    model = small()
    with torch.no_grad():
        model.anchors.weight.zero_()
        model.anchors.bias.copy_(torch.tensor([5., 0., 0., 0., 0.]))
    actual = model(*args)
    oracle = model(*args, nodes=nodes)
    assert actual["event_nodes"] == [] and actual["explicit_issuance_count"] == 0
    assert all(node["implicit"] for node in actual["issuance_nodes"])
    assert not actual["gold_anchors_supplied"] and len(oracle["event_nodes"]) == 2
    assert torch.equal(actual["status_features"][:, :5], torch.zeros(2, 5))


def test_real_auxiliary_gradients_and_matched_control_before_first_update():
    torch.manual_seed(17)
    args, nodes = example()
    candidate, control = small(), small(correction_enabled=False)
    control.load_state_dict(candidate.state_dict())
    gradients = []
    for model in (candidate, control):
        out = model(*args, nodes=nodes)
        loss = (F.cross_entropy(out["anchor_logits"], torch.zeros(len(args[0]), dtype=torch.long))
                + F.cross_entropy(out["event_logits"], torch.tensor([1, 0]))
                + F.cross_entropy(out["issuance_logits"], torch.tensor([0, 1]))
                + F.binary_cross_entropy_with_logits(out["link_logits"], torch.tensor([[1., 0., 0.], [0., 1., 0.]]))
                + F.cross_entropy(out["status_logits"], torch.tensor([1, 0])))
        loss.backward()
        gradients.append({name: p.grad.clone() for name, p in model.named_parameters() if p.grad is not None})
    for name in ("project.weight", "anchors.weight", "event.weight", "issuance.weight", "event_query.weight", "issuance_key.weight"):
        assert torch.isfinite(gradients[0][name]).all() and gradients[0][name].abs().sum() > 0
        assert torch.equal(gradients[0][name], gradients[1][name])
    assert gradients[0]["status_delta.weight"].abs().sum() > 0
    assert "status_delta.weight" not in gradients[1]


def test_padding_exclusion_and_gold_pool_boundary_diagnostic():
    args, nodes = example()
    model = small()
    before = model(*args, nodes=nodes)
    memory, bounds, mask, *rest = args
    padded = (torch.cat((memory, torch.full((2, 8), 1000.))),
              torch.cat((bounds, torch.tensor([[-1, -1], [-1, -1]]))),
              torch.cat((mask, torch.tensor([False, False]))), *rest)
    after = model(*padded, nodes=nodes)
    # Different GEMM row counts may change FP32 reduction order slightly.
    torch.testing.assert_close(before["event_logits"], after["event_logits"], atol=1e-6, rtol=1e-5)
    torch.testing.assert_close(before["link_logits"], after["link_logits"], atol=1e-6, rtol=1e-5)
    overlapping = copy.deepcopy(args)
    overlapping[1][0] = torch.tensor([0, 3])
    short = [{"start": 0, "end": 2, "text": args[3][:2], "kind": "issuance"}]
    result = model(*overlapping, nodes=short)
    assert result["anchor_exact_token_boundaries"]["issuance"][0] is False


def test_bio_decoder_unicode_and_split_boundary_rejection():
    text = "é a"
    bounds = torch.tensor([[0, 1], [1, 2], [2, 3]])
    scores = F.one_hot(torch.tensor([1, 2, 3]), 5).float()
    nodes, stats = decode_anchors(scores, bounds, torch.ones(3, dtype=torch.bool), text)
    assert [(n["text"], n["kind"]) for n in nodes] == [("é ", "issuance"), ("a", "event")]
    assert stats == {"orphan_i": 0, "rejected_inexact_boundaries": 0}
    # The first predicted node ends inside another source token's interval.
    nodes, stats = decode_anchors(F.one_hot(torch.tensor([1, 0]), 5).float(),
                                 torch.tensor([[0, 2], [1, 3]]), torch.ones(2, dtype=torch.bool), text)
    assert nodes == [] and stats["rejected_inexact_boundaries"] == 1


def test_empty_document_candidates_and_events_are_finite():
    model = small()
    out = model(torch.empty(0, 8), torch.empty(0, 2, dtype=torch.long), torch.empty(0, dtype=torch.bool),
                "", torch.empty(0, 2, dtype=torch.long), torch.empty(0, 7), torch.empty(0, 4))
    assert out["link_logits"].shape == (0, 1) and out["status_logits"].shape == (0, 4)
    assert out["issuance_nodes"] == out["event_nodes"] == []


def test_source_holes_invalid_copies_and_resource_exhaustion_fail_without_partial_result():
    args, nodes = example()
    model = small()
    invalid = copy.deepcopy(args)
    invalid[2][1] = False
    with pytest.raises(ValueError, match="hole"):
        model(*invalid, nodes=nodes)
    with pytest.raises(ValueError, match="exact"):
        model(*args, nodes=[{**nodes[0], "text": "bad copy"}])
    unordered = copy.deepcopy(args)
    unordered[1][[0, 1]] = unordered[1][[1, 0]]
    with pytest.raises(ValueError, match="source order"):
        model(*unordered, nodes=nodes)
    model = BindingGraphModel(BindingGraphConfig(source_width=8, width=6, max_nodes=3))
    with pytest.raises(BindingResourceError) as error:
        model(*args, nodes=nodes)
    assert error.value.resource_failure_count == 1
    model = BindingGraphModel(BindingGraphConfig(source_width=8, width=6, max_edges=5))
    with pytest.raises(BindingResourceError):
        model(*args, nodes=nodes)


def test_prepared_batch_preserves_values_and_gradients_with_variable_node_counts():
    torch.manual_seed(31)
    args, nodes = example()
    names = ('memory_features', 'token_bounds', 'token_mask', 'text', 'candidate_bounds',
             'original_purpose_logits', 'original_status_logits')
    first = {**dict(zip(names, args, strict=True)), 'nodes': nodes}
    second = {**first, 'candidate_bounds': args[4][:1], 'original_purpose_logits': args[5][:1],
              'original_status_logits': args[6][:1], 'nodes': [nodes[0], nodes[2]]}
    documents = [first, second]
    ordinary, fast = small(), small()
    with torch.no_grad():
        ordinary.status_delta.weight.normal_(std=.2)
        ordinary.purpose_delta.weight.normal_(std=.2)
    fast.load_state_dict(ordinary.state_dict())
    cache = prepare_gold_batch(documents, ordinary.config)
    batched = fast.forward_gold_batch(cache)
    loss, other = 0, 0
    for i, doc in enumerate(documents):
        single = ordinary(**doc)
        r, e, c = len(single['issuance_nodes']), len(single['event_nodes']), len(doc['candidate_bounds'])
        for key, value in (('purpose_logits', single['purpose_logits']), ('status_logits', single['status_logits']),
                           ('purpose_features', single['purpose_features']), ('status_features', single['status_features'])):
            torch.testing.assert_close(batched[key][i, :c], value, atol=1e-6, rtol=1e-5)
            loss = loss + value.square().sum()
            other = other + batched[key][i, :c].square().sum()
        columns = [*range(r), batched['link_logits'].shape[-1] - 1]
        selected = batched['link_logits'][i, :e][:, columns]
        torch.testing.assert_close(selected, single['link_logits'], atol=1e-6, rtol=1e-5)
        loss = loss + single['link_logits'].square().sum()
        other = other + selected.square().sum()
    loss.backward(); other.backward()
    for (name, a), (other_name, b) in zip(ordinary.named_parameters(), fast.named_parameters(), strict=True):
        assert name == other_name
        if a.grad is None:
            assert b.grad is None
        else:
            torch.testing.assert_close(a.grad, b.grad, atol=2e-6, rtol=2e-5)


def test_prepared_gold_batch_rejects_unbound_candidates_instead_of_padding_targets():
    args, nodes = example()
    names = ('memory_features', 'token_bounds', 'token_mask', 'text', 'candidate_bounds',
             'original_purpose_logits', 'original_status_logits')
    doc = {**dict(zip(names, args, strict=True)), 'nodes': [nodes[0], nodes[2]]}
    with pytest.raises(ValueError, match='explicit issuance'):
        prepare_gold_batch([doc], small().config)
