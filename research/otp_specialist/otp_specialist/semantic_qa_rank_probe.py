"""Fixed-checkpoint non-NULL ranking diagnostic; never tunes an action threshold."""
from dataclasses import replace
import json
from pathlib import Path

import torch

from . import semantic_otp_transfer as base
from .experiment import read_rows, sha256, write_json, write_rows
from .semantic_qa_train import QAModel, collate, ordered_argmax, score_record, summarize


def run(run_path, output):
    run_path, output = Path(run_path), Path(output)
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new diagnostic output and CUDA")
    config = json.loads((run_path / "config.json").read_text())
    completion = json.loads((run_path / "completion.json").read_text())
    protocol, manifest = config["protocol"], config["preparation"]
    if not completion["complete"] or completion["smoke"]:
        raise ValueError("Require complete fixed final QA run")
    checkpoint, reference_path = run_path / "final.pt", run_path / "after/predictions.jsonl"
    base.verify({str(run_path / key): completion["artifacts"][key] for key in ("final.pt", "after/predictions.jsonl", "config.json")})
    base.verify(manifest["input_sha256"] | manifest["source_sha256"])
    dev_path = base.PROJECT / protocol["prepared_path"] / "dev.jsonl"
    rows, reference = read_rows(dev_path), read_rows(reference_path)
    if [r["id"] for r in rows] != [r["id"] for r in reference] or len(rows) != protocol["evaluation"]["dev_rows"]:
        raise ValueError("Frozen diagnostic IDs differ")
    bound = {str(p): sha256(p) for p in (checkpoint, reference_path, dev_path, Path(__file__))}
    output.mkdir(parents=True)
    write_json(output / "protocol.json", {"input_sha256": bound, "rows": len(rows), "model_calls_before_registration": 0,
        "scope": "Same frozen native TRAIN-derived rows; compute best legal non-NULL interval independent of gold; no weight or threshold selection.",
        "decision": "Compare forced non-NULL occurrence ranking and normal NULL choices; impossible rows remain explicit and are not a deployable forced-answer score."})
    saved = torch.load(checkpoint, map_location="cpu", weights_only=True)
    model = QAModel(saved["backbone_config"], saved["head_config"])
    model.load_state_dict(saved["model_state"], strict=True)
    model.cuda().eval()
    normal, forced = [], []
    with torch.inference_mode(), (output / "attempts.jsonl").open("x") as trace:
        for offset in range(0, len(rows), protocol["evaluation"]["batch_size"]):
            chunk = rows[offset:offset + protocol["evaluation"]["batch_size"]]
            trace.write(json.dumps({"event": "attempt", "ids": [r["id"] for r in chunk]}) + "\n")
            trace.flush()
            try:
                inputs, _ = collate(chunk, manifest["pad_id"], bos_id=manifest["bos_id"])
                scores = model(inputs)
                if not scores.token_mask.any(-1).all():
                    raise ValueError("Forced ranking needs at least one legal source endpoint")
                decoded = []
                for value in (scores, replace(scores, null=torch.full_like(scores.null, -torch.inf))):
                    nulls, starts, ends, values = [v[:, 0].cpu().tolist() for v in ordered_argmax(value)]
                    decoded.append([score_record(row, {"is_null": null, "token_start": None if null else start,
                        "token_end_inclusive": None if null else end, "score": score})
                        for row, null, start, end, score in zip(chunk, nulls, starts, ends, values, strict=True)])
                original, ranked = decoded
                nulls = scores.null[:, 0].cpu().tolist()
                for item, null in zip(ranked, nulls, strict=True):
                    item["best_nonnull_minus_null"] = item["predicted"]["score"] - null
            except Exception as exc:
                original = [{"id": r["id"], "group_id": r["group_id"], "is_impossible": r["is_impossible"],
                             "predicted": None, "error": f"{type(exc).__name__}: {exc}"} for r in chunk]
                ranked = [dict(r) for r in original]
            normal.extend(original)
            forced.extend(ranked)
            trace.write(json.dumps({"event": "complete", "rows": len(chunk), "errors": sum(bool(r["error"]) for r in ranked)}) + "\n")
            trace.flush()
    for a, b in zip(reference, normal, strict=True):
        if b.get("error"):
            continue
        if (a["char_exact"], a["predicted"]["is_null"], a["predicted"]["token_start"], a["predicted"]["token_end_inclusive"]) != (
                b["char_exact"], b["predicted"]["is_null"], b["predicted"]["token_start"], b["predicted"]["token_end_inclusive"]):
            raise ValueError("Replayed normal decisions differ from saved fixed QA checkpoint evaluation")
    ids = [r["id"] for r in rows]
    result = {"normal": summarize(normal, ids), "forced_nonnull": summarize(forced, ids),
              "answerable_normal_null_but_correct_rank": sum(not n.get("error") and not f.get("error") and
                  not f["is_impossible"] and n["predicted"]["is_null"] and f["char_exact"] for n, f in zip(normal, forced, strict=True)),
              "cpu_model_calls": 0, "training_updates": 0, "weights_or_thresholds_selected": False}
    errors = result["normal"]["groups"]["all"]["errors"]
    result.update(complete=errors == 0, evaluation_errors=errors, attempted=len(rows), scored=len(rows) - errors)
    write_rows(output / "normal.jsonl", normal)
    write_rows(output / "forced_nonnull.jsonl", forced)
    base.verify(bound)
    result["artifacts"] = {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}
    write_json(output / "results.json", result)
    return result


if __name__ == "__main__":
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    result = run(base.PROJECT / "runs/semantic-qa-warmup-v1", base.PROJECT / "runs/semantic-qa-rank-probe-v1")
    print(json.dumps(result, indent=2))
    if not result["complete"]:
        raise SystemExit(1)
