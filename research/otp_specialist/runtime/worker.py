"""Persistent, local CPU research inference; not Poste's default OTP runtime.

Input is one UTF-8 JSON object per line: {"text": "normalized visible text"}.
Offsets in returned matches count Unicode characters and exclude the endpoint.
`confidence` is the model's ranking score, not a certified error probability.
The caller must supply an explicit experimental threshold. No input is logged
or persisted, and model loading and inference use local files only.
"""

from __future__ import annotations

import argparse
import json
import math
import os
from pathlib import Path
import sys


PACKAGE_ROOT = Path(__file__).resolve().parents[1]
MAX_TEXT_CHARS = 65_536
# Includes escaped surrogate pairs plus ordinary JSON envelope whitespace.
MAX_REQUEST_BYTES = 12 * MAX_TEXT_CHARS + 1024
INVALID_REQUEST = "invalid_request"
INFERENCE_FAILED = "inference_failed"


def _threshold(value):
    try:
        number = float(value)
    except (TypeError, ValueError) as error:
        raise argparse.ArgumentTypeError("threshold must be a finite number in [0, 1]") from error
    if not math.isfinite(number) or not 0 <= number <= 1:
        raise argparse.ArgumentTypeError("threshold must be a finite number in [0, 1]")
    return number


def _threads(value):
    try:
        number = int(value)
    except (TypeError, ValueError) as error:
        raise argparse.ArgumentTypeError("threads must be a positive integer") from error
    if number < 1:
        raise argparse.ArgumentTypeError("threads must be a positive integer")
    return number


def _unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate field")
        result[key] = value
    return result


def request_text(raw: bytes) -> str:
    payload = json.loads(raw.decode("utf-8", errors="strict"), object_pairs_hook=_unique_object)
    if not isinstance(payload, dict) or set(payload) != {"text"}:
        raise ValueError("invalid request fields")
    text = payload["text"]
    if not isinstance(text, str) or len(text) > MAX_TEXT_CHARS:
        raise ValueError("invalid text")
    text.encode("utf-8", errors="strict")  # Reject unpaired escaped surrogates.
    return text


def _checked_span(text: str, span: dict) -> dict:
    if not isinstance(span, dict):
        raise ValueError("invalid candidate")
    start, end, value, score = (span[key] for key in ("start", "end", "text", "score"))
    if (type(start) is not int or type(end) is not int or
            not 0 <= start < end <= len(text) or value != text[start:end]):
        raise ValueError("candidate is not an exact source span")
    if type(score) not in (int, float) or not math.isfinite(score) or not 0 <= score <= 1:
        raise ValueError("invalid candidate score")
    return {"start": start, "end": end, "text": value, "confidence": float(score)}


class Extractor:
    """A single retained model/tokenizer pair, with an injectable test predictor."""

    def __init__(self, model, tokenizer, threshold, predictor):
        self.model, self.tokenizer = model, tokenizer
        self.threshold, self.predictor = _threshold(threshold), predictor

    def __call__(self, text: str) -> list[dict]:
        predictions = self.predictor(self.model, self.tokenizer,
                                     [{"id": "request", "text": text}], batch_size=1)
        if (not isinstance(predictions, list) or len(predictions) != 1 or
                not isinstance(predictions[0], dict) or
                predictions[0].get("id") != "request" or "error" in predictions[0]):
            raise ValueError("incomplete prediction")
        prediction = predictions[0]
        spans, unresolved = prediction["spans"], prediction.get("unresolved", [])
        if not isinstance(spans, list) or not isinstance(unresolved, list):
            raise ValueError("invalid prediction collections")
        uncertain = [_checked_span(text, span) for span in unresolved]
        if any(span["confidence"] >= self.threshold for span in uncertain):
            raise ValueError("unresolved candidate exceeds threshold")
        checked = [_checked_span(text, span) for span in spans]
        accepted = sorted((span for span in checked if span["confidence"] >= self.threshold),
                          key=lambda span: (span["start"], span["end"]))
        if any(left["end"] > right["start"] for left, right in zip(accepted, accepted[1:])):
            raise ValueError("overlapping accepted candidates")
        return accepted


def load_extractor(directory: Path, threshold: float, threads: int, variant: str = "fp32") -> Extractor:
    # Set bounds before importing native libraries; this is a dedicated process.
    for name in ("OMP_NUM_THREADS", "MKL_NUM_THREADS", "OPENBLAS_NUM_THREADS"):
        os.environ[name] = "1"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"
    os.environ["POSTE_OTP_DECODER"] = "python"
    sys.path.insert(0, str(PACKAGE_ROOT))
    from otp_specialist.deployed_tokenization import load_deployed_tokenizer
    from otp_specialist.onnx_inference import OnnxOTPModel, predict_rows

    tokenizer = load_deployed_tokenizer(directory)
    model = OnnxOTPModel(directory, variant, threads=threads, classifier_threads=1)
    return Extractor(model, tokenizer, threshold, predict_rows)


def serve(extractor, source, sink) -> None:
    """Respond once per framed line, including malformed/oversized requests."""
    while raw := source.readline(MAX_REQUEST_BYTES + 1):
        if len(raw) > MAX_REQUEST_BYTES:
            while not raw.endswith(b"\n"):
                raw = source.readline(MAX_REQUEST_BYTES + 1)
                if not raw:
                    break
            response = {"matches": [], "error": INVALID_REQUEST}
        else:
            try:
                text = request_text(raw)
            except (ValueError, TypeError, UnicodeError, RecursionError):
                response = {"matches": [], "error": INVALID_REQUEST}
            else:
                try:
                    response = {"matches": extractor(text)}
                except Exception:
                    # Never leak exception text, source values, or partial spans.
                    response = {"matches": [], "error": INFERENCE_FAILED}
        sink.write(json.dumps(response, ensure_ascii=True, allow_nan=False) + "\n")
        sink.flush()


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--export", type=Path, required=True, help="local verified ONNX export directory")
    parser.add_argument("--variant", choices=("fp32", "int8"), default="fp32",
                        help="FP32 by default; select INT8 only after evaluating its quality")
    parser.add_argument("--threshold", type=_threshold, required=True,
                        help="experimental acceptance score in [0,1], not a certified probability")
    parser.add_argument("--threads", type=_threads, default=1, help="encoder CPU threads; classifier uses one")
    args = parser.parse_args(argv)
    try:
        extractor = load_extractor(args.export.resolve(), args.threshold, args.threads, args.variant)
    except Exception:
        sys.stderr.write("Research OTP worker could not initialize.\n")
        return 1
    try:
        serve(extractor, sys.stdin.buffer, sys.stdout)
    except BrokenPipeError:
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
