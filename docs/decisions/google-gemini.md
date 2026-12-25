<!--
NON-NORMATIVE DESIGN DECISION RECORD.
规范唯一来源：spec/ 与 vectors/。本文件不得作为需求依据。
对应规范：spec/18-mapping-google-gemini.md
-->

# Google Gemini 设计决策

## 当前设计

Gemini GenerateContent face 覆盖请求、响应与流式转换，支持 part 级签名、Google 原生工具声明与 Chat 兼容签名映射。规范正文见 `spec/18`；行为由 `vectors/gemini/` 与 `vectors/cross/` 锁定。

## 决策记录

### Gemini face 与 part-level signature（v3.4.0）

- 日期：2026-11-26
- 问题：Gemini 的 `generateContent` 与现有三脸在 part、工具、签名和流式生命周期上不同，无法由现有 face 直接覆盖。
- 选定方案：新增独立 Gemini face；`TextBlock`/`ToolUseBlock` 增加可选 opaque `signature`，流式允许一条尾部 `signature_delta`；原生 Google 工具声明使用 `source:"google"` 的 `Tool.Type=native`；不能承载签名的目标面按块报 `unmapped-field`。
- 放弃方案：把 Gemini 当作 OpenAI 兼容变体；将签名转换为其他 provider 的凭证。
- 规范落点：`spec/18`、`spec/01 §3.4/§3.10`、`spec/16 N-NT-1`、`spec/20 N-S-12`。
- 验证与发布：v3.4.0。

### Chat 兼容通道的 `thought_signature`（v3.7.0）

- 日期：2026-12-07
- 选定方案：Gemini 的 OpenAI-compatibility `extra_content.google.thought_signature` 映射为 IR tool signature；编码仅在显式 Gemini-compatible 选项下输出。
- 规范落点：`spec/10 N-CC-18`、`spec/18`。
- 验证与发布：v3.7.0。

### Grounding 网页引用伴随数据（P2a / 未发布）

- 日期：2026-12-20
- 问题：Gemini `groundingMetadata` 与 `citationMetadata` 携带带原生标题、URL 和文本范围的网页引用，但默认解码把它们整项作为 `unmapped-field` 丢弃；Responses 与 Chat Completions 的 `url_citation` 注释是当前可证明等价的跨面投影。
- 选定方案：新增非文档 `WebCitation` 伴随数据类型（绑定 `TextBlock` 的 `blockIndex`、原生 `url`/`title`、Unicode scalar value 半开范围）。显式 Gemini 响应解码入口（Go/TypeScript 的 `DecodeResponseWithCitations`/`decodeResponseWithCitations` 与 JSON 变体，Python/Rust 的 `decode_response_with_citations` 与 JSON 变体，C++ 的 `decode_response_with_citations` 两个重载）在保留 `Response` 与 `TextBlock.Citations` 不变的前提下解析 `groundingMetadata`/`citationMetadata`，按 N-GM-63–65 审计未映射成员；文本范围按 UTF-8 字节边界核验（可选 `segment.text` 必须逐字节匹配）后换算为 Unicode scalar 偏移，无法验证的引用报 L31–L35 loss。显式 Responses 响应编码入口（`encodeResponseWithCitations`/`encode_response_with_citations` 等）把伴随引用渲染为绑定 `output_text` part 的扁平 `url_citation` 注释，显式 Chat Completions 响应编码入口（同名入口）把它渲染为 `message.annotations[].url_citation` 嵌套注释；两者都把 scalar 偏移换算为 UTF-16 code unit 偏移且不切开代理对，标题缺失保持空串，非法伴随数据为结构错误。流式只在显式选项下累计 metadata，在终态产出伴随引用：Go/TypeScript/Python 附在最终 `MessageDelta` 的非文档字段上，Rust 通过 `StreamDecoder::with_citations`/`citations()` 及 `StreamEncoder::apply_with_citations`/`apply_with_companions` 交付，C++ 通过 `Options::citations` 与 `MessageDelta::citations` 交付；受限条件下（必须恰好一个保留 IR `TextBlock`、无其他保留块、`partIndex` 缺省或 0）解析，否则按 N-GM-64/65 报损；不重开已结束块、不整流缓冲。该流式限制意味着带 thinking 或 functionCall 的混合流在显式流式入口不会产出引用（仍可在非流式显式入口取得），这是有意的边界。Responses 流式编码器在显式选项下对最终 `MessageDelta` 的每条引用报 N-R-25 编码缺口 loss。
- 放弃方案：把引用塞进 `TextBlock.Citations` 或 `CitationDelta`（改变旧 IR 文档行为）；新增 IR 事件或块联合；在 metadata 晚到时重开已关闭的 `output_text` part 或缓冲全部正文；从 Gemini 的 `retrievedContext`/`maps` 或服务端检索历史合成 URL/标题/函数调用。
- 规范落点：`spec/01 §4.3/§5.1`、`spec/11 N-R-25`、`spec/10 N-CC-19`、`spec/18 §5.1/§7 N-GM-63–66/§8 L31–L35`、`spec/20 §11.5 N-S-13`、`spec/21 §5.1/§9`。
- 验证与发布：共享夹具 `testdata/grounding-citations/cases.json`（13 个非流式、7 个流式用例，含中文与非 BMP 字符偏移、跨字节边界、失效索引、缺 URI/范围、晚到 metadata 与多块流）及 7 条 golden vectors（两条默认 N-GM-17/候选字段审计、两条显式 Gemini→Responses 转换、一条显式 Gemini→ChatCompletions 转换与两条流式 `gemini.stream.grounding-web-citations-to-ir`、`gemini.stream.grounding-web-citation-losses-to-ir` 的 `expected_citations`/`expected_losses` 锁定）；Go/TypeScript/Python/Rust/C++ 五语言实现与夹具测试；待协调发布。默认入口和 IR JSON 保持不变。
