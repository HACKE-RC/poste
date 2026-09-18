# Local OTP specialist training

This research package trains a small, source-exact OTP extractor on synthetic email scenes. It is separate from Poste's active GLiNER runtime. See [the experiment contract](EXPERIMENT.md) and [architecture design](../../docs/research/otp-specialist-design-2026-09-19.md). No deployment-quality claim follows from synthetic training or development scores.

Use Python 3.12 and `uv`. The locked research environment includes CUDA PyTorch for the local training GPU; inference export targets CPU. The existing production runtime retains its separate dependency lock.

```sh
uv sync --project research/otp_specialist
mkdir -p research/otp_specialist/artifacts
go build -o research/otp_specialist/artifacts/otp-normalize ./cmd/otp-normalize
uv run --project research/otp_specialist python -m otp_specialist.data \
  --output research/otp_specialist/artifacts/dataset-v1 \
  --train-scenes 20000 --seed 17 \
  --normalizer research/otp_specialist/artifacts/otp-normalize
uv run --project research/otp_specialist python -m otp_specialist.train \
  --data research/otp_specialist/artifacts/dataset-v1 \
  --output research/otp_specialist/runs/scratch192-canary-seed17 \
  --train-limit 8000 --dev-limit 256 --epochs 3 --batch-size 32 --seed 17
```

Every run gets a new output directory. Training reads only train/development files, fits the tokenizer only on training text, and records source/data/tokenizer hashes, configuration, learning traces, development predictions, and the selected checkpoint. Outputs, binary weights, generated datasets, and virtual environments are ignored. Small committed fixtures are entirely synthetic.

```sh
uv run --project research/otp_specialist --with pytest pytest research/otp_specialist/tests -q
go test -race ./...
go vet ./...
```

The independent challenge fixture is frozen for final evaluation; it must not be read by training, used to fit the tokenizer, or used for model/threshold selection. Its provenance and preprocessing limitations are documented in `EXPERIMENT.md`. The generated families share vocabulary and grammar. Exact split checks do not demonstrate semantic independence or broad real-email coverage.

Initial inference supports complete short messages up to the configured context, with no silent truncation. Windowed long-message processing, final export calibration, and adoption checks remain required before replacing the product extractor.
