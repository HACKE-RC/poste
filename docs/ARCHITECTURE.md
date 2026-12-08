# Architecture

poste is one Go binary. `main.go` parses flags and runs the first command asked for. With none, it starts the terminal UI. Everything else lives under `internal/`, apart from `cmd/poste-web`, which builds the browser demo.

This page is for people changing the code. It records how the parts fit together and why some of them are built the way they are, with the measurements that decided it.

## Table of contents

- [Packages](#packages)
- [The UI](#the-ui)
- [The mailbox layer](#the-mailbox-layer)
- [Talking to providers](#talking-to-providers)
- [Persistence](#persistence)
- [The background worker](#the-background-worker)
- [Rendering](#rendering)
- [Measurements](#measurements)

## Packages

| Package | What it owns |
| --- | --- |
| `internal/ui` | The Bubble Tea program: panes, popups, composer, reader, settings |
| `internal/mailbox` | Providers (Gmail over IMAP, other IMAP servers, Microsoft Graph), caches, search, MIME, sending |
| `internal/account` | Account registry, credentials and OAuth, preferences, drafts, the operation journal, reminders |
| `internal/background` | The sync worker, its systemd unit and the startup broker |
| `internal/notify` | Desktop notifications and arrival tracking |
| `internal/htmlmail` | Sanitizing email HTML and rendering it in headless Chromium |
| `internal/terminaltext` | Devanagari shaping groups and Kitty text sizing |
| `internal/dictation` | Voxtype daemon control |
| `internal/keyhold` | Physical Space key state on Linux |
| `internal/localfs` | Config and cache directories, atomic file replacement |
| `internal/update` | Installing a build from a local checkout |
| `internal/buildinfo` | Release version and embedded build provenance |
| `cmd/poste-web` | The demo compiled to WebAssembly |

```
                    ┌─ internal/mailbox ── Gmail IMAP · IMAP/SMTP servers · Microsoft Graph
terminal ── ui ─────┼─ internal/account ── config directory, system keyring
                    ├─ internal/htmlmail ─ headless Chromium
                    └─ internal/notify ─── desktop notifications

poste --background-sync ── internal/background ── the same mailbox and account packages
```

Command precedence lives in `run` in `main.go`. The TUI finishes its cleanup before the process exits: it clears terminal images, flushes shaped text, closes dictation and stops the HTML browser.

## The UI

`internal/ui/model.go` dispatches messages. Each feature file owns its own state transitions.

**One definition per action.** `commands.go` lists every action of the mail screen once. A command with a `bind` is also a keyboard shortcut, so the key and the `Ctrl+K` palette entry cannot drift apart. The keyboard guide (`?`) is the same list plus the keys that are not commands.

**One definition per setting.** `settings.go` holds one catalog of rows. The settings popup and the palette both read it, so a new setting is searchable in `Ctrl+K` without a second registration. Row factories borrow the current model instead of copying it for every row.

**Popups.** A feature describes its popup as a `menuSpec` in `overlay.go`: title, items, hints, and what choosing a row does. Popup behavior stays in the feature's file.

**The footer.** It builds its badge, status and hint groups first, then fits them to the terminal width. `footerState` records which context wins when several overlap. `footerView` renders and makes no feature decisions.

**Accounts stay isolated.** `App` wraps `Model` and stamps every asynchronous response with the generation of the account view that asked for it. Work addressed by email (a due send, a delivery result, draft sync) goes to that account's view even when another account is on screen. A hidden account accepts only its own in-flight work, such as page loads, folder listings, journal results and one pending read. Reader previews and mark-read stay paused until the account is visible again.

**Optimistic actions.** Read, star, archive, trash and move change the screen first. They share one pending-state settlement. Saving an action to the journal and the provider confirming it are separate events, and the UI treats them separately.

**Pages.** Page loads separate showing cached rows from scheduling requests. The combined inbox separates building its account sources from restoring a view and seeding it with cached inboxes.

**The reader.** Rendering shares cell-highlight assembly and full image resets. Mailbox search and find-in-message keep their own grammars, and partial resets and remote-image eligibility keep their own rules.

**The composer.** Drafts are bound to an account through `draft_store.go`. Demo drafts stay in memory and mirror the demo mailbox. Dictation shares its stop and cancel transitions. Vim's linewise operators keep their line-start undo snapshots.

## The mailbox layer

A provider implements `mailbox.Service`: folders, listing, reading, flags, moves and sending. The TUI stacks two wrappers over it:

```go
mailbox.NewCache(mailbox.WithStore(provider, store))
```

`Persistent` answers from the disk store and refills it. `Cached` holds a smaller in-memory cache and joins concurrent reads.

The type that speaks IMAP is named `mailbox.Gmail`, because Gmail came first. It serves every IMAP account: Gmail, iCloud, Fastmail, Yahoo, Proton Mail Bridge and custom servers. What only Gmail has (labels, `X-GM-RAW` search, conversation IDs) switches on when the server announces `X-GM-EXT-1`. Where this page says Gmail about sessions, listings and commands, the code path is the same for the others, and the timings are Gmail's.

### Optional capabilities

Everything beyond `Service` is an optional interface: conversations, labels, unread totals, batched reads, search previews, resuming from remembered folders. Ask for one with `mailbox.As[T]`:

```go
if pager, ok := mailbox.As[mailbox.BackgroundPager](service); ok { ... }
```

`As` walks the wrappers through `Unwrap() Service` and returns the outermost layer that provides `T`. A wrapper declares a capability only when it intercepts the call. That keeps the cache behavior of persistent paging, unread totals and conversations without forwarding stubs for every provider feature. A direct type assertion on a wrapped service skips this lookup and finds nothing, so don't write one.

Mutation kinds, flags, folder roles and reply relationships are named string types. `MessageFlagValue` and `SetMessageFlag` own the local projection of a flag onto a message.

### Abandoning requests

`Service.ListPage`, `ListPageBackground` and `Service.Read` take a context. Ending it abandons the request:

- A request still waiting for Gmail's serialized IMAP session never starts.
- A command already in flight gets three seconds to finish. go-imap v1 can only cancel a command by closing its connection, and reconnecting costs Gmail 1.2 to 2.6 seconds, longer than an ordinary search or read needs. A command still running after that is cut off, and the next request reconnects.
- A Microsoft Graph request is cancelled at once.
- The combined inbox stops every account.
- An abandoned request is never answered from the cache.

Callers asking the memory cache for the same message share one provider read. It runs while any of them still wants the answer and stops when the last one leaves. A speculative read that is dropped never takes the message away from a reader waiting for it.

The UI abandons:

- a search and its speculative pages, as soon as another listing replaces it
- a notification's mailbox scan, as soon as the reader moves on
- the read of a message, once another message is selected
- a conversation message, when the conversation closes
- the speculative reads and search-excerpt reads of a listing, when that listing leaves the screen

A refresh that asks again for the message already loading joins its read. Plain mailbox pages always complete because they refresh the disk cache. Mail actions are never interrupted: a change cut off mid-exchange has an unknown outcome. They no longer wait behind a read nobody wants.

## Talking to providers

### Count the commands

Gmail answers an IMAP command about a third of a second after it is sent, whatever the command. An unauthenticated `NOOP` took 270 ms over a link with a 38 ms round trip, and five sent together were all answered at 271 ms. How long an action takes is therefore how many commands it sends one after another, and what it queues behind. Most of the work below removes commands.

### Unread totals

Where the server offers LIST-STATUS, unread totals are one `LIST "" "*" RETURN (STATUS (UNSEEN))` instead of a `LIST` and one `STATUS` per mailbox: about 0.4 s against 4 to 10 s for nine mailboxes. A selectable mailbox the reply leaves uncounted is an error, never a zero. The container Gmail marks `\NonExistent` in that reply is not a mailbox. The count runs on the session used for speculative pages, not on the one the reader waits for.

### Listing a page

An unfiltered Gmail page no longer asks for every UID in the mailbox. On large mailboxes `UID SEARCH ALL` returned 19,000 to 25,000 numbers per page. `internal/mailbox/gmail_list.go` does this instead:

- It searches a window of UIDs just below the page's cursor. The window is sized to hold four times the rows it needs at the mailbox's average density, and widened when it holds too few. A mailbox with few messages is asked for all of them at once, since even an empty Trash can have handed out ten thousand UIDs.
- It remembers the UID where the page and ten spare rows ended. Listing the same page again, on a refresh or in the background worker's next pass, is one `UID FETCH` from that floor up. New mail and up to ten removed rows still come back with it.
- A remembered first page is used for ten minutes, since everything that arrived since comes back with it.
- A page that comes back exactly full, with none of the spare rows it remembered, searches once more for anything older. It stops offering a next page when that mail is gone.
- The mailbox total is the newest row's sequence number. A page below the first asks for that row (`*`) along with its own, so its total follows mail that arrives or goes while it is on screen.
- A mailbox the listing has itself just selected needs no search at all. Sequence numbers count its messages in UID order, so its newest rows are the last of them and come with one `FETCH`. go-imap v1 does not lower the count when a message goes, so a mailbox that has stayed selected is not listed this way.

Opening a mailbox therefore takes its selection and one command. In a mailbox that has stayed selected, a first listing takes two commands (0.8 to 1.0 s measured) and a repeated one takes one (0.4 to 0.6 s). Both took 1.2 to 1.9 s before.

### Search continuations

A Gmail search still asks for all matches on its first page, which keeps Gmail's query grammar and an exact snapshot total. Later pages reuse an immutable sorted UID snapshot for at most two minutes, bounded to 16 queries and 4 MiB per account. An explicit first-page refresh always searches again. Local mail and label changes invalidate snapshots, and missing fetched rows trigger a fresh search to repair expunges. A change in what matches the query on the server shows up on refresh or expiry. poste does not pretend a remembered snapshot is a new search.

### Three sessions per Gmail account

Each Gmail account keeps three IMAP sessions, opened on first use:

1. listings, mail actions and drafts
2. message bodies
3. housekeeping: speculative pages and unread totals

Opening a message never waits for a listing or a count, and a listing in another mailbox does not make the next read select its mailbox again. Each session runs one command at a time with bounded timeouts, and a session is replaced after a command failure. Closing an account is final. A request made afterwards fails instead of signing in again.

Signing a session in takes Gmail most of a second. Until the reader or housekeeping session is signed in, a request for it starts that sign-in and runs on whichever is free first, that session or the listing one. The first message and the first refresh after connecting wait for no second sign-in while the listing session is idle. Sessions sign in one at a time. `LOGIN` has taken five seconds and more, mostly when sign-ins overlapped, and connections opened together were each delayed 0.3 s a third of the time. Closing an account does not wait for a session that is still signing in.

### Signing in

A sign-in is the greeting and `LOGIN`, about 0.8 s. go-imap v1 added a `CAPABILITY` command to each end of it. It asks for capabilities as soon as it has a greeting that names none, as Gmail's does, only to learn whether it may send literals without waiting. And it forgets the capabilities Gmail announces with the sign-in, because they come untagged and not as a response code, so the first command that depends on one asked again.

`internal/mailbox/gmail.go` hands the client a greeting that names the bare `IMAP4rev1` and signs in with a command that keeps what the server announces, asking only if it announced nothing. Signing in and listing the first page went from 2.4 s to 1.5 s, measured on the wire.

### Going online from remembered folders

A saved Gmail account goes online by signing in and nothing more (`mailbox.Resumer`). The folders it showed last time stand in until the first page of mail is in. They are listed after it by the provider itself, not by the cache above it, which would answer a failed listing with the same remembered folders.

- A mailbox that has gone since gives way to the Inbox.
- The mailbox picker and an open Move or Labels menu keep pointing at the mailbox they showed.
- A listing that failed is asked for again with the next page.
- A listing that answers while another account is on screen is still taken.

Launch therefore waits for the sign-in, the Inbox being selected and one `FETCH`, two commands fewer than listing the folders and searching first. A provider without the capability lists its folders first, as before.

The provider's drafts are fetched behind that first page too, and behind the folder listing, which says where the Drafts mailbox is now. On Gmail they travel on the session the page uses, four commands. Against a local server answering at Gmail's pace, the page came 1.2 s later whenever the drafts reached that session first.

### Reading several messages at once

`mailbox.ReadMany` reads several messages of one folder together.

- Gmail fetches up to ten bodies, 4 MiB in all, with one command: ten small messages in 0.7 to 1.3 s measured, against 0.4 s each. A message over 1 MiB travels alone so it cannot hold up the small ones. Every message gets its own result.
- Providers and caches hand each answer on as soon as they have it (`BatchReader.ReadEach`). The disk cache answers what it holds. A message opened while its batch is on the way gets it when that message has arrived, not when the batch's last attachment has. If the batch was abandoned, it is read by itself.
- A provider without batches reads three messages side by side. That leaves one of the four concurrent requests Microsoft Graph allows per mailbox.

The reader's lookahead and the background worker's Inbox download use it. `mailbox.BatchesReads` tells the worker whether to gather ten or read one at a time. The worker gives an account up after three exchanges in a row from which nothing arrived, however many messages each carried.

Opening a message schedules three nearby bodies through the account cache, in the direction of navigation, continuing across page boundaries that are already cached. Reversing direction abandons the obsolete reads without taking a shared body from a foreground reader. Prefetching never marks mail read, changes the reader or shows speculative errors.

### Drafts

A Gmail draft operation takes the Drafts mailbox's path from the account's last folder listing instead of listing the folders again. That saved one command for every draft listing and every new draft.

### Microsoft Graph

Graph answers a request about a quarter of a second after it is sent. Outlook's folder list asks for the six well-known folders in one JSON batch and walks the folder tree beside it: 0.6 to 0.7 s measured, against 2.2 to 2.4 s for the seven requests one after another. Each lookup in the batch carries the `Prefer: IdType="ImmutableId"` header, which a batch does not pass on, so its ID matches the walk's. If Graph refuses the batch or any lookup in it fails, each folder is asked for by itself as before.

## Persistence

`internal/account/storage.go` owns account file names, JSON persistence and file locks. `internal/localfs` owns atomic replacement and the config and cache roots. Callers keep directory validation, locking and rollback. Explicit flags (`SyncData`, `SyncDirectory`, `PrivateMode`, `JoinCloseErrors`) preserve each store's durability, permission and close-error policy. Systemd units go in the user systemd directory, not poste's config directory.

Draft, sync, operation and reminder states and closed preference choices are named string types with unchanged JSON values. Theme and model identifiers stay open strings.

### The operation journal

Every mail action is saved to a private journal before the provider hears of it. Replay separates three steps: claiming the durable intent, calling the provider, and committing the result.

Two locks keep this responsive. The provider lock serializes replay and undo. The journal lock covers only short disk transactions and is released during network calls, so a new local action can still be saved while the provider is slow.

A lock another poste process still holds when the wait for it runs out is reported as busy ("retry shortly"), not as an expired deadline. A caller that cancelled its own wait still gets the cancellation.

### The keyring is bounded

Every keyring exchange is limited to 30 seconds. go-keyring waits without limit for the unlock prompt of a locked Secret Service keyring, and the background worker starts at login, where nobody answers it. That wait once held the Microsoft credential lock for fourteen hours.

An exchange that outlasts the bound is left running while its caller gets a sign-in error, so no lock is held for it. Until it returns, later exchanges fail at once instead of raising a prompt each. Accounts open again as soon as the keyring is unlocked.

### What a failed write leaves behind

A save that fails before its rename leaves the previous file untouched and no temporary file behind. The `localfs` tests fail each step in turn: chmod, write, fsync, close, rename, directory fsync.

- A draft that cannot be saved keeps its last saved text.
- A queued message is not transmitted until its `sending` marker is on disk.
- A sent message whose receipt could not be saved is reported uncertain and never sent again.
- A mail action reaches the provider only after its journal entry is saved.
- A cache that cannot be written never hides provider mail. Cache writes abandoned by a crash are removed after an hour.

### The disk cache budget

The cache is measured against its budget every 32 writes or 8 MiB written, whichever comes first, so it can pass the budget by that much in between. Only the stores opened by the TUI and the background worker, which are told the budget, remove anything. A store opened only to write unread totals or a queued action's marker does not trim. It used to cut a cache allowed more than the default back to the default.

## The background worker

`poste --background-sync` runs the same mailbox and account packages without a terminal. [BACKGROUND_SYNC.md](BACKGROUND_SYNC.md) describes what it does for a user. Two design points matter here.

**The startup broker.** On Linux a running worker can hand the TUI its first live Inbox page over a private Unix socket, so fresh mail shows before the TUI has signed in by itself. The worker performs a new provider listing for the request. Cached fallback pages are not accepted as fresh. Later operations use the TUI's own connection. The socket lives under `/run/user/<uid>/poste-startup`, not `/tmp`, because the worker's systemd `PrivateTmp` sandbox would hide it from the TUI.

**Notification checking** separates arrival history from batch delivery, so the TUI and the worker can both see new mail and alert once.

Updater preparation, installation and rollback are distinct stages in `internal/update`. Dictation separates recording acknowledgement, transcription and cancellation.

## Rendering

### The styled reader

A newsletter's links are tracking URLs of up to 2 KB, and every pass over the reader's text parsed each one again: one pass to wrap the text, and six or more to measure, trim and paint each visible row of every frame. The text now names each destination by a short reference (`linkDestinations` in `html_text.go`), and `View` puts the destinations back as the frame leaves for the terminal. A reference carries its document's number, so text left over from another message resolves to no link. A mail cannot write one either: only `http`, `https` and `mailto` links are links.

Mail nests tables ten and twenty deep, and each level wrapped again what the level below had just wrapped. Each step of the renderer now also says whether its lines are known to fit, and `wrap` leaves alone what does. Nothing is said to fit one cell, where a character two cells wide never does. Addresses hidden for privacy are still masked at every level, because what one pass leaves of two addresses run together reads as an address to the next. The many short runs of a mail are painted with a style's two escape sequences (`paint`) instead of a Lip Gloss render each.

None of this changes what is drawn. The 7,584 renderings of the sample letters (four widths, quotes folded or not, addresses hidden or not) are byte for byte what they were, and `html_layout_test.go` holds generated mail wrapped once to the same mail wrapped at every level. Half of what a letter still costs is parsing its HTML. What a frame still costs is the layout every screen pays: panels, joins and the background.

### The original design

The original design is a screenshot from headless Chromium, which took 0.3 to 0.8 s to start for every preview. `htmlmail.Renderer` keeps the browser between previews and stops it after two minutes idle. The screenshot is encoded for speed, not size.

The renderer prepares the next isolated blank page after laying out the current document. Setup then overlaps with screenshot encoding instead of competing with layout. Only the unused page is kept. A page that has held mail is disposed of with its browser context.

### Placing pictures in Kitty

Kitty shows an image through placeholder cells in a box of at most 297 rows, and fits the image to the box keeping its proportions. `kitten icat` prints nothing for a taller image while reporting success, so 19 of the sample letters used to show an empty pane.

A long mail is therefore several images, and each has to be exactly as many pixels high as its rows of cells are, or a band of nothing shows between one and the next. `kitten` sizes the box itself from a cell of whole pixels. So poste:

1. asks the terminal for the size of a cell (`TIOCGWINSZ`)
2. cuts the screenshot into tiles of whole rows, at most 290 rows and 10,000 pixels, which Kitty also refuses without saying so (`Cells.grid`)
3. writes the placement itself (`placeSnapshot` for the original design, `placePictureSized` for attached images)

Where `kitten` would choose the same box, the two are held equal to the byte by `TestPictureIsPlacedAsKittenPlacesIt`. Placing a mail's tiles takes 0.3 ms at the median and 6 ms at most, where starting `kitten` and copying the picture through it took 30 to 170 ms.

### Attached images

Static images avoid starting a subprocess. A PNG that fits is validated and sent without re-encoding. Larger images are scaled before transmission. Kitty keeps responsibility for animated or color-managed formats the native decoder cannot preserve. Fitting follows Kitty's successive rounding, including dimensions where one pixel changes the number of terminal rows occupied.

## Measurements

These are observed timings on the author's machine and accounts, not guarantees. Each table says what was measured.

### Styled reader and original design

476 cached HTML letters (median 23 KB, largest 156 KB), in a reader 100 cells wide with 24-bit color, before and after the changes in [Rendering](#rendering):

| | median | 90% | 99% |
| --- | --- | --- | --- |
| Styled reader, one letter: before | 1.6 ms | 7.1 ms | 18.0 ms |
| Styled reader, one letter: after | 0.5 ms | 1.5 ms | 2.5 ms |
| One frame with the letter open: before | 3.8 ms | 7.3 ms | 13.0 ms |
| One frame with the letter open: after | 2.9 ms | 3.8 ms | 5.3 ms |
| Original design, after the first: before | 0.7 to 1.3 s | | |
| Original design, after the first: after | 0.12 s | 0.16 s | 0.29 s |

With a warm browser and the spare blank page, proportional memory measured 359 MB. That is a trade of memory for latency, not a fixed bound. A terminal smoke check confirmed that all browser children exited when poste quit.

### Images and warm HTML previews

Twenty synthetic images or documents per case. Images fit an 80×12-cell box with 10×20-pixel cells. HTML previews use 90 columns and a 20:9 cell aspect ratio. These are different inputs from the real-mail sample above.

| Path | Median before | Median after |
| --- | --- | --- |
| Plain PNG, 400×240 pixels | 17.0 ms | 1.4 ms |
| Plain PNG, 1600×1200 pixels | 64.6 ms | 32.5 ms |
| JPEG, 1600×1200 pixels | 69.6 ms | 35.7 ms |
| Warm original HTML, 20 paragraphs | 125.2 ms | 92.0 ms |
| Warm original HTML, 300 paragraphs | 326.7 ms | 290.5 ms |

### Gmail search continuations

Read-only comparisons on one authenticated Gmail connection, alternating old and new paging over three rounds. All 21 compared pages returned identical rows, totals and cursors.

| Search continuation | Median before | Median after |
| --- | --- | --- |
| Broad query, 25,148 matches | 1.80 s | 0.57 s |
| Unread query, 22,153 matches | 1.35 s | 0.51 s |

First-page searches still perform the same provider work. No first-page speedup is claimed.

### Local search index

A synthetic lookup under a quota of 75% of one CPU, over 512 cached messages. This is not provider latency.

| Index state | Query time | Cached-message content reads |
| --- | ---: | ---: |
| Cold | 41.8 ms | 512 |
| Warm | 3.11 ms | 0 |

The index is capped at 16 MiB, 16,384 rows and 4,096 files, with up to 64 KiB of text per body. Unchanged warm queries do not reread cached message contents. Cache writes, evictions and mailbox-validity changes invalidate the affected entries.

### Launch with the startup broker

A launch on the active account reached fresh mail in 0.53 s with the broker, against 2.34 s before it. Cached first paint was 0.10 s against 0.05 s. The newer run was capped at 75% of one CPU. Separate read-only broker requests returned live provider pages for all three saved accounts in 273 to 522 ms.

### Lookahead

With 100 ms modeled provider reads and completed lookahead, three upward openings went from 301 ms (three foreground reads) to 15 µs (none). This is a synthetic cache-hit measurement.

### The test suite

The demo postcard is generated once and its PNG bytes cloned for each mailbox, so tests keep independent attachments without rendering the same fixture again. The UI race-test package took 127 s in the first CPU-profiled run and 36 to 39 s after, with the later runs restricted to 75% of one CPU. Those are different resource conditions, not a controlled ratio. A complete `make test` took 53 to 64 s with other packages served from Go's test cache.
