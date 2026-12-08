# Composing

<p align="center">
  <img src="images/compose.png" width="700" alt="The composer with From, To and Subject filled in, a short message, and the send and save hints along the bottom">
</p>

Writing, replying, attaching files and sending. poste sends plain-text mail. Drafts save as you type, and a sent message can be called back for a few seconds.

## Table of contents

- [Writing a message](#writing-a-message)
- [Choosing the sender](#choosing-the-sender)
- [Replying and forwarding](#replying-and-forwarding)
- [Recipients](#recipients)
- [Attachments](#attachments)
- [Sending](#sending)
- [Drafts](#drafts)
- [Your own editor](#your-own-editor)
- [Spell check](#spell-check)
- [Vim keys](#vim-keys)
- [Dictation](#dictation)

## Writing a message

From the mail screen:

| Key | Action |
| --- | --- |
| `c` | New message |
| `r` | Reply |
| `Alt+Shift+R` | Reply to everyone |
| `f` | Forward, with the original's attachments |
| `d` | Open a saved draft |

In the composer:

| Key | Action |
| --- | --- |
| `Tab` / `Shift+Tab` | Next or previous field |
| `Ctrl+X` | Review and send |
| `Ctrl+S` | Save the draft and close |
| `Ctrl+O` | Attach a file |
| `Ctrl+D` | Remove attachments |
| `Ctrl+N` | Pick recipients from your contacts |
| `Alt+C` | Show Cc and Bcc |
| `Alt+Q` | On a reply, add or remove the quoted original |
| `Alt+E` | Write the body in your own editor |
| `Alt+D` | Start or stop dictation |
| `Ctrl+A` | Send from another account |
| `Ctrl+K` | The composer's commands, and the settings that can change without leaving it |
| `Esc` | Close. poste asks whether to keep the draft |

`Shift+Enter` and `Ctrl+Enter` also send, in terminals that can tell them apart from `Enter`.

Cc and Bcc stay hidden until you press `Alt+C`, or open a draft that uses them. An address that is not valid gets a wavy underline as soon as you move past it.

## Choosing the sender

The From row always shows which account will send.

- A new message starts from your default sender. Set one with `d` in the [account picker](ACCOUNTS.md#the-account-picker).
- A reply or forward starts from the account that received the original.
- `Ctrl+A` moves the message you are writing to another account. Recipients, text and files come along. If the message still ends with the old account's signature, poste swaps in the new one. A forward, a reply with its quote added and a message with text below the signature keep the old signature, so check it before you send.

## Replying and forwarding

A reply does not include the original message unless you ask. A Quote row under the body shows what is on offer, and `Alt+Q` adds it at the end of your text. `Alt+Q` again takes it out, as long as you have not edited the quote. The offer lasts while the reply is first open. A reply you reopen from Drafts has no Quote row.

The quote reads `On Mon, 2 Jan 2006 at 15:04, Name <address> wrote:` followed by the original with `> ` before each line.

Things to know:

- A reply goes to the Reply-To address if the sender set one. If you are replying to your own message, it goes to the people you wrote to.
- Reply to everyone copies the original's other recipients into Cc and leaves you out.
- Replies carry `In-Reply-To` and `References`, so they thread in other mail programs.
- A forward puts your signature first, then a block with the original's sender, date, subject, recipients and text. HTML mail is forwarded as its text.

## Recipients

Type a few letters of a name or address in To, Cc or Bcc and poste suggests up to five matches. `↑` and `↓` choose, `Tab` or `Enter` accepts.

`Ctrl+N` opens the full list. A pick from it replaces what you typed after the last comma, so end the field with a comma before you add a second person this way.

The suggestions come from mail already on your machine: senders and recipients in the messages you have loaded, the first page of your Inbox and Sent mailboxes, and the people you have written to from poste. poste keeps up to 500 addresses per account. It does not read your provider's address book.

## Attachments

`Ctrl+O` opens a file picker in `~/Downloads`. `Enter` or `→` opens a folder or attaches a file, `←` goes up, and `/` filters the list.

You can also drag files from a file manager onto the terminal. poste attaches them when the terminal pastes their paths. It ignores hidden files, links, folders and anything under `/proc`, `/sys` or `/dev`, and types the path as text instead.

`Ctrl+D` lists what is attached. `Enter` or `x` removes a file.

| Account | Files, each and in total | Whole message, encoded |
| --- | --- | --- |
| Gmail | 18 MiB | 25 MiB |
| Outlook | 25 MiB | 35 MiB |
| Other providers | 18 MiB | 25 MiB |

Encoding adds about a third to a file's size, which is why the two columns differ. poste checks the limits before it asks you to confirm. Your provider or organization may allow less.

If your text says something like "attached" and no file is attached, the send prompt points it out.

## Sending

`Ctrl+X` opens a summary of the message: sender, recipients, subject and files. `y` or `Enter` sends, `Esc` goes back to writing.

poste needs a recipient, valid addresses and some text in the body. An empty subject is allowed.

### Undo send

A confirmed message waits before it leaves, ten seconds by default. The footer counts down.

| Key | Action |
| --- | --- |
| `z` | Cancel. The message becomes a draft again |
| `Ctrl+X` | Skip the wait and send now |
| `O` | Open the outbox |

Change the wait under Settings › Composing › Undo-send delay, from 0 to 30 seconds. At 0 the message leaves at once.

If you quit from the mail screen while a message is waiting, poste asks whether to stay, send now or quit anyway. `Ctrl+C` inside a popup, the search field or the attachment browser quits without asking. A message you quit on is not sent. It shows in the outbox on the next launch as `Needs review · not sending`.

### The outbox

`O` lists every message that is on its way, failed, or already sent. `Enter` on a waiting or failed message cancels it and reopens it in the composer. `x` removes a row. Sent rows stay as receipts until you remove them.

The outbox and the drafts list cover the account on screen. In All accounts both are empty, so open the account first.

### Offline

When poste knows it is offline, the send prompt offers Queue until online. The message is saved on this device and waits, across restarts too. poste sends it once the account is online again: after `R`, or on the next launch.

[Background sync](BACKGROUND_SYNC.md) sends queued messages too, once it has reached the provider. If a queued message hits a network error or a temporary refusal from the server, it goes back to waiting and poste tries again later.

One case still leaves a message unsent. poste learns that it is offline only from a failed connection. If the network dropped a moment ago, the prompt still says Send, the send fails after the undo wait, and the message lands in the outbox as failed.

poste never retries a failed message by itself. Open the outbox with `O` and press `Enter` on the row to reopen the message and send it again.

### When delivery is uncertain

If the connection drops while the server is accepting the message, poste cannot tell whether it went out. The outbox lists the message as `uncertain`, and poste does not retry by itself, because a retry could send the message twice. Look in Sent, then send again or remove the row.

On Outlook every failed send is listed as uncertain, a plain network failure included.

### The Sent copy and Bcc

| Account | Who files the Sent copy |
| --- | --- |
| Gmail, Outlook, iCloud, Yahoo, Proton | The provider |
| Fastmail, other IMAP servers | poste appends it to your Sent folder, marked read |

On IMAP accounts poste leaves the Bcc header out of the message and names those recipients only to the mail server. On Outlook, Microsoft receives the Bcc list along with the message.

## Drafts

A draft saves to disk one second after you stop typing. The composer says `Draft saved locally`.

With Settings › Composing › Sync drafts with mail provider on, which is the default, the draft also goes to your provider's Drafts mailbox, so you can pick it up in another mail app. Drafts written elsewhere show up in poste. This works on Gmail, Outlook and any IMAP server that has a Drafts folder and the `UIDPLUS` extension.

| Key | Where | Action |
| --- | --- | --- |
| `Ctrl+S` | Composer | Save and close |
| `Esc` | Composer | Close, with a choice to save, discard or keep writing |
| `d` | Mail screen | Open the drafts list |
| `Enter` | Drafts list or Drafts mailbox | Edit the draft |
| `x` | Drafts list or Drafts mailbox | Delete it, from poste and from your provider |

Discarding a new message deletes it everywhere. Discarding changes to a draft you reopened keeps the draft as it was last saved.

### When a draft changed somewhere else

If the provider's copy changed while you were editing, for example on your phone, poste keeps both. The other version becomes a separate draft, and yours is marked as a conflict and is not uploaded over it.

- `c` in the drafts list saves your local version as a new draft at the provider.
- Sending a conflicted draft asks first. Send my version sends yours as a new message and leaves the server's draft alone.

### Drafts with formatting

poste writes plain text. When you open a draft that another app saved with formatting, poste shows its text, and saving it replaces the formatted version. poste warns you when the draft had no plain-text part. It does not always warn otherwise, so treat any draft from another app this way.

## Your own editor

`Alt+E` opens the message body in an editor and returns when you quit it.

poste runs the command in Settings › Composing › External editor. If that is empty it uses `$VISUAL`, then `$EDITOR`, then `vi`. Arguments are fine, such as `code -w`. The command is split on spaces with no quoting, so a path that contains a space does not work.

Only the body goes to the editor. Recipients and the subject stay in poste. On a reply, the quoted original is added to the file so you can trim it there. What you leave becomes part of the message.

The body is written to a private temporary file, which poste deletes when the editor exits.

## Spell check

poste underlines misspelled words in the body after you pause. It needs `aspell` or `hunspell` installed, with a dictionary, and uses that checker's default language. With neither installed nothing is underlined. poste tests the checker with two English words before using it, so a checker whose default dictionary is not English is left unused as well.

It marks words and stops there, with no suggestions. Quoted lines, addresses, links and words with digits are skipped. Turn it off under Settings › Composing › Underline misspelled words.

## Vim keys

Turn on Settings › Composing › Vim composer bindings to edit with Vim keys in every composer field. Each message starts in Insert mode. `Esc` goes to Normal mode, so `Ctrl+C` closes the composer instead. The current mode shows on the last row of the screen.

| Kind | Keys |
| --- | --- |
| Motions | `h` `j` `k` `l`, `0` `^` `$`, `w` `b` `e`, `gg` `G` |
| Insert | `i` `a` `I` `A`, and `o` `O` in the body |
| Edit | `x` `s` `r` `D` `C` `p` `P` |
| Operators | `d` `c` `y` with a motion, or doubled as `dd` `cc` `yy` |
| Counts | `3dd`, `d2w`, up to 999 |
| Undo, redo | `u`, `Ctrl+R` |
| Visual | `v` and `V`, then `y` `d` `c` `~` `u` `U` `r` `p`, and `o` to swap ends |

The composer's own keys keep working in Normal mode: `Ctrl+X`, `Ctrl+S`, `Ctrl+O`, `Ctrl+D`, `Ctrl+N`, `Ctrl+A` and the `Alt` keys.

This is a subset of Vim. There are no `:` commands, no search, no `.` repeat, no text objects, no `f` or `t`, no named registers and no macros. Yank and paste use a register inside the composer, not the system clipboard.

## Dictation

poste can type what you say, using [Voxtype](https://voxtype.io) on your machine. You need Voxtype 0.5.5 or newer with its daemon running.

| Mode | How it works |
| --- | --- |
| Hold Space | Hold `Space` for half a second to record and release it to transcribe. A quick tap still types a space |
| Alt+D toggle | `Alt+D` starts recording and `Alt+D` stops it |
| Off | Dictation is disabled |

Hold Space is the default, and `Alt+D` works in that mode too. While recording, `Esc` cancels.

In Hold Space mode a space is typed when you release the key. If you press another key before the hold delay passes, poste types the space and then that key, so fast typing loses nothing.

Dictation works in every text field: the composer, search, find, sign-in forms and settings. Password fields are excluded. While the composer is open the text always goes to the composer, even if a popup with its own field is on top. The text lands at the cursor, and poste reminds you to review it before sending.

### Hold Space needs key releases

To know when you let go of Space, poste needs the terminal to report key releases. Terminals with the Kitty keyboard protocol do, such as Kitty, Ghostty and foot.

In other terminals on Linux, poste reads whether Space is held from the keyboard device under `/dev/input`. Your user needs read access to those devices, which usually means membership in the `input` group. poste asks only whether the key is down. It does not read keystrokes.

On macOS there is no such fallback. Use a terminal that reports key releases, or switch to Alt+D toggle.

Settings › Dictation has the mode, the hold delay, how long to wait for a transcript, and an optional Voxtype model name. See [SETTINGS.md](SETTINGS.md#dictation).
