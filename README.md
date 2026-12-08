# poste

<p align="center">
  <img src="docs/images/inbox.png" width="860" alt="poste in a terminal: mailboxes on the left, the message list in the middle and an open email on the right">
</p>

A quieter email client for the terminal. Read and answer mail from every account you have in one place: Gmail, Outlook, iCloud, Fastmail, Yahoo, Proton Mail and any IMAP server.

poste connects straight to your provider. There is no poste server, no proxy and no analytics, and cached mail stays on your machine.

[Website](https://hacke-rc.github.io/poste/) · [Try it in your browser](https://hacke-rc.github.io/poste/try/) · [Documentation](#documentation)

## Features

- Mailboxes, messages and a reader side by side, for one account or all of them in a combined inbox
- HTML mail drawn as text in your theme's colors, with headings, lists, tables, quotes and numbered links. Plain-text mail written in Markdown gets the same treatment
- Works offline: cached mail opens and searches without a connection, and archive, star, move and trash sync when you are back
- `z` undoes the last action, and a sent message waits ten seconds before it leaves
- A command palette on `Ctrl+K` that finds every action and setting by name and shows its shortcut
- Search in your provider's own syntax, with matches from cached mail while you type
- Whole conversations as a tree of replies, on Gmail and Outlook
- A composer with autosaved drafts that sync to your provider, attachments, optional Vim keys, your own editor and voice dictation
- Previews for text and PDF attachments. Kitty and Ghostty add images and the sender's original HTML design
- Optional background sync on Linux, with IMAP push and desktop notifications
- Sixteen themes, four of them light
- The mouse works too: click, scroll, and drag to copy, even over SSH

<p align="center">
  <img src="docs/images/search.png" width="49%" alt="The search popup with suggestions and matches from cached mail">
  <img src="docs/images/conversation.png" width="49%" alt="A conversation shown as a tree of replies above the open message">
</p>

## Install

Linux and macOS, on amd64 and arm64:

```sh
curl -fsSL https://hacke-rc.github.io/poste/install.sh | sh
```

The script downloads the latest [release](https://github.com/hacke-rc/poste/releases), checks it against the release's `SHA256SUMS` and installs `poste` to `~/.local/bin`. Run it again to update.

With Go 1.26.5 or newer:

```sh
go install github.com/hacke-rc/poste@latest
```

From source:

```sh
git clone https://github.com/hacke-rc/poste && cd poste && make install
```

Windows is not supported.

## Usage

### Quick start

```sh
poste --demo   # sample mail and drafts; no account, nothing is sent
poste          # connect an account, or open the one you used last
```

To try it without installing anything, run `go run github.com/hacke-rc/poste@latest --demo` or open the [browser demo](https://hacke-rc.github.io/poste/try/).

### Connect an account

Run `poste` and pick your provider. Later, `Ctrl+A` then `+` adds another.

| Provider | How you sign in |
| --- | --- |
| Gmail | An app password |
| Outlook, Hotmail, Microsoft 365 | Your browser, after registering an app with Microsoft once |
| iCloud Mail | An app-specific password |
| Fastmail | An app password |
| Yahoo Mail | An app password |
| Proton Mail | The Bridge password, with Proton Mail Bridge running |
| Other IMAP server | Server names and a password |

Passwords and tokens go to your system keyring, never to a file. [docs/ACCOUNTS.md](docs/ACCOUNTS.md) has the steps for each provider.

### Keys

| Key | Action |
| --- | --- |
| `j` / `k` | Move in the focused pane |
| `Tab` | Switch between mailboxes, messages and the reader |
| `Enter` | Open the message and mark it read |
| `c` / `r` / `f` | New message, reply, forward |
| `e` / `#` | Archive, move to Trash |
| `s` / `u` | Star, mark read or unread |
| `Space` / `V` | Select one message, select a range |
| `z` | Undo |
| `/` | Search mail, or find text in the open message |
| `t` | Open the whole conversation |
| `a` | Browse attachments |
| `Ctrl+A` | Switch or add accounts |
| `,` | Settings |
| `Ctrl+K` | Command palette |
| `?` | Keyboard guide |
| `q` | Quit |

[docs/KEYS.md](docs/KEYS.md) lists all of them.

### Command line

```sh
poste --demo                 # explore sample mail
poste --theme dracula        # use a theme for this launch
poste --list-themes          # list theme IDs
poste --install-background   # install and start background mail sync (Linux)
poste --background-status    # show whether background sync is running
poste --logout               # remove the active account and its saved credentials
poste --clear-cache          # remove cached mail for the active account
poste --version              # release, Git revision and Go version
```

[docs/CLI.md](docs/CLI.md) covers every flag and environment variable.

## Requirements

- Linux or macOS
- A terminal of at least 60 by 18 cells. From 110 columns you get all three panes
- A system keyring to remember sign-ins

Everything else is optional:

| To get | You need |
| --- | --- |
| Inline images | Kitty or Ghostty, outside tmux |
| The original HTML design | The same, plus Chromium or Chrome |
| PDF previews | Poppler: `pdfinfo`, `pdftotext`, `pdftoppm` |
| Background sync | Linux with systemd |
| Desktop notifications | A Linux desktop with a notification daemon |
| Spell check | `aspell` or `hunspell` |
| Voice dictation | [Voxtype](https://voxtype.io) |

[docs/TERMINALS.md](docs/TERMINALS.md) says what works in which terminal, and what differs on macOS.

## Architecture

poste is one Go binary built on [Bubble Tea](https://github.com/charmbracelet/bubbletea). Its main packages:

- `internal/ui`: the terminal interface, from panes and popups to the composer and reader
- `internal/mailbox`: providers, caches, search, MIME and sending. Gmail and other servers speak IMAP and SMTP, and Outlook speaks Microsoft Graph
- `internal/account`: accounts, credentials, preferences, drafts and the journal of mail actions
- `internal/background`: the optional sync worker
- `internal/htmlmail`: sanitizes email HTML and renders the original design in headless Chromium

[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) explains how they fit together.

### Where your data lives

```
~/.config/poste/              settings and state, readable only by you
├── accounts.json             accounts and signatures, no secrets
├── preferences.json          settings and theme
├── compose-*.json            drafts
└── operations-*.json         journal of mail actions

~/.cache/poste/<account>/     cached mail, 128 MiB per account by default
~/Downloads/poste/            attachments you save
system keyring                passwords and OAuth tokens
```

On macOS the first two are `~/Library/Application Support/poste` and `~/Library/Caches/poste`. [docs/PRIVACY.md](docs/PRIVACY.md) has the full list, and what goes over the network.

## Documentation

| Guide | What it covers |
| --- | --- |
| [Accounts](docs/ACCOUNTS.md) | Signing in to each provider, several accounts, the keyring |
| [Reading](docs/READING.md) | The reader, HTML mail, images, attachments, conversations |
| [Organizing](docs/ORGANIZING.md) | Selecting, archiving, labels, undo, snooze, working offline |
| [Search](docs/SEARCH.md) | Search syntax for each provider, saved searches, offline search |
| [Composing](docs/COMPOSING.md) | Writing, drafts, sending, Vim keys, dictation |
| [Keys](docs/KEYS.md) | Every keyboard shortcut |
| [Settings](docs/SETTINGS.md) | Every setting, themes, hiding addresses |
| [Background sync](docs/BACKGROUND_SYNC.md) | The sync service and notifications |
| [Terminals and platforms](docs/TERMINALS.md) | What works in which terminal, tmux, SSH, macOS |
| [Command line](docs/CLI.md) | Flags, environment variables, installing and updating |
| [Local data and privacy](docs/PRIVACY.md) | What is stored where, and what goes over the network |
| [Architecture](docs/ARCHITECTURE.md) | How the code is organized, with measurements |
| [Contributing](docs/CONTRIBUTING.md) | Building, testing, the site, releasing |

## Development

```sh
make build   # ./poste
make test    # gofmt, go test -race ./..., go vet ./...
make hooks   # once per clone: run the checks on every commit
```

See [docs/CONTRIBUTING.md](docs/CONTRIBUTING.md).

## Credits

Built with [Bubble Tea](https://github.com/charmbracelet/bubbletea), Bubbles and Lip Gloss from Charm, with visual inspiration from [Glow](https://github.com/charmbracelet/glow).

Theme colors derive from the official [Tokyo Night](https://github.com/folke/tokyonight.nvim/tree/main/extras/kitty), [Dracula](https://github.com/dracula/kitty), [Catppuccin](https://github.com/catppuccin/kitty/tree/main/themes), [Gruvbox](https://github.com/morhetz/gruvbox), [Nord](https://github.com/nordtheme/nord), [One Dark](https://github.com/joshdick/onedark.vim) and [Solarized](https://github.com/altercation/solarized) palettes, with supporting shades adjusted for mail readability.

## License

MIT. See [LICENSE](LICENSE).
