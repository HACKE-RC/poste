# GPU-first OTP specialist: architecture design doc

Date: 2026-09-19. Status: committed design for the fresh campaign in `research/otp_gpu/`. Supersedes nothing in `research/otp_specialist/` (read-only reference; its evidence contracts are inherited, its artifacts are not reused for training). Basis: dossiers [01](dossier/01-extraction-architectures.md), [02](dossier/02-improvements.md), [03](dossier/03-document-extraction.md), [04](dossier/04-compression-parallelization.md), and the prior campaign's [design](../../docs/research/otp-specialist-design-2026-09-19.md).

## 1. Decision summary

Build a **bidirectional encoder-only transformer with a full-resolution byte-boundary path**, pretrained from scratch on synthetic email scenes, with **boundary-prediction extraction heads** (GLiNER2.5-style start/end/inside scoring, dossier 01 §4) instead of span enumeration. GPU-first: training and all quality/latency evaluation target the local RTX 4070 Laptop (8 GB) now, with an L40S-class cloud GPU as the declared scale-up option. No schema/prompt conditioning — the model has exactly one job (dossier 01 §6).

Named: **otpformer-g1** (generation 1 of the GPU-first line). All runs under `research/otp_gpu/runs/` in versioned directories.

## 2. Model shape

Modern encoder block (dossier 02 §1): RoPE positions, GEGLU MLPs, no bias terms, pre-norm + post-embedding norm, alternating local/global attention (local window 128, global every 3rd layer; window is a declared ablation: {full, 128, 256} — emails after normalization are typically <2k tokens so full attention may win at our scale).

Two candidate shapes (hardware co-design against the 8 GB training GPU, dossier 02 §1; both comfortably fit with large packed batches):

| Candidate | Layers | Width | Heads | GEGLU inner | Approx params (excl. vocab) |
| --- | ---: | ---: | ---: | ---: | ---: |
| g1-small | 6 | 256 | 4 | 512 | ~4M |
| g1-base | 8 | 384 | 6 | 768 | ~13M |

g1-small is the primary; g1-base exists to test whether capacity, not recipe, limits quality. Widths/depths deviate from the prior CPU-first campaign (4×192 / 4×256) because GPU utilization favors the deeper-wider point; exact shapes confirmed by a kernel-timing microbenchmark before training (task-6 canary).

**Vocabulary and boundary path** (inherited from prior design, kept): reversible byte-fallback BPE, 8,192-entry vocab fitted on training text only; every UTF-8 byte reaches the boundary path via byte embeddings + two local convolutions; boundary labels at full byte resolution; decoded endpoints snapped to UTF-8 character boundaries and converted to Unicode character offsets (the Go client's contract).

**Heads**: start/end boundary scores + inside scores per byte; candidate proposal = sparse top-k start/end pairing (no width limit, dossier 01 §4); span reranking head from boundary evidence + pooled span content; purpose/status classification head per candidate span (prior design's span-purpose/status heads, reused).

## 3. Pretraining recipe (from scratch)

Objective: 30%-rate MLM on the semantic token stream (dossier 02; NSP dropped), plus the byte-path local objectives from the prior design. No external text corpus: the domain is email, and diversity comes from the generator, not corpus scale (dossier 02 §1 data-diversity finding applied to synthetic generation).

Three phases (WSD LR, dossier 02):
1. **Bulk**: MLM on generated email scenes at sequence length 1024, constant LR after warmup, batch-size warmup.
2. **Task-mix**: MLM + boundary/purpose/status supervision on labeled scenes.
3. **Decay/anneal**: LR decay on the highest-quality teacher-verified slice.

Teacher path (permitted per goal): an **AWS Bedrock** model generates (a) additional surface-diverse email scenes and (b) per-span purpose judgments for targeted distillation (UniversalNER pattern, dossier 02 §3). Teacher-generated data is a declared arm against the pure hand-written-grammar generator; teacher logits/judgments are stored with provenance, never mixed silently with gold labels. If Bedrock access fails, stop and ask the user rather than silently falling back.

Data governance (inherited, non-negotiable): separately assigned generator families for train/dev/calibration/certification/test; tokenizer fitted on training text only; the frozen challenge fixture (`research/otp_specialist`, SHA-256 `b050c5c5…615527` as recorded in its EXPERIMENT.md) is read-only final evaluation — never training, never tokenizer fitting, never checkpoint/threshold selection. Synthetic data only; no private mail.

## 4. Compression & parallelization plan

Training (dossier 04 §2.1): sequence packing + unpadding (variable-length emails packed to 1024-token streams with block-diagonal masks), BF16 mixed precision, `torch.compile` on the training step, single GPU; DDP only if the corpus outgrows one GPU (unlikely at this scale).

Inference/evaluation (dossier 04 §2.2): single forward pass per window; all windows of a message batched together; deterministic span remap + dedup in post-processing; CUDA graphs with pad-to-bucket static shapes; `torch.compile` static shapes for the eval worker. Latency (per request, p50/p95) reported separately from throughput (emails/sec at fixed batch) on warmed workloads with fresh-process startup measured separately.

Compression (dossier 04 §1): benchmark model is FP32. INT8 PTQ is a declared secondary variant with independent validation (calibration-sensitive boundary thresholds). QAT only if PTQ breaks calibration. Structured pruning arm only if g1-small misses its latency target. Task-tuned 8,192 byte-BPE vocab is itself the input-compression lever.

## 5. Benchmark plan (fixed in advance)

Judge = outside benchmarks, per the confirmed goal:

1. **Public benchmark contract** (`research/otp_specialist/PUBLIC_BENCHMARK.md` — read-only): all readily accessible public OTP extraction datasets it defines, preserving splits/labels; metrics per dataset and slice: attempted/completed/failed, exact code-set action accuracy, code P/R/F1, incorrect single-copy actions, incorrect pickers, false positives on no-code messages; counts alongside rates.
2. **Frozen challenge fixture** (read-only): final evaluation only, scored end-to-end so preprocessing damage cannot count as success.

Comparisons (paired per-example outcomes retained locally): incumbent GLiNER2.5-small via its pinned production runtime (read-only invocation), prior specialist checkpoints (scratch192 V1/V2, scratch256 V2, scratch192 purpose-KD V2, Ettin17M V2 — evaluated from their frozen artifacts, no retraining), otpformer-g1 FP32, and any declared INT8 variant with precision identified.

Selection contract (inherited): checkpoints selected by development exact-action accuracy then code F1 at threshold 0.5; calibration grid fixed as in the prior contract; checkpoint/tokenizer/decoder/threshold frozen before certification and challenge evaluation; no test-set retuning — a failed result is reported, not repaired. All invalid outputs, timeouts, and preprocessing losses stay in denominators. Cluster-bootstrap intervals where defensible groupings exist.

Honest-target clause: the aim is beating every baseline on every benchmark. If g1 falls short, the deliverable is the truthful report plus failure analysis, and the campaign stops for user direction.

## 6. Risks and open questions (tracked, not silently resolved)

- **8 GB VRAM**: g1-base at 13M params with packing fits easily; the risk is the teacher-data pipeline cost, not memory. L40S rental is the declared fallback for the full corpus.
- **Bedrock availability**: teacher arm is contingent on credentials; label-only arm proceeds independently so the campaign is never blocked on it — but if the teacher arm is skipped, that is reported as a scope reduction.
- **Synthetic-only pretraining**: the prior campaign documented that synthetic-family splits do not establish semantic independence; the public benchmark exists precisely to test transfer. No deployment claim follows from synthetic scores.
- **Byte-path complexity**: full-resolution byte convolutions add engineering risk; the prior campaign validated the pattern, and its code is read-only reference for reimplementation (no imports across the boundary; fresh implementation in this directory).
