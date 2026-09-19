# Contextual training improves literal handling but not held composition

Both continuations learned to distinguish letters-only codes from matched ordinary prose on training sources. The relation-consistency term improved held contextual role flips over data alone, but increased false code boundaries in held prose. **Neither arm passes the registered generalization gates.** Prior composition binding remains **0/148** complete status-swap pairs.

## Matched experiment

The [prospective protocol](../../research/otp_specialist/experiments/contextual_otp_training_v1.json) restores the same 17,193,498-parameter graph checkpoint for both arms. The architecture, source-only decoder and thresholds are unchanged. Each arm executes 1,000 AdamW steps on identical frozen batches: one complete contextual group of 14 sources, with fresh literal draws, per step. The seed is 211; peak encoder/head learning rates are `5e-5/2e-4`.

A group contains three purpose conditions, two validity/binding states, two renamed views, and two prose negatives. The same values can be security credentials, coupon/reference values, or ordinary written strings depending on the source. Seven formats include digits, mixed alphanumeric strings, uppercase letters, mixed-case letters and common words. Role edits cross the security/nonsecurity purpose boundary while preserving status and binding. The regularizer adds weight 0.2 smooth-L1 on aligned raw code→evidence HH/TT scores across those purpose edits; it never equates distinct status states or purpose predictions.

Both arms completed all 1,000 attempted updates, consuming 14,000 sources and 865,566 tokens each. Training-loop times were 44.56 and 45.25 seconds; these are not inference benchmarks. The final registered step has zero learning rates. All 256 training roots received three or four exposures. Evaluation scored **22,656/22,656 actual source predictions with zero errors**, covering the initial model and both fixed finals. The recount verified 11 input files, 91 saved outputs and 22 archived source files; later source edits do not replace those executed snapshots.

## Actual source results

| Metric | Initial | Data only | Data + invariance |
|---|---:|---:|---:|
| Train current role-flip pairs: both occurrence actions correct |446/512|512/512|511/512|
| Held current role-flip pairs: both occurrence actions correct |55/128|60/128|84/128|
| Held edited candidate: purpose **and** status correct in both contexts |62/128|60/128|79/128|
| Held actionable messages, exact UI values |91/196|99/196|130/196|
| Held no-action messages with false accepts |18/700|21/700|25/700|
| Train prose with any false code boundary |510/512|0/512|0/512|
| Held prose with any false code boundary |128/128|5/128|32/128|
| Prior training: complete both-state status swaps |558/558|558/558|556/558|
| Prior composition: complete both-state status swaps |0/148|0/148|0/148|
| Prior wording: complete both-state status swaps |46/150|27/150|42/150|

No prose source produced an accepted action in any arm. A spurious boundary with an ineligible purpose/status still fails the separate prose boundary gate. Exact actions can also hide incorrect internal labels; the table therefore distinguishes action pairs from edited-candidate purpose/status correctness.

Against data alone, invariance wins **27** held current role-flip pairs and loses **3**. It wins 41 held occurrence-exact messages and loses 12. However, its held prose boundary false positives increase from 5 to 32, and its prior wording swaps remain below the initial model. Training role-flip correctness loses one pair. These are real tradeoffs, not an overall winner.

## Letters-only codes

The following held counts require an actual exact source proposal. Cells show **correct purpose / correct status / both correct**; failures to recover a code remain in the denominator.

| Literal shape | Initial | Data only | Data + invariance | Occurrences |
|---|---:|---:|---:|---:|
| Uppercase letters |164 / 133 / 133|186 / 150 / 150|188 / 170 / 170|192|
| Mixed-case letters |111 / 74 / 74|182 / 129 / 129|186 / 140 / 140|192|
| Common words |76 / 51 / 51|156 / 96 / 96|187 / 148 / 147|204|

Both trained arms achieve complete proposal/purpose/status correctness on the corresponding training occurrences: 924 uppercase, 936 mixed-case and 948 common-word codes. This supports learning the new literal formats and contexts within this curriculum. It does not establish broad language coverage.

## Decision and limits

Both continuations fail the same three prospective gates: held current role flips below 80%, held prose zero-proposal accuracy below 99%, and prior composition both-state binding below 80%. All processing-integrity gates pass. Training fit and reduced consistency loss do not resolve the observed purpose-combination failure.

This is one seed of continued training, with only four authored clause families and one handwriting-negative family per split. The held split changes wording, aliases and values together; it does not isolate any one transfer axis. Related states and renamed views are correlated. Fresh draws can repeat values, although training and held value spaces are partitioned. No new natural email, private mail, provider holdout or sealed benchmark was used, and no CPU inference or deployment claim follows.

[Compact evidence](../../research/otp_specialist/evidence/contextual-otp-training-v1-results.json) binds the [independent raw recount](../../research/otp_specialist/artifacts/contextual-otp-training-v1-independent-recount.json), SHA256 `7c9d0647edca6190ee36bb77dc51a3cddec0f8dea7750c5d8d46cd32c50056a9`. Run completion SHA256: `2a803230de7cc104687625727f6cfe39cb55240ef3c3b09758250aee1d3c99b6`.
