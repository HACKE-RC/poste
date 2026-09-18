# Trained OTP specialist: results and remaining limits

Local training, export, and CPU measurements are complete for the first model family. No replacement has been adopted in Poste. Public-data evaluation is in progress under a [fixed comparison contract](../../research/otp_specialist/PUBLIC_BENCHMARK.md). These results do not establish a universally best OTP model.

## What was actually trained

The small model is a randomly initialized bidirectional semantic encoder plus a full-byte boundary path and cached candidate purpose/status heads. All positions within an encoder layer are processed together. Classification reuses encoded features; it does not rerun the encoder for each candidate or generate the code one character at a time. Output is always copied from a validated source interval.

The principal candidate has 3,417,936 parameters. A larger control has 4,802,256. The pretrained control adds equivalent task heads to the pinned Ettin encoder, totaling 16,865,232 parameters. The original and task-adapted GLiNER controls have approximately 74M parameters. Training happened locally on an RTX 4070 Laptop GPU; the largest measured allocated training memory in these runs was approximately 1.61 GB for adapted GLiNER. No cloud training was necessary for this phase.

Training uses exact byte boundaries, seven purposes, and four textual-validity states. Eligible output requires an authentication/reset/transaction purpose and current textual status. The ranking score combines boundary confidence, eligible-purpose probability, and current-status probability. It is not a calibrated probability that copying is safe.

## Development quality

The separately authored natural-language development set contains 120 messages: 55 single-code actions, 17 pickers, and 48 no-result actions. Its 60 paired families share an author, so it is diagnostic development evidence, not 120 independent samples of deployed mail. Twelve messages require multiple windows. Labels and normalization were audited before model inference.

| Model | Training views | Parameters | Correct actions / 120 | Code F1 | Wrong single-copy actions | False positives / 48 no-code messages |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Scratch192 V1 | 80,000 | 3.42M | 71 | .743 | 24 | 26 |
| Scratch192 V2 | 80,000 | 3.42M | 80 | .770 | 16 | 13 |
| Scratch256 V2 | 80,000 | 4.80M | 78 | .736 | 15 | 11 |
| Purpose-distilled scratch192 V2 | 80,000 | 3.42M | 80 | .765 | 15 | 12 |
| Pretrained Ettin + task heads V2 | 80,000 | 16.87M | 89 | .806 | 16 | 17 |
| Original GLiNER, production purpose filter | No task adaptation here | 73.88M | 78 | .774 | 27 | 27 |
| Adapted GLiNER, production purpose filter | 8,000 | 73.88M | 80 | .688 | 11 | 8 |

All specialist results use the fixed experimental threshold 0.5. GLiNER uses its existing extraction threshold and production filter. Different data exposure and a single training seed prevent attributing these differences solely to architecture. A higher overall action score does not necessarily mean fewer incorrect copied codes; both must be reported.

The distinction from generated development is large. Scratch V1 scored 1,022/1,024 on held-out generator families but only 71/120 here. The adapted GLiNER canary scored 256/256 extraction-only and 255/256 with the purpose filter on its generated development set. High template-generator accuracy did not establish broad language understanding.

Purpose distillation ran for all 7,500 updates; all 339,360 gold-span exposures passed the teacher/gold agreement filter. Its lack of exact-action gain is therefore not explained by a disabled or entirely masked loss. This narrow experiment distilled purpose probabilities only, not validity, boundary, hidden-feature, or relation targets. It does not rule out more informative distillation. Teacher construction also changes the subsequent random-number stream, so this is not a perfectly paired dropout experiment.

## Error evidence changes the next architecture

The scratch V2 model proposes exact spans for 89/91 eligible values. Of its 40 wrong actions, 38 already have the necessary exact candidates. Most remaining work is deciding whether a proposed value is actually usable. Explicitly old, example, and uncertain codes are common errors, and many wrong acceptances already score above .99. Raising a confidence threshold cannot repair missing understanding.

Long messages expose a specific information limit: a revocation sentence can be roughly 5,700 characters away from the code. The current local classifier never sees both in one window. Taking the largest local score after scanning every window preserves coverage but cannot infer that relation.

The [next architecture proposal](otp-next-architecture-2026-09-19.md) therefore keeps parallel local encoders and source-exact proposals, then adds a small final encoder over candidate vectors and evidence summaries from every window. Training must move validity evidence across windows and preserve the distinction between whole-message labels and unsupported local crops. This module is proposed, not implemented or validated.

## Deployment and parallelism

The persistent research worker loads local ONNX graphs and the saved tokenizer with NumPy and ONNX Runtime. It imports neither Torch nor Transformers, validates exact Unicode source offsets, and returns a fixed error instead of partial output when an accepted boundary is unresolved. This runtime is separate from the production extractor.

On the Core Ultra 9 185H, a controlled V1 export probe used four distinct performance cores. At 512 semantic tokens / 1,556 UTF-8 bytes, increasing encoder threads from one to four reduced median complete-window service time from 28.82 ms to 18.48 ms. Four concurrent one-thread callers increased throughput from 33.96 to 94.61 windows/s, while increasing per-request latency. Short 64-token inputs took approximately 2.1–2.4 ms. These measurements include tokenization, both graphs, decoding, and output construction, but exclude normalization, window planning/merging, IPC, and process startup. They are not complete email/UI latency measurements.

Batching eight identical windows was slower per window and used more memory than sequential batch-one inference. Graph-level parallel scheduling did not provide a compelling gain. Encoder matrix work dominated long-window time; moving the exact Viterbi recurrence into C++ improved that decoder without producing equivalent whole-request speedup. The full [parallelism report](otp-inference-parallelism-2026-09-19.md) preserves repeats, counts, parity, timings, memory, and limitations.

The trained V1 scratch INT8 graphs occupy approximately 10.05 MB in total, with embeddings and several operators still FP32. Ettin FP32 occupies approximately 67.66 MB. Its current selective INT8 export occupies approximately 56.04 MB but loses substantial quality: generated development accuracy falls from 96.48% to 76.56%. Reduced-range signed weights and unsigned weights also fail, at 74.32% and 73.34%. All use byte-identical parent FP32 graphs and the same reused development rows. The FP32 export exactly matches PyTorch actions; the INT8 variants are rejected. The CPU saturation hypothesis is unproven.

## What has and has not been established

We have a reproducible locally trained specialist, meaningful negative controls, a task-adapted incumbent, an independently authored development set, faithful FP32 CPU export, and measured inference parallelism. We do not yet have real-mail release accuracy, rare-error certification, a demonstrated multilingual model, or a validated global evidence module. The public-data comparison and final frozen evaluation must be reported separately from development.

English is the first release target. UTF-8 source handling and language-neutral label semantics remain extensible; future languages require their own semantic training and evaluation. No English-only regular expression defines the model's candidate inventory.

Evidence lives in [the research package](../../research/otp_specialist/README.md), including committed configurations and compact metrics under `evidence/`. Weights, raw downloaded messages, and full per-example run artifacts remain local and ignored by Git. No private email was accessed or published.
