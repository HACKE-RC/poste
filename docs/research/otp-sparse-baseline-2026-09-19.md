# Fixed-proposal lexical controls

Two CPU-only logistic controls were fitted to the same frozen boundary proposals used by the evidence-head experiments. Neither setting solves the task. The unweighted model mostly abstains; balancing the eligibility classes increases recall and false acceptances. These controls test a specific lexical recipe, not the best attainable non-neural classifier.

| Evaluation | Control | Correct actions | Eligible values recovered | False-positive values* | Wrong single-copy actions |
| --- | --- | ---: | ---: | ---: | ---: |
| Generated dev | Always empty | 273/400 | 0/151 | 0 | 0 |
| Generated dev | Unweighted | 280/400 | 22/151 | 12 | 15 |
| Generated dev | Balanced | 274/400 | 82/151 | 78 | 39 |
| Natural dev | Always empty | 48/120 | 0/91 | 0 | 0 |
| Natural dev | Unweighted | 48/120 | 0/91 | 0 | 0 |
| Natural dev | Balanced | 55/120 | 12/91 | 1 | 2 |
| Mechanism controls | Always empty | 28/80 | 0/68 | 0 | 0 |
| Mechanism controls | Unweighted | 36/80 | 14/68 | 4 | 7 |
| Mechanism controls | Balanced | 39/80 | 50/68 | 28 | 11 |

\* False-positive distinct values include incorrect picker entries. A single-copy action can also be wrong because it omits another valid value from a required picker; therefore its count need not match false-positive values.

The fixed score is `boundary_score × logistic eligibility`, accepted at 0.5. No threshold or feature setting was selected using these results. All 1,200 model-message predictions across the six outputs were independently recounted; IDs are complete and unique, source intervals are exact, and no processing failures occurred. Generated dev has 127 positive and 273 no-code messages, so headline exact-action accuracy alone rewards abstention. At the same boundary threshold, the frozen detector's separately audited ceiling is 146/151 eligible values and 122/127 fully recoverable positive messages.

## Features and fit

Every complete proposal is classified using the left and right 256 Unicode characters and the whole message. Candidate intervals are replaced with fixed focal/other markers before slicing; value length, digits, and spelling cannot directly become features. These three text fields each have separate hashed character 3–5-gram and word 1–2-gram namespaces, with 32,768 dimensions per namespace. Features use L2 normalization, no IDF, and no learned vocabulary. Neural purpose/status predictions and semantic scores are discarded.

Both controls use L2 logistic regression with `C=1`, `liblinear`, at most 300 iterations, tolerance `1e-4`, and seed 17. The only difference is no class weighting versus `class_weight="balanced"`. The [implementation](../../research/otp_specialist/otp_specialist/sparse_baseline.py) follows the documented [stateless hashing interface](https://scikit-learn.org/stable/modules/generated/sklearn.feature_extraction.text.HashingVectorizer.html) and [logistic classifier interface](https://scikit-learn.org/stable/modules/generated/sklearn.linear_model.LogisticRegression.html); the optional dependency is pinned to scikit-learn 1.9.1 in the uv lockfile.

Training uses 5,648 real complete proposals from 4,000 canary views: 1,336 eligible and 4,312 ineligible. The loader excludes 203 injected gold candidates from the neural training cache and verifies every cache file hash. Unknown nongold candidates would be omitted when annotations are incomplete; this corpus marks its candidate annotations complete, so none were omitted for that reason. Repeated values are labelled by source occurrence during fitting and deduplicated only for product-action scoring.

The neural evidence arms additionally trained on injected gold candidates. Consequently, this comparison is a practical baseline with a shared detector, not an architecture-only causal contrast. Whole-message lexical features can notice words associated with revocation or uncertainty but do not explicitly bind distant statements to the correct candidate. They also have a different information budget from a strictly local head.

Fits took 2.78 and 3.01 seconds, converging in nine and six iterations without warnings. Those are fitting times only. The roughly 1.57 MB coefficient files omit the frozen neural boundary detector needed to obtain proposals; no complete-model size, inference latency, memory, or on-device speed claim follows from them.

## Reproducibility and limits

The [compact evidence](../../research/otp_specialist/evidence/sparse-lexical-v3-results.json) records the configuration, source/input hashes, candidate accounting, fitted artifacts, all aggregate outcomes, and independent recounts. Full ignored outputs are in `research/otp_specialist/runs/sparse-lexical-v3-seed17/`. Nine focused tests cover value-renaming invariance, occurrence labels, malformed source rejection, hash binding, exclusion of injected gold, incomplete-annotation masking, unresolved fragments, and actual context learning.

The datasets remain correlated synthetic or reused development material. Neither public data nor the frozen challenge was used for fitting or tuning. No cloud call, neural model inference, or GPU work was required for this baseline. Poor results at this single fixed setting do not establish that a neural architecture is intrinsically superior; stronger lexical or relation-based controls remain possible.
