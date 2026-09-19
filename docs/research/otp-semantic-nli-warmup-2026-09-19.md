# NLI accuracy improves; OTP transfer is still untested

Both native-label NLI warmups learn on the fixed training-derived diagnostic. Uniform alignment improves **323→663/1,024**, and learned softmax alignment improves **324→679/1,024**. Softmax gains **16 examples, or 1.56 percentage points**, against uniform. This is a descriptive one-seed NLI result, not evidence of improved OTP extraction. The matched downstream comparison of three encoders on one 80,000-source OTP epoch remains pending at this report's creation.

## Matched warmup

The [registered protocol](../../research/otp_specialist/experiments/semantic_nli_warmup_v1.json) starts from the same clean pinned Ettin backbone. Previously initialized graph heads are discarded. Both models share the same freshly initialized verifier parameters and 17,028,483 total parameters, including 231,043 verifier parameters. Premise and hypothesis are encoded separately. The control uses uniform token alignment; the other arm uses learned softmax alignment. Their computations differ even with identical initial tensors, so initial prediction parity is not required.

Both arms execute 3,000 updates of 32 pairs, with exactly the same **96,000 distinct native training pairs in the same order**. Labels remain native entailment/neutral/contradiction, with 31,971/31,986/32,043 exposures. The objective is ordinary three-class cross-entropy. No OTP labels, masked-language objective or teacher labels are invented. The final scheduled optimizer call has zero learning rates; no intermediate checkpoint is selected.

| Fixed diagnostic | Initial correct | Final correct | Wins | Losses | Change |
|---|---:|---:|---:|---:|---:|
| Uniform alignment |323/1,024|663/1,024|471|131|+33.20 pp|
| Softmax alignment |324/1,024|679/1,024|476|121|+34.67 pp|
| Final softmax versus final uniform |663/1,024|679/1,024|72|56|+1.56 pp|

These gains are not just recovered initial mistakes: each arm also loses previously correct examples. The final arm contrast has 607 examples correct in both conditions. Its small advantage does not establish statistical superiority or justify choosing an OTP architecture before measuring transfer.

## Premise groups and source limits

The 1,024 diagnostic pairs were selected before model calls from a hash-bound holdout partition of **native MNLI training data**. Shared normalized premises or prompt IDs define connected groups that cannot cross warmup training and diagnostic development. Official MNLI development and test splits were never opened.

The selected pairs cover **974 groups**: 924 contribute one pair and 50 contribute two. Requiring every selected pair in a group to be correct, final softmax wins 68 groups and loses 53 against uniform. Mean within-group accuracy, then averaged equally over groups, is **64.58% uniform and 66.22% softmax**. These summaries concern the selected members, not all native pairs belonging to each group. No independent-example significance claim is made.

The frozen preparation retains 358,256 training pairs and 18,866 diagnostic pairs. It conservatively quarantines 15,376 rows with reused native pair IDs, plus separately recorded pair conflicts and duplicates. Reused pair IDs are not evidence of incorrect semantic labels; the original parquet remains intact. There are also 112 normalized hypotheses shared across the full prepared partitions. Thus this is premise/prompt-disjoint, not hypothesis-disjoint, and it does not establish independence from the backbone's foundation pretraining.

## Independent accounting

The recount verifies **4,096/4,096 before/after predictions**, zero errors, native labels joined by exact source IDs, logit argmaxes, confusion matrices, per-genre counts, and all evaluation attempt traces. Both training traces contain **3,000 attempts and 3,000 completions**. The frozen shuffle and every prepared batch match both arms exactly.

Each arm processes **3,915,799 active tokens and 10,021,696 padded token positions**. Training-loop times are 113.58 seconds for uniform and 121.27 seconds for softmax; these are training measurements, not CPU or inference benchmarks. The audit rehashes all declared inputs, saved outputs and archived source files. CPU-only tensor inspection confirms all 44 backbone tensors in the shared initial state exactly match the registered clean parent. Both final checkpoints have finite values, matching shapes/configuration, and all 44 backbone tensors changed. Both arms strictly restore the same saved initial state in the archived runner; separate pre-update copies were not exported.

No model construction or forward occurred in the independent audit, and no CPU model inference occurred in the run. The next test transfers **only the encoder**, restores identical fresh OTP heads, and measures identical downstream exposure. It does not retain this NLI verifier at OTP inference. Its NLI warmup compute is additional to the original encoder's budget. Entailment accuracy cannot be substituted for current-code accuracy.

[Compact evidence](../../research/otp_specialist/evidence/semantic-nli-warmup-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/semantic-nli-warmup-v1-independent-recount.json), SHA256 `253d50fa141e3fbc1e08642ad104980d04d6062f17d7328c747c948dc651cb5d`. Run completion SHA256: `ffda0cb5c06b2670be7ad7a24fbd0269227fa35786522f2c79109c6a0dd0319f`.
