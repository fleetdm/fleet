#!/bin/bash
# Reports where a table name is already used: this repo, osquery (including
# unreleased tables), and the macadmins extension that fleetd bundles.
#   check_name.sh <table_name>
set -uo pipefail

name="${1:?usage: check_name.sh <table_name>}"
root="$(git rev-parse --show-toplevel)"
cd "$root" || exit 1
taken=0 unknown=0

fetch() { # <repo> <ref>: every file path in the repo
	{ gh api "repos/$1/git/trees/$2?recursive=1" 2>/dev/null ||
		curl -fsSL --max-time 30 "https://api.github.com/repos/$1/git/trees/$2?recursive=1" 2>/dev/null; } |
		grep -o '"path": *"[^"]*"' | cut -d'"' -f4
}
search_prs() { # fails when GitHub times out and returns only part of the results
	local json path="search/issues?q=repo:osquery/osquery+is:pr+is:open+in:title+$name"
	# Captured first because gh prints the error body to stdout.
	if json="$(gh api "$path" --jq 'if .incomplete_results then error("incomplete") else .items[] | "  \(.title) \(.html_url)" end' 2>/dev/null)"; then
		echo "$json"
		return 0
	fi
	json="$(curl -fsSL --max-time 30 "https://api.github.com/$path" 2>/dev/null)" || return 1
	grep -q '"incomplete_results": *false' <<<"$json" || return 1
	grep -oE '"html_url": *"[^"]*/pull/[0-9]+"' <<<"$json" | cut -d'"' -f4 | sort -u | sed 's/^/  /'
	return 0
}
report() { echo "TAKEN  $1"; taken=1; }

[[ -e "schema/tables/$name.yml" ]] && report "schema/tables/$name.yml"
grep -q "\"name\": \"$name\",$" <(grep -E '^    "name":' schema/osquery_fleet_schema.json) && report "schema/osquery_fleet_schema.json"
hits="$(grep -rnF "\"$name\"" orbit/pkg/table --include='*.go' --exclude='*_test.go' | head -3)"
[[ -n "$hits" ]] && report "orbit/pkg/table: $hits"

if specs="$(fetch osquery/osquery master)" && [[ -n "$specs" ]]; then
	hit="$(grep -E "^specs/(.*/)?$name\.table$" <<<"$specs")" && report "osquery master, maybe unreleased: $hit"
else
	echo "UNKNOWN  could not list osquery's tables. Check https://github.com/osquery/osquery/tree/master/specs"
	unknown=1
fi
if prs="$(search_prs)"; then
	[[ -n "$prs" ]] && printf 'CHECK  open osquery pull requests that mention it:\n%s\n' "$prs"
else
	echo "UNKNOWN  could not search osquery's pull requests. Check https://github.com/osquery/osquery/pulls?q=is:open+$name"
	unknown=1
fi

similar="$(grep -E '^    "name":' schema/osquery_fleet_schema.json | cut -d'"' -f4 | grep -E "$(tr '_' '|' <<<"$name")" | grep -vx "$name" | head -15 | paste -sd' ' -)"
[[ -n "$similar" ]] && echo "SIMILAR  tables that might already have the data: $similar"
if [[ $taken == 0 && $unknown == 1 ]]; then
	echo "NOT CHECKED  $name isn't used in this repo, but osquery couldn't be fully checked. See UNKNOWN above"
	exit 2
fi
[[ $taken == 0 ]] && echo "FREE  $name"
exit $taken
