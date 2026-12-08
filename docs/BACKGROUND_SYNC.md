# Background sync

An optional service that keeps working while poste is closed. It downloads recent mail so the inbox opens ready, syncs the changes you made offline, and can raise a desktop notification when mail arrives.

It needs Linux with systemd. poste works without it, and on macOS you run poste without it.

## Table of contents

- [Installing and removing](#installing-and-removing)
- [What it does](#what-it-does)
- [How it hears about new mail](#how-it-hears-about-new-mail)
- [Status and logs](#status-and-logs)
- [Notifications](#notifications)
- [The service unit](#the-service-unit)

## Installing and removing

```sh
poste --install-background   # write the service, enable it and start it
poste --background-status    # is it running, and which build
poste --remove-background    # stop it and remove the service
```

Settings › Sync & storage › Background mail sync does the same from inside poste.

Things to know:

- It is a systemd user service named `poste-sync.service`. There is no root access involved.
- The service runs the same `poste` binary with `--background-sync`. It records the path of the binary that installed it, so if you move poste, install the service again.
- It starts with your login session. poste does not turn on lingering, so the service stops when you log out. `loginctl enable-linger` changes that if you want mail fetched on a machine nobody is logged in to.
- Removing the service leaves cached mail on disk.

## What it does

For every account you have saved:

- **Downloads the newest 60 Inbox messages**, skipping any it already has. On IMAP accounts, messages over 8 MiB are left to download when you open them.
- **Replays queued actions.** Stars, read marks, moves and labels you made offline reach the provider.
- **Sends mail you queued until online.** It first checks that the provider answers, so nothing is tried while the machine is offline. A message that hits a network error or a temporary refusal goes back to waiting and is tried again on a later pass. See [COMPOSING.md](COMPOSING.md#offline). It never sends a message that was still in its undo-send wait, or one whose delivery was uncertain.
- **Syncs drafts**, when draft sync is on.
- **Refreshes unread counts.**
- **Checks snoozes and reminders** every 15 seconds.

Downloading never marks mail read. The worker honors the cache budget you set per account, and spends at most 48 MiB or half that budget on one pass, whichever is smaller. Outlook's message list carries no sizes, so the 8 MiB limit does not apply there and a pass can run over its cap by one message.

Accounts you add or remove are picked up within 30 seconds. You do not restart the service.

When you start poste on Linux, a running service also hands it a freshly fetched first page of the Inbox, so new mail is on screen before poste has finished signing in by itself. If the service is not running or does not answer within 1.5 seconds, poste connects directly as usual.

## How it hears about new mail

| Provider | How |
| --- | --- |
| Gmail, iCloud, Fastmail, Yahoo, Proton, other IMAP | The server pushes over IMAP IDLE. poste also checks every 20 minutes regardless |
| Outlook | Checked once a minute |

Microsoft's push needs a server that Microsoft can reach from the internet. poste has no server, so it polls.

Some servers end a session after about a day, so poste replaces its connection every 20 hours. When a connection fails it retries after one second, then doubles the wait up to five minutes.

## Status and logs

```
$ poste --background-status
Background mail sync: active (running)
PID: 18894
Executable: /home/you/.local/bin/poste
Build: poste v0.15.4 (revision 6bad0f47...; commit 2026-12-08T12:12:40Z; go1.26.5)
Reported version: poste 0.15.4 (revision 6bad0f47...; commit 2026-12-08T12:12:40Z; go1.26.5)
```

`Build` describes the process that is running, not the file on disk. After an update the two can differ until the service restarts, and this is where you see it. When no service is installed the command prints `Background mail sync: not installed`.

The log is in the journal:

```sh
journalctl --user -u poste-sync.service -f
```

After each connect the worker writes one line per account with how many messages were recent, already cached, fetched, skipped and failed. Later passes write the line only when something was fetched or failed. The lines include your account addresses, so read a log before you paste it somewhere.

To stop the service for now without removing it:

```sh
systemctl --user stop poste-sync.service
```

On a stop the worker finishes the step it is in and skips the rest. It exits within ten seconds even if that step is not done, and a send cut off this way shows as uncertain afterwards.

## Notifications

Desktop notifications are off by default. Turn them on under Settings › Notifications. They need a Linux desktop with a notification daemon. There is no macOS backend yet.

### When you get one

- The background service checks after every Inbox sync. An open poste checks whenever it loads the first page of an Inbox. The two share a record of what was announced, so you get one alert, not two.
- Without the service, alerts only come while poste is open and showing an Inbox.
- The first check of an Inbox announces nothing. It only notes what is already there.
- After that, each unread message newer than the last check is announced once.

### What it says

One new message shows the sender as the title and the subject as the text. Several show a count. The text of a message is never included.

With [Hide email addresses](SETTINGS.md#hide-email-addresses) on, a notification says only that there is new mail.

### Clicking it

The notification carries an Open in Poste action. If poste is running, it opens the message there, once you are out of the composer or a setup screen. If not, poste starts in a new terminal window with the message open. It uses the first of these it finds: `x-terminal-emulator`, `kitty`, `foot`, `wezterm`, `gnome-terminal`, `konsole`, `alacritty`, `xterm`.

The action works once, for 24 hours.

### Quiet hours, mute and sound

| Setting | What it does |
| --- | --- |
| Quiet hours | No alerts inside the window. The default window is 22:00 to 08:00, and it may cross midnight |
| Mute this account | No alerts for one account |
| Notification sound | Asks your notification daemon to play its new-mail sound. poste plays nothing itself |

Quiet hours and mute are judged when poste checks for new mail, not by when the mail arrived. Mail first seen during quiet hours, or on a muted account, is not announced later. It is in your inbox when you look. Mail that arrived during quiet hours but is first seen after they end, because the machine was asleep or nothing was running, is announced then.

Snoozes and reminders use the same notifications. A reminder that comes due while alerts are silenced is kept, and delivered once they are allowed again.

### Inside poste

Separately from desktop notifications, poste shows a small notice in the corner of the mail screen when new mail reaches the Inbox you have open. Click it to open the message. When several arrive together the notice gives the count, and a click only dismisses it. Quiet hours and mute do not apply to these notices. They are on by default, and Settings › Notifications › New-mail toasts turns them off.

## The service unit

`poste --install-background` writes this file to `~/.config/systemd/user/poste-sync.service`:

```ini
[Unit]
Description=Poste background mail sync

[Service]
Type=simple
ExecStart="/home/you/.local/bin/poste" --background-sync
Restart=on-failure
RestartSec=15
TimeoutStopSec=45
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
UMask=0077

[Install]
WantedBy=default.target
```

The service cannot gain privileges, has its own `/tmp`, and sees `/usr` and `/etc` read-only. If it crashes, systemd starts it again after 15 seconds. A clean stop is not restarted.

Only one worker runs at a time. A second `poste --background-sync` exits with `startup broker already running`.

The worker signs in with the credentials in your keyring. If the keyring is locked when the service starts, it waits up to 30 seconds, then retries with the same backoff as a failed connection. See [ACCOUNTS.md](ACCOUNTS.md#the-keyring).

After updating poste, the service has to restart to run the new build. The install script and `poste --update` restart it for you when it is running. After `go install`, restart it yourself. See [CLI.md](CLI.md#updating).
