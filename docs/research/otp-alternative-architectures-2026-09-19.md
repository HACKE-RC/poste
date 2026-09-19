# Diffusion and recursive refinement for exact OTP extraction

**Recommendation:** test a small, jointly trained, deterministic source-pointer
refiner first. V5 has now failed its main quality gate: broadcast improved
composition actions from 349 to 392/512 but reduced held-wording correctness from
359 to 339/512. Tag diffusion supplies neither the missing referent structure nor
language pretraining. Retain it as a matched-compute comparison after defining
the same explicit relation targets in both arms. Do not begin with code generation,
boundary diffusion, or one-step distillation. These are unrun alternatives, not a
registration or a claim that diffusion wins.

The demonstrated problem is specific: after V4, inline status accuracy is
1,001/1,024 raw and 1,011/1,024 equality, but complete correctness across both
states of 558 training event-target-swap pairs is only 0 and 2. Source boundaries
are already strong. A useful alternative must learn **which event governs which
occurrence**, rather than merely suppress more outputs or recover easy boundaries.
See the [saved diagnosis](../../research/otp_specialist/artifacts/relational-surface-v4-binding-diagnosis.json).

## What the primary evidence supports

| Approach | Architecture and objective | Sequential cost and practical limit |
|---|---|---|
| Masked discrete diffusion | Corrupt categorical labels into MASK; a conditional denoiser predicts clean labels with noise-level-weighted cross-entropy. MDLM derives this as a simplified variational objective. | Labels update in parallel within each round, but rounds remain sequential. Standard MDLM carries unmasked labels unchanged: it cannot revise an already-wrong status without an additional remasking rule. Its unchanged-state caching is not general caching of changing contextual representations. [MDLM, §§3–4](https://arxiv.org/pdf/2406.07524) |
| Continuous boundary/latent diffusion | DiffusionNER adds Gaussian noise to normalized span coordinates. BERT+BiLSTM encodes the source once; span self-attention and source cross-attention predict boundaries/types, with matched classification losses and DDIM sampling. A continuous tag-latent variant would instead diffuse label embeddings and decode them back to categories. | The cached-source design is directly relevant. The boundary target is not: our problem is semantic binding. Its 381M-parameter ACE04 comparison obtained 88.40/88.53/88.57 F1 at 1/5/10 steps, while throughput fell 82.44/57.08/37.10 sentences/s. The authors report slow convergence and stochastic outputs. Thus the paper does not establish large gains from iteration alone. Label-latent geometry/rounding would introduce another unvalidated choice. [DiffusionNER, §§4,6 and limitations](https://aclanthology.org/2023.acl-long.215.pdf) |
| Distilled or consistency diffusion | SDTT makes a student match multi-step teacher distributions, favoring reverse KL. CDLM instead trains agreement across stochastic posterior bridges, with a clean-target anchor. | SDTT studies long-form sampling at 16–64 steps and also evaluates conditional LAMBADA word completion in one forward. This supports eventual short-output compression, not skipping the competent-teacher prerequisite. CDLM explicitly targets 4–8 steps and does not solve general one-step joint-distribution factorization. That limitation is not an impossibility theorem for deterministic labels conditioned on an informative email. [SDTT](https://arxiv.org/pdf/2410.21035), [CDLM, §§3,6](https://arxiv.org/pdf/2605.00161) |
| Deterministic recursion | Universal Transformers repeatedly apply shared transformations. TRM maintains answer and latent states, repeatedly updates them, and uses deep supervision; its training detaches between supervision stages rather than backpropagating through the entire history. | Parallel positions still require sequential refinement rounds. TRM's reported configuration has 42 effective layers per supervision stage, despite a two-layer shared network. Its Sudoku ablation falls from 87.4% to 73.7% with much less recursion; this is puzzle evidence, not tiny-email transfer. Official code uses the maximum halting budget during evaluation. Small parameter count does not mean one cheap pass. [UT](https://arxiv.org/pdf/1807.03819), [TRM, Table1](https://arxiv.org/html/2510.04871v1), [official implementation](https://github.com/SamsungSAILMontreal/TinyRecursiveModels/blob/main/models/recursive_reasoning/trm.py) |

## One bounded controlled proposal

1. Fix the **V4 raw checkpoint** before new results. Keep the original source-copy
   decoder. Add one shared 64-wide refiner over candidate states, previous
   purpose/status beliefs, candidate self-attention, and cross-attention to the
   full source. Predict source-position pointers for the candidate's issuance and
   governing event, including NONE, alongside purpose/status; supervise these
   links from existing source annotations. Jointly train the source encoder and
   refiner; this differs from the failed frozen-feature replacement heads. Gold
   spans/endpoints remain training/oracle supervision only; product inference
   predicts pointers over the source and uses source-only code proposals. Pointer
   supervision must allow shared events and multiple current values.
2. Compare **four-round deterministic refinement** against **four-round categorical
   label diffusion**, with identical refiner tensors, initialization, source
   exposures, explicit pointer supervision, and forward budget. First establish
   that the deterministic model fits both source states. Deterministic refinement updates soft beliefs
   and receives per-round clean-label CE. Diffusion corrupts purpose/status labels
   with a fixed uniform-replacement transition
   `Q_t=(1-beta_t)I+beta_t Uniform`, predicts clean labels, and trains the discrete
   reverse posterior with a declared CE auxiliary term. Uniform corruption allows
   revision of wrong labels; masked diffusion is the simpler follow-up, explicitly
   distinguishing absorbing unmasking from remasking. Match and report backward
   work too: equal updates alone are insufficient.
3. Cache source hidden states and cross-attention keys/values **once per message**,
   while all candidates update together. Report fixed two- and four-round outputs;
   four rounds are the declared comparison, not a development-selected stopping
   point. With `C` candidates, `L` source tokens, width `d`, the added work is
   approximately `O(L*d_source*d + K*(C*d²+C*L*d+C²*d))`. A 64-wide implementation
   is roughly 75K extra parameters before pointer heads; exact counts and GPU latency require measurement.
   Four small dependent decoder rounds are not four source-encoder passes.
4. Require improved **both-state target-swap correctness**, including fresh names
   and values, while preserving inline, both-current, repeated-literal and no-action
   behavior. Never impose exactly one current code. Evaluate all-labels-unknown
   inputs: partially visible gold labels must not let training infer status from
   co-occurrence alone. If deterministic refinement matches diffusion, retain the
   simpler model. If neither fits source-conditioned counterfactuals, stop; more
   noise schedules or teacher distillation do not supply the missing relation.

The hypothesis is that explicit pointer targets plus repeated candidate-conditioned
reads can compose code→request→event→status and revise a preliminary decision.
Diffusion contributes corrupted-state recovery; it does not itself supply referent
identity. The paired control tests whether that signal helps beyond supervised
structure and iterative computation. A pointer network still needs language
coverage; these small controlled corpora do not establish natural-email transfer.
Boundary-tag diffusion could be studied later at byte resolution; code strings
must always be copied from the unchanged source.

## Other directions worth retaining

[Gated DeltaNet-2](https://arxiv.org/html/2605.22791v1) separates erase/write gates
in a causal associative memory with chunk-parallel training. Its 1.3B/100B-token
evidence concerns long-context retrieval; retrospective email status needs a
bidirectional readout, and no 2.3M binding result follows.
[Pointer Graph Networks](https://arxiv.org/abs/2006.06380) and the
[CLRS generalist learner](https://proceedings.mlr.press/v198/ibarz22a.html) motivate
explicit pointer/algorithm supervision. Their structured inputs and algorithmic
traces are not raw email. They suggest better intermediate relation targets if
refinement fails, not another claim that an unsupervised graph will discover them.
