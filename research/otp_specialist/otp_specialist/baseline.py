"""Evaluate the unchanged, pinned production worker through its JSONL interface."""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import selectors
import subprocess
import time

from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json, write_rows


class ProductionWorker:
    def __init__(self, root: Path, timeout=90.):
        self.timeout = timeout
        self.process = subprocess.Popen(
            ["uv", "run", "--project", str(root / "internal/otp/runtime"), "--frozen",
             "python", str(root / "internal/otp/runtime/worker.py")],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            text=True, bufsize=1, cwd=root,
        )
        self.selector = selectors.DefaultSelector()
        self.selector.register(self.process.stdout, selectors.EVENT_READ)

    def request(self, text):
        self.process.stdin.write(json.dumps({"text": text}, ensure_ascii=False) + "\n")
        self.process.stdin.flush()
        if not self.selector.select(self.timeout):
            raise TimeoutError("Production worker request exceeded deadline")
        line = self.process.stdout.readline()
        if not line:
            raise RuntimeError("Production worker exited")
        return json.loads(line)

    def close(self):
        self.selector.close()
        self.process.terminate()
        try:
            self.process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[3])
    parser.add_argument("--limit", type=int)
    args = parser.parse_args()
    rows = read_rows(args.data)
    if args.limit:
        rows = rows[:args.limit]
    worker = ProductionWorker(args.root)
    predictions = []
    try:
        start = time.perf_counter()
        warm = worker.request("")
        cold_ms = (time.perf_counter() - start) * 1000
        if "error" in warm:
            raise RuntimeError("Production model failed to initialize")
        worker.request("Synthetic warmup. Your verification code is 001729.")
        for i, row in enumerate(rows):
            start = time.perf_counter()
            try:
                result = worker.request(row["text"])
                prediction = {"id": row["id"], "spans": [], "latency_ms": (time.perf_counter() - start) * 1000}
                if "error" in result:
                    prediction["error"] = result["error"]
                else:
                    prediction["spans"] = [
                        {"start": span["start"], "end": span["end"], "text": span["text"],
                         "score": span.get("confidence", 1.)} for span in result["matches"]
                    ]
            except (TimeoutError, RuntimeError, ValueError, BrokenPipeError) as exc:
                prediction = {"id": row["id"], "spans": [], "error": type(exc).__name__}
            predictions.append(prediction)
            if (i + 1) % 25 == 0:
                write_rows(args.output, predictions)
                print({"evaluated": i + 1, "total": len(rows)}, flush=True)
        write_rows(args.output, predictions)
        report = evaluate_predictions(rows, predictions, threshold=0.)
        report["baseline"] = {"kind": "unchanged_production_gliner", "cold_load_ms": cold_ms,
                              "worker_sha256": sha256(args.root / "internal/otp/runtime/worker.py"),
                              "input_sha256": sha256(args.data), "code": code_state(),
                              "timing": "warm batch-one JSONL roundtrip; excludes email normalization"}
        write_json(args.output.with_suffix(".metrics.json"), report)
        print(report["summary"], flush=True)
    finally:
        worker.close()


if __name__ == "__main__":
    main()
