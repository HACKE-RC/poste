# Dossier 04 — Compression and parallelization techniques

Date: 2026-09-19. Sources cited inline; raw scrapes under `.firecrawl/`. Scope: model compression (quantization, pruning, distillation) and GPU parallelization/throughput strategies, judged for a small (1–10M param) from-scratch encoder doing boundary prediction.

## 1. Compression

### 1.1 Knowledge distillation (primary lever for us)

- **Targeted/task distillation**: UniversalNER (arXiv:2308.03279) distilled ChatGPT's open-domain NER into a small model via targeted instruction data; NuNER (EMNLP 2024) distilled annotations into 1M-example pretraining data. Distillation works best when the student trains on teacher *outputs*, not just teacher-labeled inputs.
- **Prune-then-distill (NVIDIA Minitron, arXiv:2408.11796 / arXiv:2407.14679)**: compress Llama-3.1-8B → 4B by structured pruning (depth, width, attention heads, embeddings) followed by distillation retraining with the original model as teacher; recovers quality with ~40× fewer training tokens than from scratch. Practical best practices: prune width (embeddings/heads) before depth; distill with KL on teacher logits plus task loss.
- *Applicability: our model is trained from scratch at a tiny scale, so prune-then-distill of a big model is not the plan. But two transfers matter: (a) teacher-logit distillation (Bedrock teacher → student) beats label-only supervision; (b) width-vs-depth pruning evidence informs our shape grid — do not assume the deepest narrow model survives compression best.*
- The prior campaign already ran a purpose-KD arm (scratch192 purpose-KD V2); continue that lineage with a stronger teacher.

### 1.2 Quantization

- Post-training quantization to **INT8** for weights+activations is the safe default for encoder inference; the prior campaign's ONNX `int8` variant exists but every quantized checkpoint needs its own quality validation (per the existing experiment contract — carry forward).
- **Quantization-aware training (QAT)** recovers most quality loss when PTQ degrades calibration-sensitive heads (boundary thresholds are calibration-sensitive: the frozen-threshold contract means a quantization-induced score shift is a correctness issue, not just a quality issue).
- GPTQ/AWQ-class weight-only methods target LLM decode; for a few-million-param encoder the win is memory, not speed — INT8 SIMD/TensorRT paths matter more than exotic bit-widths. Survey: "A Survey on Model Compression for LLMs" (TACL 2025, doi:10.1162/tacl_a_00704).
- *Applicability: FP32 for benchmark quality; INT8 PTQ + optional QAT as declared deployment variants with independent validation, per the prior contract's discipline.*

### 1.3 Pruning & sparsity

- Unstructured magnitude pruning gives memory wins but no speed on dense GPU kernels; **structured** pruning (heads, FFN dims, layers) is what actually accelerates (Minitron; NeurIPS 2024 "Compact Language Models via Pruning and Knowledge Distillation").
- At our scale (<10M params) pruning is a size-reduction tool for edge cases, not a training-efficiency tool. Deprioritized; keep as a declared experiment only if the chosen shape misses the latency target.

### 1.4 Input/representation compression (cheapest "compression" of all)

- DeepSeek-OCR's lesson (dossier 03): change the representation, don't enlarge the model. For email text: normalization already collapses HTML/whitespace; additionally a **task-tuned byte-BPE vocab** (prior campaign: reversible 8,192-entry byte BPE) shortens sequences vs a general 50k vocab, and packing removes padding waste entirely.

## 2. Parallelization and GPU throughput

### 2.1 Training-side

- **Sequence packing + unpadding** (dossier 02): concatenate variable-length emails into max-length streams with block-diagonal masking; eliminates padding waste (dominant win for short, variable-length inputs like emails). ModernBERT's FlashAttention-integrated unpadding adds another 10–20%.
- **BF16/FP16 mixed precision** with gradient clipping; TF32 matmuls on by default on Ampere+.
- **Data parallelism** only if we scale beyond one GPU: for a <10M model, a single L40S-class GPU saturates with large packed batches; multi-GPU DDP is available but likely unnecessary — avoid the complexity unless the corpus demands it. (FSDP/tensor-parallel are for 100M+; out of scope at our size.)
- **torch.compile** (mode="max-autotune") on the training step: kernel fusion typically gives 1.3–2× on small models where kernel launch overhead dominates (PyTorch 2.x; Raschka FAQ and Spheron write-ups confirm for LLM workloads).
- **Batch-size warmup** (dossier 02) and large-batch optimizers (AdamW is fine at our scale; LAMB unnecessary).

### 2.2 Inference-side (GPU-first evaluation target)

- **No KV cache needed**: bidirectional encoder does one forward pass per window — inference parallelization is *batching*, not decode tricks. This is the fundamental speed advantage over autoregressive extractors and should be quantified in the benchmark report (tokens/sec and emails/sec at fixed batch, plus p50/p95 single-request latency).
- **CUDA graphs** remove launch overhead for fixed-shape small models — at <10M params, kernel-launch overhead is a large fraction of step time, so CUDA graphs + static shapes (pad-to-bucket) are the highest-leverage inference optimization (Spheron torch.compile/CUDA-graphs analysis; PyTorch forums confirm pitfalls when combined with KV caches — irrelevant for us).
- **torch.compile** with static shapes for the eval worker; ONNX/TensorRT only if a deployment variant is declared (CPU/ONNX is out of scope this generation — GPU runtimes only).
- **Window-level batching**: the prior campaign scans inputs in overlapping windows; on GPU, batch all windows of an email (and across emails) into one forward pass — turns the windowing penalty into parallelism. Deterministic span remap + dedup in post-processing (GLiNER2.5's chunking policy pattern, dossier 01).
- Warm measurement protocol: fixed thread/affinity settings, warmed workloads, fresh-process startup measured separately, latency (per request) reported separately from throughput (concurrency) — per the existing public benchmark contract, adapted from CPU to GPU.

## 3. Consolidated compression/parallelization plan inputs for the design doc (task-5)

1. Teacher-logit distillation (Bedrock teacher) as a declared training arm; label-only as control.
2. FP32 benchmark model; INT8 PTQ variant with independent validation; QAT only if PTQ breaks calibration.
3. Structured-pruning arm only if latency target missed at chosen shape.
4. Sequence packing + unpadding + BF16 + torch.compile for training on one GPU; DDP only if corpus forces multi-GPU.
5. Inference: single forward pass per window, window batching, CUDA graphs with pad-to-bucket, torch.compile static shapes; report latency and throughput separately on warmed workloads.
6. Task-tuned byte-level tokenizer (short sequences) as input compression.

## Source manifest

| Source | Where |
| --- | --- |
| Model compression survey (TACL 2025) | `.firecrawl/search-compression.json` |
| NVIDIA Minitron prune+distill (arXiv:2408.11796, 2407.14679; NVIDIA dev blog; NVLabs repo) | `.firecrawl/search-minitron.json` |
| torch.compile / CUDA graphs (Spheron, Raschka FAQ, HF docs, vLLM blog) | `.firecrawl/search-parallelization.json` |
| Sequence packing / alternating attention / WSD | dossier 02 (`.firecrawl/hf-modernbert.md`, `.firecrawl/hf-ettin.md`) |
| Optical compression lesson | dossier 03 (`.firecrawl/search-deepseek-ocr.json`) |
