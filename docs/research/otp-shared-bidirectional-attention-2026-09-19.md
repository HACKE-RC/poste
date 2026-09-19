# Sharing source work without deleting bidirectional interaction

Status: mathematical prototype only. No pretrained model calls, QA training,
OTP transfer measurement, or latency result. The current experiment only lets
the question read the source. This note describes a possible separate control
if that direction does not teach sufficient occurrence binding.

## The missing comparison

Late source-to-question attention makes source token states depend on the
question. That may help separate two occurrences with different contextual
roles. Repeating the full source encoder for eleven OTP questions would be
wasteful. Even at one late block, naively repeating source self-attention
duplicates the same quadratic operation eleven times.

The lower six layers already produce source-independent-of-question H6 and
question-independent-of-source query prefixes. At the input of the last block,
source queries, keys and values therefore remain identical across questions.
This enables exact reuse within that block. It does not establish that the
extra interaction will improve extraction.

## Exact attention merge

For a source query vector q, partition the keys into source D and one question
P. With scaled dot-product logits, compute each partition's normalized output
A_D and A_P and log normalizers l_D and l_P. Let t = logaddexp(l_D, l_P). Then

```
A_(D union P) = exp(l_D - t) A_D + exp(l_P - t) A_P
```

Compute the D state once per source/head/source-token. Compute P states for
each question, and broadcast the D state across questions when merging. The
source-to-question and question-to-source paths both exist. Query self-attention
remains present. Each question is a separate joint pair: questions do not see
other questions. Masks and rotary positions must match the chosen reference
exactly. The current separate zero-based positions do not equal the positions
of a conventional concatenated encoder input.

This is the standard partitionable softmax calculation underlying
[online normalization](https://arxiv.org/abs/1805.02867) and
[FlashAttention](https://arxiv.org/abs/2205.14135). The research hypothesis is
whether this reuse makes a stronger OTP interaction practical, not invention
of a new attention identity.

## Cost and limits

For source length L, Q questions of length H, and width d, the source-source
attention costs O(L²d) once. The cross terms cost O(QLHd); question self-attention
costs O(QH²d). Source output projection and feed-forward operations still need
O(QLd²) work because their inputs depend on each question. Source K/V and query
K/V projections at the block input can be shared. This removes repeated
quadratic attention, not all repeated source work.

After this block, source states differ by question. Deeper bidirectional blocks
cannot reuse the same source attention state without changing the model. All
training paths must remain live; detach would change gradients. Attention
dropout must be zero, or independently sampled dropout would break the stated
equivalence. Chunking bounds one call's temporary allocation but does not remove
the total saved autograd graph.

The reference `partitioned_attention.py` materializes attention logits and
returns output plus log normalizer. It is for mathematical validation. Standard
SDPA's output alone does not provide the log normalizer required by the merge.
An efficient implementation would need a suitable kernel or tiled state
calculation, followed by an actual hardware benchmark. No speedup is claimed.

## Validation before any model experiment

Eight synthetic tests compare merged attention against concatenating keys:
outputs, log normalizers, gradients for every Q/K/V input, shared-state gradient
accumulation across questions, all-masked/zero-length partitions, masked
nonfinite padding, extreme log normalizers, and explicit score-overflow failure.
Both source and question
gradients must match, not only the forward result.

A future model experiment must additionally compare complete block outputs and
all parameter gradients against a direct bidirectional final block, preserving
the native residual, norms, rotary positions and MLP. Only then can the same QA
checkpoint/data/schedule isolate adding the reverse attention direction. The
existing frozen experiment must remain unchanged.
