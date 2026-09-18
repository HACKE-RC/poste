# Public-data evaluation contract

Declared 2026-09-19 during source discovery and before any model evaluation on external benchmark inputs. The existing trained checkpoints are fixed; the earlier generated and natural-development results are development evidence. Checkpoint hashes are recorded in `evidence/public-benchmark-model-freeze.json`. The original independent challenge remains locked under `EXPERIMENT.md`.

## Scope and source selection

Evaluate all readily accessible, relevant public OTP extraction datasets found in the source review, preserving their published splits, licenses, revisions, and label meaning. Availability of a dataset does not establish label quality or independence. Record search coverage and rejected sources with reasons. Do not choose datasets or examples according to a model's predictions.

The primary task is exact usable-code extraction from English email. SMS is transfer evidence. General NER, document QA, spam classification, and email intent labels do not supply OTP extraction gold. Related datasets can become reviewed supplementary evaluation, but an unannotated message is not automatically a negative example. Keep extraction, intent, image/OCR, and false-positive results separate. Do not pool unrelated metrics into a headline score.

Preserve raw downloads outside Git. Commit source manifests, retrieval and transformation code, input hashes, aggregate results, and annotation provenance. Source artifacts containing real messages remain outside Git even when public. Report any license or annotation uncertainty. Do not request private mail.

## Fixed model comparison

Use the already trained seed-17 checkpoints: scratch192 V1 and V2, scratch256 V2, scratch192 purpose-KD V2, and Ettin17M V2. Compare pinned original GLiNER2.5 with its existing production purpose filter and the existing task-adapted GLiNER canary. Their training exposure differs and must be reported. The primary specialist comparison uses FP32 and threshold 0.5; any quantized deployment variant is an additional comparison with its precision and recipe identified explicitly. No external-test threshold tuning, training, tokenizer fitting, or checkpoint selection is permitted in this pass.

Record exact model, tokenizer, code, and dataset hashes before each run. Preserve all attempted examples, including parse failures, timeouts, malformed output, normalization loss, and incomplete multi-code answers. Gold annotations must refer to exact Unicode source substrings. A dataset whose gold is corrupted or task-incompatible gets an audited exclusion manifest, not silent removal of difficult rows. Any corrected labels are versioned and separately reported.

## Reporting

For each dataset and supported slice, report attempted/completed/failed messages, exact code-set action accuracy, code precision/recall/F1, incorrect single-copy actions, incorrect pickers, and false positives on annotated no-code messages. Report counts alongside rates. Positive-only sets cannot establish false-positive performance or calibrated copy precision under realistic prevalence.

Compare models on the same inputs and retain paired per-example outcomes locally. Use deterministic cluster-bootstrap intervals where defensible template/provider/source groups exist, reporting the grouping and number of independent clusters. Do not pretend individual digit substitutions are independent trials. Unknown generation lineage, shared authors, likely pretraining exposure, or insufficient clusters limit statistical claims even when a computed interval is narrow. Development comparisons remain descriptive.

Measure CPU latency separately from GPU quality evaluation. Use the target laptop, complete input coverage, fixed thread/affinity settings, matched warmed workloads, fresh-process startup measurements, and output parity. Report request latency separately from concurrency throughput. A cloud GPU can speed evaluation or training; it does not establish laptop CPU performance.

## Language extension

First-release semantic evaluation is English. Preserve Unicode text without ASCII-only candidate restrictions or destructive case/number normalization. Record each source's language and original label schema in its manifest, with language tags in adapted rows. Future languages reuse source-exact boundary and eligibility contracts but require explicit semantic training and per-language evaluation/calibration. Byte coverage alone does not imply semantic proficiency.

## Compute

Current task models fit the local GPU and complete training in minutes. The user's subsequent instruction specifies Bedrock for reference-model inference and teacher generation instead of self-hosting; it supersedes the earlier generic AWS provisioning permission for these workloads. Existing unrelated cloud resources remain untouched.

## Bedrock reference extension, declared before those evaluations

Compare Qwen3 Next 80B A3B, GPT-OSS 120B, Claude Opus 5, and GPT-6 Astra using the live Bedrock model/profile IDs recorded in each run. The first bounded pass uses all 120 natural-development messages for each reachable model, followed by the reviewed public email inputs. Keep the independent challenge locked. A transport-only synthetic smoke message establishes supported API fields; it is not part of a quality benchmark and supplies no prompt tuning feedback.

Use the same frozen extraction system prompt in `teacher_evaluate.py`, prompt-based JSON response instructions, a 4,096-output-token ceiling, four concurrent requests, a 120-second request timeout, and no SDK retries. Explicit temperature zero is used where supported; models that reject temperature use their provider default with that difference recorded. Every requested example remains in the denominator. Exact source validation rejects fabricated strings, incomplete/truncated outputs, invalid JSON, and overlapping values. Report model errors separately from wrong complete answers.

Bedrock exposes model IDs/profiles rather than immutable weight hashes; save those identifiers, the model metadata, request time, SDK version, code/input hashes, response usage, raw responses outside Git, and the exact inference settings. These are managed-model reference results, not bit-reproducible weight snapshots or laptop latency measurements. Natural development and the previously inspected public sets are descriptive comparisons, not untouched evidence for a new SOTA claim. Teacher outputs do not replace benchmark gold.
