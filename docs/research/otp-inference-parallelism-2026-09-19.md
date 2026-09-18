# CPU inference parallelism for the OTP specialist

Research and implementation analysis, 2026-09-19. This extends the [specialist design](otp-specialist-design-2026-09-19.md). Proposed changes below are hypotheses unless explicitly described as measured or implemented. The training and independent evaluation contract remains unchanged.

## Execution dependencies

The specialist consumes a complete source window, predicts every boundary position simultaneously, and copies exact source spans. There is no autoregressive output-token loop or generative KV cache. Its execution graph is:

```mermaid
flowchart LR
    A[Normalized source] --> B[Lossless BPE and byte alignment]
    B --> C[Four sequential semantic layers]
    B --> D[Two local byte convolution blocks]
    C --> E[Align and fuse features]
    D --> E
    E --> F[All byte boundary scores]
    F --> G[Legal source-span decoding]
    E --> H[Cached span features]
    G --> I[Classify all candidates together]
    H --> I
    I --> J[Merge every window and select action]
```

Each semantic layer depends on the preceding layer. Matrix operations within a layer can use several cores, while positions and attention heads provide independent work inside those operations. The byte branch is independent of the semantic branch until fusion. Every window can run independently, subject to a final merge. Candidate purpose/status classification reuses cached features; discovering thirteen candidates does not require thirteen encoder passes.

Window independence has a semantic limit: a code whose only explanation occurs in a different window is not guaranteed to be classified correctly. Complete coverage is necessary but insufficient. The implementation conservatively quarantines boundary fragments and refuses an action when an above-threshold fragment remains unresolved. It never joins arbitrary fragments into an invented code.

## Parallelism choices

| Level | Candidate implementation | Expected benefit | Main cost or correctness condition |
| --- | --- | --- | --- |
| Arithmetic inside an operator | SIMD and 1/2/4 CPU threads | Faster sufficiently large projections/convolutions | Small operators can lose to barriers and wakeups |
| Independent graph branches | Semantic and local-byte branch scheduled concurrently | Reduce the shorter branch's contribution to latency | Shared core budget; branch imbalance limits improvement |
| Candidates in one message | One tensor of all spans and one cached classification call | Avoid repeated encoder work | Candidate count must remain dynamic, including zero |
| Independent source windows | Batch equal-length windows or use bounded concurrent calls | Lower completion time for long mail | Wait for all windows before choosing copy versus picker |
| Different messages | Small batches or a bounded request pool | Increase mailbox processing throughput | Queueing and padding can increase interactive latency |
| Pipeline stages | Tokenize next work while native inference handles current work | Better utilization in a sustained queue | Python portions retain the GIL; extra queues consume memory |

ONNX Runtime distinguishes threads inside an operator from parallel execution of independent graph nodes. Its documentation explicitly warns that parallel graph execution can hurt graphs with little branching. Separately created sessions have their own pools unless a global pool is configured; multiplying sessions can therefore oversubscribe cores. The experiment explicitly sets thread counts and disables spinning rather than depending on defaults. [ONNX Runtime thread management](https://onnxruntime.ai/docs/performance/tune-performance/threading.html), [session thread-pool implementation](https://github.com/microsoft/onnxruntime/blob/main/onnxruntime/core/framework/session_options.h).

OpenVINO exposes separate latency and throughput policies and schedules inference streams on available CPU cores. Its hybrid-CPU controls distinguish performance and efficiency cores. This supports testing core topology explicitly, but does not establish that OpenVINO is faster for this particular exported graph. It remains a backend comparison, with output parity required. [OpenVINO performance hints](https://docs.openvino.ai/2026/openvino-workflow/running-inference/optimize-inference/high-level-performance-hints.html), [CPU scheduling](https://docs.openvino.ai/2024/openvino-workflow/running-inference/inference-devices-and-modes/cpu-device/performance-hint-and-thread-scheduling.html).

The local Core Ultra 9 185H reports AVX2 and AVX-VNNI, but not AVX-512 or AMX-INT8. Server measurements that depend on those absent instructions are not device predictions. The first comparison holds the allocation to four distinct performance cores; efficiency cores, SMT, and unpinned scheduling are separate experiments.

## Why more threads may not help

For the current width192, hidden768, four-layer encoder, the approximate multiply-accumulate count per layer is:

`4*T*192^2 + 2*T*192*768 + 2*T^2*192`.

This counts QKV/output projections, feed-forward projections, and attention products. It excludes normalization, nonlinearities, masking, rotary positions, and byte processing. At64 tokens it is about29.9million MACs per layer; at512 tokens it is327.2million. Short OTP emails and full windows are materially different workloads. Neither parameter count nor asymptotic attention complexity predicts their measured latency by itself.

Dense projections dominate the arithmetic of short windows. Replacing quadratic attention with a fashionable linear operation could leave most work unchanged while adding less optimized kernels. Conversely, a fused kernel that reduces temporary allocations and memory traffic can help without reducing operation count. FlashAttention demonstrates this principle on GPUs; its reported GPU gains do not establish a CPU speedup here. [FlashAttention paper](https://arxiv.org/abs/2205.14135).

If semantic compute takes `S`, the independent byte branch takes `B`, and downstream work takes `R`, ideal branch overlap changes `S+B+R` to `max(S,B)+R`. This optimistic bound ignores contention and scheduling. It immediately limits the value of parallelizing a very small byte branch alongside a much larger semantic encoder. Profiling determines whether that experiment is worth retaining.

The exported model has two sessions: encoder and cached span head. Allocating four intra-op threads to both does not mean the process has only four threads. The head is small enough that a single-thread head plus a tuned encoder is a concrete candidate. A native deployment can use a global pool shared by sessions; a research Python driver must report its actual process thread count and affinity.

## Single-message latency and mailbox throughput

For an interactive copy request, begin work immediately. Do not wait to accumulate other emails merely to improve a throughput number. If a single message has several windows, they are already available for parallel scheduling without waiting for external arrivals. Reassemble the full result before publishing a copy action: an unfinished later window may contain a second valid code.

For a mailbox queue, compare bounded concurrency against length-bucketed batches. Padding one32-token message to512 tokens beside a long message wastes work; bucket by both semantic-token and source-byte lengths. Keep an urgent interactive queue separate from background work, and bound queued windows and cached activations. The scheduler may cancel work whose message selection is no longer current, but an incomplete result must never become an apparently complete OTP result.

Measure three different quantities: service latency for one request, response latency including queue delay, and completed messages per second. Dividing a batch's duration by its size yields amortized work per message; it is not the latency experienced by each message. The current probe must retain raw per-request and batch completion samples rather than conflating them.

For heterogeneous machines, compare separate streams assigned to homogeneous core groups before combining performance and efficiency cores inside every small operator. The proposal is a scheduling hypothesis, not an instruction to seize all cores from the user's desktop. A portable default requires measurements on more than this one laptop.

## Removing the remaining serial work

The first implementation improvement is already present: inference tokenization, source alignment, windowing, and legal decoding can run without importing PyTorch. A NumPy batch goes directly to ONNX Runtime. Training imports PyTorch only when its tensor adapter or target builder is used. This eliminates training-framework loading and redundant tensor conversions from the deployed text path.

The legal decoder currently has a short sequential recurrence and backtrace in Python. Python threads do not parallelize that bytecode under the project's CPython3.12 interpreter. Native ONNX computation can run while other work proceeds, but wrapping the entire Python pipeline in a thread pool cannot be assumed to scale linearly. A compiled decoder that releases the GIL is preferable to several heavyweight Python model processes if profiling identifies decoding as material. [Python threading documentation](https://docs.python.org/3.13/library/threading.html).

An exact parallel decoder is mathematically possible. A finite-state Viterbi recurrence can be expressed as associative max-plus transition composition; a parallel prefix scan reduces dependency depth, followed by path recovery. Published HMM work establishes the general construction. For our five tags and short windows, extra intermediate matrices, memory traffic, tie-breaking, and synchronization may make a compiled sequential loop faster. Any replacement must match the existing legal UTF-8 spans and deterministic tie behavior on exhaustive short sequences. [Temporal Parallelization of Inference in Hidden Markov Models](https://arxiv.org/abs/2102.05743).

## Architecture experiments motivated by parallelism

These are proposed ablations; they are not new validated results or claims of research novelty.

1. **Move purpose prediction before span decoding.** Add dense per-position purpose/status outputs alongside boundary logits. Decode spans and aggregate the dense predictions afterward. This removes the dependency that currently launches the small second ONNX graph only after CPU span decoding. Train against exact annotated positions, then distill the existing span head where teacher and gold agree. It changes the model: endpoint-plus-span-mean classification is not algebraically equivalent to averaging per-byte classifications. Compare exact actions, stale-code rejection, and all valid picker values before adopting it.
2. **Keep the current span model but fuse its postprocessing.** Prefix sums already make each candidate mean independent of span length after one scan. A native postprocessor can decode, gather endpoints, calculate means, and apply the small head with cached weights. This avoids another runtime crossing while preserving the trained computation up to numerical tolerance. Prioritize this if the head launch and Python decoding dominate, rather than retraining prematurely.
3. **Provide global context to parallel windows.** Encode subject and compact block summaries once, then condition every local window on that representation. This can preserve distant purpose/status evidence without serially passing recurrent state between windows. Train the exact architecture with distant role reversals and ambiguous references; do not let summaries copy or transform code values. Bound the number of summaries and account for the shared preprocessing barrier. This is a more substantial quality/latency experiment than simple overlap.
4. **Compare shallower, wider students at the same measured CPU cost.** Layer depth is serial, whereas width offers larger matrix operations. A two- or three-layer student could have a shorter critical path, but larger projections increase arithmetic and memory traffic. Distill at aligned source positions and compare quality at the measured latency budget; equal parameter counts alone are not a fair constraint.

Adaptive exits remain a later experiment. Premature acceptance can hide another code farther down a message, so an exit decision cannot simply stop reading after the first confident candidate. Any early exit needs a complete-message coverage argument and a separately calibrated risk policy.

## Measurement contract

Use a trained checkpoint and preserve its hash, tokenizer hash, ONNX graph hashes, runtime version, affinity, session options, process thread count, and resident-memory observations. Compare identical message/window sets, warm up each shape, randomize configuration order, and retain all failures and numerical disagreements.

The sweep includes intra-op1/2/4, equal-length batch1/2/4/8, concurrency1/2/4 under the same four-core allocation, and sequential versus inter-op2 graph scheduling. Separate model-only prepared-array timings from the full tokenizer/decoder/head path. Record stage times and p50/p95, use several repeats, and run without concurrent training. The strict short-message and full512-token probes answer different questions. Cold startup and MIME/HTML normalization remain separately reported until the entire product path is measured.

Before this sweep, the trained INT8 export matched thresholded actions on1,024 reused development messages. Four short development examples took approximately3.8–6.7ms each for tokenization through candidate classification using four pinned performance cores. Those are limited workload measurements, not a universal latency guarantee, and precede the new Torch-free adapter. Quantization changed some ranking scores despite preserving threshold0.5 actions, so the actual deployment variant requires its own calibration.

## Measured scheduling results

The authoritative guarded run used33 fresh process-rounds,2,112 timed windows and528 warmup windows. All prediction counts, unique IDs, exact spans, diagnostic labels and threshold0.5 action sets matched the serial reference; maximum ranking-score drift was8.19e-12. Both reference workloads exercised two proposals, including an exact eligible gold value. Every worker remained Torch-free. [Committed results and protocol](../../research/otp_specialist/evidence/parallel-inference-v1.json).

| 512-token,1,556-byte workload | Median service | Sample p95 | Completed windows/s |
| --- | ---: | ---: | ---: |
| One caller, one encoder thread |28.82ms|34.48ms|34.0|
| One caller, two encoder threads |20.54ms|24.98ms|47.3|
| One caller, four encoder threads |18.48ms|22.04ms|53.5|
| Two concurrent callers, two encoder threads |26.30ms|29.27ms|75.7|
| Four concurrent callers, one encoder thread |35.11ms|55.91ms|94.6|
| Batch eight, one encoder thread |274.50ms per batch|285.38ms per batch|29.1|
| Parallel graph execution, inter-op two |28.32ms|29.91ms|36.0|

Four callers reduced the median completion time of a16-window burst from468.47ms to169.46ms, while increasing each request's service latency. This is a throughput win, not a single-request latency win. The2640 attempted warmup/timed outputs all remained in validation; no failed process-round was omitted.

The64-token,230-byte workload had medians2.36/2.11/2.18ms with1/2/4 encoder threads. The observed differences are small; three rounds do not establish statistical superiority for a short-message thread count. A latency policy should begin with one or two threads for short inputs and test four for full windows. A queued-work policy can use four one-thread callers under the tested four-core affinity. These are prototype operating points, not a portable scheduler already installed in Poste.

For a long window with four encoder threads, median stages were approximately0.686ms tokenization,16.287ms encoding,1.099ms decoding/candidate preparation,0.314ms cached classification, and0.029ms formatting. Separately taking each stage's median need not sum exactly to the median total. The encoder dominates; eliminating all decoder work would still leave most latency intact.

Observed full text-runtime RSS was roughly90MiB after loading,124MiB after sequential work,193MiB with four callers, and359MiB for batch eight. These are process observations including the runtime, not weight-file sizes. Resident thread counts describe created pools, not simultaneous CPU consumption. Giving extra threads to the tiny classification graph created additional resident pools without an established benefit.

This sweep repeats identical content to control shapes and dynamic INT8 batch scaling. It establishes scheduling equivalence for those workloads, not heterogeneous-batch quality. Input diversity, sustained thermal behavior, idle energy, CPU contention from a busy desktop, cold requests, MIME normalization and Go/UI integration remain separate measurements. Therefore do not silently switch a calibrated batch-one deployment into mixed-message batching.

## Native decoding result

An optional C++17 decoder now reproduces the exact float64 recurrence, Unicode endpoint constraints and tie priorities. It builds explicitly into ignored artifacts; importing the module never invokes a compiler. `POSTE_OTP_DECODER=native` selects it, while the default remains Python. The library path, source hash and compiled-binary hash can be frozen with a calibrated operating point.

| Complete boundary decoding only | Python median | Native median | Ratio |
| --- | ---: | ---: | ---: |
|256bytes|0.1301ms|0.0816ms|1.59×|
|2,048bytes|1.1747ms|0.4448ms|2.64×|
|8,192bytes|4.9346ms|2.1936ms|2.25×|

The recurrence alone improved more, but complete decoding retains Python array preparation and span construction. Four-thread native decoder throughput scaled by0.81×/1.09×/1.28× for the three sizes, so releasing the recurrence's GIL did not create linear whole-decoder scaling. Six parity/FFI/import/concurrency tests passed. These timings exclude model inference and cannot be multiplied into an end-to-end speedup. [Decoder evidence](../../research/otp_specialist/evidence/native-decoder-v1.json).

The measured priority is now clear: keep the encoder shallow, reuse all candidate features, use bounded request concurrency for queued work, and optimize native postprocessing where it is cheap. Parallelizing the small byte branch or inventing a parallel prefix decoder is lower priority than encoder kernels and task quality. A separately distilled dense purpose head remains worthwhile only if the saved launch/processing cost justifies any accuracy loss.
