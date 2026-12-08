# Contributing to poste

## Development setup

You need Go 1.26.5 or newer and Git. Nothing else is required to build.

```sh
git clone https://github.com/hacke-rc/poste
cd poste
make build        # ./poste, with VCS metadata embedded
./poste --demo    # sample mail, no account, nothing sent
make hooks        # once per clone: run the checks on every commit
```

`make install` builds the checkout and installs it to `~/.local/bin/poste` through the same updater as `poste --update`. See [CLI.md](CLI.md#updating).

## Project structure

```
main.go               flag parsing and command precedence
internal/
  ui/                 the Bubble Tea program: panes, popups, composer, reader
  mailbox/            providers, caches, search, MIME and sending
  account/            account registry, credentials, preferences, drafts, journal, reminders
  background/         sync worker, systemd unit, startup broker
  notify/             desktop notifications and arrival tracking
  htmlmail/           sanitizing email HTML and rendering it in headless Chromium
  terminaltext/       Devanagari shaping groups and Kitty text sizing
  dictation/          Voxtype daemon control
  keyhold/            physical Space key state on Linux
  localfs/            config and cache directories, atomic file replacement
  update/             installing from a local checkout
  buildinfo/          version and build provenance
cmd/poste-web/        the demo compiled to WebAssembly for the site
scripts/              install.sh, dist.sh, wasm.sh, screenshots.py, the pre-commit hook
site/                 the landing page and the browser demo
```

[ARCHITECTURE.md](ARCHITECTURE.md) explains how these fit together and why some of them are built the way they are.

## Running the checks

```sh
make test               # gofmt check, go test -race ./..., go vet ./...
make check-live-drafts  # read-only draft checks against your own accounts
```

`make test` is what the pre-commit hook and CI run. Run it before committing any change to Go behavior.

No test sends email. The suite runs against local TLS IMAP and SMTP servers and provider fakes. Tests that need an outside program skip when it is missing: Chromium for the original HTML view, `kitten` for Kitty image placement, the Poppler tools for PDF previews.

Two checks are opt-in because they touch real services:

- `make check-live-drafts` signs in to every account registered on your machine and verifies that each visible Drafts row is a provider draft Enter can open, that listing drafts stays fast, and that no draft upload or discard cleanup is stuck. It only reads mail. To check only some, pass a comma-separated list of account keys: `make check-live-drafts POSTE_LIVE_DRAFT_ACCOUNTS=me@gmail.com,microsoft:me@outlook.com`.
- `POSTE_LIVE_FASTMAIL_REGISTRATION=1 go test ./internal/account -run TestLiveFastmailRegistration` registers a public OAuth client with Fastmail. It opens no browser and never touches the keyring or your mail.

One more test replays a repaint through a terminal emulator. It needs `uv`, which downloads `pyte` into its cache:

```sh
POSTE_TERMINAL_TEST=1 go test ./internal/ui -run TestFrameRepaintWithIndicText
```

### Why the live draft check exists

Provider fakes do not prove provider behavior. Gmail's web client saves drafts without the IMAP `\Draft` flag, and no fake would have told us. After changing draft, Gmail or Outlook code, run `make check-live-drafts`. The pre-commit hook does it for you when files under `internal/account/draft*`, `internal/mailbox/{drafts,gmail,microsoft}*` or `internal/ui/draft*` are staged and you have accounts registered locally.

## Rules that are easy to break

- Enter on a draft row opens only the draft that row identifies, by provider ID, poste operation ID, or a local record bound to that row. Never fall back to "some draft with a matching key". An unmatched row refreshes the list instead. Don't write a test that pins the fallback.
- Keep credentials, real email, cached attachments, local drafts, downloads and built binaries out of Git. Only synthetic demo assets and fixtures belong in the repository.
- Write focused commits with plain descriptive messages.

## Continuous integration

`.github/workflows/ci.yml` runs four jobs on pushes to `main` and on pull requests:

| Job | What it does |
| --- | --- |
| Test (Linux) | `make test`, then `shellcheck` over `scripts/` |
| Build (macOS) | `go build`, `go vet`, and `go test -run '^$'`, which builds every test binary and selects no test |
| Browser demo | `scripts/wasm.sh`, then `node scripts/wasm-smoke.mjs` |
| Release archives | `scripts/dist.sh`, then installs the result with `scripts/install.sh` from a local server |

The test suite is only known to pass on Linux. macOS is compiled and vetted.

## The site

The landing page at <https://hacke-rc.github.io/poste/> lives in `site/`. It is a separate Go module, so `go install github.com/hacke-rc/poste@latest` downloads only the program.

- `python3 site/tools/capture.py` regenerates the terminal screens on the page by running `poste --demo` in a private tmux server with a throwaway home directory. Rerun it after UI changes. It needs tmux, Go and the Python `wcwidth` package.
- `python3 site/tools/fonts.py` subsets the web fonts into `site/fonts`. The output is not committed, so run it once before previewing locally. It needs `pip install fonttools brotli`.
- Preview with a server that answers range requests, such as `npx http-server site`. Under `python3 -m http.server` the launch video cannot seek.

The [try it in your browser](https://hacke-rc.github.io/poste/try/) page runs the same demo compiled to WebAssembly:

```sh
scripts/wasm.sh              # builds site/try/poste.wasm.zst and wasm_exec.js; needs zstd
node scripts/wasm-smoke.mjs  # draws the inbox, moves to another message, quits
```

Three dependencies do not build for `js/wasm`. `wasm.sh` swaps them in a throwaway Go workspace: Bubble Tea's WASI files also serve `js`, and `atotto/clipboard` and `bbolt` become the stubs in `cmd/poste-web/shim`. The native build is untouched.

The screenshots in `docs/images` come from the same demo. `python3 scripts/screenshots.py` regenerates them: it captures `poste --demo` the way `capture.py` does and renders each screen with headless Chromium, so nothing in them is drawn by hand. It needs what `capture.py` needs plus Chromium or Chrome. With ImageMagick installed it also reduces the pictures to 256 colors. Pass scene names to redo only some, such as `python3 scripts/screenshots.py inbox search`.

Pushes to `main` that touch the site, the installer, the WebAssembly script or any Go file redeploy the site through `.github/workflows/pages.yml`. That is why `https://hacke-rc.github.io/poste/install.sh` is always the installer on `main`.

## Releasing

1. Bump `Version` in `internal/buildinfo/buildinfo.go` and commit.
2. Push a matching tag:

    ```sh
    git tag v0.15.4 && git push origin v0.15.4
    ```

The release workflow refuses a tag that does not match `Version`, runs `make test`, builds the archives with `scripts/dist.sh` and publishes them with generated release notes.

`make dist` builds the same files locally into `dist/`: one `poste-<version>-<os>-<arch>.tar.gz` for each of `linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`, plus `SHA256SUMS` and `VERSION`. Each archive holds the binary, the README and the license. Set `TARGETS` to build fewer platforms.

Windows is not supported. Background sync and notifications use Unix process APIs.
