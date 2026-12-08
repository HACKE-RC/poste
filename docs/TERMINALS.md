# Terminals and platforms

poste runs in any modern terminal on Linux and macOS. Some features need more from the terminal or the system. This page says which.

## Table of contents

- [What needs what](#what-needs-what)
- [Kitty and Ghostty](#kitty-and-ghostty)
- [tmux](#tmux)
- [SSH](#ssh)
- [The mouse and your terminal's selection](#the-mouse-and-your-terminals-selection)
- [Keys some terminals do not report](#keys-some-terminals-do-not-report)
- [Larger subjects and Hindi text in Kitty](#larger-subjects-and-hindi-text-in-kitty)
- [Window title, status and resume](#window-title-status-and-resume)
- [Linux and macOS](#linux-and-macos)

## What needs what

| Feature | Needs |
| --- | --- |
| Reading, writing, search, offline work | Any terminal of 60 by 18 cells or more |
| All three panes | 110 columns |
| Inline images, the original HTML design, PDF page images | Kitty or Ghostty, outside tmux |
| The original HTML design | Also Chromium or Chrome |
| Animated and color-managed images | Also `kitten` on your `PATH` |
| PDF previews | Poppler: `pdfinfo` and `pdftotext`, plus `pdftoppm` for page images |
| Larger subject line, shaped Devanagari | Kitty 0.40 or newer |
| Copying over SSH | A terminal that accepts OSC 52 |
| A link's destination on hover | A terminal with OSC 8 hyperlinks. Clicking a link works in any terminal |
| `Shift+Enter` to send, hold Space to dictate | The Kitty keyboard protocol |
| Spell check | `aspell` or `hunspell` |
| Dictation | [Voxtype](https://voxtype.io) 0.5.5 or newer |

Nothing in this table is required. Without a feature's needs, poste leaves the feature out and says why when you ask for it. Spell check is the exception: with no checker installed nothing is underlined, and poste does not mention it.

## Kitty and Ghostty

poste draws pictures with the Kitty graphics protocol, which Kitty and Ghostty implement. It decides from the environment:

- `TERM` is `xterm-kitty`, or `KITTY_WINDOW_ID` is set
- or `TERM` is `xterm-ghostty`, or `TERM_PROGRAM` is `ghostty`
- and `TMUX` is not set

To turn pictures off, start poste with `POSTE_NO_IMAGES=1`. That disables inline images, the original HTML design and PDF page images, and with them the larger subject line and Devanagari shaping. Any value counts, `0` included. Settings › Reading › Image rendering is narrower. It turns off inline images and the pictures in the attachment browser, and leaves the original HTML design alone.

Most images poste draws by itself. Animated images and images with a color profile go through Kitty's `kitten icat`, so those need `kitten` installed even in Ghostty.

## tmux

poste works inside tmux with these differences:

- No pictures. When `TMUX` is set, poste turns off images, the original HTML design and PDF page images. PDFs still preview as text.
- No larger subject line or Devanagari shaping.
- Copying over SSH needs `set -g set-clipboard on` in your tmux configuration, so tmux lets poste set the clipboard.

## SSH

poste runs well over SSH. Two things change.

**Copying.** When `SSH_TTY` or `SSH_CONNECTION` is set, poste sends copied text to your terminal with OSC 52 instead of using a clipboard on the remote machine. The text lands on the clipboard of the computer you are sitting at. Your terminal has to allow OSC 52.

The status reads `Sent to terminal clipboard`, not `Copied`. Terminals do not confirm that they accepted the text, so poste does not claim it.

Locally, poste uses the desktop clipboard, through `wl-copy`, `xclip` or `xsel` on Linux and `pbcopy` on macOS. If none is installed it falls back to OSC 52.

**Opening things.** Links, saved attachments and the browser poste opens for sign-in all belong to the remote machine. Outlook's device code works from any browser, so enter it at `microsoft.com/devicelogin` on your own computer. Gmail and Fastmail browser sign-in call back to the machine poste runs on, so over SSH use an app password.

## The mouse and your terminal's selection

poste asks the terminal for mouse events, which is how clicks, the wheel, hover previews and drag-to-copy work.

That takes over the terminal's own text selection. To use it anyway, hold the modifier your terminal reserves for this. In most terminals it is `Shift`.

## Keys some terminals do not report

Older terminal protocols cannot tell some keys apart. `Tab` and `Ctrl+I` are the same byte, and so are `Enter` and `Shift+Enter`. Terminals with the Kitty keyboard protocol report them separately, along with key releases. Kitty, Ghostty and foot do.

| Key | Without the protocol |
| --- | --- |
| `Shift+Enter`, `Ctrl+Enter` to send | Use `Ctrl+X` |
| `Ctrl+I` to indent | Acts as `Tab` |
| Hold Space to dictate | On Linux poste reads the key state from `/dev/input`, if your user may read it. Otherwise use `Alt+D`. See [COMPOSING.md](COMPOSING.md#hold-space-needs-key-releases) |

## Larger subjects and Hindi text in Kitty

Kitty 0.40 and newer has a [text sizing protocol](https://sw.kovidgoyal.net/kitty/text-sizing-protocol/). poste uses it for two things:

- The subject of the open message is drawn larger, when the reader is at least 50 columns wide and the window at least 24 rows tall.
- Devanagari is shaped with extra horizontal room so conjuncts are not squeezed into single cells.

For Hindi, also tell Kitty which font to use for the script in `kitty.conf`:

```conf
symbol_map U+0900-U+097F Noto Sans Devanagari
```

The extra room only changes what is drawn. Selecting Hindi text copies the original characters.

This needs Kitty itself, with `kitty` on your `PATH`, outside tmux. Ghostty is not included. `POSTE_NO_TEXT_SIZING=1` turns it off, and so does `POSTE_NO_IMAGES`.

## Window title, status and resume

**Title.** poste sets the window title to the open mailbox, its unread count and the account, such as `Inbox (3) · poste · you@example.com`. While it is busy it also shows the terminal's progress indicator, in terminals that have one.

**Status.** In terminals that support the [Program Status Protocol](https://www.superlogical.com/rex/docs/build/program-status) (OSC 7501), poste reports what it is doing:

| State | When |
| --- | --- |
| Working | Updating mail, or sending |
| Blocked | Waiting on you: a send or draft prompt, or a sign-in that needs attention |
| Idle | Otherwise |

**Resume.** Terminals that support the [Program Resume Protocol](https://www.superlogical.com/rex/docs/build/program-resume) (OSC 7577) set `OSC7577_TOKEN`. poste then tells the terminal how to bring it back after a restart: the same account and, if one is open, the same message.

- The command is `poste --resume` followed by an encoded value. It holds the account's address, the mailbox name and the message's provider IDs. It never holds a subject or any message text.
- With Hide email addresses on, or in All accounts, the command is plain `poste`.
- Text you were writing is not in the command. It comes back as a draft, because drafts autosave.
- Quitting poste withdraws the command, so a poste you closed stays closed.
- Without the token, poste sends nothing.

## Linux and macOS

| | Linux | macOS |
| --- | --- | --- |
| Reading, writing, search, offline work | Yes | Yes |
| Images and the original HTML design | Kitty, Ghostty | Kitty, Ghostty |
| Credentials | Secret Service keyring | Keychain |
| [Background sync](BACKGROUND_SYNC.md) | With systemd | No |
| Desktop notifications | Yes | No |
| Opening links from the reader | Yes, with `xdg-open` | Yes, with `open` |
| Hold Space in any terminal | Yes, with read access to `/dev/input` | Only in terminals that report key releases |
| Config directory | `~/.config/poste`, or under `XDG_CONFIG_HOME` | `~/Library/Application Support/poste` |
| Cache directory | `~/.cache/poste`, or under `XDG_CACHE_HOME` | `~/Library/Caches/poste` |

poste is developed on Linux, and the test suite runs there. On macOS, continuous integration builds and vets every commit but does not run the tests.

Windows is not supported.
