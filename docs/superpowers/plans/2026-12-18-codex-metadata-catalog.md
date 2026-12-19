# Codex 字段清单公开入口 · Go 阶段 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 `v4.1.0` 基线上为 Go `openai/codex` 增加只读的字段清单入口与按键分类入口，供下游编写穷举的漂移测试。

**Architecture:** 生成表保持私有，新增手写包装层 `catalog.go` 按值返回其内容；检查器 `inspect.go` 零改动。规范先行：spec/23 写明语言无关契约，其余四种语言在 Go 评审通过后按同一契约对齐。

**Tech Stack:** Go 标准库（`go 1.23`），Python 标准库（生成器与其测试）。无新增依赖。

**Spec:** [设计文档](../specs/2026-12-18-codex-metadata-catalog-design.md)；规范性条文落在 `spec/23-codex-metadata.md`。

## Global Constraints

- 分支 `feat/codex-metadata-catalog` 基于 tag `v4.1.0`（提交 `281bf449`）；worktree 位于 `.worktrees/codex-metadata-catalog`。
- 不修改：`go/openai/codex/inspect.go`、`inspect_test.go`、五份生成文件的内容、`docs/codex-metadata-fields.json`、`spec/schema/codex-report.schema.json`、`testdata/codex-metadata.json`、`vectors/`、任何版本号。
- 向量数保持 976；Go 1.23 与 1.24、`-race`、golangci-lint 默认配置必须通过。
- 主会话串行，不启用子代理。不提交、不推送，除非用户明确要求；每个任务末尾给出建议的提交拆分。
- 每个工作单元最长 20 分钟，单条命令 300 秒；超时或验证结果异常时停止并查因，不带病推进。
- 临时文件放在仓库外（`mktemp -d`），用完即删。

## Review Focus

1. **并发调用**：多个 goroutine 同时调用 `Catalog()`、`Classify*`、`Inspect*` 并改写各自拿到的返回值，清单与判定都不受影响，`-race` 不报数据竞争。→ Task 3 `TestCatalogConcurrentUse`。
2. **近似键名**：`UI_locale`、`ui_locale.`、`a.b`、空键在两层都按原样比较，不得被前缀或大小写折叠成已列出。→ Task 3 `TestClassifyKeysAgreeWithInspector` 的样本键与 `TestClassifyKeysAgreeWithCorpus`。
3. **同一键跨层**：`parent_response_id` 外层已声明、内层未知；载体键外层已声明、内层未知。→ Task 3 `TestCarrier` 与样本键。
4. **观测键数量变化**：清单将来没有观测键时，`Catalog()` 仍返回空切片而非 `nil`，值语义测试不越界。→ Task 3 实现用 `make` 构造切片，值语义测试对空集合跳过；现有清单无法触发，属按构造成立。
5. **清单更新后漏改包装层**：生成表形状变化应编译失败，成员或顺序偏差应测试失败。→ Task 3 `TestCatalogMatchesManifest`、`TestCatalogIsSortedAndUnique`；Task 2 的生成器排序。

---

### Task 1: 规范与文档

**Files:**
- Modify: `spec/23-codex-metadata.md`（“资源边界”与“演进”之间新增“公开字段清单”一节；“演进”补一句）
- Modify: `spec/README.md`（文档表第 23 行）
- Modify: `docs/codex-metadata.md`（“如何消费结果”与“维护字段清单”之间新增“枚举清单与按键分类”；“维护字段清单”补第 4 步）
- Modify: `CHANGELOG.md`（顶部新增 `[Unreleased]` 的 `Added` 与稳定性说明）

**Interfaces:**
- Produces: 语言无关契约，Task 3 的 Go 接口逐条对应。

- [x] **Step 1: spec/23 新增“公开字段清单”**

条文必须覆盖设计文档“公开契约（语言无关）”的全部要点：载体键；三个集合的内容、升序无重复、观测键不附类型；声明类型词表与 `any`；内层与外层分类的返回值；分层与大小写；与检查器一致（声明类型非 `any` 时等于报告 `type`，分类入口不做类型匹配）；只读；稳定性（成员、分类、类型变化为发布可见，变更记录逐项列出）；不承诺 JSON 形状、不公开 profile 编号与上游提交号。

- [x] **Step 2: spec/23“演进”与 spec/README 第 23 行**

“演进”的清单升级流程末尾补：公开清单随之变化，变更记录须逐项列出新增、删除、重新分类或改类型的键。spec/README 第 23 行的说明补上“与只读字段清单”。

- [x] **Step 3: docs/codex-metadata.md 新增 Go 小节**

说明动机（穷举漂移测试，取代类型探测）、分层与大小写、`kind` 与报告 `type` 的区别、值语义、稳定性承诺。示例代码与 Task 3 的 `ExampleCatalog`、`ExampleClassifyTurnKey` 保持一致。其余四种语言的示例留到对齐阶段。

- [x] **Step 4: CHANGELOG 顶部新增 `[Unreleased]`**

`Added`：Go `openai/codex` 公开只读清单与分类入口，检查器行为与 `Report` 形状不变。说明清单变化属于发布可见变更、将逐项列出。此时只写 Go，对齐阶段改为五语言。

- [x] **Step 5: 验证**

Run: `git diff --check && git diff --stat`
Expected: 无空白错误；仅上述四个文件有差异。链接目标 `docs/codex-metadata-fields.json`、`spec/23-codex-metadata.md` 存在。

- [x] **Step 6: 建议提交拆分（不执行）**

`docs(spec): expose the read-only Codex field catalog`：上述四个文件。

### Task 2: 生成器按文档行为对观测键排序

**Files:**
- Modify: `scripts/generate-codex-fields.py`（`derive()` 的 `observed`）
- Test: `python/tests/test_codex.py`（`CodexGeneratedFieldsTest`）

**Interfaces:**
- Produces: 五份生成表中观测键按键名升序；当前清单只有一个观测键，生成文件内容不变。

- [x] **Step 1: 写失败测试**

在 `CodexGeneratedFieldsTest` 增加 `test_observed_keys_are_sorted`：清单含观测键 `["zeta", "alpha"]`，以写入模式对临时根目录运行生成器，断言生成的 Python 表为 `OBSERVED_TURN = frozenset({"alpha", "zeta"})`，Go 表中 `"alpha"` 位于 `"zeta"` 之前。

- [x] **Step 2: 确认失败**

Run: `cd python && PYTHONPATH=src python3 -m unittest tests.test_codex.CodexGeneratedFieldsTest.test_observed_keys_are_sorted`
Expected: FAIL，实际为 `{"zeta", "alpha"}`。

- [x] **Step 3: 修正 `derive()`**

`observed` 改为对观测键排序后返回，与 `flat`、`turn` 一致，并符合其文档字符串“按键排序”。

- [x] **Step 4: 确认通过与无副作用**

Run: `cd python && PYTHONPATH=src python3 -m unittest tests.test_codex && cd .. && python3 scripts/generate-codex-fields.py --check && git status --short`
Expected: Python Codex 测试全过；`--check` 退出码 0；五份生成文件不出现在 `git status` 中。

- [x] **Step 5: 建议提交拆分（不执行）**

`fix(scripts): sort observed Codex turn keys like declared keys`：生成器与其测试。

### Task 3: Go 公开清单与分类入口

**Files:**
- Create: `go/openai/codex/catalog.go`
- Test: `go/openai/codex/catalog_test.go`（包 `codex_test`）

**Interfaces:**
- Consumes: `fields_generated.go` 的 `generatedCarrier`、`generatedFlat`、`generatedTurn`、`generatedObservedTurn`、`generatedFlatSet`、`generatedTurnMap`、`generatedObservedSet`（均不改动）。
- Produces:

```go
const Carrier = generatedCarrier

type TurnField struct {
	Key  string
	Kind string
}

type FieldCatalog struct {
	DeclaredFlat []string
	DeclaredTurn []TurnField
	ObservedTurn []string
}

func Catalog() FieldCatalog
func ClassifyTurnKey(key string) (classification, kind string, listed bool)
func ClassifyFlatKey(key string) (classification string, listed bool)
```

- [x] **Step 1: 写失败测试**

`catalog_test.go` 含以下测试与示例：

```go
// expectedCatalog 直接从 docs/codex-metadata-fields.json 推导期望值，不经过生成表；
// 三个集合排序后返回。
func expectedCatalog(t *testing.T) codex.FieldCatalog

func TestCatalogMatchesManifest(t *testing.T)      // reflect.DeepEqual(codex.Catalog(), expectedCatalog(t))
func TestCatalogIsSortedAndUnique(t *testing.T)    // 三个集合严格升序；Kind 属于 string/number/boolean/object/array/null/any
func TestClassifyKeysAgreeWithInspector(t *testing.T) // 清单内每个键：分类入口与检查器报告一致
func TestClassifyKeysAgreeWithCorpus(t *testing.T) // 共享语料每条已解析报告的每个字段一致
func TestCatalogReturnsValueCopies(t *testing.T)   // 改写返回值后再次读取、分类、检查都不变
func TestCatalogConcurrentUse(t *testing.T)        // 8 个 goroutine 各 200 轮，结束后清单等于期望
func TestCarrier(t *testing.T)                     // 常量值、两层分类、报告路径第二段
func ExampleCatalog()                              // 输出 "18 30 [ui_locale]"
func ExampleClassifyTurnKey()                      // workspaces / ui_locale / new.key 三行
```

逐键一致性的断言：

```go
// 已声明内层键
classification, kind, listed := codex.ClassifyTurnKey(f.Key) // "declared", f.Kind, true
field := codex.InspectTurn([]byte(`{"`+f.Key+`":`+probe[f.Kind]+`}`), codex.Options{}).Fields[0]
field.Classification == "declared" && (f.Kind == "any" || field.Type == f.Kind)
// 观测内层键："observed", "", true；载荷用 "probe"
// 已声明外层键：ClassifyFlatKey → "declared", true；载荷为 "probe"，载体键用 "{}"
// 样本键（两层均为 unknown、未列出）：
//   内层 "parent_response_id"、codex.Carrier、"UI_locale"、"ui_locale."、"a.b"、""
//   外层 "ui_locale"、"request_kind"、"workspaces"、"UI_locale"、"a.b"、""
```

- [x] **Step 2: 确认失败**

Run: `cd go && go test -count=1 ./openai/codex/`
Expected: FAIL，编译错误 `undefined: codex.Catalog`、`codex.ClassifyTurnKey` 等。

- [x] **Step 3: 实现 `catalog.go`**

`Catalog()` 用 `make` 加 `copy` 或逐元素构造三个切片，空表返回空切片而非 `nil`。`ClassifyTurnKey` 先查已声明表再查观测表。文档注释用中文，以标识符名开头，写明值语义、分层与“不做类型匹配”。

- [x] **Step 4: 确认通过与静态检查**

Run: `cd go && go test -count=1 ./openai/codex/ && go vet ./... && test -z "$(gofmt -l .)" && go test -count=1 -race ./...`
Expected: 包测试通过（含两个示例的输出比对）；vet 与 gofmt 无输出；全量 `-race` 通过。

- [x] **Step 5: 建议提交拆分（不执行）**

`feat(go): expose the read-only Codex field catalog`：`catalog.go` 与 `catalog_test.go`。

### Task 4: Go clean consumer 覆盖公开入口

**Files:**
- Modify: `ci/consumers/go/main.go`（`inspection` 判定之后）

**Interfaces:**
- Consumes: Task 3 的 `Catalog()`、`Carrier`、`ClassifyTurnKey()`、`ClassifyFlatKey()`。

- [x] **Step 1: 加入调用**

`ClassifyTurnKey("workspaces")` 须为 `declared`、`object`、已列出；`Catalog().DeclaredTurn` 非空；`Carrier` 为 `x-codex-turn-metadata`。任一不满足时向 stderr 输出并以状态码 1 退出。

- [x] **Step 2: 运行消费者冒烟**

Run: `OXA_ROOT="$PWD" CONSUMER_ONLY=go bash ci/consumers/run.sh`
Expected: 最后一行 `go consumer: OK`。若因网络无法取得依赖，则在仓库外的临时目录用 `replace` 指向本 worktree 的 `go/` 构建并运行同一份 `main.go`，并在交付说明里写明用的是替代方式。

- [x] **Step 3: 清理**

确认 `mktemp -d` 创建的目录已删除，`git status --short` 中没有临时文件。

- [x] **Step 4: 建议提交拆分（不执行）**

`test(ci): cover the Codex field catalog in the Go clean consumer`：`ci/consumers/go/main.go`。

### Task 5: 自审与交付

- [x] **Step 1: 全量验证**

Run: `cd go && go test -count=1 -race ./... && go vet ./... && test -z "$(gofmt -l .)" && go run ./cmd/veccheck -root .. && go run ./cmd/veccheck -root .. -check-manifest && cd .. && python3 scripts/generate-codex-fields.py --check && python3 scripts/check-constants.py && git diff --check`
Expected: 14 个包 `ok`；976 vectors, OK；manifest OK；其余退出码 0。

- [x] **Step 2: 对照设计逐条自审**

读完整差异，逐条核对 spec/23 新条文与实现、测试：只读、分层、与检查器一致、升序、`inspect.go` 零差异、生成文件零差异。确认自审不能替代独立审查。

- [x] **Step 3: 交付并停在评审点**

汇报：分支与 worktree 位置、改动清单、验证命令及实测输出、我的取舍、建议提交拆分、未提交状态。等待评审后再进入对齐阶段（TypeScript、Rust、Python、C++ 另起计划）。

## 对齐与评审补记（2026-12-18）

- Go 评审通过后，TypeScript、Rust、Python、C++ 按设计文档“各语言接口”完成实现，测试与 clean consumer 同步补齐。
- 评审修复：Rust 生成表改为 `pub(crate) const CARRIER_KEY`，由 `codex.rs` 包装公开 `CARRIER`；C++ `CARRIER` 改为 `inline constexpr` 并由生成头 `oxa/openai/codex_carrier.hpp` 提供；五语言检查器改为复用公开分类入口（此前 Task 5 所述 `inspect.go 零差异` 相应调整）；测试和 consumer 去掉固定条目数并补齐 JSON 键转义与 import 格式。
- 后续修复：C++ 删除私有 `kCarrier`，检查器直接使用公开生成头中的 `CARRIER`；Rust `TURN_FIELDS` 改为 `static`；Python consumer 改为局部 `noqa: E402`。
- 对齐阶段的提交按语言拆分，后续评审修复单独提交。
