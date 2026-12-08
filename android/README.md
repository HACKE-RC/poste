# Poste for Android

A calm, fast, offline-first email client for Android built with Jetpack Compose and Material 3, following the design language of `flysha`.

## Design system

- **One typeface:** bundled Google Sans Flex (`ROND=50`, tabular numerals `tnum`, optical sizes 18/48, nothing below 13 sp).
- **Radix-style 12-step OKLab color scales:** generated per theme with APCA contrast targets (Lc 62 / 90) and WCAG AA ≥ 4.5:1 verified by unit tests (`:design:testDebugUnitTest`).
- **Four curated dark themes:** Catppuccin Mocha (default), Poste, Tokyo Night, and Dracula — switchable live in Settings with `PaletteCrossfade`.
- **Night indigo focus surface:** `#1B1D32` with `1 dp` `#2F324D` border and `#B4BEFE` accent for active focus banners (such as the live Undo-Send countdown).
- **24 dp bespoke icon grammar:** `1.75 dp` round strokes across every screen.
- **Material 3 ergonomics:** edge-to-edge system bars, predictive back, pull-to-refresh, swipe-to-archive / mark-read with floating `UndoPill`, nonmodal multi-selection toolbar, focused bottom sheets, and collapsible extended Compose FAB.

## Capabilities

- **Instant Demo mailbox:** opens ready to explore with threaded mail, styled HTML, inline dusk-lake postcard image, attachments, and three sample drafts — no login wall.
- **Direct IMAP & SMTP over TLS / STARTTLS:** presets for Gmail, iCloud Mail, Fastmail, Yahoo Mail, and custom IMAP/SMTP servers, plus Microsoft Outlook guidance. Refuses plaintext password transmission.
- **Hardware-backed credentials:** passwords stored encrypted via Android Keystore (AES-256-GCM), never in Room or plaintext JSON.
- **Offline-first Room cache:** instant startup from SQLite, optimistic read/star/archive/trash/snooze mutations with reversible undo receipts, and periodic WorkManager background sync.
- **Calm Reading Room:** scroll-progress hairline, collapsible thread conversations, native Compose Styled Reader (headings, lists, tables, blockquotes, links, inline images, collapsible quoted replies), Original HTML sandboxed WebView toggle, remote-image privacy controls, and local attachment preview/share.
- **Thoughtful Composer:** autosaved local drafts (strictly bound to each draft's exact ID), To/Cc/Bcc with BCC envelope privacy, zero-latency cached contact autocomplete, file attachments, configurable Undo-Send countdown (cancel restores straight back to Drafts), and `mailto:` deep links.
- **Fast Search:** Poste operators (`is:unread`, `is:starred`, `has:attachment`, `from:`, `subject:`, `"phrases"`, `-exclude`), recent/saved searches, highlighted matches, and body excerpts.
- **Privacy:** optional **Hide email addresses** masks displayed addresses across the app and suppresses external graphics.

## Module layout

| Module | Responsibility |
| --- | --- |
| `:core` | Pure Kotlin/JVM: mail models, RFC 2047/MIME codec, HTML structured reader parser, IMAP4rev1 & SMTP clients, search engine, date/privacy formatting, Demo mailbox seed |
| `:design` | Compose design system: OKLab `ColorScale`, `PostePalette` / `PosteColors`, Google Sans Flex `PosteType`, tokens, `PosteIcons`, core UI components & Material 3 theme bridge |
| `:data` | Room database, Android Keystore `SecretStore`, DataStore `PreferencesStore`, `MailRepository`, WorkManager `MailSyncWorker` |
| `:app` | Android app (`dev.rc.poste`, minSdk 31, targetSdk 36, compileSdk 37, baseline profile, R8 release): Inbox, Reader, Compose, Search, Account Setup, Settings, Roborazzi screenshot suite |

## Build & test

```sh
cd android
./gradlew :core:test :design:testDebugUnitTest :data:testDebugUnitTest :app:verifyRoborazziDebug
./gradlew :app:assembleRelease
```

Screenshot goldens live in `app/src/test/screenshots/`; update them with `./gradlew :app:recordRoborazziDebug` after intentional visual changes.
