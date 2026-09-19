# Local OTP specialist training

This research package trains a small, source-exact OTP extractor on synthetic email scenes. It is separate from Poste's active GLiNER runtime. See [the experiment contract](EXPERIMENT.md) and [architecture design](../../docs/research/otp-specialist-design-2026-09-19.md). No deployment-quality claim follows from synthetic training or development scores.

The latest completed [semantic transfer study](../../docs/research/otp-semantic-otp-transfer-2026-09-19.md) compares identical OTP training after clean versus NLI-pretrained encoders. Natural-development exact actions improve from 88 to 93/120, chiefly through fewer false accepts; positive correctness stays 56/72 and all arms fail complete status correctness on 148 paired composition cases. The report includes independently recounted outputs, native-NLI retention and training-coverage limitations. The [retained-verifier and replay options](../../docs/research/otp-transfer-retention-options-2026-09-19.md) are separate research hypotheses. GPU transfer quality remains the priority; the CPU export examples below describe earlier baselines.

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

Inference now scans the complete normalized input in overlapping windows and validates every returned source span. This prevents silent truncation; it does not solve distant semantic relations between windows. Final calibration and adoption checks remain required before replacing the product extractor.

The isolated CPU research worker needs only ONNX Runtime, NumPy, and Tokenizers:

```sh
uv sync --project research/otp_specialist/runtime --frozen
uv run --project research/otp_specialist/runtime --frozen python \
  research/otp_specialist/runtime/worker.py \
  --export research/otp_specialist/runs/scratch192-full-v1-seed17/onnx \
  --variant int8 --threshold 0.5
```

Supply one JSON object per line, such as `{"text":"Your verification code is 004219."}`. It retains the model between requests and returns exact Unicode source offsets. The threshold above is experimental: a score is not a calibrated probability. The worker defaults to FP32; every quantized checkpoint needs its own quality validation. Input is neither logged nor persisted. Model bundles are local generated artifacts and are not included in Git.

English is the first release benchmark. Source handling and the byte-boundary path preserve UTF-8, and eligibility labels do not depend on English spellings. Additional languages need separately sourced training, calibration, and evaluation with explicit language metadata; Unicode code-value tests alone do not establish multilingual language understanding. The pretrained English encoder is a comparison arm, not a requirement for future language support.

See [CPU parallelism measurements](../../docs/research/otp-inference-parallelism-2026-09-19.md) for latency versus throughput and [the next architecture proposal](../../docs/research/otp-next-architecture-2026-09-19.md) for the remaining semantic limitations.
