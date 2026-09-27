# Poste interface system

## Direction

Poste is a calm, keyboard-first reading room for Gmail. It should feel compact and composed rather than sparse or dashboard-like. Keep the accepted three-pane structure: mailboxes on the left, messages in the middle, and the reader on the right. Fullscreen reading may replace the first two panes and put attachments beside the message.

## Visual system

- Use border-only depth. Pane borders and section rules establish structure; avoid cards, shadows, and stacked containers.
- Use one terminal cell as the base spacing unit. Preserve a quiet top row before the mailbox content and compact email rows without separators or extra vertical padding.
- Fill every pane and border cell with its surface color so terminal transparency never creates holes.
- Draw all colors from semantic theme roles. Accent marks focus and links; sage marks senders and successful states; violet marks labels and secondary metadata; amber marks stars and reversible warnings; red is reserved for failures and destructive confirmation.
- Keep normal copy in the terminal monospace face. Use weight and color for hierarchy. The reader subject may use Kitty text sizing when the pane is wide enough; sender names and attachment headings are bold.

## Interaction patterns

- Paint cached content immediately. Network refresh, reads, prefetches, and mutations run in the background and must not freeze navigation.
- Keep routine refresh ambient: preserve the current status, show a stationary `↻ Checking` marker beside page context, and keep `R refresh` visible in the primary footer shortcuts. Use a compact, text-free moving bar for pending mail saves; remove it when the writes finish. Keep failure explanations visible.
- Apply reversible mail actions optimistically. Roll back only the affected item when Gmail rejects an action, and keep undo available where the server supplies a stable receipt.
- Treat pending local flags as authoritative over in-flight page refreshes. A stale refresh must never redraw an unread or star marker that the user just changed.
- Show 20 messages per page. After the visible page arrives, prefetch the next two pages one at a time. Retry transient page failures with capped exponential backoff and discard responses whose account, mailbox, query, cursor, or generation is stale.
- `/` edits the visible search field for the focused area: mailbox search above the list and find-in-message in the reader spacer row. `n` and `N` navigate text matches in an opened mailbox search result without needing `/` first; an explicit find query takes priority. `Ctrl+N` and `Ctrl+P` page the mailbox; `Ctrl+P` is not a palette alias. Keep input/composer and attachment shortcuts local to their own views.
- Mailbox search shows up to five filter completions directly below its input. Up/Down selects; Tab or click completes the token at the cursor; Enter applies the query. Enter also runs the highlighted recent search when it was picked with Up/Down, the field is empty, or the recent query begins with the typed text. Use cached account labels and addresses without network requests while typing.
- Highlight the applied mailbox query in result rows (sender, subject) and the opened body with the brass search style. Only positive text, phrases and from:/subject:/body: values are marked; find-in-message owns body highlights while active.
- Text searches add one line per result explaining the match: the excerpt around the first hit, labelled `image:`, `link:`, `title:` or `attachment:` when the hit is in hidden content. The line belongs to its row (same selection background and click target) and disappears with the search.
- The reader's existing pre-body spacer repeats the opened message's search excerpt with an explicit source label (for example, `Matched in image description:`). Reuse brass hit styling, compact labels in narrow panes and address masking. Find-in-message temporarily owns this spacer; the note never enters copied message text or shifts body/link coordinates.
- `V` starts or finishes range selection in the message list. Selected rows show checkboxes and expose the selection action bar immediately; checkboxes stay hidden outside selection mode.
- Settings use one left-aligned value column without button-like prose or cycling chevrons. Numeric rows become validated inline inputs with Enter; theme rows show only the theme name; Left/Right and Enter still change enumerated values.
- Account switching always anchors identity: show `● email@example.com` in the picker header, mark its selected row with `●`, and retain provider labels for shared addresses. Folder/account unread totals are hidden by default; Appearance → Show unread counts enables them. Account totals count Inbox without summing overlapping labels. `?` is unknown; `~` marks cached/stale counts.
- Appearance's **Hide email addresses** setting masks displayed addresses before clipping or wrapping, including the account picker and composer. Preserve display names, provider labels, selection markers, and actual sending identities. The setting applies across accounts; suppress graphical previews while enabled because their text cannot be reliably masked.
- Ctrl+K opens the global command palette with its search field already focused. Rank commands for the active work area first, align shortcuts on the right, keep one selected-action description below, and restrict the composer palette to actions that are safe while editing.
- Popups end with one line per job below their rule: the highlighted row's description in normal text, then the outcome of the last action taken in that popup (sage, or red on failure; never an older app status), then shortcuts styled like the main footer with the popup's own action first and Esc last. Descriptions say what a row does, never which keys to press. Popups size to their unfiltered contents, so filtering never resizes them.
- The footer has three jobs: state or mode on the left, page/theme context on the right, and grouped shortcuts beneath. Avoid repeating the mailbox name or account address in the content header; the active account belongs at the bottom-left of the mailbox rail.
- Notification and reminder controls are discoverable in the shared Settings/command catalog. Clearly label local-only snooze and reminders; never imply provider synchronization or cloud delivery. Privacy mode uses generic desktop notification content.
- Optional Vim composing starts in Insert mode. Show only the plain mode name (INSERT or NORMAL) at the terminal's very bottom, outside the composer border. No badge, VIM prefix or pending-command label. Escape enters Normal mode and Ctrl+C opens the draft-close prompt.
- The composer ends like a popup: attachments, then status, then its own shortcuts (send, save, attach, contacts, next field, files, from, close) styled like popup keys, in at most two rows (one on short terminals), dropping the least useful first. Vim editing keys stay in help. A confirmation prompt states its question on the status line and shows only its answers in the key rows, so the body never moves.
- Draft lists explicitly label selection and Enter-to-edit. A selected provider draft exposes Enter edit draft in the footer and command palette; prefer locally saved editable content over a stale reading preview. Preserve draft-picker selection/filter during background sync, and distinguish local save completion from provider synchronization.

## Reader structure

- Separate subject, sender details, body, attachments, and generated link references with quiet rules.
- The focused reader's subject divider fills from left to right in proportion to scroll progress. Keep a small focus cue at the start and a full accent rule at the end; background activity must not alter it.
- Keep the sender address left-aligned and anchor its timestamp to the reader's right edge. In enlarged Kitty headings, leave emoji graphemes at native size, paint them on the upper row of the two-row band, and keep the surrounding text 1.5x.
- Render safe HTML into styled terminal text by default. Keep links selectable and clickable; label the first 36 references `1` through `9`, `0`, then `a` through `z`, and open them with the matching Alt chord. Image rendering is off until enabled explicitly in Settings → Reading; inline images and graphical attachment previews respect this switch. Original HTML via H or the HTML preference works independently, including when image rendering is off. Hide image labels and blocked-image notices; collapse empty image spacing. Remote images load inline: `i` loads once and `Shift+I` manages exact-sender trust. Automatic loading is limited to explicitly trusted senders, and Never mode disables even manual loads.
- Render full Gmail conversations with explicit parent and child relationships. Do not infer reply relationships from chronology when headers are missing.
- Native mouse drag selects and copies text. A click opens a link only when the gesture did not become a selection.
