<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/23-codex-metadata.md
-->

# Codex Metadata 设计决策

## 当前设计

Codex 元数据检查器是独立于协议转换和 IR 的只读能力：`InspectRequest`/`InspectTurn` 把请求载体中的键分类为 `declared`、`observed`、`unknown`，报告遵循 `spec/schema/codex-report.schema.json`；公开字段清单按值返回完整键集合与声明类型。规范正文见 `spec/23`；行为由 `testdata/codex-metadata.json` 锁定。

## 决策记录

### 只读元数据检查器（v4.1.0）

- 日期：2026-12-15
- 问题：Codex 客户端在请求中携带扩展元数据；网关需要在不转发、不改变转换行为的前提下判断键的性质。
- 选定方案：新增独立 inspector（profile 1），只读分类、不构造载荷、不影响 Responses 转换、IR 或 loss；错误优先级、字段/深度/字节预算与 JSON 严格解析规则写入规范；`client_metadata` 在 Responses 转换中仍作为单个 `unmapped-field` loss。
- 放弃方案：把 `client_metadata` 纳入 IR 或自动回放；在转换器中做准入/转发判断。
- 规范落点：`spec/23`、`spec/schema/codex-report.schema.json`、`testdata/codex-metadata.json`。
- 验证与发布：v4.1.0。

### 公开字段清单入口（v4.1.1）

- 日期：2026-12-18
- 问题：清单此前是包内私有，网关只能通过类型探测推断键，检测不到上游新增键。
- 选定方案：五语言提供只读公开入口：载体键常量、`catalog()`/`Catalog()` 返回已声明外层键、已声明内层键及类型、内层观测键；`classify_*` 按键分类，与检查器逐键一致；返回值为值拷贝或不可变视图，集合按键名升序。
- 放弃方案：直接导出生成表标识符（Go 匿名结构体、Python 可变字典、TS 可变 Set 不满足只读）；生成器直接产出公开接口（耦合公开 API 与生成器）。
- 规范落点：`spec/23`；`docs/codex-metadata.md` 使用说明；`docs/codex-metadata-fields.json` 清单。
- 验证与发布：v4.1.1；不新增转换向量。
