# OTP generalization: local semantics learned, reference binding still fails

The current 2.33M-parameter scratch models are not release candidates. Fresh-value exposure fixed a major value-memorization failure, but broader counterfactual training exposed a separate inability to associate a validity statement with the correct request. CPU optimization remains deferred until GPU quality is satisfactory.

## Measured progress

The earlier four-arm experiment improved unseen-value occurrence-exact actions from **67/128 to 125/128** with fresh values on every exposure. Removing the direct byte-content classification path did not pass its advancement gate. See the [value-generalization results](otp-value-generalization-results-2026-09-19.md).

The next corpus contains 512 training roots, each with two counterfactual states and two consistently renamed views: 2,048 training views. Separate 512-view diagnostics reserve purpose combinations or wording families. These are authored synthetic scenes with shared grammar; they do not establish natural-email generalization. Status labels are balanced at each issuance position, while action decisions are mostly negative.

At 1,000 updates, both ordinary attention and the learned equality-bias variant accepted no codes. Their apparently respectable aggregate scores exactly matched always abstaining. Extending training to 6,400 updates—50 root exposures—resolved total abstention but did not solve generalization.

| V4, source-occurrence metric | Ordinary attention | Equality bias |
|---|---:|---:|
| Training exact decisions | 1,771/2,048 | 1,794/2,048 |
| Composition exact decisions | 381/512 | 391/512 |
| Composition actionable exact decisions | 60/178 | 86/178 |
| Composition false accepts on negative messages | 13/334 | 29/334 |
| Wording exact decisions | 385/512 | 329/512 |
| Wording actionable exact decisions | 21/144 | 33/144 |
| Wording false accepts on negative messages | 4/368 | 72/368 |

Equality fails the prospectively specified advancement gate. More positive predictions came with substantially more false accepts. This is one seed on development diagnostics; paired views are correlated. Each arm saw the same 6,358,724 source tokens and random initialization. Both 6,400-update GPU loops completed, with 6,272 source evaluations and 6,272 gold-span diagnostic evaluations in total, zero errors. The approximately 100-second training loops are not inference benchmarks.

The separate UI metric deduplicates identical literal values. For example, composition actionable UI success is 67/178 versus 98/178. That metric can hide selecting the wrong occurrence of a repeated code, so it cannot substantiate a binding claim.

## What is actually failing

On training messages that state validity locally, gold-span status accuracy reaches **1,001/1,024** and **1,011/1,024**. Yet among 558 pairs that swap which request a validity event refers to, the models get both states completely correct on **zero and two pairs**. Neither gets all four counterfactual/renamed views right on any of the 279 roots. Both also score zero fully correct swap pairs on the composition and wording diagnostics.

These swaps preserve the overall collection of names and validity words. A representation that ignores their relationships cannot solve both states. The shared global mean provides the same document context to both candidates; the distinguishing relationship must reach each candidate's contextual features. The evidence supports a routing failure after learning local status language, rather than a boundary-detection failure or a need to lower the acceptance threshold.

## V5 also fails: change the architecture and language foundation

The [V5 protocol](../../research/otp_specialist/experiments/relational_broadcast_v5.json) added direct, occurrence-balanced communication between equal source lexemes. It retained the same parameter count and random initialization, with a fresh matched ordinary-attention control. Both completed 6,400 updates. Composition occurrence-exact actions improved from 349/512 to 392/512, but wording actions fell from 359/512 to 339/512. The action gate failed.

The more decisive [saved-output recount](../../research/otp_specialist/artifacts/relational-broadcast-v5-swap-recount.json) gives **0/558 training, 0/148 composition and 0/150 wording both-state status-correct target-swap pairs for both models**. Neither model succeeds on any complete four-view swap root. The broadcast model improves inline status recognition while continuing to ignore the changed request binding. Names-only invariance therefore supplies no evidence that this route solves the problem.

Further pooling and equality variants are stopped. The next implemented architecture uses a clean, broadly pretrained Ettin17M encoder, exact source-byte copying, and joint source-grid evidence/link extraction. A code's status is derived from the predicted evidence it links to; there is no retained pooled status classifier or correction path. All encoder weights train jointly with the extraction heads, and token-pair links are supervised before proposal decoding. This differs materially from the older frozen-encoder graph-correction experiment.

The [concrete design](otp-source-graph-design-2026-09-19.md) ties that choice to joint extraction and recent document parsing research. The [semantic pretraining review](otp-semantic-pretraining-research-2026-09-19.md) explains the broad-language initialization and proposed diverse corpus. The first architecture capacity test still uses the old synthetic diagnostic to establish whether binding can be learned at all; it cannot establish natural-email generalization. Broader corpus collection, matched baselines, untouched evaluation and later CPU work remain separate requirements.

That first joint-graph run is now complete: **558/558 training swaps,0/148 held-composition,46/150 held-wording**. Its17.19M parameters learn training bindings, but transfer still fails. Composition purpose and evidence meaning are correct; excessive predicted links make competing evidence conflict. [Results and diagnostic intervention](otp-joint-graph-results-2026-09-19.md). The current research priority is broader relational pretraining and transfer, not CPU optimization.

## Evidence

- [V3 completion](../../research/otp_specialist/runs/relational-surface-v3-generalization/completion.json), [V4 completion](../../research/otp_specialist/runs/relational-surface-v4-duration/completion.json).
- [Independent V4 action recount](../../research/otp_specialist/artifacts/relational-surface-v4-independent-action-report.json), [binding diagnosis](../../research/otp_specialist/artifacts/relational-surface-v4-binding-diagnosis.json).
- [Frozen corpus manifest](../../research/otp_specialist/artifacts/relational-surface-v3-data/manifest.json). Failed Bedrock language-bank candidates remain excluded from training.

Promotion requires positive-message accuracy and false-accept control on unseen-source evaluations, repeated seeds, and complete counterfactual correctness. A release claim additionally needs independent provider and language coverage plus measured on-device performance. No product integration or state-of-the-art claim follows from these experiments.
