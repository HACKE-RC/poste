"""One fixed training-only positive control for reviewed entity quartets.

No replay, dropout, validation selection, main experiment, or encoder update.
The final artifact is disposable: main arms must restart from the pinned parent.
"""
from __future__ import annotations

import argparse
from collections import Counter
import copy
import json
from pathlib import Path
import shutil

import torch
from torch.nn import functional as F

from .entity_binding_cache import (PARENT_SHA, VIEWS, load_admission, prediction_signature,
                                   require_unchanged, source_hashes as cache_sources)
from .entity_binding_forward import forward_aligned_quartet
from .entity_binding_loss import ELIGIBLE_IDS, CURRENT_ID, paired_response_loss
from .evaluation import evaluate_predictions
from .experiment import sha256, write_json, write_rows
from .inference import load_checkpoint, predict_rows
from .retained_decoder_train import RetainedSpanHead, replacement_state, tensor_hash
from .schema import PURPOSES, STATUSES


def source_hashes():
    names = ("entity_binding_train.py", "entity_binding_forward.py", "entity_binding_loss.py",
             "retained_decoder_train.py")
    return {**cache_sources(), **{name: sha256(Path(__file__).with_name(name)) for name in names}}


def tensors(quartet):
    return tuple(torch.stack([record[name] for record in quartet["records"]])
                 for name in ("features", "purpose", "status"))


def eligibility(purpose, status):
    eligible = torch.zeros_like(purpose, dtype=torch.bool)
    for label in ELIGIBLE_IDS:
        eligible |= purpose == label
    return eligible & (status == CURRENT_ID)


def validate_cached_quartets(quartets, reviewed):
    """Bind every cached axis and target back to reviewed source occurrences."""
    if [q["id"] for q in quartets] != [q["id"] for q in reviewed]:
        raise ValueError("Cached quartet order differs from reviewed source order")
    for cached, source in zip(quartets, reviewed, strict=True):
        keys = sorted(source["sidecars"][0]["candidate_keys"])
        if (cached["mode"] != source["mode"] or cached["candidate_keys"] != keys
                or cached["view_ids"] != [row["id"] for row in source["rows"]]
                or len(cached["records"]) != 4
                or cached["review_completeness"] != source["review_completeness"]):
            raise ValueError("Cached quartet axes or review differ from admitted source")
        for record, row, side in zip(cached["records"], source["rows"], source["sidecars"], strict=True):
            spans = dict(zip(side["candidate_keys"], row["spans"], strict=True))
            if (record["id"] != row["id"] or record["candidate_keys"] != keys
                    or record["features"].shape != (len(keys), 256)
                    or record["features"].dtype != torch.float32
                    or not bool(torch.isfinite(record["features"]).all())
                    or record["purpose"].dtype != torch.long or record["status"].dtype != torch.long
                    or record["purpose"].tolist() != [PURPOSES.index(spans[key]["purpose"]) for key in keys]
                    or record["status"].tolist() != [STATUSES.index(spans[key]["status"]) for key in keys]):
                raise ValueError("Cached features, stable keys or targets differ from source occurrences")
            record["source_spans"] = spans


def objective(head, quartets):
    """Equal document CE, plus .1 times the equal-quartet pair objective."""
    if head.training or not quartets:
        raise ValueError("Positive-control head must disable dropout and have complete quartets")
    ces, pairs, term_values, term_counts = [], [], {}, Counter()
    for quartet in quartets:
        features, purpose, status = tensors(quartet)
        p, s = forward_aligned_quartet(head, features)
        # Every view in a quartet has C annotated candidates; mean(4*C) equals
        # mean spans within each view, then mean the four document means.
        ces.append(F.cross_entropy(p.flatten(0, 1), purpose.flatten()) +
                   .25 * F.cross_entropy(s.flatten(0, 1), status.flatten()))
        paired = paired_response_loss(p, s, purpose, status)
        pairs.append(paired["loss"])
        for name, value in paired["terms"].items():
            term_values.setdefault(name, []).append(float(value.detach()))
        term_counts.update(paired["counts"])
    ce, pair = torch.stack(ces).mean(), torch.stack(pairs).mean()
    return ce + .1 * pair, {"ce": float(ce.detach()), "pair": float(pair.detach()),
                           "pair_term_means_over_applicable_quartets":
                               {name: sum(values) / len(values) for name, values in term_values.items()},
                           "pair_comparison_counts": dict(term_counts)}


@torch.no_grad()
def score_head(head, quartets):
    """Oracle candidates only; no claim about missed or extra proposals."""
    head.eval()
    predictions, joint, candidates = {}, 0, 0
    for quartet in quartets:
        features, purposes, statuses = tensors(quartet)
        p, s = forward_aligned_quartet(head, features)
        role, state = p.argmax(-1), s.argmax(-1)
        probabilities = p.softmax(-1)[..., ELIGIBLE_IDS].sum(-1) * s.softmax(-1)[..., CURRENT_ID]
        if not bool(torch.isfinite(probabilities).all()):
            raise ValueError("Nonfinite diagnostic eligibility scores")
        accepted = probabilities >= .5
        targets = eligibility(purposes, statuses)
        joint += int(((role == purposes) & (state == statuses)).sum())
        candidates += purposes.numel()
        for i, identifier in enumerate(quartet["view_ids"]):
            predictions[identifier] = {"candidate_keys": quartet["candidate_keys"],
                "purpose_predictions": role[i].tolist(), "status_predictions": state[i].tolist(),
                "accepted": accepted[i].tolist(), "gold_eligible": targets[i].tolist(),
                "eligible_probabilities_without_boundary": probabilities[i].tolist()}
    return {"joint_purpose_status_correct": joint, "candidate_occurrences": candidates,
            "joint_purpose_status_accuracy": joint / candidates, "per_view": predictions}


def pair_metrics(quartets, decisions, *, actual_examples=None):
    """Count two semantic pairs per quartet; also report all-four success."""
    counts = Counter()
    modes = {}
    for quartet in quartets:
        local = modes.setdefault(quartet["mode"], Counter())
        values = [decisions[identifier] for identifier in quartet["view_ids"]]
        pair_correct = []
        for base, edit in ((0, 1), (2, 3)):
            a, b = values[base], values[edit]
            if actual_examples is None:
                correct = a["accepted"] == a["gold_eligible"] and b["accepted"] == b["gold_eligible"]
            else:
                correct = (actual_examples[quartet["view_ids"][base]]["correct"]
                           and actual_examples[quartet["view_ids"][edit]]["correct"])
            pair_correct.append(correct)
            local["semantic_pairs"] += 1
            local["both_view_correct"] += int(correct)
            if quartet["mode"] != "unrelated_status_change":
                counts["eligibility_changing_pairs"] += 1
                counts["both_view_correct_changing_pairs"] += int(correct)
            else:
                purpose = quartet["records"][base]["purpose"].tolist()
                for i, label in enumerate(purpose):
                    if label not in ELIGIBLE_IDS:
                        continue
                    if a["gold_eligible"][i] != b["gold_eligible"][i]:
                        raise ValueError("Unrelated edit changed annotated security eligibility")
                    counts["unrelated_security_comparisons"] += 1
                    counts["unnecessary_security_changes"] += int(a["accepted"][i] != b["accepted"][i])
                    counts["unrelated_security_both_correct"] += int(
                        a["accepted"][i] == a["gold_eligible"][i] and b["accepted"][i] == b["gold_eligible"][i])
        local["quartets"] += 1
        local["all_four_views_correct"] += int(all(pair_correct))
    result = dict(counts)
    for name in ("unnecessary_security_changes", "unrelated_security_both_correct", "both_view_correct_changing_pairs"):
        result.setdefault(name, 0)
    if not result.get("eligibility_changing_pairs") or not result.get("unrelated_security_comparisons"):
        raise ValueError("Require both changing-pair and unrelated-security diagnostic denominators")
    result["changing_pair_accuracy"] = result["both_view_correct_changing_pairs"] / result["eligibility_changing_pairs"]
    result["unnecessary_security_change_rate"] = result["unnecessary_security_changes"] / result["unrelated_security_comparisons"]
    result["unrelated_security_both_correct_rate"] = result["unrelated_security_both_correct"] / result["unrelated_security_comparisons"]
    result["by_mode"] = {mode: dict(value) for mode, value in modes.items()}
    result["denominator_note"] = "Two semantic pairs per quartet (ordinary and renamed); dependent synthetic views, not independent population trials."
    return result


def actual_metrics(rows, quartets, predictions, oracle):
    if [row.get("id") for row in predictions] != [row["id"] for row in rows]:
        raise ValueError("Actual inference must preserve every attempted training view exactly once")
    evaluation = evaluate_predictions(rows, predictions, threshold=.5)
    examples = {item["id"]: item for item in evaluation["examples"]}
    by_id = {row["id"]: row for row in rows}
    actual = copy.deepcopy(oracle["per_view"])
    unknown = 0
    # Exact source values are used only for post-inference scoring, never input.
    for quartet in quartets:
        for identifier, record in zip(quartet["view_ids"], quartet["records"], strict=True):
            key_to_span = record["source_spans"]
            accepted = set(examples[identifier]["predicted_values"])
            actual[identifier]["accepted"] = [key_to_span[key]["text"] in accepted for key in quartet["candidate_keys"]]
            unknown += len(accepted - {span["text"] for span in by_id[identifier]["spans"]})
    return {"evaluation": evaluation, "pairs": pair_metrics(quartets, actual, actual_examples=examples),
            "unannotated_accepted_values": unknown,
            "annotation_note": "Strict actions use annotated eligible sets. Extra unannotated values are potential errors unless the independent admission review established exhaustive completeness. No such proposal becomes a training negative."}


def capacity_gate(oracle, oracle_pairs, actual):
    checks = {"joint_candidate_accuracy_ge95": oracle["joint_purpose_status_accuracy"] >= .95,
              "actual_changing_pair_accuracy_ge90": actual["pairs"]["changing_pair_accuracy"] >= .9,
              "actual_unrelated_security_change_rate_le5": actual["pairs"]["unnecessary_security_change_rate"] <= .05,
              "actual_unrelated_security_both_correct_ge95": actual["pairs"]["unrelated_security_both_correct_rate"] >= .95,
              "actual_processing_complete": actual["evaluation"]["summary"]["failure_messages"] == 0
                  and not actual["evaluation"].get("run_errors")
                  and not any(row.get("proposal_errors") for row in actual["evaluation"].get("examples", []))}
    return {"passed": all(checks.values()), "checks": checks,
            "oracle_changing_pair_accuracy": oracle_pairs["changing_pair_accuracy"],
            "proposal_recall": actual["evaluation"]["summary"]["proposal_recall"],
            "failure_note": "Operational failure with good oracle fit can reflect missed/extra proposals; it does not establish that the retained head is untrainable. No automatic rescue or collection expansion."}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    parser.add_argument("--admission", type=Path, required=True)
    parser.add_argument("--parent", type=Path, default=Path("runs/ettin17m-full-v2-seed17"))
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists():
        parser.error("Preserve previous attempts; use a new output directory")
    reviewed = load_admission(args.admission)
    gate_review = json.loads(args.admission.read_text()).get("canary_gate_amendment")
    if gate_review != {"actual_unrelated_security_both_correct_minimum": .95, "reviewed_before_training": True}:
        raise ValueError("Independent admission must explicitly approve the unrelated-security correctness gate before training")
    manifest_path = args.cache / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    if (not manifest["complete"] or not manifest["full_context_gate_passed"]
            or manifest["cached_decoder_max_abs_error"] != 0
            or any(sha256(args.cache / name) != digest for name, digest in manifest["artifacts_sha256"].items())
            or manifest["inputs"]["admission"]["sha256"] != sha256(args.admission)
            or any(manifest["inputs"].get(name) != value for name, value in reviewed["inputs"].items())):
        raise ValueError("Cache does not bind the exact reviewed complete-context inputs")
    require_unchanged(manifest["inputs"], manifest["source_sha256"])
    cache = torch.load(args.cache / "features.pt", map_location="cpu", weights_only=True)
    if (cache["inputs"] != manifest["inputs"] or cache["source_sha256"] != manifest["source_sha256"]
            or cache["cached_decoder_max_abs_error"] != 0 or not cache["full_context_gate_passed"]
            or cache["accounting"] != reviewed["accounting"]):
        raise ValueError("Feature payload provenance or admission accounting differs")
    quartets = cache["quartets"]
    validate_cached_quartets(quartets, reviewed["quartets"])
    rows = [row for quartet in reviewed["quartets"] for row in quartet["rows"]]
    inputs = {**manifest["inputs"], "cache_manifest": {"path": str(manifest_path.resolve()), "sha256": sha256(manifest_path)},
              "cache_features": {"path": str((args.cache / "features.pt").resolve()), "sha256": sha256(args.cache / "features.pt")},
              "original_predictions": {"path": str((args.cache / "original_predictions.json").resolve()), "sha256": sha256(args.cache / "original_predictions.json")}}
    if sha256(args.parent / "best.pt") != PARENT_SHA:
        raise ValueError("Canary must restart from the pinned original parent")
    sources = source_hashes()
    torch.set_num_threads(1); torch.manual_seed(17)
    model, tokenizer, checkpoint = load_checkpoint(args.parent, "cpu")
    model.eval().requires_grad_(False)
    head = RetainedSpanHead(model).eval()
    if sum(p.numel() for p in head.parameters()) != 17163:
        raise ValueError("Original retained-head parameter count changed")
    untrained, frozen = replacement_state(checkpoint["model_state"], head)
    if frozen != 61 or any(not torch.equal(value, untrained[name]) for name, value in checkpoint["model_state"].items()):
        raise ValueError("Initial full model tensors differ or frozen tensor count changed")
    clean_rows = [{"id": row["id"], "text": row["text"]} for row in rows]
    initial_predictions = prediction_signature(predict_rows(model, tokenizer, clean_rows, "cpu", 16))
    if initial_predictions != json.loads((args.cache / "original_predictions.json").read_text()):
        raise ValueError("Fresh original inference differs from frozen cache baseline")
    model.load_state_dict(untrained)
    if prediction_signature(predict_rows(model, tokenizer, clean_rows, "cpu", 16)) != initial_predictions:
        raise ValueError("Untrained replacement changes original inference")
    require_unchanged(manifest["inputs"], manifest["source_sha256"])
    args.output.mkdir(parents=True)
    result = {"scope": "Training-only positive control; final canary is disposable, not a selected main or deployment checkpoint",
              "complete": False, "inputs": inputs, "source_sha256": sources, "accounting": reviewed["accounting"],
              "initial_head_sha256": tensor_hash(head.state_dict()), "initial_inference_exact_parity": True,
              "updates": 1000, "learning_rate": .001, "weight_decay": .01, "dropout": False, "replay": False,
              "pair_coefficient": .1, "threshold": .5, "seed": 17, "loss_history": []}
    result["canary_gate_amendment"] = gate_review
    write_json(args.output / "result.json", result)
    try:
        initial_oracle = score_head(head, quartets)
        result["initial"] = {"oracle": initial_oracle, "oracle_pairs": pair_metrics(quartets, initial_oracle["per_view"]),
                             "actual": actual_metrics(rows, quartets, initial_predictions, initial_oracle)}
        optimizer = torch.optim.AdamW(head.parameters(), lr=.001, weight_decay=.01)
        gradients, updates = [], []
        for step in range(1000):
            loss, detail = objective(head, quartets)
            optimizer.zero_grad(); loss.backward()
            gradient = torch.cat([parameter.grad.reshape(-1) for parameter in head.parameters()])
            if not bool(torch.isfinite(loss) & torch.isfinite(gradient).all()):
                raise ValueError("Nonfinite positive-control objective or gradient")
            before = torch.cat([p.detach().reshape(-1) for p in head.parameters()]).clone()
            optimizer.step()
            after = torch.cat([p.detach().reshape(-1) for p in head.parameters()])
            if not bool(torch.isfinite(after).all()):
                raise ValueError("Nonfinite classifier update")
            gradients.append(float(gradient.norm())); updates.append(float((after - before).norm()))
            result["loss_history"].append({"step": step + 1, "total": float(loss.detach()), **detail})
            if (step + 1) % 100 == 0:
                write_json(args.output / "result.json", result)
        final_oracle = score_head(head, quartets)
        updated, frozen = replacement_state(checkpoint["model_state"], head)
        if frozen != 61:
            raise ValueError("Frozen original tensor count changed")
        model.load_state_dict(updated)
        final_predictions = prediction_signature(predict_rows(model, tokenizer, clean_rows, "cpu", 16))
        actual = actual_metrics(rows, quartets, final_predictions, final_oracle)
        oracle_pairs = pair_metrics(quartets, final_oracle["per_view"])
        result["final"] = {"oracle": final_oracle, "oracle_pairs": oracle_pairs, "actual": actual}
        result["gate"] = capacity_gate(final_oracle, oracle_pairs, actual)
        result.update(final_head_sha256=tensor_hash(head.state_dict()), frozen_tensors_unchanged=frozen,
                      gradient_norm_range=[min(gradients), max(gradients)], update_norm_range=[min(updates), max(updates)])
        directory = args.output / "diagnostic_checkpoint"; directory.mkdir()
        exported = {**checkpoint, "model_state": updated, "entity_binding_canary": {
            "training_only": True, "disposable": True, "parent_sha256": PARENT_SHA, "updates": 1000,
            "admission_sha256": sha256(args.admission), "fixed_final": True}}
        torch.save(exported, directory / "best.pt")
        for name, digest in checkpoint["tokenizer_files"].items():
            destination = directory / name; destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(args.parent / name, destination)
            if sha256(destination) != digest:
                raise ValueError("Copied tokenizer differs from frozen original")
        reloaded = torch.load(directory / "best.pt", weights_only=True, map_location="cpu")
        if any(not torch.equal(value, reloaded["model_state"][name]) for name, value in updated.items()):
            raise ValueError("Serialized diagnostic model differs from final state")
        write_rows(args.output / "initial_predictions.jsonl", initial_predictions)
        write_rows(args.output / "final_predictions.jsonl", final_predictions)
        if source_hashes() != sources or any(sha256(item["path"]) != item["sha256"] for item in inputs.values()):
            raise ValueError("Input or runtime source changed during positive control")
        result.update(complete=True, integrity_passed=True, artifacts_sha256={
            name: sha256(args.output / name) for name in
            ("diagnostic_checkpoint/best.pt", "initial_predictions.jsonl", "final_predictions.jsonl")})
        write_json(args.output / "result.json", result)
    except BaseException as exc:
        write_json(args.output / "aborted.json", {"complete": False, "error": type(exc).__name__, "reason": str(exc)})
        raise
    print(json.dumps({"gate": result["gate"], "joint_accuracy": final_oracle["joint_purpose_status_accuracy"],
                      "actual_correct_actions": actual["evaluation"]["summary"]["correct_actions"],
                      "messages": len(rows), "admitted_quartets": len(quartets)}))


if __name__ == "__main__":
    main()
