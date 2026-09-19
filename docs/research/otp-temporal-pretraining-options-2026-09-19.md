# Native supervision for contextual and temporal binding

Status: literature and TRAIN-schema inspection only. No data from these sources has entered an
experiment. The active experiment remains the matched QA attention continuation.

General extractive QA supplies occurrence selection, but not necessarily the
relation that makes a code usable. These sources target that remaining gap.

| Source | Relevant supervision | Limit before use |
|---|---|---|
| [TORQUE paper](https://aclanthology.org/2020.emnlp-main.88.pdf) and [official data](https://github.com/qiangning/TORQUE-dataset) | Human questions ask about before/after, ongoing/completed events, and hypothetical or negated events. Native contrast questions change the relation while retaining the passage. | Answers are sets of event mentions, not interchangeable alternative single answers. The current marginal single-span likelihood would reward selecting just one; an adapter must preserve set semantics. |
| [ECONET paper](https://aclanthology.org/2021.emnlp-main.436.pdf) and [official code](https://github.com/PlusLabNLP/ECONET) | Targeted recovery of event/temporal tokens plus discrimination of replaced tokens; a precedent for pretraining specifically on relation cues. | The published construction uses a temporal lexicon and automatically detected events in NYT text. Generated-versus-original classification is not a factual truth label. Its corpus and upstream text rights need separate review. |
| [TimeQA official release](https://github.com/wenhuchen/Time-Sensitive-QA) | Passage questions whose answers depend on temporal qualification; easy/hard template-generated questions over annotated evolving facts. | Check native occurrence provenance, long-passage coverage and entity/article grouping. An answer string repeated in a passage does not identify which occurrence supports the answer. |
| [TempReason paper](https://aclanthology.org/2023.acl-long.828.pdf) | Temporal reasoning levels and experiments with temporal span extraction. | Native Wikidata-derived facts and Wikipedia contexts have different provenance. A language-model reasoning answer is not automatically a source-exact answer span. |

TORQUE is particularly relevant to our failed same-context question pairs.
Its paper explicitly warns that transferring a QA representation to another
task format may require additional modeling. Its repository lists Apache-2.0,
while the paper sources passages from TempEval3; do not infer complete upstream
text rights from a repository license. Prefer native training data and group
all contrast questions with their passage and article before splitting.

The proposed adaptation is to learn query-conditioned *sets of source
occurrences*, with contrast questions presented together. Question changes
should change the selected occurrences while the source encoding is shared.
That resembles asking which code was replaced, which remains usable, and
which is merely an example. It is a transfer hypothesis, not proof that event
ordering equals authorization or currentness.

A future controlled test should separate three contributions: native relation
supervision, jointly sampled contrast questions, and the interaction mechanism.
Use identical source/question exposures for objective comparisons. Do not add
arbitrary swapped questions as no-answer labels: multiple relations can hold,
and absence of annotation is not a certified negative. Preserve native answer
sets and empty-set labels. Test OTP occurrence/action pairs only after showing
that the intermediate task itself has been learned.

## TORQUE TRAIN inspection, 2026-09-19

Inspected only [official TRAIN at revision
ab27019cc6a317fde3c879900499f02acce8b16d](https://raw.githubusercontent.com/qiangning/TORQUE-dataset/ab27019cc6a317fde3c879900499f02acce8b16d/data/train.json),
shared question-cluster metadata, README and LICENSE. No official dev/test gold
was read. The [compact evidence record](../../research/otp_specialist/evidence/torque-train-inspection-v1.json)
binds local manifests, source hashes, schema and counts; no news text is checked in.

The file contains 24,523 questions over 2,531 passage annotations: 2,267 unique
passages from 1,112 articles. Native answers comprise 12,350 multi-event sets,
6,296 singletons and 5,877 empty sets; every question has `isAnswered=true`.
These empty sets are explicit native answers, not missing labels or OTP
currentness judgments. Event/answer arrays pair text with half-open character
intervals. Keep each full set and annotation identity; neither a union across
annotators nor marginal alternative-span likelihood preserves this supervision.

Article identity is the `passageID` prefix before `_sentid_`. Group all annotations
and contrast questions by article before a training-derived split. The official
[cluster metadata](https://raw.githubusercontent.com/qiangning/TORQUE-dataset/ab27019cc6a317fde3c879900499f02acce8b16d/data/question_clustering.json)
matches every TRAIN question exactly once after the official four warm-up
wording normalizations: 9,222 groups, including 7,554 with multiple questions.
Raw questions must remain unchanged; normalization is a metadata join only.

Admission remains unresolved. Identical source/question pairs have disagreeing
answer sets in 426 groups (906 rows); 204 repeated passage IDs have different
event inventories. There are 44 questions with 54 answers outside their local
event inventory, one invalid answer interval, and 47 dangling `derived_from`
references. Preserve or prospectively quarantine these cases with counts;
do not silently repair them or fabricate exhaustive BCE negatives.

The [repository LICENSE](https://github.com/qiangning/TORQUE-dataset/blob/ab27019cc6a317fde3c879900499f02acce8b16d/LICENSE)
is Apache-2.0, but does not document a separate permission covering the upstream
news text. The [TempEval-3 paper](https://aclanthology.org/S13-2001.pdf) identifies
TimeBank, AQUAINT and Gigaword sources; [official TimeML guidance](https://timeml.github.io/site/timebank/timebank.html)
states academic-use restrictions, while [TimeBank](https://catalog.ldc.upenn.edu/LDC2006T08)
and [Gigaword](https://catalog.ldc.upenn.edu/LDC2011T07) retain separate LDC
agreements and content-holder copyrights. Public availability therefore does
not establish unrestricted reuse. No adapter, training admission or model call
was performed; source permissions and native disagreement policy need resolution first.
