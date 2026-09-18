# Public datasets for OTP extraction: source audit

Checked 2026-09-19. This review searched the public web, publisher repositories, Hugging Face dataset cards/files and academic sources for email OTP extraction, verification-code NER, SMS OTP intent, email intent, receipt references and temporal reasoning. It found **no verified, established English email OTP extraction benchmark with source spans plus usable/current/old/uncertain labels**. This is a search-scoped finding, not proof that no such dataset exists. Email-address deliverability benchmarks, OTP-generator randomness studies and document QA measure different tasks.

The executable comparison follows [PUBLIC_BENCHMARK.md](../../research/otp_specialist/PUBLIC_BENCHMARK.md): frozen checkpoints, threshold 0.5, no external-test training or tuning, common gold, complete failure accounting. Sources below remain separate datasets; their scores must not be pooled into an email-OTP headline. The machine-readable [source inventory](../../research/otp_specialist/evidence/public-datasets-inventory-2026-09-19.json) records revisions, access, labels and limitations.

## Sources usable in this evaluation pass

### Public synthetic SMS: Alusci

[alusci/sms-otp-spam-dataset](https://huggingface.co/datasets/alusci/sms-otp-spam-dataset), revision `02b19da712a39a743fe8674a80b380b6fd4b99e8`, is ungated, English, synthetic and labelled MIT by its publisher. The CSV has 10,000 rows with `phone_id`, `sms_text`, `label`, `timestamp`, and `status`. Download inspection found exactly **10 digit-masked text templates**: five code templates contribute 9,000 rows and five other templates 1,000. Native classification labels are 8,100 `valid` and 1,900 `notvalid`, differing from the card's 90/10 claim. Native delivery/spam/expiry metadata is not observable from message text and is not our status target. [Pinned card](https://huggingface.co/datasets/alusci/sms-otp-spam-dataset/raw/02b19da712a39a743fe8674a80b380b6fd4b99e8/README.md)

Use newly declared, prediction-blind extraction annotations, clearly described as **SMS template transfer**, not upstream extraction gold or 10,000 independent tests. Generic verification/security-code phrasing is less specific than account/login phrasing. Fake-portal wording does not establish whether a value is an authentication code: phishing can relay real OTPs. Report ambiguous-policy families separately; fraud detection is not part of span eligibility. Preserve the native fields for provenance without using them to invent textually supported labels.

### Public synthetic English support email: email-intent

[b4b4yg4/email-intent](https://huggingface.co/datasets/b4b4yg4/email-intent), revision `196351c43c865618995ed8360924b9d8ca87b208`, declares WTFPL. Its card describes synthetic noisy B2B support messages and 17 intents, including orders, invoices, refunds, technical support and unrelated requests. Actual files contain **2,433 train and 100 test examples**. Native JSON fields are `input` and `output`; entity labels include `order_id`, `sku` and normalized amounts. No OTP or absence labels are supplied. [Pinned card](https://huggingface.co/datasets/b4b4yg4/email-intent/raw/196351c43c865618995ed8360924b9d8ca87b208/README.md)

All 100 native test inputs were read individually by one agent before model predictions. Every message lacks an eligible code. Password-reset and activation-help requests contain no actual key; orders, SKUs, quantities, dates and amounts remain negatives. This is new agent annotation, with no independent human adjudication. The [per-row review ledger](../../research/otp_specialist/evidence/public-email-intent-manifest.json) binds each decision to the original input hash; source text remains ignored. The adapter preserves Unicode plaintext exactly and supplies 54 exact native order/SKU reference spans. These are **partial candidate annotations**: evaluate false nonempty/copy/picker actions and failures, not general candidate recall. Production HTML normalization is excluded from this plaintext test.

The dataset has shared synthetic authorship and unknown template lineage. Its 17 intents are descriptive categories, not 17 independent statistical clusters. The adapter therefore uses one conservative source-family group. The resulting 100-message score cannot certify inbox prevalence, copy precision or rare-error rates.

```sh
uv run --project research/otp_specialist python -m otp_specialist.public_email_data \
  --source research/otp_specialist/artifacts/public-data/email-intent/source-test.json \
  --output research/otp_specialist/artifacts/public-data/email-intent --download
```

Source SHA256: `3ae93943702c52f61e266a76ff5f4b2e02db86dcdc3e92faedc9b298011d818b`.
Adapted gold SHA256: `ac41827ad033930d5f91665ca4e00dfebf047b3a584c111eafa39b804b0f5b39`.

### Public transactional email templates

At React Email commit `629a72cdf96901463685d1aea9af21763c55c6f2`, three community examples have explicit code-valued preview props: [AWS verification](https://github.com/resend/react-email/blob/629a72cdf96901463685d1aea9af21763c55c6f2/apps/demo/emails/Community/magic-links/aws-verify-email.tsx), [Linear login](https://github.com/resend/react-email/blob/629a72cdf96901463685d1aea9af21763c55c6f2/apps/demo/emails/Community/magic-links/linear-login-code.tsx), and [Plaid identity verification](https://github.com/resend/react-email/blob/629a72cdf96901463685d1aea9af21763c55c6f2/apps/demo/emails/Community/magic-links/plaid-verify-identity.tsx). The [demo license](https://github.com/resend/react-email/blob/629a72cdf96901463685d1aea9af21763c55c6f2/apps/demo/license.md) is MIT. Render the pinned JSX locally and normalize the resulting HTML with Poste; preserve the supplied preview code exactly. Linear supplies an alphanumeric hyphenated value. These three examples offer mechanism coverage, not a real-mail population or meaningful confidence interval. Famous public templates may be present in pretraining.

This rendering is now complete and frozen before model evaluation. The unchanged source modules were rendered with pinned `react-email` 6.9.5, `@react-email/render` 2.1.0, React 19.3.0 and a tracked dependency lock. Network APIs were disabled in the render process; no assets were fetched or mail sent. Poste's real normalizer preserved all three values, including Linear's 11-character code, and its long horizontal-rule text was retained. All three are eligible under the visible-message policy; their origin as preview fixtures does not make them textually labelled examples. [Manifest](../../research/otp_specialist/evidence/public-react-email-manifest.json)

```sh
uv run --project research/otp_specialist python -m otp_specialist.public_react_email_data \
  --directory research/otp_specialist/artifacts/public-data/react-email \
  --normalizer /home/rc/poste/research/otp_specialist/artifacts/otp-normalize --install
```

Adapted gold SHA256: `f3f2bb176ad7173649662055f3284b1f44a4ae9d5b0fa0828f3f63f30ad7cbb5`. The absolute normalizer path and its executable hash are recorded; a build with different provenance needs a separate versioned run.

[Postmark templates](https://github.com/ActiveCampaign/postmark-templates/tree/fa73527acb4eb59cf673a54572d213e908f1515c) also provide MIT-licensed invoices, receipts, welcome and link-based password-reset examples. They are candidates for a later audited HTML-negative suite. Presentation variants and HTML/plaintext renderings of the same template are correlated, not distinct semantic families. No derived Postmark gold was authored in this pass.

## Other OTP-related sources and their limits

| Source | Verified availability, size and license | What its labels actually support |
|---|---|---|
| [Gandharv Bakshi full SMS intent corpus](https://huggingface.co/datasets/gandharvbakshi/SMS-dataset-OTP-OTP_INTENT_Phishing) | Card claims 73,470 messages, 4,520 OTP and 68,950 non-OTP. Manual access gate; no access requested. Mixed real messages, manual work and synthetic/LLM augmentation. MIT tag coexists with commercial-licensing contact language. | OTP-related intent classification, including messages requesting an OTP; not guaranteed code presence or spans. Delivery/KYC categories require explicit product-policy mapping. Resolve terms before commercial reuse. |
| [Public 10K SMS preview](https://huggingface.co/datasets/gandharvbakshi/SMS-dataset-sample-10k) | Ungated; README says MIT in plain text although machine-readable card metadata is absent. Revision `2b6de4910ab9337a92f1b672d2de8ed11c6a3805`. Filename/card claim 10K; rows not inspected here. | Potential SMS transfer after provenance and label audit. Do not equate a binary OTP-intent flag with extractable current code. |
| [Turkish Privacy PII NER](https://huggingface.co/datasets/BTX24/turkish-privacy-pii-ner) | CC-BY-4.0, synthetic Turkish, card/stats report 103,923 rows. Downloaded test has 10,393 rows, including 984 with `secret` annotations. | Character offsets with category `secret` combine passwords, API tokens, recovery values and OTPs. The reported 1,470 OTP/verification examples are aggregate statistics; per-row OTP subtype is absent in inspected test data. Requires new semantic annotation, not automatic secret→OTP mapping. Multilingual transfer only. |
| [GLiNER synthetic PII](https://huggingface.co/datasets/urchade/synthetic-pii-ner-mistral-v1) | Apache-2.0, 19,635 downloaded tokenized examples; card names English/French/Italian/German/Spanish, inspected examples also include Portuguese. | Explicitly training data for `gliner_multi_pii-v1`. Ten `verification code`, one `SMS verification code` and one `bank_verification_code` annotation occur, alongside card-verification labels. Manual inspection found narrative text and incorrect/ambiguous labels; source is not email/currentness gold. Unsuitable as a clean GLiNER comparison benchmark. |

The newer [GLiNER2 PII release](https://fastino.ai/blog/gliner2-pii-open-source-privacy-filtering-with-pii-detection) describes 4,910 synthetic training examples and 42 labels including secrets. The inspected release material did not establish a downloadable, independently held-out email OTP extraction dataset. Its SPY legal/medical PII results are not our task.

## Supplementary negatives and temporal transfer

| Source | Provenance/access/license/size | Appropriate use and missing labels |
|---|---|---|
| [UCI SMS Spam Collection](https://archive.ics.uci.edu/dataset/228/sms+spam+collection) | Public CC-BY-4.0; assembled from volunteered/research/public spam corpora. The current official archive contains 5,574 nonempty labelled rows: 4,827 ham and 747 spam. | SMS false-positive stress after per-message OTP annotation. Neither ham nor spam implies absence of OTPs. Raw public messages remain outside Git. |
| [FATURA v2](https://zenodo.org/records/10371464) | Open CC-BY-4.0; 10,000 generated invoices from 50 layouts, with white/coloured image variants and three annotation representations; 24 object classes and box text. English metadata. | Text-transcription/reference distractors after reviewed absence annotation. Group by layout, not 20,000 image variants. This does not test email formatting or OCR unless those stages are explicitly added. |
| [CORD v2](https://github.com/clovaai/cord) | Official CC-BY-4.0; Indonesian receipts. Public release is 1,000 images: 800/100/100, although the full research collection exceeds 11,000. OCR lines and receipt parsing labels are available. | Multilingual receipt/reference transfer after auditing. No native OTP absence/status labels; not English release evidence or a comparable OTP leaderboard. |
| [SROIE](https://arxiv.org/abs/2103.10213) | Original paper describes 1,000 English receipt images. Actual distribution variants differ. Official download endpoint failed TLS verification in this inspection, so its license was not independently confirmed here; mirror MIT code licenses must not be assumed to license original images. | Potential English receipt text negatives after exact release/license resolution and new annotation. Deferred, not silently replaced with a convenient mirror. |
| [MC-TACO](https://github.com/CogComp/MCTACO) | Public files: 3,783 dev answer candidates for 561 questions, 9,442 test candidates for 1,332 questions. No explicit license found in inspected repository. | Temporal commonsense answer plausibility: ordering, duration, frequency, stationarity and typical time. No OTP expiry/revocation labels; requires a different task head. Licensing and task mismatch exclude the frozen OTP evaluation. |
| [MATRES](https://github.com/CogComp/MATRES) | Public event-pair annotations aligned to TempEval3 documents; repository reports no license. Native relations concern verb-event start points. | Can inspire supervision of temporal relations after rights and source-text access checks; cannot be scored as current-code extraction or infer elapsed wall-clock expiry. |

The similarly named [EmailBench](https://huggingface.co/datasets/proofpoint-ai/emailbench) contains 312 multiple-choice questions about email technology, not messages with code spans. It is excluded. The [ICSE OTP randomness study](https://siqima.me/publications/icse-21.pdf) analyzes SMS-code randomness in applications, not extraction accuracy; no released extraction benchmark was verified from it.

## Remaining benchmark gaps

We still need consented, independently annotated, provider-diverse email with exact normalized spans, no-code messages, repeated/multiple codes, superseded values, ambiguous intent, and distant revocation evidence. No reviewed public source above supplies that complete contract. A current/old label must describe evidence available to the model; actual expiration requires trusted timestamps and validity rules absent from these datasets.

Public data can already expose failures, but narrow synthetic families, known pretraining exposure and absent native OTP labels prevent a claim of beating all benchmarks. Freeze this pass as external diagnostic evidence. Any new training prompted by its errors needs a newly separated evaluation set. For other languages, preserve Unicode source offsets and language metadata, then add language-specific semantic annotation and calibration; byte support alone is not multilingual understanding.
