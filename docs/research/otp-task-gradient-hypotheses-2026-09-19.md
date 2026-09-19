# Purpose and validity optimization: a targeted next test

The [V7 expansion study](otp-encoder-expansion-results-2026-09-19.md) improves generated development examples without improving the 120-message natural development set. A separate residual audit is examining which failures concern purpose, textual validity, or inaccessible context. This note identifies a training mechanism to test; it does not establish that loss balancing is the bottleneck or register an additional training run.

The online continuation objective currently averages document losses of `purpose_CE + 0.25 * status_CE`. Both objectives update the last two encoder blocks and the shared `Linear(256,64) → GELU` span representation. They have separate final purpose/status classifiers. Changing the coefficient from 0.25 to 1 is a small, interpretable intervention with the same model, input, decoder and inference operations. It must be tested with fixed source exposure, initialization, optimizer, update count and evaluation policy.

## Why the coefficient alone is insufficient evidence

A fourfold loss multiplier does not generally produce a fourfold AdamW parameter update. For a parameter receiving only status gradients, a positive constant multiplier scales Adam's first moment by that constant and its second moment by its square. The ratio largely cancels; epsilon prevents exact scale invariance. Decoupled weight decay is unchanged. Shared parameters receive a sum of purpose and status gradients, so changing their relative weights changes its direction and adaptive moments. Subsequent trajectories can also change both task gradients. This algebra explains why the shared encoder and hidden layer are the relevant diagnostic sites; it is not an empirical claim about this model's updates.

Measure purpose and status gradients from the same forward pass and dropout realization on fixed training batches. Report raw norms, the 0.25-weighted status norm, their ratio, dot product and cosine separately for each adapted encoder block and the shared hidden layer. Keep task-specific classifier gradients separate. A whole-model cosine containing disjoint task heads dilutes the shared-feature question. Do not add losses normalized by their observed magnitude unless that is a separate registered intervention.

Negative minibatch cosine is a local diagnostic, not proof of harmful transfer. Training gradients concern the admitted training distribution, not unseen natural language. Finite learning rates, curvature, Adam's preconditioning and future batches matter. Likewise, high loss or a small gradient does not by itself distinguish inadequate capacity, insufficient coverage and optimization difficulty. Report task and action errors alongside these measurements.

## Conditional alternatives and relevant prior work

| Alternative | Mechanism | CPU implication | What would justify a test |
|---|---|---|---|
| Fixed status weight 1 | Changes the relative objective at shared parameters | No added inference operations | Existing status residuals; the cheapest controlled intervention |
| GradNorm | Adapts task weights using gradient magnitudes and relative training progress | Training overhead only | Persistent imbalance and a fixed-weight comparison that does not resolve it |
| PCGrad | Projects conflicting task gradients before the optimizer update | Training overhead only | A measured shared-gradient problem; comparison against identical data/compute controls |
| CAGrad | Chooses an update balancing average loss with worst task improvement | Training overhead only | A deliberately registered multi-objective comparison, not automatic escalation |
| Separate purpose/status hidden layers | Each classifier gets a separately trainable copy of the current hidden transform | One additional 256-to-64 transform per candidate | Conflict concentrated in the shared readout and failure of a cheaper loss intervention |

[GradNorm](https://proceedings.mlr.press/v80/chen18a.html) proposes adaptive gradient-based loss balancing. [PCGrad](https://arxiv.org/abs/2001.06782) alters gradients when their directions conflict. [CAGrad](https://arxiv.org/abs/2110.14048) addresses the trade-off between average loss and individual task improvement. Their reported benefits concern their own tasks and assumptions; none demonstrates OTP extraction gains. These are established methods, not new inventions in this project.

[Recon](https://arxiv.org/abs/2302.11289) studies task-specific copies of layers selected using gradient conflicts and reports limitations of gradient manipulation in its experiments. It motivates checking where interference occurs rather than assuming that every shared layer should be split. Its results do not establish that our two tasks need separate encoders.

For the narrow hidden-layer split above, copy the existing 256-to-64 weight and bias for each task before training. This adds exactly `256*64 + 64 = 16,448` parameters, about 64.25 KiB in FP32, and 16,384 multiply-accumulates per candidate plus activation/bias work. The encoder remains shared. Initial evaluation-mode logits can be preserved by construction, but training dropout masks and optimizer state need an explicit matched protocol. These are analytical counts, not measured exported latency or memory. Keeping two separate hidden layers does not eliminate conflict in the encoder or recover evidence outside its window.

## Decision rule

First test the fixed coefficient with the existing data and original architecture. Preserve source-exact proposal recall and no-code/false-action gates. Inspect current-to-noncurrent and noncurrent-to-current errors separately, along with all four status classes and purpose errors. A higher aggregate status score can still harm the product by rejecting real codes or accepting references. Do not tune a threshold to hide that trade-off.

If it improves development actions, replicate and check the frozen inference artifact before considering adoption. If it fails, retain the result: a failed loss-weight test does not establish a representation bottleneck, and successful training fit does not establish linguistic generalization. Select any next intervention from the observed failure rather than combining gradient surgery, extra layers and new data in one uninterpretable change.

No model calls, updates, gradient measurements or new benchmark scores were produced for this note. References were checked on 2026-09-19; all proposed alternatives remain unrun here.
