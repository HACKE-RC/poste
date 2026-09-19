# Binding-graph training pilot: no advancement

The fixed V11 pilot failed its binding test. A 25,966-parameter branch increased exact actions from 28/80 to 42/80 on its training examples, but jointly retaining the current code and rejecting the old code improved only from 3/32 to 4/32. Shuffling the learned event links leaves this at 4/32. No generalization run or further head tuning follows this result; research now returns to representation learning and pretraining.

The [registered protocol](../../research/otp_specialist/experiments/binding_graph_v11.json) froze the existing encoder and extractor, using cached features for 80 training messages from 73 latent scenes. Both arms received the same initialization and 200 full-batch updates. The control trained the same auxiliary graph tasks while keeping its 88 logit-correction parameters fixed at zero. The candidate trained those corrections too. Purpose CE, quarter-weighted status CE and four auxiliary losses used the declared document reductions. The two training loops took 3.37 seconds combined; cache construction separately required 80 encoder and 160 classifier calls.

Strict joint success requires the correct deduplicated action **and** correct decisions for every exact gold occurrence. All rows remain in the denominator, including missing proposals.

| Training stratum | Rows | Control | Predicted graph | Oracle graph and spans |
|---|---:|---:|---:|---:|
| Old code first | 16 | 1 | 2 | 1 |
| Current code first | 16 | 2 | 2 | 2 |
| Both current | 16 | 13 | 16 | 16 |
| Both old | 16 | 3 | 6 | 1 |
| Repeated current value | 8 | 8 | 7 | 8 |
| Repeated old value | 8 | 1 | 8 | 8 |
| All | 80 | 28 | 41 | 36 |

The candidate's 42 exact actions include one correct empty action with a missing old occurrence, hence 41 strict successes. Its purpose labels are correct on all 158 aligned operational occurrences, while status labels are correct on 108. Oracle inputs yield 160/160 purpose and 104/160 status labels. The oracle path also sets boundary confidence to one; it changes several inputs and is not a monotonic upper bound on actual performance. Auxiliary loss reduction and improved purpose fit did not establish the required status relation.

Erasing non-NONE links reduces mixed-pair joint success from 4/32 to 2/32, but shuffling does not reduce it. Both-current success is 16/16 normally, 15/16 shuffled and 16/16 erased. Four of six stratum gates and the shuffle gate fail.

Two missing exact proposals were known before training. One eligible omission limits old-first actions to 15/16, below the unchanged 95% requirement; another old-code omission affects strict occurrence correctness. Neither was repaired or excluded. Oracle mixed-pair success of 3/32 shows that proposal omissions alone do not explain the failure. This small fixed recipe does not prove that frozen features or all alternative readouts are incapable of learning binding. Its earlier/later synthetic grammar and absence of positive NONE targets also limit interpretation.

All 640 saved final/intervention rows completed without processing failures. A separate counting implementation by the trainer's author checked 5,119 source intervals and every reported count; the control also matches the independently computed cached baseline per message. This is a transparent same-author check, not an independent reviewer audit. [Compact evidence and artifact hashes](../../research/otp_specialist/evidence/binding-graph-v11-results.json) preserve the complete accounting.

On the same cached 80 sources, FP32 CPU inference with one thread changed no decisions or nodes versus CUDA. Branch-only p50/p95 latency was 1.36/2.42 ms across 240 observations on an Intel Core Ultra 9 185H; maximum purpose/status logit differences were 1.91e-6/5.96e-6. This Python reference timing excludes the encoder, tokenization, data transfer, email normalization and UI. It is not end-to-end device latency or deployment evidence.
