# Mail workflow implementation

Requested scope: implement the agreed six-phase plan, reconsider the layout, and clean up help. Completion requires all items below, not just the first release.

- [x] Multiple Gmail accounts: migrate existing login, add/remove/rename/reconnect, saved active/default account, isolated cached views and drafts, explicit sender, stale-response isolation.
- [x] Undo: archive/trash/move/star/read operations, account-scoped action history, honest handling of failures and partial batches.
- [x] Undo send: configurable 10-second default delay, cancel, durable pending messages, review after restart, no recall claim after transmission.
- [x] Settings: Accounts, Appearance, Reading, Sync & Storage, Composing; auto-save; theme preview/cancel; list width/density, mark-read/quotes/HTML preferences, refresh/startup/cache controls, signatures/default sender/send delay.
- [x] Bulk mail: select multiple messages, archive/read/trash/move/labels, batch undo.
- [x] Compose: multiple autosaved drafts, reply-all/forward, CC/BCC, outgoing attachments, per-account signatures, recipient suggestions from cached mail.
- [x] Navigation: searchable command palette, saved searches, unread filter, configurable refresh.
- [x] Layout/help: one account identity/location, useful uncluttered status, responsive split panes, searchable grouped help without clipping.
- [x] Verification: meaningful behavior tests, race suite and vet, synthetic terminal checks, installed executable, local commits and updated README.

Preserve 20 messages/page and three-page prefetch. Keep app-password login simple. Never send real email during verification. A unified inbox is now implemented, with native account routing for reads and mutations.

## Verified delivery — 0.7.0

- `go test -race ./...` and `go vet ./...` pass.
- Native Kitty demo walkthrough passes: filtered help, account switching, settings, CC/BCC composing, draft save/resume, delayed-send cancellation, and bulk archive/undo.
- Synthetic local TLS tests verify Gmail message-ID lookup after a move changes the UID; MIME tests verify BCC privacy and attachment payloads.
- Regression tests cover account removal/migration, stale async results, account-scoped queues/drafts/searches, autosave, partial undo retries, and label management.
- Installed at `~/.local/bin/poste`; local Git commits only. No real email was sent or mutated during verification.
