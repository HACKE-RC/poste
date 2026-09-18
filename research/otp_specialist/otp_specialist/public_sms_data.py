"""Audited extraction adaptation of a pinned synthetic SMS classification set.

These are newly authored task labels, not the publisher's extraction labels.
This module is dataset preparation only; its template rules are never used by
the extractor. All rows stay in the evaluation, with ambiguity slices exposed.
"""

from __future__ import annotations

import argparse
from collections import Counter
import csv
import hashlib
import io
from pathlib import Path
import re
import urllib.request

from .experiment import read_rows, sha256, write_json, write_rows
from .schema import masked_skeleton, semantic_tags, validate_row

REPOSITORY = "alusci/sms-otp-spam-dataset"
REVISION = "02b19da712a39a743fe8674a80b380b6fd4b99e8"
SOURCE_SHA256 = "d90055658724a4edf2f70569517bbf996e4a0d4ed23fafd153413b1d55df8579"
SOURCE_URL = f"https://huggingface.co/datasets/{REPOSITORY}/resolve/{REVISION}/SMS_OTP_10000_samples.csv"

# Reviewed by two agents before model evaluation. External delivery status and
# noisy valid/not-valid labels do not reveal textual purpose or currentness.
# A generic verification/security code is conventionally treated as auth, but
# its underdetermined semantics is an explicit slice, not hidden certainty.
TEMPLATES = {
    "<N> is your OTP to log in.": ("otp_login", "auth", "direct_context"),
    "Your verification code is <N>.": ("verification", "auth", "conventional_verification"),
    "Enter <N> to complete your login.": ("complete_login", "auth", "direct_context"),
    "Use <N> to verify your account.": ("verify_account", "auth", "direct_context"),
    "Security code: <N>. Do not share.": ("security", "auth", "conventional_verification"),
    "Congratulations! You've won a free gift. Claim now using code <N>.": ("gift", "coupon", "direct_context"),
    "Your account will be locked. Enter <N> at our fake portal.": ("fake_portal", "unresolved", "purpose_uncertain"),
    "Get a loan approved instantly. Reply with <N>.": ("loan", "unresolved", "direct_context"),
    "Urgent: Your bank account is compromised. Call <N> now.": ("callback", "other", "direct_context"),
    "Win a new iPhone by entering code <N> here!": ("prize", "coupon", "direct_context"),
}


def adapt_record(record: dict, index: int) -> dict:
    text = record["sms_text"]
    numbers = list(re.finditer(r"[0-9]+", text))
    skeleton = re.sub(r"[0-9]+", "<N>", text)
    if skeleton not in TEMPLATES or len(numbers) != 1 or len(numbers[0][0]) != 6:
        raise ValueError(f"Unaudited source pattern in record {index}")
    family, purpose, confidence = TEMPLATES[skeleton]
    match = numbers[0]
    spans = [{"start": match.start(), "end": match.end(), "text": match[0],
              "purpose": purpose, "status": "current", "eligible": purpose == "auth"}]
    row = {"id": f"alusci:{index:05d}", "scene_id": f"alusci:{index:05d}",
           "family": f"alusci:{family}", "split": "test", "variant": "original_sms",
           "subject": "", "body": text, "html": "", "text": text, "spans": spans,
           "tags": semantic_tags(spans) + ["language:en", "source:alusci", "modality:sms",
                    "synthetic", "gold:agent_audited_template", f"annotation_scope:{confidence}"]}
    validate_row(row)
    return row


def prepare(source: Path, output: Path, *, training_paths: list[Path] = ()) -> dict:
    raw = source.read_bytes()
    if hashlib.sha256(raw).hexdigest() != SOURCE_SHA256:
        raise ValueError("Pinned source hash changed")
    records = list(csv.DictReader(io.StringIO(raw.decode("utf-8"))))
    if len(records) != 10_000:
        raise ValueError("Pinned source row count changed")
    rows = [adapt_record(record, index) for index, record in enumerate(records)]
    families = Counter(row["family"] for row in rows)
    if len(families) != 10:
        raise ValueError("Pinned source family count changed")
    if output.exists():
        raise ValueError("Use a new output path; do not overwrite frozen annotations")
    write_rows(output, rows)
    overlaps = {}
    external = {masked_skeleton(row) for row in rows}
    for path in training_paths:
        training = {masked_skeleton(row) for row in read_rows(path, {"train"})}
        overlaps[str(path)] = {"training_sha256": sha256(path),
                              "exact_masked_skeleton_overlap": len(external & training),
                              "interpretation": "Not a semantic/pretraining independence check"}
    manifest = {
        "source_repository": REPOSITORY, "source_revision": REVISION,
        "source_url": SOURCE_URL, "source_sha256": SOURCE_SHA256,
        "license": "MIT as stated by pinned dataset card", "language": "en", "modality": "sms",
        "source_split": "train (only published split); not used to train any candidate in this campaign",
        "adapted_split": "test", "adapted_sha256": sha256(output), "adapted_rows": len(rows),
        "source_rows": len(records), "excluded_rows": 0, "families": dict(sorted(families.items())),
        "primary_direct_context_rows": sum("annotation_scope:direct_context" in row["tags"] for row in rows),
        "eligible_rows": sum(any(span["eligible"] for span in row["spans"]) for row in rows),
        "native_label_counts": dict(Counter(record["label"] for record in records)),
        "native_status_counts": dict(Counter(record["status"] for record in records)),
        "annotation": "New explicit template-level purpose/status labels authored by root and reviewed independently by training_evaluation before prediction access; not publisher extraction gold or human annotation",
        "annotation_policy": {
            "current": "No textual revocation/expiry; external CSV delivery status/timestamp are withheld from model and gold",
            "conventional_verification": "Bare verification/security wording counted as auth by declared convention, separately reported because authentication/one-time purpose is underdetermined",
            "purpose_uncertain": "Fake-portal account-threat wording does not identify the number's role; unresolved is based on missing intent evidence, not a phishing/authenticity detector",
            "loan": "Reply code has no asserted authentication purpose; unresolved intent, no usable auth code",
            "direct_context_primary": "Only direct_context-tagged rows; all other rows retained in separate slices and overall policy-dependent results",
        },
        "normalization": "Unchanged source plaintext SMS; email MIME/HTML normalization is outside this transfer benchmark",
        "cluster_field": "family", "independent_clusters_claimed": False,
        "limitations": ["Ten authored templates, not 10000 independent language examples",
                        "Synthetic SMS transfer, not real-email release accuracy",
                        "All values are six ASCII digits; no multi-code or distant-status examples",
                        "Source valid/not-valid and delivery-status labels are task-incompatible and are not extraction gold",
                        "Pretrained model exposure to this public data is unknown; paraphrase overlap is unmeasured"],
        "training_overlap_audit": overlaps,
        "adapter_sha256": sha256(Path(__file__)),
    }
    write_json(output.with_suffix(".manifest.json"), manifest)
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--training", type=Path, action="append", default=[])
    parser.add_argument("--manifest", type=Path)
    args = parser.parse_args()
    args.directory.mkdir(parents=True, exist_ok=True)
    source = args.directory / "source.csv"
    if not source.exists():
        with urllib.request.urlopen(SOURCE_URL, timeout=60) as response:
            raw = response.read()
        if hashlib.sha256(raw).hexdigest() != SOURCE_SHA256:
            raise ValueError("Downloaded source hash differs from pinned file")
        source.write_bytes(raw)
    manifest = prepare(source, args.directory / "test.jsonl", training_paths=args.training)
    if args.manifest:
        write_json(args.manifest, manifest)
    print({key: manifest[key] for key in ("source_rows", "adapted_rows", "excluded_rows", "eligible_rows", "primary_direct_context_rows", "adapted_sha256")})


if __name__ == "__main__":
    main()
