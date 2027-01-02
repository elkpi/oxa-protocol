#!/usr/bin/env bash
set -euo pipefail

ROOT=${OXA_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
V8_DIR="$ROOT/coverage/ts-v8"
C8_DIR="$ROOT/coverage/ts-c8"
OUT="$ROOT/coverage/ts.lcov"

rm -rf "$V8_DIR" "$C8_DIR"
mkdir -p "$V8_DIR" "$C8_DIR"

cd "$ROOT/ts"
npm run build:test
NODE_V8_COVERAGE="$V8_DIR" node scripts/run-tests.mjs
NODE_V8_COVERAGE="$V8_DIR" node "$ROOT/scripts/coverage/ts-import-all.mjs" "$ROOT/ts/dist-test/src"
npx --no-install c8 report \
  --temp-directory "$V8_DIR" \
  --reporter=lcovonly \
  --report-dir "$C8_DIR"
cp "$C8_DIR/lcov.info" "$OUT"
