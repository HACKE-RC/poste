# Search

<p align="center">
  <img src="images/search.png" width="860" alt="The search popup with a query typed, suggestions on the left and matches from cached mail on the right">
</p>

`/` searches the mailbox you are in. The query goes to your mail provider in the provider's own syntax, so what works in Gmail's search box works here. While you type, poste shows matches from mail already on your machine.

## Table of contents

- [Searching](#searching)
- [Syntax by provider](#syntax-by-provider)
- [Scope](#scope)
- [In the results](#in-the-results)
- [Unread only](#unread-only)
- [Saved and recent searches](#saved-and-recent-searches)
- [Offline search](#offline-search)

## Searching

| Key | Action |
| --- | --- |
| `/` | Open search. With the reader focused it [finds text in the open message](READING.md#find-in-a-message) instead |
| `Enter` | Run the search |
| `Tab` | Complete the highlighted suggestion |
| `↑` / `↓` | Move through suggestions |
| `Ctrl+S` | Switch scope |
| `Ctrl+F` | Edit filters |
| `Esc` | Close without searching |

The popup has two columns.

**Suggestions.** Your recent searches come first, then the operators your provider understands. After an operator, poste suggests values: your labels after `label:`, addresses you have corresponded with after `from:` and `to:`.

**Matches.** Messages from the local cache that match what you have typed so far. The column shows the first three to eight, depending on the height of the window, above a count of every cached match. It never contacts your provider, so it is quick and works offline. It can also miss mail that has not been downloaded. `Enter` asks the server and gets everything. Clicking a match runs the search and selects that message.

Settings › Reading › Live search matches turns the Matches column off.

`Enter` runs the text exactly as typed. A recent search runs only if you moved onto it with the arrow keys first.

### Filters

Each `word:value` term in the query is a filter, shown as a chip under the search field. `Ctrl+F` moves focus to the chips.

| Key | Action |
| --- | --- |
| `←` / `→` | Choose a filter |
| `Enter` | Edit it |
| `Backspace`, `Delete` | Remove it |
| `Esc` | Back to typing |

## Syntax by provider

### Gmail

poste hands your query to Gmail untouched. Everything in [Gmail's search operators](https://support.google.com/mail/answer/7190) works, including `OR`, `-`, `has:attachment`, `label:`, `newer_than:` and `category:`.

```
from:mira has:attachment newer_than:30d
subject:(invoice OR receipt) -label:paid
```

### Outlook

| Works | Notes |
| --- | --- |
| Plain words and phrases | |
| `from:` `to:` `cc:` `bcc:` `subject:` `body:` | |
| `has:attachment` | |
| `received:` `sent:` `size:` `importance:` | Passed to Outlook as written. See [Microsoft's reference](https://learn.microsoft.com/en-us/graph/search-query-parameter) |
| `is:unread`, `is:read`, `is:starred` | Only as the whole query. They cannot be combined with other terms |

poste checks an Outlook query before sending it and tells you what it cannot do. A few things to know:

- A text search does not work inside the Starred mailbox. Search All folders.
- `U` for unread only does not combine with a text search, for the reason in the last table row.

### iCloud, Fastmail, Yahoo, Proton and other IMAP

These servers get a standard IMAP search, which is simpler:

| Works | Meaning |
| --- | --- |
| Plain words | Each word must appear somewhere in the message |
| `"a quoted phrase"` | The phrase must appear |
| `from:` `to:` `cc:` `subject:` | Match that header. `subject:"two words"` works |
| `is:unread` `is:read` `is:starred` | By state |

There is no `OR`, no negation and no date operator here. Anything else you type is searched for as plain text.

## Scope

A search covers either the mailbox you opened it from or the widest mailbox the account has. `Ctrl+S` switches, and the popup shows the two choices as tabs.

| Provider | The wide scope |
| --- | --- |
| Gmail | All mail |
| Outlook | All folders, which includes Spam and Trash |
| Other IMAP | The Archive folder, or All mail on a server that has one, as Proton Bridge does. IMAP searches one folder at a time, so there is no search across all of them |

In [All accounts](ORGANIZING.md#all-accounts) the wide scope is the combined All mail. That reaches all of a Gmail account but only the Archive folder of the others. To search everything in an Outlook account, open that account.

## In the results

The list title becomes your query, with one line under it naming the mailbox and the number of matches.

| Key | Action |
| --- | --- |
| `/` | Edit the query |
| `Ctrl+S` / `Ctrl+F` | Reopen the popup on scope or filters |
| `n` / `N` | Next or previous match inside the open message |
| `Esc`, `Esc` | Clear the search and return to the mailbox |

poste highlights what matched: your words in senders, subjects and message text, `from:` terms in senders and `subject:` terms in subjects.

When the match is not in the sender or subject, a third line under the message shows where it is. It may be an excerpt of the text, or a note that the match is in an image description, a link target or an attachment name. If poste has not downloaded the message yet, the line says so, and opening the message shows the match.

Opening another mailbox clears the search.

## Unread only

`U` shows only unread mail in the current mailbox. `U` again shows everything.

It stays on when you change mailboxes. Open search while it is on and the query starts with `is:unread`. Delete that term to search all mail.

## Saved and recent searches

| Key | Action |
| --- | --- |
| `S` | Save the current search under a name |
| `B` | Open saved searches. `Enter` runs one in the current mailbox |

poste remembers the last 20 searches for each account and offers them as suggestions. All accounts keeps its own list.

Saving under a name that exists replaces it. There is no key to rename or delete a saved search yet. They live in a `searches-*.json` file per account in the [config directory](PRIVACY.md#where-files-live).

## Offline search

When your provider cannot be reached, search runs over the mail cached on this machine. The result carries the notice `Local cached mail only`.

| Works | Meaning |
| --- | --- |
| Plain words | Matched in subject, sender, recipients and message text. All words must match |
| `"a quoted phrase"` | |
| `-word` | Must not appear |
| `from:` `to:` `subject:` | |
| `is:unread` `is:read` `is:starred` `is:unstarred` | |
| `before:` `after:` `date:` | With a date as `YYYY-MM-DD`. `after:` includes the day itself |

Anything outside this table is an error, not a guess. `OR`, parentheses and operators such as `has:` or `label:` stop the search with a message that names what local search cannot do.

Offline search covers the mailbox you are in, and only what was downloaded. It reads each cached message in full, but not the contents of attachments.

The Matches column you see while typing works from a smaller index: the first 64 KiB of each message's text, and at most 16,384 messages. A search you run with `Enter` can therefore find mail the column did not list.
