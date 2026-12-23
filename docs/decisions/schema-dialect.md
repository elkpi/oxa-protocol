<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/24-schema-dialect-compatibility.md
-->

# Schema Dialect 设计决策

## 当前设计

每个请求编码 face（Jev 除外）在默认编码器之外提供严格 schema 编码入口。schema 原文承载；只有文档化的 Gemini OpenAPI 子集与 JSON Schema 等价改写才允许，其他不可验证关键字按 schema 指针与关键字位置报 `unsupported-semantic`。strict 入口还支持可选的宿主关键字子集校验（N-SC-18–22）：OpenAI 两脸按站点 `strict` 标志门控，Anthropic 的响应格式站点恒校验、工具仅在 `strict: true` 时校验。宿主校验只在 §7 planning 无 violation 后对重写后的 schema 运行（N-SC-18）；Table O 与 Table A 的 `enum`/`const` 均限定为标量值域；Table A rule 3 把 `$ref` 视为约束同层、把 `definitions` 视为允许 annotation；Gemini GJ 宿主拒绝必需闭合路径上的 `$ref` 环（N-SC-21）。规范正文见 `spec/24`；行为由 `vectors/**/strict-schema*` 锁定。

## 决策记录

### 目标宿主关键字子集校验（strict schema Level 2 / spec/24 §5a）

- 日期：2026-12-22
- 问题：Level 1 只保证 schema 在目标方言中合法（零损严格转换），不保证目标宿主接受；用户把含宿主不支持关键字（如 OpenAI strict 下的 `oneOf`）的 schema 转过去，宿主端报 400。N-SC-14 点名的三类宿主限制（OpenAI strict mode、Anthropic structured outputs / strict tool use、Gemini GJ 循环引用）因此漏检。
- 选定方案：strict 入口新增可选宿主校验档位，按站点 `strict` 标志门控（与官方适用范围一致，不拒绝非严格模式下实际可用的 schema）；Anthropic 响应格式（structured outputs，无非严格形态）恒校验。两张白名单表（Table O/Table A）只收录官方文档明确列出的关键字与值域，`format` 值域、`minItems` 按数值判断 0/1、标量 `enum`/`const`、`additionalProperties: false` 等一并锁定；结构性规则（根 `type: "object"`、全字段 `required`、递归禁止、`anyOf` 同层与 `allOf` 组合限制、内部 `$ref`）逐条编码。§7 planning 与宿主校验分离：站点 planning 有 violation 时不运行该站点的宿主校验，其他站点独立处理；宿主校验见重写后的 schema，并遍历被拒关键字下的子 schema（2026-12-23 review 修复）。Gemini GJ 循环 `$ref` 用引用图分析 + 必需路径传播一次性退役，随 Table GJ 默认生效。Interactions 无公开清单，不做（不推断）。违规沿用 N-SC-11 refusal 形态与固定 detail 文本。
- 三个保守默认（白名单语义：未核实即拒）：OpenAI 表收录标量 `enum`/`const`（依据指南规模限制条款明文提及 enum/const 字符串，尽管支持清单未列复合值）；OpenAI 根要求显式 `type: "object"`；Anthropic `allOf` 类型冲突只比较直接成员声明的 `type` 集合，不跨 `$ref` 展开。关键字表可在 minor 版本增长（§13）。
- 放弃方案：全局硬开关对所有站点一刀切校验（会拦下非严格模式合法 schema）；推迟 GJ 循环引用到下一轮（N-SC-14 继续留洞，必需环在宿主端必然失败仍漏检）。
- 规范落点：`spec/24`（§5a、N-SC-18–22、§8 detail 表、§10 N-SC-14 改写、§11 选项、§13 兼容性）。选项命名：Go `WithHostSchemaValidation`、TS `hostSchemaValidation`、Rust `host_schema_validation`、Python `host_schema_validation`、C++ `Options.host_schema_validation`；vector tag `host-schema-validation`。
- 验证与发布：30 个带 `host-schema-validation` 标签的 golden vectors（Level 2 合计新增 33 条向量，suite 1119；`docs/research/schema-dialect.md` 2026-12-22 增补为事实依据）；默认入口与关闭选项时 bit-for-bit 不变；GJ 循环引用规则属默认校验收紧，按 §13 minor 条款记录于 spec changelog。

### 严格 schema 方言兼容（v3.8 P0 / spec/24）

- 日期：2026-12-08
- 问题：目标方言不一定接受来源 schema；默认编码器静默删除或放宽约束会让调用方误以为已经表达。
- 选定方案：新增显式严格编码入口；覆盖 `response_format` 与普通函数 `input_schema`；允许的等价改写只有 Gemini OpenAPI 子集的 `type` 大小写、`nullable`、`format:"enum"` 标记与整数字符串；其他 `propertyOrdering`、`$ref`、组合关键字等无法证明等价时拒绝并给出稳定 schema 子路径和关键字；匿名 schema 转 OpenAI 只接受调用方显式提供的后备 `name`，不猜测、不降级为 `json_object`、不补 `strict`。
- 放弃方案：默认入口直接改写 schema；静默删除或放宽不支持的关键字；按模型名称选择方言。
- 规范落点：`spec/24`、`spec/10`、`spec/11`、`spec/12`、`spec/18`、`spec/21`。
- 验证与发布：P0 已合入 main，待协调发布；默认序列化与 IR 文档不变。
