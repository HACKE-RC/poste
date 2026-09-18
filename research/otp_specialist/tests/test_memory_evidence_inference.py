from copy import deepcopy
from types import SimpleNamespace

import pytest
import torch

from otp_specialist.evidence_inference import encode_document
from otp_specialist.evidence_train import load_feature_cache
from otp_specialist.experiment import sha256, write_json
from otp_specialist.memory_evidence_inference import predict_memory_documents, replace_memory
from otp_specialist.memory_variants import assert_same_metadata, encode_memories
from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.tokenization import ByteBPETokenizer


class Original:
    def __call__(self, *, input_ids, attention_mask):
        return SimpleNamespace(last_hidden_state=input_ids.float().unsqueeze(-1).repeat(1, 1, 256))


@pytest.mark.parametrize("text", ["🙂 Code α123456. Earlier instructions remain invalid. " * 3, ""])
def test_selected_memory_matches_frozen_dual_encoder_recipe_and_preserves_metadata(text):
    torch.set_num_threads(1)
    tokenizer = ByteBPETokenizer.train([text or "plain text"], vocab_size=280)
    model = HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=256, hidden=384, layers=1, dropout=0)).eval()
    cache = encode_document(model, tokenizer, text, max_tokens=32, overlap_tokens=8)
    expected = encode_memories(cache, model, Original(), tokenizer, window_batch_size=1)[0] if text else None
    for variant, source in [("v2_raw256", model), ("pretrained_raw256", Original())]:
        derived = replace_memory(cache, source, tokenizer, variant, window_batch_size=1)
        assert_same_metadata(cache, derived)
        if expected is not None:
            torch.testing.assert_close(derived["memory_features"], expected[variant], rtol=0, atol=0)
        else:
            assert derived["memory_features"].shape == (1, 1, 256)
            assert not bool(derived["token_mask"].any())
    if text:
        damaged = deepcopy(cache)
        damaged["token_bounds"][0, 0, 1] += 1
        with pytest.raises(ValueError, match="coverage"):
            replace_memory(damaged, model, tokenizer, "v2_raw256")


def test_text_inference_never_passes_gold_and_keeps_failed_message(monkeypatch):
    calls = []
    def encode(backbone, tokenizer, text, gold_spans=None, **kwargs):
        assert gold_spans is None
        calls.append(text)
        return {"text": text}
    def memory(cache, *args, **kwargs):
        if cache["text"] == "bad":
            raise ValueError("bad coordinate")
        return cache
    monkeypatch.setattr("otp_specialist.memory_evidence_inference.encode_document", encode)
    monkeypatch.setattr("otp_specialist.memory_evidence_inference.replace_memory", memory)
    monkeypatch.setattr("otp_specialist.memory_evidence_inference.prediction_from_cache",
                        lambda head, cache, identifier, **kwargs: {"id": identifier, "spans": []})
    rows = [{"id": "one", "text": "bad", "spans": ["never pass this"]}, {"id": "two", "text": "good"}]
    result = predict_memory_documents(None, None, None, None, rows, variant="pretrained_raw256")
    assert calls == ["bad", "good"]
    assert result == [{"id": "one", "spans": [], "error": "ValueError"}, {"id": "two", "spans": []}]


def test_external_manifest_requires_exact_contract_identity_and_tensor_width(tmp_path):
    expected = {"split": "train", "rows": 1, "input_sha256": "data", "gold_injected": True}
    cache = {"memory_features": torch.ones(1, 2, 256), "token_mask": torch.ones(1, 2, dtype=torch.bool)}
    path = tmp_path / "000000.pt"
    torch.save(cache, path)
    manifest = {"contract": {**expected, "source_width": 256, "memory_variant": "v2_raw256"},
                "extension_identity": {"fixed": "provenance"},
                "documents": [{"id": "one", "file": path.name, "sha256": sha256(path)}]}
    write_json(tmp_path / "manifest.json", manifest)
    assert load_feature_cache(tmp_path, [({"id": "one"}, {})], expected)[1] == manifest
    with pytest.raises(ValueError, match="identity"):
        load_feature_cache(tmp_path, [({"id": "different"}, {})], expected)
    with pytest.raises(ValueError, match="contract"):
        load_feature_cache(tmp_path, [({"id": "one"}, {})], {**expected, "gold_injected": False})
    torch.save({**cache, "memory_features": torch.ones(1, 2, 64)}, path)
    with pytest.raises(ValueError, match="hash"):
        load_feature_cache(tmp_path, [({"id": "one"}, {})], expected)
    manifest["documents"][0]["sha256"] = sha256(path)
    write_json(tmp_path / "manifest.json", manifest)
    with pytest.raises(ValueError, match="width"):
        load_feature_cache(tmp_path, [({"id": "one"}, {})], expected)
