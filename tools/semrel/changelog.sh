#!/usr/bin/env bash
# Plugin of semrel (.semrel.yaml) for the changelog of the release pull request.
#
# The built-in changelog drops the part of a commit title before the colon, which
# names the collector here. This one prints the full titles.
#
# SEMREL_PLUGIN_MODE:
#   generate  prints the entry of the next version to stdout. semrel uses it as
#             the text of the release pull request.
#   write     adds that entry to CHANGELOG.md in the working directory.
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

generate() {
	local titles
	titles="$(jq -r '.[] | split("\n")[0]' <<<"${SEMREL_COMMITS:-[]}")"

	printf '## %s (%s)\n' "$SEMREL_TAG_NAME" "$(date -u +%F)"
	section 'Breaking Changes' "$(sed -nE "/$breaking/s/^/* /p" <<<"$titles")"
	titles="$(sed -E "/$breaking/d; \\#$internal#d" <<<"$titles")"
	section 'Changes' "$(sed -E "/$dependencies/d; /^\$/d; s/^/* /" <<<"$titles")"
	section 'Dependencies' "$(sed -nE "/$dependencies/s/^/* /p" <<<"$titles")"
}

write() {
	local entries
	entries="$(tail -n +2 CHANGELOG.md)"
	printf '# Changelog\n\n%s\n%s\n' "$SEMREL_CHANGELOG" "$entries" >CHANGELOG.md
}

case "${SEMREL_PLUGIN_MODE:-}" in
generate | write) "$SEMREL_PLUGIN_MODE" ;;
*)
	echo "SEMREL_PLUGIN_MODE must be generate or write" >&2
	exit 1
	;;
esac
