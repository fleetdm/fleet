#!/bin/bash
# enable-post-quantum-ssh-key-exchange.sh
# Adds hybrid post-quantum key exchange (mlkem768x25519, sntrup761x25519) to the front of
# the SSH server's KexAlgorithms with a drop-in file, keeps the existing algorithms after
# them, validates the config, and reloads sshd. Existing SSH sessions stay connected.
# Idempotent. Built for Fleet "Run script" (runs as root).
# Rollback: delete the drop-in, then reload ssh (Debian/Ubuntu) or sshd (RHEL/Fedora).
# Exit: 0 = applied or nothing to do, 1 = error or needs a look (read output).

set -u
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
MAIN_CONFIG="/etc/ssh/sshd_config"
DROPIN_DIR="/etc/ssh/sshd_config.d"
DROPIN="${DROPIN_DIR}/00-post-quantum-kex.conf"
PQ_KEX="mlkem768x25519-sha256 sntrup761x25519-sha512 sntrup761x25519-sha512@openssh.com"

die() { echo "ERROR: $*" >&2; exit 1; }
has_pq() { grep -qE 'mlkem768x25519|sntrup761x25519' <<< "$1"; }
effective_kex() { sshd -T 2>/dev/null | awk '$1 == "kexalgorithms" { print $2 }'; }
# Removing the drop-in keeps a retry from seeing it and skipping the reload.
reload_failed() { rm -f "$DROPIN"; die "Couldn't reload $1. Removed $DROPIN so the next run tries again."; }

command -v sshd >/dev/null 2>&1 || { echo "OpenSSH server isn't installed. Nothing to do."; exit 0; }
command -v ssh >/dev/null 2>&1 || die "ssh client not found, so supported algorithms can't be checked."

current="$(effective_kex)"
[ -n "$current" ] || die "Couldn't read the effective sshd config. Run 'sshd -T' on the host to see why."

if has_pq "$current"; then
  echo "sshd already offers post-quantum key exchange: $current"
  exit 0
fi

supported="$(ssh -Q kex)"
pq=""
for alg in $PQ_KEX; do
  grep -qx "$alg" <<< "$supported" && pq="${pq:+$pq,}$alg"
done
[ -n "$pq" ] || die "OpenSSH $(ssh -V 2>&1) doesn't support post-quantum key exchange. Update OpenSSH."

grep -qiE "^[[:space:]]*Include[[:space:]]+${DROPIN_DIR}/\*\.conf" "$MAIN_CONFIG" \
  || die "$MAIN_CONFIG doesn't include ${DROPIN_DIR}/*.conf. Add KexAlgorithms ${pq},${current} to it manually."

mkdir -p "$DROPIN_DIR"
printf 'KexAlgorithms %s,%s\n' "$pq" "$current" > "$DROPIN"
chmod 644 "$DROPIN"

if ! sshd -t; then
  rm -f "$DROPIN"
  die "sshd rejected the new config. Removed $DROPIN."
fi

if ! has_pq "$(effective_kex)"; then
  rm -f "$DROPIN"
  die "A KexAlgorithms line earlier in $MAIN_CONFIG takes precedence over $DROPIN. Removed $DROPIN. Edit that line instead."
fi

if systemctl is-active --quiet ssh 2>/dev/null; then
  systemctl reload ssh || reload_failed ssh
elif systemctl is-active --quiet sshd 2>/dev/null; then
  systemctl reload sshd || reload_failed sshd
else
  echo "sshd isn't running as a systemd service. The change applies the next time it starts."
fi

echo "Enabled post-quantum key exchange: $(effective_kex)"
