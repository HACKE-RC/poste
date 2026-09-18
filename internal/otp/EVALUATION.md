# GLiNER2.5 Small OTP extraction

Poste runs `fastino/gliner2.5-small-v1` (74M parameters), revision
`f1e4d8fdd6fe328f45dee6aca3e6a07c9db4296e`, with the official `gliner2==2.0.0`
framework, PyTorch 2.8.0 CPU, and the committed uv lockfile. No fine-tuning.

## Pipeline

The existing HTML parser removes hidden content and quoted replies; link
locations are excluded. The subject and current message body go to the local
model through anonymous pipes. There are no regular expressions for deciding
which strings are OTPs. GLiNER extracts spans with the schema in `runtime/worker.py`
(threshold 0.5). Its classification task can veto a span when the surrounding
context receives a non-authentication label with score >= 0.9. These scores are
model scores, **not calibrated probabilities**. The Go client validates every
returned span against the original input before copying, preserving leading
zeroes and formatting. Multiple distinct spans open the existing picker.

Long text uses the framework's overlapping 384-word chunks (64-word overlap,
batch size 2), bounded to 65,536 characters. Raw MIME body/HTML is capped at
64 KiB before parsing; content past that limit is not searched. Inference is
on demand, asynchronous, and cached for the last requested message per account.
Switching messages/accounts cancels pending work and stale results cannot copy.
The worker stays warm until the app exits. Canceled requests are drained and discarded without unloading the model; hung workers are stopped after a bounded grace period. No email text is sent to a
hosted model, stored as model input, or logged by the worker.

## Synthetic check, 2026-09-18

`testdata/emails.json` contains synthetic messages, not user mail. Eleven
**development cases** informed schema selection. Twenty separately authored
**holdout cases** were evaluated once after the pipeline was fixed; they were
not used to tune the schema in that release. Later performance work reuses these
fixtures as regression cases, not as a fresh holdout. This is a small smoke evaluation, not a general
OTP benchmark. Full per-case results are in `testdata/results.json`.

| Split | Exact message results | Correct codes | Extra codes | Missed codes | Median warm inference |
| --- | --- | --- | --- | --- | --- |
| Development | 10 / 11 | 8 | 1 | 0 | 63.5 ms |
| Holdout | 18 / 20 | 12 | 1 | 1 | 68.9 ms |

Cached model load took **5.24 seconds** on this machine with four CPU threads;
this excludes first-time installation/download. Warm timings measure Python
inference, not Go startup or clipboard transport. Once prepared, the model warms
in the background at app startup so it does not block opening mail.

The Microsoft-style full template (synthetic address and `004219`) passed,
including ignoring the postal code. Both codes in the simple multiple-code
example passed. Remaining failures are intentionally recorded:

- Development: a message about code expiry and an amount extracted `1234.56`.
- Holdout: an invoice's customer reference was mistaken for an OTP.
- Holdout: a mixed alphanumeric/numeric two-code message missed the alphanumeric
  code while finding the numeric one.

Small is English-only. Other languages, arbitrary long mail, malformed markup,
and broad real-world provider coverage are not established by this check.

## Reproduce

From the repository root (requires `uv`; first run downloads public dependencies
and weights):

```sh
uv run --project internal/otp/runtime --frozen python internal/otp/runtime/evaluate.py
POSTE_TEST_REAL_OTP=1 go test ./internal/otp -run '^TestRealGLiNERSmall$' -v -count=1
```

The explicit Go integration test exercises the embedded runtime, stdio protocol,
source offsets, a single-use code, multiple codes, coupon rejection, and a code
past the first long-document chunk. Ordinary `go test -race ./...` never downloads
or runs a model; it tests process reuse/retry/cancellation, invalid spans, UI
asynchrony, stale/account-switched results, cache behavior, and the picker with
injected spans and a fake clipboard.

Upstream: [model card](https://huggingface.co/fastino/gliner2.5-small-v1),
[official framework](https://github.com/fastino-ai/GLiNER2).

## Inference optimization, 0.13.2

Comparison against `dd74472`, measured on the same Intel Core Ultra 9 185H
using the same loaded FP32 model, four CPU threads, and seven repetitions.
Baseline/optimized execution order alternates, as does fixture traversal.
The final measurement ran after the Go tests and integration checks completed.
All **33 cases** (the original 31 plus two long messages) produced exactly the
same extracted code sets for both implementations across all repetitions.
These are reused regression fixtures, not new evidence of general accuracy.
Full paired measurements: `testdata/performance.json`.

| Case | Baseline median | Optimized median |
| --- | --- | --- |
| Microsoft template | 77.58 ms | 73.57 ms |
| Two short codes | 75.66 ms | 51.74 ms |
| Two account codes | 79.55 ms | 53.69 ms |
| Long message, one code | 274.71 ms | 280.13 ms |
| Long message, two separate contexts | 161.53 ms | 130.89 ms |
| Median of all case medians | 54.02 ms | 53.51 ms |

The gain is concentrated in multiple-code messages: identical classifier inputs
are evaluated once, and distinct inputs use the framework's batch classifier.
Single-code work is largely unchanged. These timings are local observations,
not a hardware-independent speed guarantee. Cached model startup still took
**4.98 seconds**; it happens in the background but an early first request may
still wait for it.

Navigation previously killed an in-flight worker, imposing another cold model
load on a later attempt. Canceled callers now return immediately while the
client drains and discards that response. The next request reuses the same
worker, never the canceled result. A 30-second bound kills a stuck worker;
app shutdown still stops it immediately. Regression tests verify reuse, source
isolation, recovery from a hung request, and shutdown.

Explored but **not shipped**:

- Framework FP16 conversion: ~228 ms median versus ~52 ms FP32 in the exploratory
  sweep, and a large long-message slowdown on this CPU.
- Whole-encoder dynamic INT8: ~57 → 44 ms, but introduced a false positive.
- Feed-forward-only INT8: introduced extra matches and changed a code's boundary.
- A joint extraction/classification schema: 26/31 exact results versus 28/31
  for the existing pipeline, so rejected.
- One, two, or eight CPU threads: slower than four in the exploratory sweeps.

Reproduce the final paired comparison with the same weights and runtime:

```sh
git show dd74472:internal/otp/runtime/worker.py > /tmp/poste-baseline-worker.py
uv run --project internal/otp/runtime --frozen python internal/otp/runtime/benchmark.py \
  --baseline-worker /tmp/poste-baseline-worker.py --repeats 7
```

The benchmark fails if the two implementations return different code sets or
invalid source spans. It intentionally shares the model to isolate inference
scheduling changes; it does not measure clipboard or UI latency.
