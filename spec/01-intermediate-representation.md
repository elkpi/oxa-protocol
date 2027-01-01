# 01 — Intermediate Representation

Status: normative. The current spec version is declared in [README.md](README.md).

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "MAY", and "OPTIONAL" in this
document are to be interpreted as described in RFC 2119 and RFC 8174 when,
and only when, they appear in all capitals, as shown here.

## 1. Role of the IR

The intermediate representation (IR) is the hub of the conversion
architecture (document [00](00-scope-and-architecture.md)). Every converter
either produces IR (face → IR) or consumes it (IR → face); no converter
between two faces exists. This document defines the IR types, their JSON
encoding, and the invariants every implementation MUST enforce and every
vector set MUST respect.

The JSON shape of every type in this document is defined normatively by
[`spec/schema/ir.schema.json`](schema/ir.schema.json). The document and the
schema MUST agree (INV-9).

规范 2.2 的 Custom Tools 扩展由 [13](13-custom-tools.md) 定义：新增
`custom_tool_use`、`custom_tool_result` Block 和 `custom_tool_input_delta`
Delta，扩展 Tool/ToolChoice 与 INV-1、INV-3、INV-4、INV-5。
下文既有类型保持有效；IR 文档 contract 保持 `0.2.0`（兼容读取 `0.1.0`）。

规范 2.3 的专用 Apply Patch 扩展见 [14](14-apply-patch.md)：新增
`apply_patch_tool_use` / `apply_patch_tool_result`、三变体 Operation，以及无名称的专用
Tool/ToolChoice。两类新块都可作为零 Delta 原子响应块；INV-3/4 包含其请求关联。

## 2. Conventions

- **Type and field names.** Types are named in the Go reference style
  (e.g. `ToolUseBlock`, `ToolUseID`); JSON property names are shown in the
  tables and are the cross-language norm. Non-Go implementations use
  idiomatic local names for the same shapes.
- **Optionality.** Pointer types (`*float64`) mean absence is meaningful:
  absent and zero are different states. Optional JSON properties are
  omitted, not set to `null`; `null` MUST NOT appear for any property
  defined in this document.
- **Sealed unions.** Types marked *sealed* have an exhaustive variant set.
  新增变体要求消费者更新穷尽匹配，但依项目版本政策，同一框架下的能力补充使用 minor；
  只有大的架构重构升级 major。版本与兼容范围见 [README](README.md#versioning-policy)。
- **Enums** are closed sets. Converters only ever emit in-set values.
  Inbound face values with no IR equivalent are mapped by the mapping
  documents (10–12), never by extending the set; the general escape hatch
  for stop reasons is `other` plus a loss (see [02](02-loss-policy.md)).
- **Raw JSON as string.** Two fields carry JSON *text* rather than JSON
  values: `tool_use.input` and `input_json_delta.partial_json`. They are
  opaque strings (INV-1). A `ThinkingBlock`'s `signature` is carried
  verbatim with the same discipline: never validated or rewritten. By contrast,
  `tool.input_schema` is carried as a JSON object, verbatim; implementations
  MUST NOT analyze or rewrite it. Since 3.3.0 the same opaque-string discipline
  applies to `text.logprobs` (a per-token array): it is canonical compact
  JSON text (object keys in lexicographic order, no insignificant
  whitespace), compared by exact string equality, never parsed for meaning
  or copied into a loss detail.
  (Rationale: tool arguments arrive from all three faces as text fragments
  or strings and must concatenate without parsing; signatures are provider-specific
  opaque tokens; tool schemas arrive from all three faces as objects.)

## 3. Request-side types

### 3.1 Request

A conversation to be sent to a model, face-neutral.

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| — | `specVersion` | enum `"0.1.0"` \| `"0.2.0"` \| `"0.3.0"` | yes | document-layer field (§6); not part of in-memory types |
| `Model` | `model` | string | yes | non-empty; opaque, passed through verbatim (document [03](03-model-handling.md)) |
| `System` | `system` | `[]SystemBlock` | no | absent means no system prompt |
| `Messages` | `messages` | `[]Message` | yes, ≥ 1 | INV-2 through INV-4 |
| `Tools` | `tools` | `[]Tool` | no | absent means no tools |
| `ToolChoice` | `tool_choice` | `ToolChoice` | no | absent defers to the target's default |
| `Params` | `params` | `Params` | no | absent means all fields unset |
| `Metadata` | `metadata` | `map[string]string` | no | string-to-string map. Since 2.5.0 the three faces map it: OpenAI round-trips every key; Anthropic round-trips only `user_id` |
| `ToolChangeGroups` | `tool_change_groups` | `[]ToolChangeGroup` | no | ordered mid-conversation tool availability changes (since 0.3.0) |
| `CompactionItems` | `compaction_items` | `[]CompactionItem` | no | Responses compaction checkpoints, placed relative to messages (since 3.3.0; spec/11 N-R-22). Not Anthropic `CompactionBlock`s |

#### CompactionItem

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `EncryptedContent` | `encrypted_content` | string | yes | non-empty opaque ciphertext; MUST NOT appear in a loss detail |
| `ID` | `id` | string | no | omitted when empty |
| `CreatedBy` | `created_by` | string | no | omitted when empty |
| `AfterMessage` | `after_message` | integer | yes | `-1` places the item before every message; otherwise the message index it follows. Out of range is a structural error |

### 3.2 SystemBlock

System prompt content. Sealed; exactly one variant in v1:

| Variant | JSON `type` |
|---------|-------------|
| `TextBlock` | `text` |

Since 2.5.0 a system block may carry optional `role`. Absent means a system-tier instruction (`instructions`, `role: "system"`, or Anthropic `system`). `"developer"` is the developer instruction tier. Any other value is a structural error. The field is omitted when absent.

### 3.3 Message

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Role` | `role` | enum `user` \| `assistant` | yes | |
| `Content` | `content` | `[]Block` | yes, ≥ 1 | an empty message is not representable; use a `TextBlock` with empty `text` instead |

### 3.4 Block

A content block. Sealed; discriminated on the JSON `type` property:

| Variant | JSON `type` | Purpose |
|---------|-------------|---------|
| `TextBlock` | `text` | a run of text |
| `ImageBlock` | `image` | an image input |
| `DocumentBlock` | `document` | a document input (2.4.8, request-side only; mapping in spec/12 N-AN-16) |
| `AudioBlock` | `audio` | request-side audio input; mapping in spec/19 |
| `ToolUseBlock` | `tool_use` | a tool invocation produced by the model |
| `ToolResultBlock` | `tool_result` | the outcome of a tool invocation, supplied by the caller |
| `ThinkingBlock` | `thinking` | the model's reasoning content, with optional opaque provider signature (since 2.0) |
| `RedactedThinkingBlock` | `redacted_thinking` | Anthropic encrypted thinking replay content block (since 2.4.11) |
| `EncryptedContentBlock` | `encrypted_content` | Responses reasoning replay ciphertext (since 2.5.2). Opaque; not interchangeable with `redacted_thinking` or `signature` |
| `ToolReferenceBlock` | `tool_reference` | reference to a declared tool discovered via tool search (since 2.5.3) |
| `CustomToolUseBlock` | `custom_tool_use` | 任意文本输入的自定义工具调用（2.2，见 spec/13） |
| `CustomToolResultBlock` | `custom_tool_result` | 自定义工具结果：字符串或受限 text/image/audio 列表（2.2；audio 仅请求侧）；4.5.0 起可携带 `status`（N-AN-24） |
| `ApplyPatchToolUseBlock` | `apply_patch_tool_use` | 专用补丁调用：id、调用状态与强类型 Operation（2.3，spec/14） |
| `ApplyPatchToolResultBlock` | `apply_patch_tool_result` | 专用补丁结果：tool_use_id、结果状态与可选 output（2.3） |
| `WebSearchCallBlock` | `web_search_call` | Responses 已完成或进行中的 web search 历史项（2.4.13，spec/11 N-R-16） |
| `CompactionBlock` | `compaction` | Anthropic compaction summary block with tool changes and replay metadata (since 0.3.0, request-side only; mapping in spec/12 N-AN-22) |
| `CompactionItemBlock` | `compaction_item` | Responses compaction checkpoint (since 3.3.0; spec/11 N-R-22). Opaque `encrypted_content`. Response content only as a block; request history uses `Request.CompactionItems` |
| `ServerToolUseBlock` | `server_tool_use` | Anthropic provider-hosted web_search call in history (since 3.3.0; spec/12 N-AN-23). `input` is raw JSON text |
| `WebSearchToolResultBlock` | `web_search_tool_result` | Anthropic web_search result paired with `ServerToolUseBlock` (since 3.3.0; spec/12 N-AN-23). `content` is raw JSON text and is opaque |

Adding `DocumentBlock` (2.4.8), `RedactedThinkingBlock` (2.4.11), `WebSearchCallBlock` (2.4.13), `EncryptedContentBlock` (2.5.2), `ToolReferenceBlock` (2.5.3), `CompactionBlock` (3.0.0 / IR 0.3.0), `CompactionItemBlock`, `ServerToolUseBlock`, and `WebSearchToolResultBlock` (3.3.0) extends the sealed variant set. Consumers that exhaustively match on block variants MUST extend their matches to handle the new variants; per the versioning policy in [README](README.md) this additive change does not by itself require a major version bump, but the match extension is a REQUIRED migration for exhaustive consumers. The IR contract version is `0.3.0`.

#### TextBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Text` | `text` | string | yes | text content |
| `Citations` | `citations` | `[]TextCitation` | no | optional text citations (since 2.4.11); omitted when empty |
| `Logprobs` | `logprobs` | string — canonical compact JSON text | no | per-token log-probability array for this output text, carried opaque (since 3.3.0; spec/11); output-side only |
| `Signature` | `signature` | string | no, non-empty | optional opaque provider signature (since 3.4.0); INV-1 discipline, same as `ThinkingBlock.signature` |
| `Phase` | `phase` | string, enum `"commentary"` \| `"final_answer"` | no | optional Responses message-item phase (since 4.2.0); absent means no phase. A non-Responses face has no message-phase field and reports one `unmapped-field` loss at the block's `.phase` path when the value is non-empty |

#### TextCitation

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Source` | `source` | string, enum `"anthropic"` \| `"openai"` | yes | citation provider dialect identifier (since 2.4.11; `"openai"` since 2.5.0) |
| `Value` | `value` | string — raw JSON text | yes | audited JSON representation of provider citation location (for anthropic); verbatim compact JSON representation of provider annotation object (for openai) |

#### ThinkingBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Thinking` | `thinking` | string | yes | the model's reasoning text; non-empty in nonstream responses. In a stream, a `ContentBlockStart` MAY carry the reasoning text known at block start; subsequent `ThinkingDelta` fragments append to it, and an empty start text is allowed |
| `Signature` | `signature` | string | no, non-empty | optional opaque provider signature; carried verbatim (INV-1) |
| `Kind` | `kind` | string, enum `"summary"` \| `"reasoning_text"` | no | optional Responses reasoning part classification (since 4.2.0). Absent is the existing generic value; the Responses decoder leaves summary parts untagged and tags `content[]` reasoning_text parts. The Responses encoder renders absent/`summary` as a summary part and `reasoning_text` as a reasoning content part. A non-Responses face whose reasoning channel has no summary/content distinction carries the text and reports one `unmapped-field` loss at the block's `.kind` path when non-empty |

#### RedactedThinkingBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Data` | `data` | string | yes | opaque provider encrypted thinking replay state (INV-1); never decoded or inspected |

#### ImageBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `MediaType` | `media_type` | string, `image/*` MIME type | iff `Data` present | e.g. `image/png`; MAY be absent when only `URL` is present |
| `Data` | `data` | string, base64 (annotation) | XOR | exactly one of `Data` / `URL` MUST be present |
| `URL` | `url` | string | XOR | image URL |

The `Data` XOR `URL` rule is enforced by the schema: a document carrying
both or neither is invalid. Base64 validity is the producer's
responsibility; consumers treat `data` as an opaque string.

#### DocumentBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `MediaType` | `media_type` | string | with `Data` or `Text` | `application/pdf` for base64; exactly `text/plain` for plain text |
| `Data` | `data` | string, base64 (annotation) | XOR | base64 source payload; opaque (INV-1) |
| `URL` | `url` | string | XOR | document URL |
| `FileID` | `file_id` | string | XOR | provider Files-API document reference |
| `Text` | `text` | string, non-empty | XOR | plain-text source payload (since 4.4.0); not base64 |
| `ContentText` | `content_text` | string, non-empty | XOR | content-source string form (since 4.4.0) |
| `Content` | `content` | array of `TextBlock` or `ImageBlock`, min 1 | XOR | content-source block form (since 4.4.0) |

Exactly one source form MUST be present. The schema enforces that rule: a document carrying none or more than one source form is invalid. The forms are:

- **base64** — non-empty `data` plus `media_type`. Base64 validity is the producer's responsibility; consumers treat `data` as an opaque string (INV-1).
- **url** — non-empty `url`, and no `media_type`.
- **file** — non-empty `file_id`, and no `media_type`.
- **plain text** (since 4.4.0) — non-empty `text` plus `media_type` exactly `text/plain`. `text` is the original characters, not base64, and MUST NOT be stored in `data`.
- **content string** (since 4.4.0) — non-empty `content_text` and no `media_type`. This is the Anthropic content source whose `content` is a JSON string, not a block array.
- **content blocks** (since 4.4.0) — a non-empty `content` array whose items are only `TextBlock` or `ImageBlock`, and no `media_type`. Nested documents, tool blocks, and other variants are not part of this form.

`URL`, `FileID`, `ContentText`, and `Content` documents MUST NOT carry `media_type`. Adding these source forms does not add a block variant: exhaustive matches on the sealed block union do not change, but a consumer that assumes the only source forms are `data` / `url` / `file_id` MUST handle the three new forms and MUST NOT treat `text` as base64 `data`. The IR contract stays `0.3.0`. `DocumentBlock` is request-side only: Anthropic Messages responses never contain documents, and the response-side block union excludes this variant. Document-level provider metadata (`title`, `context`, `citations`) travels as `NativeAnnotation`s per [spec/15](15-native-request-options.md) §3.5. Mapping, validation, and cross-face loss are in [spec/12](12-mapping-anthropic-messages.md) N-AN-16.

#### AudioBlock

An input-only block in user message content or ordinary/custom tool result content. Its JSON `source` is exactly one of:

- `{"type":"inline","media_type":"audio/wav","data":"..."}`: non-empty `audio/*` MIME and non-empty opaque base64 string. Consumers MUST NOT decode or rewrite its payload.
- `{"type":"reference","provider":"openai","reference_type":"file_id","value":"..."}`: non-empty OpenAI file reference, optionally with an `audio/*` `media_type`.
- `{"type":"reference","provider":"google","reference_type":"file_uri","value":"...","media_type":"audio/mpeg"}`: non-empty Gemini URI and `audio/*` MIME.

MIME matching is ASCII case-insensitive. References MUST NOT be resolved, downloaded, or rewritten between providers. A request block MAY carry native annotations. Audio is absent from response blocks and stream deltas. Consumers matching the sealed block union MUST handle the new variant; see [19](19-audio-input.md).

#### ToolUseBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `ID` | `id` | string | yes, non-empty | provider-assigned tool-use identifier |
| `Name` | `name` | string | yes, non-empty | tool name |
| `Input` | `input` | string — raw JSON text | yes | INV-1 |
| `Signature` | `signature` | string | no, non-empty | optional opaque provider signature (since 3.4.0); INV-1 discipline, same as `ThinkingBlock.signature` |

Since 3.4.0 `TextBlock` and `ToolUseBlock` carry an optional `signature`: an
opaque provider reasoning-replay token attached to the block. It follows the
raw-string discipline of §2 and is not interchangeable with
`ThinkingBlock.signature`, `redacted_thinking`, or `encrypted_content`. A face
whose wire has no host field for it omits the signature and records one
`unmapped-field` loss per block, field `signature`, rooted at the block. Since
3.7.0 the Chat Completions face has a host field for a `ToolUseBlock` signature
— the Gemini compatibility extension `extra_content.google.thought_signature`
(spec/10 N-CC-18). That host field is opt-in on encode: by default the
signature is still omitted with the usual loss (standard Chat output stays
clean); it is rendered only when the caller enables Gemini-compatible output.
Chat Completions `TextBlock` signatures are always omitted. Responses,
Anthropic Messages, and Jev omit both. A signature inside a block that is
omitted as a whole unit is covered by that unit's loss (spec/02 §4).

#### ToolResultBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `ToolUseID` | `tool_use_id` | string | yes, non-empty | MUST match the `id` of the answered `ToolUseBlock` (INV-3) |
| `Content` | `content` | `[]Block` | yes | MAY be empty (a result with no content) |
| `IsError` | `is_error` | bool | no, default `false` | marks a failed tool execution |
| `Status` | `status` | string, enum `"running"` \| `"completed"` \| `"failed"` | no | Anthropic async result lifecycle (N-AN-24, since 4.5.0). `failed` implies `IsError: true`; `running` and `completed` imply `IsError: false`; absent means the wire stated no lifecycle. The wire spelling round-trips: a `failed` block renders `status: "failed"`, an `is_error: true` block without `status` renders `is_error: true` |

#### WebSearchCallBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `ID` | `id` | string | yes, non-empty | provider item id, carried verbatim |
| `Status` | `status` | string | yes, non-empty | any non-empty status string; not closed to a fixed enum |
| `Action` | `action` | JSON object | yes | `type` is `search`, `open_page`, or `find_in_page` |
| `Extra` | `extra` | JSON object | no | unknown top-level provider item fields; may not contain `type`, `id`, `status`, or `action` |

`action` keeps the provider object, including unknown keys. `search` may carry string `query`, string-array `queries`, and/or `sources` containing `{type: "url", url: string}` objects. `open_page.url` may be absent, a string, or null. `find_in_page` requires string `url` and `pattern`. A missing or non-object `action`, a missing, empty, or unknown `action.type`, a missing required action field, and a known field with the wrong JSON type are structural errors. Keys that are not applicable to that `action.type` remain in the object; the source face reports one `unmapped-field` loss per key. The block carries no native annotation and is not a function or custom tool call.

#### RefusalBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Refusal` | `refusal` | string | yes | refusal explanation text |
| `Category` | `category` | string | no | Anthropic refusal category enum, e.g. `cyber`, `bio`, `frontier_llm`, `reasoning_extraction`, `general_harms` |
| `Phase` | `phase` | string, enum `"commentary"` \| `"final_answer"` | no | optional Responses message-item phase (since 4.2.0); same cross-face omission rule as `TextBlock.Phase` |

`RefusalBlock` represents a refusal generated by safety classifiers or policy guardrails (since 2.5.0). In responses, it carries the explanation text produced when `StopReason == "refusal"`. In request history, assistant turns may carry `RefusalBlock` for replay. When targeting protocols lacking policy category support (such as Chat Completions and Responses), non-empty `Category` values are omitted with an `unsupported-semantic` loss while `Refusal` text is preserved.

#### ToolReferenceBlock

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `ToolName` | `tool_name` | string | yes, non-empty | name of the referenced tool (Anthropic tool search, since 2.5.3) |

`ToolReferenceBlock` represents a reference to a declared tool discovered dynamically through tool search (since 2.5.3). It is primarily carried in request history inside `ToolResultBlock.Content` (client-side custom tool search) or `Message.Content`. On encode to Anthropic Messages, it renders as `{"type": "tool_reference", "tool_name": ...}`. On encode to protocols that lack tool reference / deferred tool loading constructs (Chat Completions and Responses), it records an `unsupported-semantic` loss. It is a valid request-side `cache_control` host (spec/15 §2, since 2.5.3); a directly-constructed block MUST carry a non-empty `tool_name`.

### 3.5 Tool

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Name` | `name` | string | iff function/custom/native，非空 | apply_patch MUST 缺失 |
| `Description` | `description` | string | no，限 function/custom | apply_patch MUST 缺失 |
| `Type` | `type` | enum `function` \| `custom` \| `apply_patch` \| `native` | no | 缺省 function；旧 function 编码维持省略；native 见 spec/16 |
| `InputSchema` | `input_schema` | JSON object | iff function | a JSON-Schema-shaped object, carried verbatim; MUST NOT be analyzed or rewritten；custom/apply_patch MUST NOT 携带 |
| `Strict` | `strict` | boolean | no，限 function | absent delegates to the provider default; `false` and `true` explicitly select non-strict and strict tool arguments respectively |
| `Format` | `format` | `CustomToolFormat` | no，限 custom | text 或 grammar（syntax 为 lark/regex，definition 为不透明字符串）；见 spec/13 |
| `Source` | `source` | string | iff native，非空 | 声明来源；目前恢复 anthropic，见 spec/16 |
| `Definition` | `definition` | string，内容为原始 JSON 对象文本 | iff native | 完整 provider 原生声明，包含与外层一致的 name；native 禁止其他工具配置及 native annotation |

`strict` MUST be absent for custom, apply_patch and native tools. It does not change INV-1: implementations MUST NOT inspect, validate against provider-specific subsets, or rewrite `input_schema` based on strictness.

### 3.6 ToolChoice

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Mode` | `mode` | enum `auto` \| `any` \| `tool` \| `none` | yes | |
| `Name` | `name` | string | named function/custom 的 mode=tool 要求非空；其他情况 MUST 缺失 | |
| `ToolType` | `tool_type` | enum `function` \| `custom` \| `apply_patch` \| `native` | no；仅 Mode 为 tool 时允许，缺省 function；apply_patch 禁止 name；native 要求 name，见 spec/16 | |
| `DisableParallel` | `disable_parallel` | `*bool` / boolean | no | optional boolean; controls parallel tool calling (since 2.5.0). True explicitly disables parallel calling (max 1 call); false explicitly permits parallel calling; absent delegates to provider default. |

`tool` with `name` selects exactly one tool; the other modes carry no
`name`. `disable_parallel` maps to OpenAI `parallel_tool_calls` with inverted boolean polarity, and to Anthropic `tool_choice.disable_parallel_tool_use` directly.

### 3.7 Params

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Temperature` | `temperature` | `*float64` / number | no | ranges are face concerns (documents 10–12) |
| `TopP` | `top_p` | `*float64` / number | no | |
| `MaxTokens` | `max_tokens` | `*int64` / integer ≥ 1 | no | |
| `StopSequences` | `stop_sequences` | `[]string` | no | |
| `ReasoningEffort` | `reasoning_effort` | enum `minimal` \| `low` \| `medium` \| `high` \| `xhigh` \| `max` | no | absent means unset; unknown inbound values are dropped with unmapped-value (since 2.0; xhigh and max since 2.4) |
| `ResponseFormat` | `response_format` | `*ResponseFormat` | no | structured output formatting preference (since 2.1) |
| `Verbosity` | `verbosity` | enum `low` \| `medium` \| `high` | no | output verbosity preference (since 2.5.0); absence means unset |
| `Logprobs` | `logprobs` | `*bool` / boolean | no | request log-probability sampling switch (since 3.3.0); negative values are not applicable |
| `TopLogprobs` | `top_logprobs` | `*int64` / integer ≥ 0 | no | number of alternatives per token (since 3.3.0); negative values are a structural error |

### 3.7.1 ResponseFormat

Structured output generation preference. Closed union of three variants discriminated by `type`:

| Variant | JSON `type` | Fields | Notes |
|---------|-------------|--------|-------|
| `text` | `text` | `type` | explicit unstructured text generation |
| `json_object` | `json_object` | `type` | unconstrained JSON object output (JSON mode) |
| `json_schema` | `json_schema` | `type`, `name`, `description`, `schema`, `strict` | constrained JSON schema output |

`json_schema` fields:
- `name` (string, optional): schema identifier; when present it MUST be non-empty. Some faces require it; Anthropic does not supply one.
- `description` (string, optional): description of the schema's purpose.
- `schema` (JSON object, required): JSON Schema object carried verbatim per INV-1; MUST NOT be mutated or re-ordered.
- `strict` (boolean, optional): whether to strictly enforce schema constraints.

Implementations MAY use an in-memory raw-text sidecar for `schema`; it is not
an additional canonical IR JSON property. JSON-text decode and encode APIs
MUST preserve source schema text across the canonical IR and face conversions.
If a mutable schema value and its sidecar disagree, the encoder MUST return a
structural error rather than emit stale source text. In-memory-only conversions
without source text MUST preserve the schema value but need not synthesize an
original spelling. Callers using a general-purpose JSON serializer rather than
OXA's lossless JSON-text API cannot assume its output preserves source bytes.

When unspecified by caller, `response_format` is omitted from `Params`.

### 3.8 Native Request Options

Request, SystemBlock, Tool, and content blocks in Request may carry optional `native: NativeAnnotation[]` to preserve dialect-specific options across conversion (spec/15, since 2.4). Native annotations MUST NOT appear in Response or EventStream documents.

### 3.9 Positional tool availability (since 3.0.0)

`Request.tool_change_groups` contains ordered groups of text and tool changes.
Each group has `message_index`, `content_index`, and `parts`, with optional
`id` and `extra`. A `content_index` of -1 means before the indexed message;
an index equal to the number of messages with -1 means after the conversation.
Otherwise it identifies the boundary before that content index, including the
boundary after the last block. Groups at the same boundary retain list order.
Every request encoder MUST reject a group whose position is outside these
bounds or whose change does not have exactly one valid tool or reference;
this includes directly constructed in-memory requests.

A part is `{"type":"text","text":...}` or
`{"type":"tool_change","change":...}`. A change has `op` equal to `add`
or `remove`, and exactly one of `tool` (an IR tool definition) or `ref`.
Removal requires a reference. References are `tool_reference` with nonempty
`name`, `mcp_tool_reference` with nonempty `name` and `server_name`, or
`mcp_toolset_reference` with nonempty `server_name`. Changes may carry
request-side `native` annotations and `extra` properties. `Request.tools`
remains the initial inventory and does not include positional additions.
For an inline definition, `tool_extra` preserves unknown wrapper properties,
and `definition_extra` preserves unknown definition properties for same-face
replay. They must not override known properties on encoding.

The request-only `compaction` block may occur only as the first block of the
first message. It carries optional `content` (string or explicit null),
`encrypted_content`, `signature`, `tool_changes`, `native`, and `extra`.
An empty string `content` is invalid. The presence of optional fields and the
ordered tool changes must survive Anthropic round trips; `tool_changes` are not
duplicated in the group list.

### 3.10 Signature origin bindings (explicit entries)

A response decoder may return a separate, in-memory list of bindings for
nonempty `text`, `thinking` and `tool_use` signatures. The origin names the
credential protocol, one of `generate_content`, `anthropic`, `interactions`.
Neither vendor, model, call ID nor IR JSON establishes origin. Bindings are
absent from IR documents and events. Compaction, encrypted content and
redacted thinking retain their own replay rules.

A binding records origin, block type, position and signature fingerprint.
Response positions use message index −1 and the final zero-based IR block
index. For the next request the caller moves each retained binding to the
original `(message index, content index)` in `messages`, before target
merging or filtering. Moving a binding changes only its position. Tool calls
also match the ID and a fingerprint of the name, one NUL byte, then the exact
argument text (unwrap the IR string token once). Both fingerprints use
FNV-1a 64 over UTF-8, rendered as 16 lower-case hex digits. These are change
checks within a trusted caller context. They cannot authenticate a token or
an untrusted binding. Never store signature text in a binding or diagnostic.

Providing bindings (even an empty list) or declaring an expected origin
selects checked request encoding. At a supported host, resolve only the
binding at that position. Its origin and block metadata must match. A stale
or foreign binding cannot fall back to a declaration. Only an unbound block
may use the caller's explicit declaration, which applies to all unbound
hosts in that request. Use saved bindings alone for mixed histories.
No lookup by call ID and no transfer of signature bytes between blocks is
allowed. Validate tool pairing (INV-3/4) before checked replay. Duplicate
binding positions and negative request coordinates are structural errors.
Other positions grant nothing. See [02 §4.3](02-loss-policy.md#43-signature-origin-rejection).
At decode, a JSON `null` in a signature host field — Anthropic thinking
`signature` (block or `content_block_start`), Gemini part `thoughtSignature`,
Interactions thought `signature` — is treated as absent, matching the Go
reference; any other non-string value is a structural error, and a
`signature_delta` still requires a string `signature`. Compaction keeps its
own strict field rules (§3.9).
Default conversion, including Chat's compatibility switch alone, is unchanged.

## 4. Response-side types

### 4.1 Response

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| — | `specVersion` | enum `"0.1.0"` \| `"0.2.0"` | yes | document-layer field (§6) |
| `ID` | `id` | string | yes, non-empty | provider-assigned response identifier |
| `Model` | `model` | string | yes, non-empty | |
| `Content` | `content` | `[]Block` | yes | MAY be empty (an event stream with zero blocks aggregates to this) |
| `StopReason` | `stop_reason` | enum, see below | yes | |
| `StopSequence` | `stop_sequence` | string, non-empty | conditional | MUST be absent unless `StopReason == "stop_sequence"`; then permitted but not required (see note below). Both rules are schema-enforced |
| `Usage` | `usage` | `Usage` | yes | |
| `Resumption` | `resumption` | `Resumption` | no | opaque Anthropic Messages resumption token (since 4.6.0); see below |

**Resumption (since 4.6.0).** An optional `resumption` object carries the
Anthropic Messages resumption token: `type` is a required non-empty string
(`available`, `unavailable`, `available_on_other_model`, or a future value)
and `token` is an optional opaque string. Token presence is preserved: an
empty-string token is present and distinct from an absent token. The object
is preserved verbatim on the Anthropic face; other faces have no equivalent
and omit it with one `unsupported-semantic` loss at `stop_details.resumption`
(field `resumption`). The same optional object may appear on `MessageDelta`
(§5.1) for a streamed terminal state. It is an IR field (not a non-document
companion), never changes `StopReason`, and the IR contract stays `0.3.0`.

`StopReason` enum: `end_turn` | `max_tokens` | `stop_sequence` | `tool_use`
| `refusal` | `other`. This is the union over the three faces; `other` is
the escape hatch for face-native stop reasons with no IR equivalent, and
mapping a value to `other` MUST record a loss (document [02](02-loss-policy.md)).

**Terminal companion (explicit entries only).** An explicit
response-conversion entry MAY return a `Terminal` as non-document companion
data: the native terminal state the source carried. It is not an IR field,
never appears in IR JSON, and `specVersion` is unchanged. `Terminal` has a
closed `Category` — `completed`, `requires_action`, `incomplete`, `failed`,
`cancelled`, `budget_exceeded`, `refusal` — and `Native`, the recognized
source token (`max_output_tokens` or `content_filter` for a Responses
incomplete reason, `refusal` for a refusal signal, otherwise the native
status; empty when no token is recognized). `Native` identifies the
recognized source token, not a second terminal axis: when one native state
has several signals, the mapping document fixes which token is carried.
`Category` MUST agree with `StopReason`: `completed` with `end_turn`,
`requires_action` with `tool_use`, `refusal` with `refusal`, `incomplete`
with `max_tokens` or `other` (a recognized `Native` reason also agrees:
`max_output_tokens` with `max_tokens`, `content_filter` with `other`), and
the remaining categories with `other`; disagreement is a structural error.
A `requires_action` companion MUST be backed by at least one retained
tool-use call: content with no call block at all is a structural error for
an explicit entry, and a target that cannot retain any call MUST refuse the
companion under [02](02-loss-policy.md) §4.2 instead of writing a success
terminal. A default entry neither returns nor infers a companion, and a
default streaming encoder ignores one supplied on its input. The explicit
entries are named in [11](11-mapping-openai-responses.md) and
[22](22-mapping-gemini-interactions.md).

`stop_sequence` is permitted but not required when `stop_reason` is
`stop_sequence`: Anthropic Messages names the matched sequence when it
stops on one, but Chat Completions reports only `finish_reason: "stop"`
without identifying which stop sequence matched, so a face → IR converter
can know the stop reason without being able to name the sequence. The
same conditional rule applies to `MessageDelta` (§5.1).

In v1, responses contain `TextBlock` and `ToolUseBlock` content; since
2.0, responses may also contain `ThinkingBlock` content, and request
assistant messages MAY carry `ThinkingBlock`s for replay; since 2.5.0,
responses and assistant replay messages may also contain `RefusalBlock` content.
The type system permits all block variants, and unused combinations are harmless.

### 4.2 Usage

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `InputTokens` | `input_tokens` | int64 / integer ≥ 0 | yes | |
| `OutputTokens` | `output_tokens` | int64 / integer ≥ 0 | yes | |
| `CacheReadInputTokens` | `cache_read_input_tokens` | `*int64` / integer ≥ 0 | no | absent ≠ 0 (since 2.0) |
| `CacheCreationInputTokens` | `cache_creation_input_tokens` | `*int64` / integer ≥ 0 | no | absent ≠ 0 (since 2.0) |
| `InputTokensDetails` | `input_tokens_details` | `*InputTokensDetails` | no | `{cached_tokens: int64 ≥ 0, cache_write_tokens?: int64 ≥ 0, cache_write_tokens_details?: {ttl_30m_tokens?: int64 ≥ 0, ttl_12h_tokens?: int64 ≥ 0}}`; absent ≠ 0 (since 2.0; cache-write members since 4.2.0) |
| `OutputTokensDetails` | `output_tokens_details` | `*OutputTokensDetails` | no | `{reasoning_tokens: int64 ≥ 0}`; absent ≠ 0 (since 2.0) |

Each present cache-write member is a non-negative signed int64; an explicit zero is preserved and distinct from absence. The `cache_write_tokens_details` object may carry either TTL member independently. When an `input_tokens_details` object is present in an IR document, `cached_tokens` remains required; cache-write members are additional optional counts, so a cache-write-only detail object is not a valid IR shape. A face without an equivalent usage detail member omits the corresponding present cache-write member and reports one `unmapped-field` loss at `usage.input_tokens_details.cache_write_tokens` / `usage.input_tokens_details.cache_write_tokens_details` (Chat Completions maps `cache_write_tokens` but not `cache_write_tokens_details`).

### 4.3 Web citation companion (explicit entries only)

A `WebCitation` is non-document companion data for an explicit response
entry: one native web citation normalized to a URL, a title, and a verified
range bound to a retained `TextBlock`. It is not an IR field, never appears in
IR JSON, and `specVersion` is unchanged. Default entries neither return nor
read it.

| Go field | Type | Notes |
|----------|------|-------|
| `BlockIndex` | integer ≥ 0 | 0-based index of the bound `TextBlock` in the response `Content` (for streaming companion data, the IR block index). The block MUST be a `TextBlock`. |
| `URL` | string, non-empty | native-provided source URL, carried verbatim; never synthesized |
| `Title` | string | native-provided title; empty when the native source provides no title; never synthesized |
| `StartIndex` | integer ≥ 0 | inclusive offset in the bound block's `Text`, counted in Unicode scalar values |
| `EndIndex` | integer | exclusive offset in the same unit; MUST satisfy `StartIndex < EndIndex` and MUST NOT exceed the bound text's scalar-value count |

The range MUST land on character boundaries of the bound text. A malformed
companion — an out-of-range or non-`TextBlock` `BlockIndex`, an empty `URL`, or
an inverted or out-of-range range — is a structural error for an explicit
entry. A source decoder that cannot verify a native citation reports the
mapping loss defined by its face document instead of emitting an entry.

An explicit Chat Completions response encode entry consumes the same companion
([spec/10 N-CC-19](10-mapping-openai-chat-completions.md)); it adds no IR field.
An explicit streaming entry MAY attach a `WebCitation` list to the final
`MessageDelta` as non-document companion data; it adds no event and is never
serialized. An implementation whose `MessageDelta` cannot carry a non-document
field (Rust) exposes the same streaming companion through an explicit decoder
accessor instead of a field. Default streaming entries leave it absent and
ignore a companion supplied on their input.

## 5. Event types

### 5.1 Event

Streaming output. Sealed; exactly six variants in v1, discriminated on the
JSON `type` property:

| Variant | JSON `type` | Fields |
|---------|-------------|--------|
| `MessageStart` | `message_start` | `ID`, `Model` |
| `ContentBlockStart` | `content_block_start` | `Index`, `Block` |
| `ContentBlockDelta` | `content_block_delta` | `Index`, `Delta` |
| `ContentBlockStop` | `content_block_stop` | `Index` |
| `MessageDelta` | `message_delta` | `StopReason`, `StopSequence`, `Usage` |
| `MessageDone` | `message_done` | — |

| Go field | JSON property | Type | Notes |
|----------|---------------|------|-------|
| `ID` | `id` | string | non-empty |
| `Model` | `model` | string | non-empty |
| `Index` | `index` | integer ≥ 0 | block position (INV-6) |
| `Block` | `block` | `Block` | for `ContentBlockStart`; `tool_result` never occurs in responses (see §4.1) |
| `Delta` | `delta` | `Delta` | for `ContentBlockDelta` |
| `StopReason` | `stop_reason` | `Response` stop-reason enum | required on `MessageDelta` |
| `StopSequence` | `stop_sequence` | string, non-empty | conditional on `MessageDelta`; same rule as §4.1, schema-enforced |
| `Usage` | `usage` | `Usage` | required on `MessageDelta`; carries the final totals |
| `Resumption` | `resumption` | `Resumption` | optional on `MessageDelta`; same object as §4.1 (since 4.6.0) |

`MessageDelta` occurs exactly once, immediately before `MessageDone`
(INV-5); its `StopReason` and `Usage` are the final values of the stream.
An explicit streaming entry MAY attach the same non-document `Terminal` to
the final `MessageDelta`; it is not serialized and adds no event. Default
streaming entries leave it absent. An explicit streaming entry MAY likewise
attach the non-document `WebCitation` companion of §4.3 to the final
`MessageDelta`; it is not serialized, adds no event, and default streaming
entries leave it absent.

### 5.2 Delta

The delta payload of `ContentBlockDelta`. Sealed; discriminated on the JSON `type` property:

| Variant | JSON `type` | Fields |
|---------|-------------|--------|
| `TextDelta` | `text_delta` | `Text` |
| `InputJSONDelta` | `input_json_delta` | `PartialJSON` |
| `ThinkingDelta` | `thinking_delta` | `Text` |
| `SignatureDelta` | `signature_delta` | `Signature` |
| `CustomToolInputDelta` | `custom_tool_input_delta` | `Text`（JSON text 字段，任意字符串；仅 CustomToolUseBlock 接受） |
| `CitationDelta` | `citation_delta` | `Citation`（TextCitation 对象，自 2.4.11 起） |

| Go field | JSON property | Type | Notes |
|----------|---------------|------|-------|
| `Text` | `text` | string | a text fragment (for `TextDelta` and `ThinkingDelta`) |
| `PartialJSON` | `partial_json` | string — raw JSON text | a fragment of the tool-argument string; MAY be empty; concatenation of all fragments of a block is the block's `input` |
| `Signature` | `signature` | string | provider signature token; at most one per block (for `SignatureDelta`) |
| `Citation` | `citation` | `TextCitation` | provider citation reference item (for `CitationDelta`) |

Delta/block correspondence is fixed: a `TextBlock` admits zero or more
`TextDelta` and `CitationDelta` in order of encounter, followed by at most
one `SignatureDelta`; a `ToolUseBlock` admits zero or more `InputJSONDelta`,
followed by at most one `SignatureDelta`; a `ThinkingBlock`
admits `thinking_delta*` followed by at most one `signature_delta`; an
`ImageBlock`, `DocumentBlock`, and `RedactedThinkingBlock` admit no deltas (INV-5)。自 2.2 起，`CustomToolUseBlock` 仅接受 `CustomToolInputDelta`，
其 `text` 片段拼接 MUST 等于该块完整 `input`；不得复用 InputJSONDelta。

Since 3.4.0 the `SignatureDelta` closes a `TextBlock` or `ToolUseBlock`: no
`TextDelta`, `CitationDelta`, or `InputJSONDelta` may follow it in that block.
A signature carried on the `content_block_start` block does not consume the
single `SignatureDelta` budget. This is a rule revision effective in 3.4.0
(not a clarification); the IR contract version stays `0.3.0` because the
document shapes only gain optional properties.

### 5.3 EventStream

The JSON document form of a streamed response. In memory, streaming
converters produce and consume sequences of `Event`; in JSON (and in
vectors), the sequence is wrapped once:

| JSON property | Type | Required | Notes |
|---------------|------|----------|-------|
| `specVersion` | enum `"0.1.0"` \| `"0.2.0"` | yes | document-layer field (§6) |
| `events` | `[]Event` | yes, ≥ 3 | the minimum valid stream is `message_start`, `message_delta`, `message_done` |

## 6. JSON documents

An IR **document** is one of: a `Request`, a `Response`, or an
`EventStream`. Every IR document carries a top-level `specVersion`
property, pinned by `const` in the schema to the spec version that defines
it. `specVersion` is a property of the serialized document, not of the
in-memory types. Validating an IR document against
[`spec/schema/ir.schema.json`](schema/ir.schema.json) checks per-document
structure only: the sequence rules INV-2 through INV-6 and INV-8 involve
relationships between elements and are beyond JSON Schema; they are
enforced by converter implementations and by vector checking (INV-9).

The schema's `$id`
(`https://github.com/elkpi/oxa/spec/schema/ir.schema.json`) is an
identifier, not a fetchable location.

## 7. Invariants

All invariants are normative. A converter or document that violates any of
them is invalid.

**INV-1 — Tool input is raw text.** The `input` of a `ToolUseBlock` is raw
JSON text. Implementations MUST NOT parse and re-serialize it on any
conversion path; it is copied as an opaque string. Comparison of
`tool_use.input` is by exact string equality; the JSON inside it is never
structurally compared (INV-7 applies to the IR tree, and `input` is a
string leaf). The same rule applies to `input_json_delta.partial_json` and
to `thinking.signature` / `signature_delta.signature`。自 2.2 起，同样的不透明字符串纪律
适用于 `custom_tool_use.input` 和 `custom_tool_input_delta.text`；这两个字段的内容
是任意文本，不要求为 JSON，也不得尝试按 JSON 解析。

**INV-2 — First message.** In a `Request`, `messages[0].role` MUST be `user`, except that an initial `assistant` message containing a `web_search_call` block is permitted to preserve a Responses history that starts with a server-side search. This exception does not permit other assistant-first requests. This is a rule revision effective in 2.4.13 (not a clarification): strict INV-2 validators outside this repository MUST adopt the same exception, or they will reject Responses history that 2.4.13 decoders legitimately produce. The IR contract version stays `0.2.0`: this rule is sequence-level (INV-2 lies beyond JSON Schema per INV-9), so the document shapes are unchanged.

**INV-3 — Tool use is answered.** For every assistant message containing
one or more `ToolUseBlock`s, the immediately following message MUST exist,
MUST have role `user`, and MUST contain exactly one `ToolResultBlock` per
`ToolUseBlock`, with `tool_use_id` values matching one-to-one, in the same
relative order. That user message MAY also contain other block types.
Conversely, every `ToolResultBlock` MUST appear in the user message
immediately following the assistant message whose `ToolUseBlock` it
answers; orphan tool results are invalid.

**INV-4 — Tool results merge into one message.** All `ToolResultBlock`s
answering one assistant message MUST be carried in a single user message.
When a source face presents them as separate messages (for example,
consecutive Chat Completions `tool` messages), the face → IR converter
MUST merge them into one IR user message; IR → face converters MUST NOT
expect them split。

自 2.2 起，INV-3/4 同时包含 CustomToolUseBlock/CustomToolResultBlock；function 与 custom
可以混合，但 call_id、调用类别及相对顺序必须一一匹配。详见 spec/13 §2。

**INV-3a — Async tool results (N-AN-24, since 4.5.0).** A result block MAY
carry `status: "running"`, which leaves its call open: the call accepts
further results until one whose status is not `running` closes it. While a
call is open, a user message after the answering message MAY carry another
result for the same `tool_use_id`; a `running` late result is a progress
update and keeps the call open, any other late result closes it. Within one
user message a call carries at most one result. Every other second result
for one call id — a call that is neither pending nor open, or a result for
a call that already closed — is a structural error, as are orphan results
today. The `validateToolPairs`-equivalent validation in every implementation
MUST track open calls while enforcing this rule; calls still open at the end
of the history are valid. A request carrying any `running` result is a
structural error on every non-Anthropic target face and produces no
document; each face's mapping document holds that rule. In IR JSON a
contradictory pair — `failed` without `is_error`, or `running` /
`completed` with `is_error` — is a structural error in both directions;
an in-memory block carrying such a pair encodes on the Anthropic face
with `status` taking precedence and `is_error` omitted.

Anthropic's own guidance replaces earlier `running` blocks when the
application merges late output; oxa accepts both the accumulated and the
replaced history shape and does not police application-side history
management (N-AN-24).

**INV-5 — Event grammar.** An IR event stream MUST have exactly this
shape:

```
message_start
( content_block_start content_block_delta* content_block_stop )*
message_delta
message_done
```

Exactly one `message_start` first, exactly one `message_delta` immediately
followed by exactly one `message_done` last. Each block: exactly one
`content_block_start`, zero or more `content_block_delta`, exactly one
`content_block_stop`. While a block is open, only `content_block_delta`
events for that block MAY occur, and the delta type MUST match the block
type (§5.2). Events outside this grammar (gap events) MUST NOT occur.

**INV-6 — Index discipline.** The first `content_block_start` of a stream
carries `index` 0; every subsequent `content_block_start` carries exactly
one more than its predecessor (block indexes are contiguous and strictly
increasing). Every `content_block_delta` and `content_block_stop` MUST
carry the index of the currently open block; an event referencing any
other index is invalid.

**INV-7 — Structural equality.** IR JSON documents are UTF-8. Two IR JSON
documents are structurally equal if and only if their value trees are
equal, ignoring object key order. Integer values MUST stay integers: `1`
and `1.0` are not structurally equal. String values compare by exact
code-point sequence — including `tool_use.input` and
`input_json_delta.partial_json` (INV-1). (Note: JSON Schema 2020-12
treats `1` and `1.0` as the same number, so both validate against
`integer`-typed properties; IR comparison is deliberately stricter, so a
converter that coerces an integer to a floating-point form fails vector
comparison even though its output remains schema-valid.)

**INV-8 — Total order, element-wise comparison.** An IR event stream is a
totally ordered sequence. Two event streams are equal if and only if they
have the same length and their events are pairwise structurally equal in
order. Golden vectors compare expected and actual event streams
element-wise in this order. (This is syntactic IR equality; the weaker
face-level notion is stream equivalence, document [00, §3](00-scope-and-architecture.md).)

**INV-9 — Schema agreement.** The JSON shape of every type in this
document is defined by `spec/schema/ir.schema.json`. This document and the
schema MUST agree; disagreement is a spec bug. CI checks the agreement
from milestone M2 onward.

## 8. Examples

All examples validate against `spec/schema/ir.schema.json`.

A request with a completed tool round-trip:

```json
{
  "specVersion": "0.1.0",
  "model": "claude-sonnet-4-5",
  "system": [{ "type": "text", "text": "You are a concise assistant." }],
  "messages": [
    { "role": "user", "content": [
      { "type": "text", "text": "What is the weather in Paris?" }
    ]},
    { "role": "assistant", "content": [
      { "type": "text", "text": "Let me check." },
      { "type": "tool_use", "id": "toolu_01", "name": "get_weather",
        "input": "{\"city\":\"Paris\"}" }
    ]},
    { "role": "user", "content": [
      { "type": "tool_result", "tool_use_id": "toolu_01", "content": [
        { "type": "text", "text": "18 C, clear" }
      ] }
    ]}
  ],
  "tools": [
    { "name": "get_weather", "description": "Current weather for a city",
      "input_schema": { "type": "object",
        "properties": { "city": { "type": "string" } },
        "required": ["city"] } }
  ],
  "tool_choice": { "mode": "auto" },
  "params": { "temperature": 0.7, "max_tokens": 1024 }
}
```

A response:

```json
{
  "specVersion": "0.1.0",
  "id": "msg_017Y2hvcv",
  "model": "claude-sonnet-4-5",
  "content": [
    { "type": "text", "text": "It is 18 C and clear in Paris." }
  ],
  "stop_reason": "end_turn",
  "usage": { "input_tokens": 120, "output_tokens": 12 }
}
```

An event stream for the same response (illustrative chunking):

```json
{
  "specVersion": "0.1.0",
  "events": [
    { "type": "message_start", "id": "msg_017Y2hvcv", "model": "claude-sonnet-4-5" },
    { "type": "content_block_start", "index": 0,
      "block": { "type": "text", "text": "" } },
    { "type": "content_block_delta", "index": 0,
      "delta": { "type": "text_delta", "text": "It is 18 C" } },
    { "type": "content_block_delta", "index": 0,
      "delta": { "type": "text_delta", "text": " and clear in Paris." } },
    { "type": "content_block_stop", "index": 0 },
    { "type": "message_delta", "stop_reason": "end_turn",
      "usage": { "input_tokens": 120, "output_tokens": 12 } },
    { "type": "message_done" }
  ]
}
```
