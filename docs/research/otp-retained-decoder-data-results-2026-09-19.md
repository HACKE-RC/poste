# Audited data with the retained OTP decoder

The first data continuation does **not improve natural-development action accuracy**. It ties the original model at 89/120, reducing false actions while missing more valid codes. The stronger optimization follow-up was declared from training-fit evidence before this development result became available; its result is separate.

## Matched experiment

Both arms start from the same original Ettin checkpoint and update only its 17,163 classifier parameters. Encoder, byte features, candidate proposals, pooling, factorized score, threshold 0.5 and complete-window merge remain unchanged. All 61 other tensors are bit-identical after training.

Each of 250 updates contains 12 common replay messages and four auxiliary messages, with the same sampling indices and dropout seeds. The common pool contains 4,000 existing training rows. Auxiliary data is either 79 additional old-training rows or 79 admitted teacher-written rows. The latter are weak AI supervision with incomplete candidate annotations; only their annotated spans receive loss. Six admitted no-value messages are excluded because this span-only objective cannot supervise them.

Learning rate is 0.0001, with purpose cross-entropy plus 0.25 times status cross-entropy. Loss averages spans within each document, then documents within the batch. This reduction is identical across arms but differs from the original model's training reduction. Auxiliary purpose/status priors also differ, so the experiment tests the whole replacement policy, not language diversity alone.

## Fixed final results

Counts are correct complete actions, including rejection when no eligible value exists.

| Reused development set | Unchanged seed | Old-data continuation | Teacher-data continuation |
| --- | ---: | ---: | ---: |
| Natural messages, 120 | 89 | 89 | 89 |
| Original generated development, first 1,024 | 988 | 988 | 992 |
| Controlled evidence development, 400 | 181 | 185 | 216 |
| Mechanism cases, 80 | 32 | 32 | 40 |

Natural-development precision and recall move in opposite directions:

| Natural metric | Unchanged / old-data control | Teacher data |
| --- | ---: | ---: |
| Correct positive actions / 72 | 58 | 54 |
| False actions on no-code messages / 48 | 17 | 13 |
| Wrong nonempty actions / 120 | 22 | 18 |
| Recovered eligible values / 91 | 77 | 72 |
| Incorrect accepted values | 23 | 18 |
| Code F1 | 0.8063 | 0.7956 |

The controlled-set improvement also includes a recall tradeoff: correct positive actions fall from 43 to 37 while no-code false positives fall from 135 to 94. Mechanism positive actions improve from 19 to 21, but that does not establish distant binding. Every set remains a development comparison, and the unchanged decoder still lacks evidence outside a candidate-containing window.

## Training fit identifies the next test

On the 79 teacher training messages, supplying gold candidate intervals and omitting boundary confidence gives 47/79 correct candidate-decision sets before training, 48/79 after old-data continuation, and 49/79 after teacher-data continuation. Teacher purpose/status correctness changes from 92/115 and 81/115 to 97/115 and 82/115. All annotated labels in both old-data cohorts remain correct.

A separately declared, training-only capacity test uses the identical classifier and frozen features, all 79 teacher messages each update, no replay or dropout, and 1,000 updates at learning rate 0.001. Its fixed final head fits **115/115 purpose labels, 115/115 status labels and all 79 candidate-decision sets**. Loss falls from 1.9303 to 0.000767. This rules out an absolute expressivity obstruction on these training examples; it does not establish generalization or identify which optimization change mattered. The head-only diagnostic receives no external evaluation.

The next matched comparison retains replay, dropout, data and inference while increasing both arms to 1,000 updates at learning rate 0.001. It tests stronger optimization as a package. It does not select an intermediate checkpoint or change the decision threshold.

## Integrity and scope

All 4,872 expected predictions completed with no failures. An independent recount checked all 12 metric summaries, 15,144 source-exact spans, input/model/tokenizer hashes, matched initialization/order and the actual frozen tensors. The source V2 development file has 8,000 rows; the comparison preserves the established first-1,024 slice with bound ordered IDs and full-file hash. Evaluation uses fixed FP32 inference batches of 16; no latency claim comes from it.

An initial evaluator path error was caught before any inference and preserved. The corrected run is `runs/retained-decoder-evaluation-v3-v2`. Adaptation steps are 250; the original selected checkpoint's inherited training step is 2,500. Neither is a newly selected development checkpoint.

No locked challenge, sealed official templates, public benchmark text or private mail enters this experiment. One seed, reused development and synthetic teacher supervision cannot establish state of the art. The result is not adopted into production.

Artifacts: [protocol](../../research/otp_specialist/experiments/retained_decoder_data_v3.json), [comparison evidence](../../research/otp_specialist/evidence/retained-decoder-data-v3-results.json), [training-fit evidence](../../research/otp_specialist/evidence/retained-decoder-training-fit-v3.json), [stronger optimization protocol](../../research/otp_specialist/experiments/retained_decoder_strong_v3.json).
