# Dossier 01 — Architecture of the best extraction models

Date: 2026-09-19. Part of the GPU-first OTP specialist campaign (fresh directory `research/otp_gpu/`). Sources cited inline; raw scrapes under `.firecrawl/` (gitignored).

Scope: how the current best open extraction/NER models are built, at the architecture level. Improvements over prior generations are cross-referenced but analyzed in dossier 02.

## 1. GLiNER (NAACL 2024) — the incumbent's lineage

- Bidirectional transformer encoder (BERT-like BiLM) processes entity-type prompts and input text jointly in one pass. Entity types separated by `[ENT]` tokens; token representations out.
- Entity-type embeddings go through an FFN; word representations are composed into **span embeddings for all enumerated spans** up to a max width (~12 words). Matching score = dot product + sigmoid between span representation and entity-type embedding.
- Trained on diverse LLM-annotated synthetic data; <500M params; beats ChatGPT zero-shot on NER benchmarks while running on CPU.
- Source: arXiv:2311.08526 (https://arxiv.org/abs/2311.08526), Knowledgator blog "Meet the new zero-shot NER architecture" (2024-08-22, https://blog.knowledgator.com/meet-the-new-zero-shot-ner-architecture-30ffc2cb1ee0).

Known structural limitations (per Knowledgator): entity representations depend on their order; extrapolation limited to ~30 entity types; joint prompt+text encoding adds compute overhead on short texts.

## 2. Knowledgator bi-encoder / poly-encoder GLiNER (2024)

- **Bi-encoder**: separate transformers encode text and entity types; label encodings precomputable and reusable across texts. Label encoder is a sentence transformer (pretrained on billions of pairs) — trains faster, generalizes better. Trained in two stages: massive pretraining on NuNER (~1M LLM-annotated examples) aligning sentence-transformer entity embeddings with encoder span embeddings, then fine-tuning on 35k diverse high-quality examples.
- **Poly-encoder**: adds post-fusion between text and entity representations; communication label↔label and label↔text both directions; scales to unlimited entity types while keeping bi-encoder efficiency.
- Source: Knowledgator blog (above); HF collection `knowledgator/gliner-bi-encoders`.

## 3. GLiNER2 (arXiv 2507.18546, July 2025) — schema-driven multi-task

- Unified framework on a pretrained transformer encoder (205M): NER, hierarchical structured extraction, text classification in one model via a **unified input formulation**: `[Task Prompt] ⊕ [SEP] ⊕ [Input Text]`, with learned special tokens per semantic role (e.g. `[E]` entity-type tokens, `[P]` prompt markers).
- Extraction head still scores **enumerated spans** (up to max width) against entity-type embeddings with dot-product + sigmoid; threshold 0.5 selection.
- Single forward pass handles all labels simultaneously (vs DeBERTa-v3's per-label pass: 6.8× slower at 20 labels). ~2.6× faster than GPT-4o on CPU; matches GPT-4o zero-shot CrossNER F1 (0.590 vs 0.599).
- Source: arXiv:2507.18546 (https://arxiv.org/abs/2507.18546, HTML scrape saved).

## 4. GLiNER2.5 (Fastino, Aug 2026) — span-free boundary prediction

- **Key architectural change: replaces span enumeration with boundary prediction.** For each schema query the model emits start/end scores over token boundaries and inside scores over tokens; a sparse proposal stage pairs start/end boundaries with no width limit; a reranking head scores proposed candidates from boundary evidence + span content. **Linear in sequence length** for fixed schema/candidate budget; unlimited span length; 4,096-word training context.
- Joint entity+relation decoding: all candidates scored in one forward pass, beam search assembles the highest-scoring schema-conforming combination (invalid combinations never admitted → well-formed graphs by construction). Constrained classification and per-span attributes decoded in the same pass.
- Training data fully synthetic via the "Fastino Data Agent" (arXiv:2604.09791) over a domain×task matrix.
- Released Apache-2.0: base 0.2B, multi 0.3B, small 74M. **gliner2.5-small-v1 (74M) is Poste's current production incumbent.**
- Source: Fastino blog "Introducing GLiNER2.5" (2026-08-24, https://fastino.ai/blog/gliner2.5 — scrape `.firecrawl/gliner25.md`).

## 5. LLM-side extraction approaches (the other family)

- **UniversalNER** (arXiv:2308.03279): targeted distillation from ChatGPT into smaller LLMs for open-domain NER; strong zero-shot but autoregressive — sequential decoding cost, unsuitable for fast extraction at scale.
- **InstructUIE** (arXiv:2304.08085): 11B FlanT5 instruction-tuned over a unified IE multi-task corpus; captures task semantics via instructions but carries full seq2seq inference cost.
- **NuExtract / NuExtract3** (NuMind): foundation model for structured extraction to template trees; v3 combines extraction with image-to-Markdown (OCR pipeline). Strong structured-extraction quality, decoder-scale cost.
- Takeaway: LLM family wins flexibility, loses on latency/cost. Encoder + span/boundary heads is the efficiency frontier; LLMs are best used as **teachers/data generators**, not deployment targets.

## 6. What matters for an OTP specialist

1. The field's frontier for fast extraction is **encoder + boundary prediction** (GLiNER2.5), not span enumeration (GLiNER2) and not autoregressive decoding (LLMs).
2. The incumbent is a 74M generalist; a specialist trained from scratch can be far smaller (prior campaign showed 3.4M-param scratch encoders are trainable on synthetic data) — the question is closing the semantic gap with modern pretraining (dossiers 02–04).
3. Two-stage training (massive LLM-annotated pretraining → small high-quality fine-tune) is the proven recipe (NuNER lineage, GLiNER2.5 Data Agent).
4. Schema-conditioned prompting is unnecessary for a single-purpose OTP extractor — dropping the prompt path entirely is free efficiency; source-exact boundary heads are the only output we need.

## Source manifest

| Source | Where |
| --- | --- |
| arXiv:2311.08526 GLiNER | `.firecrawl/search-gliner-architecture.json` (scraped) |
| arXiv:2507.18546 GLiNER2 | `.firecrawl/arxiv-gliner2-paper.md` |
| GLiNER2.5 release post | `.firecrawl/gliner25.md` |
| Knowledgator bi/poly-encoder GLiNER | `.firecrawl/search-gliner-architecture.json` (scraped) |
| UniversalNER abstract | `.firecrawl/arxiv-universalner.md` |
| InstructUIE, NuExtract, SOTA-NER search results | `.firecrawl/search-ie-models.json`, `.firecrawl/search-nuextract.json`, `.firecrawl/search-sota-ner-2025.json` |
