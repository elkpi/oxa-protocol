# 10 — Mapping: OpenAI Chat Completions

This document is the normative mapping between the OpenAI Chat Completions
(CC) face and the oxa intermediate representation (spec/01). It covers the
non-streaming request and response conversion implemented by the Go spoke
`go/openai/chatcompletions`. Streaming is out of scope here (see §6).

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "MAY", and "OPTIONAL" are to be
interpreted as described in RFC 2119 and RFC 8174 (see
[README.md](README.md)).

## 1. Overview

The CC face is the OpenAI `POST /v1/chat/completions` protocol: a flat
`messages` array of role-tagged messages, function tools, and sampling
parameters. Conversion to the IR is total for the supported subset
(text, system, multi-turn, parameters, tools, images); every input the
converter cannot carry semantically is dropped with a loss record rather
than an error (spec/02). Errors are reserved for structural type
violations of known fields: unknown `role` values, a non-string content
leaf where a string is required, a missing `finish_reason`, a request
with no conversation messages, or choices missing entirely.

## 2. Wire Objects

Reference snapshot (retrieved 2026-08-28):

- API reference: <https://platform.openai.com/docs/api-reference/chat>
- Guide: <https://platform.openai.com/docs/guides/text-generation>

The wire objects in scope are:

- **Request**: `model`, `messages[]`, `temperature`, `top_p`,
  `max_tokens`, `stop`, `tools[]`, `tool_choice`, and the unsupported
  `parallel_tool_calls`, `functions`, `function_call`,
  `response_format`, `logprobs`, `top_logprobs`. `metadata` is a string
  map and maps to `Request.Metadata` (since 2.5.0).
- **Message**: `role` (`system` | `developer` | `user` | `assistant` | `tool`),
  `content` (string or content-parts array), `tool_calls[]`
  (assistant), `tool_call_id` (tool), `function_call` (legacy).
- **ContentPart**: `type` (`text` | `image_url`), `text`,
  `image_url.url`.
- **Tool**: `type: "function"` with `function.name`,
  `function.description`, `function.parameters` (JSON Schema); or `type: "custom"` with
  `custom.name`, `custom.description`, `custom.format` (spec/13, since 2.3.1).
- **ToolChoice**: string mode (`none` | `auto` | `required`) or named object (`type: "function", function: {name}` / `type: "custom", custom: {name}`).
- **Response**: `id`, `object`, `created`, `model`, `choices[]`,
  `usage` (`prompt_tokens`, `completion_tokens`, `total_tokens`).
- **Choice**: `index`, `message`, `finish_reason`.

## 3. Request Field Mapping (CC → IR / IR → CC)

| CC field | IR destination | Notes |
|---|---|---|
| `model` | `Request.Model` | passed through the model map (spec/03) |
| `messages[role=system].content` | `Request.System[]` (in wire order) | N-CC-1 |
| `messages[role=user].content` | `Messages[role=user].Content` blocks | N-CC-2 |
| `messages[role=assistant].content` | `Messages[role=assistant].Content` blocks | N-CC-2 |
| `messages[role=assistant].tool_calls[]` | `ToolUseBlock`s and `CustomToolUseBlock`s appended after text blocks | N-CC-4, N-CC-14 |
| `messages[role=tool]` (consecutive run) | one user message of `ToolResultBlock`s / `CustomToolResultBlock`s | N-CC-5, N-CC-14 |
| `messages[].tool_call_id` | `ToolResultBlock.ToolUseID` / `CustomToolResultBlock.ToolUseID` | N-CC-5, N-CC-14 |
| `tools[].function.{name,description,parameters,strict}` | `Tools[].{Name,Description,InputSchema,Strict}` | bidirectional; schema bytes carried verbatim (INV-1), strict preserves omission, false and true |
| `tools[].custom.{name,description,format}` | `Tools[type=custom].{Name,Description,Format}` | N-CC-14 (since 2.3.1) |
| `tool_choice` | `ToolChoice` (`required` ⇄ mode `any`; named function/custom ⇄ mode `tool`) | N-CC-7, N-CC-14 |
| `temperature` | `Params.Temperature` | 1:1 |
| `top_p` | `Params.TopP` | 1:1 |
| `max_tokens` | `Params.MaxTokens` | 1:1 |
| `max_completion_tokens` | `Params.MaxTokens` + `NativeAnnotation` | 映射至 Params.MaxTokens，通过 NativeAnnotation (kind: "max_completion_tokens") 记忆拼写，与 max_tokens 互斥（N-NAT-2/3，规范 2.4.10） |
| `store` | `Request.Native` (`kind: "store"`) | 布尔留存标记，同面与 Responses 转换无损保真，跨面至 Anthropic 时 store:true 报 unsupported-semantic，store:false 零损（N-NAT-2/3，规范 2.4.10） |
| `stream` | `Request.Native` (`kind: "stream"`) | 传输控制标记，同面精准还原，跨面转换 0 loss（N-NAT-2/3，规范 2.4.10） |
| `stream_options` | `Request.Native` (`kind: "stream_options"`) | 流式选项，包含 include_usage 校验与未知子字段审计；跨面降级为 degraded 损失（N-NAT-2/3，规范 2.4.10） |
| `prompt_cache_key` | `Request.Native` (`kind: "prompt_cache_key"`) | OpenAI prompt 缓存分区键；OpenAI 家族内 0 loss 回转；跨面至 Anthropic 时记 unmapped-field（spec/15 §3.7，规范 2.5.0） |
| `prompt_cache_options` | `Request.Native` (`kind: "prompt_cache_options"`) | OpenAI prompt 缓存全局配置；OpenAI 家族内 0 loss 回转；跨面至 Anthropic 时记 unmapped-field（spec/15 §3.7，规范 2.5.0） |
| `prompt_cache_breakpoint` (content part) | `Block.Native` / `SystemBlock.Native` (`kind: "prompt_cache_breakpoint"`) | OpenAI 显式内容缓存断点；OpenAI 家族内 0 loss 回转；单文本块简写防护；跨面至 Anthropic 时记 unmapped-field（spec/15 §3.7，规范 2.5.0） |
| `stop` | `Params.StopSequences` | 1:1 both directions (the Loss Catalog `stop_sequence` entry is the response-side value loss, not this parameter) |
| `reasoning_effort` | `Params.ReasoningEffort` | 1:1; unknown values dropped with unmapped-value (N-CC-12, since 2.0; xhigh and max since 2.4) |
| `verbosity` | `Params.Verbosity` | `low`, `medium`, `high` map 1:1 since 2.5.0. Absent or null means unset; unknown strings produce `unmapped-value` at `verbosity`; non-strings are structural errors |
| `image_url.url` (https or `data:image/...;base64,...`) | `ImageBlock.URL` or `ImageBlock.{MediaType,Data}` | N-CC-3 |
| `metadata` | `Request.Metadata` | 1:1 string map, both directions, 0 loss (since 2.5.0). Absent, JSON null, and `{}` are empty. A non-object, non-string value, or empty key (`""`) is a structural error |
| `parallel_tool_calls` | `ToolChoice.DisableParallel` | boolean; inverted polarity: `parallel_tool_calls = !disable_parallel` (N-CC-16, since 2.5.0) |
| `functions`, `function_call` | — | unmapped-field loss |
| `response_format` | `Params.ResponseFormat` | N-CC-13 (since 2.1); 1:1 unwrapped json_schema |
| `logprobs` | `Params.Logprobs` | 1:1 boolean (since 3.3.0); non-boolean is a structural error |
| `top_logprobs` | `Params.TopLogprobs` | 1:1 non-negative integer (since 3.3.0); negative or non-integer is a structural error |

For a function declaration, wire `function.strict: null` is normalized to an
absent `Tool.Strict` without loss, just like an omitted field. A present
non-null value MUST be a boolean. On encode an absent `Tool.Strict` is omitted;
this does not preserve the original `null` spelling. Canonical IR continues
to forbid `null` (spec/01 §2).

On encode (IR → CC), when no system block carries `role: "developer"`,
`Request.System` is rendered as exactly one leading `role: "system"` message
whose string content is the concatenation of all system block texts (N-CC-1).
When any system block carries `role: "developer"`, each system block renders
as its own `system` or `developer` message in order. `Params.StopSequences`
renders as `stop`; all other params render 1:1 with their omitempty semantics.

来源限定的 `Tool[type=native]` 及指向它的 named choice 不映射为 CC function/custom，按 [spec/16](16-native-tool-declarations.md) 逐声明省略并记录 `unsupported-semantic` loss。

## 4. Response Field Mapping

| CC field | IR destination | Notes |
|---|---|---|
| `choices[0].message.content` | `Response.Content` blocks | only the first choice is converted |
| `choices[0].message.reasoning_content` | `ThinkingBlock.Thinking` | N-CC-12 (since 2.0) |
| `choices[0].message.tool_calls[]` | `ToolUseBlock`s appended after the text blocks | N-CC-4 |
| `choices[0].finish_reason` | `Response.StopReason` | N-CC-11 |
| `id` | `Response.ID` | |
| `model` | `Response.Model` | via model map |
| `usage.prompt_tokens` | `Usage.InputTokens` | |
| `usage.completion_tokens` | `Usage.OutputTokens` | |
| `usage.prompt_tokens_details.cached_tokens` | `Usage.InputTokensDetails.CachedTokens` | 1:1 (since 2.0) |
| `usage.prompt_tokens_details.cache_write_tokens` | `Usage.InputTokensDetails.CacheWriteTokens` | 1:1 (since 4.2.0); explicit zero preserved as non-nil |
| `usage.completion_tokens_details.reasoning_tokens` | `Usage.OutputTokensDetails.ReasoningTokens` | 1:1 (since 2.0) |
| `usage.total_tokens` | — | DERIVED, exempt (recomputed on encode) |
| `object`, `created`, `choices[].index`, `message.role` | — | ENVELOPE, exempt |
| `choices[1:]` | — | not carried; a response MUST carry at least one choice (error otherwise) |

**Standard unmapped response members (spec/02 §4.1).** The OpenAI Chat
Completions schema declares the following response members, and the IR has no
field that carries them. On decode each is dropped with one
`unmapped-standard-field` loss at its source path:

| Position | Members |
|---|---|
| response | `service_tier`, `system_fingerprint` |
| `choices[].logprobs` | the whole member, including `content[]`, `refusal` and their `top_logprobs` |
| `usage.prompt_tokens_details` | `audio_tokens`, `image_tokens`, `text_tokens` |
| `usage.completion_tokens_details` | `accepted_prediction_tokens`, `audio_tokens`, `rejected_prediction_tokens`, `text_tokens` |

`usage.prompt_tokens_details.cached_tokens`,
`usage.prompt_tokens_details.cache_write_tokens`, and
`usage.completion_tokens_details.reasoning_tokens` are mapped and are not in
this list. Every other unmodeled response member, including a member the
protocol adds later, reports `unmapped-field`.

Since 4.2.0 an IR response block carrying a non-empty `phase` (TextBlock or
RefusalBlock) or reasoning `kind` (ThinkingBlock) has no Chat Completions
wire field: the block still renders and one `unmapped-field` loss is recorded
at its `.phase` or `.kind` path. `cache_write_tokens` maps 1:1 between
Chat Completions and IR; `cache_write_tokens_details` has no Chat Completions
equivalent and reports one `unmapped-field` loss at
`usage.input_tokens_details.cache_write_tokens_details` on encode (spec/11
N-R-13 / N-R-13a / N-R-13b, spec/01 §3.4/§4.2).

`finish_reason` mapping: `stop` → `end_turn`, `length` → `max_tokens`,
`content_filter` → `refusal`, `tool_calls` → `tool_use`; any other value
maps to `other` with an `unmapped-value` loss; a missing value is a
structural error. On encode the inverse mapping is used, with the
exception that IR `stop_sequence` renders as `finish_reason: "stop"`
plus a value loss for the unmatched-sequence identity (see Loss
Catalog); an IR stop reason outside the five known values is a
structural error.

## 5. Envelope rendering defaults (IR → CC)

When the IR lacks CC envelope fields, the encoder synthesizes fixed
values and records no loss (from-ir rendering defaults,
[vectors/README.md](../vectors/README.md)): `object: "chat.completion"`,
`created: 0`, a single choice with `index: 0` and
`message.role: "assistant"`, and `usage.total_tokens` recomputed as
input + output.

## 6. Streaming Event Mapping

Deferred to [spec/20](20-streaming-semantics.md) (streaming semantics). This document
MUST NOT be cited for streaming behavior.

## 7. Normalization Rules

Each rule has a stable ID usable as a vector tag.

- **N-CC-1 (system extraction and concatenation).** Every
  `role: "system"` or `role: "developer"` message, in wire order, converts to IR system blocks
  (text parts only; non-text parts in a system/developer message are
  unsupported-semantic losses; `developer` messages set `role: "developer"` on each extracted block since 2.5.0).
  On encode, when no system block carries `role: "developer"`, all IR system blocks MUST be
  concatenated, in order, into exactly one leading system message whose
  content is the concatenated string. When any system block carries `role: "developer"`,
  each system block renders as its own `system` or `developer` message in order.
- **N-CC-2 (content normalization).** String content becomes one IR
  `TextBlock`. A parts array becomes one block per part (`text` →
  `TextBlock`, `image_url` → `ImageBlock` via N-CC-3, `file` →
  `DocumentBlock` via N-CC-14; `input_audio` → `AudioBlock` via [19](19-audio-input.md), N-AUD-1); part types other
  than `text`, `image_url`, `file`, and `input_audio` are dropped as unsupported-semantic
  losses. A non-system message whose decoded content is empty MUST
  carry a single empty `TextBlock` (spec/01 §3.3). On encode, user
  content renders as a plain string when it is text-only and as a parts
  array when it contains at least one image or document.
- **N-CC-3 (image URL normalization).** An `image_url.url` that is a
  syntactically valid absolute `https:` URL converts to
  `ImageBlock.URL`. A `data:<media>;base64,<payload>` URL whose media
  type starts with `image/` (case-insensitive) and is not bare
  `image/` converts to `ImageBlock.{MediaType, Data}`. Anything else —
  non-https schemes, malformed https/data URLs, non-image data URLs —
  is dropped as an unsupported-semantic loss. On encode the inverse
  forms are emitted; an IR image carrying both data and URL, a
  non-image or bare media type, or an unusable URL is dropped with an
  unsupported-semantic loss.
- **N-CC-4 (assistant tool calls).** Each `tool_calls[]` entry of type
  `function` becomes a `ToolUseBlock` appended after the assistant
  message's normal content blocks, in wire order; non-`function` tool
  call types are unsupported-semantic losses. `function.arguments` is
  opaque JSON text: the decoder MUST wrap it into the IR raw JSON
  string token without parsing or reformatting, and the encoder MUST
  unwrap only the JSON string envelope, preserving the argument bytes
  exactly (INV-1, spec/01). A message with `content: null` and tool
  calls converts to tool-use blocks only.
- **N-CC-5 (tool-result run merge).** A maximal run of consecutive
  `role: "tool"` messages converts to one IR user message whose content
  is the ordered list of `ToolResultBlock`s, one per wire message, keyed
  by `tool_call_id` (INV-4). Each result's content is decoded by
  N-CC-2.
- **N-CC-6 (IR tool result rendering).** On encode, each IR
  `ToolResultBlock` in a user message renders as one
  `role: "tool"` message with `tool_call_id` and string content
  equal to the concatenation of the result's text blocks. Non-text
  result content blocks are unsupported-semantic losses, and a true
  `IsError` records an unmapped-field loss (CC tool messages have no
  `is_error`).
- **N-CC-7 (tool choice mapping).** `auto` and `none` map to the
  eponymous IR modes; `required` maps to mode `any`; a named
  `{type: "function", function: {name}}` maps to mode `tool` with the
  name. Any other form is an unsupported-semantic loss. The mapping is
  inverted on encode; IR mode `tool` with an empty name is an
  unsupported-semantic loss.
- **N-CC-8 (assistant rendering).** On encode, assistant `TextBlock`s
  are concatenated, in order, into the message's string `content`, and
  `ToolUseBlock`s render as `tool_calls[]` (N-CC-4). `ImageBlock` and
  `ToolResultBlock` in an assistant message are unsupported-semantic
  losses.
- **N-CC-9 (normalized tool-result ordering).** On encode, a wire
  `role: "tool"` message MUST immediately follow the assistant message
  carrying the corresponding tool calls. When an IR user turn carries
  both `ToolResultBlock`s and ordinary content blocks, the encoder MUST
  emit the tool messages first, followed by one trailing
  `role: "user"` message holding the ordinary content. This ordering is
  a normalization, not a round-trip guarantee: whenever the semantic
  source order of the IR turn is not preserved (ordinary content that
  preceded or was interleaved with tool results in the IR), the
  converter MUST record a `degraded` loss identifying the reordering.
- **N-CC-10 (finish reason mapping).** As specified in §4. Unknown
  values map to IR `other` with an `unmapped-value` loss; the empty
  value is a structural error.
- **N-CC-11 (envelope defaults).** As specified in §5; no losses are
  recorded for synthesized envelope fields or the derived
  `total_tokens`.
- **N-CC-12 (reasoning content and effort).** On decode,
  `message.reasoning_content` (nonstream) and
  `choices[0].delta.reasoning_content` (stream) convert to
  `ThinkingBlock.Thinking` / `thinking_delta`; Chat Completions never supplies
  `signature`. On encode, each IR `ThinkingBlock` renders as string
  `reasoning_content` on the message or choice delta; a present `signature`
  records an `unmapped-field` loss. Request `reasoning_effort` maps 1:1 to
  `Params.ReasoningEffort` (`minimal`, `low`, `medium`, `high`); unknown inbound
  values are dropped with an `unmapped-value` loss.

- **Response format mapping (N-CC-13).** `response_format` maps 1:1 to
  `Params.ResponseFormat` (since 2.1). `type: "text"` maps to text variant;
  `type: "json_object"` maps to json_object variant; `type: "json_schema"`
  unwraps nested `json_schema` into flat fields (`name`, `description`, `schema`,
  `strict`). Unrecognized `type` values are dropped with an `unmapped-value` loss.
  On encode, IR `ResponseFormat` renders back as CC `response_format` with nested
  `json_schema` wrapping. A JSON Schema without a non-empty name cannot be
  represented: omit the entire response format and record one
  `unsupported-semantic` loss at `params.response_format`, with field `name`.
  Do not synthesize a name. The strict-schema encoder in
  [23](24-schema-dialect-compatibility.md) may write a caller-supplied fallback
  name instead of omitting the format, and refuses a schema the target dialect
  cannot carry.

- **Custom tool mapping (N-CC-14).** Chat Completions natively supports Custom Tools
  (spec/13, since 2.3.1). `tools[type=custom].custom.{name,description,format}` maps
  1:1 to IR `Tool{Type: "custom", Name, Description, Format}`. When `custom.format` is omitted,
  IR `Tool.Format` is absent; when `custom.format` is present with `type: "text"` or valid `grammar`,
  it maps to the corresponding IR format. Unrecognized format types or grammars record an
  `unsupported-semantic` loss on `tools[i].custom.format`. `tool_choice: {type: "custom", custom: {name}}`
  maps 1:1 to IR `ToolChoice{Mode: "tool", ToolType: "custom", Name}`. Assistant message
  `tool_calls[type=custom].custom.{name,input}` maps to IR `CustomToolUseBlock`, where `input`
  is a required string (even if empty). Tool messages (`role: "tool"`) answering custom tool calls
  map to IR `CustomToolResultBlock`. When `output` is a string, it encodes as string `content`;
  when `output` is an array of text/image content blocks, it encodes as an array of `ContentPart`s
  without collapsing to a plain string. Both directions preserve string vs array distinction (spec/13 §2).

- **N-CC-14 (file content parts, since 2.5.0).** Chat Completions `file` content parts
  in user messages map to `DocumentBlock` (request-side only).
  - **Decode.** Each `file` content part must be a JSON object containing a `file` object.
    The inner `file` object must specify exactly one of:
    - `file_id`: a non-empty string. Maps to `DocumentBlock{FileID: file_id}`.
    - `file_data`: a non-empty string. May be raw base64 (maps to `DocumentBlock{Data: file_data, MediaType: "application/pdf"}`)
      or a `data:<media>;base64,<payload>` URL (maps to `DocumentBlock{Data: payload, MediaType: media}`).
    Missing `file` object, specifying none or more than one of `file_id` and `file_data`, or non-string/empty values, is a structural error.
    Optional wire fields: `file.filename` (string) is dropped with an `unmapped-field` loss.
    Unknown fields on the part or on `file` record `unmapped-field` losses in source order.
    In response decoding, `file` content parts have no IR equivalent and record an `unsupported-semantic` loss.
  - **Encode.** In a user message, `DocumentBlock` renders as a `file` content part
    (forcing array representation of `content`):
    - Conflicting sources (more than one of `FileID`, `Data`, `URL` non-empty) or missing sources record an `unsupported-semantic` loss.
    - A plain-text, content-string, or content-block source (`Text`, `ContentText`, or `Content`; N-AN-16) is not a file source. Alone, it records `unsupported-semantic` with detail `IR DocumentBlock carries no supported file source`. Combined with `FileID`, `Data`, or `URL`, it records `IR DocumentBlock carries conflicting file sources`. Neither case renders a `file` part.
    - `FileID` present: renders `{"type": "file", "file": {"file_id": *FileID}}` with zero loss.
    - `Data` present: if `MediaType` is present and not `"application/pdf"`, the non-PDF document cannot be represented in Chat Completions and records an `unsupported-semantic` loss (detail: `"Chat Completions file content parts do not support non-PDF media types; file dropped"`). Otherwise renders `{"type": "file", "file": {"file_data": *Data}}` with zero loss.
    - `URL` present: Chat Completions has no URL source form for files. The block is dropped with an `unsupported-semantic` loss
      (detail: `"Chat Completions file content parts do not support url sources; file dropped"`).
    `DocumentBlock` in an assistant message cannot be rendered and records an `unsupported-semantic` loss (detail: `"IR DocumentBlock cannot be rendered in a Chat Completions assistant message"`).

- **N-CC-15 (refusal content and finish reason, since 2.5.0).** Chat Completions supports
  refusals via `message.refusal` (response and assistant replay).
  - **Decode.** When `choices[0].message.refusal` is a non-empty string, it maps to
    `RefusalBlock{Refusal: refusal}` in `Response.Content`. If `choices[0].finish_reason` is
    `content_filter`, `StopReason` is `refusal`. In request history, an assistant message
    with non-empty `refusal` similarly decodes to `RefusalBlock`.
  - **Encode.** When `Response.Content` contains a `RefusalBlock`, its `Refusal` string is
    rendered into `choices[0].message.refusal`. The block is omitted from `message.content`
    (rendering `content: null` when no other text blocks exist). If `RefusalBlock.Category`
    is non-empty, an `unsupported-semantic` loss is recorded at `choices[0].message.refusal`
    (detail: `"Anthropic refusal category has no Chat Completions equivalent"`).
    When `Response.StopReason == "refusal"`, `choices[0].finish_reason` renders as `"content_filter"`.
    In request history, `RefusalBlock` in an assistant message renders into `message.refusal`.
    `RefusalBlock` in a user or system message records an `unsupported-semantic` loss.

- **N-CC-16 (parallel tool calling, since 2.5.0).** Chat Completions `parallel_tool_calls`
  maps to IR `ToolChoice.DisableParallel` with inverted boolean polarity:
  - **Decode.** When `parallel_tool_calls` is present, it must be a boolean (non-booleans are structural errors).
    It maps to `ToolChoice.DisableParallel = !parallel_tool_calls` (`true` -> `false`, `false` -> `true`).
    If `tool_choice` is absent on wire, `ToolChoice` is synthesized with `Mode: "auto"` and `DisableParallel`.
    If `parallel_tool_calls` is absent, `ToolChoice.DisableParallel` is unset.
    0 decode loss.
  - **Encode.** When `Request.ToolChoice` carries `DisableParallel`, `parallel_tool_calls = !*req.ToolChoice.DisableParallel`.
    When `DisableParallel` is absent, `parallel_tool_calls` is omitted.
    0 encode loss.


- **N-CC-17 (positional tool availability, since 3.0.0).** Chat Completions has only request-level `tools`
  and cannot represent mid-conversation tool additions, removals, or compaction blocks.
  - **Encode.** `Request.Tools` is NOT mutated. For each part in `req.ToolChangeGroups`:
    - Text part emits `unsupported-semantic` loss at `tool_change_groups[i].parts[j]`, field `type`:
      `positional system text has no equivalent on the target face`.
    - Tool change emits `unsupported-semantic` loss at `tool_change_groups[i].parts[j]`, field `op`:
      `positional tool availability change cannot be represented on the target face`.
    - An empty group emits `unsupported-semantic` loss at `tool_change_groups[i]`, field `tools`:
      `empty positional tool group cannot be represented on the target face`.
  - A `CompactionBlock` in `messages[i].content[j]` emits `unsupported-semantic` loss, field `type`:
    `Anthropic compaction block cannot be represented on the target face`.
- **N-CC-18 (tool-call thought signature, since 3.7.0).** Some
  OpenAI-compatible backends (notably Gemini) attach a vendor extension object
  to a tool call: `extra_content.google.thought_signature`. This is the
  OpenAI-compatibility spelling of the same reasoning-replay token that the
  native Gemini face carries as `thoughtSignature` (spec/18).
  - **Decode.** When a `tool_calls[]` entry (nonstream
    `message.tool_calls[]` or stream `choices[0].delta.tool_calls[]`) carries
    `extra_content.google.thought_signature` as a non-empty JSON string, it maps
    verbatim to the resulting `ToolUseBlock.Signature` (INV-1 opaque string,
    spec/01 §3.4). The signature is emitted on the block (nonstream) or on
    `content_block_start` (stream). Only exact key names (lowercase "google",
    "thought_signature") are recognized. A malformed value — non-string or null
    signature, non-object `extra_content`/`google`, or a custom tool call
    carrying `extra_content` — is not mapped and is reported as one `unmapped-field`
    loss per occurrence rooted at the tool-call path on field `extra_content`
    (a stream that repeats the malformed extension reports each chunk); this is
    never a structural error and is uniform across implementations. Unknown
    sibling keys inside a recognized object are reported individually by the
    raw JSON audit (spec/02 §4); a case-variant sibling key such as
    `Extra_Content` is one such unknown key and never overrides the exact
    lowercase `extra_content`. A known string-valued `thought_signature` that is
    present does not produce a loss even when siblings do.
    When the extension arrives before the streamed slot binds its variant,
    retain the occurrence in source order. If the slot binds as custom, report
    one parent-level `extra_content` loss at each such occurrence and absorb
    its descendant losses. If it binds as function, keep the signature and
    audit unknown members as usual.
  - **Encode.** By default a `ToolUseBlock.Signature` is omitted with one
    `unmapped-field` loss (the 3.4.0 rule), keeping standard Chat Completions
    output free of the non-standard field. Callers that target a
    Gemini-compatible Chat Completions backend opt in per conversion (Go
    `WithGeminiCompatOutput`, Rust `Config::with_gemini_compat_output`,
    TypeScript/Python `geminiCompatOutput`/`gemini_compat_output`, C++
    `Options.gemini_compat_output`); with the option set the signature renders
    as `extra_content.google.thought_signature` on the corresponding tool call
    (nonstream) or in the tool-call stream at exactly one of two positions,
    matched by native `index`:
    - a block-start signature is written on the call's first delta (the
      declaration), so it is independent of argument chunking (N-S-9);
    - a signature that arrives only as a `signature_delta` is written on the
      first declared delta when no argument delta has declared the call yet;
      if an argument delta already declared it, the signature is written as a
      supplemental `tool_calls` delta after the declaration. IR places
      `SignatureDelta` after `InputJSONDelta`, so the arguments are already
      queued for the declaration when the signature arrives; emitting the
      signature as a separate delta for the same native `index` preserves the
      native tool-delta order and chunking. `extra_content` never precedes
      `id`/`type`/`function` in either form.

    A block-start signature is authoritative: a later `signature_delta` is
    absorbed, so the rendered signature never depends on argument chunking.
    `TextBlock` signatures and reasoning signatures remain `unmapped-field`
    losses in both modes. Vectors opt in via the `gemini-compat-encode` tag.

**N-CC-18, explicit signature origins.** A compatibility extension conveys
only the value. Explicit response decoding and opted-in stream collection
bind signed function calls only with a valid caller declaration of the
compatibility channel's origin. Absent or invalid declarations leave the IR
value unbound. For checked requests, `gemini_compat_output` must still be
enabled and the origin must be `generate_content` (spec/01 §3.10, spec/02
§4.3). Response and stream encoding retain the existing opt-in behavior.

- **N-CC-19 (web citation companion, explicit entries).** The default response
  encode entry (`EncodeResponse` in Go, `encodeResponse` in TypeScript,
  `encode_response` in Python, Rust, and C++) is unchanged: it reads no citation
  companion and writes no `annotations` member. The explicit Chat Completions
  response encode entry (`EncodeResponseWithCitations` in Go,
  `encodeResponseWithCitations` in TypeScript, `encode_response_with_citations`
  in Python, Rust, and C++) accepts a `WebCitation` companion
  ([01 §4.3](01-intermediate-representation.md#43-web-citation-companion-explicit-entries-only)),
  validates it against the IR response, and renders each citation on
  `choices[0].message.annotations` in companion order. Each annotation is a
  JSON object with `type: "url_citation"` and a nested `url_citation` payload
  carrying `start_index`, `end_index`, `title`, and `url`:

  ```json
  {
    "type": "url_citation",
    "url_citation": {
      "start_index": 0,
      "end_index": 4,
      "title": "Example",
      "url": "https://example.test/a"
    }
  }
  ```

  The wire shape was verified against the OpenAI API reference on 2026-12-25.
  `title` is the citation title, and the empty string is written when the
  native source provided no title. `url` is carried verbatim. Companion offsets
  are Unicode scalar-value offsets in the bound `TextBlock.Text`. Chat
  Completions renders all assistant `TextBlock`s concatenated, in content
  order, into the single `message.content` string (N-CC-8). The encoder shifts
  each citation bound to block `i` by the UTF-16 code-unit length of every
  earlier `TextBlock` in `Response.Content` (equivalently, adds the scalar-value
  count of every earlier `TextBlock` to both offsets before conversion), so the
  wire range addresses its position in the concatenated `message.content`.
  Non-text blocks contribute no characters. The written offset unit is the
  UTF-16 code unit: `start_index` is the code-unit index of the first cited
  scalar value (inclusive), and `end_index` is the code-unit index immediately
  after the last cited scalar value (exclusive), never splitting a surrogate
  pair. The OpenAI reference describes these offsets only as character indices
  for both Chat Completions and Responses; this specification pins UTF-16 code
  units for Chat Completions for the same reason as N-R-25: OpenAI's
  JavaScript/TypeScript APIs represent message text as UTF-16 strings and
  Responses already uses this unit. `choices[0].message.annotations` is one
  message-level array, so annotations for every bound block are emitted on that
  array in companion order; each citation keeps its own verified range. A valid
  companion produces no additional loss; existing IR losses are unchanged,
  including `content[i].citations` for `TextBlock.Citations`, which this entry
  never renders. A malformed companion — an out-of-range or non-`TextBlock`
  `BlockIndex`, an empty `url`, or an inverted or out-of-range range per
  [01 §4.3](01-intermediate-representation.md#43-web-citation-companion-explicit-entries-only)
  — is a structural error. The `annotations` member is omitted when the
  companion is empty; no empty `annotations` array is written. This rule
  defines encoding only: default response decoding of
  `choices[0].message.annotations` is unchanged. The official Chat Completions
  streaming `delta` carries no `annotations` member, so this version defines no
  streaming explicit entry; streaming behavior remains
  [spec/20](20-streaming-semantics.md).

## 8. Loss Catalog

| `tool_change_groups[i].parts[j]` (text part) | unsupported-semantic | IR → request | positional system text has no equivalent on the target face |
| `tool_change_groups[i].parts[j]` (tool change) | unsupported-semantic | IR → request | positional tool availability change cannot be represented on the target face |
| `tool_change_groups[i]` (empty group) | unsupported-semantic | IR → request | empty positional tool group cannot be represented on the target face |
| `messages[i].content[j]` (compaction) | unsupported-semantic | IR → request | Anthropic compaction block cannot be represented on the target face |
| `stop_details.resumption` (IR response) | unsupported-semantic | IR → response | Anthropic resumption token has no equivalent on the target face (N-AN-25) |

Buckets follow [spec/02 §9](02-loss-policy.md#9-loss-conventions--derived-and-envelope-fields): DERIVED and
ENVELOPE fields are exempt; everything else MUST record a loss.

| Field (path context) | Bucket / reason | Direction | Detail |
|---|---|---|---|
| `usage.total_tokens` | exempt (derived) | both | recomputed as prompt + completion on encode |
| `object`, `created`, `choices[].index`, `message.role`, regenerated response `id` | exempt (envelope) | both | rendering defaults / transport structure |
| `params.logprobs`, `params.top_logprobs` (IR → Anthropic) | unmapped-field | IR → request | Anthropic Messages has no log-probability sampling parameter |
| `functions`, `function_call` | unmapped-field | request → IR (also per-message `function_call`) | legacy shapes have no IR equivalent |
| `response_format.type` unknown value | unmapped-value | request → IR | unknown response_format type dropped (N-CC-13) |
| `content[i].signature` | unmapped-field | IR → response/request | Chat Completions carries no signature field on reasoning_content (N-CC-12) |
| `content[i].citations` (cross-face: anthropic) | unsupported-semantic | IR → response/request | anthropic text citations; the target face cannot preserve source locations and replay metadata (N-AN-18) |
| `content[i].citations` (cross-face: openai) | unsupported-semantic | IR → response/request | openai text annotations; the target face cannot preserve source locations and replay metadata (N-R-18) |
| `messages[i].content[j]`, `content[i]` | unsupported-semantic | IR → request/response | `web_search_call` omitted; not rewritten as a function call (N-R-16) |
| `reasoning_effort` unknown value | unmapped-value | request → IR | unknown effort values are dropped (N-CC-12) |
| `tools[i].type` ∉ {`function`,`custom`} | unsupported-semantic | request → IR | tool variant has no IR equivalent |
| content part `type` outside {`text`,`image_url`,`file`} or the audio input positions allowed by [19](19-audio-input.md) | unsupported-semantic | request → IR | part has no IR equivalent |
| `part.file.filename` | unmapped-field | request → IR | Chat Completions file filename has no IR equivalent (N-CC-14) |
| `IR DocumentBlock with url source` | unsupported-semantic | IR → request | Chat Completions file content parts do not support url sources; file dropped (N-CC-14) |
| malformed https/data `image_url`, non-image data URL | unsupported-semantic | request → IR | only valid https and `data:image/*;base64` URLs are supported |
| `tool_choice` unsupported forms | unsupported-semantic | both | see N-CC-7 |
| `finish_reason` unknown value | unmapped-value | response → IR | maps to IR `other` |
| `stop_sequence` value | unmapped-value | IR → response | CC `finish_reason: "stop"` does not identify the matched stop sequence |
| `is_error` on tool result | unmapped-field | IR → request | CC tool messages have no `is_error` field |
| `messages[i].content[j].status` on a `failed` `CustomToolResultBlock` (spec/12 N-AN-24) | unmapped-field | IR → request | `Chat Completions tool messages have no status field`; the result body still renders |
| request carrying `status: "running"` tool result (spec/12 N-AN-24) | structural error | IR → request | async tool results have no CC representation; no document is produced |
| IR image both data+URL / bad media type / unusable URL | unsupported-semantic | IR → request | see N-CC-3 |
| IR `ImageBlock`/`ToolResultBlock` in assistant message; non-text blocks in tool result | unsupported-semantic | IR → request | see N-CC-6, N-CC-8 |
| interleaved tool results and ordinary content in one IR user turn | degraded | IR → request | N-CC-9: tool messages are hoisted ahead of the trailing user content; source order is not preserved |
| unrecognized non-exempt property on a recognized Chat Completions object | unmapped-field | request/response → IR | one loss per present property; see spec/02 §4 |
| IR native request annotations with no CC representation | unmapped-field / degraded / unsupported-semantic | IR → request | reported on encode per spec/15 §4 |
| IR stop reason outside the five known values | structural error | IR → response | not a loss; conversion fails |
| IR `text` block `signature` (message content, response content, or nested tool result content) | unmapped-field | IR → request/response | since 3.4.0 (spec/01 §3.4): one loss per block at the block path + `.signature`; Chat Completions has no text-part signature field. IR `tool_use` block signatures map instead via `extra_content.google.thought_signature` (N-CC-18) |
| unrecognized `tool_calls[].extra_content` property (other vendor, extra key) | unmapped-field | request/response → IR | since 3.7.0: one loss per unrecognized property; only `extra_content.google.thought_signature` string is modeled (N-CC-18). A malformed value (non-string signature, non-object extra_content/google, custom call carrying extra_content) reports one `unmapped-field` on field `extra_content` per occurrence, never a structural error; a case-variant sibling key is audited as unknown |

## 9. References

- [00 — Scope and Architecture](00-scope-and-architecture.md)
- [01 — Intermediate Representation](01-intermediate-representation.md)
- [02 — Loss Policy](02-loss-policy.md)
- [03 — Model Handling](03-model-handling.md)
- [vectors/README.md](../vectors/README.md) — loss buckets and
  from-ir rendering defaults
- OpenAI API reference, <https://platform.openai.com/docs/api-reference/chat>
  (retrieved 2026-08-28)
