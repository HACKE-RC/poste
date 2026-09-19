"""Measure compatibility of OTP-adapted encoders with their frozen NLI heads.

A decline is loss of the original readout's behavior, not proof that all semantic
information was erased: the representation may have rotated. No probe fitting,
checkpoint selection, or OTP prediction is performed here.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path

import torch

from .experiment import code_state, read_rows, sha256, write_json
from .pretrained import EttinTokenizer
from .semantic_nli_train import NLIModel, evaluate

PROJECT = Path(__file__).resolve().parents[1]
ARMS = ("uniform", "softmax")


def transplant(reference, adapted):
    if (reference.get("model_kind") != "semantic_nli_v1" or
            reference.get("label_order") != ["entailment", "neutral", "contradiction"] or
            adapted.get("model_kind") != "ettin"):
        raise ValueError("Unexpected model identity or NLI label order")
    if reference["backbone_config"] != adapted["model_config"]["hf_config"]:
        raise ValueError("Encoder configurations differ")
    original = reference["model_state"]
    backbone = {k: v for k, v in adapted["model_state"].items() if k.startswith("backbone.")}
    if set(backbone) != {k for k in original if k.startswith("backbone.")}:
        raise ValueError("Encoder state keys differ")
    for key, value in backbone.items():
        if (value.shape != original[key].shape or value.dtype != original[key].dtype
                or not bool(torch.isfinite(value).all())):
            raise ValueError(f"Invalid adapted tensor: {key}")
    # Preserve every original verifier tensor verbatim, discard all OTP heads.
    return {**original, **backbone}


def run(protocol_path, output):
    if output.exists() or not torch.cuda.is_available():
        raise ValueError("Require new output and CUDA; no CPU model calls")
    protocol = json.loads(protocol_path.read_text())
    nli, transfer = (PROJECT / protocol[k] for k in ("nli_run", "transfer_run"))
    completions = {root: json.loads((root / "completion.json").read_text()) for root in (nli, transfer)}
    if not all(c.get("complete") is True for c in completions.values()):
        raise ValueError("Both source experiments must be complete")
    frozen = {str(protocol_path): sha256(protocol_path)}
    for root, completion in completions.items():
        frozen[str(root / "completion.json")] = sha256(root / "completion.json")
        for alignment in ARMS:
            name = (alignment if root == nli else "nli_" + alignment) + "/final.pt"
            frozen[str(root / name)] = completion["artifacts"][name]
    data = PROJECT / protocol["dev"]["path"]
    frozen[str(data)] = protocol["dev"]["sha256"]
    # Snapshot the exact existing NLI evaluator dependency closure as well.
    frozen[str(nli / "config.json")] = completions[nli]["artifacts"]["config.json"]
    sources = json.loads((nli / "config.json").read_text())["source_sha256"]
    frozen.update({str(Path(__file__).with_name(name)): digest for name, digest in sources.items()})
    frozen[str(Path(__file__))] = sha256(Path(__file__))
    def verify():
        for name, digest in frozen.items():
            if sha256(name) != digest:
                raise ValueError(f"Frozen input changed: {name}")
    verify()
    rows = read_rows(data)
    if len(rows) != protocol["dev"]["rows"]:
        raise ValueError("Diagnostic row count changed")
    tokenizer = EttinTokenizer.load(PROJECT / protocol["tokenizer_path"])
    for path in (PROJECT / protocol["tokenizer_path"]).rglob("*"):
        if path.is_file(): frozen[str(path)] = sha256(path)
    output.mkdir(parents=True)
    write_json(output / "config.json", {"protocol": protocol, "input_sha256": frozen,
        "code_state": code_state(), "cpu_model_calls": 0,
        "interpretation": "Frozen readout compatibility; not a retrained probe or proof of information erasure."})
    results = {}
    for alignment in ARMS:
        reference = torch.load(nli / alignment / "final.pt", map_location="cpu", weights_only=True)
        adapted = torch.load(transfer / ("nli_" + alignment) / "final.pt", map_location="cpu", weights_only=True)
        if reference["head_config"]["alignment"] != alignment or adapted["transfer_arm"] != "nli_" + alignment:
            raise ValueError("Checkpoint arm identity differs")
        model = NLIModel(reference["backbone_config"], reference["head_config"])
        model.load_state_dict(transplant(reference, adapted), strict=True)
        model.cuda()
        path = output / alignment
        path.mkdir()
        results[alignment] = evaluate(model, rows, path, pad_id=tokenizer.pad_token_id,
                                      cap=512, batch_size=32)
        print(json.dumps({"arm": alignment, **results[alignment]}), flush=True)
        del model, reference, adapted
    verify()
    write_json(output / "results.json", results)
    complete = {"complete": not any(r["errors"] for r in results.values()),
                "cpu_model_calls": 0, "source_inputs_unchanged": True,
                "artifacts": {str(p.relative_to(output)): sha256(p) for p in output.rglob("*") if p.is_file()}}
    write_json(output / "completion.json", complete)
    if not complete["complete"]:
        raise RuntimeError("Probe contains unscored attempts")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--protocol", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists(): parser.error("Output exists; preserve completed attempts")
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.set_float32_matmul_precision("highest")
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    try:
        run(args.protocol.resolve(), args.output.resolve())
    except Exception as exc:
        if args.output.exists():
            write_json(args.output / "failure.json", {"complete": False, "error": f"{type(exc).__name__}: {exc}"})
        raise


if __name__ == "__main__":
    main()
