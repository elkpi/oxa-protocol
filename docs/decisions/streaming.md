<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/20-streaming-semantics.md
-->

# 流式语义设计决策

## 当前设计

流式转换使用 `Feed`/`Flush`/`Losses` 解码器与 `Apply` 编码器，所有事件满足 INV-5 语法和 INV-6 连续块索引。规范正文见 `spec/20`；行为由 `vectors/**/stream/` 与 `vectors/cross/stream/` 锁定。

## 决策记录

### Reasoning 与签名流（v2.0.0）

- 日期：2026-09-19
- 问题：Anthropic `thinking_delta`/`signature_delta` 与 Responses reasoning summary 事件没有 IR 事件表达。
- 选定方案：新增 `ThinkingDelta`/`SignatureDelta`；`ThinkingBlock` 允许 `thinking_delta*` 后接至多一个 `signature_delta`；不支持该概念的面按单位报 `unsupported-semantic`。
- 放弃方案：把 reasoning 作为不可见 sidecar 或整流缓冲。
- 规范落点：`spec/01 §5.2`、`spec/20 §11`（N-S-11）。
- 验证与发布：v2.0.0。

### Redacted thinking 与 citation delta（v2.4.11）

- 日期：2026-10-25
- 问题：`redacted_thinking` 是原子块，不能接受 delta；Anthropic 文本引文通过 `citations_delta` 增量到达。
- 选定方案：`RedactedThinkingBlock` 只允许 start/stop；新增 `CitationDelta`，只出现在打开的 `TextBlock` 中，可与 `TextDelta` 按到达顺序交错；聚合顺序以实际事件为准。
- 放弃方案：把 redacted 当未知块吞掉；把引文预先塞回 start。
- 规范落点：`spec/20 §11.3/§11.4`、`spec/12 N-AN-17/N-AN-18`。
- 验证与发布：v2.4.11。

### Responses skipped-unit containment（v1.0.x TypeScript 修复）

- 日期：2026-09-16
- 问题：被跳过的 Responses 输出项或内容部分，其所有 descendant 事件可能重复报损或破坏生命周期状态。
- 选定方案：显式跟踪 skipped output item / content part；同一被跳过单元的所有 descendant 只报一次 loss；未知 descendant 的身份不匹配按 `stream-lifecycle` 结构错误处理。
- 放弃方案：逐事件独立报损；把未知 descendant 一律静默吸收。
- 规范落点：`spec/20 N-S-3`、`spec/11`。
- 验证与发布：TypeScript release blocker 修复，随 TypeScript 首发验证。

### 终态流生命周期（v3.8 P1a / 未发布）

- 日期：2026-12-08
- 问题：流式响应提前 EOF、失败、取消、预算耗尽等终态无法与正常完成区分。
- 选定方案：终态伴随数据附在已有最终 `MessageDelta` 上；不新增 IR 事件；永久拒绝的流式终态消费最终 delta，`MessageDone` 只负责关闭；无效终态事件不提交状态或 loss，允许重试；提前 EOF 仍按 `Flush` 缺少终态报错。
- 放弃方案：把 native error 转成新的 IR error event；把业务成功语义塞进 `MessageDone`。
- 规范落点：`spec/20 §2.2`、`spec/01 §4.1`、`spec/02 §4.2`、`spec/21`、`spec/22`。
- 验证与发布：P1a 已合入 main，待协调发布。

### 签名增量与来源绑定（v3.8 P1b / 未发布）

- 日期：2026-12-08
- 问题：Chat 兼容流中的签名可能被复制到错误的工具块或请求位置。
- 选定方案：签名绑定到携带它的块；流使用 IR 块索引，组装请求后使用请求中的块位置；工具调用 ID 仅用于验配；来源按凭证所属协议区分；未知或不匹配来源不发送该凭证并按块报损。
- 放弃方案：仅凭调用 ID 复制签名；把 `google` 厂商名当作所有 Google 协议可互换。
- 规范落点：`spec/01 §3.10`、`spec/10`、`spec/18`、`spec/20`、`spec/21`、`spec/22`。
- 验证与发布：P1b 已合入 main，待协调发布。

### Grounding 网页引用流式伴随数据（P2a / 未发布）

- 日期：2026-12-20
- 问题：Gemini 的 grounding/citation metadata 常晚于正文到达，而 Responses 流式 `output_text` part 在最终 `MessageDelta` 前已关闭，引用无法在不重开块的前提下投影。
- 选定方案：默认流式解码的引用行为不变（N-GM-60 重复 loss 去重键澄清独立适用于所有流式 loss）；显式 citations 选项跨 chunk 累计保留候选 metadata，在终态按 N-GM-64/65 仅在恰好一个保留 `TextBlock`（且无其他保留块、`partIndex` 缺省或 0）时提取 `WebCitation`，否则报 L31–L35。Go/TypeScript/Python 把伴随引用附在最终 `MessageDelta` 的非文档字段（不序列化、不新增事件）；Rust 通过 `StreamDecoder::with_citations()`/`citations()` 与 `StreamEncoder::apply_with_citations`/`apply_with_companions` 交付；C++ 通过 `Options::citations` 与 `MessageDelta::citations` 交付。Responses 流式编码器在显式选项下对最终 `MessageDelta` 的每条引用报 `events[e].delta.citations[k]` 编码缺口 loss，不重开块并继续发射正常终态事件。
- 放弃方案：整流缓冲等待 metadata；在最终 delta 重新打开 `output_text` part；改变 `CitationDelta`/`TextBlock.Citations` 行为；默认入口读取伴随数据。
- 规范落点：`spec/20 §11.5 N-S-13`、`spec/18 N-GM-66`、`spec/11 N-R-25`、`spec/01 §4.3/§5.1`。
- 验证与发布：共享夹具 `testdata/grounding-citations/cases.json` 的 7 个流式用例；流式 golden vectors `gemini.stream.grounding-web-citations-to-ir` 与 `gemini.stream.grounding-web-citation-losses-to-ir` 通过 `expected_citations`/`expected_losses` 字段锁定非文档伴随数据与报损（IR 事件 JSON 仍不含该伴随字段），由五语言 harness 执行校验；待协调发布。
