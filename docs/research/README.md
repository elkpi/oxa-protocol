# 研究记录索引

本目录记录外部协议事实、官方来源、可行性评估与历史快照，**不是规范**。行为规则以 `spec/` 和 `vectors/` 为准。

文件按模块/功能点组织，文件名不带日期前缀；调查日期、版本基线等信息写在正文开头。研究记录可以保留历史结论，但不得被当作当前规范或实现要求。

| 模块 | 文件 | 内容 |
|---|---|---|
| 工程路线 | [engineering-roadmap.md](engineering-roadmap.md) | v0.3.0 后的路线评审与阶段门禁 |
| 优化候选 | [optimization-candidates.md](optimization-candidates.md) | v4.3.0 基线上仍值得做与明确不做的事项（2026-12-24） |
| OpenAI Responses | [openai-responses-websocket.md](openai-responses-websocket.md) | Responses WebSocket 与 HTTP/SSE 的边界 |
| 协议缺口 | [protocol-gaps.md](protocol-gaps.md) | 跨三脸协议缺口的历史盘点（2026-10-31、2026-11-05、2026-11-11） |
| SystemOne Jev | [systemone-jev.md](systemone-jev.md) | Jev face 可行性与共识决策 |
| Capability Matrix | [capability-matrix.md](capability-matrix.md) | 控制面向量覆盖盘点 |
| Google Gemini | [google-gemini.md](google-gemini.md) | Gemini face 可行性评估 |
| Gemini Interactions | [google-interactions.md](google-interactions.md) | Interactions wire 契约与 IR 可表达性 |
| Audio Input | [audio-input.md](audio-input.md) | 请求侧音频输入的协议事实与支持边界 |
| Schema Dialect | [schema-dialect.md](schema-dialect.md) | Gemini OpenAPI Schema 与 JSON Schema 方言核对 |
| Codex Metadata | [codex-metadata.md](codex-metadata.md) | Codex 客户端扩展协议兼容调研 |
