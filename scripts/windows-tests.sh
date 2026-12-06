#!/usr/bin/env bash
# Runs the tests of every package as Windows binaries under wine, to catch
# Windows-only failures before pushing (`task ci:windows`). Packages build
# and run in parallel; the binaries, their output and the wine prefix live
# in ~/.cache/rho/ci-windows, so the user's own wine setup is not touched.
# Without wine it says so and exits 0.
set -euo pipefail

if ! command -v wine >/dev/null 2>&1; then
	echo "ci:windows: wine is not installed; skipping the Windows tests"
	exit 0
fi

cd "$(dirname "$0")/.."
root=$(pwd)
module=$(go list -m)
cache="${XDG_CACHE_HOME:-$HOME/.cache}/rho/ci-windows"
rm -rf "${cache:?}/bin" "${cache:?}/out"
mkdir -p "$cache/bin" "$cache/out"

export WINEDEBUG=-all WINEPREFIX="$cache/prefix"
if [ ! -d "$WINEPREFIX" ]; then
	echo "ci:windows: creating the wine prefix in $WINEPREFIX"
	wineboot -i >/dev/null 2>&1
fi

# Tests that need what the wine prefix lacks: Git Bash (the bash tool), a
# Windows go (to build test extensions) or Windows link removal. The
# Windows CI job still runs them.
skip='^(TestSteeringSkipsRemainingTools|TestFollowUpDeliveredAfterTurn|TestApprovalWithoutAUser|TestProjectRootThroughALink'
skip+='|TestCrashedExtensionRestarts|TestStoppedExtensionIsNotRestarted'
skip+='|TestHeadlessApproval|TestInterruptMidStream|TestKilledMidTurnThenContinue|TestExtensionCrashMidTurn|TestExtensionHookCrashBlocksTheCall)$'

# run_one builds and runs one package's tests, printing one line, and the
# failures when there are any. xargs calls it through bash -c.
# shellcheck disable=SC2329
run_one() {
	local pkg=$1
	local name=${pkg//\//_}
	local dir="$root${pkg#"$module"}"
	local exe="$cache/bin/$name.exe" out="$cache/out/$name.txt"
	local start=$SECONDS
	if ! GOOS=windows go test -c -o "$exe" "$pkg" >"$out" 2>&1; then
		printf 'FAIL %s (build)\n%s\n' "$pkg" "$(cat "$out")"
		return 1
	fi
	if (cd "$dir" && wine "$exe" -test.skip "$skip" -test.timeout 5m >"$out" 2>&1); then
		printf 'ok   %s %ds\n' "$pkg" $((SECONDS - start))
		return 0
	fi
	printf 'FAIL %s %ds\n%s\n' "$pkg" $((SECONDS - start)) \
		"$(grep -E -A10 '^[[:space:]]*--- FAIL|^panic:' "$out" | head -80 || tail -20 "$out")"
	return 1
}
export -f run_one
export root module cache skip

jobs=$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 2)
jobs=$(((jobs + 1) / 2))
status=0
# shellcheck disable=SC2016 # $0 expands in the bash that xargs starts
go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... | grep . |
	xargs -P "$jobs" -n 1 bash -c 'run_one "$0"' || status=1
if [ "$status" -ne 0 ]; then
	echo "ci:windows: failures above; full output in $cache/out"
fi
exit "$status"
