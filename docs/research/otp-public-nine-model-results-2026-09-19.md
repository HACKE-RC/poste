# Public-source OTP comparison with hosted references

The two Bedrock references outperform the local candidates on these public sources, while exposing meaningful differences in how they interpret negative messages. This does not establish a universally best OTP extractor: the SMS corpus has only ten templates, the support-email set has no positive OTP examples, and the rendered-email check contains only three templates. Hosted models are accuracy references, not measured on-device candidates.

This report extends the [seven-model comparison](otp-trained-results-2026-09-19.md#frozen-public-source-comparison) without changing its gold, operating points, or predictions. The [nine-model evidence](../../research/otp_specialist/evidence/public-nine-model-comparison-v2.json) revalidates all original prediction hashes and adds source-checked Bedrock outputs, managed-model metadata, request accounting, and paired template-cluster comparisons.

## Results at the frozen operating points

An action is correct only when its distinct eligible-value set exactly matches the gold set. Returning the right code with an extra ineligible value is an incorrect picker. Processing errors remain in every expected-message denominator.

| Model | Direct-context SMS correct / 6,216 | All SMS correct / 10,000 | Support-email false results / 100 | HTML-preview correct / 3 |
| --- | ---: | ---: | ---: | ---: |
| Bedrock Qwen3-Next | 6,215 | 9,805 | 0 | 3 |
| Bedrock GPT-OSS-120B | 6,006 | 9,596 | 0 | 3 |
| Original GLiNER, production purpose filter | 5,622 | 9,205 | 16 | 2 |
| Adapted GLiNER, production purpose filter | 5,983 | 7,766 | 2 | 0 |
| Scratch192 V1 | 3,560 | 7,146 | 61 | 1 |
| Scratch192 V2 | 2,167 | 3,900 | 16 | 0 |
| Scratch256 V2 | 2,570 | 4,528 | 12 | 1 |
| Purpose-distilled scratch192 V2 | 2,243 | 3,472 | 8 | 1 |
| Pretrained Ettin + task heads V2 | 5,371 | 8,961 | 6 | 0 |

Qwen's sole direct-context failure is a 120-second Bedrock read timeout on a login message, not an observed incorrect extraction. That request remains a failure in the 6,216-message denominator. Its 194 additional disagreements on the full SMS corpus are exactly the 194 fake-portal messages, whose unresolved-purpose gold is explicitly policy dependent. GPT-OSS returns all 9,000 positive SMS values but also accepts all 194 fake-portal values, all 208 loan-response values, and two callback numbers. The latter 210 errors remain in the direct-context slice under the declared policy that an unspecified loan reply value is not an established authentication code.

Both references return no codes on all 100 support emails and the exact expected code on each of the three HTML previews. Those observations support neither a positive-recall estimate from the support emails nor rare-error certification from the previews. Original GLiNER gets two previews correct; Ettin finds all three gold values but adds extra values, producing three wrong pickers. Two Scratch V1 preview failures involve unresolved window boundaries and remain in its denominator.

## Sources and uncertainty

Alusci is synthetic SMS transfer data, not an email extraction benchmark. The primary direct-context slice contains 5,410 positive and 806 negative messages across seven templates. It excludes the generic verification/security templates and fake-portal template that require additional purpose conventions. The full corpus contains 9,000 positive and 1,000 negative messages across ten templates. Both views use the same frozen source and annotations; the overlapping slice is not additional independent data.

The support-email corpus contains 100 individually agent-reviewed synthetic messages with no eligible OTP, conservatively treated as one source group. Its partial order/reference annotations do not establish general candidate recall. The three ReactEmail examples are public synthetic previews rendered as real HTML and normalized through Poste's Go parser, including the hyphenated alphanumeric case. SMS and support-email runs use the existing source-exact plain-text input, so they do not test MIME/HTML normalization. See the [source inventory](public-datasets-2026-09-19.md) for licenses, pinned revisions, annotation provenance, and applicability limits.

Paired differences below compare exact-action accuracy with original GLiNER, resampling entire template groups with 10,000 draws, seed 17, and a descriptive 95% percentile interval.

| Slice | Hosted reference | Difference | Cluster interval | Template groups |
| --- | --- | ---: | ---: | ---: |
| Direct-context SMS | Qwen3-Next | +9.54 percentage points | +1.82 to +39.37 | 7 |
| Direct-context SMS | GPT-OSS-120B | +6.18 percentage points | +0.17 to +29.75 | 7 |
| Full SMS | Qwen3-Next | +6.00 percentage points | +0.74 to +20.21 | 10 |
| Full SMS | GPT-OSS-120B | +3.91 percentage points | +0.14 to +14.63 | 10 |

These intervals retain the actual unequal template sizes. Independence between templates is assumed, not established; shared authorship and generator structure can invalidate nominal coverage. There are very few groups, and comparisons are unadjusted for multiple testing. They describe these observed sources rather than proving general superiority. The one-group support set has no cluster interval; the three-preview intervals retained in the evidence are too coarse for practical inference. No pooled score or iid zero-error safety bound is reported.

## Accounting and provenance

All 90,927 expected predictions across 27 model/dataset artifacts were independently recounted, with unique matching IDs and exact source intervals. None are missing. The two Bedrock references attempted all 20,206 scheduled requests: 20,205 returned valid parsed decisions, and one Qwen request timed out. There were no unattempted messages or content-filtered responses in these six public runs. Together with the two retained Scratch V1 boundary failures, the comparison contains three processing failures. They are distinguished from wrong model decisions, while remaining failures in the operational action metric.

The Bedrock model IDs are `qwen.qwen3-next-80b-a3b` and `openai.gpt-oss-120b-1:0` in `us-east-1`. Requests use the same recorded extraction instruction, JSON output validation, temperature zero, a 4,096-token output ceiling, a 120-second read timeout, and no automatic SDK retry. SMS concurrency is eight; the smaller sets use four. Accepted teacher strings receive score one only to enter the existing action evaluator; this is not a calibrated confidence or a threshold-matched architectural comparison. Raw requests/responses, predictions, configurations, usage, and completion metadata remain local and ignored; the evidence records their hashes without embedding source messages.

Managed service IDs and snapshot metadata do not expose immutable served-weight hashes. Unknown upstream training exposure cannot be excluded. The hosted models see the full normalized message and differ in capacity, pretraining, prompting, and context access from the small encoders; the local specialist and adapted GLiNER data budgets also differ. Consequently, these results motivate investigating richer supervision without proving that any particular architecture or distillation method will inherit the reference models' behavior.

The original specialist evaluation omitted `source_alignment.py` from its live before/after dependency hashes. That previously disclosed limitation remains; source-exact output checks and later hashes cannot retroactively prove live helper immutability. Teacher runs verify their main script and input hashes, not every indirect helper during collection. The aggregate records the shared evaluator/report-builder hashes used for this recount. Hosted request timings are excluded from the [local CPU measurements](otp-trained-results-2026-09-19.md#deployment-and-parallelism).

No local model was retrained or threshold changed, and no private email or frozen challenge was accessed for this extension. This is a completed comparison on limited public sources, not a state-of-the-art or release-readiness claim.
