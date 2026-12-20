<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/15-native-request-options.md
-->

# Native Request Options 设计决策

## 当前设计

原生请求配置以受限 `NativeAnnotation` 保留：`Request`、`SystemBlock`、`Tool` 与请求内容块可携带 `{source, kind, value, omission?}`；仅保留规范白名单中的配置，跨目标面按字段报损。规范正文见 `spec/15`；行为由 `vectors/**/native*` 锁定。

## 决策记录

### Anthropic 请求配置保真（v2.4.0）

- 日期：2026-10-18
- 问题：`thinking`、`output_config.effort`、`cache_control`、`context_management` 在跨面时被静默丢弃。
- 选定方案：新增 `NativeAnnotation` 受限保留机制；支持 `thinking.type` 的 `enabled`/`disabled`/`adaptive`、`budget_tokens`、`display`、五档 effort、缓存断点（`ephemeral`/TTL）与两类 context edits；显式 IR 编辑优先于旧来源投影；未知枚举丢弃最小完整配置单元并报损。
- 放弃方案：任意未知字段透传；把原始 Anthropic 请求保存在 IR；Chat/Responses 解析 Anthropic wire。
- 规范落点：`spec/15 §2–§7`、`spec/12 N-AN-14`、`spec/01`。
- 验证与发布：v2.4.0。

### 顶层采样与并行控制（v2.4.11）

- 日期：2026-10-25
- 选定方案：`top_k` 作为 `NativeKindTopK` 保留非负安全整数（`0..9007199254740991`），显式 `0` 保留；`disable_parallel_tool_use` 作为 presence-aware 布尔保留显式 true/false，仅允许 auto/any/tool，`none` 携带为结构错误。
- 放弃方案：把 `top_k` 提升为通用 `Params.TopK`；把 `disable_parallel_tool_use` 自动反转成 OpenAI `parallel_tool_calls`（v2.5.0 才另行提升为通用字段）。
- 规范落点：`spec/15 §3.7/§3.8`、`spec/12 N-AN-19`。
- 验证与发布：v2.4.11。

### OpenAI 请求控制与 prompt cache（v2.4.10 / v2.5.0）

- 日期：2026-10-24；2026-11-01（prompt cache）
- 选定方案：`max_completion_tokens` 保留拼写并与 `max_tokens` 互斥；`store`、`stream`、`stream_options` 作为原生注解；`defer_loading` 仅允许 `true` 且与 `cache_control` 互斥；`prompt_cache_key` 1:1 映射，`prompt_cache_options` 与显式缓存断点按宿主保留；不支持目标逐条报损。
- 规范落点：`spec/15 §3.6/§3.7`、`spec/10`、`spec/11`。
- 验证与发布：v2.4.10、v2.5.0。
