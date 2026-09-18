"""Training-only BPE fitting and lossless source coordinates for the extractor.

No normalizer, special tokens, padding policy, or truncation is installed in the
underlying tokenizer. Padding is masked storage, not an input token. Mapping is
derived from reversible ByteLevel token bytes, not overlapping Unicode offsets.
"""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Iterable, Sequence

import numpy as np
if TYPE_CHECKING:
    import torch
from tokenizers import Tokenizer, decoders, models, pre_tokenizers, trainers


def _bytelevel_inverse() -> dict[str, int]:
    # The public ByteLevel alphabet is a set; GPT-2's byte-to-glyph ordering
    # defines its inverse. In particular, a non-ASCII glyph need not be UTF-8.
    visible = list(range(33, 127)) + list(range(161, 173)) + list(range(174, 256))
    codes = visible.copy()
    extra = 0
    for byte in range(256):
        if byte not in visible:
            visible.append(byte)
            codes.append(256 + extra)
            extra += 1
    return dict(zip(map(chr, codes), visible, strict=True))


_GLYPH_TO_BYTE = _bytelevel_inverse()


@dataclass(frozen=True)
class SourceMetadata:
    text: str
    utf8_bytes: bytes
    # Interior UTF-8 byte offsets are -1, so only valid endpoints map to chars.
    byte_to_char: tuple[int, ...]
    char_to_byte: tuple[int, ...]

    @classmethod
    def from_text(cls, text: str) -> "SourceMetadata":
        raw = text.encode("utf-8", errors="strict")
        byte_to_char = [-1] * (len(raw) + 1)
        char_to_byte = [0]
        offset = 0
        byte_to_char[0] = 0
        for index, char in enumerate(text):
            offset += len(char.encode("utf-8"))
            char_to_byte.append(offset)
            byte_to_char[offset] = index + 1
        return cls(text, raw, tuple(byte_to_char), tuple(char_to_byte))

    def byte_span(self, start: int, end: int) -> tuple[int, int]:
        """Convert a nonempty Unicode-codepoint span to half-open bytes."""
        if not 0 <= start < end <= len(self.text):
            raise ValueError(f"Invalid character span [{start}, {end})")
        return self.char_to_byte[start], self.char_to_byte[end]

    def character_span(self, start: int, end: int) -> tuple[int, int]:
        if not 0 <= start < end <= len(self.utf8_bytes):
            raise ValueError(f"Invalid byte span [{start}, {end})")
        char_start, char_end = self.byte_to_char[start], self.byte_to_char[end]
        if char_start < 0 or char_end < 0:
            raise ValueError("Span endpoint splits a UTF-8 character")
        return char_start, char_end


@dataclass(frozen=True)
class EncodedText:
    input_ids: tuple[int, ...]
    byte_ids: tuple[int, ...]
    byte_to_token: tuple[int, ...]
    metadata: SourceMetadata


class ByteBPETokenizer:
    pad_token_id = 0

    def __init__(self, tokenizer: Tokenizer):
        self.tokenizer = tokenizer
        # A restored tokenizer must not silently shorten or pad real input.
        self.tokenizer.no_truncation()
        self.tokenizer.no_padding()
        self._token_bytes: dict[int, bytes] = {}

    @classmethod
    def train(
        cls, texts: Iterable[str], vocab_size: int = 8192, min_frequency: int = 2
    ) -> "ByteBPETokenizer":
        if vocab_size < 256:
            raise ValueError("Reversible byte BPE needs at least 256 vocabulary entries")
        tokenizer = Tokenizer(models.BPE())
        tokenizer.pre_tokenizer = pre_tokenizers.ByteLevel(
            add_prefix_space=False, use_regex=True
        )
        tokenizer.decoder = decoders.ByteLevel()
        tokenizer.train_from_iterator(
            texts,
            trainer=trainers.BpeTrainer(
                vocab_size=vocab_size,
                min_frequency=min_frequency,
                initial_alphabet=pre_tokenizers.ByteLevel.alphabet(),
                special_tokens=[],
                show_progress=False,
            ),
        )
        return cls(tokenizer)

    @property
    def vocab_size(self) -> int:
        return self.tokenizer.get_vocab_size()

    def save(self, path: str | Path) -> None:
        path = Path(path)
        path.parent.mkdir(parents=True, exist_ok=True)
        self.tokenizer.save(str(path))

    @classmethod
    def load(cls, path: str | Path) -> "ByteBPETokenizer":
        return cls(Tokenizer.from_file(str(path)))

    def _bytes_for_token(self, token_id: int, token: str) -> bytes:
        if token_id not in self._token_bytes:
            try:
                self._token_bytes[token_id] = bytes(_GLYPH_TO_BYTE[g] for g in token)
            except KeyError as error:
                raise ValueError("Tokenizer is not compatible reversible ByteLevel BPE") from error
        return self._token_bytes[token_id]

    def _convert(self, text: str, encoding) -> EncodedText:
        metadata = SourceMetadata.from_text(text)
        pieces = [
            self._bytes_for_token(token_id, token)
            for token_id, token in zip(encoding.ids, encoding.tokens, strict=True)
        ]
        if b"".join(pieces) != metadata.utf8_bytes:
            raise ValueError("Tokenizer changed source bytes or omitted input; no truncation is allowed")
        mapping = tuple(index for index, piece in enumerate(pieces) for _ in piece)
        return EncodedText(tuple(encoding.ids), tuple(metadata.utf8_bytes), mapping, metadata)

    def encode(self, text: str) -> EncodedText:
        return self._convert(text, self.tokenizer.encode(text, add_special_tokens=False))

    def decode(self, token_ids: Sequence[int]) -> str:
        return self.tokenizer.decode(list(token_ids), skip_special_tokens=False)

    def encode_batch(
        self, texts: Sequence[str], device: torch.device | str | None = None
    ) -> dict:
        import torch
        batch = self.encode_numpy_batch(texts)
        metadata = batch.pop("metadata")
        result = {key: torch.from_numpy(value).to(device=device) for key, value in batch.items()}
        result["metadata"] = metadata
        return result

    def encode_numpy_batch(self, texts: Sequence[str]) -> dict:
        """Build contiguous runtime arrays without importing the training stack."""
        if not texts:
            raise ValueError("encode_batch requires at least one message")
        encodings = self.tokenizer.encode_batch(list(texts), add_special_tokens=False)
        rows = [self._convert(text, enc) for text, enc in zip(texts, encodings, strict=True)]
        token_length = max(1, max(len(row.input_ids) for row in rows))
        byte_length = max(1, max(len(row.byte_ids) for row in rows))
        batch = len(rows)
        result = {
            "input_ids": np.zeros((batch, token_length), dtype=np.int64),
            "attention_mask": np.zeros((batch, token_length), dtype=np.bool_),
            "byte_ids": np.zeros((batch, byte_length), dtype=np.int64),
            "byte_mask": np.zeros((batch, byte_length), dtype=np.bool_),
            "byte_to_token": np.zeros((batch, byte_length), dtype=np.int64),
            "structure_ids": np.zeros((batch, token_length), dtype=np.int64),
        }
        for index, row in enumerate(rows):
            t, b = len(row.input_ids), len(row.byte_ids)
            result["input_ids"][index, :t] = row.input_ids
            result["attention_mask"][index, :t] = True
            result["byte_ids"][index, :b] = row.byte_ids
            result["byte_mask"][index, :b] = True
            result["byte_to_token"][index, :b] = row.byte_to_token
        result["metadata"] = [row.metadata for row in rows]
        return result
