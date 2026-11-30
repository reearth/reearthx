#!/usr/bin/env bash
# Applies each mutant in a mutant list to a throwaway copy of the module and fails if the named tests still pass.
# List format: tab-separated file, old text, new text, package, test regex. Blank lines and lines starting with # are skipped.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
list="${1:-$root/tools/mutants.txt}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

copy_module() {
	rm -rf "$work/mod"
	mkdir "$work/mod"
	tar -C "$root" --exclude=.git -cf - . | tar -C "$work/mod" -xf -
}

field() { printf '%s\n' "$line" | cut -f "$1"; }

failures=0
lineno=0

while IFS= read -r line || [[ -n "$line" ]]; do
	lineno=$((lineno + 1))
	[[ -z "$line" || "$line" == \#* ]] && continue
	file="$(field 1)" old="$(field 2)" new="$(field 3)" pkg="$(field 4)" regex="$(field 5)"
	label="$list:$lineno $file"
	if [[ -z "$file" || -z "$old" || -z "$pkg" || -z "$regex" ]]; then
		echo "FAIL $label: malformed line, want 5 tab-separated fields"
		failures=$((failures + 1))
		continue
	fi

	if ! grep -qFx -- "$pkg $regex" "$work/baseline" 2>/dev/null; then
		if ! (cd "$root" && go test -v -vet=off -count=1 -run "$regex" "$pkg" >"$work/out" 2>&1 </dev/null); then
			echo "FAIL $label: tests fail without the mutant, so a kill proves nothing"
			cat "$work/out"
			failures=$((failures + 1))
			continue
		fi
		if ! grep -qE -- '^--- PASS: ' "$work/out"; then
			echo "FAIL $label: regex matches no test in $pkg: $regex"
			failures=$((failures + 1))
			continue
		fi
		echo "$pkg $regex" >>"$work/baseline"
	fi

	copy_module
	if ! OLD="$old" NEW="$new" perl -0777 -i -pe '$n += s/\Q$ENV{OLD}\E/$ENV{NEW}/g; END { exit($n == 1 ? 0 : 3) }' "$work/mod/$file"; then
		echo "FAIL $label: old text must occur exactly once: $old"
		failures=$((failures + 1))
		continue
	fi
	if ! (cd "$work/mod" && go build "$pkg" >"$work/out" 2>&1 </dev/null); then
		echo "FAIL $label: mutant does not compile"
		cat "$work/out"
		failures=$((failures + 1))
		continue
	fi
	if (cd "$work/mod" && go test -vet=off -count=1 -run "$regex" "$pkg" >"$work/out" 2>&1 </dev/null); then
		echo "SURVIVED $label: $old => $new"
		failures=$((failures + 1))
		continue
	fi
	killers="$(grep -E -- '^ *--- FAIL: Test' "$work/out" | sed -E 's/^ *--- FAIL: //; s/ \(.*//' | paste -sd ' ' - || true)"
	if [[ -z "$killers" ]]; then
		echo "FAIL $label: go test failed with no failing test, so the mutant broke the test build"
		cat "$work/out"
		failures=$((failures + 1))
	else
		echo "killed $label by $killers"
	fi
done <"$list"

if ((failures > 0)); then
	echo "$failures mutant check(s) failed"
	exit 1
fi
echo "all mutants killed"
