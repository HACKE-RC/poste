# Local data and privacy

What poste stores, where, what leaves your machine, and how to remove all of it.

The short version: poste talks to your mail provider and to nobody else. There is no poste server, no account with us, no analytics and no update check. Your mail is cached in plain files that only your user can read, and your passwords are in the system keyring.

## Table of contents

- [What goes over the network](#what-goes-over-the-network)
- [Where files live](#where-files-live)
- [What is in the config directory](#what-is-in-the-config-directory)
- [What is in the cache](#what-is-in-the-cache)
- [Things that can show your mail to others](#things-that-can-show-your-mail-to-others)
- [Removing your data](#removing-your-data)

## What goes over the network

| Connection | When |
| --- | --- |
| Your provider's IMAP and SMTP servers, over TLS | Reading and sending mail |
| `graph.microsoft.com` | Reading and sending Outlook mail |
| `accounts.google.com`, `oauth2.googleapis.com`, `openidconnect.googleapis.com` | Gmail browser sign-in, if you use it |
| `api.fastmail.com` | Fastmail browser sign-in, if you use it |
| `login.microsoftonline.com` | Outlook sign-in |
| `outlook.office.com` | Uploading an Outlook attachment of 3 MiB or more |
| Image hosts named in a message | Only when you view that message in [the original design](READING.md#the-original-design) |

That is the whole list. poste does not check for updates. You update it yourself, by running the installer again or by building a checkout with `poste --update`.

Things to know:

- TLS 1.2 is the minimum, and certificates are verified. The single exception is Proton Mail Bridge on `127.0.0.1`, which signs its own certificate.
- poste refuses to send a password over a connection that is not encrypted.
- Signing in checks your credentials and sends no mail. Nothing is sent until you confirm a message in the composer.
- Reading a message as text loads nothing from the network. Remote images load only in the original design view, and the sender's image host then learns your IP address and when you opened the message. [READING.md](READING.md#what-the-browser-may-do) has the rules poste applies.
- Links open in your browser only when you click one or press its key.

## Where files live

| What | Linux | macOS |
| --- | --- | --- |
| Settings, accounts, drafts | `~/.config/poste` | `~/Library/Application Support/poste` |
| Cached mail | `~/.cache/poste` | `~/Library/Caches/poste` |
| Saved attachments | `~/Downloads/poste` | `~/Downloads/poste` |
| Passwords and tokens | Secret Service keyring | Keychain |
| The background service | `~/.config/systemd/user/poste-sync.service` | |
| The background service's socket and lock | `/run/user/<uid>/poste-startup` | |
| A lock held while updating | `.poste-update.lock`, beside the binary | The same |

On Linux, `XDG_CONFIG_HOME` and `XDG_CACHE_HOME` move the first two.

poste creates both directories with mode `0700` and its files with `0600`, so other users on the machine cannot read them. If it finds the config directory more open than that, it tightens it. Files are replaced atomically, so a crash does not leave a half-written one.

Nothing here is encrypted by poste. Anything that can read your files as you can read your cached mail and drafts. Disk encryption is what protects them on a lost laptop.

## What is in the config directory

| File | Contents |
| --- | --- |
| `accounts.json` | Your accounts: addresses, providers, server names, display names and signatures. No passwords or tokens |
| `preferences.json` | Settings and theme |
| `compose-*.json` | Drafts and outbox messages, with recipients, text and attached files |
| `operations-*.json` | The journal of mail actions, used for undo and offline work |
| `history-*.json` | The last 30 mail actions, kept for `z` |
| `contacts-*.json` | Addresses for recipient suggestions, up to 500 per account |
| `searches-*.json`, `recent-searches-*.json` | Saved and recent searches |
| `reminder-*.json` | Snoozes and reminders |
| `notifications/` | Which arrivals were already announced |
| `google.json` | Your Google OAuth client ID and client secret, if you imported one |
| `microsoft.json`, `microsoft-tenant` | Your Microsoft client ID and tenant |
| `microsoft-*.db` | An index of Outlook message IDs |
| `installation.json` | What `poste --update` installed, and from which checkout |
| `*.lock`, `*.job-lock`, `*.record-lock` | Empty lock files that keep poste and the background service from writing at once |

Files that belong to one account carry a hash of its address in the name, not the address.

Drafts hold attachments in full, so this directory can grow. A message stays in the outbox as a receipt after it is sent until you remove it with `x`.

## What is in the cache

Each account has a directory under the cache directory, named by a hash of its address.

| File | Contents |
| --- | --- |
| `folders.json` | The mailbox list |
| `page-*.json` | Message lists: senders, subjects, dates |
| `letter-*.json` | Messages you opened or synced, with their attachments |
| `thread-*.json` | Conversation headers |
| `remote-images-*.json` | Remote images downloaded for the original design view |
| `unread.json` | Unread counts |

Beside each account's directory sits a small `<hash>.projection-floor` file. It holds one timestamp, which the journal of mail actions uses, and clearing the cache leaves it.

The cache has a budget of 128 MiB per account, which you can set from 32 to 1024 under Settings › Sync & storage. Past the budget, or past 4,096 files, poste deletes the oldest files first. It keeps the mailbox list and, on every provider but Outlook, the first page of the Inbox, so the app has something to open with.

Temporary files are private and short-lived: a PDF being previewed, the message body while your editor has it, a dictation transcript, and the browser profile for the original design view. poste deletes each when it is done.

## Things that can show your mail to others

A few features put mail details somewhere other than the files above.

| Feature | When | What it exposes |
| --- | --- | --- |
| The window title | Always | The open mailbox, its unread count and your address |
| Desktop notifications | When you turn them on | Sender and subject go to your notification daemon, which may keep a history |
| Background service log | When the service is installed | Account addresses, in the systemd journal |
| Terminal resume | In terminals that support it | Your address, the open mailbox's name and the open message's provider IDs, handed to the terminal |
| The original design view | When you open a message in it | Your IP address, to the image hosts in that message |
| Saved attachments | When you save them | Files in `~/Downloads/poste`, which poste never deletes |

[Hide email addresses](SETTINGS.md#hide-email-addresses) masks addresses on screen, makes notifications generic and drops the address from the window title and the resume command. It is meant for streaming and screen sharing.

`poste --demo` uses sample mail, touches no account and sends nothing. Settings you change in the demo are saved, since they are your settings.

## Removing your data

### One account

1. In poste, press `,`, open Sync & storage and choose Clear this account's disk cache. This deletes the account's cached mail.
2. Press `Ctrl+A`, highlight the account and press `x`. This deletes its passwords and tokens from the keyring and removes it from `accounts.json`.

From a shell, `poste --clear-cache` and `poste --logout` do the same for the active account, which is the one you last switched to or signed in to.

Everything else of the account's stays in the config directory: drafts, the journal and undo history, contacts, searches, reminders and, for Outlook, the message index. Their file names carry a hash, not the address, so the practical way to remove them is to remove everything.

### Everything

1. Remove each account as above, so its credentials leave the keyring. Deleting files does not touch the keyring.
2. Remove the background service, then the files:

```sh
poste --remove-background
rm -rf ~/.config/poste ~/.cache/poste        # Linux
rm -rf ~/Library/Application\ Support/poste ~/Library/Caches/poste   # macOS
rm -rf ~/Downloads/poste                      # attachments you saved, if you no longer want them
rm ~/.local/bin/poste
```

If you already deleted the files, look for entries named `poste`, `poste-smtp`, `poste-google`, `poste-fastmail` and `poste-microsoft` in your keyring manager and delete them there.

App passwords and OAuth grants also exist at your provider. Revoke them in your Google, Microsoft, Apple, Fastmail or Yahoo account settings to cut off access for good.
