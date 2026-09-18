# First local OTP specialist campaign

Started 2026-09-19, before task training. The active goal is to train and evaluate a CPU-first specialist, then change the product only if the evidence supports it. The [design](../../docs/research/otp-specialist-design-2026-09-19.md) defines the wider research direction.

## Scope and fixed comparisons

- Data: synthetic messages only, normalized by `cmd/otp-normalize`, which calls the same function as the live UI. No private mail is required.
- Initial candidate: four-layer width-192 GELU-768 semantic encoder, reversible 8,192-entry byte BPE, full-byte boundary path, cached span-purpose/status heads. Actual implementation has 3,417,936 parameters at the full vocabulary size.
- Larger candidate: four-layer width-256 GEGLU-512, same heads, 4,802,256 parameters.
- Quality control: pretrained Ettin-17M with comparable task heads, preserving its pretrained tokenizer and attention. Compare scratch and distilled students.
- Incumbent control: the unchanged production GLiNER2.5 worker through its existing pinned runtime. A task-adapted incumbent remains required before a claim that the architecture itself is superior.
- Negative learning control: shape-matched purpose/status label shuffling, valid source spans preserved, teacher supervision disabled. Evaluate on untouched development gold; training-set memorization is expected to be possible.

## Split and selection contract

The generated corpus has separately assigned phrase families for training, development, calibration, certification, and synthetic test. Values, role edits, and HTML views inherit their scene/family split. These are correlated, manually authored grammar families, not independent real-email samples. Exact value-masked duplicates are audited; broader semantic independence is not established.

The separately authored 80-message challenge has 40 phrase families and 39 no-result / 36 single-copy / 5 picker gold actions. Its frozen SHA-256, after pre-training normalization adjudication, is `b050c5c56d62c6e3d375ac89414571d5a20dcab7beda73b63617e638be615527`. Training and checkpoint selection must not read it. Two fixtures preserve evidence of combining-mark loss in the current normalizer; one loses an eligible code. End-to-end scoring retains the original target, so preprocessing damage cannot become a successful extraction.

1. Train the tokenizer on training text only.
2. Select checkpoints by development exact-action accuracy, then code F1, at fixed ranking-score threshold 0.5. Development is available for diagnosis. Calibration and final test data are not used for this selection.
3. Calibration grid: `0, .1, .2, .3, .4, .5, .6, .7, .8, .85, .9, .95, .975, .99`. Select positive-action coverage subject to zero observed incorrect single-copy **and nonempty** actions, including pickers. The picker constraint was added during code review before any calibration run. An all-abstaining model is not a useful feasible result.
4. Freeze checkpoint, tokenizer, decoder, and threshold before certification and final challenge evaluation. Calibration success is not a statistical certificate. A failed certificate cannot be repaired by retuning on the same sample without a valid declared multiple-testing procedure.
5. Preserve all invalid outputs, timeouts, and preprocessing losses in the denominator. Returning one correct code when a picker was required is an incorrect action.

## Initial training settings

Use the available RTX 4070 Laptop GPU (8 GB) locally. Start with a small bounded canary before the 20,000-source-scene corpus. Three passes, seed 17 initially, AdamW learning rate 3e-4, weight decay .01, warmup5%, cosine decay, gradient clipping1.0, dropout.1, BF16 when supported. Batch size is measured against activation memory; the pilot does not pretend to match the design's larger effective token batch. Seeds29 and43 are planned for finalists.

Initial objective: byte-boundary cross-entropy, purpose cross-entropy, and .25 times textual-status cross-entropy. Background boundary weight .15. Distillation, corrupted candidate boundaries, and pretrained initialization are separate declared arms. Any later data or objective changes get new versioned run directories and remain development-driven.

After the first 750-step canary, code review removed an unintended subtype-argmax acceptance gate: all legal proposals are ranked by boundary confidence × summed eligible-purpose probability × current-status probability. Thresholding that score determines acceptance. This prevents mutually exclusive authentication subtypes from suppressing their combined eligibility mass. The score is not a certified probability. Tokenizer checksums are verified during checkpoint loading. Teacher targets that disagree with known gold, and intentionally corrupted spans, are excluded from distillation. These changes precede calibration and independent challenge evaluation.

## Evidence and adoption gates

Development revision after V1 saturation: generator `manual-scenes-v2` adds 36 train-only natural phrase families, fixes final semantic slice tags, and separates unresolved intent from unresolved textual validity. The V2 corpus still has 20,000 training scenes/80,000 views. All existing held-out family assignments remain, but generated development retains scaffold grammar and does not cover temporal uncertainty. The separately authored 120-message natural **development** set was frozen before its first model evaluation, with SHA-256 `47e3d4feca2753957dcc5b5ef15122c54c64eb633b74a9f477fdd1537cb63616`. It is explicitly available for diagnosis; it is not a new blind test. The original 80-message challenge stays locked. V2's longest audited smoke messages still fit 512 semantic tokens, so long-window implementation tests do not establish long-message model accuracy.

The trained V1 specialist reached99.8047% exact actions on1,024 generated development messages. The task-adapted incumbent achieved256/256 extraction-only actions and255/256 with the production purpose-veto logic on its256-message development canary. These results make broad-language evaluation necessary; they do not show architectural accuracy superiority. The purpose-veto logic is unchanged but its shared encoder has been fine-tuned, so it is not a frozen-model comparison.

Store configs, code/source hashes, input hashes, tokenizer hash, per-step losses/gradient norms, per-example predictions, exported-graph parity, latency, model bytes, and memory. Binary checkpoints, generated corpora, and environments stay ignored; source, small synthetic fixtures, manifests, and summarized evidence are committed locally.

The first milestone is a measured learning result and fair comparison, not a promised 99.9% success rate. Require actual held-out action improvement with useful recall, no hidden picker regression, and exported CPU validation before replacing the current extractor. Synthetic-only evidence is explicitly insufficient to assert broad real-mail accuracy or universal benchmark superiority.

## Subsequent evidence

See [trained-model results](../../docs/research/otp-trained-results-2026-09-19.md) for the completed scratch, larger-capacity, pretrained, and distillation comparisons. The natural-language development results do not support adoption: the best exact-action point estimate still has frequent incorrect accepted codes. Increasing scratch capacity and distilling only purpose probabilities did not improve its exact-action score in these single-seed runs. Finalist seed replications are deferred until there is a candidate with credible behavior on broader development data.

Public datasets are evaluated under [a separate fixed-model protocol](PUBLIC_BENCHMARK.md). Newly derived extraction labels are distinguished from native dataset labels, English is the initial semantic scope, and downloaded messages remain outside Git. Their external origin does not guarantee semantic or pretraining independence.
