# Codex 元数据字段清单公开只读入口设计

状态：五语言已按同一契约落地（2026-12-18）。先完成 Go 并评审，再对齐 TypeScript、Rust、Python、C++。本文记录契约与取舍，规范性条文以 [spec/23](../../../spec/23-codex-metadata.md) 为准。

## 背景与动机

`v4.1.0` 的 Codex 元数据检查器把每个键分类为 `declared`、`observed` 或 `unknown`，清单本身却是包内私有：Go 的 `generated*` 标识符未导出，Rust 为 `pub(crate)`，Python 位于 `_codex_fields.py`，TypeScript 与 C++ 的生成表没有进入公开入口或安装头文件。

在 Codex 前面做准入的网关因此只能探测：用几种 JSON 类型轮流调用 `InspectTurn`，再读回分类。这种方式只覆盖网关已经知道的键，检测不到上游新增的键——这正是此前未知键导致生产 400 的同类问题。网关需要的不是判定，而是能穷举的完整清单。

## 目标、非目标与反目标

目标：

1. 五种语言都能读取本次发布内置的完整清单：载体键、外层已声明键、内层已声明键及其声明类型、内层观测键。
2. 不构造载荷即可按键分类，取代类型探测。
3. 返回值是值拷贝或不可变视图，调用方无法改动包内表。
4. 规范先行：spec/23 写明契约与稳定性承诺，使用文档补示例，变更记录说明发布可见性。

非目标：

- 不做准入、转发或转换判定，检查器的角色不变。
- 不改变 `InspectRequest`、`InspectTurn` 的行为，`Report` JSON 形状、报告 schema、共享语料和转换向量都不动。
- 不改清单内容（仍为 profile 1）。
- 不公开 profile 编号或上游提交号，不承诺清单的 JSON 序列化形状。

反目标（即使功能可用也算失败）：

- 调用方经公开入口改动包内状态。
- 分类入口与检查器对同一键给出不同分类。
- 生成表内容发生变化，或 `--check` 失败。

## 约束

- 分支 `feat/codex-metadata-catalog` 基于 tag `v4.1.0`（提交 `281bf449`），不带入 main 上未发布的 spec/24、P1a、P1b。
- main 自集成 v4.1.0 以来没有改动任何 Codex 文件；main 不包含 v4.1.0 的提交历史（以单个集成提交 `9dd29009` 进入），本分支之后合回 main 沿用同一集成方式。
- 清单 `docs/codex-metadata-fields.json` 仍是键名的唯一定义来源，生成表仍由 `scripts/generate-codex-fields.py` 产出。
- Go 1.23 与 1.24、`-race`、golangci-lint 默认配置；TypeScript 需同时通过 Node 与 Web 运行时；Rust 需通过 `clippy -D warnings`；C++ 需在 `-fno-exceptions` 下构建。

## 方案选择

公开入口如何产生：

1. **手写包装层（采用）**：生成表保持私有，新增薄层按值返回其内容；C++ 的公开载体常量由单独生成头 `oxa/openai/codex_carrier.hpp` 提供。公开命名与生成表的形状解耦，生成器只做排序与输出格式的必要调整。
2. **生成器直接产出公开接口**：五份生成文件和生成器都要改，公开接口的演化被绑在生成器上。
3. **把生成标识符改名导出**：公开的会是 Go 的匿名结构体切片、Python 的可变字典、TypeScript 运行时可改的 `Set`，不满足只读要求。

分类入口如何与检查器保持一致：

1. **独立实现并用测试对齐（采用）**：检查器源码零改动，“纯增量”字面成立；测试逐键比对分类入口与检查器的报告。
2. **重构检查器共用分类函数**：由构造保证一致，但要改动五份检查器，补丁级发布不值得承担这份行为风险。

范围：先 Go 还是五语言同批，已决定为 Go 先行、评审后对齐。

## 公开契约（语言无关）

- **载体键**：常量，值为 `x-codex-turn-metadata`。
- **清单**：外层已声明键、内层已声明键及其声明类型、内层观测键。内容等于清单文件的推导结果，三个集合各自按键名升序且无重复；观测键不附类型，因为观测类型不受强制。
- **声明类型**：`string`、`number`、`boolean`、`object`、`array`、`null` 之一，或 `any`（清单不约束类型）。它与报告里的实际 `type` 是两个概念。
- **内层分类**：返回分类、声明类型、是否在清单内。已声明键为 `declared`、其声明类型、`true`；观测键为 `observed`、空、`true`；其余为 `unknown`、空、`false`。
- **外层分类**：返回分类与是否在清单内。已声明键为 `declared`、`true`；其余为 `unknown`、`false`。
- **分层**：同一个键在外层和内层分别分类。`parent_response_id` 在外层已声明、在内层未知；载体键在外层已声明，作为内层键时未知。键名区分大小写。
- **与检查器一致**：同一键的分类等于报告中的 `classification`；声明类型不是 `any` 时，报告中的 `type` 与之相等，不等则检查器返回 `type_mismatch`。分类入口不做类型匹配，也不读取载荷。
- **只读**：返回值是值拷贝或指向不可变静态数据的视图，修改返回值不影响检查器、分类入口和后续调用。
- **稳定性**：清单成员、分类或声明类型的任何变化都是发布可见的变更，变更记录逐项列出新增、删除、重新分类或改类型的键。

## 各语言接口

Go 在本阶段定稿：

```go
const Carrier = "x-codex-turn-metadata"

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

新增文件 `go/openai/codex/catalog.go`，`inspect.go` 与 `fields_generated.go` 不改。

其余四种语言已按同一契约实现，命名遵循各自惯例：

| 语言 | 入口位置 | 公开契约 |
|---|---|---|
| TypeScript | `@elkpi/oxa/openai/codex` | `CARRIER: string`；`catalog(): FieldCatalog`，`FieldCatalog { declaredFlat: readonly string[]; declaredTurn: readonly TurnField[]; observedTurn: readonly string[] }`，`TurnField { key: string; kind: TurnKind }`；`classifyTurnKey(key): TurnClassification`，`TurnClassification { classification: "declared" \| "observed" \| "unknown"; kind: TurnKind \| undefined; listed: boolean }`；`classifyFlatKey(key): FlatClassification`，`FlatClassification { classification: "declared" \| "unknown"; listed: boolean }`；`TurnKind = FieldKind \| "any"` |
| Rust | `oxa_responses::codex` | `CARRIER: &str`；`catalog() -> FieldCatalog`，`FieldCatalog { declared_flat: &'static [&'static str]; declared_turn: &'static [TurnField]; observed_turn: &'static [&'static str] }`，`TurnField { key: &'static str; kind: &'static str }`；`classify_turn_key(key: &str) -> TurnClassification`，`TurnClassification { classification: &'static str; kind: Option<&'static str>; listed: bool }`；`classify_flat_key(key: &str) -> FlatClassification`，`FlatClassification { classification: &'static str; listed: bool }` |
| Python | `oxa.openai.codex` | `CARRIER: str`；`catalog() -> FieldCatalog`，frozen dataclass `FieldCatalog { declared_flat: tuple[str, ...]; declared_turn: tuple[TurnField, ...]; observed_turn: tuple[str, ...] }`，frozen dataclass `TurnField { key: str; kind: str }`；`classify_turn_key(key: str) -> TurnClassification`，frozen dataclass `TurnClassification { classification: str; kind: str \| None; listed: bool }`；`classify_flat_key(key: str) -> FlatClassification`，frozen dataclass `FlatClassification { classification: str; listed: bool }` |
| C++ | `oxa/openai/codex.hpp` | `inline constexpr std::string_view CARRIER`（由生成头 `oxa/openai/codex_carrier.hpp` 提供）；`catalog() -> FieldCatalog`，`FieldCatalog { std::span<const std::string_view> declared_flat; std::span<const TurnField> declared_turn; std::span<const std::string_view> observed_turn; }`，`TurnField { std::string_view key; std::string_view kind; }`；`classify_turn_key(std::string_view) -> TurnClassification`，`TurnClassification { std::string_view classification; std::optional<std::string_view> kind; bool listed; }`；`classify_flat_key(std::string_view) -> FlatClassification`，`FlatClassification { std::string_view classification; bool listed; }` |

“声明类型缺席”的表达依语言惯例（Go 空串、TypeScript `undefined`、Rust/Python/C++ 的 `Option`/`None`/`std::optional`），语义相同。所有集合由实现保证按键名升序；值语义在 TypeScript 为每次调用返回新数组与新对象，Rust/C++ 为指向静态只读数据的视图，Python 为不可变元组。

## 验证

每种语言用同一组断言验证公开入口，测试只经公开入口访问：

1. 清单等于从 `docs/codex-metadata-fields.json` 直接推导的结果（期望值由测试自行推导，不经过生成表），三个集合升序且无重复。
2. 分类入口与检查器逐键一致：清单内每个键用匹配其类型的载荷检查，报告分类等于分类入口的结果，声明类型不是 `any` 时等于报告的 `type`；清单外的样本键两边都给出 `unknown`；共享语料中每条已解析报告的每个字段同样一致。
3. 值语义：改写返回值后，再次读取的清单不变，检查器与分类入口的结果不变。
4. 载体键常量等于报告中内层路径的第二段。
5. 既有测试、lint、`--check`、向量与 manifest 检查全部保持通过；各语言的 clean consumer 冒烟加入公开清单的调用。

本功能不新增转换向量，向量数保持 976。

## 实施顺序与工作单元

主会话串行执行，不启用子代理。

| 阶段 | 工作单元 | 输出 | 验证 |
|---|---|---|---|
| 准备 | 从 `v4.1.0` 建分支与 worktree，跑基线 | 干净的基线结果 | Go 全量测试、vet、gofmt、向量、manifest、`--check` |
| Go | 规范与文档：spec/23、spec/README、`docs/codex-metadata.md`、CHANGELOG | 契约条文与 Go 示例 | 条文覆盖上文契约；链接有效；`git diff --check` |
| Go | 生成器修正：观测键按键名升序 | 生成表当前输出不变 | `--check` 通过且生成文件无差异；生成器测试 |
| Go | 测试先行 | `catalog_test.go` | 因入口缺失而失败 |
| Go | 实现 | `catalog.go` | 包测试、全量 `-race`、vet、gofmt |
| Go | clean consumer | `ci/consumers/go/main.go` | 消费者冒烟通过 |
| 评审 | 自审并交付 | 差异与报告 | 独立审查由用户完成 |
| 对齐 | TypeScript、Rust、Python、C++ 各一轮测试先行与实现，补文档与 consumer | 四种语言的入口 | 各语言测试与 lint，CI 全绿 |

提交拆分建议：规范与文档、生成器修正、Go 实现（含直接验证它的测试）、Go consumer 各一个提交；对齐阶段每种语言一个提交。不提交、不推送、不改版本号，除非用户明确要求。worktree 保留到分支合并或发布后再清理。

## 我的取舍（供评审否决）

- **命名**：类型 `FieldCatalog` 配函数 `Catalog()`，避开 issue 示例中类型与函数同名的冲突。集合名用 `DeclaredFlat`、`DeclaredTurn`、`ObservedTurn`，让分类出现在名字里；不用 `Flat`/`Turn`，以免将来支持外层观测键时产生歧义。
- **第三个返回值**叫 `listed`（键在清单内），不叫 `ok`。
- **声明类型用普通字符串**，不引入枚举类型；`Field.Classification` 保持 `string`，新增常量只会制造两套写法。
- **不公开 profile 编号**：漂移测试应锁定键集合与类型本身；profile 会因证据来源变化而变动，与行为无关。
- **不承诺 JSON 形状**：Go 结构体不加 `json` tag 的契约，避免五语言多一份需要永远兼容的序列化约定。
- **公开契约在进入对齐前定稿**：TypeScript、Rust、Python、C++ 的字段名、返回结构和“声明类型缺席”的表示统一写在“各语言接口”，避免各语言各自命名。TypeScript 的 `TurnClassification.kind` 用 `undefined`，Rust/Python/C++ 用 `Option`/`None`/`std::optional`，Go 用空字符串。
- **生成器调整**：`derive()` 的文档写明“按键排序”，观测键实际也改为排序；Rust 与 C++ 返回静态只读数据，Rust 生成表以 tuple 数组输出并由 `codex.rs` 转为 `TurnField`，C++ 另生成公开载体头 `codex_carrier.hpp`。当前清单只有一个观测键，清单内容不变，生成文件形状随实现需要调整。
- **README 只做一句提示**：详细说明放在 `docs/codex-metadata.md`；README 只补一句公开字段清单入口，避免扩大与 main 的冲突面。

## 风险与后续

- 发布版本待定。按版本阶梯属于补丁级的小功能，建议 `4.1.1`。
- 合回 main 时 CHANGELOG 顶部大概率冲突（双方都有 Unreleased 段），属于机械性解决。
- 本次自审不能替代独立审查；Go 接口是其余四种语言的模板，评审时请重点看命名与返回值形态。
