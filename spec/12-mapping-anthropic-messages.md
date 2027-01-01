# 12 — Mapping: Anthropic Messages

This document is the normative mapping between the Anthropic Messages
(AN) face and the oxa intermediate representation (spec/01). It covers
the non-streaming request and response conversion implemented by the Go
spoke `go/anthropic/messages`. Streaming is out of scope here (see §6).

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "MAY", and "OPTIONAL" are to be
interpreted as described in RFC 2119 and RFC 8174 (see
[README.md](README.md)).

## 1. Overview

The Messages face is Anthropic's `POST /v1/messages` protocol: a
required top-level `max_tokens`, an optional `system` (string or block
array), and a `messages` array whose content is a string or a block
array (`text`, `image`, `document`, `tool_use`, `tool_result`). Mid-conversation
system messages (`role: "system"` in `messages[]`) are supported and
folded into the request-level `system` list with a `degraded` loss (N-AN-15).
Conversion is near-identity for the supported subset; Anthropic-only
annotations (`cache_control`, `disable_parallel_tool_use`)
are dropped with losses rather than errors (spec/02). Errors are reserved
for structural violations: a missing or non-positive `max_tokens`,
unknown `role` values, invalid `role: "system"` placement or content,
missing or malformed content, missing `tool_use` id/name/input, missing
`tool_result.tool_use_id`, a `tool_use.input`/`input_schema` that is not
a JSON object, a missing `stop_reason`, or a request with no messages.

## 2. Wire Objects

Reference snapshot (retrieved 2026-08-28):

- API reference: <https://docs.claude.com/en/api/messages>
- Documentation ("Set max_tokens", which recommends 4096 and uses it in
  the docs' own examples): <https://docs.claude.com/en/docs>

The wire objects in scope are:

- **Request**: `model`, `system`, `messages[]`, `max_tokens`
  (required), `temperature`, `top_p`, `top_k`, `stop_sequences`, `metadata`,
  `tools[]`, `tool_choice`, `resumption` (N-AN-25).
- **Message**: `role` (`user` | `assistant` | mid-conversation `system`),
  `content` (string or block array).
- **Block**: `text` (`text`, `citations`), `image` (`source`), `document`
  (`source`, `title`, `context`, `citations`; N-AN-16), `thinking`
  (`thinking`, `signature`), `redacted_thinking` (`data`; N-AN-17), `tool_use`
  (`id`, `name`, `input`), `tool_result` (`tool_use_id`, `content`,
  `is_error`), `server_tool_use` (`id`, `name: "web_search"`, `input`,
  `caller`; N-AN-23), `web_search_tool_result` (`tool_use_id`, `content`,
  `caller`; N-AN-23); every block may carry a `cache_control` annotation.
- **Source**: `base64` (`media_type`, `data`) or `url` (`url`);
  document sources additionally `file` (`file_id`), `text`
  (`media_type` `text/plain`, plain-text `data`), and `content`
  (a string or an array of text and image blocks) (N-AN-16).
- **Tool**: 普通工具的 `name`、`description`、`input_schema`（JSON Schema）；带非空且非 function/custom 的 `type` 的命名原生声明按 [spec/16](16-native-tool-declarations.md) 整体保留，不要求 `input_schema`。
- **ToolChoice**: `type` (`auto` | `any` | `tool`), `name`,
  `disable_parallel_tool_use`.
- **Response**: `id`, `type`, `role`, `model`, `content[]` (blocks),
  `stop_reason`, `stop_sequence`, `stop_details` (`type`, `category`,
  `explanation`, `resumption`; N-AN-20, N-AN-25), `incomplete_content`
  (view-only; N-AN-25), `usage` (`input_tokens`, `output_tokens`).

Request-side IR audio has no Anthropic input equivalent and follows [19](19-audio-input.md), N-AUD-4.

## 3. Request Field Mapping (AN → IR / IR → AN)

| AN field | IR destination | Notes |
|---|---|---|
| `model` | `Request.Model` | via model map (spec/03) |
| `system` (string) | one `SystemBlock` | N-AN-1 |
| `system[]` (block array, `type: "text"`) | `SystemBlock[]` in order | N-AN-1; `cache_control` lost |
| `messages[role=system]` | `Request.System[]` or `ToolChangeGroups[]` | text-only messages fold with `degraded` loss; messages with tool changes retain position (N-AN-15, N-AN-22) |
| `messages[].content` | `Message.Content` blocks (or one `TextBlock` for string content) | N-AN-5 |
| `max_tokens` | `Params.MaxTokens` | required and MUST be positive on decode; defaulted on encode (N-AN-2) |
| `temperature` | `Params.Temperature` | 1:1 |
| `top_p` | `Params.TopP` | 1:1 |
| `top_k` | `Request.Native` (`kind: "top_k"`) | N-AN-19; non-negative safe integer; preserved as native option in IR (spec/15) |
| `stop_sequences` | `Params.StopSequences` | 1:1 (N-AN-7) |
| `thinking` (`type: "enabled"`, `budget_tokens`) | `Params.ReasoningEffort` + `NativeAnnotation` | mapped via budget table when no explicit effort; preserved as native options in IR (N-AN-11, N-AN-14) |
| `thinking` (`type: "adaptive"` / `"disabled"`) | `NativeAnnotation` | retained in IR; no loss on decode (N-AN-14) |
| `thinking` (`type: "between_tools"`) | `NativeAnnotation` | retained in IR; no loss on decode (N-AN-19, spec/15) |
| `thinking.display` | `NativeAnnotation` | retained in IR; no loss on decode (N-AN-14) |
| `output_config.effort` | `Params.ReasoningEffort` + `NativeAnnotation` | 1:1 effort mapping (xhigh/max supported); preserved as native option in IR (N-AN-14) |
| `output_config.format` | `Params.ResponseFormat` | JSON Schema mapping (N-AN-12) |
| `cache_control` (top-level, system, content, tools, tool_result) | `NativeAnnotation` | retained on respective IR host; no loss on decode (N-AN-14) |
| `context_management` | `NativeAnnotation` | retained on IR Request; no loss on decode (N-AN-14) |
| `params.logprobs`, `params.top_logprobs` (IR side) | — | Anthropic has no log-probability sampling parameter; on encode one `unmapped-field` loss each at `params.logprobs` / `params.top_logprobs` |
| `tools[].{name,description,input_schema,strict}` | `Tools[].{Name,Description,InputSchema,Strict}` | 普通 function 工具双向映射；strict 区分缺省、false、true；schema bytes carried verbatim (INV-1); MUST be a JSON object |
| `tools[].defer_loading` | `Tools[].Native` (`kind: "defer_loading"`) | true 保留为 NativeAnnotation，无 decode loss；跨面降级为 degraded 损失（N-NAT-2/3） |
| `tools[].eager_input_streaming` | `Tools[].Native` (`kind: "eager_input_streaming"`) | true/false 保留为 NativeAnnotation，无 decode loss；跨面 true 降级为 degraded 损失，false 零损（N-NAT-2/3，规范 2.4.10） |
| `tools[]` 原生命名声明 | `Tools[type=native].{Name,Source,Definition}` | N-NT-1/2；完整原始对象文本；含 Advisor 及客户端内置工具；不推断执行位置 |
| `tool_choice` | `ToolChoice` (modes `auto`/`any`/`none`/`tool` map 1:1 by name) | N-AN-6 |
| `tool_choice.disable_parallel_tool_use` | `ToolChoice.DisableParallel` | N-AN-19; boolean; maps 1:1 with DisableParallel (since 2.5.0); retained in Native for backward compatibility |
| `metadata` | `Request.Metadata` | only the string key `user_id` round-trips; every other key is one `unmapped-field` loss (N-AN-8, since 2.5.0) |
| `resumption` | `Request.Native` (`kind: "resumption"`) | N-AN-25; resumable-turn option retained as a native option (spec/15 §3.10); decode records one `unsupported-semantic` loss |
| — | `Params.ResponseFormat` | N-AN-12; dropped on encode with unmapped-field loss (since 2.1) |
| — | `Params.Verbosity` | dropped on encode with one `unmapped-field` loss at `params.verbosity`, field `verbosity` (since 2.5.0) |

For JSON-text inputs and outputs, tool schemas retain number tokens even when
outside the native numeric range. Source text may be replayed only while it
matches the current IR value; edits to a numeric token must not restore an old
value merely because both values round to the same floating-point number.

For ordinary function tools, a present `strict` MUST be a boolean; `null` and
other types are structural errors, including when the input schema matches a
custom wrapper. Native tool declarations remain opaque: their provider-specific
`strict` field is not subject to this rule.

原生声明及其 named tool_choice 的保留和跨面省略遵守 [spec/16](16-native-tool-declarations.md)。本扩展不增加 Advisor 响应/流式/历史块支持。

On encode (IR → AN), `Request.System` renders as a system block array
of `type: "text"` blocks; message content renders as block arrays,
with the single exception of the exact string shorthand (N-AN-3);
`max_tokens` is always emitted, defaulting to 4096 with a `degraded`
loss when the IR carries no `Params.MaxTokens` (N-AN-2); other params
render 1:1 with their omitempty semantics.

## 4. Content Block Mapping

| AN block | IR block | Notes |
|---|---|---|
| `{type: "text", text, citations}` | `TextBlock{Text, Citations}` | N-AN-18 (citations since 2.4.11) |
| `{type: "thinking", thinking, signature}` | `ThinkingBlock{Thinking, Signature}` | 1:1; signature carried verbatim (N-AN-11, since 2.0) |
| `{type: "redacted_thinking", data}` | `RedactedThinkingBlock{Data}` | 1:1; data carried verbatim (N-AN-17, since 2.4.11) |
| `{type: "image", source: {type: "base64", media_type, data}}` | `ImageBlock{MediaType, Data}` | |
| `{type: "image", source: {type: "url", url}}` | `ImageBlock{URL}` | |
| `{type: "document", source: {type: "base64", media_type, data}}` | `DocumentBlock{MediaType, Data}` | N-AN-16 |
| `{type: "document", source: {type: "url", url}}` | `DocumentBlock{URL}` | N-AN-16 |
| `{type: "document", source: {type: "file", file_id}}` | `DocumentBlock{FileID}` | N-AN-16 |
| `{type: "document", source: {type: "text", media_type: "text/plain", data}}` | `DocumentBlock{MediaType: "text/plain", Text}` | N-AN-16; `data` is plain text, not base64 |
| `{type: "document", source: {type: "content", content: string}}` | `DocumentBlock{ContentText}` | N-AN-16 |
| `{type: "document", source: {type: "content", content: block array}}` | `DocumentBlock{Content}` | N-AN-16; items are text or image blocks |
| `{type: "tool_use", id, name, input}` | `ToolUseBlock{ID, Name, Input}` | raw input, N-AN-4 |
| `{type: "tool_result", tool_use_id, content, is_error, status}` | `ToolResultBlock{ToolUseID, Content, IsError, Status}` | content is string or block array, decoded recursively by N-AN-5; `status` per N-AN-24 |
| `{type: "tool_reference", tool_name}` | `ToolReferenceBlock{ToolName}` | 1:1; N-AN-21 (since 2.5.3) |
| other block types | — | one whole-block unsupported-semantic loss (N-AN-9) |
| `source.type` ∉ {`base64`, `url`} | — | unsupported-semantic loss |
| document `source.type` ∉ {`base64`, `url`, `file`, `text`, `content`} | — | one whole-block unsupported-semantic loss (N-AN-16) |

**Raw tool input fidelity (N-AN-4).** `tool_use.input` is an opaque
JSON object on the wire and a raw JSON string token in the IR
(spec/01 INV-1). The decoder MUST convert the exact source bytes of
the object into the string payload and MUST NOT parse, validate
beyond object-ness, or re-serialize the object; the encoder MUST
unwrap the string token back to those exact bytes. Payload bytes MUST
survive a round trip byte-identically (key order, whitespace,
numeric spelling included). This byte-fidelity guarantee is normative
for documents obtained by JSON-decoding the wire payload into the
implementation's typed content representations — the normal decode
path. For callers that instead supply generic (untyped, in-memory)
representations such as `map[string]any`, which carry no source
bytes, the decoder MUST produce the implementation's canonical
encoding of the supplied value (compact bytes; no key-order or
spelling preservation is required), and this canonicalization is NOT
a loss and MUST NOT be recorded as one.

On encode, image blocks MUST carry exactly one of data or URL; data
requires `media_type`, and a URL image MUST NOT carry `media_type`.
Document blocks MUST carry exactly one source form: base64 `data` with
`media_type`, `url`, `file_id`, plain-text `text` with `media_type`
`text/plain`, `content_text`, or a non-empty `content` array of text and
image blocks (N-AN-16). URL, file, and both content forms MUST NOT carry
`media_type`. Violations are unsupported-semantic losses.
Tool-result content renders as an array of `text`/`image`/`document`/`tool_reference`
blocks; other IR block types inside a tool result are
unsupported-semantic losses.

## 5. Response Field Mapping

| AN field | IR destination | Notes |
|---|---|---|
| `content[]` blocks | `Response.Content` blocks | N-AN-5, same block table as §4 |
| `stop_reason` | `Response.StopReason` | `end_turn`→`end_turn`, `max_tokens`→`max_tokens`, `stop_sequence`→`stop_sequence`, `tool_use`→`tool_use`, `refusal`→`refusal`; unknown → `other` + `unmapped-value` loss; missing → error |
| `stop_sequence` | `Response.StopSequence` | carried verbatim; emitted on encode when the stop reason is `stop_sequence` |
| `stop_details.resumption` | `Response.Resumption` | N-AN-25; opaque token object, read independently of `stop_reason` and `stop_details.type` |
| `incomplete_content` | — | N-AN-25; view-only, dropped with one `unmapped-field` loss; never written on encode |
| `id` | `Response.ID` | |
| `model` | `Response.Model` | via model map |
| `usage.input_tokens` / `usage.output_tokens` | `Usage.InputTokens` / `Usage.OutputTokens` | 1:1 |
| `usage.cache_creation_input_tokens` | `Usage.CacheCreationInputTokens` | 1:1 (since 2.0) |
| `usage.cache_read_input_tokens` | `Usage.CacheReadInputTokens` | 1:1 (since 2.0) |
| `type` (`"message"`), `role` (`"assistant"`) | — | ENVELOPE, exempt; rendered as fixed defaults on encode with no loss |

Since 4.2.0 an IR response block carrying a non-empty `phase` (TextBlock or
RefusalBlock) or reasoning `kind` (ThinkingBlock) has no Anthropic wire field:
the block text still renders and one `unmapped-field` loss is recorded at its
`.phase` or `.kind` path. IR cache-write usage detail members
(`cache_write_tokens`, `cache_write_tokens_details`) report `unmapped-field`
at their usage-detail paths on encode (spec/11 N-R-13 / N-R-13a / N-R-13b,
spec/01 §3.4/§4.2).

## 6. Streaming Event Mapping

Deferred to [spec/20](20-streaming-semantics.md) (streaming semantics). This document
MUST NOT be cited for streaming behavior.

## 7. Normalization Rules

Each rule has a stable ID usable as a vector tag.

- **N-AN-1 (system).** A string `system` converts to one
  `SystemBlock`; a block-array `system` converts element-wise, in
  order, and every element MUST be `type: "text"` (other types are
  structural errors). Each block's `cache_control` is an unmapped-field
  loss. On encode, IR system blocks render as the block-array form
  (never the string shorthand).
- **N-AN-2 (max_tokens default).** Anthropic Messages requires
  `max_tokens`. On decode the field MUST be present and positive
  (otherwise a structural error) and maps to `Params.MaxTokens`. On
  encode, a missing `Params.MaxTokens` MUST be filled with the default
  4096 — the value the Anthropic docs use as the recommended default
  maximum token count — and MUST record a `degraded` loss naming the
  applied default (spec/03 §3).
- **N-AN-3 (string shorthand exactness).** The encoder MUST emit
  message `content` as the string shorthand if and only if the request
  carries no system blocks, exactly one message, and that message's
  content is exactly one `TextBlock`; the string is that block's text.
  Every other request emits block arrays. The decoder accepts string
  or block-array content everywhere.
- **N-AN-4 (raw tool input).** As specified in §4: byte-exact
  conversion between the wire JSON object and the IR raw JSON string
  token on typed (JSON-decoded) paths; never parse, never reformat.
  Generic in-memory inputs convert with the implementation's
  canonicalized bytes; this is not a loss.
- **N-AN-5 (block mapping).** Content blocks map per the table in §4,
  recursively for `tool_result.content`. Unknown block types and
  unknown image/document source types are dropped as
  unsupported-semantic losses (N-AN-9).
- **N-AN-6 (tool choice).** `tool_choice.type` `auto`, `any`, `none`
  map to the eponymous IR modes; `type: "tool"` maps to mode `tool`
  with `name` (a missing name is a structural error); unknown types
  are unsupported-semantic losses. `disable_parallel_tool_use: true`
  is an unmapped-field loss. The mapping inverts on encode; IR mode
  `tool` with an empty name is a structural error.
- **N-AN-7 (stop sequences).** `stop_sequences` maps 1:1 to
  `Params.StopSequences` in both directions; response
  `stop_reason: "stop_sequence"` carries the matched sequence in
  `stop_sequence`, preserved in the IR and re-emitted on encode.
- **N-AN-8 (metadata).** Since 2.5.0, Anthropic request `metadata` is
  an object. The string key `user_id` maps to `Request.Metadata["user_id"]`
  in both directions with no loss. Every other key is dropped. On decode
  each extra key records one `unmapped-field` loss at `metadata.<key>`
  with field `<key>` and detail `Anthropic request metadata only preserves user_id; this key is dropped.`
  On encode each IR key other than `user_id` records one `unmapped-field`
  loss at the same path, with detail `Anthropic request metadata only preserves user_id; this IR metadata key is dropped.`
  Absent, JSON null, and `{}` produce no metadata and no loss. A
  non-object value, an empty key (`""`), or a `user_id` that is not a string, is a structural
  error. OpenAI faces round-trip the whole string map, so a map that
  contains only `user_id` crosses to Anthropic with no metadata loss.
- **N-AN-9 (unknown semantics).** A block or image source whose type
  has no IR equivalent is dropped as one whole-block
  unsupported-semantic loss. When such an unknown block also carries
  `cache_control`, the annotation is part of the already-dropped block
  and MUST NOT add a second loss: the whole block is one
  unsupported-semantic loss, and no separate annotation loss is
  recorded. (Known block types that survive decoding still record
  their own `cache_control` unmapped-field loss per N-AN-1/N-AN-5.)
- **N-AN-10 (envelope exemptions).** Response `type` and `role` are
  envelope fields: dropped on decode and rendered as
  `type: "message"` / `role: "assistant"` on encode, with no loss
  either way.
- **N-AN-11 (thinking blocks, signatures, and budget mapping).**
  `thinking` content blocks map 1:1 including `signature` verbatim;
  `thinking_delta` / `signature_delta` map directly. A non-empty native
  `content_block_start` `thinking` value is preserved as the IR
  `ThinkingBlock.Thinking` start text; a non-empty IR
  `ThinkingBlock.Thinking` on `content_block_start` is emitted as one leading
  `thinking_delta` after the native start, before later deltas (spec/20
  N-S-11.1a). A text block's start text remains on the native
  `content_block_start`. When `thinking.type` is `"enabled"`,
  a missing, non-integer, or non-positive `budget_tokens` (`<= 0`) is a structural error.
  Request `thinking.budget_tokens` ↔ `Params.ReasoningEffort` via:
  minimal → 1024, low → 2048, medium → 8192, high → 16384 (encode),
  and decode budget ≤ 1024 → minimal, ≤ 2048 → low, ≤ 8192 → medium, else → high, each with
  a `degraded` loss `{path:"params"/"thinking", field:"reasoning_effort"|"budget_tokens", reason:"degraded", detail:"budget approximated"}`.
  An unsigned ThinkingBlock encoded to either a request or response renders as
  a thinking block WITHOUT signature plus a `degraded` loss
  `{path:"content[i]", field:"signature", reason:"degraded", detail:"unsigned thinking block; Anthropic may reject on replay"}`. The replay risk is especially relevant to requests.
- **N-AN-12 (structured output).** `output_config.format` with type `json_schema`
  maps to `Params.ResponseFormat` with its schema carried verbatim and no name,
  description or strict value. On encode, the JSON Schema variant maps to
  `output_config.format` without changing `output_config.effort`. Non-empty name
  and description and each present strict value are omitted with separate
  `unmapped-field` losses at `params.response_format.name`,
  `params.response_format.description`, and `params.response_format.strict`.
  The strict-schema encoder in [23](24-schema-dialect-compatibility.md) still
  needs no response-format name; it refuses a schema the target dialect cannot
  carry instead of emitting it verbatim.
  `json_object` and `text` are omitted with an `unmapped-field` loss at
  `params.response_format`. No tools or tool choices are synthesized.
  An absent or invalid type and a missing or non-object schema are structural
  errors. An absent or null `output_config` is treated as unset; any other
  non-object `output_config` is a structural error. An unknown type drops the
  entire format with one `unmapped-value`
  loss at `output_config.format.type` and no descendant audit. Unknown
  properties of a recognized format are audited per spec/02; the schema itself
  remains opaque. The mapping is identical when the request asks for streaming.
- **N-AN-13 (custom tool structured wrapper mapping).** Anthropic Messages supports
  Custom Tools via a canonical single-property wrapper (spec/13, since 2.3.1).
  On encode, an IR `Tool{Type: "custom", Name, Description, Format}` renders as a
  tool with `input_schema: {"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false}`.
  When the IR tool carries a `format` with `type: "grammar"`, an `unsupported-semantic`
  loss is recorded on `tools[i].format` because the wrapper cannot enforce grammar constraints.
  An IR `CustomToolUseBlock` renders as a `tool_use` content block with `input: {"input": "<raw_text>"}`.
  An IR `CustomToolResultBlock` renders as a `tool_result` content block supporting string content
  or arrays of text and image content blocks.
  A declaration carrying `strict` MUST decode as a function tool even when its schema matches the custom wrapper; otherwise the explicit function-only field would be lost. This rule does not alter or validate the schema.
  On decode, a `tool_use` is decoded to `CustomToolUseBlock` when its declaration in the request matches
  a custom tool, or when its input matches the single-field `{"input": "<string>"}` shape and the tool
  was NOT declared as a standard function tool in the same request. If the tool was declared as a function
  tool, it MUST NOT be promoted to `CustomToolUseBlock`.
  In streaming (IR → Messages), `CustomToolInputDelta` fragments are accumulated, and at `content_block_stop`
  a single canonical `input_json_delta` containing the complete wrapped JSON `{"input":"<concatenated>"}`
  is emitted, guaranteeing that the stream's accumulated `partial_json` remains a single valid JSON document.
- **N-AN-14 (native request options round-trip, spec/15).** Requests preserve recognized Anthropic
  request-level and block-level options (`thinking.type`, `thinking.budget_tokens`, `thinking.display`,
  `output_config.effort`, `cache_control`, `context_management.edits`) as `NativeAnnotation`s in the IR.
  No loss is emitted on Decode when these options are preserved. On Encode (IR → Messages), these options
  are restored to their original wire locations with full fidelity, subject to the explicit-edit priority
  rules of spec/15 §5.
- **N-AN-15 (mid-conversation system messages).** Anthropic Messages allows
  `role: "system"` messages inside `messages[]` as a mid-conversation operator channel.
  On decode (AN → IR):
  - **Placement validation.** A `role: "system"` message MUST NOT appear at `messages[0]`
    (top-level `system` MUST be used for the initial prompt; violation is a structural error).
    A mid-conversation system message (or run of consecutive system messages) MUST follow
    a `user` turn, or an `assistant` turn that ends in a server tool result, and MUST
    either be the last entry in `messages` or be immediately followed by an `assistant`
    turn. A system message followed directly by a `user` turn is a structural error.
    An assistant turn ends in a server tool result only when `content` is a non-empty
    array and the last element's `type` is a string with the suffix `_tool_result` other
    than the client type `tool_result`. A string `content`, an empty array, a non-object
    last element, `server_tool_use`, `tool_use`, and `tool_result` do not qualify. The
    suffix is the wire discriminator: `web_search_tool_result` qualifies, and so does a
    later server result type that uses the same suffix, whether or not that block has an
    IR mapping. An unmapped result block still records its own block loss and does not
    by itself reject the following system message.
    The exception accepts only a text-only run. Every message in the run MUST be a
    string or an array of `type: "text"` blocks. A run containing `tool_addition`,
    `tool_removal`, or any other non-text block keeps the structural error
    `system message must follow a user turn` and MUST NOT be decoded as a tool-change
    group. Tool changes cannot directly follow a paused turn. Text in an accepted run
    is still folded into `Request.System` with the same `degraded` loss; the
    mid-conversation position is not preserved.
  - **Content validation.** Content MUST be a string or an array of blocks.
    If content consists purely of text (a string or an array where every block is `type: "text"`),
    it is folded into `Request.System[]` with the `degraded` loss per N-AN-15.
    If content contains `type: "tool_addition"` or `type: "tool_removal"`, it is decoded
    under N-AN-22 into `Request.ToolChangeGroups`. Text blocks in that message remain in the
    group's `parts` in original order and are NOT folded into `Request.System`.
    Other block types (e.g. `image`, `tool_use`, `tool_result`) are structural errors.
  - **Destination for text-only messages.** Extracted text blocks are appended in encounter order to `Request.System[]`,
    following any top-level `system` blocks and preceding mid-conversation system messages.
    If a text block carries a valid `cache_control` annotation, it is preserved as a
    `NativeAnnotation` on that `SystemBlock` per spec/15.
  - **Loss reporting for text-only messages.** Because IR `Request.System` is request-level and cannot represent
    the mid-conversation position or activation point, each decoded text-only mid-conversation
    system message records exactly one `degraded` loss:
    `{ "path": "messages[i].role", "field": "role", "reason": "degraded", "detail": "Anthropic mid-conversation system message is carried as request-level system content; mid-conversation position is not preserved." }`.
    The `degraded` loss is recorded before any losses derived from that message's
    `content` (spec/02 encounter order: `role` precedes `content` in the wire object;
    for typed in-memory input this defines the deterministic order).
  - **Encode (IR → Messages).** `Request.System` renders in top-level `system` (N-AN-1);
    IR conversation messages retain only `user` and `assistant` roles.

- **N-AN-16 (document blocks, since 2.4.8; plain-text and content sources since 4.4.0).** Anthropic `document`
  content blocks map to `DocumentBlock` (request-side only; a
  `document` block inside a response position is out of contract).
  - **Sources.** `source.type` `base64` maps to `MediaType`+`Data`;
    `url` maps to `URL`; `file` maps to `FileID`. Since 4.4.0,
    `source.type` `text` maps to `MediaType` `text/plain` plus `Text`
    (the wire `data` string is plain text, not base64, and MUST NOT be
    stored in `Data`); `source.type` `content` with a JSON string maps
    to `ContentText`; `source.type` `content` with a JSON array maps to
    `Content`. The source discriminator is implicit in the IR: the
    field combination IS the source form. Any other `source.type`
    drops the whole block as one unsupported-semantic loss (N-AN-9
    matrix) with detail `Anthropic document source type %q has no IR equivalent`.
  - **Content items.** A content-source array item MUST be a JSON
    object of `type` `text` or `image`. Text items use the text-block
    mapping, including request-position citation rules (N-AN-18).
    Image items use the image-source mapping (`base64` and `url`).
    An item that is not an object, has any other `type`, or is an
    image whose source type has no IR equivalent drops the whole
    document as one unsupported-semantic loss with detail
    `Anthropic document content source item has no IR equivalent`,
    field `type`.
    That loss replaces the document; it does not also record the
    inner image-source loss. `cache_control` on a mapped item follows
    the common block annotation path. Nested content items are not
    themselves documents.
  - **Validation.** Structural errors (conversion fails): missing
    `source` or missing/empty `source.type`; base64 document missing `media_type` or `data`; url
    document missing `url`; file document missing `file_id`; plain-text
    document missing `media_type` or `data`, `media_type` other than
    `text/plain`, or empty `data`; content document missing `content`,
    `content` JSON `null`, a non-string non-array `content`, an empty
    string, or an empty array; fields from
    another source form mixed into the selected source; a non-string
    source discriminator; `title`
    or `context` not a string; `citations` present but not a JSON
    object or carrying a non-boolean `enabled`. A structural error
    inside a content item (for example a base64 image missing `data`)
    fails the conversion. Malformed values are never silently repaired.
  - **Metadata (spec/15 §3.5).** `title` and `context` (strings) and
    `citations` (object with optional boolean `enabled`, carried as
    canonical compact JSON per spec/15 §3.5) are preserved
    as `NativeAnnotation`s (`document_title`, `document_context`,
    `document_citations`) on the block; decode emits no loss for them.
    `cache_control` on a document follows the common block annotation
    path (N-AN-1/N-AN-14).
  - **Encode.** Restores the document block for the supported forms,
    including the metadata annotations and nested text/image blocks,
    with zero loss when the block is unchanged. Plain text encodes as
    `source.type` `text` with `media_type` `text/plain` and `data` set
    to `Text`. `ContentText` encodes as `source.type` `content` whose
    `content` is that string, not a one-element text array.
    `Content` encodes as `source.type` `content` whose `content` is
    the block array. An IR document carrying none or more than one
    source form, base64 data without `media_type`, plain text whose
    `media_type` is not `text/plain`, URL/file/content forms with
    `media_type`, or a `content` item that is not a text or image
    block is an unsupported-semantic loss (field `document`).
  - **Cross-face.** When encoded to OpenAI Responses, a `DocumentBlock`
    whose source is base64, url, or file renders as an `input_file`
    content part in user messages with zero block loss (`base64` as
    `file_data`, `url` as `file_url`, `file` as `file_id`). When encoded
    to OpenAI Chat Completions, base64 (as `file_data`) or file (as
    `file_id`) renders as a `file` content part in user messages with
    zero block loss; a url source drops the block as an
    `unsupported-semantic` loss. Plain-text, content-string, and
    content-block sources are not file sources on either face: the
    block is dropped and records one `unsupported-semantic` loss with
    detail `IR DocumentBlock carries no supported file source`, and
    MUST NOT be written as `file` or `input_file`. Combining one of
    those forms with data, url, or file_id records the existing
    conflicting-source loss (`IR DocumentBlock carries conflicting file sources`)
    and writes nothing. Gemini keeps N-GM-26: a non-PDF document is a
    structural error, so a plain-text document (`media_type`
    `text/plain`) and a content-source document (no PDF payload) are
    not given a new Gemini encoding. Interactions keeps its existing
    whole-block loss for a document that is not an inline PDF.
    Surviving document blocks report native annotation omissions per
    spec/15 §4; dropped blocks suppress annotation reporting (N-AN-9 symmetry).

- **N-AN-17 (redacted thinking blocks, since 2.4.11).** Anthropic assistant-history and
  response blocks of type `redacted_thinking` map 1:1 to `RedactedThinkingBlock{Data}`.
  - **Payload preservation.** `data` is opaque provider encrypted thinking replay state (INV-1).
    Decoders and encoders MUST copy it without parsing, decoding, normalizing, logging, or
    inspecting its contents. Empty string is preserved as an explicit string.
  - **Validation.** Missing `data`, null, or non-string `data` is a structural error.
    In request history, `redacted_thinking` is permitted ONLY directly under assistant messages;
    placement in `user` messages or `tool_result.content` is a structural error.
  - **Cross-face.** Target faces without an encrypted reasoning replay representation
    (OpenAI Chat Completions, OpenAI Responses) omit the block and emit exactly one
    `unsupported-semantic` loss with detail `anthropic encrypted thinking replay state; the target face cannot preserve this block`.
    The opaque payload MUST NOT be disclosed in loss details or mapped to text.

- **N-AN-18 (text citations, since 2.4.11).** Anthropic text content blocks in responses and
  assistant request history carry an optional `citations` array mapping to `TextBlock.Citations`.
  - **Location variants.** Five location types are supported: `char_location`, `page_location`,
    `content_block_location`, `web_search_result_location`, and `search_result_location`.
    Each valid citation is audited and retained in `TextCitation{Source: "anthropic", Value: "<compact JSON>"}`.
  - **Validation.** Missing, null, or empty citations are normalized to an empty citation list (omitted in canonical IR).
    In user messages or tool results, a non-empty citations array is a structural error.
    An unknown citation type in wire input drops that citation with an `unsupported-semantic` loss at its index;
    unknown properties on a known citation type produce an `unmapped-field` loss.
    In canonical IR or typed IR inputs, an unknown citation source or malformed citation value is a structural error.
  - **History replay.** When response IR carrying `file_id` is replayed as assistant history,
    request encode strips `file_id`; a non-null `file_id` records an `unmapped-field` loss.
  - **Cross-face.** Target faces without citation replay representation omit the citation list,
    preserve the text, and emit exactly one `unsupported-semantic` loss per text block with detail
    `anthropic text citations; the target face cannot preserve source locations and replay metadata`.
    When encoding IR carrying citations with `source: "openai"` to Anthropic, the encoder omits
    the citations, preserves text, and emits exactly one `unsupported-semantic` loss per text block with detail
    `openai text annotations; the target face cannot preserve source locations and replay metadata`.

- **N-AN-19 (thinking between_tools, top_k, and tool choice parallel control, since 2.4.11).**
  - **between_tools.** `thinking.type = "between_tools"` is preserved as `NativeAnnotation`
    (`kind: "thinking_mode"`, `value: "\"between_tools\""`). It carries no budget or display.
    Specifying `budget_tokens` or `display` alongside `between_tools` is a structural error.
  - **top_k.** Top-level `top_k` is preserved as `NativeAnnotation` (`kind: "top_k"`).
    It MUST be a non-negative safe integer (`0` is preserved). Negative, non-integer, or out-of-range values are structural errors.
  - **disable_parallel_tool_use.** On `tool_choice` (`auto`, `any`, `tool`), `disable_parallel_tool_use` is
    a boolean that maps 1:1 to IR `ToolChoice.DisableParallel` (since 2.5.0).
    It is also preserved as `NativeAnnotation` (`kind: "disable_parallel_tool_use"`, `value: "true"` or `"false"`)
    for backward compatibility with spec/15. Presence on `tool_choice: "none"` is a structural error.
    On encode, when `Request.ToolChoice` carries `DisableParallel`:
    if `ToolChoice.Mode == "none"`, Anthropic cannot specify `disable_parallel_tool_use` with `type: "none"`,
    recording an `unsupported-semantic` loss at `tool_choice` (field: `"disable_parallel_tool_use"`,
    detail: `"Anthropic does not support disable_parallel_tool_use with tool_choice type none"`);
    otherwise, it renders as `tool_choice.disable_parallel_tool_use: *req.ToolChoice.DisableParallel`.
    When `DisableParallel` is absent, `disable_parallel_tool_use` is omitted.
  - **Cross-face.** `top_k` and `between_tools` are omitted at OpenAI faces and report `unmapped-field` losses
    per spec/15 §5. `disable_parallel_tool_use` maps loss-free to OpenAI `parallel_tool_calls` with inverted polarity (since 2.5.0).

- **N-AN-20 (refusal stop reason and stop details, since 2.5.0).** Anthropic Messages represents
  model refusals via `stop_reason: "refusal"` and an accompanying `stop_details` object.
  - **Decode.** When `stop_reason == "refusal"`:
    - If `stop_details` is an object with `type == "refusal"`, its `explanation` (string or null)
      and `category` (string or null) are extracted. If `explanation` is present and non-empty,
      it decodes to `RefusalBlock{Refusal: *explanation, Category: category}` appended to `Response.Content`.
      If `explanation` is absent or null, but `category` is non-empty, it decodes to
      `RefusalBlock{Refusal: "", Category: category}`.
    - If `stop_details` is null or absent, but `stop_reason == "refusal"`, `Response.StopReason`
      is `refusal` (with no refusal content block).
  - **Encode.** In response encoding, when `Response.StopReason == "refusal"` or `Response.Content`
    contains a `RefusalBlock`:
    - `stop_reason` renders as `"refusal"`.
    - If a `RefusalBlock` exists in `Response.Content`, the block is omitted from wire `content[]`
      and its fields render onto `stop_details`:
      `{"type": "refusal", "category": b.Category || null, "explanation": b.Refusal || null}`.
      If multiple `RefusalBlock`s exist, subsequent refusal blocks record an `unsupported-semantic` loss.
    - If no `RefusalBlock` exists in `Response.Content`, `stop_details` renders
      `{"type": "refusal", "category": null, "explanation": null}`.
    - Wire `content[]` retains all remaining supported blocks (or renders `[]` if empty).
  - **Request Encode.** In request history, Anthropic Messages does not accept refusal content blocks.
    A `RefusalBlock` in request messages records an `unsupported-semantic` loss at `messages[i].content[j]`
    (detail: `"Anthropic does not support refusal content blocks in request history"`).


- **N-AN-22 (positional tool changes and compaction blocks, since 3.0.0).** Anthropic Messages supports
  mid-conversation tool set changes via `tool_addition` and `tool_removal` inside `role: "system"` messages,
  as well as `tool_changes` on server `compaction` blocks.
  - **Tool addition.** `tool` is a union of `tool_definition`, `tool_reference`, `mcp_tool_reference`,
    and `mcp_toolset_reference`. Decodes to `ToolChange{Op: "add"}`. `cache_control` attaches as `NativeAnnotation`.
  - **Tool removal.** `tool` is a union of `tool_reference`, `mcp_tool_reference`, and `mcp_toolset_reference`.
    `tool_definition` is forbidden (structural error). Decodes to `ToolChange{Op: "remove"}`. `cache_control` attaches as `NativeAnnotation`.
  - **Tool change native annotations.** On encoding a retained tool change, unknown native sources and unknown kinds produce one `unsupported-semantic` loss each at the corresponding change's `native[k]` path, with field `source` or `kind` respectively. The same rule applies to changes inside a compaction block. Opaque annotation values MUST NOT appear in the wire output or loss. If the entire change is omitted, its annotations are covered by that change's loss and MUST NOT produce duplicate losses.
  - **Compaction block.** A content block with `type: "compaction"`. Permitted ONLY as the first block of `messages[0]`.
    Appearing anywhere else or in a system message is a structural error.
    `content` is an optional string or null (`null` indicates failed compaction). Empty string `""` is a structural error.
    `encrypted_content`, `signature`, `cache_control`, and `tool_changes` (array of `ToolChange`s) are preserved.
    On encode (IR → Messages), `CompactionBlock` renders back verbatim.
    Cross-face encoders omit the block and emit an `unsupported-semantic` loss:
    `Anthropic compaction block cannot be represented on the target face`.
  - **Tool change group encoding.**
    Groups in `Request.ToolChangeGroups` are emitted as `role: "system"` messages if they fall on valid system boundaries:
    `content_index == -1`, following a user turn, and either at conversation end or followed by assistant.
    A tool addition carrying a native definition from another source has no Anthropic equivalent: omit that part and report one `unsupported-semantic` loss at the part, field `op`, with the fixed detail `positional tool availability change cannot be represented on the target face`. Do not emit an empty system message when all parts are omitted.
    Groups placed on invalid boundaries (e.g. within an assistant turn or following system) MUST NOT be shifted;
    each part in the group emits an `unsupported-semantic` loss (`positional tool availability change cannot be represented on the target face` or `positional system text has no equivalent on the target face`).
    `id` and non-empty `extra` record one `unmapped-field` loss each only when the group is emitted
    as a system message. A group omitted because its boundary is invalid, it has no parts, or every
    part is omitted does not record separate losses for `id` or `extra`. The `id` detail is
    `additional_tools item id has no equivalent on the target face`. The `extra` detail is
    `additional_tools item extensions have no equivalent on the target face`. Do not send those
    properties to Anthropic or include their names or values in the loss.
    A present `clear_at` or message-level `output_config` on any `role: "system"` message records
    one `unmapped-field` loss each and is not stored. Tool changes in that message are still decoded.

- **N-AN-23 (provider-hosted web_search history, since 3.3.0).** Anthropic `server_tool_use` and `web_search_tool_result` content blocks map to `ServerToolUseBlock` and `WebSearchToolResultBlock` on the same face. They are not an IR representation of Responses `web_search_call` and MUST NOT be converted to or from `WebSearchCallBlock`, `tool_use`, or `function_call`.
  - **Decode.** `server_tool_use` requires non-empty string `id` and string `name`, and `input` MUST be a JSON object. Only `name: "web_search"` is mapped; any other name records one `unsupported-semantic` loss at the block with field `type` and is omitted. `web_search_tool_result` requires non-empty string `tool_use_id`, and `content` MUST be a JSON array of results or a JSON error object. Inside that array, every object whose `type` ends with `_search_result` (including result kinds a future server revision may add) is opaque result content, never a content block; the result shape therefore does not depend on enumerating known result types. An optional `caller` on either block MUST be a JSON object. Missing or wrong-typed required fields, an absent `input`, and a non-object `caller` are structural errors.
  - **IR text.** `input`, `content`, and `caller` are stored as canonical compact JSON text (object keys in lexicographic order, no insignificant whitespace) in an IR string field (INV-1): the text is never parsed for meaning or copied into a loss detail. Source whitespace and key order are not preserved. Numbers inside the canonical text keep their literal value, including integers beyond 2^53.
  - **Encode.** Each block renders back with the same `id` / `tool_use_id`, `name`, and canonical JSON text decoded into the wire object. The result ciphertext inside `content` MUST NOT be logged or placed in a loss detail.
  - **Cross-face.** Chat Completions and OpenAI Responses omit each block and record one `unsupported-semantic` loss at that block, field `type`, detail `Anthropic web_search history cannot be represented on the target face`.

- **N-AN-21 (tool reference blocks, since 2.5.3).** Anthropic `tool_reference` content blocks in requests (typically inside `tool_result.content` or `messages[].content`) map 1:1 to `ToolReferenceBlock{ToolName}`.
  - **Decode (Messages → IR).** An object with `type: "tool_reference"` decodes to `ToolReferenceBlock{ToolName: tool_name}`. When the `tool_name` key is present it MUST be a non-empty string (an empty or null `tool_name` is a structural error, even when `name` is present); when `tool_name` is absent, `name` is tolerated as an alias under the same non-empty-string rule; a block carrying neither is a structural error. Unrecognized properties on the block are audited per [spec/02 §4](02-loss-policy.md): one `unmapped-field` loss per present property. If `cache_control` is present, it is attached as a `NativeAnnotation` (`kind: "cache_control"`; `ToolReferenceBlock` is a valid request-side `cache_control` host per [spec/15 §2](15-native-request-options.md)).
  - **Encode (IR → Messages).** `ToolReferenceBlock` encodes as `{"type": "tool_reference", "tool_name": b.ToolName}`; an empty `ToolName` is a structural error. If a `cache_control` native annotation is attached, it is emitted on the wire block.
  - **Cross-face.** Target faces without tool search reference representation (OpenAI Chat Completions, OpenAI Responses) omit the block and emit exactly one `unsupported-semantic` loss; annotations attached to the dropped block are part of the whole-block loss and MUST NOT be reported a second time.

**N-AN-11, explicit signature origins.** Bind native thinking signatures to
`anthropic` in explicit response and stream decoding. Checked requests accept
only this origin for `thinking` (spec/01 §3.10). On rejection keep the
thinking text and apply spec/02 §4.3 once in place of the unsigned warning.

- **N-AN-24 (async tool results, since 4.5.0).** A request-defined tool
  call MAY be answered with a `tool_result` block that carries `status`:
  `"running"`, `"completed"`, or `"failed"` (spec/01 INV-3a). Nothing in
  the tool definition selects this in; the `wait` tool declaration
  (`{"type": "wait_20261101", "name": "wait"}`) needs no additional
  mapping beyond spec/16's named native declaration.
  - **Decode.** A block carrying both a non-empty `status` and an
    `is_error` member is a structural error whatever the boolean value
    (the API rejects the pairing; `is_error: false` counts). The raw
    entry detects a `false` member by key presence; the typed entry
    cannot observe it and rejects only `is_error: true`. `status:
    "failed"` sets `IsError: true`; `running` and `completed` set
    `IsError: false`; an absent `status` leaves `IsError` as decoded from
    `is_error`. An unknown `status` value records one `unmapped-value`
    loss at `messages[i].content[j].status` and is treated as a final
    (closed) result with no IR `status`. An explicit `null` or
    empty-string `status` counts as absent (the same rule as other
    string host fields): it records no loss and does not conflict with
    `is_error`. Any other non-string `status` is a structural error. oxa
    does not validate the API's content constraint on a `failed` result
    (text, non-empty), exactly as it does not for `is_error: true`. The
    same rules apply to a `tool_result` answered as a custom tool: the
    `CustomToolResultBlock` carries `status` verbatim (`failed` marks a
    failed result; the type has no `is_error`).
  - **Encode.** A block with `Status` renders `status` verbatim and omits
    `is_error`; a block with no `Status` renders `is_error: true` only
    when `IsError` is set. `running` MUST render. A `CustomToolResultBlock`
    with `status` renders `status` verbatim on the wire block.
  - **INV-3a.** The request decoder accepts late results for open calls
    per spec/01 INV-3a and tracks open calls; both the accumulated and the
    replaced history shape are accepted.
  - **Cross-face.** A request carrying any `running` result is a
    structural error on every non-Anthropic target and produces no
    document. `completed` converts as the default (no status) with no
    loss. `failed` sets `IsError` and follows the target's existing
    `is_error` rules. A `failed` `CustomToolResultBlock` on a target that
    renders custom results (Chat Completions, Responses) reports one
    `unmapped-field` loss at its `.status` path, field `status` (detail
    `Chat Completions tool messages have no status field` for Chat
    Completions, `Responses custom_tool_call_output items have no status
    field` for Responses), after the result body's own losses, and still
    renders the result body; a target that omits custom results entirely
    (Gemini, Jev) keeps only its existing whole-block loss.

- **N-AN-25 (resumption tokens, since 4.6.0).** Anthropic Messages exposes
  resumable turns through a request `resumption` option and a response
  `stop_details.resumption` object. The HTTP beta header belongs to the
  caller and is not part of oxa.
  - **Request decode.** `resumption` is an object `{type, token?}` or null;
    null counts as absent. `type` MUST be `"enabled"` or `"disabled"`; a
    `token` member is allowed only with `enabled`, and when present MUST be
    a string (including the empty string) or null (null counts as absent).
    Any other type or member type is a structural error. Unknown members are
    audited per [02](02-loss-policy.md) §4 and are not stored in the
    annotation value. The option is stored as one request
    `NativeAnnotation` (`source: "anthropic"`, `kind: "resumption"`, `value`
    the canonical compact JSON text of the object with lexicographically
    sorted keys; spec/15 §3.10), with omission `{field: "resumption",
    reason: "unsupported-semantic", detail: "Anthropic resumption token has
    no equivalent on the target face"}`. Decode records one
    `unsupported-semantic` loss at `resumption`, field `resumption`
    (detail `Anthropic resumption has no IR equivalent`).
  - **Request encode.** The native annotation renders `resumption` back on
    the wire with no loss; a malformed annotation is a structural error.
    Other faces omit it with the annotation's omission loss at `native[i]`
    (field `resumption`), except Jev, which follows its existing N-JEV-10
    rule: one `unmapped-field` loss at `native`, field `native` (spec/17).
  - **Response decode.** `stop_details.resumption` is read independently of
    `stop_reason` and `stop_details.type`, so a refusal's `stop_details` may
    carry both the refusal fields (N-AN-20) and `resumption`. It MUST be an
    object with a non-empty string `type`; `token` when present MUST be a
    string (including the empty string) or null (null counts as absent). A
    non-object, missing or non-string `type`, or a non-string `token` is a
    structural error. Known types are `available`, `unavailable`, and
    `available_on_other_model`; any other type is preserved and records one
    `unmapped-value` loss at `stop_details.resumption.type`, field `type`.
    The object decodes to `Response.Resumption{Type, Token}`; token presence
    is preserved (an empty string is present), the token is an opaque string
    and MUST NOT appear in a loss detail or be validated.
    `stop_details.resumption` is not a stop reason.
  - **Response encode.** When `Response.Resumption` is present, the response
    renders `stop_details` with a `resumption` object (`type`, and `token`
    when present, including an empty string). When a refusal also renders
    `stop_details`, both share the one object: `type: "refusal"` with its
    category and explanation plus `resumption`. Otherwise
    `stop_details.type` is the rendered wire `stop_reason` (for example
    `max_tokens`). The token is written verbatim.
  - **Streaming.** In `message_delta`, `delta.stop_details.resumption`
    decodes to the `Resumption` of the `MessageDelta` emitted on
    `message_stop`; the stream encoder writes it back to
    `message_delta.delta.stop_details.resumption` (with `stop_details.type`
    set to the wire stop reason) and emits no extra event or delta. A
    `delta.stop_details` object without `resumption` keeps the existing one
    `unmapped-field` loss at `delta.stop_details`. Other faces encoding a
    `MessageDelta` carrying `Resumption` omit it and record one
    `unsupported-semantic` loss at `stop_details.resumption`, field
    `resumption`, with the same cross-face detail as a response.
  - **incomplete_content.** A response `incomplete_content` member is
    view-only and MUST NOT be sent back in `messages`. It is dropped with
    one `unmapped-field` loss at `incomplete_content`, field
    `incomplete_content` (detail `Anthropic incomplete_content is view-only
    and has no IR equivalent`). The encoder never writes `incomplete_content`.
  - **Cross-face response.** Other faces have no resumption representation:
    encoding an IR response carrying `Resumption` omits it and records one
    `unsupported-semantic` loss at `stop_details.resumption`, field
    `resumption` (detail `Anthropic resumption token has no equivalent on
    the target face`). The token MUST NOT be written into another face's
    fields or loss details.

## 8. Loss Catalog

Buckets follow [spec/02 §9](02-loss-policy.md#9-loss-conventions--derived-and-envelope-fields): DERIVED and
ENVELOPE fields are exempt; everything else MUST record a loss.

| Field (path context) | Bucket / reason | Direction | Detail |
|---|---|---|---|
| `tool_change_groups[i].parts[j]` (invalid boundary) | unsupported-semantic | IR → request | positional tool availability change cannot be represented on the target face |
| `tool_change_groups[i].parts[j]` (invalid text) | unsupported-semantic | IR → request | positional system text has no equivalent on the target face |
| `tool_change_groups[i]` (empty group) | unsupported-semantic | IR → request | empty positional tool group cannot be represented on the target face |
| `tool_change_groups[i].id` (emitted group) | unmapped-field | IR → request | additional_tools item id has no equivalent on the target face |
| `tool_change_groups[i].extra` (emitted group) | unmapped-field | IR → request | additional_tools item extensions have no equivalent on the target face |
| `messages[i].clear_at` | unmapped-field | request → IR | Anthropic system message clear_at has no IR equivalent |
| `messages[i].output_config` | unmapped-field | request → IR | Anthropic per-message output_config has no IR equivalent |
| response `type`, `role` | exempt (envelope) | both | N-AN-10 |
| `cache_control` on an unsupported/dropped block | unsupported-semantic | request/response → IR | part of the whole dropped block (N-AN-9) |
| `params.response_format` | unmapped-field | IR → request | unsupported format variant (N-AN-12) |
| `params.response_format.name`, `description`, `strict` | unmapped-field | IR → request | OpenAI-only envelope fields omitted (N-AN-12) |
| `messages[i].content[j]`, `content[i]` | unsupported-semantic | IR → request/response | `web_search_call` omitted; not rewritten as `server_tool_use` (N-R-16) |
| `server_tool_use` block | unsupported-semantic | IR → Chat Completions / Responses | Anthropic web_search history cannot be represented on the target face (N-AN-23) |
| `web_search_tool_result` block | unsupported-semantic | IR → Chat Completions / Responses | Anthropic web_search history cannot be represented on the target face (N-AN-23) |
| `server_tool_use` with a name other than `web_search` | unsupported-semantic | request/response → IR | Anthropic server tool has no IR equivalent (N-AN-23) |
| `output_config.format.type` | unmapped-value | request → IR | unknown format type (N-AN-12) |
| `thinking.budget_tokens` / `params.reasoning_effort` | degraded | both | effort mapped to/from discrete budget values with approximation when no explicit effort is present (N-AN-11, N-AN-14) |
| `content[i].signature` (unsigned thinking block) | degraded | IR → request/response | unsigned thinking block has no provider signature; request replay may be rejected (N-AN-11) |
| unknown block type or unknown image/document source type (with any annotations it carries) | unsupported-semantic | both | one whole-block loss, N-AN-9/N-AN-16 |
| unknown document `source.type` | unsupported-semantic | request → IR | one whole-block loss, N-AN-16 |
| IR document with none or multiple source forms, base64 data without `media_type`, plain text whose `media_type` is not `text/plain`, or a url/file/content form with `media_type` | unsupported-semantic | IR → request | §4, N-AN-16 |
| IR document `content` item that is not a text or image block | unsupported-semantic | IR → request | N-AN-16 |
| `metadata.<key>` other than `user_id` | unmapped-field | request, both directions (one loss per key) | N-AN-8, since 2.5.0 |
| `messages[i].role` (mid-conversation system message) | degraded | request → IR | Anthropic mid-conversation system message is carried as request-level system content; mid-conversation position is not preserved. (N-AN-15) |
| `redacted_thinking` block (cross-face) | unsupported-semantic | IR → target face | anthropic encrypted thinking replay state; the target face cannot preserve this block (N-AN-17) |
| `tool_reference` block (cross-face) | unsupported-semantic | IR → target face | tool reference block; target face does not support tool search references (N-AN-21) |
| `text.citations` (cross-face: anthropic) | unsupported-semantic | IR → target face | anthropic text citations; the target face cannot preserve source locations and replay metadata (N-AN-18) |
| `text.citations` (cross-face: openai) | unsupported-semantic | IR → Anthropic | openai text annotations; the target face cannot preserve source locations and replay metadata (N-AN-18) |
| `text.citations[k].file_id` (request encode replay) | unmapped-field | IR → request | response citation file_id has no request-side representation (N-AN-18) |
| `unknown citation type` | unsupported-semantic | request/response → IR | unsupported citation type; dropped at leaf index (N-AN-18) |
| `max_tokens` default on encode | degraded | IR → request | N-AN-2: default 4096 applied when IR lacks `Params.MaxTokens` |
| IR image with both/neither of data and URL, data without `media_type`, URL with `media_type` | unsupported-semantic | IR → request | §4 |
| `params.logprobs` / `params.top_logprobs` | unmapped-field | IR → request | Anthropic Messages has no log-probability sampling parameter |
| IR block type with no Messages equivalent in its position | unsupported-semantic | IR → request | N-AN-5 |
| IR tool-choice mode with no Messages equivalent | unsupported-semantic | IR → request | N-AN-6 |
| unknown `stop_reason` value | unmapped-value | response → IR | maps to IR `other` |
| `messages[i].content[j].status` unknown value | unmapped-value | request → IR | unknown async status treated as a final result (N-AN-24) |
| `resumption` (request option) | unsupported-semantic | request → IR | Anthropic resumption has no IR equivalent (N-AN-25) |
| `stop_details.resumption.type` unknown value | unmapped-value | response → IR | unknown Anthropic resumption type preserved as written (N-AN-25) |
| `incomplete_content` | unmapped-field | response → IR | Anthropic incomplete_content is view-only and has no IR equivalent (N-AN-25) |
| `stop_details.resumption` (IR → non-Anthropic response) | unsupported-semantic | IR → response | Anthropic resumption token has no equivalent on the target face (N-AN-25) |
| `delta.stop_details` (stream, without `resumption`) | unmapped-field | stream → IR | stop_details is not mapped on the streaming path without a resumption object (N-AN-25) |
| unrecognized non-exempt property on a recognized Messages object | unmapped-field | request/response → IR | one loss per present property; see spec/02 §4; unknown block types remain one whole-block loss (N-AN-9) |
| missing/non-positive `max_tokens`, missing `stop_reason`, malformed blocks | structural error | as noted | not losses; conversion fails |
| IR `text` / `tool_use` block `signature` (message content, response content, or nested tool result content) | unmapped-field | IR → request/response | since 3.4.0 (spec/01 §3.4): one loss per block at the block path + `.signature`; Anthropic Messages has no host field |

## 9. References

- [00 — Scope and Architecture](00-scope-and-architecture.md)
- [01 — Intermediate Representation](01-intermediate-representation.md)
- [02 — Loss Policy](02-loss-policy.md)
- [03 — Model Handling](03-model-handling.md)
- [vectors/README.md](../vectors/README.md) — loss buckets and
  from-ir rendering defaults
- Anthropic Messages API reference,
  <https://docs.claude.com/en/api/messages> (retrieved 2026-08-28)
