<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/12-mapping-anthropic-messages.md
-->

# Anthropic Messages 设计决策

## 当前设计

Anthropic Messages face 支持请求/响应、流式、原生请求配置保真、原生工具声明、会话中间 system 消息、thinking/citations 与 Custom Tools 的结构化包装。规范正文见 `spec/12`（以及 `spec/15`、`spec/16` 的宿主规则）；行为由 `vectors/anthropic/` 锁定。

## 决策记录

### Resumption tokens（v4.6.0）
- 日期：2027-01-01
- 问题：Anthropic beta Resumable Messages 通过请求 `resumption` 与响应 `stop_details.resumption` 传递续写凭证。oxa 之前只在 refusal 时读 `stop_details`，其他停止原因下 token 被丢掉，无法续写；`incomplete_content` 也被当成未知字段。
- 选定方案：请求侧沿用 `NativeAnnotation` 先例（`kind: "resumption"`，规范化 JSON 文本，解码记一条 `unsupported-semantic`，同面零损回写，跨面按 omission 报损）；响应侧给 `Response`/`MessageDelta` 增加可选 `Resumption` 对象（`type` 必填、`token` 不透明），不新增 `StopReason`，与 refusal 的 `stop_details` 共用同一对象；流式只从终态 `message_delta.delta.stop_details.resumption` 取该对象；`incomplete_content` 只读，丢弃并记 `unmapped-field`，编码器永不写回。
- 放弃方案：把 resumption 塞进请求 native 以外的响应 native（规范禁止 Response 携带 native）；把 token 当 `StopReason` 或服务端会话 id；校验 token 格式或写入 loss detail。
- 规范落点：`spec/01 §4.1/§5.1`、`spec/12 N-AN-25`、`spec/15 §3.10`、`spec/20 §5`、`spec/10/11/18/17/22` loss 目录。
- 验证与发布：v4.6.0 minor，IR contract 保持 `0.3.0`。

### Async tool results（v4.5.0）
- 日期：2027-01-01
- 问题：Anthropic GA async tools 在 `tool_result` 上携带 `status`（`running`/`completed`/`failed`）。oxa 之前丢掉该字段：`running` 被改写成普通终态结果（假成功），晚到结果落在 INV-3 的孤儿结构错误里。
- 选定方案：`ToolResultBlock`/`CustomToolResultBlock` 增加可选 `status`（custom 类型原本没有 is_error，`status` 是其唯一生命周期表达，wire 上两种工具的应答块同为 `tool_result`，只加一处会让 custom 调用直接变成孤儿错误）。INV-3 放宽为 INV-3a：open 调用允许后续 user 消息追加结果。`failed`/`is_error` 两种 wire 拼写经 IR `status`/`IsError` 字段组合各自无损回写，不加 native kind。跨脸：携带 `running` 的请求整体结构拒绝（省略加 loss 会让目标面收到没有结果的 `tool_calls`，是假成功）；`completed` 等价缺省零损失；`failed` 走各面现有 `is_error` 规则，`failed` 的 custom 结果在渲染 custom 结果的目标面（Chat Completions、Responses）记一条 `unmapped-field`（field `status`），正文仍渲染。
- 放弃方案：把 `running` 折算成普通终态结果；把 `status` 塞进 `NativeAnnotation`（块级、响应侧不可用，且 IR 级配对校验需要结构化字段）；只给普通 function 结果加 `status`。
- 规范落点：`spec/01`（INV-3a、两个结果块）、`spec/12 N-AN-24`、`spec/13 §2`、`spec/10/11/18/22/17` loss catalog。
- 验证与发布：v4.5.0，19 条向量锁定（同脸 15、跨面 4）；结构错误由各语言单测锁定。

### 明文与 content document source（v4.4.0）

- 日期：2026-12-24
- 问题：官方 `PlainTextSource`（`type: text`，`media_type: text/plain`，明文 `data`）和 `ContentBlockSource`（`type: content`，`content` 为字符串或 text/image 块数组）被整块记为 `unsupported-semantic`。把明文放进现有 `Data` 会和 base64 分不清，也违反 INV-1。
- 选定方案：在 `DocumentBlock` 上增加互斥来源 `Text`、`ContentText`、`Content`。同脸按原 wire 形态回转（字符串不折成单元素数组）。编到 Chat Completions / Responses 继续整块 loss，不写出 `file` / `input_file`。未知 `source.type` 仍是 loss，不是结构错误。
- 放弃方案：复用 `Data` 加媒体类型区分；把 content 收成一段 opaque JSON；为这两种 source 新增 block 变体。
- 规范落点：`spec/01` `DocumentBlock`、`spec/12` N-AN-16、`spec/10` N-CC-14、`spec/11` N-R-19。
- 验证与发布：v4.4.0 minor。IR contract 保持 `0.3.0`。

### 请求配置保真（v2.4.0）

- 日期：2026-10-18
- 问题：Anthropic 的 `thinking`、`output_config.effort`、`cache_control`、`context_management` 在进入 IR 时被提前丢弃，跨面或同面回转无法恢复。
- 选定方案：在 IR 增加受限 `NativeAnnotation` 承载（来源、kind、opaque value），支持 `thinking.type` 的 `enabled`/`disabled`/`adaptive`、`budget_tokens`、`display`、五档 effort（新增 `xhigh`/`max`）、缓存断点与两类 context edits；显式 IR 编辑优先于旧来源投影；无法保留时按字段报损。
- 放弃方案：任意未知字段透传；把整个原始请求保存在 IR；解析 Anthropic wire 的通用 side table。
- 规范落点：`spec/15 §2–§7`、`spec/12 N-AN-14`、`spec/01`。
- 验证与发布：v2.4.0 minor。

### 原生工具声明保真（v2.4.5）

- 日期：2026-10-21
- 问题：合法的 Anthropic 原生工具（无 function `input_schema`）会导致整个请求失败。
- 选定方案：`Tool.Type=native`，字段 `name`、`source`、`definition`；`definition` 是声明边界的 opaque 原始 JSON 对象文本；同来源完整回转，跨来源逐声明省略并报 `unsupported-semantic`，被省略声明的强制 choice 同步省略。
- 放弃方案：把原生工具伪装成 function；把 `definition` 当作通用未知字段逃生舱。
- 规范落点：`spec/16`、`spec/01 §3.5`。
- 验证与发布：v2.4.5。

### server tool result 之后的会话中间 system（v4.4.0）

- 日期：2026-12-24
- 问题：官方允许在以 server tool result 结尾的 assistant 轮次之后插入纯文本 mid-conversation `system`。N-AN-15 此前把任何 assistant 前置都判成结构错误。
- 选定方案：只放宽这一处。判定是 content 为非空数组且最后一块的 `type` 以 `_tool_result` 结尾、且不是客户端 `tool_result`。其后的连续 system 必须整段都是文本，仍折进 `Request.System` 并保留 `degraded`。含 `tool_addition` / `tool_removal` 或其他非文本块的段保持原来的结构错误，不走 N-AN-22。
- 放弃方案：把任意 assistant 前置都当成合法；把暂停轮次后的工具增删也接进来；只认 `web_search_tool_result` 而漏掉同后缀的其他 server result。
- 依据：Claude Platform「Mid-conversation system messages and tool changes」（2026-12-24 读取），placement 与 “tool changes can’t directly follow a paused turn”。
- 规范落点：`spec/12` N-AN-15。
- 验证：`anthropic.nonstream.mid-conversation-system-after-server-tool-to-ir` 与 `anthropic.nonstream.mid-conversation-system-after-server-result-suffix-to-ir`。
- 验证与发布：v4.4.0。

### 会话中间 System 消息（v2.4.6）

- 日期：2026-10-22
- 问题：Anthropic 主流模型支持 `messages[]` 中的 `role:"system"`，oxa 各语言直接以未知角色拒绝。
- 选定方案：把文本内容折叠到请求级 `Request.System[]`，保留 `cache_control`；每条折叠消息记录一条 `degraded` loss，位置无法保留；`messages[0]` 出现 system、非文本内容、后接 user 等非法位置仍为结构错误。
- 放弃方案：新增 IR system 消息角色；把 system 消息当作 user 文本。
- 规范落点：`spec/12 N-AN-15`、`spec/02`。
- 验证与发布：v2.4.6。

### Thinking 历史、请求控制与文本引文（v2.4.11）

- 日期：2026-10-25
- 问题：`redacted_thinking`、`between_tools`、`top_k`、`disable_parallel_tool_use` 与五类文本 `citations` 在同面转换中丢失。
- 选定方案：新增 `RedactedThinkingBlock`、`TextCitation`、`CitationDelta`；请求控制使用 `NativeAnnotation`；`citations` 在响应与 assistant 历史保留，转 OpenAI 时按块报 `unsupported-semantic`；`top_k` 支持非负安全整数；`disable_parallel_tool_use` 保留显式 true/false。
- 放弃方案：把输出引文塞进 request Native；把 Anthropic 引文近似转换为 OpenAI annotations。
- 规范落点：`spec/12 N-AN-17/N-AN-18/N-AN-19`、`spec/01`、`spec/15`、`spec/20 §11`。
- 验证与发布：v2.4.11。

### 结构化 Custom Tools 包装（v2.3.1）

- 日期：2026-10-16
- 问题：Anthropic 工具输入必须是 JSON Schema 对象，无法直接承载 opaque custom 文本。
- 选定方案：声明生成单属性 `input_schema: {input: string}`；调用包装为 `{"input": "<raw_text>"}`；流式缓冲 `input_json_delta`，在 `content_block_stop` 解包；结果按普通 `tool_result` 回转。
- 放弃方案：把 custom 工具伪装成普通 function 并把文本当 JSON。
- 规范落点：`spec/12 N-AN-13`、`spec/13 §6`、`spec/20`。
- 验证与发布：v2.3.1。
