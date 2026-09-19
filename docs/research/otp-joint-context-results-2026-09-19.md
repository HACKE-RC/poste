# V10: full-context evidence training did not advance

Adding the existing controlled-evidence corpus reduced natural-message accuracy and valid-code retention. **No candidate advances.** The fixed 2,048-token candidate fails five registered gates: natural exact actions, correct positive actions, net improvement, mechanism accuracy, and controlled-set proposal recall. Results and source bindings are in the [compact evidence](../../research/otp_specialist/evidence/joint-context-v10-results.json).

Both models started from the original Ettin checkpoint and trained the same 18 tensors while preserving 49 frozen tensors. Each of 1,000 updates retained the common-12/teacher-4 batch and its existing retention losses. A separate four-document forward added 0.25 times its document-mean task loss: extra common data for the control, or full-source evidence for the candidate. Status CE remained weighted 0.25. Evidence inputs fit 1,024 tokens; no rationales, new labels, architecture changes, or threshold search were introduced. Two full training loops took 169.33 seconds in total. Updates and document counts were matched; token counts and compute were not. [Registered protocol](../../research/otp_specialist/experiments/joint_context_v10.json).

| Fixed 2,048-token evaluation | Extra common | Extra evidence |
| --- | ---: | ---: |
| Natural exact actions / 120 | 98 | 92 |
| Correct positive actions / 72 | 58 | 50 |
| Wrong nonempty actions | 16 | 13 |
| No-code false positives / 48 | 8 | 6 |
| Generated V2 exact actions / 1,024 | 1,007 | 1,009 |
| Controlled exact actions / 400 | 234 | 253 |
| Controlled correct positive actions / 127 | 56 | 28 |
| Mechanism exact actions / 80 | 34 | 31 |

The natural comparison has four fixes and ten regressions. The controlled-set accuracy increase accompanies a fall in eligible-value recall from 142/151 to 58/151; rejecting more candidates is not evidence of better binding. Candidate proposal recall also falls to 150/151 on that set, below the required 151/151. At the descriptive 512-token setting, natural scores are 97 versus 91 and mechanism scores 36 versus 32. Only the 2,048-token comparison can select a candidate; processing integrity applies to every registered pass.

## Training-source binding remains weak

The separate oracle-span diagnostic uses 448 old/current pairs, comprising 256 old-first and 192 current-first rows. These are correlated views of 192 latent scenes. The corpus is in-sample for the evidence-trained model and untrained diagnostic data for the control; these are not product extraction scores.

| Oracle diagnostic | Extra common | Extra evidence |
| --- | ---: | ---: |
| Retain current and reject old / 448 | 44 | 59 |
| Current values retained / 448 | 382 | 181 |
| Both values rejected / 448 | 34 | 202 |
| Purpose argmax correct / 896 occurrences | 844 | 893 |
| Status argmax correct / 896 occurrences | 416 | 442 |
| Old-first joint success / 256 | 13 | 21 |
| Current-first joint success / 192 | 31 | 38 |

Equal-orientation macro joint accuracy increases from 10.61% to 14.00%, but retaining current values deteriorates sharply. The model learns purpose labels much more successfully than the paired validity relation. Common replay remains perfectly fit on all 5,544 purpose/status labels; teacher status fit regresses from 209/212 to 184/212, and teacher oracle decision accuracy from 152/152 to 141/152. This recipe does not solve the binding problem; the result does not establish an architectural impossibility.

All 6,496 product predictions and 16,304 separate oracle-fit messages completed with zero processing failures. Saved training and independent counting audits bind source inputs, schedules, weights, and outputs. These repeatedly used development sets are not final certification, and no public or sealed set was used.

The first counting audit stopped on one of 45,168 fit-probability vectors: its normalization error was 3.0148e-7, just above an arbitrary 3e-7 guard. The preserved correction uses a conservative FP32 summation-error bound; probabilities, scores, thresholds, and metrics are unchanged. No model rerun was needed.

The first evaluation process aborted during native tokenizer validation **before any model calls**. Its 6,496 product and 16,304 fit messages were unattempted, not wrong model answers. A prospectively recorded continuation used identical checkpoints and sources in a fresh process. The native memory error remains unexplained: 25,000 tokenizer probes passed, but no package or source fix is claimed. The [continuation record](../../research/otp_specialist/experiments/joint_context_v10_runtime_continuation.json) preserves that failure separately.
