from copy import deepcopy
import json

import pytest

from otp_specialist.calibrate import assert_frozen, operating_point
from otp_specialist.experiment import sha256


@pytest.mark.parametrize("key,value", [("variant", "fp32"), ("batch_size", 4),
                                      ("threads", 2), ("decoder_backend", "native"),
                                      ("runtime_source_hashes", {"decode.py": "changed"})])
def test_calibration_cannot_be_reused_for_a_changed_operating_point(key, value):
    saved = {"variant": "int8", "batch_size": 1, "threads": 1,
             "decoder_backend": "python", "runtime_source_hashes": {"decode.py": "old"}}
    actual = deepcopy(saved)
    assert_frozen(saved, actual)
    actual[key] = value
    with pytest.raises(ValueError, match="changed after calibration"):
        assert_frozen(saved, actual)


def test_export_graph_and_tokenizer_integrity_are_checked_before_holdout(tmp_path):
    (tmp_path / "tokenizer.json").write_text("synthetic tokenizer bytes")
    (tmp_path / "encode.onnx").write_bytes(b"synthetic graph bytes")
    manifest = {"tokenizer_file": "tokenizer.json", "tokenizer_sha256": sha256(tmp_path / "tokenizer.json"),
                "variants": {"int8": {"encode": {"file": "encode.onnx", "sha256": sha256(tmp_path / "encode.onnx")}}}}
    (tmp_path / "manifest.json").write_text(json.dumps(manifest))
    before = operating_point(tmp_path, "int8", 1)
    assert before["batch_size"] == 1 and before["max_tokens"] == 512
    with pytest.raises(ValueError, match="changed after calibration"):
        assert_frozen(before, operating_point(tmp_path, "int8", 2))
    (tmp_path / "encode.onnx").write_bytes(b"different graph")
    with pytest.raises(ValueError, match="graph changed"):
        operating_point(tmp_path, "int8", 1)
    (tmp_path / "tokenizer.json").write_text("different tokenizer")
    with pytest.raises(ValueError, match="tokenizer changed"):
        operating_point(tmp_path, "int8", 1)
