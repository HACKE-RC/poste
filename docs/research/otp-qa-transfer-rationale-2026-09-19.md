# Exact-occurrence pretraining and OTP transfer

Status: prospective transfer rationale. The native QA warmup is running;
neither QA nor downstream transfer quality is established by this document.

## Why change the intermediate task

The completed [encoder transfer](otp-semantic-otp-transfer-2026-09-19.md)
and [retained verifier](otp-retained-verifier-transfer-2026-09-19.md)
experiments improved some negative-message decisions without improving
natural positive extraction. Their harder contextual results also regressed.
Native sentence-pair classification does not directly train answer occurrence
selection. Retaining its comparison head did not resolve that mismatch.

The next intermediate task therefore uses original question-to-span labels.
The model must choose exact endpoints in the supplied passage or its contextual
BOS as NULL. Native impossible examples alone supply NULL supervision. This
teaches a more relevant operation, but Wikipedia QA is still a different domain
from email authorization, currentness, and request attachment.

## Architecture and prior work

[DensePhrases](https://aclanthology.org/2021.acl-long.518/) establishes that
independently encoded questions and contextual phrase endpoints can learn from
reading-comprehension supervision and support downstream slot filling. Its
training includes augmentation, distillation, and negative sampling; its result
does not establish that our 17M backbone and simpler objective will suffice.
The authors explicitly discuss the expressiveness cost of removing cross
attention. Our bilinear pointer is a deliberately measurable control, not an
invention of independently encoded span retrieval.

[DeFormer](https://aclanthology.org/2020.acl-main.411/) keeps independent
question/passage processing in lower layers and restores their interaction in
upper layers. This motivates testing where interaction is necessary, rather
than assuming that full independence or full cross attention is optimal.

The newer [MICE paper](https://arxiv.org/html/2602.16299v1) directly studies
the same Ettin-17M backbone. It separates early contextualization and lets
questions read cached document states through later interaction layers. Its
Ettin-17M separation point is layer 3 of 7. These are ranking experiments,
not extraction experiments; training uses teacher margins and 125,000 updates.
Its detailed results do not support a universal Ettin out-of-domain gain.
Applying interaction masks to an already trained Ettin ranker without adapting
the weights causes severe regressions. These details rule out claiming a free
speedup by deleting attention paths after training.

Our current pointer shares one encoder and a projection, then applies separate
bilinear start/end matrices to pooled question states. The question-independent
source encoding is performed once. Eleven downstream questions can be scored
together against all source positions, after which each proposed byte span
gathers its paired endpoint scores. No autoregressive decoding, label-by-label
source re-encoding, candidate-count cap, or digit-only gate is required.
For source length L, query count Q, head width d, and C proposals, pointer
interaction/scoring is O(LQd + CQ); encoding and projections are additional.
The current byte-to-covering-token lookup also costs O(CL); this is recorded
separately from the pointer computation and has not been optimized for CPU.
Static question states are reusable only while the encoder weights are fixed.
This is a computational design statement, not measured device latency.

## Frozen test

The QA protocol is
`research/otp_specialist/experiments/semantic_qa_warmup_v1.json`:
clean original encoder, fresh 65,920-parameter pointer, 3,000 updates of 32,
96,000 distinct native TRAIN examples, and fixed final checkpoint. Article
and duplicate-paragraph groups separate training from the 1,024 diagnostic
examples. Official SQuAD development/test data are not used. Strict occurrence
and text scores are reported separately from native impossible accuracy;
these are not official normalized SQuAD EM/F1 scores.

The next OTP comparison holds architecture, fresh byte heads, optimizer,
80,000-source order, and evaluation policy constant across three arms:

1. Original encoder and fresh pointer.
2. QA-trained encoder and fresh pointer.
3. QA-trained encoder and retained QA pointer.

The second-minus-first comparison tests encoder transfer. The third-minus-second
comparison tests retaining the learned retrieval head. Neither isolates total
compute, because QA warmup adds training. All final checkpoints precede quality
evaluation; no arm is selected by interim development performance.

## What would change the next experiment

If native QA cannot reliably distinguish different questions over one passage,
the bilinear interaction is a candidate bottleneck. A separate future branch
can let question tokens read source states before endpoint scoring, following
the evidence above. It must be trained in that architecture, and it must retain
an otherwise matched independent-pointer control. No such branch has run yet.

If QA succeeds but OTP transfer fails, inspect exact-occurrence coverage,
positive/negative tradeoffs, and retained QA readout behavior after adaptation.
That distinguishes an ineffective intermediate skill from skill loss or a
downstream supervision mismatch. Additional replay or binding supervision must
then be an explicit new experiment, not a retrospective explanation of success.

The source-only offset correction is also part of the transfer contract:
tokenizer offsets may include leading spaces. Content offsets trim token-edge
whitespace independently of gold labels, preserving source text and token IDs.
Unicode pieces covering one character use their complete overlapping group.
Byte-exact OTP proposals remain unchanged even when semantic endpoints cover
a larger token. Those nonexact semantic mappings are counted explicitly.
