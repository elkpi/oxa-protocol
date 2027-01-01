# 18 — Mapping Google Gemini

Status: ready. Applies from implementation version 3.4.0. The IR contract stays `0.3.0`.

This document maps Google Gemini native `POST /v1beta/models/{model}:generateContent` and `:streamGenerateContent` to the intermediate representation (IR). Rule IDs use the `N-GM-*` prefix. The generic streaming rules are in [20](20-streaming-semantics.md); the loss policy is in [02](02-loss-policy.md).

## 1. Scope

- Gemini is a conversational face: `contents[]` maps to `Message[]`, `parts[]` to `Block[]`.
- Included: text, thinking summaries, part-level thought signatures, images, PDFs, function declarations, function calls and responses, built-in tool declarations as `source: "google"` native tools, generation settings, tool choice, safety settings, and both stream profiles.
- Excluded: the OpenAI-compatible endpoint, the Interactions API, JSON-array stream framing (the caller supplies one parsed chunk at a time, `N-GM-27`), server-tool history, OpenAPI dialect translation, and model aliases. Grounding citation projection is not a default mapping; it is an explicit-entry companion (§5.1).
- Only `candidates[0]` enters the IR (`N-GM-15`).

## 2. Wire facts

- The endpoint is `POST /v1beta/models/{model}:generateContent`; the streaming endpoint is `:streamGenerateContent`, served as SSE with `?alt=sse` or as a JSON array. oxa consumes one parsed `GenerateContentResponse` object per call.
- The request body MAY carry `model`. A present body `model` wins; otherwise `WithRequestModel` supplies it; otherwise `Request.Model` is empty (`N-GM-5`).
- `streamGenerateContent` chunks repeat `responseId` and `modelVersion` and carry cumulative `usageMetadata`. `finishReason` appears only on the final chunk of the retained candidate.
- Function-call argument deltas (`partialArgs`, `willContinue`) are a Vertex-only preview and are not supported (`N-GM-60`).

## 3. Request decode — Gemini → IR

**N-GM-1.** `systemInstruction.parts[]` maps one part to one `SystemBlock`. A `role: "model"` system part is a structural error. Non-text system parts are structural errors (the wire documents text only).

**N-GM-2.** `contents[].role` maps `user` → `RoleUser`, `model` → `RoleAssistant`. An absent role is accepted only on `contents[0]` and means `user`; an absent role elsewhere, or any other value, is a structural error.

**N-GM-3.** `contents[].parts[]` map in order. Decoding does not merge adjacent contents with the same role.

**N-GM-4.** A `text` part maps to `TextBlock`, or to `ThinkingBlock` when `thought: true`. `thoughtSignature` maps to that block's `signature`. An empty text part without a signature is a no-op in streams and maps to an empty `TextBlock` in a document.

**N-GM-5.** `model` resolution follows §2.

**N-GM-6.** `inlineData`/`fileData` require a non-empty string `mimeType`; a missing, `null`, non-string, or empty value is a structural error. `inlineData`/`fileData` with an `image/*` MIME type map to `ImageBlock`; `application/pdf` maps to `DocumentBlock`. Request-side audio follows [19](19-audio-input.md), N-AUD-3. Video, other document types, generated images, and response-side audio are unsupported media (`N-GM-18`).

**N-GM-7.** Every part field outside the mapped set (`videoMetadata`, `documentMetadata`, `mediaResolution`, `mediaProcessing`, `partMetadata`, and any unknown field) reports one `unmapped-field` loss at `contents[i].parts[j].<field>` and does not enter the IR. `displayName` and any other unmapped member inside `inlineData` or `fileData` report at their exact source path, `contents[i].parts[j].inlineData.<field>` or `contents[i].parts[j].fileData.<field>`. Media members are audited for every media MIME, not only audio. Unknown members inside `functionCall` and `functionResponse` are audited the same way, at `contents[i].parts[j].functionCall.<field>` and `contents[i].parts[j].functionResponse.<field>`.

**N-GM-8.** A `functionCall` part maps to `ToolUseBlock`. `name` is required. `args`, when present, must be a JSON object and becomes the block's raw `input` text; an absent `args` becomes `"{}"`. `thoughtSignature` maps to the block signature. A missing `id` is synthesized as `gemini_call_<contentIndex>_<partIndex>`; `WithToolUseIDGenerator(prefix, gen)` replaces the suffix and the prefix. When the same functionCall thought signature surfaces through the OpenAI-compatibility Chat Completions face, it travels as `extra_content.google.thought_signature` (spec/10 N-CC-18).

**N-GM-9.** A `functionResponse` part maps to `ToolResultBlock`:
- `response` is required and must be a JSON object.
- `{"output": X}` becomes one `TextBlock`; X is used as-is when it is a string, otherwise as compact JSON text. If both `output` and `error` are present, `output` takes precedence.
- `{"error": X}` becomes the same text with `IsError: true` when `output` is absent.
- Compact JSON removes insignificant whitespace from the original JSON token while preserving member order, number spelling, and string escapes. When original text is unavailable, serialize the in-memory value compactly.
- `{"output": null}` and `{"error": null}` are present keys and project to `null` (not an empty string).
- Any other object becomes one `TextBlock` holding its canonical compact JSON.
- The original `response` text is stored in a `function_response` native annotation on the block when decoding a request. [15](15-native-request-options.md) §2 forbids native annotations in `Response.Content`, so a response candidate maps the same part to the block without the annotation.
- `parts[]`, when present, maps each text, `inlineData`, or `fileData` part to an additional block after the response-derived block. When the array is non-empty, an empty response-derived text block is omitted for both `output` and `error`. An `error` still sets `IsError` even when its text is omitted. An unsupported part kind reports one `unsupported-semantic` loss at `contents[i].parts[j].functionResponse.parts[k]` and does not enter the IR.
- Encoding is the inverse: one text block whose annotation still projects to both its text and its `IsError` value restores the original `response` object verbatim, including an explicit `null` payload or a body with neither `output` nor `error`; otherwise it writes `{"output": X}` or `{"error": X}`. Multiple blocks or any non-text block write those blocks to `functionResponse.parts[]` with `response` `{"output": ""}`, or `{"error": ""}` when `IsError` is true.
- The `tool_use_id` pairs to a preceding call: by `id` when both sides carry one, otherwise by `name` plus encounter order. A missing match or a `name` conflict is a structural error.

**N-GM-10.** Scattered `functionResponse` parts across several consecutive user contents merge into one IR user message at the first such content per INV-4. Intervening user contents, including supported media, merge into that message as well; user contents after the last result-bearing content stay separate. The merged message lists `ToolResultBlock`s in the order of the preceding assistant's `ToolUseBlock`s, regardless of the order the wire presents them (INV-3). A response associated with a call outside that assistant message is a structural error. A `functionResponse` outside user content and an assistant call without a result in its immediately following IR user message are structural errors.

**N-GM-11.** `tools[]` items:
- `functionDeclarations[]` map to function `Tool`s. `name` is required. `description` is optional. `parameters` and `parametersJsonSchema` are mutually exclusive; the chosen field is stored verbatim as the tool's `input_schema` and remembered with a `function_parameters` native annotation. `response` and `responseJsonSchema` are likewise mutually exclusive and preserved with a `response_schema` or `response_json_schema` annotation; an IR tool carrying both annotations is a structural error on encode.
- Any other single member (`googleSearch`, `googleSearchRetrieval`, `codeExecution`, `urlContext`, `fileSearch`, `googleMaps`, `mcpServers`, `computerUse`, and unknown built-ins) becomes one native `Tool` with `source: "google"`, `name` equal to the member key, and `definition` the one-member object text with the member value preserved verbatim ([16](16-native-tool-declarations.md), N-NT-1).
- One item with `functionDeclarations` plus other members yields the function tools first, then one native tool per other member in source order.

**N-GM-12.** An item that has neither `functionDeclarations` nor any other member is a structural error. A name-less function declaration is a structural error.

**N-GM-13.** `toolConfig.functionCallingConfig.mode` maps `AUTO` → `auto`, `NONE` → `none`, `ANY` → `any`, and `ANY` with exactly one `allowedFunctionNames` entry → `{mode: "tool", name}`. `ANY` with several names reports one `degraded` loss and stays `any` (`N-GM-33`). `VALIDATED` reports one `degraded` loss and becomes `auto`.

**N-GM-14.** `generationConfig` maps:
- `temperature` → `Params.Temperature`; `topP` → `Params.TopP`; `maxOutputTokens` → `Params.MaxTokens`; `stopSequences` → `Params.StopSequences`.
- `responseLogprobs` → `Params.Logprobs`; `logprobs` → `Params.TopLogprobs`.
- `responseMimeType` + schema → `Params.ResponseFormat`: `application/json` with `responseJsonSchema` → `json_schema` (schema text verbatim, `response_schema` kind `response_json_schema`); `application/json` without a schema → `json_object`; `text/plain` → `text`; `text/x.enum` keeps the MIME value in a `text_enum_mime` native annotation. A `generationConfig` that carries both `responseSchema` and `responseJsonSchema` is a structural error, regardless of their order.
- `thinkingConfig.thinkingLevel` → `Params.ReasoningEffort` (`MINIMAL`/`LOW`/`MEDIUM`/`HIGH`/`XHIGH`).
- `thinkingConfig.thinkingBudget` and `includeThoughts`, `topK`, `seed`, penalties, `candidateCount`, `cachedContent`, `retrievalConfig`, `labels`, and any other generation field follow §5 of the research record: the first two travel as native kinds, `topK` as `top_k`, and the remainder report one `unmapped-field` loss at their own path. When `thinkingBudget` appears without a `thinkingLevel`, it also approximates `Params.ReasoningEffort` through the N-NAT-3 §3.1 budget table and records a `{origin: "budget", effort}` projection; encoding back to Gemini restores the exact budget when that effort is unedited.
- `safetySettings[]` maps to the `safety_settings` native kind with the original array text.
- A request-level field not listed in §2 reports one `unmapped-field` loss at its own path.

**N-GM-15.** Only `candidates[0]` maps to the IR response. Each further candidate reports one `unsupported-semantic` loss at `candidates[i]`. Conversion does not validate discarded candidate contents and preserves the retained candidate's original opaque tokens. This selection is a conversion rule; public wire-object deserialization preserves valid additional candidates.

**N-GM-16.** `responseId` → `Response.ID`; `modelVersion` → `Response.Model`. Both are envelopes and report no loss when absent.

**N-GM-17.** Additional candidate fields (`safetyRatings`, `citationMetadata`, `groundingMetadata`, `urlContextMetadata`, `avgLogprobs`, `logprobsResult`, `tokenCount`, `continuationToken`, `finishMessage`) each report one `unmapped-field` loss; `responseId`, `modelVersion`, `modelStatus`, and `serviceTier` follow the same rule when outside the mapped set. For the retained candidate, `candidates[0].index` is structural position, not a mapping candidate: its value is ignored and it reports no loss. When present and non-null, `candidates[0].index` MUST be a signed 64-bit JSON integer; any other value type is a structural error. Additional candidate contents are not validated (N-GM-15). For these losses, `finishMessage` and `continuationToken` count as present only when non-empty, and `avgLogprobs` and `tokenCount` only when non-null; the remaining fields count as present whenever the member exists, including JSON `null` or empty containers. A non-null `finishMessage` or `continuationToken` MUST be a string, `avgLogprobs` MUST be a finite number that does not overflow IEEE-754 binary64 (a JSON number token whose parsed value is non-finite or overflows binary64 is a structural error; a token that underflows parses as zero and is a finite number, locked by the shared `grounding-underflow-logprob` fixture case), and `tokenCount` MUST be a signed 64-bit JSON integer; any other value type is a structural error. The remaining additional candidate fields are opaque JSON and accept any value. The explicit citation entry below replaces the whole-field losses for `citationMetadata` and `groundingMetadata` only; the default entry keeps them unchanged. The `candidates[0]` type rules in this paragraph (including `index`) apply to response decode and to every streaming chunk's retained candidate; the whole-field `unmapped-field` losses in this paragraph are response-decode behavior, while streaming keeps its existing loss behavior and applies N-GM-66 metadata auditing when the explicit citation option is enabled.

**N-GM-18.** Unsupported media and server-tool history (`toolCall`, `toolResponse`, `executableCode`, `codeExecutionResult`) report one whole-part `unsupported-semantic` loss and are dropped. A dropped part produces no further field losses. A part object with no content member recognized by the profile (an empty object, a metadata-only object, or an object containing only unrecognized members) is a structural error, not a loss.

## 4. Request encode — IR → Gemini

**N-GM-19.** `Request.Model` is not written to the body. The caller passes it in the endpoint path.

**N-GM-20.** Adjacent messages with the same role merge by concatenating their parts. A user message that contains a `ToolResultBlock` is never merged with the following message. Merging reports no loss.

**N-GM-21.** `SystemBlock`s become `systemInstruction.parts[]`. A developer-tier block reports one `degraded` loss and is written as an ordinary part. Each non-Google native annotation on a retained system block reports an `unmapped-field` loss at `system[i].native.<kind>`, field `<kind>`, detail `Gemini <kind> has no IR equivalent`.

**N-GM-22.** Function tools become `tools[].functionDeclarations[]`. The strict-schema encoder in [23](24-schema-dialect-compatibility.md) chooses `parameters` or `parametersJsonSchema` from the host planned for that schema, overriding the annotation. Default encoding follows this paragraph: `name`, optional `description`, and `input_schema` verbatim in `parameters` unless a `function_parameters` annotation says the source field was `parametersJsonSchema`. A tool-level `response_schema`/`response_json_schema` annotation writes the declaration's `response`/`responseJsonSchema` member from that annotation. Tool `strict` reports one `unmapped-field` loss. A custom tool declaration reports one `unsupported-semantic` loss and is dropped.

**N-GM-23.** A `source: "google"` native tool is written as a one-member `tools[]` item whose key is the tool name and whose value is the `definition` member value verbatim. A native tool from any other source reports one `unsupported-semantic` loss with the N-NT-3 detail and is dropped. Adjacent Google native tools that came from one wire item are merged back in their original order.

**N-GM-24.** `ToolChoice` maps `auto` → `AUTO`, `none` → `NONE`, `any` → `ANY`, and `{mode:"tool"}` → `ANY` with one `allowedFunctionNames` entry. A tool choice that names a dropped tool is omitted and reports one `unsupported-semantic` loss at `tool_choice` (L30). `disable_parallel` reports one `unmapped-field` loss.

**N-GM-25.** `Params` maps back per `N-GM-14`. `ReasoningEffort: "max"` becomes `XHIGH` with one `degraded` loss. `Verbosity`, `Metadata`, and any unsupported field report one `unmapped-field` loss. More than five stop sequences is a structural error.

**N-GM-26.** Part mappings invert `N-GM-4`, `N-GM-6`, `N-GM-8`, and `N-GM-9`. A signature is written to the part that carries its block. A `ThinkingBlock` becomes a `thought: true` text part and is always written, even when empty. An empty `TextBlock` with no signature, citations, or native data is written as `{"text":""}` only when it is the message's sole block, and omitted otherwise (no loss). A `RefusalBlock` becomes a text part and reports one `degraded` loss. A custom-tool use or result block reports one `unsupported-semantic` loss and is dropped. A `DocumentBlock` whose media is not a PDF and an `ImageBlock` without inline data or a URL are structural errors. An `ImageBlock` URL without a `media_type` cannot be written as `fileData` because Gemini requires a `mimeType`; it is omitted with one `unsupported-semantic` loss at the block path, field `media_type`. When every part of a response content is omitted, write an empty `parts` array rather than `null`.

For a retained text, thinking, image, document, tool-use, or tool-result
block, including retained content within a tool result, each non-Google
native annotation is omitted with one `unmapped-field` loss at
`<block-path>.native.<kind>`, field `<kind>`, detail `Gemini <kind> has no
IR equivalent`. An omitted block absorbs its annotations into its block loss;
a retained audio block follows N-AUD-5. The Google `function_response`
annotation keeps its existing N-GM-9 replay behavior.

**N-GM-27.** A function-call history step whose first `ToolUseBlock` carries no signature reports one `degraded` loss at the block path; the encoder writes no `thoughtSignature` and never synthesizes a placeholder.

**N-GM-28.** A `ToolUseBlock` whose ID carries the configured synthetic prefix omits `id`. Any other ID is written verbatim; the matching `functionResponse` writes `id` only when its call carried a native ID.

**N-GM-29.** `Params.MaxTokens` → `maxOutputTokens`; `stop_sequences` → `stopSequences`; `temperature`, `top_p` map 1:1; `logprobs`/`top_logprobs` map to `responseLogprobs`/`logprobs`; `response_format` maps to `responseMimeType` plus `responseJsonSchema` (`json_schema`), or `responseMimeType: "application/json"` (`json_object`), or `text/plain` (`text`). The `response_schema`, `response_json_schema`, and `text_enum_mime` native kinds only name the dialect member and MIME of a `json_schema` `response_format`: when `response_format` is absent or another variant they are orphan carriers and are omitted with no loss. The emitted schema value always comes from `Params.ResponseFormat.Schema`, never from annotation text; a value edited without a refreshed sidecar is a structural error on implementations that carry a raw-text sidecar per [01](01-intermediate-representation.md) §3.7.1, while an annotation whose text no longer matches the value only loses its byte-fidelity contribution and is not an error. `response_schema` and `response_json_schema` are mutually exclusive: if both appear on a `Request`, encoding is a structural error regardless of their order, matching the decoder's rejection of a body with both members (N-GM-14).

**N-GM-30.** `safety_settings`, `top_k`, `thinking_budget`, and `thinking_include_thoughts` native kinds are written back verbatim on the Gemini face. No loss.

**N-GM-35.** Positional tool changes, the Anthropic resumption option, and
the Anthropic response token have no Gemini representation.
`Request.ToolChangeGroups` are not written; each part reports one
`unsupported-semantic` loss with the N-CC-17 details (L37), and an empty
group reports the empty-group loss. An Anthropic `resumption` native
annotation reports one `unsupported-semantic` loss at `native[i]`, field
`resumption`, with the annotation's omission detail (L38). A response
`Resumption` reports one `unsupported-semantic` loss at
`stop_details.resumption`, field `resumption` (L39).

**N-GM-38.** Anthropic compaction blocks, Responses compaction items, and
non-Google native annotations on a function tool have no Gemini
representation. A `CompactionBlock` in `messages[i].content[j]` reports one
`unsupported-semantic` loss at the block path, field `type`, with the
detail `Anthropic compaction block cannot be represented on the target
face`; the message's remaining blocks still encode. Each
`Request.CompactionItems` entry reports one `unsupported-semantic` loss at
`compaction_items[i]`, field `type`, with the detail `Responses compaction
item cannot be represented on the target face`. On a function tool, a
native annotation whose source is not `google` reports one `unmapped-field`
loss at `tools[i].native.<kind>` (field `<kind>`, detail `Gemini <kind> has
no IR equivalent`) and is dropped; the tool still encodes.

## 5. Response decode — Gemini → IR

**N-GM-31.** Parts map per `N-GM-4`, `N-GM-6`, `N-GM-8`, `N-GM-9`, and `N-GM-18`.

**N-GM-32.** `finishReason` maps:
- `STOP` → `end_turn`, or `tool_use` when the retained candidate holds a `functionCall`; zero loss.
- `MAX_TOKENS` → `max_tokens`; zero loss.
- Filter classes (`SAFETY`, `RECITATION`, `LANGUAGE`, `BLOCKLIST`, `PROHIBITED_CONTENT`, `SPII`, `ESCALATION`, `PUP_LIMITED_DISABLED`, `IMAGE_*`) → `refusal` plus one `degraded` loss.
- Everything else, including `OTHER` → `other` plus one `unmapped-value` loss.
- An absent `finishReason` on a non-stream response is a structural error.

**N-GM-33.** `promptFeedback.blockReason` with no candidates → `StopReason: "refusal"` and one `degraded` loss at `promptFeedback.blockReason`. `safetyRatings` fields report `unmapped-field` each.

**N-GM-34.** `usageMetadata` maps per the Global Constraints: `OutputTokens` is the sum of the candidate and thought counts, and the reasoning detail is the thought count. `toolUsePromptTokenCount`, modality details, and any other field report `unmapped-field`.

### 5.1 Explicit grounding citation companion

The default response decode entry keeps N-GM-17 unchanged and returns no
citation companion. The explicit Gemini response decode entries
(`DecodeResponseWithCitations` / `DecodeResponseJSONWithCitations` in Go,
`decodeResponseWithCitations` / `decodeResponseJSONWithCitations` in
TypeScript, `decode_response_with_citations` in Python, Rust, and C++) return
the same IR `Response` plus a non-document `WebCitation` companion
([01 §4.3](01-intermediate-representation.md#43-web-citation-companion-explicit-entries-only))
and losses, replacing the whole-field `unmapped-field` losses for
`citationMetadata` and `groundingMetadata` with N-GM-63 through N-GM-65.
Only `candidates[0]` is processed; additional candidates keep L7. The IR
response content and its `TextBlock.Citations` are unchanged.

**N-GM-63 (citation metadata parsing and audit).** Mapped integer members
are signed 64-bit JSON integers; a non-integer or a value outside the signed
64-bit range is a structural error. When `groundingMetadata`
or `citationMetadata` is present on the retained candidate it MUST be a JSON
object; otherwise structural error. `groundingMetadata` mapped members are
`groundingChunks` and `groundingSupports`; any other member reports one
`unmapped-field` loss at `candidates[0].groundingMetadata.<member>` with L8's
detail. `citationMetadata` mapped member is `citationSources`; any other
member reports `unmapped-field` at `candidates[0].citationMetadata.<member>`
with L8's detail. A present mapped array MUST be an array and each element
MUST be an object; wrong types for mapped fields are structural errors.
- Each `groundingChunks[i]` MUST be an object. A member `web` MUST be an
  object when present; its mapped members are `uri` and `title` (strings when
  present), and any other `web` member reports `unmapped-field` at
  `candidates[0].groundingMetadata.groundingChunks[i].web.<member>` (L8
  detail). Every member of the chunk other than `web` (including
  `retrievedContext`, `maps`, or an unknown member) reports `unmapped-field`
  at `candidates[0].groundingMetadata.groundingChunks[i].<member>` (L8
  detail). A web source is usable only with a present non-empty string `uri`;
  an absent web source or absent/empty `uri` makes the chunk unusable without
  a chunk-level loss.
- Each `groundingSupports[i]` MUST be an object. Its mapped members are
  `segment` and `groundingChunkIndices`; any other member reports
  `unmapped-field` at `candidates[0].groundingMetadata.groundingSupports[i].<member>`
  (L8 detail). `groundingChunkIndices`, when present, MUST be an array of
  integers; an absent array is treated as empty. `segment`, when present,
  MUST be an object; its mapped members are `partIndex`, `startIndex`,
  `endIndex`, and `text` (`partIndex`/`startIndex`/`endIndex` integers when
  present, `text` a string when present; `partIndex` defaults to 0). Any other
  segment member reports `unmapped-field` at
  `candidates[0].groundingMetadata.groundingSupports[i].segment.<member>`
  (L8 detail).
- Each `citationMetadata.citationSources[i]` MUST be an object. Its mapped
  members are `uri`, `title`, `startIndex`, and `endIndex` (`uri` and `title`
  strings when present, offsets integers when present); any other member
  (including `license` and `publicationDate`) reports `unmapped-field` at
  `candidates[0].citationMetadata.citationSources[i].<member>` (L8 detail).
  `title` is accepted only as a native title and is never synthesized; an
  absent `title` normalizes to the empty string.

**N-GM-64 (grounding support citations).** A support with an empty or absent
`groundingChunkIndices` array yields no citations and no segment loss. A
support with at least one chunk index verifies its segment first. The segment
is valid only when `segment` is present, `partIndex` names a retained
candidate content part that became a retained IR `TextBlock`, `startIndex`
and `endIndex` are present integers with
`0 <= startIndex < endIndex <= len(part text in UTF-8 bytes)`, both offsets
are UTF-8 code-point boundaries, and, when `text` is present, it equals the
decoded part-text slice. Otherwise the support reports exactly one
`unsupported-semantic` loss at
`candidates[0].groundingMetadata.groundingSupports[i]`, field `segment`,
detail `Gemini grounding support segment has no verifiable text range`, and
emits no citations. For a valid segment, the UTF-8 byte offsets convert to
Unicode scalar value offsets in the bound `TextBlock`. Each
`groundingChunkIndices[k]` resolves in order against the accumulated chunk
list: a negative or out-of-range index reports L33; a chunk that is not a
usable web source reports L32 at the same path; a usable web source emits
`WebCitation{BlockIndex, URL: uri, Title: title-or-empty, StartIndex,
EndIndex}` where `BlockIndex` is the bound `TextBlock`'s index in
`Response.Content`. Duplicate indices are not removed. Citations follow
support order and then index order.

**N-GM-65 (citationMetadata citations).** After all grounding citations,
`citationSources` entries are processed in array order. A source is verifiable
only when `uri` is a present non-empty string, the retained candidate content
contains exactly one retained IR `TextBlock` (the bound block), and
`startIndex`/`endIndex` are present integers with
`0 <= startIndex < endIndex <= len(bound text in UTF-8 bytes)` on UTF-8
code-point boundaries. An absent or empty `uri` reports one
`unsupported-semantic` loss at
`candidates[0].citationMetadata.citationSources[i]`, field `uri`, detail
`Gemini citation source has no verifiable web URI`. A missing range, invalid
range, or candidate content without exactly one retained `TextBlock` reports
one `unsupported-semantic` loss at the same path, field `startIndex`, detail
`Gemini citation source has no verifiable text range`. A verifiable source
emits `WebCitation{BlockIndex, URL: uri, Title: title-or-empty, StartIndex,
EndIndex}` using the same byte-to-scalar conversion. Citations follow
`citationSources` order.

## 6. Response encode — IR → Gemini

**N-GM-35.** The document has one candidate with `index: 0` and `content.parts` from the response blocks, in `N-GM-26` order. `responseId` is the IR ID; `modelVersion` the IR model.

**N-GM-36.** `finishReason` maps `end_turn`/`tool_use` → `STOP`, `max_tokens` → `MAX_TOKENS`, `refusal` → `SAFETY` (no loss), `stop_sequence` → `STOP` plus one `unmapped-value` loss, and `other` is a structural error.

**N-GM-37.** `usageMetadata` emits `promptTokenCount`, `candidatesTokenCount = output_tokens - reasoning_tokens`, `thoughtsTokenCount = reasoning_tokens`, and `cachedContentTokenCount`. A negative candidate count is a structural error. `totalTokenCount` is derived. Since 4.2.0 IR cache-write usage detail members have no Gemini equivalent and report `unmapped-field` at their usage-detail paths.

**N-GM-37a.** Since 4.2.0 an IR block carrying a non-empty `phase` (TextBlock or RefusalBlock) or reasoning `kind` (ThinkingBlock) has no Gemini wire field: the part still renders and one `unmapped-field` loss is recorded at its `.phase` or `.kind` path (spec/11 N-R-13 / N-R-13a).

## 7. Streaming — N-S-12

**N-GM-53.** The decoder emits `message_start` on the first chunk using `responseId` and `modelVersion`. Every later chunk must repeat the same values; a change is a structural error.

**N-GM-54.** Consecutive text parts aggregate into one `TextBlock` run; a `thought: true` run becomes one `ThinkingBlock`. An empty text part without a signature is a no-op.

**N-GM-55.** A signature attaches to the part that carries it: a `functionCall` part to its tool block, a text part to the open text block, a thought part to the open thinking block. A signature with no open block reports one `unsupported-semantic` loss and is dropped.

**N-GM-56.** Classic function calls arrive complete; the decoder buffers a call until the candidate finishes and replays it between `content_block_start` and `content_block_stop`.

**N-GM-57.** `partialArgs` or `willContinue` on a function call reports one `unsupported-semantic` loss per call and absorbs the rest of that call's chunks.

**N-GM-58.** `usageMetadata` is cumulative; the decoder keeps the last value.

**N-GM-59.** `message_delta` and `message_done` are emitted when the retained candidate carries `finishReason`; `Flush` only confirms. `Flush` before a terminal condition is a structural error. A chunk whose only content is `promptFeedback.blockReason` terminates as `refusal`. The decoder guarantees state atomicity for the first chunk and for a rejected terminal or refusal chunk; if it rejects a non-terminal chunk after the first chunk, the caller must discard the stream instead of retrying that chunk.

**N-GM-60.** A loss caused by a repeated field reports once per field per stream; later occurrences are absorbed. Two occurrences coincide when their deduplicated path (every array index replaced by `[]`), field name, and reason are all equal; a loss with a different field or reason reports separately.

**N-GM-61.** The encoder emits no chunk for `message_start`. A non-empty
`TextBlock.Text` or `ThinkingBlock.Thinking` carried on `content_block_start`
emits one leading part chunk (with `thought: true` for thinking) before later
deltas; each `text_delta`/`thinking_delta` then emits one chunk holding that
part. A tool block emits one completed `functionCall` chunk at `content_block_stop`. `message_delta` emits the terminal chunk with `finishReason` and `usageMetadata`. Every chunk carries `responseId` and `modelVersion`.

**N-GM-62.** IR stream grammar is that of [20](20-streaming-semantics.md). `signature_delta` closes a text or tool_use block and emits nothing.

**N-GM-66 (streaming citation companion).** The default streaming decoder's
citation handling is unchanged (the N-GM-60 repeated-loss key clarification
applies independently to all stream losses). With the explicit citations option (Go `WithCitations`,
TypeScript `citations`, Python `citations=True`, C++ `Options::citations`, Rust
`StreamDecoder::with_citations` and `citations()`), the decoder retains
`groundingMetadata.groundingChunks`, `groundingMetadata.groundingSupports`,
and `citationMetadata.citationSources` from the retained candidate of every
chunk in arrival order. Grounding chunks from all chunks are appended to one
accumulated list in arrival order; every `groundingChunkIndices` entry
resolves against that list, as Google defines streaming chunk indices across
all responses. N-GM-63 structural and audit rules apply to each retained
metadata object. At the terminal chunk the accumulated metadata is processed
with N-GM-64/N-GM-65, with one verified streaming restriction: the stream
MUST have produced exactly one retained IR `TextBlock` and no other retained
content block (including buffered function calls); that block's stream index
is its `BlockIndex`, and `segment.partIndex` MUST be absent or 0. Otherwise
the segment/citation range losses use the same paths and details as
N-GM-64/N-GM-65. Valid citations are attached to the final `MessageDelta` as
the non-document companion of [01 §4.3](01-intermediate-representation.md#43-web-citation-companion-explicit-entries-only);
Rust exposes the same companion through `StreamDecoder::with_citations()` /
`citations()` and passes it to `StreamEncoder::apply_with_citations` /
`apply_with_companions`.
They add no IR event, leave `TextBlock.Citations` and `CitationDelta`
unchanged, and are never serialized. No closed block is reopened and text is
not buffered while awaiting metadata. Metadata losses use the N-GM-63 through
N-GM-65 paths and details, deduplicated by the stream's existing repeated-loss
rule. The shared stream golden vectors
`gemini.stream.grounding-web-citations-to-ir` and
`gemini.stream.grounding-web-citation-losses-to-ir`, together with the shared
grounding fixture,
lock this companion across implementations.

**N-GM-26/27, explicit signature origins.** Explicit response and stream
decoders bind native text, thought and function-call signatures to
`generate_content`. Checked requests accept only this protocol on those
three hosts. Use the original IR positions even after N-GM-20 merging. On
rejection omit `thoughtSignature` and apply spec/02 §4.3 once. Apply the
N-GM-26 empty text rule to the remaining part, retaining the rejection loss
even if the part is omitted. L17 still applies to a first call that was
unsigned in IR. A retained binding can be
used after compatibility transport only if the call and token still match.

## 8. Loss catalog

Paths are relative to the input document unless stated. `D` = decode, `E` = encode, `SD`/`SE` = stream decode/encode.

| # | Condition | Path | Field | Reason | Detail (verbatim) |
|---|---|---|---|---|---|
| L1 | unsupported media or unsupported nested part (D/SD) | `contents[i].parts[j]` | `type` | `unsupported-semantic` | `Gemini part has no supported IR representation` |
| L2 | server-tool history part (D/SD) | `contents[i].parts[j]` | `type` | `unsupported-semantic` | `Gemini server tool history has no IR equivalent` |
| L3 | unmapped part field (D) | `contents[i].parts[j].<field>` | `<field>` | `unmapped-field` | `Gemini part field <field> has no IR equivalent` |
| L4 | unmapped request field (D) | its own path | `<field>` | `unmapped-field` | `Gemini <field> has no IR equivalent` |
| L5 | `VALIDATED` tool mode (D) | `toolConfig.functionCallingConfig.mode` | `mode` | `degraded` | `VALIDATED tool mode degrades to auto` |
| L6 | `ANY` with several names (D) | `toolConfig.functionCallingConfig.allowedFunctionNames` | `allowedFunctionNames` | `degraded` | `multiple allowed function names degrade to any` |
| L7 | additional candidates (D) | `candidates[i]` | `type` | `unsupported-semantic` | `additional candidates are not represented` |
| L8 | unmapped candidate field (D) | `candidates[0].<field>` or nested path | `<field>` | `unmapped-field` | `Gemini candidate field <field> has no IR equivalent` |
| L9 | blocked prompt (D/SD) | `promptFeedback.blockReason` | `blockReason` | `degraded` | `promptFeedback block reason degrades to refusal` |
| L10 | unmapped safety rating field (D) | `promptFeedback.safetyRatings[i].<field>` | `<field>` | `unmapped-field` | `Gemini safety rating field <field> has no IR equivalent` |
| L11 | filter-class finish reason (D/SD) | `candidates[0].finishReason` | `finishReason` | `degraded` | `filtered finish reason <REASON> has no IR equivalent` |
| L12 | other finish reason (D/SD) | `candidates[0].finishReason` | `finishReason` | `unmapped-value` | `unmapped finish reason <REASON>` |
| L13 | unmapped usage field (D/SD) | `usageMetadata.<field>` | `<field>` | `unmapped-field` | `Gemini usage field <field> has no IR equivalent` |
| L14 | developer system tier (E) | `system[i]` | `role` | `degraded` | `Gemini has no developer system tier` |
| L15 | native tool from another source (E) | `tools[i]` | `type` | `unsupported-semantic` | `native tool "<name>" from "<source>" cannot be represented by the target protocol` |
| L16 | custom tool declaration or block (E/SE) | its block path | `type` | `unsupported-semantic` | `Gemini has no custom tool representation` |
| L17 | unsigned function-call history (E) | `messages[i].content[j]` | `signature` | `degraded` | `function call history carries no thought signature` |
| L18 | IR `max` effort (E) | `params.reasoning_effort` | `reasoning_effort` | `degraded` | `IR max reasoning effort degrades to XHIGH` |
| L19 | projected thinking budget (E) | `native[i]` | `thinking_budget` | `degraded` | `thinking budget was projected to a reasoning effort` |
| L20 | thinking budget beside a level (E) | `native[i]` | `thinking_budget` | `unmapped-field` | `thinking budget has no field when a thinking level is set` |
| L21 | unmapped IR param (E) | `params.<field>` | `<field>` | `unmapped-field` | `Gemini has no <field> field` |
| L22 | refusal response block (E) | `content[i]` | `type` | `degraded` | `refusal content is rendered as text` |
| L23 | `stop_sequence` (E) | `stop_reason` | `stop_reason` | `unmapped-value` | `Gemini has no stop sequence name` |
| L24 | streamed argument preview (SD) | `candidates[0].content.parts[j]` | `functionCall` | `unsupported-semantic` | `streamed function call arguments are not supported` |
| L25 | unowned stream signature (SD) | the part path | `thoughtSignature` | `unsupported-semantic` | `stream part signature has no open block` |
| L26 | safety settings on another face | `native[i]` | `safety_settings` | `unsupported-semantic` | `Gemini safety settings have no target equivalent` |
| L27 | thinking budget on another face | `native[i]` | `thinking_budget` | `degraded` / `unmapped-field` | L19 / L20 detail |
| L28 | includeThoughts on another face | `native[i]` | `thinking_include_thoughts` | `unmapped-field` | `Gemini thinking includeThoughts has no target equivalent` |
| L29 | topK on Chat Completions or Responses | `native[i]` | `top_k` | `unmapped-field` | `Gemini topK has no target equivalent` |
| L30 | tool choice naming a dropped tool (E) | `tool_choice` | `tool_choice` | `unsupported-semantic` | `Gemini tool choice names a dropped tool` |
| L31 | grounding support segment not verifiable (explicit citation decode) | `candidates[0].groundingMetadata.groundingSupports[i]` | `segment` | `unsupported-semantic` | `Gemini grounding support segment has no verifiable text range` |
| L32 | grounding chunk is not a usable web source (explicit citation decode) | `candidates[0].groundingMetadata.groundingSupports[i].groundingChunkIndices[k]` | `groundingChunkIndices` | `unsupported-semantic` | `Gemini grounding chunk is not a verifiable web citation` |
| L33 | grounding chunk index out of range (explicit citation decode) | `candidates[0].groundingMetadata.groundingSupports[i].groundingChunkIndices[k]` | `groundingChunkIndices` | `unsupported-semantic` | `Gemini grounding chunk index is out of range` |
| L34 | citationMetadata source has no web URI (explicit citation decode) | `candidates[0].citationMetadata.citationSources[i]` | `uri` | `unsupported-semantic` | `Gemini citation source has no verifiable web URI` |
| L35 | citationMetadata source range not verifiable (explicit citation decode) | `candidates[0].citationMetadata.citationSources[i]` | `startIndex` | `unsupported-semantic` | `Gemini citation source has no verifiable text range` |
| L36 | request carrying a `running` tool result (E; spec/12 N-AN-24) | — | `status` | `structural error` | `async tool results have no Gemini representation; no document is produced` |
| L37 | IR positional tool changes (E) | `tool_change_groups[i].parts[j]` / `tool_change_groups[i]` | `type` / `op` / `tools` | `unsupported-semantic` | `positional system text has no equivalent on the target face` / `positional tool availability change cannot be represented on the target face` / `empty positional tool group cannot be represented on the target face` |
| L38 | Anthropic resumption request option (E; N-AN-25) | `native[i]` | `resumption` | `unsupported-semantic` | `Anthropic resumption token has no equivalent on the target face` |
| L39 | IR response resumption (E; N-AN-25) | `stop_details.resumption` | `resumption` | `unsupported-semantic` | `Anthropic resumption token has no equivalent on the target face` |
| L40 | Anthropic compaction block (E; N-GM-38) | `messages[i].content[j]` | `type` | `unsupported-semantic` | `Anthropic compaction block cannot be represented on the target face` |
| L41 | Responses compaction items (E; N-GM-38) | `compaction_items[i]` | `type` | `unsupported-semantic` | `Responses compaction item cannot be represented on the target face` |
| L42 | non-Google native annotation on a function tool (E; N-GM-38) | `tools[i].native.<kind>` | `<kind>` | `unmapped-field` | `Gemini <kind> has no IR equivalent` |

L1–L3 name `contents[i].parts[j]` because they apply to request decode and stream input. L25's row says "the part path": `contents[i].parts[j]` for request decode, and `candidates[0].content.parts[j]` for response and stream decode. For response decode the other part losses use that candidate source path too, and nested ordinary tool-result parts append `.functionResponse.parts[k]`.

`function_response`, `function_parameters`, `response_schema`, `response_mime_type`, `response_json_schema`, `thinking_level`, and `text_enum_mime` are fully projected on the Gemini face and silently omitted elsewhere; they report no loss, except on a retained Interactions positional-tool part (spec/22 N-IX-23).

## 9. Native kinds

New native kind names, all with source `google`: `safety_settings`, `top_k`, `thinking_budget`, `thinking_include_thoughts`, `function_parameters`, `response_schema`, `response_json_schema`, `response_mime_type`, `text_enum_mime`, `function_response`, `thinking_level`. [15](15-native-request-options.md) §5 carries the cross-face rule for each kind; this document's L26–L29 are the losses.

## 10. Examples

Request:

```json
{"contents":[{"role":"user","parts":[{"text":"Hello"}]}],
 "generationConfig":{"temperature":0.2,"maxOutputTokens":64}}
```

Response:

```json
{"responseId":"resp_1","modelVersion":"gemini-3-pro",
 "candidates":[{"content":{"role":"model","parts":[{"text":"Answer."}]},"finishReason":"STOP"}],
 "usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}
```