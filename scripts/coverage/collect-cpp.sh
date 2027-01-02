#!/usr/bin/env bash
set -euo pipefail

ROOT=${OXA_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
BUILD="$ROOT/coverage/cpp-build"
INIT="$ROOT/coverage/cpp-initial.info"
TEST="$ROOT/coverage/cpp-test.info"
OUT="$ROOT/coverage/cpp.lcov"
mkdir -p "$ROOT/coverage"
rm -rf "$BUILD"

cmake -S "$ROOT/cpp" -B "$BUILD" -DCMAKE_BUILD_TYPE=Debug -DOXA_COVERAGE=ON
cmake --build "$BUILD" --parallel
lcov --capture --initial --directory "$BUILD" --output-file "$INIT"
ctest --test-dir "$BUILD" --output-on-failure
lcov --capture --directory "$BUILD" --output-file "$TEST"
lcov -a "$INIT" -a "$TEST" --output-file "$OUT"
