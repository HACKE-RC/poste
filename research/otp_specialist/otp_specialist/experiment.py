"""Small, explicit artifact and split helpers for reproducible experiments."""

from __future__ import annotations

import hashlib
import json
import subprocess
from pathlib import Path


def read_rows(path: str | Path, allowed_splits: set[str] | None = None) -> list[dict]:
    rows = [json.loads(line) for line in Path(path).read_text().splitlines() if line.strip()]
    if allowed_splits is not None:
        unexpected = {row.get("split") for row in rows} - allowed_splits
        if unexpected:
            raise ValueError(f"Disallowed splits in {path}: {unexpected}")
    return rows


def write_json(path: str | Path, value) -> None:
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(value, indent=2, ensure_ascii=False, allow_nan=False) + "\n")
    temporary.replace(path)


def write_rows(path: str | Path, rows: list[dict]) -> None:
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("".join(json.dumps(row, ensure_ascii=False, allow_nan=False) + "\n" for row in rows))


def sha256(path: str | Path) -> str:
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def code_state() -> dict:
    def git(*args):
        return subprocess.check_output(["git", *args], text=True).strip()
    try:
        return {"commit": git("rev-parse", "HEAD"), "dirty": bool(git("status", "--porcelain"))}
    except (OSError, subprocess.CalledProcessError):
        return {"commit": None, "dirty": None}


def source_hashes() -> dict[str, str]:
    return {path.name: sha256(path) for path in sorted(Path(__file__).parent.glob("*.py"))}
