"""Synthetic integrity tests; no official sealed collection is opened."""
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from otp_specialist import provider_template_expansion as expansion


class ExpansionTests(unittest.TestCase):
    def test_parent_mutation_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "normalizer").write_bytes(b"runtime")
            (root / "metadata.json").write_text("old")
            contract = {"runtime_files": {}, "versions": {}, "normalizer": {"path": str(root / "normalizer"), "sha256": expansion.base.digest(root / "normalizer")},
                        "parent": {"directory": str(root), "metadata_sha256": "wrong"}}
            with patch.object(expansion, "versions", return_value={}):
                with self.assertRaisesRegex(ValueError, "Sealed parent changed"):
                    expansion.check(contract)

    def test_cross_collection_lineage_and_failure_denominator_without_parent_rewrite(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            parent = root / "parent"; parent.mkdir()
            old = {"id":"old", "family":"official_provider_lineage:existing", "text":"Source phrase from the original fixture", "spans":[]}
            source = parent / "sealed.jsonl"; source.write_text(json.dumps(old)+"\n")
            before = source.read_bytes()
            contract = {"schema":"test", "attempts":2, "normalizer":{"path":"normalizer"}, "versions":{},
                        "parent":{"directory":str(parent),"attempted":3,"admitted":1},
                        "projects":[{"project":"authelia/authelia","selectors":["first","failed"]}],
                        "policy":{"seal":"metadata only", "limits":"test"}}
            path = root / "contract.json"; path.write_text(json.dumps(contract))
            def build(command, **kwargs):
                Path(command[command.index("-o")+1]).write_bytes(b"test-binary")
            def native(command, request):
                if command == ["normalizer"]:
                    return {"text":request["body"]}
                if request["name"] == "failed":
                    raise ValueError("private diagnostic")
                return {"subject":"", "body":old["text"], "html":""}
            output = root / "artifacts/new"
            with patch.object(expansion.base,"PROJECT",root), patch.object(expansion,"check"), \
                 patch.object(expansion.subprocess,"run",side_effect=build), patch.object(expansion.base,"json_command",side_effect=native), \
                 patch.object(expansion,"request",side_effect=lambda project,name: ({"name":name},None)):
                metadata = expansion.collect(path,output)
            self.assertEqual(source.read_bytes(),before)
            self.assertEqual(metadata["campaign_attempted"],5)
            self.assertEqual(metadata["campaign_admitted"],2)
            self.assertEqual(metadata["unsupported_or_failed"],1)
            self.assertEqual(metadata["lineage"]["groups_after_lexical_audit"],1)
            self.assertNotIn("Source phrase",json.dumps(metadata))
            self.assertNotIn("private diagnostic",json.dumps(metadata))
            mapping = json.loads((output/"lineages.json").read_text())
            self.assertEqual(mapping["old"], mapping["official-extension-001"])
            self.assertEqual((output/"sealed.jsonl").stat().st_mode & 0o777,0o600)


if __name__ == "__main__":
    unittest.main()
