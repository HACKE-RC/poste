# Organizing mail

Starring, archiving, moving and labelling mail, on one message or many. These actions can be undone, and they work without a connection.

## Table of contents

- [Actions](#actions)
- [Selecting several messages](#selecting-several-messages)
- [Labels](#labels)
- [Undo](#undo)
- [Working offline](#working-offline)
- [All accounts](#all-accounts)
- [Unread counts](#unread-counts)
- [Snooze and reminders](#snooze-and-reminders)

## Actions

| Key | Action |
| --- | --- |
| `s` | Star or unstar |
| `u` | Mark read or unread |
| `e` | Archive |
| `#`, `Delete` | Move to Trash. poste asks first |
| `m` | Move to another mailbox |
| `l` | Labels |
| `z` | Undo |
| `Z` | Recent actions |

An action applies to the message under the cursor, or to the [selection](#selecting-several-messages) if there is one. The result shows as a small notice in the corner, such as `Archived · z undo`.

What the action means depends on the provider:

| | Gmail | Outlook | Other IMAP |
| --- | --- | --- | --- |
| Archive | Moves to All mail | Moves to Archive | Moves to the server's Archive folder |
| Trash | Moves to Trash | Moves to Deleted Items | Moves to the Trash folder |
| `m` offers | Inbox, your labels, Trash, Spam | Inbox, your folders, Archive, Trash, Spam | Inbox, your folders, Trash, Spam |
| `l` | Opens labels | Opens Move | Opens Move |

Things to know:

- The `e` key archives from the Inbox only. Elsewhere, use Archive from `Ctrl+K` or the selection toolbar.
- An IMAP server with no Archive folder cannot archive. poste says so instead of guessing a folder.
- In the Trash prompt, `y` or `Enter` confirms and `Esc` or `n` cancels.
- Trash is a move, so `z` brings the message back.

## Selecting several messages

| Key | Action |
| --- | --- |
| `Space` | Select or unselect the current message |
| `*` | Select the whole page, or clear it |
| `V` | Start a range at the cursor. `j` and `k` extend it, `V` again keeps it |
| `Enter` | Open the Actions menu |
| `Esc` | Clear the selection |

With messages selected, `e`, `s`, `u`, `#`, `m` and `l` act on all of them. A toolbar at the bottom of the screen shows the count and the same actions as buttons.

On a selection, `s` always stars and `u` always marks read, because a mixed selection has no single state to flip. Remove star and Mark unread are in the Actions menu.

A selection belongs to the page you made it on. Turning the page, searching or opening another mailbox clears it.

## Labels

Labels are a Gmail feature. On a Gmail account `l` opens the label list for the current message or selection.

| Key | Action |
| --- | --- |
| `Enter` | Apply the highlighted label |
| `-` | Remove it |
| `+` | Create a label |
| `r` | Rename the highlighted label |
| `x` | Delete it. Messages that carry it stay in Gmail |

`+` also applies the new label when you have messages selected with `Space`. Otherwise it only creates it.

Creating, renaming and deleting a label needs a connection, and `z` does not undo it. Gmail's own mailboxes, such as Inbox and Sent, cannot be renamed or deleted.

## Undo

`z` undoes the most recent action it can: a star, a read mark, an archive, a move, a trip to Trash or a label. It passes over an action that is still being sent, one that is held for review and a move that cannot be undone, and takes the one before. If a message is still waiting out its undo-send delay, `z` cancels that send first.

`Z` opens Recent actions, the last 100 in this account. `Enter` on a row undoes it, or cancels it if it has not reached the provider yet.

Undo is careful about what it reverses:

- If the message changed after your action, poste refuses. It will not overwrite a newer change. The action stays applied and can no longer be undone.
- Opening an unread message with `Enter` marks it read, and that counts as an action. `z` right after makes it unread again.
- A few moves cannot be undone because the server gives poste no way to find the message afterwards. Their rows in Recent actions read `applied`, without the `Enter undoes` that other rows carry.
- Undoing an action that already reached the provider needs a connection. Offline, `z` can only cancel actions that are still queued.

### What happens to an action

poste writes every action to a journal on disk before it contacts the provider, online or not. Closing the laptop mid-action loses nothing.

The journal replays right away, again when a connection returns, and every 15 seconds in between. [Background sync](BACKGROUND_SYNC.md) replays it too while poste is closed.

A star, read mark or label that fails is tried again, unless the provider answers that the message is no longer in that mailbox. That one is held for review. A move is different. Sending a move twice can put mail in the wrong place, so after a failed or interrupted move poste asks the provider where the message is now. If the provider cannot confirm it, poste holds the action for you to review and retries nothing.

Held actions show as `⚠` with a count in the footer. Open `Z`, check the source and destination mailboxes at your provider, then press `r` on the row to acknowledge it. Until you do, later changes to the same message stay queued.

The count covers the account on screen. In All accounts the footer shows none, and `Z` lists the held actions of every account.

## Working offline

poste keeps recent mail on disk, so it opens with or without a network. Without one, the status line reads `Cached mail`, followed by what went wrong and the keys to retry.

| Works offline | Waits for a connection |
| --- | --- |
| Reading mail you have opened or synced before | Mail that was never downloaded |
| [Searching cached mail](SEARCH.md#offline-search) | Your provider's full search |
| Star, read, archive, move, trash, label | Creating or renaming labels |
| Writing and saving drafts | Sending, unless you choose Queue until online |
| Reminders | New mail |

Actions taken offline queue in the journal and sync when you are back. `R` reconnects. `i` signs in again if the saved password stopped working.

A message that was never downloaded says `message is not cached yet; reconnect with R`. [Background sync](BACKGROUND_SYNC.md) keeps the newest 60 Inbox messages of each account downloaded ahead of time.

## All accounts

`Ctrl+A`, then All accounts, merges every account into one view. It is also in `Ctrl+K`.

- Five mailboxes exist here: Inbox, Starred, Sent, All mail and Trash. Each merges the matching mailbox of every account, newest first.
- All mail is Gmail's All mail. For Outlook and other IMAP accounts it is the Archive folder.
- Starred needs a Starred mailbox, which Gmail and Outlook have. Most other IMAP accounts have none, and the status line reports them as failed in that view.
- Cached mail shows at once and the accounts refresh side by side. If one fails, the status line names it and the rest still load.
- The reader shows which account received the open message.
- Actions and undo go to the account that owns the message.
- A reply or forward is sent from the account that received the message. A new message is sent from your default sender.
- A search runs on every account, in each provider's own syntax.

## Unread counts

Unread messages always carry a dot in the list. Totals beside mailboxes and accounts are off by default. Turn them on under Settings › Appearance › Show unread counts.

| Badge | Meaning |
| --- | --- |
| `7` | Seven unread, as reported by your provider |
| `0` | Known to be empty |
| `?` | Not known yet |
| `7~` | From the cache, or the last refresh failed |

In the account picker, each account's badge counts its Inbox only.

A count turns to `?` for a moment after you act on mail. poste asks the provider again when the action has synced and does not guess the new total. While an action is held for review, that account's counts stay `?` until you acknowledge it.

## Snooze and reminders

Both are in the command palette. Press `Ctrl+K` and type `snooze` or `remind`.

| Command | What it does |
| --- | --- |
| Snooze on this device | Hides the message in poste until the time you pick |
| Remind me about this email | Leaves the message visible and reminds you later |
| Reminders | Lists what is scheduled. `Enter` manages a row, `x` cancels it |

Times on offer are one hour, three hours, tomorrow at 09:00, a week from now at 09:00, or any date and time typed as `YYYY-MM-DD HH:MM` in local time.

These are local to this device. poste does not move or change the message at your provider, so a snoozed message still shows in other mail apps and on your other machines.

When a reminder is due the footer says so, and you get a desktop notification if [notifications](BACKGROUND_SYNC.md#notifications) are on. Quiet hours and muted accounts apply. A reminder that comes due while alerts are silenced is delivered once they are allowed again. poste checks every 15 seconds while it is open, and the background service checks while it is closed.
