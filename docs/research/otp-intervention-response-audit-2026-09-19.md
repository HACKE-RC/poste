# Existing models rarely follow the intended status intervention

This is an offline analysis of recorded final-checkpoint predictions, not another model selection run. The three balanced evidence heads all trained on the same four-view scene curriculum. Their candidate vectors remain task-trained byte192; only source memory differs. The new equal-width query experiment was already preregistered and has not contributed results here.

The development set contains 100 scene groups, each with a base message, a value rename, a status change, and an irrelevant appendix. Only 35 status-change pairs actually change gold eligibility: a status change for a coupon, or from one unusable status to another, need not change the requested action. Occurrences and repeated-value views are correlated observations.

| Existing final head | Both actions correct on 35 eligibility-changing pairs | Correct changed decisions /39 occurrences | Unnecessary changes /109 unchanged occurrences |
| --- | ---: | ---: | ---: |
| Projected64 memory | 2 | 3 | 0 |
| Task raw256 memory | 5 | 7 | 7 |
| Original raw256 memory | 2 | 5 | 18 |

All 400 development predictions per model are valid. These are complete accepted-set actions, including all codes required for a picker. The occurrence statistic applies value-level acceptance to aligned source occurrences, so repeated equal values can contribute correlated counts. Proposal coverage is reported separately in the [machine-readable evidence](../../research/otp_specialist/evidence/intervention-response-diagnostics-v3.json); no proposal-missing example is dropped from whole-action denominators.

Value renaming preserves the original-memory head's annotated acceptance with no extra accepted values in 91/100 pairs, but both actions are correct in only 68. The irrelevant appendix preserves acceptance in 93/100, with both actions correct in 68. Thus output invariance alone would substantially overstate success: a model can make the same wrong decision twice.

The weakness also exists on training examples. Of 331 training pairs that change eligibility, the task-memory head gets both actions correct in 56, and the original-memory head in 78. Original memory correctly changes 117/363 affected occurrence decisions, while changing 79/1,021 unaffected ones. These [training diagnostics](../../research/otp_specialist/evidence/intervention-training-response-diagnostics-v3.json) use existing training-cache predictions; the cache includes gold-injected candidates, though the output decoder only offers actual proposals. They are an optimization/fit diagnostic, not a generalization result.

The result supports testing explicit decision-response or candidate-binding supervision. It does not isolate the cause: frozen representations, weak rationale targets, model capacity, optimizer exposure and narrow language coverage can all contribute. The current source audit separately found that support attention can satisfy its loss using issuance alone, without covering the current-validity clause. A matched correction to that loss should precede a wider architecture change. Keep the query-source experiment's objective unchanged so its comparison remains interpretable.

Reproduce from `research/otp_specialist` using `uv run --frozen python -m otp_specialist.intervention_diagnostics`. Each evidence file records the exact gold, sidecar and prediction paths and hashes; the tool accepts repeated `--prediction name=path` arguments. Six focused tests across intervention and ensemble diagnostics passed. No locked challenge, sealed official-template case, new model call, or threshold search was used.
