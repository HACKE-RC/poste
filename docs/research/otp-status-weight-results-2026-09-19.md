# Fixed-data status weighting: V9 results

**Increasing status CE from 0.25 to 1.0 improves training fit but fails the prospective advancement gates.** Natural development falls from 96/120 to 95/120 exact actions, and mechanism development falls from 36/80 to 34/80. V2 and controlled development are unchanged. No model advances. The [compact evidence](../../research/otp_specialist/evidence/status-weight-v9-results.json) binds the protocol, checkpoints, runtime sources, independent audits and gradient analysis.

The [registered comparison](../../research/otp_specialist/experiments/status_weight_v9.json) holds V7's common4,000 and expanded152 auxiliary messages fixed, including the same old79 and reviewed new73. Both cells restart from the original Ettin V2 checkpoint, train the last two encoder blocks and original semantic head, and retain purpose KL and byte-boundary CE with coefficient 1. The purpose anchor, temperature 2, source-only inference and original pooling stay fixed. V8 contributes no data.

Each cell completes 1,000 updates with 12 common and four auxiliary documents per batch, head learning rate 0.001 and encoder learning rate 0.00001. The candidate adds 0.75 times the raw document-mean status CE to the unchanged legacy task loss, then adds the same retention terms. It reuses the existing logits and dropout draws. No additional loss, negative label, threshold or checkpoint search is introduced.

Both four-update execution canaries pass, completing **8 updates in 0.990 training-loop seconds**. Both full cells finish before new development evaluation, completing **2,000 updates in 112.21 training-loop seconds**, below the shared 600-second cap. These are training-budget measurements, not CPU inference latency. Every cell has 18 changed tensors containing 1,132,299 trainable parameters and 49 tensors exactly frozen. The control reproduces the corresponding V7 canary and full checkpoint in all 67 tensors and all four/1,000 losses, source IDs and schedules. The new control also reproduces all 1,624 historical product predictions exactly after removing measurement fields.

Results use the unchanged 0.5 action threshold, 512-token windows and 64-token overlap. An action is correct only when its entire distinct source-value set matches; copying one valid value while missing another is wrong. Natural development is a reused authored fixture, not sampled inbox mail.

| Dataset | Status weight 0.25 | Status weight 1.0 | Candidate-only correct | Control-only correct |
| --- | ---: | ---: | ---: | ---: |
| Natural /120 | 96 | 95 | 1 | 2 |
| V2 /1,024 | 1,007 | 1,007 | 0 | 0 |
| Controlled /400 | 227 | 227 | 0 | 0 |
| Mechanism /80 | 36 | 34 | 0 | 2 |

Natural correct positive actions fall **57→56/72**. Wrong nonempty actions remain **18**, with one removed and one introduced; no-code false positives remain **9/48**. Proposal recall remains 1.0 on natural, V2 and controlled development and 67/68 on mechanism for both cells. This value-recall measure does not imply unchanged proposal intervals: complete intervals differ on two natural and five controlled messages.

Exactly four prospective gates fail:

| Gate | Required | Weight 1.0 |
| --- | ---: | ---: |
| Natural exact actions | ≥102/120 | 95 |
| Natural positive actions | ≥60/72 | 56 |
| Natural wrong nonempty actions | ≤15 | 18 |
| Net natural wins over matched control | ≥4 | −1 |

Every remaining registered gate passes: no-code false positives and both risk comparisons, all other dataset action floors, both cells' proposal floors against the frozen strong teacher, and processing/source/training integrity. Only weight 1.0 was eligible; it is not selected. Two cells do not identify a factorial interaction.

Training-only gold-span evaluation shows that the intervention changes optimization and fit:

| Oracle training measure | Weight 0.25 | Weight 1.0 |
| --- | ---: | ---: |
| Common purpose and status labels correct /5,544 | 5,544 each | 5,544 each |
| Auxiliary purpose labels correct /212 | 212 | 212 |
| Auxiliary status labels correct /212 | 209 | 211 |
| Auxiliary documents with all annotated eligibility decisions correct /152 | 151 | 152 |
| Auxiliary mean document status CE | 0.08961 | 0.02125 |
| Auxiliary mean document purpose CE | 0.00541 | 0.00957 |

These **8,304 oracle-fit messages** are separate from the **3,248 product predictions**. They use annotated gold candidates, omit unknown auxiliary negatives and proposal failures, and include 28 trivially correct empty common rows per cell. Improved fit is not extraction accuracy or transfer.

The [saved gradient and residual analysis](../../research/otp_specialist/artifacts/status-weight-v9-analysis.json) samples steps 1, 100, 500 and 1,000 without another forward pass. Status pressure is not consistently small at weight 0.25: weighted status-to-purpose gradient L2 ratios in the two shared encoder blocks are about **3.8–4.5 at step 100** and **6.0–7.0 at step 500**, despite being about 0.004 at initialization. Several later shared-block cosines are negative, but this does not prove causal interference. The first-step private status-head parameter-delta ratio is **1.00019**, not four; changing a coefficient need not scale Adam updates proportionally.

The targeted binding errors remain. All **13 fixed natural noncurrent false-accept occurrences** persist; predicted currentness rises on 12 and product score rises on nine. Both models fail all **16 adjacent old/current mechanism messages**, regardless of which occurrence comes first: 14 retain the current value while also accepting the old one; two reject both. Both retain **8/8 adjacent two-current actions**. These fixed diagnostic slices support the absence of a binding improvement; they are not new selection gates.

Independent audit checks all eight product passes with **zero failed or missing messages**, 10,100 source entries, 498 family/tag slices, 3,770 windows and 5,050 candidate observations and merged winners. The saved joint scores reproduce exactly in this audit under its predefined absolute tolerance of 2e−7; decisions use the original scores. Merge checks select one complete observation and never combine marginal maxima from different windows. The audit separately checks all 8,304 oracle messages and 11,512 annotated candidate observations. Source entries and overlapping windows are not independent examples.

Canary tensor audit: `2e0aea8459cc863e54a3a3134d20fcb632012ebc01d0898e6a4e0d7b91b072c9`. Full tensor audit: `d9ce253511d4d7143cc3ff57465aef15068dd0dbc95cfdc34b37cd294f1d28d7`. Independent raw recount: `57aa5168fc820dc059552f77a1f63912064a0b2978e2de8633abd491037706c9`. Gradient/fit/residual analysis: `90c026a727a81f052e2d98c15051d42240bc7cadfc62439d0b5bd23ee91fa32d`. Model, source, tokenizer and artifact hashes remain unchanged. The audits load saved products; they make no model calls. Original boundary logits and CE logits were not saved, so the raw recount cannot independently replay boundary decoding or recover exact CE from rounded probabilities.

The favored next direction is a separately registered **full-context data intervention using the existing controlled-evidence4,000**, rather than another weight or readout sweep. The [prior feasibility check](../../research/otp_specialist/evidence/encoder-long-context-training-feasibility-v1.json) finds all messages fit 1,024 tokens, with maximum 604 and 1,884 exceeding 512; their sidecars mark candidate annotations complete. This data previously trained frozen replacement heads, so it is neither novel nor independent data. Joint-encoder continuation on its complete sources remains **unrun**. V9 provides no fresh-holdout, SOTA, calibration, CPU, compression or adoption result.
