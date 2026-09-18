from copy import deepcopy
from types import SimpleNamespace

import pytest
import torch

from otp_specialist.evidence_inference import encode_document
from otp_specialist.evidence_model import CandidateEvidenceHead, EvidenceConfig
from otp_specialist.evidence_train import load_feature_cache
from otp_specialist.experiment import sha256, write_json
from otp_specialist.memory_evidence_inference import query_memory_cache, replace_memory
from otp_specialist.model import HybridOTPModel, ModelConfig
from otp_specialist.query_variants import RECIPE, derive_caches, pool_candidate_queries, replace_queries, source_hashes
from otp_specialist.tokenization import ByteBPETokenizer


def source_cache():
    # The first occurrence touches window 1's interior left edge: its huge
    # token vector must never contribute. The repeated value is a new query.
    text = "x α2 y α2 z"
    return {"text": text, "windows": [{"start": 0, "end": len(text)}, {"start": 2, "end": 9}],
            "token_mask": torch.tensor([[True, True, True, True], [True, True, True, False]]),
            "token_bounds": torch.tensor([[[0, 2], [2, 4], [4, 7], [7, len(text)]],
                                           [[2, 4], [4, 7], [7, 9], [0, 0]]]),
            "memory_features": torch.tensor([[1., 2., 3., 4.], [1000., 2000., 3000., 99999.]])[:, :, None].repeat(1, 1, 256),
            "candidates": [{"start": 2, "end": 4, "text": "α2", "is_proposal": True, "gold_index": -1},
                           {"start": 7, "end": 9, "text": "α2", "is_proposal": True, "gold_index": -1}],
            "candidate_features": torch.zeros(2, 192)}


def test_complete_window_excludes_interior_edges_and_keeps_unicode_occurrences():
    cache = source_cache()
    # Both candidate intervals touch an interior edge of window 1.
    pooled = pool_candidate_queries(cache)
    torch.testing.assert_close(pooled[:, 0], torch.tensor([2., 4.]))
    changed = deepcopy(cache)
    for candidate in changed["candidates"]:
        candidate.update(gold_index=100, purpose="auth", status="old", eligible=False)
    changed["evidence"] = [{"text": "never consult rationale"}]
    torch.testing.assert_close(pool_candidate_queries(changed), pooled, rtol=0, atol=0)


def test_mean_is_per_window_then_equal_window_not_all_tokens():
    cache = source_cache()
    cache["windows"][1] = {"start": 1, "end": len(cache["text"]) - 1}
    cache["token_bounds"][1, :3] = torch.tensor([[1, 3], [3, 4], [4, 10]])
    # First span: window 0 contributes 2, window 1 contributes (1000+2000)/2.
    pooled = pool_candidate_queries(cache)
    assert pooled[0, 0] == (2. + 1500.) / 2
    assert pooled[1, 0] == (4. + 3000.) / 2


def test_source_coverage_holes_invalid_text_and_all_partial_fail():
    cache = source_cache()
    for field in ("hole", "text", "partial"):
        damaged = deepcopy(cache)
        if field == "hole":
            damaged["token_bounds"][0, 1, 1] = 3
        elif field == "text":
            damaged["candidates"][0]["text"] = "wrong"
        else:
            damaged["windows"][0]["start"] = 2
            damaged["token_mask"][0, 0] = False
        with pytest.raises(ValueError):
            pool_candidate_queries(damaged)


def test_empty_candidates_and_only_intended_field_changes():
    original = source_cache(); task = deepcopy(original)
    task["memory_features"] += 9
    derived = replace_queries(original, task)
    assert derived["memory_features"] is original["memory_features"]
    for name in original.keys() - {"candidate_features"}:
        assert derived[name] is original[name]
    torch.testing.assert_close(derived["candidate_features"][:, 0], torch.tensor([11., 13.]))
    original["candidates"] = []
    assert pool_candidate_queries(original).shape == (0, 256)
    task["candidates"][0]["start"] += 1
    with pytest.raises(ValueError, match="metadata"):
        replace_queries(source_cache(), task)
    assert replace_queries({"error": "ValueError"}, {"error": "ValueError"}) == {"error": "ValueError"}


class Original:
    def __call__(self, *, input_ids, attention_mask):
        return SimpleNamespace(last_hidden_state=input_ids.float().unsqueeze(-1).repeat(1, 1, 256))


def test_actual_text_feature_parity_and_no_gold_in_prediction(monkeypatch):
    torch.set_num_threads(1)
    text = "α2 is current. β4 is old. " * 3
    tokenizer = ByteBPETokenizer.train([text], vocab_size=280)
    model = HybridOTPModel(ModelConfig(vocab_size=tokenizer.vocab_size, width=256, hidden=384, layers=1, dropout=0)).eval()
    gold = [{"start": 0, "end": 2, "text": "α2"}, {"start": 15, "end": 17, "text": "β4"}]
    # Training gold pooling and prediction pooling share a source-only helper.
    base = encode_document(model, tokenizer, text, gold, max_tokens=32, overlap_tokens=8)
    raw = {name: replace_memory(base, source, tokenizer, name, window_batch_size=1)
           for name, source in [("v2_raw256", model), ("pretrained_raw256", Original())]}
    calls = []
    def encoded(backbone, tok, source_text, gold_spans=None, **options):
        assert gold_spans is None and source_text == text
        calls.append(source_text)
        return base
    monkeypatch.setattr("otp_specialist.memory_evidence_inference.encode_document", encoded)
    for variant in raw:
        result = query_memory_cache(model, tokenizer, Original(), text, variant="pretrained_raw256",
                                    query_variant=variant, max_tokens=32, overlap_tokens=8, window_batch_size=1)
        expected = replace_queries(raw["pretrained_raw256"], raw[variant])
        torch.testing.assert_close(result["candidate_features"], expected["candidate_features"], rtol=0, atol=0)
        torch.testing.assert_close(result["memory_features"], raw["pretrained_raw256"]["memory_features"], rtol=0, atol=0)
    assert len(calls) == 2


def test_immutable_derived_bundle_preserves_failures_and_parent_hashes(tmp_path):
    parents = tmp_path / "parents"
    for variant in ("v2_raw256", "pretrained_raw256"):
        directory = parents / variant / "dev"
        directory.mkdir(parents=True)
        records = []
        for index, cache in enumerate([source_cache(), {"error": "ValueError"}]):
            path = directory / f"{index}.pt"
            torch.save(cache, path)
            records.append({"id": str(index), "file": path.name, "sha256": sha256(path), "parent_sha256": str(index)})
        write_json(directory / "manifest.json", {"contract": {"memory_variant": variant, "source_width": 256, "rows": 2},
                                                 "extension_identity": {"same": "source"}, "documents": records})
    output = tmp_path / "derived"
    report = derive_caches(parents, output, splits=("dev",))
    assert report["complete"] and report["splits"]["dev"]["inherited_failures"] == 1
    with pytest.raises(ValueError, match="Preserve"):
        derive_caches(parents, output, splits=("dev",))
    (parents / "v2_raw256/dev/0.pt").write_bytes(b"mutated")
    with pytest.raises(ValueError, match="hash"):
        derive_caches(parents, tmp_path / "failed", splits=("dev",))


def test_equal_width_head_parameter_count_and_candidate_gradient():
    head = CandidateEvidenceHead(EvidenceConfig(source_width=256, candidate_width=256))
    assert sum(parameter.numel() for parameter in head.parameters()) == 183960
    features = pool_candidate_queries(source_cache()).requires_grad_()
    head.candidate(features).square().mean().backward()
    assert torch.isfinite(features.grad).all() and features.grad.abs().sum() > 0


def test_trainer_rejects_query_recipe_width_and_source_mismatch(tmp_path):
    cache = source_cache()
    cache["candidate_features"] = pool_candidate_queries(cache)
    path = tmp_path / "0.pt"; torch.save(cache, path)
    contract = {"split": "train", "rows": 1, "gold_injected": True}
    manifest = {"contract": {**contract, "candidate_width": 256, "query_variant": "v2_raw256",
                             "source_width": 256, "memory_variant": "pretrained_raw256"},
                "extension_identity": {"parent": "fixed"},
                "query_extension_identity": {"recipe": RECIPE, "source_sha256": source_hashes()},
                "documents": [{"id": "one", "file": path.name, "sha256": sha256(path)}]}
    write_json(tmp_path / "manifest.json", manifest)
    assert load_feature_cache(tmp_path, [({"id": "one"}, {})], contract)[1] == manifest
    for damage in ("recipe", "width", "source"):
        changed = deepcopy(manifest)
        if damage == "recipe":
            changed["query_extension_identity"]["recipe"] = "oracle_clause"
        elif damage == "width":
            cache["candidate_features"] = torch.ones(2, 192)
            torch.save(cache, path); changed["documents"][0]["sha256"] = sha256(path)
        else:
            changed["contract"]["memory_variant"] = "v2_raw256"
        write_json(tmp_path / "manifest.json", changed)
        with pytest.raises(ValueError):
            load_feature_cache(tmp_path, [({"id": "one"}, {})], contract)
