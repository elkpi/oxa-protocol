# oxa Rust implementation

The Rust workspace targets **4.6.0**. Rust emits IR documents
with `specVersion: 0.3.0` and accepts `0.1.0`, `0.2.0`, and `0.3.0`; implementation
and IR contract versions are independent version axes.

It conforms to the **same shared `vectors/` golden set** as every other
oxa implementation — Rust gets no vector set of its own, and CI runs all 1207
shared vectors against it, including structured outputs, Custom Tools, Apply Patch,
native request options, Responses reasoning-summary fidelity, and Anthropic native tool declarations.

## Layout

`rust/` is an independent Cargo workspace (mirroring `go/` as an
independent Go module):

```
rust/Cargo.toml          workspace root
rust/crates/elkpi-oxa/   umbrella crate (`use oxa::...`) re-exporting all faces
rust/crates/oxa-ir/      the IR types, document codec, and invariant checker
                         (spec/01); implemented
rust/crates/oxa-vectest/         the dev-only vector harness (dev-dependency
                                 of face crates); implemented
rust/crates/oxa-modelmap/        the optional model-renaming table
                                 (spec/03); implemented
rust/crates/oxa-chatcompletions/ the Chat Completions face; implemented
rust/crates/oxa-responses/       the OpenAI Responses face; implemented
rust/crates/oxa-anthropic/       the Anthropic Messages face; implemented
rust/crates/oxa-sse/             the byte-level SSE frame adapter
                                 (spec/20 §6); implemented
```

Production crates use the runtime dependencies `serde` and `serde_json`.
Test-only code may add dev-dependencies; the hub-and-spoke dependency rule from
spec/00 §4 applies unchanged: face crates must not import each other, only
`oxa-ir` and `oxa-modelmap`.

## Vectors location convention

Test code must **not** hard-code a path to the vectors. Instead, starting
from this implementation directory, **walk up parent directories** until you
find a directory containing both `vectors/` and `.git/` — that is the
repository root, and `vectors/` beneath it is the golden set. **Skip the
vector tests** (with a clear message) if no such root is found, so the crate
can still build and test outside the monorepo.

## Status

- [x] `oxa-ir` — IR 0.3.0 types and emission, 0.1.0/0.2.0 compatibility,
      INV-5/INV-6 event-stream checker, and loss records (spec/02)
- [x] Spec 2.0 reasoning blocks/signatures, request reasoning effort, and
      granular usage across all three protocol faces
- [x] vector harness (`oxa-vectest`) and the walk-up repo-root discovery
- [x] Chat Completions face (nonstream and streaming)
- [x] Anthropic Messages face (nonstream and streaming)
- [x] Responses face (nonstream and streaming)
- [x] cross-protocol vectors through the composition
- [x] `oxa-sse` — byte-level SSE frame adapter (spec/20 §6)
- [x] streaming text (M6), tool-argument aggregation (M7), and reasoning blocks
      with signatures (M9) across all three faces

## 4.6.0 迁移说明

Spec 4.6.0 为公开类型增加可选字段和新类型：

- `oxa_ir::Response` 与 `oxa_ir::Event::MessageDelta` 增加
  `resumption: Option<Resumption>`；下游结构体字面量与穷尽匹配需要补字段或 `..`。
- `oxa_ir` 导出 `Resumption`（`kind`/`token`）以及 `NATIVE_KIND_RESUMPTION`、
  `RESUMPTION_LOSS_DETAIL`、`RESUMPTION_DECODE_LOSS_DETAIL`、
  `RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL`、`INCOMPLETE_CONTENT_LOSS_DETAIL`。
- `oxa_anthropic` 的 `Request`、`Response`、`StopDetailsWire`、`StreamDelta` 等 wire
  结构体增加 `resumption`、`incomplete_content`、`stop_details` 字段；字面量构造需列出
  这些字段或以 `..Default::default()` 结束。

## 4.5.0 迁移说明

Spec 4.5.0 为公开类型增加可选字段和入口：

- `oxa_ir::Block::ToolResult` 与 `Block::CustomToolResult` 增加
  `status: Option<String>`；下游构造或穷尽匹配这些变体时需要补字段或 `..`。
- `oxa_ir` 导出 `validate_async_tool_pairing` 与 `has_running_tool_results`。
- `oxa_anthropic::BlockWire` 增加 `status` 与 `is_error_set`；wire 结构体字面量
  需列出该字段或以 `..Default::default()` 结束。

## 4.4.0 迁移说明

Spec 4.4.0 为公开类型增加可选字段和新入口：

- `oxa_ir::Block::Document` 增加 `text`、`content_text`、`content`；下游构造或
  穷尽匹配该变体时需要补字段或 `..`。
- `oxa_chatcompletions::Message` 增加 `annotations`；wire 结构体字面量需列出该字段
  或以 `..Default::default()` 结束。
- `oxa_chatcompletions` 导出 `encode_response_with_citations`；默认入口和 IR JSON
  保持不变。

## 4.3.0 迁移说明

Spec 4.3.0 为三个请求编码配置增加了 `host_schema_validation` 字段（strict-schema
宿主关键字子集校验，默认 `false`）：

- `oxa_chatcompletions::Config`、`oxa_anthropic::Config`、`oxa_responses::Config`
  增加 `host_schema_validation`。下游结构体字面量需列出该字段或以
  `..Default::default()` 结束。
- `oxa_ir` 新增并导出 `WebCitation`、`validate_web_citation`、
  `validate_web_citations`；`oxa_gemini` 新增 `decode_response_with_citations` /
  `decode_response_json_with_citations` / `StreamDecoder::with_citations`，`oxa_responses`
  新增 `encode_response_with_citations` 与流式伴随引用方法。默认入口与 IR JSON 不变。

## 4.2.0 迁移说明

Spec 4.2.0 为公开类型增加了可选字段，下游代码需要调整构造和匹配：

- `oxa_ir::Block::Text`、`Block::Refusal` 增加 `phase`；`Block::Thinking` 增加 `kind`；
  `oxa_ir::InputTokensDetails` 增加 `cache_write_tokens`、`cache_write_tokens_details`
  （配套 `CacheWriteTokensDetails`）。
- `oxa_responses::InputItem`、`OutputItem` 增加 `phase`；
  `InputTokenDetailsWire` 增加 `cache_write_tokens`、`cache_write_tokens_details`；
  `CacheWriteTokensDetailsWire` 从 crate root 导出。
- 结构体字面量需要列出新字段或以 `..Default::default()` 结束；对受影响
  `Block` 变体的穷尽匹配需要补 `phase`/`kind` 或 `..`。

## 原始 JSON 入口

各 spoke 导出 `decode_request_json(raw, &config)` /
`decode_response_json(raw, &config)`；stream decoder 支持 `feed_json(raw)`。
对 provider JSON 使用这些入口，不要先经过 `serde_json::Value` 或 typed wire struct
后才审计未知字段。旧 typed API 保留；raw 请求路径通过借用 `RawValue` 保留
Anthropic tool input 的数字拼写、空白和键序。

## Grounding 网页引用

显式入口为 `oxa_gemini::decode_response_with_citations` / `decode_response_json_with_citations` 与 `oxa_responses::encode_response_with_citations` / `oxa_chatcompletions::encode_response_with_citations`；流式解码通过 `StreamDecoder::with_citations()` 在终态后用 `citations()` 读取伴随引用，Responses 流式编码器通过 `apply_with_citations` / `apply_with_companions` 报告编码缺口 loss。默认入口与 IR JSON 不变。
