#!/bin/bash
# Stops common AI coding agents on macOS and Linux and keeps them from starting
# again until restore-ai-agents.sh runs. Each agent's command is renamed with a
# .fleet-disabled suffix, so the restore script can put it back.
#
# Runs as root through Fleet. A user who owns an install (for example, in
# ~/.local/bin) can rename it back, so pair this with conditional access.

SUFFIX=".fleet-disabled"
COMMANDS="claude codex copilot cursor-agent gemini"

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

candidates() {
  for cmd in $COMMANDS; do
    echo "/usr/local/bin/$cmd"
    echo "/opt/homebrew/bin/$cmd"
    for home in "${HOMES[@]}"; do
      echo "$home/.local/bin/$cmd"
      echo "$home/.npm-global/bin/$cmd"
      echo "$home/.bun/bin/$cmd"
      for nvm_bin in "$home"/.nvm/versions/node/*/bin; do
        echo "$nvm_bin/$cmd"
      done
    done
  done
  if [ "$(uname)" = "Darwin" ]; then
    echo "/Applications/Cursor.app"
    for home in "${HOMES[@]}"; do
      echo "$home/Applications/Cursor.app"
    done
  fi
}

disabled=0
failed=0
while IFS= read -r path; do
  # -L catches symlinks whose target is already gone.
  if [ -e "$path" ] || [ -L "$path" ]; then
    # A reinstall after an earlier stop: keep the saved copy, add a timestamp.
    dest="$path$SUFFIX"
    if [ -e "$dest" ] || [ -L "$dest" ]; then
      dest="$dest-$(date +%Y%m%d%H%M%S)"
    fi
    if mv -n "$path" "$dest" && [ ! -e "$path" ] && [ ! -L "$path" ]; then
      echo "Disabled: $path"
      disabled=$((disabled + 1))
    else
      echo "Failed to disable: $path"
      failed=$((failed + 1))
    fi
  fi
done < <(candidates)

# npm installs run as "node .../<package>/...", so match on the package path too.
for cmd in $COMMANDS; do
  pkill -x "$cmd"
done
pkill -x Cursor
pkill -f '@anthropic-ai/claude-code'
pkill -f '@openai/codex'
pkill -f '@github/copilot'
pkill -f '@google/gemini-cli'
pkill -f 'cursor-agent'

echo "Disabled $disabled AI agent install(s) and stopped running agents."
if [ "$failed" -gt 0 ]; then
  echo "Failed to disable $failed install(s)."
  exit 1
fi
exit 0
