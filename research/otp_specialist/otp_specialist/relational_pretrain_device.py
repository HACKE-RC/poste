"""CPU batch-one parity and timing for an already completed scratch canary."""

from __future__ import annotations

import argparse
from dataclasses import asdict
import json
from pathlib import Path
import platform
import resource
import time

import numpy as np
import torch

from .experiment import read_rows, sha256, write_json
from .inference import predict_batch
from .relational_pretrain_eval import score_predictions
from .relational_pretrain_model import ScratchConfig, ScratchModel, ScratchTokenizer


def probe(checkpoint, tokenizer_path, data, reference, output, *, repeats=3, threads=1):
    if repeats < 1 or threads < 1:
        raise ValueError("Positive repeats and thread count required")
    if Path(output).exists():
        raise FileExistsError(output)
    torch.set_num_threads(threads)
    torch.set_num_interop_threads(1)
    saved = torch.load(checkpoint, map_location="cpu", weights_only=True)
    model = ScratchModel(ScratchConfig(**saved["model_config"]))
    model.load_state_dict(saved["model_state"], strict=True)
    model.eval()
    tokenizer = ScratchTokenizer.load(tokenizer_path)
    rows = read_rows(data)
    prior = json.loads(Path(reference).read_text())
    if [r["id"] for r in prior["records"]] != [r["id"] for r in rows]:
        raise ValueError("CPU inputs differ from reference row identities")
    source_rows = [{"id": row["id"], "text": row["text"]} for row in rows]
    # Complete first pass warms all source lengths. The scored CPU result and
    # subsequent timing use the same batch-one path, including source decoding.
    predictions = [predict_batch(model, tokenizer, [row], "cpu")[0] for row in source_rows]
    scored = score_predictions(rows, predictions, threshold=prior["threshold"])
    comparisons = []
    for old, new in zip(prior["records"], scored["records"], strict=True):
        old_spans = {(p["start"], p["end"]): p for p in old["proposals"]}
        new_spans = {(p["start"], p["end"]): p for p in new["proposals"]}
        common = old_spans.keys() & new_spans.keys()
        comparisons.append({
            "id": new["id"], "acceptance_changed":
                {tuple(span) for span in old["accepted_intervals"]} !=
                {tuple(span) for span in new["accepted_intervals"]},
            "proposal_intervals_changed": old_spans.keys() != new_spans.keys(),
            "labels_changed": any((old_spans[k]["purpose"], old_spans[k]["status"]) !=
                                  (new_spans[k]["purpose"], new_spans[k]["status"]) for k in common),
            "max_common_score_delta": max((abs(old_spans[k]["score"] - new_spans[k]["score"])
                                             for k in common), default=0),
        })
    timings = []
    for repeat in range(repeats):
        for row in source_rows:
            started = time.perf_counter()
            predict_batch(model, tokenizer, [row], "cpu")
            timings.append({"id": row["id"], "repeat": repeat,
                            "ms": (time.perf_counter() - started) * 1000})
    times = np.asarray([r["ms"] for r in timings])
    result = {
        "checkpoint_sha256": sha256(checkpoint), "data_sha256": sha256(data),
        "reference_sha256": sha256(reference), "model_config": asdict(model.config),
        "runtime": {"platform": platform.platform(), "torch": str(torch.__version__),
                    "threads": threads, "interop_threads": 1, "batch_size": 1, "dtype": "float32",
                    "process_max_rss_kib": resource.getrusage(resource.RUSAGE_SELF).ru_maxrss,
                    "parameters": sum(p.numel() for p in model.parameters()),
                    "parameter_bytes": sum(p.numel() * p.element_size() for p in model.parameters())},
        "scope": "short synthetic sources; warm in-process tokenization, encoder, byte decoder, span classification and result construction; excludes process startup, IPC, MIME/HTML and UI; auxiliary relation heads are resident but not executed",
        "cpu_summary": scored["summary"],
        "comparison": {"rows": len(comparisons),
                       "acceptance_changes": sum(r["acceptance_changed"] for r in comparisons),
                       "proposal_changes": sum(r["proposal_intervals_changed"] for r in comparisons),
                       "label_changes": sum(r["labels_changed"] for r in comparisons),
                       "max_common_score_delta": max((r["max_common_score_delta"] for r in comparisons), default=0)},
        "timing": {"warmup_complete_passes": 1, "repeats": repeats, "observations": len(times),
                   "p50_ms": float(np.percentile(times, 50)), "p95_ms": float(np.percentile(times, 95)),
                   "max_ms": float(times.max())},
        "comparisons": comparisons, "timings": timings, "cpu_records": scored["records"],
    }
    write_json(output, result)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("checkpoint", "tokenizer", "data", "reference", "output"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--repeats", type=int, default=3)
    parser.add_argument("--threads", type=int, default=1)
    args = parser.parse_args()
    result = probe(args.checkpoint, args.tokenizer, args.data, args.reference, args.output,
                   repeats=args.repeats, threads=args.threads)
    print(json.dumps({key: result[key] for key in ("comparison", "timing", "cpu_summary")}))


if __name__ == "__main__":
    main()
