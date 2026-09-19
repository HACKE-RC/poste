# A small source graph parser for OTPs

**Decision: use a broadly pretrained 17M bidirectional encoder with an exact byte-copy decoder and parallel, typed source-link heads. Derive each code's validity from its linked evidence.** The implementation is in [joint_graph_model.py](../../research/otp_specialist/otp_specialist/joint_graph_model.py), with [source-only decoding](../../research/otp_specialist/otp_specialist/joint_graph_decode.py). This document describes an implemented experimental architecture, not a benchmark winner.

The old scratch model could recognize local validity language yet failed almost every test that changed which request the language referred to. The V5 equality-broadcast variant still scored zero fully correct pairs on 558 training target swaps. That result rules out advancing the current variant; it does not prove that all small transformers lack binding capacity. The full [results history](otp-generalization-status-2026-09-19.md) preserves the failures.

**Executed result:** the actual model has17,193,498 parameters. Its first GPU run reaches558/558 training swap pairs, but0/148 held-composition and46/150 held-wording pairs. The transfer gate fails. See the [complete results and over-linking diagnosis](otp-joint-graph-results-2026-09-19.md); the architecture below remains a research candidate.

## Exact architecture

```mermaid
flowchart TD
    S[Email text and exact source bytes] --> E[Pretrained bidirectional encoder: 17M]
    S --> B[Byte boundary decoder]
    E --> B
    E --> N[Referent and validity-evidence span grids]
    E --> V[Evidence status and code purpose grids]
    E --> L[Directed relation endpoint grids]
    B --> C[Exact code occurrences]
    N --> G[Predicted source graph]
    L --> G
    C --> G
    V --> A[Compose status from linked evidence]
    G --> A
    A --> O[Copy eligible source code or abstain]
```

The clean Ettin encoder has seven layers, width256, four attention heads and FFN width384. Its original pretrained tokenizer, local/global attention pattern and normalization are preserved. Every encoder layer is trainable. No OTP-finetuned parent is loaded after initialization. The byte branch uses width64, two depthwise/pointwise convolution blocks and five legal BILOU boundary tags; its output copies original UTF-8 source intervals, including repeated equal values as separate occurrences. [Ettin architecture and training](https://arxiv.org/html/2507.11412v1).

Four low-rank source-grid banks operate on the same contextual states:

| Output | Channels | Meaning |
|---|---:|---|
| Span grid |2|Referent and validity-evidence start/end pairs|
| Evidence grid |4|Current, old, example or unresolved for each evidence span|
| Purpose grid |7|Authentication, reset, transaction, coupon, reference, other, unresolved|
| Relation endpoints |8|Start/start and end/end for four directed relation types|

Each bank uses distinct left/right projections of rank32 per channel: `score(i,j) = left(h_i) · right(h_j) / sqrt(32) + bias`. This adds345,429 grid parameters. No `L×L×hidden` representation is materialized. The four relations are `CODE→EVIDENCE`, `CODE→REFERENT`, `EVIDENCE→REFERENT`, and `SAME_REQUEST`. Span and endpoint logits are predicted before any candidate selection; labels never condition the forward pass.

`CODE→EVIDENCE` is the primary decision edge. It directly answers “which source statement governs this code?” Ownership and coreference links supply additional supervision and diagnostics. We deliberately do not require the conjunction of three uncertain intermediate links for every action. This is an explicit experimental choice: direct edges may still learn positional shortcuts, so target-swap tests remain essential.

**Context determines the role, not the character alphabet.** Required coverage includes digits, mixed letters/digits, letters-only strings and ordinary dictionary words used as codes. The same literal must occur in paired contexts as a usable OTP, a coupon/reference, a revoked or quoted value, and ordinary non-code prose. The byte decoder imposes no numeric-only candidate filter, but that architectural allowance is not trained coverage: the current capacity generator uses digit strings with optional prefixes and does not validate letters-only extraction. The next corpus must balance value shapes across semantic roles and include complete no-code sources. Measure boundary recall and contextual classification separately for every shape.

Nearby instructions and distant relevant clauses both matter. Attention must establish purpose, ownership, validity, negation and quotation scope for each candidate, with all candidates processed in parallel. The [local-context research hypothesis](otp-local-context-binding-hypothesis-2026-09-19.md) concerns interference from unrelated content, not a rule that only adjacent words may affect an OTP. Any independently encoded local representation still needs global relational processing for remote references, pronouns and temporal updates. Tests must demand sensitivity to relevant changes alongside invariance to irrelevant ones; rejecting everything satisfies neither requirement.

At inference, an edge requires both predicted endpoint links and an actually predicted evidence span. An unrelated event has no incoming code edge; one event can govern several codes. A code with no evidence or conflicting accepted evidence becomes unresolved. No rule forces one current code, merges identical strings, or chooses the last sentence. The inherited pooled status classifier is removed, so it cannot override this graph. Multiple conflicting updates requiring an explicit precedence relation remain outside this first canary's semantic scope.

## Research that changes the design

**Joint extraction supplies the relevant core mechanism.** TPLinker supervises entity boundaries and relation endpoints on a source token grid, avoiding a cascade that receives gold subjects only during training. ReLiK shows the benefit of one shared contextual reader with distinct subject/object roles; its no-retriever ablation also supports omitting a retrieval system for our tiny fixed relation schema. These are established antecedents. Our byte-copy branch, purpose/status interpretation, direct governing-evidence edge and counterfactual evaluation form the task-specific combination. [TPLinker](https://aclanthology.org/2020.coling-main.138/), [ReLiK](https://arxiv.org/html/2408.00103).

**Modern document parsers reinforce joint geometry and relations.** PaddleOCR-VL-1.5's PP-DocLayoutV3 jointly trains detection, segmentation and reading-order relations, using pairwise query scores rather than a separate feature-extraction pipeline. It trains the backbone and these heads together on over38,000 annotated pages. Its broader VLM training adds task variety and samples uncertain cases within diverse clusters. The transferable lesson is joint source localization plus relations and deliberate data coverage. Reading-order scores are antisymmetric because precedence is directed; OTP multi-target applicability must not inherit that constraint. Its paper's OCR benchmark scores are not OTP evidence. [PaddleOCR-VL-1.5, §§2–3](https://arxiv.org/html/2601.21957v1).

SmolDocling separates document structure from textual content with explicit DocTags and grounds elements spatially. We similarly separate exact code bytes from the graph describing their meaning. MinerU2.5 separates global layout from targeted local recognition; for text-native email, cached semantic states and exact source pointers can supply that separation without rendering text into images. Neither paper supports adding an OCR image encoder to ordinary email extraction. [SmolDocling](https://arxiv.org/html/2503.11576v1), [MinerU2.5](https://arxiv.org/html/2509.22186v2).

**Diffusion is a conditional branch, not the missing representation.** DiffusionNER refines boundaries, whereas our failure is assigning evidence to the right occurrence. Standard absorbing-mask diffusion cannot revise a label once it has been unmasked. If explicit graph extraction still fails because decisions require mutual refinement, compare a small deterministic graph refiner against categorical denoising under equal compute and identical targets. A competent multi-step teacher would be needed before distilling such a model into fewer steps. See the [full diffusion and recursive-model review](otp-alternative-architectures-2026-09-19.md).

## Training that could support generalization

First inherit broad language knowledge rather than relearn it from a small template inventory. TinyBERT and MiniLM's results relied on extensive pretrained-teacher knowledge and internal supervision. Ordinary Bedrock calls expose generated annotations, not hidden states or attention tensors. Our hosted teacher can label source spans and relations; it cannot provide MiniLM internal distillation. The [pretraining review](otp-semantic-pretraining-research-2026-09-19.md) states the actual methods and compute scales.

Then train the source graph jointly. Losses cover byte boundaries, referent/evidence spans, evidence status, code purpose and directed endpoints. Positive and negative classes are balanced within each document. A separate loss over real typed alternatives—every code/evidence combination, for example—keeps the wrong request from disappearing among thousands of easy background token pairs. The first model uses complete dense source grids, without training-only proposal injection. Gold coordinates index losses and oracle diagnostics only.

The initial execution is an architecture-capacity test on the existing counterfactual corpus, not semantic pretraining or an external benchmark. It must correctly change both complete predictions when event targets change, while retaining both-current, no-event, unbound-event and repeated-value controls. The declared gates are at least95% training and80% held-composition both-state status correctness using **predicted code and evidence proposals**. Gold-node results, actionable exact extraction, false accepts and errors remain separate. Passing only an oracle-node test does not pass the gate.

The substantive corpus phase then compares an ordinary direct-output baseline with this joint package from the same clean initialization. Start with5,000 reviewed source views and about5M measured source-token exposures per arm; expand toward50,000 views and roughly50M exposures only after source-disjoint transfer improves. The pool combines independently sourced prose, task-relevant notifications, complete hard negatives and counterfactuals. Split source families before annotation. Fresh values and renamings are augmentations of a root, not independent language examples.

Public adjacent supervision can supply event arguments and coreference: RAMS and Re-DocRED are the first candidates, with MAVEN-ERE for temporal/event relations. MAVEN-Fact is especially relevant to negation and uncertainty but its dataset permission needs clarification. Their labels cannot simply be renamed “current OTP”; preserve their task semantics and measure transfer. [Dataset access, schema and licensing review](otp-structured-pretraining-data-2026-09-19.md).

## Parallel execution and eventual compression

There is one encoder call per source window. All token positions, code occurrences, evidence types and endpoint channels can be scored in parallel. The current byte BILOU decoder still uses a linear dynamic program; the model is non-autoregressive, but the complete implementation is not free of sequential work. Full source grids cost `O(L² × channels × rank)` after projection, with `O(L² × channels)` output storage. Dense span proposals followed by all auxiliary pairs can have quartic worst-case work; the experimental decoder explicitly reports a resource error above its pair-work budget instead of silently pruning or counting abstention as success.

After GPU quality passes, the architecture permits a particularly useful deployment simplification. Keep cached encoder states and evidence detection, but evaluate purpose only for predicted codes, evidence status only for predicted evidence, and governing links only for code/evidence pairs. Remove unused referent and auxiliary-relation outputs from the action-only path. This is algebraically the same scoring function at those endpoints, although changed floating-point kernels require logit and action-parity checks. It is a prospective execution optimization, not a measured CPU speedup.

Only a working model should become the teacher for a smaller student. Distill its actual source-boundary, evidence and relation distributions, retain supervised hard negatives, then test quantization and embedding factorization. Distilling final code strings alone would discard precisely the binding behavior we need to preserve. CPU inference, quantization, long-message context handling, multilingual semantics and product integration remain deferred.

The research contribution is a falsifiable package: whether a mandatory, source-grounded evidence path plus targeted structured pretraining preserves accuracy under changed identifiers, bindings and language at a deployable size. We do not claim these components were previously unknown, or that combining them guarantees state of the art.
