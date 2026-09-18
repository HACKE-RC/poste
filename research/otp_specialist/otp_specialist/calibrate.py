"""Freeze an exported operating point before evaluating untouched OTP splits."""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path

from .evaluation import calibrate_threshold, evaluate_predictions
from .experiment import code_state, read_rows, sha256, source_hashes, write_json, write_rows

GRID = [0, .1, .2, .3, .4, .5, .6, .7, .8, .85, .9, .95, .975, .99]
CHALLENGE_SHA256 = "b050c5c56d62c6e3d375ac89414571d5a20dcab7beda73b63617e638be615527"


def operating_point(export, variant, threads):
    manifest = json.loads((export / "manifest.json").read_text())
    tokenizer = export / manifest["tokenizer_file"]
    if sha256(tokenizer) != manifest["tokenizer_sha256"]:
        raise ValueError("Export tokenizer changed")
    files = {"manifest.json": sha256(export / "manifest.json"),
             manifest["tokenizer_file"]: sha256(tokenizer)}
    for name, expected in manifest.get("tokenizer_files", {}).items():
        if sha256(export / name) != expected:
            raise ValueError("Export tokenizer configuration changed")
        files[name] = expected
    for entry in manifest["variants"][variant].values():
        if sha256(export / entry["file"]) != entry["sha256"]:
            raise ValueError("Export graph changed")
        files[entry["file"]] = entry["sha256"]
    backend = os.environ.get("POSTE_OTP_DECODER", "python")
    if backend not in {"python", "native"}:
        raise ValueError("Unknown decoder backend")
    native = None
    if backend == "native":
        from .native_decoding import library_path
        native = {"binary_sha256": sha256(library_path()),
                  "source_sha256": sha256(Path(__file__).parent / "native/viterbi.cpp")}
    return {"export_files": files, "variant": variant, "threads": threads,
            "batch_size": 1, "max_tokens": 512, "overlap_tokens": 64,
            "decoder_backend": backend, "native_decoder": native,
            "runtime_source_hashes": source_hashes()}


def assert_frozen(saved, actual):
    if saved != actual:
        raise ValueError("Operating point changed after calibration; do not reuse the frozen threshold")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=["calibration", "holdout"])
    parser.add_argument("--export", type=Path, required=True)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--variant", choices=["fp32", "int8"], default="int8")
    parser.add_argument("--threads", type=int, default=1)
    parser.add_argument("--challenge", type=Path)
    args = parser.parse_args()
    from .onnx_inference import OnnxOTPModel, predict_rows
    from .deployed_tokenization import load_deployed_tokenizer
    point = operating_point(args.export, args.variant, args.threads)
    model = OnnxOTPModel(args.export, args.variant, args.threads)
    tokenizer = load_deployed_tokenizer(args.export)
    frozen_path = args.output / "frozen.json"
    if args.stage == "calibration":
        if frozen_path.exists() or (args.output / "calibration.json").exists():
            parser.error("Use a new output directory; previous calibration is immutable")
        path = args.data / "calibration.jsonl"
        gold = read_rows(path, {"calibration"})
        predictions = predict_rows(model, tokenizer, gold, batch_size=1)
        result = calibrate_threshold(gold, predictions, thresholds=GRID)
        write_rows(args.output / "calibration.predictions.jsonl", predictions)
        write_json(args.output / "calibration.json", result)
        # The freeze is written before any certification/test data is read.
        write_json(frozen_path, {"created_utc": datetime.now(timezone.utc).isoformat(),
                   "code": code_state(), "operating_point": point,
                   "calibration_sha256": sha256(path), "threshold": result["threshold"],
                   "feasible": result["feasible"], "statistically_certified": False,
                   "note": "Empirical calibration on correlated synthetic families; no real-mail risk certificate"})
        print(json.dumps({"feasible": result["feasible"], "threshold": result["threshold"],
                          "summary": result["summary"]}), flush=True)
        return
    frozen = json.loads(frozen_path.read_text())
    assert_frozen(frozen["operating_point"], point)
    if not frozen["feasible"] or frozen["threshold"] is None:
        parser.error("Calibration found no useful feasible operating point; holdout remains unopened")
    if (args.output / "holdout_started.json").exists():
        parser.error("This frozen holdout pass has already started; preserve its record")
    if args.challenge and sha256(args.challenge) != CHALLENGE_SHA256:
        parser.error("Independent challenge hash differs from the pretraining lock")
    write_json(args.output / "holdout_started.json", {
        "started_utc": datetime.now(timezone.utc).isoformat(), "frozen_sha256": sha256(frozen_path),
        "challenge_sha256": sha256(args.challenge) if args.challenge else None,
        "note": "Any failure remains part of this attempted pass; never retune from these results"})
    splits = [(name, args.data / f"{name}.jsonl") for name in ["certification", "test"]]
    if args.challenge:
        splits.append(("independent_challenge", args.challenge))
    summaries = {}
    for name, path in splits:
        gold = read_rows(path, {name} if name != "independent_challenge" else None)
        predictions = predict_rows(model, tokenizer, gold, batch_size=1)
        report = evaluate_predictions(gold, predictions, threshold=frozen["threshold"])
        write_rows(args.output / f"{name}.predictions.jsonl", predictions)
        write_json(args.output / f"{name}.metrics.json", report)
        summaries[name] = {"data_sha256": sha256(path), "summary": report["summary"]}
        print(json.dumps({"split": name, "summary": report["summary"]}), flush=True)
    write_json(args.output / "holdout_complete.json", {
        "complete": True, "frozen_sha256": sha256(frozen_path), "splits": summaries,
        "automatic_product_adoption": False, "statistically_certified": False,
        "limitation": "Synthetic/template and authored challenge evidence cannot establish general real-mail reliability"})


if __name__ == "__main__":
    main()
