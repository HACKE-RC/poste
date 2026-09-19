"""Same-forward task losses and observational gradients for the fixed V9 pair."""
from __future__ import annotations

from collections import Counter
import hashlib
import math

import torch
from torch.nn import functional as F

from .schema import PURPOSES, STATUSES

GROUP_PREFIXES = ("backbone.layers.5.", "backbone.layers.6.", "span_hidden.", "purpose.", "status.")
GROUP_NAMES = ("block5", "block6", "span_hidden", "purpose", "status")


def document_losses(outputs, rows, zero):
    """Match the legacy document mean, including zero for empty documents."""
    if len(outputs) != len(rows) or not rows:
        raise ValueError("Output and document axes differ")
    losses = {"purpose": [], "status": []}
    for output, row in zip(outputs, rows, strict=True):
        count = len(row["spans"])
        if not count:
            if output is not None:
                raise ValueError("Empty document unexpectedly has classifier output")
            for values in losses.values():
                values.append(zero)
            continue
        if output is None:
            raise ValueError("Annotated document has no classifier output")
        for name, labels in (("purpose", PURPOSES), ("status", STATUSES)):
            logits = output[name + "_logits"]
            if logits.shape != (1, count, len(labels)):
                raise ValueError("Classifier padding or occurrence axes changed")
            target = torch.tensor([labels.index(s[name]) for s in row["spans"]], device=logits.device)
            losses[name].append(F.cross_entropy(logits[0], target))
    return {name: torch.stack(values).mean() for name, values in losses.items()}


def reweight_task(legacy_task, status, weight):
    if weight == .25:
        return legacy_task  # No inactive addition or changed control graph.
    if weight == 1.:
        return legacy_task + .75 * status
    raise ValueError("Only the two prospectively registered status weights are allowed")


def named_groups(model):
    groups = {name: [] for name in GROUP_NAMES}
    for name, value in model.named_parameters():
        if value.requires_grad:
            matches = [group for group, prefix in zip(GROUP_NAMES, GROUP_PREFIXES) if name.startswith(prefix)]
            if len(matches) != 1:
                raise ValueError("Unexpected trainable gradient group")
            groups[matches[0]].append(value)
    if any(not values for values in groups.values()):
        raise ValueError("A registered parameter group is empty")
    return groups


def rng_state():
    return [torch.get_rng_state().clone()] + (
        [x.clone() for x in torch.cuda.get_rng_state_all()] if torch.cuda.is_initialized() else [])


def rng_hash(states):
    return [hashlib.sha256(x.cpu().numpy().tobytes()).hexdigest() for x in states]


def same_tensors(left, right):
    return len(left) == len(right) and all(
        (a is None and b is None) or (a is not None and b is not None and
         a.shape == b.shape and a.dtype == b.dtype and torch.equal(a, b))
        for a, b in zip(left, right, strict=True))


def grads(loss, parameters):
    if not loss.requires_grad:
        return tuple(None for _ in parameters)
    values = torch.autograd.grad(loss, parameters, retain_graph=True, allow_unused=True)
    if any(x is not None and not bool(torch.isfinite(x).all()) for x in values):
        raise ValueError("Nonfinite diagnostic gradient")
    return values


def squared(values):
    return sum(float(x.detach().double().square().sum()) for x in values if x is not None)


def cosine(left, right):
    norm = math.sqrt(squared(left) * squared(right))
    if not norm:
        return None
    dot = sum(float((a.detach().double() * b.detach().double()).sum())
              for a, b in zip(left, right, strict=True) if a is not None and b is not None)
    return max(-1., min(1., dot / norm))


def sum_gradients(left, right):
    return [b if a is None else a if b is None else a + b for a, b in zip(left, right, strict=True)]


def observe_gradients(total, components, groups, weight, check_total=False):
    """No forward, RNG draw, backward accumulation or optimizer mutation."""
    parameters = [p for values in groups.values() for p in values]
    before_rng = rng_state()
    before_accumulated = [None if p.grad is None else p.grad.detach().clone() for p in parameters]
    before_total = grads(total, parameters) if check_total else None
    observed = {name: grads(loss, parameters) for name, loss in components.items()}
    report, offset = {}, 0
    for group, parameters_in_group in groups.items():
        width = len(parameters_in_group)
        values = {name: gradients[offset:offset + width] for name, gradients in observed.items()}
        offset += width
        terms = {}
        for name, gradients in values.items():
            norm = math.sqrt(squared(gradients))
            terms[name] = {"raw_l2": norm, "weighted_l2": norm * (weight if name == "status_ce" else 1.),
                           "connected_tensors": sum(x is not None for x in gradients)}
            if name == "status_ce":
                terms[name].update(weight_025_l2=norm * .25, weight_100_l2=norm)
        item = {"components": terms}
        if group in {"block5", "block6", "span_hidden"}:
            retention = sum_gradients(values["purpose_kl"], values["boundary_ce"])
            item["cosine"] = {
                "purpose_status": cosine(values["purpose_ce"], values["status_ce"]),
                "status_retention": cosine(values["status_ce"], retention),
                "purpose_retention": cosine(values["purpose_ce"], retention)}
        report[group] = item
    after_total = grads(total, parameters) if check_total else None
    after_rng = rng_state()
    if not same_tensors(before_rng, after_rng) or not same_tensors(before_accumulated, [p.grad for p in parameters]):
        raise ValueError("Gradient observation changed RNG or accumulated .grad")
    if check_total and not same_tensors(before_total, after_total):
        raise ValueError("Diagnostics changed same-graph total gradients")
    return {"groups": report, "same_graph_total_checked": check_total,
            "total_gradients_exact": True if check_total else None,
            "rng_unchanged": True, "accumulated_grad_unchanged": True,
            "rng_sha256": rng_hash(before_rng), "extra_forward_calls": 0}


def label_counts(rows):
    return {cohort: {name: dict(Counter(s[name] for r in part for s in r["spans"]))
                    for name in ("purpose", "status")}
            for cohort, part in (("common", rows[:12]), ("auxiliary", rows[12:]))}


def parameter_snapshot(groups):
    return {name: [p.detach().clone() for p in values] for name, values in groups.items()}


def update_norms(groups, before):
    return {name: math.sqrt(sum(float((p.detach().double() - old.double()).square().sum())
                               for p, old in zip(values, before[name], strict=True)))
            for name, values in groups.items()}
