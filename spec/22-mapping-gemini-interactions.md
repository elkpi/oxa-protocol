# 22 — Mapping Gemini Interactions

Status: non-streaming profile implemented. The wire baseline is the Interactions `steps` schema,
`POST /v1beta/interactions`, API revision `2026-05-20`. This document does
not apply until its rules are pinned by vectors and an implementation. It
does not change the IR contract `0.3.0`.

Interactions is a separate face from `generateContent`
([18](18-mapping-google-gemini.md)). The two faces do not convert directly.
Rule IDs use `N-IX-*`. Streaming rules in
[20](20-streaming-semantics.md) apply once the stream profile below is
accepted. Losses follow [02](02-loss-policy.md).

The field inventory comes from the Google migration and streaming guides
and from `googleapis/python-genai` v2.33.0 generated types, recorded in
`docs/research/gemini-interactions-wire-contract.md`. A rule marked
**pending** has no authoritative field evidence yet and MUST NOT be
implemented.

## 1. Scope

Included in the first profile:

- `system_instruction` as one string.
- `input` as a string, one content item, a content array, or a step array.
- Text, request-side base64 images, and request-side base64 PDFs.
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
field means no system blocks. A non-string value is a structural error.

**N-IX-3.** `input` maps as follows:

- a string becomes one user message with one `TextBlock`;
- one content item or a content array becomes one user message, in order;
- a step array maps each step in order and does not merge adjacent steps
  of the same role.

An absent `input` is a structural error. A content item uses N-IX-4.

**N-IX-4.** Content items:

- `text` becomes `TextBlock`. `annotations` report one `unmapped-field`
  loss per item and do not enter the IR.
- `image` with base64 `data` and `mime_type` becomes `ImageBlock`. An
  image with `uri` reports one `unsupported-semantic` loss and is dropped.
- `document` with base64 `data` and MIME `application/pdf` becomes
  `DocumentBlock`. Any other document form reports one
  `unsupported-semantic` loss and is dropped.
- `audio` and `video` report one `unsupported-semantic` loss and are
  dropped.

**N-IX-5.** `user_input` becomes a user message. `model_output` text
becomes an assistant message. Thought and function steps use N-IX-6 and
N-IX-7. Every server-tool step reports one `unsupported-semantic` loss
and is dropped. An unknown step type does the same.

**N-IX-6.** A `thought` step becomes one `ThinkingBlock`. Text entries in
`summary` concatenate in order into `Thinking`. A non-text summary entry
reports one `unsupported-semantic` loss and is dropped. `signature` maps
to `ThinkingBlock.signature` verbatim. A thought step with neither text
nor a signature is a structural error.

**N-IX-7.** A `function_call` step becomes `ToolUseBlock`. `name` and
`id` are required and non-empty. `arguments` MUST be a JSON object and
become the block's raw `input` text. When the decoder has the original
JSON bytes of `arguments`, it preserves them. When it has only a parsed
object, it emits canonical compact JSON and reports one `degraded` loss
at that step. A `function_result` pairs by `call_id` to the immediately
preceding assistant message under INV-3 and INV-4. A string `result`
becomes one text block. `is_error: true` sets `IsError`. A result that is
neither a string nor absent reports one `unsupported-semantic` loss
and the step is dropped. If that was the only result of a call, the
request no longer satisfies INV-3 and the conversion is a structural
error. An unmatched `function_result` is a structural error.

**N-IX-8.** A function tool (`type: "function"`) becomes a function
`Tool`. `name` is required. `description` is optional. `parameters` is
stored verbatim as `input_schema`. A tool with no `name` is a structural
error. Every non-function tool reports one `unsupported-semantic` loss
and is dropped.

**N-IX-9.** `generation_config` maps `temperature`, `top_p`,
`max_output_tokens`, and `stop_sequences` to the same-named IR params
(`max_output_tokens` → `MaxTokens`). Any other generation field reports
one `unmapped-field` loss at its own path. `tool_choice` values `auto`,
`any`, and `none` map to those IR modes. `validated`, and a choice that carries `allowed_tools`, each report
one `degraded` loss and the choice becomes `auto`.

**N-IX-10.** `response_format` of `{type: "text", mime_type:
"application/json"}` with `schema` maps to `Params.ResponseFormat`
`json_schema`, schema text verbatim. The same object without `schema`
maps to `json_object`. `{type: "text", mime_type: "text/plain"}` maps to
`text`. An array, or any image, audio, or video format, reports one
`unsupported-semantic` loss and is dropped. Deprecated
`response_mime_type` and `response_modalities` report one
`unmapped-field` loss each.

**N-IX-11.** `previous_interaction_id`, when non-empty, is stored as one
request `NativeAnnotation` with `source: "google"`, `kind:
"previous_interaction_id"`, and the id as a JSON string in `value`. It reports one
`unsupported-semantic` loss because the referenced history is not in the
payload. An empty value is a structural error. `store` reports one
`unmapped-field` loss and does not enter the IR.

## 4. Response decode — Interactions → IR

**N-IX-12.** `id` maps to `Response.ID` and `model` to `Response.Model`.
Either missing or empty is a structural error. `steps` map by N-IX-5
through N-IX-7, producing the response content in encounter order. A
`user_input` step in a response is a structural error.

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

**N-IX-14.** Usage maps `total_input_tokens` to `InputTokens` and
`total_output_tokens` to `OutputTokens`. `total_thought_tokens` reports
one `unmapped-field` loss and is not added to either total. Absent usage
uses the zero envelope and reports no loss. Every other usage field
reports one `unmapped-field` loss.

## 5. Encode — IR → Interactions

**N-IX-15.** `Request.Model` is written to `model`. System text blocks
join with `\n\n` into `system_instruction`; a developer-tier block
reports one `degraded` loss and joins as ordinary text. Messages encode
as a step array: user text, images, and PDFs become `user_input`;
assistant text becomes `model_output`; thinking becomes `thought`; tool
use and result become `function_call` and `function_result`.

**N-IX-16.** `previous_interaction_id` is written only from its native
annotation. Encoding it to any other face reports one
`unsupported-semantic` loss and omits it. Encoding any other native
annotation follows that annotation's owning face; this face does not
invent a destination for it.

**N-IX-17.** Response encoding writes one Interaction with the IR id,
model, steps, and status `completed`, `requires_action`, or a pending
status from N-IX-13. `StopReason` `other` or `max_tokens` is a
structural error on encode. `max_tokens` MUST NOT be emitted as
`incomplete`.

## 6. Streaming — pending

The official streaming guide shows `interaction.created`,
`interaction.status_update`, `step.start`, `step.delta`, `step.stop`, and
`interaction.completed`, with `requires_action` carried on the completed
event. The generated SDK event union for v2.33.0 was not read file by
file. No `N-IX` streaming rule is accepted until that union and the REST
reference agree. A stream ending without its accepted terminal event is a
structural error, consistent with [20](20-streaming-semantics.md) §2.2.

## 7. Pending rules

URI media, non-string function results, `incomplete`, and
`total_thought_tokens` now have conservative behavior above. They are
not supported losslessly. Only streaming remains unresolved:

| Item | Blocker |
|---|---|
| streaming event union | SDK event type file not yet checked against the official streaming guide |
