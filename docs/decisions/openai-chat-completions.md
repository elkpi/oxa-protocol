<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/10-mapping-openai-chat-completions.md
-->

# OpenAI Chat Completions 设计决策

## 当前设计

Chat Completions face 通过 `DecodeRequest`/`EncodeRequest`、`DecodeResponse`/`EncodeResponse` 与 IR 互转，流式使用 `Feed`/`Flush`/`Losses` 和 `Apply`。规范正文见 `spec/10`；行为由 `vectors/chatcompletions/` 锁定。

## 决策记录

### Reasoning 与 usage 粒度（v2.0.0）

- 日期：2026-09-19
- 选定方案：`reasoning_content`（消息与 `delta.reasoning_content`）映射为 `ThinkingBlock`；签名无法在 CC 表达时按块报 `unmapped-field`；`reasoning_effort` 1:1 映射到 `Params.ReasoningEffort`，未知值报 `unmapped-value`。
- 规范落点：`spec/10 N-CC-12`、`spec/01 §3.4`。
- 验证与发布：v2.0.0。

### Structured outputs（v2.1.0）

- 日期：2026-09-26
- 选定方案：`response_format` 的 `text`/`json_object`/`json_schema` 与 IR `Params.ResponseFormat` 双向映射；`json_schema.schema` 原文保留。
- 规范落点：`spec/10 N-CC-13`、`spec/01 §3.7.1`。
- 验证与发布：v2.1.0。

### 原生 Custom Tools（v2.3.1）

- 日期：2026-10-16
- 问题：CC 对 custom tools 只能报 `unsupported-semantic` 丢弃。
- 选定方案：支持 `tools[type=custom]`、`tool_choice` 的 custom 形式、`tool_calls[type=custom].custom.{name,input}`、`role:"tool"` 结果与流式 `input` 增量；任意输入文本保持 opaque，不转成 function 参数。
- 放弃方案：把 custom 工具伪装成 function；把 `input` 当 JSON 解析。
- 规范落点：`spec/10 N-CC-14`、`spec/13 §6`、`spec/20`。
- 验证与发布：v2.3.1。

### 请求控制与流式角色修复（v2.4.10 / v3.5.1）

- 日期：2026-10-24（请求控制）；2026-12-02（`delta.role`）
- 选定方案：`max_completion_tokens` 与 `Params.MaxTokens` 双向映射并保留拼写，和 `max_tokens` 冲突时报错；`store`、`stream`、`stream_options` 作为原生注解；流式 `delta.role` 在开场块建立角色，后续相同值容忍，不同非空值报结构错误。
- 规范落点：`spec/15 §3.7`、`spec/10 N-S-5`。
- 验证与发布：分别随 v2.4.10 与 v3.5.1 发布。

### Gemini `thought_signature` 兼容映射（v3.7.0）

- 日期：2026-12-07
- 选定方案：Chat Completions 的 `extra_content.google.thought_signature` 映射为 IR tool signature；编码仅在显式 Gemini-compatible 选项下输出，默认行为不变。
- 规范落点：`spec/10 N-CC-18`、`spec/01 §3.10`。
- 验证与发布：v3.7.0。
