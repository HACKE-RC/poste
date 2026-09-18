# Complete-message context with the frozen OTP extractors

Increasing the input cap from 512 to 2,048 tokens **does not improve natural-message actions for either checkpoint and reduces mechanism accuracy**. The preregistered quality gate fails. This inexpensive inference-policy test does not justify a CPU performance campaign or changing the deployed window policy.

## What changed

The [protocol](../../research/otp_specialist/experiments/context_window_v4.json) fixes two checkpoints: the original Ettin V2 extractor and its 1,000-step audited-teacher continuation. The old 512-token predictions are reused from the independently audited strong-decoder campaign. Only the source window cap changes; tokenizer, weights, RoPE configuration, classifier, boundary decoder, pooling implementation, merge code and threshold 0.5 remain unchanged.

The encoder already supports 7,999 positions. Every evaluated message fits within the new 2,048-token cap, so every new prediction uses one complete source window. The cap is not a padding target: the longest actual message contains 1,066 tokens, including special tokens. This is a window-policy test: accessible evidence, position range, whole-window mean features, boundary proposals and the number of observations entering max-score reconciliation can all change together.

## All scheduled results

Counts are complete correct actions, including correct abstentions.

| Development set | Original, 512 | Original, 2,048 | Teacher, 512 | Teacher, 2,048 |
| --- | ---: | ---: | ---: | ---: |
| Natural / 120 | 89 | 89 | 90 | 90 |
| V2 generated / 1,024 | 988 | 988 | 1,000 | 1,000 |
| Controlled evidence / 400 | 181 | 185 | 201 | 201 |
| Mechanism / 80 | 32 | 30 | 33 | 32 |

All 3,248 new predictions completed without processing failures. No model was trained, no threshold was tuned and no new control predictions were generated.

## Long messages and the short-message control

The source token lengths were recorded before model predictions. Natural development has 12 messages above 512 tokens, controlled evidence has 197, mechanism has 40, and V2's established 1,024-row slice has none. Maximum lengths are 1,066, 589, 573 and 97 tokens, respectively.

| Long slice | Model | Correct actions, 512 → 2,048 | Correct positive actions | Wrong nonempty actions | Paired wins / regressions |
| --- | --- | ---: | ---: | ---: | ---: |
| Natural / 12 | Original | 7 → 7 | 2 → 2 | 2 → 2 | 0 / 0 |
| Natural / 12 | Teacher | 7 → 7 | 2 → 2 | 2 → 2 | 0 / 0 |
| Controlled / 197 | Original | 107 → 111 | 18 → 17 | 73 → 68 | 7 / 3 |
| Controlled / 197 | Teacher | 118 → 118 | 18 → 17 | 64 → 65 | 4 / 4 |
| Mechanism / 40 | Original | 16 → 14 | 10 → 7 | 21 → 18 | 1 / 3 |
| Mechanism / 40 | Teacher | 17 → 16 | 9 → 7 | 19 → 16 | 1 / 2 |

Long natural contains five positive and seven no-code messages. Long controlled contains 62 positive and 135 no-code messages; long mechanism contains 26 positive and 14 no-code messages. These are descriptive dependent development slices, not independent population trials.

For the original extractor, controlled improvement comes from five fewer no-code false actions and one fewer correct positive action. The teacher extractor loses one correct positive action while removing one no-code false action, leaving total correctness unchanged but increasing wrong nonempty actions by one. On long mechanism cases, both models reduce false nonempty actions while losing more positive actions than they recover. Neither meets the protocol's requirement to improve long natural and long mechanism correctness without extra wrong nonempty actions.

Every accepted value set and every candidate interval on the short slices remains unchanged: 108 natural, 1,024 V2, 203 controlled and 40 mechanism messages per model. Short score differences are at most about 0.00000132, consistent with changed FP32 padding and batch composition; all V2 scores are exactly equal. This negative control supports attributing the operational output changes to long-message processing rather than a different checkpoint or decision threshold.

## Proposal and confidence changes

Each model changes complete candidate intervals in the same three controlled messages, adding three intervals and removing three. One eligible value is no longer proposed: controlled proposal recall falls from 151/151 to 150/151 overall, or from 74/74 to 73/74 within the long slice. There is no candidate-interval drift in natural, V2 or mechanism data. The identical proposal drift across checkpoints is expected because their boundary-producing tensors are unchanged.

Whole-message scores can move substantially even when accepted actions do not: the largest shared-candidate score change on long natural is about 0.352 for the original and 0.431 for the teacher checkpoint. At the fixed threshold, no natural action changes. Controlled accepted sets change on 14 original-model messages and 11 teacher-model messages; mechanism sets change on seven and five. A changed score or access to the full message is not by itself successful use of the extra evidence.

## Integrity and interpretation

Code was committed as `e992be5` before any new quality result. The campaign binds the protocol, checkpoint/tokenizer files, source files, full data hashes, ordered selected IDs and every reused control prediction, metric and provenance artifact. The historical control's source snapshot is independently bound; only the evaluation adapters differ, while actual inference dependencies match. The V2 source file contains 8,000 rows; its fixed first-1,024 selection remains unchanged. The experiment preserves all expected IDs and failures, and refuses to overwrite attempts.

Independent raw recount passed all 3,248 new IDs, 10,096 source-exact span/proposal entries, eight full summaries and 24 length-slice comparisons. It separately re-tokenized every selected source with the saved official tokenizer, checked all paired action/interval/score changes against the bound controls, and verified live runtime and frozen-artifact hashes. Full artifacts live in `research/otp_specialist/runs/context-window-v4`; [compact evidence](../../research/otp_specialist/evidence/context-window-v4-results.json) binds the recount and source snapshot alongside the metrics, slices and proposal drift.

This result narrows the diagnosis: supplying the full message to these frozen checkpoints is insufficient to fix their decisions. It does not establish that relevant information is absent from the pretrained representation or that longer-context training cannot help. No new architecture, CPU latency measurement, deployment claim or production promotion follows this comparison. No locked challenge, sealed templates, public benchmark fitting or private mail was used.
