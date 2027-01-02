#!/usr/bin/env bash
set -euo pipefail

ROOT=${OXA_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
mkdir -p "$ROOT/coverage"
export COVERAGE_FILE="$ROOT/coverage/python.coverage"

cd "$ROOT/python"
PYTHONPATH=src PYTHONDONTWRITEBYTECODE=1 python3 -m coverage run --source=src/oxa -m unittest discover -s tests
PYTHONDONTWRITEBYTECODE=1 python3 -m coverage lcov -o "$ROOT/coverage/python.lcov"
