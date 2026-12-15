# 02 — Loss Policy

Status: normative. The current spec version is declared in [README.md](README.md).

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "MAY", and "OPTIONAL" in this
document are to be interpreted as described in RFC 2119 and RFC 8174 when,
and only when, they appear in all capitals, as shown here.

## 1. Why losses exist

The three faces do not express the same things. A conversion input can be
perfectly valid yet contain fields, values, or whole constructs that the
target dialect cannot represent. oxa's contract is: the conversion always
completes, and every fidelity cost is reported as a **loss record**.
Losses are first-class output, never silently dropped, and never turned
into failures (§4).

## 2. The Loss record

Defined structurally by [`spec/schema/loss.schema.json`](schema/loss.schema.json).

| Go field | JSON property | Type | Required | Notes |
|----------|---------------|------|----------|-------|
| `Path` | `path` | string | yes | dot/bracket path into the source payload; empty string denotes the payload root |
| `Field` | `field` | string | yes, non-empty | leaf field name (or value identifier) at `path` |
| `Reason` | `reason` | enum, §3 | yes | every loss MUST carry a reason code |
| `Detail` | `detail` | string | no | human-readable context; SHOULD name what was dropped or distorted |

Example: an Anthropic cache-control annotation that Chat Completions cannot
carry is reported as

```json
{
  "path": "messages[2].content[0].cache_control",
  "field": "cache_control",
  "reason": "unmapped-field",
  "detail": "no equivalent field in Chat Completions"
}
```

`path` is root-relative: object keys are joined by `.` (no leading dot),
array elements are addressed by zero-based index in brackets, as in
`messages[2].content[0].cache_control`. Losses MUST be reported in the
order the corresponding source constructs are encountered while decoding
the source document, so that loss lists are deterministic and comparable
in vectors.

## 3. Reason codes

| Code | Meaning |
|------|---------|
| `unmapped-field` | the source field has no representation in the target dialect; the field is dropped |
| `unmapped-standard-field` | the source field is a standard member of the face's own protocol that the IR does not model; the field is dropped. It lets a caller admit a member the protocol defines without keeping its own allowlist, while a member no protocol schema declares stays `unmapped-field` (§4.1) |
| `unmapped-value` | the field exists on both sides, but this specific value has no mapping (e.g. a stop reason native to one face, or an image media type the target cannot carry) |
| `unsupported-semantic` | a whole construct or combination the target dialect cannot express (e.g. a tool-choice mode the target lacks) |
| `degraded` | best-effort carry with known distortion: the data still flows to the output, distorted; reserved for this case and MUST NOT be used for drops |

## 4. Errors vs losses

An **error** means the conversion cannot proceed: the input is structurally
unparseable. Errors are allowed ONLY for:

1. **malformed JSON** — the payload is not valid JSON;
2. **type violations** — the JSON parses, but a known field violates the
   face's structural expectations (e.g. `messages` is not an array, `role`
   is not a string; the per-face expectations are pinned by documents
   10–12);
3. **broken stream invariants** — an inbound event stream violates INV-5
   or INV-6 of document [01](01-intermediate-representation.md).

Everything semantically unmappable is a loss, never an error. A conversion
that completes MUST produce a result plus a loss list; a conversion that
errors MUST NOT produce a partial result.

**Unrecognized fields.** The library MUST NOT fail on unrecognized fields,
and MUST NOT pass them through: the target APIs reject unknown fields
(both OpenAI and Anthropic error on unrecognized parameters), so
passthrough is impossible — an unrecognized source field would simply move
the failure downstream. Unrecognized fields are dropped and recorded with
reason `unmapped-field`. The type-violation rule above applies only to
known fields; the value of an unrecognized field is ignored entirely.

Exception: where a face mapping explicitly requires replay fidelity for a
recognized positional tool-change or compaction object, its unrecognized
properties are retained in `extra` and restored only to the originating face.
On another face, report losses as specified by that mapping; never leak the
retained properties into the other protocol.

Auditing applies to recognized tool and container declarations nested inside a
positional tool-change item (`additional_tools.tools[]` in Responses): each
unknown property on a recognized declaration inside that item records one
`unmapped-field` loss at its exact source path, while unknown properties on the
positional item itself remain covered by the item's `extra` retention rule.

This rule applies to every non-exempt property on each recognized object
whose structure is defined by the face mapping, including nested properties
inside known message, content-block, tool, parameter, and native event
objects. Presence alone triggers one loss: `null`, `false`, zero, an empty
string, array, or object MUST NOT be treated as absent, and the value MUST
NOT be validated or recursively inspected. Opaque values (including tool
arguments and JSON Schema payloads) are not traversed. When an entire
unsupported item/block/event unit is already represented by one
`unsupported-semantic` loss, properties inside that dropped unit MUST NOT
produce additional losses. Absorption follows the source structure: a
property whose name merely spells the dropped unit's path is not inside
that unit and still reports its own loss.

### 4.1. Standard members the IR does not model

A member of a **response** payload is a *standard unmapped member* when both
hold: the face's own protocol specification declares it at that position, and
the IR has no field that carries it. Each face mapping lists its standard
unmapped members in its response field mapping (spec/10 §4, spec/11 §4). A
decoder reports a standard
unmapped member with reason `unmapped-standard-field` instead of
`unmapped-field`, at its exact source path, and still drops it: the member is
never passed through and never fails the conversion.

Rules:

1. **Position and name must both match.** A listed name is standard only at
   the listed position; the same name anywhere else is `unmapped-field`.
2. **Only the listed members are standard.** A member inside a standard
   unmapped member is not audited: the whole member is one loss, whatever its
   inner structure, because the IR carries none of it.
3. **An unlisted member stays `unmapped-field`.** This includes a member the
   protocol defines but the face mapping does not list, and any provider
   extension. A caller can therefore admit every `unmapped-standard-field`
   loss and keep every `unmapped-field` loss fatal.
4. **Request payloads do not use this reason.** A request member is either
   mapped, carried as a native request option (spec/15), or reported as
   `unmapped-field`.
5. **A recognized member keeps its own reason.** A member the decoder
   understands and still changes or drops reports its existing `degraded` or
   `unsupported-semantic` reason, never `unmapped-standard-field`.
6. **Classification is structural.** A member is judged at its actual JSON
   position, by the object that contains it and its own key. A literal member
   name that merely spells a nested path (`"choices[0].logprobs"` at the
   response root) is not at that position and stays `unmapped-field`.
7. **This section is the exception to §9.** A standard unmapped response
   member is reported with `unmapped-standard-field`, not the `unmapped-field`
   of §9's third bucket. Every other unmodeled member stays `unmapped-field`.

The lists are maintained per face and are part of the specification: adding a
name to a list is a behavior change and MUST land with the vector that pins it.

A raw JSON decoding entrypoint MUST treat a document that repeats an object
member name as malformed JSON and return a structural error; a repeated key is
not a semantic loss.

A JSON decoding entrypoint MUST retain enough source structure to report
unrecognized fields before a typed representation discards them. A typed
in-memory value cannot report keys that are not represented in that value;
callers using such an interface are responsible for passing the complete
source document through the implementation's JSON decoding entrypoint when
unknown-field auditing is required.

For raw JSON input, all losses MUST follow source encounter order, including
unrecognized-field losses and semantic losses. Implementations MUST preserve
that order when combining the two. For typed in-memory input with no source
document order, implementations MUST return losses in a deterministic order.

### 4.2. Terminal-state refusal

When an explicit response encoder is given a terminal companion whose
category has no confirmed equivalent on the target face, it MUST NOT write a
native terminal state. It returns no document (or, in a stream, no terminal
events) and exactly one loss: `path` `response.status`, `field` `status`,
reason `unsupported-semantic`, detail
`terminal state "<category>" has no equivalent on the target face`. This is a
refusal, not an error; the category is a closed-set identifier and no
upstream message, error object, or free text is included. Text already
emitted by a stream stays delivered; the caller decides how to close it.
After a permanent refusal the final `MessageDelta` is consumed: the encoder
emits no terminal event, and a following `MessageDone` closes the stream
without a native terminal. A structural rejection — for example a
companion/stop-reason mismatch — instead leaves the stream position
unchanged so the caller can retry the same event.

### 4.3 Signature origin rejection

For a nonempty signature with a target host, checked request encoding
(spec/01 §3.10) omits the credential and reports one `unmapped-field` at
`messages[i].content[j].signature`, field `signature`, in original block
order. Use the first applicable detail below. Target names are `gemini`,
`chatcompletions`, `anthropic`, `interactions`. Render any unrecognized
origin as `unknown` and never interpolate a caller token or fingerprint.

- No evidence — `signature origin is not verified for target "<target>"`
- Wrong protocol — `signature origin "<origin>" is not accepted by target "<target>"`
- Stale binding — `signature binding does not match this block`

This loss takes the place of an unsigned-block warning caused by that
omission. The remaining output does not establish replayability. Callers
requiring signed replay must check losses before sending it. Never fabricate
a placeholder. Originally unsigned blocks and blocks with no target host
keep the existing mapping and loss rules.

## 5. Streaming

During a streaming conversion, losses accumulate as they are discovered.
They are returned via the converter's `Losses()` accessor (Go naming;
every implementation exposes an equivalent) after the stream ends.

Loss events MUST NOT be injected into the IR event stream. Rationale: the
IR event stream is a pure, face-neutral sequence (INV-5, INV-8); keeping
losses out of it lets all three-language implementations behave uniformly
and keeps the vector format simple — an expected event sequence in a
vector contains only IR events, and expected losses live in a separate
field of the vector.

## 6. Cross-protocol composition

A `protocol-to-protocol` conversion is the composition of the two
single-face conversions through the IR:

    source wire --Decode--> IR --Encode--> target wire

The reported loss list is the source-decode losses followed by the
target-encode losses, in that order. Loss `path` values remain local to
their own stage — decode losses are rooted at the source wire document,
encode losses at the IR document — and MUST NOT be rewritten with stage
prefixes; the `detail` of each loss SHOULD make its stage clear. The
unordered-set comparison rule used by vectors is unaffected by the
concatenation.

When an inbound request option (e.g. Anthropic `cache_control`, `thinking` mode,
`top_k`, `disable_parallel_tool_use`, or `context_management`) is preserved in the IR as a `NativeAnnotation` (spec/15,
since 2.4), no loss is emitted on Decode because the information is retained.
When the IR request is encoded to a target face that lacks an equivalent, the
loss is emitted during Encode, rooted at the corresponding IR construct. For a
mapped positional tool addition, this includes native annotations on the change;
when the entire change is omitted, its annotations are covered by that change's
loss and are not reported a second time.

## 7. Rules

- Every loss MUST have a reason code from the §3 enum (schema-enforced).
- `degraded` is reserved for best-effort carry with known distortion; a
  drop is never `degraded`.
- Worked example: during streaming tool aggregation, the concatenated
  argument string of a tool_use block fails JSON validation. The string is
  still forwarded as-is in the aggregated `ToolUseBlock.input` (INV-1
  forbids touching it), and a loss with reason `degraded` is recorded,
  with a `detail` naming the block and the validation failure.
- Losses never alter the converted result beyond what their reason code
  describes; in particular they are never visible in the IR event stream
  (§5).

## 8. Schema agreement

The JSON shape of the loss record is defined by
[`spec/schema/loss.schema.json`](schema/loss.schema.json). This document
and the schema MUST agree; CI checks the agreement from milestone M2
onward.

## 9. Loss conventions — derived and envelope fields

Not every field absent from a conversion's output is a loss. Dropped fields
fall into three buckets:

1. **DERIVED fields — exempt.** Fields recomputable from carried data carry
   no information loss and MUST NOT record a loss (for example
   `usage.total_tokens`, recomputed on encode).
2. **ENVELOPE fields — exempt.** Per-face structural or transport fields
   with no conversational semantics carry no loss.
3. **Everything else — MUST record a loss.** Any non-exempt input field
   with no IR destination is dropped with an `unmapped-field` loss record.

The per-face catalogs in documents 10–12 enumerate the concrete derived and
envelope fields and the from-IR rendering defaults. From-IR rendering
defaults: when an IR document lacks a face envelope field, the converter
synthesizes a fixed, documented value and records NO loss — the direction
is IR → face, and nothing is being dropped.

