# Dossier 02 — Improvements and modern techniques over prior encoder generations

Date: 2026-09-19. Sources cited inline; raw scrapes under `.firecrawl/`. Builds on dossier 01. Focus: what changed between the BERT/RoBERTa/DeBERTa era and the current encoder frontier, with applicability notes for a from-scratch GPU-first OTP extractor.

## 1. ModernBERT (arXiv:2412.13663) — the modern encoder checklist

Architectural upgrades over BERT-era encoders ("Transformer++" per Mamba/Llama2 lineage):

- **RoPE** (rotary positional embeddings) replacing absolute position embeddings — better relative-position understanding, scales to long context. *Applicability: OTP codes are position-sensitive relative to cue phrases ("your code is"); RoPE is the default choice.*
- **GeGLU MLPs** replacing GeLU FFN. *Applicability: standard; prior campaign's 256-width arm already used GEGLU-512 successfully.*
- **Bias-term removal** throughout — parameter budget spent on weights, not biases. *Applicability: free win at small scale.*
- **Extra normalization layer after embeddings** — stabilizes from-scratch training. *Applicability: important for us since we pretrain from scratch, not fine-tune.*
- **Alternating attention**: full global attention only every 3rd layer; other layers use a 128-token sliding window. Attention cost grows quadratically, so this dominates long-input speed. *Applicability: emails are short-to-medium; for a ~1–2k-token window the win is modest, but the pattern still saves compute. For OTP extraction, local evidence around a code usually suffices; a global layer every 3rd layer preserves message-level context (sender intent, picker cases).*
- **Unpadding + sequence packing**: concatenate unpadded sequences into max-length packed streams with masking; unpad once, repad optionally at the end (10–20% over prior unpadding). *Applicability: critical for training throughput on variable-length emails — huge wasted-padding fraction otherwise. Feeds dossier 04 (parallelization).*
- **Hardware-aware model design**: depth/width grid-searched against a basket of target GPUs (cookbook: arXiv:2401.14489 "Case for Co-Designing Model Architectures with Hardware"); deep-narrow performs better but parallelizes worse — trade off explicitly. *Applicability: we should pick our width/depth against the L40S (or training GPU) directly rather than copying published shapes.*

Training-recipe upgrades:

- **Data diversity over data scale**: 2T tokens across web/code/scientific text, mostly unique (vs 20–40 repetitions in older encoders). *Applicability: our pretraining corpus is synthetic email scenes; diversity of generator families is the analogue of corpus diversity — the prior campaign's grammar-family split problem shows why this matters.*
- **MLM with 30% masking rate** (up from BERT's 15%), NSP dropped. *Applicability: adopt; also consider a code-token-weighted masking variant as a declared arm.*
- **Three-phase training**: 1.7T tokens @ 1024 ctx → 250B @ 8192 (context extension, batch sized to keep tokens/batch constant) → 50B annealing on differently-sampled premium data (ProLong-style mix, arXiv:2410.02660). *Applicability: short-context models still benefit from a decay phase on highest-quality data; cheap at our scale.*
- **Warmup-Stable-Decay (trapezoidal) LR**, decay only in the final phase; intermediate checkpoints released pre-decay for domain annealing. *Applicability: adopt — gives us restart points for task-specific annealing.*
- **Batch-size warmup** early in training. *Applicability: cheap speedup, adopt.*
- **Weight tiling** to initialize the larger model from the trained smaller one (Phi-style). *Applicability: if we train two sizes, tile small→large instead of random init.*

Results: 2× faster than DeBERTa (4× on mixed-length inputs), 8,192-token context, Pareto improvement across the board (first since RoBERTa).
Source: HF blog "Introducing ModernBERT" (https://huggingface.co/blog/modernbert, scrape `.firecrawl/hf-modernbert.md`); search results `.firecrawl/search-modernbert.json`.

## 2. Ettin suite (ICLR 2026) — recipe transfer and the encoder/decoder verdict

- First **paired** encoder/decoder suite (17M–1B) trained on identical data (2T tokens), shapes, and recipe — an open-data reproduction of the ModernBERT recipe that **beats ModernBERT at every size**, plus decoders beating Llama-3.2/SmolLM2 at matched scale.
- Three phases: 1.7T @ 1024 ctx → 250B @ 8K context extension → 100B decay on premium data (scientific papers, textbooks, curated content).
- Controlled verdicts (same data/recipe, only attention pattern + objective differ):
  - Encoders dominate classification/retrieval: 150M encoder beats 400M decoder on MNLI (89.2 vs 88.2); a 400M encoder beats a 1B decoder on classification.
  - Cross-objective continued training (LLM2Vec-style, 50B extra tokens) **falls short** of native architectures — architecture choice is fundamental, not just objective.
- *Applicability: confirms dossier 01's conclusion — a bidirectional encoder is the right deployment target for extraction. Also proves the recipe transfers to open data and small sizes (17M–1B); our target is below their smallest published size, so we inherit their recipe but must validate at 1–10M scale ourselves (prior campaign's scratch192/256 arms are the local evidence base).*
- Ettin-17M already served as the pretrained control arm in the prior campaign; its tokenizer/attention were preserved, which constrained it. A from-scratch model can do better on this task only if pretraining data matches the email domain.
- Source: HF blog "Ettin Suite" (https://huggingface.co/blog/ettin, scrape `.firecrawl/hf-ettin.md`); arXiv:2507.11412; ICLR 2026 proceedings.

## 3. Training-data generation as a technique (improvement over dataset scraping)

- GLiNER's original win came from LLM-annotated synthetic NER data (NuNER: 1M ChatGPT-annotated examples, EMNLP 2024, doi:10.18653/v1/2024.emnlp-main.660).
- GLiNER2.5 went further: fully synthetic data from a data-generation **agent** over a domain×task matrix (arXiv:2604.09791), replacing assembled public datasets entirely — covers task combinations and formats no public dataset has.
- *Applicability: this is the strongest signal for us. A Bedrock teacher can generate email-scene pretraining/fine-tuning data with controlled family splits (the prior campaign's generator was hand-written grammars; an LLM teacher adds surface diversity). UniversalNER's "targeted distillation" (arXiv:2308.03279) shows the same pattern on the model side: distill the LLM's extraction ability into a small specialist.*

## 4. Techniques judged and set aside (with reasons)

- **DeBERTa-v3 disentangled attention + ELECTRA-style replaced-token detection** (OpenReview sE7-XhLxHA): better GLUE but worse efficiency/retrieval; ModernBERT's simpler recipe Pareto-dominates it. Set aside in favor of ModernBERT-style MLM; RTD remains a possible declared arm only if MLM plateaus.
- **NSP/sentence-order aux objectives**: shown to add overhead without gains; dropped.
- **Absolute/sinusoidal positions**: superseded by RoPE.
- **Bi-encoder/poly-encoder schema conditioning** (Knowledgator): wins for many-entity-type generality; unnecessary for a single-purpose extractor (dossier 01 §6) — prompt path dropped entirely.

## Consolidated improvement list to carry into the design doc (task-5)

1. Encoder-only, bidirectional; no schema/prompt path.
2. RoPE, GeGLU, no biases, post-embedding norm.
3. Alternating local/global attention (window tuned to email lengths; evaluate 128 vs 256 vs full at our scale).
4. Sequence packing + unpadding for training throughput; FlashAttention on GPU.
5. Hardware-co-designed width/depth for the target GPU (L40S-class), grid search under param budget.
6. MLM 30% masking, three-phase (bulk → context/quality → decay), WSD LR, batch-size warmup; weight tiling if two sizes.
7. Teacher-generated data (AWS Bedrock) with controlled splits, two-stage (massive pretrain → high-quality fine-tune), UniversalNER-style targeted distillation for the extraction head.

## Source manifest

| Source | Where |
| --- | --- |
| ModernBERT deep dive | `.firecrawl/hf-modernbert.md` (scrape of huggingface.co/blog/modernbert) |
| Ettin suite | `.firecrawl/hf-ettin.md`; arXiv:2507.11412 |
| ModernBERT search results | `.firecrawl/search-modernbert.json` |
| NuNER / UniversalNER / Data Agent | dossier 01 sources (EMNLP 2024; arXiv:2308.03279; arXiv:2604.09791) |
