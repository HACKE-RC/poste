"""Pure source-coordinate alignment shared by training and deployed tokenizers."""

from typing import Sequence

from .tokenization import SourceMetadata


def align_source_bytes(
    source: SourceMetadata, offsets: Sequence[Sequence[int]], active: Sequence[bool]
) -> tuple[int, ...]:
    """Map HF character offsets to every byte without modifying tokenization.

    Overlapping offsets (e.g. different byte tokens for one emoji) use the first
    covering semantic state. Uncovered bytes use the preceding covered state,
    or the following state for leading holes. All-empty offsets use the first
    active special token. Every raw byte still has its own local representation.
    """
    if len(offsets) != len(active):
        raise ValueError("Offsets and attention mask differ in length")
    mapping = [-1] * len(source.utf8_bytes)
    for token, ((start, end), enabled) in enumerate(zip(offsets, active, strict=True)):
        if not enabled:
            continue
        if not 0 <= start <= end <= len(source.text):
            raise ValueError("Tokenizer returned invalid Unicode source offsets")
        if start == end:  # Automatically inserted special token.
            continue
        for byte in range(source.char_to_byte[start], source.char_to_byte[end]):
            if mapping[byte] < 0:
                mapping[byte] = token
    previous = -1
    for byte, token in enumerate(mapping):
        if token >= 0:
            previous = token
        elif previous >= 0:
            mapping[byte] = previous
    following = -1
    for byte in range(len(mapping) - 1, -1, -1):
        if mapping[byte] >= 0:
            following = mapping[byte]
        elif following >= 0:
            mapping[byte] = following
    anchor = next((index for index, enabled in enumerate(active) if enabled), None)
    if mapping and anchor is None:
        raise ValueError("Nonempty source has no active semantic token")
    return tuple(anchor if token < 0 else token for token in mapping)

