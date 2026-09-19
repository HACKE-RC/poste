# Literal invariance after encoder adaptation

The saved V5 predictions expose a task-specific opportunity: changing only six ASCII digits in the same ticket message changes whether the extractor accepts the ticket as a security code. This sensitivity already existed before encoder adaptation; adaptation reverses which of the two values is accepted. It is a semantic-score defect, with exact and unchanged candidate intervals, not evidence of Unicode corruption. The [V5 diagnostic](../../research/otp_specialist/artifacts/encoder-adaptation-v5-diagnostic/REPORT.md) binds the exact examples and calculations.

The immediate experiment remains [purpose and boundary retention](../../research/otp_specialist/experiments/encoder_retention_v6.json). Dynamic value substitution is a separate, unrun hypothesis. Keeping it separate allows the next result to identify what changed the model.

## What the constrained task permits

For a genuinely opaque issued value, the context determines its purpose and validity. Consistently renaming every occurrence of that value should preserve those labels while changing the exact returned string. This is invariance of semantic decisions and equivariance of source copying. Repeated occurrences must share the same replacement; different values must remain distinct. Mapping every value to one identical mask would destroy these identity relations.

A first training test could draw fresh replacements on each exposure, initially preserving length, case and character-family structure. It would keep surrounding prose, purpose/status labels, source occurrence identities and the number of training updates fixed. This targets literal memorization while avoiding an immediate format-distribution change. Static V2 training already includes a value-substitution view, so the comparison must be fresh replacements versus that existing static exposure, not augmentation versus none.

The transformation needs a source contract. It must update all mapped occurrences, character and byte offsets, exact copied values, and any aligned evidence locations. It must reject collisions, overlapping edits, unsupported partial aliases and prose whose meaning depends on the value's characters. For example, replacing a value described as ending in particular digits may change the label even when its general shape is preserved. Incomplete candidate annotations do not license treating an unmapped occurrence as irrelevant. Start with generator-owned opaque slots or independently audited sources, preserving their completeness flags.

These rules do not depend on English vocabulary at inference. They do require language-appropriate training/evaluation of the surrounding semantics; Unicode copying alone is not multilingual understanding.

## Prior art and the remaining contribution

Entity-name sensitivity is well established in document relation extraction. Meng et al. introduce renamed-document benchmarks and train with supervised original/renamed examples plus representation and prediction consistency. Their entity mapping preserves types and coreference. This is directly relevant prior art for our renaming and consistency ideas, not a new invention attributable to this project. [Paper](https://aclanthology.org/2024.findings-acl.969.pdf).

Earlier relation-extraction work uses entity-masked contrastive pretraining to reduce name shortcuts while retaining contextual and type information. [Peng et al.](https://aclanthology.org/2020.emnlp-main.298/). More recent work applies a variational bottleneck to entity embeddings, compressing entity-specific information before relation classification. That is related to the proposed semantic compression, but does not demonstrate an OTP size or latency improvement. [Mensah et al.](https://aclanthology.org/2025.acl-short.53.pdf).

Our narrower opportunity is to exploit *opaque-value* semantics while retaining an exact external source map, parallel candidate scoring, occurrence identity, and measured CPU constraints. A credible contribution would demonstrate better held-context decisions under both fresh renaming and unchanged natural messages, then preserve that gain in a smaller exported model. Lower score variance by itself is insufficient: all renamed variants could become consistently wrong. Report joint correctness, false actions, missed positive actions, proposal recall, copying fidelity and compute alongside invariance.

No renaming learner, new bottleneck or compression result is established by this note. No final holdout was opened.
