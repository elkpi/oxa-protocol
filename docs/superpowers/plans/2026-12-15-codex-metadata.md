# Codex 元数据检查器 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 落实已确认的方案 B：五语言独立检查请求体或 turn JSON，不改变 Responses 转换。

**Architecture:** 先定义 `spec/23-codex-metadata.md`、字段清单和共享输入/报告，再分别在五个包实现。层级、类型和来源分开，失败时没有部分输出；显式选择才提取 `ui_locale`。

**Tech Stack:** Go、TypeScript、Rust、Python、C++ 各自的现有 JSON 能力，无新增运行时依赖。

**Spec:** 已批准的 [调研报告](../../research/codex-client-metadata.md) §6–8，仓库契约见 `spec/23-codex-metadata.md`。

## Global Constraints

- 基于 `v4.0.0`，不修改版本、IR、Loss、转换器或网络层，不提交、不发布。主会话串行。
- 每项最长 20 分钟，命令 300 秒；超时或验证异常停止并查因。凭证、临时构建放在仓库外，结束清除；保留未提交分支。

## Review Focus

1. 转义后的重复键也必须拒绝，内层故障不能影响普通解码。
2. 同名键分层，未知键和带点的键不能伪造路径，按源顺序输出。
3. 多字节、嵌套、字符串内的分隔符与超限输入。
4. 值不进入报告或错误；显式取值后出现结构错误仍丢弃全部结果。
5. 请求体与头部分开检查，WS 附加键不会被当作传输指令。

### Task 1: 协议基线与共享验收

- [x] 澄清 `spec/11-mapping-openai-responses.md`，编写 `spec/23-codex-metadata.md` 和 `docs/codex-metadata-fields.json`。清单区分外层 18 个与 turn 内 30 个内置键及内层观测键。
- [x] `vectors/responses/nonstream/codex-*.json` 增加 A1–A6。先验证旧 manifest 失败，再在 go/ 执行 `go run ./cmd/veccheck -root .. -write-manifest`；`make vectors` 通过，原 970 条不变，合计 976 条。
- [x] `testdata/codex-metadata.json` 保存原文、输入模式、限制及完整期望报告；用清单与上述五类边界生成或核对语料。每种语言断言完整结构相等。

## 每个包各一次红绿循环

每行是单独的工作单元，接口均为 `inspect_request(raw, options)` 和 `inspect_turn(raw, options)` 返回 `Report`，命名遵循该语言习惯。先加表驱动测试并确认缺少入口而失败，再实现字节、深度、键数检查（Go/TS/C++/Python 使用各自的结构扫描器，Rust 基于 `serde_json` 并限制成员收集），按路径分类；每行的测试通过后才进入下一项。

### Task 2: Go

- [x] `go/openai/codex/inspect_test.go` → `inspect.go`；`go test -count=1 ./...`、`go vet ./...`。
### Task 3: TS

- [x] `ts/test/codex.test.ts` → `ts/src/openai/codex/index.ts` 与 `ts/package.json`；`npm test`、`npm run check`、打包检查。
### Task 4: Rust

- [x] `rust/crates/oxa-responses/tests/codex.rs` → `src/codex.rs` 与 `src/lib.rs`；`cargo test --workspace --locked`。
### Task 5: Python

- [x] `python/tests/test_codex.py` → `python/src/oxa/openai/codex.py`；`python -m unittest`、`mypy`、`ruff`。
### Task 6: C++

- [x] `cpp/tests/test_codex.cpp` → `cpp/include/oxa/openai/codex.hpp`、`cpp/src/openai/codex.cpp`、CMake 与总头；CMake 构建，`ctest --output-on-failure`。

### Task 7: 汇总

- [x] `README.md`、`spec/README.md` 与 `docs/codex-metadata.md`：五语言入口、输出及限制、不记录原值、不会自动准入。核对包导出和计数、工作树与 `git diff --check`；报告实测及缺口。
