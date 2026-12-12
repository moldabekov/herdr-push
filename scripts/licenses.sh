#!/bin/sh
# Prints the licences of what a herdr-push binary holds beside its own code:
# the Go standard library and runtime, every module that is built into it
# for one of the platforms given (GOOS/GOARCH words), and the Go Mono font.
#
#   sh scripts/licenses.sh darwin/arm64 linux/amd64 ...
#
# `make licenses` writes THIRD_PARTY_LICENSES with it.
set -eu

GO=${GO:-go}
font=golang.org/x/image/font/gofont/gomono

[ $# -gt 0 ] || { echo "usage: $0 GOOS/GOARCH ..." >&2; exit 2; }

deps=$(for platform in "$@"; do
	GOOS=${platform%/*} GOARCH=${platform#*/} $GO list -deps \
		-f '{{if .Module}}{{if not .Module.Main}}{{.ImportPath}} {{.Module.Path}} {{.Module.Version}}{{end}}{{end}}' .
done | sort -u)

section() {
	printf '\n================================================================\n%s\n================================================================\n\n' "$1"
}

cat <<'HEAD'
Third-party licences

A herdr-push binary holds, beside the code of herdr-push, code of the Go
toolchain and of the modules below. Each is under its own licence, given
here in full. herdr-push itself is under the Apache License 2.0: see LICENSE
and NOTICE.

This file is written by `make licenses`.
HEAD

goroot=$($GO env GOROOT)
section "Go: the standard library and the runtime"
cat "$goroot/LICENSE"
if [ -f "$goroot/PATENTS" ]; then
	printf '\n'
	cat "$goroot/PATENTS"
fi

echo "$deps" | awk 'NF == 3 { print $2, $3 }' | sort -u | while read -r path version; do
	dir=$($GO list -m -f '{{.Dir}}' "$path")
	section "$path $version"
	found=
	for file in LICENSE LICENSE.md LICENSE.txt COPYING PATENTS NOTICE; do
		[ -f "$dir/$file" ] || continue
		[ -z "$found" ] || printf '\n'
		cat "$dir/$file"
		found=1
	done
	if [ -z "$found" ]; then
		echo "licenses.sh: no licence file in $path $version" >&2
		exit 1
	fi
done

if echo "$deps" | grep -q "^$font "; then
	dir=$($GO list -f '{{.Dir}}' "$font")
	section "The Go Mono font, in $font"
	cat "$dir/../ttfs/README"
fi
