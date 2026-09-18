# Active objective and hypothesis ledger

The objective remains a new OTP extractor that improves the strongest tested accuracy frontier while being practical on a laptop CPU. A smaller model, a high score on our generator, or a faster export is not completion. The user explicitly requested continued hypothesis testing and combinations until a convincing winner emerges. Production adoption still requires source fidelity, complete multiple-code behavior, and evidence of reliable decisions.

## Current evidence

| Hypothesis | Test | Status |
| --- | --- | --- |
| Narrow scratch training suffices | 3.42M model, 80k generated views, natural and external data | Rejected as a release strategy: severe transfer failures despite generated-dev saturation |
| More student capacity fixes semantics | 4.80M versus 3.42M, same V2 data/seed | No gain on natural development; one-seed result |
| Purpose-only teacher KL transfers generalization | Gold-agreeing Ettin purpose distributions, 7,500 updates | No exact-action gain on natural development; teacher targets were active |
| Pretrained semantics help | Ettin backbone with task heads | Better natural-dev point estimate, but uncertainty remains and external false positives are high |
| Selective dynamic INT8 preserves Ettin | Original, reduced-range signed, unsigned recipes | All rejected for substantial action regressions |
| Scratch CPU export is materially cheaper | Complete persistent-worker comparison, 3 fresh rounds, all 120 dev messages | Supported for measured runtime; insufficient accuracy remains a separate failure |
| Compress only the embedding lookup, retain FP32 arithmetic | Per-row INT8 table, Gather before dequantization | 56.9% graph storage reduction and unchanged accepted sets on 1,144 dev messages; one separate smoke decision changed, so new calibration remains necessary |
| Per-candidate global evidence resolves distant status | Four matched frozen-feature arms: local, uniform, global, global+rationales | Rejected in this setup: all four abstain on natural development; controlled positive-action coverage is 0–5/127 despite complete candidate recall |
| Decision-preserving pretraining improves tiny semantic memory | Alpha-renaming invariance, irrelevant-text invariance, status-changing counterfactuals, evidence supervision | Four-view corpus built; explicit response-preserving loss remains untested. Rationale-only frozen-head arm failed |
| Rank96 embedding factors can recover the source encoder | Fifty updates of frozen-teacher feature/boundary matching | Teacher-action agreement improved from 157/400 to 264/400; task quality remains unusable. No 500-step expansion or deployment |
| Stronger reference models can solve the constrained decision task | Identical frozen prompt through Bedrock, 120 natural-development messages | GPT-OSS 120B: 119/120; Qwen3 Next: 115/120, all requests complete. Opus 5 answered 86/86 completed correctly but 34 were filtered; Astra transport failed, so no accuracy estimate |
| Diverse model-written scenes supply reliable supervision | Typed plans, blind second-model adjudication, exact source checks, then independent agent review | Of 64 attempts, 37 passed model filters; 33 passed label review and 31 also had usable rationales. Four semantic ambiguities quarantined; no training yet |

## Immediate diagnostic priority

The task is narrowly constrained: recover source intervals, identify their purpose and current usability, and copy the original values. Boundary recovery, semantics, and deployment cost are separate measurements. The new controlled development corpus has 1.0 candidate recall, yet the learned frozen heads barely recover positive actions. More attention machinery is not justified until that failure is localized.

The next tests therefore hold the problem fixed: (1) verify the head can fit a balanced small training-only sample; (2) measure the boundary-confidence ceiling before interpreting abstention; (3) probe whether exact evidence clauses retain validity information in the 64-dimensional projection, the 256-dimensional task encoder, and the original pretrained encoder; (4) fit a regularized candidate-context n-gram classifier with the same proposals. Oracle evidence is diagnostic input, never deployable accuracy. Use these results to choose the smallest representation, objective or data correction that addresses the demonstrated failure.

The Bedrock comparison is recorded in [bedrock-natural-reference-v2.json](evidence/bedrock-natural-reference-v2.json). It sets a much stronger development target than the existing small-model results, but 120 reused examples cannot establish state of the art. Astra's aborted first batch and 12 timed-out follow-up attempts are infrastructure evidence, not 120 wrong model answers. Public SMS and email reference comparisons are being run separately.

The typed-render pilot also exposed an avoidable data shortcut: its eight presentation styles were correlated with primary-candidate eligibility by index parity. Its outputs are not admitted to training. Generator version 2 now independently samples style/domain/value format, separates purpose and validity contracts, and rejects code-only or non-unique rationale quotations; it has not been scaled or used for training. Exact evidence quotations alone do not prove that the quotation supports the assigned purpose/status.

## Targeted follow-up experiments

The balanced training-only positive control fitted all 32 selected messages within its fixed 200-update budget: 16/16 positive codes and no false action on 16 negatives. This demonstrates that the head and gradients can express the decision, not that it generalizes. In the full experiment, the rationale head still recovered only 7.08% of gold training positives at the unchanged threshold despite nonzero gradients and increased attention on the annotated evidence. The boundary-confidence ceiling is 122/127 controlled positive actions, so boundary confidence is not the main failure.

The next paired test changes only eligibility-loss weighting. Keep the same head initialization, 4,000 training rows, source cache, rationale weight 0.2, learning rate, 1,500 updates, and inference threshold. Compute positive weight from training-only positive/negative mass under the existing per-document candidate-mean reduction. Run an unweighted control through the same new code. The mechanism test is whether training positive underfit decreases; report negative errors and held-family transfer separately. Class weighting changes the effective prior, so a higher positive recall alone does not establish improved calibration or deployability.

The lexical baseline also failed to solve transfer. Its unweighted version obtains 280/400 controlled development actions against an always-empty baseline of 273/400, but abstains on all natural-development positives. Balancing reaches 55/120 natural actions, still far below the old pretrained specialist and Bedrock references. This excludes an easy claim that the attention architecture is better simply because no lexical control was attempted.

A separate hypothesis is to retain the old decoder instead of relearning it from a small new corpus. The old Ettin purpose/status heads yield 89/120 natural actions; the replacement frozen heads yield 48/120. A zero-initialized residual evidence correction could start from the old usable-probability logit and learn only changes supported by whole-message evidence. Require exact initial-output parity, matched training/replay exposure against a cold replacement head, fixed-source copying, and held-family improvement without hiding increased false actions. This is not implemented or established by the current experiments. Additive adaptation and retention of old behavior have prior art in [Side-Tuning](https://arxiv.org/abs/1912.13503) and [Learning without Forgetting](https://arxiv.org/abs/1606.09282); the candidate-specific evidence correction would be the task-specific mechanism to evaluate.

## The combined candidate

Keep the exact code bytes outside semantic compression. A byte path proposes source intervals; an independent source map owns the eventual copied text. A semantic encoder supplies cached context for every complete window. Each candidate occurrence then queries three small evidence channels across all windows: support, contradiction, and uncertainty. Literal repeated-value incidence and source positions help bind evidence to the correct code without English-specific inference rules.

Per-window attention produces a maximum, exponential mass, and weighted value sum. Those sufficient statistics merge associatively, allowing parallel windows and tree reduction without re-encoding the email for each candidate. The reduction is mathematically equivalent to global softmax attention up to floating-point tolerance. The first implementation tests values and gradients against dense attention. No decision is released before every relevant window contributes.

This is an engineering/research combination, not a proven first-ever architecture. Candidate-conditioned evidence has prior art in [ATLOP](https://arxiv.org/abs/2010.11304), [EIDER](https://arxiv.org/abs/2106.08657), and [DREEAM](https://arxiv.org/abs/2302.08675). Flexible output queries appear in [Perceiver IO](https://arxiv.org/abs/2107.14795). Stable online softmax is established by [Milakov and Gimelshein](https://arxiv.org/abs/1805.02867). The contribution to test here is the source-exact candidate identity path, complete-message status evidence, parallel reduction, and intervention-trained compressed semantic representation working together under a measured CPU budget.

## Pretraining and compression hypothesis

The semantic model need not memorize unpredictable OTP characters. It must preserve identity relationships and the facts that determine eligibility. Treat code values as opaque variables: consistently replacing each value should leave purpose and validity unchanged, while source copying must follow the replacement exactly. Replacing a current-status statement with a revocation must change the corresponding decision. Appending unrelated prose must not change it.

Train with grounded scene programs and independently checked natural-language renderings. Supply exact evidence intervals, whole-message labels, and intervention lineage. Pair a base scene with value renaming, status change, and irrelevant-context additions. Split families and complete intervention groups before training. Explicitly vary both plain short text and subject/body presentation; a fixed synthetic header must not become a shortcut. Preserve examples where evidence names another code so an unrelated revocation cannot suppress everything.

The first loss combines purpose/status classification, direct eligibility, and evidence-attention supervision. Later controlled arms add consistency across label-preserving interventions and a margin for decision-changing interventions. A compression arm reduces embedding rank or evidence width only after the uncompressed mechanism works, then measures whether those losses preserve the task margin under quantization. This is a hypothesis about task-directed information retention, not a mathematical guarantee of correctness.

Counterfactual bottlenecks, rationale extraction, and task-aware distillation already exist. Relevant prior work includes [information-bottleneck rationale extraction](https://arxiv.org/abs/2005.00652), [task-aware layer-wise distillation](https://arxiv.org/abs/2210.01351), and [counterfactual-enhanced information bottlenecks](https://ojs.aaai.org/index.php/AAAI/article/view/29726). Novelty must be evaluated at the precise mechanism and evidence level; renaming these ideas is not a contribution.

## Mechanism tests before scaling

1. Freeze the same encoder and train equal-capacity local-only, uniform-global, and candidate-conditioned heads on identical whole-message examples. Compare nearby versus distant evidence; report the information restriction in the local control.
2. Test whether support/counterevidence supervision helps beyond final-label cross-entropy. Attention channels without supervision are not automatically explanations.
3. Remove literal identity incidence and source-position features separately. Reverse window processing order while preserving actual positions: output must remain stable. Swap code values consistently: decisions must remain stable and copied strings must track the substitution.
4. Move a short revocation across window boundaries and append irrelevant blocks. Distinguish semantic errors from missing boundary proposals and normalization damage.
5. If a frozen-head arm shows the mechanism works, unfreeze the final encoder layers in a separate matched experiment. Compare to a stronger pretrained initializer before spending on scratch pretraining.
6. Test decision-preserving objectives and compression independently, then combine successful components. Preserve null results and adverse tradeoffs.

Natural development remains available for mechanism diagnosis. Previously evaluated public sets now also provide public regression comparisons; they cannot be relabelled as fresh blind evidence for later architecture search. They are not added to training. Keep the original final challenge locked until a finalist and operating point are frozen. No repeated search on a final holdout is permitted.

## Compute and stopping

Small-model canaries remain local. The user now specifically requires Bedrock for stronger reference models and teacher generation instead of self-hosting. No GPU instance was created during the preliminary provisioning investigation. Use bounded, recorded Bedrock jobs for a demonstrated need such as stronger teacher supervision or diverse pretraining. Do not spend on repeating a low-diversity generator.

Reject an individual hypothesis when it fails its declared mechanism/quality test; retain useful components and continue alternatives. Do not mark the overall objective achieved because a report or prototype is finished. A strong result needs clear benchmark scope, credible independent evidence, comparison to the strongest tested baselines, and verified CPU deployment behavior. Universal superiority over every possible model cannot be inferred from a finite benchmark suite.
