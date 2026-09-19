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

## Next controlled architecture test

The [V5 protocol](../../research/otp_specialist/experiments/relational_broadcast_v5.json) tests a direct communication path between occurrences of the same source lexeme, alongside the existing semantic attention. It first averages BPE pieces within a word occurrence, then averages other occurrences of that word. Excluding the current occurrence avoids mistaking its own BPE pieces for corroborating context. The route is inserted at two encoder blocks and adds no trainable parameters. Both arms retain exact source-byte copying and train all shared weights from the same random initialization.

This is an application of existing relational inductive biases, not an established originality claim. [Graph networks](https://arxiv.org/abs/1806.01261) motivate structured message passing; [abstract-symbol transformer research](https://arxiv.org/html/2310.09753v2) studies identity-sensitive parameterizations; [Entities as Experts](https://aclanthology.org/2020.emnlp-main.400/) combines contextual processing with entity memory and entity supervision. Our proposed route uses only within-message lexeme equality, with no external entity table or supplied semantic graph. None of these papers establishes that the proposed OTP variant will work.

The closer antecedent is [Entity-GCN](https://aclanthology.org/N19-1240.pdf), which sends contextual information along exact-match mention edges. Its Table 3 reports lower WikiHop validation accuracy when those edges are removed. It uses supplied candidate entities and a learned graph network; our all-lexeme, occurrence-balanced fixed transport is a different implementation of that established idea. If the new branch helps, a matched retraining with peer memberships rewired while preserving group sizes can test whether identity correspondence caused the gain. Renaming group IDs alone would leave the graph unchanged.

The extra group reductions require linear sequence-by-width arithmetic and can run for all words in parallel. Existing attention still has its original cost. Common words and repeated code values may transmit irrelevant or conflicting context; the experiment must measure that risk. CPU latency, quantization, export, long-context behavior, and multilingual accuracy remain unverified.

Unicode letter/number/mark runs support the present English sources and Unicode literals, but do not supply word segmentation for unspaced CJK or Thai, multiword aliases, case variation, or equivalent Unicode spellings. The source-offset interface must allow later segmentation and alias-resolution changes while preserving copied bytes.

## Evidence

- [V3 completion](../../research/otp_specialist/runs/relational-surface-v3-generalization/completion.json), [V4 completion](../../research/otp_specialist/runs/relational-surface-v4-duration/completion.json).
- [Independent V4 action recount](../../research/otp_specialist/artifacts/relational-surface-v4-independent-action-report.json), [binding diagnosis](../../research/otp_specialist/artifacts/relational-surface-v4-binding-diagnosis.json).
- [Frozen corpus manifest](../../research/otp_specialist/artifacts/relational-surface-v3-data/manifest.json). Failed Bedrock language-bank candidates remain excluded from training.

Promotion requires positive-message accuracy and false-accept control on unseen-source evaluations, repeated seeds, and complete counterfactual correctness. A release claim additionally needs independent provider and language coverage plus measured on-device performance. No product integration or state-of-the-art claim follows from these experiments.
