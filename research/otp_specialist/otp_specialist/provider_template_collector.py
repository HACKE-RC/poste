"""Collect a small sealed benchmark from pinned, natively rendered templates.

The freeze command does not render messages. Collection prints metadata only;
rendered inputs, injected values, annotations and failure details stay ignored.
No model, training corpus, calibration set or existing challenge is consulted.
"""
from __future__ import annotations

import argparse
from collections import Counter
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from typing import Callable

from .schema import masked_skeleton, validate_row

PROJECT = Path(__file__).resolve().parents[1]
REPO = PROJECT.parents[1]
CACHE = PROJECT / "artifacts/provider-template-inventory/files"
INVENTORY = PROJECT / "evidence/official-otp-template-source-inventory-2026-09-19.json"
SELECTED = {
    "pocketbase/pocketbase": ("pocketbase", ["defaultOTPTemplate", "defaultVerificationTemplate", "defaultResetPasswordTemplate"]),
    "supabase/auth": ("supabase", ["Reauthentication", "Confirmation", "Recovery"]),
    "nhost/hasura-auth": ("nhost", ["signin-otp", "email-verify", "password-reset"]),
    "logto-io/logto": ("logto", ["SignIn", "ForgotPassword"]),
}
EXTRA = {
    "pocketbase/pocketbase": ["core/collection_model_auth_options.go", "mails/base.go"],
    "supabase/auth": [],
    "nhost/hasura-auth": ["go.mod", "go/notifications/templates.go", "go/notifications/email.go", "go/controller/sign_in_otp_email.go"]
        + [f"email-templates/en/{name}/{part}" for name in ("email-verify", "password-reset") for part in ("body.html", "subject.txt")],
    "logto-io/logto": ["packages/toolkit/connector-kit/src/index.ts"],
}
RUNTIME_FILES = ["otp_specialist/provider_template_collector.py", "otp_specialist/schema.py", "renderers/main.go", "renderers/logto.mjs", "renderers/go.mod", "renderers/go.sum"]


def digest(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def write_json(path: Path, value: object) -> None:
    with path.open("x", encoding="utf-8") as stream:
        json.dump(value, stream, indent=2, ensure_ascii=False)
        stream.write("\n")


def versions() -> dict:
    return {"python": sys.version.split()[0], "go": subprocess.check_output(["go", "version"], text=True).strip(),
            "node": subprocess.check_output(["node", "--version"], text=True).strip(),
            "fasttemplate": "v1.2.2", "bytebufferpool": "v1.0.0"}


def freeze(path: Path, normalizer: Path) -> dict:
    inventory = json.loads(INVENTORY.read_text())
    projects = []
    for project in inventory["projects"]:
        name = project["project"]
        if name not in SELECTED:
            continue
        paths = {item["path"] for item in project["template_files"] + project["support_files"] + [project["license_file"]]}
        paths.update(EXTRA[name])
        # Existing inventory pins are checked before extending the source closure.
        for item in project["template_files"] + project["support_files"] + [project["license_file"]]:
            if digest(CACHE / name / item["path"]) != item["sha256"]:
                raise ValueError("Inventory source hash changed")
        projects.append({"project": name, "revision": project["revision"], "license": project["license_declared"],
                         "engine": SELECTED[name][0], "selectors": SELECTED[name][1],
                         "files": [{"path": p, "sha256": digest(CACHE / name / p),
                                    "url": f"https://raw.githubusercontent.com/{name}/{project['revision']}/{p}"} for p in sorted(paths)]})
    contract = {
        "schema": "poste.otp.provider_templates.v1", "created_utc": datetime.now(timezone.utc).isoformat(),
        "phase": "prospective_source_freeze_before_official_rendering", "projects": projects,
        "attempts": sum(len(item[1]) for item in SELECTED.values()), "maximum_projects": 4,
        "runtime_files": {p: digest(PROJECT / p) for p in RUNTIME_FILES}, "versions": versions(),
        "normalizer": {"path": str(normalizer.resolve()), "sha256": digest(normalizer),
                       "source_revision": subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=REPO, text=True).strip()},
        "inventory_sha256": digest(INVENTORY),
        "policy": {
            "selection": "All 11 prespecified selectors attempted exactly once; no replacement for unsupported sources. Logto has no link-only sibling in the inspected default array.",
            "values": "One deterministic inert assignment per selector; values, translations and HTML/plain views do not create independent language examples.",
            "render": "Untouched source constants/files, native Go html/template or pinned fasttemplate, original Logto JS helpers after type-only stripping; no rewritten prose or fallback family.",
            "annotation": "Exact Unicode spans in actual Poste-normalized text; all occurrences of controlled visible credentials; loss through normalization is a failed attempt, not a relabeled negative.",
            "lineage": "All templates within a provider are grouped; merge providers for exact masked-skeleton equality or word-5gram Jaccard >= 0.8. This is a conservative lexical audit, not proof of independence.",
            "seal": "Inputs, values, per-case annotations and detailed failures stay in ignored artifacts; only counts, provenance and hashes may be shared. No model calls until a finalist is frozen.",
            "limits": "Official rendered software templates, not real inbox data; public pretraining exposure is possible; four repositories do not establish four independent language sources.",
        },
    }
    path.parent.mkdir(parents=True, exist_ok=True)
    write_json(path, contract)
    return {"contract_sha256": digest(path), "projects": len(projects), "attempts": contract["attempts"], "official_messages_rendered": 0}


def check_contract(contract: dict) -> None:
    for relative, expected in contract["runtime_files"].items():
        if digest(PROJECT / relative) != expected:
            raise ValueError("Collector/runtime source changed after freeze")
    if versions() != contract["versions"]:
        raise ValueError("Renderer runtime changed after freeze")
    if digest(Path(contract["normalizer"]["path"])) != contract["normalizer"]["sha256"]:
        raise ValueError("Normalizer binary changed after freeze")
    for project in contract["projects"]:
        for item in project["files"]:
            if digest(CACHE / project["project"] / item["path"]) != item["sha256"]:
                raise ValueError("Pinned source changed after freeze")


def render_request(project: dict, selector: str) -> tuple[dict, str | None, str]:
    """Bind native field names. Returned values must never enter public reports."""
    base = CACHE / project["project"]
    engine = project["engine"]
    key = project["project"] + "/" + selector
    code = str(100000 + int(hashlib.sha256(key.encode()).hexdigest()[:12], 16) % 900000)
    token = hashlib.sha256((key + "/link").encode()).hexdigest()
    url = "https://service.invalid/action/" + token
    request = {"engine": engine, "name": selector}
    credential, purpose = None, "auth"
    if engine == "pocketbase":
        request.update(source=str(base / "core/collection_model_auth_templates.go"), layout=str(base / "mails/templates/layout.go"),
                       content=str(base / "mails/templates/html_content.go"),
                       data={"{APP_NAME}": "Example Service", "{APP_URL}": "https://service.invalid", "{OTP}": code, "{OTP_ID}": token, "{TOKEN}": token})
        credential = code if selector == "defaultOTPTemplate" else None
    elif engine == "supabase":
        request.update(source=str(base / "internal/mailer/templatemailer/templatemailer.go"),
                       data={"Token": code, "TokenHash": token, "SiteURL": "https://service.invalid", "ConfirmationURL": url,
                             "Email": "recipient@example.invalid", "RedirectTo": "https://service.invalid/return"})
        credential = code if selector == "Reauthentication" else None
    elif engine == "nhost":
        request.update(subject_file=str(base / f"email-templates/en/{selector}/subject.txt"), body_file=str(base / f"email-templates/en/{selector}/body.html"),
                       data={"link": url, "displayName": "Example Recipient", "email": "recipient@example.invalid", "newEmail": "new@example.invalid",
                             "ticket": code if selector == "signin-otp" else token, "redirectTo": "https://service.invalid/return", "locale": "en",
                             "serverUrl": "https://api.service.invalid", "clientUrl": "https://service.invalid"})
        credential = code if selector == "signin-otp" else None
    elif engine == "logto":
        request.update(source=str(base / "packages/connectors/connector-smtp/src/constant.ts"),
                       helpers=str(base / "packages/toolkit/connector-kit/src/index.ts"), data={"code": code})
        credential, purpose = code, "reset" if selector == "ForgotPassword" else "auth"
    else:
        raise ValueError("Unknown engine")
    return request, credential, purpose


def json_command(command: list[str], request: dict) -> dict:
    completed = subprocess.run(command, input=json.dumps(request, ensure_ascii=False) + "\n", text=True, capture_output=True, timeout=30)
    if completed.returncode:
        raise ValueError("Renderer/normalizer process failed")
    lines = completed.stdout.splitlines()
    if len(lines) != 1:
        raise ValueError("Expected exactly one JSONL response")
    result = json.loads(lines[0])
    if not isinstance(result, dict) or result.get("error"):
        raise ValueError("Renderer returned an error")
    return result


def annotated_row(identifier: str, family: str, rendered: dict, credential: str | None,
                  purpose: str, normalize: Callable[[dict], str]) -> dict:
    if set(rendered) != {"subject", "body", "html"} or any(not isinstance(v, str) for v in rendered.values()):
        raise ValueError("Invalid rendered message schema")
    raw = "\n".join(rendered.values())
    if re.search(r"\{\{|\$\{|\{(?:APP_|OTP|TOKEN)|<no value>", raw):
        raise ValueError("Unresolved source placeholder")
    text = normalize(rendered)
    spans = []
    if credential:
        offsets = list(re.finditer(re.escape(credential), text))
        if not offsets:
            raise ValueError("normalization_loss")
        for match in offsets:
            if (match.start() and text[match.start() - 1].isalnum()) or (match.end() < len(text) and text[match.end()].isalnum()):
                raise ValueError("Credential collides with a larger source token")
            spans.append({"start": match.start(), "end": match.end(), "text": match.group(), "purpose": purpose, "status": "current", "eligible": True})
    row = {"id": identifier, "scene_id": identifier, "family": family, "split": "test", "variant": "native",
           **rendered, "text": text, "spans": spans, "tags": ["official_template", "controlled_inert_assignment"]}
    validate_row(row)
    return row


def lineage_groups(rows: list[dict]) -> tuple[dict[str, str], dict]:
    providers = sorted({row["family"] for row in rows})
    parent = {name: name for name in providers}
    def find(name: str) -> str:
        while parent[name] != name:
            name = parent[name]
        return name
    skeletons = [masked_skeleton(row) for row in rows]
    grams = [set(zip(*(s.split()[i:] for i in range(5)))) for s in skeletons]
    merged_pairs = 0
    for i, left in enumerate(rows):
        for j in range(i):
            right = rows[j]
            if left["family"] == right["family"]:
                continue
            union = grams[i] | grams[j]
            if skeletons[i] == skeletons[j] or (union and len(grams[i] & grams[j]) / len(union) >= .8):
                a, b = find(left["family"]), find(right["family"])
                if a != b:
                    parent[max(a, b)] = min(a, b)
                    merged_pairs += 1
    return {name: find(name) for name in providers}, {"provider_groups_before_lexical_audit": len(providers),
           "groups_after_lexical_audit": len({find(name) for name in providers}), "cross_provider_merges": merged_pairs,
           "independence_proven": False}


def collect(contract_path: Path, output: Path) -> dict:
    contract = json.loads(contract_path.read_text())
    check_contract(contract)
    # Require ignored output so real source prose and labels cannot be staged accidentally.
    output = output.resolve()
    if not output.is_relative_to(PROJECT / "artifacts"):
        raise ValueError("Sealed collection must be inside the ignored artifacts directory")
    output.mkdir(mode=0o700, parents=True, exist_ok=False)
    old_umask = os.umask(0o077)
    try:
        shutil.copyfile(contract_path, output / "contract.json")
        go_binary = output / "native-render"
        subprocess.run(["go", "build", "-trimpath", "-o", str(go_binary), "."], cwd=PROJECT / "renderers", env={**os.environ, "GOTOOLCHAIN": "local"}, check=True, capture_output=True)
        rows, attempts = [], []
        for project in contract["projects"]:
            for selector in project["selectors"]:
                identifier = f"official-{len(attempts) + 1:03}"
                attempt = {"id": identifier, "project": project["project"], "selector": selector}
                try:
                    request, credential, purpose = render_request(project, selector)
                    command = ["node", str(PROJECT / "renderers/logto.mjs")] if project["engine"] == "logto" else [str(go_binary)]
                    rendered = json_command(command, request)
                    def normalize(message: dict) -> str:
                        response = json_command([contract["normalizer"]["path"]], message)
                        if set(response) != {"text"} or not isinstance(response["text"], str):
                            raise ValueError("Invalid normalizer response")
                        return response["text"]
                    row = annotated_row(identifier, project["project"], rendered, credential, purpose, normalize)
                    rows.append(row)
                    attempt["status"] = "admitted"
                except (ValueError, OSError, subprocess.SubprocessError) as error:
                    attempt.update(status="unsupported_or_failed", error_type=type(error).__name__, detail=str(error))
                attempts.append(attempt)
                # Preserve the attempted denominator even if later work is interrupted.
                (output / "attempts.json").write_text(json.dumps(attempts, indent=2) + "\n")
        if len(attempts) != contract["attempts"]:
            raise ValueError("Attempt denominator differs from frozen contract")
        groups, lineage = lineage_groups(rows)
        for row in rows:
            row["family"] = "official_provider_lineage:" + groups[row["family"]]
        with (output / "sealed.jsonl").open("x", encoding="utf-8") as stream:
            for row in rows:
                stream.write(json.dumps(row, ensure_ascii=False) + "\n")
        check_contract(contract)
        metadata = {"schema": contract["schema"], "contract_sha256": digest(contract_path), "sources_unchanged": True,
                    "attempted": len(attempts), "admitted": len(rows), "unsupported_or_failed": len(attempts) - len(rows),
                    "project_counts": {p["project"]: dict(Counter(a["status"] for a in attempts if a["project"] == p["project"])) for p in contract["projects"]},
                    "artifact_hashes": {name: digest(output / name) for name in ("contract.json", "attempts.json", "sealed.jsonl", "native-render")},
                    "lineage": lineage, "versions": contract["versions"], "output_directory": str(output.relative_to(PROJECT)),
                    "seal": "No model evaluations performed. Do not inspect rendered text, values or gold labels until the finalist is frozen.",
                    "scope": contract["policy"]["limits"]}
        write_json(output / "metadata.json", metadata)
        return metadata
    finally:
        os.umask(old_umask)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    first = sub.add_parser("freeze")
    first.add_argument("--contract", type=Path, required=True)
    first.add_argument("--normalizer", type=Path, required=True)
    second = sub.add_parser("collect")
    second.add_argument("--contract", type=Path, required=True)
    second.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    result = freeze(args.contract, args.normalizer) if args.command == "freeze" else collect(args.contract, args.output)
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
