# poste

A quieter email client for the terminal, written in Go: Gmail, Outlook, iCloud, Fastmail, Yahoo, Proton Mail (through Bridge) and any IMAP server. Messages on the left, reading room on the right. Built on [Charm Bubble Tea](https://github.com/charmbracelet/bubbletea), Bubbles and Lip Gloss, with visual inspiration from [Glow](https://github.com/charmbracelet/glow).

## Install

Linux and macOS (amd64 and arm64):

```sh
curl -fsSL https://hacke-rc.github.io/poste/install.sh | sh
```

The script downloads the latest [release](https://github.com/hacke-rc/poste/releases), verifies it against the release's `SHA256SUMS`, and installs `poste` to `~/.local/bin` (set `POSTE_INSTALL_DIR` to change it, `POSTE_VERSION` to pin one). Run it again to update; it restarts background sync if that is running.

With Go 1.26 or newer:

```sh
go install github.com/hacke-rc/poste@latest
```

To look around without installing poste, Go can run the demo straight from the module:

```sh
go run github.com/hacke-rc/poste@latest --demo
```

From a checkout, `make install` builds and installs it; `poste --update` later rebuilds from that checkout.

The [site](https://hacke-rc.github.io/poste/) lives in `site/`. Its terminal screens are captured from `poste --demo` by `python3 site/tools/capture.py`; rerun it after UI changes. Its fonts are cut down to the characters pages use by `python3 site/tools/fonts.py` (needs `pip install fonttools brotli`), which deploys run and a local preview needs once. Preview it with a server that answers range requests, such as `npx http-server site`: under `python3 -m http.server` the launch video cannot seek. The [try it in your browser](https://hacke-rc.github.io/poste/try/) page runs the same demo compiled to WebAssembly: `scripts/wasm.sh` builds it into `site/try` and `node scripts/wasm-smoke.mjs` checks it.

### Releasing

Bump `Version` in `internal/buildinfo/buildinfo.go`, commit, then push a matching tag:

```sh
git tag v0.15.4 && git push origin v0.15.4
```

The release workflow checks the tag against `Version`, runs the tests, builds the four archives with `scripts/dist.sh` (also `make dist`) and publishes them with `SHA256SUMS`. Windows is not supported: background sync and notifications use Unix process APIs.

## Start

```sh
poste          # connect Gmail, or open your remembered account
poste --demo   # explore sample mail and drafts, including image previews in Kitty or Ghostty
poste --logout # remove the last active account and its saved credentials
poste --clear-cache # remove disk cache for the last active account
poste --install-background # install and start background mail sync
poste --background-status  # show whether background sync is running
poste --remove-background  # stop and remove background sync
poste --update             # build/install the remembered local checkout; restart active daemon
poste --update --source /path/to/poste # select a checkout or Git worktree explicitly
poste --version            # release, full Git revision, dirty marker and Go toolchain
poste --version-json       # machine-readable build identity
```

From a checkout, `make install` (or `make update`) installs to `~/.local/bin/poste` with the same updater as `poste --update`. Use `make build` for a standalone local binary. Requires Go 1.26 or newer and Git to build; Go is not needed to run the client.

### Updating safely

`poste --update` builds the current local checkout, not a remote release. It uses the current directory when it is a Poste checkout, otherwise the source path saved by the last successful install. `--source` selects a different checkout/worktree. It never pulls, switches branches, commits, or pushes. Update your checkout explicitly first if you want newer source.

The updater builds and validates a temporary binary before replacing the installed executable by atomic rename. Build failures leave the installed version untouched. If the local daemon is active, the updater restarts it with enough time for its 45-second stop grace and verifies its loaded executable matches the installed file. A failed restart restores the previous binary and attempts to restart it. Stopped or uninstalled daemons stay stopped. Open terminal sessions must be restarted separately. Installation provenance (checkout, release, revision, dirty state, timestamp and SHA-256) is saved privately in `$XDG_CONFIG_HOME/poste/installation.json`.

`poste --background-status` reports the daemon's PID, executable and **loaded** build identity, not merely the binary currently on disk. `--version-json` exposes `version`, `revision`, `commit_time`, `go_version`, and `dirty`. The release version is maintained in `internal/buildinfo`; Go's embedded VCS metadata distinguishes every commit and marks uncommitted builds instead of repeatedly reporting the old fixed version.

## Microsoft setup

Outlook, Hotmail, and Microsoft 365 mail use Microsoft Graph with browser sign-in. In **Ctrl+A → Add account → Microsoft Outlook**, press Enter to sign in, enter the displayed code at `microsoft.com/devicelogin`, and approve Poste. OAuth credentials stay in the system keyring and renew automatically, including when the background service is running. No IMAP or SMTP configuration is required.

Poste needs one public-client Microsoft Entra app registration. Under **App registrations**, register Poste for organizational and personal Microsoft accounts, enable **Authentication → Allow public client flows**, and configure the public identifiers once. An existing single-directory registration needs `signInAudience: "AzureADandPersonalMicrosoftAccount"` and `api.requestedAccessTokenVersion: 2` in its manifest to support personal accounts:

```sh
poste --microsoft-client-id YOUR_APPLICATION_CLIENT_ID
# If your registration needs a specific directory:
poste --microsoft-tenant YOUR_DIRECTORY_TENANT_ID
# Optional terminal-only sign-in instead of the account picker:
poste --add-microsoft
```

There is no client secret. Poste requests delegated `User.Read`, `Mail.ReadWrite`, `Mail.Send`, and `offline_access`; company policies may require administrator approval. `POSTE_MICROSOFT_CLIENT_ID` and `POSTE_MICROSOFT_TENANT` can override local configuration. Existing accounts retain the registration used to authorize them.

Outlook accounts share the existing account switching, disk cache, 20-message paging, next-two-page prefetch, MIME/HTML reader, attachments, conversations, optimistic actions, undo, and local drafts/outbox. **Archive** is Outlook's archive folder; **All folders** also includes Spam and Trash. Existing custom folders appear in the mailbox and Move pickers. Gmail label operations do not apply to Outlook folders.

Gmail and Microsoft can use the same login address. Their credentials, caches, drafts, queued sends, and saved views remain separate. When addresses match, the account picker and address bar identify the provider as Gmail or Outlook.

Search supports text, `from:`, `to:`, `cc:`, `bcc:`, `subject:`, `body:`, `has:attachment`, and Outlook's `received:` date syntax. `is:read`, `is:unread`, and `is:starred` work alone; combining them with text search is not supported yet. Microsoft limits message text searches to 1,000 results. Small Outlook messages use MIME submission; larger attachments use Graph draft upload sessions before sending. Poste applies a conservative 25 MiB raw attachment / 35 MiB encoded message cap for Outlook, and 18 MiB raw / 25 MiB encoded for Gmail. Validation runs before confirmation; your provider or organization can impose a smaller limit.

The background worker polls Outlook once a minute and retains separate Gmail IMAP IDLE connections. Microsoft Graph also offers change-notification webhooks, which require a publicly reachable endpoint; Poste does not require a hosted service. No real email is sent during automated tests.

References: [Microsoft app registration](https://learn.microsoft.com/en-us/graph/auth-register-app-v2), [device sign-in](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-device-code), [mail API](https://learn.microsoft.com/en-us/graph/api/resources/mail-api-overview), [message search](https://learn.microsoft.com/en-us/graph/search-query-parameter).

## Gmail setup

### App password

New Gmail accounts sign in with an app password by default — no Google Cloud project or OAuth client configuration is required. Poste never asks for your ordinary Google account password.

1. Enable **2-Step Verification** on your Google account if needed.
2. Open [Google App Passwords](https://myaccount.google.com/apppasswords) (or press **Ctrl+O** on the Gmail form), create one named **poste**, and copy the 16-letter code.
3. Choose **Ctrl+A → Add account → Gmail**, enter your full email address, paste that 16-letter code (spaces are accepted), and press Enter.

App passwords require 2-Step Verification and may be unavailable for some managed Google Workspace accounts, Advanced Protection accounts, or security-key-only configurations. Google prefers OAuth; app passwords are a compatibility path until public OAuth verification is completed. See [Google's app password requirements](https://support.google.com/accounts/answer/185833?hl=en).

### Browser sign-in (advanced)

If you have your own Google OAuth **Desktop app** client, you can configure it and sign in from the command line:

```sh
# Import the downloaded Desktop app client JSON; it stays outside Git.
poste --google-client /path/to/client_secret.json
# Sign in to a Gmail mailbox in your browser:
poste --add-google
```

The client configuration is stored privately in `google.json` in Poste's config directory. Poste uses PKCE and a temporary loopback callback, and requests `openid`, `email`, and `https://mail.google.com/` for Gmail IMAP and SMTP. Access and refresh tokens stay in the system keyring and renew automatically across the TUI and background worker. Existing Google OAuth accounts continue to refresh and reconnect through browser sign-in, preserving their cached mail, drafts, and account preferences.

For a Google project in **Testing**, add your addresses to its test users; Gmail refresh tokens expire after seven days in that mode. A public release using the full mail scope requires Google's restricted-scope verification unless an exception applies. See [desktop OAuth](https://developers.google.com/identity/protocols/oauth2/native-app), [Gmail permissions](https://developers.google.com/workspace/gmail/imap/xoauth2-protocol), and [verification requirements](https://developers.google.com/identity/protocols/oauth2/production-readiness/restricted-scope-verification).

Passwords and OAuth tokens are remembered in your **system keyring**, never in the account JSON. On Linux this needs a working Secret Service keyring, such as GNOME Keyring or compatible KWallet. If the keyring cannot save credentials, the account remains usable for that session, and the UI reports that it was not remembered. Ctrl+R disables remembering. Ctrl+O opens Google's app-password page on the password form, or reopens the browser during OAuth reconnection.

Once an account is remembered, future launches show its cached inbox immediately and reconnect in the background. Temporary connection failures keep cached mail visible; press R to retry or a to sign in again.

IMAP and SMTP connect directly to Google's documented TLS endpoints. No proxy, analytics, or hosted backend. Login verifies SMTP authentication without sending a message; no outgoing mail is sent until you explicitly confirm it in the composer.

## Fastmail setup

Choose **Ctrl+A → Add account → Fastmail**, then press Enter to approve Poste in your browser. No developer console, client secret, or app password is needed. Command-line sign-in is also available:

```sh
poste --add-fastmail
```

Poste registers a native public client automatically with Fastmail, uses PKCE and a provider-specific loopback callback, and requests mail and offline access only. The authenticated mailbox comes from Fastmail's token response, including custom-domain addresses. Mail connects directly over TLS to Fastmail's IMAP and SMTP servers using OAuth; login checks SMTP authentication without sending mail.

Access and rotating refresh tokens stay in the system keyring. The TUI and background worker serialize renewal so they never reuse a superseded refresh token. Reconnecting preserves an existing Fastmail account's mail cache, drafts, name, and signature. An address saved for a different provider is not silently replaced.

**Alt+P** on Fastmail's setup screen selects the app-password alternative; **Alt+B** returns to browser sign-in. **Ctrl+R** toggles remembering and **Ctrl+O** reopens the browser while waiting. See [Fastmail's developer documentation](https://www.fastmail.com/dev/#oauth-at-fastmail).

## Background mail sync

On Linux with systemd, open **Settings → Sync & storage → Background mail sync → Install**, or run `poste --install-background`. Poste installs a private user service that starts with your user session and watches every remembered account. It caches the newest three Inbox pages and fetches recent message bodies while the TUI is closed, so most first opens come from disk. Gmail bodies are fetched ten per command. Messages over 8 MiB and bodies beyond the per-pass cache budget stay on demand. The normal per-account cache limit still applies.

The worker uses Gmail's IMAP `IDLE` capability for push-style updates, checks durable local account work at least once a minute, reconnects before Gmail's approximate 24-hour IMAP session limit, and retries connection failures with capped exponential backoff. Outlook polls locally; no public webhook or Poste webmail server is needed. It uses existing credentials from the system keyring. Body prefetch never marks mail read; explicit queued read/unread actions are replayed separately. Check it with `poste --background-status` or `systemctl --user status poste-sync.service`; logs are available through `journalctl --user -u poste-sync.service`.

Stopping the service abandons its Inbox listing and downloads, skips queued account work that has not begun, and lets a step already talking to the provider finish. The service exits within ten seconds even when a worker cannot be interrupted, well inside the 45 seconds systemd allows before killing it.

On Linux, a running worker can supply the TUI's initial live Inbox page over a
private, same-user Unix socket, avoiding a second sign-in before fresh mail is
visible. The worker performs a new provider listing; cached fallback pages are
not accepted as fresh. Folder names are remembered and refreshed after the page
appears. Later operations still use the TUI's own provider connection. An absent
or unavailable worker falls back to direct startup; a stalled request is bounded
at 1.5 seconds. Other platforms keep direct startup.
The socket lives under the UID-owned `/run/user/<uid>/poste-startup`, not `/tmp`,
so the worker's systemd `PrivateTmp` sandbox does not hide it from the TUI.
The directory and socket require modes 0700 and 0600, and both peers verify UID.

The measured active-account launch reached fresh mail in 0.53 seconds, compared
with 2.34 seconds before the broker; cached first paint was 0.10 versus 0.05
seconds. The newer TUI run was capped at 75% of one CPU. Separate read-only
broker requests returned genuine provider pages for all three saved accounts
in 273–522 ms. These are observed timings, not a latency guarantee.

The [Gmail API push mechanism](https://developers.google.com/workspace/gmail/api/guides/push) requires a Cloud Pub/Sub topic and subscription, publish permissions, notification-history processing, and watch renewal. Poste instead uses IMAP `IDLE`, advertised directly by [Gmail's IMAP server](https://developers.google.com/workspace/gmail/imap/imap-extensions), with either OAuth or an app password. It provides local push without a hosted webhook.

## Accounts and settings

**Ctrl+A** opens the account picker; click the email address pinned at the bottom-left for the same menu. The address sits below the folders, or below the message list when a narrow terminal hides the sidebar. Long addresses truncate in place; the picker shows them in full. Enter switches, **+** adds an account, **r** renames it in the picker, **R** reconnects, **s** edits its signature, **d** sets the default sender, and **x** removes it after confirmation. Adding a second account preserves your existing login. Each account has independent mail caches, searches, drafts, history, and in-session reading position. Removing an account keeps its local mail and drafts and leaves other accounts connected. Cancel its pending sends first.

Press **,** for settings. Changes save automatically:

Choice rows show their current value; use Left/Right or Enter to cycle them. Press Enter on a number, type the exact value in place, and press Enter again. Invalid values stay in the editor with the accepted range visible.

**Ctrl+K** also searches the settings catalog, showing each setting's current value. Enter toggles a choice, opens a numeric editor, or runs its existing settings action. Search **Hide email addresses** to toggle streaming privacy directly, including while composing. Settings and palette entries share their definitions; adding a setting makes it discoverable without a separate palette registration. The composer exposes only in-place preferences, not service or account-navigation settings actions.

- **Accounts:** identities, credentials, signatures, and default sender.
- **Appearance:** theme preview, list width, compact rows, **Hide email addresses** for streaming, and **Show unread counts** (off by default).
- **Reading:** mark read on preview (off by default), quoted history, and original HTML preference.
- **Sync & storage:** background refresh (every two minutes by default; manual is available), last/default startup account, per-account disk-cache budget, and disk-cache clearing.
- **Background service:** optional IMAP-push caching while Poste is closed, installed or removed from Sync & storage.
- **Notifications:** desktop alerts (opt-in), sound, local quiet hours and per-account mute. Privacy mode hides notification content.
- **Composing:** undo-send delay (10 seconds by default), provider draft synchronization, optional Vim bindings and sending identities.

**Hide email addresses** is off by default. Enable it under **Settings → Appearance** to mask account, sender, and recipient addresses, including the account picker, message text, search, and composer. It stays enabled when switching messages or accounts and after restarting Poste. Masking is display-only: stored mail, drafts, and actual sending recipients are unchanged. Image previews and original-HTML graphics are hidden while it is enabled, without changing your saved image preferences. Names and other message content remain visible; this is not a full-content privacy mode, and it does not redact copied/exported mail or external applications.

New messages use the default sender if configured; replies and forwards stay with the account containing the original email. The composer always displays **From**. Ctrl+A in the composer saves its draft before switching accounts; returning resumes that account's editor. Startup can reopen the last active account or your default account. The old single-account file and local draft migrate automatically.

### Notifications and unread totals

Enable **Settings → Notifications → Desktop notifications** or find it in **Ctrl+K**. First synchronization establishes a baseline without alerting old mail; subsequent unread arrivals are grouped per account and deduplicated across the TUI and background worker. Quiet hours use `HH:MM-HH:MM` in local time. Muting applies to the selected account; choose a real account rather than All accounts to change it. **Hide email addresses** makes alerts generic, without sender, subject or body. Notification clicks reopen the exact account/message; an existing Poste session consumes the request, otherwise a terminal is launched. This uses the local freedesktop notification service and requires action support for clicks. Background alerts while Poste is closed require the installed local sync service; nothing runs while the machine is off.

Unread-count badges are hidden by default. Enable **Settings → Appearance → Show unread counts**, or search **Show unread counts** in **Ctrl+K**. This controls totals beside folders and accounts without hiding individual unread-message markers. When enabled, folder badges show provider counts and account badges count Inbox only, so overlapping Gmail labels are never summed. `0` means known empty, `?` means unknown, and `~` marks a cached/stale count. Counts refresh asynchronously and invalidate after mailbox changes.

### Draft synchronization and offline work

Drafts save locally first. With **Composing → Sync drafts with mail provider** enabled, Gmail drafts synchronize over the existing authenticated IMAP connection and Outlook drafts through Graph. The Drafts picker also imports drafts made in other clients; for Gmail, every message in the Drafts mailbox counts, because Gmail's web client does not always set the IMAP `\Draft` flag. A remote edit during composition produces a conflict instead of overwriting it; **c** in the draft picker keeps your local version as a separate draft. HTML-only drafts warn before being resumed as plain text. Discarding or successfully sending a synchronized draft queues targeted remote-draft cleanup; uncertain sends never delete the remote draft automatically. An interrupted draft upload that the provider provably never received is retried with a fresh operation instead of blocking synchronization or cleanup indefinitely.

To continue writing, press **d** (or **Ctrl+K → Drafts**), select a row with **↑/↓**, and press **Enter → edit draft**. In the provider's Drafts mailbox, selecting a draft exposes **Enter edit draft** in the footer and **Edit selected draft** in Ctrl+K. Editing uses the latest local saved record when available, not the reader's potentially older preview. Enter only ever opens the draft identified by the selected row; when Gmail or Outlook replaced that row during synchronization, Poste refreshes Drafts so you can select its current copy. Background draft refreshes preserve your selected row and filter.

Closing the composer with **Esc** (or **Ctrl+C** with Vim bindings) asks whether to keep your edits. For a draft you opened for editing, **d discard changes** puts it back exactly as it was saved and leaves it in Drafts and at the provider. For a message you started in this session, **d discard** drops it.

Deleting a draft is its own action, shown in the footer: **x** on a row in the draft list or in the provider's Drafts mailbox (**#** and **Delete** do the same on a draft row) asks for confirmation, then removes the draft from Poste and from Gmail or Outlook. Ordinary mail shows **# trash** instead.

`poste --demo` has a Drafts folder with three sample drafts (a reply, a list to try Vim line selections on, and an unaddressed note), so editing, discarding changes, deleting and saving drafts can all be tried without an account. Demo drafts live only in memory; the demo never writes drafts to your configuration directory.

**Ctrl+S** confirms the local save immediately; provider synchronization reports its own completion or error. If an earlier autosave is uploading, it finishes that snapshot and then uploads the latest saved subject/body before becoming idle. Mutable provider drafts bypass permanent body-cache hits while online, and a completed sync refreshes an open Drafts mailbox. External edits are retained as separate conflict copies; a failed replacement never hides the newer remote version. Use **c** in the draft picker to keep a local conflict as a separate draft rather than overwrite another client's version.

Read/unread, star, archive, trash, move and label actions enter a private durable journal, even while online. **Queued locally** acknowledges the disk commit; provider confirmation runs separately in the background. Network replay and undo do not hold the local journal lock, so another local action can save while the provider is slow. **Recent actions** shows pending/confirmed work; Enter cancels an unattempted action or undoes a confirmed action. Ambiguous moves require provider inspection; **r** acknowledges reviewed state without repeating the operation. The bounded journal retains recent undo receipts; retiring old history can invalidate older cache snapshots, which refill on refresh.

Offline search covers cached headers and bodies with text, quoted phrases, negation, `from:`, `to:`, `subject:`, `is:unread`, `is:read`, `is:starred`, `before:`, `after:` and `date:`. Results are labeled **Local cached mail only**; they are not a complete server mailbox search. Unsupported operators produce an explicit error. Searches reuse an in-memory index; files or long bodies omitted from the bounded preview index are still scanned for full offline searches. Press **R** to reconnect.

When sending offline, confirmation explicitly offers **Queue until online**. These user-approved waiting messages survive restart and send once an account connection is available. The ordinary short undo-send queue retains its review-after-restart policy. A process interrupted during delivery is marked uncertain and is never automatically resent; inspect Sent before retrying. Review or cancel waiting messages in Outbox.

### Local snooze and follow-up reminders

Use **Ctrl+K → Snooze on this device**, **Remind me about this email**, or **Reminders**. Snooze hides the message only in Poste until its deadline; it does not move or snooze the provider mailbox, and other devices remain unchanged. Follow-up reminders leave the message visible. Choose a preset or `YYYY-MM-DD HH:MM` in local time. Due mail reappears even offline; the reminder manager supports open, reschedule, dismiss and early unsnooze. Desktop alerts use the same notification and quiet-hours preferences. Overdue reminders are processed when Poste or its local worker next runs; no cloud scheduler or phone notification is implied.

### Vim composer bindings

Enable **Settings → Composing → Vim composer bindings** (also in Ctrl+K). New drafts start in Insert mode. **Esc** enters Normal mode; **i/a/I/A** enter Insert, **h/j/k/l**, **w/b/e**, **0/^/$**, **gg/G** move, **x**, **dd/dw/d$**, **cc/cw/c$**, **yy**, **p/P**, **r**, **o/O** edit, and **u/Ctrl+R** undo/redo. Counts such as **3dd** are supported. These bindings apply to recipients, subject and body; Tab still switches fields. **Ctrl+S** saves, **Ctrl+X** reviews sending and **Ctrl+C** opens the close/save prompt. At that prompt **d/D/Ctrl+D** discards without waiting for an in-flight draft upload; **s/Enter** saves. This is a focused Vim-style editing mode, not an embedded full Vim runtime.

**v** starts a character selection and **V** a line selection; **v/V** switches between them or ends the selection, and **Esc** ends it. All motions and counts extend the selection, and **o** jumps to its other end. On a selection, **d/x** delete, **y** yanks, **c/s** change, **D/X/Y/C/S** act on the whole lines, **~/u/U** toggle, lower or upper the case, **r** replaces each character, and **p/P** put the register over it. The replaced text becomes the register, as in Vim. Selections are highlighted in recipients, subject and body.

With Vim bindings the body keeps a steady cursor that always stays on screen, including while a key is held; the header fields' cursor never stays in the hidden half of its blink after a Vim key. The composer shows only **INSERT**, **NORMAL**, **VISUAL** or **VISUAL LINE** on the terminal's last row. No mode badge or shortcut guide is shown while writing. Sending displays a short confirmation prompt; **Y**, **y**, or **Enter** confirms and **Esc** cancels.

### Voxtype dictation

If the Voxtype daemon is installed and running, **hold Space** in any Poste text input to record and release it to transcribe. A quick Space tap remains a normal space. This covers account setup, mail search, message find, settings editors, and every composer field. While active, the status bar shows a moving indicator and the current recording or transcription phase. **Alt+D** remains an explicit start/stop toggle. Configure the behavior under **Settings → Dictation**: **Hold Space**, **Alt+D toggle**, or **Off**, plus hold delay, transcription timeout, and an optional installed Voxtype model. In terminals that report key releases through the Kitty keyboard protocol (Kitty, Ghostty, WezTerm, foot, Alacritty, iTerm2), Hold Space follows the release of Space itself. Elsewhere it uses Linux physical-key state when available; if neither is available, Space remains ordinary input and Poste points you to Alt+D. **Ctrl+C** still opens the composer close prompt while dictation cleanup finishes; **Esc** cancels dictation without closing the composer.

## Keys

| Key | Action |
| --- | --- |
| Tab / Shift+Tab | Focus folders, messages, or reader |
| j / k, arrows | Move within the focused pane |
| [ / ] | Previous / next message while keeping reader focus |
| t | Open / close the full conversation |
| b | Open mailbox picker |
| Ctrl+B | Hide / show the left mailbox panel |
| Ctrl+A | Switch / manage accounts |
| , | Settings |
| Ctrl+K | Searchable command palette |
| Enter | Focus reader and mark message read |
| Shift+F | Toggle fullscreen email reader; Esc returns to split view |
| Ctrl+N / click “Next page” | Continue after the last email on the current page |
| / | Search the focused pane: mailbox search from the message list, or find text inside the open email from the reader |
| n / N | Next / previous text match in an opened search result or find-in-message |
| U | Toggle unread-only filter |
| S / B | Save current search / open saved searches |
| Esc | Return to message list; press Esc twice to clear an applied search |
| R | Refresh |
| Ctrl+N / Ctrl+P, Right / Left | Next / previous 20-message page |
| g / G | First / last loaded message |
| c / r / Alt+Shift+R / f | Compose / reply / reply all / forward |
| s / u | Star / mark read when selected; toggle the current email otherwise |
| e | Archive from Inbox |
| # / Delete | Move to Trash, with confirmation; on a draft row, delete the draft |
| x | Delete the selected draft (draft list or Drafts mailbox), with confirmation |
| Space / * | Select one message / select the current page |
| m / l | Move selected messages / apply or manage labels |
| z / Z | Cancel queued send or undo last action / recent actions |
| O | Review pending and failed sends |
| D | Download all attachments |
| a / Shift+A | Browse attachments; fullscreen keeps the email visible beside the preview |
| Shift+V | Select an email range; j/k or arrows extend, V keeps, Enter opens actions, Esc clears |
| H | Toggle styled reader / original HTML design in Kitty or Ghostty |
| Alt+1…9,0,a…z | Open the link with the matching marker in the email |
| y | Copy the opened message to the clipboard |
| d | Browse this account's local drafts |
| PgUp / PgDn | Change pages in the message list; scroll in the reader |
| T | Preview and save a theme |
| ? / q | Help / quit |

**Ctrl+K** opens the executable command palette from mail, attachments, conversations, or the composer. It starts ready to type, ranks commands for the focused area first, and searches action names before descriptions and shortcuts. Use Up/Down to choose, Enter to run, and Esc to close. **Ctrl+P** goes to the previous mailbox page, not the palette. **?** opens the grouped shortcut reference; press **/** there to filter it.

Compose: Tab switches To, subject, and body, plus CC and BCC once they show; Shift+Tab goes back. CC and BCC appear with **Alt+C**, a click on **Cc/Bcc** at the end of the To row, or when a draft already has them. **Hold Space** records into the focused field and release transcribes; a quick tap inserts a normal space. **Alt+D** starts or stops Voxtype dictation explicitly, and **Esc** cancels an active recording. Drafts autosave after a pause in typing, with separate files for each message. **Ctrl+O** attaches a local file, **Ctrl+D** removes an attachment, and **Ctrl+N** suggests recipients from this account's cached mail; **Ctrl+K** lists every composer action. Combined attachments are limited to 18 MiB; the encoded message must fit within 25 MiB. BCC recipients are included only in the SMTP envelope. Drafts are local, not synced to Gmail Drafts; **b → Drafts** reads Gmail's folder, while **d** opens poste drafts. In the draft picker, **x** deletes after confirmation.

After confirming send, the footer shows a countdown. **z** cancels during that delay and keeps the message as a draft; it cannot recall a message after transmission starts. **O** opens the outbox. Switching accounts preserves the original sending identity and countdown. Quitting never schedules automatic sends on the next launch: persisted queued messages require review. A connection failure after SMTP submission can leave delivery uncertain; poste says to check Sent before sending again and never automatically retries it.

Press **Space** to select the current email. Selection uses the row highlight instead of persistent checkboxes, and immediately shows a count above the list and a clickable action bar below. Press **Enter** or click **Actions** for archive, star/unstar, mark read/unread, trash, move, labels, select page, and clear. Read/unread, star/unstar, archive, trash, and move update the visible list and reader immediately. A failed local journal save restores the affected optimistic change; a provider failure retains durable intent for retry or review instead of claiming confirmation. **s** stars the selected batch and **u** marks it read; the menu offers explicit **Remove star** and **Mark unread** actions. **m** only shows real move destinations such as Inbox, Trash, Spam, and custom labels; Gmail views like Starred stay out of that picker. **Shift+V** starts a range at the current email: **j/k** or arrows extend it, **V** keeps it, **Enter** opens actions, and **Esc** clears it. **\*** selects the current page. In **l**, Enter applies a label, **-** removes it from the selection, **+** creates and immediately applies a new label, **r** renames it, and **x** deletes the label after confirmation without deleting messages. **z** undoes the last mail action; **Z** shows up to 30 account-specific actions. Partial batches report failures and keep failed selections. Undo preserves successful results when a retry is needed, and refuses to overwrite conflicting newer changes. Label creation/renaming/deletion and deleting local drafts have no undo.

In fullscreen, messages with attachments show a file panel on the right. Click a file or press **a** to preview it beside the email; **a/Esc** closes the preview. Opening a file preview switches original HTML to selectable text so the email and file remain readable together. **Ctrl+A** continues to switch accounts; **i** opens sign-in when offline.

Click a message to preview it; by default previewing leaves it unread. Cached bodies paint during the selection update, without a loading screen or debounce. A body that has not been opened yet uses the account's existing authenticated IMAP session instead of reconnecting to Gmail. The mouse wheel scrolls the pane under the pointer. Refresh preserves the selected message, and a failed refresh keeps the existing inbox visible. Each fetch loads three pages (up to 60 message summaries), displayed 20 at a time. Moving within those three pages needs no further summary fetch; moving beyond them loads the next three. Message bodies and attachments load when you preview a message, then remain cached for revisits.

Dates use your local timezone. Long subjects wrap in the reader, and repeated spacer lines in mail are collapsed while retaining paragraph breaks and code indentation.

Drag across text in the reading pane to select it; releasing the mouse copies it to your clipboard automatically. No modifier or copy shortcut is needed. Click a link to open its full destination in your default browser; dragging over a link copies its label instead. Press **y** to copy the whole opened message, including text outside the visible area. Native terminal selection shortcuts still work. Over SSH, copying uses the connected terminal’s OSC 52 clipboard support instead of a clipboard on the remote host. Local desktop copying is unchanged, with terminal copying as a fallback. The terminal must allow OSC 52; tmux also needs `set-clipboard on`. “Sent to terminal clipboard” means the request was written; the terminal does not acknowledge whether it accepted it. In original HTML image mode, use **H** to return to selectable text.

Press **t** to open the selected email's Gmail conversation. It includes sent and received replies from All mail, with chronological sender/date headers. Click a reply header or use **{ / }** to open the previous/next reply; **g / G** jumps to the first/last loaded reply. Only the opened message's body is fetched. Longer conversations load 20 headers at a time; **o** loads older replies. **v** expands or folds repeated quoted history. **r** replies to the opened message and **D** saves its attachments. Return with **t** or **Esc** to star, mark read, archive, or trash messages in the list. Trash and Spam conversations stay scoped to their respective mailbox.

Conversation headers and opened replies are cached locally for offline revisits. Quoted original messages also get distinct headers and quote rails in the regular reader, including nested and wrapped reply headers. Conversation identity uses Gmail's [thread ID extension](https://developers.google.com/workspace/gmail/imap/imap-extensions#access_to_the_gmail_thread_id_x-gm-thrid), rather than matching subjects.

At widths below 110 columns, the mailbox rail hides to preserve the left/right reading layout. Use `b` to pick a folder, or focus folders with Shift+Tab from the message list and use arrows; the list title shows the selected folder. The app needs at least 60 × 18 cells; 110 × 32 or larger is more comfortable.

While editing mailbox search, filter suggestions appear below the field. Use **↑/↓** to choose, **Tab** or a click to complete, and **Enter** to submit the literal query. Enter runs a recent search only after you explicitly select it with the arrows; an empty field or matching prefix never silently substitutes history. Suggestions use cached labels and contacts, without network requests while typing.

Search results show the query once, followed by one quiet mailbox/status line; filter tools appear only while editing. The account stays in its pinned bottom-left control: **Ctrl+A** or clicking that address opens the account picker. **Ctrl+S** or clicking the scope line switches the proposed scope between the current mailbox and All mail; Outlook's All mail searches across folders rather than only Archive. Query and mailbox-scope edits apply on Enter; **Esc** cancels them. Empty results offer scope and filter recovery instead of appearing while a search is still loading.

**Ctrl+F** selects individual query filters. Use **←/→** to choose one, **Delete/Backspace** to remove it, and **Enter/Tab** to edit its original text; **Esc** returns to query editing. Quoted values and grouped expressions remain intact. Outlook-specific query limitations appear before submission; All accounts shows these as advisory because other providers may support the query.

Submitting a new online query can show **Cached only · checking…** while the provider searches. These are incomplete cached-only matches, not authoritative results; the provider replaces them while preserving the selected message's native identity when possible. Unsupported local syntax skips the preview without restricting provider search. The retained index is capped at 16 MiB, 16,384 rows and 4,096 files, with up to 64 KiB of text per body. Unchanged warm queries do not reread cached message contents; cache writes, evictions and mailbox-validity changes invalidate the affected entries.

Search explanations prioritize the selected message, then visible rows, reuse cached bodies and fetch remaining visible excerpts in batches of up to three. A highlighted sender or subject never receives a misleading hidden-content explanation when no body match is found. Provisional local rows never trigger automatic provider body fetches or mark-read actions.

Synthetic local lookup measurement under a 75%-of-one-CPU quota, using 512 cached messages (not provider latency):

| Index state | Query time | Cached-message content reads |
| --- | ---: | ---: |
| Cold | 41.8 ms | 512 |
| Warm | 3.11 ms | 0 |

Warm queries were about **13.4× faster** in this fixture.

After opening a search result, press **n** to jump to its first visible text match and again to advance; **N** goes backward. Matches wrap within the same email, using the applied search's text terms and phrases, not its filter syntax. An explicit find-in-message query takes priority. Hidden-only matches keep their explanation note and do not turn the mailbox page. Use **Ctrl+N** / **Ctrl+P** for next / previous mailbox pages. In the composer, **Ctrl+N** still suggests recipients; PDF attachment paging keeps its own **n/p** shortcuts.

## HTML mail

HTML messages open in a styled terminal reader: headings, bold and italic text, lists, simple data tables, quote rails, numbered links and links. Images are not shown in this text reader. Link labels and the compact link list retain full destinations as terminal hyperlinks (OSC 8), without printing long tracking tokens; use your terminal's link-opening gesture or the matching `Alt+key` marker. It follows poste's colors and keeps text selectable. Plain-text messages continue to use the normal reader. The raw HTML alternative and embedded-image references are retained in the private mail cache; older cached messages stay readable and upgrade on their next successful read. Startup refresh also upgrades the currently selected cached message.

The text reader never shows images or loads anything from the network. Images appear only in the original HTML view (**H**), which loads every image in the email: embedded ones directly and remote ones through isolated HTTPS requests without cookies or referrers, with private-network destinations and tracking pixels rejected and byte and pixel limits enforced. Images that do not declare a size are shown small. **Settings → Reading → Image rendering** controls graphical attachment previews.

Press **H** in Kitty or Ghostty, outside tmux, to show the sender's HTML/CSS design as a scrollable image in the right pane. **j/k** scrolls; **H** returns to the styled reader at its previous position. In a conversation this renders the opened reply, and **v** also controls quoted history in the original-design view. Attachments remain available with **A**. Text stays visible while the browser renders. Slow remote images no longer hold up the HTML: the sender's design appears with embedded and cached images first, then fills in downloaded images without returning to the top. Recent completed previews reopen directly from memory. Local rendering takes about 0.4 s for the first preview and about 0.1 s with a warm browser on small messages; remote image downloads can take longer. Kitty's graphics protocol places an image of at most 296 rows, so a longer mail is drawn as several images stacked without a gap. The picture is sized to your terminal's real cells, which Kitty and Ghostty report in pixels; a terminal that does not say is taken to have cells twice as tall as wide.

The HTML preview uses the active Poste theme's background and text color throughout, including nested sender tables and cards. Sender background colors and gradients are overridden together with text colors to preserve contrast; embedded image pixels remain unchanged. Saving or cancelling a theme choice refreshes an open HTML preview; cached snapshots are separated by theme colors.

Original-design mode uses a local Chromium/Chrome installation, available on this machine. Other terminals retain the styled reader. No browser window opens. The browser runs on a temporary profile, apart from your normal browsing session. It is started for the first preview and kept for those that follow, together with at most one unused, isolated blank page. It is stopped, and its profile removed, after two minutes without a preview or when Poste quits. Every preview consumes its own private browser context, discarded with its page; a page that has held mail is never reused. Scripts, frames, forms, external fonts/stylesheets, and the browser's own network requests are disabled; Poste fetches the remote images itself and hands them to the page. The image itself has no clickable links or selectable text: toggle back to use the text version. Very large HTML falls back to text, and exceptionally long/wide original previews are shortened with a notice.

Warm-browser proportional memory measured 359 MB here with the spare blank page;
this is a latency-for-memory tradeoff, not a fixed memory bound. The terminal
smoke check also confirmed that all browser children exited when Poste quit.

Try **Studio North** in `poste --demo` for headings, emphasis, a table, and a styled button; the first Mira message also demonstrates an embedded image.

## Themes

Press **T**, use **↑/↓** to preview, then **Enter** to save or **Esc** to cancel. The choice survives restarts in `~/.config/poste/preferences.json`, separately from account credentials. `poste --list-themes` lists IDs; `poste --theme dracula` overrides the theme for one launch.

Sixteen palettes include Poste, Tokyo Night (Night, Storm, Moon, Day), Dracula, Catppuccin (Mocha, Macchiato, Frappé, Latte), Gruvbox (Dark, Light), Nord, One Dark, and Solarized (Dark, Light). Sender names, unread markers, links, stars, focus, and status each have distinct palette roles. The bottom bar separates pane/status information from grouped shortcuts, adapting to the terminal width.

Colors derive from the official [Tokyo Night](https://github.com/folke/tokyonight.nvim/tree/main/extras/kitty), [Dracula](https://github.com/dracula/kitty), [Catppuccin](https://github.com/catppuccin/kitty/tree/main/themes), [Gruvbox](https://github.com/morhetz/gruvbox), [Nord](https://github.com/nordtheme/nord), [One Dark](https://github.com/joshdick/onedark.vim), and [Solarized](https://github.com/altercation/solarized) palettes, with supporting shades adjusted for mail readability.

## Terminal status and resume

In terminals that support the [Program Status Protocol](https://www.superlogical.com/rex/docs/build/program-status) (OSC 7501), such as Rex, Poste reports what it is doing: working while it updates mail or sends, blocked on a question (send this message? keep this draft?) or on sign-in, and otherwise idle with the mailbox title. Quitting clears the report.

Terminals that support the [Program Resume Protocol](https://www.superlogical.com/rex/docs/build/program-resume) (OSC 7577) set `OSC7577_TOKEN`; Poste then tells them how to bring it back after the terminal restarts: the same account and, when one is open, the same message, found again by its provider ID. The command holds IDs only, never subjects or bodies, and **Hide email addresses** keeps the message out of it. Unsent writing comes back as a local draft. Quitting withdraws the command, so a Poste you closed stays closed. Without the token nothing is sent.

## Hindi in Kitty

Direct Kitty 0.40+ uses its [text sizing protocol](https://sw.kovidgoyal.net/kitty/text-sizing-protocol/) to shape Devanagari groups with extra horizontal room. Use Noto Sans Devanagari in Kitty's configuration (already configured on this machine):

```conf
symbol_map U+0900-U+097F Noto Sans Devanagari
```

The extra cells only affect display: selecting Hindi copies the original Unicode, and link positions account for the shaped text. Other terminals and tmux retain normal text rendering. `POSTE_NO_TEXT_SIZING=1 poste` disables this path. The synthetic Studio North demo contains Hindi for checking it.

## Attachment previews

Press **A** to browse the opened message's files in the right pane. **j/k** or clicking a filename selects it and loads its preview. **Tab** switches between selecting files and scrolling the preview; **[ / ]** switches files from either focus. **D** saves only the selected file, and **Esc** returns to the message at the same scroll position. Opening previews does not mark mail read.

Text files (including Markdown, JSON, source code, and logs in UTF-8) show as scrollable text, capped at 128 KiB per preview. PDFs open one page at a time: **n/p** changes pages. In Kitty and Ghostty they render as page images; **v** switches between image and text. Other terminals, including tmux, show extracted text. Scanned PDFs need Kitty or Ghostty for a visual preview. PDF support uses Poppler's `pdfinfo`, `pdftotext`, and `pdftoppm`, already installed on this machine. Temporary PDF files live in a private directory and are removed after conversion. Unsupported files remain selectable and downloadable.

The demo's first message includes an image, a two-page PDF, and a text file to try this out.

## Images in Kitty and Ghostty

With **Settings → Reading → Image rendering** enabled in **Kitty or Ghostty**, outside tmux, attached, MIME-embedded, and explicitly loaded remote PNG, JPEG, GIF, or WebP images render inside the right pane using Unicode graphics placeholders. Plain PNG/JPEG and basic WebP render directly in Poste, sized to the terminal's actual cells. Animation and richer color/orientation metadata still use `kitten icat`, so keep `kitten` on PATH for those images. No image viewer window is opened. Images move with the reading pane when scrolled.

The attachment renderer previews up to three images per message. Animated GIF/APNG and extended WebP retain Kitty's frame handling. Images larger than 16 million pixels are rejected. Graphics are disabled under tmux and in other terminals; text and PDF text previews still work. `POSTE_NO_IMAGES=1 poste` disables graphics explicitly. Original HTML previews block the browser's network access and remain entirely inside the terminal.

## Local data and boundaries

- Account identities: `$XDG_CONFIG_HOME/poste/accounts.json` (normally `~/.config/poste/`), including active/default account and signatures. Passwords: separate OS keyring entries under service `poste`. A legacy `account.json` is read only until the first registry write.
- Local drafts: account-specific files in that same folder, with mode `0600`. These contain plaintext mail and are not removed by logout.
- Downloads: `~/Downloads/poste/mail-*/`, unique directories and filenames, files with mode `0600`. Files never open automatically.
- Mailbox pages and opened messages are cached as plaintext under `$XDG_CACHE_HOME/poste/<account-hash>/` (normally `~/.cache/poste/`), with private `0700` directories and `0600` files. The disk cache defaults to 128 MiB / 4096 files; the shared byte-budget setting is enforced independently for each account. The cache is measured against its budget every 32 writes or 8 MiB written, whichever comes first, so it can pass the budget by that much in between. Only the TUI's and the background worker's stores, which are told the budget, remove anything; a store opened to write unread totals or a queued action's marker used to cut a cache allowed more than the default back to the default. Previously cached pages and opened messages remain readable offline. `poste --clear-cache` removes the last active account's disk cache without signing out; logout leaves it intact. Clearing disk cache in settings keeps the current in-memory view. A smaller in-memory cache coalesces concurrent reads. Refresh with R or the configurable timer. Each Gmail account runs one IMAP command at a time on each of three authenticated sessions (listings and mail actions, message bodies, housekeeping) with bounded command timeouts, and replaces a session after a command failure. Closing an account is final: a request made afterwards fails instead of signing in again.
- Drafts, pending sends, operation journals, reminders, notification state, saved searches, and cached recipient suggestions are private files in the config directory. They contain plaintext local mail data and remain after logout. Only explicit **Queue until online** sends and queued mailbox actions resume automatically; ambiguous delivery and interrupted undo-send require review.
- Preview fetches use PEEK; the optional mark-read preference sends a separate flag update. Enter marks read explicitly.
- Opening a message schedules three nearby bodies through the existing account cache, following the direction of navigation and continuing across already-cached page boundaries. Reversing direction abandons obsolete speculative reads without taking a shared body from a foreground reader. Gmail fetches the bodies with one command on the session reserved for message bodies; Outlook reads them side by side. Overlapping reads share the same cache request. Prefetching never marks mail read, changes the reader, or surfaces speculative errors. Cached bodies remain available offline.
  With 100 ms modeled provider reads and completed lookahead, three upward
  openings went from 301 ms (three foreground reads) to 15 µs (none). This is
  a synthetic cache-hit measurement, not a live-provider latency claim.
- Archive is available from Inbox. Trash is a reversible move, not permanent deletion. Mailbox names come from IMAP special-use flags, so translated Gmail folders work.
- **Ctrl+A → All accounts** combines inboxes from signed-in Gmail and Outlook accounts, newest first. Cached inboxes appear immediately; accounts refresh concurrently, with 20 messages per page and the next two pages prefetched. The reader identifies the owning account. Mailbox actions and undo route to that account; replies and forwards open its composer. New messages use the default sender. Microsoft uses device OAuth; Gmail supports browser OAuth and app passwords. Offline mutation journals retain native account/message identities rather than merged row IDs.
- Search remembers the last 20 submitted queries per account (and a separate history for All accounts). Open mailbox search to see recent queries above operator suggestions; type to filter. **Enter** runs a recent query only after explicit arrow selection; **Tab** or a click accepts it into the field. Otherwise Enter submits literal input, even when it is empty or prefixes a recent query. History is saved privately in the config directory and survives restarts; cancelled and empty searches are not recorded.
- A tiny accent on the active pane's divider marks keyboard focus. In the reader it grows from the left as you scroll, filling the divider at the end. A small focus cue remains at the beginning; a message that fits on one screen is already complete. Background activity stays in the footer and does not change reading progress.
- Messages over 25 MB are left for Gmail. Email control sequences are stripped before terminal rendering.

## UI implementation

`internal/ui/model.go` dispatches messages; feature files own their state transitions.
Keyboard shortcuts and the command palette share `commands.go`. Popup behavior lives
with each feature behind `menuSpec`; settings rows share one catalog for display and
editing. The mail footer builds its badge, status, and hint groups before fitting them
to the terminal width. `footerState` records the precedence of overlapping contexts;
`footerView` owns rendering, not feature decisions.
Optimistic mail actions share pending-state settlement, while durable journal
acceptance remains distinct from provider confirmation. `App` routes global work
by account address and admits only specific in-flight results to hidden generations.
Page loads separate cached-row presentation from request scheduling; unified views
separate account-source construction from restoration and inbox seeding. Reader
rendering shares cell-highlight assembly and full image resets without conflating
the distinct search grammars, partial resets, or remote-image eligibility rules.
Composer persistence is account-bound through `draft_store.go`; demo records stay
in memory and mirror the demo mailbox. Dictation stop/cancel transitions are shared,
while Vim's linewise operators retain their line-start undo snapshots.
Settings row factories borrow the current model rather than copying it for every row.

### HTML rendering

Measured on 476 cached HTML letters (median 23 KB, largest 156 KB) in a reader 100
cells wide with 24-bit colour, before and after the changes described here:

| | median | 90% | 99% |
| --- | --- | --- | --- |
| Styled reader, a letter: was | 1.6 ms | 7.1 ms | 18.0 ms |
| Styled reader, a letter: is | 0.5 ms | 1.5 ms | 2.5 ms |
| One frame with the letter open: was | 3.8 ms | 7.3 ms | 13.0 ms |
| One frame with the letter open: is | 2.9 ms | 3.8 ms | 5.3 ms |
| Original design, after the first: was | 0.7–1.3 s | | |
| Original design, after the first: is | 0.12 s | 0.16 s | 0.29 s |

A newsletter's links are tracking URLs of up to 2 KB, and every pass over the
reader's text parsed each one again: one pass to wrap the text, and six or more to
measure, trim and paint each visible row of every frame. The text now names each
destination by a short reference (`linkDestinations` in `html_text.go`), and `View`
puts the destinations back as the frame leaves for the terminal. A reference carries
its document's number, so text left over from another message resolves to no link,
and a mail cannot write one: only `http`, `https` and `mailto` links are links.

Mail nests tables ten and twenty deep, and each level wrapped again what the level
below had just wrapped. Each step of the renderer now also says whether its lines
are known to fit, and `wrap` leaves alone what does. Nothing is said to fit one
cell, where a character two cells wide never does. Addresses hidden for privacy are
still masked at every level: what one pass leaves of two addresses run together
reads as an address to the next. The many short runs of a mail are painted with a
style's two escape sequences (`paint`) instead of a Lip Gloss render each.

None of this changes what is drawn. The 7,584 renderings of those letters (four
widths, quotes folded or not, addresses hidden or not) are byte for byte what they
were, and `html_layout_test.go` holds generated mail wrapped once to the same mail
wrapped at every level. Half of what a letter still costs is parsing its HTML. What
a frame still costs is the layout every screen pays: panels, joins and the
background.

The original design is a screenshot from a headless Chromium, which took 0.3 to
0.8 s to start for every preview. `htmlmail.Renderer` keeps it between previews;
see **HTML mail** for when it stops. The screenshot is encoded for speed, not size.

Kitty shows an image through placeholder cells in a box of at most 297 rows, and
fits the image to the box keeping its proportions. `kitten icat` prints nothing for
a taller image while reporting success, so 19 of those letters used to show an
empty pane. A long mail is therefore several images, and each has to be exactly as
many pixels high as its rows of cells are, or a band of nothing shows between one
and the next. `kitten` sizes the box itself from a cell of whole pixels, so Poste
asks the terminal for the size of a cell (`TIOCGWINSZ`), cuts the screenshot into
tiles of whole rows, at most 290 of them and 10,000 pixels, which Kitty also
refuses without saying so (`Cells.grid`), and writes the placement itself
(`placePicture`). Where `kitten` would choose the same box the two are held equal
to the byte by `TestPictureIsPlacedAsKittenPlacesIt`. Placing a mail's tiles takes
0.3 ms at the median and 6 ms at most, where starting `kitten` and copying the
picture through it took 30 to 170 ms.

### Follow-up rendering measurements

Twenty synthetic images/documents per case, measured before imposing a CPU quota
on verification. Images fit an 80×12-cell box with 10×20-pixel cells; HTML previews
use 90 columns and a 20:9 cell aspect ratio. These are different inputs from the
real-mail sample above.

| Path | Median before | Median after |
| --- | --- | --- |
| Plain PNG, 400×240 pixels | 17.0 ms | 1.4 ms |
| Plain PNG, 1600×1200 pixels | 64.6 ms | 32.5 ms |
| JPEG, 1600×1200 pixels | 69.6 ms | 35.7 ms |
| Warm original HTML, 20 paragraphs | 125.2 ms | 92.0 ms |
| Warm original HTML, 300 paragraphs | 326.7 ms | 290.5 ms |

Static images avoid subprocess startup. A fitting PNG is validated and sent
without re-encoding; larger images are scaled before transmission. Kitty retains
responsibility for animated or color-managed formats that the native decoder
cannot preserve. Fitting follows Kitty's successive rounding, including dimensions
where one pixel changes the occupied number of terminal rows.

Original HTML prepares the next isolated blank page after laying out the current
document, overlapping setup with screenshot encoding instead of competing with
layout. Only the unused page is retained; used contexts are disposed of.

## Mailbox implementation

Mailbox decorators expose `Unwrap() Service`. Resolve optional provider capabilities
with `mailbox.As[T]`, which selects the outermost implementation; direct assertions
on a cached service bypass this lookup. Wrappers implement a capability only when
they intercept it, so persistent paging, unread totals, and conversations retain
their cache behavior without forwarding stubs for every provider feature.
Mutation kinds, flags, folder roles, and reply relationships use named string types.
`MessageFlagValue` and `SetMessageFlag` own their shared local flag projection.

`Service.ListPage`, `ListPageBackground` and `Service.Read` take a context. Ending it
abandons the request. One still waiting for Gmail's serialized IMAP session never
starts. One already in flight gets three seconds to finish: go-imap v1 can only
cancel a command by closing its connection, and reconnecting costs Gmail 1.2 to 2.6
seconds, longer than an ordinary search or read needs. A command still running after
that is cut off and the next request reconnects. A Graph request is cancelled at
once, and the merged view stops every account. An abandoned request is never
answered from the cache.

Callers asking the memory cache for the same message share one provider read. It
runs while any of them still wants the answer and is abandoned when the last one
leaves, so a speculative read that is dropped never takes the message from the
reader waiting for it.

The UI abandons a search, including its speculative pages, as soon as another
listing replaces it; a notification's mailbox scan as soon as the reader moves on;
the read of a message once another message is selected; a conversation message when
the conversation closes; and the speculative reads and search-excerpt reads of a
listing when that listing leaves the screen. A refresh that asks again for the
message already loading joins its read. Plain mailbox pages are always completed
because they refresh the disk cache. Mail actions are never interrupted, since a
change cut off mid-exchange has an unknown outcome; they no longer wait behind a
read nobody wants.

### Provider round trips

Gmail answers an IMAP command about a third of a second after it is sent, whatever
the command: an unauthenticated `NOOP` took 270 ms over a link with a 38 ms round
trip, and five sent together were all answered at 271 ms. How long an action takes
is therefore how many commands it sends one after another, and what it queues
behind.

Unread totals are one `LIST "" "*" RETURN (STATUS (UNSEEN))` where the server offers
LIST-STATUS, instead of a `LIST` and one `STATUS` per mailbox: about 0.4 s against
4 to 10 s for nine mailboxes. A selectable mailbox the reply leaves uncounted is an
error, never a zero; the container Gmail marks `\NonExistent` in that reply is not
a mailbox. The count runs on the session used for speculative pages, not on the one
the reader waits for.

An unfiltered Gmail page no longer asks for every UID in the mailbox; `UID SEARCH
ALL` returned 19,000 to 25,000 numbers per page here. `internal/mailbox/gmail_list.go`
searches a window of UIDs just below the page's cursor, sized to hold four times the
rows it needs at the mailbox's average density and widened when it holds too few,
then fetches the rows. A mailbox with few messages is asked for all of them at once:
an empty Trash here had handed out ten thousand UIDs. It
remembers the UID where the page and ten spare rows ended, so listing the same page
again, on a refresh or in the background worker's next pass, is one `UID FETCH`
from that floor up; new mail and up to ten removed rows still come back with it. A
remembered first page is used for ten minutes, since everything that arrived since
comes back with it. A page that comes back exactly full, with none of the spare rows
it remembered, searches once more for anything older, so it stops offering a next
page when that mail is gone. The mailbox total is the newest row's sequence number;
a page below the first asks for that row (`*`) along with its own, so its total
follows mail that arrives or goes while it is on screen. A mailbox
the listing has itself just selected needs no search at all: sequence numbers count
its messages in UID order, so its newest rows are the last of them and come with one
`FETCH` (go-imap v1 does not lower the count when a message goes, so a mailbox that
has stayed selected is not listed this way). Opening a mailbox therefore takes its
selection and one command; in a mailbox that has stayed selected a first listing
takes two commands (0.8 to 1.0 s measured) and a repeated one takes one (0.4 to
0.6 s). Both took 1.2 to 1.9 s before.

A Gmail search still asks for all matches on its first page, preserving query
grammar and an exact snapshot total. Continuations reuse an immutable sorted UID
snapshot for at most two minutes, bounded to 16 queries and 4 MiB per account.
An explicit first-page refresh always searches again. Local mail/label mutations
invalidate snapshots; missing fetched rows trigger a fresh search to repair
expunges. Remote query-membership changes are reflected by refresh or expiry,
not by pretending the remembered snapshot is a new search.

Read-only comparisons on one authenticated Gmail connection, alternating old and
new paging over three rounds, returned identical rows, totals and cursors on all
21 compared pages:

| Search continuation | Median before | Median after |
| --- | --- | --- |
| Broad query, 25,148 matches | 1.80 s | 0.57 s |
| Unread query, 22,153 matches | 1.35 s | 0.51 s |

First-page searches still perform the same provider work; no first-page speedup
is claimed.

Each Gmail account keeps three sessions, opened on first use: one for listings, mail
actions and drafts, one for message bodies, and one for housekeeping (speculative
pages and unread totals). Opening a message therefore never waits for a listing or
a count, and a listing in another mailbox does not make the next read select its
mailbox again. Signing a session in takes Gmail most of a second, so until the
reader or the housekeeping session is signed in, a request for it starts that
sign-in and runs on whichever is free first, that session or the listing one: the
first message and the first refresh after connecting wait for no second sign-in
while the listing session is idle. Sessions sign in one at a time; `LOGIN` has
taken five seconds and more, mostly when sign-ins overlapped, and connections
opened together were each delayed 0.3 s a third of the time. Closing an account
does not wait for a session that is still signing in.

A sign-in is the greeting and `LOGIN`, about 0.8 s. go-imap v1 added a `CAPABILITY`
command to each end of it. It asks for the capabilities as soon as it has a
greeting that names none, as Gmail's does, only to learn whether it may send
literals without waiting; and it forgets the capabilities Gmail announces with
the sign-in, because they come untagged and not as a response code, so the first
command that depends on one asked again. `internal/mailbox/gmail.go` hands the
client a greeting that names the bare `IMAP4rev1` and signs in with a command
that keeps what the server announces, asking only if it announced nothing. Signing
in and listing the first page went from 2.4 s to 1.5 s, measured on the wire.

A saved Gmail account goes online by signing in and nothing more
(`mailbox.Resumer`). The folders it showed last time stand in until the first page
of mail is in and are listed after it, by the provider itself, not the cache above
it that would answer a failed listing with the same remembered folders. A mailbox
that has gone since gives way to the Inbox; the mailbox picker and an open Move or
Labels menu keep pointing at the mailbox they showed; a listing that failed is
asked for again with the next page; and one that answers while another account is
on screen is still taken.
Launch therefore waits for the sign-in, the Inbox being selected and one
`FETCH`, two commands fewer than listing the folders and searching first. A provider
without the capability lists its folders first, as before. The provider's drafts
are fetched behind that first page too, and behind the folder listing, which says
where the Drafts mailbox is now. On Gmail they travel on the session the page
uses, four commands; against a local server answering at Gmail's pace, the page
came 1.2 s later whenever the drafts reached that session first.

`mailbox.ReadMany` reads several messages of one folder together. Gmail fetches up
to ten bodies, 4 MiB in all, with one command (ten small messages in 0.7 to 1.3 s
measured, against 0.4 s each); a message over 1 MiB travels alone so it cannot hold
up the small ones, and every message gets its own result. Providers and caches
hand each answer on as soon as they have it (`BatchReader.ReadEach`): the disk
cache answers what it holds, and a message opened while its batch is on the way
gets it when that message has arrived, not when the batch's last attachment
has, or is read by itself if the batch was abandoned. A provider without batches
reads three messages side by side, which leaves one of the four concurrent
requests Microsoft Graph allows per mailbox. The reader's lookahead and the
background worker's Inbox download use it; `mailbox.BatchesReads` tells the worker
whether to gather ten or read one at a time. The worker gives an account up after
three exchanges in a row from which nothing arrived, however many messages each
carried.

A Gmail draft operation takes the Drafts mailbox's path from the account's last
folder listing instead of listing the folders again, which cost one more command
for every draft listing and every new draft.

Microsoft Graph answers a request about a quarter of a second after it is sent.
Outlook's folder list asks for the six well-known folders in one JSON batch and
walks the folder tree beside it: 0.6 to 0.7 s measured, against 2.2 to 2.4 s for
the seven requests one after another. Each lookup in the batch carries the
`Prefer: IdType="ImmutableId"` header, which a batch does not pass on, so its ID
matches the walk's. If Graph refuses the batch or any lookup in it fails, each
folder is asked for by itself as before.

## Account persistence

`internal/account/storage.go` owns account filenames, JSON persistence, and file-lock
acquisition. Operation replay separates claiming durable intent, calling the provider,
and committing the result. The provider lock serializes replay; the journal lock is
released during network calls so new local edits can still be saved.
Draft, sync, operation, and reminder states and closed preference choices use named
string types with unchanged JSON values. Theme and model identifiers remain open strings.
A lock another Poste process still holds when the wait for it runs out is reported
as busy ("retry shortly"), not as an expired deadline; a caller that cancelled its
own wait still gets the cancellation.

Every keyring exchange is bounded at 30 seconds. go-keyring waits without limit for
the unlock prompt of a locked Secret Service keyring, and the background worker
starts at login, where nobody answers it; that wait once held the Microsoft
credential lock for fourteen hours. An exchange that outlasts the bound is left
running while its caller gets a sign-in error, so no lock is held for it. Until it
returns, later exchanges fail at once instead of raising a prompt each, and accounts
open again as soon as the keyring is unlocked.

`internal/localfs` owns atomic replacement and Poste's config/cache roots. Callers
retain directory validation, locking, and rollback; explicit flags preserve each
store's durability, permission, and close-error policy. Systemd units still use
the OS user-systemd directory, not Poste's config directory.

A save that fails before its rename leaves the previous file untouched and no
temporary file behind; `localfs` tests fail each step (chmod, write, fsync, close,
rename, directory fsync) in turn. A draft that cannot be saved keeps its last saved
text, a queued message is not transmitted until its `sending` marker is on disk, a
sent message whose receipt could not be saved is reported uncertain and never sent
again, and a mail action reaches the provider only after its journal entry is saved.
A cache that cannot be written never hides provider mail; cache writes abandoned by
a crash are removed after an hour.

## Runtime services

CLI command precedence lives in `main.go`'s `run`; TUI cleanup finishes before the
process exits. Notification checking separates arrival history from batch delivery,
and dictation separates recording acknowledgement, transcription, and cancellation.
Updater preparation, installation, and rollback remain distinct stages.

Every `poste` command, `--version` included, starts by asking its terminal for the
background colour: Bubble Tea v1 does so in a package initializer, before `main`
runs, and with the question sends a cursor position request that every terminal
answers, which ends the wait at once (first frame after 0.04 s measured). A
pseudo-terminal that nothing answers on, as under a script that drives Poste, makes
the command wait out termenv's five seconds. Setting `TERM=tmux-256color` there
skips the question. Poste does not shorten the wait: an answer that arrives after
it is typed into whatever text field has the focus, the sign-in form's address
included, which a slow link would then see.

## Verification

```sh
make hooks             # once per clone: every commit runs the checks below
make test              # gofmt, go test -race ./..., go vet ./...
make check-live-drafts # read-only draft checks against your real accounts
go build -trimpath -o poste .
# Optional terminal replay (requires uv; downloads pyte into uv's cache):
POSTE_TERMINAL_TEST=1 go test ./internal/ui -run TestFrameRepaintWithIndicText
```

`make check-live-drafts` verifies, for every registered account, that each visible Drafts row is a provider draft Enter can open, that listing drafts stays fast, and that no draft upload or discard cleanup is stuck. It only reads mail. Provider fakes cannot catch provider behavior changes, such as Gmail's web client leaving drafts without the IMAP `\Draft` flag. The pre-commit hook therefore runs this check whenever draft or provider code is staged and local accounts exist.

Tests cover MIME alternatives and embedded images, terminal escape sanitization, recipient/header validation, local TLS IMAP reads/search/flags/UID validity, SMTP delivery acknowledgement, stale UI response handling, trash/send confirmation, draft isolation, attachment path containment, split layouts, and Kitty rendering. The Kitty test skips when `kitten` is unavailable. Only the opt-in, read-only `make check-live-drafts` contacts a provider; no test sends external email. Live account authentication requires your own app password.

The demo postcard is generated once and its PNG bytes cloned for each mailbox,
so tests retain independent attachments without repeatedly rendering the same
fixture. The UI race-test package took 127.06 seconds in the initial CPU-profiled
run and 36–39 seconds after this change, even with the latter runs restricted to
75% of one CPU. These are different resource conditions, not a controlled
speedup ratio. Complete `make test` runs took 53–64 seconds with other packages using
Go's test cache; formatting, race detection, and vet remain enabled.

Version 0.7.0 adds multiple accounts, settings, reversible mail actions, bulk selection and labels, delayed send with persistent review, autosaved drafts, CC/BCC and outgoing attachments, reply-all/forward, cached recipient suggestions, saved searches, and background refresh. The header provides one account switcher; the footer keeps navigation and status separate. Help uses section headings once with aligned shortcuts and a searchable action list. Regression tests cover account generation boundaries, account removal, pending-send routing/cancellation, restart review, partial batch undo, live composer autosave, MIME attachment roundtrips, and Gmail message-ID lookup across changed folder UIDs using a local TLS server.

## Inbox-tested refinements (0.1.1)

Version 0.7.1 updates the send countdown every second even when the terminal is idle. Cancellation and the original send deadline remain enforced.

Version 0.8.3 removes persistent checkboxes from the message list. `V` still selects ranges of emails, selected rows remain highlighted, and the action controls stay visible above and below the list.

Version 0.8.4 applies read/unread and star/unstar changes to the visible list and reader immediately while Gmail saves them in the background. Failed changes restore their previous state, including individual failures inside a batch.

Version 0.8.5 opens cached email bodies immediately and reuses one authenticated IMAP session per account for live reads, paging, conversations, labels, mutations, and undo. It also avoids reselecting an unchanged mailbox and reduces the short navigation debounce for uncached mail.

Version 0.8.7 makes archive, trash, and move optimistic: messages leave the visible list before Gmail replies and return only if the server rejects the change. Mail flag, move, and label mutations no longer freeze navigation while syncing. The move picker hides Gmail views such as Starred because they are flags or virtual mailboxes, not destinations.

Version 0.8.8 adds find-in-message search to the focused reader with live themed highlights and `n`/`N` navigation, including fullscreen and conversations. Settings now use typed, validated numeric fields and visibly bracket cycle choices with Left/Right controls.

Version 0.8.9 fetches the visible 20-message page first, then progressively warms the next two pages with one speculative request at a time. Fast page turns join an in-flight prefetch, and transient failures retry automatically with exponential backoff capped at eight seconds. Stale retries stop before reaching Gmail when the account, mailbox, search, cursor, or request generation changes.

Version 0.8.10 gives cached-page refreshes and speculative page warming their own reusable read-only IMAP session. Opening an uncached message no longer queues behind Gmail page searches or metadata fetches; cached messages still open directly from the account-scoped local store.

Version 0.9.0 adds an optional systemd user service that keeps the newest three Inbox pages and recent bodies cached for every saved account while Poste is closed. Gmail IMAP `IDLE` triggers updates immediately, a periodic refresh covers missed events, session and network failures reconnect automatically, and the settings screen provides install/remove controls.

Version 0.9.1 refreshes the visible mailbox automatically whenever its terminal window regains focus. The existing message list remains usable while the refresh runs, and the initial focus event does not duplicate startup loading.

Version 0.9.2 keeps refresh activity quiet in the footer as a small `↻ Checking` marker beside the page number. Press **R** in the mailbox or reader to force a refresh; the shortcut remains visible in the primary footer actions.

Version 0.9.3 makes account switching explicit: Ctrl+A opens on the active account, shows its full address at the top, and marks its row with `● CURRENT`.

Version 0.9.4 simplifies that identity marker to `●`: the active address remains at the top and its row stays selected without repeating a text label.

Version 0.9.5 removes the redundant `choose` and `edit` text from settings values. Numeric values edit directly inside their existing row with Enter to save and Esc to cancel; cycling options keep their `‹ value ›` affordance.

Version 0.9.6 aligns settings into one consistent value column and removes cycling chevrons. Left/Right and Enter still change enumerated values.

Version 0.9.7 keeps read, unread, and star changes immediate while a mailbox refresh is running. Pending local flags override older refresh responses, and a flag confirmed before an older response arrives starts a new refresh generation so stale server state cannot redraw the previous marker.

Version 0.10.0 promotes the executable command palette to Ctrl+K. It opens with search focused, ranks commands for the message list, reader, attachments, or composer, favors action-name matches, exposes only safe actions while composing, and remains visible in the compact footer without hiding manual refresh.

Version 0.10.2 keeps surrounding subject text enlarged while rendering emoji graphemes at their safe native size. Reader timestamps are right-aligned, the recipient label is lowercase, and HTML link references now open directly with their matching `Alt+1…9,0,a…z` chord. Reply All moves to `Alt+Shift+R` so link `[r]` remains reachable.

Version 0.10.3 aligns native-size emoji to the upper row of Kitty's two-row subject band, matching the visual top edge of the surrounding enlarged text without changing title wrapping or selection geometry.

Version 0.11.4 fixes IMAP connections dropping after roughly 30 seconds. Long-lived IDLE watches use a separate timeout window; completed commands clear their socket deadlines; stopped readers reconnect before the next command. Ordinary commands and IDLE cancellation remain bounded.

Version 0.11.0 adds privacy-gated remote images to the styled reader. Inline images load once with `i`; `Shift+I` manages exact-sender trust; Reading settings provide Ask, Trusted senders, and Never. Images use isolated HTTPS fetching, private-network and tracker blocking, account/message caching, framework-based normalization, and Kitty placeholders at their original position. Linked images retain their numbered browser shortcut.

Version 0.7.2 pins the actual account address at the bottom-left and removes the global account bar and prominent mailbox total. Paging stays in the footer.

Version 0.7.5 makes the search row above the list the active input for both `/` and mouse clicks. Queries and the blinking cursor stay in that field; the footer only shows search shortcuts. Enter applies the query and Esc cancels edits.

Version 0.7.6 retains completed inbox fetches and message reads with their inactive account, so switching away during loading no longer discards useful results. Switching restores that account's cached page and available message body before refreshing. Disk caches remain isolated by account, and background results never mark hidden messages read. The bottom-left address changes with the selected account immediately.

Version 0.7.4 adds a clickable search row and a quiet divider above the message list. Reader subjects use 1.5× text in supported Kitty windows, wrapping to at most two enlarged lines. Narrow panes and other terminals retain the bold, normal-size heading. Title selection, body hit targets, and redraws account for the larger text. Scaling uses Kitty's [text sizing protocol](https://sw.kovidgoyal.net/kitty/text-sizing-protocol/) and shares the existing `POSTE_NO_TEXT_SIZING=1` opt-out.

Live checks confirmed Gmail search operators, in-memory revisits, and cleaner spacing. Synthetic tests cover cache eviction/concurrency, refresh selection, mailbox isolation, local timezone conversion, mouse previews, subject layout, and preservation of scroll position when images finish loading.

Gmail search uses the documented [X-GM-RAW extension](https://developers.google.com/workspace/gmail/imap/imap-extensions#extension_of_the_search_command_x-gm-raw). It stays scoped to the selected mailbox; choose All mail with `b` to search across the archive and Inbox.

Applied search terms are highlighted in the results list and in the opened message. Free text and quoted phrases mark senders, subjects and bodies; `from:` marks senders, `subject:` subjects and `body:` bodies. Negated terms, `OR`/`AND`, and filters such as `is:`, `has:`, `label:` or dates are not marked. While find-in-message (`/` in the reader) is active, its matches replace the search highlights in the body. The enlarged subject heading is not marked.

When a search contains text terms, each result gets a third line showing where the term appears, because Gmail also matches parts Poste doesn't display: image descriptions (`image: Dylan headshot`), link targets (`link:`), `title` attributes (`title:`) and attachment names (`attachment:`). Poste reads each result through the normal cache (downloading uncached bodies one at a time without marking them read) and shows "finding the match…" until then. An email that can't be downloaded shows "not downloaded", and one whose match isn't anywhere Poste can see shows "matched in a part Poste doesn't show".

Version 0.1.2 also fills the entire terminal canvas, including blank pane space and borders, so transparent terminal backgrounds do not show through between styled text fragments or after resizing.

Version 0.2.0 adds persistent cached startup, a background refresh bar, and 20-message cursor pagination. Tests cover offline startup, stale refresh isolation, cached page navigation, private cache files, account and UID validity isolation, and disjoint page boundaries.

Version 0.2.1 preloads three pages at a time while keeping 20 messages per page.

Version 0.2.2 gives email rows more vertical space, with subtle separators and a padded selection highlight.

Version 0.2.3 reduces that padding and removes the separators for a more compact list.

Version 0.2.4 restores the original compact email rows and selection highlight from 0.2.1.

Version 0.2.5 adds reading-pane dividers between the subject, sender details, body, and attachments, with bold sender and attachment headings.

Version 0.3.0 adds full Gmail conversations, progressive reply loading, cached thread headers, and structured quoted history.

Version 0.3.1 numbers messages and shows explicit reply targets from In-Reply-To / References headers. The opened message's reply target stays visible above the body. Click that link or press **P** to open its parent. Missing or ambiguous links are labeled instead of guessed from chronology.

Version 0.3.2 recognizes a fully loaded conversation's starting message even when its headers point to itself, and adds clickable **Replied by** links to messages that directly answer the opened email.

Version 0.5.1 fixes escaped color codes in nested HTML link labels, anchors redraws to their screen rows, and fills the background even when Kitty and the layout engine count Hindi characters differently.

Version 0.5.2 adds mouse selection with automatic clipboard copying, click-to-open HTML and plain-text links, and **y** to copy the opened message. Dragging across a link selects text without opening it. Clipboard integration uses the desktop clipboard tools (`wl-copy` on Wayland, `xclip`/`xsel` on X11).

Version 0.6.0 adds saved themes with semantic colors, a structured status/shortcut bar, and extra-room Devanagari shaping in Kitty.

Address privacy adds a saved streaming toggle under Appearance, masks addresses before wrapping or clipping, and preserves that protection across account switches and pending preview responses.

Mailbox actions acknowledge their durable local save before waiting for provider
confirmation. Replay and undo use a separate provider lock; journal locks cover only
short disk transactions, retaining fsync/write-ahead crash safety without making
new local read/unread actions wait on the network.

Copy OTP (**Shift+Y**, the **Copy OTP** command and the footer hint), the local GLiNER extractor and `poste --prepare-otp` are removed. Poste no longer starts a model worker. A runtime prepared by an earlier version stays in `~/.cache/poste/otp` (or `$XDG_CACHE_HOME/poste/otp`) and can be deleted.

Leaving search results takes two presses of **Esc**: the first shows "Press Esc again to clear the search", and the second restores the unfiltered mailbox. Any other key in between cancels the pending clear, so a stray Esc no longer discards results.

Enter now runs a highlighted recent search directly instead of requiring Tab first. Typing the start of a previous query and pressing Enter runs that query; operator suggestions still complete only with Tab or a click.

Search results now highlight the searched text in message rows and in the opened email, and the highlights disappear when the search is cleared.

Search results explain themselves: a line under each result shows where the term matched, including hidden image descriptions, link targets and attachment names that Gmail searches but Poste doesn't display.

Search excerpt loading now advances through account-scoped read completions instead of a wrapped command sequence. This fixes multi-result searches stuck at "finding the match…". Failed reads advance to the next result; clearing a search stops further reads, and switching accounts pauses the remaining work until you return.

The opened message now repeats its search-match explanation directly below the header, including hidden image descriptions, link targets, HTML titles and attachment names. The matched words use the same brass highlight as the results list. The note follows the opened message and disappears when the search is cleared; find-in-message temporarily uses that same spacer. It does not alter copied mail text, scrolling or link hit positions.

Search-result navigation now uses **n/N** for next/previous visible text matches in the opened email, with wraparound and a match counter. **Ctrl+N/Ctrl+P** replace **n/p** for mailbox paging; **Ctrl+K** remains the command-palette shortcut. Search filters and quoted phrases are interpreted using the same terms as highlighting, and hidden-only hits retain their explanation note instead of changing pages.
