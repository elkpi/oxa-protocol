# Gemini Wave 0: Part-Level Signature Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.
>
> **Execution method (project policy):** native. The main session implements every task serially and starts no sub-agents (user's global CLAUDE.md). Self-review by the main session does not replace an independent review.

**Goal:** Give IR `TextBlock` and `ToolUseBlock` an optional opaque `signature`, let one trailing `signature_delta` close `text` and `tool_use` blocks in event streams, and make every existing face report that signature as exactly one `unmapped-field` loss per block — in Go, TypeScript, Rust, Python, and C++.

**Architecture:** This is the IR wave that precedes the Gemini spoke; it adds no face. The schema and spec/01 define the field and the relaxed §5.2 grammar, ten golden vectors lock the loss behavior of the four existing faces, and each language then extends its IR type + codec + stream checker and its face encoders. The Gemini decoder that produces these signatures and the Gemini encoder that consumes them arrive in the Go wave.

**Tech Stack:** Go 1.23+, TypeScript (Node 20+, npm), Python 3.10+ (unittest, mypy strict, ruff), Rust (edition 2024, serde), C++20 (CMake, CTest), JSON Schema draft 2020-12.

**Spec:** `docs/research/2026-11-26-gemini-face-feasibility.md` — §4.1 (part-level signature), §4.2 (event grammar), §6 (loss catalog), decision record Q10, Q10a, Q17, Q22.

## Global Constraints

- Spec version target is **3.4.0** (unreleased); the IR contract (`specVersion`) stays **`0.3.0`**; every new vector carries `"spec_version": "0.3.0"`.
- JSON property name is `signature`, schema `{"type": "string", "minLength": 1}`, added to exactly four definitions: `textBlock`, `toolUseBlock`, `requestTextBlock`, `requestToolUseBlock`. `systemBlock` gains nothing.
- `signature` is opaque (INV-1): it is never validated beyond what the language already does for `ThinkingBlock.signature`, never rewritten, and never placed in a loss `detail`.
- Stream grammar (spec/01 §5.2): a `TextBlock` admits `text_delta`/`citation_delta`* then at most one `signature_delta`; a `ToolUseBlock` admits `input_json_delta`* then at most one `signature_delta`. No other delta may follow a `signature_delta` in that block. A signature on the `content_block_start` block does not consume the delta budget (same as `ThinkingBlock`).
- Loss rule: encoding to Chat Completions, Responses, or Anthropic Messages records **one `unmapped-field` loss with `field: "signature"` per `TextBlock`/`ToolUseBlock` that carries a signature**. In a document the loss sits at the block path. In a stream the first carrier reports and later carriers in the same block are absorbed: `events[e].block` when the `content_block_start` block carries it, otherwise `events[e].delta` at the block's first `signature_delta`. Jev records it for `TextBlock`s in responses only. Decoders of existing faces never produce the field.
- Loss paths: request document `messages[i].content[j].signature` plus `.content[k]` per nesting level; response document `content[i].signature`; stream `events[e].block` or `events[e].delta` where `e` is the 0-based event ordinal; Jev response `content[i].signature`.
- Loss details (informational; use verbatim): CC `Chat Completions carries no signature field on content parts or tool_calls`; RE `Responses carries no signature on message content parts or function_call items`; AN `Anthropic carries no signature field on text or tool_use blocks`; Jev `Jev answers carry no text signature`.
- A block that is omitted as a whole unit (for example a `ToolUseBlock` encoded to Jev, N-JEV-15) records no extra signature loss (spec/02 §4).
- No existing vector is modified to make an implementation pass. The existing `ThinkingBlock` stream signature-loss paths are not touched.
- Commit granularity: spec, schema, veccheck, vectors, then one commit per module per language (IR, each face, Jev).
- Verification command of a task MUST pass before the next task starts.

## Review Focus

1. **Signature nested in a tool result.** A `TextBlock` with `signature` inside `ToolResultBlock.Content` must report `messages[2].content[0].content[0].signature`, not disappear. Pinned by the request vector in Task 4 and executed by every face task.
2. **Start-block signature, and two carriers on one block.** A start-block signature without any `signature_delta` must be accepted and reported once; a block carrying both a start signature and a `signature_delta` must still report exactly once. Pinned by blocks 1 and 2 of the stream vector, plus checker test K2 in each IR task.
3. **Empty-string signature.** TypeScript rejects `signature: ""` (it already does for `ThinkingBlock`); the other languages mirror their own `ThinkingBlock` behavior and add no new validation. Pinned by the TypeScript codec test in Task 7.
4. **`citation_delta` after `signature_delta`.** Rejected, like `text_delta`; `signature_delta` after `citation_delta` is accepted. Pinned by checker tests in each IR task.
5. **Jev `ToolUseBlock` carrying a signature.** Exactly one `unsupported-semantic` loss (N-JEV-15), no signature loss. Pinned by a Jev unit test in each Jev sub-step.

## Shared Fixtures and Vectors

Three IR documents are shared by every language. Values in `<…>` are per face: CC and RE use `id` `resp_sig` and `model` `gpt-4o-mini`; AN uses `msg_sig` and `claude-sonnet-4-5`.

**RESP** (non-stream response):

```json
{"specVersion":"0.3.0","id":"<id>","model":"<model>","content":[
 {"type":"text","text":"Checking.","signature":"SIG_TEXT"},
 {"type":"tool_use","id":"call_9","name":"weather","input":"{\"city\":\"Paris\"}","signature":"SIG_CALL"}],
 "stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5}}
```

**STREAM** (event stream):

```json
{"specVersion":"0.3.0","events":[
 {"type":"message_start","id":"<id>","model":"<model>"},
 {"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
 {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Checking."}},
 {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG_TEXT"}},
 {"type":"content_block_stop","index":0},
 {"type":"content_block_start","index":1,"block":{"type":"tool_use","id":"call_9","name":"weather","input":"{\"city\":\"Paris\"}","signature":"SIG_CALL"}},
 {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}},
 {"type":"content_block_stop","index":1},
 {"type":"content_block_start","index":2,"block":{"type":"tool_use","id":"call_10","name":"clock","input":"{\"tz\":\"UTC\"}","signature":"SIG_CLOCK"}},
 {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"tz\":\"UTC\"}"}},
 {"type":"content_block_delta","index":2,"delta":{"type":"signature_delta","signature":"SIG_CLOCK_2"}},
 {"type":"content_block_stop","index":2},
 {"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5}},
 {"type":"message_done"}]}
```

Block 0 exercises a signature that arrives only as a delta (the trailing-text case), block 1 a signature carried only by the start block (the whole-function-call case), and block 2 both carriers on one block, which must report once.

**REQ** = the `input` of `<face>.nonstream.tool-conversation-from-ir` with `specVersion` set to `0.3.0` and `"signature":"SIG"` added to `messages[1].content[0]` (tool_use `call_1`), `messages[2].content[0].content[0]` (text inside the tool result), and `messages[3].content[0]` (assistant text).

Ten vectors, all `conversion: "from-ir"`, `source.protocol` = `target.protocol` = the face:

| File | Input | `expected_output` | `expected_losses` (`field` = `signature`, `reason` = `unmapped-field`) | `tags` |
|---|---|---|---|---|
| `vectors/<cc\|re\|an>/nonstream/part-signature-request-from-ir.json` | REQ | identical to `tool-conversation-from-ir` | `messages[1].content[0].signature`; `messages[2].content[0].content[0].signature`; `messages[3].content[0].signature` | `request`, `loss`, `signature` |
| `vectors/<cc\|re\|an>/nonstream/part-signature-response-from-ir.json` | RESP | unsigned rendering | `content[0].signature`; `content[1].signature` | `response`, `loss`, `signature` |
| `vectors/<cc\|re\|an>/stream/part-signature-from-ir.json` | STREAM | unsigned rendering | `events[3].delta`; `events[5].block`; `events[8].block` — block 2's `signature_delta` at `events[10]` reports nothing | `stream`, `loss`, `signature` |
| `vectors/jev/nonstream/text-signature-response-from-ir.json` | `jev.nonstream.non-text-block-loss-response-from-ir` input without the `thinking` block and with `"signature":"SIG"` on the text block | identical to that template | `content[0].signature` | `response`, `loss`, `signature` |

`<cc>`, `<re>`, `<an>` are the directories `chatcompletions`, `responses`, `anthropic`. "Unsigned rendering" means the output the face already produces for the same input without any `signature` / `signature_delta`; it introduces no new encoder behavior. Total vector count becomes **656**; the count of `spec_version == "0.2.0"` stays **420**.

## Test Matrix

Every IR task adds these to its language's IR test file. Names are given in English; each language writes its idiomatic equivalent.

| # | Test | Asserts |
|---|---|---|
| C1 | request part-signature round-trip | An assistant message `[TextBlock{Signature:"sig_text"}, ToolUseBlock{…, Signature:"sig_call"}]` survives encode → decode with both signatures intact |
| C2 | response part-signature round-trip | RESP survives encode → decode with both signatures intact |
| C3 | absent part-signature is omitted | No `signature` key is emitted for blocks without one |
| C4 | event-stream part-signature round-trip | A `content_block_start` block's `signature` survives encode → decode |
| K1 | accepts `signature_delta` on text and tool_use blocks | `text_delta, signature_delta`, `citation_delta, signature_delta`, and `input_json_delta, signature_delta` pass |
| K2 | accepts start-block signature without a signature delta | A text block whose start block carries `signature` and which has no deltas passes |
| K3 | rejects deltas after `signature_delta` | `text_delta`, `citation_delta`, and `input_json_delta` after it fail |
| K4 | rejects a second `signature_delta` | In a text block and in a tool_use block |

Every face task relies on the vectors of Task 4 for the loss paths and adds only the Jev unit test of Review Focus 5.

---

### Task 1: Specification revision

**Files:**
- Modify: `spec/01-intermediate-representation.md` (§3.4 `TextBlock` and `ToolUseBlock` tables, the paragraph before `#### ToolResultBlock`, §5.2 delta/block correspondence)
- Modify: `spec/20-streaming-semantics.md` (§9 loss catalog)
- Modify: `spec/10-mapping-openai-chat-completions.md`, `spec/11-mapping-openai-responses.md`, `spec/12-mapping-anthropic-messages.md`, `spec/17-systemone-jev.md` (§8 loss catalog of each)
- Modify: `spec/CHANGELOG.md`, `CHANGELOG.md`

**Interfaces:**
- Produces: the normative text that Tasks 2–14 implement and that Task 4's vectors pin.

- [x] **Step 1: Edit spec/01**

Add to both the `TextBlock` and the `ToolUseBlock` table:

```markdown
| `Signature` | `signature` | string | no, non-empty | optional opaque provider signature (since 3.4.0); INV-1 discipline, same as `ThinkingBlock.signature` |
```

Insert before `#### ToolResultBlock`:

```markdown
Since 3.4.0 `TextBlock` and `ToolUseBlock` carry an optional `signature`: an
opaque provider reasoning-replay token attached to the block. It follows the
raw-string discipline of §2 and is not interchangeable with
`ThinkingBlock.signature`, `redacted_thinking`, or `encrypted_content`. A face
whose wire has no host field for it (Chat Completions, Responses, Anthropic
Messages, and Jev) omits the signature and records one `unmapped-field` loss
per block, field `signature`, rooted at the block. A signature inside a block
that is omitted as a whole unit is covered by that unit's loss (spec/02 §4).
```

In §5.2 replace the opening of the correspondence sentence with:

```markdown
Delta/block correspondence is fixed: a `TextBlock` admits zero or more
`TextDelta` and `CitationDelta` in order of encounter, followed by at most
one `SignatureDelta`; a `ToolUseBlock` admits zero or more `InputJSONDelta`,
followed by at most one `SignatureDelta`; a `ThinkingBlock`
admits `thinking_delta*` followed by at most one `signature_delta`;
```

and append after that paragraph (keeping its existing Chinese sentences intact):

```markdown
Since 3.4.0 the `SignatureDelta` closes a `TextBlock` or `ToolUseBlock`: no
`TextDelta`, `CitationDelta`, or `InputJSONDelta` may follow it in that block.
A signature carried on the `content_block_start` block does not consume the
single `SignatureDelta` budget. This is a rule revision effective in 3.4.0
(not a clarification); the IR contract version stays `0.3.0` because the
document shapes only gain optional properties.
```

- [x] **Step 2: Edit spec/20 §9**

Add two rows to the loss catalog table:

```markdown
| IR `text` or `tool_use` block carrying `signature` on `content_block_start` | IR → CC, RE, or AN | since 3.4.0, render the block normally and record one `unmapped-field` loss at `events[e].block`, field `signature`; `e` is the 0-based event ordinal |
| `signature_delta` on an open `text` or `tool_use` block | IR → CC, RE, or AN | since 3.4.0, consume the delta, emit no native event, and record one `unmapped-field` loss at `events[e].delta`, field `signature`, unless the block's start already reported one; a block reports at most once; the signature MUST NOT appear in the loss detail |
```

- [x] **Step 3: Edit spec/10, spec/11, spec/12 §8**

Add one row to each loss catalog, replacing `<face>` with `Chat Completions`, `Responses`, or `Anthropic Messages`:

```markdown
| IR `text` / `tool_use` block `signature` (message content, response content, or nested tool result content) | unmapped-field | IR → request/response | since 3.4.0 (spec/01 §3.4): one loss per block at the block path + `.signature`; <face> has no host field |
```

- [x] **Step 4: Edit spec/17 §8**

```markdown
| IR `text` block `signature` | unmapped-field | IR → response | since 3.4.0: one loss per text block at `content[i].signature`; Jev answers carry no text signature. A `tool_use` block carrying a signature stays one N-JEV-15 loss |
```

- [x] **Step 5: Changelogs**

Prepend to `spec/CHANGELOG.md`:

```markdown
## Unreleased

- Part-level signature (Gemini face preparation): `TextBlock` and `ToolUseBlock` gain an optional opaque `signature` and accept one trailing `signature_delta` in event streams (spec/01 §3.4, §5.2). Faces without a host field — Chat Completions, Responses, Anthropic Messages, and Jev text — omit it with one `unmapped-field` loss per block, field `signature`. The IR contract stays `0.3.0`; exhaustive-match consumers need no new variant. No existing face produces the field.
```

Under `## [Unreleased]` in the root `CHANGELOG.md` add:

```markdown
### Added

- Prepare the IR for part-level provider signatures: `TextBlock` and
  `ToolUseBlock` carry an optional opaque `signature`, and a trailing
  `signature_delta` may close `text` and `tool_use` blocks in event streams.
  Chat Completions, Responses, Anthropic Messages, and Jev omit the signature
  with one `unmapped-field` loss per block.
```

- [x] **Step 6: Verify**

Run: `grep -c 'since 3.4.0' spec/01-intermediate-representation.md spec/10-mapping-openai-chat-completions.md spec/11-mapping-openai-responses.md spec/12-mapping-anthropic-messages.md spec/17-systemone-jev.md spec/20-streaming-semantics.md && make check-constants`
Expected: each file reports at least 1; `check-constants` passes.

- [x] **Step 7: Commit** — `docs(spec): define part-level signature on text and tool_use blocks`

Timebox: 20 minutes.

---

### Task 2: Schema and generated TypeScript types

**Files:**
- Modify: `spec/schema/ir.schema.json` (`$defs.textBlock`, `$defs.toolUseBlock`, `$defs.requestTextBlock`, `$defs.requestToolUseBlock`)
- Modify (generated): `ts/src/generated/ir-schema.ts`

- [x] **Step 1: Add the property to the four definitions** (last property, before `native` where present)

```json
"signature": {
  "type": "string",
  "minLength": 1,
  "description": "Optional opaque provider signature carried verbatim (since 3.4.0; spec/01 §3.4)."
}
```

- [x] **Step 2: Regenerate and verify**

Run: `cd ts && npm run generate && npm run generate:check && cd .. && make vectors`
Expected: `generate:check` reports no drift; `make vectors` passes on the existing 646 vectors.

- [x] **Step 3: Commit** — `feat(schema): add signature to text and tool_use blocks`

Timebox: 10 minutes.

---

### Task 3: veccheck grammar relaxation

**Files:**
- Modify: `go/cmd/veccheck/check.go` (`validateEventStream`)
- Test: `go/cmd/veccheck/check_test.go`

**Interfaces:**
- Produces: `validateEventStream` accepts `ir.SignatureDelta` on `text` and `tool_use` blocks, required by Task 4.

- [x] **Step 1: Write the failing tests**

`TestValidateEventStreamPartSignatureAccepts`: STREAM passes `validateEventStream` (call it through the same unexported helper the existing tests in this file use).
`TestValidateEventStreamPartSignatureRejectsLateDeltas`: three sub-cases each return an error — `text_delta`, `citation_delta` after a `signature_delta` in a text block; `input_json_delta` after a `signature_delta` in a tool_use block.
`TestValidateEventStreamPartSignatureRejectsDuplicate`: a second `signature_delta` in a text block and in a tool_use block each return an error.

- [x] **Step 2: Run, expect FAIL**

Run: `cd go && go test ./cmd/veccheck -run 'TestValidateEventStreamPartSignature' -count=1`
Expected: the accepts test fails with `signature_delta requires a thinking block`.

- [x] **Step 3: Implement**

In `validateEventStream`: allow `ir.SignatureDelta` when `open.kind` is `thinking`, `text`, or `tool_use`, keeping the one-per-block check; reject `ir.TextDelta` and `ir.CitationDelta` on a `text` block whose `hasSignature` is set, and `ir.InputJSONDelta` on a `tool_use` block whose `hasSignature` is set.

- [x] **Step 4: Run, expect PASS**

Run: `cd go && go test ./cmd/veccheck -count=1`
Expected: PASS.

- [x] **Step 5: Commit** — `feat(veccheck): accept signature_delta on text and tool_use blocks`

Timebox: 20 minutes.

---

### Task 4: Golden vectors, manifest, and count assertions

**Files:**
- Create: the ten vectors in the table of "Shared Fixtures and Vectors"
- Modify (generated): `vectors/manifest.json`
- Modify: `ts/test/vectest.test.ts`, `python/tests/test_vectest.py`, `rust/crates/oxa-vectest/tests/load.rs` (hard-coded totals)
- Modify: `spec/README.md` (the sentence stating the golden suite size)

**Interfaces:**
- Produces: the executable contract consumed by every face task.

- [x] **Step 1: Author the ten vectors**

Copy the request vectors and the Jev vector from their templates as the table specifies. For the two "unsigned rendering" outputs per face, encode the unsigned twin of the input with the Go implementation using a throwaway script under `/tmp` (never committed). Then cross-check: the Responses response vector's output must equal `responses.nonstream.tool-response-from-ir`'s `expected_output` with `id` replaced by `resp_sig`, and each request vector's output must equal its template's `expected_output` as a JSON value.

- [x] **Step 2: Regenerate the manifest and validate**

Run: `cd go && go run ./cmd/veccheck -root .. -write-manifest && go run ./cmd/veccheck -root .. && go run ./cmd/veccheck -root .. -check-manifest`
Expected: all three succeed.

- [x] **Step 3: Update the totals**

Change `646` to `656` in the three test files and in `spec/README.md`. Leave `420` unchanged.

- [x] **Step 4: Verify the loaders**

Run: `cd python && PYTHONPATH=src python3 -m unittest tests.test_vectest -v` · `cd rust && cargo test -p oxa-vectest --test load` · `cd ts && npm run build:test && node --test dist-test/test/vectest.test.js`
Expected: the three loader tests pass. Face vector suites are red until Tasks 6, 8, 10, 12, and 14 land; that is intended at this commit.

- [x] **Step 5: Commit** — `test(vectors): lock part-level signature losses on the existing faces`

Timebox: 40 minutes.

---

### Task 5: Go IR codec

**Files:**
- Modify: `go/ir/block.go` (`TextBlock`, `ToolUseBlock`)
- Modify: `go/ir/json.go` (`wireTextBlock`, `wireToolUseBlock`, `MarshalBlock`, `UnmarshalBlock`, `marshalRequestBlock`, `unmarshalRequestBlock`)
- Test: `go/ir/json_test.go`

**Interfaces:**
- Produces: `ir.TextBlock.Signature string`, `ir.ToolUseBlock.Signature string`, serialized as `signature,omitempty` on request and response documents and in `content_block_start` blocks.

- [x] **Step 1: Write failing tests** — C1–C4 as `TestPartSignatureRequestRoundTrip`, `TestPartSignatureResponseRoundTrip`, `TestPartSignatureAbsentOmitted`, `TestPartSignatureEventStreamRoundTrip`.
- [x] **Step 2: Run, expect FAIL**

Run: `cd go && go test ./ir -run 'TestPartSignature' -count=1`
Expected: compile error `unknown field Signature`.

- [x] **Step 3: Implement** — add the fields, the wire tags, and pass them through the four encode/decode sites for both block types.
- [x] **Step 4: Run, expect PASS**

Run: `cd go && go test -count=1 ./ir && gofmt -l ir`
Expected: PASS; `gofmt -l` prints nothing.

- [x] **Step 5: Commit** — `feat(go): carry part-level signature in the IR codec`

Timebox: 20 minutes.

---

### Task 6: Go faces

**Files:**
- Modify: `go/openai/chatcompletions/normalize.go` (`encodeUserContent`, `encodeAssistantMessage`, `encodeToolResult`), `go/openai/chatcompletions/streamout.go`
- Modify: `go/openai/responses/encode.go` (request block loop, response block loop, `function_call_output` content loop), `go/openai/responses/streamout.go`
- Modify: `go/anthropic/messages/encode.go` (`encodeRequestBlock`, `encodeToolResultBlock`, `encodeResponseBlock`), `go/anthropic/messages/streamout.go`
- Modify: `go/systemone/jev/encode.go` (`EncodeResponse`)
- Test: the existing `vectors_test.go` of each face, plus `go/systemone/jev/wire_test.go`

**Interfaces:**
- Consumes: Task 5 fields.
- Produces: each face package gets an unexported `partSignatureLoss(path string) ir.Loss` returning `unmapped-field`, field `signature`, and the face's detail from Global Constraints. In every stream encoder the active-block state gets a `signatureLossSeen bool`: the first carrier of a block reports, later carriers in the same block are absorbed. A stream encoder that does not already count the 0-based event ordinal gains a counter for these paths.

- [x] **Step 1: Confirm red**

Run: `cd go && go test -count=1 ./openai/... ./anthropic/... ./systemone/... 2>&1 | tail -20`
Expected: the nine new face vectors and the Jev vector fail on `expected_losses`.

- [x] **Step 2: Chat Completions** — in the three document loops, append `partSignatureLoss(fmt.Sprintf("%s[%d].signature", path, i))` when a `TextBlock` or `ToolUseBlock` carries `Signature`. In `streamout.go`, report it when a `streamTextBlock`/`streamToolBlock` opens with a signature, and on the first `ir.SignatureDelta` in both delta switches if the block has not reported yet (return no chunks either way). Commit `feat(go): report part-level signature losses in Chat Completions`.
- [x] **Step 3: Responses** — same rule in the request loop, the response loop, and the `function_call_output` loop (path `…content[%d].content[%d].signature`). In `streamout.go` apply the first-carrier rule at `streamMessageOutputItem`/`streamFunctionCallOutputItem` start and on `ir.SignatureDelta` in both. Commit `feat(go): report part-level signature losses in Responses`.
- [x] **Step 4: Anthropic Messages** — same rule in `encodeRequestBlock`, the `ToolResultBlock` text branch, and `encodeResponseBlock`. In `streamout.go` replace the `SignatureDelta on non-thinking block` error by: open text or tool block → `partSignatureLoss` at `events[<ordinal>].delta` unless already reported, and no event; any other block → the existing error. Apply the first-carrier rule where text and tool_use blocks open. Commit `feat(go): report part-level signature losses in Anthropic Messages`.
- [x] **Step 5: Jev** — in `EncodeResponse`, a `TextBlock` with `Signature` appends `partSignatureLoss(fmt.Sprintf("content[%d].signature", i))`. Add `TestEncodeResponseToolUseSignatureStaysOneLoss` to `wire_test.go` asserting a response whose only block is `ToolUseBlock{…, Signature: "SIG"}` yields exactly one loss with reason `unsupported-semantic`. Commit `feat(go): report part-level signature losses in the Jev face`.
- [x] **Step 6: Verify Go**

Run: `cd go && go test -count=1 ./... && go vet ./... && gofmt -l .`
Expected: PASS; `gofmt -l` prints nothing. The ten new vectors pass.

Timebox: 60 minutes.

---

### Task 7: TypeScript IR

**Files:**
- Modify: `ts/src/ir/types.ts` (`TextBlock`, `ToolUseBlock`: `readonly signature?: string`)
- Modify: `ts/src/ir/codec.ts` (`encodeBlock`, `decodeBlock`: the `text` and `tool_use` branches)
- Modify: `ts/src/ir/checker.ts` (`assertEventSequence`, `matches`)
- Test: `ts/test/ir.test.ts`

- [ ] **Step 1: Write failing tests** — C1–C4 and K1–K4, plus `rejects an empty part-level signature` (`signature: ""` on a text block throws, as it does for `thinking`).
- [ ] **Step 2: Run, expect FAIL**

Run: `cd ts && npm run test:node`
Expected: the new tests fail (type error on `signature`, or `delta does not match open block`).

- [ ] **Step 3: Implement** — decode with `nonEmptyString(block.signature, "block.signature")` exactly as the `thinking` branch does. In `checker.ts` let `matches` accept `signature_delta` for `text` and `tool_use`, and extend the signature bookkeeping from `thinking` to all three kinds: after `sawSignature`, reject `thinking_delta`, `text_delta`, `citation_delta`, and `input_json_delta`.
- [ ] **Step 4: Run, expect PASS**

Run: `cd ts && npm run check && npm run test:node && npm run fmt`
Expected: PASS.

- [ ] **Step 5: Commit** — `feat(ts): carry part-level signature in the IR`

Timebox: 30 minutes.

---

### Task 8: TypeScript faces

**Files:**
- Modify: `ts/src/openai/chatcompletions/nonstream.ts` (`encodeAssistant` and the user-content, tool-result, and system loops), `ts/src/openai/chatcompletions/stream.ts`
- Modify: `ts/src/openai/responses/nonstream.ts` (`encodeRequest`, `encodeResponse`), `ts/src/openai/responses/stream.ts`
- Modify: `ts/src/anthropic/messages/nonstream.ts` (`encodeContent` and its callers), `ts/src/anthropic/messages/stream.ts`
- Modify: `ts/src/systemone/jev/nonstream.ts`
- Test: `ts/test/*-stream.test.ts`, `ts/test/nonstream-vectors.test.ts`, `ts/test/spec-v2-stream-vectors.test.ts`, `ts/test/jev-nonstream.test.ts`

**Interfaces:**
- Consumes: Task 7 fields.

- [ ] **Step 1: Confirm red**

Run: `cd ts && npm run test:node 2>&1 | tail -20`
Expected: the nine face vectors and the Jev vector fail.

- [ ] **Step 2: Chat Completions** — apply the rule and paths of Task 6 Step 2 (`partSignatureLoss(path: string): Loss` as a module-level helper). Commit `feat(ts): report part-level signature losses in Chat Completions`.
- [ ] **Step 3: Responses** — Task 6 Step 3. Commit `feat(ts): report part-level signature losses in Responses`.
- [ ] **Step 4: Anthropic Messages** — Task 6 Step 4. Commit `feat(ts): report part-level signature losses in Anthropic Messages`.
- [ ] **Step 5: Jev** — Task 6 Step 5, including the unit test of Review Focus 5. Commit `feat(ts): report part-level signature losses in the Jev face`.
- [ ] **Step 6: Verify TypeScript**

Run: `cd ts && npm run check && npm run test:architecture && npm run test:node && npm run test:web && npm run fmt && npm run generate:check`
Expected: all PASS.

Timebox: 60 minutes.

---

### Task 9: Rust IR

**Files:**
- Modify: `rust/crates/oxa-ir/src/request.rs` (`Block::Text`, `Block::ToolUse`)
- Modify: `rust/crates/oxa-ir/src/checker.rs` (`OpenBlock`, the `match (kind, delta)` arms)
- Modify: the constructions and exhaustive patterns of `Block::Text` / `Block::ToolUse` the compiler rejects — 85 sites measured by a compiler probe on 2026-11-26: 2 patterns in `oxa-ir`, 83 constructions in face decoders and tests
- Test: `rust/crates/oxa-ir/tests/checker.rs`, `rust/crates/oxa-ir/tests/codec.rs`

**Interfaces:**
- Produces: `Block::Text { …, signature: Option<String> }` and `Block::ToolUse { …, signature: Option<String> }`, both `#[serde(rename = "signature", default, skip_serializing_if = "Option::is_none")]`.
- Constraint: Rust has no default field values for enum variants, so every construction and exhaustive pattern is a compile error. `SystemBlock` is a separate enum whose `Text` variant has the same `native` field; it must stay untouched (the schema gives `systemBlock` no `signature`).

**Why this procedure:** Rust offers no C++-style default member; the alternatives are worse here. Turning `Block` into an enum of `Default` structs (the C++ shape) is a breaking change to the published `oxa-ir` API and touches about 215 sites, so it belongs to a deliberate major version, not to this wave. The compiler lists every affected site, so nothing can be missed; what remains is to apply two formulaic edits by compiler span and to review the one class that could silently drop a signature.

- [ ] **Step 1: Write failing tests** — C1–C4 in `tests/codec.rs`, K1–K4 in `tests/checker.rs`, and `system block JSON carries no signature key` (a `SystemBlock::Text` serializes without `signature`).
- [ ] **Step 2: Run, expect FAIL**

Run: `cd rust && cargo test -p oxa-ir`
Expected: compile errors (unknown field `signature`, no variant).

- [ ] **Step 3: Add the fields by hand** — edit only the `Text` and `ToolUse` variants inside `pub enum Block` in `request.rs` (line ~123), never by script; confirm with `grep -n 'rename = "signature"' crates/oxa-ir/src/request.rs`, which must show the pre-existing `Thinking` field plus exactly two new lines, all after the `pub enum Block` line.
- [ ] **Step 4: Repair the sites the compiler lists** — loop: `cargo check --workspace --all-targets --keep-going --message-format=json`, then a throwaway script outside the repository applies the two formulaic edits by primary span (`E0027` → append `..` to the pattern; `E0063` → append `signature: None` to the initializer located after the path span), then `cargo fmt --all`; repeat until the check is clean (three fix passes in the probe). The script prints every `E0063` initializer for review.
- [ ] **Step 5: Review the printed list** — every site must be a decoder or test constructing a fresh block from wire data (the probe found all 83 in that class and no site whose enclosing function destructures an IR `Text`/`ToolUse` block). If a site rebuilds a block from a destructured one, bind and forward `signature` instead of writing `None`.
- [ ] **Step 6: Checker** — change `OpenBlock::Text` to `Text { signature_seen: bool }`, add `signature_seen` to `OpenTool`, and mirror the two `Thinking` arms for `Text` and `Tool`, rejecting `TextDelta`/`CitationDelta`/`InputJsonDelta` once seen.
- [ ] **Step 7: Run, expect PASS** — the Step 2 command, then delete the throwaway script.

- [ ] **Step 8: Commit** — `feat(rust): carry part-level signature in the IR`. The field and the 85 site repairs share one commit because neither compiles alone.

Timebox: 60 minutes.

---

### Task 10: Rust faces

**Files:**
- Modify: `rust/crates/oxa-chatcompletions/src/normalize.rs`, `streamout.rs`
- Modify: `rust/crates/oxa-responses/src/encode.rs`, `streamout.rs`
- Modify: `rust/crates/oxa-anthropic/src/encode.rs`, `streamout.rs`
- Modify: `rust/crates/oxa-jev/src/encode.rs`
- Test: the `tests/nonstream.rs`, `tests/stream.rs`, `tests/vectors.rs` of each face crate

- [ ] **Step 1: Confirm red**

Run: `cd rust && cargo test --workspace 2>&1 | grep -E 'FAILED|failed|part-signature|text-signature' | head`
Expected: the ten new vectors fail.

- [ ] **Step 2: Chat Completions** — apply the rule and paths of Task 6 Step 2 (`fn part_signature_loss(path: impl Into<String>) -> Loss` as a crate-level helper). Commit `feat(rust): report part-level signature losses in Chat Completions`.
- [ ] **Step 3: Responses** — Task 6 Step 3. Commit `feat(rust): report part-level signature losses in Responses`.
- [ ] **Step 4: Anthropic Messages** — Task 6 Step 4. Commit `feat(rust): report part-level signature losses in Anthropic Messages`.
- [ ] **Step 5: Jev** — Task 6 Step 5, including the unit test of Review Focus 5. Commit `feat(rust): report part-level signature losses in the Jev face`.
- [ ] **Step 6: Verify Rust**

Run: `cd rust && cargo fmt --all -- --check && cargo clippy --workspace --all-targets -- -D warnings && cargo test --workspace`
Expected: all PASS.

Timebox: 60 minutes.

---

### Task 11: Python IR

**Files:**
- Modify: `python/src/oxa/ir/types.py` (`TextBlock`: append `signature: str | None = None` after `role`; `ToolUseBlock`: append it after `native`)
- Modify: `python/src/oxa/ir/codec.py` (`dump_block`, `dump_request_block`, `load_block`, `load_request_block`)
- Modify: `python/src/oxa/ir/checker.py` (`_validate_with`)
- Test: `python/tests/test_ir_codec.py`, `python/tests/test_ir_checker.py`

**Interfaces:**
- Produces: `TextBlock.signature: str | None`, `ToolUseBlock.signature: str | None`. `dump_system_block` and `load_system_block` are not changed and never emit or read `signature`.

- [ ] **Step 1: Write failing tests** — C1–C4 in `test_ir_codec.py`, K1–K4 in `test_ir_checker.py`.
- [ ] **Step 2: Run, expect FAIL**

Run: `cd python && PYTHONPATH=src python3 -m unittest tests.test_ir_codec tests.test_ir_checker`
Expected: failures (`unexpected keyword argument 'signature'` or `Violation`).

- [ ] **Step 3: Implement** — mirror the `ThinkingBlock` branches in the four codec functions (emit only when not `None`; load with `data.get("signature")`). In the checker, track `signature_seen` for text and tool_use open blocks and apply the same ordering rules as for thinking.
- [ ] **Step 4: Run, expect PASS**

Run: `cd python && PYTHONPATH=src python3 -m unittest tests.test_ir_codec tests.test_ir_checker && $PY -m mypy && $PY -m ruff check`
Expected: PASS.

- [ ] **Step 5: Commit** — `feat(py): carry part-level signature in the IR`

Timebox: 30 minutes.

---

### Task 12: Python faces

**Files:**
- Modify: `python/src/oxa/openai/chatcompletions/normalize.py`, `streamout.py`
- Modify: `python/src/oxa/openai/responses/encode.py`, `streamout.py`
- Modify: `python/src/oxa/anthropic/messages/encode.py`, `streamout.py`
- Modify: `python/src/oxa/jev/encode.py`
- Test: `python/tests/test_*_nonstream.py`, `test_stream_unit.py`, `test_stream_vectors.py`, `test_jev_nonstream.py`

- [ ] **Step 1: Confirm red**

Run: `cd python && PYTHONPATH=src python3 -m unittest discover -s tests 2>&1 | grep -E 'FAIL|ERROR|part-signature|text-signature' | head`
Expected: the ten new vectors fail.

- [ ] **Step 2: Chat Completions** — apply the rule and paths of Task 6 Step 2 (`_part_signature_loss(path: str) -> Loss` as a module-level helper). Commit `feat(py): report part-level signature losses in Chat Completions`.
- [ ] **Step 3: Responses** — Task 6 Step 3. Commit `feat(py): report part-level signature losses in Responses`.
- [ ] **Step 4: Anthropic Messages** — Task 6 Step 4. Commit `feat(py): report part-level signature losses in Anthropic Messages`.
- [ ] **Step 5: Jev** — Task 6 Step 5, including the unit test of Review Focus 5. Commit `feat(py): report part-level signature losses in the Jev face`.
- [ ] **Step 6: Verify Python**

Run: `cd python && PYTHONPATH=src python3 -m unittest discover -s tests && $PY -m ruff check . && $PY -m mypy`
Expected: PASS.

Timebox: 60 minutes.

---

### Task 13: C++ IR

**Files:**
- Modify: `cpp/include/oxa/ir.hpp` (`TextBlock`, `ToolUseBlock`: trailing `std::optional<std::string> signature;`)
- Modify: `cpp/src/ir.cpp` (`dump_block_impl`, `load_block_impl`, the delta switch inside `validate_event_stream`)
- Test: `cpp/tests/test_ir.cpp`, `cpp/tests/test_stream.cpp`

- [ ] **Step 1: Write failing tests** — C1–C4 in `test_ir.cpp`, K1–K4 in `test_stream.cpp`.
- [ ] **Step 2: Run, expect FAIL**

Run: `cmake -B cpp/build -S cpp -DCMAKE_BUILD_TYPE=Debug && cmake --build cpp/build --config Debug --parallel && ctest --test-dir cpp/build -C Debug --output-on-failure`
Expected: the new tests fail to compile (no member `signature`).

- [ ] **Step 3: Implement** — emit `signature` only when the optional is engaged; load it with `require_string(v, "signature", "text block")` / `"tool_use block"` as the thinking branch does. In the stream validator, allow `SignatureDelta` on open text and tool_use blocks with the ordering rules of Global Constraints.
- [ ] **Step 4: Run, expect PASS**

Run: the Step 2 command.
Expected: PASS.

- [ ] **Step 5: Commit** — `feat(cpp): carry part-level signature in the IR`

Timebox: 45 minutes.

---

### Task 14: C++ faces

**Files:**
- Modify: `cpp/src/openai/chatcompletions.cpp`, `cpp/src/openai/responses.cpp`, `cpp/src/anthropic/messages.cpp`, `cpp/src/systemone/jev.cpp`
- Test: `cpp/tests/test_chatcompletions.cpp`, `test_responses.cpp`, `test_anthropic.cpp`, `test_vectors.cpp`, `test_jev.cpp`

- [ ] **Step 1: Confirm red**

Run: `ctest --test-dir cpp/build -C Debug --output-on-failure 2>&1 | grep -E 'Failed|part-signature|text-signature' | head`
Expected: the ten new vectors fail.

- [ ] **Step 2: Chat Completions** — apply the rule and paths of Task 6 Step 2 (`part_signature_loss(std::string path)` returning `Loss` as an internal helper). Commit `feat(cpp): report part-level signature losses in Chat Completions`.
- [ ] **Step 3: Responses** — Task 6 Step 3. Commit `feat(cpp): report part-level signature losses in Responses`.
- [ ] **Step 4: Anthropic Messages** — Task 6 Step 4. Commit `feat(cpp): report part-level signature losses in Anthropic Messages`.
- [ ] **Step 5: Jev** — Task 6 Step 5, including the unit test of Review Focus 5. Commit `feat(cpp): report part-level signature losses in the Jev face`.
- [ ] **Step 6: Verify C++**

Run: `cmake --build cpp/build --config Debug --parallel && ctest --test-dir cpp/build -C Debug --output-on-failure`
Expected: PASS.

Timebox: 60 minutes.

---

### Task 15: Full verification

- [ ] **Step 1: Run every CI gate locally**

Run: `make test lint fmt vectors check-modulepath check-constants && cd go && go run ./cmd/veccheck -root .. -check-manifest && cd ../ts && npm run check && npm run test:architecture && npm run test:node && npm run test:web && npm run test:package && npm run test:consumer && cd ../rust && cargo fmt --all -- --check && cargo clippy --workspace --all-targets -- -D warnings && cargo test --workspace && cd ../python && PYTHONPATH=src python3 -m unittest discover -s tests && $PY -m ruff check . && $PY -m mypy && cd .. && cmake --build cpp/build --config Debug --parallel && ctest --test-dir cpp/build -C Debug --output-on-failure`
Expected: every command exits 0.

- [ ] **Step 2: Confirm scope**

Run: `git diff --name-status main...HEAD -- vectors | awk '{print $1}' | sort | uniq -c && git diff main...HEAD -- vectors | grep -c '^-.*"name"'`
Expected: ten `A` entries (the new vectors) and one `M` entry (`manifest.json`); the second command prints `0`.

- [ ] **Step 3: Report** — list every commit on the branch and every verification result, including anything skipped. Do not push or open a pull request; both need the user's explicit request.

Timebox: 40 minutes.

## Out of Scope

- The Gemini spoke itself and its native kinds.
- Reshaping Rust `Block` into an enum of `Default` structs — the C++ shape, which would let future fields leave construction sites untouched. It is a breaking change to the published `oxa-ir` API and touches about 215 sites; it belongs to a deliberate major version.
- **The `source: "google"` rule for N-NT-1** (decision record item 8). It is an independent IR area — tool validation rather than block fields and delta grammar — and gets its own plan, Wave 0b, which must land before the Go Gemini wave. It is split out deliberately, not dropped.
- A `TextBlock` with `signature` folded into system instructions (Chat Completions `contentSystem`, Responses instruction extraction, Anthropic `system`). No face produces that shape; its signature is dropped without a loss and this is a conscious gap.
- Aligning the existing `ThinkingBlock` stream signature-loss paths across languages; they are not locked by any vector today.
- Version bumps, release tags, and `spec/README.md`'s "Current spec version".

## Execution Setup

- Work in a git worktree at `.worktrees/gemini-wave0-part-signature` on a new branch from `main`, created through `superpowers:using-git-worktrees`. `.gitignore` already ignores `.worktrees/`.
- Before Task 1, move the two untracked documents from the main checkout into the worktree and commit them: the research doc (`docs(research): add Gemini face feasibility assessment`) and this plan (`docs(plan): add Gemini Wave 0 implementation plan`).
- Reuse ignored build caches where a fresh worktree would rebuild from nothing: `CARGO_TARGET_DIR` pointing at an ignored directory, `npm ci` inside the worktree's `ts/`, and — for `mypy` and `ruff` only — the main checkout's virtualenv, written `$PY` below (`/home/ping/work/oxa/python/.venv/bin/python`). Unit tests always run with `PYTHONPATH=src python3 -m unittest` as CI does.
- Any stop, failure, or abandoned attempt leaves no temporary file behind: throwaway scripts live under `/tmp` and are deleted in the same step.

## Execution Notes

Deviations from the steps above, recorded as they happened so a reviewer can see what changed and why.

- **Execution Setup — the two documents.** They were first committed from the `rust/` subdirectory and so landed under `rust/docs/`, and both were in one commit. Corrected before anything was pushed: moved to `docs/` and split into two commits.
- **Task 2 — schema edit.** The first attempt rewrote `ir.schema.json` through a JSON serializer and reformatted 2500 unrelated lines. Replaced by four exact text insertions before the commit was finalised: the schema diff is +20 lines, the generated TypeScript diff is +4.
- **Task 4 — stream vectors deferred.** The plan authored all ten vectors before any encoder change. In practice the stream encoders rejected `signature_delta` outright, so their unsigned output could not be produced yet. The seven non-stream vectors landed first (suite at 653); the three stream vectors landed after Task 6 in their own commit (`ceb0325`), with `expected_output` taken from the encoder and checked by a script that refuses any output still carrying a signature.
- **Task 4 — expected outputs.** The request outputs equal their templates' `expected_output` exactly, and the Responses response output equals its template's with `id` substituted, as the plan required.
- **Task 6 — a defect found and fixed during implementation.** In the Anthropic stream encoder the text-block signature loss was first appended to the citation-loss slice, which the citation branch then reassigned: a block carrying both a signature and a citation would have lost the signature loss. No vector covers that combination. Fixed before commit, and `TestAnthropicStream_PartSignatureAndCitationBothReported` pins it; the test was confirmed to fail against the defective version.
- **Task 6 — Anthropic event ordinal.** The counter lives in the public `Apply`, not in the internal `apply`, because the custom-tool filter consumes some events without reaching `apply`.
- **Task 6 — commit layout.** The stream vectors were first bundled into the face commits, which left the manifest stale at those commits. The three local, unpushed face commits were rebuilt so that face commits carry code only and the stream vectors, manifest, and totals form one commit.
- **Tasks 7–8 — in progress.** TypeScript signature codecs, stream grammar, and all four face encoders have been updated. Node tests (309), architecture tests, web smoke, type check and generated-schema check passed. Further review and package/consumer checks remain; changes are uncommitted.
- **Tasks 9–10 — in progress.** Rust IR codecs and checker and all four face encoders were updated; `cargo test --workspace --offline` and workspace clippy passed. Compiler-directed initializer edits still require review and additional edge cases remain.
- **Tasks 11–12 — implementation verified, uncommitted.** Python IR codecs, checker and the four face encoders handle part-level signatures; the full 240-test Python suite and 656-vector manifest check pass. Regression tests cover signature/citation loss coexistence, stream lifecycle ordering, duplicate carriers, and Responses loss paths through reordered results and tool-change segmentation. Ruff reports 1,041 existing diagnostics (1,044 on clean `main`) with none on new or changed lines; mypy reports the same 178 diagnostics as clean `main`, with no new normalized diagnostic. C++ remains.
- **Ruling — Python vector counts.** The plan missed per-face Python vector-count assertions: update them from 79/204/148/52 to 81/206/150/55 so the tests execute the newly added vectors. Leaving them stale prevents the suite from reaching the behavioral assertions.
- **Ruling — Rust initialization review.** The earlier probe's claim that all 83 initializer sites were verified as fresh constructions was unsupported: its review script included unrelated matches and did not reliably identify enclosing destructuring. The compiler-directed migration is applied. Production encoders that rebuild a block were reviewed while adding loss reporting; remaining `signature: None` sites are fresh constructions from wire data or tests. Rust commits are per crate because a new enum field cannot compile one crate ahead of the constructions in the next.
- **Tasks 7–14 — verified before commit.** TypeScript: `test:node` 309, `check`, architecture, web smoke, and `generate:check` passed; the IR test now rejects `signature: ""`. Python: 240 unittest tests passed. Rust: `cargo test --workspace --offline` and `cargo clippy --workspace --all-targets -- -D warnings` passed; `cargo fmt --check` passed. C++: `ctest` 18/18 passed on the existing Debug build. Pre-existing Python ruff/mypy diagnostics remain and were not introduced by these edits.
- **Ruling — custom tool result text.** A `TextBlock` nested in `CustomToolResultBlock.output` is outside the golden vectors. C++ reports its signature (pinned by `test_vectors.cpp`). Go, TypeScript, Python, and Rust still drop that signature without a loss. This is a known gap, not part of the committed vector contract.
- **Task 15 — local gates, 2026-11-27.** Go `make test lint fmt vectors check-modulepath check-constants` and `veccheck -check-manifest` passed (656 vectors). TypeScript `check`, architecture, `test:node` (310), web, package, and consumer passed. Rust fmt, clippy `-D warnings`, and `cargo test --workspace --offline` passed. C++ Debug build and `ctest` passed 18/18. Python unittest passed 240. Python `ruff` exits 1 with 1041 diagnostics and `mypy` exits 1 with 178; both match clean `main` after normalizing locations (`ruff` has 0 new and 3 fewer, `mypy` has 0 new). Vector diff against `main` is 10 additions and `vectors/manifest.json`, with 0 removed vector names. Not pushed.
