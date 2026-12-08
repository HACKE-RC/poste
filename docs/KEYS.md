# Keys

Every key, grouped by where it works. An uppercase letter means `Shift` with that letter, so `R` is `Shift+R`.

You do not have to learn this page. Inside poste, two keys answer the same questions.

## Table of contents

- [The command palette and the keyboard guide](#the-command-palette-and-the-keyboard-guide)
- [Mail screen](#mail-screen)
- [Conversation](#conversation)
- [Attachment browser](#attachment-browser)
- [Search](#search)
- [Composer](#composer)
- [Lists and popups](#lists-and-popups)
- [Prompts](#prompts)

## The command palette and the keyboard guide

<p align="center">
  <img src="images/palette.png" width="700" alt="The command palette filtered to the word arch, with Archive at the top and its shortcut shown beside it">
</p>

| Key | Action |
| --- | --- |
| `Ctrl+K` | Command palette. Type part of an action or setting, `Enter` runs it |
| `?` | Keyboard guide, on the mail screen. It starts with the keys for the pane you are in. `Tab` shows all keys, `/` filters |

The palette lists every command with its shortcut beside it, and every setting with its current value. Commands for the pane you are in come first. Keys that only move around, such as `j` or `[`, are in the `?` guide instead.

In the composer the palette lists the composer's own commands and the settings that can change in place.

A few commands have no key of their own, and the palette is the quickest way to them: All accounts, Snooze on this device, Remind me about this email, Reminders and Setup walkthrough.

## Mail screen

### Moving

| Key | Action |
| --- | --- |
| `Tab` / `Shift+Tab` | Next or previous pane |
| `j` / `k`, `↓` / `↑` | Move in the focused pane: a mailbox, a message, or a line of the open message |
| `[` / `]` | Previous or next message, from any pane |
| `g` / `G` | First or last message on the page |
| `Ctrl+N`, `→`, `L` | Next page |
| `Ctrl+P`, `←` | Previous page |
| `PgDn` / `PgUp` | Next or previous page in the list, half a screen in the reader |
| `Ctrl+F` | Half a screen down in the reader |
| `<` / `>` | Scroll the reader sideways |
| `b` | Choose a mailbox |
| `Ctrl+B` | Hide or show the mailbox panel |
| `R` | Refresh. Offline, reconnect |
| `i` | Sign in again. Offline only |

### Reading

| Key | Action |
| --- | --- |
| `Enter` | Open the message: focus the reader and mark it read |
| `F` | Give the reader the whole window, and back |
| `t` | Open or close the conversation |
| `H` | The sender's original HTML design, and back to text |
| `a`, `A` | Browse attachments |
| `D` | Save the message's attachments |
| `y` | Copy the message |
| `/` | Find in the open message, when the reader has focus |
| `n` / `N` | Next or previous match |
| `Alt+1` to `Alt+9`, `Alt+0`, `Alt+a` to `Alt+z` | Open the link with that marker |

### Acting on mail

| Key | Action |
| --- | --- |
| `s` | Star or unstar |
| `u` | Mark read or unread |
| `e` | Archive, from the Inbox |
| `#`, `Delete` | Move to Trash, after a prompt |
| `m` | Move to a mailbox |
| `l` | Labels, on Gmail |
| `z` | Undo the last action, or cancel a message waiting to send |
| `Z` | Recent actions |

### Selecting

| Key | Action |
| --- | --- |
| `Space` | Select or unselect the message |
| `*` | Select or clear the whole page |
| `V` | Start a range. `j` and `k` extend it, `V` keeps it |
| `Enter` | With a selection, open the Actions menu |
| `Esc` | Clear the selection |

### Searching

| Key | Action |
| --- | --- |
| `/` | Search the mailbox, when the list has focus |
| `U` | Unread only, and back |
| `S` | Save the current search |
| `B` | Saved searches |
| `Ctrl+S` | With a search applied, switch its scope |
| `Ctrl+F` | With a search applied, edit its filters |
| `Esc`, `Esc` | Clear the search |

### Writing

| Key | Action |
| --- | --- |
| `c` | New message |
| `r` | Reply |
| `Alt+Shift+R` | Reply to everyone |
| `f` | Forward |
| `d` | Drafts |
| `O` | Outbox |
| `Ctrl+X` | Send a waiting message now |
| `x` | In the Drafts mailbox, delete the selected draft |

### Everything else

| Key | Action |
| --- | --- |
| `Ctrl+A` | Accounts |
| `,` | Settings |
| `T` | Themes |
| `q`, `Ctrl+C` | Quit |

## Conversation

After `t`. A conversation has its own keys.

| Key | Action |
| --- | --- |
| `{` / `}` | Previous or next reply |
| `g` / `G`, `Home` / `End` | First or last loaded reply |
| `P` | The message this one replies to |
| `o` | Load older replies |
| `v` | Fold or unfold quoted history |
| `r` | Reply to the open message |
| `/` | Find in the open message |
| `D` | Save the open message's attachments |
| `t`, `Esc` | Close the conversation |

Scrolling, copying, moving, labels, forwarding and the other commands with a letter of their own still work. `s`, `u`, `e`, `#` and `c` act on the open reply. Two groups of keys behave differently:

- `R`, `[`, `]`, `b`, `Ctrl+N` and `Ctrl+P` close the conversation and then act.
- `Tab` does not leave the reader.

## Attachment browser

After `a`.

| Key | Action |
| --- | --- |
| `j` / `k` | Select a file. With the preview focused, scroll it |
| `Tab`, `Enter` | Switch between the file list and the preview |
| `[` / `]` | Previous or next file |
| `n` / `p`, `→` / `←` | Next or previous PDF page |
| `v` | Switch a PDF between page image and text |
| `PgDn`, `Space` / `PgUp` | Half a screen down or up |
| `g` / `G` | Top or bottom of the preview |
| `D` | Save the selected file |
| `Esc`, `q`, `a` | Close |

## Search

In the search popup, after `/`.

| Key | Action |
| --- | --- |
| `Enter` | Run the search |
| `Tab` | Complete the highlighted suggestion |
| `↑` / `↓` | Move through suggestions |
| `Ctrl+S` | Switch scope |
| `Ctrl+F` | Move to the filters |
| `Esc` | Close without searching |

With a filter focused:

| Key | Action |
| --- | --- |
| `←` / `→` | Choose a filter |
| `Enter` | Edit it |
| `Backspace`, `Delete` | Remove it |
| `Esc` | Back to typing |

## Composer

| Key | Action |
| --- | --- |
| `Tab` / `Shift+Tab` | Next or previous field |
| `Ctrl+X` | Review and send. Also `Shift+Enter` and `Ctrl+Enter` where the terminal reports them |
| `Ctrl+S` | Save the draft and close |
| `Ctrl+O` | Attach a file |
| `Ctrl+D` | Remove attachments |
| `Ctrl+N` | Pick recipients from your contacts |
| `Alt+C` | Show Cc and Bcc |
| `Alt+Q` | On a reply, add or remove the quoted original |
| `Alt+E` | Write the body in your own editor |
| `Alt+D` | Start or stop dictation |
| `Ctrl+I` | Indent four spaces, in terminals that tell `Ctrl+I` from `Tab` |
| `Ctrl+A` | Send from another account |
| `Ctrl+K` | Command palette |
| `Esc` | Close, with a prompt. With Vim keys on, `Ctrl+C` |

While recipient suggestions show, `↑` and `↓` choose, `Tab` or `Enter` accepts and `Esc` dismisses.

The Vim keys are listed in [COMPOSING.md](COMPOSING.md#vim-keys).

## Lists and popups

Most lists that pop up share these:

| Key | Action |
| --- | --- |
| `j` / `k`, `↓` / `↑` | Move |
| `g` / `G`, `Home` / `End` | First or last row |
| `/` | Filter the list |
| `Enter` | Choose |
| `Esc` | Back |

Three differ. The command palette starts in its search field, so letters type and `↑`, `↓`, `Ctrl+N` and `Ctrl+P` move. The mailbox picker has `j`, `k`, `Enter` and `Esc` only. The theme list has no filter.

Some add their own:

| List | Keys |
| --- | --- |
| Accounts | `+` add, `r` rename, `s` signature, `d` default sender, `R` reconnect, `x` remove |
| Labels | `-` remove from the message, `+` create, `r` rename, `x` delete |
| Drafts | `x` delete, `c` keep a conflicted copy |
| Outbox | `x` remove |
| Recent actions | `Enter` undo or cancel, `r` acknowledge a reviewed action |
| Reminders | `x` cancel |
| Settings | `←` / `→` change a value |
| Themes | `↑` / `↓` preview, `Enter` save, `Esc` put the old theme back |

## Prompts

| Prompt | Keys |
| --- | --- |
| Move to Trash? | `y` or `Enter` confirm, `n` or `Esc` cancel |
| Send this message? | `y` or `Enter` send, `n` or `Esc` keep editing |
| Keep this draft? | `s` save, `d` discard, `Esc` keep writing |
| Pending sends in outbox | `s` send now and stay, `q` quit anyway, `Esc` stay |

The sign-in forms have their own keys, listed in [ACCOUNTS.md](ACCOUNTS.md#adding-an-account). What the mouse does is in [READING.md](READING.md#the-mouse).
