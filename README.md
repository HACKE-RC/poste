# poste

A quieter Gmail client, written in Go. Messages on the left, reading room on the right. Built on [Charm Bubble Tea](https://github.com/charmbracelet/bubbletea), Bubbles and Lip Gloss, with visual inspiration from [Glow](https://github.com/charmbracelet/glow).

## Start

```sh
poste          # connect Gmail, or open your remembered account
poste --demo   # explore sample mail, including a Kitty image preview
poste --logout # remove the remembered account and app password
poste --clear-cache # remove cached mail for the remembered account
```

The local executable is installed at `~/.local/bin/poste`. Build another copy with `go build -o poste .`. Requires Go 1.26 or newer to build; Go is not needed to run the binary.

## Gmail setup

1. Enable **2-Step Verification** on your Google account if needed.
2. Open [Google App Passwords](https://myaccount.google.com/apppasswords), create one named **poste**, and copy the 16-letter code.
3. Launch `poste`, enter your full email address and paste that code. Spaces are accepted. Press Enter.

Once an account is remembered, future launches show its cached inbox immediately and reconnect in the background. An animated progress bar shows connection and refresh activity while you keep reading. The first launch without a cache shows a brief loading view. Temporary connection failures keep cached mail visible; press R to retry or a to sign in again.

No Google Cloud project, API key, configuration file, or server settings are needed. This version uses **app-password authentication**, not browser OAuth. Gmail and Google Workspace accounts with Gmail service are supported; merely using Google to sign in to another email provider does not make it compatible. Some managed accounts and Advanced Protection accounts cannot create app passwords. See [Google's requirements](https://support.google.com/accounts/answer/185833?hl=en).

The password is masked and remembered in your **system keyring**, never in the account JSON. On Linux this needs a working Secret Service keyring, such as GNOME Keyring or compatible KWallet. If the keyring cannot save it, the account remains usable for that session, and the UI reports that it was not remembered. Ctrl+R disables remembering. Ctrl+O on the setup screen opens Google's app-password page on Linux.

IMAP and SMTP connect directly to Google's documented TLS endpoints. No proxy, analytics, or hosted backend. No outgoing mail is sent until you explicitly confirm it in the composer.

## Keys

| Key | Action |
| --- | --- |
| Tab / Shift+Tab | Focus folders, messages, or reader |
| j / k, arrows | Move within the focused pane |
| [ / ] | Previous / next message while keeping reader focus |
| t | Open / close the full Gmail conversation |
| b | Open mailbox picker |
| Enter | Focus reader and mark message read |
| / | Gmail search in the current mailbox (`from:`, `subject:`, `is:unread`, etc.) |
| Esc | Clear search / return to message list |
| R | Refresh |
| n / p, Right / Left | Next / previous 20-message page |
| g / G | First / last loaded message |
| c / r | Compose / reply |
| s / u | Toggle star / read state |
| e | Archive from Inbox |
| # / Delete | Move to Trash, with confirmation |
| D | Download all attachments |
| A | Select and preview attachments in the opened message |
| H | Toggle styled reader / original HTML design in Kitty |
| y | Copy the opened message to the clipboard |
| d | Resume this account's saved local draft |
| PgUp / PgDn | Change pages in the message list; scroll in the reader |
| T | Preview and save a theme |
| ? / q | Help / quit |

Compose: Tab switches fields, **Ctrl+X** reviews and confirms sending, **Ctrl+S** saves and closes, and Esc offers save/discard/continue. One saved draft per account; saving replaces its previous draft. Drafts are local, not synced to Gmail Drafts. Opening another message's reply does not delete an existing saved draft.

Click a message to preview it; clicking never marks it read. The mouse wheel scrolls the pane under the pointer. Refresh preserves the selected message, and a failed refresh keeps the existing inbox visible. Each fetch loads three pages (up to 60 message summaries), displayed 20 at a time. Moving within those three pages needs no further summary fetch; moving beyond them loads the next three. Message bodies and attachments load when you preview a message, then remain cached for revisits.

Dates use your local timezone. Long subjects wrap in the reader, and repeated spacer lines in mail are collapsed while retaining paragraph breaks and code indentation.

Drag across text in the reading pane to select it; releasing the mouse copies it to your clipboard automatically. No modifier or copy shortcut is needed. Click a link to open its full destination in your default browser; dragging over a link copies its label instead. Press **y** to copy the whole opened message, including text outside the visible area. Native terminal selection shortcuts still work. In original HTML image mode, use **H** to return to selectable text.

Press **t** to open the selected email's Gmail conversation. It includes sent and received replies from All mail, with chronological sender/date headers. Click a reply header or use **{ / }** to open the previous/next reply; **g / G** jumps to the first/last loaded reply. Only the opened message's body is fetched. Longer conversations load 20 headers at a time; **o** loads older replies. **v** expands or folds repeated quoted history. **r** replies to the opened message and **D** saves its attachments. Return with **t** or **Esc** to star, mark read, archive, or trash messages in the list. Trash and Spam conversations stay scoped to their respective mailbox.

Conversation headers and opened replies are cached locally for offline revisits. Quoted original messages also get distinct headers and quote rails in the regular reader, including nested and wrapped reply headers. Conversation identity uses Gmail's [thread ID extension](https://developers.google.com/workspace/gmail/imap/imap-extensions#access_to_the_gmail_thread_id_x-gm-thrid), rather than matching subjects.

At widths below 110 columns, the mailbox rail hides to preserve the left/right reading layout. Use `b` to pick a folder, or focus folders with Shift+Tab from the message list and use arrows; the list title shows the selected folder. The app needs at least 60 × 18 cells; 110 × 32 or larger is more comfortable.

## HTML mail

HTML messages open in a styled terminal reader: headings, bold and italic text, lists, simple data tables, quote rails, and numbered links. Link labels and the compact link list retain full destinations as terminal hyperlinks (OSC 8), without printing long tracking tokens; use your terminal's link-opening gesture. It follows poste's colors and keeps text selectable. Plain-text messages continue to use the normal reader. The raw HTML alternative and embedded-image references are retained in the private mail cache; older cached messages stay readable and upgrade on their next successful read. Startup refresh also upgrades the currently selected cached message.

Press **H** in a direct Kitty terminal to show the sender's HTML/CSS design as a scrollable image in the right pane. **j/k** scrolls; **H** returns to the styled reader at its previous position. In a conversation this renders the opened reply, and **v** also controls quoted history in the original-design view. Attachments remain available with **A**. Text stays visible while the browser renders; recent original previews are cached in memory.

Original-design mode uses a local Chromium/Chrome installation and `kitten`, both available on this machine. Other terminals retain the styled reader. No browser window opens. A fresh, temporary browser profile isolates each render from your normal browsing session and is removed afterward. Scripts, frames, forms, remote images, external fonts/stylesheets, and network requests are disabled; embedded PNG/JPEG/GIF images can display. The image itself has no clickable links or selectable text: toggle back to use the text version. Very large HTML falls back to text, and exceptionally long/wide original previews are shortened with a notice.

Try **Studio North** in `poste --demo` for headings, emphasis, a table, and a styled button; the first Mira message also demonstrates an embedded image.

## Themes

Press **T**, use **↑/↓** to preview, then **Enter** to save or **Esc** to cancel. The choice survives restarts in `~/.config/poste/preferences.json`, separately from account credentials. `poste --list-themes` lists IDs; `poste --theme dracula` overrides the theme for one launch.

Sixteen palettes include Poste, Tokyo Night (Night, Storm, Moon, Day), Dracula, Catppuccin (Mocha, Macchiato, Frappé, Latte), Gruvbox (Dark, Light), Nord, One Dark, and Solarized (Dark, Light). Sender names, unread markers, links, stars, focus, and status each have distinct palette roles. The bottom bar separates pane/status information from grouped shortcuts, adapting to the terminal width.

Colors derive from the official [Tokyo Night](https://github.com/folke/tokyonight.nvim/tree/main/extras/kitty), [Dracula](https://github.com/dracula/kitty), [Catppuccin](https://github.com/catppuccin/kitty/tree/main/themes), [Gruvbox](https://github.com/morhetz/gruvbox), [Nord](https://github.com/nordtheme/nord), [One Dark](https://github.com/joshdick/onedark.vim), and [Solarized](https://github.com/altercation/solarized) palettes, with supporting shades adjusted for mail readability.

## Hindi in Kitty

Direct Kitty 0.40+ uses its [text sizing protocol](https://sw.kovidgoyal.net/kitty/text-sizing-protocol/) to shape Devanagari groups with extra horizontal room. Use Noto Sans Devanagari in Kitty's configuration (already configured on this machine):

```conf
symbol_map U+0900-U+097F Noto Sans Devanagari
```

The extra cells only affect display: selecting Hindi copies the original Unicode, and link positions account for the shaped text. Other terminals and tmux retain normal text rendering. `POSTE_NO_TEXT_SIZING=1 poste` disables this path. The synthetic Studio North demo contains Hindi for checking it.

## Attachment previews

Press **A** to browse the opened message's files in the right pane. **j/k** or clicking a filename selects it and loads its preview. **Tab** switches between selecting files and scrolling the preview; **[ / ]** switches files from either focus. **D** saves only the selected file, and **Esc** returns to the message at the same scroll position. Opening previews does not mark mail read.

Text files (including Markdown, JSON, source code, and logs in UTF-8) show as scrollable text, capped at 128 KiB per preview. PDFs open one page at a time: **n/p** changes pages. In Kitty they render as page images; **v** switches between image and text. Other terminals, including tmux, show extracted text. Scanned PDFs need Kitty for a visual preview. PDF support uses Poppler's `pdfinfo`, `pdftotext`, and `pdftoppm`, already installed on this machine. Temporary PDF files live in a private directory and are removed after conversion. Unsupported files remain selectable and downloadable.

The demo's first message includes an image, a two-page PDF, and a text file to try this out.

## Kitty images

In a **direct Kitty terminal**, attached and MIME-embedded PNG, JPEG and GIF images render inside the right pane. This uses Kitty's `kitten icat` and Unicode graphics placeholders. The `kitten` executable must be on PATH. No image viewer window is opened. Images move with the reading pane when scrolled.

The inline renderer previews up to three images per message; the attachment browser lets you select any image. It uses the first GIF frame and rejects images larger than 16 million pixels. Graphics are disabled under tmux and in other terminals; text and PDF text previews still work. `POSTE_NO_IMAGES=1 poste` disables graphics explicitly. Remote web images and tracking pixels are never fetched. Original HTML previews also remain entirely inside the terminal.

## Local data and boundaries

- Account address: `$XDG_CONFIG_HOME/poste/account.json` (normally `~/.config/poste/`). Password: OS keyring, service `poste`.
- Local drafts: account-specific files in that same folder, with mode `0600`. These contain plaintext mail and are not removed by logout.
- Downloads: `~/Downloads/poste/mail-*/`, unique directories and filenames, files with mode `0600`. Files never open automatically.
- Mailbox pages and opened messages are cached as plaintext under `$XDG_CACHE_HOME/poste/<account-hash>/` (normally `~/.cache/poste/`), with private `0700` directories and `0600` files. The disk cache is capped at 128 MiB / 512 files. Previously cached pages and opened messages remain readable offline. `poste --clear-cache` removes this account's cached mail without signing out; logout leaves the cache intact. A smaller in-memory cache coalesces concurrent reads. Refresh with R; each operation uses a bounded TLS connection.
- Preview fetches use PEEK and do not mark mail read. Enter does.
- Archive is available from Inbox. Trash is a reversible move, not permanent deletion. Mailbox names come from IMAP special-use flags, so translated Gmail folders work.
- This version supports a single remembered account, Gmail conversation reading, plain-text composing/replies, and attachment reading/download. Sending attachments, CC/BCC fields, periodic background polling, and OAuth are not implemented. Startup and page navigation refresh in the background; offline mutations are not queued.
- Messages over 25 MB are left for Gmail. Email control sequences are stripped before terminal rendering.

## Verification

```sh
go test -race ./...
go vet ./...
go build -trimpath -o poste .
# Optional terminal replay (requires uv; downloads pyte into uv's cache):
POSTE_TERMINAL_TEST=1 go test ./internal/ui -run TestFrameRepaintWithIndicText
```

Tests cover MIME alternatives and embedded images, terminal escape sanitization, recipient/header validation, local TLS IMAP reads/search/flags/UID validity, SMTP delivery acknowledgement, stale UI response handling, trash/send confirmation, draft isolation, attachment path containment, split layouts, and Kitty rendering. The Kitty test skips when `kitten` is unavailable. No test contacts Gmail or sends external email. Live account authentication requires your own app password.

## Inbox-tested refinements (0.1.1)

Live checks confirmed Gmail search operators, in-memory revisits, and cleaner spacing. Synthetic tests cover cache eviction/concurrency, refresh selection, mailbox isolation, local timezone conversion, mouse previews, subject layout, and preservation of scroll position when images finish loading.

Gmail search uses the documented [X-GM-RAW extension](https://developers.google.com/workspace/gmail/imap/imap-extensions#extension_of_the_search_command_x-gm-raw). It stays scoped to the selected mailbox; choose All mail with `b` to search across the archive and Inbox.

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
