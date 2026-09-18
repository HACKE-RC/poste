"""Coverage and coordinate tests independent of trained extraction quality."""

import pytest

from otp_specialist.decoding import DecodedSpan
from otp_specialist.tokenization import ByteBPETokenizer, EncodedText, SourceMetadata
from otp_specialist.windowing import (
    TextWindow, WindowingError, merge_window_spans, split_text,
)


class CharacterTokenizer:
    def __init__(self, specials=0):
        self.specials = specials

    def encode(self, text):
        source = SourceMetadata.from_text(text)
        mapping = tuple(self.specials + index for index, char in enumerate(text)
                        for _ in char.encode("utf-8"))
        return EncodedText(tuple(range(len(text) + self.specials)), tuple(source.utf8_bytes),
                           mapping, source)


def _assert_coverage(text, tokenizer, windows, maximum, overlap):
    assert windows[0].start == 0 and windows[-1].end == len(text)
    covered = [False] * len(text)
    empty = len(tokenizer.encode("").input_ids)
    for index, window in enumerate(windows):
        assert window.text == text[window.start:window.end]
        assert len(tokenizer.encode(window.text).input_ids) <= maximum
        covered[window.start:window.end] = [True] * len(window.text)
        if index:
            previous = windows[index - 1]
            assert previous.start < window.start <= previous.end < window.end
            shared = text[window.start:previous.end]
            assert max(0, len(tokenizer.encode(shared).input_ids) - empty) <= overlap
    assert all(covered)


def test_single_empty_and_adjacent_windows():
    tokenizer = CharacterTokenizer()
    assert split_text("", tokenizer, 8, 2) == [TextWindow("", 0, 0)]
    assert split_text("hello", tokenizer, 8, 2) == [TextWindow("hello", 0, 5)]
    assert split_text("ok", tokenizer, max_tokens=2) == [TextWindow("ok", 0, 2)]
    assert split_text("", CharacterTokenizer(specials=2), max_tokens=2) == [TextWindow("", 0, 0)]
    text = "abcdefghijklmnop"
    windows = split_text(text, tokenizer, 5, 0)
    _assert_coverage(text, tokenizer, windows, 5, 0)
    assert "".join(window.text for window in windows) == text
    assert merge_window_spans([TextWindow("123456", 0, 6)],
                              [[dict(start=0, end=6, text="123456", score=.7)]]).spans


def test_special_tokens_count_toward_budget_and_unicode_offsets():
    tokenizer = CharacterTokenizer(specials=2)
    text = "  🙂碼 á ００７ abcd αβ " * 3
    windows = split_text(text, tokenizer, max_tokens=9, overlap_tokens=3)
    _assert_coverage(text, tokenizer, windows, 9, 3)
    assert all(len(window.text) <= 7 for window in windows)


def test_real_bpe_long_word_and_unicode_full_coverage():
    tokenizer = ByteBPETokenizer.train(["small training text"], vocab_size=256)
    for text in ("x" * 113, "🙂\t１２３-٤٥٦\n" * 9):
        windows = split_text(text, tokenizer, max_tokens=19, overlap_tokens=7)
        _assert_coverage(text, tokenizer, windows, 19, 7)
    with pytest.raises(WindowingError, match="advance"):
        split_text("🙂🙂", tokenizer, max_tokens=1, overlap_tokens=0)


def test_retokenized_overlap_cannot_loop_without_advancing():
    class EdgeSensitiveTokenizer(CharacterTokenizer):
        def encode(self, text):
            encoded = super().encode(text)
            if text.startswith("D") and "F" in text:
                return EncodedText(encoded.input_ids * 4, encoded.byte_ids,
                                   encoded.byte_to_token, encoded.metadata)
            return encoded

    # The original source suggests a fitting cut, but the substring beginning
    # at D expands under re-tokenization. DE fits; any prefix including F does
    # not. Silently revisiting the overlap must never become an infinite loop.
    with pytest.raises(WindowingError, match="Re-tokenization plus overlap cannot advance"):
        split_text("ABCDEFGHIJKL", EdgeSensitiveTokenizer(), max_tokens=5, overlap_tokens=2)


def test_boundary_fragments_quarantined_and_cross_window_code_recovered():
    tokenizer = CharacterTokenizer()
    text = "aaaaaaa123456bbbbbbbbbb"
    windows = split_text(text, tokenizer, max_tokens=12, overlap_tokens=7)
    predictions = []
    for window in windows:
        start, end = max(7, window.start), min(13, window.end)
        predictions.append([] if start >= end else [dict(
            start=start - window.start, end=end - window.start,
            text=text[start:end], score=.8,
        )])
    result = merge_window_spans(windows, predictions)
    assert [(span["start"], span["end"], span["text"]) for span in result.spans] == [(7, 13, "123456")]
    assert result.unresolved
    assert all(span["reason"] == "interior_window_boundary" for span in result.unresolved)


def test_same_interval_deduplicated_but_repeated_values_preserved():
    text = "aa007bb007cc"
    windows = [TextWindow(text[:9], 0, 9), TextWindow(text[1:], 1, len(text))]
    result = merge_window_spans(windows, [
        [dict(start=2, end=5, text="007", score=.5)],
        [dict(start=1, end=4, text="007", score=.9), dict(start=6, end=9, text="007", score=.8)],
    ])
    assert [(span["start"], span["end"], span["score"]) for span in result.spans] == [(2, 5, .9), (7, 10, .8)]
    assert not result.unresolved


def test_interior_edge_needs_complete_exact_interval_witness():
    text = "ab1234cdef"
    windows = [TextWindow(text[:6], 0, 6), TextWindow(text[1:], 1, len(text))]
    partial = dict(start=2, end=6, text="1234", score=.9)
    result = merge_window_spans(windows, [[partial], []])
    assert not result.spans and result.unresolved[0]["text"] == "1234"
    complete = dict(start=1, end=5, text="1234", score=.8)
    result = merge_window_spans(windows, [[partial], [complete]])
    assert result.spans[0]["score"] == .8 and not result.unresolved


def test_edge_eligibility_cannot_override_complete_old_observation():
    text = "ab1234cdef"
    windows = [TextWindow(text[:6], 0, 6), TextWindow(text[1:], 1, len(text))]
    edge = dict(start=2, end=6, text="1234", score=.99,
                purpose="auth", status="current", boundary_score=.98)
    complete = dict(start=1, end=5, text="1234", score=.02,
                    purpose="reset", status="old", boundary_score=.75)
    result = merge_window_spans(windows, [[edge], [complete]])
    assert result.spans == [{**complete, "start": 2, "end": 6}]
    assert not result.unresolved
    # Without a complete observation, the high score remains quarantined.
    result = merge_window_spans(windows, [[edge], []])
    assert not result.spans
    assert result.unresolved[0]["score"] == .99
    assert result.unresolved[0]["reason"] == "interior_window_boundary"


def test_global_byte_offsets_and_entire_overlong_candidate():
    text = "🙂ab１２３xyz"
    window = TextWindow(text, 0, len(text))
    source = SourceMetadata.from_text(text)
    start_byte, end_byte = source.byte_span(3, 6)
    decoded = DecodedSpan(start_byte, end_byte, 3, 6, "１２３", .7)
    result = merge_window_spans([window], [[decoded]])
    assert result.spans[0]["start_byte"] == start_byte
    windows = split_text("A" * 30, CharacterTokenizer(), 10, 3)
    result = merge_window_spans(windows, [[dict(start=0, end=len(w.text), text=w.text, score=.9)]
                                         for w in windows])
    assert not result.spans and len(result.unresolved) == len(windows)


def test_invalid_budgets_and_bad_source_never_silently_drop():
    with pytest.raises(WindowingError, match="overlap"):
        split_text("a" * 30, CharacterTokenizer(), 8, 8)
    with pytest.raises(WindowingError, match="special"):
        split_text("abc", CharacterTokenizer(2), 2, 0)
    with pytest.raises(ValueError, match="coverage"):
        merge_window_spans([TextWindow("ab", 0, 2), TextWindow("ef", 4, 6)], [[], []])
    with pytest.raises(ValueError, match="disagree"):
        merge_window_spans([TextWindow("abcd", 0, 4), TextWindow("XXef", 2, 6)], [[], []])
    with pytest.raises(ValueError, match="exact"):
        merge_window_spans([TextWindow("abcd", 0, 4)], [[dict(start=1, end=3, text="XX")]])
