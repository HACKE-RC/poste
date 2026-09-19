# Public structured supervision for the OTP encoder

**Recommendation:** start with RAMS for event–argument binding and Re-DocRED for
mention identity and directed entity relations; retain MAVEN-ERE for temporal and
event-coreference supervision. These are accessible research datasets, not
ready-made OTP labels. None establishes that a code remains usable, and none
justifies replacing source-only inference with supplied gold entities or triggers.
This is a data recommendation, not training admission or a new run.

## Three usable research sources

| Dataset | Useful supervision and scope | Accessible release and license evidence |
|---|---|---|
| **RAMS** | 9,124 annotated events, 139 event types and 65 argument roles. Each example targets one event in a five-sentence news window. Trigger→argument→role is the closest direct match to binding an event to its referent. | The publisher currently links **RAMS_1.0c.tar.gz**, 4,689,798 bytes; an unauthenticated HEAD request succeeded. Its train example is individually downloadable. Annotations are CC-BY-SA 4.0; the publisher explicitly does **not** claim ownership of the underlying news text and describes research use. The current release fixes the scorer's precision/recall swap; avoid the old 0.9 overlapping split. [Publisher, files and terms](https://nlp.jhu.edu/rams/), [paper](https://aclanthology.org/2020.acl-main.718.pdf). |
| **Re-DocRED** | 3,053 train/500 dev/500 test documents, with multiple mentions per entity and directed, typed entity-pair relations across sentences. It revises DocRED's missing relations, logical inconsistencies and coreference mistakes. Useful for distinguishing entity identity from a repeated string and learning relational roles rather than isolated entity types. | Direct JSON files are in the author's repository; a 64 KiB range from `train_revised.json` yielded a complete example. Both the author's dataset card and repository identify MIT licensing. Preserve the Wikipedia/Wikidata origin and attribution alongside the release license. [Author dataset card](https://huggingface.co/datasets/tonytan48/Re-DocRED), [files](https://github.com/tonytan48/Re-DocRED/tree/main/data), [paper](https://arxiv.org/abs/2205.12696). |
| **MAVEN-ERE** | 4,480 documents, with 103,193 event-coreference chains, 1,216,217 temporal, 57,992 causal and 15,841 subevent relations. It teaches event identity and ordering; its six temporal types and CAUSE/PRECONDITION labels are not event-participant roles or code-validity classes. | The official Tsinghua archive returned HTTP 200 to HEAD, 19,635,238 bytes. Train/validation JSONL labels are public; test labels are withheld. The repository contains GPLv3, while the paper separately identifies underlying MAVEN annotations as CC-BY-SA 4.0 and Wikipedia text as CC-BY-SA 3.0. Preserve those layers rather than describing everything as MIT or universally unrestricted. [Schema/download](https://github.com/THU-KEG/MAVEN-ERE), [paper, ethical considerations](https://aclanthology.org/2022.emnlp-main.60.pdf). |

The research-use recommendation does not establish distribution rights for a
future product. In particular, a repository's code license cannot grant rights
over third-party news text.

## Important alternatives and exclusions

**WikiEvents is the best small alternative to RAMS**, especially for pronouns and
multiple events in one document. Its paper reports 206 training documents and 3,241
training events, plus 20 dev/20 test documents. I fetched prefixes of the author's
training JSONL and coreference sidecar: they contain entity mentions, typed event
triggers, arguments, and separate coreference clusters. The first training example
has 205 tokens, 39 entity mentions and 3 events. However, the news articles were
crawled through Wikipedia reference links; they are not simply Wikipedia text.
The repository has MIT licensing, but I found no separate blanket license for
the crawled news. Its nearest-head and coreference scoring also differ from exact
source-interval extraction. [Paper](https://aclanthology.org/2021.naacl-main.69.pdf),
[official files](https://github.com/raspberryice/gen-arg#datasets).

**MAVEN-Fact is the most relevant next factuality source, pending release-license
clarification.** It adds 112,276 event labels: certainly true/false,
possibly true/false, and undetermined, with supporting words for three
non-factual classes. Its schema also carries the MAVEN argument/relation fields.
The training annotation mixes GPT-3.5 prefiltering with human annotation; dev/test
are human-annotated. 105,209/112,276 events are factual, so aggregate accuracy would
hide the useful minority classes. Its official repository exposes a Google Drive
download and schema, but no LICENSE file was present in the inspected listing;
the paper's CC-BY notice is not itself a dataset grant. Do not automatically admit
it or map factual→current: an expired code's issuance can be factual.
[Paper](https://arxiv.org/html/2407.15352v1),
[official schema](https://github.com/THU-KEG/MAVEN-FACT).

- **UniversalNER/Pile-NER:** useful entity-type diversity, but no comparable
  relation/event supervision. The authors explicitly state CC-BY-NC 4.0 and
  research-only use for resulting models. This differs from the separate
  multilingual Universal NER project. [Author notice](https://universal-ner.github.io/).
- **FewRel:** publicly packaged, MIT repository, but supplied entity-pair
  classification is a less direct match than document-level role binding.
  Its NOTA task does not establish complete negatives for every unannotated pair.
  [Official repository](https://github.com/thunlp/FewRel).
- **ACE05 and FactBank:** relevant annotations, but LDC access agreements;
  they are not ungated downloads to incorporate from unofficial mirrors.
  [ACE catalogue](https://catalog.ldc.upenn.edu/LDC2006T06),
  [FactBank catalogue](https://catalog.ldc.upenn.edu/LDC2009T23).

## Minimal adaptation and a falsifiable use

Keep the original dataset labels in separate training heads: span detection,
coreference, event-argument roles and directed relation classification. Share the
small encoder and source-position representations with the OTP graph. Train on
official training splits only; group related windows/documents together and keep
MAVEN-derived datasets in the same split. Re-DocRED's corrected missing labels are
a warning against converting every absent annotation into a verified NONE edge.
RAMS annotates the closest filler within its window, not every mention or event.

Offsets need explicit adapters: RAMS token ends are inclusive; Re-DocRED's
`sent_id`+`pos` ends are exclusive. The inspected Re-DocRED example's extra
`global_pos` fields do not describe the same spans and must not drive alignment.
Token-only documents can define a new canonical training string with a recorded
token-to-character map; that is not recovery of original news bytes. Preserve
native text where available and fail ambiguous alignment. Never crop away an
endpoint while retaining its relation label.

First compare structured pretraining against the same source texts and compute
without relation targets, then identical OTP training. Test fresh-name/value
target swaps, both-current and negated/conditional cases, using predicted spans
and links as well as oracle-span diagnostics. This can show transferred binding;
public-dataset F1 or lower pretraining loss alone cannot. No reviewed paper here
establishes successful transfer to our 2.3M-parameter exact-copy specialist.

The initial inspection's metadata, licenses, a paper, and bounded training/sample prefixes total under 1 MiB
in the ignored [inspection directory](../../research/otp_specialist/artifacts/structured-pretraining-data-2026-09-19/).
`sources.json` records URLs, response status and hashes; `inspection.json` binds
the saved files. That inspection used no full dataset, pretrained model, or model call.

## Prepared Re-DocRED training corpus

The subsequent preparation downloaded **only the official training split** at
[upstream commit `ccfb54f5ddf5836027c87badda10f6dfc56efaac`](https://github.com/tonytan48/Re-DocRED/tree/ccfb54f5ddf5836027c87badda10f6dfc56efaac).
The 18,602,933-byte `train_revised.json` has SHA256
`c40a137a1c57f3e2daaf5ebf511eaa1518f9305ffaa3052d46271921a91826f2`.
The pinned MIT license and README are retained alongside it. No dev/test file was downloaded.

The pure [adapter](../../research/otp_specialist/otp_specialist/structured_pretrain_data.py)
converted all **3,053 documents, 24,256 sentences, 603,468 tokens, 59,359 entity
clusters, 79,481 mentions and 85,932 relations across 96 original relation types**.
Every emitted mention and evidence span was checked against the canonical source;
all original sentence/token intervals and relation references are in bounds.
Token strings, including internal whitespace, are preserved. Original annotated
names remain separate from source slices: 1,821 differ, often through punctuation
spacing. `global_pos` is ignored throughout.

The conversion preserves and flags **390 duplicate-mention excess entries,
19 source intervals assigned to multiple clusters, and 29 clusters with inconsistent
entity types**. It does not merge or repair them. There are 38,996 within-cluster
pairs of distinct source spans; the raw annotation-entry pair count is 40,110.
These counts are annotation structure, not independently verified coreference accuracy.
Masks expose coordinate ambiguity and supplied positive labels while keeping
unannotated mentions, coreference, relations and evidence unknown. In particular,
**1,125,284 unannotated directed entity pairs are not verified NONE edges**, and
38,672 relations have empty evidence lists. No label is mapped to OTP purpose,
currentness or factuality.

Eight focused tests pass, covering Unicode, whitespace, repeated names, duplicate
and conflicting annotations, direction, multiple relation types, missing evidence
and invalid coordinates. The ignored
[conversion report](../../research/otp_specialist/artifacts/structured-pretraining-data-2026-09-19/redocred/conversion.json)
binds the source, license, converter, all counts and the 67,903,832-byte canonical
JSONL. Report SHA256:
`4286d26e6903c14dc1e72bd950a03caa373734d80faf719a60d12ad97883ff8f`;
canonical JSONL SHA256:
`5a402e1db8bc301fde3adcaf626b0cb27068a93419ba0f87e602b67522a875f7`.
This is corpus preparation only: **zero model calls, zero training updates, no
training admission or demonstrated transfer**.
