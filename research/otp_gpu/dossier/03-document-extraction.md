# Dossier 03 — Newer open-source document extraction models and what transfers

Date: 2026-09-19. Sources cited inline; raw scrapes under `.firecrawl/`. Scope: the current open-source document parsing/extraction frontier (PDF→text, layout, OCR, structured extraction) and the explicit list of techniques transferable to a small GPU-first OTP extractor.

## 1. Landscape (as of 2026)

Two architectural families dominate open-source document extraction:

**Pipeline/toolkit models** — composable stages (layout analysis → OCR → reading order → table structure):
- **MinerU** (OpenDataLab): layout model + OCR (84 langs) + reading-order inference; handles headers/footers removal, multi-column, formulas→LaTeX, tables→HTML. AGPL-adjacent dependency (PyMuPDF). Reading order inferred from spatial distribution — can break on complex layouts.
- **Marker** (VikParuchuri, built on **Surya**): PDF/image/Office→Markdown/JSON; Surya provides text detection, layout, reading order, table recognition in 90+ languages; optional LLM post-processing. GPL-3.0 + CC-BY-NC-SA weights.
- **Docling** (IBM/docling-project): unified `DoclingDocument` representation, layout/reading-order/table/code/formula understanding, OCR for scans.

**End-to-end VLMs** — one model consumes page images and emits structured text:
- **olmOCR / olmOCR-2** (AllenAI): Qwen2.5-VL-7B fine-tune; v2 adds **GRPO RL training**. Key preprocessing idea: **document anchoring** — inject native PDF text/metadata alongside the page image so the VLM grounds on real text rather than pure pixels. Trained on ~100M+ tokens of synthetic + real documents.
- **SmolDocling** (Docling team): **256M** compact VLM proving document conversion works at small scale; DocTags output format.
- **PaddleOCR-VL** (Baidu, arXiv:2510.14528): **0.9B** ultra-compact VLM, SOTA multilingual document parsing at its size; strong on OmniDocBench-style page-level eval.
- **DeepSeek-OCR** (arXiv:2510.18234): **optical context compression** — DeepEncoder (window-attention-heavy vision encoder with a 16× convolutional compressor) turns rendered text pages into a small number of vision tokens (7–20× token reduction at ~97% accuracy at 10×), decoded by DeepSeek3B-MoE-A570M. Trained on ~30M pages. Production throughput: 200k+ pages/day on one A100.

## 2. What actually transfers to a small text-domain OTP extractor

Explicit transferable-technique list:

1. **Document anchoring → source-side grounding.** olmOCR's win comes from giving the model the native text layer instead of asking vision to OCR everything. Our analogue: feed the model the *normalized source text* and ask only for boundary decisions — never make the model reconstruct text (decoder-free). Confirms dossier 01's encoder + boundary-head choice.
2. **Compression via representation change (DeepSeek-OCR lesson).** Their 7–20× compression comes from changing the *medium* (text→vision tokens), not from a bigger model. Our analogue: the input email can be compressed before the encoder — strip MIME/HTML boilerplate, collapse whitespace runs (the prior campaign's `otp-normalize` already does this) — and the token stream itself can be shortened with a byte-level vocab tuned to email idioms (feeds dossier 04 compression section).
3. **Small VLMs are viable because the *output format* is constrained** (SmolDocling 256M, PaddleOCR-VL 0.9B). DocTags/structured schemas make the task learnable at small scale. Our output space is even smaller: boundary positions + eligibility labels. Supports the bet that a few-million-param model suffices.
4. **RL fine-tuning on a verifiable reward (olmOCR-2 GRPO).** OCR/edit-distance rewards are verifiable; our reward is even cleaner: exact source-span match. A declared RL/GRPO arm on top of the supervised model is cheap to try and directly optimizes the benchmark metric. (Declared arm, not core plan — Sisyphus: only after the supervised baseline exists.)
5. **Massive synthetic document generation is the norm, not the exception** (all of the above + GLiNER2.5's Data Agent). Nobody trains on hand-collected corpora anymore. Validates the Bedrock-teacher data plan.
6. **Pipeline-stage discipline from MinerU/Docling:** deterministic pre/post-processing (boilerplate stripping, offset remapping, duplicate merging) carries as much practical weight as the model. Our windowing/normalization/offset-validation code must be treated as part of the system and versioned with the model (prior campaign already does this — carry it forward).
7. **Reading-order/layout models are *not* needed for email** — emails are linear plain text after normalization. Explicitly out: vision encoders, layout analysis, OCR. (OTP-in-image screenshots remain out of scope for this generation.)

## 3. Anti-patterns observed (what not to copy)

- Decoder-based extraction at 3–7B scale for a single-field task (olmOCR/NuExtract class): quality is there, cost/latency is not; they win on *generality across document types*, which we do not need.
- AGPL/GPL dependency entanglement (MinerU/Marker): keep the research stack on permissive licenses so a future product handoff is clean.
- Rule-based components hidden inside "model" results (MinerU reading order, TOC recognition): our evaluation must score end-to-end actions, not just model outputs — already in the benchmark contract.

## Source manifest

| Source | Where |
| --- | --- |
| Open-source doc parser evaluation (MinerU/Marker/Docling/olmOCR) | `.firecrawl/euler-doc-parser-benchmark.md` |
| olmOCR (AllenAI blog, HF model card olmOCR-2-7B-1025) | `.firecrawl/search-olmocr.json` |
| DeepSeek-OCR (arXiv:2510.18234) | `.firecrawl/search-deepseek-ocr.json` |
| PaddleOCR-VL (arXiv:2510.14528), SmolDocling | `.firecrawl/search-small-doc-vlm.json` |
| MinerU repo, MDPBench, comparison blogs | `.firecrawl/search-doc-extraction.json` |
