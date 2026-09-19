"""CUDA source-only graph scoring with separate same-forward gold diagnostics."""
from __future__ import annotations

from collections import defaultdict

import numpy as np
import torch

from .joint_graph_data import make_graph_targets
from .joint_graph_decode import compose_status, decode_graph
from .joint_graph_model import RELATIONS
from .relational_surface_metrics import score_predictions
from .schema import PURPOSES, STATUSES


def _counts(predicted, gold):
    return {"predicted": len(predicted), "gold": len(gold), "correct": len(predicted & gold)}


def _endpoints(node):
    return node["token_start"], node["token_end"]


def inspect_graph(output, prediction, gold):
    """Index an already-computed grid; labels never enter the model forward."""
    arrays = {key: value.detach().float().cpu().numpy() for key, value in output.items()
              if key != "boundary_logits"}
    if any(not np.isfinite(value).all() for value in arrays.values()):
        raise FloatingPointError("Nonfinite oracle grids")
    predicted = prediction["graph"]
    node_counts = {field: _counts({_endpoints(n) for n in predicted[field]},
                                  {_endpoints(n) for n in gold[field]})
                   for field in ("codes", "referents", "evidence")}
    gold_nodes = {node["id"]: node for field in ("codes", "referents", "evidence") for node in gold[field]}
    typed = (("codes", "evidence"), ("codes", "referents"),
             ("evidence", "referents"), ("referents", "referents"))
    link_counts, oracle_link_counts = {}, {}
    for relation, (left, right) in enumerate(typed):
        expected = {(*_endpoints(gold_nodes[e["source"]]), *_endpoints(gold_nodes[e["target"]]))
                    for e in gold["edges"] if e["type"] == RELATIONS[relation]}
        actual = {(*_endpoints(predicted[left][i]), *_endpoints(predicted[right][j]))
                  for i, j in predicted["links"][relation]}
        oracle = {(*_endpoints(a), *_endpoints(b)) for a in gold[left] for b in gold[right]
                  if not (relation == 3 and a["id"] == b["id"])
                  and arrays["endpoint_logits"][relation, 0, a["token_start"], b["token_start"]] >= 0
                  and arrays["endpoint_logits"][relation, 1, a["token_end"], b["token_end"]] >= 0}
        link_counts[RELATIONS[relation]] = _counts(actual, expected)
        oracle_link_counts[RELATIONS[relation]] = _counts(oracle, expected)
    evidence = []
    for node in gold["evidence"]:
        start, end = _endpoints(node)
        evidence.append({"id": node["id"], "gold_status": node["status"],
                         "status": STATUSES[int(arrays["evidence_status_logits"][:, start, end].argmax())]})
    proposals = {(p["start"], p["end"]): p for p in prediction["proposals"]}
    candidates = []
    for code in gold["codes"]:
        start, end = _endpoints(code)
        attached = [i for i, node in enumerate(gold["evidence"])
                    if arrays["endpoint_logits"][0, 0, start, node["token_start"]] >= 0
                    and arrays["endpoint_logits"][0, 1, end, node["token_end"]] >= 0]
        true_links = {e["target"] for e in gold["edges"]
                      if e["type"] == "code_evidence" and e["source"] == code["id"]}
        actual = proposals.get((code["start"], code["end"]))
        candidates.append({"occurrence_id": code["occurrence_id"], "start": code["start"], "end": code["end"],
                           "gold_purpose": code["purpose"], "gold_status": code["status"],
                           "actual_purpose": actual["purpose"] if actual else None,
                           "actual_status": actual["status"] if actual else None,
                           "oracle_purpose": PURPOSES[int(arrays["purpose_logits"][:, start, end].argmax())],
                           "oracle_status": compose_status([evidence[i]["status"] for i in attached]),
                           "oracle_status_gold_edges": compose_status([e["status"] for e in evidence if e["id"] in true_links]),
                           "oracle_linked_evidence": [evidence[i]["id"] for i in attached]})
    return {"id": gold["id"], "source_sha256": gold["source_sha256"], "error": prediction.get("error"),
            "oracle_error": None, "diagnostic_error": None,
            "candidates": candidates, "evidence": evidence, "nodes": node_counts,
            "links": link_counts, "oracle_links": oracle_link_counts}


def failed_diagnostic(gold, error, prediction=None):
    actual = {(p["start"], p["end"]): p for p in prediction["proposals"]} if prediction else {}
    candidates = [{"occurrence_id": c["occurrence_id"], "start": c["start"], "end": c["end"],
                   "gold_purpose": c["purpose"], "gold_status": c["status"],
                   "actual_purpose": None, "actual_status": None, "oracle_purpose": None,
                   "oracle_status": None, "oracle_status_gold_edges": None, "oracle_linked_evidence": []}
                  for c in gold["codes"]]
    for candidate in candidates:
        proposal = actual.get((candidate["start"], candidate["end"]))
        if proposal is not None:
            candidate.update(actual_purpose=proposal["purpose"], actual_status=proposal["status"])
    nodes = {field: {"predicted": 0, "gold": len(gold[field]), "correct": 0}
             for field in ("codes", "referents", "evidence")}
    links = {kind: {"predicted": 0, "gold": sum(e["type"] == kind for e in gold["edges"]), "correct": 0}
             for kind in RELATIONS}
    return {"id": gold["id"], "source_sha256": gold["source_sha256"],
            "error": prediction.get("error") if prediction is not None else error,
            "oracle_error": error, "diagnostic_error": error,
            "candidates": candidates,
            "evidence": [{"id": e["id"], "gold_status": e["status"], "status": None} for e in gold["evidence"]],
            "nodes": nodes, "links": links, "oracle_links": links}


def swap_summary(programs, records, field="actual_status"):
    by_id = {record["id"]: record for record in records}
    roots = defaultdict(list)
    for program in programs:
        roots[program["root_program_id"]].append(program)
    pairs = []
    full_correct = 0
    for root, states in roots.items():
        if not any(p["counterfactual_kind"] == "event_target_swap" for p in states):
            continue
        if len(states) != 2:
            raise ValueError("Swap requires both source states")
        root_results = []
        for view in ("original", "renamed"):
            identifiers = [next(v["id"] for v in state["views"] if v["view"] == view) for state in states]
            observed = [by_id.get(identifier) for identifier in identifiers]
            error_key = "error" if field == "actual_status" else "oracle_error"
            correct = all(r is not None and not r.get(error_key) and r["candidates"]
                          and all(c[field] == c["gold_status"] for c in r["candidates"]) for r in observed)
            root_results.append(correct)
            tuples = [{c["occurrence_id"]: c[field] for c in r["candidates"]} if r else None for r in observed]
            scored = all(r is not None and not r.get(error_key) and r["candidates"]
                         and all(c[field] is not None for c in r["candidates"]) for r in observed)
            pairs.append({"root_program_id": root, "view": view, "ids": identifiers,
                          "correct": correct, "scored": scored, "unchanged_statuses": scored and tuples[0] == tuples[1]})
        full_correct += all(root_results)
    count = sum(p["correct"] for p in pairs)
    return {"pairs": len(pairs), "correct": count, "accuracy": count / len(pairs) if pairs else None,
            "roots": len(pairs) // 2, "all_four_view_correct_roots": full_correct,
            "unchanged_status_pairs": sum(p["unchanged_statuses"] for p in pairs), "records": pairs}


def summarize_diagnostics(records):
    candidates = [c for row in records for c in row["candidates"]]
    actual = [c for row in records if not row.get("error") for c in row["candidates"]]
    oracle = [c for row in records if not row.get("oracle_error") for c in row["candidates"]]
    evidence = [e for row in records if not row.get("oracle_error") for e in row["evidence"]]
    totals = {}
    for category in ("nodes", "links", "oracle_links"):
        sums = defaultdict(lambda: {"predicted": 0, "gold": 0, "correct": 0, "unscored_gold": 0})
        for row in records:
            for key, values in row[category].items():
                failed = row.get("oracle_error") if category == "oracle_links" else row.get("error") or row.get("diagnostic_error")
                if failed:
                    sums[key]["unscored_gold"] += values["gold"]
                else:
                    for name in ("predicted", "gold", "correct"):
                        sums[key][name] += values[name]
        for values in sums.values():
            values["scored_gold"] = values["gold"]
            values["gold"] += values["unscored_gold"]
            values["precision_on_scored"] = values["correct"] / values["predicted"] if values["predicted"] else None
            values["recall_on_scored"] = values["correct"] / values["scored_gold"] if values["scored_gold"] else None
            values["recall_lower_bound"] = values["correct"] / values["gold"] if values["gold"] else None
            values["recall_upper_bound"] = ((values["correct"] + values["unscored_gold"]) / values["gold"]
                                             if values["gold"] else None)
        totals[category] = dict(sums)
    return {"attempted": len(records), "errors": sum(bool(r.get("error")) for r in records),
            "oracle_errors": sum(bool(r.get("oracle_error")) for r in records),
            "actual_scored_gold_candidates": len(actual), "oracle_scored_gold_candidates": len(oracle),
            "gold_candidates": len(candidates), "proposals_recalled": sum(c["actual_status"] is not None for c in candidates),
            **{field + "_correct": sum(c[field] == c["gold_purpose" if "purpose" in field else "gold_status"]
                                       for c in (actual if field.startswith("actual_") else oracle))
               for field in ("actual_purpose", "actual_status", "oracle_purpose", "oracle_status", "oracle_status_gold_edges")},
            "evidence_nodes": sum(len(row["evidence"]) for row in records), "oracle_scored_evidence_nodes": len(evidence),
            "oracle_evidence_status_correct": sum(e["status"] == e["gold_status"] for e in evidence),
            **totals}


@torch.inference_mode()
def evaluate_graph(model, tokenizer, programs, *, batch_size=16, decoder=decode_graph, inspector=inspect_graph):
    rows = [view for program in programs for view in program["views"]]
    predictions, diagnostics, calls = [], [], 0
    model.eval()
    for offset in range(0, len(rows), batch_size):
        current = rows[offset:offset + batch_size]
        batch = tokenizer.encode_batch([r["text"] for r in current])
        if int(batch["attention_mask"].sum(1).max()) > 512:
            raise ValueError("Complete evaluation source exceeds the registered token cap")
        targets = make_graph_targets(current, batch)
        batch = {k: v.cuda() if isinstance(v, torch.Tensor) else v for k, v in batch.items()}
        calls += 1
        try:
            outputs = model(batch)
            decoded = decoder(outputs, batch)
        except Exception as error:
            message = type(error).__name__ + ": " + str(error)
            for row, gold in zip(current, targets["graph_records"], strict=True):
                predictions.append({"id": row["id"], "source_sha256": row["source_sha256"], "proposals": [], "error": message})
                diagnostics.append(failed_diagnostic(gold, message))
            continue
        for i, (row, prediction, gold) in enumerate(zip(current, decoded, targets["graph_records"], strict=True)):
            prediction.update(id=row["id"], source_sha256=row["source_sha256"])
            predictions.append(prediction)
            try:
                diagnostics.append(inspector({k: value[i] for k, value in outputs.items()}, prediction, gold))
            except Exception as error:
                message = type(error).__name__ + ": " + str(error)
                diagnostics.append(failed_diagnostic(gold, message, prediction))
    actions = score_predictions(programs, predictions)
    return {"predictions": predictions, "diagnostics": diagnostics, "actions": actions,
            "summary": summarize_diagnostics(diagnostics), "encoder_calls": calls,
            "swap": {field: swap_summary(programs, diagnostics, field)
                     for field in ("actual_status", "oracle_status", "oracle_status_gold_edges")}}
