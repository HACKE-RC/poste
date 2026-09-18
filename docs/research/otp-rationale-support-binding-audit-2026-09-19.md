# The current rationale target does not require currentness evidence

The controlled evidence corpus contains candidate-specific contrasts, but its support loss has a precise blind spot: a current candidate has an issuance reference and a separate validity reference, and the loss rewards attention anywhere in their **union**. All attention on issuance is sufficient for zero rationale loss. This is a supervision defect to test, not proof that it caused the observed extraction failures.

This audit reads source, existing synthetic annotations, cached source coordinates and frozen manifests. It executes no encoder, head or API; changes no labels; and does not inspect sealed or locked evaluation sets. Counts and hashes are in [the metadata audit](../../research/otp_specialist/evidence/rationale-support-binding-v3-audit.json). Counts below are correlated generated views and candidate occurrences, not independent observations.

## What the existing supervision identifies

The 4,000 training views contain 512 messages with two same-purpose candidates of opposite eligibility, including 448 with current/old status contrasts. The 400 development views contain 64 such opposite-eligibility messages; the 80 mechanism messages contain 32. Consequently, a single message-level eligibility label cannot satisfy all candidate targets.

However, issuance and status notes always occur in the same candidate order. The two distinct candidates use fixed earlier/later request names; all status notes refer through those names instead of repeating the code. Modes fix much of the candidate ordering: old/new starts with the old candidate; other-target-refuted starts with the current candidate. Other-target-refuted uses the **same security purpose** for both candidates. There are zero positive messages with a revoked nonsecurity identifier across these three sets. That transfer case remains unmeasured.

The status-flip view always changes the first named target, and only 331/1,000 training pairs and 35/100 development pairs change the eligible value set. The other flips change a fine status while both outcomes remain ineligible, or concern a nonsecurity purpose. The trainer uses the views as ordinary independently shuffled examples: `pair_id`, `intervention` and stable candidate keys validate the data, but there is no pairwise consistency, causal response or candidate-binding loss. Four views therefore do not establish that invariance was learned.

## The asymmetric target

In [evidence_scenes.py](../../research/otp_specialist/otp_specialist/evidence_scenes.py), each candidate receives its issuance clause in `support`. A current candidate adds its validity clause to that same list. Old/example candidates instead add a separate contradiction target; unresolved candidates add an uncertainty target. In [evidence_train.py](../../research/otp_specialist/otp_specialist/evidence_train.py), the rationale loss merges all references within a slot before measuring attention mass. [evidence_diagnostics.py](../../research/otp_specialist/otp_specialist/evidence_diagnostics.py) reports that same union mass, so its support metric cannot distinguish attending to issuance from attending to validity.

| Source accounting | Train | Dev | Mechanism |
|---|---:|---:|---:|
| Current candidate occurrences | 2,280 | 260 | 76 |
| Eligible current occurrences | 1,371 | 159 | 72 |
| Eligible currentness clause wholly unreachable from every complete candidate window | 494 | 58 | 33 |
| Eligible currentness clause only partially reachable | 141 | 19 | 2 |
| Positive messages with at least one wholly unreachable currentness clause | 409 / 1,115 | 43 / 127 | 25 / 52 |
| Positive messages with every eligible currentness clause wholly unreachable | 385 | 43 | 23 |

These distances use the actual Ettin 512-token/64-overlap source windows, not the generator's distance tag or the scratch tokenizer. Issuance is wholly contained in a complete candidate window in every audited current case. Putting the support slot's attention on issuance alone can therefore satisfy the objective even for all the wholly unreachable currentness occurrences above. “Unreachable” here means inaccessible to a local candidate-containing window; the global head receives all windows.

The new count is **eligible-candidate currentness accessibility**. It does not replace the earlier **message-level contradiction/uncertainty accessibility** grouping, which inspects decision references for any candidate, including an ineligible competitor. Their cross-tab is:

| Dataset / existing message group | All rows | Positive rows | Positive rows with any eligible currentness clause unreachable | Positive rows with all eligible currentness clauses unreachable |
|---|---:|---:|---:|---:|
| Dev: any contradiction/uncertainty unreachable | 108 | 24 | 21 | 21 |
| Dev: otherwise any partial | 30 | 0 | 0 | 0 |
| Dev: otherwise all whole | 162 | 40 | 0 | 0 |
| Dev: no contradiction/uncertainty reference | 100 | 63 | 22 | 22 |
| Mechanism: any contradiction/uncertainty unreachable | 26 | 15 | 14 | 14 |
| Mechanism: otherwise any partial | 2 | 1 | 1 | 1 |
| Mechanism: otherwise all whole | 28 | 16 | 0 | 0 |
| Mechanism: no contradiction/uncertainty reference | 24 | 20 | 10 | 8 |

In particular, the established mechanism slice remains **26 messages / 15 positive messages**. Fourteen of those positive messages intersect the new currentness-unreachable group; eleven further positive messages in the new group lie outside that slice. A result on either grouping must name its criterion and denominator. The currentness groups above are source-only descriptive diagnostics, not additional independent evaluations.

There are zero repeated target literals in the 2,280/260/76 currentness references, 2,384/248/56 contradiction references, or 872/84/12 uncertainty references. The 5,536/592/144 issuance references each contain their target value. Thus `value_incidence` directly identifies the issuance value, not the later decision clause. On a wholly unreachable clause, `same_window` also supplies no direct relation. Binding that clause to its candidate depends on contextual representations of the request name and learned position features. Expanding mention neighborhoods would be a separate ablation and is not part of the loss test.

The linear position bias has a further limitation: among distant clause tokens that all lie after both candidates, signed and absolute distance are both `token_position - candidate_position`. The candidate term is constant across those tokens, so their position-only ranking is the same for both candidates. With literal incidence and same-window indicators also absent there, discriminating the competing clauses must come from the contextual query/key interaction. This does not make binding impossible; it clarifies what the matched query-source ablation is testing.

## One same-capacity, loss-only test

Use the existing controlled corpus and one explicitly fixed memory/query configuration. Run two heads from identical initialization with the same training order, class weights, 1,500 updates, final checkpoint, fixed 0.5 action threshold and rationale coefficient 0.2. One arm retains the union objective; the other uses equal reference coverage **inside each existing nonempty slot**. Keep the existing mean across candidate-slot pairs, then the existing document/batch reductions. Do not flatten references into that outer mean: doing so would give current candidates extra weight.

Let `a_t` be attention over all allowed window-token locations, `R_j` the mask for reference `j`, `M_j = sum_{t in R_j} a_t`, and `U = sum_j M_j`. For the present disjoint reference masks:

```text
union:          L = -log(U)
equal coverage: L = -(1/K) sum_j log(M_j) - log(K)
                 = -log(U) + KL(Uniform(K) || M/U)
```

The uncentered mean negative log mass has minimum `log(K)`, not zero. Subtracting `log(K)` removes that constant and changes no gradient. The centered objective has attainable minimum zero when each reference receives mass `1/K` and no mass is outside the reference union. It uses the same one support slot: no new query, slot or parameter is required. For two references, it requires half the mass on each while allowing the model to choose informative tokens within each clause. At equal per-reference mass, its logit gradients equal those of the union loss; under imbalance it adds the intended pressure toward the neglected reference.

This is cross-entropy/KL over **reference masses**, not uniform token cross-entropy. Uniform token targets would additionally force attention across every annotated word and introduce another hypothesis. Normalizing the masses to `M/U` and applying only the KL would also be insufficient: it would permit almost all attention outside the evidence. Keep the `-log(U)` localization term.

For `K=1`, the proposed objective equals the original; absent slots remain unsupervised. An issuance-only current example must stay issuance-only: never invent a validity clause or infer that every support list is conjunctive. This experiment's two-reference support lists are known issuance-plus-validity pairs from the controlled generator; the rule is not automatically justified for future lists of alternative teacher rationales.

All 2,540 train/dev current support pairs were checked against actual cached token masks and are disjoint and nonempty. A future overlapping-reference case needs a separate explicit target contract; silently double-counting overlap can invalidate the `log(K)` minimum. Aggregate a reference's attention over all its existing overlapping-window copies, as the control already does. Those are multiple memory locations for the same source span, not additional references. Keep the window duplication policy fixed in both arms.

Compute each log mass through masked log-sum-exp of log attention, including the same stable calculation in the control. A newly introduced per-reference `clamp_min(1e-8)` can give a neglected reference zero gradient below the clamp, defeating the correction. A mathematical unit test should verify the minimum, permutation symmetry, `K=1` equivalence, and a nonzero gradient toward a tiny-mass reference. This is proposed implementation, not completed work.

Do not split purpose and validity into new slots in this test. Adding a slot changes capacity; repurposing contradiction/uncertainty changes other supervision. Neither isolates the existing target loophole as cleanly as the reference-mass objective.

## Falsification and limits

Record issuance mass and validity mass separately for each current candidate, plus mass on the other candidate's decision clause. These are annotation-assisted diagnostics only; no gold reference enters extraction. Keep all 400/120/80 development denominators. Prespecified descriptive slices are the 64 same-purpose competing-candidate dev messages, their 32 mechanism counterparts, and the actual distant-currentness groups above. Require current acceptance **and** competing old rejection together; all-empty outputs do not pass that test.

The mechanism prediction is that equal-reference supervision raises currentness mass and improves joint candidate decisions, especially when currentness is outside local candidate windows, without increasing wrong nonempty actions. If currentness mass rises but joint decisions do not improve, evidence localization is insufficient: binding or the pooled representation remains the bottleneck. If the model only increases positive coverage alongside more false actions, retain that tradeoff rather than calling it a fix. This is one matched development experiment, not a fresh benchmark or release test.

Eligibility BCE and purpose/status CE already reduce over candidates within each document; status has coefficient 0.25. Rationale loss averages over nonempty candidate-slot pairs. Empty contradiction/uncertainty slots have no null-evidence target, and every slot still normalizes attention somewhere. Overlap tokens remain repeated memory observations. These are additional modeling choices, but changing them together would prevent attribution to the support-union correction.
