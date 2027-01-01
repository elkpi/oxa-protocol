# 22 — Mapping Gemini Interactions

Status: ready. Applies from implementation version 3.6.0. The wire baseline is the Interactions `steps` schema,
`POST /v1beta/interactions`, API revision `2026-05-20`. The rules below are
pinned by golden vectors and the five implementations. This document does
not change the IR contract `0.3.0`.

Interactions is a separate face from `generateContent`
([18](18-mapping-google-gemini.md)). The two faces do not convert directly.
Rule IDs use `N-IX-*`. Streaming rules in
[20](20-streaming-semantics.md) apply once the stream profile below is
accepted. Losses follow [02](02-loss-policy.md).

The field inventory comes from the Google migration and streaming guides
and from `googleapis/python-genai` v2.33.0 generated types, recorded in
`docs/research/google-interactions.md`. A rule marked
**pending** has no authoritative field evidence yet and MUST NOT be
implemented.

## 1. Scope

Included in the first profile:

- `system_instruction` as one string.
- `input` as a string, one content item, a content array, or a step array.
- Text, request-side base64 images, and request-side base64 PDFs.
- Request-side inline audio in user content when the input-audio option is enabled (spec/19 N-AUD-5).
- Function tool declarations, `function_call`, and `function_result`.
- Thought summaries and thought signatures.
- `generation_config` temperature, top_p, max output tokens, and stop
  sequences.
- Text `response_format` with `application/json` and a schema.
- Non-streaming responses whose `steps` are the current turn's output.

Excluded: legacy `outputs`, agent interactions, background execution,
server-side tool steps, generated image/audio/video, annotations, and any
field this document does not map. An excluded construct reports one loss
and is dropped. It is not silently preserved.

## 2. Wire facts

- The endpoint is `POST /v1beta/interactions`. `model` is required.
- A non-streaming response is one Interaction resource. `POST` returns the
  current turn's output steps, not the full conversation timeline. `GET`
  is outside this face: a caller that wants full history passes those
  steps back in a later `input`.
- `output_text` is an SDK helper, not a wire field. Decoders MUST ignore
  it when present and MUST NOT require it.
- `function_call.arguments` is a JSON object. Streaming argument fragments
  are raw JSON text (`arguments_delta.arguments`) and follow INV-1.
- `previous_interaction_id` names server state. oxa does not retrieve it.

## 3. Request decode — Interactions → IR

**N-IX-1.** `model` maps to `Request.Model` verbatim. An absent or empty
model is a structural error.

**N-IX-2.** `system_instruction` maps to one system `TextBlock`. An absent
field means no system blocks. A non-string value is a structural error;
`null` is not an absent field.

**N-IX-3.** `input` maps as follows:

- a string becomes one user message with one `TextBlock`;
- one content item or a content array becomes one user message, in order;
- a step array maps each step in order. A `model_output` step joins the open
  assistant message (one is open after any `model_output`, `thought`, or
  `function_call` step) and otherwise opens one; `thought` and `function_call`
  steps likewise open or join an assistant message. A `function_result` step
  joins the open user message and otherwise opens one. A `user_input` step joins
  the open user message only inside a tool turn — when the immediately preceding
  step is a `function_result` — and otherwise opens a new user message, so two
  plain user messages stay separate. A step that projects no IR content — a dropped
  unknown or server-tool step, or a recognized step whose content is entirely
  dropped (for example a `user_input` holding only unsupported media) — is
  transparent to this joining history. A `system_input` step projects a tool
  change group rather than message content and is likewise transparent
  (N-IX-23). A step array is
  recognized when its first item is an object whose `type` is a string that is
  not a content type, so an unknown step type at the head reports one loss and
  is dropped without discarding the later steps. The projected messages MUST be
  non-empty and begin with a user message (INV-2); Interactions has no
  web-search history exception, so an assistant-first projection is a structural
  error.

An absent or `null` `input` is a structural error. A content item uses
N-IX-4.

**N-IX-4.** Content items:

- `text` becomes `TextBlock`. `annotations`, whenever the member is
  present (including an explicit `null`), report one `unmapped-field`
  loss per item and do not enter the IR.
- `image` with non-empty base64 `data` and non-empty `mime_type` becomes
  `ImageBlock`; a missing, empty, or non-string `data` or `mime_type` is a
  structural error. A `uri` member counts as present including an explicit
  `null` (the same rule as `annotations` above) and is checked before the
  payload: an image with `uri` reports one `unsupported-semantic` loss and is
  dropped, even when `data` or `mime_type` is missing or malformed.
- `document` with non-empty base64 `data` and MIME `application/pdf` becomes
  `DocumentBlock`. Any other document form — including a present `null`
  `uri`, by the same rule, or an empty or non-string `data` or `mime_type` —
  reports one `unsupported-semantic` loss and is dropped.
- `audio` and `video` report one `unsupported-semantic` loss and are
  dropped. With the input-audio option enabled, a user-content `audio` item
  follows spec/19 N-AUD-5 instead; `video` and response-side media are
  unchanged.

**N-IX-5.** `user_input` becomes a user message. `model_output` text
becomes an assistant message. Thought and function steps use N-IX-6 and
N-IX-7, and `system_input` uses N-IX-23. Every server-tool step reports one
`unsupported-semantic` loss and is dropped. An unknown step type does the
same.

**N-IX-6.** A `thought` step becomes one `ThinkingBlock`. Text entries in
`summary` concatenate in order into `Thinking`. A non-text summary entry
reports one `unsupported-semantic` loss and is dropped. `signature` maps
to `ThinkingBlock.signature` verbatim; a non-string signature is a
structural error. A thought step with neither text nor a signature is a
structural error.

**N-IX-7.** A `function_call` step becomes `ToolUseBlock`. `name` and
`id` are required and non-empty. `arguments` MUST be a JSON object and
become the block's raw `input` text. When the decoder has the original
JSON bytes of `arguments`, it preserves them. When it has only a parsed
object, it emits canonical compact JSON and reports one `degraded` loss
at that step. A `function_result` pairs by `call_id` to the immediately
preceding assistant message under INV-3 and INV-4. A string `result`
becomes one text block. `is_error: true` sets `IsError`; a non-boolean
`is_error` is a structural error. A result that is
neither a string nor absent reports one `unsupported-semantic` loss
and the step is dropped. If that was the only result of a call, the
request no longer satisfies INV-3 and the conversion is a structural
error. An unmatched `function_result` is a structural error. Call ids
MUST be unique within one assistant message; a duplicate or empty id is
a structural error. A `function_result` MUST sit in the user message
immediately following the assistant message whose call it answers; a
result that appears after an intervening message is unmatched and is a
structural error.

**N-IX-8.** `tools`, when present, MUST be an array; `null` or any other
type is a structural error. A function tool (`type: "function"`) becomes
a function `Tool`. `name` is required and non-empty. `description` is
optional. `parameters` is required and MUST be a JSON object; it is
stored verbatim as `input_schema`. A tool with no
`name` or no object `parameters` is a structural error, because the IR
requires `input_schema` on function tools. An entry that is not an
object is a structural error; an object whose `type` is missing, `null`,
or not `"function"` reports one `unsupported-semantic` loss and is
dropped.

**N-IX-9.** `generation_config` maps `temperature`, `top_p`,
`max_output_tokens`, and `stop_sequences` to the same-named IR params
(`max_output_tokens` → `MaxTokens`). A present field of the wrong JSON
type — including `null` — is a structural error: `temperature` and
`top_p` MUST be numbers, `max_output_tokens` MUST be an integer, and
`stop_sequences` MUST be an array of strings. Any other generation field
reports one `unmapped-field` loss at its own path. `tool_choice` values
`auto`, `any`, and `none` map to those IR modes. The string `validated`
reports one `degraded` loss and becomes `auto`. A `tool_choice` object is
accepted only when it carries `allowed_tools`: it reports one `degraded`
loss and becomes `auto`, and every other object member reports one
`unmapped-field` loss. Any other object, string, or JSON type is a
structural error. Numeric bounds (for example a
negative `temperature` or `max_output_tokens`) are not validated here;
values pass through as written.

**N-IX-10.** `response_format`, when present, MUST be an object or an
array; `null` or any other type is a structural error. `{type: "text",
mime_type: "application/json"}` with `schema` maps to
`Params.ResponseFormat` `json_schema`, schema text verbatim; a `schema`
that is present but not an object is a structural error. The same
object without `schema` maps to `json_object`. `{type: "text",
mime_type: "text/plain"}` maps to `text`. An array, or any image, audio,
or video format, reports one `unsupported-semantic` loss and is dropped.
Deprecated `response_mime_type` and `response_modalities` report one
`unmapped-field` loss each.

**N-IX-11.** `previous_interaction_id`, when non-empty, is stored as one
request `NativeAnnotation` with `source: "google"`, `kind:
"previous_interaction_id"`, and the id as a JSON string in `value`. It reports one
`unsupported-semantic` loss because the referenced history is not in the
payload. An empty value is a structural error. `store` reports one
`unmapped-field` loss and does not enter the IR.

**N-IX-23.** A `system_input` step (spec 4.6.0) carries mid-conversation
system text and function-tool updates. It is a request step; a `system_input`
step in a response is not mapped (N-IX-5, N-IX-12).

- **Decode.** `type` is required. `content`, when present, MUST be an array;
  each item is decoded by the N-IX-4 request content rules. A `text` item
  becomes a group text part; every other item (image, document, audio,
  video, or an item N-IX-4 drops) records one `unsupported-semantic` loss at
  its item path, field `type` (detail `Interactions system_input content has
  no supported IR representation` for media that N-IX-4 would otherwise
  map), and is not stored. A `system_input` is not user content, so a
  `content` `audio` item always takes the N-IX-4 drop detail
  (`Interactions media has no supported IR representation`), regardless of
  the input-audio option (spec/19 N-AUD-5 applies only to user content).
  `added_tools`, when present, MUST be an array;
  each entry follows the N-IX-8 tool rules: a `function` tool becomes a
  `ToolChange{op: "add"}`; any other type records one `unsupported-semantic`
  loss at the entry, field `type`, and is dropped as one unsupported unit
  that does not also report its own members (N-IX-8, N-IX-12).
  `removed_tools`, when
  present, MUST be an array; every entry MUST be an object with
  `type: "function"` and a non-empty string `name` (otherwise a structural
  error) and becomes a `ToolChange{op: "remove"}` with a `tool_reference`
  to that name. Unknown members of the step and of its content items report
  one `unmapped-field` loss at their exact path, as do unknown members of a
  mapped tool entry (a function `added_tools` entry and every
  `removed_tools` entry). The
  parts of the group are ordered: content text parts in order, then
  `removed_tools` changes in order, then `added_tools` changes in order.
  The step decodes to one `Request.ToolChangeGroups` entry with
  `message_index` equal to the number of messages projected before the step
  and `content_index: -1`; the step is transparent to the N-IX-3 message
  joining history. An empty `system_input` step (no `content`,
  `added_tools`, or `removed_tools`) produces one empty group entry. A
  `system_input` step that is the first step of the input (as a single step
  object or at index 0 of a step array) is a structural error.
  `Request.Tools` is not modified by `added_tools` or `removed_tools`.

- **Encode.** The request encoder MUST reject a structurally invalid group
  (`message_index` out of range, `content_index < -1`, or a `content_index
  >= 0` position outside its message) with a structural error, exactly as
  the IR validator does (spec/01 §3.9). Each remaining entry at a valid
  position is written as a `system_input` step directly before the
  steps of the user message at `message_index`. A valid position is
  `content_index == -1` with `message_index > 0`, and either `message_index`
  inside `messages` where `messages[message_index].Role == "user"`, or
  `message_index` equal to the number of messages, in which case the step
  is appended after the last step (a
  group before the first message would produce a leading `system_input`,
  which the decoder rejects). A group before an assistant message is not
  shifted to another boundary: its parts report the losses below, even when
  it came from decoding a `system_input` at that boundary. Text parts become `content` text items in
  order; remove changes become `removed_tools` `{type: "function", name}`
  entries in order; add changes with a function tool become `added_tools`
  entries in order (`removed_tools` is processed before `added_tools` by
  the API; the fields are separate arrays). A function tool requires a
  non-empty name and an object `parameters` (structural error otherwise);
  its `strict` reports one `unmapped-field` loss at the tool's `.strict`
  path. A representable part's native annotations (`part.native[k]`,
  `change.native[k]`, `change.tool.native[k]`) each report one
  `unmapped-field` loss at that path with the annotation's `kind` as the
  field and the detail `Interactions has no native annotation representation`,
  including for annotations whose source is `google`;
  a non-empty `change.extra`, `change.tool_extra`,
  `change.definition_extra`, or `change.ref.extra` reports one
  `unmapped-field` loss at that property with the detail
  `source-native tool change extension cannot be represented on the target face`. A part
  reported as unrepresentable is one `unsupported-semantic` unit and does
  not also report these members (N-IX-12). A group `id` is written as the
  step's `id` string and group `extra`
  members are written at the step top level, with no loss. A group at an
  invalid position, an empty group, or a part that cannot be represented
  records the same part-level `unsupported-semantic` losses as
  [10](10-mapping-openai-chat-completions.md) N-CC-17: text part
  `positional system text has no equivalent on the target face` (field
  `type`), tool change `positional tool availability change cannot be
  represented on the target face` (field `op`), and empty group
  `empty positional tool group cannot be represented on the target face`
  (field `tools`); no step is emitted for them, and such a group does not
  record separate losses for its `id` or `extra` (the N-AN-22 convention).
  Non-function add tools and
  non-`tool_reference` removals are unrepresentable parts. `Request.Tools`
  is not mutated.

**N-IX-24.** Anthropic compaction blocks, Responses compaction items, and
native annotations on a function tool have no Interactions representation.
A `CompactionBlock` in `messages[i].content[j]` reports one
`unsupported-semantic` loss at the block path, field `type`, with the
detail `Anthropic compaction block cannot be represented on the target
face`, and the message's remaining blocks still encode. Each
`Request.CompactionItems` entry reports one `unsupported-semantic` loss at
`compaction_items[i]`, field `type`, with the detail `Responses compaction
item cannot be represented on the target face`. On a function tool, a
native annotation whose source is not `google` reports one `unmapped-field`
loss at `tools[i].native[k]` (field = the annotation's `kind`, detail
`Interactions has no native annotation representation`) and is dropped; the
tool still encodes (N-IX-15).

## 4. Response decode — Interactions → IR

**N-IX-12.** `id` maps to `Response.ID` and `model` to `Response.Model`.
Either missing or empty is a structural error. `steps` map by N-IX-5
through N-IX-7, producing the response content in encounter order. A
`user_input` step in a response is a structural error. A `system_input`
step in a response is not mapped: it reports one `unsupported-semantic`
loss and is dropped. Media content —
`image`, `document`, `audio`, and `video` items — is request-side only in
this face: a media item in a response `model_output` reports one
`unsupported-semantic` loss and is dropped, while surrounding text is
kept. Unknown members of
every recognized object — content items, steps, thought summaries,
function calls and results, tool declarations, `generation_config`,
`response_format`, and `usage` — report one `unmapped-field` loss at
their exact path ([02](02-loss-policy.md) §4); for raw JSON these losses
follow source encounter order, and an object already dropped as one
`unsupported-semantic` unit does not also report its own members.

**N-IX-13.** Status maps:

- `completed` with no retained function call → `end_turn`.
- `requires_action` with at least one retained function call →
  `tool_use`.
- `failed`, `cancelled`, and `budget_exceeded` → `other`, plus one
  `unmapped-value` loss naming the status.
- `incomplete` maps to `other` plus one `unmapped-value` loss. It MUST
  NOT be assumed to mean `max_tokens`.
- `in_progress` and `queued` are structural errors. oxa does not poll.

A `requires_action` response with no retained function call, or a
`completed` response whose only retained action is a function call, is a
structural error.

**Extended terminal entries.** `DecodeResponseJSONWithTerminal` returns the
same IR response and losses plus a `Terminal` whose category is the native
status for `completed`, `requires_action`, `failed`, `cancelled`,
`budget_exceeded`, and `incomplete`, with `Native` equal to that status.
`budget_exceeded` remains a recognized legacy decode token. An unknown status
keeps the existing `other` + `unmapped-value` behavior and returns no
companion; `in_progress` and `queued` remain structural errors.
`EncodeResponseJSONWithTerminal` writes the same status token for those
categories except `budget_exceeded`, which encodes as `incomplete` because
`BUDGET_EXCEEDED` is deprecated and budget exhaustion now returns
`INCOMPLETE`; `refusal` has no Interactions equivalent and is refused with
one `unsupported-semantic` loss at `response.status` and no document. For
`requires_action`, Interactions retains only `function_call` steps: a
response with no call block at all is a structural error, and a response
whose call blocks are all unrepresentable (custom or apply_patch) is refused
with one `response.status` loss and no document instead of a success
status. The default entries and their losses are unchanged.

The official `Interaction.Status` reference lists `FAILED`, `CANCELLED`,
`INCOMPLETE`, and the deprecated `BUDGET_EXCEEDED`; a streaming
`interaction.completed` carries the final interaction with that status.
Those four states therefore use `interaction.completed.interaction.status`.
`BUDGET_EXCEEDED` is not emitted; budget exhaustion is written as
`INCOMPLETE`.

**N-IX-14.** Usage maps `total_input_tokens` to `InputTokens` and
`total_output_tokens` to `OutputTokens`; either field of a non-integer
type is a structural error. `total_thought_tokens` reports one
`unmapped-field` loss and is not added to either total. Only an absent
usage field uses the zero envelope and reports no loss; a `usage` member
that is present but not an object, including `null`, is a structural
error. Every other usage field reports one `unmapped-field` loss.

## 5. Encode — IR → Interactions

**N-IX-15.** `Request.Model` is written to `model`. System text blocks
join with `\n\n` into `system_instruction`; a developer-tier block
reports one `degraded` loss and joins as ordinary text. Messages encode
as a step array: user text, images, and PDFs become `user_input`;
assistant text becomes `model_output`; thinking becomes `thought`; tool
use and result become `function_call` and `function_result`;
`Request.ToolChangeGroups` render as `system_input` steps at their message
boundaries (N-IX-23). A
`ToolResultBlock` whose content is one or more text blocks writes their
concatenation, in order, as the `function_result` string; content that is
empty or contains a non-text block is a structural error, because
Interactions carries only a string result. With the input-audio option
enabled (spec/19 N-AUD-5), an inline user-content `AudioBlock` writes an
`audio` content item and an unsupported `AudioBlock` is omitted with one
`unsupported-semantic` loss at its block path (but other text in an ordinary
tool result is kept; an empty result remains a structural error); without
the option `AudioBlock` keeps the pre-audio omission loss. A
`ThinkingBlock` with neither text nor a signature is a structural error
on encode. A `ToolUseBlock` requires a non-empty id and name and an
object-valued `input`, and a function `Tool` requires a non-empty name
and an object `input_schema`; a violation is a structural error. The strict-schema encoder in [23](24-schema-dialect-compatibility.md) rewrites or refuses that schema before this encoding; Interactions needs no response-format name. A
function `Tool` carrying `strict` reports one `unmapped-field` loss at
field `strict`, and a `Params.ResponseFormat` carrying a non-empty `name`
or `description` reports one `unmapped-field` loss each at
`params.response_format`, fields `name` and `description`, while a
non-nil `strict` reports one at field `strict`, because Interactions
response formats have no name, description, or strict field. An
`ImageBlock` carrying only a URL, and a `DocumentBlock` carrying a URL
or `file_id`, have no supported Interactions form — only base64 images
and base64 PDFs are mapped — so each reports one `unsupported-semantic`
loss and is omitted. A `TextBlock` or `ToolUseBlock` carrying a
non-empty `signature` reports one `unmapped-field` loss at the block,
field `signature`, because Interactions `model_output` and
`function_call` steps have no signature field. A `TextBlock` carrying
`citations` reports one `unsupported-semantic` loss at the block, field
`citations`, because Interactions text has no citation representation; a
`TextBlock` inside a `ToolResultBlock` carrying `citations` reports the same
loss at its nested content path (`messages[i].content[j].content[k]`). A non-function `Tool`
reports one `unsupported-semantic` loss and is omitted. A request whose
steps are all dropped has no encodable `input` and is a structural
error. An encoded request whose first step is not a `user_input` step is a
structural error: dropping an unsupported leading user message while a later
assistant message remains must not produce an assistant-first request that
this face's own decoder rejects (INV-2). A `Params.ResponseFormat`
`json_schema` whose `schema` is not a JSON object is a structural error. The
unmapped IR params `Verbosity`, `Logprobs`, and `TopLogprobs`
each report one `unmapped-field` loss. `tool_choice` modes `auto`, `any`, and
`none` are written to `generation_config.tool_choice`; any other mode
reports one `unmapped-field` loss and is omitted. A `ToolChoice` whose
`disable_parallel` is explicitly set reports one `unmapped-field` loss at
`tool_choice`, field `disable_parallel`, because Interactions has no parallel
tool control. Non-empty `Request.Metadata` records one `unmapped-field`
loss at `metadata`, field `metadata`, detail `Interactions has no metadata
field`. A system block or retained text, thinking, image, document, tool-use,
or tool-result block, including retained text inside a tool result, records
one `unmapped-field` loss for each omitted native annotation at its exact
`<host>.native[k]` path, field equal to the annotation's kind, detail
`Interactions has no native annotation representation`. The projected
Google `function_response` annotation is exempt under spec/15 §3.9; its
projection is already carried by the tool result. Do not report individual
annotations when their entire host block is omitted. Retained audio uses the
existing N-AUD-5 annotation rules.

**N-IX-16.** `previous_interaction_id` is written only from its native
annotation. Encoding it to any other face reports one
`unsupported-semantic` loss and omits it. Encoding any other native
annotation follows that annotation's owning face; this face does not
invent a destination for it; an annotation carrying no `omission` reports one
`unsupported-semantic` loss at `native[i]`, field `annotation.kind`. When the generic `ToolChoice.disable_parallel`
is present, the matching native annotation — `source: "anthropic"` and
`kind: "disable_parallel_tool_use"` — is not reported a second time; any other
annotation (even one whose omission names the same field) is still reported.

**N-IX-17.** Response encoding writes one Interaction with the IR id,
model, steps, and status `completed` (for `end_turn`) or
`requires_action` (for `tool_use`). `StopReason` `other` or `max_tokens`
is a structural error on encode. `max_tokens` MUST NOT be emitted as
`incomplete`. The Interactions usage envelope carries only the two
totals; `CacheReadInputTokens`, `CacheCreationInputTokens`,
`InputTokensDetails.CachedTokens`, and `OutputTokensDetails.ReasoningTokens`
each report one `unmapped-field` loss at their own paths. Encoding also
enforces the N-IX-13 invariant: a `tool_use` response with no retained
function call, or an `end_turn` response with a retained function call,
is a structural error. A `TextBlock` carrying a non-empty `signature`
reports one `unmapped-field` loss at the block, field `signature`, and a
`TextBlock` carrying `citations` reports one `unsupported-semantic` loss at
the block, field `citations`, and a `TextBlock` carrying a non-empty
`logprobs` reports one `unmapped-field` loss at the block, field `logprobs`,
because Interactions text has no token log-probability field.
Since 4.2.0 an IR block carrying a non-empty `phase` (TextBlock or
RefusalBlock) or reasoning `kind` (ThinkingBlock) reports one
`unmapped-field` loss at its `.phase` or `.kind` path while the block still
renders, and the IR cache-write usage detail members are included among
`usageLosses` with `unmapped-field` at their usage-detail paths (spec/11
N-R-13 / N-R-13a / N-R-13b). An IR response carrying `Resumption` omits it
and reports one `unsupported-semantic` loss at `stop_details.resumption`,
field `resumption` (detail `Anthropic resumption token has no equivalent on
the target face`, spec/12 N-AN-25).

## 6. Streaming

The stream profile follows the official Interactions streaming guide.
`[DONE]` is SSE framing and is not an event. A stream that ends without
`interaction.completed` is a structural error, as is an event after
completion or after flush ([20](20-streaming-semantics.md) §2.2).

**N-IX-18.** Each event is one parsed JSON object. `event_type` names it;
`type` is accepted only when the `event_type` key is absent. A present
`event_type` that is `null` or not a string is a structural error, and
`type` is likewise a structural error when it is `null` or not a string;
an event with neither key is a structural error. `interaction.created`
requires `interaction.id` and `interaction.model` and emits
`message_start`. A repeat with the same identity emits nothing. A
different identity is a structural error. `interaction.status_update`
emits nothing and records no loss.

**N-IX-19.** `step.start` opens one block; emitted IR block indexes are
contiguous from zero. Native step indexes MUST be non-negative JSON integers. They MAY skip values, including
when no step is dropped; a delta or stop whose native index does not
match the open step is a structural error. `step` MUST be an object
with a string `type`; `delta` MUST be an object with a string `type`.
`model_output` opens an
empty text block, `thought` opens an
empty thinking block, and `function_call` is buffered until `step.stop`. Its `tool_use` input is
the exact concatenation of `arguments_delta` fragments, and a call with
no fragments uses `{}` as that input and as its single fragment. A
function call without id or name is a structural error. A server-tool step, or any other step type, records
one `unsupported-semantic` loss and opens no block; its deltas are
ignored until `step.stop`, and it does not consume an index. A step
before `interaction.created`, a second start before stop, a delta with
no open step, or a stop with no open step is a structural error.

**N-IX-20.** `text` is a text delta and is legal only in `model_output`.
`thought_summary` reads `content.text` and is legal only in `thought`.
`thought_signature` is a signature delta on the open text, thinking, or
tool block; on a buffered tool block it is held until the block opens
and is emitted after the argument fragments. `arguments_delta.arguments`
is opaque JSON text and becomes `input_json_delta.partial_json` without
parsing; it is legal only in `function_call`. A `signature` member that is
missing, empty, or not a string is a structural error. A `text` or
`arguments` member that is missing or not a string is a structural error,
but an empty string is preserved — an empty `text` or an empty argument
fragment is legal, consistent with N-S-10. `thought_summary` requires a
`content.text` string. Any other
delta type records one `unsupported-semantic` loss. A
`thought_signature` closes its block: any later `text`, `thought_summary`,
or `arguments_delta` on that block, or a second `thought_signature`, is a
structural error.

**N-IX-21.** `interaction.completed` requires `status`. `completed` is
`end_turn` and `requires_action` is `tool_use`. Any other status is
`other` plus one `unmapped-value` loss. A completion that carries an
`interaction.id` or `interaction.model` whose value differs from the
identity established by `interaction.created` is a structural error: an
explicit empty string differs from a non-empty identity, while an absent
or `null` member is accepted. A `requires_action` completion with no
retained function call, or a `completed` completion with a retained
function call, is a structural error, mirroring N-IX-13. An open step is
stopped before
the message delta. A completion that fails status or usage validation
leaves the open step unclosed and commits no losses from that event. A
corrected completion can close the step and report its losses once. Usage on this event follows N-IX-14. Encoding is the
inverse for text, thinking, signature, and function-call fragments:
`end_turn` writes `completed` and `tool_use` writes `requires_action`.
Any other stop reason is a structural error and MUST NOT be written as
`incomplete`. A streaming decoder opened with `WithTerminalFacts` attaches
the terminal companion to the final `MessageDelta`; a default decoder does
not. A streaming encoder opened with `WithTerminalFacts` writes the
completion status from the companion; on refusal it emits no completion
event and one `response.status` loss, and the subsequent `MessageDone`
emits nothing. For a tool block, an encoder MUST synthesize one full
`arguments_delta` from the block input when no fragments were supplied;
when fragments are supplied, their exact concatenation MUST equal the
block input or encoding fails structurally. Native step indexes identify
the current native step and MUST match on its deltas and stop, including
for dropped steps. A block-level `signature` carried on `content_block_start`
is written as one `thought_signature` delta immediately before
`step.stop`, because `step.start` has no signature field. A block's initial
`text` or thinking content carried on `content_block_start` is written as the
first `text` or `thought_summary` delta after `step.start`, so a stream whose
block opens with content does not lose it. A text block that carries
`citations` on `content_block_start`, or the first `CitationDelta` on a block,
reports exactly one `unsupported-semantic` loss at that block, field
`citations`; later `CitationDelta`s on the same block are absorbed, because
Interactions has no text-citation stream delta. A delta whose type does not
match the open block — including any delta on a block that admits none, even
when that block is dropped — is a structural error (INV-5, [01 §5.2]). A
dropped custom tool block still validates its invariant: when at least one
opaque-text fragment is supplied, the fragments MUST concatenate to its input,
and a mismatch is a structural error even though the block is dropped; a
non-string (including `null`) custom fragment or block input is a structural
error ([01 §5.2], [13](13-custom-tools.md) §2). Usage
members the completion
envelope cannot carry (`cache_read_input_tokens`, `cache_creation_input_tokens`,
`cached_tokens`, `reasoning_tokens`) report one `unmapped-field` loss each on
the completion event, as in N-IX-17. A streamed `MessageDelta.Resumption`
reports the same one `unsupported-semantic` loss at
`stop_details.resumption`, field `resumption`, and writes no resumption
field (spec/12 N-AN-25). An encoder
rejects a `signature` delta whose value is empty. An encoder
requires a non-empty `message_start` id and model and a tool block with
a non-empty id and name and an object-valued input; a violation is a
structural error. An encoder rejects a `tool_use` completion with no
retained tool block, or an `end_turn` completion with a retained tool
block, mirroring N-IX-13. An encoder
MUST validate INV-5 and INV-6 itself before writing native events: it
rejects an event before `message_start`, a duplicate `message_start`, a
non-contiguous block index, a delta or stop whose index does not match
the open block, a delta type that does not match the open block, and a
`message_delta` while a block is open or a second `message_delta`
([20](20-streaming-semantics.md) §2.1 and §2.3).

**N-IX-22.** Auditing recognized stream events follows [02](02-loss-policy.md)
§4. Unknown members of an event envelope, a recognized `interaction`
payload, a supported `step` or `delta`, or a `thought_summary.content`
object report one `unmapped-field` loss at the corresponding event-relative
path, even for an explicit `null`. The completion's usage members follow
N-IX-14. An unsupported event or nested unit absorbs its own members, and
deltas for dropped steps remain ignored. When source positions are available,
losses from one event follow the JSON member encounter order. Earlier events'
losses stay in their original order. Completion status and usage losses
use `interaction.status` and `interaction.usage.<field>` as their paths.

**N-IX-6/20, explicit signature origins.** Bind native thought signatures
and N-IX-20 stream signatures to `interactions`. Only `thought` can host a
signature in a request, and checked requests require this origin. On
rejection apply spec/02 §4.3 and keep any summary. Drop a signature-only
step if rejection removed its only content. A thought originally empty in
IR remains a structural error. Text and function calls keep their existing
no-host losses.

## 7. Not lossless

URI media, non-string function results, `incomplete`, server-tool steps,
generated media, and `total_thought_tokens` have conservative behavior
above. They are not supported losslessly. A request carrying any
`status: "running"` tool result (spec/12 N-AN-24) is a structural error on
encode: async tool results have no Interactions representation and no
document is produced.

Message boundaries are also not
fully representable: the wire has no marker between adjacent same-role steps,
so two adjacent assistant messages, or an independent user message directly
after a tool-result message, share a wire form and decode into one message
(N-IX-3). No Interactions rule is pending on missing wire evidence.

`Request.ToolChangeGroups` are mapped only to and from Interactions
`system_input` steps (N-IX-23); other faces keep their own positional-tool
rules (Anthropic renders mid-conversation system messages, Chat Completions,
Responses, Gemini, and Jev report their documented losses).
