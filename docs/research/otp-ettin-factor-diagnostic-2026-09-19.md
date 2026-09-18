# What explains the unchanged Ettin model's 31 natural-development errors?

The largest identifiable error cluster is accepting credentials that are no longer valid, illustrative, or unresolved. Missing code proposals explain none of the 31 wrong actions on this reused development set: all 97 eligible annotated source occurrences already have exact proposals. This points toward improving the existing semantic decision heads before expanding the candidate detector or context length.

This is a retrospective, gold-informed diagnostic of the unchanged Ettin V2 checkpoint. It makes no training, generalization, state-of-the-art, or deployment claim. It uses the existing 120-message natural-development predictions at threshold 0.5, with no new inference, threshold search, or access to sealed evaluations. The artifact reproduces 89/120 correct actions, 58/72 correct positive actions, and false positives on 17/48 no-code messages. All 120 predictions are valid and complete.

## Exact error accounting

Actions compare the complete set of distinct eligible values: accepting one valid value while omitting another is incorrect. The following message categories happen to be disjoint on this artifact; their sum is exactly 31.

| Observed error | Wrong messages | Affected distinct values |
|---|---:|---:|
| Accepting an authentication/reset/transaction value with noncurrent gold status | 16 | 17 extras: 3 old, 4 examples, 10 unresolved |
| Accepting a value with ineligible or unresolved gold purpose | 5 | 6 extras: 2 other, 2 reference, 1 coupon, 1 unresolved |
| Missing a valid value; its highest-score eligible-source proposal has an ineligible purpose argmax | 8 | 11 missing |
| Missing a valid value; its highest-score eligible-source proposal has a noncurrent status argmax | 2 | 3 missing |

The last two rows are descriptive argmax flags. They do **not** identify the unrecorded grouped probability responsible for a low joint score. None of the missing values lacks an exact proposal or has all matching eligible-source boundary scores below 0.5.

There are 170 complete saved proposals: 169 match an annotated source interval exactly; one is unannotated and below the acceptance threshold. There are no unresolved window observations. The 97 eligible occurrences include repeated values; the action-level gold denominator is 91 distinct values summed across messages.

Fifteen of the sixteen currentness false-acceptance messages fit in a single context window. Of 108 single-window messages, 82 actions are correct; of 12 three-window messages, seven are correct. Thus a longer memory alone does not directly address most of this observed currentness cluster. This does not establish whether the underlying problem is representation, head optimization, training coverage, or their interaction.

## Counterfactual bounds without inventing probabilities

The archived score is

\[
S=BPC,
\]

where \(B\) is boundary confidence, \(P\) is the sum of the three eligible-purpose probabilities among seven purpose classes, and \(C\) is current-status probability among four statuses. The archive saves \(B,S\), and the two argmax labels, but not \(P,C\).

Probability-simplex constraints give conservative bounds:

- Eligible purpose argmax implies \(P\geq1/5\); an ineligible argmax implies \(P\leq3/4\).
- Current status argmax implies \(C\geq1/4\); any other status argmax implies \(C\leq1/2\).

For example, if an eligible class has maximal mass \(m\), the four ineligible classes together have at most \(4m\), while eligible mass is at least \(m\). Hence eligible mass cannot fall below one fifth. Inclusive endpoints conservatively admit ties.

Intersect these ranges with \(PC=S/B\), allowing an absolute ratio tolerance of \(10^{-6}\). The implementation preserves the resulting intervals rather than choosing latent probabilities. A zero boundary score leaves the semantic product unidentified. Seven tests include 2,000 independently sampled purpose/status probability vectors and check that the true latent factors and corrected scores remain inside the bounds.

Each oracle correction replaces only its named factor:

- **Boundary:** set boundary confidence to one on already-existing annotated proposals and zero on unannotated proposals. Insert no new candidate.
- **Purpose:** replace eligible-purpose mass with the gold eligible-purpose indicator, retaining boundary and bounded currentness.
- **Currentness:** replace current-status mass with the gold current-status indicator, retaining boundary and bounded eligible-purpose mass.
- **Both semantics:** use boundary confidence times both gold indicators.

Unannotated proposals retain their original scores under semantic corrections, because no gold semantic label exists for them. A value is forced above threshold if any of its proposals' lower bounds clears the threshold; it can clear threshold if any upper bound does. Exact-set correctness is guaranteed only when every gold value is forced and no extra value can appear. The possible-correct count is a conservative upper bound, not a claim that one coherent corrected model attains it.

### Single-window results: the fully observed counterfactual scope

| Oracle correction | Correct actions out of 108 | Previously wrong actions repaired | Previously correct actions broken |
|---|---:|---:|---:|
| None | 82 | — | — |
| Boundary | 80 | 0 | 2 |
| Purpose | 86–91 | 5–9 | 0–1 |
| Currentness | 94–101 | 15–19 | 0–3 |
| Both semantics | 108 | 26 | 0 |

The boundary-confidence intervention repairs no wrong action and promotes two false acceptances already suppressed by boundary uncertainty. This is evidence about a fixed, already-complete proposal inventory, **not** evidence that better boundary detection generally harms extraction.

### All 120 messages: retained-observation results

| Oracle correction | Correct actions out of 120 | Previously wrong actions repaired | Previously correct actions broken |
|---|---:|---:|---:|
| None | 89 | — | — |
| Boundary | 87 | 0 | 2 |
| Purpose | 93–102 | 6–13 | 0–2 |
| Currentness | 102–109 | 16–20 | 0–3 |
| Both semantics | 120 | 31 | 0 |

For multiwindow messages, the archive retains the observation with the highest original joint score for each interval. Changing a factor could let an unretained window observation win. Consequently this second table describes the retained observations, **not full-pipeline counterfactual guarantees** for those 12 messages. The first table avoids this limitation. Any unresolved observation, even below threshold, causes the diagnostic to fail closed because a correction could otherwise trigger whole-message abstention.

## Consequence for the next hypothesis

Currentness is the largest directly identifiable bottleneck and can explain more of the observed deficit than purpose alone. Correcting currentness alone still does not cover the whole gap from 89 to a 119-action target under the retained-observation analysis. Purpose discrimination remains necessary, particularly for valid values whose purpose mass is dispersed or assigned to a distractor category. The perfect two-factor result is a privileged oracle ceiling, not a trained model result.

A useful next experiment must preserve exact proposals while improving both valid/invalid status distinctions and eligible/ineligible purpose distinctions. Report positive-action recall and false actions separately: a gain in correct no-code decisions can cancel lost positive actions. This diagnostic supports that objective; it does not select an architecture or justify phrase-specific rules. New inference to collect full probabilities would tighten attribution, but is unnecessary to establish the dominant error clusters shown here.

## Reproduction and provenance

Run from `research/otp_specialist`:

```sh
uv run --frozen python -m unittest tests.test_factor_diagnostics -v
uv run --frozen python -m otp_specialist.factor_diagnostics --output artifacts/ettin-natural-factor-diagnostic-new.json
```

The CLI accepts only the pinned natural-development input, existing unchanged-model prediction file, and original checkpoint provenance. It validates exact source spans through the shared evaluator and checks input/source hashes before and after analysis. Historical provenance binds the fixture and checkpoint but contains no output-file hash; the new diagnostic pins the existing prediction SHA retrospectively and does not reconstruct missing historical attestation.

- [Compact evidence](../../research/otp_specialist/evidence/ettin-natural-factor-diagnostic-v3.json) contains aggregate results, input/checkpoint/source hashes, limitations, and the raw artifact hash.
- [Diagnostic implementation](../../research/otp_specialist/otp_specialist/factor_diagnostics.py) and [tests](../../research/otp_specialist/tests/test_factor_diagnostics.py) are model-free.
- Ignored per-message artifact: `research/otp_specialist/artifacts/ettin-natural-factor-diagnostic-v3-reviewed.json`, SHA256 `c60c06a13015bd100e67495edb78d04830f4e259a200ee6ba1cf81381b079386`.

An independent read-only mathematical review confirmed the simplex, product, and value-deduplicated action bounds. Its provenance and unresolved-observation concerns were addressed before this report. No model or sealed-data access was needed for that review.
