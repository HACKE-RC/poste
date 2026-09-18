# Next architecture after the first trained OTP experiments

This proposal is based on the current development failures. It is not an implemented or validated replacement. The [CPU parallelism report](otp-inference-parallelism-2026-09-19.md) records measured scheduling results; [initial design](otp-specialist-design-2026-09-19.md) explains the source-exact byte/subword model and wider literature.

## What the experiments changed

On 120 separately authored natural-development messages, scratch V1 gets 71 actions correct, scratch V2 gets 80, and a pretrained Ettin encoder with the same byte/task heads gets 89. The original GLiNER production logic gets 78, and a locally adapted GLiNER gets 80. These are development results with different training exposure, not a statistical ranking or a claim of architecture superiority. None is ready for automatic adoption.

The decisive observation is that V2 finds 89/91 valid source values. Of 40 incorrect actions, 38 already have the exact necessary candidates. Its 24 false-positive values include 8 old codes, 3 examples, 8 codes whose validity is explicitly uncertain, 4 wrong-purpose values and 1 partial boundary. Fourteen of the 19 incorrectly accepted temporal values score at least .99. Raising the threshold cannot manufacture missing semantic understanding.

Long-message evaluation exposes an information boundary: a code can be in the first window while the statement revoking it occurs roughly 5,700 characters later. Encoding each window independently and then taking the largest local score cannot resolve that relation. Global classification must see evidence from all windows before choosing the action.

## Keep source-exact extraction; change where the decision happens

The next candidate should separate parallel local encoding from one small message-level decision stage:

```mermaid
flowchart LR
    A[Normalized complete message] --> W[Overlapping source windows]
    W --> E[Shared local encoders in parallel]
    E --> B[Exact byte boundary proposals]
    E --> M[Small evidence summaries per window]
    B --> C[Deduplicated candidate representations]
    C --> G[Small global candidate and evidence encoder]
    M --> G
    G --> P[Purpose and textual-validity decisions]
    P --> R[No result, one exact copy, or complete picker]
```

Local boundary detection retains the full byte path. A proposal's start/end/source text never comes from generated output. The current boundary architecture is already useful; improving mixed-case four-to-ten-character coverage is cheaper and better supported than replacing it with a larger visual or generative model.

Each window produces a few learned evidence summaries from its contextual token states. These summaries should preserve intent, validity and referent information, with window/source positions. Candidate representations contain source-aligned endpoint and mean features, byte-shape information and location. Exact source values are kept in a separate immutable mapping used only for final copying and deduplication.

A proposed first global module is two bidirectional layers of width 128 with four heads and FFN 512, consuming candidate tokens, subject context and four summaries per window. The dimensions are an experiment setting, not a promised optimum. For a message with four windows and four candidates, this module processes roughly twenty tokens plus subject metadata. It adds a small dependent stage after local work, whose completion was already required to determine whether a picker was necessary.

This also replaces an uncertain merge heuristic: complete windows currently can disagree on purpose/status, and maximum eligible score is only a heuristic. With global classification, overlapping intervals are reconciled as source proposals before their final purpose/status is assigned. Candidate completeness is checked independently; an edge fragment is never stitched or promoted just because another window has a high score.

The global module needs explicit referent training. A sentence about an old code must suppress that code without suppressing a newly issued replacement elsewhere in the same message. Useful counterfactuals swap code values, paragraph order and pronouns while preserving or deliberately changing the intended relation. Uniform average pooling alone can bury a short revocation sentence inside a large footer, so compare learned summaries against paragraph summaries and a higher-capacity full-context teacher.

## Training methodology

1. **Establish semantic breadth before increasing synthetic volume.** The current 80,000 training views come from 20,000 scenes and 68 training phrase families. They are not 80,000 independent examples of language. The generator's eight value formats and one family for temporal uncertainty leave obvious coverage gaps. Expand source-authored phrase families, code lengths/case patterns, negation, reported/example codes, replacement relationships, and explicit uncertainty. Preserve family-level splits and paired intervention lineage.
2. **Train on complete-message labels.** Build long training scenes where validity evidence moves before or after the code and across windows. The local task learns exact boundaries; the global task learns purpose, textual status and final eligibility from every window. Do not attach a definite global label to a cropped window whose visible text cannot support it.
3. **Keep strict counterfactual controls.** The same value should occur as authentication, coupon, reference, example and obsolete credentials across controlled scenes. Shape, position, sender-like wording and formatting must not determine eligibility. Repeated values are occurrence-annotated, then deduplicated for the product action. Hidden/quoted/link-only values follow the production normalizer's visible-source policy.
4. **Use the pretrained encoder as a quality control and possible initializer.** The Ettin result suggests semantic initialization helps on this development set. Preserve its tokenizer and attention when comparing it. Train fresh task/global heads first, then use a lower learning rate for the backbone. Compare this against a scratch model using matched training exposure and the same selection criteria.
5. **Distill more than final purpose probabilities if the simple arm fails.** The current controlled KD arm uses only gold-agreeing purpose distributions at source-aligned gold spans. A confident teacher on repetitive synthetic training text can provide little more information than the hard labels. A later arm can transfer aligned contextual representations or relational structure over more varied source text. MiniLM and MiniLMv2 motivate relation distillation, but their reported results do not establish that it works for this OTP corpus. Different tokenizers require explicit alignment through common source positions, rather than comparing token indices. [MiniLM](https://arxiv.org/abs/2002.10957), [MiniLMv2](https://arxiv.org/abs/2012.15828).
6. **Balance the difficult semantic cases and evaluate them separately.** The current status head never predicts unresolved on the natural development set. Diverse unresolved cases, examples and old-only messages must appear throughout training. Merely increasing their loss weights after the model memorizes one phrasing is unlikely to solve unseen phrasing. Select with natural-development action metrics and temporal/picker slices, while keeping a final challenge untouched.

The initial objective remains supervised exact boundaries plus purpose/status classification; a direct eligibility objective and global relation supervision are explicit new ablations. Distillation targets that conflict with grounded labels are masked and audited. Do not use reinforcement learning as a substitute for missing examples or unambiguous labels in this stage.

If the pretrained model wins quality but its embedding table dominates storage, a separate factorized-embedding experiment can retain its vocabulary while reducing storage. ALBERT demonstrates embedding factorization as an architectural technique; it does not guarantee that post-hoc compression preserves Ettin's OTP behavior. Compare low-rank initialization plus fine-tuning against vocabulary-preserving quantization before abandoning useful pretrained semantics. Weight sharing reduces stored parameters but does not remove sequential layer evaluations. [ALBERT](https://arxiv.org/abs/1909.11942).

## Evaluation and adoption

Keep the original 80-message challenge locked until a candidate, exported precision, decoder, window/global policy and threshold are frozen. Natural development is available for diagnosis; it is not a substitute for final evidence. Report wrong single-copy actions, incomplete pickers, no-code false positives, exact code recall, and failures that remain in the denominator. Correlated synthetic calibration cannot certify rare real-mail error rates.

Run the proposed global module against the existing local-only model on adjacent-evidence versus distant-evidence pairs with the same values and wording. If it helps only when phrases match the generator, the result is a data/generalization warning. An ablation that removes global evidence should specifically hurt distant relations; otherwise the supposedly global module may be exploiting a shortcut.

Measure the complete CPU path. Use bounded parallel local windows, then one small global stage. Preserve the four-core comparison budget, report request latency separately from throughput, and retain all source/parity checks. No complete-message action can be published before all relevant windows and the global decision finish. A fast but semantically unsupported copy is a failed extraction.
