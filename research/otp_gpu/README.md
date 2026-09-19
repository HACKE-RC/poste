# otpformer: GPU-first OTP specialist (generation 1)

Fresh campaign training a small, fast, GPU-first OTP extractor from scratch.
Started 2026-09-19. Supersedes nothing in `research/otp_specialist/` — that
directory is a read-only reference; its evidence contracts are inherited, its
artifacts are never used for training.

Documents:

- [DESIGN.md](DESIGN.md) — committed architecture, pretraining recipe,
  compression/parallelization plan, and benchmark plan.
- [dossier/](dossier/) — dated research dossiers with cited sources:
  extraction architectures (01), modern improvements (02), document
  extraction models (03), compression & parallelization (04).

Environment: Python 3.12+ via `uv`; CUDA PyTorch (torch 2.14.0+cu130).

```sh
uv sync --project research/otp_gpu --dev
uv run --project research/otp_gpu pytest research/otp_gpu/tests -q
uv run --project research/otp_gpu python -m otpformer.train \
  --output research/otp_gpu/runs/g1-canary-seed17 \
  --train-scenes 2000 --dev-scenes 128 --steps 300 --batch-size 8 --seed 17
```

Evidence contract: every run directory records `manifest.json` (config,
data/tokenizer/code hashes, param count, device), `trace.jsonl` (per-step
losses and dev metrics), dev predictions, and safetensors checkpoints.
Generated artifacts (`runs/`, `.venv/`, datasets) are gitignored. The frozen
challenge fixture and public benchmark datasets under
`research/otp_specialist/` are read-only and used for final evaluation only —
never for training, tokenizer fitting, or checkpoint/threshold selection.
Synthetic data only; no private mail.
