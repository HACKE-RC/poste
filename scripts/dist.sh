#!/bin/sh
# Builds the release archives into dist/: one poste-<version>-<os>-<arch>.tar.gz
# per platform and a SHA256SUMS file. The release workflow publishes exactly
# these files, and install.sh downloads them.
set -eu

cd "$(dirname "$0")/.."
version=$(sed -n 's/^const Version = "\(.*\)"$/\1/p' internal/buildinfo/buildinfo.go)
[ -n "$version" ] || { echo "dist: no Version in internal/buildinfo" >&2; exit 1; }
targets=${TARGETS:-"linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"}

rm -rf dist
mkdir -p dist
# shellcheck disable=SC2086
for target in $targets; do
	os=${target%/*} arch=${target#*/}
	name="poste-$version-$os-$arch"
	stage="dist/$name"
	mkdir -p "$stage"
	CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -buildvcs=true -trimpath -ldflags='-s -w' -o "$stage/poste" .
	cp README.md "$stage/"
	cp -R docs "$stage/docs"
	[ ! -f LICENSE ] || cp LICENSE "$stage/"
	COPYFILE_DISABLE=1 tar -C dist -czf "dist/$name.tar.gz" "$name"
	rm -rf "$stage"
	echo "built dist/$name.tar.gz"
done
(
	cd dist
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -- *.tar.gz > SHA256SUMS
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 -- *.tar.gz > SHA256SUMS
	else
		echo "dist: needs sha256sum or shasum" >&2
		exit 1
	fi
)
echo "$version" > dist/VERSION
