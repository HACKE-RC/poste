# Accounts

poste talks to your mail provider directly, and you can connect as many accounts as you like. Passwords and tokens are kept in your system keyring. Nothing is stored on a poste server, because there is none.

<p align="center">
  <img src="images/providers.png" width="700" alt="The Add account popup listing Gmail, Microsoft Outlook, iCloud Mail, Fastmail, Yahoo Mail, Proton Mail and Other IMAP server">
</p>

## Table of contents

- [Adding an account](#adding-an-account)
- [Gmail](#gmail)
- [Outlook, Hotmail and Microsoft 365](#outlook-hotmail-and-microsoft-365)
- [iCloud Mail](#icloud-mail)
- [Fastmail](#fastmail)
- [Yahoo Mail](#yahoo-mail)
- [Proton Mail](#proton-mail)
- [Other IMAP servers](#other-imap-servers)
- [What each provider supports](#what-each-provider-supports)
- [The account picker](#the-account-picker)
- [The keyring](#the-keyring)
- [When a connection fails](#when-a-connection-fails)
- [Removing an account](#removing-an-account)
- [The setup walkthrough](#the-setup-walkthrough)

## Adding an account

The first time you run `poste` it walks you through a few preferences and then asks for a provider. After that, press `Ctrl+A` and then `+`.

| Provider | You sign in with |
| --- | --- |
| [Gmail](#gmail) | An app password |
| [Outlook, Hotmail, Microsoft 365](#outlook-hotmail-and-microsoft-365) | Your browser, after registering an app with Microsoft once |
| [iCloud Mail](#icloud-mail) | An app-specific password |
| [Fastmail](#fastmail) | An app password |
| [Yahoo Mail](#yahoo-mail) | An app password |
| [Proton Mail](#proton-mail) | The Bridge password, with Proton Mail Bridge running |
| [Other IMAP server](#other-imap-servers) | Server names and a password |

For these providers poste never asks for the password you use on the provider's website. App passwords are separate codes you create for one program and can revoke at any time. A server of your own may have only one password, and the Other IMAP form takes whatever the server accepts.

The password forms share these keys:

| Key | Action |
| --- | --- |
| `Tab` / `Shift+Tab` | Next or previous field |
| `Enter` | Next field, or connect from the last one |
| `Ctrl+O` | Open the provider's app-password page in your browser. Proton Mail and Other IMAP have no such page |
| `Ctrl+R` | Remember this account or not. It is on by default |
| `Ctrl+P` | Switch provider. What you typed stays |
| `Esc` | Go back |

Adding an account leaves the one you were reading open. `Esc` on the form returns to it.

## Gmail

### App password

1. Turn on 2-Step Verification for your Google account if it is off.
2. Open [Google App Passwords](https://myaccount.google.com/apppasswords), or press `Ctrl+O` on the Gmail form. Create one named `poste` and copy the 16-letter code.
3. In poste, press `Ctrl+A`, `+`, choose Gmail, enter your address and paste the code. Spaces in it are fine.

Google does not offer app passwords to every account. Some Workspace accounts, accounts in Advanced Protection and accounts that sign in with security keys only cannot create one. See [Google's requirements](https://support.google.com/accounts/answer/185833).

### Browser sign-in

If you have your own Google OAuth client of type Desktop app, poste can sign in through your browser. This path starts from the command line:

```sh
poste --google-client /path/to/client_secret.json   # once
poste --add-google                                   # for each mailbox
```

`--add-google` opens your browser, waits up to 15 minutes for you to approve, and saves the account.

Things to know:

- The client file must be a Desktop app client. poste refuses a Web application client.
- poste requests `openid`, `email` and `https://mail.google.com/`, which is the scope Gmail requires for IMAP and SMTP. It uses PKCE and a temporary callback on `127.0.0.1`.
- While your Google Cloud project is in Testing, add your addresses as test users. Google expires refresh tokens after seven days in that mode, so you will sign in again weekly.
- Running `--add-google` for an address already connected with an app password upgrades it in place. The name, signature, cached mail and drafts stay, and poste deletes the app password.
- An account connected this way reconnects from inside poste later. `Alt+P` on that screen switches it to an app password instead.

References: [OAuth for desktop apps](https://developers.google.com/identity/protocols/oauth2/native-app), [Gmail IMAP with OAuth](https://developers.google.com/workspace/gmail/imap/xoauth2-protocol).

## Outlook, Hotmail and Microsoft 365

Microsoft mail uses Microsoft Graph and signs in through your browser. There is no IMAP or SMTP to set up, but poste ships without a Microsoft application ID, so you register one first. It takes a few minutes and you do it once.

### Register an app

1. In the [Microsoft Entra admin center](https://entra.microsoft.com), open App registrations and create a registration. For supported account types, choose accounts in any organizational directory and personal Microsoft accounts.
2. Under Authentication, turn on Allow public client flows and save.
3. Copy the Application (client) ID and give it to poste:

```sh
poste --microsoft-client-id YOUR_APPLICATION_CLIENT_ID
```

There is no client secret. poste asks for the delegated permissions `User.Read`, `Mail.ReadWrite`, `Mail.Send` and `offline_access`. A company tenant may need an administrator to approve them.

If your registration only works in one directory, tell poste which:

```sh
poste --microsoft-tenant YOUR_DIRECTORY_TENANT_ID
```

The tenant can be `common` (the default), `consumers`, `organizations` or a directory ID.

To let an existing single-directory registration accept personal accounts, set `signInAudience` to `AzureADandPersonalMicrosoftAccount` and `api.requestedAccessTokenVersion` to `2` in its manifest.

### Sign in

1. Press `Ctrl+A`, `+`, choose Microsoft Outlook and press `Enter`.
2. poste shows a code and opens `microsoft.com/devicelogin`. `Ctrl+O` opens the page again.
3. Enter the code and approve. poste waits up to 15 minutes.

`poste --add-microsoft` does the same from the command line. It prints the code and waits, but does not open a browser.

### Things to know

- `POSTE_MICROSOFT_CLIENT_ID` and `POSTE_MICROSOFT_TENANT` override the saved values.
- Each account keeps the registration it was authorized with, so changing the client ID later does not break accounts you already added.
- Outlook has folders, not labels. Archive is Outlook's Archive folder, and All folders searches everything, Spam and Trash included.
- An Outlook account may share its address with an account of another provider. Their credentials, cached mail and drafts stay separate, and the account picker shows which is which.

| Error | Fix |
| --- | --- |
| `configure Microsoft once with poste --microsoft-client-id` | Register an app as above |
| `AADSTS7000218` | Turn on Allow public client flows in the registration, save, and sign in again |
| `Microsoft needs your app's Directory (tenant) ID` | Run `poste --microsoft-tenant` with your directory ID |

References: [registering an app](https://learn.microsoft.com/en-us/graph/auth-register-app-v2), [device code sign-in](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-device-code).

## iCloud Mail

1. Sign in at [account.apple.com](https://account.apple.com), open Sign-In and Security, and create an app-specific password. `Ctrl+O` on the iCloud form opens the site.
2. In poste, choose iCloud Mail, enter your `@icloud.com`, `@me.com` or `@mac.com` address and paste the password as Apple shows it, dashes included.

poste connects to `imap.mail.me.com:993` and `smtp.mail.me.com:587`.

## Fastmail

### App password

1. In Fastmail, open Settings › Privacy & Security and create an app password with IMAP and SMTP access. `Ctrl+O` on the Fastmail form opens [the page](https://app.fastmail.com/settings/security/apps).
2. In poste, choose Fastmail, enter your address and paste the password.

Addresses on your own domain work the same way. poste connects to `imap.fastmail.com:993` and `smtp.fastmail.com:465`.

### Browser sign-in

```sh
poste --add-fastmail
```

This opens your browser and waits up to 15 minutes. There is nothing to configure first, because poste registers itself with Fastmail as a public client on each sign-in. It asks for mail and offline access only, and takes the mailbox address from Fastmail's answer.

Fastmail rotates refresh tokens. poste and its background worker take turns renewing, so neither reuses a token the other has replaced. See [Fastmail's OAuth documentation](https://www.fastmail.com/dev/#o-auth-at-fastmail).

## Yahoo Mail

1. Open [Yahoo account security](https://login.yahoo.com/account/security), or press `Ctrl+O` on the Yahoo form, and generate an app password.
2. In poste, choose Yahoo Mail, enter your address and paste the 16-letter code.

poste connects to `imap.mail.yahoo.com:993` and `smtp.mail.yahoo.com:465`.

## Proton Mail

Proton encrypts mail on its servers, so mail programs reach it through [Proton Mail Bridge](https://proton.me/mail/bridge), which runs on your computer.

1. Install Bridge, sign in to it and leave it running.
2. In Bridge, open Mailbox details and copy the Bridge password. It is not your Proton password.
3. In poste, choose Proton Mail, enter your address and paste the Bridge password.

poste connects to Bridge at `127.0.0.1`, port 1143 for IMAP and 1025 for SMTP, with STARTTLS. Bridge signs its own certificate, and poste accepts that for this loopback connection only.

Bridge has to be running whenever poste, or its background sync, reads Proton mail.

## Other IMAP servers

Choose Other IMAP server for any provider that offers IMAP and SMTP, or for a server you run yourself.

| Field | Notes |
| --- | --- |
| Email | Your address |
| IMAP server, port | `imap.example.com`. Port 993 by default. `host:port` in the server field works too |
| IMAP security | `TLS` or `STARTTLS`. `←` and `→` switch |
| IMAP username | Leave empty if it is your email address |
| IMAP password | An app password if your provider has them |
| SMTP server, port | `smtp.example.com`. Port 465 by default |
| SMTP security | `TLS` or `STARTTLS` |
| SMTP username, password | Leave empty to reuse the IMAP ones |

Typing a port picks the matching security for you: 993 and 465 mean TLS, anything else STARTTLS. With the port left empty, STARTTLS uses 143 for IMAP and 587 for SMTP.

Before saving, poste signs in to both servers. It sends no mail to do so.

Things to know:

- There is no unencrypted option. If a server on a STARTTLS port does not offer STARTTLS, poste stops and does not send your password.
- poste requires TLS 1.2 or newer and a certificate your system trusts. A self-signed certificate is refused.
- Moving mail needs the server's `MOVE` or `UIDPLUS` extension. Almost every server has one of them.
- Folder roles come from the server's special-use flags, and failing that from common names such as Sent, Drafts, Trash, Junk and Archive.

## What each provider supports

Every provider reads, searches, sends and works offline. The differences:

| | Gmail | Outlook | iCloud, Fastmail, Yahoo, Proton, other IMAP |
| --- | --- | --- | --- |
| Organizing | Labels | Folders | Folders |
| Conversations (`t`) | Yes | Yes | No |
| Search | Gmail's full syntax | A set of Outlook operators | Text plus seven operators |
| Archive (`e`) | Moves to All mail | Moves to Archive | Moves to the server's Archive folder, if it has one |
| New mail in background sync | Pushed | Checked every minute | Pushed |
| Drafts at the provider | Yes | Yes | Yes, when the server has a Drafts folder |

[SEARCH.md](SEARCH.md#syntax-by-provider) has the search operators for each. [BACKGROUND_SYNC.md](BACKGROUND_SYNC.md) explains push.

## The account picker

`Ctrl+A` opens it. So does a click on your address at the bottom left of the screen.

| Key | Action |
| --- | --- |
| `Enter` | Switch to the account |
| `+` | Add an account |
| `r` | Rename the account |
| `s` | Edit its signature |
| `d` | Make it the default sender |
| `R` | Reconnect it |
| `x` | Remove it |
| `/` | Filter the list |

The list ends with two more rows. All accounts opens every inbox merged into one, described in [ORGANIZING.md](ORGANIZING.md#all-accounts). Add account does what `+` does.

**Name.** A name is a label inside poste. The account picker lists the account under it, with the address beside it. It does not change what recipients see.

**Signature.** One line of up to 2000 characters. poste adds it to every message you start, replies and forwards included, below the standard `-- ` separator. When the composer opens, the cursor sits at the top of the body, above the signature.

**Default sender.** New messages start from the default sender, whichever account you are reading. Replies and forwards start from the account that received the message. With Settings › Sync & storage › Startup account set to Default sender, poste also opens on it.

**In the composer.** `Ctrl+A` there picks the account the message is sent from. See [COMPOSING.md](COMPOSING.md#choosing-the-sender).

### One address, two providers

An Outlook account and one account of any other kind may share an address. Everything about them stays separate, and the picker names the provider beside each.

Two accounts that are not Outlook cannot share an address. Signing in again with a different provider replaces the first account and keeps its name, signature and cached mail.

Two cases stop and ask you to remove the other account first: a change to or from Fastmail, and `--add-google` for an address saved under a provider other than Gmail.

## The keyring

Passwords and OAuth tokens go to the system keyring and nowhere else:

- Linux: the Secret Service, which GNOME Keyring and KWallet provide
- macOS: the Keychain

`accounts.json` in the config directory holds addresses, server names and signatures. It holds no secrets.

If the keyring cannot save, the account still works until you quit, and the status line says `system keyring unavailable; connected for this session only`.

If the keyring is locked, poste waits up to 30 seconds for you to unlock it and then reports `system keyring did not answer; unlock it, then retry`. The limit exists so a locked keyring cannot hang the background worker, which starts at login when nobody is there to answer a prompt.

The entries are filed under these service names, in case you want to inspect or delete them with your keyring's own tools:

| Service | Holds |
| --- | --- |
| `poste` | IMAP and app passwords |
| `poste-smtp` | A separate SMTP password for a custom server |
| `poste-google`, `poste-fastmail`, `poste-microsoft` | OAuth tokens |

## When a connection fails

With a remembered account, poste shows your cached inbox at once and connects in the background. If the connection fails, the mail stays on screen and the status line says why.

| Key | Action |
| --- | --- |
| `R` | Try again |
| `i` | Sign in again. Use this after changing or revoking a password |

`Ctrl+A`, then `R` on an account, reconnects that account. If it is not the one on screen, poste switches to it first.

When a saved password or token is rejected, poste opens the sign-in screen for that provider, with `mail sign-in needs attention` and where to check it. An app password you revoked, or one your provider expired, is the usual cause. `Esc` goes back to cached mail, and poste does not ask again until you press `i` or reconnect. It never interrupts a message you are composing. The status line says so instead.

## Removing an account

`x` in the account picker removes the highlighted account, after asking. `poste --logout` removes the active account, which is the one you last switched to or signed in to. The picker is the surer way to choose.

Both delete the account's keyring entries and its row in `accounts.json`. Cached mail and drafts stay on disk. To remove those too, see [PRIVACY.md](PRIVACY.md#removing-your-data).

`x` refuses while a message you sent from that account in this session is still waiting to go out. Cancel the send first. `--logout` does not check, and neither looks for messages an earlier session left queued until online. Open the outbox with `O` and deal with what is there before you remove an account.

## The setup walkthrough

A first launch with no account opens a five-step walkthrough: a welcome, colors and density, writing preferences, a short practice with the main keys, and the provider list. `Esc` skips straight to sign-in. On the welcome and provider steps, `d` opens the sample inbox.

To see it again, run `poste --onboarding`, or choose Setup walkthrough in `Ctrl+K`. When you already have an account it edits your settings in place, and `Esc` discards the changes.
