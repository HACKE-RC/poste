# Audited unpaired training expansion

The fixed 128-attempt collection produced **73 new nonempty messages with supported labels**. Of these, 60 also have sufficient existing rationale quotes. This is additional synthetic training material, not evidence of model improvement.

The frozen OSS120 writer / Qwen80 adjudicator run completed 128 writer and 100 judge calls, with no transport failures or unfinished requests. It consumed 156,835 tokens. Model agreement admitted 84 messages; three partition reviews covered every ID exactly once. Those reviews retained 83 messages for their labels and 70 for both labels and rationale. One message with ambiguous purpose remained quarantined. The supplemental review of two disputed decisions was nonblind confirmation after the proposed decisions were shared; original audit files are unchanged.

Two separate, immutable views preserve the original source objects:

| View | All rows | Nonempty rows | Empty rows | Permitted supervision |
|---|---:|---:|---:|---|
| Existing admitted teacher set | 85 | 79 | 6 | Existing frozen annotations |
| New jointly approved set | 70 | 60 | 10 | Approved labels and existing rationale |
| New label-approved set | 83 | 73 | 10 | Annotated-span purpose/status CE only |

The label-only policy was authorized before training. Its 13 additional rows have supported full-message labels but insufficient attached evidence; their rationale flags remain false. This view contains `train.jsonl` and a per-ID `label-admission.json`, with **no rationale sidecar and no rationale loss permitted**. All annotation-completeness flags remain false in both views. Empty rows therefore supply neither annotated-span CE nor exhaustive negative boundary/proposal targets. No source labels were repaired.

The exact saved Ettin tokenizer, with special tokens and truncation disabled, measured every source. The new 73 nonempty messages range from 29 to 177 tokens, with median 96; the existing 79 range from 35 to 186, with median 97. Every message in the prospective 152-row nonempty union fits 512 tokens. This check loaded no model.

| Annotated span purpose | Existing 79 | New joint 60 | New label 73 |
|---|---:|---:|---:|
| Authentication | 26 | 24 | 27 |
| Password reset | 25 | 21 | 25 |
| Payment authorization | 18 | 11 | 17 |
| Coupon | 22 | 15 | 16 |
| Reference | 19 | 8 | 8 |
| Other | 2 | 0 | 0 |
| Unresolved purpose | 3 | 2 | 4 |
| **Total spans** | **115** | **81** | **97** |

| Annotated status / document action | Existing 79 | New joint 60 | New label 73 |
|---|---:|---:|---:|
| Current spans | 79 | 54 | 59 |
| Old spans | 18 | 16 | 22 |
| Example spans | 13 | 7 | 9 |
| Unresolved-status spans | 5 | 4 | 7 |
| Documents with no eligible value | 37 | 33 | 43 |
| Documents with one eligible value | 38 | 21 | 24 |
| Documents with two eligible values | 4 | 6 | 6 |

The expansion adds six two-valid-code messages, seven current/old security-code messages, five unrelated-revocation messages and seven uncertain-validity messages to the label-only view. Coverage remains uneven: only 2 of 11 reference-only plans survived model agreement, compared with all 11 coupon-only plans. There are no new other-purpose spans, repeated-literal cases or long-context messages. Despite the Unicode-preserving normalizer, neither admitted nonempty cohort contains a combining-mark value; 34 of the new 97 values contain other non-ASCII characters.

All eight requested V3 styles and domains appear, but these are writer controls, not independently observed template families. All new rows retain the existing V3 family label. Ten of the new 73 messages contain explicit `Purpose:` or `Status:` fields, as do ten of the existing 79, so synthetic lexical shortcuts remain possible.

There are no duplicate IDs, exact normalized texts or masked skeletons within the admitted sets or between the old 85 and new 83. The skeleton check replaces annotated values and digit runs, casefolds and collapses whitespace; it cannot detect all paraphrases, semantic duplication or pretraining contamination. No development, public, sealed or private-email examples were used in this coverage check.

The prospective training comparison must account for changed class composition and per-example exposure as well as new wording. Collection yield and AI review do not establish human ground truth, linguistic independence or a quality gain.

The [compact admission evidence](../../research/otp_specialist/evidence/bedrock-render-expansion-v6-admission.json) binds all three audits, the supplemental confirmation, original and derived data hashes, tokenizer files, exact old-79 selection, request recount and detailed coverage. Raw messages and per-row audit records remain under ignored `research/otp_specialist/artifacts/`; no model training or quality evaluation was performed for this report.
