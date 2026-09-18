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
The worker stays warm until canceled or the app exits. No email text is sent to a
hosted model, stored as model input, or logged by the worker.

## Synthetic check, 2026-09-18

`testdata/emails.json` contains synthetic messages, not user mail. Eleven
**development cases** informed schema selection. Twenty separately authored
**holdout cases** were evaluated once after the pipeline was fixed; they were
not used for subsequent tuning. This is a small smoke evaluation, not a general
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
