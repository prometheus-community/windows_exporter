#!/usr/bin/env bash
# Generator plugin of semrel (.semrel.yaml). Prints the list of changes for the
# description of the release pull request.
#
# The built-in list drops the part of a commit title before the colon, which names
# the collector here. This one prints the full titles.
set -euo pipefail

# Titles without changes for users.
internal='^((chore|ci|docs|metriccontract|testfixture)(\(.*\))?:|Synchronize common files from prometheus/prometheus)'
breaking='^([^:]|:[^ ])*!: '
dependencies='^fix\(deps\):'

section() {
	if [[ -n "$2" ]]; then
		printf '\n### %s\n\n%s\n' "$1" "$2"
	fi
}

titles="$(jq -r '.[] | split("\n")[0]' <<<"${SEMREL_COMMITS:-[]}")"

printf '## %s (%s)\n' "$SEMREL_TAG_NAME" "$(date -u +%F)"
section 'Breaking Changes' "$(sed -nE "/$breaking/s/^/* /p" <<<"$titles")"
titles="$(sed -E "/$breaking/d; \\#$internal#d" <<<"$titles")"
section 'Changes' "$(sed -E "/$dependencies/d; /^\$/d; s/^/* /" <<<"$titles")"
section 'Dependencies' "$(sed -nE "/$dependencies/s/^/* /p" <<<"$titles")"
