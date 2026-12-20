<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/14-apply-patch.md
-->

# Apply Patch 设计决策

## 当前设计

Apply Patch 是 OpenAI Responses 的专用工具能力：`Tool{type:apply_patch}`、`ToolChoice{tool_type:apply_patch}`、三种扁平 Operation（create/delete/update），以及 `ApplyPatchToolUseBlock`/`ApplyPatchToolResultBlock`。oxa 只做协议转换，不执行补丁、不读取文件。规范正文见 `spec/14`；行为由 `vectors/responses/` 与 `vectors/cross/` 锁定。

## 决策记录

### 专用工具方案 A（v2.3.0）

- 日期：2026-10-16
- 问题：Responses 的 `apply_patch` 是专用声明、调用、结果与状态语义，function/custom 无法保真承载。
- 选定方案：新增专用 Tool/ToolChoice 变体、三种扁平 Operation、专用 Use/Result Block；调用状态 `in_progress|completed` 与结果状态 `completed|failed` 使用独立枚举；请求历史与响应输出都支持；流式按 `output_item.added/done` 原子项处理，不新增 Delta，块接受零个 Delta。
- 放弃方案：复用 `CustomToolUseBlock`；用 `map[string]any` 承载 Operation；从其他工具事件类推 diff-delta；在转换层执行补丁。
- 规范落点：`spec/14`、`spec/01 §3.4`、`spec/11`、`spec/20 §10`。
- 验证与发布：v2.3.0；IR contract 保持 `0.2.0`。
- 兼容边界：新增 sealed-union 变体要求下游穷尽匹配扩展分支；旧实现不能读取含 Apply Patch 的 IR 文档，但旧合法文档可继续读取。
