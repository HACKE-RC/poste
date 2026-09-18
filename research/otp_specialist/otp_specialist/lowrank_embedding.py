"""Bounded embedding-factorization harness; no optimizer or training launch.

Only Ettin's semantic lookup table is replaced. Runtime gathers low-rank rows
before projection; it never materializes the full vocabulary by hidden matrix.
Saved factors are a research artifact, not a production checkpoint format.
"""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path

import torch
from torch import nn


class LowRankEmbedding(nn.Module):
    """Trainable row factors and projection with a fixed original padding row."""

    def __init__(self, num_embeddings, embedding_dim, rank, padding_idx=None,
                 *, device=None, dtype=None):
        super().__init__()
        if not 1 <= rank <= embedding_dim or num_embeddings < 1:
            raise ValueError("Rank must be positive and at most embedding width")
        self.num_embeddings = num_embeddings
        self.embedding_dim = embedding_dim
        self.rank = rank
        self.rows = nn.Embedding(num_embeddings, rank, padding_idx=padding_idx,
                                 device=device, dtype=dtype)
        self.padding_idx = self.rows.padding_idx
        self.projection = nn.Linear(rank, embedding_dim, bias=False, device=device, dtype=dtype)
        self.register_buffer("padding_embedding", torch.zeros(
            embedding_dim if padding_idx is not None else 0, device=device, dtype=dtype))

    @classmethod
    def from_embedding(cls, embedding, rank, *, initialization="svd"):
        if not isinstance(embedding, nn.Embedding):
            raise TypeError("Expected an unmodified nn.Embedding")
        if embedding.max_norm is not None or embedding.scale_grad_by_freq or embedding.sparse:
            raise ValueError("Only dense, unnormalized embedding gradients are supported")
        weight = embedding.weight.detach()
        if not weight.is_floating_point() or not torch.isfinite(weight).all():
            raise ValueError("Embedding weights must be finite floating-point values")
        if initialization not in {"svd", "exact"}:
            raise ValueError("Initialization must be svd or exact")
        if initialization == "exact" and rank != embedding.embedding_dim:
            raise ValueError("Exact control requires rank equal to embedding width")
        if initialization == "svd" and rank > min(weight.shape):
            raise ValueError("SVD rank exceeds matrix dimensions")
        result = cls(embedding.num_embeddings, embedding.embedding_dim, rank,
                     embedding.padding_idx, device=weight.device, dtype=weight.dtype)
        with torch.no_grad():
            if initialization == "exact":
                result.rows.weight.copy_(weight)
                result.projection.weight.copy_(torch.eye(rank, device=weight.device, dtype=weight.dtype))
            else:
                # The split sqrt singular values balance factor magnitudes.
                # CPU float64 is retained for small numerical tests; half inputs
                # are promoted for the one-time decomposition only.
                work = weight if weight.dtype in {torch.float32, torch.float64} else weight.float()
                u, values, vh = torch.linalg.svd(work, full_matrices=False)
                scale = values[:rank].sqrt()
                result.rows.weight.copy_((u[:, :rank] * scale).to(weight.dtype))
                result.projection.weight.copy_((scale[:, None] * vh[:rank]).T.to(weight.dtype))
            if result.padding_idx is not None:
                result.padding_embedding.copy_(weight[result.padding_idx])
        return result

    def forward(self, input_ids):
        output = self.projection(self.rows(input_ids))
        if self.padding_idx is not None:
            # nn.Embedding freezes this row's gradient. Fixing its output also
            # prevents the shared projection from moving it during training.
            output = torch.where((input_ids == self.padding_idx)[..., None],
                                 self.padding_embedding, output)
        return output


def replace_ettin_embedding(model, rank, *, initialization="svd"):
    """Replace only the input module, retaining actual HF attention and heads."""
    if not hasattr(model, "backbone") or model.backbone.config.model_type != "modernbert":
        raise ValueError("This harness requires an Ettin/ModernBERT backbone")
    original = model.backbone.get_input_embeddings()
    replacement = LowRankEmbedding.from_embedding(original, rank, initialization=initialization)
    model.backbone.set_input_embeddings(replacement)
    return original, replacement


def _sha256(path):
    digest = hashlib.sha256()
    with Path(path).open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def _difference(original, changed):
    difference = (original.double() - changed.double()).abs()
    return {"max_abs_error": float(difference.max()) if difference.numel() else 0.0,
            "mean_abs_error": float(difference.mean()) if difference.numel() else 0.0,
            "relative_frobenius_error": float(torch.linalg.vector_norm(difference) /
                                              torch.linalg.vector_norm(original.double()).clamp_min(1e-12))}


def _outputs(model, batch):
    features = model.encode(batch)
    starts = torch.zeros((batch["input_ids"].shape[0], 1), dtype=torch.long)
    ends = batch["byte_mask"].sum(-1).clamp_min(1)[:, None]
    valid = batch["byte_mask"].any(-1)[:, None]
    classified = model.classify(features, starts, ends, valid)
    return {"boundary_logits": features.boundary_logits,
            "byte_features": features.byte_features,
            "projected_semantic": features.projected_semantic, **classified}


def inspect_checkpoint(checkpoint_directory, output, *, rank=96, threads=1):
    """Offline synthetic forward/gradient evidence; no data-set evaluation."""
    from .inference import load_checkpoint

    output, directory = Path(output), Path(checkpoint_directory)
    factor_path = output.with_suffix(".factors.pt")
    if output.exists() or factor_path.exists():
        raise FileExistsError("Refusing to overwrite experiment artifacts")
    if threads < 1:
        raise ValueError("threads must be positive")
    torch.set_num_threads(threads)
    source_hash = _sha256(directory / "best.pt")
    model, tokenizer, checkpoint = load_checkpoint(directory, "cpu")
    if checkpoint.get("model_kind") != "ettin":
        raise ValueError("Only the saved Ettin checkpoint is supported")
    model.requires_grad_(False)
    model.eval()
    original = model.backbone.get_input_embeddings()
    original_parameters = sum(p.numel() for p in model.parameters())
    groups = [
        [""],
        ["Login code: 004271. It expires shortly.", "🙂 Reset code A9X2; the earlier 112233 was cancelled."],
        ["認証コードは１２３４５６です。 e\u0301 [PAD]", ""],
        ["Account details remain unchanged. " * 95 + "Use 741852 to sign in."],
    ]
    batches = [tokenizer.encode_batch(group) for group in groups]
    with torch.no_grad():
        reference = [{key: value.detach().clone() for key, value in _outputs(model, batch).items()}
                     for batch in batches]

    def compare(label):
        results = []
        with torch.no_grad():
            for batch, expected in zip(batches, reference, strict=True):
                actual = _outputs(model, batch)
                if any(not torch.isfinite(value).all() for value in actual.values()):
                    raise ValueError(f"Non-finite {label} outputs")
                if label == "exact":
                    for key in expected:
                        torch.testing.assert_close(actual[key], expected[key], rtol=1e-5, atol=1e-6)
                results.append({"batch": int(batch["input_ids"].shape[0]),
                                "token_length": int(batch["input_ids"].shape[1]),
                                "byte_length": int(batch["byte_ids"].shape[1]),
                                "outputs": {key: {"shape": list(value.shape),
                                                  **_difference(expected[key], value)}
                                            for key, value in actual.items()}})
        return results

    _, exact = replace_ettin_embedding(model, original.embedding_dim, initialization="exact")
    exact_results = compare("exact")
    model.backbone.set_input_embeddings(original)
    del exact
    _, lowrank = replace_ettin_embedding(model, rank)
    rank_results = compare("lowrank")
    # Full matrix materialization is confined to this offline diagnostic.
    with torch.no_grad():
        reconstructed = lowrank(torch.arange(original.num_embeddings))
        weight_error = _difference(original.weight, reconstructed)
        del reconstructed
    gradient_outputs = _outputs(model, batches[1])
    loss = sum(value.square().mean() for key, value in gradient_outputs.items()
               if key in {"boundary_logits", "purpose_logits", "status_logits"})
    loss.backward()
    factor_gradients = {}
    for name, parameter in lowrank.named_parameters():
        grad = parameter.grad
        if grad is None or not torch.isfinite(grad).all() or not grad.count_nonzero():
            raise ValueError(f"Missing, zero, or nonfinite factor gradient: {name}")
        factor_gradients[name] = {"l2_norm": float(torch.linalg.vector_norm(grad)),
                                  "nonzero_elements": int(grad.count_nonzero())}
    unrelated = [name for name, parameter in model.named_parameters()
                 if parameter.grad is not None and id(parameter) not in {id(p) for p in lowrank.parameters()}]
    if unrelated:
        raise ValueError("Unexpected gradients outside embedding factors")
    if _sha256(directory / "best.pt") != source_hash:
        raise ValueError("Source checkpoint changed during inspection")
    output.parent.mkdir(parents=True, exist_ok=True)
    torch.save({"format": "research_lowrank_embedding_v1", "source_checkpoint_sha256": source_hash,
                "rank": rank, "num_embeddings": original.num_embeddings,
                "embedding_dim": original.embedding_dim, "padding_idx": original.padding_idx,
                "state_dict": lowrank.state_dict()}, factor_path)
    report = {
        "scope": "CPU synthetic correctness and gradient probe; no training, accuracy evaluation, or latency claim",
        "checkpoint_sha256": source_hash, "checkpoint_step": checkpoint["step"],
        "module_sha256": _sha256(__file__), "torch_version": torch.__version__, "threads": threads,
        "rank": rank, "initialization": "float32 deterministic torch.linalg.svd, full_matrices=False",
        "parameters_before": original_parameters,
        "parameters_after": sum(p.numel() for p in model.parameters()),
        "factor_parameters": sum(p.numel() for p in lowrank.parameters()),
        "original_embedding_bytes": original.weight.numel() * original.weight.element_size(),
        "factor_tensor_bytes": sum(p.numel() * p.element_size() for p in lowrank.parameters()),
        "padding_buffer_bytes": lowrank.padding_embedding.numel() * lowrank.padding_embedding.element_size(),
        "weight_reconstruction": weight_error, "full_rank_control": exact_results,
        "rank_forward": rank_results, "factor_gradients": factor_gradients,
        "source_unchanged": True, "unrelated_gradients": unrelated,
        "factors_file": str(factor_path), "factors_sha256": _sha256(factor_path),
        "forward_operation": "Gather low-rank rows, project selected rows, restore constant padding vector",
    }
    output.write_text(json.dumps(report, indent=2) + "\n")
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkpoint", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--rank", type=int, default=96)
    parser.add_argument("--threads", type=int, default=1)
    args = parser.parse_args()
    report = inspect_checkpoint(args.checkpoint, args.output, rank=args.rank, threads=args.threads)
    print(json.dumps({key: report[key] for key in ("parameters_before", "parameters_after", "rank",
                                                   "weight_reconstruction", "source_unchanged")}, indent=2))


if __name__ == "__main__":
    main()
