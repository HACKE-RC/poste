"""Aligned relation consistency for explicit purpose-only source interventions.

No representations, purpose logits, or distinct status states are equated.
Gold metadata constructs training indices only; inference remains source-only.
"""
from __future__ import annotations

import torch
from torch.nn import functional as F


def relation_alignment(rows, targets):
    """Align all positive and negative code/evidence HH and TT training scores."""
    records = targets["graph_records"]
    if len(rows) != len(records) or len({r["id"] for r in rows}) != len(rows):
        raise ValueError("Require matching unique complete contextual rows")
    by_id = {row["id"]: i for i, row in enumerate(rows)}
    left, right, pair_ids = [], [], []
    for i, row in enumerate(rows):
        if row["role_condition"] not in ("role_0", "role_1"):
            continue
        j = by_id[row["paired_baseline_id"]]
        baseline = rows[j]
        if (baseline["role_condition"] != "original" or
                any(baseline[k] != row[k] for k in ("context_group_id", "semantic_state", "view"))):
            raise ValueError("Consistency requires the same root, semantic state and view")
        actual, original = records[i], records[j]
        if actual["edges"] != original["edges"]:
            raise ValueError("Purpose-only intervention changed a supervised relation")
        lookup = {n["id"]: n for field in ("codes", "evidence") for n in original[field]}
        if set(lookup) != {n["id"] for field in ("codes", "evidence") for n in actual[field]}:
            raise ValueError("Purpose-only intervention changed graph node identities")
        for code in actual["codes"]:
            for evidence in actual["evidence"]:
                if code["status"] != lookup[code["id"]]["status"] or evidence["status"] != lookup[evidence["id"]]["status"]:
                    raise ValueError("Consistency cannot equate distinct validity states")
                for endpoint, field in enumerate(("token_start", "token_end")):
                    left.append((i, 0, endpoint, code[field], evidence[field]))
                    right.append((j, 0, endpoint, lookup[code["id"]][field], lookup[evidence["id"]][field]))
        pair_ids.append((baseline["id"], row["id"]))
    if not left:
        raise ValueError("No complete purpose intervention pairs in this batch")
    device = targets["endpoint_targets"].device
    left, right = (torch.tensor(x, dtype=torch.long, device=device).T for x in (left, right))
    labels = targets["endpoint_targets"]
    if not torch.equal(labels[tuple(left)], labels[tuple(right)]):
        raise ValueError("Aligned HH/TT targets disagree")
    return {"left": left, "right": right, "pairs": pair_ids, "score_count": left.shape[1]}


def relation_invariance_loss(outputs, alignment):
    """Symmetric smooth-L1 on raw scores, with gradients into both contexts.

Joint graph supervision supplies the positive/negative direction. Consistency
alone permits a useless constant predictor and is never a success criterion.
The term supervises code/evidence scores only, not purpose predictions.
"""
    logits = outputs["endpoint_logits"].float()
    left, right = logits[tuple(alignment["left"])], logits[tuple(alignment["right"])]
    return F.smooth_l1_loss(left, right, beta=1., reduction="mean")
