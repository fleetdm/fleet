#!/bin/bash
# Creates a new table from the template.
#   scaffold.sh <table_name> fleetd        → orbit/pkg/table/<table_name>/ in this repo
#   scaffold.sh <table_name> <new folder>  → a standalone extension module
set -euo pipefail

name="${1:-}" dest="${2:-}"
if [[ ! "$name" =~ ^[a-z][a-z0-9_]*$ || -z "$dest" ]]; then
	echo "usage: scaffold.sh <table_name> fleetd|<new folder>   (table_name: lowercase letters, digits, underscores)" >&2
	exit 2
fi
# Go keywords, and names that Go doesn't treat as a normal package folder.
case "$name" in
break | case | chan | const | continue | default | defer | else | fallthrough | for | func | go | goto | if | import | \
	interface | map | package | range | return | select | struct | switch | type | var | main | vendor | testdata | *_test)
	echo "\"$name\" can't be the name of a Go package: pick a more specific table name" >&2
	exit 2
	;;
esac
template="$(cd "$(dirname "${BASH_SOURCE[0]}")/../assets/template" && pwd)"

if [[ "$dest" == fleetd ]]; then
	root="$(git rev-parse --show-toplevel)"
	dest="$root/orbit/pkg/table/$name"
	[[ -d "$root/orbit/pkg/table" ]] || { echo "not in a checkout of fleetdm/fleet" >&2; exit 1; }
	[[ ! -e "$dest" ]] || { echo "$dest already exists" >&2; exit 1; }
	cp -R "$template/example_table" "$dest"
else
	[[ ! -e "$dest" ]] || { echo "$dest already exists" >&2; exit 1; }
	mkdir -p "$dest"
	cp "$template/main.go" "$template/Makefile" "$dest/"
	cp -R "$template/example_table" "$dest/$name"
fi

find "$dest" -type f \( -name '*.go' -o -name Makefile \) -print0 | while IFS= read -r -d '' f; do
	sed "s/example_table/$name/g" "$f" >"$f.tmp" && mv "$f.tmp" "$f"
done
gofmt -w "$dest"

if [[ -f "$dest/main.go" ]]; then
	(cd "$dest" && printf 'dist/\n*.ext\n*.ext.exe\n' >.gitignore && go mod init "example.com/$name" && go mod tidy) >&2
	echo "Created $dest. Replace the df example in $name/table.go, then: make test && make darwin|linux|windows"
else
	echo "Created $dest. Replace the df example, then register the table in orbit/pkg/table/extension_<platform>.go"
fi
