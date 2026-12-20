<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/13-custom-tools.md
-->

# Custom Tools 设计决策

## 当前设计

Custom Tools 是一个跨 face 的独立能力：工具输入是 opaque 文本，不是 JSON function 参数。`CustomToolUseBlock`、`CustomToolResultBlock`、`CustomToolInputDelta` 与 `Tool.Type=custom` 在 IR 中承载，Responses、Chat Completions 和 Anthropic Messages 均有原生或结构化包装映射。规范正文见 `spec/13`；行为由 `vectors/**/custom*` 与 `vectors/cross/` 锁定。

## 决策记录

### Responses Custom Tools（v2.2.0）

- 日期：2026-10-16
- 问题：Responses custom tool 的文本输入没有 IR 表达，function 工具会强行把输入当 JSON。
- 选定方案：新增 custom 专用 Block/Delta 与 Tool/Choice 变体；`custom_tool_call`/`custom_tool_call_output` 双向映射；输入文本始终 opaque；无等价目标按单位报 `unsupported-semantic`；流式使用 output-item 生命周期。
- 放弃方案：把 custom 输入转换成 function arguments；把 grammar 解释成 JSON Schema。
- 规范落点：`spec/13 §1–§5`、`spec/11 N-R-6/N-R-13`、`spec/20`。
- 验证与发布：v2.2.0；IR contract `0.3.0`。

### Chat Completions 与 Anthropic Custom Tools（v2.3.1）

- 日期：2026-10-16
- 问题：CC/Anthropic 对 custom tools 仍报 `unsupported-semantic` 丢弃，跨面转换存在降级。
- 选定方案：Chat Completions 使用原生 `custom` 声明/调用/结果与流式 `custom.input` 增量；Anthropic 使用单属性 `input_schema` 包装 `{"input": string}`，流式在 `content_block_stop` 解包；Apply Patch 仍独立走 `spec/14`，不混入 Custom Tools。
- 放弃方案：把 custom 工具伪装成 function；把 Anthropic 包装扩大为任意对象。
- 规范落点：`spec/10 N-CC-14`、`spec/12 N-AN-13`、`spec/13 §6`、`spec/20`。
- 验证与发布：v2.3.1。

### 后续保真修正

- 日期：2026-11-03 至 2026-12-12
- 选定方案：`custom_tool_call_output` 解码为 `custom_tool_result`，仅含结果的响应保持 `end_turn`；非对象内容项是结构错误；流式终态快照可只重复部分 custom call；`custom_tool_result` 的内容列表保持字符串/列表区别；`defer_loading` 等原生字段由 spec/15 建模，不再作为 custom 未知字段。
- 规范落点：`spec/13 N-C-2/N-C-3`、`spec/11`、`spec/15`。
- 验证与发布：随 v2.4.x / v3.x patch 发布。
