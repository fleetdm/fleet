#!/bin/bash
# Runs a query as root in a throwaway Linux container, which is the closest
# you get to a real host without one. The first run builds a small image.
#   query_linux.sh <linux extension.ext> "<SQL>" [setup.sh] [registered extension name]
# setup.sh runs as root before the query: create users and files, or install the tool.
# Users ann (1001) and bob (1002) already exist. Needs Docker.
set -euo pipefail

ext="${1:-}" sql="${2:-}" setup="${3:-/dev/null}" name="${4:-}"
if [[ ! -f "$ext" || -z "$sql" ]]; then
	echo 'usage: query_linux.sh <linux extension.ext> "<SQL>" [setup.sh] [registered extension name]' >&2
	exit 2
fi
if [[ -z "$name" ]]; then
	if [[ "$(basename "$ext")" =~ ^fleetd_tables(_(linux|darwin))?(_(amd64|arm64|universal))?\.ext$ ]]; then
		name=com.fleetdm.fleetd_tables.osquery_extension.v1
	else
		name="$(basename "$ext" .ext)" && name="${name%-x86_64}" && name="${name%-arm64}" && name="${name%-amd64}" && name="${name%-linux}"
	fi
fi
abs() { echo "$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"; }

version=5.24.1
case "$(docker version -f '{{.Server.Arch}}')" in
arm64) arch=arm64 sha=6a14f55b8be802e1e9b10108295ce7df82437e02161f28030ce71711fbf27a64 ;;
*) arch=amd64 sha=c6a37aec1156712cce0fafeb01a3697a2b73a1863a2b39fc3473b07600aea68d ;;
esac
image="fleet-extension-test:$version-$arch"
if ! docker image inspect "$image" >/dev/null 2>&1; then
	docker build -q -t "$image" - >/dev/null <<DOCKERFILE
FROM ubuntu:24.04
ADD --checksum=sha256:$sha https://github.com/osquery/osquery/releases/download/$version/osquery_$version-1.linux_$arch.deb /tmp/osquery.deb
RUN dpkg -i /tmp/osquery.deb && rm /tmp/osquery.deb && useradd -mu 1001 ann && useradd -mu 1002 bob
DOCKERFILE
fi

err="$(mktemp)"
trap 'rm -f "$err"' EXIT
status=0
# env -i: a system service has almost no environment, and often no HOME.
docker run --rm -v "$(abs "$ext"):/mnt/table.ext:ro" -v "$(abs "$setup"):/mnt/setup.sh:ro" "$image" bash -c '
	bash -e /mnt/setup.sh && install -m 755 /mnt/table.ext /opt/table.ext &&
	exec timeout 120 env -i PATH=/usr/bin:/bin osqueryi --json --extension /opt/table.ext --extensions_require="$1" --extensions_timeout=8 "$2"
' _ "$name" "$sql" 2>"$err" || status=$?
cat "$err" >&2
if grep -q 'Required extension not found' "$err"; then
	echo "\"$name\" didn't register. If the extension registers under another name, pass that as the fourth argument. Otherwise look for a duplicate table name, a missing flag, or a crash above." >&2
	exit 1
fi
exit "$status"
