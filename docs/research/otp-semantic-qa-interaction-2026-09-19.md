# Late source attention gives no clear gain over matched QA continuation

Both fixed finals score **321/1,024 exact annotated occurrences or correct NULLs**. Adding source memory to the final question block gives **one answerable win and one impossible-question loss** against independent encoding. Both-answer correctness on the fixed same-context question pairs remains **5/223**. This setting does not establish a useful interaction benefit, and it is not an OTP transfer result.

| Condition | Overall /1,024 | Answerable /735 | Impossible /289 | Answerable predicted NULL | Forced exact occurrence /735 | Both distinct answers /223, normal / forced |
|---|---:|---:|---:|---:|---:|---:|
| Independent, initial |303|65|238|551|152|1 / 9|
| Independent, final |321|98|223|463|173|5 / 11|
| Source memory, initial |300|61|239|558|153|1 / 9|
| Source memory, final |321|99|222|461|174|5 / 12|

The final memory arm wins one forced-answer occurrence and one forced both-answer pair, without a corresponding normal pair gain. On the separate **225 answerable/impossible pairs**, both arms improve **16→22** normal both-correct pairs and finish correct on the same 22 pairs. Forced decoding necessarily scores zero on this mixed slice; that is not a retrieval gate. All pair attempts are scored, with no errors.

Additional training helps modestly in either architecture. Independent encoding has **58 wins and 40 losses** versus its initial state: answerable gains are 48 wins/15 losses, while impossible questions lose ground at 10 wins/25 losses. Memory has 60 wins/39 losses overall. Comparing the two finals, 320 rows are correct in both and 702 wrong in both. Their forced rankings are still wrong on **562 and 561 of 735 answerable rows**, respectively. Each final has 75 normally-NULL positive rows whose top forced occurrence is correct. Normal exact-string scores are 322 rather than 321 because each arm also copies one correct string at a wrong occurrence; forced string scores are 175/176 versus 173/174 exact occurrences.

## What was matched

The [protocol](../../research/otp_specialist/experiments/semantic_qa_interaction_v1.json) starts both arms from the same fixed QA checkpoint, including all **16,863,360 parameters**. Independent initial predictions reproduce the parent exactly, including floating scores. Memory mode changes computation immediately, so its initial predictions differ despite identical tensors.

Source encoding stays unchanged. The memory arm retains final-question-block self-attention and adds live keys and values projected from source H6 using the existing normalization and QKV weights. Existing output projection, residual, MLP and final normalization remain. Source and question keep their separate original positions. No trainable tensors are added. Source-prefix gradients remain live; source output does not attend to the question.

Both arms execute **3,000/3,000 additional updates**, with exactly the same **96,000 exposures in the same order**. The independent reconstruction verifies all original 96,000 exposure IDs before taking the next 96,000 from the continuing seeded sampler. Crossing the 122,516-row shuffle cycle yields **80,892 unique continuation rows**, not 96,000 new rows. Each arm receives 63,272 answerable and 32,728 impossible exposures. Both use a fresh optimizer and the same restarted learning-rate schedule; this is not uninterrupted optimizer continuation. Both fixed finals exist before final scoring. No checkpoint or NULL threshold is selected using quality.

Each arm processes 15,342,502 source tokens, 1,381,490 question tokens and 34,898,368 padded positions. Parameters and exposure match, but compute does not: memory adds 32,508,928 padded source-QKV positions, **884,992,372 active query–source attention pairs** and **3,236,893,824 padded pairs**, including all four heads. Recorded training loops take 340.48/407.89 seconds and peak at 2,544,413,184/2,656,044,544 allocated GPU bytes. These are training measurements, not CPU or deployment benchmarks.

## Independent verification and limits

The recount checks **4,096 normal plus 4,096 forced saved decisions**, zero errors, every training attempt/completion, source work, exact continuation order, saved source copying, native labels and NULL-margin signs. The separate smoke completes two updates/64 pairs per arm with finite nonzero encoder and pointer gradients and no development inference. Full training restarts from the registered parent.

All 127 bound files pass hashing. CPU-only checkpoint reads confirm matching parameter inventories and finite tensors, with all 44 backbone and six pointer tensors changed in both finals. Per-arm full initial states were not separately exported: equality is established by the archived strict-load checks and recorded digests bound to the actual parent, not by independently comparing two exported pre-update files. The audit performs no model calls. Full endpoint grids were not serialized, so argmax itself is not rerun.

This uses one seed and the same repeatedly viewed, native SQuAD2-training-derived diagnostic. The 223 disjoint-answer pairs share 162 contexts; the 225 mixed pairs share 115 contexts. Pairs overlap, annotations are incomplete, and no independent-trial significance or official SQuAD score is claimed. The negative contrast applies to this late-memory intervention and training setting, not all source–question interaction architectures. Further native diagnostics and any higher-learning-rate continuation are separate experiments; downstream OTP transfer remains held.

[Compact evidence](../../research/otp_specialist/evidence/semantic-qa-interaction-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/semantic-qa-interaction-v1-independent-recount.json), SHA256 `04817b7c2812563fbc5f8bb6984e3950431d5af3150346fb1f3e33de5441dd83`. Run completion SHA256: `765ef57ce65e2ae1fffb2c2ad16982d5bf111c66157f3e76bf99c34649d15188`.

## Descriptive source-attention probe

A subsequent fixed diagnostic reuses the **memory-arm final weights** and the same source/question H6 prefixes for both final question paths. It covers all **1,024 pairs in 32 completed batches**, with zero errors. This compares adding versus omitting source keys within one checkpoint; it does not compare the two separately trained checkpoints.

| Head | Attention mass on all source keys | Mass on source content keys |
|---|---:|---:|
| 0 |8.74%|7.65%|
| 1 |12.64%|9.25%|
| 2 |7.53%|7.50%|
| 3 |8.37%|7.55%|

Each value first averages over a pair's active question tokens, then averages equally over all pairs. Content excludes special tokens and source tokens without content endpoints. The mean relative change in final question states, `||memory − independent|| / ||independent||` over active question tokens, is **0.8813%**.

The independent recount reproduces these means from the saved per-pair rows and validates IDs, all attempts, finite bounds, content mass no greater than total source mass, and 27 bound files. Raw attention grids and hidden states were not saved, so the audit does not reconstruct probabilities or norms. Neither attention mass nor this normalized representation change establishes why retrieval fails, measures causal feature importance, or bounds changes in pointer scores. No weights, thresholds or OTP predictions change in this probe.

[Attention evidence](../../research/otp_specialist/evidence/semantic-qa-attention-probe-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/semantic-qa-attention-probe-v1-independent-recount.json), SHA256 `62c19417d7c91d7b1076dbe0df55d95b4b3a8d12075d26673d6142ae58c5f4da`.
