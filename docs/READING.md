# Reading mail

How the mail screen is laid out, how poste draws a message, and what you can do with one that is open. [KEYS.md](KEYS.md) lists every key in one place.

## Table of contents

- [The screen](#the-screen)
- [Moving around](#moving-around)
- [Previewing and opening](#previewing-and-opening)
- [HTML mail](#html-mail)
- [The original design](#the-original-design)
- [Images](#images)
- [Attachments](#attachments)
- [Conversations](#conversations)
- [Find in a message](#find-in-a-message)
- [Copying](#copying)
- [The mouse](#the-mouse)
- [Limits](#limits)

## The screen

Three panes sit side by side: mailboxes, the message list and the reader. `Tab` and `Shift+Tab` move focus between them. The rule above the focused pane becomes a heavy bar that fills as you move down the list or scroll through a message.

| Window | What you get |
| --- | --- |
| Under 60 by 18 cells | A request to resize |
| 60 to 109 columns | The list and the reader. `b` opens a mailbox picker |
| 110 columns or more | All three panes |

- `Ctrl+B` hides or shows the mailbox panel for the account on screen. The choice is not saved, and each account starts with the panel shown.
- `b` opens the mailbox picker at any width.
- Below 110 columns `Tab` still stops on the mailbox pane, though it is not drawn. The list title turns into `‹ Inbox ›`, and `j` and `k` then change mailbox.
- Drag the border between the list and the reader to resize the list, between 25 and 50 percent of the space beside the mailbox panel. poste saves the width. Settings › Appearance › Message list width sets it too, and `0` returns it to automatic.
- `F` gives the open message the whole window. `F`, `Esc` or `Tab` goes back. A message with attachments gets a file panel on the right in this view, in place of the pictures under its text.

## Moving around

| Key | Action |
| --- | --- |
| `j` / `k`, arrows | Next or previous row in the focused pane. In the reader, one line |
| `[` / `]` | Previous or next message, from any pane |
| `g` / `G` | First or last message on the page |
| `Ctrl+N` / `Ctrl+P` | Next or previous page of 20 messages. `→`, `L` and `←` do the same |
| `PgUp` / `PgDn` | A page in the list, half a screen in the reader |
| `Ctrl+F` | Half a screen down in the reader |
| `<` / `>` | Scroll the reader sideways |
| `R` | Refresh |

With the mailbox pane focused, `j` and `k` open the next or previous mailbox right away.

After each page poste loads the next two in the background, so turning the page is usually instant. It also refreshes every 120 seconds, and when the terminal window regains focus. A refresh keeps your place in the list. [Background refresh](SETTINGS.md#sync--storage) changes the interval.

## Previewing and opening

Moving onto a message shows it in the reader and leaves it unread. `Enter` opens it: focus moves to the reader and poste marks the message read. `u` flips read and unread at any time.

If you would rather have mail marked read as soon as it shows, turn on Settings › Reading › Mark read when previewed.

Things to know:

- Fetching a body never marks it read by itself. poste reads IMAP mail with `BODY.PEEK`.
- A cached message shows at once. An uncached one is requested after 60 ms, so holding `j` does not download every message you pass.
- poste fetches up to three nearby messages in the direction you are moving, so the next one is usually ready.
- `Enter` on a draft opens it in the composer instead. See [COMPOSING.md](COMPOSING.md#drafts).

## HTML mail

poste draws HTML mail as text in your theme: headings, bold, italic, underline, strikethrough, inline code, rules, lists, quotes, code blocks, tables and links. This view makes no network requests. `<img>` tags draw nothing, and scripts, styles and hidden elements are skipped.

**Tables.** A data table is drawn as a grid, with its header cells in bold. Layout tables, which most newsletters are built from, flow as ordinary text. A table counts as data when it has 2 to 100 rows, 2 to 12 columns, the same number of cells in each row, no merged cells and no table nested inside it. A table marked `role="presentation"` is always layout.

**Wide content.** Code blocks and wide tables are not wrapped. Scroll them with `<` and `>`, or with `Shift` and the mouse wheel.

**Links.** A link's label is underlined and followed by a marker such as `[3]`. Hold `Alt` and press the marker's key to open it. The first 36 links get the keys `1` to `9`, `0` and `a` to `z`. Later links have no key but can still be clicked. A Links section at the end of the message lists the keyed links with a shortened destination, and terminals that support hyperlinks show the full one on hover. poste opens `http`, `https` and `mailto` links only, and hands them to `xdg-open` on Linux and `open` on macOS.

**Markdown.** Plain-text mail written in Markdown gets the same treatment. One heading, code fence or table is enough to trigger it, or any two of a link, bold text and inline code. A dashed list or a single bold word is not. Turn it off under Settings › Reading › Format Markdown in plain-text mail.

## The original design

`H` shows HTML mail the way its sender designed it. `H` again returns to text, at the place you left.

You need:

- Kitty or Ghostty, outside tmux
- Chromium or Chrome

poste renders the message in a headless browser on your machine and draws the result as a picture in the reader. The page takes your theme's background and text color. Pictures inside it keep their own colors.

The picture still behaves like text. Click a link to open it, drag to copy, double-click a word or triple-click a line.

To open every HTML message this way, turn on Settings › Reading › Prefer original HTML.

### What the browser may do

The browser has no network. JavaScript is off, every request it makes is refused, and a content security policy forbids scripts, frames, forms, fonts and remote styles. poste removes tags outside an allowlist before the page loads. Each preview gets a private, temporary profile, and the browser stops after two minutes idle.

Remote images are the one thing that comes from the network, and poste downloads them itself:

- `https` only, on port 443, with no cookies and no `Referer`
- never from `localhost` or a private address, including after a redirect
- at most 24 images per message, 5 MiB each and 9 MiB together
- hidden or transparent images, and images the message declares as one or two pixels in size, are skipped without a request
- an image that turns out to be that small once downloaded is dropped, and poste does not ask for it again in that session

This still tells the sender's image host your IP address and when you opened the message. The text view never does. If that matters for a message, read it as text.

### When it is unavailable

| Message | Reason |
| --- | --- |
| Original HTML needs Kitty or Ghostty outside tmux | The terminal cannot draw pictures |
| Original HTML preview unavailable ... (Chromium is required) | No browser was found |
| This message has no HTML version | The mail is plain text |
| Cached text only · R reconnects and loads the HTML version | You are offline and only the text was cached |
| Original HTML is hidden while Hide email addresses is on | See [SETTINGS.md](SETTINGS.md#hide-email-addresses) |

Find (`/`) searches text, so it switches back to the text view.

## Images

In Kitty or Ghostty, outside tmux, poste draws a message's attached and embedded images under its text. It shows the first three, each below its file name. Remote images are never loaded here.

poste draws most PNG, JPEG and WebP files by itself. The rest go through Kitty's `kitten` program, which has to be on your `PATH`: every GIF, BMP and TIFF, animated PNG, WebP in its extended format, and JPEG or PNG files that carry color-management data. Without `kitten` poste suggests saving the file with `D`.

Settings › Reading › Image rendering turns this off, along with pictures in the attachment browser. Starting poste with `POSTE_NO_IMAGES=1` turns off every picture, the original design view included.

## Attachments

<p align="center">
  <img src="images/attachments.png" width="860" alt="The attachment browser, with three files listed and a text file previewed below them">
</p>

`a` opens the attachment browser for the open message. It lists the files and previews the selected one.

| Key | Action |
| --- | --- |
| `j` / `k` | Select a file, or scroll the preview when it has focus |
| `Tab`, `Enter` | Switch between the file list and the preview |
| `[` / `]` | Previous or next file, from either |
| `n` / `p` | Next or previous PDF page |
| `v` | Switch a PDF between page image and text |
| `D` | Save the selected file |
| `Esc`, `q`, `a` | Close |

What can be previewed:

| File | Needs |
| --- | --- |
| Text: any file that is valid UTF-8 | Nothing. The first 128 KiB shows |
| PDF as text | Poppler's `pdfinfo` and `pdftotext` |
| PDF as page images | The same, plus `pdftoppm`, and Kitty or Ghostty outside tmux |
| Images | Kitty or Ghostty outside tmux |

Pictures in the browser also need Settings › Reading › Image rendering on and Hide email addresses off.

Previewing a file never marks the message read.

### Saving

On the mail screen, `D` saves every attachment of the open message. Inside the attachment browser it saves the selected file.

Files go to a new folder for each save:

```
~/Downloads/poste/
└── mail-<random>/
    ├── 01-weekend-postcard.png
    └── 02-weekend-guide.pdf
```

poste never overwrites a file, never opens what it saved, and writes the files readable only by you. It strips directory parts from attachment names, so a hostile name cannot write outside the folder.

## Conversations

<p align="center">
  <img src="images/conversation.png" width="860" alt="A conversation open in the reader: a tree of three replies above the open message, with quoted history folded">
</p>

`t` opens the whole conversation around the open message. The reader shows a tree of the replies, each nested under the message it answers, with the open one marked.

| Key | Action |
| --- | --- |
| `{` / `}` | Previous or next reply |
| `g` / `G` | First or last loaded reply |
| `P` | Jump to the message this one replies to |
| `o` | Load older replies |
| `v` | Fold or unfold quoted history |
| `r` | Reply to the open message |
| `t`, `Esc` | Close the conversation |

You can also click a row of the tree.

`s`, `u`, `e`, `#` and `c` act on the open reply, as they do on the mail screen. [KEYS.md](KEYS.md#conversation) has the details.

Conversations need a provider that groups mail into threads. That means Gmail and Outlook. On other IMAP servers `t` has nothing to open.

- Your own replies appear. On Gmail poste looks in All mail, and from Trash or Spam it stays inside that folder. Outlook returns the conversation from every folder.
- Gmail loads the 20 newest messages first and `o` loads 20 more. Outlook returns up to 100 at a time.
- Only the reply you open is downloaded. The rest are headers.
- Offline, a conversation you opened before comes back from the cache.

### Quoted history

Inside a conversation poste folds the quoted copy of earlier messages into one line, `Quoted history · v expand`. `v` shows it and hides it again. To start with quotes unfolded, turn on Settings › Reading › Expand quoted history.

Outside a conversation a message always shows in full.

## Find in a message

With the reader focused, `/` searches the open message. In a conversation it always does.

- Matches highlight as you type. The search is literal and ignores case.
- `Enter` keeps the query. `n` and `N` move to the next and previous match and wrap around.
- `Esc` clears it.

After a mailbox search, `n` and `N` step through that search's words in the open message without typing them again. See [SEARCH.md](SEARCH.md#in-the-results).

## Copying

- `y` copies the open message: subject, sender, recipients and text.
- Drag in the reader to select text. Releasing the button copies it.
- Double-click selects a word, triple-click a line.

Locally poste uses the desktop clipboard. Over SSH it sends the text to your terminal with OSC 52, so it lands on the clipboard of the machine you are sitting at. See [TERMINALS.md](TERMINALS.md#ssh).

## The mouse

Everything has a key, and almost everything can be clicked.

- Click a message to select it, a mailbox to open it, or the account address to switch accounts.
- Click the search bar above the list to search.
- Footer hints that name a single key are buttons.
- The wheel scrolls the reader three lines at a time. Over the list it moves the selection.
- `Shift` and the wheel scroll the reader sideways.

Rest the pointer on a message for half a second and poste shows a card with its sender, subject and first lines. The card reads the local cache only. It never opens the message, marks it read or contacts your provider. Settings › Appearance › Hover highlight and previews turns the cards and the hover tint off.

## Limits

| Limit | Value |
| --- | --- |
| Largest message poste opens | 25 MiB |
| HTML drawn as text or as the original design | 2 MiB. Beyond that poste shows the text version |
| Original design height | Up to 12,000 page pixels, less for a very wide page on a high-density display. Longer pages are cut, with a notice |
| Images shown under a message | 3 |
| Image size for previews | 16 million pixels |
| Text attachment preview | 128 KiB |
