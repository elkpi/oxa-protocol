<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/01-intermediate-representation.md、spec/02-loss-policy.md、spec/03-model-handling.md
-->

# IR 与 Loss 设计决策

## 当前设计

IR 是各协议 face 之间的唯一枢纽，保持封闭的 Block/Delta 联合、稳定的 JSON 形状和有序 loss 记录。规范正文见 `spec/01`（IR）、`spec/02`（loss）、`spec/03`（model handling）；行为由 `vectors/` 锁定。

## 决策记录

### Reasoning 内容与 usage 粒度（v2.0.0）

- 日期：2026-09-19
- 问题：三个协议面都产生 reasoning/thinking 内容，但 IR v1 无处承载；`Usage` 只记录 input/output tokens，缓存与推理用量被丢弃。
- 选定方案：新增一等 IR 语义 `ThinkingBlock`、`ThinkingDelta`、`SignatureDelta`，`Params.ReasoningEffort` 支持 `minimal`/`low`/`medium`/`high`，`Usage` 增加缓存读写与 reasoning token 明细；IR 文档版本升至 `0.2.0`，读取兼容 `0.1.0`。
- 放弃方案：把 reasoning 作为 opaque sidecar（流式等价与跨向量无法比较）；继续丢弃并只写文档。
- 规范落点：`spec/01 §3.4/§5.2`、`spec/02`、`spec/10`–`12`、`spec/20 §11`。
- 验证与发布：五语言 wave + 共享向量，v2.0.0 发布。

### Structured outputs / ResponseFormat（v2.1.0）

- 日期：2026-09-26
- 问题：Chat Completions `response_format`、Responses `text.format` 被丢弃，Anthropic 没有请求级等价参数。
- 选定方案：在 `Request.Params` 增加开放的 `ResponseFormat` 联合（`text`、`json_object`、`json_schema`），`json_schema.schema` 按 INV-1 原文保留；CC/Responses 双向无损，Anthropic 编码记录单条 `unmapped-field`。
- 放弃方案：注入合成工具或改写 `tools`/`tool_choice`；把 schema 解析后重排。
- 规范落点：`spec/01 §3.7.1`、`spec/10 N-CC-13`、`spec/11 §3`、`spec/12`。
- 验证与发布：v2.1.0 minor；IR contract 保持 `0.2.0`。

### 原始 JSON 保真与未知字段审计（v2.1.1）

- 日期：2026-10-13
- 问题：typed 输入会丢失未知字段与 opaque `tool_use.input` 的原始 JSON 文本；不同语言审计行为不一致。
- 选定方案：各语言增加 raw JSON 解码入口与流式 `FeedJSON`/`feed_json`；未知字段按源文档出现顺序报 `unmapped-field`；Anthropic `tool_use.input` 按结构位置保留原文；不新增 IR 形状或 side table。
- 放弃方案：只给 typed struct 增加若干具体字段；把未知字段放进 IR 或目标 wire；全局 provenance 表。
- 规范落点：`spec/01`（INV-1 与 raw JSON 边界）、`spec/02 §4/§6`、`spec/10`–`12`。
- 验证与发布：v2.1.1 patch；IR contract 不变。

### Redacted thinking、文本引文与增量（v2.4.11）

- 日期：2026-10-25
- 问题：Anthropic 同面转换丢失 `redacted_thinking`、文本 `citations` 和若干请求控制；OpenAI 目标面无法表达这些状态。
- 选定方案：新增 `RedactedThinkingBlock`、`TextCitation`、`CitationDelta`；`TextBlock.Citations` 属于输出语义；引文在 Anthropic 原生回转，OpenAI 目标面按块报一次 `unsupported-semantic`；redacted payload 不进入诊断。
- 放弃方案：把所有内容塞入 request-only Native；把 Anthropic 引文近似转换为 OpenAI annotations。
- 规范落点：`spec/01 §3.4/§5.2`、`spec/12 N-AN-17/18/19`、`spec/15`、`spec/20 §11.3/§11.4`。
- 验证与发布：v2.4.11；IR contract 保持 `0.2.0`。

### 位置相关的工具可用性（v3.0.0 / IR 0.3.0）

- 日期：2026-11-06
- 问题：Anthropic `tool_addition`/`tool_removal`/`compaction` 与 Responses `additional_tools` 的对话内位置无法表达。
- 选定方案：`Request.tool_change_groups` 按消息/内容位置保存有序工具变更；新增 `CompactionBlock`，只允许出现在 `messages[0].content[0]`；`additional_tools` 不再提升到 `Request.Tools`；无法表达的位置变更逐条报损。
- 放弃方案：只报 loss 不进 IR；把变更压平进请求级 `Tools`；在每条消息上保存工具名单。
- 规范落点：`spec/01 §3.9`、`spec/10 N-CC-17`、`spec/11 N-R-15`、`spec/12 N-AN-15/N-AN-22`。
- 验证与发布：v3.0.0；IR 文档版本 `0.3.0`。

### 终态伴随数据与签名来源（v3.8 / 未发布）

- 日期：2026-12-08
- 问题：响应结束时的成功/失败/等待工具事实会丢失；回放时签名可能被错误地复制到另一块。
- 选定方案：P1a 在显式转换入口的响应/流式结果上携带非文档 `Terminal` 伴随数据；P1b 把签名绑定到来源块与请求位置，只接受已核实的来源，不伪造签名；不扩充封闭 IR 事件/块联合，不修改 `StopReason` 或 `MessageDone`。
- 放弃方案：更新默认行为并集中做 v4 迁移；把新事实塞进 `NativeAnnotation`、未知字段或 `Loss.Detail`。
- 规范落点：`spec/01 §4.1/§3.10`、`spec/02 §4.2`、`spec/11`、`spec/20 §2.2`、`spec/21`、`spec/22`。
- 验证与发布：P1a/P1b 已合入 main，待协调发布；P2a 的 WebCitation 非文档伴随数据已实现（见 `docs/decisions/google-gemini.md`），待协调发布。

### Responses 音频输入形态（v4.0.0）

- 日期：2026-12-12
- 问题：Responses 官方输入音频使用嵌套 `{"type":"input_audio","input_audio":{...}}`，与 Codex 兼容的 `audio_url`/`file_id` 形态并存。
- 选定方案：三种来源互斥；嵌套形态解码为 `AudioBlock`；默认编码仍输出 data URL，显式 `official_audio_output` 才输出嵌套对象；无效位置只报损不校验载荷。
- 规范落点：`spec/19 N-AUD-2`、`spec/22 N-IX-4/N-IX-15`。
- 验证与发布：v4.0.0；IR contract 保持 `0.3.0`。
