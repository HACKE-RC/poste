# Last-two-block adaptation of the OTP specialist

Adapting the final two encoder blocks reaches **98/120 natural-development actions**, up from the frozen-head teacher continuation's 90. It recovers more positive actions and produces fewer false actions. The candidate nevertheless **fails the declared adoption gate**: V2 development falls from 1,000 to 992 correct actions, and the matched old-data control loses proposal recall on controlled long messages. No model is promoted.

## Experiment

The [prospective protocol](../../research/otp_specialist/experiments/encoder_adaptation_v5.json) retains the original architecture, exact source copying, factorized decoder, threshold 0.5, and 512-token windows with 64-token overlap. Both arms restart from the original selected Ettin checkpoint. They update the final local-attention block, final global-attention block, and existing span heads: 1,132,299 parameters in 18 tensors. All 49 other tensors remain bit-identical. Frozen boundary weights can still produce different outputs when their encoder inputs change.

The data and exposure match the preceding frozen-head experiment: 4,000 common replay messages plus either 79 old auxiliary messages or 79 audited teacher messages. Each of 1,000 updates uses 12 replay and four auxiliary messages. The full sources fit within 512 tokens; maximum training lengths are 203, 199 and 186 tokens respectively. Training averages annotated-span purpose cross-entropy plus 0.25 times status cross-entropy within each document, then across 16 documents. Empty replay rows contribute zero. Teacher annotations remain incomplete; unannotated candidates never become negative labels.

The head learning rate is 0.001 and encoder learning rate 0.00001. The original head dropout, per-document candidate counts, common-first dropout order, schedules and AdamW settings are retained. Encoding happens online with gradients through the two adapting blocks. The old detached cache is used only to check initialization. Each arm uses its fixed final checkpoint; no intermediate development scoring or threshold search occurs.

This is a comparison of practical training packages. The historical frozen-head run optimized detached features on CPU, whereas this run optimizes online CUDA representations. It does not isolate encoder unfreezing from every numerical implementation difference.

## Fixed final quality

Counts are complete correct actions: the exact set of eligible code values, including an empty set when appropriate.

| Reused development set | Original | Frozen old-data head | Frozen teacher head | Two-block old-data | Two-block teacher |
| --- | ---: | ---: | ---: | ---: | ---: |
| Natural / 120 | 89 | 87 | 90 | 85 | **98** |
| V2 generated / 1,024 | 988 | 988 | **1,000** | 988 | 992 |
| Controlled evidence / 400 | 181 | 190 | 201 | 183 | **227** |
| Mechanism / 80 | 32 | 35 | 33 | 35 | 35 |

| Natural metric | Original | Frozen teacher | Two-block old-data | Two-block teacher |
| --- | ---: | ---: | ---: | ---: |
| Correct positive actions / 72 | 58 | 56 | 54 | **60** |
| False actions on no-code messages / 48 | 17 | 14 | 17 | **10** |
| Wrong nonempty actions / 120 | 22 | 20 | 23 | **15** |
| Recovered eligible values / 91 | 77 | 75 | 72 | **80** |
| Incorrect accepted values | 23 | 19 | 22 | **15** |

Against the frozen teacher, the new teacher has 12 natural-message wins and four regressions. All 16 changes occur among messages no longer than 512 tokens; the 12 longer messages remain at seven correct actions. Against the original there are 14 wins and five regressions. Candidate intervals are unchanged on every natural and V2 message, so those action changes come from scores and semantic classifications rather than new candidate spans.

V2 has three repairs and 11 regressions against the frozen teacher, for a net loss of eight. All 539 positive actions remain correct; false actions on no-code messages increase from 24 to 32. Controlled evidence has 49 repairs and 23 regressions, with correct positive actions increasing from 44 to 52 and no-code false actions falling from 116 to 98. Mechanism cases have five repairs and three regressions, but wrong nonempty actions increase. These are distinct tradeoffs, not one pooled accuracy gain.

## Gate outcome

The teacher passes every natural-development criterion: correctness exceeds 90 and the matched control; wrong nonempty actions are at most 20 and at most the control; no-code false actions are at most 14 and at most the control; correct positive actions are at least 56. It also passes controlled correctness of at least 201 and mechanism correctness of at least 33.

It fails the V2 requirement of at least 1,000 correct actions. The old-data control passes its V2 floor of 988 but fails its separate proposal-retention requirement: controlled proposal recall falls from 151/151 to 143/151. Teacher proposal recall stays 1.0 on natural, V2 and controlled evidence, and 66/68 on mechanism, matching its frozen counterpart. No gate is relaxed after observing these results.

## Execution and evidence limits

The independent saved-output diagnostic localizes all 11 V2 regressions to four latent scenes across two phrase families. Current ticket or completed-event references become `reset/current`; the original unchanged extractor was already wrong on all 11. Recombining stored boundary confidence and semantic joint scores confirms that semantic-score changes account for all 30 correctness flips across natural and V2. Individual purpose/status probabilities were not saved, so the diagnostic cannot recover separate marginal confidences. The remaining 22 natural errors comprise seven short purpose/persistence errors, ten short validity errors, four candidate/decisive-note separations in long messages, and one long purpose error despite nearby instructions. These are descriptive categories, not newly measured architectural ceilings.

A training-only audit finds 1,017 reference/current spans in the common replay; the class is already supervised. At temperature 2, the previous teacher head assigns mean non-gold purpose mass of about 2.09% on those references, versus near-one-hot outputs at temperature 1. This motivates the separately declared [purpose/boundary retention study](../../research/otp_specialist/experiments/encoder_retention_v6.json). It does not establish that a retention loss will repair the regression. All diagnostic artifacts and source hashes are attached in the compact evidence.

The disposable four-step canary passed same-device initialization parity, finite nonzero gradients in both encoder blocks and the head, cache-reference tolerances, and frozen-tensor checks. Full training restarted from the original weights in each arm. The two training loops took approximately 34 and 37 seconds, with peak allocated CUDA memory about 240 MB. These are training telemetry, not CPU inference measurements.

All 3,248 new predictions completed with zero reported failures. Historical predictions were reused with hashes, source checks and independent recounts rather than rerun. Independent saved-weight and raw-cohort audits verified the 18 changed tensors, 49 unchanged tensors, exact schedules, all 4,158 selected training rows, source spans, token counts and incomplete teacher flags. The compact evidence binds the independent prediction recount separately.

This is one seed on repeatedly inspected development data, including correlated generated views and natural pairs. The strongest valid Bedrock reference remains 119/120 on the natural set. The new 98/120 result is useful progress but neither state of the art nor deployment readiness. Locked challenges, sealed provider fixtures, public regression data and private mail were not accessed in this experiment. Architecture and inference passes are unchanged; new CPU timing, export parity and quantization behavior have not been measured.

Artifacts: [compact results and audit hashes](../../research/otp_specialist/evidence/encoder-adaptation-v5-results.json), [protocol](../../research/otp_specialist/experiments/encoder_adaptation_v5.json), [preceding frozen-head results](otp-retained-decoder-strong-results-2026-09-19.md). Full new predictions are under `research/otp_specialist/runs/encoder-adaptation-v5-evaluation`.
