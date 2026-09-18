# Trained OTP specialist: results and remaining limits

Local training, export, CPU measurements, and a seven-model public-data comparison are complete for the first model family. The small workers are much faster than the current extractor, but public-source quality remains inconsistent. No replacement has been adopted in Poste. The [fixed comparison contract](../../research/otp_specialist/PUBLIC_BENCHMARK.md) and results below do not establish a universally best OTP model.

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

## Frozen public-source comparison

The bounded [source search](public-datasets-2026-09-19.md) did not identify an established public English email benchmark with exact OTP spans and textual-validity labels. We therefore evaluated frozen checkpoints on three available public sources with separately documented, newly authored extraction gold. These are supplementary external tests, not a recognized OTP leaderboard. Thresholds and weights were fixed before evaluation; no public inputs were used for these models' task training. Unknown upstream pretraining exposure remains possible.

Alusci contains 10,000 synthetic SMS messages generated from only ten masked templates. Its native labels describe message validity, not extraction spans or observable code expiry. The primary direct-context slice contains 6,216 messages from seven templates: 5,410 positive and 806 negative. It excludes generic verification/security wording that needs an authentication-purpose convention, and one fake-portal template whose purpose is unresolved. Even the primary slice follows our declared ontology for coupons, callback numbers, and loan-response values. The complete 10,000-row result is reported separately to expose that policy sensitivity.

The email-intent set contains 100 synthetic support emails, all reviewed before inference and found to contain no eligible OTP. It measures unwanted results only, not positive recall; its partial reference annotations do not support general candidate-recall claims. ReactEmail supplies three public authentication-template previews rendered as real HTML and passed through Poste's Go normalizer. Those three examples test rendering and source boundaries, including an alphanumeric hyphenated code; they cannot estimate real-email accuracy. Plain SMS and support-email evaluation excludes MIME/HTML normalization.

| Model | Direct-context SMS correct / 6,216 | All SMS correct / 10,000 | Support-email false results / 100 | HTML-preview correct / 3 |
| --- | ---: | ---: | ---: | ---: |
| Original GLiNER, production purpose filter | 5,622 | 9,205 | 16 | 2 |
| Adapted GLiNER, production purpose filter | 5,983 | 7,766 | 2 | 0 |
| Scratch192 V1 | 3,560 | 7,146 | 61 | 1 |
| Scratch192 V2 | 2,167 | 3,900 | 16 | 0 |
| Scratch256 V2 | 2,570 | 4,528 | 12 | 1 |
| Purpose-distilled scratch192 V2 | 2,243 | 3,472 | 8 | 1 |
| Pretrained Ettin + task heads V2 | 5,371 | 8,961 | 6 | 0 |

A correct action requires exactly the gold set of eligible values; finding the right code alongside a wrong extra value is a failure. Ettin finds all three HTML-preview gold values but produces three incorrect pickers. Adapted GLiNER returns no values on those previews. Scratch V1 has two unresolved-window-boundary failures there; both remain in the three-message denominator, with partial output rejected.

The adapted incumbent leads the direct-context slice, whereas the original leads the policy-inclusive SMS set. Ettin's high overall SMS score hides false acceptance on all 1,000 negative SMS messages. The scratch V2 models' gains on support-email negatives accompany large losses on SMS positives. These results support broader semantic training and stronger distillation targets, not a claim that the tiny architecture already matches the incumbent. As in development, specialist adaptation used 80,000 views versus 8,000 for adapted GLiNER, with one seed each.

All 70,721 expected model-message predictions across 21 artifacts have unique matching IDs, validated source intervals, and independently recounted actions. Two processing failures are retained; no rows are missing. The [aggregate evidence](../../research/otp_specialist/evidence/public-seven-model-comparison-v1.json) records hashes, per-template counts, and paired comparisons against original GLiNER. A descriptive 10,000-draw paired template-cluster bootstrap gives adapted GLiNER a direct-context difference of +5.81 percentage points, with a 95% interval of −0.06 to +28.62 points. Ettin's difference is −4.04 points, with an interval of −20.86 to 0.00. Seven correlated templates are weak support for inference: intervals assume cluster independence, are unadjusted for multiple comparisons, and do not establish superiority. Support emails conservatively share one source cluster, so no cluster interval is reported. Three preview templates are likewise too few for meaningful certification. The overlapping SMS slice is not counted as additional independent data, and no pooled score combines these sources.

Recorded model, tokenizer, input, and listed evaluator hashes passed consistency checks. One provenance limitation remains: specialist runs omitted the indirect Ettin `source_alignment.py` dependency from their live before/after hash list. A post-run hash and successful source-exactness audit cannot retroactively prove that helper was unchanged during those runs.

## Error evidence changes the next architecture

The scratch V2 model proposes exact spans for 89/91 eligible values. Of its 40 wrong actions, 38 already have the necessary exact candidates. Most remaining work is deciding whether a proposed value is actually usable. Explicitly old, example, and uncertain codes are common errors, and many wrong acceptances already score above .99. Raising a confidence threshold cannot repair missing understanding.

Long messages expose a specific information limit: a revocation sentence can be roughly 5,700 characters away from the code. The current local classifier never sees both in one window. Taking the largest local score after scanning every window preserves coverage but cannot infer that relation.

The [next architecture proposal](otp-next-architecture-2026-09-19.md) therefore keeps parallel local encoders and source-exact proposals, then combines candidate vectors with evidence from every window. A research prototype and an evidence-annotated canary are being developed; no validated quality improvement is claimed here. Training must move validity evidence across windows and preserve the distinction between whole-message labels and unsupported local crops. A control audit found that some canary examples measured as distant under the scratch tokenizer fit within one Ettin window. Global-versus-local comparisons must therefore measure actual evidence accessibility with the evaluated tokenizer, not infer it from character distance or another tokenizer's lengths.

## Deployment and parallelism

The persistent research worker loads local ONNX graphs and the saved tokenizer with NumPy and ONNX Runtime. It imports neither Torch nor Transformers, validates exact Unicode source offsets, and returns a fixed error instead of partial output when an accepted boundary is unresolved. This runtime is separate from the production extractor.

The final [persistent-worker comparison](../../research/otp_specialist/evidence/cpu-worker-v2.json) ran on four distinct Core Ultra 9 185H performance cores. Each configuration used three fresh processes, warmed up on all 120 natural-development messages, then measured those same messages once per process with one outstanding request. Configuration and message order were randomized as recorded. All 1,440 timed requests completed, with no startup, warmup, response, or repeat-consistency failures.

| Worker | Encoder threads | Warm median / sample p95 | Long-message median | Startup median | Maximum worker peak RSS |
| --- | ---: | ---: | ---: | ---: | ---: |
| Production GLiNER | 4 | 66.07 / 415.98 ms | 416.51 ms | 6,413 ms | 1,067 MiB |
| Scratch192 V2 INT8 | 1 | 2.25 / 109.72 ms | 109.85 ms | 158 ms | 121 MiB |
| Scratch192 V2 INT8 | 4 | 2.24 / 72.67 ms | 73.16 ms | 224 ms | 122 MiB |
| Ettin V2 FP32 | 4 | 3.49 / 98.95 ms | 99.34 ms | 372 ms | 213 MiB |

These request times include JSON serialization, pipe communication, tokenization, model execution, decoding, window planning/merging, and response parsing. They exclude MIME/HTML normalization and the Go UI. Startup includes interpreter/import/model loading through the first empty response; filesystem caches were not evicted. Memory covers the worker process, not the complete application. Each round has 108 inputs below 256 UTF-8 bytes and twelve above 4,096 bytes, with no examples between those sizes. Long-message medians use 36 repeated observations per configuration. The 360 timed observations per configuration are repeated development inputs, not 360 independent emails, and sample p95 is not a production tail guarantee. Accuracy per round remains 78/120 for GLiNER, 80/120 for scratch V2, and 89/120 for Ettin; speed does not resolve their semantic errors.

On the Core Ultra 9 185H, a controlled V1 export probe used four distinct performance cores. At 512 semantic tokens / 1,556 UTF-8 bytes, increasing encoder threads from one to four reduced median complete-window service time from 28.82 ms to 18.48 ms. Four concurrent one-thread callers increased throughput from 33.96 to 94.61 windows/s, while increasing per-request latency. Short 64-token inputs took approximately 2.1–2.4 ms. These measurements include tokenization, both graphs, decoding, and output construction, but exclude normalization, window planning/merging, IPC, and process startup. They are not complete email/UI latency measurements.

Batching eight identical windows was slower per window and used more memory than sequential batch-one inference. Graph-level parallel scheduling did not provide a compelling gain. Encoder matrix work dominated long-window time; moving the exact Viterbi recurrence into C++ improved that decoder without producing equivalent whole-request speedup. The full [parallelism report](otp-inference-parallelism-2026-09-19.md) preserves repeats, counts, parity, timings, memory, and limitations.

The trained V1 scratch INT8 graphs occupy approximately 10.05 MB in total, with embeddings and several operators still FP32. Ettin FP32 occupies approximately 67.66 MB. Its current selective INT8 export occupies approximately 56.04 MB but loses substantial quality: generated development accuracy falls from 96.48% to 76.56%. Reduced-range signed weights and unsigned weights also fail, at 74.32% and 73.34%. All use byte-identical parent FP32 graphs and the same reused development rows. The FP32 export exactly matches PyTorch actions; the INT8 variants are rejected. The CPU saturation hypothesis is unproven.

A separate [embedding-only compression experiment](../../research/otp_specialist/evidence/ettin-embedding-compression-v2.json) is more promising. Standard row-wise symmetric INT8 storage for Ettin's 50,368-by-256 token embedding reduces total graphs to 29.18 MB. Only selected embedding rows are converted to floating point; matrix multiplications and activations remain FP32. At batch size one and threshold 0.5, there are zero source-span or action-set differences from FP32 across the reused 1,024 generated and 120 natural-development messages: correct actions remain 988/1,024 and 89/120. This is not numerical equivalence: scores drift by up to .045 and .079 respectively, and one padded synthetic batch-of-three control changes an action. In one fresh process per variant on the same synthetic workload, post-inference RSS decreases from 204.72 to 177.85 MB. No isolated latency improvement, public-test parity, calibrated-threshold stability, or new quantization method is claimed. This experiment is separate from the rejected matrix/activation INT8 variants and from the FP32 worker timings above.

## What has and has not been established

We have a reproducible locally trained specialist, meaningful negative controls, a task-adapted incumbent, an independently authored development set, faithful FP32 CPU export, measured inference parallelism, and a completed comparison on limited public sources. We do not yet have real-mail release accuracy, rare-error certification, a demonstrated multilingual model, or a validated global evidence module. Public-source results, reused development, and any final frozen evaluation remain separate evidence categories.

English is the first release target. UTF-8 source handling and language-neutral label semantics remain extensible; future languages require their own semantic training and evaluation. No English-only regular expression defines the model's candidate inventory.

Evidence lives in [the research package](../../research/otp_specialist/README.md), including committed configurations and compact metrics under `evidence/`. Weights, raw downloaded messages, and full per-example run artifacts remain local and ignored by Git. No private email was accessed or published.
