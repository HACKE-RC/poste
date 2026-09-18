"""Bounded training-only fit diagnostic; no deployable or selected checkpoint."""
from __future__ import annotations

import argparse
from pathlib import Path

import torch
from torch.nn import functional as F

from .experiment import sha256, write_json
from .inference import load_checkpoint
from .retained_decoder_data import PARENT_SHA
from .retained_decoder_fit import score_cohort
from .retained_decoder_train import RetainedSpanHead, tensor_hash


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    parser.add_argument("--parent", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve prior diagnostics; choose a new directory")
    torch.set_num_threads(1)
    torch.manual_seed(17)
    protocol = Path("experiments/retained_decoder_capacity_v3.json")
    files = [protocol, args.cache, args.parent / "best.pt", Path(__file__),
             *[Path(__file__).with_name(name) for name in ("retained_decoder_fit.py",
               "retained_decoder_train.py", "retained_decoder_data.py", "evidence_diagnostics.py", "schema.py", "experiment.py",
               "inference.py", "pretrained.py", "model.py")]]
    hashes = {str(path): sha256(path) for path in files}
    if sha256(args.parent / "best.pt") != PARENT_SHA:
        raise ValueError("Original model differs from protocol")
    cache = torch.load(args.cache, map_location="cpu", weights_only=True)
    for entry in cache["inputs"].values():
        if sha256(entry["path"]) != entry["sha256"]:
            raise ValueError("A cached training input changed")
        hashes[entry["path"]] = entry["sha256"]
    rows = cache["cohorts"]["audited_teacher_auxiliary"]
    if len(rows) != 79 or sum(len(row["purpose"]) for row in rows) != 115:
        raise ValueError("Wrong training cohort")
    if cache["cached_decoder_max_abs_error"]["audited_teacher_auxiliary"] != 0.:
        raise ValueError("Cached decoder features failed parity")
    model, _, _ = load_checkpoint(args.parent)
    head = RetainedSpanHead(model).eval()  # No dropout; autograd is enabled.
    if sum(p.numel() for p in head.parameters()) != 17163:
        raise ValueError("Changed classifier architecture")
    features = torch.cat([row["features"] for row in rows])
    purpose = torch.cat([row["purpose"] for row in rows])
    status = torch.cat([row["status"] for row in rows])
    weights = torch.cat([torch.full((len(row["purpose"]),), 1. / (79 * len(row["purpose"])))
                         for row in rows])
    result = {"scope": "Training-only oracle-span optimistic capacity; no external evaluation or selection.",
              "hashes_before": hashes, "initial_head_sha256": tensor_hash(head.state_dict()),
              "initial": score_cohort(head, rows), "loss_history": [], "complete": False}
    write_json(args.output / "result.json", result)
    optimizer = torch.optim.AdamW(head.parameters(), lr=.001, weight_decay=.01)
    gradient_norms = []
    for _ in range(1000):
        p, s = head(features)
        loss = (weights * (F.cross_entropy(p, purpose, reduction="none") +
                          .25 * F.cross_entropy(s, status, reduction="none"))).sum()
        optimizer.zero_grad(); loss.backward()
        gradients = torch.cat([parameter.grad.reshape(-1) for parameter in head.parameters()])
        if not bool(torch.isfinite(loss) & torch.isfinite(gradients).all()):
            raise ValueError("Nonfinite training loss or gradient")
        gradient_norms.append(float(gradients.norm()))
        optimizer.step()
        result["loss_history"].append(float(loss.detach()))
    result["final"] = score_cohort(head, rows)
    result["gradient_norm_range"] = [min(gradient_norms), max(gradient_norms)]
    result["final_head_sha256"] = tensor_hash(head.state_dict())
    result["criterion_met"] = (result["final"]["purpose"]["correct"] == 115 and
                               result["final"]["status"]["correct"] == 115 and
                               result["final"]["all_gold_span_decisions_correct_documents"] == 79)
    result["hashes_unchanged"] = all(sha256(path) == value for path, value in hashes.items())
    result["complete"] = result["hashes_unchanged"]
    torch.save({"head_only_diagnostic": True, "state": head.state_dict()}, args.output / "head-only.pt")
    result["diagnostic_head_file_sha256"] = sha256(args.output / "head-only.pt")
    write_json(args.output / "result.json", result)
    if not result["complete"]:
        raise ValueError("Inputs changed during training diagnostic")
    print({"criterion_met": result["criterion_met"], "initial_loss": result["loss_history"][0],
           "final_loss": result["loss_history"][-1],
           "purpose_correct": result["final"]["purpose"]["correct"],
           "status_correct": result["final"]["status"]["correct"],
           "documents_correct": result["final"]["all_gold_span_decisions_correct_documents"]})


if __name__ == "__main__":
    main()
