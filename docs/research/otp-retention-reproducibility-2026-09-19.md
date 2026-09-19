# Retention experiment: gradient reproducibility

The failed V6 zero-retention check remains a failure. A separate diagnostic found that repeated execution of the historical function itself produces different gradients under the recorded ordinary CUDA settings. With the declared deterministic settings, the historical and refactored functions matched exactly on the tested batches. This supports new deterministic controls; it does not justify replacing the failed exact check with a tolerance.

V6 stopped after its two four-update zero-retention canaries. Independent comparison of their saved checkpoints against V5 confirmed identical initial tensors and sampling orders, with all 49 frozen tensors unchanged. Final tensors differed in 14 tensors for the old-data arm and 13 for the teacher arm; the largest differences were `9.09e-7` and `3.32e-7`, respectively. No full retention profile ran.

The [prospective diagnostic](../../research/otp_specialist/experiments/encoder_retention_v6_reproducibility_diagnostic.json) used each arm’s first scheduled training batch: 12 common and four auxiliary documents. Each fresh process ran three interleaved repeats of the historical function, extracted alone from commit `761b703`, and the current refactor. Every call restored the original model, reset seed 17, and used the same dropout and input order. Both processes completed all 12 forward/backward calls without an optimizer or parameter update.

| Mode and training arm | Exact gradient comparisons | Largest absolute gradient difference |
|---|---:|---:|
| Ordinary CUDA, old-data control | 0/15 | `8.73e-10` |
| Ordinary CUDA, teacher | 0/15 | `1.62e-7` |
| Deterministic, old-data control | 15/15 | `0` |
| Deterministic, teacher | 15/15 | `0` |

Each row contains three within-legacy, three within-refactor, and nine between-function comparisons. Losses and recorded pre-forward, post-forward, and post-backward CPU/CUDA RNG hashes matched in all 60 comparisons. An independent CPU recount verified all 24 gradient files, all 432 parameter-gradient hashes, the pairwise results, scheduled source IDs, and input/source/checkpoint/tokenizer hashes. The harness asserted that all 67 model tensors remained original after every backward pass. Per-call model snapshots and raw RNG state tensors were not saved, so the independent recount checks those assertions and RNG hashes rather than reconstructing them from separate state files. [Compact evidence](../../research/otp_specialist/evidence/encoder-retention-v6-reproducibility-diagnostic.json)

The deterministic package enabled deterministic algorithms, set `CUBLAS_WORKSPACE_CONFIG=:4096:8`, and enabled deterministic cuDNN with benchmarking off. Both modes used FP32, TF32 off, highest matmul precision, and one CPU thread on the same RTX 4070 Laptop GPU. These results do not isolate a particular kernel or prove reproducibility across other inputs, hardware, or optimizer trajectories. They make no extraction-quality or speed claim.

The separately declared [V6b protocol](../../research/otp_specialist/experiments/encoder_retention_v6b.json) therefore includes contemporary deterministic no-retention controls for both data arms and retains an exact four-update base-versus-inactive-extension gate. V5 remains a historical comparison, not the zero-retention cell of that factorial experiment. V6b results are outside this diagnostic.
