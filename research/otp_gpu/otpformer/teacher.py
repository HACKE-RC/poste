"""Bedrock teacher data arm: surface-diverse scene templates with placeholders.

Attacks the g1 failure modes documented in EVALUATION.md:
1. Recall gap on unfamiliar surface forms -> teacher writes diverse phrasings.
2. Weak multi-code binding -> scenes with two codes of distinct roles/status.
3. Mid-pack no-code discipline -> decoy-rich negative scenes.

Design rule: the teacher NEVER emits span offsets. It returns templates with
placeholders ({CODE1}, {CODE2}, {DECOY1}); we substitute random values and
compute byte/char offsets ourselves, so gold spans are correct by
construction. Every row carries provenance: model ID, spec, prompt hash.

Rows are written in the same JSONL schema as otpformer.data scenes.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import random
import re
import string
import time
from dataclasses import dataclass
from pathlib import Path

import boto3

from .data import Scene, Span

MODEL_ID = "us.anthropic.claude-haiku-4-5-20251001-v1:0"
REGION = "us-east-1"

# Scene specs: (kind, purpose slots, status slots, decoy count, multi_code)
SPECS: list[dict] = [
    # Surface-diverse single-code positives across many phrasings/domains.
    {"kind": "single", "prompt_variant": v, "n": 60}
    for v in [
        "banking fraud-alert verification", "email login from new device",
        "passwordless magic-link sign-in", "corporate SSO two-factor",
        "crypto exchange withdrawal confirmation", "healthcare portal access",
        "tax filing identity check", "delivery address change confirmation",
        "SIM swap / phone number change", "API key rotation approval",
        "payroll direct-deposit change", "insurance claim login",
        "university student portal", "government services login",
        "cloud console root login", "password manager unlock",
        "hotel loyalty account recovery", "airline check-in identity",
        "marketplace payout confirmation", "IoT device pairing",
    ]
] + [
    # Multi-code binding: two codes with explicit per-variant roles.
    # roles: (CODE1 purpose/status, CODE2 purpose/status)
    {"kind": "multi", "prompt_variant": v, "n": 40, "roles": r}
    for v, r in [
        ("fresh replacement code {CODE1}; the earlier code {CODE2} is expired",
         (("otp", "active"), ("otp", "expired"))),
        ("two pending sign-ins from two devices, both codes currently valid",
         (("otp", "active"), ("otp", "active"))),
        ("newer request code {CODE1} supersedes the old code {CODE2}; the old one is no longer valid",
         (("otp", "active"), ("otp", "expired"))),
        ("primary login code {CODE1} plus a backup recovery code {CODE2}, both usable",
         (("otp", "active"), ("otp", "active"))),
        ("parent account code {CODE1} and child account code {CODE2}, both currently valid",
         (("otp", "active"), ("otp", "active"))),
    ]
] + [
    # Negatives: decoy-rich, no usable code.
    {"kind": "negative", "prompt_variant": v, "n": 40}
    for v in [
        "promo codes and discount vouchers", "order and tracking numbers",
        "invoice and reference numbers", "phone numbers and extensions",
        "serial numbers and license keys", "membership and loyalty IDs",
        "dates, times, and amounts that look like codes",
        "support ticket and case numbers",
    ]
] + [
    # Status: expired/revoked codes only -> action none.
    {"kind": "expired", "prompt_variant": v, "n": 40}
    for v in [
        "explicitly expired login code", "revoked after too many attempts",
        "superseded code marked as old", "code valid for a past session only",
    ]
]

PROMPT = """You are generating synthetic training data for an OTP extraction model.
Write {n} short email/SMS-style messages for this scenario: {variant}.

Rules:
- Each message is 1-4 sentences, varied wording, varied sender personas.
- Use placeholders exactly: {ph}. Every listed placeholder must appear in every message.
- Codes in the scenario are 4-8 digit one-time codes unless the scenario says otherwise.
- Do not number the messages; do not add commentary.
- Return ONLY a JSON array of strings, each string one message template.

Example output: ["Your sign-in code is {{CODE1}}. It expires in 10 minutes.", ...]"""

PLACEHOLDERS = {
    "single": ["{CODE1}"] , "multi": ["{CODE1}", "{CODE2}"],
    "negative": ["{DECOY1}", "{DECOY2}"], "expired": ["{CODE1}"],
}

EXPIRY_CUES = [
    "expired", "cancelled", "canceled", "no longer valid", "superseded",
    "disregard", "discard", "inactive", "no longer active", "old code", "previous code",
    "earlier code", "do not use", "don't use", "revoked",
]
# NB: bare "expire" is deliberately absent — "expires in 10 minutes" is a
# future deadline; the code is still valid. Only past/revocation cues count.

OTP_CUES = [
    "verification code", "login code", "sign-in code", "signin code",
    "one-time", "passcode", "otp", "2fa", "two-factor", "authentication code",
    "security code", "confirm your identity",
]


@dataclass
class TeacherRow:
    template: str
    kind: str
    variant: str
    roles: tuple[tuple[str, str], ...] = ()


def converse(client, prompt: str, max_tokens: int = 4096) -> str:
    resp = client.converse(
        modelId=MODEL_ID,
        messages=[{"role": "user", "content": [{"text": prompt}]}],
        inferenceConfig={"maxTokens": max_tokens, "temperature": 0.9},
    )
    return resp["output"]["message"]["content"][0]["text"]


def parse_templates(raw: str) -> list[str]:
    """Extract the JSON array of templates; tolerate code fences."""
    text = raw.strip()
    if text.startswith("```"):
        text = text.split("```")[1]
        if text.startswith("json"):
            text = text[4:]
    start = text.find("[")
    end = text.rfind("]")
    if start < 0 or end < 0:
        raise ValueError("no JSON array in teacher response")
    try:
        arr = json.loads(text[start : end + 1])
    except json.JSONDecodeError as exc:
        raise ValueError(f"teacher response is not valid JSON: {exc}") from exc
    if not isinstance(arr, list) or not all(isinstance(x, str) for x in arr):
        raise ValueError("teacher response is not a string array")
    return arr


def _code(rng: random.Random) -> str:
    return "".join(rng.choices(string.digits, k=rng.choice([4, 5, 6, 6, 8])))


def _decoy(rng: random.Random) -> str:
    style = rng.randrange(4)
    if style == 0:
        return "".join(rng.choices(string.ascii_uppercase + string.digits, k=rng.choice([6, 8, 10])))
    if style == 1:
        return "".join(rng.choices(string.digits, k=rng.choice([9, 10, 12, 13])))
    if style == 2:
        return "-".join("".join(rng.choices(string.digits, k=4)) for _ in range(2))
    return "".join(rng.choices(string.ascii_uppercase, k=3)) + "".join(
        rng.choices(string.digits, k=7))


def materialize(row: TeacherRow, rng: random.Random, idx: int, split: str) -> Scene | None:
    """Substitute placeholders, compute exact offsets, assign gold labels.

    Status labels are derived from textual evidence around each code, not
    from the instructed placeholder role: the teacher does not reliably
    place placeholders in the instructed roles, so blind roles produced
    contradictions ("has expired" labeled active) in the pilot.
    """
    text = row.template
    spans: list[Span] = []

    def sub(ph: str, value: str, purpose: str, status: str) -> bool:
        nonlocal text
        i = text.find(ph)
        if i < 0:
            return False
        text = text[:i] + value + text[i + len(ph):]
        spans.append(Span(i, i + len(value), purpose, status, value))
        return True

    if row.kind == "single":
        if not sub("{CODE1}", _code(rng), "otp", "active"):
            return None
    elif row.kind == "multi":
        if not (sub("{CODE1}", _code(rng), "otp", "active")
                and sub("{CODE2}", _code(rng), "otp", "active")):
            return None
    elif row.kind == "negative":
        # The teacher often writes {CODE1} even in decoy scenarios ("promo
        # code"); the SCENARIO defines the label, so any placeholder slot in
        # a negative row is a decoy. Literal values are regex-scanned too.
        substituted = False
        for m in re.finditer(r"\{(?:CODE|DECOY)\d\}", text):
            if sub(m.group(0), _decoy(rng), "decoy", "uncertain"):
                substituted = True
        if not substituted:
            for m in re.finditer(r"[A-Z0-9][A-Z0-9\-]{5,}", text):
                if any(s.start <= m.start() < s.end for s in spans):
                    continue
                spans.append(Span(m.start(), m.end(), "decoy", "uncertain",
                                  m.group(0)))
        if not spans:
            return None
    elif row.kind == "expired":
        if not sub("{CODE1}", _code(rng), "otp", "active"):
            return None
    else:
        return None

    # Stray placeholders invalidate the row.
    if re.search(r"\{(CODE|DECOY)\d\}", text):
        return None

    lower = text.lower()
    if row.kind == "negative":
        # OTP-cue phrases make the scenario ambiguous as a negative; reject.
        if any(cue in lower for cue in OTP_CUES):
            return None
        action = "none"
    else:
        # Attach each expiry cue occurrence to its NEAREST code span only;
        # a message-level window wrongly expires every code in short texts
        # ("new code X. code Y is no longer valid." must expire only Y).
        otp_spans = [s for s in spans if s.purpose == "otp"]
        for cue in EXPIRY_CUES:
            pos = 0
            while True:
                i = lower.find(cue, pos)
                if i < 0:
                    break
                j = i + len(cue)
                pos = j
                if not otp_spans:
                    continue
                # Distance between the cue INTERVAL [i, j) and each code
                # span; cues often precede their target ("old code 1234").
                def dist(s: Span, ci: int = i, cj: int = j) -> int:
                    if s.start < cj and ci < s.end:
                        return 0
                    return min(abs(ci - s.end), abs(s.start - cj))
                nearest = min(otp_spans, key=dist)
                nearest.status = "expired"
        if row.kind == "single" and spans[0].status != "active":
            return None  # single-code positive must be textually current
        if row.kind == "expired" and spans[0].status != "expired":
            return None  # expired scene must carry an expiry cue
        active = [s for s in spans
                  if s.purpose == "otp" and s.status == "active"]
        action = "picker" if len(active) >= 2 else ("copy" if active else "none")
    spans.sort(key=lambda s: s.start)
    return Scene(id=f"teacher-{row.kind}-{idx:06d}", family=f"teacher:{row.kind}",
                 split=split, text=text, spans=spans, action=action)


def generate_teacher_data(client, out_path: Path, split: str, seed: int,
                          scale_num: int = 1, scale_den: int = 1) -> dict:
    rng = random.Random(f"teacher:{seed}:{split}")
    manifest = {"model_id": MODEL_ID, "region": REGION, "split": split,
                "seed": seed, "recorded_utc": time.strftime(
                    "%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                "specs": [], "rows_written": 0, "rows_rejected": 0}
    scenes: list[Scene] = []
    idx = 0
    for spec in SPECS:
        n = max(1, (spec["n"] * scale_num) // scale_den)
        ph = ", ".join(PLACEHOLDERS[spec["kind"]])
        prompt = PROMPT.format(n=n, variant=spec["prompt_variant"], ph=ph)
        prompt_hash = hashlib.sha256(prompt.encode()).hexdigest()
        try:
            raw = converse(client, prompt)
        except Exception as exc:  # transient API errors: record and skip spec
            manifest["specs"].append({"variant": spec["prompt_variant"],
                                      "error": f"{type(exc).__name__}: {exc}"})
            continue
        resp_hash = hashlib.sha256(raw.encode()).hexdigest()
        try:
            templates = parse_templates(raw)
        except ValueError as exc:
            manifest["specs"].append({"variant": spec["prompt_variant"],
                                      "prompt_sha256": prompt_hash,
                                      "response_sha256": resp_hash,
                                      "error": str(exc)})
            continue
        accepted = 0
        for t in templates:
            row = TeacherRow(template=t, kind=spec["kind"],
                             variant=spec["prompt_variant"])
            scene = materialize(row, rng, idx, split)
            idx += 1
            if scene is None:
                manifest["rows_rejected"] += 1
                continue
            scenes.append(scene)
            accepted += 1
        manifest["specs"].append({"variant": spec["prompt_variant"],
                                  "kind": spec["kind"],
                                  "prompt_sha256": prompt_hash,
                                  "response_sha256": resp_hash,
                                  "templates": len(templates),
                                  "accepted": accepted})
    out_path.parent.mkdir(parents=True, exist_ok=True)
    with out_path.open("w") as f:
        for sc in scenes:
            f.write(json.dumps(sc.to_dict(), ensure_ascii=False) + "\n")
    manifest["rows_written"] = len(scenes)
    manifest["output_sha256"] = hashlib.sha256(out_path.read_bytes()).hexdigest()
    return manifest


def run(argv: list[str] | None = None) -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--output", required=True, type=Path)
    ap.add_argument("--split", default="train", choices=["train", "dev"])
    ap.add_argument("--seed", type=int, default=17)
    ap.add_argument("--scale-num", type=int, default=1,
                    help="fraction numerator of per-spec counts (1/10 = pilot)")
    ap.add_argument("--scale-den", type=int, default=1)
    args = ap.parse_args(argv)
    client = boto3.client("bedrock-runtime", region_name=REGION)
    manifest = generate_teacher_data(client, args.output, args.split,
                                     args.seed, args.scale_num, args.scale_den)
    mpath = args.output.with_suffix(".manifest.json")
    mpath.write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
    print(json.dumps({"rows": manifest["rows_written"],
                      "rejected": manifest["rows_rejected"],
                      "manifest": str(mpath)}))


if __name__ == "__main__":
    run()
