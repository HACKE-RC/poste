# A small, fast OTP extractor for Poste

Research date: 2026-09-18. This is an architecture and experiment proposal, not a trained-model result. Public papers, official model cards, and repositories were checked live. Existing Poste measurements below were read from committed artifacts, not rerun. No private mail was accessed, no training was launched, and no cloud compute was provisioned.

Follow-up: the [2026-09-19 architecture and training decision](otp-specialist-design-2026-09-19.md) refines this survey with CPU/ONNX measurements, a smaller 3.41M hybrid starting candidate, and a more detailed training and evaluation contract. Its candidate selection supersedes the initial 7.3M starting point below; neither report claims trained-model accuracy.

## Recommendation

Build a task-specific, non-generative text encoder in the **3–15M parameter range**, starting around **7.3M parameters**. Predict exact source spans, code purpose, and whether to abstain using a shared encoder. Train a random-initialized student on carefully constructed email data, with supervised distillation as an experimental arm. Compare it against an OTP-fine-tuned GLiNER2.5 and a small pretrained encoder.

The strongest transfer from current document parsing is **data construction, structure preservation, selective computation, and distillation**. A PDF vision-language model is a useful research reference or optional image-reading component, but is much larger than we need for an email whose text is already available.

There is no verified public OTP leaderboard in this review that establishes a universally best model. PDF parsing scores and general NER scores cannot establish the winner for Poste. The deciding benchmark must measure exact code extraction, false positives, and batch-one CPU latency on previously unseen email templates.

## What Poste actually runs

The current implementation uses:

- `fastino/gliner2.5-small-v1`, pinned to `f1e4d8fdd6fe328f45dee6aca3e6a07c9db4296e`: approximately 74M parameters, English, DeBERTa-v3-xsmall backbone, GLiNER2 boundary extractor. [Official model card](https://huggingface.co/fastino/gliner2.5-small-v1)
- CPU FP32 inference through a persistent Python process, PyTorch 2.8, four threads, and `gliner2==2.0.0`.
- Entity extraction over overlapping **384-word** chunks, 64-word overlap, batch size two. These are words in the framework interface, not a 384-subword-token model context.
- A subsequent classification pass on each distinct candidate context, batched where possible. It rejects confidently classified coupons, references, dates, and amounts.
- HTML normalization before inference. Hidden content, quoted replies, and link destinations are excluded. The model receives the subject and current body as flattened text.
- Exact source-offset validation, preservation of spaces/hyphens/leading zeroes, and a picker when several distinct codes survive.

The bottlenecks are plausible targets, not a completed profiler attribution: general-purpose encoder size, repeated encoding for classification, overlapping chunks, schema processing, and Python/framework startup. Measure their individual contributions before assigning a percentage of runtime to any one of them.

| Committed observation | Result | Qualification |
| --- | --- | --- |
| Median of the 33 per-case warm medians | 53.51 ms | Seven repetitions, Core Ultra 9 185H, Python inference only |
| Microsoft-style template | 73.57 ms | Same paired performance experiment |
| Long message with one code | 280.13 ms | Same experiment; long inputs remain expensive |
| Cached model load | 4.98 seconds | Excludes first download/setup |
| Original separately authored holdout | 18/20 exact messages | One extra reference number and one missed alphanumeric code |

The 31 original examples and two long performance fixtures are now regression material. They are much too small, and too frequently inspected, to serve as the acceptance test for a new trained model. Previous exploratory INT8 variants introduced false positives or boundary changes; FP16 was slower on this CPU. A joint schema on the existing checkpoint also underperformed. Repeating those changes without new training or evidence is not a sound default.

Implementation inventory: [worker](../../internal/otp/runtime/worker.py), [normalization and UI integration](../../internal/ui/otp.go), [Go client](../../internal/otp/client.go), [evaluation and limitations](../../internal/otp/EVALUATION.md), [paired performance artifact](../../internal/otp/testdata/performance.json).

## Extraction architectures and their improvements

### Text extraction: the closest comparison

**GLiNER → GLiNER2 → GLiNER2.5.** Original GLiNER encodes label descriptions and input with a bidirectional transformer, then matches label representations to candidate spans. GLiNER2 expands the task interface to classification and structured extraction. GLiNER2.5 replaces the span-width grid with start/end/inside predictions, sparse candidate construction, and reranking; it also supports span attributes. The 2.5 extraction head scales linearly with input length for fixed query/candidate budgets. That does **not** make the full transformer encoder linear-time. Our current model already uses this modern extraction approach. Its surplus capability is the general schema/task machinery, not autoregressive generation. [GLiNER paper](https://arxiv.org/abs/2311.08526), [GLiNER2 paper](https://arxiv.org/abs/2507.18546), [2.5 architecture description](https://fastino.ai/blog/gliner2-5-span-free-information-extraction)

**ModernBERT.** Modernizes the encoder with rotary position embeddings, pre-normalization, gated feed-forward layers, alternating local/global attention, unpadding, and efficient attention kernels. Its base model is 149M parameters, so using that checkpoint wholesale would increase our parameter count. Borrow design choices for a narrow student and test them on our CPU. Published GPU throughput gains from unpadding and FlashAttention do not establish a batch-one CPU gain. [Paper](https://arxiv.org/abs/2412.13663)

**TinyBERT, MiniLM, MobileBERT.** These older results remain useful controls: distillation can transfer representations or attention relationships into shallow/narrow networks; MobileBERT instead uses bottlenecks. A pretrained MiniLM or TinyBERT with a task head is a practical comparison against a scratch-trained student. Novel architecture is not itself a success criterion. [TinyBERT](https://arxiv.org/abs/1909.10351), [MiniLM official repository](https://github.com/microsoft/unilm/tree/master/minilm), [MobileBERT](https://arxiv.org/abs/2004.02984)

### Document understanding: what changed

**LayoutLMv3** jointly models text, image patches, and layout, using masked text/image objectives and word–patch alignment. **MarkupLM** is more directly relevant to HTML mail: it models text together with markup structure. The useful principle is to retain semantic structure that flattening discards. We can supply subject/body boundaries, table-cell boundaries, emphasis, and block identity without rendering a screenshot or importing either full model. [LayoutLMv3](https://arxiv.org/abs/2204.08387), [MarkupLM](https://arxiv.org/abs/2110.08518)

**Donut** established an OCR-free image-to-structured-output approach and used synthetic document generation to support learning. Later compact document VLMs have improved visual token allocation, data quality, and post-training. For Poste, synthetic source documents with exact extraction labels are more directly useful than learning to read pixels. [Donut](https://arxiv.org/abs/2111.15664)

### Current open document models worth studying

The score column is the **same official OmniDocBench `v1.6_full` table**, observed on 2026-09-18 after its September 11 update. It averages text, table, and formula metrics; it is neither whole-page exact accuracy nor OTP accuracy. The repository also mentions newer evaluator versions: preserve the table's dataset label instead of silently renaming it. These are reported benchmark results, not our replications. [Official leaderboard](https://github.com/opendatalab/OmniDocBench#end-to-end-evaluation), inspected repository commit `f133a71e9e91c3621c7ce8994200a7b394a06eb3`.

| Model | Reported size | Overall | Architecture and improvement | Transfer to Poste |
| --- | --- | --- | --- | --- |
| TeleOCR / NaviDC-OCR | 1.2B | 96.91 | Qwen2.5-VL-derived vision encoder, patch merger, Qwen3-0.6B language model; geometry-aware parsing, consensus labels, render-based verification, separate content/structure learning | Verify generated labels; separate code purpose from boundary accuracy |
| OvisOCR2 | 0.8B | 96.47 | End-to-end Qwen3.5-0.8B adaptation; source-aligned HTML synthesis, SFT, a larger RL-trained teacher, on-policy distillation and model fusion | Generate inputs and exact labels from one source; transfer stronger judgments into a small student |
| PaddleOCR-VL-1.6 | 0.9B | 96.34 | NaViT-style dynamic-resolution vision plus ERNIE-4.5-0.3B; targeted data repair, continued pretraining, SFT and selected-sample RL | Mine missing coverage, fragile decisions, and incorrect supervision |
| MinerU2.5-Pro | 1.2B | 95.75 | NaViT-675M + Qwen2-0.5B; coarse layout then detailed region recognition; architecture retained while data/training improve | Optional block routing for long emails; systematic hard-example curation |
| GLM-OCR | 0.9B | 95.22 | CogViT-0.4B + GLM-0.5B; layout detection then parallel region recognition; multi-token prediction | Amortize shared processing; our span head can avoid generation entirely |
| Unlimited-OCR | 3B in leaderboard | 94.00 | DeepSeek-OCR derivative retaining compressed visual input; reference sliding-window decoder attention | Bound long-input work; limited direct benefit for short non-generative extraction |

Architecture sources: [TeleOCR report](https://arxiv.org/abs/2608.12898), [official repository and naming](https://github.com/caipeng328/TeleOCR), [OvisOCR2 report](https://arxiv.org/abs/2607.13639), [PaddleOCR-VL foundation](https://arxiv.org/abs/2510.14528), [PaddleOCR-VL-1.6](https://arxiv.org/abs/2606.03264), [MinerU2.5](https://arxiv.org/abs/2509.22186), [MinerU2.5-Pro](https://arxiv.org/abs/2604.04771), [GLM-OCR](https://arxiv.org/abs/2603.10910), [Unlimited-OCR](https://arxiv.org/abs/2606.23050).

Two additional references answer different questions:

- **LightOnOCR-2, 1B:** native-resolution vision encoder initialized from Mistral-Small-3.1, projector, and Qwen3 decoder. Improvements include better teacher transcriptions, cleaned and expanded data, empty-page examples, higher-resolution training, and checkpoint averaging. Empty/no-answer examples and distillation are highly relevant. Its OlmOCR-Bench results should not be numerically compared to the table above. [Paper](https://arxiv.org/abs/2601.14251)
- **DeepSeek-OCR / OCR 2:** compressed visual representations feed a roughly 3B MoE decoder. OCR 2 uses a SAM-based visual tokenizer and a Qwen2-0.5B-based encoder to model semantic reading order. This addresses visual context and layout, not the cost of finding a code in native text. Rendering text to compress it visually would introduce an unnecessary recognition problem here. [Original](https://arxiv.org/abs/2510.18234), [OCR 2](https://arxiv.org/abs/2601.20552)

Model-card and paper scores sometimes differ from the current benchmark table: OvisOCR2's paper reports 96.58, for example. Do not mix those into a single ranking. Published parameter counts can also omit auxiliary layout models and do not measure total runtime footprint. Open weights do not imply that every training input or training stage has been released.

## The most useful lessons

1. **Improve the dataset before enlarging the model.** MinerU2.5-Pro reports 92.98 → 95.69 on its paper's comparison with the same architecture, using redesigned sampling, consensus checks, corrected annotations, and staged training. This is evidence that architecture replacement is not required for a substantial gain, although it does not isolate the contribution of each data/training change. For us: invoices next to OTPs, numeric coupons, expired codes, and mixed alphanumeric codes deserve dedicated coverage. [MinerU2.5-Pro](https://arxiv.org/abs/2604.04771)
2. **Derive labels from the same source as the input.** OvisOCR2 synthesizes page images and targets from common HTML. For email, build structured message objects, render their HTML/plain-text variants, and carry source mappings through Poste's normalization. Random code substitution supplies exact labels without asking a teacher to invent offsets. [OvisOCR2](https://arxiv.org/abs/2607.13639)
3. **Use expensive models during training.** OvisOCR2's stronger 4B branch is RL-trained and then distilled into the 0.8B student; direct small-model RL was less stable. For our non-generative student, transfer span/purpose distributions or verified labels. Autoregressive on-policy token distillation is not a drop-in loss for an encoder. [OvisOCR2](https://arxiv.org/abs/2607.13639)
4. **Focus effort where the current model fails.** PaddleOCR-VL-1.6 organizes improvements around fragile cases, missing coverage, and bad supervision. Its RL stage explicitly filters examples with little useful reward variation. We can implement the data selection lesson with ordinary supervised learning; RL is an optional later experiment, not a prerequisite. [PaddleOCR-VL-1.6](https://arxiv.org/abs/2606.03264)
5. **Preserve structure cheaply.** Markup-aware features can distinguish a prominent code cell from a footer reference. Structural features must augment semantics: a coupon can be just as bold and prominent as an OTP. [MarkupLM](https://arxiv.org/abs/2110.08518)

## Proposed student and deployment

This is an engineering hypothesis to test, not a published architecture or measured performance claim.

```mermaid
flowchart LR
    A[Subject and current visible body] --> B[Text with block and field markers]
    B --> C[Small bidirectional encoder]
    C --> D[OTP span boundaries]
    C --> E[Span purpose and abstention scores]
    D --> F[Exact source-span validation]
    E --> F
    F --> G[Existing copy action or multiple-code picker]
```

Start with six layers, width 256, four attention heads, gated feed-forward width 768, pre-normalization, rotary positions, and an approximately 8,192-entry byte-fallback vocabulary. The main matrices total approximately **7.21M parameters** before norms, biases, structural embeddings, and task heads: `8192×256 + 6×(4×256² + 3×256×768)`. Budget roughly 7.3M for the first model; compute the exact count from its eventual implementation.

Use one shared encoder with a token tagging or boundary head plus per-span purpose scoring. Compare a simple BILOU head against sparse start/end/inside scoring. BILOU labels mark beginning, inside, last, singleton, or outside a span; they naturally allow zero or multiple codes. A document-level yes/no head may help training but must not suppress a correctly found code merely because a long message is mostly unrelated content.

Tokenization must preserve exact offsets. Audit whether every gold boundary is representable; if ordinary subword boundaries fail, use a character-boundary refinement head or a byte/character tagging variant. Never silently round labels to token boundaries. Convert byte offsets to the existing Unicode character-offset contract and copy the original substring, preserving zeroes, spaces, hyphens, and letter case. This guarantees source fidelity, not that the chosen span is actually an OTP.

For ordinary messages, process all text in one pass. For long messages, start with overlapping 512–1,024-token windows and repeated subject context, then merge spans by source position. Assess coverage after normalization separately from extraction quality. Keep an optional cheap learned block router as an ablation; it can reduce compute but imposes an upper bound on recall when it drops the only relevant block. A fixed top-k router also risks losing legitimate multiple codes.

Add only structural features available from the current parser: subject/body identity, block breaks, table-cell grouping, and emphasis where available. Full browser CSS layout and image rendering would add another expensive subsystem. Keep quotes/hidden content excluded consistently with the current product contract.

For CPU deployment, benchmark an exported static inference graph and a compact native runtime, with model weights loaded once. Compare FP32 with calibrated INT8 and, if needed, quantization-aware training. Pick operators based on actual backend support and measured batch-one performance. RoPE, gated layers, local attention, or low-bit weights are not automatic CPU wins. GPU-efficient training kernels can coexist with a different CPU inference implementation, subject to parity checks.

**Proposed stretch targets on the Core Ultra 9 185H:** ≤15 ms median and ≤30 ms p95 for complete warm requests up to 512 input tokens; ≤500 ms cached cold startup; ≤30 MB weights and ≤150 MB incremental resident memory. These are targets, not forecasts. A 7.3M model has roughly 29 MB of raw FP32 weights or 7.3 MB of raw INT8 weights, excluding metadata, scales, tokenizer, runtime, and activations. Evaluate longer mail separately.

## Training and evaluation plan

### Data and label contract first

Keep the existing product scope: login, sign-in, email verification, reset, and transaction-authentication codes; return every eligible code exactly as written. Distinguish explicitly stale/quoted codes, permanent passwords, recovery-code lists, tracking IDs, invoice numbers, dates, prices, phone numbers, postal codes, and coupons. Specify policy for ambiguous recovery or expired-code messages before annotation. Finding an OTP does not establish the sender's authenticity or that the code remains valid.

Create structured synthetic message families with numeric, alphabetic, alphanumeric, spaced, and hyphenated codes. Vary prose, ordering, HTML nesting, split DOM nodes, Unicode, subject-only codes, code placement, missing values, multiple accounts, and distracting numbers. Include minimal pairs where the same string changes purpose: “login code 004219” versus “discount code 004219.” Do not let provider, code shape, or prominence perfectly predict the label.

Split by provider/template family and generation provenance **before** augmentation, with near-duplicate checks. Randomizing digits does not make a fresh test template. Maintain separate training, tuning, calibration, and frozen test partitions. The old 31 examples remain regression fixtures. Synthetic-only evaluation supports synthetic claims; real-world claims require a separately sourced, reviewed, consented test set kept outside Git.

Start with a 10k–30k-example pilot; expand toward 100k–500k only when diversity and learning curves justify it. These are planning ranges, not established data requirements. Have teachers label or adjudicate difficult permitted examples, validate offsets mechanically, and manually audit disagreement plus a sample of agreement. Consensus is a label-quality signal, not ground truth. Include ordinary negative mail in deployment-like proportions for final evaluation and calibration.

### Experimental arms

| Arm | Purpose |
| --- | --- |
| Current pinned GLiNER2.5 pipeline | Accuracy, latency, cold-start and memory reference |
| Small character CNN tagger | Cheap learned latency floor; test whether local context already solves enough of the task |
| OTP-fine-tuned GLiNER2.5 | Isolate the benefit of domain data; potential teacher |
| Small pretrained encoder + task heads | Measure the value of transferred language knowledge |
| Scratch 7.3M encoder + supervised labels | Test whether narrow specialization suffices |
| Same scratch student + teacher supervision | Isolate distillation benefit |
| Best student + structural features | Measure HTML/field information benefit |
| Best student + INT8/QAT | Measure speed/footprint gain and accuracy cost |

Use matched data, fixed evaluation, and three student seeds initially. Add the approximately 3M and 14M variants only if the first size comparison warrants it. The CNN control should include distant-context and ambiguous-purpose cases so a fast local pattern matcher does not win on template memorization. Teacher confidence is not a calibrated correctness probability.

For the scratch arm, train the tokenizer only on training material, initialize all weights randomly, and optionally begin with domain masked-language modeling. A 20M–100M-token pilot is a reasonable experimental range, not a claim of sufficient pretraining. Follow with supervised span/purpose learning, optionally add teacher-distribution losses, then mine new training failures and calibrate abstention on a separate set. Keep gold-label supervision so the student can correct teacher errors. Different tokenizers require alignment through source characters before distilling boundary distributions.

A starting loss can combine span/tag cross-entropy, span-purpose cross-entropy, and weighted distillation. Measure whether auxiliary heads help. Reserve any sequence-level/RL objective for a documented failure that supervised objectives cannot fix. Do not reuse numeric-edit similarity as the correctness objective: one wrong digit is a wrong code.

### Acceptance evidence

- **Accuracy:** exact code-set match per email; exact span precision/recall; false-positive rate on negative emails; misses on positive emails; no-answer and multiple-code behavior. Report both occurrence-level offsets and the deduplicated code set that the UI actually uses.
- **Coverage:** separate parser/normalization losses, truncation losses, router misses, extraction errors, and purpose errors. Test beginning/middle/end placement and cross-window boundaries.
- **Slices:** template/provider held out, format, code length, language, quoted history, malformed HTML, Unicode, and number-dense negatives. English-first is the comparison to today's system; multilingual support is a separate measured milestone.
- **Reliability:** count failures, timeouts, and invalid spans as unsuccessful requests. Tune thresholds on calibration data, then freeze them. Measure selective accuracy alongside coverage so abstaining on everything cannot win.
- **Performance:** complete warm request p50/p95, worker/model startup, initial install/download, peak and idle memory, tokenizer/parsing/IPC costs, and length-dependent latency. Disable result caching during measurement, alternate implementations, and record thread count and power conditions.

Proposed quality goals are at least 99.9% accepted-code precision, at least 99% positive-message recall, and at most 0.1% negative-email false positives. They are not achieved results. Report counts and uncertainty rather than declaring success from a point estimate. With zero errors, roughly 3,000 independent relevant observations only support an approximately 0.1% one-sided 95% error upper bound; repeated variants of one template are not independent coverage. Precision also depends on how often users invoke extraction on actual OTP mail. Evaluate at realistic prevalence and use family-aware uncertainty estimates.

### Compute and next action

Live hardware inspection found an **RTX 4070 Laptop GPU with 8,188 MiB VRAM** and a **Core Ultra 9 185H**. A 3–15M-parameter student should be feasible locally with moderate sequence lengths and batches; establish the actual training memory/throughput with a pilot. No training-fit measurement was performed during this research.

An L40S is useful for larger teacher inference, larger batches, or running more candidates. The student does not by itself justify a multi-GPU setup. Measure one pilot's examples/second before estimating GPU-hours or renting hardware; teacher data generation may cost more than student training. Keep Python training environments managed by `uv` and inference measurements on the target CPU.

The next concrete deliverable should be the frozen data contract and benchmark plus the three core baselines: current GLiNER2.5, a domain-fine-tuned pretrained encoder, and the scratch student. Then use measured errors and latency to decide whether structure, distillation, quantization, or additional compute earns its complexity.
