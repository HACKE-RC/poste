"""Source-only decoding for the joint graph; no annotation-derived proposals."""
from __future__ import annotations

import numpy as np

from .decoding import decode_spans
from .model import PURPOSES, STATUSES


def compose_status(statuses):
    """Missing or conflicting evidence cannot become a current credential."""
    unique = set(statuses)
    if not unique <= set(STATUSES):
        raise ValueError("Unknown evidence status")
    return next(iter(unique)) if len(unique) == 1 else "unresolved"


def source_token_mask(batch):
    """Select only token positions covering at least one actual source byte."""
    import torch

    mask = torch.zeros_like(batch["attention_mask"], dtype=torch.bool)
    # scatter_add avoids padded byte→token zero overwriting a valid first token.
    counts = torch.zeros_like(batch["input_ids"], dtype=torch.long)
    counts.scatter_add_(1, batch["byte_to_token"], batch["byte_mask"].long())
    return mask | (counts > 0)


def decode_graph(outputs, batch, *, max_pair_checks=1_000_000):
    """Return all predicted source codes and the graph used for their decisions.

    Fixed zero-logit node and endpoint thresholds are an experimental decoding
    rule. There is no top-k cap, gold injection, spelling match, or requirement
    that exactly one code is current. Returned action scores are binary policy
    outputs, not calibrated confidence estimates. An explicit work guard turns
    pathological quadratic proposal sets into per-message processing errors;
    it never silently drops proposals or counts an error as a correct abstain.
    """
    if type(max_pair_checks) is not int or max_pair_checks < 1:
        raise ValueError("Decoder pair-work budget must be positive")
    spans = decode_spans(outputs["boundary_logits"], batch["metadata"], batch["byte_mask"])
    arrays = {key: value.detach().float().cpu().numpy() for key, value in outputs.items()
              if key != "boundary_logits"}
    valid = source_token_mask(batch).detach().cpu().numpy()
    mapping = batch["byte_to_token"].detach().cpu().numpy()
    decoded = []
    for index, (source, codes) in enumerate(zip(batch["metadata"], spans, strict=True)):
        if any(not np.isfinite(value[index]).all() for value in arrays.values()):
            decoded.append({"proposals": [], "graph": {"codes": [], "referents": [], "evidence": [], "links": [[], [], [], []]},
                            "error": "Nonfinite joint source-grid logits"})
            continue
        length = valid.shape[1]
        allowed = valid[index, :, None] & valid[index, None, :] & np.triu(np.ones((length, length), dtype=bool))
        nodes = []
        for kind in range(2):
            pairs = np.argwhere((arrays["span_logits"][index, kind] >= 0) & allowed)
            entries = []
            for start, end in pairs.tolist():
                entry = {"token_start": start, "token_end": end,
                         "span_logit": float(arrays["span_logits"][index, kind, start, end])}
                if kind == 1:
                    entry["status"] = STATUSES[int(arrays["evidence_status_logits"][index, :, start, end].argmax())]
                entries.append(entry)
            nodes.append(entries)
        evidence = nodes[1]
        c, e, r = len(codes), len(evidence), len(nodes[0])
        pair_checks = c * e + c * r + e * r + r * max(0, r - 1)
        if pair_checks > max_pair_checks:
            decoded.append({"proposals": [], "graph": {"codes": [], "referents": [], "evidence": [], "links": [[], [], [], []]},
                            "error": f"Source graph needs {pair_checks} pair checks, exceeding explicit budget {max_pair_checks}",
                            "proposal_counts": {"codes": c, "referents": r, "evidence": e}})
            continue
        proposals, code_nodes = [], []
        for code in codes:
            left, right = int(mapping[index, code.start_byte]), int(mapping[index, code.end_byte - 1])
            purpose = PURPOSES[int(arrays["purpose_logits"][index, :, left, right].argmax())]
            linked = [i for i, item in enumerate(evidence)
                      if arrays["endpoint_logits"][index, 0, 0, left, item["token_start"]] >= 0
                      and arrays["endpoint_logits"][index, 0, 1, right, item["token_end"]] >= 0]
            status = compose_status([evidence[i]["status"] for i in linked])
            proposals.append({"start": code.start, "end": code.end, "text": code.text,
                              "purpose": purpose, "status": status,
                              "score": float(purpose in PURPOSES[:3] and status == "current"),
                              "boundary_confidence": code.confidence,
                              "linked_evidence_indices": linked})
            code_nodes.append({"token_start": left, "token_end": right,
                               "start": code.start, "end": code.end})
        typed_pairs = ((code_nodes, evidence), (code_nodes, nodes[0]), (evidence, nodes[0]), (nodes[0], nodes[0]))
        links = []
        for relation, (lefts, rights) in enumerate(typed_pairs):
            selected = []
            for i, left in enumerate(lefts):
                for j, right in enumerate(rights):
                    if relation == 3 and i == j:
                        continue
                    if (arrays["endpoint_logits"][index, relation, 0, left["token_start"], right["token_start"]] >= 0
                            and arrays["endpoint_logits"][index, relation, 1, left["token_end"], right["token_end"]] >= 0):
                        selected.append([i, j])
            links.append(selected)
        decoded.append({"proposals": proposals, "graph": {"codes": code_nodes, "referents": nodes[0],
                         "evidence": evidence, "links": links}, "error": None})
    return decoded
