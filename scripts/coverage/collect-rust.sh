#!/usr/bin/env bash
set -euo pipefail

ROOT=${OXA_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
OUT_DIR="$ROOT/coverage/rust"
PROFILE_DIR="$OUT_DIR/profraw"
mkdir -p "$OUT_DIR" "$PROFILE_DIR"
rm -f "$PROFILE_DIR"/*.profraw

cd "$ROOT/rust"
export CARGO_TARGET_DIR="$ROOT/rust/target/coverage"
export LLVM_PROFILE_FILE="$PROFILE_DIR/%p-%m.profraw"
export CARGO_INCREMENTAL="${CARGO_INCREMENTAL:-0}"
export CARGO_PROFILE_DEV_DEBUG="${CARGO_PROFILE_DEV_DEBUG:-0}"
export RUSTFLAGS="${RUSTFLAGS:+$RUSTFLAGS }-C instrument-coverage"

cargo test --workspace --locked --lib --bins --tests --no-run --message-format=json \
  > "$OUT_DIR/cargo-artifacts.json"

python3 - "$OUT_DIR/cargo-artifacts.json" "$OUT_DIR/executables.txt" <<'PY'
import json
import sys
from pathlib import Path

artifacts = Path(sys.argv[1]).read_text(encoding="utf-8")
executables: list[str] = []
seen: set[str] = set()
for line in artifacts.splitlines():
    try:
        msg = json.loads(line)
    except json.JSONDecodeError:
        continue
    if msg.get("reason") != "compiler-artifact":
        continue
    profile = msg.get("profile") or {}
    exe = msg.get("executable")
    if exe and profile.get("test") and exe not in seen:
        seen.add(exe)
        executables.append(exe)
if not executables:
    raise SystemExit("cargo produced no test executables")
Path(sys.argv[2]).write_text("\n".join(executables) + "\n", encoding="utf-8")
PY

cargo test --workspace --locked --lib --bins --tests

SYSROOT=$(rustc --print sysroot)
HOST=$(rustc -vV | awk '/^host:/ {print $2}')
BIN_DIR="$SYSROOT/lib/rustlib/$HOST/bin"
LLVM_COV="$BIN_DIR/llvm-cov"
LLVM_PROFDATA="$BIN_DIR/llvm-profdata"
if [[ ! -x "$LLVM_COV" || ! -x "$LLVM_PROFDATA" ]]; then
  echo "missing llvm-tools at $BIN_DIR; run: rustup component add llvm-tools-preview" >&2
  exit 1
fi

"$LLVM_PROFDATA" merge -sparse "$PROFILE_DIR" -o "$OUT_DIR/merged.profdata"

mapfile -t EXECUTABLES < "$OUT_DIR/executables.txt"
COV_CMD=(
  "$LLVM_COV" export -format=lcov
  "-instr-profile=$OUT_DIR/merged.profdata"
  "-ignore-filename-regex=(\.cargo/registry|\.rustup/toolchains|(^|/)target/|(^|/)tests/|(^|/)examples/|(^|/)benches/)"
  "${EXECUTABLES[0]}"
)
for exe in "${EXECUTABLES[@]:1}"; do
  COV_CMD+=(-object "$exe")
done
"${COV_CMD[@]}" > "$ROOT/coverage/rust.lcov"
