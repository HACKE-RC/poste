# Fresh training values improve controlled transfer; byte bypass does not advance

Resampling opaque values on every training exposure improved the original readout's fresh-value exact actions from **67/128 to125/128**, with59 paired wins and1 loss. The declared data gate passes. Removing direct byte features from semantic classification does **not** pass its architecture gate: its126/128 fresh-value actions come with worse exploratory development performance,17/64 versus24/64. Retain the original readout for the next research experiment; neither result establishes natural-email quality or SOTA.

## Matched four-cell experiment

All cells started from the same saved random initialization and frozen v1 tokenizer. Each trained all encoder weights for400 updates,16 views per update, using the same64 semantic programs and order. The objective was output-only boundary, purpose and status CE, each weighted1; no relation or consistency loss was active. Each model contains2,330,577 parameters, including16,513 unused auxiliary parameters;2,314,064 participate in the inference path.

The architecture change substitutes aligned encoder features for restored raw-byte features in the same left/right/mean/global classifier. The byte extractor remains intact; the encoder still sees code tokens. The data change redraws opaque values while preserving character format, repeated-value correspondence, names, wording and labels. Both fresh cells share exactly the same materialized realizations. Fixed/fresh exposure totals differ:406,500 versus427,592 tokens, despite identical1,729,500 source bytes. This matches updates and semantic exposure, not FLOPs. Total recorded training time was19.87 seconds for1,600 updates; it is not an isolated hardware benchmark.

| Readout / value exposure | Original /128 | Fresh values /128 | Exploratory development /64 |
|---|---:|---:|---:|
| Original / fixed | 128 | 67 | 15 |
| Original / fresh | 120 | 125 | 24 |
| Encoder-only / fixed | 128 | 57 | 18 |
| Encoder-only / fresh | 118 | 126 | 17 |

All four final checkpoints existed before evaluation. Every cell scored the same nine128-view interventions and64 development views: **4,864/4,864 source predictions and4,864/4,864 separate oracle diagnostics**, zero errors. These are reused diagnostic programs and correlated original/renamed views, not untouched release tests. Decisions used the unchanged0.5 threshold; no threshold search occurred.

## What passes, and what remains broken

For the original readout, fresh-value gold-purpose correctness rose204→256/256 and gold-status160→253/256. All256 proposals were recovered in both cells. False accepts fell31→3 and missed accepts41→0. Fresh sampling therefore changes semantic transfer beyond merely recovering boundaries.

The data gate required at least16 additional fresh-value actions, at least120 original actions and zero errors. Original/fresh meets these exactly at the original-retention floor. Encoder-only/fresh fails retention at118/128. Its architecture comparison gains1 fresh-value action and loses2 original actions, but loses7 development actions against an allowed loss of2: **architecture rejected**.

There are substantial scope regressions even in the passing data cell: issuance-wording actions fall102→78/128; unseen-name actions125→100/128; event-wording105→95/128. The one-seed result supports fresh-value exposure on these controlled interventions, not broad robustness. Fixed tokenization, finite clause families, changing segmentation and inspected diagnostics limit causal generalization.

Preserve the byte-bypass implementation as a rejected branch. Whole-lexeme equality remains a separate unrun alternative; broader counterfactual source diversity is the next test. [Compact evidence](../../research/otp_specialist/evidence/relational-transfer-v2-results.json) binds131 artifacts, all four checkpoints, source snapshots, paired comparisons and independently recomputed gates. The preceding diagnosis remains in the [v1 report](otp-scratch-transfer-results-2026-09-19.md).
