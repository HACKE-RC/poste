"""Render three unchanged public email templates and freeze exact-source gold.

These are synthetic preview messages, not real received mail. Source files,
dependencies and outputs stay in the supplied ignored artifact directory.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import urllib.request

from .data import CommandNormalizer
from .schema import semantic_tags, validate_row

REVISION = "629a72cdf96901463685d1aea9af21763c55c6f2"
RAW_BASE = f"https://raw.githubusercontent.com/resend/react-email/{REVISION}/"
SOURCE_FILES = {
    "apps/demo/emails/Community/magic-links/aws-verify-email.tsx": "34f1a81c3c9ca781c6a5399f205562fa08f21191cac408a1787f33525646ed28",
    "apps/demo/emails/Community/magic-links/linear-login-code.tsx": "ac38ef069c03655ba7cde97f0021ef2f4bd1754b7ec6955454f28199ac45bd4e",
    "apps/demo/emails/Community/magic-links/plaid-verify-identity.tsx": "25d1b6b23e28530dead6354430c37846a198b2bb9ab2a6399694fa65a0c206df",
    "apps/demo/emails/tailwind.config.ts": "cc03f4947f9d4cacce7ecf7d928bea9e3a3260b4ae245536650f4950c4be8d2b",
    "apps/demo/license.md": "824a5acd4cf751b349d2f37513b94c682bceddbf6ead1d0225ff0aaa9b7eb2e4",
}
CODES = {"aws-verify-email": "596853", "linear-login-code": "tt226-5398x", "plaid-verify-identity": "144833"}
PACKAGE = {"name": "poste-public-email-render-audit", "private": True, "type": "module",
           "dependencies": {"react-email": "6.9.5", "@react-email/render": "2.1.0",
                            "react": "19.3.0", "react-dom": "19.3.0", "tsx": "4.23.13"}}
LOCK = Path(__file__).resolve().parents[1] / "evidence/public-react-email-package-lock.json"

RENDERER = """import React from 'react';
import { render } from '@react-email/render';
import AWS from './apps/demo/emails/Community/magic-links/aws-verify-email';
import Linear from './apps/demo/emails/Community/magic-links/linear-login-code';
import Plaid from './apps/demo/emails/Community/magic-links/plaid-verify-identity';
const templates = [['aws-verify-email', AWS, 'verificationCode'],
  ['linear-login-code', Linear, 'validationCode'], ['plaid-verify-identity', Plaid, 'validationCode']];
for (const [template, Component, field] of templates) {
  const props = Component.PreviewProps;
  const html = await render(React.createElement(Component, props));
  process.stdout.write(JSON.stringify({template, code: props[field], html}) + '\\n');
}
"""
NETWORK_GUARD = """const deny = () => { throw new Error('renderer_network_disabled'); };
globalThis.fetch = deny;
for (const name of ['http', 'https']) {
  const mod = require(name); mod.request = deny; mod.get = deny;
}
require('net').Socket.prototype.connect = deny;
require('tls').connect = deny;
require('dgram').createSocket = deny;
"""


def digest(raw: bytes) -> str:
    return hashlib.sha256(raw).hexdigest()


def preserve(path: Path, raw: bytes) -> None:
    if path.exists() and path.read_bytes() != raw:
        raise ValueError(f"refusing to overwrite changed artifact: {path.name}")
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(raw)


def adapt_rendered(items, normalize):
    """Labels are declared from audited preview props, before any predictions."""
    if len(items) != len(CODES) or {item.get("template") for item in items} != set(CODES):
        raise ValueError("renderer must return each of the three pinned templates exactly once")
    rows = []
    for item in items:
        name = item["template"]
        code = CODES[name]
        if item.get("code") != code or not isinstance(item.get("html"), str):
            raise ValueError("rendered preview props differ from the reviewed source")
        text = normalize("", "", item["html"])
        matches = list(re.finditer(re.escape(code), text))
        if len(matches) != 1:
            raise ValueError("exact reviewed code must survive normalization once")
        start, end = matches[0].span()
        spans = [{"start": start, "end": end, "text": code,
                  "purpose": "auth", "status": "current", "eligible": True}]
        row = {"id": f"public-react-email-{name}", "scene_id": f"public-react-email-{name}",
               "family": f"public_react_email_{name}", "split": "test", "variant": "upstream_preview",
               "subject": "", "body": "", "html": item["html"], "text": text, "spans": spans,
               "tags": ["public_data", "language:en", "dataset:resend/react-email", "source:synthetic_preview",
                        "input:production_normalized_html", "annotation:reviewed_source_preview_props", *semantic_tags(spans)]}
        validate_row(row)
        rows.append(row)
    return sorted(rows, key=lambda row: row["id"])


def prepare(directory: Path, normalizer: str, *, install: bool = False):
    directory = directory.resolve()
    directory.mkdir(parents=True, exist_ok=True)
    for relative, expected in SOURCE_FILES.items():
        path = directory / relative
        raw = path.read_bytes() if path.exists() else urllib.request.urlopen(RAW_BASE + relative, timeout=30).read()
        if digest(raw) != expected:
            raise ValueError("public template source checksum changed")
        preserve(path, raw)
    preserve(directory / "package.json", (json.dumps(PACKAGE, indent=2) + "\n").encode())
    preserve(directory / "package-lock.json", LOCK.read_bytes())
    config = {"compilerOptions": {"jsx": "react-jsx", "module": "ESNext", "moduleResolution": "Bundler", "target": "ES2022"}}
    preserve(directory / "tsconfig.json", (json.dumps(config) + "\n").encode())
    preserve(directory / "render.tsx", RENDERER.encode())
    preserve(directory / "network-guard.cjs", NETWORK_GUARD.encode())
    if install:
        subprocess.run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], cwd=directory, check=True)
    environment = dict(os.environ)
    environment.pop("VERCEL_URL", None)
    environment["NODE_OPTIONS"] = "--require " + str(directory / "network-guard.cjs")
    process = subprocess.run(["node", "--import", "tsx", "render.tsx"], cwd=directory, env=environment,
                             check=True, capture_output=True, text=True, timeout=60)
    items = [json.loads(line) for line in process.stdout.splitlines() if line.strip()]
    preserve(directory / "rendered.jsonl", process.stdout.encode())
    with CommandNormalizer(normalizer) as normalize:
        rows = adapt_rendered(items, normalize)
        normalizer_metadata = normalize.metadata()
    encoded = b"".join((json.dumps(row, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n").encode() for row in rows)
    preserve(directory / "test.jsonl", encoded)
    executable = shutil.which("node")
    manifest = {"format": "poste.public-react-email.v1", "checked_at": "2026-09-19",
                "repository": "https://github.com/resend/react-email", "revision": REVISION,
                "source_files_sha256": SOURCE_FILES, "license": "MIT", "license_path": "apps/demo/license.md",
                "package_lock_sha256": digest(LOCK.read_bytes()), "package": PACKAGE,
                "node_version": subprocess.check_output(["node", "--version"], text=True).strip(),
                "node_executable_sha256": digest(Path(executable).read_bytes()) if executable else None,
                "normalizer": normalizer_metadata, "adapter_sha256": digest(Path(__file__).read_bytes()),
                "rendered_jsonl_sha256": digest(process.stdout.encode()), "gold_sha256": digest(encoded),
                "rows": len(rows), "eligible_rows": len(rows), "template_families": len(rows),
                "annotation": "Source props and authentication wording reviewed before predictions; current means textually current/unmarked, not a live valid code. One agent, no human adjudication.",
                "network": "Render process blocks fetch/http/https/net/tls/dgram; no images fetched, links followed or mail sent. Source/dependency retrieval precedes render.",
                "limitations": "Three synthetic upstream preview examples, positive-only, shared public repository and possible pretraining exposure. No real-mail, precision, temporal-risk or population-generalization claim.",
                "render_api_reference": "https://github.com/resend/react-email/blob/canary/packages/render/readme.md",
                "reviewed_rows": [{"id": row["id"], "template": row["family"], "input_sha256": digest(row["text"].encode()),
                                   "html_sha256": digest(row["html"].encode()), "code": row["spans"][0]["text"],
                                   "start": row["spans"][0]["start"], "end": row["spans"][0]["end"]} for row in rows]}
    preserve(directory / "manifest.json", (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode())
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--normalizer", required=True)
    parser.add_argument("--install", action="store_true")
    parser.add_argument("--evidence", type=Path)
    args = parser.parse_args()
    manifest = prepare(args.directory, args.normalizer, install=args.install)
    if args.evidence:
        preserve(args.evidence, (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode())
    print(json.dumps({"rows": manifest["rows"], "gold_sha256": manifest["gold_sha256"]}))


if __name__ == "__main__":
    main()
