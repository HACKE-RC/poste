# Command line

`poste` with no arguments opens your mail. The flags below start it differently or do one job and exit.

## Table of contents

- [Flags](#flags)
- [One command per run](#one-command-per-run)
- [Environment variables](#environment-variables)
- [Installing](#installing)
- [Updating](#updating)
- [Uninstalling](#uninstalling)

## Flags

### Starting poste

| Flag | What it does |
| --- | --- |
| none | Opens the account you used last, or your default sender if Settings › Sync & storage › Startup account says so. With no account saved, opens the setup screens |
| `--demo` | Opens sample mail and drafts. No account, no network, and nothing is sent |
| `--onboarding` | Opens the setup walkthrough |
| `--theme ID` | Uses a theme for this launch. See [SETTINGS.md](SETTINGS.md#themes) |

These three combine, so `poste --demo --theme nord` works.

### Accounts

| Flag | What it does |
| --- | --- |
| `--google-client FILE` | Imports a Google OAuth client of type Desktop app, for `--add-google` |
| `--add-google` | Signs in to a Gmail mailbox in your browser |
| `--add-fastmail` | Signs in to a Fastmail mailbox in your browser |
| `--microsoft-client-id ID` | Saves your Microsoft Application (client) ID |
| `--microsoft-tenant ID` | Saves a Directory (tenant) ID, or `common`, `consumers` or `organizations` |
| `--add-microsoft` | Signs in to a Microsoft mailbox with a device code |
| `--logout` | Removes the active account and its saved credentials |

Most accounts are added inside poste. [ACCOUNTS.md](ACCOUNTS.md) explains when you need these.

The active account is the one you last switched to inside poste, or last added or signed in to. It is usually the account poste opens on. With Startup account set to Default sender it can be a different one. `--logout` and `--clear-cache` both act on it without asking, so when it matters, remove the account from the picker instead: `Ctrl+A`, then `x` on its row.

### Background sync

| Flag | What it does |
| --- | --- |
| `--install-background` | Installs and starts the background service |
| `--remove-background` | Stops and removes it |
| `--background-status` | Shows whether it is running, and which build |
| `--background-sync` | Runs the worker in the foreground. The service runs this for you |

See [BACKGROUND_SYNC.md](BACKGROUND_SYNC.md).

### Information and maintenance

| Flag | What it does |
| --- | --- |
| `--version` | Prints the release, Git revision, commit time and Go version |
| `--version-json` | The same as JSON, with the keys `version`, `revision`, `commit_time`, `go_version` and `dirty` |
| `--list-themes` | Prints theme IDs and names |
| `--clear-cache` | Removes cached mail for the active account. Credentials and drafts stay |
| `--update` | Builds and installs a local checkout. See [Updating](#updating) |
| `--source PATH` | With `--update`, the checkout to build |

```
$ poste --version
poste 0.15.4 (revision 6bad0f47f648...; commit 2026-12-08T12:12:40Z; go1.26.5)
```

A build from a checkout with uncommitted changes says `dirty` after the revision.

### Used by poste itself

`--notification-listen`, `--open-message` and `--resume` are how poste talks to itself: a notification that waits to be clicked, the click that opens a message, and a terminal bringing poste back after a restart. You do not type them.

## One command per run

poste runs one command flag per invocation. If you pass several, one of them runs and the others are ignored without a warning. For example, this saves the client ID and does not sign in:

```sh
poste --microsoft-client-id YOUR_ID --add-microsoft   # saves the ID, then exits
```

Run them as two commands. The one exception is `--microsoft-tenant`, which combines with `--microsoft-client-id` or `--add-microsoft`.

Errors go to standard error and the exit status is 1. An unknown flag, or a flag missing its value, prints the usage and exits with 2.

## Environment variables

| Variable | Effect |
| --- | --- |
| `POSTE_NO_IMAGES` | Any value, `0` included, turns off pictures: inline images, the original HTML design and PDF page images. It also turns off what the next row does |
| `POSTE_NO_TEXT_SIZING` | Any value turns off larger subjects and Devanagari shaping in Kitty |
| `POSTE_MICROSOFT_CLIENT_ID` | Overrides the saved Microsoft client ID |
| `POSTE_MICROSOFT_TENANT` | Overrides the saved Microsoft tenant |
| `VISUAL`, `EDITOR` | The editor `Alt+E` opens when Settings › Composing › External editor is empty |
| `XDG_CONFIG_HOME`, `XDG_CACHE_HOME` | On Linux, where the `poste` config and cache directories go |

poste also reads a few variables your terminal sets, to learn what the terminal can do: `TERM`, `TERM_PROGRAM`, `KITTY_WINDOW_ID`, `TMUX`, `SSH_TTY`, `SSH_CONNECTION` and `OSC7577_TOKEN`. [TERMINALS.md](TERMINALS.md) says what each is for.

## Installing

```sh
curl -fsSL https://hacke-rc.github.io/poste/install.sh | sh
```

The script:

1. Picks the archive for your system: Linux or macOS, amd64 or arm64.
2. Downloads it and the release's `SHA256SUMS` from GitHub.
3. Stops with `checksum mismatch` and installs nothing if the archive does not match.
4. Puts `poste` in `~/.local/bin`, replacing an older one in a single rename. An interrupted install leaves the old binary in place.
5. Restarts background sync if it was running.

It needs `curl`, and `sha256sum` or `shasum`. `wget` works in place of `curl` when you set `POSTE_VERSION`. If `~/.local/bin` is not on your `PATH`, it prints the line to add.

| Variable | Effect |
| --- | --- |
| `POSTE_VERSION` | Install this release instead of the latest, such as `0.15.4` |
| `POSTE_INSTALL_DIR` | Install here instead of `~/.local/bin` |
| `POSTE_DOWNLOAD_BASE` | Download from this URL instead of GitHub. It must hold the archives, `SHA256SUMS` and a `VERSION` file |

```sh
curl -fsSL https://hacke-rc.github.io/poste/install.sh | POSTE_VERSION=0.15.4 sh
```

The other ways to install:

```sh
go install github.com/hacke-rc/poste@latest     # needs Go 1.26.5 or newer; installs to ~/go/bin by default

git clone https://github.com/hacke-rc/poste     # from source
cd poste && make install                        # builds and installs to ~/.local/bin
```

## Updating

How you update depends on how you installed.

| Installed with | Update with |
| --- | --- |
| The install script | The install script again |
| `go install` | `go install github.com/hacke-rc/poste@latest` again |
| A checkout | `git pull`, then `poste --update` |

Open poste windows keep running the old build until you restart them. After `go install`, restart background sync yourself with `systemctl --user restart poste-sync.service`. The other two do it for you.

### poste --update

`poste --update` builds a checkout on your machine and installs the result to `~/.local/bin/poste`. `make install` in a checkout runs the same thing.

It never runs Git. It does not fetch, pull or switch branches. You decide what is checked out, and it builds that.

Which checkout it builds:

1. The one named with `--source PATH`.
2. Otherwise, the checkout it installed from last time.
3. Otherwise, the current directory, if that is a poste checkout.

The saved checkout wins over the current directory on purpose, so running `poste --update` inside some other clone cannot replace your installation by accident. To switch checkouts, pass `--source` once.

What it does, in order:

1. Builds to a temporary file next to the installed binary. If the build fails, the installed version is untouched.
2. Runs the new binary and checks that it reports the revision it was built from.
3. Swaps it in with one rename, and keeps the previous binary until the update is confirmed.
4. If background sync was running, restarts it and confirms the running process is the new build.
5. If that restart fails, or the install record cannot be saved, puts the previous binary back and restarts the service on it.

It then prints the installed build and whether the service was restarted.

`--update` stops without changing anything when another update is in progress, when `~/.local/bin/poste` is a symlink or a directory, or when the background service runs a binary at some other path.

After a release install or `go install` there is no saved checkout. Outside a checkout, `poste --update` then tells you to run the installer again.

## Uninstalling

```sh
poste --remove-background     # if you installed background sync
rm ~/.local/bin/poste
```

That removes the program. Your accounts, drafts and cached mail are separate. [PRIVACY.md](PRIVACY.md#removing-your-data) lists what to delete and in which order.
