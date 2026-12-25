<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# 性能基线与测量方法

**调查日期：** 2026-12-25

**基线：** `main` 提交 `65208b81`（`chore(release): prepare v4.4.0`），v4.4.0，1132 条共享向量。本记录只描述基准工具与一次本机测量快照，不定义协议行为，也不构成性能门槛。

**范围：** `benchmarks/` 共享负载生成器、编排脚本，以及 Go、TypeScript、Python、C++、Rust 五种语言的 runner。本记录的五语言数据均在 Android 大小核设备上固定到 `cpu7`（Cortex-X3）单核后重新测量，替换了先前未绑定核心的初版数据。

## 工具与命令

```bash
python3 -B -m unittest discover -s benchmarks -p 'test_*.py' -v
python3 -B benchmarks/generate.py --out /tmp/oxa-bench-workloads
taskset -c 7 env GOMAXPROCS=1 GOFLAGS=-p=1 CARGO_BUILD_JOBS=1 \
  OMP_NUM_THREADS=1 OPENBLAS_NUM_THREADS=1 UV_THREADPOOL_SIZE=1 \
  CMAKE_BUILD_PARALLEL_LEVEL=1 python3 -B benchmarks/run.py \
  --workloads /tmp/oxa-bench-workloads --languages go,ts,python,cpp,rust \
  --sample-ms 100 --samples 5 --output /tmp/oxa-baseline-pinned.json
```

`benchmarks/README.md` 说明完整负载目录、单项运行命令和结果字段。生成器每次输出字节一致，`manifest.json` 记录每个文件的大小与 SHA-256。

Rust 额外验证命令（全部固定 `cpu7` 单核、`CARGO_BUILD_JOBS=1`）：

```bash
cd rust
taskset -c 7 env CARGO_BUILD_JOBS=1 cargo build --release --example bench -p oxa-vectest
taskset -c 7 ./target/release/examples/bench --workloads /tmp/oxa-bench-workloads \
  --sample-ms 100 --samples 5
taskset -c 7 env CARGO_BUILD_JOBS=1 cargo test --workspace
taskset -c 7 cargo fmt --all -- --check
```

`cargo test --workspace`（93 个测试进程，755 通过、0 失败）与 `cargo fmt --all -- --check` 均已通过；release 示例构建约 2 分 19 秒，workspace 测试构建约 2 分 03 秒。

## 负载摘要

| 负载 | 文件 | 字节数 | 参数 |
|---|---|---:|---|
| `chat_text` | `chat_text.json` | 54,967 | 512 条用户/助手消息 |
| `chat_tools` | `chat_tools.json` | 24,703 | 128 个 function 工具 |
| `responses_containers` | `responses_containers.json` | 7,172 | 8 层 `namespace`/`toolbox`，64 个叶子工具 |
| `anthropic_nested_tool_result` | `anthropic_nested_tool_result.json` | 37,209 | 4 组 tool_use/tool_result，每组 result 128 个子块 |
| `anthropic_schema_no_ref` | `anthropic_schema_no_ref.json` | 2,854 | 8 层数组、64 个必填属性的无引用 schema |
| `chat_stream_text` | `chat_stream_text.jsonl` | 391,660 | 2,051 行；2,048 个 32 字符文本片段 |
| `chat_stream_tools` | `chat_stream_tools.jsonl` | 88,784 | 419 行；32 工具 × 12 参数片段 |
| `responses_stream_text` | `responses_stream_text.jsonl` | 273,602 | 1,031 行；1,024 个文本 delta |
| `gemini_stream_text` | `gemini_stream_text.jsonl` | 177,438 | 1,025 行；1,025 个文本 delta |
| `sse_chunked` | `sse_chunked.json` | 75,924 | 256 个 SSE 事件，按 13 字节切块（仅 TypeScript） |

生成文件 SHA-256（与 `manifest.json` 一致）：

```text
74041ba7deced7e34cd022466ec2a01841a064c18fe3d959e4f3a5054c68dcb9  anthropic_nested_tool_result
21261972c0b2ead56531d5a8eb9e9c4b40f52466a25eab8005143d8f54cd3a41  anthropic_schema_no_ref
35c1037b27ec00cbe37f2b16dc85cd227dd74667367b8e7adfc5d906d1db2a70  chat_stream_text
a3529a5e43782edc9e414485f3060fd668a84482c6b149b3a64f5a4a143b78df  chat_stream_tools
ca0f4de30e8ad4ac99fbc4f60419eedaaa47c56cf00c4fb6af3fca23704308a5  chat_text
e60cbf57ab9fa200e6863d1ccbda0b7cc5da713a4aa8fe96ebbad3f12be925d4  chat_tools
db7605b399bdc55e6be181a17dad7f668eb716a5c79021b9ee10abb2dcc4f82b  gemini_stream_text
0fc95dde272cb9c7d9d2f1f713f63fc944d4ca25056de6df0b78618f3f36409d  responses_containers
5ec2208369623617d5c2ba42137afe9d179307a6cedaeb9902b56c6d3b29727a  responses_stream_text
1f8ae258aabdac77496468a7072274bd48494aaa070f6fa5f30398a12a60f4f4  sse_chunked
```

## 测量环境与方法

- 主机：Linux 5.15.153-android13-8-30958972-abS911BXXS8DYI3-aarch64（Android 内核，glibc 2.41），8 个逻辑 CPU。
- CPU 拓扑：`cpu0-2` Cortex-A510（2.016 GHz），`cpu3-4` Cortex-A715（2.803 GHz），`cpu5-6` Cortex-A710（2.803 GHz），`cpu7` Cortex-X3（3.36 GHz）。
- **全部测量固定到单个 `cpu7`（Cortex-X3）**，使用 `taskset -c 7`；同时设置 `GOMAXPROCS=1`、`GOFLAGS=-p=1`、`CARGO_BUILD_JOBS=1`、`CMAKE_BUILD_PARALLEL_LEVEL=1` 等单核构建限制，避免大小核迁移和并行编译互相干扰。CPU 频率调节仍由系统动态管理，未固定 governor；这是本快照的系统噪声来源之一。
- 工具链：Go 1.24.4（linux/arm64）、Node v24.18.0、Python 3.12.13、CMake 3.31.6、g++ 14.2.0（Release）、cargo/rustc 1.97.1。
- 每个 runner 先验证负载：零 loss、关键消息/工具/事件数量符合预期、strict 编码非空。验证失败即退出非零。
- Go 使用 `go test ./benchmarks -bench '^BenchmarkWorkloads$' -benchmem -benchtime=100ms -count=5`；表中 `Bytes/op`、`Allocs/op` 为 5 个样本的中位数。
- TypeScript、Python、C++、Rust 使用预热 + 至少 20 ms 的倍增校准，再按 `--sample-ms=100` 运行 5 个计时批次；每批内部迭代次数按校准结果固定。Python 另用 `tracemalloc` 单独测量一次 `peak_bytes_per_op`，不参与计时。
- `p95` 是 5 个样本的最近秩 p95，样本数较少时等于或接近最大值；这只是一份快照，不是统计上严格的尾延迟分布。
- 绝对耗时只用于同语言、同 runner、同机器、同构建模式、同核心类型的前后对比；不用于跨语言排名。表中数值为单次固定核运行，存在系统噪声。

## Go

| Workload | Operation | Median ms | p95 ms | Bytes/op | Allocs/op |
|---|---|---:|---:|---:|---:|
| `anthropic_nested_tool_result` | `decode_request_json` | 16.614 | 17.023 | 7,139,153 | 111,373 |
| `anthropic_nested_tool_result` | `encode_request` | 0.339 | 0.343 | 331,707 | 3,730 |
| `anthropic_schema_no_ref` | `encode_request_strict_schema` | 0.244 | 0.247 | 139,598 | 3,553 |
| `chat_stream_text` | `stream_decode` | 62.131 | 64.111 | 37,350,196 | 510,719 |
| `chat_stream_text` | `stream_encode` | 0.462 | 0.470 | 459,832 | 10,256 |
| `chat_stream_tools` | `stream_decode` | 17.923 | 18.091 | 11,414,322 | 152,625 |
| `chat_stream_tools` | `stream_encode` | 0.297 | 0.331 | 242,588 | 4,421 |
| `chat_text` | `decode_request_json` | 7.040 | 7.193 | 3,290,656 | 42,865 |
| `chat_text` | `encode_request` | 0.577 | 0.584 | 323,120 | 6,540 |
| `chat_tools` | `decode_request_json` | 3.771 | 3.849 | 2,494,238 | 30,572 |
| `chat_tools` | `encode_request` | 0.022 | 0.022 | 16,520 | 146 |
| `gemini_stream_text` | `stream_decode` | 27.718 | 29.237 | 12,559,868 | 219,444 |
| `gemini_stream_text` | `stream_encode` | 0.366 | 0.380 | 582,869 | 6,161 |
| `responses_containers` | `decode_request_json` | 2.226 | 2.252 | 1,304,130 | 13,435 |
| `responses_containers` | `encode_request` | 4.300 | 4.353 | 1,174,084 | 19,794 |
| `responses_stream_text` | `stream_decode` | 25.280 | 25.992 | 9,275,752 | 133,007 |
| `responses_stream_text` | `stream_encode` | 3.538 | 3.579 | 17,865,712 | 3,109 |

## TypeScript

| Workload | Operation | Median ms | p95 ms |
|---|---|---:|---:|
| `anthropic_nested_tool_result` | `decode_request_json` | 5.016 | 5.805 |
| `anthropic_nested_tool_result` | `encode_request` | 0.099 | 0.651 |
| `anthropic_schema_no_ref` | `encode_request_strict_schema` | 0.520 | 0.910 |
| `chat_stream_text` | `stream_decode` | 74.780 | 89.289 |
| `chat_stream_text` | `stream_encode` | 0.122 | 0.131 |
| `chat_stream_tools` | `stream_decode` | 21.454 | 24.233 |
| `chat_stream_tools` | `stream_encode` | 0.086 | 0.246 |
| `chat_text` | `decode_request_json` | 4.169 | 5.025 |
| `chat_text` | `encode_request` | 0.193 | 0.202 |
| `chat_tools` | `decode_request_json` | 3.355 | 3.555 |
| `chat_tools` | `encode_request` | 0.027 | 0.047 |
| `gemini_stream_text` | `stream_decode` | 20.233 | 26.646 |
| `gemini_stream_text` | `stream_encode` | 0.078 | 0.080 |
| `responses_containers` | `decode_request_json` | 1.690 | 2.225 |
| `responses_containers` | `encode_request` | 1.438 | 1.593 |
| `responses_stream_text` | `stream_decode` | 18.253 | 23.706 |
| `responses_stream_text` | `stream_encode` | 0.046 | 0.052 |
| `sse_chunked` | `sse_decode` | 7.373 | 9.664 |

## Python

| Workload | Operation | Median ms | p95 ms | Peak bytes/op |
|---|---|---:|---:|---:|
| `anthropic_nested_tool_result` | `decode_request_json` | 6.954 | 7.027 | 914,598 |
| `anthropic_nested_tool_result` | `encode_request` | 0.783 | 0.792 | 109,678 |
| `anthropic_schema_no_ref` | `encode_request_strict_schema` | 0.870 | 0.874 | 140,722 |
| `chat_stream_text` | `stream_decode` | 86.859 | 87.708 | 681,728 |
| `chat_stream_text` | `stream_encode` | 1.611 | 1.621 | 2,280 |
| `chat_stream_tools` | `stream_decode` | 24.632 | 24.739 | 319,408 |
| `chat_stream_tools` | `stream_encode` | 0.734 | 0.745 | 444,016 |
| `chat_text` | `decode_request_json` | 5.172 | 5.186 | 902,965 |
| `chat_text` | `encode_request` | 1.813 | 1.825 | 104,553 |
| `chat_tools` | `decode_request_json` | 6.153 | 6.225 | 1,121,373 |
| `chat_tools` | `encode_request` | 0.122 | 0.123 | 50,159 |
| `gemini_stream_text` | `stream_decode` | 47.996 | 48.472 | 229,057 |
| `gemini_stream_text` | `stream_encode` | 0.734 | 0.737 | 2,476 |
| `responses_containers` | `decode_request_json` | 4.022 | 4.062 | 481,185 |
| `responses_containers` | `encode_request` | 2.411 | 2.422 | 67,457 |
| `responses_stream_text` | `stream_decode` | 28.262 | 28.497 | 495,880 |
| `responses_stream_text` | `stream_encode` | 1.126 | 1.128 | 68,429 |

## C++

| Workload | Operation | Median ms | p95 ms |
|---|---|---:|---:|
| `anthropic_nested_tool_result` | `decode_request_json` | 1.558 | 1.572 |
| `anthropic_nested_tool_result` | `encode_request` | 0.297 | 0.298 |
| `anthropic_schema_no_ref` | `encode_request_strict_schema` | 0.261 | 0.263 |
| `chat_stream_text` | `stream_decode` | 10.230 | 10.247 |
| `chat_stream_text` | `stream_encode` | 1.502 | 1.505 |
| `chat_stream_tools` | `stream_decode` | 3.206 | 3.218 |
| `chat_stream_tools` | `stream_encode` | 0.560 | 0.564 |
| `chat_text` | `decode_request_json` | 1.387 | 1.392 |
| `chat_text` | `encode_request` | 0.346 | 0.347 |
| `chat_tools` | `decode_request_json` | 0.810 | 0.815 |
| `chat_tools` | `encode_request` | 0.169 | 0.170 |
| `gemini_stream_text` | `stream_decode` | 2.677 | 2.682 |
| `gemini_stream_text` | `stream_encode` | 0.741 | 0.744 |
| `responses_containers` | `decode_request_json` | 0.421 | 0.422 |
| `responses_containers` | `encode_request` | 3.462 | 3.473 |
| `responses_stream_text` | `stream_decode` | 3.496 | 3.517 |
| `responses_stream_text` | `stream_encode` | 0.685 | 0.688 |

## Rust

| Workload | Operation | Median ms | p95 ms |
|---|---|---:|---:|
| `anthropic_nested_tool_result` | `decode_request_json` | 2.824 | 2.844 |
| `anthropic_nested_tool_result` | `encode_request` | 0.331 | 0.333 |
| `anthropic_schema_no_ref` | `encode_request_strict_schema` | 0.287 | 0.288 |
| `chat_stream_text` | `stream_decode` | 14.984 | 15.075 |
| `chat_stream_text` | `stream_encode` | 0.209 | 0.210 |
| `chat_stream_tools` | `stream_decode` | 5.799 | 5.827 |
| `chat_stream_tools` | `stream_encode` | 0.125 | 0.125 |
| `chat_text` | `decode_request_json` | 1.414 | 1.424 |
| `chat_text` | `encode_request` | 0.338 | 0.339 |
| `chat_tools` | `decode_request_json` | 12.360 | 12.380 |
| `chat_tools` | `encode_request` | 0.111 | 0.111 |
| `gemini_stream_text` | `stream_decode` | 4.635 | 4.655 |
| `gemini_stream_text` | `stream_encode` | 0.143 | 0.144 |
| `responses_containers` | `decode_request_json` | 1.544 | 1.555 |
| `responses_containers` | `encode_request` | 1.329 | 1.340 |
| `responses_stream_text` | `stream_decode` | 4.520 | 4.537 |
| `responses_stream_text` | `stream_encode` | 0.118 | 0.118 |

Rust 验证结果：固定 `cpu7` 单核的 release 基准示例成功构建并运行全部 17 个共享用例；`cargo test --workspace`（755 通过、0 失败）与 `cargo fmt --all -- --check` 通过。Rust 的 `chat_tools/decode_request_json` 在本快照中为 12.360 ms，明显高于其同语言其他请求路径，列为后续优化调查的观察项。

## 基线观察（仅作后续优化定位，不作跨语言比较）

- 固定到同一 Cortex-X3 核心后，Go 的 `anthropic_nested_tool_result/decode_request_json` 为 16.614 ms、7.1 MB/op、111,373 allocs/op；`responses_containers/encode_request` 为 4.300 ms。未绑定核心时观察到的更高耗时受大小核迁移影响，不再作为基线。
- 流式解码仍是主要耗时项：Go 的 `chat_stream_text/stream_decode` 为 62.131 ms、37.4 MB/op；`chat_stream_tools/stream_decode` 为 17.923 ms。TypeScript 的 `sse_chunked/sse_decode` 为 7.373 ms，作为 PERF-10 的对比起点。
- `anthropic_schema_no_ref/encode_request_strict_schema` 在五种语言中均低于 1 ms；PERF-05 的收益需要结合更大 schema 样本或调用计数观察。
- Rust 的 `chat_tools/decode_request_json` 为 12.360 ms，而 `chat_text/decode_request_json` 为 1.414 ms；这是后续 PERF-04 工具声明路径调查的起点。
