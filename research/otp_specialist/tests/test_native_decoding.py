"""Optional native decoder parity: explicitly build first, never during import."""

from concurrent.futures import ThreadPoolExecutor
from dataclasses import replace
import os
import subprocess
import sys

import numpy as np
import pytest

from otp_specialist.decoding import _viterbi, decode_spans
from otp_specialist import native_decoding
from otp_specialist.tokenization import SourceMetadata


@pytest.fixture
def native():
    try:
        native_decoding.library_path()
    except RuntimeError:
        pytest.skip("Optional decoder not built; run python -m otp_specialist.native_decoding --build")
    return native_decoding.viterbi


def test_random_unicode_and_tied_paths_exactly_match_python(native):
    random = np.random.default_rng(817)
    alphabet = np.array(list("aé🙂碼１２٣\n\t́"))
    texts = ["", "a", "é", "🙂", "碼１２٣", "á"]
    texts += ["".join(random.choice(alphabet, size=n)) for n in (2, 7, 31, 128, 512)]
    for text in texts:
        metadata = SourceMetadata.from_text(text)
        size = len(metadata.utf8_bytes)
        cases = [np.zeros((size, 5)), np.ones((size, 5))]
        cases += [random.normal(size=(size, 5)) for _ in range(8)]
        # Integer scores produce many ties beyond the trivial all-zero case.
        cases += [random.integers(-2, 3, size=(size, 5)).astype(float) for _ in range(8)]
        for scores in cases:
            expected = _viterbi(scores, metadata)
            actual = native(scores, metadata)
            assert actual.dtype == np.uint8
            np.testing.assert_array_equal(actual, expected)


def test_noncontiguous_inputs_and_complete_span_confidence_parity(native, monkeypatch):
    metadata = [SourceMetadata.from_text("🙂 １２３ abc"), SourceMetadata.from_text("")]
    size = len(metadata[0].utf8_bytes)
    random = np.random.default_rng(19)
    logits = random.normal(size=(2, size, 10))[:, :, ::2]
    assert not logits.flags.c_contiguous
    np.testing.assert_array_equal(native(logits[0], metadata[0]), _viterbi(logits[0], metadata[0]))
    unaligned = np.ndarray((size, 5), dtype=np.float64,
                           buffer=bytearray(size * 5 * 8 + 1), offset=1)
    unaligned[:] = logits[0]
    assert not unaligned.flags.aligned
    np.testing.assert_array_equal(native(unaligned, metadata[0]), _viterbi(unaligned, metadata[0]))
    monkeypatch.setenv("POSTE_OTP_DECODER", "python")
    expected = decode_spans(logits, metadata)
    monkeypatch.setenv("POSTE_OTP_DECODER", "native")
    assert decode_spans(logits, metadata) == expected


def test_concurrent_calls_are_independent_and_preserve_inputs(native):
    metadata = SourceMetadata.from_text("🙂 repeated 007 / １２３\n" * 20)
    random = np.random.default_rng(73)
    inputs = [random.normal(size=(len(metadata.utf8_bytes), 5)) for _ in range(16)]
    saved = [scores.copy() for scores in inputs]
    expected = [_viterbi(scores, metadata) for scores in inputs]
    with ThreadPoolExecutor(max_workers=4) as pool:
        actual = list(pool.map(lambda scores: native(scores, metadata), inputs))
    for original, scores, wanted, observed in zip(saved, inputs, expected, actual, strict=True):
        np.testing.assert_array_equal(original, scores)
        np.testing.assert_array_equal(observed, wanted)


def test_validation_before_ffi(native):
    metadata = SourceMetadata.from_text("🙂")
    with pytest.raises(ValueError, match="cover"):
        native(np.zeros((3, 5)), metadata)
    with pytest.raises(ValueError, match="finite"):
        native(np.full((4, 5), np.nan), metadata)
    with pytest.raises(ValueError, match="real numbers"):
        native(np.zeros((4, 5), dtype=np.complex128), metadata)
    with pytest.raises(ValueError, match="endpoint"):
        native(np.zeros((4, 5)), replace(metadata, byte_to_char=(0, 1)))


def test_explicit_missing_library_failure_and_unknown_backend(monkeypatch, tmp_path):
    metadata = SourceMetadata.from_text("a")
    native_decoding._load_library.cache_clear()
    monkeypatch.setattr(native_decoding, "library_path", lambda: tmp_path / "absent.so")
    monkeypatch.setenv("POSTE_OTP_DECODER", "native")
    with pytest.raises(RuntimeError, match="selected but is not built"):
        decode_spans(np.zeros((1, 1, 5)), [metadata])
    monkeypatch.setenv("POSTE_OTP_DECODER", "invalid")
    with pytest.raises(ValueError, match="POSTE_OTP_DECODER"):
        decode_spans(np.zeros((1, 1, 5)), [metadata])


def test_import_does_not_compile_or_import_torch():
    environment = dict(os.environ, POSTE_OTP_DECODER="native")
    subprocess.run([sys.executable, "-c", """
import subprocess, sys
def prohibited(*args, **kwargs):
    raise AssertionError('Import attempted to invoke a compiler')
subprocess.run = prohibited
import otp_specialist.decoding
import otp_specialist.native_decoding
assert 'torch' not in sys.modules
"""], check=True, env=environment)
