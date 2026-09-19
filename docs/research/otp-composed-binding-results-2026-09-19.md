# Mandatory typed paths do not fix compositional transfer

The matched path model fits the training graph but **does not improve held binding**. Compared with a directly scored link trained under the same decision-loss recipe, it reduces held current role-flip correctness from **69/128 to 17/128**. It also reduces false accepts, largely by rejecting valid actions. Both trained models remain at **0/148** prior composition status-swap pairs, including the diagnostic supplied with gold source nodes.

## What changed

The [registered experiment](../../research/otp_specialist/experiments/composed_binding_training_v1.json) fixes four conditions: the same initial checkpoint with direct or composed decoding, followed by matched direct and composed continuations. All share the 17,193,498-parameter encoder/graph model. No parameters are added.

Direct decoding accepts a code→evidence link when both endpoint logits pass zero. The composed decoder instead requires a learned path through source referents: code→owner referent, same-request relation, and evidence→referent. Its score is the maximum, over available paths, of the minimum edge score. A referent can relate reflexively to itself; arbitrary transitive closure is not used. Missing or conflicting supported evidence leaves the code unresolved. Actual decoding uses predicted nodes, with no gold identities or spelling rules.

Both trained arms restore the same capacity checkpoint, execute 1,000 updates on identical frozen 14-view batches, and use the same optimizer, schedule and full graph supervision. Both add an equally weighted balanced decision-link loss, applied to their respective direct or composed score. Role-invariance weight is zero. This compares two matched decision packages, not composition against a weaker loss-free control.

## Actual source predictions

| Metric | Initial direct | Initial composed | Trained direct | Trained composed |
|---|---:|---:|---:|---:|
| Train current role-flip pairs, both occurrence actions correct |446/512|445/512|512/512|512/512|
| Held current role-flip pairs, both occurrence actions correct |55/128|13/128|69/128|17/128|
| Held actionable messages, exact UI values |91/196|21/196|110/196|27/196|
| Held no-action messages with false accepts |18/700|0/700|62/700|6/700|
| Held prose with any false code boundary |128/128|128/128|6/128|6/128|
| Prior training, both-state status swaps |558/558|558/558|558/558|558/558|
| Prior composition, both-state status swaps |0/148|2/148|0/148|0/148|
| Prior wording, both-state status swaps |46/150|37/150|29/150|14/150|

On held current role-flip pairs, the trained composed arm wins **1** case and loses **53** against the matched direct arm. On prior wording swaps it wins **3** and loses **18**. Both trained models score all 3,584 contextual training actions and suppress all 512 training prose boundaries. No prose example produces an accepted action in any condition; boundary suppression remains a stricter, separate requirement.

Both trained arms fail the registered held role-flip, held prose-boundary and prior composition gates. The untrained decoder contrast already shows poorer held role transfer with composition, and end-to-end path training does not reverse it.

## Gold nodes do not rescue the links

Actual source predictions and the following oracle are different measurements. The composed oracle receives **gold CODE, REFERENT and EVIDENCE endpoints after the same source forward**, while retaining learned path scores and evidence-status predictions. The direct oracle receives gold code/evidence endpoints and uses its learned direct score.

| Both-state status-swap diagnostic | Initial direct | Initial composed | Trained direct | Trained composed |
|---|---:|---:|---:|---:|
| Prior composition, gold nodes |0/148|2/148|0/148|0/148|
| Prior wording, gold nodes |53/150|43/150|41/150|20/150|

On composition, trained direct predicts 1,978 gold-node links, of which 1,024 are correct. Trained composition predicts 1,970, of which 1,023 are correct, against 1,024 gold links. Thus the learned path still creates **947 false links** even when node boundaries are perfect. Supplying gold edges restores all 1,024 composition candidate statuses for both models; this is an explanatory oracle, not a usable output.

On the new contextual held sources, the composed oracle recovers only **434/1,536** gold links, compared with **1,214/1,536** for direct scoring. Both have zero false links in that oracle slice. Requiring the path therefore loses relevant connections under the combined wording/name/value shift, while still overlinking under held purpose combinations. Merely forcing several globally contextualized primitive decisions into a path has not established compositional independence.

## Accounting and scope

The independent recount verified **30,208/30,208 actual predictions**, zero source-output errors, and both 1,000-attempt/1,000-completion traces. Each trained arm consumed 14,000 sources and 865,566 tokens in the same order. The last registered step has zero learning rates. Training-loop times were 60.72 seconds for direct and 77.06 for composed; these are not inference measurements. No CPU model inference occurred.

The initial direct condition exactly reproduces all **7,552 parsed predictions** from the preceding contextual initial run. All 11 input files, 114 saved outputs and 26 archived source files were rehashed. Oracle status was independently reconstructed from saved links, evidence statuses and composed score matrices, separately from actual proposal status.

This tests an **explicit named-reference synthetic graph**. It is not a complete architecture for ordinary OTP emails without named requests, with implicit ownership, pronouns, quoted conversations or incomplete annotations. There is one seed, limited authored language, and no new primitive-relation or broad semantic pretraining. Preserve this as a negative transfer result; it supports neither adoption nor a state-of-the-art claim.

[Compact evidence](../../research/otp_specialist/evidence/composed-binding-training-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/composed-binding-training-v1-independent-recount.json), SHA256 `aafa0eed4f816b0ac29e50898f9b902fe95a850506bd4f3e72b7c298de484183`. Completion SHA256: `f68b6800030dd508765de244165b81d07cfe0c5370b91b31060309808dbb0baa`.
