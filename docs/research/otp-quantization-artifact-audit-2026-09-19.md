# What the saved Ettin quantization failure establishes

This is an audit of existing exports and reports, with no new model execution, quantization, data access, or threshold selection. The failure affects span proposals and semantic scores before the final decision. Its precise numerical cause remains unidentified. This is future compression work, separate from the V10 training experiment.

The [compact audit](../../research/otp_specialist/evidence/ettin-quantization-artifact-audit-v10.json) binds the inspected artifacts and records an independent recount of prediction IDs, failures, source-aligned scores, and action changes. Accuracy numerators below come from the saved evaluations; this audit did not reopen gold datasets.

## Exact scope and observations

The failed export is **selective dynamic quantization**, not an entirely INT8 model. ONNX Runtime 1.30.0 dynamically quantizes activations to unsigned 8-bit and constant weights per output channel. The original recipe uses signed full-range weights; the two subsequent recipes use reduced-range signed weights and unsigned weights. There is no static calibration dataset or quantization-aware training. The exporter uses ONNX opset 17 and the legacy PyTorch exporter.

Parsing the saved graphs confirms 34 quantized linear operations: four in each of seven backbone blocks (QKV, attention output, MLP input/output), the semantic projection, byte restoration and boundary projection, and three classifier layers (hidden, purpose, status). The encoder has 31 `MatMulInteger` and 31 `DynamicQuantizeLinear` operations; the classifier has three and two respectively. Fifteen encoder `MatMul` operations remain floating point, as do embeddings, four convolutions, and normalizations. Thus the format does not establish quantization of attention's nonconstant products. The [original manifest](../../research/otp_specialist/runs/ettin17m-full-v2-seed17/onnx/manifest.json) and actual graph hashes agree.

| Saved variant | Correct actions / 1,024 | Action differences from FP32 | Changed proposal sets |
| --- | ---: | ---: | ---: |
| FP32 | 988 | 0 | 0 |
| Dynamic U8S8 | 784 | 261 | 96 |
| Reduced-range U8S8 | 761 | 293 | 139 |
| Dynamic U8U8 | 751 | 292 | 118 |
| Embedding-only INT8 storage | 988 | 0 | 0 |

Every dynamic-quantization report contains exactly the same 1,024 ordered unique IDs for each runtime, with no recorded errors or unresolved outputs. All FP32 graph hashes match across those recipes. These are reused generated-development rows at threshold 0.5, not an independent benchmark. The original dynamic reports omit batch size and thread settings; embedding-only explicitly uses batch one. The cross-recipe comparison therefore does **not** establish matched batching. See the [recipe evidence](../../research/otp_specialist/evidence/ettin-quantization-v2.json).

Three findings narrow the explanation:

* **Final-threshold rounding alone is insufficient.** Of 261 U8S8 action changes, 209 occur with identical source proposal sets. Among 1,509 source-aligned candidate occurrences, 227 cross the fixed threshold; all start at least 0.1 away from it in FP32, and 226 start at least 0.25 away. Purpose argmax changes on 190 aligned occurrences and status argmax on 149. Changed proposals independently demonstrate an upstream problem.
* **The encoder outputs already differ materially.** In three nonempty synthetic operational cases, saved projected-semantic maximum absolute errors are 8.04, 8.12, and 7.20; mean absolute errors are 1.44, 0.69, and 0.31. FP32 errors are around 1e-5 or less. These are aggregate storage-tensor statistics, including padded positions where present, without normalized errors or layerwise localization. They establish pre-classifier changes, not universal representation corruption or a causal share of action errors. The saved classifier comparison also uses quantized encoder features, so it does not isolate the head.
* **The archived score-drift maximum is conditional.** Its matching rule requires the entire message's source spans, hard purpose/status labels, and accepted value set to agree. It excludes precisely the changed-decision messages. Reproducing that rule yields 0.473 on 593 U8S8 messages; matching only exact source occurrences across all messages yields **0.995**. Reduced-range and unsigned source-aligned maxima are 0.994 each. Historical files are preserved; the old number must not be read as an overall maximum.

FP32 parity makes an ordinary shared-export failure less likely, but does not validate the quantization transformation or integer backend. Reduced-range/U8U8 failures do not establish or eliminate activation outliers, error accumulation, or a conversion/kernel defect. CPU VNNI capability is recorded; actual kernel dispatch and intermediate integer calculations were not measured. In particular, the documented non-VNNI U8S8 saturation mechanism cannot be inferred from the dtype alone. [Official ONNX Runtime guidance](https://onnxruntime.ai/docs/performance/model-optimizations/quantization.html) recommends matching activations to localize quantization losses.

Embedding-only storage changes a different numerical path: rowwise symmetric quantization of the 50,368 × 256 table, followed by dequantization of gathered rows; linear operations and their activations stay FP32. Graph bytes fall from 67.66 MB to 29.18 MB. The saved batch-one passes have zero source/action differences on 1,024 generated and 120 natural-development rows, but score drift remains 0.045/0.079, and one padded synthetic batch-three case changes an action. This is evidence for that recipe and tested configuration, not general INT8 equivalence. [Embedding evidence](../../research/otp_specialist/evidence/ettin-embedding-compression-v2.json).

## One bounded next diagnostic

Freeze eight nonempty **training** messages by existing source order, batch one, existing tokenizer, and threshold 0.5. On instrumented copies of the saved graphs, capture the 34 linear boundaries and seven block outputs. Cross FP32/INT8 encoders with FP32/INT8 classifiers over the same FP32-proposed source intervals; separately retain each encoder's native boundary decisions. This separates direct classifier quantization from encoder-induced changes without injecting gold proposals.

At each quantized linear site, replay the **same FP32 input** through its saved quantized weights and dynamic quantizer. Compare the integer result with an independent centered INT64 dot product before dequantization. Record valid-position relative L2, RMSE, cosine, and boundary/purpose/status logits, alongside the unconditioned maximum score drift. Large error with correct integer arithmetic points toward quantization and propagation; disagreement with the reference isolates conversion or execution behavior for a smaller reproducer. This is one activation-replay diagnostic, with no threshold tuning, recipe search, accuracy adoption, or latency claim.
