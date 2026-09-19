# Named-request training does not transfer to natural-style OTP language

The joint graph capacity checkpoint scores **49/120 exact actions**, including only **2/72 positive messages**, on the already-viewed authored natural development set. The same checkpoint had scored **2,048/2,048** actions, including all **520 positive views**, on its synthetic named-request training corpus. Perfect training fit did not establish useful language transfer.

This evaluates the original capacity checkpoint with its **full-context direct** graph decoder. It does not evaluate either subsequently trained block model. The frozen checkpoint is `15916d8a058b8218faaa877b5b5e870f3c0a8730e3fc2830b33122a889bf496a`.

| Actual action result | Count |
|---|---:|
| Attempted / scored / errors |120 / 120 / 0|
| Correct positive actions |2/72|
| Correct no-code actions |47/48|
| Exact actions overall |49/120|
| Messages with a nonempty action |4/120|
| Wrong nonempty actions |2/4|
| No-code false accepts |1/48|
| Correct eligible values recovered |3/91|

The near-total abstention explains why the overall number is much larger than positive-message coverage. The 91 denominator counts distinct eligible values within each message; the data separately contains 97 eligible occurrences.

## Boundaries mostly survive; meaning and binding fail

The independent recount matches every returned interval against the original Unicode source. Of **97 annotated eligible occurrences**, **94** have exact proposed boundaries, but only **45** receive the correct purpose and **3** the correct status. Only **2** have both labels correct. **91** receive unresolved status and have no predicted evidence link.

Across all **169 annotated occurrences**, 161 boundaries are recovered, 73 purposes and 19 statuses are correct, and only nine are jointly correct. Of the recovered annotations, 154 have no predicted evidence link. These are saved output observations: the fixture has no complete evidence graph, so they do not establish which true link, evidence boundary or linguistic construction caused each failure.

The result demonstrates that learning a small, explicit named-request grammar—even with source-exact nodes and counterfactual training—is insufficient for these more varied OTP-like messages. It motivates testing broader semantic and relation supervision. This run alone cannot determine whether such training, a different graph design, or both will repair transfer.

## Source and accounting

The model receives only each frozen `text`; no gold candidates, request aliases, evidence nodes or fallback classifier enter inference. The predeclared decoder uses threshold 0.5, full-source cap 2,048, batch size one, and CUDA. All **12 sources above 1,024 tokens** were processed without cropping; eight have correct actions. Thus length exclusions do not explain the observed failure.

This is **synthetic authored development, already repeatedly viewed**, with 60 correlated families. It is not an independent real-inbox benchmark. Candidate annotations are partial: exact action labels and annotated-occurrence diagnostics are supported, while exhaustive candidate precision, graph accuracy and a gold-graph oracle are not. No sealed or provider-heldout set was opened.

The independent stdlib recount imports no project scorer and performs no model calls. It checks the original 120 IDs, source hashes, exact returned substrings, distinct-value actions, annotated labels, saved metrics and artifact hashes. All 120 scheduled GPU calls completed; no CPU model inference occurred. No deployment, latency or state-of-the-art claim follows.

[Compact evidence](../../research/otp_specialist/evidence/graph-natural-initial-direct-v1-results.json) binds the [independent recount](../../research/otp_specialist/artifacts/graph-natural-initial-direct-v1-independent-recount.json), SHA256 `9f946e6c5ba4d309771166cd3faaab4f330c5e38710548f3c9cbb9b2f04d0550`. Completion SHA256: `388d55478c3f06b4ae9265ae5c4a0effb65b7ddff3fa9cdca0745042cc5fe4b6`.
