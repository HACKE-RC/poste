#!/bin/sh
# Installs or updates poste from its GitHub releases.
#
#   curl -fsSL https://poste.rcx86.me/install.sh | sh
#
# POSTE_VERSION        a release such as 0.15.4 (default: the latest)
# POSTE_INSTALL_DIR    where the poste binary goes (default: ~/.local/bin)
# POSTE_DOWNLOAD_BASE  a directory URL holding the release files, for mirrors
#                      and testing (default: the GitHub release)
#
# The archive is checked against the release's SHA256SUMS before anything is
# installed, and the binary is replaced in one rename, so a failed or
# interrupted install leaves the previous poste in place.
set -eu

repo="hacke-rc/poste"
install_dir=${POSTE_INSTALL_DIR:-"$HOME/.local/bin"}

say() { printf '%s\n' "$*"; }
fail() { printf 'poste install: %s\n' "$*" >&2; exit 1; }

fetch() { # fetch URL FILE
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --proto '=https,http' -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1"
	else
		fail "needs curl or wget"
	fi
}

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "no release for $(uname -s); poste runs on Linux and macOS. Build from source: go install github.com/$repo@latest" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "no release for $(uname -m); build from source: go install github.com/$repo@latest" ;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT INT TERM

version=${POSTE_VERSION:-}
version=${version#v}
base=${POSTE_DOWNLOAD_BASE:-}
if [ -z "$base" ]; then
	if [ -z "$version" ]; then
		# The latest release page redirects to its tag; this avoids the API's rate limit.
		command -v curl >/dev/null 2>&1 || fail "finding the latest release needs curl; set POSTE_VERSION"
		latest=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
			fail "found no release at https://github.com/$repo/releases"
		version=${latest##*/v}
		case $version in */* | "") fail "no release published yet" ;; esac
	fi
	base="https://github.com/$repo/releases/download/v$version"
elif [ -z "$version" ]; then
	fetch "$base/VERSION" "$work/VERSION" || fail "no VERSION at $base"
	version=$(tr -d ' \n' <"$work/VERSION")
fi

name="poste-$version-$os-$arch"

say "Downloading poste $version for $os/$arch"
fetch "$base/$name.tar.gz" "$work/$name.tar.gz" || fail "could not download $base/$name.tar.gz"
fetch "$base/SHA256SUMS" "$work/SHA256SUMS" || fail "could not download SHA256SUMS"

expected=$(awk -v f="$name.tar.gz" '$2 == f { print $1 }' "$work/SHA256SUMS")
[ -n "$expected" ] || fail "SHA256SUMS does not list $name.tar.gz"
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$work/$name.tar.gz" | awk '{ print $1 }')
elif command -v shasum >/dev/null 2>&1; then
	actual=$(shasum -a 256 "$work/$name.tar.gz" | awk '{ print $1 }')
else
	fail "needs sha256sum or shasum to check the download"
fi
[ "$actual" = "$expected" ] || fail "checksum mismatch for $name.tar.gz; nothing was installed"

tar -C "$work" -xzf "$work/$name.tar.gz"
[ -f "$work/$name/poste" ] || fail "archive has no poste binary"
mkdir -p "$install_dir"
cp "$work/$name/poste" "$install_dir/.poste.new"
chmod 755 "$install_dir/.poste.new"
mv -f "$install_dir/.poste.new" "$install_dir/poste"
say "Installed $("$install_dir/poste" --version 2>/dev/null | head -n 1) to $install_dir/poste"

# A running background sync keeps the old binary loaded until it restarts.
if command -v systemctl >/dev/null 2>&1 && systemctl --user is-active --quiet poste-sync.service 2>/dev/null; then
	systemctl --user restart poste-sync.service && say "Restarted background sync"
elif [ "$os" = "darwin" ] && command -v launchctl >/dev/null 2>&1; then
	uid=$(id -u)
	if launchctl print "gui/$uid/com.hacke-rc.poste.sync" >/dev/null 2>&1; then
		launchctl kickstart -k "gui/$uid/com.hacke-rc.poste.sync" && say "Restarted background sync"
	fi
fi

case ":$PATH:" in
*":$install_dir:"*) say "Run poste to connect your mail, or poste --demo to look around first." ;;
*)
	say ""
	say "$install_dir is not on your PATH. Add this to your shell profile:"
	say "  export PATH=\"$install_dir:\$PATH\""
	;;
esac
