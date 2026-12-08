# Settings

Press `,` to open settings. Every setting is also in the command palette: press `Ctrl+K` and type part of its name. The palette shows the current value beside it.

Changes save as you make them. They live in `preferences.json` in poste's config directory, apart from your accounts and credentials. See [PRIVACY.md](PRIVACY.md#where-files-live) for the path.

## Changing a value

| Kind of row | How to change it |
| --- | --- |
| On/off or a choice | `Enter`, `←` or `→` |
| A number | `Enter`, type the value, `Enter` again. `Esc` cancels |
| Text, such as the editor command | `Enter` opens a prompt |
| An action, such as clearing the cache | `Enter` |

A number outside its range stays in the editor, and the status line shows what is accepted. Type `/` in any settings list to filter it.

While you are composing, the palette offers only the settings that change in place. Anything that would leave the composer, such as installing background sync or opening the account picker, waits until you are back on the mail screen.

## Reference

### Accounts

Opens the account picker, where you switch, add, rename, reconnect and remove accounts and edit signatures. See [ACCOUNTS.md](ACCOUNTS.md#the-account-picker).

### Appearance

| Setting | Default | What it does |
| --- | --- | --- |
| Theme | Poste | Opens the [theme picker](#themes) |
| Message list width | automatic | Share of the space beside the mailbox panel that the message list takes. `0` is automatic, otherwise 25 to 50 percent. Dragging the border between the list and the reader sets it too |
| Compact message rows | Off | Drops the blank line between messages to fit more on screen |
| Hide email addresses | Off | Masks addresses on screen for streaming. See [below](#hide-email-addresses) |
| Hover highlight and previews | On | Tints what a click would hit, and previews mail the pointer rests on |
| Show unread counts | Off | Shows unread totals beside folders and accounts. See [ORGANIZING.md](ORGANIZING.md#unread-counts) |
| Setup walkthrough | | Reopens the first-run walkthrough |

### Reading

| Setting | Default | What it does |
| --- | --- | --- |
| Mark read when previewed | Off | Marks a message read as soon as it shows in the reader. When off, only `Enter` or `u` marks it |
| Expand quoted history | Off | Shows earlier quoted replies in full instead of folded |
| Image rendering | On | Draws image attachments and PDF pages in Kitty or Ghostty, outside tmux |
| Prefer original HTML | Off | Opens HTML mail in the sender's design in Kitty or Ghostty. `H` switches back to text |
| Format Markdown in plain-text mail | On | Draws headings, lists, code and links in plain-text mail written in Markdown |
| Live search matches | On | Lists cached mail that matches while you type a search |

### Sync & storage

| Setting | Default | What it does |
| --- | --- | --- |
| Background refresh | 120 sec | How often an open poste checks for new mail. `0` is manual, up to 3600 seconds. It also checks when the window regains focus |
| Background mail sync | not installed | Installs or removes the service that fetches mail while poste is closed. See [BACKGROUND_SYNC.md](BACKGROUND_SYNC.md) |
| Startup account | Last used | Opens on the account you used last, or on the default sender |
| Cache budget per account | 128 MiB | Disk space for cached mail, 32 to 1024 MiB. Each account gets this much |
| Clear this account's disk cache | | Removes cached mail for the current account. Credentials, drafts and the view on screen stay |

### Notifications

| Setting | Default | What it does |
| --- | --- | --- |
| Desktop notifications | Off | Local alerts for new mail |
| Notification sound | Off | Asks your notification daemon to play its new-mail sound |
| New-mail toasts | On | A corner notice when mail arrives in the Inbox you have open. Click it to open the message. Quiet hours and mute do not apply to it |
| Quiet hours | Off | Silences alerts during the window below. Mail that poste first sees then is not announced later |
| Quiet hours window | 22:00–08:00 | Local time, written `HH:MM-HH:MM` in 24-hour form |
| Mute this account | Off | Suppresses alerts for the current account. Choose one account first, not All accounts |

Desktop notifications need a Linux desktop with a notification daemon, and alerts while poste is closed need the background service. [BACKGROUND_SYNC.md](BACKGROUND_SYNC.md#notifications) has the details.

### Composing

| Setting | Default | What it does |
| --- | --- | --- |
| Undo-send delay | 10 sec | How long `z` can cancel a message after you confirm sending. 0 to 30 seconds |
| Vim composer bindings | Off | Edit drafts with Vim keys. Starts in Insert mode |
| External editor | from environment | The command `Alt+E` runs, such as `nvim` or `code -w`. Empty uses `$VISUAL`, then `$EDITOR`, then `vi` |
| Underline misspelled words | On | Checks the message body after a pause in typing. Needs `aspell` or `hunspell` |
| Sync drafts with mail provider | On | Keeps drafts in your provider's Drafts mailbox too, so other mail apps see them |
| Sending accounts & signatures | | Opens the account picker |

[COMPOSING.md](COMPOSING.md) covers each of these.

### Dictation

| Setting | Default | What it does |
| --- | --- | --- |
| Dictation mode | Hold Space | `Hold Space`, `Alt+D toggle` or `Off` |
| Hold delay | 500 ms | How long Space must be held before recording starts. 200 to 1500 milliseconds |
| Dictation timeout | 120 sec | How long poste waits for the transcript after you stop recording. 15 to 300 seconds |
| Voxtype model | Voxtype config | A model name already installed with Voxtype. Empty uses the daemon's configuration |

See [COMPOSING.md](COMPOSING.md#dictation).

## Themes

Press `T` to open the theme picker. `↑` and `↓` preview a theme on your own mail, `Enter` saves it and `Esc` puts the old one back.

| ID | Name | |
| --- | --- | --- |
| `poste` | Poste | default |
| `tokyo-night` | Tokyo Night | |
| `tokyo-storm` | Tokyo Night Storm | |
| `tokyo-moon` | Tokyo Night Moon | |
| `tokyo-day` | Tokyo Night Day | light |
| `dracula` | Dracula | |
| `catppuccin-mocha` | Catppuccin Mocha | |
| `catppuccin-macchiato` | Catppuccin Macchiato | |
| `catppuccin-frappe` | Catppuccin Frappé | |
| `catppuccin-latte` | Catppuccin Latte | light |
| `gruvbox-dark` | Gruvbox Dark | |
| `gruvbox-light` | Gruvbox Light | light |
| `nord` | Nord | |
| `one-dark` | One Dark | |
| `solarized-dark` | Solarized Dark | |
| `solarized-light` | Solarized Light | light |

From the command line:

```sh
poste --list-themes       # IDs and names
poste --theme dracula     # use a theme for this launch
```

`--theme` also accepts `catppuccin` for Catppuccin Mocha, `gruvbox` for Gruvbox Dark and `tokyonight` for Tokyo Night.

`--theme` does not save the theme by itself. If you change any setting during that session, though, poste writes the preferences file with the theme you launched with.

Each theme assigns its own color to sender names, unread markers, links, stars, labels, focus and warnings. The original HTML view is repainted in the active theme's background and text color too.

## Hide email addresses

For streaming or screen sharing. It is off by default. Turn it on under Appearance, or search for it in `Ctrl+K`, including while you compose.

When it is on, poste masks account, sender and recipient addresses everywhere it draws them: the account picker, the message list, message text, search and the composer. It also drops your address from the window title. The setting stays on across messages, accounts and restarts.

Links in HTML mail lose their hover destination and stop answering clicks, since either could reveal a `mailto` address. `Alt` and a link's key still opens it.

It also hides image previews and the original HTML view, because poste cannot mask an address inside a picture. Your saved image settings are untouched. Desktop notifications become generic, with no sender, subject or body.

Know what it does not do:

- It changes the display. Stored mail and the recipients a message is sent to are unchanged. One thing you write does change: a reply started while it is on quotes the sender by name, without their address.
- Names and message content stay visible. This is not a mode for hiding what your mail says.
- `y` copies the message as stored, addresses included. Text you select with the mouse is copied as drawn, with the masks.
- Anything another application shows is not masked.
