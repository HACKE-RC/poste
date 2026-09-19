# Improve training-data yield without weakening source supervision

The next useful collector change is to **annotate every occurrence of a repeated value**, rather than reject otherwise intact messages. The existing exact-once rule disproportionately removes reference identifiers. That produces a measurable coverage hole before any model learns from the data. Separately, CE-only training should use independently supported labels without requiring an unrelated rationale objective to pass.

This read-only diagnostic examined the existing 128-plan V6 collection, its saved writer outputs and the three source-review partitions. It made no model calls and inspected no benchmark examples. The [evidence artifact](../../research/otp_specialist/evidence/bedrock-render-expansion-v6-yield.json) records exact input hashes, per-mode denominators and all 28 affected IDs without message text or values.

All 128 writer calls completed normally; 100 sources reached the judge and all 100 judge calls completed. The 44 rejected scenes comprise 28 writer value-contract failures, 11 plan/judge disagreements, four nonunique or non-source-exact evidence sets, and one judge occurrence failure. **Every one of the 28 writer failures is repetition-only:** each planned literal is present unchanged at least once, and at least one occurs more than once. None is a missing or modified literal. This does not establish those messages' semantic correctness; they were rejected before judging.

| Generator mode | Planned | Repetition rejection | Model agreement | Source-supported labels | Joint labels/rationales |
| --- | ---: | ---: | ---: | ---: | ---: |
| Single usable | 11 | 2 | 6 | 6 | 6 |
| Single revoked | 11 | 0 | 10 | 10 | 7 |
| Illustrative | 11 | 0 | 9 | 9 | 7 |
| Uncertain validity | 11 | 2 | 7 | 7 | 4 |
| Coupon only | 11 | 0 | 11 | 11 | 11 |
| Reference only | 11 | 9 | 2 | 2 | 2 |
| Two usable | 11 | 4 | 6 | 6 | 6 |
| Usable and revoked | 11 | 1 | 7 | 7 | 5 |
| Usable and distractor | 10 | 3 | 6 | 6 | 6 |
| Unrelated revocation | 10 | 3 | 5 | 5 | 4 |
| No opaque values | 10 | 0 | 10 | 10 | 10 |
| Unknown purpose | 10 | 4 | 5 | 4 | 2 |
| **Total** | **128** | **28** | **84** | **83** | **70** |

The nominally balanced reference/coupon plans become two versus eleven admitted rows. This is especially relevant after reference identifiers caused purpose errors in the encoder-adaptation study. Mode is a generator program, not an independently authored natural-email family; counting more surface variants does not change that distinction.

Independent review supports 83 rows' labels, of which 73 contain candidates. Seventy pass both label and rationale review, of which 60 contain candidates. The 13 label-only failures generally omit the purpose-bearing antecedent or heading from an otherwise source-exact rationale. Root has separately approved CE-only label admission; its new manifest must preserve the rejected-rationale flags and the original 70-row joint materialization. This is a change in which supported target a training objective needs, not repaired annotations or a relaxed semantic test. The ten empty rows remain incompletely annotated and cannot teach negative boundaries.

The smallest proposed collector experiment uses **exactly the 28 existing repetition-rejected sources**, including all nine reference-only cases. Preserve their prose, values and normalizer; use no writer calls, no automatic repairs and no replenishment. A prospective limit of 28 blind judge calls is sufficient. Give the judge the full normalized source plus an unlabelled occurrence inventory: random occurrence IDs bound to exact Unicode intervals, and IDs for source clauses or subject lines. Hide intended plan labels and prior decisions. Have it return purpose and status per occurrence, separately identifying purpose evidence, status evidence and any necessary reference-bridge intervals. The program copies the identified source slices; Unicode transcription and quote uniqueness cease to be language-model tasks.

Repeated strings must not automatically inherit one label. The same literal can refer to different requests, illustrative material or historical use. Each occurrence must be resolved against the complete source, with ambiguity rejected. The inventory covers the known planned literals; it does not prove absence of additional unplanned candidates. Keep completeness false unless a separate exhaustive review establishes it. Review all resulting labels and rationale sets independently and retain separate admission decisions.

A proposed engineering viability gate is at least 21/28 source-reviewed label admissions, including seven of the nine reference-only cases, with all accepted IDs and source slices valid. This is an unexecuted collection-yield threshold, not accuracy certification or authorization to collect. If the sources are mostly contradictory rather than merely repeated, the attempt should fail. If reference coverage recovers but later matched training does not improve reference rejection without losing security positives, the learning hypothesis fails even though the collector is more efficient.

For a later large campaign, retain the unpaired design. Let a writer produce natural messages with opaque placeholders allowed to recur, then deterministically fill them and preserve an occurrence map through actual normalization. Require compatible value-format descriptions and independently vary purpose, status, domain, presentation, value format, candidate count and source order. Use observed **admitted** coverage as well as planned coverage when declaring the next bounded batch; do not replenish a running batch until quotas happen to pass. Source IDs and a single blind judge call per full message avoid one judge call per occurrence. A larger call cap and independent review capacity must be declared before collection.

This should also reduce pressure to write explicit ontology-like purpose/status fields. Currentness may be established by a concrete requested action, while a receipt or reference need not explain that it is “not authentication.” Still, weaker natural cues must be source-supported, not assumed from the plan. Do not replace semantic review with a lexical rule or count thousands of value refills as thousands of new language contexts. Document-mean training can overweight a frequently repeated candidate; record occurrence exposure and match it in any data ablation. A later comparison needs fixed initialization, objective and source-group exposure, plus per-purpose/currentness error accounting, before any larger model claim.

The [failed entity-binding pilots](otp-entity-binding-v5-pilot-audit-2026-09-19.md) should not be rerun unchanged. They required four independently valid counterfactual views, and immutable prose sometimes contradicted the edited relation. The present proposal changes annotation representation and admits unmodified sources; it does not assume string substitution proves a semantic intervention. A future paired-learning objective remains a separate hypothesis.

There is no claim of a new general data-generation algorithm here. Plan-to-language generation belongs to synthetic instruction/data generation; blind labeling is weak supervision; placeholder refilling is augmentation; source IDs implement copying by reference; semantic edits belong to counterfactual augmentation. The specific testable claim is narrower: **an exact-once admission rule removes a task-important negative class, and occurrence-aware annotation can recover that coverage without weakening evidence validity.** Correlated writer/judge errors, missed extra identifiers, ambiguous repeated references, annotation-like prose and shifted occurrence weights remain the main failure modes.
