# QA warmup mostly learns NULL; question-dependent retrieval remains weak

The fixed QA warmup improves exact annotated occurrence correctness from **0 to 303/1,024**, but **238 successes are native impossible questions**. It retrieves only **65/735 answerable occurrences** and predicts NULL for another **551/735**. Always predicting NULL would score 289/1,024: the trained model gains 65 answers but loses 51 impossible questions, a net **14 examples**. This is a limited QA result, not evidence of improved OTP extraction.

| Fixed native diagnostic | Initial | Final | Wins / losses |
|---|---:|---:|---:|
| Exact answer or correct NULL |0/1,024|303/1,024|303 / 0|
| Answerable: exact occurrence |0/735|65/735|65 / 0|
| Impossible: correct NULL |0/289|238/289|238 / 0|
| Same context, distinct questions and disjoint answers: both exact |0/223|1/223|1 / 0|
| Same context, answerable plus impossible: both correct |0/225|16/225|16 / 0|

Token-interval, character-occurrence and exact native-string counts agree in this run; no extra success comes from copying equal text at a wrong occurrence. The two question-pair diagnostics were specified before reading final predictions and use only the fixed 1,024 source rows. They select distinct question strings sharing an identical context, with either mutually nonoverlapping native answer intervals or opposite native answerability. All pairs are retained. The 223 positive pairs share 162 contexts and 355 questions; the 225 mixed pairs share 115 contexts and 319 questions. These overlapping pairs are correlated descriptive observations, not independent trials. Every pair was scored without an error.

## Training and source conversion

The [registered protocol](../../research/otp_specialist/experiments/semantic_qa_warmup_v1.json) restores the exact clean pretrained Ettin backbone, discards other task heads, and adds a fresh 65,920-parameter pointer. Total parameters are 16,863,360. Source and question are encoded separately by the same trainable encoder; bilinear endpoint scores compete over ordered spans and a contextual source-BOS NULL. The objective marginalizes paired native answer intervals, never a cross-product of unrelated endpoints. This is not a Splinter reproduction.

All **3,000 attempted updates completed**, processing **96,000 distinct native training pairs** in the frozen order: 63,319 answerable and 32,681 impossible. The final scheduled update has zero learning rates; there is no checkpoint selection. Training processes 15,335,898 source tokens, 1,383,192 question tokens and 34,929,376 padded positions. The recorded loop takes 350.30 seconds and peaks at 2,523,484,160 allocated GPU bytes. These are training measurements, not CPU or inference benchmarks. The separate two-update smoke uses 64 training pairs and no diagnostic evaluation; full training restarts from identical initial tensors.

The independent conversion audit accounts for all **130,319 native SQuAD2 training rows**: 50 contradictory exact question/context labels are quarantined; 130,269 remain semantically valid. There are 122,516 eligible training rows and 6,358 eligible diagnostic rows in disjoint sets of 420 and 22 connected article/title/normalized-paragraph groups. There are 1,395 distinct eligibility exclusions: 1,205 alignment exclusions and 193 length exclusions, overlapping in three rows. Official validation/test data were not opened. The source is pinned and licensed CC-BY-SA-4.0.

The earlier raw-token-offset cohort remains preserved and ineligible. V2 uniformly trims whitespace from token offset edges using source text alone, then requires exact annotated boundaries spanning the entire overlapping Unicode token group. Source text, tokenizer IDs and native annotations remain unchanged. Plausible answers never become positive targets; unannotated spans are not declared exhaustive negatives. This avoids silently rounding answers or converting unrepresentable positives to NULL.

## Independent verification and limits

The recount checks **2,048/2,048 saved predictions with zero errors**, native source copying, all attempt traces, the full schedule, actual source work, and 95 bound files. CPU-only tensor reads confirm the initial encoder exactly matches the clean parent and the smoke/full initial states are identical. All 44 backbone tensors and all six pointer tensors change by the fixed final checkpoint, with finite values and finite nonzero gradient norms throughout training. No model was instantiated or run by the audit.

Full endpoint logits were not saved, so this audit verifies serialized intervals, source copying and native correctness rather than independently rerunning argmax. Native answers are incomplete annotations; these strict occurrence/string metrics are not official normalized SQuAD EM/F1. The diagnostic is derived from native training data and contains 644 exact contexts within 22 connected groups; it does not establish independence from foundation pretraining. The result uses one seed. Downstream pointer transfer is a separate experiment and remains uncompleted at this report's creation.

[Compact evidence](../../research/otp_specialist/evidence/semantic-qa-warmup-v1-results.json) binds the [source-conversion audit](../../research/otp_specialist/artifacts/semantic-qa-data-v2-independent-recount.json), SHA256 `e3f48293b31673707c3c458906510056ae77d827049110f243cdcbc2ad994fd8`, and the [independent warmup recount](../../research/otp_specialist/artifacts/semantic-qa-warmup-v1-independent-recount.json), SHA256 `add3491210ddfe54d072af2e65dc69854f3fb4b69416c99941565197d975dd94`. Run completion SHA256: `7a6ab0ee5b5f5ec9b59292341322f8ce4aa6ac50bd0956306db9fe62d63de91b`.

## Fixed-checkpoint forced-answer diagnostic

A subsequent bounded probe scores the same 1,024 sources once each, retaining both normal decoding and the best legal non-NULL interval. It changes no weights and selects no threshold. The replayed normal predictions are **byte-identical** to the saved QA final. The independent audit verifies all **2,048 saved decisions**, zero errors, exact source copying, native labels and NULL-margin signs.

Forced non-NULL decoding recovers **152/735 exact answer occurrences**, versus 65 normally. Of 551 answerable rows normally assigned NULL, **87** already rank the correct occurrence first and **464** still rank a wrong occurrence first. Overall, **583/735 answerable rankings remain wrong** even after removing NULL. Exact string correctness is 153, with one equal-string prediction at the wrong occurrence.

On the unchanged 223 same-context question pairs with distinct, nonoverlapping native answers, both-occurrence correctness rises **1→9/223**: eight wins and no losses. The other 214 pairs still fail. The 225 answerable/impossible pairs fall **16→0**, since forcing an answer necessarily fails the impossible member. All pair attempts are scored; the source grouping and correlated-pair limitation remain unchanged.

This separates excessive abstention from weak span ranking. It does not show that one revised NULL threshold can realize every recovered answer, nor identify the cause of the ranking failures. Forced decoding is a diagnostic, not an improved action policy. Downstream pointer transfer is held. A matched continuation comparing independent encoding with query-to-source interaction is a separate prospective test, with no result claimed here.

[Probe evidence](../../research/otp_specialist/evidence/semantic-qa-rank-probe-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/semantic-qa-rank-probe-v1-independent-recount.json), SHA256 `d4a5c62e22a7ee0aaad3fc90e4e3053d46916c54fd3bd2242c52f6f15d1bf857`. The audit uses saved files only and makes no model calls.
