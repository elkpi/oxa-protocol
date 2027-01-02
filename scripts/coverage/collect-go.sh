#!/usr/bin/env bash
set -euo pipefail

ROOT=${OXA_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
mkdir -p "$ROOT/coverage"
PROFILE="$ROOT/coverage/go.coverprofile"

(
  cd "$ROOT/go"
  go test ./... -race -covermode=atomic -coverpkg=./... -coverprofile="$PROFILE"
)

python3 "$ROOT/scripts/coverage/diff_coverage.py" \
  --repo-root "$ROOT" convert-go \
  --input "$PROFILE" --output "$ROOT/coverage/go.lcov"
