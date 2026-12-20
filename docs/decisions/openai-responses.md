<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/11-mapping-openai-responses.md
-->

# OpenAI Responses 设计决策

## 当前设计

Responses face 覆盖请求/响应与流式转换，并承载 custom tools、apply patch、工具容器、web search 历史、compaction 与终态等能力。规范正文见 `spec/11`（以及 `spec/13`、`spec/14` 的跨面规则）；行为由 `vectors/responses/` 与 `vectors/cross/` 锁定。

## 决策记录

### Responses Custom Tools（v2.2.0）

- 日期：2026-10-16
- 问题：Responses custom tool 没有 IR 表达，任意文本输入无法保留。
- 选定方案：新增 `Tool.Type=custom`、`CustomToolUseBlock`、`CustomToolResultBlock`、`CustomToolInputDelta`；`custom_tool_call`/`custom_tool_call_output` 与 IR 双向映射；输入文本始终 opaque，绝不转成 function 参数；不支持目标按单位报损。
- 放弃方案：把 custom 输入当作 JSON 解析后塞进 function arguments。
- 规范落点：`spec/13`、`spec/11 N-R-6/N-R-13`、`spec/20`。
- 验证与发布：v2.2.0。

### Apply Patch（v2.3.0）

- 日期：2026-10-16
- 问题：OpenAI Responses 的 `apply_patch` 是专用工具类别，function/custom 无法保真表达。
- 选定方案：专用 `Tool{type:apply_patch}`、`ToolChoice{tool_type:apply_patch}`、三种扁平 Operation（create/delete/update）、`ApplyPatchToolUseBlock`/`ApplyPatchToolResultBlock`；流式按 output-item 原子生命周期处理，不新增 Delta；Chat/Anthropic 目标面规范降级。
- 放弃方案：复用 `CustomToolUseBlock`；把 Operation 放进 `map[string]any`；从其他工具事件类推 diff-delta。
- 规范落点：`spec/14`、`spec/01`、`spec/11`、`spec/20`。
- 验证与发布：v2.3.0。

### 工具容器与 `additional_tools`（v2.4.9 / v3.0.0）

- 日期：2026-10-24（容器）；2026-11-06（位置化）
- 选定方案：`namespace`/`toolbox` 容器递归平铺为点分名称并保留容器注解；`additional_tools` 从“提升到请求级 Tools”改为按原位置写入 `tool_change_groups`，空数组保留为空分组；跨面到无容器协议记录 `degraded`。
- 规范落点：`spec/11 N-R-15`、`spec/01 §3.9`。
- 验证与发布：v2.4.9 与 v3.0.0。

### Web search 历史与 compaction 检查点（v2.4.13 / v3.3.0）

- 日期：2026-10-30（web search）；2026-11-12（compaction）
- 选定方案：`web_search_call` 作为 `WebSearchCallBlock` 在同面历史中保留，跨面报 `unsupported-semantic`；`compaction` 项作为 `Request.CompactionItems`/`CompactionItemBlock` 保留，密文 opaque，其他 face 省略并报损。
- 规范落点：`spec/11 N-R-16/N-R-22`、`spec/01`。
- 验证与发布：v2.4.13 与 v3.3.0。

### Responses 终态（v3.8 P1a / 未发布）

- 日期：2026-12-08
- 选定方案：非流式响应与流式最终 `MessageDelta` 携带 `Terminal` 伴随数据；Responses native `completed`/`requires_action`/`incomplete`/`failed`/`cancelled`/`budget_exceeded`/`refusal` 按可证实类别映射；目标无等价终态时输出 `response.status` loss，不写成功终态。
- 规范落点：`spec/11` Extended terminal entries、`spec/01 §4.1`、`spec/20 §2.2`、`spec/21`。
- 验证与发布：P1a 已合入 main，待协调发布。
