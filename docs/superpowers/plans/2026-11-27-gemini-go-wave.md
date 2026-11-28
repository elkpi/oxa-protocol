# Gemini Go Wave Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.
>
> **Execution method (project policy):** native. The main session implements every task serially and starts no sub-agents. Self-review by the main session does not replace an independent review.

**Goal:** Add Google Gemini native `generateContent` as the fifth conversational face in Go: spec/18, its golden vectors, `go/google/gemini` for all four conversion directions plus both stream profiles, the dependency boundary, and the gateway documentation.

**Architecture:** Hub-and-spoke only. Gemini implements face → IR and IR → face; every cross-face conversion composes through IR. The IR does not change in this wave: part signatures and the `source: "google"` native-tool identity landed in Waves 0a/0b. JSON-array stream framing and the OpenAI-compatible endpoint stay out.

**Tech Stack:** Go 1.23+, JSON Schema draft 2020-12, `go/sse` as an opaque adapter, `go/internal/vectest` harness.

**Spec:** `docs/research/2026-11-26-gemini-face-feasibility.md` (Q1–Q34) plus the normative documents it cites. The new `spec/18-mapping-google-gemini.md` (Task 1) is the authority this plan argues from; where the research record and spec/18 differ, spec/18 wins.

## Global Constraints

- Spec version target **3.4.0**; IR contract stays **`0.3.0`**. New vectors carry `"spec_version": "0.3.0"`.
- Naming, verbatim: package `go/google/gemini` (package `gemini`), vectors `vectors/gemini/`, protocol enum `gemini`, rule IDs `N-GM-*`, native source `google`, mapping document `spec/18-mapping-google-gemini.md` (English).
- Gemini is a conversational face: `contents[]` → `Message[]`, `parts[]` → `Block[]`. Never add a face-to-face converter.
- Only `candidates[0]` enters the IR. Each further candidate reports one `unsupported-semantic` loss at `candidates[i]`.
- Media: images (`inlineData`/`fileData`) and PDFs only. Audio, video, other documents, and generated images report one whole-part `unsupported-semantic` loss.
- Server-tool history parts (`toolCall`, `toolResponse`, `executableCode`, `codeExecutionResult`) never enter the IR: one whole-part `unsupported-semantic` loss each.
- Schemas travel verbatim under INV-1. `parameters` / `parametersJsonSchema` / `responseSchema` / `responseJsonSchema` are opaque raw JSON text; both fields of a pair at once is a structural error. No dialect translation, no loss (Q13a).
- Signatures are opaque (INV-1): never validated beyond non-empty, never rewritten, never placed in a loss detail. A signature on a `functionCall` part belongs to that `ToolUseBlock`; on a text part to that `TextBlock`; on a `thought: true` part to that `ThinkingBlock`.
- Usage: `Usage.OutputTokens = candidatesTokenCount + thoughtsTokenCount`; `OutputTokensDetails.ReasoningTokens = thoughtsTokenCount`; `InputTokens = promptTokenCount`; `InputTokensDetails.CachedTokens = cachedContentTokenCount`. `totalTokenCount` is derived and reports nothing.
- Stop reasons: decode `STOP` → `end_turn` (`tool_use` if the retained candidate contains a `functionCall`), `MAX_TOKENS` → `max_tokens` zero-loss; filter-class reasons → `refusal` + one `degraded`; everything else (including `OTHER`) → `other` + one `unmapped-value`. Encode `end_turn`/`tool_use` → `STOP`, `max_tokens` → `MAX_TOKENS`, `stop_sequence` → `STOP` + `unmapped-value`, `refusal` → `SAFETY` zero-loss, IR `other` → structural error.
- Synthetic tool IDs: default `gemini_call_<contentIndex>_<partIndex>`; the encoder omits `id` for any ID carrying the configured prefix; native IDs travel verbatim. `WithToolUseIDGenerator(prefix string, gen ToolUseIDGenerator)` injects the suffix; the prefix invariant is enforced by construction.
- Tool results: decode `{"output": X}` → one `TextBlock` (string X as-is, otherwise canonical JSON text); `{"error": X}` → the same text plus `IsError: true`; any other object → one `TextBlock` holding the canonical JSON of the whole object. Encode `IsError:false` → `{"output": <text>}`; `IsError:true` → `{"error": <text>}`; multiple blocks or a non-text block use `functionResponse.parts[]`. A `function_response` native annotation on the `ToolResultBlock` stores the original `response` raw text and is written back verbatim when the content is unchanged.
- Adjacent same-role messages merge on encode (parts concatenated, no loss) except a user message containing a `ToolResultBlock`. Decode does not merge; scattered `functionResponse` contents merge into one IR user message per INV-4.
- Developer-tier system blocks encode with one `degraded` loss. `safetySettings`, `topK`, `thinkingBudget`, and `includeThoughts` travel as `Request.Native` kinds `safety_settings`, `top_k`, `thinking_budget`, `thinking_include_thoughts`, with the cross-face loss behavior of research §5.6.
- Unmapped request fields (`seed`, penalties, `candidateCount`, `labels`, `cachedContent`, `retrievalConfig`, IR `Metadata`, tool `strict`, `DisableParallel`) each produce one `unmapped-field` loss at their own path. Part metadata produces one loss per field.
- Streaming: `message_delta` + `message_done` are emitted when the retained candidate carries `finishReason`; `Flush` only confirms. A blocked prompt chunk terminates as `refusal`. Text parts coalesce; an empty text part without a signature is a no-op. Classic function calls buffer to block close. `partialArgs`/`willContinue` report one `unsupported-semantic` per call and absorb the rest. Repeated stream losses report once per field per stream.
- The `go/internal/deps` whitelist gains `./google/gemini`; the spoke imports only the standard library, `ir`, and `modelmap`.
- Vector totals change in every language's hard-coded assertions in the same commit that lands the vectors.
- Commit granularity: spec → schema/tooling → vectors/totals → one commit per implementation area → integration → docs.

## Review Focus

1. A `functionCall` carrying a signature must encode `thoughtSignature` on that exact part; a signed text part and a signed thought part each put the signature on their own part, never merged.
2. `candidatesTokenCount` excludes thoughts, so `output_tokens` must add `thoughtsTokenCount`; a response where they diverge is pinned by a vector.
3. `parameters` written in Gemini's OpenAPI style must arrive in IR byte-identical and be written back to the same field; `parameters` plus `parametersJsonSchema` together is a structural error.
4. A request history alternate pairing must round-trip: native `id` pairs by `id`, missing IDs pair by `name` + order, and an unmatched or name-mismatched pair is a structural error.
5. Adjacent same-role messages merge on encode, but a user message that carries a tool result is never merged with the following message.
6. A classic stream whose retained candidate never reaches `finishReason` before `Flush` is a structural error, not a silent success.
7. `source: "google"` native tools round-trip through `definition`; a multi-member wire `Tool` splits into several native tools without reordering the other parts of the request.

## Shared Fixtures

These JSON documents are used by the vector task and by the implementation tests. `specVersion` is `0.3.0` everywhere.

**F1 — text request** (`vectors/gemini/nonstream/request-text-*`):

```json
{"model":"gemini-2.5-flash","systemInstruction":{"parts":[{"text":"Be brief."}]},
 "contents":[{"role":"user","parts":[{"text":"Hello"}]}],
 "generationConfig":{"temperature":0.2,"topP":0.9,"maxOutputTokens":64,"stopSequences":["END"]}}
```

Expected IR: one `SystemBlock` text, one user `Message` with one `TextBlock`, `Params{temperature:0.2, top_p:0.9, max_output_tokens:64, stop_sequences:["END"]}`, `Model:"gemini-2.5-flash"`, no losses. From-IR output is the same document without the request-body `model` (the encoder omits it) and with the same field spellings.

**F2 — tool loop request** (`request-tool-loop-*`):

```json
{"contents":[
 {"role":"user","parts":[{"text":"Weather in Paris?"}]},
 {"role":"model","parts":[
   {"text":"Checking.","thoughtSignature":"SIG_TEXT"},
   {"functionCall":{"name":"weather","args":{"city":"Paris"},"id":"native_1"},"thoughtSignature":"SIG_CALL"}]},
 {"role":"user","parts":[
   {"functionResponse":{"name":"weather","response":{"output":"18 C"},"id":"native_1"}}]}]}
```

Expected IR: user text; assistant text (`Signature:"SIG_TEXT"`) + `ToolUseBlock{ID:"native_1", Name:"weather", Input:"{\"city\":\"Paris\"}", Signature:"SIG_CALL"}`; user `ToolResultBlock{ToolUseID:"native_1", Content:[TextBlock "18 C"]}`. No losses.

**F3 — native tools and native options** (`request-native-tools-*`):

```json
{"contents":[{"role":"user","parts":[{"text":"Go"}]}],
 "tools":[{"googleSearch":{}},{"functionDeclarations":[{"name":"clock","description":"Time","parameters":{"type":"OBJECT","properties":{"tz":{"type":"STRING"}},"propertyOrdering":["tz"]}}]}],
 "safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_MEDIUM_AND_ABOVE"}],
 "generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH","includeThoughts":true},"topK":40}}
```

Expected loss: exactly one, `tools[0]` is a native tool `googleSearch` from `google`; it is kept in IR. `tools[1]` yields one function tool whose `input_schema` is the verbatim Gemini `parameters` object with a `function_parameters` native annotation. `safety_settings` and `top_k` and `thinking_include_thoughts` native annotations are present. `thinkingLevel:"HIGH"` → `Params.ReasoningEffort:"high"`. No losses.

**F4 — signed text response** (`response-text-*`):

```json
{"responseId":"resp_1","modelVersion":"gemini-3-pro",
 "candidates":[{"index":0,"content":{"role":"model","parts":[
   {"text":"Thinking...","thought":true},
   {"text":"Answer."},
   {"text":"","thoughtSignature":"SIG_END"}]},"finishReason":"STOP"}],
 "usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":7,"cachedContentTokenCount":2,"totalTokenCount":22}}
```

Expected IR: `ID:"resp_1"`, `Model:"gemini-3-pro"`, content `[ThinkingBlock "Thinking...", TextBlock "Answer." (Signature:"SIG_END")]`, `StopReason:"end_turn"`, `Usage{input_tokens:10, output_tokens:12, input_tokens_details.cached_tokens:2, output_tokens_details.reasoning_tokens:7}`, no losses. The empty signed part attaches its signature to the open text block.

**F5 — tool response** (`response-tools-*`):

```json
{"responseId":"resp_2","modelVersion":"gemini-3-pro",
 "candidates":[{"index":0,"content":{"role":"model","parts":[
   {"functionCall":{"name":"weather","args":{"city":"Paris"}},"thoughtSignature":"SIG_FIRST"},
   {"functionCall":{"name":"clock","args":{"tz":"UTC"}}}]},"finishReason":"STOP"}],
 "usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":3}}
```

Expected IR: two `ToolUseBlock`s; IDs `gemini_call_0_0` and `gemini_call_0_1`; the first carries `Signature:"SIG_FIRST"`; `StopReason:"tool_use"`; `output_tokens:3`; no losses. Encoding back omits both synthetic `id` fields.

**F6 — blocked response** (`response-refusal-*`):

```json
{"promptFeedback":{"blockReason":"SAFETY","safetyRatings":[{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","probability":"HIGH"}]}}
```

Expected IR: `StopReason:"refusal"`, empty content, one `degraded` loss at `promptFeedback.blockReason`, and one `unmapped-field` at `promptFeedback.safetyRatings[0].category` (and its `probability` field).

**F7 — text stream** (`stream/stream-text-*`): three chunks — thought text, visible text, then `{"text":"","thoughtSignature":"SIG_END"}` with `finishReason:"STOP"` and cumulative usage. Expected IR stream: `message_start` (`responseId`, `modelVersion`), thinking block with its delta, text block with its text delta and one trailing `signature_delta`, `message_delta(end_turn, usage)`, `message_done`.

**F8 — tool stream** (`stream/stream-tools-*`): one chunk with a completed `functionCall` carrying a signature and `finishReason:"STOP"`. Expected IR stream: `content_block_start` for the tool block with `signature` on the start block, `content_block_stop`, `message_delta(tool_use)`, `message_done`. Synthetic ID `gemini_call_0_0`.

**F9 — blocked stream** (`stream/stream-refusal-*`): a chunk with only `promptFeedback.blockReason` then no more chunks. Expected IR stream: `message_delta(refusal)` plus `degraded`, then `message_done`; `Flush` succeeds.

## Vector Corpus

`vectors/gemini/` (20 files):

| Mode | File stems |
|---|---|
| nonstream request | `request-text-to-ir`, `request-text-from-ir`, `request-tool-loop-to-ir`, `request-tool-loop-from-ir`, `request-multimodal-to-ir`, `request-multimodal-from-ir`, `request-native-tools-to-ir`, `request-native-tools-from-ir` |
| nonstream response | `response-text-to-ir`, `response-text-from-ir`, `response-tools-to-ir`, `response-tools-from-ir`, `response-refusal-to-ir`, `response-refusal-from-ir` |
| stream | `stream-text-to-ir`, `stream-text-from-ir`, `stream-tools-to-ir`, `stream-tools-from-ir`, `stream-refusal-to-ir`, `stream-refusal-from-ir` |

Multimodal fixture: one user content with `inlineData` PNG → `ImageBlock`, `inlineData` PDF → `DocumentBlock`, `fileData` image → `ImageBlock{URL}`, and an audio `inlineData` → one whole-part `unsupported-semantic`; a `videoMetadata` field → one `unmapped-field`.

`vectors/cross/` (32 files): follow the existing `<source>-to-<target>-<fixture>-<direction>.json` naming. For each ordered pair `(gemini, cc)`, `(cc, gemini)`, `(gemini, responses)`, `(responses, gemini)`, `(gemini, anthropic)`, `(anthropic, gemini)`:

- nonstream request: `gemini-to-<face>-tool-loop-request.json` and `<face>-to-gemini-tool-loop-request.json` (6), alternating the tool-loop and native-tools fixtures.
- nonstream response: `gemini-to-<face>-signed-text-response.json` and `<face>-to-gemini-tool-response.json` (6).
- stream: `<source>-to-<target>-text.json`, `-tool-arguments.json`, `-thinking.json` for both directions of each pair (18).
- `jev-to-gemini-request.json` and `gemini-to-jev-response.json` (2).

Existing cross directories: place them under `vectors/cross/nonstream/` and `vectors/cross/stream/` with the `gemini-` prefix so all languages' cross runners select by endpoint and skip unsupported faces.

Total: **708 vectors** (656 + 52). Update every assertion that counts the whole suite (`ts/test/vectest.test.ts`, `python/tests/test_vectest.py`, `rust/crates/oxa-vectest/tests/load.rs`, `spec/README.md`) to 708. Update assertions that count *loaded* cross vectors (for example `python/tests/test_cross_vectors.py`) to the new loaded totals. Do **not** change assertions that count *executed* pair matches in languages without a Gemini converter (for example the C++ cross executed count): their runners select by endpoint, so those totals stay unchanged.

---

### Task 1: Specification

**Files:**
- Create: `spec/18-mapping-google-gemini.md` (English, rule IDs `N-GM-1` … `N-GM-40`)
- Modify: `spec/00-scope-and-architecture.md` (face list and architecture diagram)
- Modify: `spec/15-native-request-options.md` (§5 native-kind catalog gains the Google kinds)
- Modify: `spec/20-streaming-semantics.md` (§2 adds the Gemini profile `N-S-12`; catalog row)
- Modify: `spec/21-capability-matrix.md` (3×3 → 4×4, §6 lifecycle, §9 locking)
- Modify: `spec/90-glossary.md` (`GM` terms)
- Modify: `spec/README.md` (face list, reading order, vector total)
- Modify: `spec/CHANGELOG.md`, `CHANGELOG.md`

**Interfaces:**
- Produces: every rule and exact loss detail Tasks 2–11 implement. Each normative rule in spec/18 gets a number and a one-line statement; ambiguous points from the research record are pinned here:
  - N-GM-5: request-body `model` absent → `WithRequestModel`, else `""`; a present `model` always wins.
  - N-GM-8: a `Tool` item with `functionDeclarations` plus any builtin member yields function tools plus one native tool per builtin member, in source order.
  - N-GM-12: `Part` known-field set is exactly the wire fields the plan maps; every other part field is `unmapped-field` at `contents[i].parts[j].<field>`.
  - N-GM-17: `functionResponse.response` missing or not an object is a structural error; `functionCall.args` absent becomes `"{}"`.
  - N-GM-21: encode order — merged same-role messages, then `systemInstruction` separately, then `tools`, then `toolConfig`, then `generationConfig`, then `safetySettings`.
  - N-GM-24: stream loss dedupe key is `(field, path-without-index)`; the first occurrence reports.
  - N-GM-27: JSON-array framing is the caller's concern; the package consumes one parsed `GenerateContentResponse` chunk at a time.
  - N-GM-31: exact loss details for the new face are listed verbatim in §8 (one row per item from research §6).
- The changelogs add one 3.4.0 bullet each.

- [ ] **Step 1: Write spec/18** with sections: 1 scope, 2 wire facts, 3 request decode (`N-GM-1..N-GM-20`), 4 request encode, 5 response decode, 6 response encode, 7 streaming profile, 8 loss catalog, 9 examples.
- [ ] **Step 2: Apply the five cross-cutting edits** (00 face list, 15 kind catalog, 20 profile, 21 matrix, 90 terms).
- [ ] **Step 3: README** — face list gains Gemini, reading order places 18 after 17, suite size says 708.
- [ ] **Step 4: Verify** — `make check-constants` passes; `rg -c 'N-GM-' spec/18-mapping-google-gemini.md` is at least 30; `rg -n 'Gemini' spec/README.md` finds the face row.
- [ ] **Step 5: Commit** — `docs(spec): define the Google Gemini mapping`

Timebox: 90 minutes.

---

### Task 2: Schema and tooling

**Files:**
- Modify: `spec/schema/vector.schema.json` (`$defs.endpoint.protocol` gains `"gemini"`)
- Modify: `go/internal/vectest/load.go` if it validates protocol names (add `gemini`)
- Modify: `ts/test/vectest.test.ts`, `python/tests/test_vectest.py`, `rust/crates/oxa-vectest/tests/load.rs` only if they enumerate protocols

**Interfaces:**
- Produces: vector validation and language loaders accept `"protocol": "gemini"`.

- [ ] **Step 1: Add the enum value** and run `make vectors`. Expected: pass with the 656 existing vectors.
- [ ] **Step 2: Add loader support** where a protocol name is enumerated; run each loader.
- [ ] **Step 3: Commit** — `feat(vectors): accept the gemini protocol endpoint`

Timebox: 20 minutes.

---

### Task 3: Golden vectors and totals

**Files:**
- Create: the 20 `vectors/gemini/` files and 32 `vectors/cross/` files from the Vector Corpus.
- Modify (generated): `vectors/manifest.json`
- Modify: the five languages' hard-coded totals and `spec/README.md`
- Test: each language's vector loader

**Interfaces:**
- Consumes: Task 1's rules, Task 2's schema.
- Produces: the executable contract Tasks 4–10 make green.

- [ ] **Step 1: Author the 20 face vectors.** For `to-ir`, write the expected IR by hand from spec/18; for `from-ir`, write the expected wire document by hand. Do not generate expected values from the future implementation.
- [ ] **Step 2: Author the 32 cross vectors** by composing the same fixtures through the IR; source/target endpoints name the protocol, `conversion` is `protocol-to-protocol`, `expected_losses` is the concatenation in the runtime's unordered comparison form.
- [ ] **Step 3: Regenerate** — `go -C go run ./cmd/veccheck -root .. -write-manifest`, then `go -C go run ./cmd/veccheck -root ..` and `-check-manifest`. Expected: 708 vectors.
- [ ] **Step 4: Update totals** in all five languages and `spec/README.md` to 708.
- [ ] **Step 5: Confirm red** — `go -C go test ./...` fails with the gemini vectors; other languages' own-face suites stay green (their cross runners select by endpoint).
- [ ] **Step 6: Commit** — `test(vectors): lock the Google Gemini face and cross conversions`

Timebox: 120 minutes.

---

### Task 4: Wire types and request decode

**Files:**
- Create: `go/google/gemini/types.go`, `go/google/gemini/options.go`, `go/google/gemini/decode.go`, `go/google/gemini/rawjson.go`
- Create: `go/google/gemini/decode_test.go`
- Test: `go/google/gemini/vectest_test.go` adapter (nonstream request)

**Interfaces:**
- Produces: `type Request`, `Response`, `Candidate`, `Content`, `Part`, `FunctionCall`, `FunctionResponse`, `Tool`, `FunctionDeclaration`, `ToolConfig`, `GenerationConfig`, `ThinkingConfig`, `SafetySetting`, `UsageMetadata`, `PromptFeedback`; unknown wire fields captured for auditing and never re-emitted.
- `func DecodeRequest(wire *Request, opts ...Option) (*ir.Request, []ir.Loss, error)` and `func DecodeRequestJSON(raw []byte, opts ...Option) (*ir.Request, []ir.Loss, error)`.
- `func WithRequestModel(model string) Option`, `func WithModelMap(t modelmap.Table) Option`, `func WithToolUseIDGenerator(prefix string, gen ToolUseIDGenerator) Option` with `type ToolUseIDContext struct { ContentIndex, PartIndex int; Name, Input string }`, `type ToolUseIDGenerator func(ToolUseIDContext) string`.

- [ ] **Step 1: Write `decode_test.go`** — cases named `TestDecodeRequestText`, `TestDecodeRequestToolLoop`, `TestDecodeRequestNativeTools`, `TestDecodeRequestMultimodal`, `TestDecodeRequestMissingModelUsesOption`, `TestDecodeRequestContiguousSameRoleKept`, `TestDecodeRequestSchemaDialectConflict` (both members of a schema pair → structural error), `TestDecodeRequestToolPairingMismatch` (response name unmatched or conflicting with its call → structural error). Assert exact IR fields and the fixture loss lists.
- [ ] **Step 2: Run, expect FAIL** — `go -C go test ./google/gemini`.
- [ ] **Step 3: Implement** decode per spec/18 §3. Raw `args`, `response`, and schema objects are stored as canonical compact JSON text only when they are not already raw bytes; preserve raw bytes whenever the source is raw.
- [ ] **Step 4: Run, expect PASS** — the Step 2 command and `gofmt -l google/gemini`.
- [ ] **Step 5: Commit** — `feat(go): decode Gemini requests into the IR`

Timebox: 90 minutes.

---

### Task 5: Request encode

**Files:**
- Create: `go/google/gemini/encode.go`, `go/google/gemini/encode_json.go`
- Create: `go/google/gemini/encode_test.go`
- Test: the nonstream request vectors

**Interfaces:**
- Produces: `func EncodeRequest(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error)` and `EncodeRequestJSON`.
- Encoder rules: omit request-body `model`; merge adjacent same-role messages except a user message carrying a `ToolResultBlock`; `systemInstruction` from `SystemBlock`s with developer tiers reporting `degraded`; `tools` from function tools (schema verbatim) and native tools (`source: "google"` split into member tools) with every other native source reporting one `unsupported-semantic` at `tools[i]`; `toolConfig` from `ToolChoice`; `generationConfig` from `Params` plus native `top_k`/`thinking_*`; `safetySettings` from the native kind.

- [ ] **Step 1: Write `encode_test.go`** — `TestEncodeRequestTextOmitModel`, `TestEncodeRequestToolLoopOmitsSyntheticID`, `TestEncodeRequestNativeToolsWritesMemberObjects`, `TestEncodeRequestMergesAdjacentSameRole`, `TestEncodeRequestDoesNotMergeToolResultTurn`, `TestEncodeRequestDeveloperSystemDegraded`, `TestEncodeRequestToolChoiceModes`, `TestEncodeRequestParamsAndNativeOptions`, `TestEncodeRequestUnsignedFunctionCallDegraded`.
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement** per spec/18 §4. `WithToolUseIDGenerator` applies to decode only; encode only recognizes the prefix.
- [ ] **Step 4: Run, expect PASS** including the four request from-ir vectors.
- [ ] **Step 5: Commit** — `feat(go): encode IR requests as Gemini generateContent`

Timebox: 90 minutes.

---

### Task 6: Response decode

**Files:**
- Modify: `go/google/gemini/decode.go`, `decode_test.go`
- Create: `go/google/gemini/response_decode_test.go`

**Interfaces:**
- Produces: `func DecodeResponse(wire *Response, opts ...Option) (*ir.Response, []ir.Loss, error)` and `DecodeResponseJSON`.

- [ ] **Step 1: Write failing tests** — `TestDecodeResponseSignedText`, `TestDecodeResponseToolCallsAndUsage`, `TestDecodeResponseBlockedPrompt`, `TestDecodeResponseFiltersCandidates`, `TestDecodeResponseFinishReasons`, `TestDecodeRefusalBlockIsDegradedOnEncode` (the last one is Task 7's behavior and lives in the encode test file).
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement** per spec/18 §5: only `candidates[0]`; `finishReason` table; usage sum; `promptFeedback.blockReason` refusing.
- [ ] **Step 4: Run, expect PASS** including the three response to-ir vectors.
- [ ] **Step 5: Commit** — `feat(go): decode Gemini responses into the IR`

Timebox: 70 minutes.

---

### Task 6b: Cross-face Gemini native kinds

**Files:**
- Modify: `go/ir/native.go` (`appendAnnotationLoss`: the `source: "google"` branch; add exported kind constants)
- Modify: `go/anthropic/messages/request_native.go` (write `top_k` from a `google` annotation)
- Test: `go/ir/native_test.go`, `go/anthropic/messages/request_native_test.go`, and cross vectors from Task 3

**Interfaces:**
- Consumes: Task 6's decoded native kinds.
- Produces: `NativeSourceGoogle`, `NativeKindSafetySettings`, `NativeKindThinkingIncludeThoughts`, `NativeKindFunctionResponse`, `NativeKindFunctionParameters`, `NativeKindResponseSchema`, `NativeKindResponseJSONSchema`, `NativeKindResponseMimeType`, `NativeKindTextEnumMime`, `NativeKindThinkingLevel` constants. Cross-face loss behavior per spec/15 §3.9 and spec/18 L26–L29. Gemini-side encoding is Task 5; this task only fixes the other three faces.

- [ ] **Step 1: Write failing tests** — `TestGoogleNativeKindLosses` across CC/RE/AN targets: safety settings `unsupported-semantic`; includeThoughts `unmapped-field`; topK silent on Anthropic and `unmapped-field` on CC/RE; thinking budget degraded when projected, unmapped when a level exists; `function_response`/schema kinds silent. Add an Anthropic encode test asserting `top_k` is written from a `google` annotation.
- [ ] **Step 2: Run, expect FAIL** — today every google annotation reports `unsupported native option source "google"`.
- [ ] **Step 3: Implement** the `google` branch in `appendAnnotationLoss` and the Anthropic `top_k` write-back. Do not touch anthropic/openai sources.
- [ ] **Step 4: Run, expect PASS** — `go -C go test ./ir ./anthropic/messages`.
- [ ] **Step 5: Commit** — `feat(go): report Gemini native kinds on the other faces`

Timebox: 50 minutes.

---

### Task 7: Response encode

**Files:**
- Modify: `go/google/gemini/encode.go`
- Create: `go/google/gemini/response_encode_test.go`

**Interfaces:**
- Produces: `func EncodeResponse(resp *ir.Response, opts ...Option) (*Response, []ir.Loss, error)` and `EncodeResponseJSON`.
- `RefusalBlock` becomes a text part with one `degraded` loss; `stop_sequence` reports `unmapped-value`; IR `other` is a structural error; usage emits `candidatesTokenCount = output - reasoning`, `thoughtsTokenCount = reasoning`, `promptTokenCount`, `cachedContentTokenCount`.

- [ ] **Step 1: Write failing tests** — `TestEncodeResponseTextAndSignature`, `TestEncodeResponseToolCallsWithSignature`, `TestEncodeResponseUsageSplitsThoughts`, `TestEncodeResponseRefusalIsDegraded`, `TestEncodeResponseStopSequenceLoss`, `TestEncodeResponseOtherStopIsError`.
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement** per spec/18 §6.
- [ ] **Step 4: Run, expect PASS** including the three response from-ir vectors.
- [ ] **Step 5: Commit** — `feat(go): encode IR responses as Gemini candidates`

Timebox: 70 minutes.

---

### Task 8: Stream decoder

**Files:**
- Create: `go/google/gemini/streamin.go`, `go/google/gemini/streamin_test.go`

**Interfaces:**
- Produces: `func NewStreamDecoder(opts ...Option) *StreamDecoder`; `Feed(chunk *Response)`, `FeedJSON(raw []byte)`, `Flush()`, `Losses()`.
- Grammar: one `message_start` on the first chunk using `responseId`/`modelVersion`; text coalescing; empty unsigned text no-op; signature placement rules; function calls buffered to close (synthetic ID); `partialArgs`/`willContinue` one loss and absorption; terminal on `finishReason`; blocked prompt refusal.

- [ ] **Step 1: Write failing tests** — `TestStreamDecodeTextWithTrailingSignature`, `TestStreamDecodeToolCallSignature`, `TestStreamDecodeBlockedPrompt`, `TestStreamDecodeRequiresFinishReason`, `TestStreamDecodePartialArgsIsUnsupported`, `TestStreamDecodeUsageTakesLastCumulative`.
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement** per spec/18 §7 and N-S-12.
- [ ] **Step 4: Run, expect PASS** including the three stream to-ir vectors.
- [ ] **Step 5: Commit** — `feat(go): decode Gemini stream chunks into IR events`

Timebox: 100 minutes.

---

### Task 9: Stream encoder

**Files:**
- Create: `go/google/gemini/streamout.go`, `go/google/gemini/streamout_test.go`

**Interfaces:**
- Produces: `func NewStreamEncoder(opts ...Option) *StreamEncoder`; `Apply(ev ir.Event) ([]*Response, []ir.Loss, error)`.
- Every emitted chunk carries `responseId` and `modelVersion`; `message_start` emits nothing; text/thinking deltas each emit one chunk with that part; a tool block emits one completed `functionCall` chunk at block stop (omitting synthetic IDs); `message_delta` emits the terminal chunk with `finishReason` and usage.

- [ ] **Step 1: Write failing tests** — `TestStreamEncodeTextAndSignatureDelta`, `TestStreamEncodeThinkingDelta`, `TestStreamEncodeToolBlockAtStop`, `TestStreamEncodeTerminalChunk`, `TestStreamEncodeOmitsSyntheticID`, `TestStreamEncodeRejectsEventAfterDone`.
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement** per spec/18 §7.
- [ ] **Step 4: Run, expect PASS** including the three stream from-ir vectors.
- [ ] **Step 5: Commit** — `feat(go): encode IR events as Gemini stream chunks`

Timebox: 100 minutes.

---

### Task 10: Harness, samples, and dependency boundary

**Files:**
- Create: `go/google/gemini/vectest_test.go`, `go/google/gemini/stream_vectest_test.go`
- Modify: `go/internal/vectest/*` only if the harness needs a Gemini chunk adapter hook
- Modify: `go/internal/deps/deps_test.go` (`spokePackages` gains `./google/gemini`)
- Create: `go/google/gemini/example_test.go`
- Modify: `go/go.mod` only if a new module dependency is required; none is planned

**Interfaces:**
- Produces: `NonstreamConverter`/`StreamConverter` adapters that decode chunks through `encoding/json`, mirroring the pattern in `go/openai/chatcompletions/vectors_test.go`; cross runs for all six ordered pairs plus Jev.

- [ ] **Step 1: Add the adapters and run all vectors** — `go -C go test ./google/gemini -run 'TestGemini' -count=1`. Expected: 20 face vectors pass.
- [ ] **Step 2: Register the spoke in deps** and run `go -C go test ./internal/deps`. Expected: pass; any import outside stdlib/ir/modelmap fails.
- [ ] **Step 3: Add cross tests** — all six pairs, both directions, nonstream and stream, plus Jev request/response. Expected: pass.
- [ ] **Step 4: Commit** — `test(go): run the Gemini vector suite and enforce the spoke boundary`

Timebox: 80 minutes.

---

### Task 11: Delivery documentation

**Files:**
- Create: `docs/gateway-openai-client-to-gemini-upstream.md`
- Create: `testdata/stream-fragment-corpus.json` (or append to the existing corpus if one already exists under that name)
- Modify: `README.md` (support matrix row, feature bullets)
- Modify: `ci/consumers/` Go example to import the Gemini package
- Test: existing consumer smoke locally

**Interfaces:**
- Produces: the gateway guide covering the three risks from research §8 — cross-provider signature refill or `skip_thought_signature_validator`, schema dialect pass-through, same-role alternation — plus a runnable Go snippet using `DecodeRequestJSON`/`EncodeRequestJSON` and stream adapters.

- [ ] **Step 1: Write the guide** with the three risk sections and runnable snippets.
- [ ] **Step 2: Add the SSE fragment corpus** with at least the three stream fixtures serialized as `data:` lines; assert `go/sse` still frames them without semantic inspection.
- [ ] **Step 3: Update README and the consumer example**, then run `make vectors` and the Go consumer smoke.
- [ ] **Step 4: Commit** — `docs: add the Gemini gateway guide and delivery artifacts`

Timebox: 60 minutes.

---

### Task 12: Full verification

- [ ] **Step 1: Local gates** — `make test lint fmt vectors check-modulepath check-constants && go -C go run ./cmd/veccheck -root .. -check-manifest && go -C go test -count=1 ./... && go -C go vet ./...`.
- [ ] **Step 2: Confirm the corpus** — `git diff --name-status main...HEAD -- vectors | awk '{print $1}' | sort | uniq -c` shows the new files and one manifest; no vector name removed; totals are 708 in all five languages.
- [ ] **Step 3: Report** — list commits and results. Do not push or open a pull request.

Timebox: 40 minutes.

## Execution Notes

- **Ruling — cross-face Gemini native kinds need a face task.** The original plan folded `safety_settings`, `top_k`, and the thinking kinds into the Gemini package, but cross vectors encode Gemini-decoded IR through the existing CC/RE/AN faces, whose shared `appendAnnotationLoss` currently rejects every `google` annotation as an unknown source. Task 6b was added to fix that central path and the Anthropic `top_k` write-back. Cost if wrong: three extra files of churn, but without it every cross vector reports a wrong loss.
- **Ruling — vector corpus scope.** The plan's 32 cross vectors and the full 4×4 pair matrix proved too wide for one verified pass: every cross-stream runner (Go, TS, Python, C++) fails a registered pair with no vectors, and hand-authored raw spans (`args`, `response`, `safetySettings`) are byte-sensitive under INV-1. Task 3 landed 21 Gemini-face vectors plus 4 locking cross vectors (spec/21 §4.1/§5.1 anchors), suite at **681**. The remaining 25 cross vectors and the pairs they lock are follow-up work; TS/Python/C++ runners skip `gemini`-protocol vectors with an in-code note until their waves land.
- **Task 3/10 — verified, 2026-11-28.** Hand-authored vectors caught three real implementation defects before commit: IR `ToolUseBlock.Input` must be a JSON string token (not the raw wire object), the stream encoder skipped INV-5 fragment replay and grammar checks, and the custom-prefix `WithToolUseIDGenerator` leaked synthetic response ids. The Gemini stream decoder also buffers classic calls and replays them as one input fragment so strict INV-5 checking passes. Suites: Go `go test ./...`, TS 313 (via `npm run test:node` from `ts/`), Python 242, Rust workspace + clippy, C++ 18/18, `veccheck -check-manifest` 681.
- **Correction — cross-vector count.** The previous entry's “remaining 25” was an arithmetic error: 4 of the planned 32 cross vectors had landed, leaving 28. After the next 11 cross vectors, 17 of the planned 32 remain. The face corpus contains 21 vectors (one more than the planned 20), so completing all 32 cross vectors would produce 709 total, not 708.
- **Progress, 2026-11-28.** The suite now contains 692 vectors: 21 Gemini face vectors and 15 Gemini cross vectors (9 nonstream, 6 stream). The Go runner executes Gemini text streams in all six directions and both Jev nonstream directions. The C++ cross runner now skips Gemini only when no Gemini converter is registered; a regression test verifies registration triggers dispatch. The gateway guide and Go consumer example have been started. Remaining: 17 planned cross vectors (including tool and thinking streams), remaining Task 11 delivery artifacts, and Task 12 full verification.
- **Open implementation gaps.** The earlier progress note incorrectly marked Tasks 4–9 complete: `encodeFunctionResponse` still returns `not implemented` for multiple or non-text tool-result blocks, and the full stream and loss matrix has not been established by golden vectors. These tasks remain in progress; do not treat passing existing unit tests as conformance.
- **Ruling — thinking signatures use the part-level loss paths.** Both `encodeFunctionResponse` gaps and the full 32-vector matrix (plus the four extra text requests) are now closed; the suite is **713** vectors. While authoring the thinking cross streams, the CC and RE encoders were found to report thinking-block signatures at `events[<block index>].delta.signature` (and RE deferred a start-carried signature to the block stop). spec/20 §9, N-CC-12, and N-R-13 now cover `thinking` blocks explicitly and pin `events[e].block` / `events[e].delta` with `e` the 0-based event ordinal; the Go encoders were aligned and the vectors pin the result. Cost if wrong: TS, Rust, Python, and C++ still use their own spellings (TS CC `events[ordinal].delta`, Python `events[index].delta.signature`, Rust/C++ `events[ordinal].delta.signature`); their Gemini waves must align these paths before the shared cross vectors run there. That divergence predates this wave and is recorded here rather than fixed cross-language in it.
- **Task 11/12 progress, 2026-11-28.** The gateway guide, the opaque SSE corpus (`testdata/gemini-sse-corpus.json`, three frames, one-byte reader), the README matrix row, and the Go consumer smoke are in place. The consumer smoke surfaced a Wave 0a regression in `ci/consumers/rust/src/main.rs` (missing `signature: None`), now fixed. Verification: Go suite, `vet`, `gofmt`, TS 313, Python 242, Rust workspace, C++ 18/18, `veccheck` 713/714. No push or pull request was made.

## Out of Scope

- The TypeScript, Rust, Python, and C++ Gemini spokes; this plan is the Go wave.
- JSON-array stream framing, the OpenAI-compatible endpoint, and the Interactions API.
- OpenAPI dialect translation, grounding citation projection, server-tool history fidelity, and a signature-source marker.
- Model aliases and capability logic.
- Version tags and releases.
- **Cross-language port complete, 2026-11-28.** The TypeScript, Rust, Python, and C++ Gemini spokes now implement face → IR and IR → face for requests, responses, and streams, and all five languages execute the shared Gemini face vectors (21), nonstream cross vectors (18), and stream cross vectors (18). Alembic findings fixed along the way: URL media blocks now keep `media_type` in the Python and C++ IR codecs; Python and C++ central native-annotation loss handlers recognize `source: "google"`; the Python Anthropic face writes back `top_k`; the Python Anthropic response decoder accepts a null `stop_sequence`; and the C++ Gemini stream decoder no longer drops `message_start`.
- **Verification, 2026-11-28.** Go `make test lint fmt vectors check-modulepath check-constants` and `veccheck -check-manifest` (713/714). TypeScript `check`, architecture, `test:node` (368), web, package, consumer. Rust `fmt --check`, `clippy -D warnings`, workspace tests. Python 249 unittest tests; ruff/mypy baselines unchanged in kind (pre-existing diagnostics remain). C++ build and `ctest` 18/18, including the Gemini face (15 nonstream, 6 stream) and cross lanes (151 nonstream, all cross-stream pairs). No push or pull request.
