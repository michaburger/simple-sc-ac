#!/bin/sh
# Quick check before every commit: formatting, go.mod, vet and all tests.
# See docs/testing.md.
set -eu
cd "$(dirname "$0")/.."
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "gofmt: these files need formatting:"
	echo "$unformatted"
	exit 1
fi
go mod tidy -diff
go vet ./...
go test "$@" ./...
echo "check passed"
