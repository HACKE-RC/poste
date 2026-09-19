"""Small source-bound issuance/event graph; no encoder or gold-aware prediction.

Gold nodes are an explicit auxiliary-training/oracle option. The default path
decodes its own BIO anchors. Resource limits fail the entire document, never
truncate source proposals. Path scores are features, not calibrated beliefs.
"""

from __future__ import annotations

from dataclasses import dataclass
import math

import torch
from torch import nn
from torch.nn import functional as F


class BindingResourceError(ValueError):
    resource_failure_count = 1


@dataclass(frozen=True)
class BindingGraphConfig:
    source_width: int = 256
    width: int = 64
    max_nodes: int = 4096
    max_edges: int = 1_000_000

    def __post_init__(self):
        if min(self.source_width, self.width, self.max_nodes, self.max_edges) < 1:
            raise ValueError("Positive binding dimensions and resource limits required")


def _interval(node, text):
    start, end = node["start"], node["end"]
    if (type(start) is not int or type(end) is not int
            or not 0 <= start < end <= len(text)
            or node.get("text", text[start:end]) != text[start:end]):
        raise ValueError("Node/proposal must be an exact nonempty Unicode source interval")
    return start, end


def decode_anchors(logits, bounds, mask, text):
    """Argmax BIO5; orphan I starts a new span and is counted explicitly.

    A boundary inside another valid token's Unicode interval is rejected,
    never rounded. Repeated byte pieces with identical intervals are allowed.
    """
    if logits.shape != (len(bounds), 5):
        raise ValueError("BIO5 logits must align with source tokens")
    positions = bounds.detach().cpu().tolist()
    valid = mask.detach().cpu().tolist()
    tags = logits.detach().argmax(-1).cpu().tolist()
    nodes, active = [], None
    stats = {"orphan_i": 0, "rejected_inexact_boundaries": 0}

    def finish():
        nonlocal active
        if active is None:
            return
        start, end, kind = active
        if any(ok and (a < start < b or a < end < b)
               for (a, b), ok in zip(positions, valid, strict=True)):
            stats["rejected_inexact_boundaries"] += 1
        else:
            nodes.append({"start": start, "end": end, "text": text[start:end], "kind": kind})
        active = None

    for tag, (start, end), ok in zip(tags, positions, valid, strict=True):
        if not ok or tag == 0:
            finish()
            continue
        kind = "issuance" if tag in (1, 2) else "event"
        if tag in (1, 3) or active is None or active[2] != kind:
            if tag in (2, 4):
                stats["orphan_i"] += 1
            finish()
            active = (start, end, kind)
        else:
            active = (active[0], max(active[1], end), kind)
    finish()
    unique = {(n["start"], n["end"], n["kind"]): n for n in nodes}
    return list(unique.values()), stats


def compose_paths(link_probabilities, event_probabilities, issuance_probabilities,
                  assignment, *, intervention="none"):
    """Event classes: current, old, example, unresolved, irrelevant; NONE last link.

    Non-NONE columns alone contribute evidence. Absence of a link produces
    zero current evidence, not one-minus-revocation. Multiple current values
    are permitted. Interventions change links only, without re-encoding.
    """
    count, requests = assignment.shape
    events = event_probabilities.shape[0]
    if (link_probabilities.shape != (events, requests + 1)
            or event_probabilities.shape != (events, 5)
            or issuance_probabilities.shape != (requests, 7)):
        raise ValueError("Typed graph dimensions disagree")
    if intervention not in {"none", "shuffle", "erase"}:
        raise ValueError("Unknown link intervention")
    links = link_probabilities[:, :requests]
    if intervention == "shuffle":
        links = links.roll(1, dims=1)
    elif intervention == "erase":
        links = links * 0
    if events and requests:
        per_request = torch.stack([(links * event_probabilities[:, k, None]).amax(0)
                                   for k in range(5)], -1)
        strength = links.amax(0)
    else:
        per_request = assignment.new_zeros((requests, 5))
        strength = assignment.new_zeros(requests)
    if requests:
        evidence = (assignment[:, :, None] * per_request[None]).amax(1)
        purpose = (assignment[:, :, None] * issuance_probabilities[None]).amax(1)
        unbound = 1 - (assignment * strength[None]).amax(1)
    else:
        evidence, purpose = assignment.new_zeros((count, 5)), assignment.new_zeros((count, 7))
        unbound = assignment.new_ones(count)
    conflict = torch.minimum(evidence[:, 0], evidence[:, 1:4].amax(-1))
    status = torch.cat((evidence, unbound[:, None], conflict[:, None]), -1)
    return purpose, status


def prepare_gold_batch(documents, config=None):
    """Validate immutable CPU gold-node inputs once, then pad for one GPU call.

    Documents have the same named inputs as forward plus explicit ``nodes``.
    This helper never invokes a neural layer. Gold-only caches cannot be used
    for source-only prediction; that path must call forward(nodes=None).
    """
    config = config or BindingGraphConfig()
    if not documents:
        raise ValueError("At least one training document required")
    prepared = []
    for doc in documents:
        memory, bounds, mask, text = (doc[k] for k in ("memory_features", "token_bounds", "token_mask", "text"))
        if memory.device.type != "cpu" or bounds.device.type != "cpu" or mask.device.type != "cpu":
            raise ValueError("Prepare gold graphs once on CPU before moving batch tensors")
        if (memory.shape != (len(bounds), config.source_width) or memory.dtype != torch.float32
                or bounds.shape != (len(memory), 2) or bounds.dtype != torch.long
                or mask.shape != (len(memory),) or mask.dtype != torch.bool
                or not torch.isfinite(memory).all()):
            raise ValueError("Invalid immutable source cache")
        valid = bounds[mask]
        if (torch.any(valid[:, 0] < 0) or torch.any(valid[:, 1] > len(text))
                or torch.any(valid[:, 0] >= valid[:, 1]) or torch.any(valid[1:, 0] < valid[:-1, 0])):
            raise ValueError("Invalid source-order token coordinates")
        nodes = [{k: n[k] for k in ("start", "end", "text", "kind")} for n in doc["nodes"]]
        requests = sorted((n for n in nodes if n["kind"] == "issuance"), key=lambda n: (n["start"], n["end"]))
        events = sorted((n for n in nodes if n["kind"] == "event"), key=lambda n: (n["start"], n["end"]))
        if len(requests) + len(events) != len(nodes) or len({(n['start'], n['end'], n['kind']) for n in nodes}) != len(nodes):
            raise ValueError("Unknown or duplicate gold anchor")
        if len(nodes) > config.max_nodes or len(events) * (len(requests) + 1) > config.max_edges:
            raise BindingResourceError("Gold graph resource limit exceeded")
        weights = []
        for node in requests + events:
            start, end = _interval(node, text)
            selected = mask & (bounds[:, 0] < end) & (bounds[:, 1] > start)
            cursor = start
            for left, right in sorted(bounds[selected].tolist()):
                if left > cursor:
                    raise ValueError("Gold source anchor has a token hole")
                cursor = max(cursor, right)
            if cursor < end:
                raise ValueError("Gold anchor has incomplete source coverage")
            weights.append(selected.float() / selected.sum())
        candidates = doc["candidate_bounds"]
        if candidates.ndim != 2 or candidates.shape[1] != 2 or candidates.dtype != torch.long:
            raise ValueError("Candidate bounds must be int64 pairs")
        assignment = torch.zeros(len(candidates), len(requests))
        for i, (start, end) in enumerate(candidates.tolist()):
            _interval({"start": start, "end": end}, text)
            members = [j for j, n in enumerate(requests) if n["start"] <= start and end <= n["end"]]
            if not members:
                raise ValueError("Every gold candidate must belong to an explicit issuance")
            assignment[i, members] = 1 / len(members)
        positions = torch.zeros(len(events), len(requests) + 1, 4)
        for e, event in enumerate(events):
            for r, request in enumerate(requests):
                distance = ((event['start'] + event['end']) - (request['start'] + request['end'])) / (2 * max(1, len(text)))
                positions[e, r] = torch.tensor([distance, abs(distance),
                    event['start'] < request['end'] and request['start'] < event['end'], distance > 0])
        for key, classes in (("original_purpose_logits", 7), ("original_status_logits", 4)):
            if doc[key].shape != (len(candidates), classes) or not torch.isfinite(doc[key]).all():
                raise ValueError("Original class logits do not match candidates")
        prepared.append((doc, requests, events, weights, assignment, positions))
    b, n = len(prepared), max(len(d[0]['memory_features']) for d in prepared)
    r, e = max(len(d[1]) for d in prepared), max(len(d[2]) for d in prepared)
    c = max(len(d[0]['candidate_bounds']) for d in prepared)
    result = {"memory_features": torch.zeros(b, n, config.source_width), "token_mask": torch.zeros(b, n, dtype=torch.bool),
        "pool_weights": torch.zeros(b, r + e, n), "assignment": torch.zeros(b, c, r),
        "positions": torch.zeros(b, e, r + 1, 4), "issuance_mask": torch.zeros(b, r, dtype=torch.bool),
        "event_mask": torch.zeros(b, e, dtype=torch.bool), "candidate_mask": torch.zeros(b, c, dtype=torch.bool),
        "original_purpose_logits": torch.zeros(b, c, 7), "original_status_logits": torch.zeros(b, c, 4),
        "issuance_nodes": [], "event_nodes": [], "gold_anchors_supplied": True}
    for i, (doc, requests, events, weights, assignment, positions) in enumerate(prepared):
        ni, ri, ei, ci = len(doc['memory_features']), len(requests), len(events), len(doc['candidate_bounds'])
        result['memory_features'][i, :ni] = doc['memory_features'].detach()
        result['token_mask'][i, :ni] = doc['token_mask']
        if weights:
            w = torch.stack(weights)
            result['pool_weights'][i, :ri, :ni] = w[:ri]
            result['pool_weights'][i, r:r + ei, :ni] = w[ri:]
        result['assignment'][i, :ci, :ri] = assignment
        result['positions'][i, :ei, :ri] = positions[:, :ri]
        for key, length in (('issuance_mask', ri), ('event_mask', ei), ('candidate_mask', ci)):
            result[key][i, :length] = True
        for key in ('original_purpose_logits', 'original_status_logits'):
            result[key][i, :ci] = doc[key].detach()
        result['issuance_nodes'].append(requests)
        result['event_nodes'].append(events)
    return result


class BindingGraphModel(nn.Module):
    def __init__(self, config=None, *, correction_enabled=True):
        super().__init__()
        self.config = config or BindingGraphConfig()
        self.correction_enabled = correction_enabled
        c = self.config
        self.project = nn.Linear(c.source_width, c.width)
        self.anchors = nn.Linear(c.width, 5)
        self.event = nn.Linear(c.width, 5)
        self.issuance = nn.Linear(c.width, 7)
        self.event_query = nn.Linear(c.width, c.width)
        self.issuance_key = nn.Linear(c.width, c.width)
        self.position_bias = nn.Linear(4, 1)
        self.purpose_delta = nn.Linear(7, 7)
        self.status_delta = nn.Linear(7, 4)
        for layer in (self.purpose_delta, self.status_delta):
            nn.init.zeros_(layer.weight)
            nn.init.zeros_(layer.bias)
            layer.requires_grad_(correction_enabled)

    def forward_gold_batch(self, batch):
        """One padded neural call; no source scans, CPU copies or tensor-bool sync.

        All outputs retain masks. The final link column is NONE even when a
        document has fewer requests than the batch maximum. Auxiliary/task
        losses must mask padded nodes/candidates and use document reductions.
        """
        memory = F.gelu(self.project(batch['memory_features']))
        nodes = batch['pool_weights'] @ memory
        requests = batch['issuance_mask'].shape[1]
        rf, ef = nodes[:, :requests], nodes[:, requests:]
        none = memory.new_zeros((len(memory), 1, self.config.width))
        logits = self.event_query(ef) @ self.issuance_key(torch.cat((rf, none), 1)).transpose(1, 2) / math.sqrt(self.config.width)
        links = logits + self.position_bias(batch['positions']).squeeze(-1)
        event_logits, issuance_logits = self.event(ef), self.issuance(rf)
        ep = event_logits.softmax(-1) * batch['event_mask'][:, :, None]
        ip = issuance_logits.softmax(-1) * batch['issuance_mask'][:, :, None]
        probabilities = links[:, :, :requests].sigmoid() * batch['event_mask'][:, :, None] * batch['issuance_mask'][:, None]
        if ef.shape[1] and requests:
            per_request = (probabilities[:, :, :, None] * ep[:, :, None]).amax(1)
            strength = probabilities.amax(1)
        else:
            per_request = memory.new_zeros((len(memory), requests, 5))
            strength = memory.new_zeros((len(memory), requests))
        a = batch['assignment']
        if requests:
            evidence = (a[:, :, :, None] * per_request[:, None]).amax(2)
            purpose_features = (a[:, :, :, None] * ip[:, None]).amax(2)
            unbound = 1 - (a * strength[:, None]).amax(2)
        else:
            evidence = memory.new_zeros((*a.shape[:2], 5))
            purpose_features = memory.new_zeros((*a.shape[:2], 7))
            unbound = memory.new_ones(a.shape[:2])
        conflict = torch.minimum(evidence[:, :, 0], evidence[:, :, 1:4].amax(-1))
        status_features = torch.cat((evidence, unbound[:, :, None], conflict[:, :, None]), -1)
        purpose, status = batch['original_purpose_logits'], batch['original_status_logits']
        if self.correction_enabled:
            purpose = purpose + self.purpose_delta(purpose_features)
            status = status + self.status_delta(status_features)
        return {'anchor_logits': self.anchors(memory), 'issuance_logits': issuance_logits, 'event_logits': event_logits,
            'link_logits': links, 'purpose_features': purpose_features, 'status_features': status_features,
            'purpose_logits': purpose, 'status_logits': status, 'gold_anchors_supplied': True,
            'resource_failure_count': 0, **{k: batch[k] for k in ('token_mask', 'issuance_mask', 'event_mask', 'candidate_mask')}}

    def _pool(self, memory, bounds, mask, nodes, text):
        pooled, exact = [], []
        for node in nodes:
            start, end = _interval(node, text)
            selected = mask & (bounds[:, 0] < end) & (bounds[:, 1] > start)
            spans = bounds[selected].detach().cpu().tolist()
            cursor = start
            for left, right in sorted(spans):
                if left > cursor:
                    raise ValueError("Source token hole inside anchor/proposal")
                cursor = max(cursor, right)
            if cursor < end:
                raise ValueError("Anchor/proposal has incomplete source coverage")
            pooled.append(memory[selected].mean(0))
            exact.append(not any(left < start < right or left < end < right for left, right in spans))
        values = torch.stack(pooled) if pooled else memory.new_empty((0, self.config.width))
        return values, exact

    def forward(self, memory_features, token_bounds, token_mask, text, candidate_bounds,
                original_purpose_logits, original_status_logits, *, nodes=None,
                intervention="none"):
        c = self.config
        n = len(memory_features)
        if (memory_features.ndim != 2 or memory_features.shape[1] != c.source_width
                or token_bounds.shape != (n, 2) or token_mask.shape != (n,)
                or token_mask.dtype != torch.bool or token_bounds.dtype != torch.long):
            raise ValueError("Memory, Unicode bounds and boolean source mask disagree")
        if (not torch.isfinite(memory_features).all()
                or torch.any(token_mask & ((token_bounds[:, 0] < 0)
                    | (token_bounds[:, 1] > len(text))
                    | (token_bounds[:, 0] >= token_bounds[:, 1])))):
            raise ValueError("Invalid source memory or token coordinates")
        valid_bounds = token_bounds[token_mask]
        if torch.any(valid_bounds[1:, 0] < valid_bounds[:-1, 0]):
            raise ValueError("Source token observations must remain in source order")
        if candidate_bounds.ndim != 2 or candidate_bounds.shape[1] != 2 or candidate_bounds.dtype != torch.long:
            raise ValueError("Candidate bounds must be int64 [candidate,2]")
        count = len(candidate_bounds)
        if (original_purpose_logits.shape != (count, 7) or original_status_logits.shape != (count, 4)
                or not torch.isfinite(original_purpose_logits).all()
                or not torch.isfinite(original_status_logits).all()):
            raise ValueError("Every source proposal requires finite original class logits")
        candidates = [{"start": a, "end": b, "text": text[a:b]}
                      for a, b in candidate_bounds.detach().cpu().tolist()]
        for item in candidates:
            _interval(item, text)
        memory = F.gelu(self.project(memory_features))
        anchor_logits = self.anchors(memory)
        if nodes is None:
            selected, decode_stats = decode_anchors(anchor_logits, token_bounds, token_mask, text)
        else:
            selected = [{k: node[k] for k in ("start", "end", "text", "kind")} for node in nodes]
            decode_stats = {"orphan_i": 0, "rejected_inexact_boundaries": 0}
        seen = set()
        for node in selected:
            _interval(node, text)
            key = (node["start"], node["end"], node["kind"])
            if node["kind"] not in {"issuance", "event"} or key in seen:
                raise ValueError("Unknown or duplicate source node")
            seen.add(key)
        issuances = sorted((x for x in selected if x["kind"] == "issuance"), key=lambda x: (x["start"], x["end"]))
        events = sorted((x for x in selected if x["kind"] == "event"), key=lambda x: (x["start"], x["end"]))
        explicit = len(issuances)
        memberships = []
        for candidate in candidates:
            matches = [i for i, node in enumerate(issuances[:explicit])
                       if node["start"] <= candidate["start"] and candidate["end"] <= node["end"]]
            if not matches:
                matches = [len(issuances)]
                issuances.append({**candidate, "kind": "issuance", "implicit": True})
            memberships.append(matches)
        requests = len(issuances)
        if requests + len(events) > c.max_nodes or len(events) * (requests + 1) > c.max_edges:
            raise BindingResourceError("Binding graph exceeds declared resources; no proposals were selected or dropped")
        assignment = memory.new_zeros((count, requests))
        for i, indices in enumerate(memberships):
            assignment[i, indices] = 1 / len(indices)
        request_features, request_exact = self._pool(memory, token_bounds, token_mask, issuances, text)
        event_features, event_exact = self._pool(memory, token_bounds, token_mask, events, text)
        # NONE is a fixed zero feature processed by the same biased projection.
        request_with_none = torch.cat((request_features, memory.new_zeros((1, c.width))))
        q, k = self.event_query(event_features), self.issuance_key(request_with_none)
        logits = q @ k.T / math.sqrt(c.width)
        positions = memory.new_zeros((len(events), requests + 1, 4))
        if len(events) and requests:
            rb = memory.new_tensor([[x["start"], x["end"]] for x in issuances])
            eb = memory.new_tensor([[x["start"], x["end"]] for x in events])
            distance = (eb.mean(1)[:, None] - rb.mean(1)[None]) / max(1, len(text))
            overlap = (eb[:, 0, None] < rb[None, :, 1]) & (eb[:, 1, None] > rb[None, :, 0])
            positions[:, :requests] = torch.stack((distance, distance.abs(), overlap.to(memory.dtype),
                                                   (distance > 0).to(memory.dtype)), -1)
        link_logits = logits + self.position_bias(positions).squeeze(-1)
        event_logits, issuance_logits = self.event(event_features), self.issuance(request_features)
        purpose_features, status_features = compose_paths(link_logits.sigmoid(), event_logits.softmax(-1),
            issuance_logits.softmax(-1), assignment, intervention=intervention)
        purpose, status = original_purpose_logits, original_status_logits
        if self.correction_enabled:
            purpose = purpose + self.purpose_delta(purpose_features)
            status = status + self.status_delta(status_features)
        return {"anchor_logits": anchor_logits, "issuance_nodes": issuances, "event_nodes": events,
            "explicit_issuance_count": explicit, "issuance_logits": issuance_logits, "event_logits": event_logits,
            "link_logits": link_logits, "assignment": assignment, "purpose_features": purpose_features,
            "status_features": status_features, "purpose_logits": purpose, "status_logits": status,
            "anchor_exact_token_boundaries": {"issuance": request_exact, "event": event_exact},
            "decode_stats": decode_stats, "gold_anchors_supplied": nodes is not None,
            "resource_failure_count": 0, "intervention": intervention}
