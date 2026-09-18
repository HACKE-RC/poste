# Structural status shortcut probe

The fixed metadata-only probe found strong training correlations and weak transfer to the held phrase families. It does not establish that the generated corpus is free of shortcuts.

| Classifier | Train status accuracy | Train macro class recall | Dev status accuracy | Dev macro class recall |
|---|---:|---:|---:|---:|
| Training-majority status | 41.18% | 25.00% | 43.92% | 25.00% |
| Standardized linear classifier | 47.72% | 40.24% | 44.43% | 31.84% |
| Shallow boosted trees | 76.48% | 72.69% | 45.61% | 34.80% |

All **5,536 training and 592 development gold candidate occurrences** were retained. Development correct counts were 260, 263, and 270, respectively. The four classes are current, old, example, and unresolved. Macro class recall gives each class equal weight; overall accuracy reflects their unequal prevalence.

A separate standard-library recount verified all 6,128 unique source-interval joins, labels, six confusion matrices, and input/protocol/source/artifact hashes without loading either classifier. Its bound report is `artifacts/structural-probe-independent-recount.json` (SHA-256 `bca1552d820b9ab0d6cd6b412ff36315fd6d8ce7ded1cdbb774c9e0f61520ffc`).

## Fixed protocol

The code and five integrity tests were committed as `a7e9176` before fitting the corpus. The run wrote its exact feature order, classifier configuration, source/input hashes, and occurrence inventory before optimization. No features or hyperparameters were selected from development scores.

The 67 features inspect only normalized source text and one gold candidate interval:

- Seven length/position scalars: log document character/UTF-8 lengths, normalized candidate start/end, and log prefix/suffix/candidate lengths.
- Six scopes: entire document, candidate, prefix, suffix, and the 32 characters immediately before/after the candidate. Each contributes log character length and nine category fractions: whitespace, decimal digits, uppercase, lowercase, other letters, punctuation, symbols, non-ASCII, and newline.

The feature function receives no word identities, exact character identities, purpose/status labels, rationale locations, family/scene/view/mode metadata, or other candidate annotations. Category-preserving renaming and changes to labels/metadata/other gold spans leave a candidate's features unchanged in tests. Gold candidate intervals are nevertheless privileged information: this is an oracle status diagnostic, not an extractor.

The linear classifier reuses the existing four-way float64 probe: training-only standardization, zero initialization, full-batch LBFGS with 100 iterations and weight L2 coefficient 0.001. The second classifier is `HistGradientBoostingClassifier` with 100 iterations, at most seven leaves per tree, learning rate 0.1, minimum leaf size 20, seed 17, and early stopping disabled. Both use unweighted labels. The majority class is selected from training only. No semantic encoder or external model service was called.

Training contains 4,000 messages from 1,000 scenes and 32 phrase families; development contains 400 messages from 100 scenes and eight disjoint phrase families. Four correlated views and multiple candidates remain in their denominators. These are not 5,536/592 independent samples, and no iid confidence interval is claimed.

## Interpretation

The tree's training fit shows that structural information can carry substantial status information in the training generator. Its held-family accuracy improves only ten of 592 decisions over the majority baseline, while minority-class recall remains low. This fixed probe therefore supplies limited support for structural features alone explaining held-family semantic performance.

It does not show whether the trained OTP models exploit these correlations, and it does not rule out richer structural, lexical, or template shortcuts. The earlier representation probe used a balanced 128-clause development subset and gold rationale coordinates. Its score is not a matched comparison with this full-candidate metadata probe.

No public benchmark, locked challenge, new teacher rows, threshold search, or encoder training was used. The next experiment remains the separately declared rationale-reference loss comparison; this diagnostic does not change its inputs or objective.

## Artifacts

- Implementation: [structural_probe.py](../../research/otp_specialist/otp_specialist/structural_probe.py).
- Tests: [test_structural_probe.py](../../research/otp_specialist/tests/test_structural_probe.py).
- Compact, source-bound evidence: [structural-status-probe-v3.json](../../research/otp_specialist/evidence/structural-status-probe-v3.json).
- Ignored run artifacts: `research/otp_specialist/runs/structural-status-probe-v3-seed17/`, including immutable `protocol.json`, `inventory-before-fit.json`, both classifier states, complete train/dev occurrence predictions, and `report.json`.

Reproduce in a new output directory:

```sh
uv run --project research/otp_specialist --extra baseline python -m otp_specialist.structural_probe \
  --data research/otp_specialist/artifacts/evidence-v3-canary-v2 \
  --output research/otp_specialist/runs/structural-status-probe-v3-reproduction
```
