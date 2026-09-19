# Repeated-value annotation recovers source-reviewed training candidates

The fixed V8 pilot passes its collection-yield gates: the unchanged primary agent review supports labels for **25/28 sources**, including **9/9 reference-only sources**. Of those, 23 also have sufficient selected rationales. This recovers candidates previously excluded by an exact-once value rule; it does not establish a model-quality improvement. All outputs remain outside training, with `training_admitted=false` and `candidate_annotations_complete=false`.

The [prospective protocol](../../research/otp_specialist/experiments/occurrence_reannotation_v8.json) was committed before calls. The [compact evidence](../../research/otp_specialist/evidence/occurrence-reannotation-v8-results.json) binds the inputs, implementation, primary and supplemental reviews, and independent audits.

The pilot reused exactly 28 writer outputs from the earlier V6 collection. Each contained every supplied value unchanged, but at least one value appeared repeatedly. The old collector rejected them before normalization or judging. V8 applied the pinned Go normalizer and verified that all 28 normalized texts exactly matched their original subject, newline and body. No prose, values or source order changed; there were no new writer calls or replacement sources.

One Qwen3 Next 80B A3B call through Bedrock annotated each complete source. The judge saw only source text, 70 enumerated occurrence intervals and 170 source-line chunks. It returned purpose/status per occurrence and evidence IDs; local code copied the source slices. Intended plan labels and modes were withheld. Equal strings remained separate occurrences, and all labels required support from the actual source rather than agreement with writer intent.

All **28 calls returned normal, parseable, schema-valid responses**. There were no failures, missing responses, retries or unresolved calls. Usage was 27,765 input and 5,461 output tokens, with complete usage records. Observed dispatch overlap stayed within four requests; the job completed in 28.42 seconds under its 1,040-second outer cap. These are hosted-job budget figures, not laptop inference timings. Thirty offline collector tests and the zero-call preflight passed.

The primary reviewer read every blind source and proposed annotation before joining parent metadata. It assessed full-source labels separately from each selected purpose/status-plus-binding evidence set. A whole row failed label admission if any enumerated occurrence lacked support. The subsequent metadata audit reproduced every decision reduction and source hash. Parent modes below were joined only afterward; they are generator strata, not independent natural-email families.

| Original plan stratum | Fixed sources | Label-supported | Labels and rationales |
| --- | ---: | ---: | ---: |
| Single usable | 2 | 2 | 2 |
| Uncertain validity | 2 | 2 | 1 |
| Reference only | 9 | 9 | 9 |
| Two usable | 4 | 4 | 4 |
| Usable and revoked | 1 | 1 | 0 |
| Usable and distractor | 3 | 3 | 3 |
| Unrelated revocation | 3 | 3 | 3 |
| Unknown purpose | 4 | 1 | 1 |
| **Total** | **28** | **25** | **23** |

The 25 label-supported rows contain 64 annotated occurrences; the 23 joint rows contain 58. Two rows remain label-only because selected purpose/binding chunks omit the context distinguishing payment authorization from a generic transaction reference or unspecified authorization. Three sources remain quarantined: two have unsupported purpose assignments and one has a material qualification that prevents unambiguous support for current validity. No labels or evidence IDs were repaired.

The registered minimums were 21/28 label-supported sources and 7/9 reference-only sources. Both pass, as do source-ID, accounting, call/time-budget and immutability checks. Independent accounting verified all 70 copied occurrence intervals and 69 bound artifacts. These are engineering collection gates, not accuracy certification.

A supplemental reviewer assessed blind indices 0, 15 and 23 before opening the primary decisions. It agreed on all six row-level label/rationale decisions and 32 comparable occurrence judgments. That reviewer disclosed earlier programmatic access to parent inventory/plans and the generator's label rules. This small, selected check is supplemental evidence, not a claim of fully independent annotation or an inter-rater reliability estimate. The primary decisions remain authoritative and unchanged; both review artifacts preserve their reasoning.

The result is narrower than a general data-generation improvement. These are 28 existing short model-written contexts, at most 641 Unicode characters, not 70 independent messages or fresh inbox examples. Some prose explicitly mirrors the label taxonomy. The repeated-value acceptance rule and ID-based annotation interface change together, so their individual effects are not isolated. Unknown extra candidates may remain unannotated. Repeated mentions also change span exposure under a per-document training loss.

The primary review hash is `6529d2db6bad2de20e26f7abe1ab73505fa827140fbbe5303ccb29322d8eca59`; the independent admission-integrity audit is `2cdc7097c6025a6de46188e65c617080c94704ac721ad9604f53db5477f7bb69`. The evidence file includes the remaining artifact bindings. Existing V7 sources and labels are unchanged, and these candidates are not incorporated into V9. Any learning experiment requires a separate prospective comparison; this pilot adds no task-accuracy, calibration, compression, CPU or adoption result.
