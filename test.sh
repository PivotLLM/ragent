#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"

unformatted="$(gofmt -l $(find . -name '*.go' -not -path './.git/*'))"
if [ -n "$unformatted" ]; then
  printf 'gofmt required:\n%s\n' "$unformatted" >&2
  exit 1
fi

go test ./...
go build ./cmd/ragent
