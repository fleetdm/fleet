#!/bin/bash
# Restores AI coding agents on macOS and Linux that stop-ai-agents.sh disabled.

SUFFIX=".fleet-disabled"

list_homes() {
  if [ "$(uname)" = "Darwin" ]; then
    dscl . -list /Users NFSHomeDirectory | sed -E 's/^[^ ]+ +//' | grep '^/Users/'
  else
    awk -F: '$3 >= 1000 && $6 ~ /^\/home\// {print $6}' /etc/passwd
  fi
}
HOMES=()
while IFS= read -r home; do
  HOMES+=("$home")
done < <(list_homes)

DIRS=(/usr/local/bin /opt/homebrew/bin /Applications)
for home in "${HOMES[@]}"; do
  DIRS+=("$home/.local/bin" "$home/.npm-global/bin" "$home/.bun/bin" "$home/Applications")
  for nvm_bin in "$home"/.nvm/versions/node/*/bin; do
    DIRS+=("$nvm_bin")
  done
done

restored=0
failed=0
for dir in "${DIRS[@]}"; do
  # Newest first: timestamped copies sort after the plain suffix.
  paths=()
  for path in "$dir"/*"$SUFFIX" "$dir"/*"$SUFFIX"-*; do
    [ -e "$path" ] || [ -L "$path" ] || continue
    paths=("$path" "${paths[@]}")
  done
  for path in "${paths[@]}"; do
    original="${path%"$SUFFIX"*}"
    if [ -e "$original" ] || [ -L "$original" ]; then
      echo "Skipped, $original already exists: $path"
      continue
    fi
    if mv -n "$path" "$original" && [ ! -e "$path" ] && [ ! -L "$path" ]; then
      echo "Restored: $original"
      restored=$((restored + 1))
    else
      echo "Failed to restore: $path"
      failed=$((failed + 1))
    fi
  done
done

echo "Restored $restored AI agent install(s)."
if [ "$failed" -gt 0 ]; then
  echo "Failed to restore $failed install(s)."
  exit 1
fi
exit 0
