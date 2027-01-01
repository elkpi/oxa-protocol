# 20 — Streaming Semantics

Status: normative. The current spec version is declared in [README.md](README.md).

规范 2.2 的 Responses custom 输入流式扩展见 [13 §4](13-custom-tools.md#4-流式--n-c-4)。
该扩展复用 M7 缓存模型，使用独立的 custom_tool_input_delta，而非 input_json_delta；
旧版关于其他非 function 工具不支持的规则不再适用于已建模的 custom 调用。

规范 2.3 的 Apply Patch 原子项流式规则见 [14](14-apply-patch.md#4-原子项流式--n-ap-4)：
专用调用/结果在 output_item.done 后发 start/stop，不接受 Delta；不新增专用 wire delta 事件。

规范 2.3.1 的 Chat Completions 原生 custom 流式及 Anthropic Messages 结构化包装流式规则见
[10](10-mapping-openai-chat-completions.md)、[12](12-mapping-anthropic-messages.md) 与 [13 §5](13-custom-tools.md#5-跨协议支持与目标映射--n-c-5)。

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "MAY", and "OPTIONAL" in this
document are to be interpreted as described in RFC 2119 and RFC 8174 when,
and only when, they appear in all capitals, as shown here.

## 1. Scope

This document defines the common semantics for **parsed provider event
objects** and the face-to-IR streaming converters. It applies to the M6
text-stream profile of OpenAI Chat Completions (CC), OpenAI Responses (RE),
and Anthropic Messages (AN). The IR event types, JSON form, and invariants
are defined by [01](01-intermediate-representation.md), especially INV-1 and
INV-5 through INV-8; loss records are defined by [02](02-loss-policy.md).

This is not a replacement wire snapshot. The non-streaming snapshots and
field mappings remain in [10](10-mapping-openai-chat-completions.md),
[11](11-mapping-openai-responses.md), and
[12](12-mapping-anthropic-messages.md). A provider-specific streaming adapter
MUST first decode its native payload into that face's typed event object, then
apply this document's mapping. It MUST NOT treat a raw SSE byte stream as an
IR event stream.

The M6 profile supports assistant text output only. Streaming tool arguments,
`input_json_delta`, function-call output items, and tool-call aggregation are
defined by the M7 profile (§10). M6 does not loosen the IR type system in
order to represent those semantics.

## 2. Shared stream contract

### 2.1 Event-object interface

A face → IR decoder accepts one typed native event at a time with `Feed` and
returns zero or more completed IR events. An IR → face encoder accepts one IR
event at a time with `Apply` and returns zero or more typed native events plus
losses. The public API names in the Go reference are illustrative; every
implementation MUST expose equivalent incremental behavior.

A decoder's `Losses()` result is cumulative in source encounter order. It
MUST NOT inject loss records into the IR event sequence (N-S-4). A result may
be a snapshot or a lazily refreshed view: it reflects the history as of that
call and is refreshed by the next call. An incremental accessor
(`LossesSince()`, Go naming; every implementation exposes an equivalent) MUST
deliver every loss that became visible since the previous `Losses()` or
`LossesSince()` call exactly once, in cumulative source encounter order. Model
mapping at native message/response start and on emitted wire envelopes follows
[03](03-model-handling.md).

### 2.2 IR grammar and terminal completion — N-S-1

Every emitted or accepted IR stream MUST satisfy INV-5 exactly:

```text
message_start
( content_block_start content_block_delta* content_block_stop )*
message_delta
message_done
```

`MessageDelta` occurs once and carries the final stop reason and final usage;
`MessageDone` follows it immediately. A decoder MUST NOT invent a terminal
stop reason or usage value when the native terminal state is absent. An
encoder MUST reject an IR event that is out of this order or that uses a
block/delta combination not allowed by [01, §5.2](01-intermediate-representation.md#52-delta).

The native terminal boundary is face-specific:

| Face | Native completion observation | IR terminal emission |
|------|-------------------------------|----------------------|
| CC | a `finish_reason` is seen; a usage-only chunk MAY follow | `Flush` emits any open block stop, then `MessageDelta` and `MessageDone` |
| RE | `response.completed`, `response.incomplete`, or `response.failed` | that terminal `Feed` call emits `MessageDelta` and `MessageDone`; `Flush` confirms it |
| AN | `message_delta` is followed by `message_stop` | the `message_stop` `Feed` call emits `MessageDelta` and `MessageDone`; `Flush` confirms it |

`Flush` MUST be called exactly once after the native stream ends. A second
`Flush`, a feed after flush, or a native stream that ends without its
face-specific terminal condition is a structural error. A decoder that rejects
a terminal event — for example because its usage payload fails validation —
MUST NOT emit or commit terminal state or its losses, so the caller can retry
that terminal event. An encoder MUST likewise validate a terminal
`MessageDelta` before emitting or committing any event derived from it,
including output-item close events, so a rejected terminal event leaves no
partial output; a terminal stop reason or usage value without an equivalent
is part of that validation. For CC, final usage may arrive before or with the finish
chunk; the last observed usage is final. Absent final usage is the zero
`Usage` envelope default and records no loss.

An explicit response entry may carry the non-document `Terminal` of
[01](01-intermediate-representation.md) §4.1. In a stream it rides on the
final `MessageDelta`, adds no event, and `MessageDone` never repeats it. A
decoder not opened for companions leaves it absent, so an encoder without
the matching option sees exactly the old stream. An encoder MUST verify
that a `requires_action` companion is backed by a retained tool call before
writing a terminal event; otherwise it refuses under
[02](02-loss-policy.md) §4.2. A permanently refused terminal consumes the
final `MessageDelta`, and `MessageDone` closes the stream without a native
terminal; a structurally rejected terminal leaves the stream position
unchanged for retry. A native stream that ends early remains the `Flush`
structural error above and is neither a terminal success nor a failure.

### 2.3 Index ownership and compaction — N-S-2

IR block indexes are owned by the IR, not by a provider. Every emitted IR
`ContentBlockStart` MUST receive the next contiguous index starting at zero;
its `ContentBlockDelta` and `ContentBlockStop` MUST reuse that same index
(INV-6).

A native index MAY instead identify an output item, content part, or native
block lifecycle. Decoders MUST retain native indexes and identifiers long
enough to validate native ordering and match descendants, but MUST NOT leak a
skipped native unit's index into the emitted IR stream. Thus, if native block
0 is unsupported and dropped while native block 1 is retained, the retained
IR block has index 0. If a retained second native block follows it, that IR
block has index 1.

An encoder receiving an IR stream MUST validate INV-6 before assigning native
indexes. It MAY use a face-specific synthesized native index or item ID only
where the native protocol lacks an IR field; generated envelope values are
exempt from losses.

### 2.4 Structural errors and loss containment — N-S-3

The following are structural errors, rather than losses: a nil required event
or payload; duplicate start/terminal events; a known lifecycle event before
native start or after terminal completion; nested native lifecycle units; a
native lifecycle unit that remains unclosed at a boundary where its face
requires closure; mismatched native indexes or item identifiers; and any IR
input that violates N-S-1 or N-S-2. A CC `finish_reason` is not such a
boundary: its single flattened text block remains open until `Flush` closes
it under N-S-5.

An unsupported native semantic is not an error. A decoder MUST record an
`unsupported-semantic` loss for the unsupported native unit or unknown event
and otherwise preserve the surrounding valid lifecycle. If the unsupported
unit has a native start/delta/stop or item/part lifecycle, its matching
native descendants and completion events MUST be absorbed without recording
duplicate losses. Their native identities and indexes still MUST be checked.
A descendant whose supplied identity or relevant index does not match the
active lifecycle is structural.

This rule applies per unsupported unit, not globally: two distinct unsupported
items or blocks produce two losses. An unknown standalone event whose native
protocol gives no unit identity produces one loss per event. Losses remain
outside the IR stream as required by [02, §5](02-loss-policy.md#5-streaming).

### 2.5 Text profile and wire JSON — N-S-4

M6 emits and accepts `TextBlock` / `TextDelta` only. An M6 encoder MUST
reject `ToolUseBlock`, `InputJSONDelta`, and other non-text stream forms as
outside the profile; M6 decoders report the corresponding unsupported native
semantics as losses and keep the valid text lifecycle intact.

Typed native event JSON MUST preserve each protocol-required zero index. In
particular, an index value of `0` MUST be serialized whenever a native event
requires that index; `omitempty`-style omission is not valid for such an
event. Index properties MUST NOT be added to native event types that do not
use them. Protocol envelope defaults have their native form: AN
`message_start` renders `stop_reason: null`, while RE and CC use their own
response/chunk envelopes. Optional native sequence numbers are envelope data
and have no IR equivalent.

### 2.6 Signature binding collection

An opted-in decoder exposes a snapshot of bindings for closed blocks in IR
order (spec/01 §3.10). Observe only successful event batches, including
buffered calls delivered by `Flush`. Use the emitted IR index after dropped
blocks, the complete call input and the nonempty start signature, otherwise
the signature delta. Publish at `content_block_stop` only. An open block,
failed feed or unowned delta contributes no binding. This changes neither
INV-5/6 nor timing, losses, events or terminal facts.

## 3. Chat Completions profile — N-S-5

CC chunks describe one flattened assistant text channel, not native content
block lifecycles. M6 therefore has a single-text-block profile:

1. The first choice-bearing chunk's first choice element (`choices[0]`)
   emits `MessageStart` and
   `ContentBlockStart{index: 0, TextBlock{Text: ""}}`. A usage-only chunk
   with no choices does not start the IR stream.
2. Each `choices[0].delta.content` value emits a `TextDelta` on index 0.
3. `choices[0].finish_reason` supplies the final stop reason but emits no IR
   terminal event until `Flush`.
4. `Flush` emits `ContentBlockStop{index: 0}`, `MessageDelta`, and
   `MessageDone` after a finish reason is present.

Only the first choice element participates in M6; additional choice elements,
repeated chunk metadata, and chunk log-probability data are envelope data.
Typed payload decoding MUST select `choices[0]` before decoding, so a
malformed payload in another choice element cannot fail the conversion.
Envelope members are recognized only by their exact lowercase names: the
chunk's `id` / `object` / `created` / `model` / `choices` / `usage`, a choice's
`index` / `delta` / `finish_reason`, a delta's `role` / `content` /
`reasoning_content` / `tool_calls`, a tool call's `index` / `id` / `type` /
`function` / `custom` / `extra_content`, and the usage members
`prompt_tokens` / `completion_tokens` / `total_tokens` /
`prompt_tokens_details.cached_tokens` /
`completion_tokens_details.reasoning_tokens`. A case-variant member is an
unrecognized member: it records one `unmapped-field` loss and never
participates in typed decoding, so a malformed payload inside it cannot fail
the conversion. A chunk that repeats any object member name is a structural
error.
`delta.role` is envelope metadata as well: the opening choice-bearing chunk
establishes the stream role (empty when it omits `role`). A later non-empty
`delta.role` equal to that established role is redundant and MUST be tolerated
without a loss; any other non-empty `delta.role` after stream start—including the
first one seen when the opening chunk omitted `role`—is a genuinely conflicting
role and remains structural. A missing finish reason at `Flush` is structural.

The inverse encoder emits an assistant-role chunk for `MessageStart`; consumes
the one text block's start/stop without native events; emits a CC content
chunk for every `TextDelta`; and emits a finish/usage chunk for
`MessageDelta`. `MessageDone` emits no chunk. A valid general IR stream with
multiple text blocks is outside this flattened CC M6 profile and MUST be
rejected by this encoder rather than given fictitious native boundaries.

CC finish mapping follows [10, §4](10-mapping-openai-chat-completions.md#4-response-field-mapping): `stop` → `end_turn`, `length` → `max_tokens`,
`content_filter` → `refusal`, and `tool_calls` → `tool_use`. An unknown
native finish value maps to `other` with an `unmapped-value` loss. Encoding
IR `stop_sequence` as `finish_reason: "stop"` records an `unmapped-value`
loss because CC does not identify the matched sequence.

A CC `delta.tool_calls` payload is a structural error; it violates the M6
text-only profile and the encoder rules in this document. M7 defines tool
call aggregation (N-S-10).

## 4. Responses profile — N-S-6

RE distinguishes native output-item lifecycle from content-part lifecycle.
Only an assistant `message` output item with `output_text` parts is supported
in M6. **Content parts, not output items, define IR block boundaries.**

The supported native sequence is:

```text
response.created
response.output_item.added
( response.content_part.added
  response.output_text.delta*
  response.output_text.done
  response.content_part.done )*
response.output_item.done
response.completed | response.incomplete | response.failed
```

`response.created` emits `MessageStart`. `output_item.added` and
`output_item.done` open and close native item state but emit no IR block
event. An `output_text` `content_part.added` emits `ContentBlockStart`, each
`output_text.delta` emits `TextDelta`, and `content_part.done` emits the
matching `ContentBlockStop`; `output_text.done` validates the native
lifecycle but emits no IR event.

`output_index` is contiguous across native items and `content_index` is
contiguous within one item, beginning at zero in each scope. Neither is an IR
index. A retained part receives the next stream-wide IR block index under
N-S-2, even when a later native item restarts `content_index` at zero.

A non-message item or non-text part records one `unsupported-semantic` loss.
Its matching descendants and done events are absorbed according to N-S-3, so
that later supported items and parts can continue. Function-call argument
events are M7 semantics, not text deltas.

A terminal response may repeat only some streamed items, so a terminal
`response.output` entry is matched to its streamed item by the pair of native
id and type, not by array position, and a snapshot part by the recorded
content index and native type. A match requires a non-empty id whose `(id,
type)` pair occurs exactly once among streamed items and exactly once in that
snapshot. An identity that is missing, empty, duplicated on either side, or
otherwise ambiguous is not absorbed: that snapshot member is audited normally.
Absorption covers only that matched unit's own payload, so a later supported
part and a root-level event extension keep their own losses. A reasoning
summary part of type `summary_text` or `output_text` is decoded as thinking
text (any initial `part.Text` becomes the `ThinkingBlock.Thinking` start
text); any other type is one `unsupported-semantic` loss. A skipped reasoning
summary part keeps the `output[i].summary[j]` loss path, is ordered through
the event's `part` member, and MUST receive `reasoning_summary_part.done` —
not another part kind's done event — before another part starts or the item
closes. A reasoning `output_item.done` that carried no summary part, no
reasoning content part, and no `encrypted_content` records one
`unsupported-semantic` loss at `output[i]`, field `type`, with the same
detail as the non-streaming response (spec/11 N-R-13). A skipped summary or
content part already has its own loss and does not add this one.

Since 4.2.0 a reasoning item also carries `content[]` reasoning_text parts
through the generic content-part lifecycle:

```text
response.content_part.added (part.type = reasoning_text)
response.reasoning_text.delta*
response.reasoning_text.done
response.content_part.done
```

The reasoning `summary[]` and `content[]` arrays have independent
`content_index` sequences, each starting at zero. A `reasoning_text`
`content_part.added` emits `ContentBlockStart` with
`ThinkingBlock{Thinking: part.Text, Kind: "reasoning_text"}` (preserving any initial part text); each
`response.reasoning_text.delta` emits `ThinkingDelta`; `reasoning_text.done`
marks the part text complete; and `content_part.done` emits the matching
`ContentBlockStop`. An unknown reasoning content part type records one
`unsupported-semantic` loss at `output[i].content[j]` with field `type`,
keeps the `content[j]` source path, and is absorbed through its matching
`content_part.done`, `output_item.done`, and terminal response snapshot
without a second loss. Events for a skipped part or skipped item validate the
open member and index and emit no IR event. The decoder accumulates the text
of each delivered recognized reasoning part (its initial `part.Text` plus its
deltas). For a delivered recognized reasoning part,
`response.reasoning_summary_text.done` and `response.reasoning_text.done` MUST
carry `text` equal to that accumulated text, and the `part` snapshot on
`reasoning_summary_part.done` and `content_part.done` MUST carry the same
`part.Text`; any mismatch is a structural error. `output_item.done` and terminal snapshots repeat reasoning content
without re-emitting text that was already delivered as deltas: each snapshot
part is matched to the delivered part at the same member and array index. If
that index was delivered as a recognized reasoning part, the snapshot part
MUST have a recognized type for the member and `text` equal to the accumulated
streamed text; a type or text mismatch is a structural error. If that index
was delivered as a skipped part, the snapshot member already has its own loss
and adds no second part loss. A reasoning summary or content part that appears
in `output_item.done` or a matched terminal snapshot at an index not delivered
by the stream records one `unsupported-semantic` loss at
`output[i].summary[j]` or `output[i].content[j]` (terminal:
`response.output[i].summary[j]` or `response.output[i].content[j]`) with
field `type` and is not emitted as IR; its children are covered by that
whole-part loss. A terminal snapshot repeating a snapshot-only part already
reported on `output_item.done` records no second loss. The snapshot-only loss
detail is `Responses reasoning summary part appears only in the output item
snapshot and is not decoded from the stream`, with `summary` replaced by
`content` for reasoning content and `output item snapshot` replaced by
`terminal response snapshot` at the terminal event.

Message item phases are carried on `output_item.added` and validated on
`output_item.done` and terminal snapshots (spec/11 N-R-13a). A recognized
phase value (`commentary` or `final_answer`) on an assistant message item
attaches to every `ContentBlockStart` `TextBlock` of that item; absent or
`null` means no phase with no loss; an unknown string records one
`unmapped-value` loss per item at `output[i].phase` (repeated in `done` and
terminal snapshots without a second loss) and leaves the block phase empty.
Once a recognized phase is established, a later `output_item.done` or
terminal snapshot that omits the phase (`null` or absent) or carries a
different recognized phase is a structural error. If a recognized phase
first appears on `output_item.done` after content blocks were already
emitted, it cannot be attached retroactively and records one
`unsupported-semantic` loss at `output[i].phase`; this late-phase loss is
separate from any earlier unknown-value loss for the same item. A terminal
snapshot phase is checked the same way against the matched streamed item,
does not repeat a loss already recorded on `done`, and uses the source path
`response.output[i].phase` when first observed there. A non-`message` item
carrying `phase`, or an unknown member inside a phase object, remains subject
to the ordinary raw-field audit.

A terminal RE event uses the non-stream response status policy
([11, §4](11-mapping-openai-responses.md#4-response-field-mapping)) with no
M6 tool-use completion. Its terminal `Response.usage` becomes final IR usage,
including the cache-write members defined by spec/11 N-R-13b; the same
validation and loss rules apply as in the non-streaming response. `completed`
therefore maps to `end_turn` in this profile; `incomplete` with
`max_output_tokens` maps to `max_tokens`; other incomplete or failed states
follow the established `other` plus loss policy. Those terminal losses are
rooted at the event's `response` member (for example `response.error`), since
the streaming source document nests the response object.

The inverse encoder emits `response.created` at `MessageStart`. The first
text block start emits both a synthesized assistant
`response.output_item.added` and `response.content_part.added`; later text
blocks emit only another content-part start on that item. A block stop emits
`response.output_text.done` followed by `response.content_part.done`, with
accumulated native text. `MessageDelta` emits `response.output_item.done` if
an item was opened, then the terminal response event; `MessageDone` emits no
native event.

The encoder splits message items when consecutive text blocks carry different
`TextBlock.Phase` values: the previous message item emits
`response.output_item.done`, and a new message item is opened with the new
phase on `response.output_item.added`; both lifecycle snapshots and the
terminal `response.output` entries carry the phase. An invalid non-empty phase
is a structural error. A reasoning item encodes `ThinkingBlock{Kind:
"reasoning_text"}` via `response.content_part.added` (`part.type =
reasoning_text`), `response.reasoning_text.delta`,
`response.reasoning_text.done`, and `response.content_part.done`, with
independent summary/content counters and both `summary[]` and `content[]` on
the completed item and terminal snapshot; summary blocks continue to use the
`reasoning_summary_*` lifecycle. Terminal usage uses the same cache-write
codec as the non-streaming encoder.

On encode, `end_turn` and `tool_use` render `response.completed`,
`max_tokens` renders `response.incomplete` with reason `max_output_tokens`,
`refusal` renders `response.failed` with error code `refusal`, and
`stop_sequence` renders `response.completed` plus an `unmapped-value` loss
for the unrepresentable matched sequence. The `tool_use` terminal rendering
does not establish M6 tool streaming; decoding it remains subject to the
text-only terminal rule above.

## 5. Anthropic Messages profile — N-S-7

AN provides native content-block lifecycle events. The M6 supported sequence
is:

```text
message_start
( content_block_start(text)
  content_block_delta(text_delta)*
  content_block_stop )*
message_delta
message_stop
```

`message_start` emits `MessageStart`; a supported text block start, delta,
and stop emit their corresponding IR block events; `message_delta` buffers
the stop reason and final usage; and `message_stop` emits `MessageDelta` then
`MessageDone`. The subsequent `Flush` only confirms completion and emits no
additional IR events.

AN native block indexes validate its native lifecycle, but emitted block
indexes follow N-S-2. An unsupported AN block at native index 0 is absorbed
through its native stop, and a following supported native text block at index
1 emits IR block index 0. No next native block, `message_delta`, or
`message_stop` may arrive before an open skipped native block receives its
stop event.

A non-text content block produces one `unsupported-semantic` loss and is
absorbed as a native lifecycle unit. An unknown event type or unknown delta
type produces one `unsupported-semantic` loss without changing valid state.
`input_json_delta` is specifically deferred to M7.

The inverse encoder is near-identity: each M6 IR event emits the corresponding
AN event — `MessageStart` → `message_start`, content-block events → their
named counterparts, `MessageDelta` → `message_delta`, and `MessageDone` →
`message_stop`. The encoder preserves contiguous IR indexes as AN wire
indexes. AN stop reasons map directly for `end_turn`, `max_tokens`,
`stop_sequence`, `tool_use`, and `refusal`; unknown values are structural.
`stop_sequence` is emitted only when its IR stop reason is `stop_sequence`,
as required by [01, §4.1](01-intermediate-representation.md#41-response).

When `message_delta` carries `delta.stop_details.resumption`, the decoder
reads the resumption object and attaches it to the `MessageDelta` emitted on
`message_stop` (spec/01 §4.1, spec/12 N-AN-25). The object follows the same
structural rules as the non-streaming response: a non-object, a missing or
non-string `type`, or a non-string `token` is a structural error; an unknown
`type` is preserved with one `unmapped-value` loss at
`delta.stop_details.resumption.type`. A `delta.stop_details` object without
`resumption` keeps the existing one `unmapped-field` loss at
`delta.stop_details`. The encoder writes a `MessageDelta.Resumption` back to
`message_delta.delta.stop_details` as `{"type": <wire stop reason>,
"resumption": {...}}`; a missing resumption emits no `stop_details`. A
non-Anthropic stream encoder encountering `MessageDelta.Resumption` omits it
and records one `unsupported-semantic` loss at `stop_details.resumption`,
field `resumption`, with detail `Anthropic resumption token has no equivalent
on the target face`.

## 5a. Google Gemini profile — N-S-12

Gemini streaming is a sequence of parsed `GenerateContentResponse` chunks.
The decoder emits `message_start` on the first chunk from `responseId` and
`modelVersion`; later chunks must repeat the same values. Consecutive text
parts coalesce into one `TextBlock`, `thought: true` parts into one
`ThinkingBlock`, and an empty text part without a signature is a no-op.

A `thoughtSignature` belongs to the part that carries it. A classic
`functionCall` arrives complete and is buffered until the retained candidate's
`finishReason`, then replayed between `content_block_start` and
`content_block_stop`. `partialArgs`/`willContinue` report one
`unsupported-semantic` loss per call and absorb that call's remaining chunks.
`usageMetadata` is cumulative and the last value wins.

`MessageDelta` and `MessageDone` are emitted when the retained candidate
carries `finishReason`; `Flush` only confirms, and a stream that reaches
`Flush` without a terminal condition is a structural error. A chunk whose only
content is `promptFeedback.blockReason` terminates as `refusal` and reports
one `degraded` loss. Repeated field losses report once per field per stream:
occurrences whose deduplicated path (every array index replaced by `[]`),
field name, and reason coincide are absorbed. The decoder is transactional per
chunk: a rejected chunk commits no state, events, or losses, so the caller can
retry that chunk or continue from the prior state.

The encoder emits no chunk for `MessageStart`. Each text or thinking delta
emits one chunk holding that part; a tool block emits one completed
`functionCall` chunk at `content_block_stop`; `MessageDelta` emits the
terminal chunk with `finishReason` and `usageMetadata`. Every chunk carries
`responseId` and `modelVersion`.

## 6. SSE boundary — N-S-8

SSE is a byte framing layer, not a fourth protocol face. The optional
`go/sse` reference adapter reads and writes opaque frames with `event` and
`data` fields; it has no JSON, model, loss, or IR knowledge. Its adapter
contract is:

- LF, CRLF, and mixed line endings are accepted;
- multiple `data:` lines join with `\n`;
- comments and unknown SSE fields are ignored;
- a trailing frame started by an `event` or `data` field dispatches on clean EOF; and
- literal data `[DONE]` is ordinary opaque data, not a library sentinel.

A provider integration MAY pair an SSE frame decoder with a provider JSON
decoder, but it MUST report framing errors at the SSE layer and protocol/event
errors at the face layer. It MUST NOT convert SSE frames directly into IR
without provider-specific JSON decoding.

## 7. Stream equivalence and vectors — N-S-9

IR event streams compare as the total, element-wise sequence required by
INV-8. Native streams do not require byte-for-byte round trips: provider
chunk boundaries, synthesized envelope fields, and native lifecycle detail
may differ after an IR round trip. Conformance vectors MUST assert the
ordered IR event sequence and its separate ordered loss list; any native
output comparison MUST use the face-specific typed event shape.

Text fragments are preserved in their received order. This does not authorize
re-parsing or re-serializing tool argument fragments: when M7 admits those
fragments, INV-1 exact string preservation applies.

## 8. Normalization rules

Each rule has a stable ID usable as a streaming vector tag.

| ID | Rule |
|----|------|
| N-S-1 | IR stream grammar and face-specific terminal/Flush behavior |
| N-S-2 | emitted IR index ownership, native lifecycle validation, and compact indexes after skipped units |
| N-S-3 | structural errors, loss containment, and skip-and-absorb behavior |
| N-S-4 | M6 text-only profile and typed native JSON/envelope rendering |
| N-S-5 | Chat Completions flattened text stream mapping |
| N-S-6 | Responses item/part lifecycle and terminal mapping |
| N-S-7 | Anthropic Messages block lifecycle and terminal mapping |
| N-S-8 | SSE framing boundary |
| N-S-9 | stream comparison and vector expectations |
| N-S-10 | M7 streaming tool-argument aggregation |
| N-S-11 | M9 streaming reasoning profile |
| N-S-12 | Google Gemini chunk profile, terminal and Flush behavior |
| N-S-13 | explicit web citation streaming companion and target projection boundary |

## 9. Loss catalog

| Source construct | Direction | Required result |
|------------------|-----------|-----------------|
| unknown standalone native event | face → IR | one `unsupported-semantic` loss per event; valid state unchanged |
| unrecognized non-exempt property on a recognized native event object | face → IR | one `unmapped-field` loss per property, rooted at the event payload; recognized lifecycle state remains valid and the loss is not an IR event |
| unsupported native block/item/part | face → IR | one `unsupported-semantic` loss per native unit; matching descendants/done events absorbed |
| non-function tool call | CC → IR | one `unsupported-semantic` loss; descendants absorbed |
| RE `function_call_output` item | RE → IR | one `unsupported-semantic` loss; descendants absorbed |
| RE `web_search_call` item | RE → IR | since 2.5.2, `output_item.done` emits the non-streaming `WebSearchCallBlock` as start/stop with no deltas (N-R-16). The item's progress events (`response.web_search_call.in_progress`, `.searching`, `.completed`) are not decoded: each records one `unsupported-semantic` loss and leaves valid state unchanged |
| RE `compaction` item | RE → IR | since 3.3.0, `output_item.done` emits the non-streaming `CompactionItemBlock` as start/stop with no deltas (N-R-22). `output_item.added` emits nothing. A delta on the block is a structural error. The ciphertext MUST NOT appear in a loss detail |
| IR `compaction_item` block | IR → RE | emit `output_item.added` and `output_item.done` for the same item; an empty `id` renders as `cmp_abc123` |
| IR `web_search_call` block | IR → RE | emit the `web_search_call` item |
| IR `web_search_call` block | IR → CC or AN | omit block with one `unsupported-semantic` loss, consume its stop and preserve lifecycle/index ordering |
| IR `compaction_item` block | IR → CC, AN, Gemini, or Interactions | omit block with one `unsupported-semantic` loss at the block, field `type`, detail `Responses compaction item cannot be represented on the target face`; consume its stop, keep native wire indexes contiguous, and never place the ciphertext in the loss |
| IR `server_tool_use`, `web_search_tool_result` blocks | IR → CC or AN | omit each block with one `unsupported-semantic` loss at the block, field `type`, detail `Anthropic web_search history cannot be represented on the target face`; consume the stop, keep Anthropic wire indexes contiguous, and never place result ciphertext in the loss |
| IR `encrypted_content` block | IR → RE | since 2.5.2, attach to the still-open reasoning item and emit it on that item's `output_item.done` (N-R-13); a standalone ciphertext opens a new reasoning item with an empty summary. Deltas on the block are a structural error |
| IR `encrypted_content` block | IR → CC or AN | omit block with one `unsupported-semantic` loss, consume its stop and preserve lifecycle/index ordering; the ciphertext MUST NOT appear in the loss detail |
| AN `server_tool_use`, provider-hosted tool | AN → IR | one `unsupported-semantic` loss per unit; descendants absorbed. The non-streaming same-face history is defined by spec/12 N-AN-23 |
| unknown native stop value | face → IR | mapping-document `unmapped-value` loss and IR `other`, where the face status policy permits it |
| IR `stop_sequence` for CC or RE | IR → face | native completed/stop form plus `unmapped-value` loss for matched-sequence identity |
| malformed lifecycle or IR grammar | both | structural error, never a loss |
| IR `text`, `tool_use`, or `thinking` block carrying `signature` on `content_block_start` | IR → CC, RE, or AN | since 3.4.0, render the block normally and record one `unmapped-field` loss at `events[e].block`, field `signature`; `e` is the 0-based event ordinal. Since 3.7.0 the CC exception: with Gemini-compatible output enabled (spec/10 N-CC-18) a `tool_use` signature is rendered as `extra_content.google.thought_signature` with NO loss; by default (option off) it is omitted with the loss, and text and thinking signatures always keep the loss |
| `signature_delta` on an open `text`, `tool_use`, or `thinking` block | IR → CC, RE, or AN | since 3.4.0, consume the delta, emit no native event, and record one `unmapped-field` loss at `events[e].delta`, field `signature`, unless the block's start already reported one; a block reports at most once; the signature MUST NOT appear in the loss detail. Since 3.7.0 the CC exception: with Gemini-compatible output enabled, on a `tool_use` block the delta is absorbed when the block start carried a signature, otherwise rendered as `extra_content.google.thought_signature` with no loss; by default it is omitted with one loss (spec/10 N-CC-18) |

## 10. M7 tool-argument profile — N-S-10

The M7 profile extends the text-only stream contract with complete support
for streamed function-tool input across all three faces. It uses the
already-defined IR types `ToolUseBlock`, `InputJSONDelta`, and
`MessageDone`; it does not loosen INV-1 or any other IR invariant.

### 10.1 Shared aggregation rules — N-S-10

A decoder MUST buffer each native function-tool unit until its native
closure. A decoder MUST replay `ContentBlockStart`, all
`InputJSONDelta` fragments, and `ContentBlockStop` together only after
that closure. The `ToolUseBlock` input string MUST equal the exact
concatenation of its fragments. A decoder MUST preserve empty fragments
and MUST NOT parse the payload as JSON. A native lifecycle or identity
disagreement is a structural error; an unsupported native unit is one
`unsupported-semantic` loss plus descendant absorption.

Descendant absorption persists across the chunks of one native unit: once a
tool-call slot has been reported as unsupported (non-streaming and streaming
alike), the raw JSON audit MUST NOT report additional unmapped-field losses for
properties inside that slot's other entries in the same chunk or in later
deltas of the same native index. Unknown members on other tool-call entries
still report their own losses, and the dropped unit keeps its single loss at
its first-reported path. Within the chunk that reports the drop, absorption
also covers losses already recorded for earlier entries of that same slot; the
unit's single loss is the one reported at the dropping entry.

A supported `type` binds the slot to its function or custom variant even when
its payload has not arrived. An omitted `type` is not itself a loss. Only an
unbound slot infers the variant from data: an object-valued `custom` selects
custom, otherwise `function` data selects function. A subsequent explicit
supported `type` that disagrees with the bound variant is a structural error.
The decoder and raw JSON audit both use the bound variant on later deltas. The
decoder ignores data for the other variant, and the audit reports that data as
an unrecognized member. Closure requires a non-empty `id` and name.

An entry with a present `type` whose decoded value is neither `function` nor
`custom` drops the tool unit and reports one `unsupported-semantic` loss.
Before validating payload fields, the decoder selects the bound variant or
drops the unit. It skips malformed payload members on discarded slots, including
continuations, and audits fields belonging to the other variant without
validating their values. An explicit `type: null` is invalid. Each entry must
carry a non-negative integer native index that refers to an existing tool or
the next consecutive slot. The decoder validates the original index and `id`
before dropping the unit. A slot whose wire `id` changes
between two non-empty values is a structural error. An empty or null `id`
never establishes an identity. Null `function` and `custom` payload placeholders
do not bind a variant or contribute fragments.
A wire `id` that is present and neither a string nor null is a structural
error; null and the empty string remain placeholders.

Face-specific closure boundaries:

- CC: `Flush` after `finish_reason` is observed.
- RE: `response.output_item.done`.
- AN: `content_block_stop`.

CC index ordering / interleaving: native `tool_calls[].index` values may
interleave in chunk encounter order; the decoder replays retained calls
in increasing index order at `Flush`. RE argument-done is optional for
acceptance but serves as a validation event when present. AN allows a
no-delta fallback: if no `input_json_delta` is supplied, the native
`input` at block start becomes the final input via one synthetic
`InputJSONDelta`.

Encoder synthesis / validation rules: the CC encoder normalizes text
before tool calls and emits one `degraded` loss when a tool block is
followed by a text block in IR; it synthesizes a full-arguments delta
when no input delta was supplied for a retained call. The RE encoder
opens one synthesized `function_call` item per `ToolUseBlock`,
synthesizes one full-arguments `response.function_call_arguments.delta`
when no argument deltas were supplied for that block, and emits
`response.function_call_arguments.done` on block stop. The AN encoder
emits a canonical streaming placeholder
`input: {}` at `content_block_start(type:"tool_use")` and synthesizes a
full input-json delta when no delta was supplied.

### 10.2 Loss catalog additions — N-S-10

Existing M6 losses for CC `delta.tool_calls`, RE function-call argument
streams, and AN `input_json_delta` are replaced by full conversion rules.
`function_call_output` streaming and other non-function tool semantics
remain unsupported and record one `unsupported-semantic` loss per native
unit with descendant absorption.

## 11. M9 reasoning profile — N-S-11

The M9 profile extends the stream contract with complete support for
streamed reasoning content across all three faces. It uses the IR types
`ThinkingBlock`, `ThinkingDelta`, and `SignatureDelta` (spec/01).

### 11.1 Shared streaming reasoning rules — N-S-11

An IR event stream carrying reasoning content MUST satisfy INV-5 and the
delta correspondence of [01, §5.2](01-intermediate-representation.md#52-delta):
a `ThinkingBlock` admits zero or more `ThinkingDelta`s followed by at most
one `SignatureDelta`, closed by `ContentBlockStop`.

A `ThinkingBlock` signature follows the part-level rule of §9: a signature on
`content_block_start` records one `unmapped-field` loss at `events[e].block`,
field `signature`; otherwise the first `SignatureDelta` records one at
`events[e].delta`, field `signature`; `e` is the 0-based event ordinal, a block
reports at most once, and the signature never appears in the loss detail. This
applies to CC and RE; AN carries both carriers natively (N-AN-11).

Face-specific stream behaviors:

- **CC (N-CC-12)**: chunks with `delta.reasoning_content` emit `ThinkingDelta`s
  under an open `ThinkingBlock`. When a stream transitions from reasoning to text,
  the `ThinkingBlock` closes and the `TextBlock` opens. The encoder emits
  `delta.reasoning_content` for `ThinkingDelta`s. A `ThinkingBlock` signature is
  handled under N-S-11.1: a signature on `content_block_start` records one
  `unmapped-field` loss at `events[e].block`, field `signature`; otherwise the
  first `SignatureDelta` records one at `events[e].delta`, field `signature`;
  `e` is the 0-based event ordinal and the signature never appears in the
  detail.
- **RE (N-R-13)**: `response.reasoning_summary_part.added` emits
  `ContentBlockStart` with `ThinkingBlock{Thinking: part.Text}` (preserving
  any initial part text); `response.reasoning_summary_text.delta` emits
  `ThinkingDelta`; `response.reasoning_summary_part.done` emits
  `ContentBlockStop`. Since 4.2.0 `response.content_part.added` with a
  `reasoning_text` part emits `ContentBlockStart` with
  `ThinkingBlock{Thinking: part.Text, Kind: "reasoning_text"}`;
  `response.reasoning_text.delta` emits
  `ThinkingDelta`; `response.reasoning_text.done` and
  `response.content_part.done` close the part, using an independent
  summary/content content-index counter. The inverse encoder synthesizes
  matching reasoning item/part events and carries both `summary[]` and
  `content[]` on snapshots; message item phases ride on
  `output_item.added/done` and terminal snapshots. A reasoning
  `response.output_item.done` with non-empty `encrypted_content` then emits
  `ContentBlockStart`/`ContentBlockStop` for an `EncryptedContentBlock` and no
  delta (since 2.5.2). The Responses encoder attaches that ciphertext to the
  still-open reasoning item. A `SignatureDelta` encoded to Responses records
  one `unmapped-field` loss with detail
  `Responses carries no signature delta in streaming reasoning`.
- **AN (N-AN-11)**: `content_block_start(type: "thinking")` emits
  `ContentBlockStart` with `ThinkingBlock{Thinking: content_block.thinking,
  Signature: content_block.signature}`, preserving a non-empty native start
  text (N-S-11.1a); `thinking_delta` emits `ThinkingDelta`; `signature_delta`
  emits `SignatureDelta`; `content_block_stop` emits `ContentBlockStop`. The
  inverse encoder maps 1:1, with a non-empty IR start text emitted as one
  leading `thinking_delta` immediately after the native start (N-S-11.1a).

### 11.1a Initial block text — N-S-11

A `ContentBlockStart` block's `TextBlock.Text` or `ThinkingBlock.Thinking` is
content already delivered at block start. It is independent of, and precedes,
any later deltas in the same block: the block's semantic text is the start text
followed by its delta fragments. An empty start text is the normal case and
carries no loss.

An encoder MUST preserve a non-empty start text in addition to later deltas,
using the face's native content carrier:

- **CC**: one leading `delta.content` chunk for a `TextBlock`, or one leading
  `delta.reasoning_content` chunk for a `ThinkingBlock`, before any delta
  chunks from the same block.
- **RE**: the `part.text` of the synthesized `response.content_part.added`
  (text) or reasoning part-added event.
- **AN**: a text block's start text remains on `content_block_start`; a
  thinking block emits one leading `thinking_delta` immediately after
  `content_block_start` when its start text is non-empty.
- **Gemini**: one `{text}` part chunk for a text block or one
  `{text, thought: true}` part chunk for a thinking block at the block start.
- **Interactions**: the first `step.delta` for the step, as already specified
  in [22](22-mapping-gemini-interactions.md).

A snapshot start text is not treated as a replacement for later deltas and is
never silently dropped because deltas exist.

### 11.2 Loss catalog additions — N-S-11

Existing losses for AN thinking blocks and RE reasoning items in streaming are
replaced by full conversion under M9. Unsupported reasoning forms
(provider signatures on CC encode, and `encrypted_content` on a face that cannot carry it) record losses per
N-CC-12, N-R-13, and N-AN-11.

### 11.3 Redacted thinking stream profile (规范 2.4.11)

Anthropic 流式响应中出现的 `content_block_start(type: "redacted_thinking")` 携带完整的 `data` 字符串，映射为 `ContentBlockStart` 且 `Block` 为 `RedactedThinkingBlock{Data: data}`。
- `RedactedThinkingBlock` 在流中不产生、不接受任何 delta；随后的 `content_block_stop` 直接映射为 `ContentBlockStop`。在此块生命周期内收到任何 delta 均属于结构错误（structural error）。
- 编码至 OpenAI 目标面（CC / RE）时：省略该块，并在遇到 `ContentBlockStart` 时记录一条 `unsupported-semantic` 损失（`path: "events[e].block"`, `field: "type"`, `detail: "anthropic encrypted thinking replay state; the target face cannot preserve this block"`）。编码器保持内部 IR 索引与原生输出索引的映射与单调递增，不生成原生事件，也不破坏后续有效块的流式语法。

### 11.4 Text citations stream profile (规范 2.4.11)

Anthropic 流式响应中的 `citations_delta` 映射为 `ContentBlockDelta` 且 `Delta` 为 `CitationDelta{Citation: TextCitation{Source: "anthropic", Value: ...}}`。
- `CitationDelta` 仅允许出现在已打开的 `TextBlock` 中，可与 `TextDelta` 依实际到达顺序交错出现。
- 流式聚合器将累积的 `TextDelta.text` 拼接为最终的 `TextBlock.Text`，并将所有 `CitationDelta.citation` 收集为最终的 `TextBlock.Citations`。
- 编码至 OpenAI 目标面（CC / RE）时：省略引文数据并照常转发 `TextDelta`；在打开该文本块并首次遇到引文（无论在 start 上预带还是在首个 `CitationDelta` 遇到）时记录恰好一条 `unsupported-semantic` 损失（`detail: "anthropic text citations; the target face cannot preserve source locations and replay metadata"`），同一块后续引文增量被吸收，不重复记录损失。
- 编码至 Anthropic 目标面时：若 IR 文本块或 `CitationDelta` 携带 `source: "openai"` 引用/注释，Anthropic 流式编码器省略该引文（或吸收 `CitationDelta`，不发射 `citations_delta` 原生事件），并在打开该文本块并首次遇到 `openai` 引文时记录恰好一条 `unsupported-semantic` 损失（`detail: "openai text annotations; the target face cannot preserve source locations and replay metadata"`），同一块后续增量被吸收，不重复记录损失。

### 11.5 Web citation streaming companion (explicit entries) — N-S-13

The default Gemini streaming decoder's citation behavior is unchanged and
produces no citation companion (the N-GM-60 repeated-loss key clarification
applies independently to all stream losses). With the explicit citations option (spec/18 N-GM-66), text deltas
continue to be forwarded in real time; the decoder accumulates the retained
candidate's grounding chunks, grounding supports, and citation sources across
chunks and processes them at the terminal chunk. Valid `WebCitation` entries
are attached to the final `MessageDelta` as non-document companion data
(spec/01 §4.3); no IR event is added, no closed block is reopened, and text is
not buffered while waiting for metadata. Invalid metadata and range citations
report the spec/18 N-GM-64/N-GM-65 losses (L31–L35). Rust exposes the same
companion through `StreamDecoder::with_citations()` / `citations()` and
consumes it through `StreamEncoder::apply_with_citations` /
`apply_with_companions`; its `MessageDelta` event carries no companion field. A target encoder projects
the companion only where its interface has a verified attachment position: a
non-streaming Responses response can attach `url_citation` annotations to its
output_text parts (spec/11 N-R-25); the Responses streaming encoder, whose
output_text parts are closed before `MessageDelta`, reports the N-R-25
streaming encoding-gap loss per citation instead of reopening a block. The
existing `CitationDelta` event and `TextBlock.Citations` IR document behavior
are unchanged. The shared stream golden vectors
`gemini.stream.grounding-web-citations-to-ir` and
`gemini.stream.grounding-web-citation-losses-to-ir` declare this companion in
their optional `expected_citations` vector field while leaving the IR event
JSON unchanged.

## 12. References

- [00 — Scope and Architecture](00-scope-and-architecture.md)
- [01 — Intermediate Representation](01-intermediate-representation.md)
- [02 — Loss Policy](02-loss-policy.md)
- [03 — Model Handling](03-model-handling.md)
- [10 — Mapping: OpenAI Chat Completions](10-mapping-openai-chat-completions.md)
- [11 — Mapping: OpenAI Responses](11-mapping-openai-responses.md)
- [12 — Mapping: Anthropic Messages](12-mapping-anthropic-messages.md)
- [vectors/README.md](../vectors/README.md)
- [go/sse](../go/sse)
