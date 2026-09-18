"""Source/normalization integrity for the three public synthetic previews."""

import hashlib
import json
from pathlib import Path
import shutil
import subprocess

import pytest

from otp_specialist.public_react_email_data import CODES, NETWORK_GUARD, adapt_rendered
from otp_specialist.schema import validate_row


def items():
    return [{"template": name, "code": code, "html": f"<p>Verify: {code}</p>"} for name, code in CODES.items()]


def test_adapter_requires_every_template_once_and_preserves_exact_code():
    rows = adapt_rendered(items(), lambda subject, body, html: "🙂" + html)
    for row in rows:
        validate_row(row)
        span = row["spans"][0]
        assert row["text"][span["start"]:span["end"]] == span["text"]
    assert {row["spans"][0]["text"] for row in rows} == set(CODES.values())
    duplicate = [items()[0], items()[0], items()[2]]
    with pytest.raises(ValueError, match="each of the three"):
        adapt_rendered(duplicate, lambda s, b, h: h)


@pytest.mark.parametrize("change", ["prop", "lost", "duplicated"])
def test_changed_or_nonrecoverable_values_are_never_silently_relabelled(change):
    source = items()
    normalize = lambda s, b, h: h
    if change == "prop":
        source[0]["code"] = "999999"
    elif change == "lost":
        normalize = lambda s, b, h: "code removed"
    else:
        normalize = lambda s, b, h: h + h
    with pytest.raises(ValueError):
        adapt_rendered(source, normalize)


def test_network_guard_denies_fetch_and_socket_apis(tmp_path):
    if not shutil.which("node"):
        pytest.skip("Node is only needed for optional public-template rendering")
    guard = tmp_path / "guard.cjs"
    guard.write_text(NETWORK_GUARD)
    script = """const calls = [() => fetch('https://example.invalid'),
      () => require('http').request('http://example.invalid'),
      () => require('https').get('https://example.invalid'),
      () => require('net').connect(443, 'example.invalid'),
      () => require('tls').connect(443, 'example.invalid'),
      () => require('dgram').createSocket('udp4')];
      let blocked = 0;
      for (const call of calls) {try {call();} catch (error) {
        if (error.message !== 'renderer_network_disabled') throw error;
        blocked++;}}
      if (blocked !== calls.length) throw new Error('network guard incomplete');
      console.log(blocked);"""
    result = subprocess.run(["node", "--require", str(guard), "-e", script], capture_output=True, text=True, check=True, timeout=10)
    assert result.stdout.strip() == "6"


def test_frozen_real_renderer_artifact_matches_manifest():
    root = Path(__file__).resolve().parents[1]
    path = root / "artifacts/public-data/react-email/test.jsonl"
    if not path.exists():
        pytest.skip("rendered public sources intentionally remain outside Git")
    manifest = json.loads((root / "evidence/public-react-email-manifest.json").read_text())
    assert hashlib.sha256(path.read_bytes()).hexdigest() == manifest["gold_sha256"]
    rows = [json.loads(line) for line in path.read_text().splitlines()]
    assert len(rows) == 3
    for row, review in zip(rows, manifest["reviewed_rows"], strict=True):
        validate_row(row)
        assert row["id"] == review["id"]
        assert hashlib.sha256(row["text"].encode()).hexdigest() == review["input_sha256"]
        assert hashlib.sha256(row["html"].encode()).hexdigest() == review["html_sha256"]
        assert row["spans"][0]["text"] == review["code"]
