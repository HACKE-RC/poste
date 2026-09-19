# Pretraining an OTP specialist: representation before downstream repair

The next experiment should train the complete encoder from random initialization and test whether its pretraining objective produces transferable source-binding representations. Another correction head on frozen Ettin features is not the next priority. This document records the research behind that decision and an implementable experiment; it does not report a new pretraining result.

## What the supplied ARC article actually changes

Vakde reports that removing input-token loss improved his newer ARC result, while task conditioning and three-dimensional positions were consequential ablations. The relevant lesson is to test the representation and learning target together. His earlier argument that reconstructing inputs explained the improvement was subsequently qualified. This is evidence against treating generic reconstruction or compression as an automatic route to better task performance. [New article](https://mvakde.github.io/blog/44-on-arc-1/), [earlier account](https://mvakde.github.io/blog/new-pareto-frontier-arc-agi/).

I inspected the implementation at commit `8afc20decf8f906403193e50d23030a2413c2f7a`. The current configuration has eight 768-wide layers and a 3,072-wide gated FFN. Training explicitly uses `output_loss`; a learned task embedding is added at every position; rotary dimensions are divided across three coordinate axes. The repository describes approximately 75M parameters. These are useful design clues, not the size or deployment procedure we should copy. [Configuration](https://github.com/mvakde/mdlARC/blob/8afc20decf8f906403193e50d23030a2413c2f7a/run_script.py), [model](https://github.com/mvakde/mdlARC/blob/8afc20decf8f906403193e50d23030a2413c2f7a/src/tinytransformer.py), [training](https://github.com/mvakde/mdlARC/blob/8afc20decf8f906403193e50d23030a2413c2f7a/src/train.py).

Its task-specific test-time learning has access to ARC demonstration pairs. A newly arriving email does not supply analogous labelled examples. Consequently, a learned table indexed by evaluation-email, sender, or fixture identity would not be an acceptable transfer. If task conditioning is explored later, the conditioning vector must be computed from the incoming source with shared weights, without test-time labels. Rotation/color voting also has no direct counterpart worth adding to our latency path.

## Research that changes the proposed experiment

| Evidence | What transfers | What remains unproven |
|---|---|---|
| **ELECTRA** learns original-versus-replaced token classification throughout a bidirectional encoder; the corruption generator is discarded afterward. | Compare replaced-token detection (RTD) with ordinary masked-language modeling (MLM), including generator cost. Dense contextual supervision is relevant to small encoders. | Its published results do not establish OTP binding. A detector may exploit token plausibility without learning which request a status governs. [Paper](https://arxiv.org/abs/2003.10555), [official code](https://github.com/google-research/electra). |
| **Matching the Blanks** pretrains relation representations using entity-linked contexts while obscuring entity surface forms. | Prevent random identifiers and familiar names from becoming shortcuts for the relationship. Preserve entity/occurrence correspondence across training views. | Entity linking is supplied during pretraining; this does not solve source-span induction or justify collapsing two occurrences of the same code. [Paper](https://aclanthology.org/P19-1279.pdf). |
| **MarkupLM**, Table 4: under a common BERT initialization/data/step setting, masked-markup-only WebSRC EM is 54.29; adding node relations gives 56.72, title/page matching 58.87, and both 59.56. | Structural and semantic pretraining targets can add value beyond masked text. Use structure computable from the source: field, block position, within-block position and quote depth. | This ablation does not isolate XPath encoding itself, and is not a tiny-model, multilingual or PDF result. [Paper](https://aclanthology.org/2022.acl-long.420.pdf). |
| **Abstractors** test relation pretraining and transfer. Their SET experiment first learns attributes; their sorting experiment transfers a partially shared relation. A standard cross-attention control addresses parameter-count confounding. | Separate learning object attributes from learning relationships; then test transfer to new combinations and identifiers. | The attribute frontend and task objects are controlled. This is not evidence that a graph added to a frozen text encoder will discover referents. [Paper](https://arxiv.org/html/2304.00195v3), [ICLR version](https://openreview.net/pdf?id=XNa6r6ZjoB). |
| **TransNAR** couples a language model with a separately pretrained algorithmic reasoner. | Algorithmic pretraining can be a useful source of relational representations. | Its experiments supply graph inputs with the text at inference. We must learn structure from email itself; an oracle graph would invalidate our product comparison. [Paper](https://arxiv.org/pdf/2406.09308). |
| **Rho-1** selects tokens using excess loss relative to a reference model. Its selection-ratio ablation also shows that aggressive selection can hurt. | The learning target need not give every input token equal reconstruction weight. | High loss alone does not mean useful information: fresh random OTP digits are a counterexample. Reference scoring and encoder computation must still be charged. [Paper](https://arxiv.org/html/2404.07965v2). |
| **ESLM** studies online selective loss at 124M–774M scale, reporting a modest average FLOP reduction to target perplexity. | Useful secondary evidence for allocating learning effort selectively. | It does not establish a major speedup for a 2M encoder; its token-level method acknowledges missing broader semantic structure. [Paper](https://arxiv.org/html/2505.19893v1). |
| **NorMuon** reports fewer steps to an AdamW loss target at 1.1B, using matrix-update orthogonalization and neuron-wise normalization. | A bounded optimizer comparison after fixing the representation/objective. | No demonstrated sub-10M OTP advantage or direct inference speedup. Pin the implementation and parameter groups rather than transplanting a learning rate. [Paper](https://arxiv.org/html/2510.05491v1), [official implementation](https://github.com/zichongli5/NorMuon/blob/c6989a8354730695d9f5a9faa6c55eeb24865209/normuon.py). |
| **MiniCPM** studies warmup/stable/decay training and task-enriched late training. | Preserve stable-stage checkpoints so compute can be extended without restarting; count every decay branch. | Schedule and data-mixture changes require separate comparisons. [Paper](https://arxiv.org/html/2404.06395v2). |
| **Charformer** compresses byte sequences with learned block representations before expensive transformer layers. | A possible way to reduce sequence cost while preserving a separate exact-copy path. | Its reported hardware/scale differ substantially. Fewer embedding weights can mean more dense computation; CPU benefit needs measurement. [Paper](https://arxiv.org/pdf/2106.12672). |

Recent document work reinforces the value of detailed structural targets: DocMark introduces parsing-oriented pretraining and grounded instruction data. Its multimodal generative architecture is not our proposed runtime; the relevant idea is teaching correspondences to the source, not merely emitting a plausible answer. [DocMark](https://arxiv.org/abs/2505.05446).

The 2026 *Learning is Forgetting* paper offers an information-bottleneck interpretation of pretraining, but its measurements use an estimator, an approximate bound, and much larger models. It is not a theorem that stronger compression will improve our tiny extractor. We will measure decisions and transfer, not optimize an entropy proxy as the headline metric. [Paper](https://arxiv.org/html/2604.07569v1).

## Proposed contribution: compress the decision, preserve the source

There are two different information requirements. Deciding which occurrence is usable needs purpose, request identity, validity and scope. Returning its characters needs an exact source location. A uniformly random six-digit code contains about 19.9 bits that cannot be predicted before its first appearance from unrelated context. Repeated appearances, prefixes and explicit references can still carry useful relational information.

Our hypothesis is that a small model should learn a compact representation of the first requirement while retaining a separate lossless source-copy path for the second. This is a proposed combination of known ideas, not a claim of unprecedented architecture.

1. **Jointly pretrain the entire encoder.** No frozen Ettin representation in the proposed scratch comparison. Learn contextual language, code boundaries and source-supported relationships together before the common downstream adaptation stage.
2. **Preserve identity while varying spelling.** Use globally consistent, source-validated renaming of opaque values and request names. Corresponding semantic predictions should agree after mapping occurrence positions. Do not independently rename repeated references, or assume every number can be changed without changing meaning.
3. **Use hard relation corruptions.** Keep a source message fixed, then corrupt a proposed relation record by swapping two event targets while preserving the event/status marginals. Learn which record is supported by the source. This is stronger supervision than detecting an unusual token. An edited but internally valid email must not be labelled wrong merely because it differs from the original.
4. **Teach localized consequences.** Change one request's status in a generated source whose latent state is known. The corresponding output must change; unrelated requests must remain unchanged. Include both-current, both-old, unbound statements, absent events, conflicts, repeated values and arbitrary named references.
5. **Give positions their actual meaning.** Test source-computable structural coordinates against ordinary one-dimensional positions. Semantic roles such as issuance, event or current status remain prediction targets. They cannot be supplied as input coordinates at evaluation.

The loss for the proposed targeted arm combines contextual denoising, source-boundary prediction, relation verification/recovery, and correspondence-aware consistency across valid renamings. This is domain-specific pretraining with some automatically supervised components. It is not purely unsupervised learning, and it must be compared with simpler objectives on the same data.

## Small, concrete architecture

Start with a bidirectional encoder: six layers, width128, four attention heads, SwiGLU hidden width352, RMSNorm, and an8,192-entry byte-fallback vocabulary. The embedding plus six standard attention/FFN blocks is approximately2.26M parameters before small task heads and structural features. This is an analytical starting size, not a measured winning configuration.

The semantic output is parallel source tagging and relation scoring. The returned code is copied from raw Unicode/UTF-8 source intervals; it is not generated token by token. Keep full-resolution boundary refinement available for genuine intra-token boundaries. A token-edge head with declared outer-whitespace trimming can represent all5,536 existing controlled training spans, but that corpus-specific fact is not a guarantee for arbitrary emails.

Avoid a per-email embedding table, recurrent test-time optimization, and an inference-time teacher. English is the initial data distribution. Byte fallback and source-based structural coordinates permit future language expansion, but multilingual accuracy will require its own training data and tests.

For inference parallelism, all token states and candidate scores are computed in shared batched operations, with no autoregressive dependency across output characters and no encoder rerun per candidate. Dense attention remains quadratic in source length. Local-window or compressed-byte variants are subsequent measured comparisons, not savings implied by a mask or smaller parameter count.

## First pretraining comparison

Use one architecture, tokenizer, source corpus and downstream adaptation recipe. Train from random initialization. Keep a no-pretraining task-training control. Compare three pretraining objectives:

| Arm | Pretraining | Question |
|---|---|---|
| A | Ordinary MLM | Does general contextual denoising give the required representations? |
| B | ELECTRA-style RTD | Does dense contextual discrimination help at comparable total training compute? |
| C | RTD plus source-supported relation recovery and identity-consistent views | Does explicitly learning binding transfer beyond token plausibility? |

Initially use AdamW for all arms. Compare structural coordinates with1D positions only after determining whether the targeted objective helps; test NorMuon after that. This avoids attributing a combined optimizer/data/architecture change to the wrong mechanism. A direct task-only/output-only arm is also a useful falsifier of the claim that a distinct pretraining stage is necessary.

The first corpus should combine existing admitted English training sources with newly generated variable-binding scenes whose complete latent state is known. Existing4,000-row evidence data supplies graph labels, but uses earlier/later aliases and has zero positive NONE examples. Repeating it alone does not meet the proposed curriculum. Add arbitrary names, shuffled mention order and source-valid counterfactuals; reserve whole compositions and surface-form families before training. No development, locked, sealed or private messages enter the pretraining pool.

Start with a short fixed token budget, then extend only a promising branch from its stable checkpoint. Record total FLOPs or measured training time including the corruption generator, raw source exposure, actual scored targets and downstream adaptation. Masking a reconstruction loss does not eliminate encoder computation. Exact operational actions, occurrence binding, copy correctness and unfamiliar-composition transfer decide whether to scale; pretraining loss alone does not.

The deployment comparison remains batch-one laptop CPU inference with measured p50/p95, package size and memory. A GPU training win is not a CPU runtime win. Finalists must subsequently face the existing strong reference models and untouched evaluations under the same product contract.

## Why this supersedes the latest branch

V11 updated25,966 parameters on frozen encoder features. Its targeted training actions improved28/80→42/80, but mixed old/current joint success was only4/32, unchanged by shuffling the links. Even oracle anchors/spans gave only3/32 mixed successes. These results reject the claim that this run learned reliable binding. They do not prove that the frozen representation lacks the information, or that a fully pretrained encoder cannot learn it.

The new priority is therefore learning the representation and testing its transfer. No new pretraining arm described here has run yet. V11 and its CPU branch measurements remain separate recorded evidence; none is a SOTA or production result.

Research performed2026-09-19. Primary papers and official code were consulted; the supplied blog's empirical claims are attributed to its author. The installed Firecrawl CLI lacked the paper-index subcommand, so discovery used its general search plus the native web tool, followed by primary-source inspection. Public research code was cloned for reading only, under ignored artifacts; it was not executed.
