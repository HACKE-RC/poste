"""Four prospectively frozen native templates; metadata-only public interface."""
from __future__ import annotations

import argparse
from collections import Counter
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess

from . import provider_template_collector as base

SELECTED = {"authelia/authelia": ["IdentityVerificationOTC", "IdentityVerificationJWT"],
            "goauthentik/authentik": ["authenticator-email", "account-confirmation"]}
SOURCES = {
    "authelia/authelia": ["internal/templates/provider.go", "internal/templates/types.go", "internal/templates/funcs.go", "internal/templates/util.go",
                           "internal/notification/smtp_notifier.go", "internal/configuration/schema/notifier.go", "internal/middlewares/identity_verification.go",
                           "internal/handlers/handler_session_elevation.go", "internal/handlers/handler_reset_password.go"]
        + [f"internal/templates/embed/notification/{name}.{suffix}" for name in SELECTED["authelia/authelia"] for suffix in ("html", "txt", "html.license", "txt.license")],
    "goauthentik/authentik": ["pyproject.toml", "authentik/stages/authenticator_email/models.py", "authentik/stages/authenticator_email/stage.py",
                             "authentik/stages/email/models.py", "authentik/stages/email/utils.py", "authentik/stages/email/templatetags/authentik_stages_email.py",
                             "authentik/stages/email/templates/email/base.html"]
        + [f"authentik/stages/{stage}/templates/email/{name}.{suffix}" for stage, name in (("authenticator_email", "email_otp"), ("email", "account_confirmation")) for suffix in ("html", "txt")],
}
RUNTIME_FILES = ["otp_specialist/provider_template_expansion.py", "otp_specialist/provider_template_collector.py", "otp_specialist/schema.py",
                 "renderers/authelia/main.go", "renderers/authelia/go.mod", "renderers/authentik.py", "renderers/django_env/pyproject.toml", "renderers/django_env/uv.lock"]
DJANGO_PYTHON = base.PROJECT / "renderers/django_env/.venv/bin/python"


def versions():
    django = json.loads(subprocess.check_output([str(DJANGO_PYTHON), "-c", "import importlib.metadata as m,json,sys;print(json.dumps({'python':sys.version.split()[0],**{k:m.version(k) for k in ('Django','asgiref','sqlparse')}}))"], text=True))
    return {"base": base.versions(), "isolated_django": django}


def freeze(path: Path, parent: Path) -> dict:
    metadata = json.loads((parent / "metadata.json").read_text())
    old_contract = json.loads((parent / "contract.json").read_text())
    base.check_contract(old_contract)
    if base.digest(parent / "sealed.jsonl") != metadata["artifact_hashes"]["sealed.jsonl"]:
        raise ValueError("Parent sealed artifact changed")
    projects = []
    inventory = json.loads(base.INVENTORY.read_text())
    for project in inventory["projects"]:
        name = project["project"]
        if name not in SELECTED:
            continue
        paths = set(SOURCES[name]) | {item["path"] for item in project["template_files"] + project["support_files"] + [project["license_file"]]}
        for item in project["template_files"] + project["support_files"] + [project["license_file"]]:
            if base.digest(base.CACHE / name / item["path"]) != item["sha256"]:
                raise ValueError("Pinned inventory source changed")
        projects.append({"project": name, "revision": project["revision"], "license": project["license_declared"], "selectors": SELECTED[name],
                         "files": [{"path": p, "sha256": base.digest(base.CACHE / name / p), "url": f"https://raw.githubusercontent.com/{name}/{project['revision']}/{p}"} for p in sorted(paths)]})
    contract = {"schema": "poste.otp.provider_templates.extension.v1", "created_utc": datetime.now(timezone.utc).isoformat(),
                "phase": "prospective_before_additional_official_rendering", "projects": projects, "attempts": 4,
                "normalizer": old_contract["normalizer"], "versions": versions(),
                "runtime_files": {p: base.digest(base.PROJECT / p) for p in RUNTIME_FILES},
                "parent": {"directory": str(parent.resolve()), "metadata_sha256": base.digest(parent / "metadata.json"),
                           "sealed_sha256": metadata["artifact_hashes"]["sealed.jsonl"], "contract_sha256": base.digest(parent / "contract.json"),
                           "attempted": metadata["attempted"], "admitted": metadata["admitted"]},
                "policy": {**old_contract["policy"],
                           "selection": "Exactly four additional selectors: two each from Authelia and authentik. No substitutions or retries with changed templates; all failures retained. Campaign upper bound36, this attempt brings total15.",
                           "authelia": "Original native text/html pair, source-derived callsite title/button fields and default SMTP subject format; no template helpers approximated.",
                           "authentik": "Pinned Django5.2.17 under installed Python3.14.6, original TemplateEmailMessage and custom-tag module; source-default stage subjects. Account-confirmation is the shipped selectable template with default EmailStage subject, not asserted to be the default template setting.",
                           "clock": "Django timesince datetime.now fixed to2030-01-01UTC; controlled expiry10minutes later. Original timeuntil filter executes unchanged.",
                           "views": "Native plaintext and HTML alternatives form one message. Neither constitutes an additional language sample.",
                           "limits": "Official rendered software templates, not real inbox data; public pretraining exposure is possible. Six repositories do not establish six independent language sources.",
                           "cross_collection": "A sealed automated audit reads both collections only inside the collector, writes private ID-to-lineage mapping, and emits group counts only. Parent rows are never rewritten or evaluated by models."},
                "deferred": {"appwrite/appwrite": "No installed PHP runtime; native mailer/locale composition would need additional runtime setup.",
                             "calcom/cal.com": "Workspace React components, translations and application wrapper require broader dependency assembly.",
                             "dani-garcia/vaultwarden": "Native Handlebars Rust6.4.4 is feasible, but no cached crate; defer fresh additional compiler/dependency route after two simpler native routes were found."}}
    base.write_json(path, contract)
    return {"contract_sha256": base.digest(path), "new_attempts": 4, "campaign_attempts": 15, "new_official_renders": 0}


def check(contract):
    for p, expected in contract["runtime_files"].items():
        if base.digest(base.PROJECT / p) != expected:
            raise ValueError("Frozen runtime changed")
    if versions() != contract["versions"] or base.digest(Path(contract["normalizer"]["path"])) != contract["normalizer"]["sha256"]:
        raise ValueError("Frozen environment changed")
    parent = Path(contract["parent"]["directory"])
    for filename, key in (("metadata.json", "metadata_sha256"), ("contract.json", "contract_sha256"), ("sealed.jsonl", "sealed_sha256")):
        if base.digest(parent / filename) != contract["parent"][key]:
            raise ValueError("Sealed parent changed")
    for project in contract["projects"]:
        for item in project["files"]:
            if base.digest(base.CACHE / project["project"] / item["path"]) != item["sha256"]:
                raise ValueError("Pinned source changed")


def request(project, selector):
    key = project["project"] + "/" + selector
    code = str(100000 + int(hashlib.sha256(key.encode()).hexdigest()[:12], 16) % 900000)
    url = "https://service.invalid/action/" + hashlib.sha256((key + "/link").encode()).hexdigest()
    payload = {"root": str(base.CACHE / project["project"]), "name": selector}
    if project["project"] == "authelia/authelia":
        payload["data"] = {"DisplayName": "Example Recipient", "Domain": "service.invalid", "RemoteIP": "192.0.2.1",
                           "OneTimeCode": code, "LinkURL": url, "RevocationLinkURL": url + "/revoke"}
        return payload, code if selector == "IdentityVerificationOTC" else None
    payload.update(username="example-recipient", data={"token": code, "url": url})
    return payload, code if selector == "authenticator-email" else None


def collect(path: Path, output: Path) -> dict:
    contract = json.loads(path.read_text()); check(contract)
    output = output.resolve()
    if not output.is_relative_to(base.PROJECT / "artifacts"):
        raise ValueError("Sealed output must be inside ignored artifacts")
    output.mkdir(mode=0o700, parents=True, exist_ok=False)
    previous = os.umask(0o077)
    try:
        shutil.copyfile(path, output / "contract.json")
        executable = output / "authelia-render"
        subprocess.run(["go", "build", "-trimpath", "-o", str(executable), "."], cwd=base.PROJECT / "renderers/authelia",
                       env={**os.environ, "GOTOOLCHAIN": "local"}, capture_output=True, check=True)
        rows, attempts = [], []
        for project in contract["projects"]:
            for selector in project["selectors"]:
                identifier = f"official-extension-{len(attempts)+1:03}"
                attempt = {"id": identifier, "project": project["project"], "selector": selector}
                try:
                    payload, credential = request(project, selector)
                    command = [str(executable)] if project["project"] == "authelia/authelia" else [str(DJANGO_PYTHON), str(base.PROJECT / "renderers/authentik.py")]
                    rendered = base.json_command(command, payload)
                    def normalize(message):
                        response = base.json_command([contract["normalizer"]["path"]], message)
                        if set(response) != {"text"} or not isinstance(response["text"], str):
                            raise ValueError("Invalid normalizer protocol")
                        return response["text"]
                    rows.append(base.annotated_row(identifier, project["project"], rendered, credential, "auth", normalize))
                    attempt["status"] = "admitted"
                except (ValueError, OSError, subprocess.SubprocessError) as error:
                    attempt.update(status="unsupported_or_failed", error_type=type(error).__name__, detail=str(error))
                attempts.append(attempt)
                (output / "attempts.json").write_text(json.dumps(attempts, indent=2) + "\n")
        if len(attempts) != contract["attempts"]:
            raise ValueError("Attempt denominator mismatch")
        # This private lexical audit has no model or public per-example output.
        parent = Path(contract["parent"]["directory"])
        parent_rows = [json.loads(line) for line in (parent / "sealed.jsonl").read_text().splitlines()]
        for row in parent_rows:
            row["family"] = row["family"].removeprefix("official_provider_lineage:")
        groups, lineage = base.lineage_groups(parent_rows + rows)
        base.write_json(output / "lineages.json", {row["id"]: groups[row["family"]] for row in parent_rows + rows})
        for row in rows:
            row["family"] = "official_provider_lineage:" + groups[row["family"]]
        with (output / "sealed.jsonl").open("x") as stream:
            for row in rows:
                stream.write(json.dumps(row, ensure_ascii=False) + "\n")
        check(contract)
        metadata = {"schema": contract["schema"], "contract_sha256": base.digest(path), "attempted": len(attempts), "admitted": len(rows),
                    "unsupported_or_failed": len(attempts)-len(rows), "campaign_attempted": contract["parent"]["attempted"]+len(attempts),
                    "campaign_admitted": len(parent_rows)+len(rows), "projects_in_campaign": len(groups),
                    "project_counts": {p["project"]: dict(Counter(a["status"] for a in attempts if a["project"] == p["project"])) for p in contract["projects"]},
                    "source_and_parent_unchanged": True, "lineage": lineage, "versions": contract["versions"],
                    "artifact_hashes": {name: base.digest(output/name) for name in ("sealed.jsonl", "attempts.json", "lineages.json", "contract.json", "authelia-render")},
                    "output_directory": str(output.relative_to(base.PROJECT)), "seal": contract["policy"]["seal"], "scope": contract["policy"]["limits"]}
        base.write_json(output / "metadata.json", metadata)
        return metadata
    finally:
        os.umask(previous)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("freeze", "collect"))
    parser.add_argument("--contract", type=Path, required=True)
    parser.add_argument("--parent", type=Path)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    if (args.mode == "freeze" and args.parent is None) or (args.mode == "collect" and args.output is None):
        parser.error("freeze requires --parent; collect requires --output")
    print(json.dumps(freeze(args.contract, args.parent) if args.mode == "freeze" else collect(args.contract, args.output), indent=2))


if __name__ == "__main__":
    main()
