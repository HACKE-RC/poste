"""Dynamic export, source-safe masks, cached classification, and runtime parity."""

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

import numpy as np
import pytest
import torch

from otp_specialist.export import export_checkpoint
from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.onnx_inference import OnnxOTPModel, predict_batch, predict_rows
from otp_specialist.tokenization import ByteBPETokenizer


@pytest.fixture(scope="module")
def exported(tmp_path_factory):
    root = tmp_path_factory.mktemp("export")
    checkpoint = root / "checkpoint"
    checkpoint.mkdir()
    tokenizer = ByteBPETokenizer.train(["Use 038216 for access.", "A reference is not an active code."] * 3,
                                       vocab_size=320)
    tokenizer.save(checkpoint / "tokenizer.json")
    torch.manual_seed(19)
    torch.set_num_threads(1)
    model = HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=32, hidden=64,
                                      layers=1, heads=4, byte_width=16, dropout=0,
                                      max_positions=1024)).eval()
    torch.save({"model_config": model.config.to_dict(), "model_state": model.state_dict(), "step": 0,
                "tokenizer_sha256": hashlib.sha256((checkpoint / "tokenizer.json").read_bytes()).hexdigest()},
               checkpoint / "best.pt")
    destination = root / "onnx"
    manifest = export_checkpoint(checkpoint, destination, threads=1)
    return model, tokenizer, destination, manifest


def test_export_manifest_and_dynamic_operational_parity(exported):
    _, _, destination, manifest = exported
    assert manifest["complete"]
    assert manifest["synthetic_parity"]["fp32_exact_prediction_match"]
    assert manifest["synthetic_parity"]["candidate_counts_tested"] == [0, 1, 13]
    assert set(manifest["variants"]) == {"fp32", "int8"}
    for graphs in manifest["variants"].values():
        assert set(graphs) == {"encode", "classify"}
        for graph in graphs.values():
            path = destination / graph["file"]
            assert path.stat().st_size == graph["bytes"]
            assert hashlib.sha256(path.read_bytes()).hexdigest() == graph["sha256"]
    assert "GatherElements" in manifest["variants"]["fp32"]["classify"]["operator_counts"]
    # The classification graph contains only the head weights and cached-feature
    # operations; an embedding lookup or attention block would repeat encoding.
    assert "Softmax" not in manifest["variants"]["fp32"]["classify"]["operator_counts"]


def test_padded_unicode_and_unbounded_candidate_count_match_shared_model(exported):
    model, tokenizer, destination, _ = exported
    runtime = OnnxOTPModel(destination)
    texts = ["🙂 Use Å7 Q2.", "", "Longer notice: " * 20]
    inputs = tokenizer.encode_batch(texts)
    features = runtime.encode(inputs)
    starts = np.zeros((3, 37), dtype=np.int64)
    ends = np.ones_like(starts)
    masks = np.zeros_like(starts, dtype=np.bool_)
    for i, source in enumerate(inputs["metadata"]):
        if source.text:
            for j in range(37):
                char = j % len(source.text)
                starts[i, j], ends[i, j] = source.byte_span(char, char + 1)
                masks[i, j] = True
    actual = runtime.classify(features, starts, ends, masks)
    with torch.inference_mode():
        expected_features = model.encode(inputs)
        expected = model.classify(expected_features, torch.from_numpy(starts), torch.from_numpy(ends), torch.from_numpy(masks))
    for name in expected:
        np.testing.assert_allclose(actual[name], expected[name].numpy(), rtol=1e-4, atol=2e-5)
        assert actual[name].shape[1] == 37
        assert not actual[name][1].any()
    for count in (0, 1, 5):
        output = runtime.classify(features, starts[:, :count], ends[:, :count], masks[:, :count])
        assert output["purpose_logits"].shape == (3, count, 7)


def test_padding_invariance_and_exact_empty_adapter(exported):
    _, tokenizer, destination, _ = exported
    runtime = OnnxOTPModel(destination)
    text = "Use 062739."
    single = runtime.encode(tokenizer.encode_batch([text]))
    padded = runtime.encode(tokenizer.encode_batch([text, "Unrelated longer notice. " * 15]))
    np.testing.assert_allclose(single.boundary_logits[0], padded.boundary_logits[0, :len(text.encode())],
                               atol=2e-5, rtol=1e-4)
    result = predict_batch(runtime, tokenizer, [{"id": "empty", "text": ""}])
    assert result[0]["spans"] == [] and result[0]["proposals"] == []


def test_invalid_coordinates_masks_and_cross_runtime_cache_rejected(exported):
    _, tokenizer, destination, _ = exported
    runtime = OnnxOTPModel(destination)
    inputs = tokenizer.encode_batch(["Use 062739.", ""])
    features = runtime.encode(inputs)
    with pytest.raises(ValueError, match="padded byte"):
        runtime.classify(features, np.array([[0], [0]]), np.array([[1], [1]]))
    # Padding candidates may contain invalid coordinates because the mask makes
    # them inert before any gather; their output is exactly zero.
    output = runtime.classify(features, np.array([[-99], [999]]), np.array([[999], [-99]]),
                              np.zeros((2, 1), dtype=np.bool_))
    assert not output["purpose_logits"].any()
    with pytest.raises(ValueError, match="different runtime"):
        OnnxOTPModel(destination, "int8").classify(features, np.zeros((2, 0), dtype=np.int64), np.zeros((2, 0), dtype=np.int64))
    bad = dict(inputs)
    bad["byte_to_token"] = inputs["byte_to_token"].clone()
    bad["byte_to_token"][0, 0] = inputs["input_ids"].shape[1]
    with pytest.raises(ValueError, match="outside padded token"):
        runtime.encode(bad)
    bad = dict(inputs)
    bad["byte_mask"] = inputs["byte_mask"].clone()
    bad["byte_mask"][0, 0] = False
    with pytest.raises(ValueError, match="prefix"):
        runtime.encode(bad)


def test_manifest_gate_and_graph_hash_check(exported, tmp_path):
    _, _, source, manifest = exported
    copied = tmp_path / "copy"
    shutil.copytree(source, copied)
    manifest_path = copied / "manifest.json"
    changed = json.loads(manifest_path.read_text())
    changed["complete"] = False
    manifest_path.write_text(json.dumps(changed))
    with pytest.raises(ValueError, match="incomplete"):
        OnnxOTPModel(copied)
    manifest_path.write_text(json.dumps(manifest))
    path = copied / manifest["variants"]["fp32"]["encode"]["file"]
    path.write_bytes(path.read_bytes() + b"changed")
    with pytest.raises(ValueError, match="hash mismatch"):
        OnnxOTPModel(copied)


def test_core_runtime_import_does_not_import_torch():
    root = Path(__file__).resolve().parents[1]
    env = dict(os.environ)
    env["PYTHONPATH"] = str(root)
    subprocess.run([sys.executable, "-c", "import sys; import otp_specialist.onnx_inference; assert 'torch' not in sys.modules"],
                   env=env, cwd=root, check=True, capture_output=True, text=True)


def test_full_text_window_adapter_does_not_import_torch(exported):
    _, _, destination, _ = exported
    source = """
import sys
from otp_specialist.onnx_inference import OnnxOTPModel, predict_rows
from otp_specialist.tokenization import ByteBPETokenizer
from pathlib import Path
root = Path(sys.argv[1])
model = OnnxOTPModel(root, 'int8', threads=2, classifier_threads=1,
                     execution_mode='parallel', interop_threads=2)
tokenizer = ByteBPETokenizer.load(root / 'tokenizer.json')
result = predict_rows(model, tokenizer, [{'id':'text', 'text':'🙂 Use 038216. ' * 6}],
                      max_tokens=24, overlap_tokens=6)
assert result[0]['window_count'] > 1 and not result[0].get('error')
assert 'torch' not in sys.modules
"""
    subprocess.run([sys.executable, "-c", source, str(destination)], check=True,
                   capture_output=True, text=True)


def test_windowed_runtime_matches_torch_global_merge(exported):
    from otp_specialist.inference import predict_rows as torch_predict_rows

    model, tokenizer, destination, _ = exported
    runtime = OnnxOTPModel(destination)
    text = "🙂 Use 038216 for access. " * 12 + " The final value is Å7Q2."
    rows = [{"id": "long", "text": text}, {"id": "empty", "text": ""}]
    actual = predict_rows(runtime, tokenizer, rows, batch_size=3, max_tokens=24, overlap_tokens=6)
    expected = torch_predict_rows(model, tokenizer, rows, "cpu", batch_size=3, max_tokens=24, overlap_tokens=6)
    assert actual[0]["window_count"] > 1
    for a, b in zip(actual, expected, strict=True):
        assert a["window_count"] == b["window_count"]
        for name in ("spans", "unresolved"):
            assert [(s["start"], s["end"], s["text"]) for s in a[name]] == [(s["start"], s["end"], s["text"]) for s in b[name]]
            assert all(rows[actual.index(a)]["text"][s["start"]:s["end"]] == s["text"] for s in a[name])
