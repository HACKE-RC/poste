# Stronger optimization of the retained OTP decoder

The audited-data continuation reaches **90/120 natural-development actions**, versus 89/120 for the unchanged extractor and 87/120 for its matched old-data continuation. This is a small exploratory gain: seven messages improve and six regress against the original. Better training fit has not produced a broad extraction improvement, and the stronger recipe loses some of the earlier 250-step teacher arm's gains on generated evidence and mechanism cases.

## Fixed comparison

Both arms start from the same Ettin V2 checkpoint and update only the original `span_hidden`, purpose and status classifiers: 17,163 parameters. The encoder, byte features, boundary model, tokenizer and all other 61 tensors remain frozen. Prediction uses the original full-source windowing, complete-observation merge, factorized boundary × eligible-purpose × current-status score, and threshold 0.5. There is no new inference mechanism.

The [prospective protocol](../../research/otp_specialist/experiments/retained_decoder_strong_v3.json) changes two optimization factors together: 250 to 1,000 updates and learning rate 0.0001 to 0.001. Dropout 0.1, AdamW weight decay 0.01, data and loss remain fixed. This tests an optimization package, not learning rate alone. The protocol was declared from training-only fit evidence before the initial 250-step development result was available to the coordinating agent.

Each update contains 12 common replay messages and four auxiliary messages. The common pool contains 4,000 old training rows. The auxiliary pool is either 79 additional old-training rows or 79 admitted teacher-written rows. The teacher annotations are weak and incomplete; only annotated candidates are supervised, and six admitted rows without candidates are excluded. Purpose cross-entropy plus 0.25 times status cross-entropy is averaged within each document and then across all 16 documents. Empty common documents contribute zero. Auxiliary label distributions differ, so this is a test of the whole supervision replacement, not language diversity alone. Initial classifier weights, common sampling order and auxiliary index order match across arms. Common-document dropout masks match; auxiliary masks need not match after different candidate counts consume different amounts of randomness.

## Fixed final results

Every count below is a complete correct action: the exact eligible-value set, including abstention when the gold set is empty.

| Reused development set | Unchanged | Old auxiliary, 1,000 | Teacher auxiliary, 1,000 | Teacher auxiliary, 250 |
| --- | ---: | ---: | ---: | ---: |
| Natural messages / 120 | 89 | 87 | 90 | 89 |
| V2 generated development / 1,024 | 988 | 988 | 1,000 | 992 |
| Controlled evidence / 400 | 181 | 190 | 201 | 216 |
| Mechanism cases / 80 | 32 | 35 | 33 | 40 |

The natural-message gain against the matched control comes entirely from net improvement on no-code messages; positive correctness is unchanged in aggregate. Against the original, the teacher arm loses two positive actions while removing three no-code false actions.

| Natural metric | Unchanged | Old auxiliary, 1,000 | Teacher auxiliary, 1,000 | Teacher auxiliary, 250 |
| --- | ---: | ---: | ---: | ---: |
| Correct positive actions / 72 | 58 | 56 | 56 | 54 |
| False actions on no-code messages / 48 | 17 | 17 | 14 | 13 |
| Wrong nonempty actions / 120 | 22 | 23 | 20 | 18 |
| Recovered eligible values / 91 | 77 | 75 | 75 | 72 |
| Incorrect accepted values | 23 | 23 | 19 | 18 |
| Code precision | 0.7700 | 0.7653 | 0.7979 | 0.8000 |
| Code recall | 0.8462 | 0.8242 | 0.8242 | 0.7912 |

Paired wins and regressions show the scale of the movement:

| Set | Teacher 1,000 vs unchanged: wins / regressions | vs old auxiliary 1,000 | vs teacher 250 |
| --- | ---: | ---: | ---: |
| Natural | 7 / 6 | 7 / 4 | 6 / 5 |
| V2 generated | 12 / 0 | 12 / 0 | 8 / 0 |
| Controlled evidence | 23 / 3 | 16 / 5 | 11 / 26 |
| Mechanism | 6 / 5 | 4 / 6 | 6 / 13 |

Against the original on natural messages, positive cases contribute two wins and four regressions; no-code cases contribute five wins and two regressions. Five prior wrong nonempty actions disappear and three new ones appear. These transitions do not support a superiority claim on 120 repeatedly inspected messages.

The V2 improvement removes 12 false actions while preserving all 539 positive actions. Controlled evidence trades fewer false actions for less positive correctness than the matched control: 44 versus 47 correct positives, and 116 versus 130 no-code false positives. Mechanism accuracy is worse than the matched control, 33 versus 35; positive correctness is 18 versus 19 and no-code false positives are 13 versus 12. The earlier teacher250 arm remains better on controlled evidence and mechanism, 216 versus 201 and 40 versus 33. No checkpoint is selected from these outcomes.

## Training fit and what it establishes

The separate diagnostic supplies **gold training spans** and omits boundary confidence and false/unannotated proposals. Its results are not extraction accuracy.

| Fit on 79 teacher training messages | Unchanged | Old auxiliary, 1,000 | Teacher auxiliary, 1,000 |
| --- | ---: | ---: | ---: |
| All annotated eligibility decisions correct / 79 | 47 | 48 | 78 |
| Purpose labels correct / 115 | 92 | 95 | 115 |
| Status labels correct / 115 | 81 | 82 | 111 |

All three classifiers still fit every annotated label in the common replay and old auxiliary cohorts. The common cohort includes 28 empty rows that are trivially correct under oracle-span evaluation. Stronger optimization substantially fixes teacher-training underfit while retaining old training labels. The limited development movement therefore cannot be explained solely by failure to learn these 79 training examples. It leaves data coverage, representation and generalization unresolved.

The original diagnostic attempt was preserved after rejecting one summed FP32 probability of 1.0000001192092896 in the old-control classifier on the teacher cohort. The corrected diagnostic permits only excursions within four dtype epsilons and clamps them to [0,1] for probability validation; it recorded one clamp. This does not change any threshold-0.5 decision. Training, model tensors and actual extraction inference were not modified. The corrected artifact is `runs/retained-decoder-strong-v3-seed17/oracle-training-fit-v2.json`.

## Provenance and limits

All 4,872 scheduled predictions completed, with zero failures and all before/after checks passing. An independent recount reproduced all 12 summaries, verified 15,144 source-exact span/proposal entries, checked the actual 61 frozen tensors and classifier hashes, and rederived the matched sampling schedules and exposure counts. Its artifact and live-source snapshot hashes are bound in the compact evidence. The V2 source file contains 8,000 messages; this evaluation preserves the previously established first-1,024 slice, with full source hash and ordered selected IDs bound. FP32 GPU batch-16 evaluation is a quality check, not a latency measurement.

Training ran from source commit `aa8e2eb9a344a387c9ac225bd4757d35b02b0269`; the generalized evaluator was committed in `8f133786f989b975dd53f1ea7a62d2c2cb5d6e1f`. Concurrent unrelated work made the whole Git tree dirty. Relevant runtime files, model/tokenizer files, protocols and inputs are individually hashed before and after; the record does not claim a clean-tree run. Actual adaptation steps are 1,000, distinct from the inherited selected checkpoint step of 2,500. Both adapted checkpoints are the fixed final update, despite being named `best.pt` for loader compatibility.

One seed, reused development, correlated generated views, changed auxiliary class priors and weak teacher annotations limit the conclusion. No locked challenge, sealed official templates, public benchmark or private mail was used. The local decoder still cannot use evidence outside a candidate-containing window. No production model is promoted from this comparison.

Artifacts: [compact results and hashes](../../research/otp_specialist/evidence/retained-decoder-strong-v3-results.json), [protocol](../../research/otp_specialist/experiments/retained_decoder_strong_v3.json), [initial 250-step results](otp-retained-decoder-data-results-2026-09-19.md). Full predictions and provenance are under `research/otp_specialist/runs/retained-decoder-strong-evaluation-v3`.
