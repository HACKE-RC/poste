# OTP architecture CPU screening

Measured locally across 2026-09-18/19 on an Intel Core Ultra 9 185H. **All weights and inputs are random. This measures architecture cost, not OTP accuracy or a deployable model.** No private email, pretrained model download, GPU, or cloud compute was used. The initial screens reused existing packages; later ONNX work used an isolated uv environment.

The final matched-head comparison favors starting training with the **3.41M-parameter, 192-wide full hybrid**: its selective dynamic-INT8 ONNX forward took 13.07 ms median at 512 subword positions plus 2,048 synthetic bytes. Its empirical sample p95 was 17.05 ms and its actual ONNX artifact was about 10 MB. A 15 ms end-to-end target or acceptable extraction accuracy is not established. The larger 256-wide hybrid was slower in the same run. Total parameter count alone also misses a major distinction: embedding tables occupy storage but only selected rows participate in a forward pass.

## Initial pinned comparison

`results_pinned_hybrid.json` contains 40 individual timings per model, after eight warmups, with randomized model order on every repeat. Batch size is one; PyTorch has four intra-op threads and one inter-op thread. `taskset` restricted this process to logical CPUs 1, 3, 6, and 8, which `lscpu` identifies as distinct physical cores with 4.8–5.1 GHz maximum frequencies. Other applications were not stopped, and no system power settings were changed.

| Random-weight architecture | Parameters | Embedding parameters | Counted MACs at 512 semantic positions | Median forward | Empirical sample p95 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 6 × 256, GEGLU 768, vocabulary 8,192 | 7,236,616 | 2,099,200 | 3.423B | 40.15 ms | 45.44 ms |
| 7 × 256, GEGLU 384, vocabulary 50,368 | 16,819,720 | 12,896,256 | 2.937B | 34.86 ms | 40.77 ms |
| 4 × 192, GELU 768, vocabulary 8,192 | 3,355,784 | 1,574,400 | 1.309B | 17.30 ms | 20.54 ms |
| 4 × 256, GEGLU 512, vocabulary 8,192 + byte path | 4,797,965 | 2,115,584 | 1.923B | 25.18 ms | 28.58 ms |

These are observations from one paired screening run. The p95 column is the nearest-rank percentile of 40 samples, not a reliable production tail-latency estimate. No statistical performance-superiority claim is made.

The seven-layer configuration is a **generic topology proxy**, motivated by a narrow pretrained encoder. It does not implement a particular checkpoint, its alternating local/global attention, or its optimized runtime. All encoders here use four attention heads, LayerNorm pre-normalization, RoPE, dense bidirectional PyTorch scaled-dot-product attention, and a final LayerNorm. GEGLU and GELU implementations share the same block code; no custom kernel or compilation is used.

The hybrid includes:

- Subword embeddings and eight-category structural embeddings; four complete semantic encoder blocks.
- A 256-entry, 64-dimensional byte embedding and two residual depthwise-kernel-5/pointwise convolution blocks.
- Semantic projection 256→64 once per subword position, then a gather to every byte position.
- Concatenation with the byte path, projection 128→64, GELU, LayerNorm, and five boundary-label logits per byte.
- A shared 192→64→8 purpose head applied to eight preselected synthetic spans using start, end, and pooled semantic features.

There are exactly 2,048 synthetic bytes for the hybrid's 512 synthetic subword tokens. The mapping assigns four bytes to each token. This is a **sizing heuristic**, not an observed tokenizer expansion ratio or evidence that these models receive equivalent linguistic information. Candidate selection, span decoding, and real tokenizer/source-offset mapping are excluded.

## Broader screen and its limits

`results.json` contains a completed unpinned screen of five architectures at 128 and 512 semantic positions with one and four threads. Its full samples show substantial scheduling/timing variability. In the four-thread, 512-position group, medians ranged from 16.26 ms for the small GELU control to 43.46 ms for the original six-layer GEGLU design. Those timings should not be silently mixed with the pinned run.

This screen also includes a byte-only alternative: local 96-dimensional byte features, fixed stride-four convolution, a 4 × 192 GELU encoder, and restoration to every original byte position. It has 1,919,048 parameters. Its unpinned four-thread forward at 2,048 raw bytes → 512 semantic positions was 19.23 ms median / 44.55 ms sample p95. Restoring one output slot per byte preserves available output positions; it does **not** prove that the compressed semantic features preserve all information. The accuracy cost of compression is unmeasured.

`initial_partial_console.json` preserves rounded console aggregates from the first run. Its 110-process-CPU-second guard stopped it during the final 1,024-position/four-thread group. The original script persisted only at completion, so its raw samples were lost. That failure is retained explicitly; the script now saves each completed group and saves partial samples when its CPU budget stops a run. The initial one-thread, 1,024-position group completed, but should be treated as exploratory evidence only.

The two subsequently completed runs consumed approximately 58 and 22 process CPU seconds, respectively. The first interrupted run consumed slightly over 110 process CPU seconds. No training was attempted.

## Environment and measurement boundary

- Existing uv-managed Poste runtime: Python 3.12.11, PyTorch 2.8.0+cpu, MKL and oneDNN, AVX2 build; Linux x86-64.
- AC power was connected. The observed scaling governor was `powersave`, energy-performance preference `performance`, and platform profile `performance`; these were read, not modified.
- CPU affinity and load averages are recorded in the JSON outputs. Thermal state, package energy, background contention, and frequency were not controlled or exhaustively sampled.
- Full model forward is timed in `torch.inference_mode()` with FP32 parameters. No tokenization, MIME/HTML processing, weight load, Python import, Go/IPC, calibration, clipboard, or actual extraction decoding is timed.
- Parameter storage counts are exact for these Python module definitions. They are **not process RSS**. The one-byte-per-parameter entry is an arithmetic bound, not an actual quantized artifact; scales and parameters retained in higher precision would add storage.
- MAC estimates count linear layers, convolutions, and both attention matrix multiplications. Normalization, activations, softmax, RoPE, embeddings, copies, biases, and pooling are excluded. One MAC is one multiplication plus accumulation; it is not one FLOP.
- ONNX and ONNX Runtime were absent from the reused environment during the first screens. The later isolated-runtime follow-up below installed them separately and measured export and selective quantization.

Avoid comparing these timings numerically with previously recorded GLiNER timings as if they were a paired benchmark. The previous pipeline includes tokenization and other model work, and the CPU conditions were different.

## ONNX Runtime follow-up

`onnx_probe.py` and `results_onnx.json` add a bounded paired comparison of the small subword control and full hybrid. An isolated, ignored uv environment installed the packages pinned in `requirements-onnx.txt`; PyTorch was reused from the existing CPU runtime via a fallback Python import path. This did not modify Poste's live environment or download another PyTorch build. ONNX and ORT wheels totaled about 41 MiB; additional dependencies were small or cached.

Static-shape export uses opset 17 and PyTorch's legacy TorchScript exporter. ONNX checker passed for both FP32 and quantized models. FP32 outputs passed `allclose(rtol=1e-4, atol=1e-5)` against the same PyTorch weights and random inputs. Maximum absolute error was approximately 1.6e-6 or less, and no argmax changed. This checks these synthetic exported inputs; it does not establish correctness for dynamic lengths or every possible input.

ORT 1.30.0 used CPUExecutionProvider, all graph optimizations, four intra-op threads, one inter-op thread, and disabled session thread-pool spinning. All six model/runtime combinations were interleaved in random order for 40 repeats after eight warmups, pinned to the same four P cores. Sessions and inputs were created before timing. `session.run` allocation/copy costs are included; tensor/NumPy conversion is excluded. PyTorch and ORT use different thread pools, and the machine remained active; treat observed p95 values as noisy sample summaries.

| Architecture | PyTorch FP32 median | ORT FP32 median | ORT dynamic INT8 median / sample p95 | FP32 / INT8 ONNX bytes |
| --- | ---: | ---: | ---: | ---: |
| 4 × 192 GELU subword control | 17.95 ms | 16.42 ms | 11.74 / 17.14 ms | 15,068,392 / 9,845,647 |
| 4 × 256 GEGLU + full byte path | 23.64 ms | 24.23 ms | 18.77 / 22.06 ms | 21,377,422 / 13,513,437 |

Selective dynamic quantization uses signed per-channel INT8 constant weights for MatMul/Gemm with dynamically quantized activations. The exported graphs contain 18 and 21 `MatMulInteger` operators, respectively. Embeddings, convolutions, norms, and attention's nonconstant matrix products are outside this weight quantization. Therefore these are **not all-INT8 models**, and their storage does not approach one byte per model parameter.

On this single random input, quantization changed the boundary argmax at 3/512 positions (0.586%) in the control and 23/2,048 positions (1.123%) in the hybrid. Maximum absolute boundary-logit errors were 0.0255 and 0.0407. Purpose-head argmax did not change for either model. **These are numerical differences on untrained random networks, not measured extraction errors, accuracy losses, or evidence that quantization is safe.** A trained model needs separate boundary/false-positive evaluation and possibly quantization-aware training.

In this first ONNX run, the hybrid's observed INT8 median remained above 15 ms before tokenization, parsing, candidate decoding, and Go/IPC. The smaller control was faster but lacked the full byte boundary path, motivating the matched-head comparison below. Cold startup, RSS, serialized-session behavior, energy, and real multilingual/tokenizer expansion remain unmeasured.

This follow-up's measured post-import work completed in 8.8 wall seconds and 22.6 process CPU seconds. Model construction, export, preprocessing, quantization, session construction, parity checks, and warmups contribute to those elapsed figures but are outside individual forward timings. Generated ONNX binaries and the isolated environment are excluded by the local `.gitignore`.

To recreate the isolated environment:

```sh
uv venv --python 3.12 research/otp_architecture_probe/.venv-onnx
uv pip install --python research/otp_architecture_probe/.venv-onnx/bin/python \
  -r research/otp_architecture_probe/requirements-onnx.txt
```

Point `POSTE_TORCH_SITE_PACKAGES` at an existing uv environment's Python 3.12 `site-packages` containing `torch==2.8.0+cpu`, then run:

```sh
taskset -c 1,3,6,8 research/otp_architecture_probe/.venv-onnx/bin/python \
  research/otp_architecture_probe/onnx_probe.py
```

The environment variable must be exported or supplied before this command. The architecture script and ONNX script hashes, package versions, output differences, exact file sizes, operator counts, and all raw timing samples are recorded in `results_onnx.json`. Current [official ORT quantization documentation](https://onnxruntime.ai/docs/performance/model-optimizations/quantization.html) was retrieved through Context7 before implementation.

## Final matched-head hybrid comparison

`results_onnx_hybrid_sizes.json` records the final bounded follow-up. Both hybrids have the same 64-dimensional byte embedding, two local convolution blocks, full byte-position restoration, five-class boundary head, and eight-candidate purpose head. The semantic width and FFN form change, along with the corresponding embedding width and semantic-to-byte projection input width. This compares two deployment candidates; it does not isolate the causal effect of width. It is more useful than comparing a complete hybrid with the bare subword control, whose heads solve a simpler problem.

| Architecture | Parameters | ORT FP32 median | ORT dynamic INT8 median / sample p95 | FP32 / INT8 ONNX bytes |
| --- | ---: | ---: | ---: | ---: |
| Bare 4 × 192 GELU control | 3,355,784 | 16.03 ms | 11.76 / 17.37 ms | 15,068,392 / 9,845,647 |
| Full 4 × 192 GELU 768 hybrid + byte64 | 3,413,645 | 17.88 ms | 13.07 / 17.05 ms | 15,310,210 / 9,999,251 |
| Full 4 × 256 GEGLU 512 hybrid + byte64 | 4,797,965 | 22.95 ms | 15.79 / 20.50 ms | 21,377,422 / 13,513,437 |

All nine model/runtime combinations, including PyTorch forwards stored in the JSON, used 40 randomized paired rounds on the same four P cores and static 512-token shapes. The full hybrids both process 2,048 synthetic bytes and eight fixed candidate spans. The run completed in 12.0 wall seconds / 30.8 process CPU seconds after imports, including untimed setup. The initial 256-wide INT8 observation of 18.77 ms is retained alongside the new 15.79 ms observation; these are separate active-laptop runs, not interchangeable numbers or evidence that the model changed.

The new 192-wide hybrid's FP32 export passed the same output parity check (maximum boundary error 1.2e-6, no argmax changes). Dynamic INT8 changed 19/2,048 random boundary argmax positions (0.928%); maximum boundary-logit error was 0.0462. Purpose argmax did not change. As above, these are random-network numerical diagnostics, not task-accuracy measurements.

Use the smaller full hybrid as a **candidate to train**, with the wider one as a capacity control. The measured forward median leaves little margin under 15 ms for the rest of the actual application; its sample p95 already exceeds 15 ms. A real release decision needs trained-model precision/recall/abstention evaluation, source-boundary checks, quantization validation, full-pipeline timings, and controlled repeated measurements on target CPUs.

Reproduce with the same isolated environment and exported `POSTE_TORCH_SITE_PACKAGES`:

```sh
taskset -c 1,3,6,8 research/otp_architecture_probe/.venv-onnx/bin/python \
  research/otp_architecture_probe/onnx_probe.py \
  --models subword_4x192_gelu768 hybrid_4x256_geglu512_byte64 \
    hybrid_4x192_gelu768_byte64 \
  --cpu-budget-seconds 55 \
  --output research/otp_architecture_probe/results_onnx_hybrid_sizes.json
```

**Provenance:** earlier JSON files were kept unchanged when the hybrid class was parameterized. Where recorded, their script hashes identify the source at those runs; the final comparison records new hashes. The initial unpinned `results.json` predates source-hash recording. The original 256-wide architecture remains the class default, and its export sizes and numerical-comparison results match the previous run exactly. CLI model/output selection and the 192-wide variant were added for the final comparison; old run hashes are not rewritten to pretend they used the final script.

## Reproduce

From the repository root, use the existing locked runtime dependencies through uv:

```sh
uv run --project internal/otp/runtime --frozen python \
  research/otp_architecture_probe/probe.py \
  --models subword_6x256_geglu768 subword_6x256_gelu1024 \
    subword_4x192_gelu768 bytes_stride4_4x192_gelu768 \
    subword_7x256_geglu384_vocab50368 \
  --lengths 128 512 --output research/otp_architecture_probe/results.json
```

For the pinned hybrid comparison, **check the current machine's core topology first**. CPU numbers below are specific to the observed laptop:

```sh
lscpu -e=CPU,CORE,MAXMHZ,MINMHZ
taskset -c 1,3,6,8 uv run --project internal/otp/runtime --frozen python \
  research/otp_architecture_probe/probe.py \
  --models subword_6x256_geglu768 subword_4x192_gelu768 \
    subword_7x256_geglu384_vocab50368 hybrid_4x256_geglu512_byte64 \
  --lengths 512 --threads 4 --cpu-budget-seconds 55 \
  --output research/otp_architecture_probe/results_pinned_hybrid.json
```

The recorded runs called the already installed Python executable in Poste's uv-created cache directly, so no environment synchronization or downloads occurred. The commands above may create the repository's runtime environment if it is not already prepared. They load no pretrained checkpoint. Forward shape and finite-output checks run outside timed regions, including a non-multiple-of-four byte input for the stride model.
