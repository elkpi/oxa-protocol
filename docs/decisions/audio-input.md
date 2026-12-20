<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/19-audio-input.md
-->

# Audio Input 设计决策

## 当前设计

`AudioBlock` 只出现在请求侧 user 内容、普通工具结果和 custom 工具结果中，承载内联音频（MIME + opaque base64）或 provider 文件引用（OpenAI `file_id` / Gemini `file_uri`）。不进入响应块或流式事件。规范正文见 `spec/19`；行为由 `vectors/**/audio*` 与 `vectors/cross/` 锁定。

## 决策记录

### 请求侧 AudioBlock（v3.5.0）

- 日期：2026-11-30
- 问题：Chat Completions、Responses（Codex 兼容形态）与 Gemini 都能接收音频，但 IR 无表达，跨面只能丢弃。
- 选定方案：新增 `AudioBlock`，`source` 为 `inline`（必填非空 `media_type` 与 base64 `data`）或 `reference`（provider + reference_type + opaque value）；支持 user 内容与两类工具结果；WAV/MP3 在 CC/Responses/Gemini 间转换，其他 MIME 在同面保留、跨面报 `unsupported-semantic`；不下载 URI、不转码、不推断模型能力。
- 放弃方案：各 face 原始字段透传；统一 `MediaBlock` 大重构。
- 规范落点：`spec/19`、`spec/01 §3.4`。
- 验证与发布：v3.5.0；IR contract `0.3.0`。

### Responses 官方嵌套音频形态（v4.0.0）

- 日期：2026-12-12
- 选定方案：解码同时接受 Codex 兼容的 `audio_url`/`file_id` 与官方 `{"type":"input_audio","input_audio":{"data","format":"wav"|"mp3"}}`；三种来源互斥；默认编码仍输出 data URL，显式 `official_audio_output` 才输出嵌套对象。
- 规范落点：`spec/19 N-AUD-2`。
- 验证与发布：v4.0.0。

### Interactions 输入音频（v3.8 P2b / 未发布）

- 日期：2026-12-08
- 问题：Gemini Interactions 的 user input 可携带 inline audio，但此前没有 opt-in 映射。
- 选定方案：扩展 Interactions 请求 raw JSON 编解码的显式输入音频选项；沿用 `AudioBlock`，不新增响应块或 stream delta；精确保留 MIME、opaque base64 与内容顺序；工具结果音频、URI、引用和默认入口保持既有 loss 或结构错误。
- 规范落点：`spec/19 N-AUD-5`、`spec/22 N-IX-4/N-IX-15`。
- 验证与发布：已合入 main，待协调发布。
