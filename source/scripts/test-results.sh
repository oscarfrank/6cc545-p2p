#!/bin/sh
# Write docs/test-results.txt: toolchain, commit, build, vet, module
# verification, the verbose test and acceptance runs, and the race run
# (the last two include the acceptance build tag). Every step runs even
# if an earlier one fails; the summary at the end lists each exit code.
set -u
cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
out=../docs/test-results.txt

step() {
	name=$1
	shift
	echo "\$ $*"
	"$@" 2>&1
	code=$?
	echo "[exit $code]"
	echo
	summary="$summary$name=$code "
}

summary=""
{
	echo "Generated: $(date -u '+%Y-%m-%d %H:%M:%S UTC')"
	echo "Commit: $(git rev-parse --short HEAD 2>/dev/null || echo unknown)$(git diff --quiet HEAD -- . 2>/dev/null || echo ' (uncommitted changes)')"
	echo "Toolchain: $(go version)"
	echo
	step build go build ./...
	step vet go vet ./...
	step verify go mod verify
	step test go test ./... -v -count=1 -timeout 60s
	step acceptance go test -tags acceptance ./... -v -count=1 -timeout 60s
	step race go test -race -tags acceptance ./... -count=1 -timeout 120s
	echo "Summary: $summary"
} >"$out"
tail -n 1 "$out"
case $summary in *=[1-9]*) exit 1 ;; esac
