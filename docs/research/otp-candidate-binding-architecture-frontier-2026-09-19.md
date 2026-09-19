# Candidate binding through issuance and validity relations

**One unrun hypothesis, not a registration or novelty claim:** explicitly predicting which issuance a validity statement governs, then composing those relations, will improve simultaneous acceptance of a current code and rejection of an obsolete code. Keep the existing encoder, source boundary proposals and original purpose/status decoder. Add a small, supervised relation computation whose decisions can be inspected and intervened on.

V10 now supplies a stronger reason to test binding directly. Its completed evaluation reports natural actions **98→92/120** and mechanism **34→31/80** for extra-common versus extra-evidence training at 2,048 inference tokens. On the 448 full-source training old/current pairs, joint correctness rises only **44→59**, while current retention falls **382→181** and both-rejected rises **34→202**. The main change is suppression, with little joint learning. These are saved campaign results, not a new independent recount here: campaign SHA `879eabdd29b07deb63e1908fee202619b989b0840a8c3b8f4aaec450649b5d38`. They do not prove a capacity impossibility. No sealed data was accessed.

## Why this changes the question

The [raw-memory/query experiments](../../research/otp_specialist/evidence/query-source-v3-results.json) and [reference-coverage experiment](otp-rationale-reference-results-2026-09-19.md) already tested newly initialized global attention readouts. Better attention coverage or diagnostic ranking did not establish useful candidate binding. [V9](otp-status-weight-results-2026-09-19.md) improved auxiliary status fit from 209 to 211 of 212 occurrences, yet retained all 13 targeted natural false accepts and failed all 16 adjacent old/current messages. A larger status coefficient is not the proposed intervention.

The new bias is an **explicit intermediate target identity**. A validity event contributes to a code through a predicted link to that code's issuance instance. The branch cannot use a free message-level vector to suppress every code. Wrong target links remain possible and measurable. This is a restriction on the new correction path, not a guarantee about the unrestricted original decoder.

## One shared encoder, a small typed computation

Encode all source windows once with the existing Ettin model. Preserve complete occurrence proposals and their boundary confidence. Project raw contextual token states from 256 to 64 dimensions in the exported encoder graph; use source-aligned mean pooling for these nodes:

- **Code occurrence:** the existing exact proposed interval, including distinct occurrences with the same literal value.
- **Issuance instance:** a predicted source anchor identifying a particular request or issuance, such as the *earlier laptop sign-in request*. This is not a cluster of all “authentication” mentions or all equal literal values. A request can legitimately have several current values; there is no global exactly-one-current constraint. Every code also has an implicit issuance node, so a missing explicit request anchor does not discard the candidate.
- **Validity event:** a predicted source predicate, classified as asserting current, obsolete, example, uncertain, or irrelevant. Classification includes contextual negation, conditionals and modality; lexical “expired” alone is insufficient. “Would expire if cancelled” is not an asserted cancellation. Explicit supersession must target the affected issuance/version; paragraph order is not a clock.

A five-way BIO tagger predicts explicit issuance and event spans. It cannot represent arbitrary nested anchors; that is a declared first-test limitation. Complete overlap observations of the same source interval are reconciled before building the graph. Special tokens and partial boundary fragments do not become anchors. Keep repeated source occurrences separate; only immutable literal/shape computations may be reused across equal strings. Anchors are arbitrary source-exact Unicode text, not an English phrase whitelist. The current encoder and English supervision still limit multilingual transfer. No external entity database or generated code string enters inference.

Two 64-wide bilinear scorers predict `A[c,r]`, a code's issuance assignment, and `B[e,r]`, whether an event targets an issuance. `A` includes an explicit NONE target; `B` uses independent probabilities over issuance nodes and NONE so “both requests” can address two nodes. NONE has a fixed zero input representation processed by the existing biased projections, adding no embedding parameters. Train ambiguous/unbound cases explicitly; exclude the NONE column from validity composition. Each scorer also has four declared source-position features and a bias. Score every applicable pair among detected anchors; there is no hard top-K retrieval or per-pair encoder. Exact-input coverage does not imply anchor recall: missed events remain a measurable new failure mode.

For event class `k`, compute the strongest supported path:

```
v[r,k] = max_e B[e,r] * P(event e has class k)
s[c,k] = max_r A[c,r] * v[r,k]
```

These are two fixed reductions, not iterative graph propagation or beam search. The scores are evidence features, **not calibrated probabilities**. Max avoids counting overlap duplicates or repeated paraphrases as independent evidence; it also discards weaker evidence, which may be a limitation. Preserve current/obsolete/example/uncertain channels separately. Never define currentness as one minus revocation: absent or unbound evidence gives no positive-current path. The retained decoder may still accept without an explicit path; measure that limitation separately. Add unknown-target mass and a declared conflict feature. A small linear correction maps these seven features to the four original status logits. A corresponding seven-feature issuance-purpose path corrects the seven purpose logits. Initialize both correction matrices and biases to zero, requiring exact original output parity before training.

Do not hard-code “the last paragraph wins,” “any revocation vetoes,” or “one valid code per email.” Conflicting or temporally qualified statements require contextual event/target labels and can remain unresolved. Final scoring retains the original `boundary × eligible-purpose × current` form at the fixed threshold. A global correction must be combined with each complete observation's own original logits and boundary confidence before the existing winner selection; never mix independent maxima. This retains a potentially harmful original local bias, so removal of wrong local accepts is an empirical requirement.

## The training signal is the main investment

Existing rationale quotes are not sufficient labels for these edges. Add source-exact issuance/event spans, event classes, and instance-target links to a small, independently audited training corpus. Derive them from an explicit scene graph before rendering, then validate the rendered meaning; do not infer links from the model or silently treat weak teacher annotations as complete. Earlier rejected binding quartets show why renderer agreement alone is inadequate.

Use paired interventions with fixed occurrence keys: exchange referents while preserving event words; reverse source order; rename opaque values and request aliases consistently; add an unrelated revocation; and include two-current, both-invalid and repeated-value controls. A referent swap should permute the relevant target edges and candidate decisions. A value rename should preserve relations. These are different requirements. Supervise *each* target edge and event class, rather than rewarding attention anywhere inside a union of issuance and validity quotes. Train on unknown targets as well as resolved ones. Auxiliary losses apply only where those annotations are complete.

## Cost envelope: arithmetic, not a latency claim

An explicit minimal parameter budget is:

| Component | Added parameters |
|---|---:|
| Shared `256→64` projection with bias | 16,448 |
| Five-way BIO anchor tags | 325 |
| Code/issuance scorer: two `64→64` projections plus four position weights and bias | 8,325 |
| Event/issuance scorer, same shape | 8,325 |
| Five-way event and seven-way issuance-purpose classifiers | 780 |
| Zero-initialized purpose/status corrections | 88 |
| **Total** | **34,291** |

That is 137,164 bytes, about **134 KiB FP32**, before packaging. For `N=512` encoded token observations, `C=8` codes, `R=16` issuance nodes including implicit/unknown nodes, and `E=32` events, the linear layers and pair scores cost approximately **8.91 million MACs / 17.8 million FLOPs**. At `N=2,048` with the same node counts: **34.56 million MACs / 69.1 million FLOPs**. These are declared examples, not caps. They omit tokenization, pooling, nonlinearities and reductions. The existing encoder's seven blocks alone contain roughly 2.0 billion linear-layer MACs at 512 tokens, before attention and the byte path.

The projected feature buffer is 128 KiB at 512 tokens and 512 KiB at 2,048; the example's link matrices use 2.5 KiB FP32. Dense link scores grow as `O(CR+ER)` and can become quadratic when many anchors are predicted. Process score blocks with running maxima to bound memory without dropping pairs. If a declared resource limit is exceeded, return an explicit whole-message failure with all proposals preserved in diagnostics; do not silently trim nodes or copy an early candidate. Do not materialize an `E×R×64` edge tensor. Overlap increases `N`; reconcile source nodes before reductions.

On CPU the critical path is existing encoding → anchor decoding/pooling → batched link scores → two reductions → tiny correction. On GPU all candidates share those operations; there is no `C`-fold encoder cost. Small-kernel launch overhead and CPU/source bookkeeping may dominate this branch. Fuse or export its tensor operations and measure complete batch-one latency on CPU as well as specialist GPU throughput. Proposed later engineering gate: CPU p95 no more than 1.10× the matched incumbent on a fixed workload, with peak memory, failures and dense-anchor stress reported. No present millisecond, quantization or on-device accuracy claim follows from the arithmetic.

## Minimum prototype with existing data and helpers

**No new generation is needed for the first test.** The controlled generator already records the issuance clause as `support[0]`, and its decision note as `support[1:]`, contradiction or uncertainty; see [evidence_scenes.py](../../research/otp_specialist/otp_specialist/evidence_scenes.py#L238). Candidate keys link these exact spans to occurrences. Distinguish old from example using the existing gold status; do not relabel the issuance clause as current. Validate this mapping only for this complete controlled corpus. It is not a general interpretation of teacher rationales.

The smallest implementation keeps the source-containment assignment from each candidate to its predicted issuance clause; use the implicit candidate node if no clause contains it. Learn event→issuance links and event classes, then apply the same fixed reduction/correction. This removes the learned code/issuance scorer: **25,966 added parameters**, about 101 KiB FP32. It tests explicit binding composition before learning general request coreference. Shared decision-note intervals have multiple gold links when appropriate, while repeated code occurrences remain distinct.

Use the existing `EncodedFeatures.semantic_features` raw256 output, full-source batch helper, replay schedules, source-copy decoder, and V10 training/fit metrics. Add only the small branch, a strict sidecar-to-target adapter, and a thin training wrapper; no duplicate evaluator or new audit framework. Keep arbitrary Unicode source alignment, complete windows, NONE, and overflow behavior as above.

Fix the parent now to the final **V10 `extra_common` checkpoint**, retaining the reported98/120 baseline. Freeze all its tensors and cache raw256 states, original proposal/logit observations and source alignment once. Its poor pair-status fit does not establish whether raw states support a supervised relation readout; this pilot tests that directly. No additional pretrained encoder or backbone update is included.

Select80 training-only rows by source labels and seed17:16old-first,16current-first,16both-current,16both-old, and16repeated (eightcurrent/eightold). Preserve the selected IDs before forward calls. Cache complete1024-token training contexts; no gold crop. Both arms share branch initialization, cache, order and auxiliary targets. Train token-anchor CE, typed-event and issuance-purpose CE, and event-target BCE with explicit document reductions; keep fixed coefficients and original task semantics. The control fixes the graph-to-logit corrections at zero; the candidate trains those88parameters. This is an acknowledged effective-capacity difference. Limit each arm to200head-only updates and evaluate the fixed final state, with no development selection.

Require≥95% predicted-anchor/proposal joint correctness in EACH old/current orientation and the both-current group; both-old/repeated correctness must also reach95%. With16rows per group, that means all16. Report oracle-anchor fit separately to distinguish anchor omission, incorrect targets, polarity and correction failure. Failed or missing proposals remain errors. Failure does not prove information loss or justify an optimizer sweep. Passing permits a separately bounded full-corpus transfer test, not adoption.

Reuse the existing 448 training old/current pairs, 192 two-current rows and256 repeated-value rows for immediate fit diagnostics, with exact orientation/scene denominators. On existing mechanism development, require an improvement in *joint* correctness for both orientations without losing any of the eight adjacent two-current actions. A later distinct-family counterfactual set is needed for transfer; the current corpus does not cover arbitrary aliases, unrelated revocation scope, or all syntactic ambiguity.

Shuffle only non-NONE event-target columns after encoding, preserving event labels, code assignments and score distributions; separately erase links. If gains survive both, they may be 88-parameter recalibration rather than successful binding. Also require value-renaming stability and the correct decision permutation under a referent swap, using source-audited interventions rather than guessed string substitutions. These are diagnostics, not alternative deployment outputs; sensitivity alone does not establish correct links. Missing nodes and failed rows stay in denominators.

Only after this mechanism test should a fixed final model face the existing product gates and CPU/export checks. Keep natural ≥102/120, net ≥4 over the contemporary control, V2 ≥1000/1024, controlled ≥201/400, mechanism ≥33/80, and all current positive-action, false-action and proposal floors. Reused development remains reused development; any advancement still needs a genuinely untouched evaluation.

## Prior art limits the novelty claim

[Edge-oriented Graphs](https://aclanthology.org/D19-1498/) already compose mention/entity/sentence paths, with supplied entity mentions and iterative edge inference. [OneIE](https://aclanthology.org/2020.acl-main.713/) jointly predicts entity/event nodes and links, adding global features and beam decoding. [TensorLog](https://arxiv.org/abs/1605.06523) compiles logical inference into differentiable computations. Typed graphs, path composition and differentiability are therefore established ideas.

[REXEL](https://aclanthology.org/2024.naacl-industry.11/) jointly performs document-level mention/type/coreference/relation/linking tasks in one forward pass. [PL-Marker](https://github.com/thunlp/PL-Marker) amortizes span/relation work through marker packing. Neither provides a transferable OTP CPU-latency result. [Efficient Document-level Event Relation Extraction](https://aclanthology.org/2025.repl4nlp-1.7/) uses retrieval followed by pair cross-encoding; the proposed branch instead keeps inexpensive all-pair scores and a fixed computation depth.

[CovEReD](https://aclanthology.org/2024.findings-emnlp.672/) already trains entity-replacement consistency. Its entity-merging assumptions cannot be imported blindly: identical OTP literals can denote distinct issuance occurrences. [Entity or Relation Embeddings?](https://aclanthology.org/2024.findings-emnlp.348.pdf) motivates separately supervising type and relation information; our [earlier memo](otp-relation-pretraining-followup-2026-09-19.md) records the exact distinction.

The defensible research claim to test is narrower: **a source-exact, issuance-specific validity computation with referent interventions improves OTP decisions at a small measured device cost**. This bounded search does not establish that the combination is unprecedented. It could fail from anchor omission, mistaken instance identity, ambiguous annotations, inadequate local contextual states, insufficient evidence resolution, or retained decoder errors. No models, data generation, new registration or adoption accompanied this proposal.
