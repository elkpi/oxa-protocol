# 增量单测覆盖率（scripts/coverage）

本目录实现 oxa 五语言仓库的增量（diff）行覆盖率：统计 `git diff -U0` 变更行中
被各语言测试实际执行的可执行行占比，按语言 80% 门槛判定；CI 试运行阶段只报告不阻断。

## 本地用法

```bash
# 未提交改动（base=HEAD）运行单语言
./scripts/coverage/diff-coverage.sh go

# 相对主分支的整个分支增量
./scripts/coverage/diff-coverage.sh go origin/main

# 一次跑全部语言（依次执行, 无源码变更的语言跳过测试）
./scripts/coverage/diff-coverage.sh all origin/main

# 自定义门槛 / 试运行（只报告不阻断）
./scripts/coverage/diff-coverage.sh python origin/main --min 80 --enforce 0
```

产物在 `coverage/`（已 gitignore）：`report-<lang>.json`、`report.json`、`report.md`。

单独运行某语言 collector（测试失败时非零退出，不产出 LCOV）：

```bash
OXA_ROOT="$PWD" bash scripts/coverage/collect-python.sh   # coverage >= 7
OXA_ROOT="$PWD" bash scripts/coverage/collect-ts.sh       # 需先 npm ci（c8 为 devDependency）
OXA_ROOT="$PWD" bash scripts/coverage/collect-go.sh       # 需 Go 1.23+ 与 -race 支持
OXA_ROOT="$PWD" bash scripts/coverage/collect-rust.sh     # 需 rustup component add llvm-tools-preview
OXA_ROOT="$PWD" bash scripts/coverage/collect-cpp.sh      # 需 cmake、g++ 与 lcov
```

## 口径

- 变更行：`git merge-base <base> HEAD`（失败回退 `<base>`）后
  `git diff --unified=0 --no-color --diff-filter=d <merge_base>` 的 `+` 侧行号。
- 可执行行：LCOV 的 `DA:<line>,<hits>`；`hits > 0` 视为已覆盖。
- 单语言报告：`covered / coverable`，`coverable == 0` 时 `no_lines=true` 判 PASS。
- 门槛：`meets_threshold = no_lines || pct >= min_pct`；`ok = meets_threshold || !enforced`。
  `COVERAGE_ENFORCE=0`（或 `--enforce 0`）为试运行：照常计算与展示，但不阻断。
- LCOV 路径：相对 `SF:` 按各语言 `lcov_base` 解析（`go` 为仓库根、`ts` 为 `ts/`、
  `python` 为 `python/`、`cpp` 为 `cpp/`）；绝对 `SF:` 按仓库根归一化。
- 测试文件与生成文件不计入分母。当前排除规则：

| 语言 | 排除 |
|---|---|
| go | `*_test.go`、`go/openai/codex/fields_generated.go` |
| ts | `ts/src/generated/*`、`*.generated.ts` |
| python | `python/src/oxa/openai/_codex_fields.py` |
| rust | `rust/crates/oxa-responses/src/codex_fields.rs` |
| cpp | `cpp/src/openai/codex_fields.hpp`、`cpp/include/oxa/openai/codex_carrier.hpp` |

`scripts/coverage/tests/test_diff_coverage.py` 里的 `test_generated_markers_are_excluded`
会扫描源码根下文件头 5 行含 `DO NOT EDIT` 的文件，新增生成文件未列入排除时测试失败。

## 共享脚本

`diff_coverage.py` 只依赖 Python 标准库，子命令：

- `changed`：检测某语言是否有新增源码行；无变更时写出 `no_lines` 报告，并可写 `$GITHUB_OUTPUT`（`has_changes`、`merge_base`）。
- `analyze`：由 `coverage/<lang>.lcov` 计算单语言报告。
- `convert-go`：把 Go `coverprofile` 转为 LCOV（module path 映射回 `go/`）。
- `merge`：合并各语言 `report-*.json`，输出合并 JSON/Markdown 并追加 `$GITHUB_STEP_SUMMARY`。
- `publish`：向 PR 发布/更新 marker 评论（`<!-- oxa-diff-coverage -->`）并上报 `diff-coverage-report` commit status；无 token 或 API 失败只告警，不影响门禁。
- `local`：本地串行执行 collector + analyze + merge（由 `diff-coverage.sh` 调用）。

## 测试

```bash
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts/coverage/tests -v
```
