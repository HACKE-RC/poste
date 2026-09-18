"""Research worker framing, fail-closed decisions and isolated offline loading."""

import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess

import pytest


PROJECT = Path(__file__).resolve().parents[1]
RUNTIME = PROJECT / "runtime"
WORKER = RUNTIME / "worker.py"
spec = importlib.util.spec_from_file_location("research_runtime_worker", WORKER)
worker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(worker)


def _candidate(text, value, score=.9, start=None):
    start = text.index(value) if start is None else start
    return {"start": start, "end": start + len(value), "text": value, "score": score}


def _extractor(prediction, threshold=.5):
    return worker.Extractor(object(), object(), threshold,
                            lambda *_args, **_kwargs: [prediction])


def test_unicode_source_spans_repeated_values_and_retained_runtime():
    text = "🙂 Access: ٠٤٧٢. Again: ٠٤٧٢."
    spans = [_candidate(text, "٠٤٧٢"), _candidate(text, "٠٤٧٢", start=text.rindex("٠٤٧٢"))]
    model, tokenizer, calls = object(), object(), []

    def predict(actual_model, actual_tokenizer, rows, batch_size):
        calls.append((actual_model, actual_tokenizer))
        assert batch_size == 1 and rows == [{"id": "request", "text": text}]
        return [{"id": "request", "spans": spans, "unresolved": []}]

    extractor = worker.Extractor(model, tokenizer, .5, predict)
    for _ in range(2):
        result = extractor(text)
        assert len(result) == 2
        assert all(text[match["start"]:match["end"]] == match["text"] == "٠٤٧٢"
                   for match in result)
        assert all(set(match) == {"start", "end", "text", "confidence"} for match in result)
    assert calls == [(model, tokenizer), (model, tokenizer)]


def test_uncertain_candidate_at_threshold_prevents_partial_copy():
    text = "Values: 1234 and 9876."
    prediction = {"id": "request", "spans": [_candidate(text, "1234")],
                  "unresolved": [_candidate(text, "9876", .5)]}
    with pytest.raises(ValueError):
        _extractor(prediction)(text)
    prediction["unresolved"][0]["score"] = .499
    assert [match["text"] for match in _extractor(prediction)(text)] == ["1234"]


@pytest.mark.parametrize("change", [
    lambda p: p.update(error="private model exception"),
    lambda p: p.update(id="different_request"),
    lambda p: p["spans"][0].update(text="invented"),
    lambda p: p["spans"][0].update(start=True),
    lambda p: p["spans"][0].update(end=999),
    lambda p: p["spans"][0].update(score=float("nan")),
    lambda p: p["spans"][0].update(score=1.1),
    lambda p: p["spans"].append(dict(p["spans"][0])),
    lambda p: p.update(unresolved=[{"start": 0, "end": 2, "text": "xx", "score": .1}]),
])
def test_invalid_prediction_cannot_return_partial_matches(change):
    text = "Use 1234."
    prediction = {"id": "request", "spans": [_candidate(text, "1234")], "unresolved": []}
    change(prediction)
    sink = io.StringIO()
    worker.serve(_extractor(prediction), io.BytesIO(json.dumps({"text": text}).encode()), sink)
    assert json.loads(sink.getvalue()) == {"matches": [], "error": "inference_failed"}
    assert text not in sink.getvalue() and "private" not in sink.getvalue()


@pytest.mark.parametrize("predictions", [[], [{"id": "request", "spans": []}] * 2])
def test_missing_or_extra_predictions_fail_closed(predictions):
    extractor = worker.Extractor(None, None, .5, lambda *_a, **_k: predictions)
    with pytest.raises(ValueError):
        extractor("synthetic input")


def test_malformed_and_oversized_requests_recover_without_echo():
    private = "synthetic_do_not_echo"
    malformed = [
        b"{broken\n", b"\xff\n", b"[]\n", b"{\"text\":42}\n",
        b'{"text":"first","text":"second"}\n',
        b'{"text":"\\ud800"}\n',
        json.dumps({"text": private, "extra": True}).encode() + b"\n",
        json.dumps({"text": "x" * (worker.MAX_TEXT_CHARS + 1)}).encode() + b"\n",
        b" " * (worker.MAX_REQUEST_BYTES + 10) + b"\n",
    ]
    requests = b"".join(malformed) + b'{"text":""}\n'
    called, sink = [], io.StringIO()
    worker.serve(lambda text: called.append(text) or [], io.BytesIO(requests), sink)
    replies = [json.loads(line) for line in sink.getvalue().splitlines()]
    assert replies == [{"matches": [], "error": "invalid_request"}] * len(malformed) + [{"matches": []}]
    assert called == [""] and private not in sink.getvalue()


def test_request_limit_counts_unicode_characters_not_utf8_bytes():
    text = "🙂" * worker.MAX_TEXT_CHARS
    raw = json.dumps({"text": text}).encode()
    assert len(raw) <= worker.MAX_REQUEST_BYTES
    assert worker.request_text(raw) == text


def test_inference_exception_is_private_and_does_not_end_stream():
    calls = []

    def extract(text):
        calls.append(text)
        if text:
            raise RuntimeError("Do not emit the request value: " + text)
        return []

    sink = io.StringIO()
    worker.serve(extract, io.BytesIO(b'{"text":"synthetic_private"}\n{"text":""}\n'), sink)
    assert [json.loads(line) for line in sink.getvalue().splitlines()] == [
        {"matches": [], "error": "inference_failed"}, {"matches": []}]
    assert calls == ["synthetic_private", ""]
    assert "synthetic_private" not in sink.getvalue()


@pytest.mark.parametrize("value", ["nan", "inf", "-0.1", "1.1", "word"])
def test_threshold_must_be_finite_and_explicit(value):
    with pytest.raises(worker.argparse.ArgumentTypeError):
        worker._threshold(value)
    with pytest.raises(SystemExit) as result:
        worker.main(["--export", "unused"])
    assert result.value.code == 2


@pytest.mark.parametrize("export_name,variant", [
    ("scratch192-full-v1-seed17", "fp32"),
    ("scratch192-full-v1-seed17", "int8"),
    ("ettin17m-full-v2-seed17", "fp32"),
])
def test_fresh_isolated_worker_uses_local_export_without_torch_or_network(export_name, variant):
    executable = RUNTIME / ".venv" / "bin" / "python"
    export = PROJECT / "runs" / export_name / "onnx"
    if not executable.is_file() or not (export / "manifest.json").is_file():
        pytest.skip("requires uv-synced isolated runtime and an existing local export; never downloads a model")
    # Exercise the real entrypoint, keeping diagnostics in the test harness.
    program = r'''
import builtins, runpy, socket, sys
original_import = builtins.__import__
def checked_import(name, *args, **kwargs):
    if name.split('.')[0] in {'torch', 'transformers'}:
        raise AssertionError('training dependency imported by runtime')
    return original_import(name, *args, **kwargs)
builtins.__import__ = checked_import
def no_network(*args, **kwargs):
    raise AssertionError('network use during local inference')
socket.socket.connect = no_network
socket.create_connection = no_network
sys.argv = [sys.argv[1], '--export', sys.argv[2], '--threshold', '0.5', '--variant', sys.argv[3]]
try:
    runpy.run_path(sys.argv[0], run_name='__main__')
except SystemExit as result:
    code = result.code
else:
    code = 0
assert 'torch' not in sys.modules and 'transformers' not in sys.modules
raise SystemExit(code)
'''
    source = "Synthetic sign-in request. Enter 004219 to sign in to your account."
    packets = (json.dumps({"text": source}) + '\n{bad\n{"text":""}\n').encode()
    completed = subprocess.run([str(executable), "-c", program, str(WORKER), str(export), variant],
                               input=packets, capture_output=True, timeout=90,
                               cwd="/tmp", env={**os.environ, "HF_HUB_OFFLINE": "1"})
    assert completed.returncode == 0, completed.stderr.decode()
    replies = [json.loads(line) for line in completed.stdout.splitlines()]
    assert len(replies) == 3
    assert replies[1] == {"matches": [], "error": "invalid_request"}
    assert replies[2] == {"matches": []}
    assert "error" not in replies[0]
    for match in replies[0]["matches"]:
        assert source[match["start"]:match["end"]] == match["text"]
        assert 0 <= match["confidence"] <= 1
