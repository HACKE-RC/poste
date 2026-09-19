# Retaining the NLI verifier trades positive actions for more rejection

The matched verifier-initialization experiment is complete. Retaining the native NLI comparison head raises natural exact actions from **96 to 99/120**, but neither arm improves on **56/72** natural positives. It reduces positive correctness on both contextual and composition data, regresses current-role counterfactuals, and introduces 30 V2 development false accepts. The retained head is **not a qualified candidate**.

## What was matched

Both arms use the exact same softmax-NLI encoder, fresh byte/boundary heads, architecture and 17,079,112 trainable parameters. Only the verifier's initial weights differ: random versus its native entailment/neutral/contradiction training. Both train one identical shuffled epoch of 80,000 sources: **2,500 updates ×32**, seed 239. Encoder/byte/verifier learning rates are 2e-5/.001/.0003, with the same warmup/decay and loss reductions. All parameters train; only fixed finals are saved, and both finish before quality evaluation.

The source is encoded once per batch. Each candidate is compared with 11 fixed descriptions: seven purposes and four statuses. Description states receive live shared-encoder gradients, refresh every update, and participate in one backward pass. At evaluation they refresh once after loading the final encoder and remain detached. Only source-predicted byte spans reach actual inference.

The comparison head has **no active dropout**; the inherited `.1` configuration field is metadata after removal of the legacy span classifier. This is a matched retained-versus-fresh comparison, not an isolated comparison against the older flat architecture. Candidate conditioning and the OTP description queries were absent from native NLI training, so retaining weights does not itself establish calibrated OTP semantics.

## Actual actions and paired outcomes

The independent raw recount verifies **7,152/7,152** predictions with zero errors and exact source offsets. All-attempt metrics use fixed 0.5 acceptance and exact distinct-value actions; occurrence diagnostics separately retain duplicate-value positions.

| Diagnostic | Fresh verifier | Retained verifier |
|---|---:|---:|
| Natural exact actions /120 | 96 | **99** |
| Natural positive actions /72 | 56 | 56 |
| Natural no-code false accepts /48 | 8 | **5** |
| Natural wrong nonempty actions | 15 | **12** |
| Contextual exact actions /896 | 432 | **537** |
| Contextual positive actions /196 | **100** | 74 |
| Contextual no-code false accepts /700 | 368 | **237** |
| Composition exact actions /512 | 100 | **165** |
| Composition positive actions /178 | **81** | 44 |
| Composition no-code false accepts /334 | 315 | **213** |
| V2 development exact actions /2,048 | **2,048** | 2,018 |
| V2 development no-code false accepts /969 | **0** | 30 |

Retained versus fresh gives 12 paired wins and 9 losses on natural, 157/52 on contextual, 116/51 on composition, and 0/30 on V2. Natural positive correctness has no net increase. Contextual gains decompose into 131 more correctly rejected negatives but 26 fewer correct positives; composition gains into 102 more correct negatives but 37 fewer correct positives. Both arms reject all 128 standalone prose negatives, so this comparison's total gains are **not** further prose suppression. Both still propose a boundary on every prose source.

The positive regression is not merely a different overall threshold being selected: both use the prospectively fixed 0.5 threshold. The learned scores and proposal inventories differ. No threshold sweep was performed.

## Paired role and validity behavior

| Source-defined paired diagnostic | Fresh | Retained |
|---|---:|---:|
| Current-role flips: both exact occurrence actions /128 | **38** | 25 |
| Current-role flips: both distinct-value actions /128 | **42** | 30 |
| Composition: both-state exact occurrence actions /148 | 2 | **37** |
| Composition: all statuses correct in both states /148 | 0 | 0 |
| Composition: full four-view status-correct roots /74 | 0 | 0 |

Current-role pairs give7 wins and 20 losses: unchanged literals/currentness do not yield more reliable behavior when their purpose changes. On composition, the 37 correct action pairs are a real improvement over 2 and must not be hidden. However, none also has all required status argmax labels correct across both states. A supplemental check requiring correct status only on security-purpose occurrences still yields 0/74 auth/reference pairs and 0/74 reset/transaction pairs for each arm. The retained action successes split 15 and 22 across those two strata.

Across all contextual occurrences, status accuracy improves 391→530/1,536 while purpose accuracy falls 1,281→1,069 and exact proposal recovery falls 1,498→1,416. Composition shows the same tradeoff: status 280→369/1,024, purpose 871→642, recovery 1,012→976. Better unary status totals and more correct action pairs therefore coexist with weaker purpose recognition and failed complete validity decisions. This is not evidence that the requested binding problem is solved.

No graph gold was synthesized for these flat models. Paired tests use stable occurrence IDs, source labels and both semantic states; missing proposals remain failed purpose/status predictions. Correlated views are not independent trials.

## Execution, memory and provenance

The two-step smoke for each arm completes all four updates, with finite positive encoder/verifier/byte-head gradients and 1,045/1,045 queries per arm. Full training completes all **5,000/5,000** updates and 160,000 source-view exposures. Actual checkpoint reads verify 44 encoder, 17 byte-head and 17 verifier tensors, finite finals, and changes in all 78 tensors per arm. Saved initial head tensors and parent encoder/verifier tensors reproduce the recorded initialization digests; there is no full per-arm preupdate tensor export.

Each arm processes the same 3,880,877 active source tokens and 13,039,744 padded source positions, plus 27,500 description rows and **1,244,320 complete comparison queries**. The descriptor padded length is 26. Chunk 128 limits a single verifier call, **not accumulated autograd memory**. Training takes 278.1/295.5 seconds with 2.93/3.80 GB peak allocated memory; these are GPU training records, not inference latency measurements.

Each evaluation processes 3,600 source windows in 226 encoder batches for 3,576 messages, with one cached 11-description refresh. Reported query work is 76,395/70,554. The audit independently reconstructs window and batch counts and checks query counts and completion totals in telemetry; merged predictions do not retain every duplicate window candidate for an independent per-query recount.

The main source/tensor/metric audit checks 104 files and passes. Its original attempt stopped before scoring on JSON serialization of integer `hf_config.id2label` keys; the original script and failure record are preserved. The corrected version canonicalizes only that configuration comparison. No prediction, scoring formula, model, input or threshold changed.

- Run completion: `d7c9a8c649918d6f43c0fbd3f5d92527fa28c4f1d5f1e45dc52818d9be6a312f`.
- Independent recount: `c6bfc5a9f9e118f6ee133029d32cf900531b07a19fe568c4a351952fa32aa03f`.
- Smoke completion: `cdc971d3ade35f4c706175e91762f4a1253fa0bb81d0bd467a608c644302e685`.

Full counts and bindings are in [the evidence record](../../research/otp_specialist/evidence/semantic-verifier-transfer-v1-results.json). The [preceding encoder-transfer report](otp-semantic-otp-transfer-2026-09-19.md) records the same training corpus's 68-family coverage and current-status imbalance. These are one-seed, repeatedly viewed, mostly authored diagnostics; Natural120 is email-like text with partial candidate annotations, not real inbox validation. No locked/provider/private examples, CPU model calls or deployment measurements were used. Subsequent QA pretraining is a separate experiment, with no results included here.
