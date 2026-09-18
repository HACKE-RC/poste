# CPU-first OTP extraction: architecture and training decision

Research date: 2026-09-19. Target: laptop/desktop CPU, confirmed by the user. This refines the [initial literature survey](otp-model-research-2026-09-18.md). The measurements below use **random weights and synthetic tensors**; they establish execution cost, not extraction quality. No task model has been trained in this work. No private mail was accessed or cloud compute provisioned.

## Decision

Build a small **bidirectional semantic encoder with a separate full-resolution boundary path**, followed by span-specific purpose classification. Train it to distinguish **what a string means** from **which characters to copy**. Use a fine-tuned pretrained Ettin-17M model as an early quality baseline and teacher candidate, then distill into a roughly 3.4–5M specialist. Prioritize the measured **3.41M, four-layer width-192 candidate**, with the 4.80M width-256 candidate as a capacity comparison. Keep the scratch-only arm: distillation is a hypothesis to test, not an assumed requirement.

The highest-value training intervention is a paired dataset in which:

- Changing `482913` to `007251` leaves “this is the login code” unchanged.
- Keeping `482913` but changing “login code” to “discount code” changes the label.
- Putting both strings in one message requires the model to bind each string to its own evidence.

These interventions directly attack the shortcuts that make an extractor look accurate on familiar templates and fail on a new sender. This is a proposed task-specific combination of established techniques; neither a byte/subword hybrid nor counterfactual augmentation is individually novel.

The earlier six-layer, 7.3M proposal is no longer the preferred starting point. Its active computation was too large despite its small vocabulary. CPU screening favors shallower candidates. The exact width and the extra boundary path must earn their place on an accuracy/latency frontier.

## What the deeper investigation changed

### Parameter count concealed the expensive part

Reading the cached, pinned GLiNER2.5 Small safetensors header gives **73,881,879 parameters**:

| Component | Parameters | Consequence |
| --- | ---: | --- |
| Word embedding table, 128,011 × 384 | 49,156,224 | Large storage cost; a forward uses selected rows |
| Encoder layers | 21,293,824 | Repeated active computation |
| Remaining components | 3,431,831 | Includes task machinery and other parameters |

The parameter inventory does not attribute measured latency. It does show why “ten times fewer parameters” cannot justify “ten times faster.” The existing system also re-encodes candidate contexts for purpose classification. A shared encoder with span-specific heads can eliminate that second semantic pass.

Ettin-17M illustrates the same distinction: its 50,368 × 256 vocabulary accounts for 12.89M parameters, while its principal encoder matrices account for about 3.90M. Its actual pretrained configuration is seven layers, width 256, four heads, GLU intermediate width 384, and alternating local/global attention. It is a useful compact pretrained control, not a claim that its published general-task scores establish OTP performance. [Official model card](https://huggingface.co/jhu-clsp/ettin-encoder-17m), [configuration](https://huggingface.co/jhu-clsp/ettin-encoder-17m/raw/main/config.json)

### Modern document models point primarily to better supervision

The [initial survey](otp-model-research-2026-09-18.md) covers current TeleOCR, OvisOCR2, PaddleOCR-VL-1.6, MinerU2.5-Pro, GLM-OCR, LightOnOCR-2, and DeepSeek-OCR architectures and comparable reported document scores. Their most transferable improvements are:

| Source | Useful lesson | Application here |
| --- | --- | --- |
| OvisOCR2 | Generate input and target from a shared source; transfer a stronger teacher into a small model | Structured email scenes generate exact labels; distill judgments over source spans |
| MinerU2.5-Pro | Improve sampling, supervision consistency, and difficult-case coverage without requiring a new backbone | Mine semantic failure families and annotation errors before scaling parameters |
| PaddleOCR-VL-1.6 | Distinguish coverage gaps, fragile predictions, and faulty labels | Maintain separate queues for new cases, uncertainty, and label repair |
| MarkupLM | Markup provides useful structural information | Preserve field/block boundaries and emphasis without rendering email to pixels |

Sources: [OvisOCR2](https://arxiv.org/abs/2607.13639), [MinerU2.5-Pro](https://arxiv.org/abs/2604.04771), [PaddleOCR-VL-1.6](https://arxiv.org/abs/2606.03264), [MarkupLM](https://arxiv.org/abs/2110.08518).

Dense extraction is already the right output modality. An email's visible text is available; introducing image recognition or autoregressive code generation would create additional work. Optional image-only-code support is a separate future capability with a separate end-to-end benchmark.

### Fully byte-level semantics is a challenger, not a free improvement

CANINE combines local character processing, downsampled global computation, and full-resolution outputs. Its ablations show that more aggressive downsampling can hurt exact-span tasks. Charformer learns local block representations; its benefits do not remove the need to measure compression and boundary accuracy at our scale. [CANINE](https://direct.mit.edu/tacl/article/doi/10.1162/tacl_a_00448/109284/Canine-Pre-training-an-Efficient-Tokenization-Free), [Charformer](https://arxiv.org/abs/2106.12672)

BLT's standard entropy patcher is itself about 100M parameters. Our additional hypothesis is that unpredictable OTP characters are a poor place to spend most semantic computation: purpose is usually expressed in the surrounding words. A tiny fixed-stride byte encoder remains worth an ablation, but neither BLT nor MambaByte establishes a CPU win for a five-million-parameter bidirectional extractor. [BLT](https://arxiv.org/abs/2412.09871), [MambaByte](https://arxiv.org/abs/2401.13660)

The 2026 DistillBytes work makes staged transfer across tokenizations especially relevant. For this task, both teacher and student can refer to the same source coordinates, providing a simpler common target than matching incompatible token IDs. The paper's much larger training scale is not our compute estimate. [DistillBytes](https://arxiv.org/abs/2602.01007)

## Architecture specification

```mermaid
flowchart TD
    A[Subject and current visible body with source map] --> B[Reversible subword tokenizer and coarse structure]
    A --> C[Every UTF-8 byte: embedding and two local convolutions]
    B --> D[Small bidirectional semantic encoder]
    D --> E[Project once and align semantic features to source bytes]
    C --> F[Full-resolution boundary labels]
    E --> F
    F --> G[Decode candidate source spans]
    G --> H[Span purpose and textual status]
    D --> H
    H --> I[Calibrated acceptance and exact source validation]
    I --> J[Existing copy action or multiple-code picker]
```

### 1. Source representation and coverage

Use the same visible-text semantics as the product. The canonical copy source is **normalized visible text**, not raw MIME or HTML bytes. Keep a mapping among normalized character offsets, UTF-8 byte positions, tokenizer offsets, fields, and blocks. Unicode case, leading zeroes, internal spaces, and hyphens must survive the copy path.

Use reversible byte-fallback BPE with an initial vocabulary budget of 8,192, fitted only on training data. Avoid destructive Unicode normalization and uncovered whitespace. Every real source byte must reach the local boundary path even when the semantic tokenizer merges characters. Special markers receive no copyable source span. Legal decoded endpoints must be UTF-8 character boundaries; convert them to the Go client's character-offset contract before returning them.

Structure features should be coarse: subject/body, block or cell breaks, emphasis, and relative position. Apply feature dropout. Full provider IDs and full XPath strings invite template memorization. The first checkpoint is English-first, matching the incumbent; multilingual claims require separately reported language coverage and held-out tests.

Start with semantic length buckets 128/256/512. Process longer messages with complete overlapping coverage and duplicate-span reconciliation. Include subject and useful adjacent block context in each window, and train on that exact windowing policy. Do not retain only the highest-scoring blocks: missed blocks would place a hard ceiling on recall. If distant evidence is a measured failure cluster, test inexpensive global block summaries before increasing every message's context length.

Audit normalization separately. Poste currently caps raw input before HTML parsing and removes quoted content and URLs; a code discarded there is an end-to-end miss even if the model is perfect. HTML node splits, entity decoding, malformed markup, and truncation therefore belong in evaluation. Context and copy eligibility can eventually be separate views, but that is an explicit parser/product change, not something a new model silently solves.

### 2. Shared semantic encoder

First student: four layers, width 192, four attention heads, GELU feed-forward width 768, pre-normalization, rotary positions, and dense bidirectional attention within each short window. Its principal matrices contain:

```text
embedding = 8192 × 192                         = 1,572,864
encoder   = 4 × (4 × 192² + 2 × 192 × 768)   = 1,769,472
total before norms/biases/structure/heads     = 3,342,336
```

The implemented complete cost probe has **3,413,645 parameters**. The larger candidate uses four layers, width 256, four heads, and GEGLU width 512:

```text
embedding = 8192 × 256                         = 2,097,152
encoder   = 4 × (4 × 256² + 3 × 256 × 512)   = 2,621,440
total before norms/biases/structure/heads     = 4,718,592
```

The larger cost probe with boundary and basic purpose heads has **4,797,965 parameters**. This comparison changes width and feed-forward form; attributing differences specifically to width requires an activation-matched ablation. A six-layer width-256 fallback has about 6.1M parameters with heads and is justified only by an accuracy improvement. Dense attention at these lengths keeps CPU export straightforward; test local attention only if it improves the actual deployed runtime.

For the pretrained control, preserve Ettin's own tokenizer, positional configuration, and attention pattern. Replacing its vocabulary or attention before fine-tuning would invalidate it as a clean pretrained baseline. Use identical task data and comparable heads across controls. For tokenizers with trimmed offsets, average states whose validated source intervals cover a byte; fill uncovered whitespace from neighboring non-special tokens within the same block, with a learned null state when neither exists. Keep every byte in the boundary path regardless. Fix and test this alignment rule before training; special-token offsets must never be treated as actual characters.

### 3. Full-resolution boundary path

Embed each byte into 64 dimensions. Apply two residual depthwise-separable convolution blocks, kernel five, width 64. Project each semantic state to 64 dimensions once, then gather it onto corresponding byte positions. Concatenate semantic and local features, project 128→64, and predict five BILOU labels: beginning, inside, last, outside, and singleton candidate.

Boundary supervision covers **all annotated code-like candidates**, including OTPs, coupons, references, and old/example codes; purpose and policy decide copy eligibility. Fully synthetic scenes must exhaustively annotate these roles. Mask unadjudicated regions in partially labeled data instead of treating every unmarked character as a reliable negative.

Decode legal flat, non-overlapping spans. OTP extraction does not require arbitrary nested entity enumeration. BILOU's unit here is a byte: a three-byte Unicode character forming a whole candidate has `B-I-L`, not `U`. Permit `B` only at character starts, `L` only at character ends, and `U` only for a complete one-byte character; enforce legal transitions. Check this with Unicode fixtures. A token-boundary-only ablation measures whether the extra byte path actually helps.

The local path adds only tens of thousands of parameters, but extra memory operations and output positions can still affect latency. The probe measures those operations. It does not establish boundary accuracy or a production tokenizer map.

### 4. Span-specific purpose, status, and evidence

For each proposed span, combine its boundary states, a pooled span representation, and nearby/shared semantic context. Classify authentication/verification, password reset, transaction authorization, coupon, reference/identifier, other, or unresolved, with policy mappings defined in the dataset. Distinguish these from textual status: current/unmarked, explicitly old/expired, quoted/example, or unresolved.

Start with a small MLP over shared features. Test a single span-conditioned attention operation over projected context when mixed-intent messages require it. All span queries reuse the encoder output; no candidate gets a fresh transformer pass. Joint span/relation extraction has precedent in systems such as SpERT. [SpERT](https://arxiv.org/abs/1909.07755)

Train an optional evidence-block pointer as an auxiliary objective. It encourages association between a code and the phrase explaining its role. Ablate it; attention weights alone are not a trustworthy explanation. Train purpose on gold spans, model-proposed spans, deliberately corrupted boundaries, and plausible non-OTP strings so inference is not the first encounter with bad candidates. Byte features can still leak value shortcuts into purpose classification: only the paired training and held-out intervention tests can establish value invariance. Report proposal recall separately, since a purpose head cannot recover a span the boundary decoder missed.

The current timing probe uses eight fixed spans and a basic boundary/context MLP. It excludes candidate decoding and does **not** implement evidence attention, status, or a trained acceptance rule. Additional heads are small but their final execution cost must be remeasured.

### 5. Acceptance and product behavior

Return zero or more exact source substrings. One accepted distinct code uses the existing copy action; multiple accepted codes use the existing picker. Do not force an argmax when two candidates are genuinely valid. Duplicate occurrences of one code must not create false multiplicity, while evidence remains occurrence-specific until reconciliation.

Abstain on unresolved intent or inadequate confidence. “Your code is 482913” can be ambiguous; the model cannot recover absent information. It also cannot infer server-side expiration, revocation, or prior use from a string. Label only observable status. Preserve legitimate punctuation and spacing; validity heuristics must not silently rewrite or discard a code.

Freeze copy eligibility before creating labels. Proposed initial policy: one-use or time-bounded authentication, verification, password-reset, and transaction-authorization codes are eligible; reusable passwords, API keys, coupon/reference values, and bulk backup-code inventories are not. Mark ambiguous credential types unresolved. This is a proposed dataset contract, not an implemented change to Poste.

## What we actually measured on CPU

Device: Intel Core Ultra 9 185H, four threads pinned to four distinct performance cores. Batch one, 512 synthetic subword positions; the hybrid also processes 2,048 synthetic bytes and eight fixed candidate spans. Eight warmups, 40 repeats, randomized model/runtime order. All weights are random.

| Architecture | Parameters | PyTorch FP32 median | ORT FP32 median | ORT selective INT8 median / sample p95 | Actual INT8 ONNX file |
| --- | ---: | ---: | ---: | ---: | ---: |
| Four-layer width-192 control, token boundaries | 3.356M | 16.09 ms | 16.03 ms | 11.76 / 17.37 ms | 9.85 MB |
| Four-layer width-192 hybrid, byte boundaries | 3.414M | 20.96 ms | 17.88 ms | 13.07 / 17.05 ms | 10.00 MB |
| Four-layer width-256 hybrid, byte boundaries | 4.798M | 24.43 ms | 22.95 ms | 15.79 / 20.50 ms | 13.51 MB |

This table uses one paired run, [raw final ONNX results](../../research/otp_architecture_probe/results_onnx_hybrid_sizes.json). An [earlier paired run](../../research/otp_architecture_probe/results_onnx.json) measured the unchanged larger hybrid at 18.77 ms INT8 median: live-laptop variability is material. A separate pinned FP32 screen measured the original 7.237M six-layer design at 40.15 ms and the seven-layer 16.820M topology proxy at 34.86 ms. Those are generic dense-attention implementations, not pretrained checkpoint benchmarks. [Protocol and reproduction](../../research/otp_architecture_probe/README.md)

FP32 ONNX exports matched their PyTorch counterparts to the declared `rtol=1e-4, atol=1e-5` tolerance, with no argmax disagreement on the checked inputs. Selective INT8 changed boundary argmax at **0.586%** of control positions, **0.928%** of smaller-hybrid byte positions, and **1.123%** of larger-hybrid byte positions. These are numerical diagnostics on random outputs, not OTP error rates.

Only constant MatMul/Gemm weights were dynamically quantized; embeddings and other operations retained floating-point components. The 13.51 MB file is consequently more informative than “4.8M parameters means 4.8 MB.” Native runtime libraries, tokenizer, metadata, and activation memory add to delivery size and RSS. The raw artifacts report exact bytes and operator counts. [ONNX Runtime quantization documentation](https://onnxruntime.ai/docs/performance/model-optimizations/quantization.html)

The timed boundary excludes parsing, tokenization, offset conversion, decoding, loading, and Go/IPC. Static shapes and fixed candidates are screening conveniences. Forty samples do not characterize production tails; other applications and thermal behavior were not controlled. The incumbent's historical 53.51 ms aggregate is a different measurement boundary and is **not** a denominator for a claimed speedup.

## Training methodology

### Build independent semantic scenes before surface text

Each scene specifies the intended action, recipient/account scope, candidate roles, textual currentness, and evidence relationships. Render varied plain-text and HTML messages, run the real normalizer, and derive labels through the resulting source map. Prose generation can use a stronger model, but opaque slot IDs are filled with random values afterward; exact offsets come from the renderer, not a model's arithmetic.

Keep role-preserving value substitutions, role-changing context substitutions, reordered distractors, typography changes, translations, and HTML variants in the **same split as their parent scene**. Include ordinary mail with no codes, plausible numeric distractors, multiple accounts, several valid codes, old and new codes, reference numbers beside OTPs, and insufficient-context cases.

The intervention suite is central:

| Intervention | Required response |
| --- | --- |
| Replace an OTP value with another valid random value | Same purpose; new exact source span/value |
| Preserve the value, change login evidence to coupon evidence | Change purpose and copy eligibility |
| Swap which code is bold, first, or longest | Follow semantic role, not prominence |
| Rebind “use this instead” from one code to another | Change currentness/evidence association |
| Remove the only disambiguating evidence | Permit unresolved/abstain |
| Split a code across HTML nodes or escape characters | Preserve the normalized exact answer when still visible |

Restrict consistency training to transformations known to preserve meaning. Invariance of the decision and equivariance of the output span are different requirements. Format-changing or account-changing edits need new labels. Entity/context bias and counterfactual augmentation provide relevant prior evidence, not a guarantee that these interventions will solve our distribution. [Entity/context bias](https://aclanthology.org/2023.emnlp-main.281/), [counterfactual active learning](https://aclanthology.org/2025.findings-acl.50/)

### Distill semantics without learning to guess random secrets

First adapt the pretrained compact encoder and the incumbent to the same supervised data. A larger local model can adjudicate difficult synthetic cases or provide alternative prose; labels must still be checked against explicit candidate/evidence IDs. Human gold and deterministically known scene labels take precedence over teacher guesses. Do not train on teacher disagreements as if they were certain.

For the random-initialized student, transfer candidate-purpose distributions, status distributions, and optionally source-block representations. Align across source coordinates: teacher and student logits must refer to identical candidate intervals and class supports. Do not apply token-logit KL across unrelated vocabularies. Teacher boundary targets must be representable and valid; use exact gold boundaries whenever available. Representation distillation has useful precedent in TinyBERT. [TinyBERT](https://aclanthology.org/2020.findings-emnlp.372/)

Optional domain pretraining should teach language and document structure. Exclude known random code identities from masked-token prediction, or replace those slots with typed placeholders in that auxiliary objective. Independent uniformly sampled digits are not learnable from their context. Changing random digits also does not automatically create a semantically invalid example for replaced-token detection. Keep the original values in supervised extraction, where copying them precisely is necessary.

A starting loss, with every added term subject to ablation, is:

```text
L = L_boundary + L_purpose
    + 0.25 L_status + 0.10 L_evidence
    + 0.50 T² KL(softmax(z_teacher/T) || softmax(z_student/T))
    + 0.10 L_value_consistency,       T = 2
```

Normalize dense boundary losses per message and balance background positions so long footers do not dominate. Mask unknown labels; use gold, predicted, and hard-negative spans for purpose. Warm the distillation coefficient from zero to its target over the first 10% of updates. The coefficients and schedule are starting hypotheses, not tuned results. Begin with boundary and purpose alone to measure the incremental contribution of each term.

### Stage the compute around learning evidence

1. **Small learning canary.** Twenty thousand source scenes, initially up to four views each. Eighty thousand views are still only twenty thousand source scenes, with further correlation through authors and templates. Demonstrate learning and transfer to unseen template families. For the negative control, shuffle purpose/status among shape-matched spans while preserving valid offsets and disabling true-label teacher/consistency supervision; it should show no held-out semantic gain beyond a class-prior/shape control. A model may memorize shuffled training labels. Small sanity-overfit checks are diagnostics, never reported as generalization.
2. **Matched training arms.** Compare scratch task-only; scratch plus task distillation; optional 100M-semantic-token domain/general pretraining plus the same task training; and pretrained Ettin plus task fine-tuning. Also fine-tune/calibrate the incumbent on the same task data. Record token/byte totals, unique scenes, upstream pretraining, GPU-hours, and teacher cost separately; a pretrained arm is not compute-equivalent to scratch.
3. **Error-driven expansion.** Two initial rounds of roughly 10,000 new hard scenes, keeping at least half of each batch as broad replay. Cluster failures by semantic cause. Add new independent families, not just more digit substitutions. Expand toward 100k–500k scenes or 1B pretraining tokens only when held-out-family learning curves justify it.
4. **Export-aware refinement.** Export the trained FP32 model and verify exact outputs. Try selective dynamic INT8. If its action quality regresses, use a supported quantization-aware training path that matches the intended exported operators, or keep sensitive operators in FP32. A starting QAT trial is one to three short passes at learning rate 1e-5–3e-5. Recalibrate the final artifact and verify the whole decoder.

Initial supervised settings: AdamW, scratch learning rate 3e-4; pretrained backbone 2e-5 and new heads 1e-4; weight decay 0.01; 5% warmup, cosine decay, gradient clipping 1.0. Accumulate toward 32,768 semantic tokens per update while also bounding raw byte count. Use supported GPU mixed precision. Start with three passes and select by development action quality, not training loss. Repeat finalists across three seeds; vary seeds and data-generation authors separately. These are reproducible initial settings, not an optimized recipe.

The available laptop GPU is suitable for testing whether a small student learns, subject to measured activation memory and microbatch size. Rent L40s when a measured bottleneck is teacher generation, a larger pretraining arm, or parallel seeds. Estimate time from a short throughput run, for example `remaining_training_tokens / measured_tokens_per_second`, and report labeling/validation separately. No credible GPU-hour promise follows from parameter count alone.

## A benchmark that can support a meaningful win

“Beat all benchmarks” becomes a concrete claim only after naming the datasets, baselines, hardware, and allowed training data. No authoritative public OTP leaderboard was established by this review. The goal here is to dominate the declared OTP baselines at the product's operating point; general OCR leadership would be a different task.

### Splits and denominators

Build hard-linked groups from template family, source document, scene, translation lineage, and near-duplicates. Reserve providers and generation authors/prompt families as explicit out-of-distribution slices; do not join the entire corpus simply because one generator model produced it. Audit group sizes and overlap. Separate train, development, calibration, certification, and blind test groups before fitting the tokenizer, generating variants, labeling with teachers, or mining errors. Use independent authors/generators for blind material. Where real mail is available with consent, keep it private and separately adjudicated; synthetic-only success must remain labeled synthetic-only.

Evaluate the actual **user-invoked Copy OTP population**, since the current product is not scanning every inbox message automatically. Report both natural prevalence and stress strata. The old 31-example set is a regression suite, not a fresh holdout. Timeouts, malformed spans, decoder failures, and preprocessing losses stay in the denominator.

Primary metrics:

- Incorrect action among accepted single-copy actions, with accepted-action coverage. Correctness requires the gold eligible set to be exactly the returned singleton: finding one of two valid codes and bypassing the picker is an error. Also report wrong clipboard value separately.
- Exact code-set precision/recall and message exact match, including no-code mail.
- Wrong extra picker options, missed valid options, duplicate handling, and ambiguous cases.
- Separate proposal-recall, boundary, purpose, textual-status, missed-multiplicity, and preprocessing errors.
- Results by unseen provider/template, language, code format, mixed intent, message length, and normalization perturbation.
- Warm p50/p95/p99, cold first usable result, incremental peak RSS, model file and complete runtime package size, on at least the current laptop and another representative CPU.

Compare rules/character-CNN cheap controls, the pinned incumbent, the incumbent fine-tuned on the same data, Ettin-17M with the same task heads, both student widths, and a strong teacher as a quality reference. Keep thresholds fixed after calibration. Compare systems at matched precision/coverage as well as their complete operating curves; abstaining on everything cannot win.

FUNSD, XFUND, CORD, and MailEx can provide optional transfer studies with appropriate new heads. Their labels and evaluation contracts differ from OTP extraction. Ground-truth OCR text and image-input evaluations must remain distinct. Do not use a document parser's score to claim this text-only model beats it at document parsing. [FUNSD](https://guillaumejaume.github.io/FUNSD/), [XFUND](https://github.com/doc-analysis/XFUND), [CORD](https://github.com/clovaai/cord), [MailEx](https://aclanthology.org/2023.emnlp-main.801/)

### Set a risk budget, not just an F1 target

An initial stretch objective is **at least 99.9% correct accepted single-copy actions while retaining at least 99% positive-code recall** on the declared population, plus strong independently reported mixed-code results. These are simultaneous goals, not achieved numbers. Thresholds belong to development/calibration; independent certification or a multiplicity-valid procedure establishes uncertainty afterward. Freeze the architecture, chosen seed, exported artifact, decoder, and threshold before certification. After a failed certificate, a changed threshold needs fresh certification data unless the declared multiple-testing procedure covers that change. Temperature scaling can improve calibration but does not certify rare-error risk. [Calibration](https://proceedings.mlr.press/v70/guo17a.html), [Learn then Test](https://arxiv.org/abs/2110.01052)

Prevalence matters. Under a simplified model with positive prevalence π, recall r, negative-mail false-positive rate f, and no wrong-code choices within positives:

```text
precision = πr / (πr + (1 − π)f)
```

At π=1%, r=99%, and f=0.1%, precision is only **90.91%**. Reaching 99.9% precision there requires f≈1e-5 even before accounting for wrong choices within positive messages. The real invocation population may have much higher prevalence; measure it rather than substitute the whole inbox rate.

For a fixed model and threshold, zero errors in 2,995 independent accepted actions gives an approximately 0.1% one-sided 95% binomial upper bound. Approximately 300,000 independent negative examples would be needed to bound a 1e-5 FPR with zero observed errors. Repeated digits from one template are not independent evidence about unseen templates. Use family-cluster uncertainty for family-level comparisons, but bootstrapping zero observed errors does not establish a rare-error guarantee. Quantization or threshold changes invalidate the previous artifact's certification. Distribution shift remains outside the guarantee.

## Falsifiable experiment order

| Question | Matched comparison | Decision rule |
| --- | --- | --- |
| Does the small model learn purpose? | True versus shuffled purpose labels; familiar versus unseen families; remove semantic features on role-flip pairs | Fix data/task formulation before scaling if only familiar templates or shape shortcuts improve |
| Are exact bytes worth their cost? | Token boundaries versus byte path with the same semantic trunk | Retain byte path only for material exact-span/format gains |
| Is shared purpose classification enough? | Boundary-only; basic span MLP; span-conditioned context | Retain the least expensive head meeting mixed-intent quality |
| Does the proposed data teach semantics? | Equal-size ordinary augmentation versus value/role intervention pairs | Require unseen-family improvement and fewer intervention violations |
| Does distillation help? | Same student, task data, updates, with/without teacher | Require action-quality improvement; disclose teacher compute |
| Does scratch pretraining pay? | Task-only versus 100M-token pretraining plus task | Scale only with improving held-out learning curves |
| Which candidate should ship? | 192/GELU versus 256/GEGLU with matched heads/data; optional six layers | Choose on exported CPU latency, memory, and risk/coverage frontier; isolate width causality separately |
| Does quantization preserve usefulness? | Exported FP32 versus selective INT8/QAT | Accept only after action-level reevaluation and recalibration |

The more speculative fixed-stride byte-semantic encoder is a later challenger. Match raw examples and hardware; disclose different token/byte budgets. Its 1.9M probe is cheap enough to test, but compressed positions retaining output slots is not proof that they retain all useful information.

## Device release gates and next implementation

Provisional targets, to finalize against workload lengths: median warm end-to-end latency ≤25 ms and p95 ≤50 ms for messages fitting one 512-token window; stretch median ≤15 ms; model weights ≤16 MB; incremental RSS ≤150 MB; cold readiness ≤500 ms. These are engineering targets, not current results. Long messages need their own size-bucket service levels. Report one-thread and normal-scheduler behavior as well as four-core controlled runs; a shipping application should not require permanent CPU pinning.

Use a persistent native CPU runtime with a compact tokenizer/source-map implementation, integrating through a stable local interface or Go/C binding. Keep Python for training and probes. The current static ONNX experiment verifies representative operators, not the full application integration. Verify length buckets, padding masks, variable span counts, Unicode, cancellation, and empty/no-code cases on the exported artifact. Match preprocessing between training and deployment exactly.

The next implementation should produce, in order: a versioned scene/annotation schema and split manifest; a renderer checked against the real normalizer; a frozen evaluator reproducing incumbent results; the pretrained compact baseline; scratch and distilled student canaries; and exported runtime comparisons. Preserve per-example predictions and failure reasons. Train only after that evaluator can distinguish genuine semantic learning from template recognition.

The architecture is promising because it reuses semantic computation, preserves every copyable character, and receives supervision aimed at the task's actual ambiguities. Whether it beats the incumbent is now an explicit, testable experiment rather than an inference from model size or a document leaderboard.
