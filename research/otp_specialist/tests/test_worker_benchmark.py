"""Transport failures cannot turn into fast successes or shifted JSONL replies."""

import os
from pathlib import Path
import sys

import pytest

from otp_specialist.worker_benchmark import JsonlWorker, checked_prediction, repeat_difference, run_round, summarize


def worker(tmp_path, source):
    return JsonlWorker([sys.executable, "-u", "-c", source], cwd=tmp_path,
                       environment=dict(os.environ), stderr_path=tmp_path / "stderr")


def test_fragmented_response_and_exact_unicode_offsets(tmp_path):
    process = worker(tmp_path, r"""
import sys,json,time
for line in sys.stdin:
 text=json.loads(line)['text']
 response=json.dumps({'matches':[{'start':1,'end':3,'text':text[1:3],'confidence':.9}]}).encode()+b'\n'
 sys.stdout.buffer.write(response[:7]);sys.stdout.buffer.flush()
 time.sleep(.005)
 sys.stdout.buffer.write(response[7:]);sys.stdout.buffer.flush()
""")
    try:
        response = process.request("🙂Å7", 2)
        prediction = checked_prediction({"id": "unicode", "text": "🙂Å7"}, response)
        assert prediction["spans"][0]["text"] == "Å7"
        assert process.request("🙂B2", 2)["matches"][0]["text"] == "B2"
    finally:
        process.close()


def test_timeout_kills_worker_and_prevents_late_response_reuse(tmp_path):
    process = worker(tmp_path, "import sys,time; next(sys.stdin); time.sleep(5); print('{\"matches\":[]}',flush=True)")
    with pytest.raises(TimeoutError):
        process.request("text", .05)
    assert process.closed and process.process.poll() is not None
    with pytest.raises(RuntimeError, match="unavailable"):
        process.request("next", .05)


def test_multiple_responses_kill_worker(tmp_path):
    process = worker(tmp_path, "import sys; next(sys.stdin); print('{\"matches\":[]}\\n{\"matches\":[]}',flush=True)")
    with pytest.raises(ValueError, match="multiple"):
        process.request("text", 2)
    assert process.closed


def test_invalid_source_and_nonfinite_scores_cannot_pass():
    row = {"id": "x", "text": "Code 1234"}
    for match in ({"start": 5, "end": 9, "text": "9999", "confidence": .9},
                  {"start": 5, "end": 9, "text": "1234", "confidence": float("nan")}):
        with pytest.raises(ValueError):
            checked_prediction(row, {"matches": [match]})
    reference = checked_prediction(row, {"matches": [{"start": 5, "end": 9, "text": "1234", "confidence": .9}]})
    assert repeat_difference(reference, {"id": "x", "spans": []})["different"]


def test_launch_failure_keeps_every_gold_row_in_denominator(tmp_path):
    rows = [{"id": str(index), "scene_id": str(index), "family": "transport", "split": "dev",
             "variant": "original", "text": "No code here", "spans": [], "tags": []} for index in range(3)]
    result = run_round({"name": "failed", "command": [str(tmp_path / "does-not-exist")]},
                       rows, [2, 0, 1], {}, tmp_path, 0, tmp_path, .05)
    summary = summarize([result], ["failed"])["failed"]
    assert summary["requested_messages"] == 3 and summary["request_attempts"] == 0
    assert summary["failed_messages"] == 3 and summary["warmup_failures"] == 3
    assert summary["accuracy_including_repeats"] == 0
    assert summary["warm_roundtrip"]["observations"] == 0
