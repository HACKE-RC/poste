# Bedrock synthetic-render pilot audit

The pilot produced 37 model-agreement admissions from 64 attempted scenes. A separate AI agent reviewed every accepted normalized message before inspecting its stored labels or rationale annotations. That review admits 33 rows' labels, quarantines four rows, and rejects the existing rationale targets on two otherwise label-supported rows. Only 31 rows pass both checks. No training corpus was created or model trained from this audit.

The writer was `openai.gpt-oss-120b-1:0`; the blind judge was `qwen.qwen3-next-80b-a3b`, both through Bedrock. All 64 writer calls returned; six outputs failed value preservation before judging. There were 58 judge calls and no API-error calls. The existing filter rejected 19 plan/judge disagreements, six missing/modified/duplicated writer values, one missing candidate, and one nonunique or non-source-exact judge value. These 27 rejections remain recorded. Admission thresholds were not relaxed.

The [per-ID ledger](../../research/otp_specialist/evidence/bedrock-render-pilot-v1-audit.json) binds the original plans, raw attempts, normalized training rows, evidence sidecars, generator, and normalizer by SHA256. It contains no raw message text or code values. Original collection artifacts remain ignored under `artifacts/bedrock-render-pilot-v1/`; the accepted-by-model training file has SHA256 `88ff14f9e93dbd1645de387cc8dff52f54300d4d016ed89bad626dd6a7988601`.

## Semantic findings

IDs below abbreviate the common prefix `bedrock-render-v1-17-`.

| ID | Disposition | Reason |
| --- | --- | --- |
| 00020 | Quarantine | Completed-payment wording and a valid booking transaction code do not establish a remaining usable authorization action; a receipt/reference interpretation is possible. |
| 00041 | Quarantine | Uncertainty concerns the identifier's purpose, but the stored status also asserts uncertain validity without supporting temporal evidence. |
| 00056 | Quarantine | A bare current transaction-code label does not establish authorization rather than a transaction reference. |
| 00062 | Quarantine | Already-approved/completed-payment framing leaves remaining usability ambiguous despite a current-code assertion. This is ambiguity, not a claim that the stored label is certainly false. |
| 00000 | Admit labels; reject rationale | The sole evidence interval is the opaque value itself. |
| 00060 | Admit labels; reject rationale | The sole evidence interval is a generic code field, omitting the authentication context elsewhere in the message. |

No replacement labels were invented for quarantined rows. A supported purpose/status decision from the full message does not make an arbitrary source-exact quote a useful rationale target. Conversely, an insufficient rationale does not invalidate a clearly supported full-message label. The remaining 31 rows pass this agent review, not independent human verification or deployment-quality certification.

## Contract and coverage findings

The source passes only normalized message text to the judge; it does not directly pass typed-plan labels or benchmark examples. Candidate values and all evidence intervals match the source exactly. The explicit `candidate_annotations_complete=false` flag correctly prevents treating unannotated proposals as verified negatives. All nine existing tests pass; they validate deterministic plans, schema/disagreement rejection, and source preservation, not semantic entailment.

The plan schedule creates a strong style shortcut: eligibility depends on index parity, while style depends on index modulo eight. Four styles always receive a current eligible primary; the other four always receive an ineligible noncurrent primary. The next generator version should independently cross style, domain, purpose, validity, format, and distractor count, preferably with paired interventions. This pilot must remain unchanged as evidence.

Evidence lookup also selects the first occurrence of any repeated quote. Future annotations should supply validated offsets or uniquely occurring quotes and distinguish purpose evidence from validity evidence. Exact matching alone cannot check whether a quote concerns the intended candidate.

The pilot contains no forced cross-window relation controls, no two eligible primaries, no repeated values, and no ordinary notifications without an opaque primary. One accepted message also mirrors annotation concepts through explicit purpose/status fields. Treat these outputs as a bounded language-rendering experiment, not broad natural-email coverage. Neither agreement between two models nor an additional AI review establishes statistical independence or human gold.

Validation: `uv run --project research/otp_specialist --with pytest python -m pytest -q research/otp_specialist/tests/test_bedrock_render.py` — nine passed. The generator and normalizer were not edited, and no private email, frozen challenge, or learner predictions were inspected.
