"""Synthetic email scene generation with disjoint split families.

Fresh generator for the GPU-first campaign. Family discipline: phrase
families are assigned to exactly one split (train/dev/test); no family
crosses splits. Codes are synthetic; no real mail is used.

Scene JSONL row:
  id, family, split, text,
  spans: [{start, end, purpose, status, text}],   # char offsets into text
  action: "none" | "copy" | "picker"
"""

from __future__ import annotations

import hashlib
import json
import random
import string
from dataclasses import dataclass, field
from pathlib import Path

PURPOSES = ["otp", "decoy"]
STATUSES = ["active", "expired", "uncertain"]

# --- Phrase families (disjoint per split) ---------------------------------

TRAIN_FAMILIES = {
    "login_code": [
        ("Your login code is {code}.", "active"),
        ("Use {code} to sign in to your account.", "active"),
        ("Enter verification code {code} to continue.", "active"),
        ("Your code expired. A new one was sent: {code_prev}", "expired"),
    ],
    "two_factor": [
        ("2FA code: {code}", "active"),
        ("Your two-factor authentication code is {code}.", "active"),
        ("Authentication code {code}. It expires in 10 minutes.", "active"),
    ],
    "password_reset": [
        ("Reset your password with code {code}.", "active"),
        ("Password reset code: {code}. If you did not request this, ignore this email.", "active"),
    ],
}

DEV_FAMILIES = {
    "security_pin": [
        ("Your security PIN is {code}.", "active"),
        ("Confirm your identity with PIN {code}.", "active"),
    ],
    "device_confirm": [
        ("A new device signed in. Confirm with code {code}.", "active"),
        ("Verify this device using {code}.", "active"),
    ],
}

TEST_FAMILIES = {
    "account_verify": [
        ("Verify your account: {code}", "active"),
        ("Account verification code {code}.", "active"),
    ],
    "magic_signin": [
        ("Sign in with one-time code {code}.", "active"),
        ("Your one-time passcode is {code}.", "active"),
    ],
}

FAMILIES_BY_SPLIT = {"train": TRAIN_FAMILIES, "dev": DEV_FAMILIES, "test": TEST_FAMILIES}

# --- Decoy families (present in all splits, never gold) --------------------

DECOY_TEMPLATES = [
    "Use promo code {decoy} for 20% off.",
    "Your order {decoy} has shipped.",
    "Reference number: {decoy}.",
    "Membership ID {decoy}.",
]

GREETINGS = ["Hi {name},", "Hello {name},", "Dear {name},", "Hey {name},", ""]
NAMES = ["Alex", "Sam", "Jordan", "Priya", "Casey", "Riley", "Morgan", "Kim"]
FOOTERS = [
    "Thanks,\nThe Team",
    "— Support",
    "Do not reply to this message.",
    "Sent from an unmonitored address.",
    "",
]


@dataclass
class Span:
    start: int
    end: int
    purpose: str
    status: str
    text: str

    def to_dict(self) -> dict:
        return {"start": self.start, "end": self.end, "purpose": self.purpose,
                "status": self.status, "text": self.text}


@dataclass
class Scene:
    id: str
    family: str
    split: str
    text: str
    spans: list[Span] = field(default_factory=list)
    action: str = "none"

    def to_dict(self) -> dict:
        return {"id": self.id, "family": self.family, "split": self.split,
                "text": self.text, "spans": [s.to_dict() for s in self.spans],
                "action": self.action}


def _code(rng: random.Random, length: int | None = None) -> str:
    n = length or rng.choice([4, 5, 6, 6, 6, 8])
    return "".join(rng.choices(string.digits, k=n))


def _decoy_code(rng: random.Random) -> str:
    style = rng.randrange(3)
    if style == 0:  # alphanumeric promo-like
        return "".join(rng.choices(string.ascii_uppercase + string.digits, k=rng.choice([6, 8])))
    if style == 1:  # order-like long digits
        return "".join(rng.choices(string.digits, k=rng.choice([9, 10, 12])))
    # grouped
    return "-".join("".join(rng.choices(string.digits, k=4)) for _ in range(2))


def _place(rng: random.Random, text: str, needle: str, purpose: str,
           status: str, spans: list[Span]) -> str:
    """Splice needle value into text at the {placeholder}; record the span."""
    # placeholder was already substituted in template string building; here we
    # insert at a random position inside the sentence body.
    idx = rng.randrange(0, len(text) + 1)
    new = text[:idx] + needle + text[idx:]
    spans.append(Span(start=idx, end=idx + len(needle), purpose=purpose,
                      status=status, text=needle))
    return new


def make_scene(rng: random.Random, split: str, idx: int) -> Scene:
    families = FAMILIES_BY_SPLIT[split]
    family = rng.choice(sorted(families))
    template, status = rng.choice(families[family])

    roll = rng.random()
    want_picker = roll < 0.08
    want_negative = 0.08 <= roll < 0.16

    spans: list[Span] = []
    if want_negative:
        # No gold code: decoys only.
        body = rng.choice(DECOY_TEMPLATES).format(decoy="")
        decoy = _decoy_code(rng)
        body = body.format(decoy=decoy) if "{decoy}" in body else body + decoy
        body = body.replace("{decoy}", "")
        text = body[: body.index("") ] if False else body
        # rebuild: place decoy with recorded span
        sentence = rng.choice(DECOY_TEMPLATES)
        marker = "{decoy}"
        pre, post = sentence.split(marker)
        text = pre + decoy + post
        spans.append(Span(len(pre), len(pre) + len(decoy), "decoy", "uncertain", decoy))
        action = "none"
    else:
        code = _code(rng)
        marker = "{code}"
        if "{code_prev}" in template:
            prev = _code(rng)
            pre, post = template.split("{code_prev}")
            sentence = pre + prev + post
            spans.append(Span(len(pre), len(pre) + len(prev), "otp", "expired", prev))
        elif marker in template:
            pre, post = template.split(marker)
            sentence = pre + code + post
            spans.append(Span(len(pre), len(pre) + len(code), "otp", status, code))
        else:
            sentence = template
        # Optional decoy sentence.
        if rng.random() < 0.5:
            dsentence = rng.choice(DECOY_TEMPLATES)
            decoy = _decoy_code(rng)
            dpre, dpost = dsentence.split("{decoy}")
            base = len(sentence) + 1
            sentence = sentence + " " + dpre + decoy + dpost
            spans.append(Span(base + len(dpre), base + len(dpre) + len(decoy),
                              "decoy", "uncertain", decoy))
        # Picker: a second active OTP (older device confirm etc.).
        if want_picker:
            code2 = _code(rng)
            pre2 = len(sentence) + len(" Your older request used code ")
            sentence += " Your older request used code " + code2 + "."
            spans.append(Span(pre2, pre2 + len(code2), "otp", "active", code2))
        active_otps = [s for s in spans
                       if s.purpose == "otp" and s.status == "active"]
        if len(active_otps) >= 2:
            action = "picker"
        elif len(active_otps) == 1:
            action = "copy"
        else:
            action = "none"
        greeting = rng.choice(GREETINGS).format(name=rng.choice(NAMES))
        footer = rng.choice(FOOTERS)
        parts = [p for p in [greeting, sentence, footer] if p]
        text = "\n\n".join(parts)
        # Shift span offsets for greeting prefix.
        shift = len(greeting) + 2 if greeting else 0
        if greeting:
            spans = [Span(s.start + shift, s.end + shift, s.purpose, s.status, s.text)
                     for s in spans]

    sid = f"{split}-{family if not want_negative else 'negative'}-{idx:06d}"
    return Scene(id=sid, family=family if not want_negative else "decoy_only",
                 split=split, text=text, spans=spans, action=action)


def generate(n_train: int, n_dev: int, n_test: int, seed: int) -> dict[str, list[Scene]]:
    out: dict[str, list[Scene]] = {}
    for split, n in [("train", n_train), ("dev", n_dev), ("test", n_test)]:
        rng = random.Random(f"{seed}:{split}")
        out[split] = [make_scene(rng, split, i) for i in range(n)]
    return out


def write_dataset(out: dict[str, list[Scene]], dest: Path) -> dict:
    """Write JSONL per split; return manifest with hashes."""
    dest.mkdir(parents=True, exist_ok=True)
    manifest: dict = {"splits": {}}
    for split, scenes in out.items():
        path = dest / f"{split}.jsonl"
        with path.open("w") as f:
            for s in scenes:
                f.write(json.dumps(s.to_dict(), ensure_ascii=False) + "\n")
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        manifest["splits"][split] = {"path": str(path), "sha256": digest,
                                     "scenes": len(scenes)}
    return manifest


def load_scenes(path: Path) -> list[Scene]:
    scenes = []
    with Path(path).open() as f:
        for line in f:
            try:
                d = json.loads(line)
            except json.JSONDecodeError as exc:
                raise ValueError(f"corrupt scene row in {path}: {exc}") from exc
            spans = [Span(s["start"], s["end"], s["purpose"], s["status"], s["text"])
                     for s in d["spans"]]
            scenes.append(Scene(d["id"], d["family"], d["split"], d["text"],
                                spans, d["action"]))
    return scenes
