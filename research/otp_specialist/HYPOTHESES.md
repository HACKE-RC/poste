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
| Rank96 embedding factors can recover the source encoder | Fifty updates of frozen-teacher feature/boundary matching | Teacher-action agreement improved 157/400 to264/400; task quality remains unusable. No500-step expansion or deployment |
| Stronger reference models can solve the constrained decision task | Identical frozen prompt through Bedrock,120natural-development messages | GPT-OSS120B119/120,Qwen3Next115/120, all requests complete. Opus5 answered86/86 completed correctly but34were filtered; Astra transport failed, so no accuracy estimate |
| Diverse model-written scenes supply reliable supervision | Typed plans, blind second-model adjudication, exact source checks, then independent agent review | Of64attempts,37passed model filters;33passed label review and31also had usable rationales. Four semantic ambiguities quarantined; no training yet |

## Immediate diagnostic priority

The task is narrowly constrained: recover source intervals, identify their purpose and current usability, and copy the original values. Boundary recovery, semantics, and deployment cost are separate measurements. The new controlled development corpus has1.0candidate recall, yet the learned frozen heads barely recover positive actions. More attention machinery is not justified until that failure is localized.

The next tests therefore hold the problem fixed: (1) verify the head can fit a balanced small training-only sample; (2) measure the boundary-confidence ceiling before interpreting abstention; (3) probe whether exact evidence clauses retain validity information in the64-dimensional projection, the256-dimensional task encoder, and the original pretrained encoder; (4) fit a regularized candidate-context n-gram classifier with the same proposals. Oracle evidence is diagnostic input, never deployable accuracy. Use these results to choose the smallest representation, objective or data correction that addresses the demonstrated failure.

The Bedrock comparison is recorded in [bedrock-natural-reference-v2.json](evidence/bedrock-natural-reference-v2.json). It sets a much stronger development target than the existing small-model results, but120reused examples cannot establish state of the art. Astra's aborted first batch and12timed-out follow-up attempts are infrastructure evidence, not120wrong model answers. Public SMS and email reference comparisons are being run separately.

The typed-render pilot also exposed an avoidable data shortcut: its eight presentation styles were correlated with primary-candidate eligibility by index parity. Its outputs are not admitted to training. A subsequent generator version must independently randomize style/domain and semantic state before any scale-up. Exact evidence quotations alone do not prove that the quotation supports the assigned purpose/status.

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
