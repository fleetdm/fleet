#!/bin/bash
# Loads an extension into a throwaway osquery and runs one query, without root
# and without touching the installed agent or the extensions it autoloads.
#   query.sh <extension.ext> "<SQL>" [registered extension name]
# Set OSQUERY to use a specific osqueryd or osqueryi. Set JSON=1 for JSON output.
set -euo pipefail

ext="${1:-}" sql="${2:-}"
if [[ -z "$ext" || -z "$sql" || ! -f "$ext" ]]; then
	echo 'usage: query.sh <extension.ext> "<SQL>" [registered extension name]' >&2
	exit 2
fi
ext="$(cd "$(dirname "$ext")" && pwd)/$(basename "$ext")"
[[ "$ext" == *.ext ]] || { echo "osquery only loads extensions whose name ends in .ext" >&2; exit 2; }

name="${3:-}"
if [[ -z "$name" ]]; then
	if [[ "$(basename "$ext")" =~ ^fleetd_tables(_(linux|darwin))?(_(amd64|arm64|universal))?\.ext$ ]]; then
		name=com.fleetdm.fleetd_tables.osquery_extension.v1
	else
		name="$(basename "$ext" .ext)" && name="${name%-x86_64}" && name="${name%-arm64}" && name="${name%-amd64}" && name="${name%-linux}"
	fi
fi

osquery="${OSQUERY:-}"
if [[ -z "$osquery" ]]; then
	for c in "$(command -v osqueryi || true)" "$(command -v osqueryd || true)" \
		/opt/orbit/bin/osqueryd/macos-app/*/osquery.app/Contents/MacOS/osqueryd \
		/opt/orbit/bin/osqueryd/linux*/*/osqueryd \
		/opt/osquery/lib/osquery.app/Contents/MacOS/osqueryd /opt/osquery/bin/osqueryd; do
		if [[ -n "$c" && -x "$c" ]]; then osquery="$c" && break; fi
	done
fi
[[ -n "$osquery" ]] || { echo "no osquery found: install it from osquery.io or set OSQUERY=/path/to/osqueryd" >&2; exit 1; }

# A socket path can't be longer than about 100 characters, so this uses /tmp.
tmp="$(mktemp -d /tmp/fxt.XXXXXX)"
trap 'rm -rf "$tmp"' EXIT
: >"$tmp/none.load"
args=(-S --database_path="$tmp/db" --extensions_socket="$tmp/s" --extensions_autoload="$tmp/none.load"
	--extension "$ext" --extensions_require="$name" --extensions_timeout=5 --allow_unsafe --config_path=/dev/null)
[[ -n "${JSON:-}" ]] && args+=(--json)
status=0
"$osquery" "${args[@]}" "$sql" >"$tmp/out" 2>"$tmp/err" || status=$?
if grep -q 'Required extension not found' "$tmp/err"; then
	cat "$tmp/err" >&2
	if grep -q 'Could not bind: Operation not permitted' "$tmp/err"; then
		echo "osquery isn't allowed to open its socket, so the extension wasn't tested. If a sandbox runs this command, run it outside the sandbox." >&2
		exit 1
	fi
	found="$("$osquery" "${args[@]}" --csv --header=false "SELECT name FROM osquery_extensions WHERE type = 'extension'" 2>/dev/null | paste -sd' ' - || true)"
	if [[ -n "$found" ]]; then
		echo "The extension loaded, but it's registered as \"$found\", not \"$name\". Pass that as the third argument." >&2
	else
		echo "The extension didn't register. Look for a duplicate table name, a missing flag, or a crash above." >&2
	fi
	exit 1
fi
cat "$tmp/out"
cat "$tmp/err" >&2
exit "$status"
