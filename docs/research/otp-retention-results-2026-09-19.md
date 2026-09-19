# Purpose and boundary retention: V6b results

**None of the three retention interventions passes every prospective gate.** Purpose retention repairs generated-development errors but gives back some natural-development gains. Boundary supervision recovers most missing proposals in the old-data control; the combined losses recover all of them. These are useful, distinct effects, but they do not establish a deployment winner. The [compact evidence](../../research/otp_specialist/evidence/encoder-retention-v6b-results.json) binds the protocol, all eight checkpoints and the independent audits.

The [prospective V6b protocol](../../research/otp_specialist/experiments/encoder_retention_v6b.json) crosses purpose KL and boundary CE with two auxiliary-data arms. Every model restarts from the original Ettin V2 checkpoint. It updates the last two encoder blocks and original purpose/status head: 1,132,299 parameters in 18 tensors, with the other 49 tensors unchanged. There is no new inference architecture. Every arm uses the same 4,000 common replay rows, representing 1,000 four-view groups, plus its fixed 79-row old-data or audited-teacher cohort. The teacher annotations remain incomplete; only their annotated spans receive supervision.

Each model completes 1,000 updates with 12 common and four auxiliary documents per update. Original purpose CE plus 0.25 status CE retains its span-mean, then 16-document-mean reduction. Purpose retention uses detached logits from that arm's frozen historical strong head, temperature 2 and the temperature-squared factor 4. Boundary retention uses the original byte weights `[0.15, 1, 1, 1, 1]` and a valid-byte-count denominator. Both additional losses have coefficient 1 and average over the 12 common documents, including zero for empty cases; neither uses auxiliary rows. Student features are recomputed online, and KL reuses the existing task-loss dropout logits. These loss scales therefore differ from the 16-document task mean by design.

All eight fixed finals completed before any new development inference. Their training loops used 436.6 seconds against the shared 1,200-second cap. This is execution-budget accounting, not a CPU inference benchmark.

The table reports exact source-value-set actions at the unchanged threshold 0.5. Returning one correct code while missing another is an error. “Natural” is the reused 120-message authored development fixture, not private inbox mail; “controlled” is the 400-row evidence fixture. All 12,992 new prediction attempts completed, with no processing failures.

| Retention | Auxiliary data | Natural /120 | V2 /1,024 | Controlled /400 | Mechanism /80 | Natural wrong nonempty actions | Controlled proposal recall |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| None | Old control | 85 | 988 | 183 | 35 | 23 | 143/151 |
| None | Audited teacher | 98 | 992 | 227 | 35 | 15 | 151/151 |
| Purpose KL | Old control | 85 | 988 | 184 | 34 | 22 | 144/151 |
| Purpose KL | Audited teacher | 96 | 1,004 | 210 | 36 | 17 | 151/151 |
| Boundary CE | Old control | 83 | 999 | 201 | 35 | 22 | 149/151 |
| Boundary CE | Audited teacher | 96 | 994 | 223 | 36 | 16 | 151/151 |
| Both | Old control | 87 | 988 | 188 | 33 | 22 | 151/151 |
| Both | Audited teacher | 96 | 1,003 | 209 | 37 | 17 | 151/151 |

Purpose KL on the teacher arm fixes 12 V2 actions without introducing a new error there: 992→1,004. On natural development it fixes two and breaks four, yielding 98→96. On controlled development it fixes six and breaks 23, yielding 227→210. This supports a specific retention effect rather than a general improvement. All three active teacher profiles fall from 60 to 58 correct positive natural actions out of 72; their no-code false positives remain 10/48. Returning fewer wrong values on one distribution does not establish safer decisions across the others.

Boundary CE recovers six of the old control's eight missing controlled proposals, 143→149/151. The combined loss reaches 151/151, but only 188/400 exact actions. Thus recovering candidate intervals does not resolve their purpose or currentness. Natural and V2 proposal recall is 1.0 for all eight models; mechanism recall stays 66/68. Even where recall is unchanged, confidence or proposal intervals can change. Frozen boundary-head weights do not freeze outputs when encoder states change.

Every failed gate is listed below. Unlisted quality and proposal gates pass; processing and integrity checks also pass. The contemporary no-retention row is a factorial control, explicitly ineligible for intervention selection.

| Profile | Failed prospective gates |
| --- | --- |
| None, control only | Teacher V2 992 < 1,000; old controlled proposal recall 143/151 < 151/151 |
| Purpose KL | Teacher natural actions 96 < 98; positive actions 58 < 60; wrong nonempty actions 17 > 15; old controlled proposal recall 144/151 < 151/151 |
| Boundary CE | Teacher natural actions 96 < 98; positive actions 58 < 60; wrong nonempty actions 16 > 15; teacher V2 994 < 1,000; old controlled proposal recall 149/151 < 151/151 |
| Both | Teacher natural actions 96 < 98; positive actions 58 < 60; wrong nonempty actions 17 > 15 |

The factorial contrasts below use the newly trained deterministic no-retention models, never historical V5 as the zero cell. For purpose A and boundary B, the purpose contrast is `((A−none)+(AB−B))/2`, the boundary contrast is `((B−none)+(AB−A))/2`, and interaction is `AB−A−B+none`. Units are exact-action counts, with larger values better.

| Auxiliary data | Dataset | Purpose contrast | Boundary contrast | Interaction |
| --- | --- | ---: | ---: | ---: |
| Old control | Natural | +2 | 0 | +4 |
| Old control | V2 | −5.5 | +5.5 | −11 |
| Old control | Controlled | −6 | +11 | −14 |
| Old control | Mechanism | −1.5 | −0.5 | −1 |
| Audited teacher | Natural | −1 | −1 | +2 |
| Audited teacher | V2 | +10.5 | +0.5 | −3 |
| Audited teacher | Controlled | −15.5 | −2.5 | +3 |
| Audited teacher | Mechanism | +1 | +1 | 0 |

These are descriptive one-seed contrasts on repeatedly used development data with correlated views. They do not establish significance or beneficial interaction. The two auxiliary cohorts differ in language, labels and span counts, while their historical anchors already contain different auxiliary knowledge and target entropy. Within-arm loss contrasts have a cleaner interpretation than attributing the entire between-arm difference to new teacher prose.

The original V6 attempt remains a failure. Its inactive-loss canary could not replay historical V5 weights exactly, with maximum weight difference 9.09e-7. A separately registered 24-call forward/backward diagnostic, without optimizer updates, found that even repeated legacy calls differed in gradients despite matching losses and RNG states: 0/30 pairwise gradient comparisons were exact under default execution, versus 30/30 under strict deterministic execution. This establishes numerical nondeterminism in that tested path without isolating a particular kernel. The [diagnostic evidence](../../research/otp_specialist/evidence/encoder-retention-v6-reproducibility-diagnostic.json) preserves both modes and the original failed gate.

V6b prospectively introduced strict deterministic execution and new contemporary controls. Its direct-base and inactive-extension canaries match all 67 final tensors, all four losses, order and initial/final hashes exactly in both arms. All ten canary models completed 40 updates; independent file/CPU audits checked actual weights, sources, anchors and loss-gradient paths. The full audit checked all eight final checkpoints: 18 updated tensors, 49 frozen tensors, original initialization, 1,000 updates, exposure and determinism in each. The two historical anchors retain their other 61 tensors exactly. No tolerance was relaxed to rescue the failed historical replay.

The independent prediction recount verifies 12,992 new rows, 8,120 historical rows, 40,362 new source entries, 1,992 family/tag slices and 360 comparison slices, plus the aggregate gates and factorial contrasts. Source entries are repeated spans/proposals, not independent examples. The first recount stopped before counting because the historical evaluation wrapper had since changed. The corrected audit binds its exact archived Git source and the previously frozen source audit. That limited provenance fix changed no model, prediction, metric or gate; the first script and failure remain preserved. Audit SHA-256 digests are recorded in the compact evidence; the successful raw recount is `c80b90d08605020157ed0055aa13de17a693dd3235f98816c5692d97de0e7826`.

The decision is to retain these negative and targeted results without adopting a profile. No new holdout, calibration, quantization or CPU measurement was performed. A separate [128-attempt unpaired Bedrock expansion](../../research/otp_specialist/experiments/bedrock_render_expansion_v6.json) is prospectively declared but remains unlaunched and unadmitted at this report's freeze. Training on the complete 1,024-token sources of the existing 4,000-row controlled corpus also remains unrun, despite established feasibility. Neither is evidence of improvement; no dose-response or interpolation run is scheduled.
