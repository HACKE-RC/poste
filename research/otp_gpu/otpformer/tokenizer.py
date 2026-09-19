"""Reversible byte-fallback BPE tokenizer (fitted on training text only).

Uses the `tokenizers` library with byte_fallback=True: any byte absent from
the learned merges is emitted as a <0xXX> token, so encoding never loses
source bytes and decoding is exactly reversible on arbitrary UTF-8.
"""

from __future__ import annotations

import hashlib
import json
from pathlib import Path

from tokenizers import Tokenizer
from tokenizers.decoders import ByteLevel as ByteLevelDecoder
from tokenizers.models import BPE
from tokenizers.pre_tokenizers import ByteLevel
from tokenizers.trainers import BpeTrainer

VOCAB_SIZE = 8192


def train_tokenizer(texts: list[str], vocab_size: int = VOCAB_SIZE) -> Tokenizer:
    """Fit byte-level BPE on the given texts (training split only).

    ByteLevel pre-tokenizer + full byte alphabet: every byte maps to a
    vocab entry, so arbitrary UTF-8 round-trips exactly.
    """
    tok = Tokenizer(BPE())
    tok.pre_tokenizer = ByteLevel(add_prefix_space=False, use_regex=True)
    tok.decoder = ByteLevelDecoder()
    trainer = BpeTrainer(
        vocab_size=vocab_size,
        show_progress=False,
        initial_alphabet=ByteLevel.alphabet(),
    )
    tok.train_from_iterator(texts, trainer=trainer)
    return tok


def encode_bytes(tok: Tokenizer, text: str) -> tuple[list[int], list[tuple[int, int]]]:
    """Encode text; returns (token_ids, per-token UTF-8 byte spans).

    Byte spans index into text.encode("utf-8").
    """
    enc = tok.encode(text)
    offsets = enc.offsets  # (char_start, char_end) in Unicode chars
    # Convert char offsets to byte offsets.
    byte_of_char = [0]
    total = 0
    for ch in text:
        total += len(ch.encode("utf-8"))
        byte_of_char.append(total)
    spans = [(byte_of_char[s], byte_of_char[e]) for s, e in offsets]
    return enc.ids, spans


def decode_span(tok: Tokenizer, ids: list[int]) -> str:
    return tok.decode(ids)


def save_tokenizer(tok: Tokenizer, path: Path) -> str:
    path.parent.mkdir(parents=True, exist_ok=True)
    tok.save(str(path))
    return tokenizer_hash(path)


def load_tokenizer(path: Path) -> Tokenizer:
    return Tokenizer.from_file(str(path))


def tokenizer_hash(path: Path) -> str:
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def manifest(path: Path) -> dict:
    return {"path": str(path), "sha256": tokenizer_hash(path),
            "size_bytes": Path(path).stat().st_size}


def dump_manifest(obj: dict, path: Path) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(obj, indent=2, sort_keys=True) + "\n")
