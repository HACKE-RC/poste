# V5 entity-binding pilot: admission failed

The v5 pilot finished all 16 contexts and all 68 calls: 16 writer calls and 52 blind-judge calls. Every response ended normally; none truncated or failed transport. Usage was 39,424 input and 27,342 output tokens, totaling 66,766. These are observed API token counts, not a dollar-cost estimate. The [compact audit](../../research/otp_specialist/evidence/entity-binding-v5-pilot-audit.json) binds every artifact and records all 16 outcomes without message text.

Five quartets passed model filtering: `004`, `006`, `007`, `011`, and `014`. This already fails the original admission gate: fewer than eight quartets, fewer than four status swaps, no purpose swaps, and no example-status coverage. No training, feature caching or expansion follows. Independent source review finds only `004`, `007`, and `011` semantically defensible among those five. This is a review recommendation, not a root admission manifest or proof of exhaustive candidate annotation.

Two model-accepted quartets require quarantine. In `006`, immutable first-versus-second validity wording contradicts the base view's named validity clauses; the same wording agrees only after the edit. All four judge responses missed the contradiction. In `014`, the edited named request and the immediately preceding value compete as the referent of a local value anaphor. That is the same ambiguity seen in rejected `000`; agreement with intended labels does not resolve it.

Other failures came from both construction and judging:

- `003`, `008`, and `009` repeated value slots and were rejected before judging.
- `010` omitted the required validity facts entirely. It also elicited incorrect authentication-purpose labels for explicit transfer authorization.
- `015` attached the action directly to the literal value and immutable issuance alias. Swapping a bullet-prefix argument did not actually change those purposes. The judge's unchanged purpose labels were not a clear error.
- `001` mixed awkward reference wording with Unicode value normalization, duplicate candidates and unsupported labels. `002` had an incorrect old-status judgment and a changed hyphen in an evidence quote. `005` mislabeled explicit password replacement as authentication. `013` mislabeled explicit transfer authorization and also contained an avoidable present-usability assertion outside the editable validity clauses.
- `012` retained exact source Unicode through production preprocessing, but the judge composed decomposed accents in every output. Its labels otherwise matched. Rejecting the changed source values was correct.

The renderer reproduced all 52 actual judge inputs exactly from the saved writer responses, frozen plans and pinned normalizer. Every bound artifact and collector source digest remained unchanged. No candidate-index permutation or normalization corruption explains these failures. The important distinction is that correct string substitution does not prove the edited message has the intended meaning.

Two possible repairs are proposals only. First, a blind semantic judge could receive an **unlabelled source inventory** of candidate occurrence IDs and source-interval IDs, then return purpose/status labels and evidence IDs. The program would copy original source slices, so Unicode reproduction would not be a language-model task. Expected labels, latent bindings and sibling views must remain hidden. This would be conditional classification supervision, not an extraction benchmark; extra unannotated proposals would not become invented negatives, and inventory completeness would still require review.

Second, writer output could use separately typed assignment and decision clauses, with direct named-value relations or possessives. Composition would prohibit independent status claims in immutable prose and conflicting literal references inside a decision clause. It would still require semantic review of every filled view. Neither proposal has been implemented or evaluated, and no further collection is authorized here.

V5 removed the observed truncation and preprocessing failures but did not produce an admissible training cohort. Because prompts, seed, budget and preprocessing changed together, the difference from v4 does not identify the effect of any one change. These are preserved negative collection results, not evidence of extractor improvement.
