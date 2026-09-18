# Next test: teach the retained extractor which request changed

The strongest next bounded test is **counterfactual training on independently written, explicitly linked request pairs**, keeping the old extractor and its source-copying behavior. The hypothesis is that ordinary classification on disconnected synthetic messages did not teach the required response to changes in an entity's purpose or validity. This is a proposal, not an executed experiment or a guarantee of exceeding the old 89/120 natural-development result.

The [prospective protocol](../../research/otp_specialist/experiments/entity_binding_curriculum_v4.json) fixes the original checkpoint, data program, paired objective, canary gate, comparison, and costs. It permits no implementation or collection by itself. Finish the stronger matched retained-head optimization test before spending on this curriculum.

## What changes

Use Bedrock to write varied contexts containing clearly named requests and typed slots. Deterministic filling then produces four views: base, one semantic edit, renamed base values, and renamed edited values. Each filled message is independently judged without the plan or its siblings, then the complete quartet is separately audited. Reject the entire quartet if any referent, label, permitted edit, or exact source mapping fails. All full messages must fit 512 actual Ettin tokens after the Go normalizer; no truncated-message labels.

Issuance aliases and value slots are immutable across the semantic edit. Only separately typed decision-argument slots may change their entity bindings. A segment-to-source map must prove that all other text is identical. Value renaming separately preserves measured Unicode code-point categories, separators, source alphabet, and equality relationships; it includes non-ASCII values and does not assume equal token counts.

The planned 64 training contexts cover three edit types:

- **32 status-reference swaps:** keep code strings, their order, purpose wording, and validity wording fixed; swap only which named request the validity clauses concern. Current/old, current/example, and current/uncertain contrasts force both affected candidate decisions to change.
- **16 purpose-argument swaps:** keep values and validity fixed while swapping which request is associated with an authentication action versus a coupon or reference action. This addresses purpose, rather than teaching only revocation keywords.
- **16 unrelated-status controls:** change a nonsecurity entity's status while preserving the security candidates. The classifier must retain the correct security decisions despite the nearby negative statement.

Value renaming is a nuisance transformation, not a reason to predict random code characters. Request names, code formats, presentation, candidate order, and clause order vary independently of labels. Ordinary requested actions should establish some current codes without a stock “still valid” phrase. Unknown purpose must remain distinct from unknown validity.

Unlike the old four-view generator, these edits target relational arguments, have aligned occurrence identities, and are trained together. Unlike the existing teacher corpus, they preserve an audited minimal edit rather than merely sampling another differently worded message. Named requests avoid a fixed first/second or earlier/later convention. Model-written slot contexts can nevertheless remain artificial; this is an explicit risk, not solved by counting more generated rows.

## Smallest useful comparison

First collect just 16 training contexts, at most 64 messages and 80 Bedrock calls. Test whether the retained original decoder can intentionally overfit their gold-candidate labels and paired responses: 1,000 full-batch updates, no dropout or replay, learning rate 0.001. No existing or new evaluation text is inspected for this gate. Require at least 95% joint purpose/status training accuracy, 90% both-view correct action sets on changing pairs, and at most 5% unnecessary security decision changes on unrelated edits. Report actual proposal errors separately.

A failure stops collection for label/alignment/optimization review; it does not establish irreducible information loss. Only if justified afterward, a separately recorded rescue may unfreeze the last two encoder blocks at low learning rate. Do not automatically run a four-arm sweep. A successful canary is only a trainability check, and every main run restarts from the pinned original checkpoint.

The separate retained-head capacity test already fitted all 79 admitted teacher messages and all 115 purpose/status span labels with a frozen encoder after 1,000 full-batch updates at learning rate 0.001. That argues against treating the earlier 250-step underfit as a hard feature limitation. The quartet canary now uses the same optimistic optimization scale, while its later regularized replay schedule remains a distinct prospective choice. Amend that main budget explicitly before collection if the ongoing optimization-control result warrants it.

If the gate passes, finish the bounded collection: 64 training contexts across 16 construction briefs and 16 held-phrasing contexts across eight disjoint briefs, four views each. This is at most 256 new training messages and 64 held messages, not hundreds of independent real-email families. Total collection is capped at **80 writer plus 320 blind judge calls**, including the canary. Rejections remain visible; do not automatically replenish them or weaken admission criteria.

Run **ordinary CE versus CE plus pair-response loss**, with identical examples, initialization, batching, class exposure, replay, 250 updates, and threshold 0.5. Each update uses 12 unchanged old-training replay rows plus a complete four-view quartet. No new class weights or decision head are introduced. Both arms keep the original model's outputs exact at initialization.

The pair loss uses the existing factorized usable-code probability. For a changed candidate, it rewards the correct signed change in its log odds; for an unchanged candidate, it discourages a changed eligibility distribution. Across value renaming, it preserves the full purpose/status distributions. The original CE anchors absolute labels: a correct relative movement with both decisions wrong does not pass. The added weight is fixed at 0.1, with each available comparison type averaged once per quartet. This tests an added objective, not equal gradient norms.

Default training remains confined to the retained decoder. If the canary demonstrates that the separately reviewed encoder rescue is necessary, both main arms use the same final-two-block adaptation and common frozen-parent replay distillation. Frozen boundary weights alone do not preserve proposals when encoder features change, so boundary distribution retention and actual proposal drift must be measured. That fallback is conditional; it is not a second full experiment selected from whichever result looks best.

## What would change the decision

The primary result is joint correctness on the new held status and purpose pairs, with no increase in wrong nonempty actions or mistakes on unrelated security values. Fresh request names, new syntactic constructions, and held combinations of independently balanced issuance/clause orders make positional rules testable. Both role and status predictions must remain correct; one wrong factor cannot compensate for the other and count as semantic understanding.

Only then inspect the fixed final runs once on the reused natural and generated development regressions. A practical improvement requires more than 89/120 natural correct actions and more than the matched CE arm, without exceeding the old 22 wrong nonempty actions or 17 no-code false positives, or worsening those counts against CE. These are development gates, not confidence guarantees. The 16 new held contexts are also too few for precise population claims. No locked, sealed, public, or existing development source text enters generation, replay, or selection.

This first test intentionally stays within one complete context. It cannot establish a fix for evidence outside all candidate-containing windows. It tests candidate-specific learning before spending more on global memory, compression, or bulk pretraining.

## Prior work and remaining confounds

Counterfactual augmentation is established and can fail: matched-data experiments have found no generalization gain, and limited perturbation diversity can strengthen other shortcuts. That motivates purpose, status, unrelated-entity, and value edits together with ordinary replay, and an identical-example CE control—not a novelty claim. See [Huang et al.](https://aclanthology.org/2020.insights-1.13/) and [Joshi and He](https://aclanthology.org/2022.acl-long.256/).

Output preservation during adaptation also has prior art in [Learning without Forgetting](https://arxiv.org/abs/1606.09282). Its benefit for this model remains unproven. Near-perfect old replay labels can provide little gradient until behavior drifts; replay is not a guarantee of retention on unseen mail. Likewise, good training fit cannot prove fixed features will transfer to unseen phrasing. The full result must distinguish learning an edit response, learning the intended purpose/status factors, and improving ordinary-message extraction.
