<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/22-mapping-gemini-interactions.md
-->

# Gemini Interactions 设计决策

## 当前设计

Gemini Interactions 是独立协议 face，使用 `steps` wire 结构，通过 IR 与 Chat Completions、Responses、Anthropic Messages 和 Gemini GenerateContent 互转；非流式与流式均有独立入口。规范正文见 `spec/22`；行为由 `vectors/interactions/` 与 `vectors/cross/` 锁定。

## 决策记录

### system_input 步骤（v4.6.0）

- 日期：2027-01-01
- 问题：Interactions `system_input` 步骤（mid-conversation system 文本与 `added_tools`/`removed_tools`）被 N-IX-5 当作未知 step 整项丢掉；同时 Gemini / Interactions / Jev 编码器都不读 `ToolChangeGroups`，位置相关工具变更被静默丢弃。
- 选定方案：复用现有 `Request.ToolChangeGroups`（不新增 IR 结构）：`content` 文本 → text part，`removed_tools` → remove（`tool_reference`），`added_tools` → add（仅 `function` 工具），顺序为文本、removed、added；位置为 `message_index` = 步骤前已投影消息数、`content_index: -1`，首步 `system_input` 为结构错误，空 `system_input` 产生空 group。编码按位置在对应 `user_input` 前写回 `system_input`，`id`/`extra` 写回 step 顶层；无效位置与不可表示 part 沿用 N-CC-17 的 part 级 `unsupported-semantic`。Gemini 与 Jev 编码器补上 `tool_change_groups` 的 loss；Interactions 通过 system_input 同面映射。
- 放弃方案：把 `system_input` 并进 `system_instruction` 或 Anthropic 的 `tool_addition`/`tool_removal`；按 `removed_tools` 修改顶层 `tools`；实现 `previous_interaction_id` 的服务端续接。
- 规范落点：`spec/22 N-IX-23`（以及 N-IX-3/N-IX-5/N-IX-15/§7）、`spec/18 N-GM-35` 与 L37、`spec/17 §8`、`spec/21 §9`。
- 验证与发布：v4.6.0 minor，IR contract 保持 `0.3.0`。

### 独立适配器（v3.6.0）

- 日期：2026-12-02
- 问题：Interactions 有独立的 wire 类型、请求/响应入口和流式状态机，与 `generateContent` 不同。
- 选定方案：新增独立 face，不与现有 Gemini 适配器混用模式；保留现有 `generateContent` 行为，仅在 IR 层复用语义。首版覆盖 system、多轮文本、图像/文档输入、函数工具、并行调用、thinking/签名、usage、生成参数与结构化输出；服务端工具、媒体引用、未知步骤按 loss 处理。
- 放弃方案：扩展现有 Gemini 适配器并增加模式（字段、步骤和流式生命周期耦合，回归风险大）。
- 规范落点：`spec/22 §1–§7`、`spec/21`、`spec/20 §6`。
- 验证与发布：v3.6.0，非流式与流式均实现。

### 历史、工具循环与终止状态

- 日期：2026-12-02（设计评估）；2026-12-05（实现收口）
- 选定方案：完整历史由调用方维护；`previous_interaction_id` 只作为原生引用保留，不获取历史；缺少历史导致合法 IR 无法形成时返回结构错误；`completed`/`requires_action`/明确的 token 上限 `incomplete` 分别映射 `end_turn`/`tool_use`/`max_tokens`，其余状态按 `other` + loss；函数参数片段保持 opaque。
- 规范落点：`spec/22 N-IX-1`–`N-IX-21`。
- 验证与发布：v3.6.0。

### 消息边界与同面保真（v3.6.0 / v3.8 P1a）

- 日期：2026-12-05；2026-12-08（终态）
- 选定方案：`user_input` 只在工具回合内加入打开的 user 消息；连续 assistant/ user 消息保持 wire 边界；未知 server step 透明丢弃；响应侧媒体报 `unsupported-semantic`；流式 completion 身份与签名 delta 严格校验；终态按 P1a `Terminal` 伴随数据投影。
- 规范落点：`spec/22 §7`、`spec/22 N-IX-3/N-IX-12/N-IX-18`–`N-IX-21`、`spec/20`。
- 验证与发布：v3.6.0；终态部分已合入 main，待协调发布。
