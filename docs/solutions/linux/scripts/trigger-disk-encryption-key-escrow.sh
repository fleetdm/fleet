#!/bin/bash
# Trigger Fleet's Linux disk encryption key escrow prompt on this host.
set -uo pipefail

fleet_url="https://fleet.example.com"
identifier_file="/opt/orbit/identifier"

if [[ ! -r "$identifier_file" ]]; then
  echo "Missing or unreadable Fleet Desktop token file: $identifier_file" >&2
  exit 1
fi

token="$(tr -d '[:space:]' < "$identifier_file")"
if [[ -z "$token" ]]; then
  echo "Fleet Desktop token is empty." >&2
  exit 1
fi

device_url="$fleet_url/api/v1/fleet/device/$token"
url="$device_url/mdm/linux/trigger_escrow"
response="$(mktemp)"
headers="$(mktemp)"
trap 'rm -f "$response" "$headers"' EXIT

# Ubuntu Desktop doesn't include curl by default, so fall back to wget.
if command -v curl > /dev/null; then
  status="$(curl -s -o "$response" -D "$headers" -w '%{http_code}' --connect-timeout 5 --max-time 20 -X POST "$url")"
elif command -v wget > /dev/null; then
  wget -O "$response" --content-on-error --timeout=20 --tries=1 --method=POST -S "$url" 2> "$headers"
  status="$(awk '/^  HTTP\//{code=$2} END{print code}' "$headers")"
else
  echo "Neither curl nor wget is installed." >&2
  exit 1
fi

case "$status" in
  204)
    echo "Escrow prompt triggered."
    exit 0
    ;;
  409)
    retry_after="$(awk 'tolower($1) == "retry-after:" {v = $2} END {gsub(/\r/, "", v); print v}' "$headers")"
    echo "Escrow is already in progress on this host. Try again in ${retry_after:-300} seconds."
    exit 0
    ;;
esac

# Fleet rejects the request with the same status code for every reason, so check the host for an escrowed key.
if command -v curl > /dev/null; then
  host="$(curl -s --connect-timeout 5 --max-time 20 "$device_url?exclude_software=true")"
else
  host="$(wget -q -O - --timeout=20 --tries=1 "$device_url?exclude_software=true")"
fi
if [[ "$host" =~ \"encryption_key_available\":[[:space:]]*true ]]; then
  echo "A disk encryption key is already escrowed for this host. Nothing to do."
  exit 0
fi

echo "Failed to trigger escrow (HTTP $status): $(cat "$response")" >&2
exit 1
