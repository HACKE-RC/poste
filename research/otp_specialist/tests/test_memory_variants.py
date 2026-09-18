from copy import deepcopy
from pathlib import Path
from types import SimpleNamespace

import pytest
import torch
from torch.nn.utils.rnn import pad_sequence

from otp_specialist.evidence_inference import _token_coordinates
from otp_specialist.experiment import sha256, write_json
from otp_specialist.memory_variants import VARIANTS, assert_same_metadata, encode_memories, extend_split
from otp_specialist.tokenization import ByteBPETokenizer


class FakeCurrent:
    def __init__(self):
        self.calls = 0

    def encode(self, batch):
        self.calls += 1
        assert "candidates" not in batch and "gold" not in batch and "evidence" not in batch
        values = batch["input_ids"].float().unsqueeze(-1)
        return SimpleNamespace(projected_semantic=values.repeat(1, 1, 64),
                               semantic_features=values.repeat(1, 1, 256))


class FakeOriginal:
    def __call__(self, *, input_ids, attention_mask):
        return SimpleNamespace(last_hidden_state=2 * input_ids.float().unsqueeze(-1).repeat(1, 1, 256))


def cache_fixture(text="🙂 Notice 123456. The latest status remains active."):
    torch.set_num_threads(1)
    tokenizer = ByteBPETokenizer.train([text or "plain training text"], vocab_size=280)
    split = text.index("The") if "The" in text else 0
    windows = [{"start": 0, "end": len(text)}]
    if split:
        windows.append({"start": split, "end": len(text)})
    batch = tokenizer.encode_batch([text[w["start"]:w["end"]] for w in windows])
    encoded = FakeCurrent().encode(batch)
    positions, masks, bounds, memories = [], [], [], []
    for index, window in enumerate(windows):
        source = batch["metadata"][index]
        tokens = max(1, int(batch["attention_mask"][index].sum()))
        mapping = batch["byte_to_token"][index, :len(source.utf8_bytes)].tolist()
        pos, mask, limits = _token_coordinates(source, mapping, tokens, window["start"], len(text))
        positions.append(pos); masks.append(mask); bounds.append(limits)
        memories.append(encoded.projected_semantic[index, :tokens])
    cache = {"text": text, "windows": windows, "memory_features": pad_sequence(memories, batch_first=True),
             "token_mask": pad_sequence(masks, batch_first=True), "token_bounds": pad_sequence(bounds, batch_first=True),
             "token_positions": pad_sequence(positions, batch_first=True),
             "candidates": [{"start": 9, "end": 15, "text": "123456", "is_proposal": True, "gold_index": 0}],
             "candidate_features": torch.ones(1, 192), "unresolved": [], "metadata": {"padding": (1, None)}}
    return cache, tokenizer


def test_full_windows_unicode_masks_and_padding_match_while_only_memory_changes():
    parent, tokenizer = cache_fixture()
    before = deepcopy(parent)
    values, error = encode_memories(parent, FakeCurrent(), FakeOriginal(), tokenizer, window_batch_size=1)
    assert error == 0
    for variant in VARIANTS:
        assert values[variant].shape == (*parent["token_mask"].shape, 256)
        assert_same_metadata(parent, {**parent, "memory_features": values[variant]})
    torch.testing.assert_close(values["pretrained_raw256"], 2 * values["v2_raw256"])
    for key, value in before.items():
        if isinstance(value, torch.Tensor):
            assert torch.equal(parent[key], value)
        else:
            assert parent[key] == value
    changed = {**parent, "candidate_features": parent["candidate_features"] + 1}
    with pytest.raises(ValueError, match="metadata"):
        assert_same_metadata(parent, changed)


def test_coordinate_and_parity_mismatch_fail_closed():
    parent, tokenizer = cache_fixture()
    wrong = deepcopy(parent)
    wrong["token_bounds"][0, 0, 1] += 1
    with pytest.raises(ValueError, match="coordinates"):
        encode_memories(wrong, FakeCurrent(), FakeOriginal(), tokenizer)
    wrong = deepcopy(parent)
    wrong["memory_features"] += 1
    with pytest.raises(ValueError, match="parity"):
        encode_memories(wrong, FakeCurrent(), FakeOriginal(), tokenizer)


def test_empty_source_can_be_extended_without_gold_input():
    parent, tokenizer = cache_fixture("")
    assert parent["token_mask"].shape == (1, 1)
    assert not parent["token_mask"].any()
    values, error = encode_memories(parent, FakeCurrent(), FakeOriginal(), tokenizer)
    assert error == 0
    assert all(value.shape == (1, 1, 256) for value in values.values())


def test_immutable_canary_is_reused_without_reencoding_and_errors_stay_present(tmp_path):
    parent, tokenizer = cache_fixture()
    directory = tmp_path / "parent"
    directory.mkdir()
    docs = []
    for index, value in enumerate((parent, {"error": "retained failure"})):
        path = directory / f"{index:06d}.pt"
        torch.save(value, path)
        docs.append({"id": f"doc{index}", "file": path.name, "sha256": sha256(path)})
    manifest = {"contract": {"split": "train", "rows": 2}, "documents": docs}
    path = directory / "manifest.json"
    write_json(path, manifest)
    identity = {"parent_manifests": {"train": sha256(path)}, "recipe": "fixed-test"}
    first, second = tmp_path / "canary", tmp_path / "extension"
    current = FakeCurrent()
    counts, _ = extend_split("train", path, manifest, docs, first, identity, current, FakeOriginal(), tokenizer)
    assert counts["encoded_documents"] == 1 and counts["inherited_error_documents"] == 1
    assert current.calls == 1
    counts, manifests = extend_split("train", path, manifest, docs, second, identity, current, FakeOriginal(), tokenizer, reuse=first)
    assert counts["encoded_documents"] == 0 and counts["reused_documents"] == 2
    assert counts["attempted_documents"] == 2 and counts["inherited_error_documents"] == 1
    assert current.calls == 1
    for variant, reference in manifests.items():
        restored = torch.load(Path(reference["path"]).parent / docs[0]["file"], weights_only=True)
        assert_same_metadata(parent, restored)
        assert sha256(second / variant / "train" / docs[0]["file"]) == sha256(first / variant / "train" / docs[0]["file"])
    # Parent tampering must be caught even when derived files are available.
    (directory / docs[0]["file"]).write_bytes(b"tampered")
    with pytest.raises(ValueError, match="Parent document hash"):
        extend_split("train", path, manifest, docs, tmp_path / "invalid", identity, current, FakeOriginal(), tokenizer, reuse=first)
