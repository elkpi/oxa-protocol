# 11 — Mapping: OpenAI Responses

This document is the normative mapping between the OpenAI Responses (RE)
face and the oxa intermediate representation (spec/01). It covers the
non-streaming request and response conversion implemented by the Go spoke
`go/openai/responses`. Streaming is out of scope here (see §6).

规范 2.2 新增的 custom 工具声明、选择、调用与结果映射见
[13 — Custom Tools](13-custom-tools.md)（N-C-1 至 N-C-5）；这些扩展与现有
function 映射并存，不得通过名称或输入内容推断类型。

规范 2.3 的专用 Apply Patch 声明、选择、请求/响应调用与结果见
[14 — Apply Patch](14-apply-patch.md)。它与名为 apply_patch 的 custom 工具严格分离。

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "MAY", and "OPTIONAL" are to be
interpreted as described in RFC 2119 and RFC 8174 (see
[README.md](README.md)).

## 1. Overview

The RE face is OpenAI's `POST /v1/responses` protocol: an `input` that is
either a plain string (the string shorthand) or an array of self-delimited
input items (message items, `function_call` items, `function_call_output`
items), top-level `instructions`, flat function tool definitions, and a
response object whose `output` array carries message, `function_call`, and
`reasoning` items. Conversion to the IR is total for the supported subset
(text, system, multi-turn, parameters, tools, images); every input the
converter cannot carry semantically is dropped with a loss record rather
than an error (spec/02). Errors are reserved for structural type violations
of known fields: an `input` that is neither string nor item array, unknown
message-item `role` values, a non-string content leaf where a string is
required, a request with neither conversation input nor system content, an unknown response
`status`, or tool input that is not a JSON string on encode.

## 2. Wire Objects

Reference snapshot (retrieved 2026-08-28):

- API reference: <https://platform.openai.com/docs/api-reference/responses>
- Guide: <https://platform.openai.com/docs/guides/responses-vs-chat-completions>

The wire objects in scope are:

- **Request**: `model`, `input` (string or item array), `instructions`,
  `temperature`, `top_p`, `max_output_tokens`, `tools[]`, `tool_choice`,
  `metadata` (string map, `Request.Metadata`, since 2.5.0), and the unsupported `text` (`verbosity`, `format`),
  `reasoning`, `parallel_tool_calls`. Responses has NO stop-sequences
  parameter.
- **Tool**: flat `type: "function"` with `name`, `description`,
  `parameters` (JSON Schema), `strict`; container types (`type: "namespace"`, `type: "toolbox"`)
  with `name`, optional `description`, and `tools[]`; or native tool declarations
  (e.g. `web_search`, `file_search`, `code_interpreter`, `computer`, `mcp`, `tool_search`).
  Tools may carry `"defer_loading": true` (N-R-15).
- **InputItem**: a message item (`type` absent or `"message"`, `role`
  `system` | `developer` | `user` | `assistant`, `content` string or parts array), a
  `function_call` item (`call_id`, `name`, optional `namespace`, `arguments`), a
  `function_call_output` item (`call_id`, `output`), an `additional_tools` item
  (`tools[]`), a `reasoning` item (`summary[]` text parts), or an unknown type.
- **ContentPart**: `type` (`input_text` | `output_text` | `input_image`),
  `text`, `image_url` (a plain https or `data:` URL string, unlike the
  Chat Completions object form).
- **Response**: `id`, `object`, `status` (`completed` | `incomplete` |
  `failed`), `model`, `output[]`, `usage` (`input_tokens`,
  `output_tokens`, `total_tokens`), `incomplete_details.reason`, `error`.
- **OutputItem**: `type` (`message` | `function_call` | `reasoning`),
  `id`, `status`, `role`, `content[]` (`output_text` parts with
  `annotations`), `call_id`, `name`, optional `namespace`, `arguments`.

来源限定的 `Tool[type=native]`：若 `source == "openai"`，在 Responses 编码时原样保真恢复其原始声明文本；若来源非 `openai`（如 `anthropic`）及指向其的 named choice，不映射为 Responses 工具，按 [spec/16](16-native-tool-declarations.md) 逐声明省略并记录 `unsupported-semantic` loss。

## 3. Request Field Mapping (RE → IR / IR → RE)

`client_metadata` 和 `metadata` 不是别名。原始请求中的 `client_metadata`
仍按 spec/02 §4 整项丢弃并报一条 `unmapped-field`；转换器不得解析其中的
JSON 字符串、转入 `Request.Native` 或回放到目标协议。需要检查 Codex 客户端
扩展时，调用方可独立使用 [spec/23](23-codex-metadata.md)，检查结果不影响转换。

| RE field | IR destination | Notes |
|---|---|---|
| `model` | `Request.Model` | passed through the model map (spec/03) |
| `instructions` | `Request.System[]` (first block) | N-R-1 |
| `input` (string) | one user message, one text block | N-R-2 |
| `input[role=system/developer]` | `Request.System[]`, after instructions, in shared wire order | N-R-1; one `degraded` loss per developer item because IR cannot retain the role distinction |
| `input[role=user/assistant].content` | `Messages[].Content` blocks | N-R-3 |
| `input[role=user/assistant].phase` | `TextBlock.Phase` / `RefusalBlock.Phase` | N-R-13a (since 4.2.0); `commentary` and `final_answer` are carried; absent or `null` means no phase; unknown values record one `unmapped-value` loss at `input[i].phase`; non-strings are structural errors |
| `input[type=function_call]` (consecutive run, incl. adjacent assistant message items) | one assistant message; `ToolUseBlock`s after any text blocks | N-R-5 |
| `input[type=function_call_output]` (consecutive run) | one user message of `ToolResultBlock`s | N-R-6 |
| `input[type=reasoning].summary[]` | assistant `ThinkingBlock`s | N-R-13; accepts `summary_text` and legacy `output_text` in encounter order |
| `input[type=reasoning].content[]` | assistant `ThinkingBlock{Kind: "reasoning_text"}` | N-R-13 (since 4.2.0); accepts `reasoning_text`; summary blocks remain untagged and precede content blocks in the canonical IR order |
| `input[type=message\|function_call\|function_call_output\|reasoning\|custom_tool_call\|custom_tool_call_output].id` and the same members on `output[]` and streamed output items | — | protocol item identity the IR does not carry; recognized and dropped with no loss (N-R-13) |
| `input[type=message\|function_call\|function_call_output\|reasoning\|custom_tool_call\|custom_tool_call_output].status` and the same members on `output[]` and streamed output items | — | protocol item lifecycle state the IR does not carry; recognized and dropped with no loss (N-R-13) |
| `input[type=web_search_call]` | assistant `WebSearchCallBlock` | N-R-16; joined to the surrounding assistant run and ordered with tool calls |
| `tools[].{name,description,parameters}` | `Tools[].{Name,Description,InputSchema}` | flat form; schema bytes carried verbatim (INV-1) |
| `tools[type=namespace/toolbox]` | `Tools[]` | flattened with `<name>.` prefix; container preserved in native annotation (N-R-15) |
| `tools[type=web_search/...]` | `Tools[]` (`type: "native"`) | source="openai", definition verbatim (N-R-15, spec/16) |
| `tools[].defer_loading` | `Tools[].Native` (`kind: "defer_loading"`) | 1:1 round-trip loss-free (N-R-15, spec/15) |
| `input[type=additional_tools]` | `ToolChangeGroups[]` | positional tool addition at message/content boundary (N-R-15, since 3.0.0) |
| `input[type=compaction]` | `Request.CompactionItems[]` | N-R-22; not a message and not an Anthropic compaction block |
| `tool_choice` | `ToolChoice` (`required` ⇄ mode `any`; `{type:"function",name}` ⇄ mode `tool`) | N-R-9; namespace split/join (N-R-15) |
| `temperature` | `Params.Temperature` | 1:1 |
| `top_p` | `Params.TopP` | 1:1 |
| `max_output_tokens` | `Params.MaxTokens` | name mapping only; loss-free both directions (N-R-7) |
| `image_url` (part field, https or `data:image/...;base64,...`) | `ImageBlock.URL` or `ImageBlock.{MediaType,Data}` | N-R-4 |
| `metadata` | `Request.Metadata` | 1:1 string map, both directions, 0 loss (since 2.5.0). Absent, JSON null, and `{}` are empty. A non-object, non-string value, or empty key (`""`) is a structural error |
| `prompt_cache_key` | `Request.Native` (`kind: "prompt_cache_key"`) | OpenAI prompt 缓存分区键；OpenAI 家族内 0 loss 回转；跨面至 Anthropic 时记 unmapped-field（spec/15 §3.7，规范 2.5.0） |
| `prompt_cache_options` | `Request.Native` (`kind: "prompt_cache_options"`) | OpenAI prompt 缓存全局配置；OpenAI 家族内 0 loss 回转；跨面至 Anthropic 时记 unmapped-field（spec/15 §3.7，规范 2.5.0） |
| `prompt_cache_breakpoint` (input part) | `Block.Native` / `SystemBlock.Native` (`kind: "prompt_cache_breakpoint"`) | OpenAI 显式内容缓存断点；OpenAI 家族内 0 loss 回转；跨面至 Anthropic 时记 unmapped-field（spec/15 §3.7，规范 2.5.0） |
| `context_management` | `Request.Native` (`source: "openai"`, `kind: "context_management"`) | Responses 压缩触发器；同脸 0 loss 回转；跨面至 Anthropic 或 Chat Completions 时记 unmapped-field（N-R-23） |
| `top_logprobs` | `Params.TopLogprobs` | 1:1 non-negative integer (since 3.3.0); absent means unset |
| `logprobs` (IR side) | — | Responses has no logprobs boolean; on encode a set `Params.Logprobs` records one unmapped-field loss at `params.logprobs` and does not emit a field (N-R-24) |
| `text.format` | `Params.ResponseFormat` | flat format object (since 2.1) |
| `text.verbosity` | `Params.Verbosity` | `low`, `medium`, `high` map 1:1 since 2.5.0. Absent or null means unset; unknown strings produce `unmapped-value` at `text.verbosity`; non-strings are structural errors. Encoding preserves `text.format` when both are present |
| `reasoning.effort` | `Params.ReasoningEffort` | 1:1 (N-R-13, since 2.0; xhigh and max since 2.4); other reasoning fields (e.g. summary preference) dropped with unmapped-field |
| `parallel_tool_calls` | `ToolChoice.DisableParallel` | boolean; inverted polarity: `parallel_tool_calls = !disable_parallel` (N-R-21, since 2.5.0) |
| function `tools[].strict` | `Tools[].Strict` | optional boolean mapped loss-free in both directions, including nested containers and `additional_tools` (N-R-15) |
| unknown `input[].type` | — | unsupported-semantic loss per item |
| `Params.StopSequences` (IR side) | — | Responses has no stop parameter; presence records exactly one unmapped-field loss on encode (N-R-7) |

For a function declaration, wire `strict: null` is normalized to an absent
`Tool.Strict` without loss, including in containers and `additional_tools`.
A present non-null value MUST be a boolean. On encode an absent `Tool.Strict`
is omitted; this does not preserve the original `null` spelling. Canonical IR
continues to forbid `null` (spec/01 §2).

On encode (IR → RE), `Request.System` is rendered as the `instructions`
string equal to the concatenation of all system block texts (N-R-1). The
input string shorthand is rendered exactly when there is no system content
and the conversation is one user message whose content is exactly one text
block; every other conversation renders as an item array (N-R-2).
User message-item content renders as a plain string when it is exactly one
text block and as a parts array otherwise; assistant message-item content
always renders as a string.

## 4. Response Field Mapping

| RE field | IR destination | Notes |
|---|---|---|
| `output[type=message].content[type=output_text].text` | `Response.Content` text blocks | N-R-3 |
| `output[type=message].phase` | `TextBlock.Phase` / `RefusalBlock.Phase` | N-R-13a (since 4.2.0); `commentary` and `final_answer` map 1:1; absent or `null` means no phase; unknown values record one `unmapped-value` loss at `output[i].phase`; non-strings are structural errors |
| `output[type=reasoning].summary[]` | `ThinkingBlock.Thinking` | N-R-13 (since 2.0); one block per summary text part; summary blocks leave `Kind` absent |
| `output[type=reasoning].content[]` | `ThinkingBlock{Kind: "reasoning_text"}` | N-R-13 (since 4.2.0); `reasoning_text` parts map in encounter order after the item's summary blocks; unknown part types records one `unsupported-semantic` loss per part at `output[i].content[j]`; unknown part properties remain `unmapped-field`. Non-empty `encrypted_content` is an `EncryptedContentBlock` (since 2.5.2) after summary and content blocks |
| `output[type=function_call]` | `ToolUseBlock`s after the text blocks | N-R-5 |
| `output[type=web_search_call]` | `WebSearchCallBlock` after the text blocks | N-R-16; `id` and `status` are semantic for this item, not envelope defaults |
| `output[type=compaction]` | `CompactionItemBlock` before thinking and text | N-R-22; ciphertext stays opaque; does not change `stop_reason` |
| `output[type=message].content[type=output_text].logprobs` | `TextBlock.Logprobs` | canonical compact JSON text (sorted keys; INV-1, since 3.3.0); empty or absent means no payload |
| `status` + `incomplete_details.reason` + `error` | `Response.StopReason` | N-R-11 |
| `id` | `Response.ID` | |
| `model` | `Response.Model` | via model map |
| `usage.input_tokens` | `Usage.InputTokens` | |
| `usage.output_tokens` | `Usage.OutputTokens` | |
| `usage.input_tokens_details.cached_tokens` | `Usage.InputTokensDetails.CachedTokens` | 1:1 (since 2.0) |
| `usage.input_tokens_details.cache_write_tokens` | `Usage.InputTokensDetails.CacheWriteTokens` | 1:1 (since 4.2.0); explicit zero preserved as non-nil |
| `usage.input_tokens_details.cache_write_tokens_details` | `Usage.InputTokensDetails.CacheWriteTokensDetails` | 1:1 (since 4.2.0); `ttl_30m_tokens` and `ttl_12h_tokens` are independent optional non-negative counts |
| `usage.output_tokens_details.reasoning_tokens` | `Usage.OutputTokensDetails.ReasoningTokens` | 1:1 (since 2.0) |
| `usage.total_tokens` | — | DERIVED, exempt (recomputed on encode) |
| `usage` absent | zero usage | ENVELOPE-exempt, no loss |
| `object`, `output[].id`, `output[].status`, `output[].role` | — | ENVELOPE, exempt |
| empty `annotations` | — | ENVELOPE, exempt; non-empty `annotations` map to TextBlock.Citations (N-R-18, since 2.5.0) |
| output message content `type` ≠ `output_text` | — | unsupported-semantic loss |

**Usage detail member names.** The Responses schema spells the usage detail
members `input_tokens_details` and `output_tokens_details`. Earlier revisions
of this mapping named them `input_token_details` and `output_token_details`,
which the protocol does not define. A decoder accepts both spellings and maps
either to the same IR fields, including the cache-write members, so a caller
that sends the earlier spelling keeps working. An encoder emits the protocol's
spelling. A `null` member is absent;
a member that is not an object, or a detail value that is not an integer, is a
structural error; two non-null spellings for the same detail are a structural
error. `input_tokens_details` takes precedence only when the earlier spelling
is absent or null. A present detail object MUST carry its IR-known count
(`cached_tokens` or `reasoning_tokens`) as a non-negative integer; a missing
count is a structural error and is never synthesized as zero. An explicit
zero is preserved as an IR zero detail, which is distinct from an absent
detail ([01 §4.2](01-intermediate-representation.md#42-usage)). The optional
`cache_write_tokens` and `cache_write_tokens_details` members follow the same
non-negative integer rule; a present detail breakdown must be an object, its
TTL members are independently optional, and unknown members inside the
modeled object are audited with `unmapped-field`. A `null` cache-write member
is absent. A `null`
`usage` member is absent and yields zero usage, not a structural error. Within a
present usage object, omitted `input_tokens` or `output_tokens` defaults to zero;
a present value, including `null`, MUST be a non-negative signed int64 integer.
This rule applies to both non-streaming responses and terminal stream events.

**Standard unmapped response members (spec/02 §4.1).** The OpenAI Responses
schema declares the following response members, and the IR has no field that
carries them. On decode each is dropped with one `unmapped-standard-field`
loss at its source path:

| Position | Members |
|---|---|
| response | `service_tier` |

`usage.input_tokens_details.cached_tokens`,
`usage.input_tokens_details.cache_write_tokens`,
`usage.input_tokens_details.cache_write_tokens_details`, and
`usage.output_tokens_details.reasoning_tokens` are mapped and are not in this
list. Every other unmodeled response member, including a member the protocol
adds later, reports `unmapped-field`. This includes extra members under the
legacy `usage.input_token_details` spelling: the known detail counts map under
either spelling, but unknown members stay `unmapped-field`.

`status` mapping (N-R-11): a non-null `error` member present or `status`
`"failed"` → IR `other` plus an unsupported-semantic loss naming the error,
except `error.code: "refusal"` which maps to `refusal` loss-free (N-R-20);
`completed` → `tool_use` when any function_call item was converted, else
`end_turn`; `incomplete` with `incomplete_details.reason`
`max_output_tokens` → `max_tokens` loss-free; `incomplete` with any other
reason → `other` plus an unmapped-value loss; any other status is a
structural error. A `null` `error` member is absent, like an omitted one.
On encode the inverse mapping is used: `end_turn` and `tool_use` render
`status: "completed"`, `max_tokens` renders `status: "incomplete"` with
`incomplete_details.reason` `"max_output_tokens"` (loss-free), `refusal`
renders `status: "failed"` with `error {code: "refusal"}`, and
`stop_sequence` renders `status: "completed"` plus an unmapped-value loss
(Responses carries no stop-sequence identity); an IR stop reason outside
the five known values is a structural error. In a streaming terminal event,
these losses are rooted at that event's `response` member (for example
`response.error` or `response.incomplete_details.reason`), because the
streaming source document nests the response object.

**Extended terminal entries.** `DecodeResponseWithTerminal` (and its JSON
form) returns the same losses plus a `Terminal`; a default entry returns
neither and keeps its old projection. The companion is derived from the same
validated response as the IR projection:

| Responses input | Category | Native |
|---|---|---|
| `completed`, no retained call | `completed` | `completed` |
| `completed` + retained call | `requires_action` | `completed` |
| `incomplete` + `max_output_tokens` | `incomplete` | `max_output_tokens` |
| `incomplete` + `content_filter` | `incomplete` | `content_filter` |
| `incomplete` + other or missing reason | `incomplete` | empty |
| `failed` + `error.code: "refusal"`, or refusal content | `refusal` | `refusal` |
| `failed` with another error, or with no error | `failed` | `failed` |
| any other status | none | none |

A refusal signal takes priority over the envelope status when choosing
`Native`; the distinction between an error-code refusal, refusal content,
and `status: "failed"` is not preserved beyond `Category`. When a recognized
envelope status carries refusal content and no error object, the explicit
entry also returns `stop_reason: "refusal"` so the companion category agrees
with the response stop reason (the default entry keeps its old projection).
An unknown status keeps the existing `other` stop reason and `unmapped-value`
loss and returns no companion; it is not a structural error. A known field
with the wrong JSON type (`status`, `error`, `error.code`, `error.message`,
`incomplete_details`, or `incomplete_details.reason`) is a structural error.

`EncodeResponseWithTerminal` consults the companion only there:
`completed` → `status: "completed"`; `requires_action` →
`status: "completed"` with the retained calls. The response MUST contain at
least one retained call block (ordinary function, custom, or apply_patch);
a response with no call block at all is a structural error. `incomplete` →
`status: "incomplete"` with `incomplete_details.reason` equal to `Native`
(only the two recognized reasons); `failed` → `status: "failed"`;
`refusal` → `status: "failed"` with `error {code: "refusal"}`;
`cancelled` and `budget_exceeded` have no Responses equivalent and are
refused with one `unsupported-semantic` loss at `response.status` and no
response. The default `EncodeResponse` has no companion input. A default
streaming encoder ignores companions on `MessageDelta`; an encoder opened
with `WithTerminalFacts` applies the same table to the final `MessageDelta`
and, on refusal, emits no terminal events and one `response.status` loss,
and its `MessageDone` emits nothing. That decoder also treats a refusal
content part as a refusal signal: the final `MessageDelta` projects
`stop_reason: "refusal"` and `Terminal` `refusal`, while the default stream
profile keeps skipping the part with one `unsupported-semantic` loss. A
non-refusal envelope error keeps precedence over refusal content, so a failed
response with an error object remains `failed`.

## 5. Envelope rendering defaults (IR → RE)

When the IR lacks RE envelope fields, the encoder synthesizes fixed
values and records no loss (from-ir rendering defaults,
[vectors/README.md](../vectors/README.md)): `object: "response"`,
`status: "completed"`, output-item ids (`msg_abc123` for message items,
`fc_abc123` for function_call items), output-item
`status: "completed"` and `role: "assistant"`, `annotations: []` on
every output_text part, and `usage.total_tokens` recomputed as input +
output. A derived total outside the signed 64-bit range is a structural
error, and the encoder MUST NOT emit the response.

## 6. Streaming Event Mapping

Deferred to [spec/20](20-streaming-semantics.md) (streaming semantics). This document
MUST NOT be cited for streaming behavior.

## 7. Normalization Rules

Each rule has a stable ID usable as a vector tag.

- **N-R-1 (instruction extraction, hierarchy, and ordering).** `instructions`
  converts to the first IR system block. Every message item with
  `role: "system"` or `role: "developer"` appends further system blocks after
  it, preserving their shared wire order and the order of text parts within
  each item. Text content is carried verbatim; non-text parts are
  unsupported-semantic losses. Both roles remain in the high-priority IR
  system field, never ordinary user/assistant messages, so their instructions
  retain precedence over user instructions regardless of their position in
  `input`. This rule does not infer an additional precedence relation between
  system and developer instructions.

  Since 2.5.0 each text block taken from a `role: "developer"` item is an IR
  system block with `role: "developer"`. `instructions` and `role: "system"`
  items stay system-tier blocks with `role` absent. Decoding a developer item
  records no role loss. On encode, when no system block has `role: "developer"`,
  every system block is still concatenated into `instructions`. When any block
  is developer, the leading run of system-tier blocks becomes `instructions`
  and each later block becomes its own `system` or `developer` input message,
  in order. Anthropic has no developer role: the text is still carried as
  system content, and each developer block records one `degraded` loss at
  `system[i].role`. Chat Completions keeps the single concatenated system
  message when no block is developer; otherwise each block is its own
  `system` or `developer` message.

  When instruction extraction leaves no conversation messages but at least
  one system block, the decoder MUST synthesize one user message containing
  a single empty `TextBlock`, satisfying the existing IR request shape. It
  MUST record an additional `degraded` loss at `input`, field `input`, naming
  the added empty user message. With neither system blocks nor conversation
  messages, decoding remains a structural error.
- **N-R-2 (input string shorthand).** A string `input` converts to one
  IR user message with one text block. On encode, the string shorthand is
  rendered exactly when the IR conversation is one user message whose
  content is exactly one text block, that text block carries no `Phase`
  (N-R-13a), AND there is no system content (`instructions` would force the
  array form); every other conversation, including one whose single user
  message has multiple text blocks or a phased text block, renders as an item
  array. A user or assistant message whose decoded content is empty
  MUST carry a single empty `TextBlock` (spec/01 §3.3).
- **N-R-3 (content normalization).** String item content becomes one IR
  `TextBlock`. A parts array becomes one block per part (`input_text` and
  `output_text` → `TextBlock`, `input_image` → `ImageBlock` via N-R-4,
  `input_file` → `DocumentBlock` via N-R-19; `input_audio` → `AudioBlock` via [19](19-audio-input.md), N-AUD-2);
  other part types are dropped as unsupported-semantic losses. On encode,
  user content renders as a plain string when it is exactly one text block
  and as a parts array otherwise (multiple text blocks, images, documents); assistant
  text renders as a message item with string content.
- **N-R-4 (image URL normalization).** An `input_image` part's
  `image_url` (a plain string, not an object) that is a syntactically
  valid absolute `https:` URL converts to `ImageBlock.URL`; a
  `data:<media>;base64,<payload>` URL whose media type starts with
  `image/` (case-insensitive) and is not bare `image/` converts to
  `ImageBlock.{MediaType, Data}`. Anything else is dropped as an
  unsupported-semantic loss. On encode the inverse forms are emitted; an
  IR image carrying both data and URL, a non-image or bare media type, or
  an unusable URL is dropped with an unsupported-semantic loss.
- **N-R-5 (function call items).** Each `function_call` item (request) or
  output item (response) becomes a `ToolUseBlock` with
  `ID: call_id`, keyed by `name`, appended after the text blocks; a maximal
  run of consecutive `function_call` items — including adjacent assistant
  message items — merges into ONE IR assistant message whose content is
  ordered text blocks first, then tool uses, regardless of how the wire
  interleaved the items.
  `arguments` is a wire STRING of opaque JSON text: the decoder MUST wrap
  it into the IR raw JSON string token without parsing or reformatting,
  and the encoder MUST unwrap only the JSON string envelope, preserving
  the argument bytes exactly (INV-1, spec/01). On encode, assistant text
  renders as one message item and each `ToolUseBlock` as one
  `function_call` item.
- **N-R-6 (function_call_output run merge).** Request output arrays carrying audio follow [19](19-audio-input.md), N-AUD-2; the rules below otherwise apply. A maximal run of
  consecutive `function_call_output` items converts to one IR user
  message whose content is the ordered list of `ToolResultBlock`s, one
  per item, keyed by `call_id`, each with content `[TextBlock(output)]`
  (INV-4). An `output` array element that is not an object is a structural
  error; an object element whose `type` is unknown or unsupported records one
  `unsupported-semantic` loss. On encode, each IR `ToolResultBlock` renders as one
  `function_call_output` item whose `output` is the concatenation of the
  result's text blocks; non-text result content is an
  unsupported-semantic loss, and a true `IsError` records an
  unmapped-field loss (function_call_output items have no error marker).
  A valid non-empty `TextBlock.Phase` in nested result content has no
  `function_call_output` carrier and records one `unmapped-field` loss at the
  block's `.phase` path; an invalid phase is a structural error.
- **N-R-7 (parameter mapping and the stop-sequences loss).**
  `temperature` and `top_p` map 1:1. `max_output_tokens` ⇄
  `Params.MaxTokens` is a NAME mapping only and is loss-free in both
  directions. Responses has NO stop-sequences parameter: IR
  `Params.StopSequences` cannot round-trip, and a non-empty value on
  encode records exactly one unmapped-field loss.
- **N-R-8 (unmapped request fields).** Since 2.5.0 `parallel_tool_calls` maps to
  `ToolChoice.DisableParallel` (N-R-21), and `text.verbosity` maps to `Params.Verbosity`. `metadata` is not in this set: it maps 1:1 to
  `Request.Metadata` (since 2.5.0).
  `text.format` and `reasoning.effort` map as described above; unsupported
  members retain their documented losses. Function-tool `strict` maps to
  `Tool.Strict` without loss, including in containers and `additional_tools`.
  Unknown `input[].type` values are dropped with unsupported-semantic
  losses per item.
- **N-R-9 (tool choice mapping).** `auto` and `none` map to the
  eponymous IR modes; `required` and IR mode `any` are equivalent and map
  to each other loss-free; a named `{type: "function", name}` maps to
  mode `tool` with the name. Any other form is an unsupported-semantic
  loss. The mapping is inverted on encode; IR mode `tool` with an empty
  name is an unsupported-semantic loss.
- **N-R-10 (normalized tool-result ordering).** On encode, a
  `function_call_output` item MUST immediately follow the assistant
  message carrying the corresponding function calls. When an IR user turn
  carries both `ToolResultBlock`s and ordinary content blocks, the
  encoder MUST emit the function_call_output items first, followed by one
  trailing user message item holding the ordinary content. This ordering
  is a normalization, not a round-trip guarantee: whenever the semantic
  source order of the IR turn is not preserved (ordinary content that
  preceded or was interleaved with tool results in the IR), the converter
  MUST record a `degraded` loss identifying the reordering.
- **N-R-11 (status mapping).** As specified in §4, covering the
  `status` / `incomplete_details.reason` / `error` triple in both
  directions.
- **N-R-12 (envelope defaults).** As specified in §5; no losses are
  recorded for synthesized envelope fields, the derived
  `total_tokens`, empty `annotations`, or absent `usage`.
- **N-R-13 (reasoning items and effort).** On non-streaming decode, both
  request `input[type=reasoning].summary[]` and response
  `output[type=reasoning].summary[]` accept standard `summary_text` parts and
  legacy `output_text` parts. Their text converts to `ThinkingBlock`s in
  encounter order; raw JSON and typed entry points MUST preserve the same
  supported summary text. An unknown or absent part `type` MUST skip that
  part and record exactly one `unsupported-semantic` loss at the summary
  part path with field `type`, rather than synthesize an empty thinking block
  or silently discard the text. That whole-part loss covers its children.
  Non-empty `annotations` on a recognized summary part are dropped with one
  `unmapped-field` loss at the part's `.annotations` path; empty annotations
  remain exempt. Other unrecognized properties on recognized summary parts
  follow the raw-field audit policy. An absent or empty request summary adds
  no thinking block; an absent or empty response summary records the existing
  item-level `unsupported-semantic` loss. A non-empty array of unsupported
  parts records only the per-part losses, not an additional empty-summary
  loss. A non-empty `encrypted_content` string becomes an
  `EncryptedContentBlock` after that item's summary `ThinkingBlock`s (since
  2.5.2). A JSON `null` is absent, the same as a missing member or an empty
  string, on a request item, a response item, and a streaming output-item
  snapshot; any other non-string on a reasoning item is a structural error. A
  non-string `encrypted_content` on a non-reasoning item is the item's own
  `unmapped-field` loss. The ciphertext is opaque: converters MUST NOT decode
  it or copy it into a loss detail. An empty summary plus a non-empty
  `encrypted_content` string is convertible content and does not also record
  the empty-summary loss. An `id` or `status` on a `message`,
  `function_call`, `function_call_output`, `reasoning`, `custom_tool_call`, or
  `custom_tool_call_output` item — in a request, a response, or a streamed
  output-item event — is protocol identity or lifecycle state the IR does not
  carry: it is recognized and dropped with no loss. `call_id`
  remains the tool-call identity. On encode, each
  contiguous group of `ThinkingBlock`s followed by an optional
  `EncryptedContentBlock` in an assistant message renders as a `reasoning`
  item carrying that `encrypted_content`. A standalone `EncryptedContentBlock`
  without preceding thinking blocks renders as a reasoning item with an empty
  summary. Faces without a wire landing omit the block
  and record one `unsupported-semantic` loss whose detail is
  `responses encrypted reasoning replay state; the target face cannot preserve this block`.
  A non-empty `ThinkingBlock.Signature` encoded to Responses records one
  `unmapped-field` loss. Request history uses detail
  `Responses request reasoning items carry no provider signature`. A response
  uses detail `Responses reasoning items carry no provider signature`. The
  signature bytes are not a substitute for `encrypted_content`. Request `reasoning.effort`
  maps 1:1 to `Params.ReasoningEffort` (`minimal`, `low`, `medium`, `high`,
  `xhigh`, `max`); other request `reasoning` properties (such as `summary`
  preference) are dropped with `unmapped-field` losses.
  Since 4.2.0 both request and response `input[type=reasoning]` /
  `output[type=reasoning]` also accept `content[]` `reasoning_text` parts
  (`ReasoningTextContent`). Their text converts to
  `ThinkingBlock{Kind: "reasoning_text"}` in encounter order, after the
  item's summary blocks and before a non-empty `encrypted_content` block;
  summary blocks leave `Kind` absent. An unknown or absent `content[]` part
  type skips that part and records exactly one `unsupported-semantic` loss
  at `output[i].content[j]` (or `input[i].content[j]`) with field `type`;
  its children are covered by that whole-part loss. Unknown properties on a
  recognized `reasoning_text` part follow the raw-field audit policy
  (`unmapped-field`). A non-empty array of unsupported parts records only
  the per-part losses, not an additional empty-reasoning loss; an empty
  `content[]` is absent. A reasoning item records the existing item-level
  `unsupported-semantic` loss only when it has no summary part, no content
  part, and no non-empty `encrypted_content`. On encode,
  `ThinkingBlock.Kind` `reasoning_text` renders as a `content[]` part of
  type `reasoning_text` (with only `type` and `text`), while absent or
  explicit `summary` renders as a summary part as before; an unknown Kind is
  a structural error on every face encoder. A non-Responses face whose
  reasoning channel has no summary/content distinction carries the text
  normally and records one `unmapped-field` loss at the block's `.kind` path
  when `Kind` is valid and non-empty.
- **N-R-13a (message item phase, since 4.2.0).** A request or response
  message item may carry `phase`, a nullable string with values `commentary`
  or `final_answer`. On decode, a recognized non-null value is carried as
  `TextBlock.Phase` / `RefusalBlock.Phase` on every content block derived
  from that message item; an absent or `null` phase means no phase and
  records no loss. An unknown string value is dropped and records one
  `unmapped-value` loss at `input[i].phase` / `output[i].phase`; any other
  JSON type is a structural error. On request decode, a known phase on a
  system/developer message item has no system-block carrier and records one
  `unmapped-field` loss at `input[i].phase`. An empty user message
  synthesizes its default empty text block before phase placement, so that
  block carries a recognized phase. A recognized phase on a request or
  output message item whose decoded content contains no text or refusal
  block has no IR carrier and records one `unmapped-field` loss at the
  message's `.phase` path (`input[i].phase` / `output[i].phase`). On encode,
  contiguous text/refusal blocks with the same phase render in one message
  item; a phase change starts a new message item. Response message items get
  deterministic ids (`msg_abc123`, `msg_abc456`, ...) when more than one
  message item is rendered. An IR block with an invalid non-empty phase is a
  structural error on every face encoder. A non-Responses face has no
  message-phase field and records one `unmapped-field` loss at the block's
  `.phase` path when the value is valid and non-empty. Streaming phase
  handling is specified in spec/20 §4 and N-S-11.
- **N-R-13b (cache-write usage details, since 4.2.0).**
  `usage.input_tokens_details.cache_write_tokens` and
  `usage.input_tokens_details.cache_write_tokens_details`
  (`ttl_30m_tokens`, `ttl_12h_tokens`) map 1:1 to
  `Usage.InputTokensDetails.CacheWriteTokens` and
  `CacheWriteTokensDetails` under both detail spellings. Each present count
  is a non-negative signed int64; an explicit zero is preserved as non-nil
  and distinct from absence. A present details object must be an object;
  either TTL member is independently optional; unknown members inside the
  modeled details object record `unmapped-field`. They are mapped, not
  standard-unmapped. On encode, the protocol spelling is emitted and
  `cached_tokens` remains required whenever cache-write detail fields are
  present; a negative count or a detail object with cache-write members but
  no `cached_tokens` is a structural error. Chat Completions maps
  `cache_write_tokens` 1:1 and omits `cache_write_tokens_details` with one
  `unmapped-field` loss; a face with no equivalent usage detail member omits
  each present cache-write member and records one `unmapped-field` loss at
  `usage.input_tokens_details.cache_write_tokens` or
  `usage.input_tokens_details.cache_write_tokens_details`. These rules
  apply to non-streaming responses and terminal stream usage alike.
- **N-R-14 (text format mapping).** `text.format` maps 1:1 to
  `Params.ResponseFormat` (since 2.1). `type: "text"` maps to text variant;
  `type: "json_object"` maps to json_object variant; `type: "json_schema"`
  maps to json_schema variant (`name`, `description`, `schema`, `strict`).
  On encode, IR `ResponseFormat` renders into request `text.format`. A JSON
  Schema without a non-empty name cannot be represented: omit the entire format
  and record one `unsupported-semantic` loss at `params.response_format`, with
  field `name`. Do not synthesize a name. The strict-schema encoder in
  [23](24-schema-dialect-compatibility.md) may write a caller-supplied fallback
  name instead of omitting the format, and refuses a schema the target dialect
  cannot carry.
- **N-R-16 (web_search_call history).** (Since 2.4.13). A non-streaming request `input[]` item or response `output[]` item with `type: "web_search_call"` maps to `WebSearchCallBlock`. `id` and `status` MUST be non-empty strings. `action` MUST be a JSON object whose `type` is `search`, `open_page`, or `find_in_page`. Missing or empty `id` or `status`, a missing or non-object `action`, an absent, empty, or unknown `action.type`, and an applicable action field of the wrong JSON type are structural errors. For `search`, `query`, `queries`, and `sources` are optional; each source requires `type: "url"` and a string `url`, and any other key on a source records one `unmapped-field` loss while remaining in the object. For `open_page`, `url` may be absent, a string, or null. For `find_in_page`, string `url` and `pattern` are required. Every other key on the item or inside `action` records one `unmapped-field` loss and does not drop the item; unknown action keys remain in `action`, and unknown item-level keys are retained in the optional `extra` object. Responses encoding restores `extra` keys to the item; `extra` MUST NOT contain `type`, `id`, `status`, or `action`. On a request, the item joins the assistant run used for `reasoning` and `function_call` (N-R-5): thinking, then text, then tool calls and web-search calls in encounter order. It does not set the response `tool_use` stop reason. On encode, Responses renders the block back as `web_search_call` with the same `id`, `status`, and `action`. Chat Completions and Anthropic omit each block and record one `unsupported-semantic` loss at that block, field `type`; they MUST NOT synthesize a function call or `server_tool_use`. Since 2.5.2 the Responses streaming profile decodes a `web_search_call` item when `response.output_item.done` carries it, emitting `ContentBlockStart` and `ContentBlockStop` for the same `WebSearchCallBlock` as non-streaming and no deltas. The item's progress events (`response.web_search_call.in_progress`, `.searching`, `.completed`) are not decoded: each records one `unsupported-semantic` loss and leaves valid state unchanged. Encoding that block back to Responses emits the item. Chat Completions and Anthropic streaming still omit the block and record one `unsupported-semantic` loss.
- **N-R-15 (tool containers, namespacing, and native declarations).** (Since 2.4.9).
  Responses supports hierarchical tool containers (`namespace`, `toolbox`), dynamic tool injection items (`additional_tools`), deferred tool loading (`defer_loading`), and OpenAI native tool declarations (`web_search`, `file_search`, `code_interpreter`, `computer`, `mcp`, `tool_search`, etc.).

  1. Container decoding:
     - When `tools[]` contains an item with `type: "namespace"` or `type: "toolbox"`:
       - `name` MUST be a non-empty string. An absent, non-string, or empty `name`, or a name starting/ending with `.` or containing consecutive `..`, is a structural error.
       - `tools` MUST be a non-empty array of tool declarations. Missing, non-array, or empty `tools` is a structural error.
       - Child declarations are recursively flattened into `req.Tools`.
       - For each child declaration, if its name $C$ does not already begin with `<name>.`, its flattened name becomes `<name>.<C>`.
       - Flattening MUST NOT produce duplicate tool names across callable tools in the request. Duplicate tool names are structural errors.
       - Each flattened child tool records a `NativeAnnotation{Source: "openai", Kind: "container", Value: "{\"path\":[...]}"}` capturing the full ordered container path from outermost to innermost container. Each entry in `path` is an object `{"type": "<container_type>", "name": "<container_name>", "description": "<description>"}` with `description` present iff non-empty.
       - A child tool with `defer_loading: true` retains `NativeAnnotation{Source: "openai", Kind: "defer_loading", Value: "true"}` (per spec/15). Non-boolean `defer_loading` values are structural errors.
     - When `input[]` contains an item with `type: "additional_tools"` (since 3.0.0):
       - `tools` MUST be an array. Missing or non-array `tools` is a structural error.
       - `role` MUST be `"developer"`. Missing or other role is a structural error.
       - Empty `tools: []` decodes to a `ToolChangeGroup` with empty `parts` at the item's boundary; zero losses are recorded, and `id` and unknown fields (`extra`) are preserved.
       - The item is transparent to assistant and tool-result run grouping. Non-empty items do not split assistant runs; the group's `content_index` points between adjacent tool calls.
       - Child declarations are recursively flattened into `ToolChange` additions (`op: "add"`), preserving container annotations, and placed in `req.ToolChangeGroups` at `message_index` and `content_index`. They are NOT hoisted to `req.Tools`.
       - On encode (IR → RE): `req.ToolChangeGroups` render at their message/content boundaries as `additional_tools` input items with `role: "developer"` and original `id`. Removals, references, and textual parts in the group record `unsupported-semantic` losses and are omitted.
       - For a mapped addition, each annotation on the change or its tool definition with a non-empty unknown `source` is omitted with one `unsupported-semantic` loss at its `native[k]` path, with field `source` and without including its opaque value.
       - For a mapped addition, an Anthropic `cache_control` annotation on the change or its tool definition is omitted with one `unmapped-field` loss at `tool_change_groups[i].parts[j].change.native[k]` or `tool_change_groups[i].parts[j].change.tool.native[k]` respectively (field `cache_control`, standard cache-control detail). Each non-empty `extra`, `tool_extra`, or `definition_extra` on the change records one `unmapped-field` loss at that property, with the fixed detail `source-native tool change extension cannot be represented on the target face`. Values and extension keys MUST NOT appear in losses. When the whole part is omitted, these fields are covered by the part's single `unsupported-semantic` loss.

  2. Calling and choice mapping:
     - An `input` or `output` item with `type: "function_call"` or `type: "custom_tool_call"`, as well as streaming function call items, may carry an optional `namespace` string.
     - On decode, if `namespace` is present and non-empty, and `name` does not start with `<namespace>.`, the IR tool use block name is normalized to `<namespace>.<name>`.
     - In `tool_choice`, a named choice `{type: "function"|"custom", name, namespace?}` or dotted `name` maps to `ToolChoice{Mode: "tool", Name: "<namespace>.<name>", ToolType: ...}`.

  3. OpenAI Native Tools:
     - Any declaration in `tools[]` whose `type` is not `function`, `custom`, `apply_patch`, `namespace`, or `toolbox`:
       - If it contains `name`, or `server_label`, or its `type` is a recognized OpenAI native tool (`web_search` and versioned/preview variants, `file_search`, `code_interpreter`, `computer` and preview variants, `mcp`, `tool_search`, `image_generation`, `local_shell`, `shell`, `programmatic_tool_calling`), it decodes to `Tool{Type: "native", Name: <identity>, Source: "openai", Definition: <raw JSON object text>}` per spec/16.
       - The in-memory identity `<identity>` is `name` if present and non-empty; else `server_label` if present and non-empty; else wire `type`.
       - Multiple native tool declarations sharing the same `type` but distinct identities (e.g. multiple MCP declarations with distinct `server_label`s) MUST NOT be rejected as duplicate tool names.
       - Unrecognized tool types lacking `name` or `server_label` (e.g. `{"type": "unsupported_tool"}`) record an `unsupported-semantic` loss: `Responses tool type <type> has no IR equivalent`.

  4. Encoding (IR → RE):
     - All tools in `req.Tools` render in the request top-level `tools[]`. Every ordinary or custom tool renders exactly once; an encoder MUST NOT drop one.
     - Native tools (`Type == "native"`) are restored verbatim from their `definition` text onto top-level `tools[]`. Native tools MUST NOT be swallowed into reconstructed containers even if their names share a prefix with a container.
     - Ordinary and custom tools:
       - Consecutive tools sharing a container `NativeAnnotation` path or dotted prefix `<prefix>.<subname>` are grouped into container objects reconstructing their path hierarchy and descriptions. If no container annotation is present, dotted names default to `type: "namespace"`.
       - Grouping compares whole path entries, not names alone: two containers that share a `name` but differ in `type` or `description` are distinct containers and each renders with its own declaration. A tool whose container path ends at the current level is a direct child of that container and renders as a child declaration under it (its name stripped to the segment the container chain removes; a name that does not start with the chain prefix keeps its last dotted segment); a tool whose path continues below the current level groups with the tools sharing the same next entry and recurses into a nested container built from its full path.
       - Grouped children render in encounter order: direct children and nested containers interleave in the order the tools appear in `req.Tools`, whichever order a mixed level arrives in.
       - Standalone tools without container prefix render as flat tool declarations.
       - Tools with `defer_loading: true` annotation render `"defer_loading": true`.
     - For `function_call` and `custom_tool_call` items, if the tool name contains a dot (`<ns>.<subname>`), the encoder renders `namespace: "<ns>"` and `name: "<subname>"`.
     - `tool_choice` with a dotted name splits into `namespace` and `name` on encode when appropriate.

  5. Cross-face degradation:
     - When an IR request containing container tools is encoded to a face that does not support tool containers (such as Chat Completions or Anthropic Messages), the flattened tools remain available and callable under their flattened names; the dropped container hierarchy records a `degraded` loss per container (Path: `tools[i]`, Field: `type`, Reason: `degraded`, Detail: `tool container grouping was flattened into dotted tool names`).
     - Tool `defer_loading: true` is natively supported by both Responses and Anthropic Messages, round-tripping losslessly between them; encoding to Chat Completions records a `degraded` loss per spec/15.
     - Native tools with `source: "openai"` sent to other faces record an `unsupported-semantic` loss and are omitted per spec/16.

- **N-R-18 (text annotations, since 2.5.0).** Responses `output_text` content parts
  carry an optional `annotations` array mapping to `TextBlock.Citations`.
  - **Decode.** Each annotation element must be a JSON object containing a non-empty string `type`
    property (e.g. `"url_citation"`, `"file_citation"`). Each valid annotation object is retained
    verbatim as compact JSON (with sorted keys, preserving exact number tokens without float coercion)
    in `TextCitation{Source: "openai", Value: "<compact JSON>"}` in `TextBlock.Citations`.
    Decoding valid annotations produces zero losses. Non-object items, non-array `annotations`,
    or items without a non-empty string `type` are structural errors. Empty `annotations: []` remains exempt (no loss, no IR citations).
  - **Response Encode.** In response encoding, each IR `TextBlock` renders its own `output_text` content
    part within the assistant message item, restoring `TextBlock.Citations` entries with `source: "openai"`
    into wire `annotations` objects with zero losses, preserving citation ranges and text chunking.
    Entries with `source: "anthropic"` record an `unsupported-semantic` loss per text block
    (`anthropic text citations; the target face cannot preserve source locations and replay metadata`,
    N-AN-18) and render `annotations: []`. Malformed citation values or unknown citation sources in typed IR are structural errors.
  - **Request Encode.** Responses request message items carry no `annotations` array on content parts.
    Text blocks carrying citations on request encode record an `unsupported-semantic` loss
    (`openai text annotations; the target face cannot preserve source locations and replay metadata` for `source: "openai"`).
  - **Reasoning Summary.** Reasoning summary parts are not text blocks; non-empty `annotations`
    on reasoning summaries continue to record an `unmapped-field` loss per N-R-13.

- **N-R-19 (input_file content parts, since 2.5.0).** Responses `input_file` content parts
  in user message items map to `DocumentBlock` (request-side only).
  - **Decode.** Each `input_file` content part must be a JSON object specifying exactly one of:
    - `file_id`: a non-empty string. Maps to `DocumentBlock{FileID: file_id}`.
    - `file_url`: a non-empty string. Maps to `DocumentBlock{URL: file_url}`.
    - `file_data`: a non-empty string. May be raw base64 (maps to `DocumentBlock{Data: file_data, MediaType: "application/pdf"}`)
      or a `data:<media>;base64,<payload>` URL (maps to `DocumentBlock{Data: payload, MediaType: media}`).
    Specifying none or more than one of `file_id`, `file_url`, or `file_data`, or non-string/empty values, is a structural error.
    Optional wire fields: `filename` (string) and `detail` (string) are dropped with `unmapped-field` losses whenever present (including empty string).
    Unknown fields on `input_file` record `unmapped-field` losses in source order.
    In response decoding, `input_file` content parts have no IR equivalent and record an `unsupported-semantic` loss.
  - **Encode.** In a user message, `DocumentBlock` renders as an `input_file` content part
    (forcing array representation of `content`):
    - Conflicting sources (more than one of `FileID`, `Data`, `URL` non-empty) or missing sources record an `unsupported-semantic` loss.
    - A plain-text, content-string, or content-block source (`Text`, `ContentText`, or `Content`; N-AN-16) is not an `input_file` source. Alone, it records `unsupported-semantic` with detail `IR DocumentBlock carries no supported file source`. Combined with `FileID`, `Data`, or `URL`, it records `IR DocumentBlock carries conflicting file sources`. Neither case renders an `input_file` part.
    - `FileID` present: renders `{"type": "input_file", "file_id": *FileID}` with zero loss.
    - `URL` present: renders `{"type": "input_file", "file_url": *URL}` with zero loss.
    - `Data` present: renders `{"type": "input_file", "file_data": *Data}` with zero loss.
    `DocumentBlock` in an assistant message cannot be rendered and records an `unsupported-semantic` loss (detail: `"this IR block cannot be rendered in a Responses assistant input item"`).

- **N-R-20 (refusal content parts and failed status, since 2.5.0).** Responses represents
  assistant refusals via content part `{"type": "refusal", "refusal": "..."}` or top-level
  `status: "failed"` with `error: {code: "refusal"}`.
  - **Decode.** When an assistant message output item contains a content part of `type: "refusal"`,
    its non-empty `refusal` string maps to `RefusalBlock{Refusal: refusal}` in `Response.Content`.
    If the response top-level status is `failed` with `error.code == "refusal"` and no refusal
    part exists in message content, non-empty `error.message` maps to `RefusalBlock{Refusal: error.message}`.
    When a refusal block is present or `error.code == "refusal"`, `Response.StopReason` is `refusal`.
    In request history, an input assistant message with a refusal part similarly decodes to `RefusalBlock`.
  - **Encode.** In response encoding, `RefusalBlock` in `Response.Content` renders as an output
    content part `{"type": "refusal", "refusal": b.Refusal}` within the assistant message item.
    If `RefusalBlock.Category` is non-empty, an `unsupported-semantic` loss is recorded at
    `content[i].category` (detail: `"Anthropic refusal category has no Responses equivalent"`).
    When `Response.StopReason == "refusal"`, top-level status renders as `"failed"` with
    `error: {"code": "refusal", "message": refusal_text}` (or `""` if no text is available).
    In request history, `RefusalBlock` in an assistant message renders as a refusal content part.
    `RefusalBlock` in a user or system message records an `unsupported-semantic` loss.

- **N-R-21 (parallel tool calling, since 2.5.0).** Responses `parallel_tool_calls`
  maps to IR `ToolChoice.DisableParallel` with inverted boolean polarity:
  - **Decode.** When `parallel_tool_calls` is present, it must be a boolean (non-booleans are structural errors).
    It maps to `ToolChoice.DisableParallel = !parallel_tool_calls` (`true` -> `false`, `false` -> `true`).
    If `tool_choice` is absent on wire, `ToolChoice` is synthesized with `Mode: "auto"` and `DisableParallel`.
    If `parallel_tool_calls` is absent, `ToolChoice.DisableParallel` is unset.
    0 decode loss.
  - **Encode.** When `Request.ToolChoice` carries `DisableParallel`, `parallel_tool_calls = !*req.ToolChoice.DisableParallel`.
    When `DisableParallel` is absent, `parallel_tool_calls` is omitted.
    0 encode loss.

- **N-R-23 (Responses context_management, since 3.3.0).** `context_management` is a request array of compaction triggers. Each entry MUST be an object with a non-empty string `type`. Only `"compaction"` is recognized; an optional `compact_threshold` MUST be an integer and at least 1000, otherwise it is a structural error. An entry with any other `type`, or with a non-integer `compact_threshold`, records one `unmapped-value` loss at `context_management[i]` and is not preserved; an entry with a recognized type keeps its canonical object (including only `type` and, when present, `compact_threshold`). When at least one entry is preserved, decode appends one `Request.Native` annotation with `source: "openai"`, `kind: "context_management"`, and the preserved entries serialized as a canonical JSON array. That annotation carries an `unmapped-field` omission with detail `Responses context_management has no equivalent on the target face`. Encode restores the array verbatim from the annotation. Chat Completions and Anthropic omit the annotation and record its omission loss; they MUST NOT synthesize Anthropic `context_management.edits`.

- **N-R-24 (log-probability sampling, since 3.3.0).** A request `top_logprobs` MUST be a non-negative integer and maps 1:1 to `Params.TopLogprobs`. Responses has no `logprobs` boolean: `Params.Logprobs == true` without `TopLogprobs` records one `unmapped-field` loss at `params.logprobs` (top_logprobs is the sampling switch); `Params.Logprobs == false` suppresses the emitted `top_logprobs` and records the same loss; `Params.Logprobs == true` with `TopLogprobs` set emits `top_logprobs` alone with no loss. On decode a non-integer or negative `top_logprobs` is a structural error. An output_text part carrying `logprobs` stores canonical compact JSON text (object keys in lexicographic order, no insignificant whitespace, numbers at their literal value) on the text block; the payload is never interpreted.

- **N-R-22 (Responses compaction item, since 3.3.0).** An `input[]` or `output[]` item with `type: "compaction"` is a same-face checkpoint. It is not an Anthropic `CompactionBlock` and MUST NOT reuse that block's `messages[0].content[0]` position rule. `encrypted_content` MUST be a non-empty string. It is opaque ciphertext and MUST NOT be parsed or copied into a loss detail. `id` and `created_by`, when present, MUST be strings and are omitted when empty. A missing or empty `encrypted_content`, or a non-string `id` or `created_by`, is a structural error.
  - **Request.** The item is not a message. Decode appends one `Request.CompactionItems` entry whose `after_message` is the index of the conversation message already decoded, or `-1` when the item precedes every message. Encode emits it at that boundary, after leading system items and before the next message, in entry order. `after_message` outside `-1..len(messages)-1` is a structural error. Every face other than Responses (Chat Completions, Anthropic Messages, Gemini, Interactions, and Jev) omits each entry and records one `unsupported-semantic` loss at `compaction_items[i]`, field `type`, detail `Responses compaction item cannot be represented on the target face`.
  - **Response.** Each item becomes a `CompactionItemBlock`. Canonical content order is those blocks in encounter order, then thinking, then text, then tool calls. Encode emits the compaction output items before other output items, in encounter order, and does not synthesize `id` or `status`. The block does not select `tool_use`. Other faces omit each block and record one `unsupported-semantic` loss at `content[i]`, field `type`, with the same detail.
  - **Stream.** `response.output_item.added` for `compaction` opens the item and emits no IR event. `response.output_item.done` emits `ContentBlockStart` and `ContentBlockStop` for that block and no deltas. A delta on the block is a structural error. Encode emits `output_item.added` then `output_item.done` carrying the same item. An empty block `id` renders as `cmp_abc123` (envelope default, no loss). Non-streaming encode does not synthesize an id. Other faces omit the block, record the same loss, and still consume its stop.

- **N-R-25 (web citation companion, explicit entries).** The default response
  encode entry is unchanged and reads no citation companion. The explicit
  Responses response encode entry (`EncodeResponseWithCitations` in Go,
  `encodeResponseWithCitations` in TypeScript, `encode_response_with_citations`
  in Python, Rust, and C++) accepts a `WebCitation` companion
  ([01 §4.3](01-intermediate-representation.md#43-web-citation-companion-explicit-entries-only)),
  validates it against the IR response, and renders each citation as a
  `url_citation` annotation on the `output_text` part of its bound `TextBlock`.
  The annotation is a JSON object with `type: "url_citation"`, `url`, `title`
  (the normalized title; the empty string when the native source provided no
  title), `start_index`, and `end_index`. Companion offsets are Unicode scalar
  value offsets in the bound block's `Text`; the encoder converts them to
  UTF-16 code-unit offsets in that output_text part's text: `start_index` is
  the code-unit index of the first cited scalar value (inclusive), and
  `end_index` is the code-unit index immediately after the last cited scalar
  value (exclusive). The conversion never splits a surrogate pair. Companion
  citations for a part follow any annotations already produced from
  `TextBlock.Citations`, in companion order. Valid companion citations produce
  no loss. A malformed companion (missing or non-`TextBlock` block index, empty
  `url`, or inverted/out-of-range offsets) is a structural error.
  - **Streaming.** An explicit Responses streaming encoder option (Go
    `WithCitations`, TypeScript `citations`, Python `citations=True`, C++
    `Options::citations`; Rust `StreamEncoder::apply_with_companions` /
    `apply_with_citations`) reads the `WebCitation` companion supplied with
    the final `MessageDelta` (Rust passes it alongside the event). Every `output_text` part is closed before that event, so
    the encoder cannot attach annotations; it records one
    `unsupported-semantic` loss per citation at
    `events[e].delta.citations[k]`, field `citations`, detail
    `Responses streaming cannot attach citations after the text block closed`,
    does not reopen the block, and continues emitting the normal terminal
    events. Default streaming encoders ignore the companion.

## 8. Loss Catalog

| `tool_change_groups[i].parts[j]` (text part) | unsupported-semantic | IR → request | positional system text has no equivalent on the target face |
| `tool_change_groups[i].parts[j]` (removal or ref) | unsupported-semantic | IR → request | positional tool availability change cannot be represented on the target face |
| `messages[i].content[j]` (compaction) | unsupported-semantic | IR → request | Anthropic compaction block cannot be represented on the target face |
| `compaction_items[i]` | unsupported-semantic | IR → request (every face except Responses) | Responses compaction item cannot be represented on the target face |
| `content[i]` (`compaction_item`) | unsupported-semantic | IR → every face except Responses | Responses compaction item cannot be represented on the target face |
| `events[e].delta.citations[k]` (streaming citation companion) | unsupported-semantic | IR stream → RE | Responses streaming cannot attach citations after the text block closed |
| `stop_details.resumption` (IR response) | unsupported-semantic | IR → response | Anthropic resumption token has no equivalent on the target face (N-AN-25) |

Buckets follow [spec/02 §9](02-loss-policy.md#9-loss-conventions--derived-and-envelope-fields): DERIVED and
ENVELOPE fields are exempt; everything else MUST record a loss.

| Field (path context) | Bucket / reason | Direction | Detail |
|---|---|---|---|
| `usage.total_tokens` | exempt (derived) | both | recomputed as input + output on encode |
| `usage` absent | exempt (envelope) | response → IR | IR usage carries zeros |
| `object`, `status` on encode, `output[].id`, `output[].status`, `output[].role`, regenerated response `id` | exempt (envelope) | both | rendering defaults / transport structure |
| empty `annotations` | exempt (envelope) | both | structural part of output_text |
| `text.verbosity` unknown string | unmapped-value | request → IR | unknown verbosity values are dropped |
| `text.format.type` unknown value | unmapped-value | request → IR | unknown text.format type dropped (N-R-14) |
| `reasoning.summary` | unmapped-field | request → IR | summary preference is dropped (N-R-13) |
| `output[i].encrypted_content` | — | response → IR | non-empty ciphertext becomes `EncryptedContentBlock` (N-R-13, since 2.5.2) |
| `ThinkingBlock.signature` encoded to Responses | unmapped-field | IR → request/response | provider signature has no Responses field (N-R-13) |
| `tools[i].type` ≠ `function` | unsupported-semantic | request → IR | tool variant has no IR equivalent |
| unknown `input[i].type` | unsupported-semantic | request → IR | item type has no IR equivalent |
| instruction-only `input` | degraded | request → IR | one empty user message is added to satisfy the IR request shape (N-R-1) |
| content part `type` outside {`input_text`,`output_text`,`input_image`,`input_file`} or the audio input positions allowed by [19](19-audio-input.md) | unsupported-semantic | request → IR | part has no IR equivalent |
| `input_file.filename` | unmapped-field | request → IR | Responses input_file filename has no IR equivalent (N-R-19) |
| `input_file.detail` | unmapped-field | request → IR | Responses input_file detail has no IR equivalent (N-R-19) |
| malformed https/data `image_url`, non-image data URL | unsupported-semantic | request → IR | only valid https and `data:image/*;base64` URLs are supported |
| `tool_choice` unsupported forms | unsupported-semantic | both | see N-R-9 |
| `params.stop_sequences` | unmapped-field | IR → request | Responses has no stop-sequences parameter; one loss when non-empty |
| `output[i]` `type` other than `message`, `function_call`, `reasoning` | unsupported-semantic | response → IR | one loss per item |
| output message content `type` ≠ `output_text` | unsupported-semantic | response → IR | part has no IR equivalent |
| `text.citations` (cross-face: anthropic → responses) | unsupported-semantic | IR → response | anthropic text citations; the target face cannot preserve source locations and replay metadata (N-R-18, N-AN-18) |
| non-empty `summary[i].annotations` on a recognized reasoning part | unmapped-field | request/response → IR | one loss at the annotations path; empty annotations remain exempt (N-R-13) |
| reasoning `summary[i].type` unknown or absent | unsupported-semantic | request/response → IR | one whole-part loss at the part path with field `type`; no empty ThinkingBlock or additional empty-summary loss (N-R-13) |
| reasoning `content[i].type` unknown or absent | unsupported-semantic | request/response → IR | one whole-part loss at the part path with field `type`; no empty ThinkingBlock or additional empty-reasoning loss (N-R-13) |
| message item `phase` unknown string | unmapped-value | request/response → IR | dropped; content still converts (N-R-13a) |
| message item `phase` on system/developer request content | unmapped-field | request → IR | no system-block carrier (N-R-13a) |
| message phase / reasoning kind / cache-write usage on a non-Responses target | unmapped-field | IR → other faces | one loss per present block field/member with no target representation (N-R-13, N-R-13a, N-R-13b) |
| `incomplete_details.reason` ≠ `max_output_tokens` | unmapped-value | response → IR | maps to IR `other` |
| `error` / `status: "failed"` | unsupported-semantic | response → IR | maps to IR `other`; loss names the error code |
| `stop_sequence` value | unmapped-value | IR → response | Responses status carries no stop-sequence identity |
| `is_error` on tool result | unmapped-field | IR → request | function_call_output items have no error marker |
| `messages[i].content[j].status` on a `failed` `CustomToolResultBlock` (spec/12 N-AN-24) | unmapped-field | IR → request | `Responses custom_tool_call_output items have no status field`; the result body still renders |
| request carrying `status: "running"` tool result (spec/12 N-AN-24) | structural error | IR → request | async tool results have no Responses representation; no document is produced |
| IR image both data+URL / bad media type / unusable URL | unsupported-semantic | IR → request | see N-R-4 |
| IR `ImageBlock`/`ToolResultBlock` in assistant input; non-text blocks in tool result | unsupported-semantic | IR → request | see N-R-5, N-R-6 |
| interleaved tool results and ordinary content in one IR user turn | degraded | IR → request | N-R-10: function_call_output items are hoisted ahead of the trailing user content; source order is not preserved |
| unrecognized non-exempt property on a recognized Responses object | unmapped-field | request/response → IR | one loss per present property; see spec/02 §4 |
| IR native request annotations with no Responses representation | unmapped-field / degraded / unsupported-semantic | IR → request | reported on encode per spec/15 §4 |
| IR stop reason outside the five known values; `status` outside the three known values; tool input not a JSON string | structural error | both | not a loss; conversion fails |
| IR `text` / `tool_use` block `signature` (message content, response content, or nested tool result content) | unmapped-field | IR → request/response | since 3.4.0 (spec/01 §3.4): one loss per block at the block path + `.signature`; Responses has no host field |

## 9. References

- [00 — Scope and Architecture](00-scope-and-architecture.md)
- [01 — Intermediate Representation](01-intermediate-representation.md)
- [02 — Loss Policy](02-loss-policy.md)
- [03 — Model Handling](03-model-handling.md)
- [vectors/README.md](../vectors/README.md) — loss buckets and
  from-ir rendering defaults
- OpenAI API reference,
  <https://platform.openai.com/docs/api-reference/responses>
  (retrieved 2026-08-28)
- OpenAI SDK pinned role/hierarchy references:
  [openai-node EasyInputMessage](https://github.com/openai/openai-node/blob/5f218bf5d8770de5445012b4f1c3b150db983379/src/resources/responses/responses.ts#L969-L987),
  [openai-python EasyInputMessageParam](https://github.com/openai/openai-python/blob/70d473892f7c427a02a3b566add9c86072842e25/src/openai/types/responses/easy_input_message_param.py#L13-L31).
