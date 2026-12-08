#!/bin/sh
# Builds the browser demo (cmd/poste-web) into a directory, by default
# site/try: poste.wasm.zst and Go's wasm_exec.js. zstd packs the module a
# quarter smaller than gzip; the page unpacks it with site/try/zstd.js.
#
# Three dependencies do not build for js/wasm, so a throwaway Go workspace
# swaps them for the browser build only; the native build is untouched:
#   - Bubble Tea's WASI files (no raw mode, no SIGWINCH) also serve js.
#   - atotto/clipboard and bbolt become the stubs in cmd/poste-web/shim.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-$root/site/try}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

cd "$root"
go mod download charm.land/bubbletea/v2
tea=$(go list -m -f '{{.Dir}}' charm.land/bubbletea/v2)
[ -n "$tea" ] || { echo "wasm.sh: charm.land/bubbletea/v2 module directory not found" >&2; exit 1; }
cp -R "$tea" "$work/bubbletea"
chmod -R u+w "$work/bubbletea"
for file in tty_other.go signals_other.go; do
	grep -q '^//go:build wasip1 || wasip2$' "$work/bubbletea/$file" || {
		echo "wasm.sh: $file in $tea changed; update the patch" >&2
		exit 1
	}
	sed -i.orig 's#^//go:build wasip1 || wasip2$#//go:build wasip1 || wasip2 || js#' "$work/bubbletea/$file"
done

cat >"$work/go.work" <<EOF
go $(go list -m -f '{{.GoVersion}}')

use $root

replace charm.land/bubbletea/v2 => $work/bubbletea
replace github.com/atotto/clipboard => $root/cmd/poste-web/shim/clipboard
replace go.etcd.io/bbolt => $root/cmd/poste-web/shim/bbolt
EOF

mkdir -p "$out"
GOWORK="$work/go.work" GOOS=js GOARCH=wasm CGO_ENABLED=0 \
	go build -trimpath -ldflags='-s -w' -o "$work/poste.wasm" ./cmd/poste-web
zstd -19 -q -f -o "$out/poste.wasm.zst" "$work/poste.wasm"
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/wasm_exec.js"
echo "built $out/poste.wasm.zst ($(wc -c <"$out/poste.wasm.zst" | tr -d ' ') bytes, $(wc -c <"$work/poste.wasm" | tr -d ' ') unpacked)"
