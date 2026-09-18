"""Evaluate a fixed incumbent checkpoint on explicitly selected, hashed data."""
from __future__ import annotations

import argparse
import importlib.util
import os
from pathlib import Path
import sys
import time

os.environ.setdefault("TOKENIZERS_PARALLELISM", "false")
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from otp_specialist.evaluation import evaluate_predictions
from otp_specialist.experiment import code_state, read_rows, sha256, write_json, write_rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkpoint", type=Path)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--device", default="cuda")
    parser.add_argument("--split", choices=("dev", "test"), default="dev")
    parser.add_argument("--expected-data-sha256")
    parser.add_argument("--mode", choices=("extraction_only", "production_veto"), action="append")
    args = parser.parse_args()
    if (args.output / "evaluation.json").exists():
        parser.error("Use a new output directory to preserve evaluation evidence")
    if args.split == "test" and not args.expected_data_sha256:
        parser.error("Test evaluation requires a previously frozen --expected-data-sha256")
    data_hash = sha256(args.data)
    if args.expected_data_sha256 and args.expected_data_sha256 != data_hash:
        parser.error("Evaluation input differs from the frozen hash")
    import torch
    from gliner2 import AutoExtractor
    from huggingface_hub import snapshot_download
    torch.set_num_threads(4)
    torch.set_num_interop_threads(1)
    root = Path(__file__).resolve().parents[3]
    worker_path = root / "internal/otp/runtime/worker.py"
    spec = importlib.util.spec_from_file_location("incumbent_worker", worker_path)
    worker = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(worker)
    path = args.checkpoint or Path(snapshot_download(
        repo_id=worker.MODEL, revision=worker.REVISION,
        allow_patterns=["*.json", "*.safetensors"], local_files_only=True))
    model = AutoExtractor.from_pretrained(str(path)).to(args.device).eval()
    rows = read_rows(args.data, {args.split})
    metadata = {"checkpoint": str(path), "model_files": {str(p.relative_to(path)): sha256(p) for p in sorted(path.rglob("*"))
                if p.is_file() and p.suffix in {".json", ".safetensors"}},
                "device": args.device, "code": code_state(), "script_sha256": sha256(Path(__file__)),
                "data_sha256": data_hash, "messages": len(rows), "split": args.split,
                "worker_sha256": sha256(worker_path),
                "timing_scope": "Quality evaluation on the selected device; not isolated laptop CPU latency evidence",
                "purpose_veto": "Original worker logic applied to this checkpoint's shared encoder"}
    write_json(args.output / "evaluation.json", metadata)
    for mode in args.mode or ["extraction_only", "production_veto"]:
        predictions = []
        for row in rows:
            started = time.perf_counter()
            try:
                with torch.inference_mode():
                    if mode == "production_veto":
                        matches = worker.extract(model, row["text"])
                    else:
                        matches = model.extract_entities_long(
                            row["text"], worker.SCHEMA, threshold=.5, chunk_size=384,
                            chunk_overlap=64, batch_size=2, include_confidence=True,
                            include_spans=True).get("entities", {}).get(worker.ENTITY, [])
                prediction = {"id": row["id"], "spans": [
                    {"start": s["start"], "end": s["end"], "text": s["text"], "score": s.get("confidence", 1.)}
                    for s in matches]}
            except Exception as exc:
                prediction = {"id": row["id"], "spans": [], "error": type(exc).__name__}
            prediction["latency_ms"] = 1000 * (time.perf_counter() - started)
            predictions.append(prediction)
            if len(predictions) % 100 == 0:
                write_rows(args.output / f"{mode}.predictions.jsonl", predictions)
                print({"mode": mode, "completed": len(predictions), "total": len(rows)}, flush=True)
        report = evaluate_predictions(rows, predictions, threshold=.5)
        write_rows(args.output / f"{mode}.predictions.jsonl", predictions)
        write_json(args.output / f"{mode}.metrics.json", report)
        print({"mode": mode, "summary": report["summary"]}, flush=True)
    if sha256(args.data) != data_hash:
        raise RuntimeError("Evaluation input changed during inference")
    if any(sha256(path / name) != expected for name, expected in metadata["model_files"].items()):
        raise RuntimeError("Model files changed during inference")
    write_json(args.output / "completion.json", {"complete": True, "messages": len(rows),
               "modes": args.mode or ["extraction_only", "production_veto"], "inputs_and_model_unchanged": True})


if __name__ == "__main__":
    main()
