# NLI warmup improves abstention, but paired binding still fails

The matched one-epoch OTP transfer test is complete. NLI warmup improves total action accuracy, chiefly by suppressing false accepts. It does **not** improve the stronger current-role counterfactual test, and all three encoders still score **0/148** on both-state composition status correctness. These are one-seed results on repeatedly viewed development data, not deployment evidence.

## Matched experiment and accounting

All three arms start with the same fresh task heads; only the encoder initialization differs: clean pretrained Ettin, uniform-alignment NLI warmup, or softmax-alignment NLI warmup. The NLI verifier is discarded. Each arm trains every encoder/task parameter on the same shuffled 80,000 synthetic sources, exactly once: **2,500 completed updates ×32**, seed 239. All three fixed finals exist before evaluation. There is no checkpoint or threshold selection.

The independent recount checks all **10,728/10,728** source-only predictions, zero errors; all **7,500/7,500** training updates; exact source intervals; native source labels; saved metrics; and source, tokenizer, schedule, checkpoint and archive hashes. CPU tensor reads confirm each initial encoder digest matches its source, the common saved heads match all three initialization records, and all 44 encoder plus 23 task tensors change. There is no separate full preupdate state export for each arm. No model inference was run by the audit.

Each downstream arm sees 3,880,877 active tokens and 13,039,744 padded positions. Training takes 151.2/159.8/161.0 seconds, with 1.18 GB peak allocated memory. NLI arms additionally consumed 96,000 native-label pairs and 3,000 updates each (113.6/121.3 seconds). Downstream exposure is matched; total training compute is not. These measurements are GPU training telemetry, not inference or CPU benchmarks.

## Actual actions

Counts use fixed 0.5 acceptance, exact source copying and distinct-value deduplication. Missing or failed outputs stay in the denominator.

| Diagnostic | Clean encoder | NLI uniform | NLI softmax |
|---|---:|---:|---:|
| Natural exact actions /120 | 88 | **93** | 90 |
| Natural positive actions /72 | 56 | 56 | 56 |
| Natural no-code false accepts /48 | 16 | **11** | 14 |
| Natural wrong nonempty actions | 22 | **16** | 19 |
| Contextual exact actions /896 | 335 | **461** | 446 |
| Contextual positive actions /196 | **110** | 108 | 96 |
| Contextual no-code false accepts /700 | 475 | **347** | 350 |
| Composition exact actions /512 | 107 | **132** | 122 |
| Composition positive actions /178 | 79 | **83** | 81 |
| Composition no-code false accepts /334 | 306 | **285** | 293 |
| V2 development exact actions /2,048 | 2,001 | **2,004** | 2,003 |

Natural positive correctness has no net gain. Uniform versus clean wins 12 messages and loses 7; softmax wins 11 and loses 9. Softmax versus uniform wins 3 and loses 6. All three recover every eligible **value** among their natural proposals, yet produce the wrong final action on at least 27 messages. This proposal metric does not establish exact occurrence coverage.

The contextual total is dominated by 128 standalone prose negatives: false accepts drop **116→0→2**, while all arms still propose some boundary on every prose message. Excluding prose, exact actions are only **323→333→320 of 768**. The total contextual gains of 126 and 111 therefore include 116 and 114 corrections on standalone prose. Suppression improved much more than relational generalization.

Paired wins/losses for uniform versus clean are 157/31 on contextual, 53/28 on composition and 4/1 on V2. Softmax versus clean gives 166/55, 52/37 and 3/1. Softmax versus uniform gives 31/46, 23/33 and 0/1. Correlated views are descriptive observations, not independent trials.

## Counterfactual and occurrence diagnostics

The current-role test requires exact occurrence actions in **both** the baseline and purpose-edited source, preserving the same literal and status. Uniform gives 5 paired wins and 7 losses; softmax gives 5 wins and 12 losses against clean.

| Stronger diagnostic | Clean | Uniform | Softmax |
|---|---:|---:|---:|
| Current-role flips: both occurrence actions /128 | **53** | 51 | 46 |
| Current-role flips: both distinct-value actions /128 | **56** | 54 | 49 |
| Composition: all candidate statuses correct in both states /148 | 0 | 0 | 0 |
| Composition: all four state/renaming views correct /74 roots | 0 | 0 | 0 |
| Composition: both-state exact occurrence actions /148 | 6 | **14** | 9 |

The action improvement on 14 composition pairs is not equivalent to correct validity understanding: every arm still fails full status correctness across the paired states. Missing proposals count as failed status predictions. This analysis uses declared occurrence labels and stable IDs; it invents no graph annotations for the flat extractor.

Contextual letters-only joint purpose-and-status correctness remains limited: common words 68/73/72 of 204, mixed-case letters 36/41/44 of 192, uppercase letters 44/44/47 of 192. These are actual exact proposal matches, including misses in the denominator. The corpus's explicit shapes and named requests are narrow synthetic coverage.

## Original NLI readout after OTP adaptation

A separately registered diagnostic reconnects each final encoder to **its own original frozen NLI verifier**, with no fitting, and scores the same 1,024 training-derived development pairs. Independent arithmetic verifies all 2,048 new predictions and 2,048 historical references, zero errors, native E/N/C labels, finite logits and exact argmax.

| Frozen verifier | Before OTP | After OTP | Paired wins / losses | Accuracy change |
|---|---:|---:|---:|---:|
| Uniform | 663/1,024 | 612/1,024 | 76 / 127 | −4.98pp |
| Softmax | 679/1,024 | 618/1,024 | 54 / 115 | −5.96pp |

The prospective five-point retention criterion barely passes for uniform and fails for softmax. Grouping correlated rows by the 974 premise/prompt components gives all-selected-pairs-correct counts 620→567 and 635→571. This establishes reduced **compatibility with the frozen readout**, not erasure of all semantic information: representation rotation could also lower its accuracy. It does not explain causally why OTP binding failed.

## Training coverage is substantial but uneven

A separate source-label recount confirms 80,000 views from 20,000 correlated scenes and 68 authored families. Of 113,120 annotated occurrences, **98,728 are current** (87.3%); 9,200 old, 4,310 example and 882 unresolved. Every transaction occurrence (6,978) and reference occurrence (20,668) is current.

The data does contain validity supervision: **4,917 rows** include same-purpose security occurrences with current/old outcomes. There are **588 base/role-flip scene pairs**, split equally across two authored families, that exchange current/old labels while preserving literal values and purposes. It would be incorrect to claim that the corpus has no binding or validity language.

However, no row assigns different purpose/status labels to repeated occurrences of the same literal. No within-purpose pair contrasts current with example or unresolved. These coverage gaps and the small authored-family count qualify the result; they do not prove the cause of transfer failure. The independent coverage artifact is `d3919675262194701cebcffdd36b9ce3122b9cd2a7f7d70907027a7b6d7c4dca` and binds the original coverage inventory.

## Scope and provenance

Natural120 is an authored, already viewed email-like set with partial candidate annotations. V2 development, contextual wording and composition sets are also repeatedly viewed. No sealed/provider/private inputs or new corpus collection were used. The historical 98/120 extractor had a different multi-epoch-plus-teacher recipe; this comparison does not reproduce it. No superiority, deployment or CPU improvement claim follows.

Compact counts and hashes are in [the evidence record](../../research/otp_specialist/evidence/semantic-otp-transfer-v1-results.json). The preceding [NLI warmup report](otp-semantic-nli-warmup-2026-09-19.md) covers upstream training and data limitations, including the conservative pair-ID exclusions.

- OTP completion: `948ae8ae736d1166047182f3916f58f5febd2e422e72d7212f2b163e926e1d83`.
- Independent OTP recount: `2b968c6ac654eb33cc4c641c79b19ea1a490a6b7891e0962fdd35a3bd7952743`.
- Retention completion: `8846b836a418d0bf2ec26b7ae4c7693f1a6ea4d632f66414ed833bf253b2b2ea`.
- Independent retention recount: `033a7e14e32f2b17af775c41dbeeb8d6c935e9b471f18c9342197c12ad585383`.

A matched retained-versus-fresh verifier study is a separate prospective follow-up. Its results are not part of this report.
