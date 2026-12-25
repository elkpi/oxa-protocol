# oxa performance baseline

Non-normative measurement tooling for the approved optimization plan (PERF-01).
It uses one deterministic, shared workload corpus so every language runner
measures the same inputs. The suite is a local baseline and historical
comparison aid, not a protocol-conformance gate and not a cross-language
ranking.

## Quick start

```bash
# Run all five implementations pinned to one core (recommended on big.LITTLE CPUs):
taskset -c 7 env GOMAXPROCS=1 GOFLAGS=-p=1 CARGO_BUILD_JOBS=1 \
  CMAKE_BUILD_PARALLEL_LEVEL=1 python3 -B benchmarks/run.py \
  --languages go,ts,python,cpp,rust --output /tmp/oxa-baseline.json

# Run a subset or a quick smoke:
make bench BENCH_ARGS='--languages go,ts,python,cpp --output /tmp/oxa-baseline.json'
python3 -B benchmarks/run.py --languages go --sample-ms 1 --samples 1

# Generate only the workload corpus:
python3 -B benchmarks/generate.py --out /tmp/oxa-bench-workloads
```

`make bench` calls `python3 -B benchmarks/run.py $(BENCH_ARGS)`. All languages
default to `go,ts,python,cpp,rust`; select a subset with `--languages` when a
toolchain is intentionally unavailable. The Rust runner is
`rust/crates/oxa-vectest/examples/bench.rs` and runs with
`cargo run --release --example bench -p oxa-vectest -- ...`; pin it to one core
on heterogeneous CPUs and keep `CARGO_BUILD_JOBS=1`.

## Shared workloads

The generator writes compact JSON/JSONL files and `manifest.json` with SHA-256
digests, byte sizes, operations, and parameters. Generated files and build
outputs are not committed.

| Workload | Shape | Operations | Languages |
|---|---|---|---|
| `chat_text` | 512-message Chat Completions request (~55 KB) | `decode_request_json`, `encode_request` | all |
| `chat_tools` | Chat Completions request with 128 function tools (~25 KB) | `decode_request_json`, `encode_request` | all |
| `responses_containers` | Responses request with 8 nested `namespace`/`toolbox` levels around 64 tools (~7 KB) | `decode_request_json`, `encode_request` | all |
| `anthropic_nested_tool_result` | Anthropic request with 4 tool-result pairs × 128 child blocks (~37 KB) | `decode_request_json`, `encode_request` | all |
| `anthropic_schema_no_ref` | Anthropic strict request with an 8-level nested, 64-property schema and no `$ref` (~3 KB) | `encode_request_strict_schema` (host validation enabled) | all |
| `chat_stream_text` | 2,051 Chat chunks; 2,048 text fragments (32 chars each) | `stream_decode`, `stream_encode` | all |
| `chat_stream_tools` | 419 Chat chunks; 32 tools × 12 argument fragments | `stream_decode`, `stream_encode` | all |
| `responses_stream_text` | 1,031 Responses events; 1,024 text deltas | `stream_decode`, `stream_encode` | all |
| `gemini_stream_text` | 1,025 Gemini chunks; 1,025 text deltas | `stream_decode`, `stream_encode` | all |
| `sse_chunked` | 256 SSE events (192-char payloads) split into 13-byte chunks | `sse_decode` | ts |

`manifest.json` is the authoritative catalog for the runner's completeness
check: a missing or extra `(workload, operation)` result fails the run.

## Metrics and method

- Every runner validates the workload once before timing: zero losses, expected
  message/tool/event counts, and non-null strict encode output. A validation
  failure exits non-zero.
- Go uses `testing.B` with `-benchmem`; `bytes_per_op` and `allocs_per_op` are
  medians from `-count`.
- TypeScript, Python, C++, and Rust use a warmup call, a doubling calibration
  to at least 20 ms, then `samples` timed batches sized to `--sample-ms`
  (default 100 ms, 5 samples). The orchestrator reports nearest-rank p95 and
  median ns/op.
- Python additionally reports `peak_bytes_per_op` from a separate
  `tracemalloc` pass; it does not affect timing. Other runners currently report
  timing only.
- Reports include commit, platform/machine, CPU model, Python version, and
  selected tool versions. Compare results only within the same language,
  runner, machine, CPU core type, and build mode. On heterogeneous CPUs
  (Android big.LITTLE), pin the whole run to one core and limit build jobs to
  one. Do not use absolute numbers to rank different runtimes against one
  another.
