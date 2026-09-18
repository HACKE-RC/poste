"""Collector checks use invented fixtures only, never the sealed providers."""
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from otp_specialist import provider_template_collector as collector


class CollectorTests(unittest.TestCase):
    def test_unicode_offsets_and_all_source_occurrences(self):
        rendered = {"subject": "🌿 Check", "body": "Use A7B9. Again A7B9.", "html": ""}
        row = collector.annotated_row("a", "provider", rendered, "A7B9", "auth", lambda m: m["subject"] + "\n" + m["body"])
        self.assertEqual(len(row["spans"]), 2)
        self.assertEqual(row["spans"][0]["start"], 12)
        for span in row["spans"]:
            self.assertEqual(row["text"][span["start"]:span["end"]], "A7B9")

    def test_normalization_loss_and_placeholder_never_relabel_as_negative(self):
        rendered = {"subject": "Check", "body": "A7B9", "html": ""}
        with self.assertRaisesRegex(ValueError, "normalization_loss"):
            collector.annotated_row("a", "provider", rendered, "A7B9", "auth", lambda _: "Check")
        with self.assertRaisesRegex(ValueError, "placeholder"):
            collector.annotated_row("a", "provider", {**rendered, "body": "${ticket}"}, None, "auth", lambda _: "Check")
        with self.assertRaisesRegex(ValueError, "larger source token"):
            collector.annotated_row("a", "provider", rendered, "A7B9", "auth", lambda _: "XA7B9")

    def test_lexically_copied_providers_share_lineage(self):
        def row(family, text):
            return {"family": family, "text": text, "spans": []}
        groups, metadata = collector.lineage_groups([
            row("a", "Please enter this source token in the open application now"),
            row("b", "Please enter this source token in the open application now"),
            row("c", "Independent short notice"),
        ])
        self.assertEqual(groups["a"], groups["b"])
        self.assertNotEqual(groups["a"], groups["c"])
        self.assertEqual(metadata["groups_after_lexical_audit"], 2)
        self.assertFalse(metadata["independence_proven"])

    def test_contract_runtime_mutation_fails_before_render(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "source.py"
            source.write_text("original")
            contract = {"runtime_files": {"source.py": collector.digest(source)}}
            source.write_text("changed")
            with patch.object(collector, "PROJECT", root), self.assertRaisesRegex(ValueError, "changed after freeze"):
                collector.check_contract(contract)

    def test_json_protocol_rejects_multiple_responses_and_error(self):
        from types import SimpleNamespace
        for stdout in ('{}\n{}\n', '{"error":"failure"}\n', '[]\n'):
            with patch.object(collector.subprocess, "run", return_value=SimpleNamespace(returncode=0, stdout=stdout)):
                with self.assertRaises(ValueError):
                    collector.json_command(["unused"], {})

    def test_failed_attempt_retained_and_public_metadata_has_no_content(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            path = root / "contract.json"
            contract = {"schema": "test", "attempts": 2, "projects": [{"project": "fixture", "engine": "fake", "selectors": ["one", "two"]}],
                        "normalizer": {"path": "normalizer"}, "versions": {}, "policy": {"limits": "synthetic test"}}
            path.write_text(json.dumps(contract))
            def build(command, **kwargs):
                Path(command[command.index("-o") + 1]).write_bytes(b"fake-binary")
            def request(project, selector):
                return {"name": selector}, "B4D8", "auth"
            def run(command, value):
                if command == ["normalizer"]:
                    return {"text": value["body"]}
                if value["name"] == "two":
                    raise ValueError("private failure detail")
                return {"subject": "", "body": "Use B4D8.", "html": ""}
            output = root / "artifacts/sealed"
            with patch.object(collector, "PROJECT", root), patch.object(collector, "check_contract"), \
                 patch.object(collector.subprocess, "run", side_effect=build), patch.object(collector, "render_request", side_effect=request), \
                 patch.object(collector, "json_command", side_effect=run):
                metadata = collector.collect(path, output)
            self.assertEqual((metadata["attempted"], metadata["admitted"], metadata["unsupported_or_failed"]), (2, 1, 1))
            attempts = json.loads((output / "attempts.json").read_text())
            self.assertEqual(len(attempts), 2)
            self.assertEqual(attempts[1]["status"], "unsupported_or_failed")
            public = json.dumps(metadata)
            for private in ("B4D8", "Use ", "private failure detail", '"spans"'):
                self.assertNotIn(private, public)
            self.assertEqual((output.stat().st_mode & 0o777), 0o700)
            self.assertEqual(((output / "sealed.jsonl").stat().st_mode & 0o777), 0o600)
            self.assertEqual(len((output / "sealed.jsonl").read_text().splitlines()), 1)

    def test_existing_output_and_unignored_paths_are_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            contract = root / "contract.json"
            contract.write_text("{}")
            with patch.object(collector, "PROJECT", root), patch.object(collector, "check_contract"):
                with self.assertRaisesRegex(ValueError, "ignored artifacts"):
                    collector.collect(contract, root / "tracked")
                output = root / "artifacts/existing"
                output.mkdir(parents=True)
                with self.assertRaises(FileExistsError):
                    collector.collect(contract, output)


if __name__ == "__main__":
    unittest.main()
