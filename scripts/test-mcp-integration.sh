#!/bin/sh
set -eu

repo_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repo_dir"

if command -v go >/dev/null 2>&1; then
  go_bin=$(command -v go)
elif [ -x /usr/local/go/bin/go ]; then
  go_bin=/usr/local/go/bin/go
else
  printf '%s\n' 'Go is required (checked PATH and /usr/local/go/bin/go).' >&2
  exit 1
fi

"$go_bin" test -count=1 -p=1 ./internal/transport/mcp ./internal/runtime ./cmd/server
