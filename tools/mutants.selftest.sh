#!/usr/bin/env bash
# Runs tools/mutants.sh on each line of tools/mutants.controls.txt and fails if any line is reported as killed.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
while IFS= read -r line || [[ -n "$line" ]]; do
	[[ -z "$line" || "$line" == \#* ]] && continue
	printf '%s\n' "$line" >"$work/list"
	if "$root/tools/mutants.sh" "$work/list" >"$work/out" 2>&1; then
		echo "FAIL accepted: $line"
		cat "$work/out"
		failures=$((failures + 1))
	else
		echo "rejected: $(grep -m1 -E '^(FAIL|SURVIVED)' "$work/out")"
	fi
done <"$root/tools/mutants.controls.txt"

((failures == 0))
