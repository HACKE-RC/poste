# Requiring both evidence references changes attention, not reliable binding

The preregistered equal-reference loss increased attention to currentness clauses, including clauses outside candidate-containing windows. It did not reliably improve the decisions that motivated the experiment. Controlled development accuracy tied, mechanism accuracy fell slightly, and correctness on eligibility-changing scene pairs fell from 5/35 to 2/35. This is a negative result for the sufficiency of reference coverage in the existing head, not evidence that rationale supervision cannot work.

The [preregistered contract](../../research/otp_specialist/experiments/rationale_reference_v3.json) was committed in `0eacc6d` before implementation and training. [Machine-readable evidence](../../research/otp_specialist/evidence/rationale-reference-v3-results.json) records exact artifacts, hashes, diagnostics, and the independent prediction recount. No public benchmark, locked challenge, sealed provider templates, new teacher rows, or threshold search was used.

## Matched experiment

Both arms use the same frozen original Ettin encoder for candidate queries and full-message memory, the same V2 boundary proposals, and an identical 183,960-parameter evidence head. The runs share initialization, all three ordered-example hashes, 4,000 controlled training rows, balanced eligibility weights, batch size 8, learning rate 0.0003, rationale weight 0.2, seed 17, and 1,500 updates. Results use the fixed final checkpoint and threshold 0.5. Weighted sigmoid scores are not calibrated probabilities. Actual extraction receives text only; gold-injected candidate caches are used separately for training and diagnostic measurements.

For reference attention masses `M_j`, the stable-union control minimizes `-log(sum_j M_j)`. Equal-reference minimizes `mean_j(-log M_j) - log(K)`. For the audited disjoint references, this equals union localization plus KL from uniform reference coverage to the model's relative mass on those references. The loss still contributes one term per candidate-slot, with the same outer reductions and weight. A single-reference slot is identical across arms; absent slots contribute no rationale loss. Both arms aggregate all existing overlapping-window copies of a reference and use stable log-sum-exp. No slots, parameters, labels, or relation features were added.

The loss integration passed 32 focused tests. Both small execution canaries completed four updates with identical initialization/order and unchanged cache files; their tiny development slice supports no quality conclusion. Both full runs and all final inference/diagnostic jobs completed. The independent recount verified all 1,200 scheduled final message predictions across the two arms, exact source spans, all six recorded summaries, and 4,400 unique cached files. There were zero missing/duplicate IDs or processing failures.

## Fixed final extraction

| Reused development set | Stable union: correct actions | Equal reference: correct actions | Correct positive actions, union → equal | Wrong nonempty actions, union → equal |
|---|---:|---:|---:|---:|
| Controlled, 400 messages / 127 positive | 291/400 | 291/400 | 33 → 29 | 39 → 42 |
| Natural, 120 messages / 72 positive | 53/120 | 57/120 | 7 → 11 | 2 → 3 |
| Mechanism, 80 messages / 52 positive | 45/80 | 44/80 | 17 → 16 | 11 → 13 |

No-code false actions are 15→11 of 273 controlled negatives, 2→2 of 48 natural negatives, and 0→0 of 28 mechanism negatives. Exact eligible-code TP/FP/FN are 79/43/72→79/44/72 on controlled development, 12/3/79→19/4/72 on natural development, and 41/11/27→40/12/28 on mechanism messages. The natural gain comes with another wrong nonempty action and does not resolve the binding failure.

## Evidence localization and binding

These attention measurements use source-annotated gold candidates and must not be read as extraction accuracy. References are counted over correlated scene views and candidate occurrences.

| Oracle development diagnostic | Count | Stable union | Equal reference |
|---|---:|---:|---:|
| Mean support mass on eligible candidates' currentness clause | 159 occurrences | 0.0552 | 0.1634 |
| Mean support mass on all currentness clauses | 260 references | 0.0425 | 0.1399 |
| Mean support mass on currentness clauses unreachable from any complete candidate-containing window | 104 references | 0.0199 | 0.0990 |
| Mean support mass on own currentness, current-vs-old competitors | 56 occurrences | 0.0543 | 0.1573 |
| Mean support mass on the other candidate's decision, same 56 occurrences | 56 occurrences | 0.0632 | 0.1791 |
| Own currentness receives more support mass than the other decision | 56 occurrences | 18/56 | 22/56 |

The objective moves attention toward decision clauses, but the unrelated old candidate's clause still receives more support attention on average. Joint acceptance of the current code and rejection of the old code remains 5/56 controlled messages and 2/32 mechanism messages in both arms; on six natural current-vs-old messages, both arms get zero joint decisions right. These counts include proposal failures and are separate from the oracle attention diagnostics.

Among 100 controlled status-edit pairs, 35 change the eligible action set. Both actions are correct on 5/35 pairs with union and 2/35 with equal-reference. Of 39 changed gold occurrences, acceptance changes on 12→5 and both decisions are correct on 10→5. Of 109 unchanged occurrences in those status-edit pairs, acceptance changes unnecessarily on 16→10. Improved invariance is not necessarily improved reasoning: a model can preserve a wrong decision.

Training gold-candidate AUROC falls from 0.94184 to 0.92747, while oracle development AUROC changes from 0.82256 to 0.82442. A small ranking change does not overcome poor exact decisions at the declared operating point.

The historical clamped-union run and the new stable-union control have identical actions on all 600 final messages. Their largest absolute candidate-score difference is below 0.000010. This is an observed reproduction for this run; stable numerics remain a separate implementation change and must not be credited to equal-reference coverage.

## Limits and decision

This is one seed on repeatedly reused development data, not a confirmatory benchmark or deployment choice. Four views of each scene, template families, repeated candidate values, and adjacent/distant mechanism pairs are correlated. Source-reference attention is diagnostic and does not prove a faithful causal explanation. The original encoder cannot be treated as a small on-device student, and diagnostic timings are not an inference performance claim.

The existing contradiction/uncertainty-inaccessible mechanism slice contains 26 messages, including 15 positives. The separately audited currentness-inaccessible slice contains 25 positive messages, with only 14 positives overlapping the first definition. Both retain their own denominators in the evidence; neither replaces the full 80-message result.

On the first slice, correct positive actions change from 0/15 to 1/15. On the different 25-positive currentness slice, both arms get 7/25 right. On the 43 controlled positive messages with inaccessible currentness, correctness changes from 13/43 to 12/43. These descriptive slices do not establish improved distant reasoning.

The proposed reference-coverage mechanism is insufficient in this matched test. Preserve the loss implementation and negative result, but do not promote the equal-reference arm. The remaining explanation to test is whether candidate-specific identity and status relations are represented and learnable; further template volume or higher attention mass alone is not evidence that they are.
