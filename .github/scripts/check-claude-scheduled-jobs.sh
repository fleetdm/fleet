#!/usr/bin/env bash
# Builds the PR comment for the "Check Claude scheduled jobs" workflow.
#
# Usage: check-claude-scheduled-jobs.sh <registry.json> <changed-files.txt> <patches.txt>
#   registry.json      .github/claude-scheduled-jobs.json
#   changed-files.txt  one changed ritual or watched file path per line
#   patches.txt        the unified diff of those files
#
# Prints Markdown on stdout. The first line is the marker the workflow uses to find
# and update its own comment.
set -euo pipefail

registry="$1"
changed="$2"
patches="$3"

echo "<!-- claude-scheduled-jobs-check -->"
echo "### Claude scheduled jobs may need updating"
echo
echo "This PR changes handbook files that Claude scheduled jobs may read:"
echo
sed 's/^/- `/; s/$/`/' "$changed"
echo

# Only the changed lines (not the diff headers) are searched for ritual task names.
changed_lines="$(grep -E '^[+-]' "$patches" | grep -vE '^(\+\+\+|---)' || true)"

affected=0
count="$(jq '.jobs | length' "$registry")"
for ((i = 0; i < count; i++)); do
  name="$(jq -r ".jobs[$i].name" "$registry")"
  schedule="$(jq -r ".jobs[$i].schedule" "$registry")"
  what="$(jq -r ".jobs[$i].whatItDoes" "$registry")"
  how="$(jq -r ".jobs[$i].howToUpdate" "$registry")"

  watched=""
  while IFS= read -r f; do
    [ -z "$f" ] && continue
    while IFS= read -r glob; do
      # shellcheck disable=SC2053
      if [[ "$f" == $glob ]]; then watched="yes"; fi
    done < <(jq -r ".jobs[$i].watches[]" "$registry")
  done < "$changed"
  [ -z "$watched" ] && continue

  affected=$((affected + 1))
  direct=""
  while IFS= read -r task; do
    [ -z "$task" ] && continue
    if grep -qF -- "$task" <<< "$changed_lines"; then direct="$direct\`$task\`, "; fi
  done < <(jq -r ".jobs[$i].ritualTasks[]" "$registry")

  echo "**$name** ($schedule)"
  echo
  echo "$what"
  echo
  if [ -n "$direct" ]; then
    echo "- Directly affected: the diff touches ${direct%, }."
  else
    echo "- Watches a changed file; no ritual it names appears in the changed lines. Check anyway."
  fi
  echo "- To update: $how"
  echo
done

if [ "$affected" -eq 0 ]; then
  echo "No job in \`.github/claude-scheduled-jobs.json\` watches these files. If a Claude scheduled job reads them, add it to that file."
  echo
fi

echo "<details><summary>Changed lines</summary>"
echo
echo '```diff'
# Cap the size and neutralize any code fence inside the diff.
printf '%s\n' "$changed_lines" | head -c 6000 | sed 's/```/'"'''"'/g'
echo
echo '```'
echo "</details>"
