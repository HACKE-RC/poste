"""Explicitly built, opt-in native Viterbi; importing never invokes a compiler.

Build: uv run --project research/otp_specialist python -m otp_specialist.native_decoding --build
Use: POSTE_OTP_DECODER=native (the default decoder remains Python).
ctypes.CDLL releases the GIL during the C++ recurrence; array preparation and
downstream span construction still run in Python. No device-specific ISA is used.
"""

from __future__ import annotations

import argparse
import ctypes
from functools import lru_cache
import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
import tempfile

import numpy as np

from .tokenization import SourceMetadata


SOURCE = Path(__file__).with_name("native") / "viterbi.cpp"
BUILD_COMMAND = ("uv run --project research/otp_specialist python "
                 "-m otp_specialist.native_decoding --build")


def _artifact_path() -> Path:
    digest = hashlib.sha256(SOURCE.read_bytes()).hexdigest()[:20]
    return Path(__file__).resolve().parents[1] / "artifacts" / "native-decoder" / digest / "viterbi.so"


def library_path() -> Path:
    """Return the built library for provenance; fail clearly, never build implicitly."""
    path = _artifact_path()
    if not path.is_file():
        raise RuntimeError(f"Native OTP decoder was selected but is not built. Run: {BUILD_COMMAND}")
    return path


def build() -> Path:
    """Compile only on explicit request; atomically publish under ignored artifacts."""
    target = _artifact_path()
    target.parent.mkdir(parents=True, exist_ok=True)
    compiler = shlex.split(os.environ.get("CXX", "c++"))
    if not compiler:
        raise RuntimeError("CXX must identify a C++ compiler")
    with tempfile.TemporaryDirectory(prefix="build-", dir=target.parent) as temporary:
        output = Path(temporary) / target.name
        command = [*compiler, "-std=c++17", "-O3", "-fPIC", "-shared",
                   "-fno-fast-math", "-ffp-contract=off", str(SOURCE), "-o", str(output)]
        subprocess.run(command, check=True, capture_output=True, text=True)
        output.replace(target)
    provenance = {
        "source_sha256": hashlib.sha256(SOURCE.read_bytes()).hexdigest(),
        "binary_sha256": hashlib.sha256(target.read_bytes()).hexdigest(),
        "command": command, "abi": 1,
        "compiler": subprocess.check_output([*compiler, "--version"], text=True).splitlines()[0],
    }
    target.with_suffix(".build.json").write_text(json.dumps(provenance, indent=2) + "\n")
    _load_library.cache_clear()
    return target


@lru_cache(maxsize=1)
def _load_library():
    path = library_path()
    if not path.is_file():
        raise RuntimeError(f"Native OTP decoder was selected but is not built. Run: {BUILD_COMMAND}")
    try:
        library = ctypes.CDLL(str(path))  # CDLL, not PyDLL: release the GIL.
        library.poste_otp_decoder_abi.argtypes = []
        library.poste_otp_decoder_abi.restype = ctypes.c_int
        if library.poste_otp_decoder_abi() != 1:
            raise RuntimeError("Native OTP decoder ABI mismatch; rebuild the decoder")
        library.poste_otp_viterbi.argtypes = [
            ctypes.POINTER(ctypes.c_double), ctypes.POINTER(ctypes.c_uint8),
            ctypes.c_size_t, ctypes.POINTER(ctypes.c_uint8),
        ]
        library.poste_otp_viterbi.restype = ctypes.c_int
    except (OSError, AttributeError) as error:
        raise RuntimeError(f"Cannot load native OTP decoder; rebuild with: {BUILD_COMMAND}") from error
    return library


def viterbi(scores: np.ndarray, metadata: SourceMetadata) -> np.ndarray:
    """Validate and retain contiguous arrays throughout the synchronous FFI call."""
    size = len(metadata.utf8_bytes)
    scores = np.asarray(scores)
    if scores.ndim != 2 or scores.shape[1] != 5 or scores.shape[0] < size:
        raise ValueError("Native Viterbi scores must cover source bytes with five states")
    if not np.issubdtype(scores.dtype, np.number) or np.iscomplexobj(scores):
        raise ValueError("Native Viterbi scores must contain real numbers")
    row = np.ascontiguousarray(scores[:size], dtype=np.float64)
    if not row.flags.aligned:
        row = row.copy(order="C")
    if not np.isfinite(row).all():
        raise ValueError("Boundary logits must be finite")
    if len(metadata.byte_to_char) != size + 1:
        raise ValueError("Source endpoint metadata does not cover every byte")
    endpoints = np.ascontiguousarray(np.asarray(metadata.byte_to_char) >= 0, dtype=np.uint8)
    if not endpoints[0] or not endpoints[-1]:
        raise ValueError("Source document edges must be Unicode character boundaries")
    path = np.empty(size, dtype=np.uint8)
    # Local references retain all buffers while CDLL releases the GIL. The C++
    # function has no shared mutable state and never writes to either input.
    status = _load_library().poste_otp_viterbi(
        row.ctypes.data_as(ctypes.POINTER(ctypes.c_double)),
        endpoints.ctypes.data_as(ctypes.POINTER(ctypes.c_uint8)), size,
        path.ctypes.data_as(ctypes.POINTER(ctypes.c_uint8)),
    )
    if status == 2:
        raise MemoryError("Native OTP decoder could not allocate backpointers")
    if status:
        raise RuntimeError(f"Native OTP decoder failed with status {status}")
    return path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--build", action="store_true", help="Explicitly compile the optional decoder")
    args = parser.parse_args()
    if not args.build:
        parser.error("Use --build to compile; importing this module does not compile")
    print(build())


if __name__ == "__main__":
    main()
