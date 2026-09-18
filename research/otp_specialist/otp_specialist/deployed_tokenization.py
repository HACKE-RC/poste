"""Hash-verified, Torch-free loaders for scratch and official Ettin tokenizers."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path
from typing import Sequence

import numpy as np
from tokenizers import Tokenizer

from .source_alignment import align_source_bytes
from .tokenization import ByteBPETokenizer, EncodedText, SourceMetadata


class DeployedEttinTokenizer:
    """Run the saved official backend, including its special-token processor."""

    def __init__(self, directory: str | Path):
        directory = Path(directory)
        self.tokenizer = Tokenizer.from_file(str(directory / "tokenizer.json"))
        self.tokenizer.no_padding()
        self.tokenizer.no_truncation()
        configuration = json.loads((directory / "tokenizer_config.json").read_text())
        if configuration.get("padding_side", "right") != "right":
            raise ValueError("The deployed Ettin adapter requires its official right-padding policy")
        pad = configuration["pad_token"]
        if isinstance(pad, dict):
            pad = pad["content"]
        self.pad_token_id = self.tokenizer.token_to_id(pad)
        if self.pad_token_id is None:
            raise ValueError("Official tokenizer is missing its configured pad token")

    @property
    def vocab_size(self):
        return self.tokenizer.get_vocab_size()

    def _convert(self, text, encoded):
        source = SourceMetadata.from_text(text)
        mapping = align_source_bytes(source, encoded.offsets, encoded.attention_mask)
        return EncodedText(tuple(encoded.ids), tuple(source.utf8_bytes), mapping, source)

    def encode(self, text: str):
        return self._convert(text, self.tokenizer.encode(text, add_special_tokens=True))

    def encode_numpy_batch(self, texts: Sequence[str]):
        if not texts:
            raise ValueError("encode_numpy_batch requires at least one message")
        encodings = self.tokenizer.encode_batch(list(texts), add_special_tokens=True)
        rows = [self._convert(text, encoding) for text, encoding in zip(texts, encodings, strict=True)]
        tokens = max(len(row.input_ids) for row in rows)
        if tokens < 1 or any(not row.input_ids for row in rows):
            raise ValueError("Official tokenizer must preserve special tokens even for empty input")
        byte_count = max(1, max(len(row.byte_ids) for row in rows))
        result = {"input_ids": np.full((len(rows), tokens), self.pad_token_id, dtype=np.int64),
                  "attention_mask": np.zeros((len(rows), tokens), dtype=np.bool_),
                  "byte_ids": np.zeros((len(rows), byte_count), dtype=np.int64),
                  "byte_mask": np.zeros((len(rows), byte_count), dtype=np.bool_),
                  "byte_to_token": np.zeros((len(rows), byte_count), dtype=np.int64),
                  "structure_ids": np.zeros((len(rows), tokens), dtype=np.int64)}
        for index, row in enumerate(rows):
            t, b = len(row.input_ids), len(row.byte_ids)
            result["input_ids"][index, :t] = row.input_ids
            result["attention_mask"][index, :t] = True
            result["byte_ids"][index, :b] = row.byte_ids
            result["byte_mask"][index, :b] = True
            result["byte_to_token"][index, :b] = row.byte_to_token
        result["metadata"] = [row.metadata for row in rows]
        return result


def load_deployed_tokenizer(directory: str | Path, *, verify_hashes: bool = True):
    directory = Path(directory)
    metadata = json.loads((directory / "manifest.json").read_text())
    files = metadata.get("tokenizer_files", {metadata["tokenizer_file"]: metadata["tokenizer_sha256"]})
    if verify_hashes:
        for name, expected in files.items():
            path = directory / name
            if not path.is_file() or hashlib.sha256(path.read_bytes()).hexdigest() != expected:
                raise ValueError("Export tokenizer hash mismatch")
    if metadata.get("model_kind", "scratch") == "ettin":
        return DeployedEttinTokenizer(directory / "tokenizer")
    return ByteBPETokenizer.load(directory / metadata["tokenizer_file"])
