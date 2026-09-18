"""Generate versioned synthetic JSONL through an explicitly supplied normalizer.

No Python HTML renderer is used as a substitute for Poste's real normalization.
"""

from __future__ import annotations

import argparse
from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import selectors
import shlex
import shutil
import subprocess
import tempfile
import time
from typing import Any, Callable

from .scenes import FAMILIES, GENERATOR_VERSION, LEGACY_FAMILIES, NATURAL_FAMILIES, MessageView, VARIANTS, iter_views
from .schema import DatasetAudit, PURPOSES, Row, SCHEMA_VERSION, SPLITS, STATUSES, ValidationError, eligible, semantic_tags, validate_row

Normalizer = Callable[[str, str, str], str]


class CommandNormalizer:
    """One persistent JSONL process; no shell and a bounded response deadline."""

    def __init__(self, command: str | list[str], timeout: float = 30.0) -> None:
        self.command = shlex.split(command) if isinstance(command, str) else list(command)
        if not self.command:
            raise ValueError("normalizer command is empty")
        self.timeout = timeout
        self._stderr = tempfile.TemporaryFile(mode="w+t", encoding="utf-8")
        try:
            self.process = subprocess.Popen(self.command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self._stderr)
        except BaseException:
            self._stderr.close()
            raise
        self._selector = selectors.DefaultSelector()
        self._selector.register(self.process.stdout, selectors.EVENT_READ)
        self._buffer = b""

    def __enter__(self) -> "CommandNormalizer":
        return self

    def __exit__(self, *_: object) -> None:
        self.close()

    def _error(self, message: str) -> RuntimeError:
        self._stderr.flush()
        self._stderr.seek(0)
        detail = self._stderr.read()[-2000:]
        return RuntimeError(message + (": " + detail.strip() if detail else ""))

    def __call__(self, subject: str, body: str, html: str) -> str:
        payload = json.dumps(dict(subject=subject, body=body, html=html), ensure_ascii=False).encode() + b"\n"
        try:
            assert self.process.stdin is not None
            self.process.stdin.write(payload)
            self.process.stdin.flush()
        except BrokenPipeError as error:
            raise self._error("normalizer closed its input") from error
        deadline = time.monotonic() + self.timeout
        while b"\n" not in self._buffer:
            remaining = deadline - time.monotonic()
            if remaining <= 0 or not self._selector.select(remaining):
                raise self._error("normalizer response timed out")
            assert self.process.stdout is not None
            chunk = os.read(self.process.stdout.fileno(), 65536)
            if not chunk:
                raise self._error("normalizer ended before returning a JSONL response")
            self._buffer += chunk
            if len(self._buffer) > 4 * 1024 * 1024:
                raise self._error("normalizer response exceeds four MiB")
        line, self._buffer = self._buffer.split(b"\n", 1)
        try:
            response = json.loads(line)
        except (ValueError, UnicodeDecodeError) as error:
            raise self._error("normalizer returned invalid JSON") from error
        if not isinstance(response, dict) or set(response) != {"text"} or not isinstance(response["text"], str):
            raise self._error("normalizer response must be exactly {text: string}")
        return response["text"]

    def metadata(self) -> dict[str, Any]:
        executable = shutil.which(self.command[0])
        return {
            "kind": "external_jsonl_command",
            "command": self.command,
            "executable_sha256": hashlib.sha256(Path(executable).read_bytes()).hexdigest() if executable else None,
            "equivalence_claim": "supplied command; inspect its source and digest before claiming production parity",
        }

    def close(self) -> None:
        if self._stderr.closed:
            return
        if self.process.stdin is not None:
            try:
                self.process.stdin.close()
            except BrokenPipeError:
                pass
        try:
            self.process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait()
        self._selector.close()
        if self.process.stdout is not None:
            self.process.stdout.close()
        self._stderr.close()


def normalize_view(view: MessageView, normalize: Normalizer) -> Row:
    text = normalize(view.subject, view.body, view.html)
    if not isinstance(text, str):
        raise ValidationError("normalizer callback must return text as a string")
    for value in view.excluded_values:
        if value in text:
            raise ValidationError(f"{view.id}: excluded hidden/quoted/link value survived normalization")
    spans = []
    for slot in view.slots:
        # The annotated renderer declares multiplicity before normalization.
        # Repeated values carry the same semantics at every planned occurrence;
        # mixed-role reuse of one value is not synthesized by this generator.
        positions, cursor = [], 0
        while (start := text.find(slot.value, cursor)) >= 0:
            positions.append(start)
            cursor = start + len(slot.value)
        if len(positions) != slot.occurrences:
            raise ValidationError(f"{view.id}: normalized slot {slot.key} must occur exactly {slot.occurrences} time(s), found {len(positions)}")
        for start in positions:
            spans.append(dict(start=start, end=start + len(slot.value), text=slot.value, purpose=slot.purpose, status=slot.status, eligible=eligible(slot.purpose, slot.status)))
    spans.sort(key=lambda span: span["start"])
    row: Row = dict(id=view.id, scene_id=view.scene_id, family=view.family, split=view.split, variant=view.variant, subject=view.subject, body=view.body, html=view.html, text=text, spans=spans, tags=list(view.tags) + semantic_tags(spans))
    validate_row(row)
    return row


def default_counts(train_scenes: int) -> dict[str, int]:
    if type(train_scenes) is not int or train_scenes < 0:
        raise ValueError("train_scenes must be a nonnegative integer")
    heldout = max(8, min(2000, train_scenes // 10))
    return {split: train_scenes if split == "train" else heldout for split in SPLITS}


def generate_dataset(
    output: str | Path,
    *,
    normalize: Normalizer,
    train_scenes: int = 20_000,
    seed: int = 17,
    split_scene_counts: dict[str, int] | None = None,
    normalizer_metadata: dict[str, Any] | None = None,
) -> dict[str, Any]:
    """Atomically create a new dataset directory; never overwrite an old run."""
    output = Path(output)
    if output.exists():
        raise FileExistsError(f"output already exists: {output}")
    counts = default_counts(train_scenes)
    if split_scene_counts is not None:
        if set(split_scene_counts) - set(SPLITS):
            raise ValueError("split_scene_counts contains an unknown split")
        counts.update(split_scene_counts)
    if any(type(count) is not int or count < 0 for count in counts.values()):
        raise ValueError("all split scene counts must be nonnegative integers")
    output.parent.mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix=".otp-dataset-", dir=output.parent))
    try:
        audit = DatasetAudit()
        hashes = {split: hashlib.sha256() for split in SPLITS}
        with ExitStack() as stack:
            files = {split: stack.enter_context((staging / f"{split}.jsonl").open("wb")) for split in SPLITS}
            for view in iter_views(counts, seed):
                row = normalize_view(view, normalize)
                audit.add(row)
                encoded = (json.dumps(row, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n").encode()
                files[row["split"]].write(encoded)
                hashes[row["split"]].update(encoded)
        manifest = {
            "schema_version": SCHEMA_VERSION,
            "generator_version": GENERATOR_VERSION,
            "seed": seed,
            "requested_source_scenes": counts,
            "variants": list(VARIANTS),
            "purpose_labels": list(PURPOSES),
            "status_labels": list(STATUSES),
            "offset_contract": "Unicode characters; end exclusive; exact normalized source substring",
            "boundary_annotation": "all generated annotated slots, including ineligible distractors; not only eligible OTPs",
            "eligibility_rule": "purpose in {auth,reset,transaction} and status == current",
            "status_current_definition": "textually current or temporally unmarked; unresolved intent alone does not imply unresolved time",
            "slice_tags": "semantic_tags:v2 are recomputed from final normalized span labels; scene_mode:* preserves the original scene mode",
            "normalizer": normalizer_metadata or {"kind": "callback", "name": getattr(normalize, "__qualname__", type(normalize).__name__), "equivalence_claim": "none"},
            "families": [{"id": family.id, "split": family.split} for family in FAMILIES],
            "family_provenance": {"legacy_phrasing_families": len(LEGACY_FAMILIES), "new_natural_train_only_families": len(NATURAL_FAMILIES), "new_family_splits": ["train"], "ordinary_negative_banks": "eight templates per split, shared only within each split"},
            "sources": {name: hashlib.sha256(Path(__file__).with_name(name).read_bytes()).hexdigest() for name in ("schema.py", "scenes.py", "data.py")},
            "files": {split: {"path": f"{split}.jsonl", "sha256": hashes[split].hexdigest()} for split in SPLITS},
            "audit": audit.summary(),
            "limitations": [
                "Synthetic controlled diagnostic; no real email or independent language-generalization claim.",
                f"All {len(FAMILIES)} manually authored families share an author and generator; legacy families additionally share role/action vocabulary.",
                "The new natural email families are synthetic authoring, not real or independently collected email.",
                "Ordinary negative templates are correlated within split-specific banks; count their source patterns, not only parent family IDs.",
                "Repeated same-value occurrences are annotated individually and have identical semantics; mixed-role reuse of one exact value is not generated.",
                "Views and values within a scene/family are correlated; row count is not independent sample count.",
                "Certification/test filenames preserve workflow separation; they do not certify real deployment risk.",
                "No semantic near-duplicate or external-pretraining-contamination audit has been performed.",
                "English context with Unicode code formats is not a multilingual understanding benchmark.",
            ],
        }
        (staging / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
        staging.rename(output)
        return manifest
    except BaseException:
        shutil.rmtree(staging, ignore_errors=True)
        raise


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--train-scenes", type=int, default=20_000)
    parser.add_argument("--seed", type=int, default=17)
    parser.add_argument("--normalizer", required=True, help="persistent JSONL executable command; parsed without a shell")
    parser.add_argument("--smoke", action="store_true", help="two scenes per family in every split")
    for split in SPLITS[1:]:
        parser.add_argument(f"--{split}-scenes", type=int)
    args = parser.parse_args()
    counts = {split: getattr(args, f"{split}_scenes") for split in SPLITS[1:] if getattr(args, f"{split}_scenes") is not None}
    train_scenes = args.train_scenes
    if args.smoke:
        train_scenes = 2 * sum(family.split == "train" for family in FAMILIES)
        counts = {split: 16 for split in SPLITS[1:]} | counts
    with CommandNormalizer(args.normalizer) as normalize:
        manifest = generate_dataset(args.output, normalize=normalize, train_scenes=train_scenes, seed=args.seed, split_scene_counts=counts, normalizer_metadata=normalize.metadata())
    print(json.dumps({"output": str(args.output), "schema_version": SCHEMA_VERSION, "audit": manifest["audit"]}, indent=2))


if __name__ == "__main__":
    main()
