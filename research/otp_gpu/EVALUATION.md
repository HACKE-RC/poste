# otpformer-g1 external benchmark evaluation (v1)

Date: 2026-09-19. Frozen checkpoint evaluation only — no training, threshold search, or checkpoint selection on any of these inputs. Threshold fixed at 0.5 per the campaign selection contract. All datasets read-only; all attempted examples preserved in denominators (0 processing failures occurred).

## Model under test

| Field | Value |
| --- | --- |
| Run | `runs/g1-small-full-v1-seed17` |
| Checkpoint sha256 | `e7f25ad67af6d719…` (checkpoint-best.safetensors, selected by dev exact-action 0.734) |
| Tokenizer sha256 | `85127bb0d27db80d…` (fitted on training split only) |
| Parameters | 8,362,112 (6 layers, width 256, GEGLU-512, byte-fallback BPE 8,192) |
| Training | from scratch, 20,000 synthetic scenes, 3,000 steps, WSD LR, BF16, RTX 4070 Laptop |
| Code | git commit of run manifest (`1ae7e08c…`); evaluator is `otpformer/public_eval.py` |
| Precision | FP32 |

Baseline numbers are the prior campaign's frozen evidence (`research/otp_specialist/evidence/public-specialist-results.json`, `public-nine-model-comparison-v2.json`, `binding-graph-v11-results.json`), recorded on the same inputs at threshold 0.5. Paired per-example artifacts: g1 predictions at `runs/public-eval-v1/*.predictions.jsonl`; prior per-example predictions at `research/otp_specialist/runs/public-benchmark-v1/<model>/<dataset>.jsonl` (read-only).

## Results

### alusci SMS transfer set (10,000 rows; sha256 `42af4e41…`)

| Model | Exact-action | Code F1 | No-code FP rate |
| --- | ---: | ---: | ---: |
| **gliner-original (incumbent)** | **0.9205** | **0.9577** | 0.787 |
| ettin17m-full-v2 | 0.8961 | 0.9452 | 1.000 |
| gliner-adapted | 0.7766 | 0.8656 | 0.427 |
| **otpformer-g1** | **0.7684** | **0.8606** | **0.464** |
| scratch192-full-v1 | 0.7146 | 0.8335 | 0.997 |
| scratch256-full-v2 | 0.4528 | 0.5796 | 0.244 |
| scratch192-full-v2 | 0.3900 | 0.5363 | 0.626 |
| scratch192-kd-v2 | 0.3472 | 0.4821 | 0.559 |

### email-intent negative set (100 no-code rows; sha256 `ac41827a…`)

| Model | Correct (abstain) | No-code FP rate |
| --- | ---: | ---: |
| gliner-adapted | 98 | 0.02 |
| ettin17m-full-v2 | 94 | 0.06 |
| scratch192-kd-v2 | 92 | 0.08 |
| **otpformer-g1** | **91** | **0.09** |
| scratch256-full-v2 | 88 | 0.12 |
| gliner-original | 84 | 0.16 |
| scratch192-full-v2 | 84 | 0.16 |
| scratch192-full-v1 | 39 | 0.61 |

### react-email set (3 rows; sha256 `f3f2bb17…`)

| Model | Correct actions |
| --- | ---: |
| gliner-original | 2 / 3 |
| scratch192-full-v1, scratch256-full-v2, scratch192-kd-v2 | 1 / 3 |
| **otpformer-g1** | **0 / 3** |
| ettin17m-full-v2, gliner-adapted, scratch192-full-v2 | 0 / 3 |

### Independent challenge fixture (80 rows; sha256 `b050c5c5…615527` — matches the frozen hash in `research/otp_specialist/EXPERIMENT.md`)

| Model | Exact actions |
| --- | ---: |
| binding-graph v11 predicted (prior campaign best) | 42 / 80 |
| binding-graph v11 shuffle | 41 / 80 |
| **otpformer-g1** | **35 / 80 (0.4375; code F1 0.3810; no-code FP rate 0.410)** |
| binding-graph v11 control | 28 / 80 |

## GPU latency and throughput (target GPU: RTX 4070 Laptop, 8 GB)

Measured separately from quality, warmed workloads (20-message warmup excluded), 80-message sample from the challenge fixture, sequential single requests; fresh-process startup separate. Full record: `runs/public-eval-v1/inference-metrics.json`.

| Metric | Value |
| --- | ---: |
| Startup: model load | 0.256 s |
| Startup: first forward | 0.566 s |
| Latency p50 | 3.83 ms |
| Latency p95 | 6.24 ms |
| Latency mean / min / max | 3.9 / 3.1 / 9.9 ms |
| Throughput (sequential, warmed) | 265.7 messages/s |

Context: the incumbent GLiNER2.5-small is 74M parameters (~9× g1's 8.36M) and prior campaign CPU measurements were in the tens-of-ms range; g1's GPU-first single-forward design delivers single-digit-ms latency. No CPU or ONNX claim is made this generation.

## Verdict (honest-target clause)

g1 does **not** beat every baseline on every benchmark, and does not beat the incumbent head-to-head:

- alusci: g1 0.7684 vs gliner-original 0.9205 (−15.2 pts), vs gliner-adapted 0.7766 (−0.8 pts). g1 beats all four prior scratch/KD specialist arms.
- email-intent: g1 0.91 vs gliner-adapted 0.98 (−7); within 3 of ettin17m (0.94).
- react-email: g1 0/3 vs gliner-original 2/3. Only 3 rows; directional only.
- challenge: g1 35/80 vs prior campaign best 42/80 (−8.75 pts).

Failure modes (from `runs/public-eval-v1/*.predictions.jsonl`):

1. **Recall gap on unfamiliar surface forms** — 1,852 false-negative codes on alusci concentrated in templates absent from the synthetic generator (e.g. `otp_login` phrasing differs from train families); the generator families do not cover public-template diversity.
2. **Status/purpose confusion under compositional wording** — challenge picker errors (13 wrong pickers) show weak multi-code binding, the same limitation the prior campaign's binding-graph line attacked.
3. **No-code discipline is mid-pack** — 0.464 false-positive rate on alusci negatives; better than the incumbent (0.787) but far from gliner-adapted (0.427) and scratch256 (0.244).

Per the campaign contract, these results are reported as-is. No test-set retuning was performed. Next-step options (user decision): teacher-generated data via AWS Bedrock to cover public-template diversity (declared arm, not yet run); multi-code binding curriculum; capacity scale-up to g1-base; or stop the GPU-first line here.
