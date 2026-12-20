<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/24-schema-dialect-compatibility.md
-->

# Schema Dialect 设计决策

## 当前设计

每个请求编码 face（Jev 除外）在默认编码器之外提供严格 schema 编码入口。schema 原文承载；只有文档化的 Gemini OpenAPI 子集与 JSON Schema 等价改写才允许，其他不可验证关键字按 schema 指针与关键字位置报 `unsupported-semantic`。规范正文见 `spec/24`；行为由 `vectors/**/strict-schema*` 锁定。

## 决策记录

### 严格 schema 方言兼容（v3.8 P0 / spec/24）

- 日期：2026-12-08
- 问题：目标方言不一定接受来源 schema；默认编码器静默删除或放宽约束会让调用方误以为已经表达。
- 选定方案：新增显式严格编码入口；覆盖 `response_format` 与普通函数 `input_schema`；允许的等价改写只有 Gemini OpenAPI 子集的 `type` 大小写、`nullable`、`format:"enum"` 标记与整数字符串；其他 `propertyOrdering`、`$ref`、组合关键字等无法证明等价时拒绝并给出稳定 schema 子路径和关键字；匿名 schema 转 OpenAI 只接受调用方显式提供的后备 `name`，不猜测、不降级为 `json_object`、不补 `strict`。
- 放弃方案：默认入口直接改写 schema；静默删除或放宽不支持的关键字；按模型名称选择方言。
- 规范落点：`spec/24`、`spec/10`、`spec/11`、`spec/12`、`spec/18`、`spec/21`。
- 验证与发布：P0 已合入 main，待协调发布；默认序列化与 IR 文档不变。
