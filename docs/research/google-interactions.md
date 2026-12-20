<!--
NON-NORMATIVE RESEARCH RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
调查日期与版本基线见正文。
-->

# Gemini Interactions wire 契约与 IR 可表达性

读取日期：2026-12-02。状态：研究记录，不是规范。

## 来源

| 来源 | 读取内容 | 状态 |
|---|---|---|
| [迁移说明](https://ai.google.dev/gemini-api/docs/interactions-breaking-changes-may-2026) | `outputs` → `steps`；`response_format`；`Api-Revision: 2026-05-20`；POST 只返回输出步骤，GET 返回完整时间线 | 已读原文 |
| [流式说明](https://ai.google.dev/gemini-api/docs/streaming) | `event_type`、step 生命周期、`arguments_delta.arguments`、`interaction.completed` 可携带 `requires_action` | 已读原文 |
| [python-genai v2.33.0](https://github.com/googleapis/python-genai/releases/tag/v2.33.0) 的 `_gaos/types/interactions` | 请求、响应、步骤、内容、工具、usage、generation config | 已读原始类型文件 |
| REST API reference | 未定位到独立 OpenAPI/reference 页面 | **未解决** |
| SDK `InteractionSseEvent` 类型文件 | 目录已从 `_interactions/types` 迁移，当前 `_gaos` 路径未逐文件定位 | **未解决**；流式形状目前以官方流式文档原文为准 |

候选基线：`POST /v1beta/interactions`，steps schema，revision `2026-05-20`。不兼容旧 `outputs` schema。官方文档中的 `/v1beta2` 示例不作为本基线。

## 请求

`CreateModelInteraction`（SDK 类型）字段：

必填：`model`。

与首版相关：`input`、`system_instruction`、`tools`、`generation_config`、`response_format`、`previous_interaction_id`、`store`。

`input` 是以下之一：字符串、单个 content、content 数组、step 数组。content 类型：`text`、`image`、`document`、`audio`、`video`。

step 类型（输入与响应共用判别）：`user_input`、`thought`、`model_output`、`function_call`、`function_result`，以及服务端工具 call/result（`google_search`、`code_execution`、`file_search`、`url_context`、`google_maps`、`mcp_server`、`retrieval`、`processing`）。未知 step 由 SDK 保留为 `UnknownStep`。

函数工具声明：`{type: "function", name, description, parameters}`。`parameters` 是 JSON Schema 子集；SDK 注释明确若干关键字不被服务端强制。

函数结果：`{type: "function_result", call_id, result, name?, is_error?}`。`result` 可以是字符串、对象或子内容数组。

`generation_config`：`temperature`、`top_p`、`max_output_tokens`、`stop_sequences`、`seed`、`thinking_level`、`thinking_summaries`、`tool_choice`。`tool_choice` 为 `auto|any|none|validated` 或带 `allowed_tools` 的对象。

`response_format`：对象或数组。文本形态为 `{type: "text", mime_type, schema}`。`application/json` 加 schema 是结构化输出。`image`/`audio`/`video` 输出格式不在首版。

`response_mime_type` 与 `response_modalities` 在 SDK 中已标记 deprecated。

## 响应

`Interaction.status`：`in_progress`、`requires_action`、`completed`、`failed`、`cancelled`、`incomplete`、`budget_exceeded`、`queued`，以及 SDK 未识别字符串。

与转换相关：`id`、`model`、`steps`、`usage`、`previous_interaction_id`。`output_text` 是 SDK 派生字段，不是 wire 字段。

迁移说明：**POST 响应的 `steps` 只含本轮输出步骤；GET 才含完整时间线（包括 `user_input`）。** 因此非流式 POST 响应通常不含用户历史，当前输出就是这些步骤。GET 资源不在 oxa 转换范围内，除非调用方把完整 step 数组当作下一次请求的 `input` 提供。

`model_output.content[]`：text / image / audio / video / document。text 可带 `annotations`。

`function_call`：必填 `id`、`name`、`arguments`（对象，不是原始 JSON 文本）。

`thought`：可选 `signature`（SDK 类型为 base64 字符串）、可选 `summary` 内容数组。

`usage`：`total_input_tokens`、`total_output_tokens`、`total_cached_tokens`、`total_thought_tokens`、`total_tokens`、`total_tool_use_tokens`，以及按模态拆分的数组。官方流式样例使用这些字段名，不是旧的 `prompt_tokens`/`completion_tokens`。

## 流式

官方流式文档原文（非检索摘要）给出的事件：

```text
interaction.created
interaction.status_update*
(step.start step.delta* step.stop)*
interaction.completed
```

JSON 使用 `event_type`，与 SSE `event:` 行一致。`step.start` 带 `index` 和 `step`。函数调用的 start step 含 `id`、`name`、空 `arguments: {}`。参数增量是：

```json
{"type": "arguments_delta", "arguments": "<partial JSON text>"}
```

`thought_signature` 与 `thought_summary` 是 thought step 的 delta。`interaction.completed` 携带最终 `interaction`，其中 `status` 可为 `completed` 或 `requires_action`，并带 `usage`；该事件不含 `steps`。文档样例在 `interaction.completed` 后还有 `event: done` / `[DONE]`。

**未解决：** SDK 事件类型文件未逐行核对，因此不能把文档样例提升为完整封闭枚举。`error` 事件在同一文档中出现，但是否总在 `interaction.completed` 之前、以及失败时是否仍发 completed，未锁定。

## 示例覆盖

| 场景 | 证据 | 缺口 |
|---|---|---|
| 文本 | 迁移说明与流式样例 | 无 |
| 多轮 | 迁移说明：有状态用 `previous_interaction_id`；无状态把 `steps` 放回 `input` 并追加 `user_input` | 无状态完整 step 数组的官方 JSON 样例仍不完整 |
| 图片 | SDK `ImageContent`：`data` 或 `uri`，加 `mime_type` | URI 是否任意 URL 还是仅 Google 文件引用，未在 reference 锁定 |
| PDF | SDK `DocumentContent`：`application/pdf` 或 `text/csv`，`data` 或 `uri` | 同上 |
| 工具 | SDK function / function_call / function_result；流式文档有 arguments delta | `result` 的对象形态与字符串形态哪一种是规范首选，未锁定 |
| thinking | SDK `ThoughtStep`；流式文档有 summary 与 signature delta | signature 是否必须原样回放、以及它相对 summary 的归属，官方流式文档描述了，但无状态请求样例不足 |
| usage | SDK `Usage` 与流式 completed 样例 | `incomplete` 是否带独立 reason 字段，未看到 |
| 结构化输出 | 迁移说明 `{type:"text", mime_type:"application/json", schema}` | schema 方言与 Gemini `responseJsonSchema` 的差异未逐关键字对照 |

## IR 映射矩阵

状态列：已证实 = 官方类型或原文与现有 IR 规则同时支持该结论；待核实 = 方向明确但缺字段或样例。

| 原生 | IR | 可逆 | 处理 | 条件 | 依据 |
|---|---|---|---|---|---|
| `system_instruction` 字符串 | 一个 system `TextBlock` | 是 | 0 loss | 首版只支持字符串，不支持分段 system | SDK 类型；IR §3.2 |
| `input` 字符串或 text content | user `TextBlock` | 是 | 0 loss | 字符串等价于单个 text | SDK `InteractionsInput` |
| `user_input` step | user message | 是 | 0 loss | 连续 user step 是否合并由后续规范规定，默认不合并 | SDK `UserInputStep` |
| `model_output` text | assistant `TextBlock` | 是 | 0 loss | 同一 step 内多个 text 保持顺序 | SDK `ModelOutputStep` |
| image `data`+`mime_type` | `ImageBlock` inline | 请求侧可逆 | 0 loss | 仅请求；响应侧图片不在首版，报 `unsupported-semantic` | IR 有 ImageBlock；响应图片无跨面承诺 |
| image/document `uri` | 待核实 | 否 | 未锁定前报 loss 或拒绝 | 需确认 URI 语义后才能映射到 `URL`/`FileID` | SDK 只有 `uri` 字段 |
| document PDF `data` | `DocumentBlock` | 仅请求 | 0 loss | `DocumentBlock` 明确是请求侧 | IR §3.4 |
| document `text/csv`、audio、video | 无 | 否 | `unsupported-semantic` | 首版非目标 | SDK content union |
| function tool | `Tool` type function | 部分 | schema 原文本保留；不支持的 JSON Schema 关键字记录 loss，不改写 | `name` 缺失是结构错误 | SDK Function；IR INV-1 |
| `function_call.arguments` 对象 | `ToolUseBlock.input` 原始 JSON 文本 | 否，对象无原始字节 | 序列化为规范紧凑 JSON，并记录无法保留原始字节的 loss，除非实现保留原始文本 | 非流式响应只有对象 | SDK 类型是 `Dict`；IR INV-1 要求 opaque text |
| 流式 `arguments_delta.arguments` | `input_json_delta.partial_json` | 是 | 按到达顺序拼接，不解析 | 仅流式 | 官方流式原文；IR INV-1 |
| `function_result` 且历史中有匹配 call | `ToolResultBlock` | 部分 | 文本 result 可逆；对象/数组 result 待核实 | 必须满足 INV-3/INV-4 | SDK + IR |
| 孤立 `function_result` | 无法构成合法 IR | — | **结构错误** | 缺 previous history 或 call_id 无匹配 | IR INV-3 |
| `previous_interaction_id` 且当前输入足以构成合法请求 | 请求级 native annotation 候选 | 同面可逆，跨面不可 | `unsupported-semantic`：历史未包含在载荷中 | 不能假装还原历史 | 设计已确认；native 仅请求侧 |
| thought `summary` text | `ThinkingBlock` | 部分 | 文本可逆；图片 summary 报 loss | signature 放到该 block | SDK + IR ThinkingBlock |
| thought `signature` | `ThinkingBlock.signature` | 同面可逆 | 跨面 `unmapped-field` | 不透明，不解码 | IR §3.4；spec/15 跨面规则可类比 |
| 服务端工具 step | 无等价 | 否 | 每个 step 一条 `unsupported-semantic`，不合成 function call | 首版非目标 | 设计已确认 |
| text `annotations` | `TextCitation` 候选 | 待核实 | 字段对齐前报 `unmapped-field` | 不能假设与 Responses annotation 同构 | SDK 有字段；未读 annotation.py |
| `usage.total_input_tokens` | `input_tokens` | 是 | 0 loss | 名称不同 | SDK Usage |
| `total_output_tokens` | `output_tokens` | 待核实 | 需确认是否已含 thought tokens | 若含 thought，则不能再把 `total_thought_tokens` 加进 output | SDK 注释只说 generated responses |
| `total_thought_tokens` | `output_tokens_details.reasoning_tokens` | 待核实 | 同上 | — | IR Usage |
| `total_cached_tokens` | `cache_read_input_tokens` 与 `input_tokens_details.cached_tokens` | 待核实 | 两个 IR 字段是否都填，需对照现有 Gemini usage 规则 | — | IR Usage；spec/18 N-GM-34 |
| 其他 usage 数组 | 无 | 否 | 每字段 `unmapped-field` | — | spec/02 |
| status `completed` 且无 function_call | `end_turn` | 是 | 0 loss | — | 设计已确认 |
| status `requires_action` 且有 function_call | `tool_use` | 是 | 0 loss | 流式同样来自 `interaction.completed` | 官方流式原文 |
| status `incomplete` 且能证明是输出上限 | `max_tokens` | 待核实 | 缺 reason 字段时不得默认 `max_tokens`，改为 `other` + loss | SDK status 有 `incomplete`，未见 reason | 设计已确认 |
| `failed` / `cancelled` / `budget_exceeded` | `other` | 否 | `unsupported-semantic` 或 `unmapped-value`，保留可表达内容 | 细则在规范中固定一种 reason | 设计已确认 |
| `in_progress` / `queued` 作为最终非流式响应 | 无终止 | — | 结构错误 | oxa 不等待、不轮询 | 项目边界 |
| 流缺失 `interaction.completed` | 无终止 | — | 结构错误 | 不发明 stop reason | spec/20 §2.2 |

## IR 扩展判断

首版核心闭环**不需要立即扩展 IR**：

- system、文本、请求侧图片/PDF、函数工具、工具调用与结果、thinking 文本和签名、usage、JSON schema，都能映射到现有类型。
- `previous_interaction_id` 可以评估为请求级 `NativeAnnotation`（kind 建议 `previous_interaction_id`，source `google`）。它不能放进 Response。跨面必须报 loss。
- 非流式 `function_call.arguments` 是 JSON 对象，原始字节不可从 SDK 类型恢复。这是保真损失，不是 IR 缺口：解码器若只拿到对象，就发出紧凑 JSON 并报一条 loss；若实现保留原始报文切片，则可以不报。规范必须二选一，建议保留原始切片时 0 loss，否则显式 loss。

以下**不构成扩展理由**：服务端工具、响应侧生成媒体、annotations、usage 细分、后台状态。它们按 loss 处理。

## 对实施的阻塞

1. 仍缺 REST API reference 与 SDK SSE 类型文件的逐字段核对。实施计划可以先以本文已读类型和流式原文编写文本、工具、thinking 的非流式规范；流式向量必须把“文档样例”标为候选，并在 SSE 类型文件核对后冻结。
2. `incomplete` 没有已证实的 reason 字段，不能实现“自动映射 max_tokens”。
3. `usage.total_output_tokens` 与 `total_thought_tokens` 的包含关系未证实，规范不能先规定加法。
4. image/document `uri` 语义未证实，首版只承诺 base64 `data`。
