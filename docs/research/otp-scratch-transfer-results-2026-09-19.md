# Scratch pretraining fits the examples but fails on fresh values

Both scratch models reached **128/128 exact training actions**, but replacing only opaque code values reduced this to **67/128 for output-only training and 65/128 for relational training**. This identifies value sensitivity in the learned decision, not a benchmark win or reliable transfer.

The fresh-value output-only model still proposed all256 gold occurrences. Even with gold intervals, purpose accuracy fell256→204/256 and status256→160/256; the relational model fell to185/256 and159/256. Thus missed extraction alone cannot explain the failure. The intervention also changes BPE segmentation and positions, so it does not identify which internal path memorized the values.

## Fixed experiment and complete accounting

Two models shared random initialization, seed17, tokenizer and400 updates of16 views:64 programs and their renamed partners, repeated50 times,406,500 source tokens per arm. AdamW used learning rate0.001. Both optimized byte-boundary, purpose and status CE; the relational arm added link BCE and0.1-weighted correspondence JS. Final checkpoints preceded scoring. GPU training took10.45 and11.80 seconds under concurrent independent work, not an isolated throughput measurement.

The six-layer128-wide RMSNorm/SwiGLU encoder has **2,314,064 parameters on the inference path**, plus16,513 auxiliary relation parameters present in both saved2,330,577-parameter models. The vocabulary capacity is8,192, but this tiny training corpus produced only806 lexical entries plus3 reserved IDs. Maximum sequence length rose from87 training tokens to184 development tokens: unfamiliar names and wording change tokenization as well as semantics.

The initial canary scored all384 source views across two models and train/development splits, with zero errors. Both passed training-fit gates, including256/256 gold purpose/status labels. Relational training fit all224 event target sets. On the64 exploratory development views, exact actions were15/64 versus17/64; requiring both views of a program gave5/32 versus3/32. There is no consistent transfer advantage.

The CUDA probe scored **all2,304 source views and2,304 separate oracle diagnostics**, with zero errors or optimizer updates. Each condition reused64 training programs with two views per model: correlated interventions, not fresh benchmark examples. Source-only prediction and gold diagnostics shared each encoder pass.

| Changed source factor | Output-only exact actions /128 | Relational /128 |
|---|---:|---:|
| None: original actions reproduced | 128 | 128 |
| Fresh values only | 67 | 65 |
| Reassigned training-pool names | 128 | 128 |
| Unseen development-pool names | 125 | 116 |
| Fresh values + training-pool names | 68 | 66 |
| Fresh values + development-pool names | 65 | 61 |
| Issuance wording only | 102 | 97 |
| Event wording only | 106 | 119 |
| Subject only | 128 | 128 |

## Consequence

Finite paired renamings and perfect relation training fit did not produce fresh-value invariance. *Matching the Blanks* motivates suppressing entity-spelling shortcuts, but uses supplied entity annotations; it does not justify oracle masking at inference. [Primary paper](https://aclanthology.org/P19-1279.pdf). Incidence-based attention offers a separate identity-matching bias, while Abstractors separate relational messages from object content. Neither establishes a solution for these email failures. [Abstract symbols](https://arxiv.org/html/2310.09753v2), [Abstractors](https://arxiv.org/html/2304.00195v3).

Commit`ff740a1` implements a controlled readout: semantic classification uses aligned encoder features instead of restored raw-byte features, preserving the byte extractor and parameter count. Three CUDA parity/gradient/reload tests pass. Encoder inputs still contain values. A separate follow-up compares fresh training values under both readouts. **No v2 results are included here.** Whole-lexeme equality routing remains unrun; there is no adoption or SOTA claim.

Full checkpoint, source, tokenizer and output hashes are in [compact evidence](../../research/otp_specialist/evidence/scratch-pretraining-v1-results.json). The report rechecks2,688 source evaluations and2,688 separately counted oracle views across both completed stages. One subsequently extended source file is bound to its original`19b57c7` Git blob; frozen outputs remain unchanged. No existing development emails, locked/sealed cases or private mail entered these programs.
