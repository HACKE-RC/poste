# Joint extraction learns training bindings but fails compositional transfer

The new **17,193,498-parameter** model solves the training binding task:558/558 counterfactual request-swap pairs and2,048/2,048 occurrence-exact actions. It **fails the declared transfer gate**:0/148 composition pairs and46/150 wording pairs. This establishes trainability of this architecture package, not a usable model or state of the art.

## Model and executed recipe

The [implemented architecture](otp-source-graph-design-2026-09-19.md) uses the original pretrained Ettin encoder, verified tensor-for-tensor against pinned upstream weights. It adds396,058 parameters for exact byte boundaries and source-grid heads; the original pooled status classifier is removed. All16,797,440 encoder parameters train jointly. Only source tensors enter a forward pass. Predicted evidence spans and predicted code→evidence links determine each code's status; gold spans are reserved for losses and separately named diagnostics.

The [prospective protocol](../../research/otp_specialist/experiments/joint_graph_capacity_v1.json) fixes1,000 updates,16 views per batch, FP32, AdamW with encoder/head peak learning rates2e-4/1e-3,100-step warmup and linear decay. It reuses the frozen V3 fresh-value source batches, re-tokenized with the pretrained tokenizer. The loop processed1,144,042 source tokens in70.995 seconds on the laptop RTX4070. This includes target construction and logging and is not an inference-latency benchmark. Peak allocated CUDA memory was559,585,792 bytes. No CPU model inference occurred.

The final checkpoint was fixed before evaluation. All3,072 actual source predictions and their same-forward gold-coordinate diagnostics were scored, with zero actual or oracle errors. Corpus, tokenizer, protocol and source-file hashes remained unchanged.

## Results

| Metric | Training | Held composition | Held wording |
|---|---:|---:|---:|
| Occurrence-exact action messages |2,048/2,048|358/512|430/512|
| Actionable exact actions, UI value-deduplicated |520/520|25/178|97/144|
| False-accept messages among no-action sources |0/1,528|0/334|35/368|
| Exact code occurrences recovered |4,096/4,096|1,024/1,024|1,012/1,024|
| Correct code purpose, at gold nodes |4,096/4,096|1,024/1,024|1,024/1,024|
| Correct evidence status, at gold nodes |4,360/4,360|1,104/1,104|943/1,136|
| Both-state status-correct swaps, actual source proposals |558/558|0/148|46/150|
| All four views status-correct, swap roots |279/279|0/74|19/75|

The UI actionable metric can count a repeated value as correct despite choosing a wrong occurrence. It is kept separate from occurrence-exact extraction. Paired states and renamings are correlated observations; there are279/74/75 swap roots, not558/148/150 independent roots. Zero observed false accepts is not a statistical upper bound on unseen inbox risk.

The preceding scratch V5 models achieved zero complete training swap pairs. The new package changes initialization, parameter count, architecture and supervision together; the gain does not isolate any one cause. A later matched pretrained direct-output baseline remains necessary.

## The remaining failure is excessive links

Composition recovers every gold code and evidence span and classifies purpose/evidence status correctly. Even when the decoder is supplied gold nodes for diagnosis, however, it predicts1,894 code→evidence links:1,006 correct out of1,024 gold links. Recall is98.24%, but precision is53.12%. With its own predicted nodes, it emits2,793 links with the same1,006 correct, reducing precision to36.02%.

Many codes therefore link to competing current and invalid evidence and become unresolved. Supplying **gold edges** restores all1,024 composition statuses and148/148 swap pairs; supplying only gold nodes does not. This is a diagnostic intervention, not a product result. The failure is not solved by recovering additional boundaries, and lowering an acceptance threshold would not establish correct binding.

Wording has a different mixture: source code→evidence precision is99.74%, but recall is75.39%, while evidence-status accuracy also falls. More diverse language and relational training are needed; treating both splits as one generic accuracy deficit would conceal these different errors.

## Decision and evidence

Keep the architecture as a trainable research candidate, with the generalization gate failed and CPU work deferred. The next substantive branch is [structured semantic pretraining](otp-semantic-pretraining-research-2026-09-19.md) using broader source text and explicit relations, with a [public-data adapter and annotation audit](otp-structured-pretraining-data-2026-09-19.md). Unlabelled public relationships remain unknown, not fabricated negative links. The frozen names-only diagnostic separately checks whether changing request identities breaks the learned training behavior.

The [machine-readable result](../../research/otp_specialist/evidence/joint-graph-capacity-v1-results.json) includes source hashes and complete counters. The [full run](../../research/otp_specialist/runs/joint-graph-capacity-v1/completion.json) is local and ignored by Git. Completion SHA256:`edd034c802651a14daa27dd76f13102f21384dba62d4d33c6c16a502575ead2d`; final checkpoint:`15916d8a058b8218faaa877b5b5e870f3c0a8730e3fc2830b33122a889bf496a`.

## Fixed-checkpoint names probe

The [prospectively specified names-only probe](../../research/otp_specialist/experiments/joint_graph_identity_probe_v1.json) reused64 training roots with both states and both renamed views. It replaced request names with a pool absent from this graph's task-training aliases, leaving code values, wording and semantic targets fixed. Those names may have appeared in Ettin pretraining. The model was not updated.

Both original and changed-name conditions scored256/256 exact actions,60/60 actionable actions, zero false accepts,512/512 candidate purpose/status decisions and68/68 complete target-swap pairs. Both also scored256/256 on the conjunction of exact code boundaries, purposes, statuses and exact code→evidence edges. The auxiliary graph was less robust: referent recall fell from944/944 to916/944 and same-request edge recall from768/768 to710/768. This is successful task transfer across these names, not perfect full-graph transfer or evidence about unseen languages.

All512 source views and same-forward diagnostics were scored with zero errors in32 CUDA forwards. [Probe completion](../../research/otp_specialist/runs/joint-graph-identity-v1/completion.json) SHA256:`5b89e46c1a93bbecee37d92f6569c4c79762fe3f2144d424f6ece125e85eeece`. The result narrows the next question: why changing purpose combinations breaks bindings that survive new request names. The unrelated-purpose intervention is a causal diagnostic of that hypothesis, not another training or benchmark-selection pass.


## Unrelated-purpose intervention isolates a context shortcut

The [registered purpose intervention](../../research/otp_specialist/experiments/joint_graph_purpose_intervention_v1.json) kept the same final checkpoint and all 512 composition sources. For each source and each of its two target codes, it changed only the **other request's purpose phrase** to the target purpose: 1,024 edited sources plus 512 original sources. Target code values, names, purposes, statuses and governing evidence remained unchanged. All 1,024 edits also preserved token count, target-code and true-evidence token positions/strings, and every input token outside the edited phrase. There were no exclusions or model updates.

| Unchanged-target metric | Original | Other purpose equalized |
|---|---:|---:|
| Exact code recovered |1,024/1,024|1,024/1,024|
| Correct purpose |1,024/1,024|1,024/1,024|
| Correct composed status |386/1,024|1,024/1,024|
| Exact governing evidence set |108/1,024|1,024/1,024|
| Proposal + purpose + status + exact-edge conjunction |108/1,024|1,024/1,024|
| Complete four-view target groups, same conjunction |5/256|256/256|

There were 638 target-status wins and 916 exact-edge wins, with zero losses. Within the fixed target-swap subset, strict both-state target correctness rose from 2/296 to 296/296, and complete four-view target groups from 0/148 to 148/148. These target-specific groups differ from the earlier whole-message two-candidate swap metric. Four views and two target edits per source root are correlated.

The raw link scores identify the change more precisely. Among 968 **unchanged false code/evidence pairs**, 717 were incorrectly accepted before the edit and zero afterward: all 717 crossed the fixed rejection threshold. Their mean AND score, `min(HH, TT)`, fell by 13.437 logits. Their own code/evidence text and token endpoints did not change. True links rose from 1,006/1,024 to 1,024/1,024. A separate 216 false pairs involved inline evidence whose own purpose text changed; 171 accepted links disappeared there, but that subset cannot establish dependence on context outside the pair. Margins without a false competitor remain undefined, including 280 targets without an unchanged false node.

This establishes a concrete functional dependence on unrelated purpose wording in this model and corpus, consistent with a learned purpose-combination shortcut. It does **not** identify a specific internal attention layer or prove that local encoding or a consistency regularizer will fix it. Equalizing purposes also moves the pair toward training combinations. The correct next intervention must preserve sensitivity to genuinely relevant distant evidence, request scope, negation and quotation.

All 1,536 source predictions and same-pass observations completed with zero errors in 96 GPU forwards. An independent stdlib recount reconstructed target metrics from actual proposal/graph arrays and raw logits, verified 3,072 source-exact proposals and rehashed all 30 input and 16 output artifacts. Original predictions matched the main run with zero action or graph changes. This is a target-only causal diagnostic: changing the other code's purpose can legitimately change its eligibility, so it is not a global-action improvement, adoption, natural-email quality or CPU-performance claim.

[Compact evidence](../../research/otp_specialist/evidence/joint-graph-purpose-intervention-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/joint-graph-purpose-intervention-v1-independent-recount.json), SHA256:`ef170c72f303d02f26dea769d2eb813b0dae21364076e8bd57a6ef1f445d11e6`. Probe completion SHA256:`213568f3c9739b9dcbb3c384c099677ee082e6af397ab1b90f4652c14eb9ffd7`.
