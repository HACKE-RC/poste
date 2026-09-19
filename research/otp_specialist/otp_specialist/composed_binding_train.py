"""Matched decision-loss controls for mandatory typed-path source binding."""
from __future__ import annotations

import argparse
import json
from pathlib import Path

import torch

from .composed_binding import _balanced_signed_loss, composed_binding_loss, endpoint_pair_scores
from .contextual_otp_train import PROJECT, run
from .experiment import write_json
from .joint_graph_model import joint_graph_loss


def direct_bottleneck_loss(outputs, records):
    """Same document/class balance as the path loss, using the direct HH/TT head."""
    losses = []
    for matrix, record in zip(outputs["endpoint_logits"], records, strict=True):
        scores = endpoint_pair_scores(matrix, 0, record["codes"], record["evidence"])
        codes = {n["id"]: i for i, n in enumerate(record["codes"])}
        evidence = {n["id"]: i for i, n in enumerate(record["evidence"])}
        labels = torch.zeros(scores.shape, dtype=torch.bool, device=matrix.device)
        for edge in record["edges"]:
            if edge["type"] == "code_evidence":
                labels[codes[edge["source"]], evidence[edge["target"]]] = True
        losses.append(_balanced_signed_loss(scores, labels))
    return torch.stack(losses).mean()


def decision_loss(outputs, targets, *, composed):
    # The caller constructed targets with make_graph_targets, which rejects
    # partial annotations. Labels only index losses after the source forward.
    base, terms = joint_graph_loss(outputs, targets)
    extra = (composed_binding_loss(outputs, targets["graph_records"], annotations_complete=True)
             if composed else direct_bottleneck_loss(outputs, targets["graph_records"]))
    total = base + extra
    return total, {**terms, "graph_total": base, "decision_bottleneck": extra, "total": total}


def direct_objective(outputs, targets):
    return decision_loss(outputs, targets, composed=False)


def composed_objective(outputs, targets):
    return decision_loss(outputs, targets, composed=True)


def main():
    from .composed_binding_evaluate import evaluate_composed_context_corpus, evaluate_composed_graph

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    protocol, output = PROJECT / args.protocol, PROJECT / args.output
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    path_arms = ("initial_composed", "composed_bottleneck")
    try:
        result = run(protocol, output, expected_name="composed_binding_training_v1",
                     loss_functions={"direct_bottleneck": direct_objective, "composed_bottleneck": composed_objective},
                     context_evaluators={name: evaluate_composed_context_corpus for name in path_arms},
                     graph_evaluators={name: evaluate_composed_graph for name in path_arms},
                     extra_sources=("composed_binding.py", "composed_binding_decode.py",
                                    "composed_binding_evaluate.py", "composed_binding_train.py"))
    except Exception as error:
        if output.exists():
            write_json(output / "failure.json", {"complete": False, "error": type(error).__name__, "message": str(error)})
        raise
    print(json.dumps({"complete": result["complete"], "completed_arms": result["completed_arms"]}), flush=True)


if __name__ == "__main__":
    main()
