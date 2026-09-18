"""Explicit real-model evaluation; not part of offline Go unit tests.

uv run --project internal/otp/runtime python internal/otp/runtime/evaluate.py
All fixtures are synthetic. Dev cases informed schema selection; holdout cases
must be reported separately. No tuning on holdout results.
"""
import contextlib
import json
from pathlib import Path
import statistics
import sys
import time
import worker


def main():
    started = time.perf_counter()
    with contextlib.redirect_stdout(sys.stderr):
        model = worker.load_model()
    load_seconds = time.perf_counter() - started
    cases = json.loads((Path(__file__).parent.parent / "testdata" / "emails.json").read_text())
    results = []
    for case in cases:
        started = time.perf_counter()
        with contextlib.redirect_stdout(sys.stderr):
            matches = worker.extract(model, case["text"])
        elapsed = 1000 * (time.perf_counter() - started)
        for match in matches:
            assert case["text"][match["start"]:match["end"]] == match["text"]
        found = sorted(set(match["text"] for match in matches))
        results.append(dict(id=case["id"], split=case["split"], expected=case["codes"],
                            found=found, correct=found == sorted(case["codes"]), ms=round(elapsed, 1)))
    summary = {}
    for split in ("dev", "holdout"):
        rows = [row for row in results if row["split"] == split]
        tp = sum(len(set(row["found"]) & set(row["expected"])) for row in rows)
        fp = sum(len(set(row["found"]) - set(row["expected"])) for row in rows)
        fn = sum(len(set(row["expected"]) - set(row["found"])) for row in rows)
        summary[split] = dict(exact=sum(row["correct"] for row in rows), total=len(rows),
                              true_positive=tp, false_positive=fp, false_negative=fn,
                              median_ms=round(statistics.median(row["ms"] for row in rows), 1))
    print(json.dumps(dict(model=worker.MODEL, revision=worker.REVISION,
                         load_seconds=round(load_seconds, 2), summary=summary, cases=results), indent=2))


if __name__ == "__main__":
    main()
