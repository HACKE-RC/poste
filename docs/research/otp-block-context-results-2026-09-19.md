# Independent blocks improve one binding slice but regress overall

Source-defined block encoding produces the first substantial gain on the viewed purpose-composition swaps: **55/148 direct and 65/148 composed**, compared with **0/148** for both matched full-context models. It also loses training fit and wording transfer. **Neither arm advances.** The improvement concerns this controlled binding slice; it does not establish a complete architecture for ordinary email.

## Matched intervention

The [registered protocol](../../research/otp_specialist/experiments/block_context_training_v1.json) retains the same 17,193,498 parameters, capacity checkpoint, tokenizer, frozen 14-view batches, optimizer, learning rates and 1,000-update schedule as the preceding full-context experiment. Both direct and composed arms keep their respective decision-link loss; role-invariance weight remains zero.

Only the encoder context changes. Punctuation/newlines and a 128-token cap partition the original token sequence without gold annotations. Blocks receive separate BOS/EOS tokens and local positions, execute in parallel through the shared encoder, and scatter their states back to the original source grid. Existing heads can compare distant blocks. No explicit global block-order feature enters the relation heads. The full-source byte convolution remains, so semantic-block independence does not imply independence of every boundary feature or final action.

Before adaptation, block direct/composed score only **101/512 and 73/512** training role-flip pairs, **15/128 and 9/128** held pairs, and zero prior composition or wording swaps. Changing the context of pretrained weights does not preserve their previous task quality automatically.

## Actual predictions after training

| Metric | Full direct | Block direct | Full composed | Block composed |
|---|---:|---:|---:|---:|
| Training role-flip pairs, both occurrence actions correct |512/512|353/512|512/512|441/512|
| Held role-flip pairs, both occurrence actions correct |69/128|32/128|17/128|0/128|
| Held actionable messages, exact values |110/196|50/196|27/196|0/196|
| Held no-action messages with false accepts |62/700|19/700|6/700|0/700|
| Held prose with false code boundaries |6/128|33/128|6/128|37/128|
| Prior training, both-state status swaps |558/558|173/558|558/558|473/558|
| Prior composition, both-state status swaps |0/148|55/148|0/148|65/148|
| Prior wording, both-state status swaps |29/150|4/150|14/150|1/150|

Composition gains are 55 and 65 paired wins, with no losses against the respective full-context models. Requiring both states under both value-renamed views leaves **11/74 direct and 31/74 composed** composition roots correct. The gains are therefore not equivalent to solving all views of those roots.

For held role flips, block direct wins 11 but loses 48 pairs; block composed wins none and loses 17. On prior wording swaps, direct wins two and loses 27; composed wins none and loses 13. Block composed accepts nothing on the new contextual held set: its 700/896 exact actions are precisely the 700 no-action messages. That is abstention, not successful contextual extraction.

Both trained arms pass processing integrity and suppress all 512 training prose boundaries. Both fail the five other quality requirements: training role flips, held role flips, held prose boundaries, prior training swaps and prior composition swaps. No prose source yields an accepted action; the boundary requirement remains a separate, stricter gate.

## What the saved primitives show

These diagnostics use gold source nodes after the source-only forward. They cannot satisfy an actual-prediction gate. Unary correctness is recounted from saved predictions; primitive relation counts below aggregate saved per-row counters. Raw logits for every primitive pair were not retained.

On composition, block-composed purpose is **1,024/1,024** and evidence status **1,104/1,104**, as in the full-context control. False gold-node ownership links fall **823→505**, evidence-to-referent links **857→93**, and same-request links **294→9**. False composed code-to-evidence links fall **947→508**, while correct links increase **1,023→1,024**. This supports a link-specific improvement with substantial remaining overlinking. Gold-node both-state correctness is 68/148, compared with actual 65/148; perfect node detection alone does not solve the remaining failures.

The prior wording failure has a different pattern. Block-composed ownership recall falls **673→283/1,024** and evidence-to-referent recall **959→208/1,168**, even while same-request recall improves **1,394→1,663/1,664**. Purpose stays perfect and evidence-status accuracy is essentially unchanged (**918→919/1,136**). Correct composed links collapse **588→41/1,024**. Thus stronger identity matching does not rescue the missing local ownership and evidence relations.

The new contextual held set also changes names and values. There, all three primitive recalls fall: ownership **926→326/1,536**, evidence-to-referent **1,410→391/1,716**, and same-request **505→25/2,208**. Evidence-status correctness improves slightly, **1,447→1,488/1,668**. This again locates an important deficit in relations, without proving a single internal cause.

## Accounting and limits

The independent recount verified **30,208/30,208 actual predictions**, zero errors, both 1,000-attempt/1,000-completion traces, identical matched source order and learning-rate schedules, 11 input hashes, 116 output hashes and 28 archived source hashes. CPU file inspection found both finals finite, with the same 81 state tensors and model configuration as the parent; all 81 tensors changed. Initial identity is bound by the parent hash and the strict loader equality assertion, not by a separately exported initial-state artifact.

Each trained arm consumes **14,000 sources and 865,566 full-source tokens**. Block execution uses **91,194 sequences, 1,019,954 active encoder tokens and 2,031,960 padded positions**. The additional **154,388 special tokens** increase active-token work by 17.8%. Full-context padded work was not recorded in the historical trace, so this is not an equal-FLOP comparison. Training-loop times are 67.38 and 85.28 seconds; these are not inference benchmarks. The final scheduled optimizer call has zero learning rates. No CPU model inference occurred.

This remains a one-seed, repeatedly viewed, limited authored-language experiment with explicit named referents. Order-only references, implicit ownership and ordinary alias-free mail remain unresolved. The block result supports testing semantic locality further, while its fit and relation-transfer regressions rule out adoption of this implementation.

[Compact evidence](../../research/otp_specialist/evidence/block-context-training-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/block-context-training-v1-independent-recount.json), SHA256 `d4d75c0bc2daa2065fecf5ce2d65f22e38708a55888c1b3618216a56ec2bb6d4`. Run completion SHA256: `ffb1f3024dc8c4d0a2247aeec14470f5ebb1a4e5d970bb435e29ff8963e73bf5`.
