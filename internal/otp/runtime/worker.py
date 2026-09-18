"""Local GLiNER2.5 Small worker. JSON lines on stdio; never logs email text."""

import contextlib
import json
import os
import sys

MODEL = "fastino/gliner2.5-small-v1"
REVISION = "f1e4d8fdd6fe328f45dee6aca3e6a07c9db4296e"
ENTITY = "one-time password"
SCHEMA = {
    ENTITY: "All temporary codes used to authenticate, log in or verify identity. "
    "Extract every code value."
}
PURPOSE = {"code purpose": ["authentication code", "discount code",
                            "reference number", "date or amount", "no code"]}


def load_model():
    os.environ["HF_HUB_DISABLE_TELEMETRY"] = "1"
    os.environ["HF_HUB_DISABLE_PROGRESS_BARS"] = "1"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"
    from huggingface_hub import snapshot_download
    from huggingface_hub.errors import LocalEntryNotFoundError

    options = dict(repo_id=MODEL, revision=REVISION, allow_patterns=["*.json", "*.safetensors"])
    try:
        path = snapshot_download(**options, local_files_only=True)
    except LocalEntryNotFoundError:
        path = snapshot_download(**options)

    # Once the public model is present, inference requires no network access.
    os.environ["HF_HUB_OFFLINE"] = "1"
    os.environ["TRANSFORMERS_OFFLINE"] = "1"
    import torch
    from gliner2 import AutoExtractor

    torch.set_num_threads(min(4, os.cpu_count() or 1))
    torch.set_num_interop_threads(1)
    return AutoExtractor.from_pretrained(path, map_location="cpu").eval()


def extract(model, text):
    if not text:
        return []
    import torch

    with torch.inference_mode():
        result = model.extract_entities_long(
            text, SCHEMA, threshold=0.5, chunk_size=384, chunk_overlap=64,
            batch_size=2, include_confidence=True, include_spans=True,
        )
        matches = result.get("entities", {}).get(ENTITY, [])
        accepted = []
        for match in sorted(matches, key=lambda span: span["start"]):
            # A second learned task can veto obvious coupons/reference numbers.
            # Ambiguous classifications do not suppress an extracted OTP.
            context = text[max(0, match["start"] - 256):match["end"] + 256]
            purpose = model.classify_text(context, PURPOSE, include_confidence=True)
            decision = purpose.get("code purpose", {})
            if decision.get("label") != "authentication code" and decision.get("confidence", 0) >= 0.9:
                continue
            accepted.append(match)
    return accepted


def serve():
    model = None
    for line in sys.stdin:
        response = {}
        try:
            request = json.loads(line)
            text = request["text"]
            if not isinstance(text, str) or len(text) > 65536:
                raise ValueError("invalid input")
            # Some framework versions print load notices to stdout.
            with contextlib.redirect_stdout(sys.stderr):
                if model is None:
                    model = load_model()
                response["matches"] = extract(model, text)
        except Exception:
            # Exception messages may contain input text. Keep it off the wire
            # and out of stderr; the caller can safely display this fixed error.
            response = {"error": "Local OTP model could not process this message; press Shift+Y to retry"}
        print(json.dumps(response, ensure_ascii=False, allow_nan=False), flush=True)


if __name__ == "__main__":
    serve()
