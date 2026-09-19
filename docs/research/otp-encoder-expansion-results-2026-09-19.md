# Reviewed teacher-data expansion: V7 results

**Neither expanded-data model passes the prospective advancement gates.** Adding 73 reviewed nonempty messages improves the V2 development score, but both expanded models finish at 96/120 natural actions. The corresponding old-data controls score 98 and 96. Natural positive coverage and wrong nonempty actions also miss their required floors. The [compact evidence](../../research/otp_specialist/evidence/encoder-expansion-v7-results.json) binds all four checkpoints, the protocol, source hashes and independent audits; no model advances or enters production.

The [V7 protocol](../../research/otp_specialist/experiments/encoder_expansion_v7.json) crossed old79 versus expanded152 auxiliary messages with no retention versus combined purpose KL and boundary CE. Every cell restarted from the same original Ettin V2 checkpoint. It trained the last two encoder blocks and original span/purpose/status head: 1,132,299 parameters in 18 tensors, with 49 tensors frozen. Full source text, tokenization, source-copy decoding and the original head were preserved.

Each cell used 1,000 updates, a batch of 12 common replay documents plus four auxiliary documents, head learning rate 0.001 and encoder learning rate 0.00001. The task loss stayed purpose CE plus 0.25 status CE, averaged over annotated spans per document and then over 16 documents. Combined retention used coefficient 1 for each term, purpose temperature 2 with its squared-temperature factor, and the original byte class weights. Both retention terms used only the same 12 common documents. Both data arms used the same frozen strong-teacher purpose anchor. Student encoder features were recomputed online; incomplete auxiliary annotations supplied no unlabeled negatives or boundary targets.

All four final models completed before development evaluation. They performed **4,000 optimizer updates in 211.19 training-loop seconds**, below the shared 1,200-second cap. These seconds describe execution-budget use, not CPU inference latency. Four preliminary execution canaries added 16 training-only updates and were never evaluated as quality candidates.

The table reports exact distinct-source-value-set actions at the unchanged threshold 0.5, with the existing 512-token windows and 64-token overlap. A partially correct multiple-code output is wrong. Natural development is a reused authored fixture, not a sample of private inbox mail. V2 uses the established first 1,024 rows of its 8,000-row development file.

| Retention | Auxiliary messages | Natural /120 | V2 /1,024 | Controlled /400 | Mechanism /80 | Natural positive actions /72 | Natural wrong nonempty | Natural no-code FP /48 |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| None | Old79 | 98 | 992 | 227 | 35 | 60 | 15 | 10 |
| None | Expanded152 | 96 | 1,006 | 227 | 35 | 56 | 17 | 8 |
| Both | Old79 | 96 | 1,003 | 209 | 37 | 58 | 17 | 10 |
| Both | Expanded152 | 96 | 1,007 | 227 | 36 | 57 | 18 | 9 |

The paired counts below compare expanded152 against the matching newly trained old79 control. A win means only the expanded model has the correct complete action; a loss means only the control is correct. All failures remain in the denominator; none occurred.

| Retention | Dataset | Wins | Losses | Net action difference |
| --- | --- | ---: | ---: | ---: |
| None | Natural | 4 | 6 | −2 |
| None | V2 | 15 | 1 | +14 |
| None | Controlled | 7 | 7 | 0 |
| None | Mechanism | 3 | 3 | 0 |
| Both | Natural | 3 | 3 | 0 |
| Both | V2 | 4 | 0 | +4 |
| Both | Controlled | 26 | 8 | +18 |
| Both | Mechanism | 2 | 3 | −1 |

The expansion repairs generated-development errors, particularly alongside retention, without improving the targeted natural-action result. Natural wrong nonempty actions increase in both profiles even as no-code false positives decrease. Positive-action accuracy falls from 60 to 56 without retention and from 58 to 57 with retention. These changes show why an aggregate negative-message improvement is insufficient for this task.

All four models retain proposal recall of 1.0 on natural, V2 and controlled development. Mechanism proposal recall improves from 66/68 distinct eligible values in each old79 control to 67/68 in each expanded model. This proposal measure checks exact source values; it does not establish complete action correctness or unchanged candidate intervals and confidence. The audit separately checks source intervals, confidence drift and paired actions.

Each expanded model fails exactly five registered gates:

| Gate | Required | Expanded, no retention | Expanded, both |
| --- | --- | ---: | ---: |
| Natural exact actions | At least 102/120 | 96 | 96 |
| Natural correct positive actions | At least 60/72 | 56 | 57 |
| Natural wrong nonempty actions | At most 15 | 17 | 18 |
| Net natural wins against own control | At least +4 | −2 | 0 |
| Wrong nonempty versus own control | No increase | 17 versus 15 | 18 versus 17 |

Every other advancement gate passes: natural no-code false positives are at most 10 and no worse than the respective control; V2, controlled and mechanism action floors are met; proposal floors hold for both arms on every dataset; and processing, source and training-integrity checks pass. Neither profile is selected. The predeclared tie-break therefore has no effect.

The four-cell contrasts use `a=none/old79`, `b=none/expanded152`, `c=both/old79`, `d=both/expanded152`. The data contrast is `((b−a)+(d−c))/2`, retention contrast is `((c−a)+(d−b))/2`, and interaction is `d−c−b+a`. These are descriptive action counts from one seed and correlated, repeatedly used development views.

| Dataset | Data contrast | Retention contrast | Interaction |
| --- | ---: | ---: | ---: |
| Natural | −1 | −1 | +2 |
| V2 | +9 | +6 | −10 |
| Controlled | +9 | −9 | +18 |
| Mechanism | −0.5 | +1.5 | −1 |

The data comparison changes supervision composition and repetition as well as prose. The new source collection contained 84 model-agreed rows; independent review accepted 83 labels and 70 sets of labels plus rationales. A prospectively declared CE-only view retained all 83 label-valid rows. Thirteen inadequate rationales were never used as evidence targets, one semantic ambiguity remained quarantined, and no labels or completeness flags were repaired. Excluding the ten empty rows left 73 new messages with 97 annotated spans; they were appended to the unchanged old79 with 115 spans, giving 152 messages and 212 spans.

Every model saw 4,000 auxiliary-document exposures. In the old79 controls each row appears 50–51 times. In expanded152 each appears 26–27 times: 2,075 exposures go to old79 and 1,925 to new73. The common replay stays fixed at 4,000 rows, each visited three times, including its 28 empty rows. Under the per-document loss, current-status auxiliary mass falls from 2,582.5 to 2,420 units, old-status mass rises from 582 to 726, and unresolved-status mass rises from 177.5 to 276. Thus this study does not isolate language diversity, dataset size or class priors individually.

The reviewed additions remain short model-written texts: at most 177 tokens, versus 186 for old79 and 203 for common replay. They add no long-context, same-value repetition or `other`-purpose cases. Source review establishes support for the annotations, not representativeness of inbox language. The result does not rule out broader or better targeted supervision; it rejects this particular expansion as an advancement under the fixed recipe and gates.

Both execution-canary old79 controls reproduce the corresponding V6b checkpoints in all 67 tensors and all four losses exactly. Both full old79 controls also reproduce all 67 tensors and all 1,000 losses, components, source IDs and schedules exactly. An independent artifact audit checks the actual 18 changed and 49 frozen tensors in every cell, original initialization, the shared anchor, deterministic flags and input/source closures. This establishes that the historical controls were reproduced rather than substituted into the new four-cell comparison.

The separate raw-prediction audit verifies all **6,496 new rows, 4,872 frozen strong rows and 3,248 relevant V6b rows**. It checks 20,174 new exact-source entries and 996 new family/tag slices, plus 25,234 historical entries and 1,245 historical slices. Source entries include repeated spans and proposals; they are not independent messages. All 16 new summaries, historical and matched comparisons, short/long slices, factorial terms and advancement gates agree. Model, source, tokenizer, input and output hashes match before and after. The old frozen evaluation wrapper is verified against its archived audited bytes rather than falsely required to equal the newer wrapper.

The full training audit is `92a303e19661aef7917ce1b32deb50f8d7cd884035b6b1e802860e11676549b8`; the raw recount is `46ac1213f70f4a187dce6e1c33e3e99f5c09ec04a3d0d34901911331fa781375`. The compact evidence records artifact paths, checkpoint hashes and implementation commits. No model was invoked by either independent audit.

This is a negative advancement result with useful retention and generated-data effects. It supplies no new holdout, significance, calibration, CPU, export or quantization result, and no architecture or production adoption. The fixed status-CE weight remains 0.25; an end-to-end status-weight comparison or learning from existing complete long contexts would be separate prospective studies, not outcomes of V7.
