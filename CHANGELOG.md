# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [v4.6.0] - 2027-01-02

### Added

- Anthropic resumption tokens (spec/01 §4.1/§5.1, spec/12 N-AN-25, spec/15
  §3.10, spec/20 §5): a request `resumption` option (`enabled` / `disabled`,
  optional token; an empty-string token is present) is retained as an
  Anthropic `NativeAnnotation` (`kind: "resumption"`) with its wire shape and
  records one `unsupported-semantic` decode loss; same-face encode restores it
  with no loss and other faces report the annotation's omission loss (Jev
  uses its existing N-JEV-10 `unmapped-field` at `native`/`native`). A
  response `stop_details.resumption` object maps to the optional
  `Response.Resumption` / `MessageDelta.Resumption` IR object (`type`
  required, opaque `token` optional; an empty-string token is present),
  independently of `stop_reason` and `stop_details.type`; an unknown `type`
  is preserved with one `unmapped-value` loss; the token never appears in a
  loss detail. Streaming reads it from
  `message_delta.delta.stop_details.resumption` and writes it back on the
  same field. `incomplete_content` is view-only and dropped with one
  `unmapped-field` loss; the encoder never writes it. Other faces omit
  `Response.Resumption` and `MessageDelta.Resumption` with one
  `unsupported-semantic` loss at `stop_details.resumption`, field
  `resumption`. The IR contract stays `0.3.0`.

- Interactions `system_input` steps (spec/22 N-IX-23): request `system_input`
  steps map to positional `Request.ToolChangeGroups` entries (text parts, then
  `removed_tools`, then function `added_tools`); leading steps are structural
  errors and an empty step produces an empty group. Encode validates group
  positions and tool-change shapes, writes valid groups before the user
  message at their position (or after the last step when `message_index`
  equals the message count), preserves group `id`/`extra`, and reports omitted
  part members. Groups before an assistant message report part-level losses at
  their original position. Gemini and Jev encoders now report positional
  tool-change losses instead of silently dropping `ToolChangeGroups`.

- Compaction and tool-native omission coverage (spec/18 N-GM-38, spec/22
  N-IX-24, spec/17 §8, spec/11 N-R-22/§3.9): Gemini, Interactions, and Jev
  report `Request.CompactionItems` at `compaction_items[i]`; Gemini and
  Interactions name Anthropic `CompactionBlock` with the N-CC-17 detail and
  function tools report foreign native annotations. Retained system/message
  hosts report omitted native annotations; `Request.Metadata` reports its
  omission; other faces use the N-R-22 compaction-item loss for responses and
  streams while keeping native block indexes contiguous. Request encoders
  reject invalid tool-change positions and shapes, compaction-item placement
  and field shapes, and empty `compaction_items` ciphertext. The shared suite
  is 1207 vectors.

- Rust migration (4.6.0): `oxa_ir::Response` and `Event::MessageDelta` gain
  `resumption: Option<Resumption>`; `oxa_ir` exports `Resumption` and the
  resumption/native constants. Downstream struct literals and exhaustive
  matches need the new field or `..`. `oxa_anthropic` wire structs gain
  `resumption`, `stop_details`, and `incomplete_content` fields where
  applicable.

## [v4.5.0] - 2027-01-01

### Added

- Anthropic async tool results (spec/01 INV-3a, spec/12 N-AN-24, spec/13
  §2): a request `tool_result` MAY carry `status` (`running` / `completed`
  / `failed`). `running` leaves the call open; a later user message MAY
  carry further results for an open call (progress updates keep it open,
  any other result closes it). `ToolResultBlock` and
  `CustomToolResultBlock` gain an optional IR `status`; `failed` implies
  `IsError: true`, the other values imply `IsError: false`, and the wire
  spelling round-trips (`status: "failed"` renders as `status`, an
  `is_error: true` block without `status` renders as `is_error`). A block
  stating a non-empty `status` alongside an `is_error` member of either
  value is a structural error (the raw entry detects `false` by key
  presence); an explicit `null` or empty-string `status` counts as absent
  and records no loss; an unknown status value records one
  `unmapped-value` loss and decodes as a final result. IR JSON rejects a
  contradictory `status`/`is_error` pair in both directions, and IR JSON
  request codecs enforce INV-2 and INV-3a pairing on status-bearing and
  custom / apply-patch histories. The `wait` tool declaration keeps its
  spec/16 named native mapping. Cross-face: a request carrying any
  `running` result is a structural error on every non-Anthropic target and
  produces no document; `completed` converts as the default with no loss;
  `failed` follows each target's existing `is_error` rules, and a `failed`
  custom result reports one `unmapped-field` loss on `status` where the
  target renders custom results. The IR contract stays `0.3.0`; the shared
  suite is 1151 vectors.

- Rust migration (4.5.0): `oxa_ir::Block::ToolResult` and
  `Block::CustomToolResult` gain `status: Option<String>`; downstream struct
  literals and exhaustive matches need the new field or `..`. `oxa_ir`
  exports `validate_async_tool_pairing` and `has_running_tool_results`;
  `oxa_anthropic::BlockWire` gains `status` and `is_error_set`.

## [v4.4.1] - 2026-12-26

### Changed

- Cross-language performance release across Go, TypeScript, Rust, Python, and
  C++ with no protocol behavior, wire format, loss, IR contract (`0.3.0`), or
  public API changes; the shared suite remains 1132 vectors.
  - Go: pre-parsed Responses container tool paths, faster Anthropic nested
    content decoding, raw JSON parse/audit filtering, and streaming text/tool
    buffering with duplicate-key and position-map fast paths.
  - TypeScript: faster JSON parsing/lite decode, streaming text/tool/Responses/
    Gemini decoders, chunked SSE framing, Anthropic nested decode, and strict
    schema encoding.
  - Rust: Responses container grouping, Chat tool schema raw binding,
    Anthropic nested decode/audit, request/response audit position-map skips,
    borrowed duplicate-key scanning, and Gemini streaming.
  - Python: request decode/audit, Responses container encoding, Anthropic
    nested decode, streaming text/tool/Responses/Gemini decoders, and strict
    schema encoding.
  - C++: Responses container path pre-parse/cache and annotation fast path,
    shared wire-audit lightweight walk and hash lookups, JSON parser fast
    paths, Gemini/Chat/Responses streaming copies, decode path/vector
    allocations, and schema no-`$ref` fast path.

## [v4.4.0] - 2026-12-25

### Added

- Chat Completions explicit web citation encoding (spec/10 N-CC-19).
  `EncodeResponseWithCitations` / `encodeResponseWithCitations` /
  `encode_response_with_citations` renders the non-document `WebCitation`
  companion as nested `choices[0].message.annotations[].url_citation` objects
  with UTF-16 code-unit offsets into the concatenated assistant `content`.
  Default response encoding still writes no `annotations` and keeps the
  existing `TextBlock.Citations` losses. Official Chat Completions streaming
  has no `delta.annotations`, so no streaming entry is added. The shared suite
  is 1132 vectors.

- Anthropic plain-text and content document sources (spec/12 N-AN-16).
  `source.type` `text` maps to `DocumentBlock.text` with `media_type`
  `text/plain` and is not stored as base64 `data`. `source.type` `content`
  keeps its wire shape: a JSON string is `content_text`, and an array of
  text and image blocks is `content`. Same-face encode restores that shape.
  Chat Completions and Responses still drop these forms as one whole-block
  `unsupported-semantic` loss and do not render `file` or `input_file`.
  The IR contract stays `0.3.0`. The shared suite is 1132 vectors.

- Rust migration (4.4.0): `oxa_ir::Block::Document` gains `text`,
  `content_text`, and `content`; downstream struct literals and exhaustive
  matches need the new fields or `..`. `oxa_chatcompletions::Message` gains
  `annotations`; downstream struct literals need it or `..Default::default()`.
  `oxa_chatcompletions` exports `encode_response_with_citations`.

### Changed

- Anthropic mid-conversation `system` messages may follow an assistant turn that
  ends in a server tool result, when the system run is text-only (spec/12
  N-AN-15). Tool-change blocks in that position remain a structural error.

## [v4.3.0] - 2026-12-24

### Added

- Strict-schema host keyword-subset checks (spec/24 §5a, N-SC-18–N-SC-22):
  the strict-schema encoders in all five languages gain an opt-in host check
  that verifies a site against the keyword subset its target host publishes.
  The caller enables it with one option and the face fixes the profile —
  `openai-strict` (Table O) on the Chat Completions and Responses faces,
  `anthropic` (Table A) on Anthropic Messages — and each site is checked only
  where the providers scope their restrictions: an OpenAI site under its own
  `strict` flag, the Anthropic response-format site always (structured
  outputs has no non-strict form), an Anthropic tool under `strict: true`.
  Gemini's JSON Schema host gains the fourth Table GJ rule: a `$ref` whose
  cycle survives after the reference graph drops every property edge entering
  a non-required property is refused on the default path. Host violations
  refuse the request with fixed refusal texts (N-SC-22 pins every loss
  pointer). Options: Go `WithHostSchemaValidation`, TypeScript
  `hostSchemaValidation`, Rust `Config.host_schema_validation`, Python
  `host_schema_validation`, C++ `Options.host_schema_validation`; vector tag
  `host-schema-validation`. Host validation runs only after §7 planning found
  no violation and sees the rewritten schema; a `$ref` that does not begin
  with `#` is refused on both host tables (Table O and Table A rule 6);
  non-scalar `enum`/`const` values are refused on both host tables; Table A
  rule 3 also treats `$ref` as a constraint sibling; Table A `minItems` is
  judged by numeric value; cycle and nested `allOf` losses follow document
  order.
  33 new golden vectors for the host-check work (16 in PR #126, 17 in the
  follow-up; suite 1119). Interactions stays unverified.
  Specified in PR #126 and PR #128.

- Gemini grounding web citations (spec/01 §4.3, spec/11 N-R-25,
  spec/18 §5.1/§7, spec/20 §11.5, spec/21 §5.1/§9): Go, TypeScript, Python,
  Rust, and C++ add explicit Gemini response decode entries that return a
  non-document `WebCitation` companion extracted from `groundingMetadata` and
  `citationMetadata`, and explicit Responses response encode entries that
  render `url_citation` annotations with UTF-16 code-unit offsets. Verified
  UTF-8 byte ranges convert to Unicode scalar offsets; unverifiable ranges
  and metadata gaps use the new L31–L35 losses and preserve audit of
  unmapped metadata members. Explicit Gemini streaming options accumulate
  metadata across chunks and deliver citations at the terminal delta (Rust
  through decoder/encoder companion methods); the Responses streaming encoder
  reports the N-R-25 encoding-gap loss per citation. Default entries,
  `TextBlock.Citations`, `CitationDelta`, and IR JSON are unchanged. Shared
  fixtures live in `testdata/grounding-citations/cases.json`; `grounding-citations`
  tagged cross vectors, the streaming golden vectors
  `gemini.stream.grounding-web-citations-to-ir` and
  `gemini.stream.grounding-web-citation-losses-to-ir` (using the optional
  `expected_citations` field), and default N-GM-17 candidate-field vectors
  cover the golden set.

### Fixed

- Streaming repeated-field loss absorption now follows spec/20 §5 and N-GM-60
  across Go, Python, C++, and Rust: the key is the index-free path, field name,
  and reason together, matching TypeScript. Distinct fields at one path now
  report separately, and repeated chunk/support indices collapse. Callers
  matching loss counts on Gemini streams should re-check expected sets.
- Rust Gemini response decode now reports the N-GM-17 `unmapped-field` losses
  for every additional candidate field (`finishMessage`, `safetyRatings`,
  `citationMetadata`, `groundingMetadata`, `urlContextMetadata`,
  `avgLogprobs`, `logprobsResult`, `tokenCount`, `continuationToken`); these
  were previously dropped silently. `candidates[i].index` reports no loss in
  every implementation, matching the clarified N-GM-17. TypeScript Responses
  response encode now carries the shared detailed text on its text/tool
  signature `unmapped-field` loss.
- Gemini explicit citation decode verifies a grounding support segment against
  the referencing part's own text: an empty signed part merged by N-GM-26 keeps
  its empty text, so a range inside it reports L31 rather than validating
  against the merged block. TypeScript accepts any integer token for citation
  offsets (large magnitudes fail range verification like the other languages)
  and the five implementations use one unique retained `TextBlock` count for
  `citationMetadata`; the shared fixture covers coalesced parts, duplicate
  indices, streamed function calls, malformed companions, and encoder retries.
- Gemini retained-candidate field validation now applies to every streaming
  chunk as well as response decode across all five implementations: non-null
  `finishMessage`/`continuationToken` must be strings, `avgLogprobs` a finite
  number that does not overflow IEEE-754 binary64,
  and `candidates[0].index`/`tokenCount` signed 64-bit integers; malformed
  values are structural errors and a failed streaming chunk rolls back.
  `candidates[0].index` is ignored for mapping and reports no loss.

### Changed

- Explicit Gemini citation parsing now encodes or scans each referenced text
  part once for all of its byte offsets instead of rescanning the prefix per
  citation. TypeScript and Python reuse one UTF-8 byte encoding per part,
  C++/Rust borrow citation text views instead of copying it, pending
  citations reference their grounding chunk or source instead of copying
  url/title per citation, the C++ streaming decoder drops its duplicated
  metadata struct and terminal JSON copy and its `feed(string)` entry moves
  metadata out of the parsed chunk, Rust nonstream citation extraction and
  `feed_json` borrow or move metadata instead of cloning it, TypeScript and
  Python deep-copy retained metadata so mutating a fed chunk cannot change
  the collected companion, and C++/Rust streaming snapshots roll back state
  by length and undo logs instead of copying it each chunk. The resulting
  `WebCitation` values are unchanged.
- The C++ JSON parser now normalizes a double token that underflows binary64
  (below ~4.9e-324) to signed zero, matching Go, TypeScript, Rust, and
  Python; overflow to infinity remains a structural error. A non-null Gemini
  `avgLogprobs` must be a finite number under N-GM-17, and the shared
  `grounding-underflow-logprob` fixture case locks the boundary on all five.
- The shared suite now carries 1119 vectors including the Gemini grounding
  citation additions and the strict-schema host-check vectors.
- Rust migration (4.3.0): `oxa_anthropic::Config`, `oxa_chatcompletions::Config`,
  and `oxa_responses::Config` gain `host_schema_validation`; downstream struct
  literals must list it or end with `..Default::default()`. `oxa_ir` exports
  `WebCitation`, `validate_web_citation`, and `validate_web_citations`.

## [v4.2.0] - 2026-12-21

### Added

- Spec 4.2.0: Responses standard reasoning content (`content[]` / `reasoning_text`), message item phase, and cache-write usage details are modeled in the IR and in response/request/stream conversion (Go reference implementation first; TypeScript, Rust, Python, and C++ ports landed). See spec/01 §3.4/§4.2 and spec/11 N-R-13/N-R-13a/N-R-13b.

- Go adds explicit response and stream signature bindings, plus checked
  request encoding for GenerateContent, Chat Completions, Anthropic Messages
  and Gemini Interactions. A controlled Chat compatibility channel can
  preserve a signed GenerateContent tool turn. Unverified or mismatched
  credentials are omitted with a loss per block. Default behavior and IR
  JSON remain unchanged. See [the Go guide](go/README.md#签名工具回合).
  TypeScript, Rust, Python, and C++ expose the same explicit bindings and checked
  request entries.

- Strict schema encoding (spec/24) on Chat Completions, Responses, Anthropic
  Messages, Gemini, and Interactions, in Go, TypeScript, Python, Rust, and C++.
  A request schema is carried verbatim, rewritten by a documented Gemini
  OpenAPI-subset equivalence, or refused with one loss per unverifiable
  keyword. The strict entries change no default serialization. The shared
  suite is 1034 vectors.

- Interactions request input audio (spec/19 N-AUD-5, spec/22 N-IX-4/15):
  the opt-in input-audio option (Go `WithInputAudio`, TypeScript `inputAudio`,
  Rust `Config::input_audio`, Python `input_audio`, C++ `Options::input_audio`;
  vector tag `input-audio`) maps user-content inline `audio` items to
  `AudioBlock` across Interactions, Gemini, Chat Completions, and Responses,
  preserving MIME, opaque base64, and content order. Audio URIs, references,
  assistant audio, and the default entries keep their existing
  `unsupported-semantic` losses; tool-result audio becomes an omission loss
  only under the option — without it, encoding tool-result audio remains the
  pre-audio structural error. Malformed shapes and multiple audio sources are
  structural errors, and a JSON-`null` `data`, `uri`, or `mime_type` member is
  a structural error as an invalid value.

- Response terminal states (spec/01, 02, 11, 20, 21, 22): Go, TypeScript,
  Rust, Python, and C++ provide explicit entries that carry a non-document
  `Terminal` companion
  for `completed`, `requires_action`, `incomplete`, `failed`, `cancelled`,
  `budget_exceeded`, and `refusal`. Responses and Interactions map the
  categories their native statuses can represent; a target without a
  confirmed equivalent refuses with one `response.status` loss instead of
  writing a success terminal. `requires_action` requires a retained call on
  every target, including Responses streaming; when every call would be
  dropped, the target refuses the companion instead of writing a success
  terminal. IR JSON is unchanged. Default entries keep their existing
  projections except the structural corrections listed under Fixed.

### Changed

- Rust migration (4.2.0): the public IR and Responses wire types gained optional fields. `oxa_ir::Block::Text` and `Block::Refusal` gain `phase`, `Block::Thinking` gains `kind`, and `oxa_ir::InputTokensDetails` gains `cache_write_tokens` and `cache_write_tokens_details` (with the new `CacheWriteTokensDetails` type). `oxa_responses::InputItem` and `OutputItem` gain `phase`; `InputTokenDetailsWire` gains `cache_write_tokens` and `cache_write_tokens_details`, and `CacheWriteTokensDetailsWire` is re-exported from the crate root. Downstream struct literals must list the new fields or end with `..Default::default()`, and exhaustive matches on the affected `Block` variants must add `phase`/`kind` or `..`.

- The IR terminal companion is returned separately by the explicit
  non-streaming entry and attached to the final streaming `MessageDelta`
  only. It has no `Response` field and is excluded from standard-library
  JSON. Code using positional `ir.MessageDelta` literals must use keyed
  fields.
- A permanently refused streaming terminal consumes the final `MessageDelta`:
  `MessageDone` closes the stream without a native terminal. A structural
  terminal rejection still leaves the stream position unchanged so the caller
  can retry.
- Responses container grouping keeps every tool (spec/11 N-R-15). A namespace
  whose nested container came before a direct child used to drop the child
  with no loss. Grouped children now render in encounter order, two
  containers that share a name but differ in type or description stay
  distinct, and a child name keeps the segment the container chain removes,
  so `ns` › `ops.read` round-trips as `ops.read`.
- Python `encode_request` on each request face is typed as
  `(wire | None, losses)`. The strict-schema flag can refuse the request and
  return no wire; calling it without that flag still returns one.
- Rust `oxa_ir::Tool` gains `input_schema_raw`. It is not part of the IR JSON.
  A struct literal needs the field, or `..Tool::default()`.
- Rust `oxa_gemini::Config` gains `input_audio` (spec/19 N-AUD-5). A
  downstream struct literal must list the new field or end with
  `..Default::default()`.

### Fixed

- Explicit Responses refusal decoding now returns a stop reason and
  companion category that agree (`refusal`/`refusal`) for a recognized
  envelope status; an unknown status keeps `other` plus its loss and returns
  no companion. Applied across Go, TypeScript, Rust, Python, and C++.
- Streaming terminal validation now rejects negative usage, missing
  `message_start`, invalid terminal field types, and duplicate `MessageDone`
  before committing native state, across the five implementations.
- Anthropic streaming accepts `refusal` terminals again, and C++/Python
  preserve raw tool-argument bytes while rejecting non-object inputs.
- Gemini rejects empty function-call ids and names; C++/Rust audit unknown
  Interactions response members; Chat and Gemini derived token totals and
  Responses unknown-status losses are structural-error aligned.
- JSON `null` in a signature host field (Anthropic thinking `signature`,
  Gemini part `thoughtSignature`, Interactions thought `signature`) is treated
  as absent on decode in TypeScript and C++, matching the Go reference; any
  other non-string value remains a structural error.
- TypeScript's default Interactions request encode anchors an unsupported
  assistant block at its block path (`messages[i].content[j]`), matching the
  Go reference and the other implementations; the default loss path was
  previously `messages[i]`. Callers matching the old anchor must update
  their loss policies; this is a breaking loss-anchor change under spec/21 §8
  and requires a major release.
- Interactions `image` and `document` decoding follows spec/22 N-IX-4 across
  all five implementations: a present `uri` member (including an explicit
  `null`, an empty string, or a non-string value) drops the item with its
  `unsupported-semantic` loss (Go and Python previously kept `null` or empty
  `uri` items; Go previously raised a structural error for a non-string
  `uri`). An `image` with a missing, empty, or non-string `data` or
  `mime_type` is a structural error (TypeScript, Rust, and C++ previously
  accepted empty strings), and a `document` with an empty or non-string
  `data` or `mime_type` is dropped with its loss (Go previously raised a
  structural error for non-string document fields; TypeScript, Rust, and C++
  previously accepted an empty `data`). Callers relying on the previous
  default behavior must update their loss policies.

## [v4.1.1] - 2026-12-19

### Added

- Go `openai/codex`, TypeScript `@elkpi/oxa/openai/codex`, Rust
  `oxa_responses::codex`, Python `oxa.openai.codex`, and C++
  `oxa/openai/codex.hpp` expose the built-in Codex field catalog as a
  read-only surface (spec/23): Go `Carrier`, `Catalog()`, `ClassifyTurnKey`,
  and `ClassifyFlatKey`; TypeScript `CARRIER`, `catalog()`,
  `classifyTurnKey`, and `classifyFlatKey`; Rust `CARRIER`, `catalog()`,
  `classify_turn_key`, and `classify_flat_key`; Python `CARRIER`,
  `catalog()`, `classify_turn_key`, and `classify_flat_key`; C++ `CARRIER`,
  `catalog()`, `classify_turn_key`, and `classify_flat_key`. The catalog
  gives a value copy or read-only view of the declared flat keys, the
  declared turn keys with their kinds, and the observed turn keys. An
  admission layer can pin the full catalog in a drift test instead of
  probing `InspectTurn`. `InspectRequest`, `InspectTurn`, and the `Report`
  JSON shape are unchanged. From this release on, any catalog membership,
  classification, or kind change is listed key by key in these notes.

## [v4.1.0] - 2026-12-17

### Added

- Optional Codex client-metadata inspector in all five implementations
  (Go `openai/codex`, TypeScript `openai/codex`, Rust `oxa_responses::codex`,
  Python `oxa.openai.codex`, C++ `oxa/openai/codex.hpp`): read-only
  `inspect_request` / `inspect_turn` with a path-based field report
  (spec/23). It does not change Responses decoding, losses, or encoding;
  `client_metadata` stays a single `unmapped-field` loss.
- Field catalog `docs/codex-metadata-fields.json` (profile 1, pinned to
  upstream commit `9776d3c2`) is the single source of key names; per-language
  tables are generated by `scripts/generate-codex-fields.py`
  (`make check-codex-fields`, wired into `make lint` and CI).
- 6 shared conversion vectors (970 → 976) and an 81-case inspection corpus
  (`testdata/codex-metadata.json`) shared by all five implementations.

## [v4.0.0] - 2026-12-12

### Changed

- The Go module path moves to `github.com/elkpi/oxa-protocol/go/v4`, so
  imports and `go get` paths change.
- Listed standard response members now report `unmapped-standard-field`
  instead of `unmapped-field`; code that matches loss reasons exactly must
  accept the new reason.

### Added

- Responses audio input decodes the nested
  `{"type":"input_audio","input_audio":{"data","format":"wav"|"mp3"}}` content
  part — the shape Chat Completions uses — alongside the Codex-compatible
  `audio_url` data URL and `file_id` forms (spec/19 N-AUD-2), across all five
  implementations. The three sources are mutually exclusive; zero or multiple
  is a structural error, and an unsupported `format` is a whole-block
  `unsupported-semantic` loss. Chat and Responses now decode the same nested
  audio input to the same inline `AudioBlock`.
- Responses encode has an opt-in `official_audio_output` option (Go
  `WithOfficialAudioOutput`, Rust `Config::official_audio_output`, TypeScript
  `officialAudioOutput`, Python `official_audio_output`, C++
  `Options.official_audio_output`), default off. It renders plain `wav`/`mp3`
  inline audio as the nested `input_audio` object in user messages and in
  ordinary and custom tool results.

### Fixed

- Responses audio at a position that is not a request audio input (for
  example an assistant message) no longer fails the conversion when its
  payload is malformed; it is dropped with its `unsupported-semantic` loss.
- Chat and Responses response decoding no longer report standard protocol
  members as `unmapped-field` (spec/02 §4.1). `service_tier`,
  `system_fingerprint`, `choices[].logprobs` and the unmapped usage detail
  counts are reported with the new `unmapped-standard-field` reason, so a
  caller can admit them by reason and keep every `unmapped-field` loss fatal.
  The members are still dropped. This changes previously emitted loss reasons
  and requires a major release under spec/21 §8. Callers matching reasons or
  `(path, field, reason)` tuples must update their policies.
- Responses decoding now maps the protocol's usage detail members
  `usage.input_tokens_details` and `usage.output_tokens_details` (spec/11 §4).
  Decoding them previously dropped `cached_tokens` and `reasoning_tokens` and
  reported the whole object as unknown. Encoders emit the protocol's
  spelling; the earlier `input_token_details` and `output_token_details`
  spellings still decode without a loss.

### Changed

- Standard unmapped response members are classified by their actual JSON
  position, not by a reconstructed path string: a literal member name that
  spells a nested path stays `unmapped-field` (spec/02 §4.1 rule 6).
- Responses usage detail members follow one rule across the implementations
  (spec/11 §4): `null` is absent, a non-object member or non-integer detail is
  a structural error, and two non-null spellings for one detail are a
  structural error.
- Rust migration: `ContentPart` gains `input_audio` and `input_audio_present`,
  and `Config` gains `official_audio_output`. A downstream struct literal must
  list the new fields or end with `..Default::default()`. `AudioInputWire` is
  re-exported from the crate root.
- A terminal streaming Responses event whose usage payload fails validation no
  longer commits terminal state or losses, so the event can be retried
  (spec/20 §2.2). Its terminal status losses are rooted at the event's
  `response` member (`response.error`, `response.incomplete_details.reason`),
  so a literal root extension with the same name cannot disturb their order
  (spec/11 §4).
- Streaming Responses decoding treats a `null` `error` member as absent
  instead of a failed response, so `completed` and `incomplete` terminal
  events keep their stop reasons.
- Responses streaming encoders validate every rejectable terminal value —
  usage shape, counts, derived total, and the stop reason — before closing
  output items or committing terminal state, so any rejected terminal event
  can be retried without losing `response.output_item.done` (spec/20 §2.2).
- Go streaming Responses decoding filters a known event to its declared
  members before typed decoding, and keeps a skipped item's lifecycle
  identity (`id`, `call_id`) through the filter so descendant matching still
  validates it. A case-variant member such as
  `Input_Tokens_Details` is audited as `unmapped-field` and can no longer
  override the protocol's `input_tokens_details` or fail the decode. An
  unknown event is reduced to its exact-spelling lifecycle envelope, so a
  `"Type"` case variant cannot redirect it to a terminal event and end the
  stream early.
- Python streaming Responses encoding rejects a wrongly shaped terminal
  `usage` or usage detail as a structural error, so the loss ordinal rolls
  back and the event can be retried.
- A skipped Responses streaming unit stays absorbed for its whole lifecycle
  in every implementation, scoped to its own payload (spec/02 §4, spec/20
  N-S-3): unmodeled fields inside a skipped part are absorbed on
  `response.content_part.done` and on the `response.output_item.done` and
  terminal `response.output[i]` snapshots, and a skipped output item's
  snapshot is absorbed the same way. A later supported part is audited
  normally, and a root-level event extension keeps its own `unmapped-field`
  loss. Absorption matches a terminal snapshot entry to its streamed item by
  id and type rather than array position and verifies the snapshot part's
  native type; an identity that is missing, duplicated, or otherwise
  ambiguous is audited normally, so a snapshot that repeats only some items,
  shifts them, or reuses a skipped position cannot hide a loss. A skipped
  reasoning summary keeps its `summary[i]` path, is anchored at the event's
  `part` member, must close before another part or the item, and does not add
  an empty-summary item loss; Go now follows the same skip lifecycle.
  Python validates a stream index only on event shapes that declare it, so an
  extension such as `output_index` on `response.created` is an
  `unmapped-field` loss, and still rejects a string, boolean, or fractional
  index as a structural error. TypeScript accepts an empty item id on
  descendant events. The shared suite pins the combined lifecycle.
- Go streaming Responses decoding keeps only the exact-spelling lifecycle
  members of an unknown event, so a `"Type"` case variant cannot redirect it
  to a terminal event and end the stream early.
- A streamed reasoning item that closes with no summary part and no
  `encrypted_content` records the same `unsupported-semantic` loss as the
  non-streaming response, in every implementation (spec/20 N-S-11). A JSON
  `null` `encrypted_content` is absent on a request, a response, and a
  streaming snapshot, and any other non-string on a reasoning item is a
  structural error on every implementation; a non-string on a non-reasoning
  item is that item's `unmapped-field` loss (spec/11 N-R-13). A request `id`
  or `status` on a `message`, `function_call`, `function_call_output`,
  `reasoning`, `custom_tool_call`, or `custom_tool_call_output` item — in a
  request, a response, or a streamed output-item event — is recognized and
  dropped with no loss. A response `custom_tool_call_output` decodes to a
  `custom_tool_result` block in every implementation (spec/13 N-C-3); a
  response whose only recognized item is such a result keeps `end_turn`,
  because a result is not a tool call. A streaming terminal snapshot may
  repeat only some streamed `custom_tool_call` items, in any order. In Go the
  exported `OutputItem.Output` field changes from `*string` to `any` so it can
  carry a custom-tool content list; the terminal apply-patch comparison still
  rejects a wrong JSON type and accepts the typed `*string` form. A terminal
  stream snapshot is not decoded for `custom_tool_call_output` entries, so a
  malformed `output` member there does not fail the stream; the non-streaming
  decoder still rejects it. A non-object element in a custom or function tool
  output content list is a structural error in every implementation; only an
  object element that cannot be expressed records a per-item
  `unsupported-semantic` loss. Rust's public `OutputValue` enum gains an `Other(Value)` variant,
  which is a source break for exhaustive matches.
- C++ Responses auditing keys object-member and array-element positions by
  parent and member name, so a literal root key that spells a nested path
  cannot steal a semantic loss's source position in either a request,
  response, or streaming event document.
- TypeScript streaming Responses decoding maps `error.code: "refusal"` to the
  `refusal` stop reason without a loss, so a refusal stream can round-trip on
  the same face. The public `ResponsesResponse.error` type also accepts
  `null`.
- Rust Responses auditing keys node positions by parent object and member
  name, so a literal root key that spells a nested block path cannot steal a
  dropped block's semantic loss position. Array elements are registered under
  their parent path and bracket key, so the same holds for a literal root key
  that spells an element path. Stream part losses resolve their source
  position through the part_event alias in every implementation, so a literal
  root key that spells the logical `output[i].content[j]` path cannot reorder
  them against sibling extensions (spec/02 §4.1 rule 6).
- Rust Chat Completions decoding defers `input_audio` payload validation to a
  recognized user audio position. A malformed payload in an assistant,
  system, or developer message is dropped with its loss instead of failing
  the request (spec/19 N-AUD-1).
- Usage detail member rules are consistent across the implementations: `null`
  is absent, two non-null spellings are a structural error, and a present count
  must be a non-negative integer under either spelling. A present detail object
  without its count is a structural error, an explicit zero is preserved, and
  a null usage object is absent.
- A derived `usage.total_tokens` outside the signed 64-bit range is a
  structural error on both Responses encoding entrypoints (spec/11 §5).
  Streaming encoders build the terminal event before mutating any state, so a
  rejected terminal event — usage shape, counts, derived total, or stop
  reason — leaves no partial output, does not advance the loss ordinal, and
  can be retried (spec/20 §2.2). A streaming detail count must also be an
  in-range integer under the IR contract, not merely non-negative.
- Rust Responses audit positions are keyed by parent object and member name,
  so a literal root key that spells a nested path cannot steal a terminal
  semantic loss's source position.
- The shared suite carries 970 vectors. Responses encoding is unchanged by
  default: inline audio still renders as a data URL.

## [v3.7.0] - 2026-12-07

### Added

- Chat Completions maps the Gemini OpenAI-compatibility tool-call extension
  `extra_content.google.thought_signature` to `ToolUseBlock.Signature` across
  all five implementations (spec/10 N-CC-18), with opt-in Gemini-compatible
  encoding (`gemini_compat_output`). Malformed extension values report one
  `unmapped-field` loss per occurrence and never fail the stream.
- Streaming decoders and raw JSON entrypoints reject duplicate object member
  names; envelope members are recognized only by exact lowercase names, so a
  case-variant member is audited as unknown and never reaches typed decoding.
  Every decoder exposes an incremental loss accessor (`LossesSince` /
  `losses_since`).
- Tool-call variant binding, descendant absorption, per-slot deferred signature
  resolution, and first-choice-only stream decoding are specified and covered
  across all five languages. The shared suite contains 927 vectors.

### Fixed

- Keep deferred signature losses linear and source-ordered, preserve snapshot
  and reference semantics of the loss accessors, restore C++ copy/move and
  `noexcept`, and keep Rust `StreamDecoder` `Send + Sync`.

### Added

- Chat Completions now maps the Gemini OpenAI-compatibility tool-call extension
  `extra_content.google.thought_signature` (spec/10 N-CC-18) across all five
  implementations (Go, TypeScript, Rust, Python, C++): decode restores the token
  to `ToolUseBlock.Signature`, and encode renders it back on the tool call (or a
  supplemental delta in streams). Encode is opt-in: by default a tool signature
  is omitted with one `unmapped-field` loss (standard Chat targets never receive
  the non-standard field); callers targeting Gemini-compatible Chat backends
  enable it per conversion (Go `WithGeminiCompatOutput`, Rust
  `Config::with_gemini_compat_output`, TS/Python `geminiCompatOutput` /
  `gemini_compat_output`, C++ `Options.gemini_compat_output`). A block-start
  signature is authoritative over a later `signature_delta`, the rendered value
  does not depend on argument chunking; a delta-only signature rides on the
  first declared tool delta when no arguments preceded it, otherwise it is a
  supplemental delta after the declaration. A malformed value (non-string or null signature,
  non-object `extra_content`/`google`, or a custom call carrying
  `extra_content`) is reported as one `unmapped-field` loss per occurrence
  (never a structural error), uniformly across implementations; only exact key
  names are recognized, so a case-variant sibling such as `Extra_Content` is
  audited as unknown instead of overriding the signature.
  This lets a Gemini thought signature round-trip through the Chat face instead
  of surfacing as an `unmapped-field` loss that trips a fail-closed stream
  decode. `TextBlock` and reasoning signatures remain `unmapped-field` losses in
  both modes. The shared golden suite is now 911 vectors; manifest regenerated.
  Rust note: `ToolCall`/`ToolCallDelta` carry
  `extra_content: Option<serde_json::Value>` and `Config` gains
  `gemini_compat_output: bool`, so downstream code constructing either with a
  struct literal must add `gemini_compat_output: false` to `Config` and
  `extra_content: None` to `ToolCall`/`ToolCallDelta`.
  Go's `ToolCallDelta` stores `ExtraContent` as `*json.RawMessage`, preserving
  its comparability.

### Fixed

- Chat Completions thought-signature follow-ups: a reused streaming
  `ToolCallDelta` keeps fields the next chunk omits (default `encoding/json`
  semantics) while still mapping only the exact lowercase `extra_content` key;
  a malformed `extra_content` and an unknown sibling loss report in raw source
  order (Go and TypeScript); default stream encode reports a signature omission
  on the event that carries it and uses source event ordinals even across
  filtered blocks; C++ `vectest` runners keep their const-compatible signatures
  with per-vector tags as a const adapter hook. N-CC-18 now spells out the two
  legal stream positions for a delta-only signature and a vector locks the
  arguments-then-signature case; the shared suite is 922 vectors.
- Twelfth follow-ups: typed Chat Completions stream decoding selects the first
  delta choice before parsing, so a malformed payload in another choice cannot
  abort the conversion (Go previously decoded the whole array; a vector locks a
  malformed sibling); Go's raw-JSON scrub matches member names
  case-insensitively, so a case-variant sibling such as `CUSTOM` can no longer
  defeat neutralization of a dropped slot; TypeScript, Python, and C++ reject a
  present tool-call `id` that is neither a string nor null as a structural
  error (spec/20 N-S-10) instead of coercing or ignoring it; deferred
  signature losses resolve in one pass per feed rather than rescanning every
  staged extension, keeping decode time linear on large streams. The shared
  golden suite is now 924 vectors; manifest regenerated.
- Thirteenth follow-ups: absorption is governed by the slot's final state in a
  chunk, so a slot dropped later in the same chunk also absorbs losses already
  recorded for its earlier entries, including a deferred signature and unknown
  members; deferred resolution now anchors each occurrence by identity/index
  instead of re-scanning a global queue, making per-slot binding linear
  (12,000 signed slots bind in roughly Go 14 ms and Rust 30 ms); Go's typed
  stream feed matches the outer `choices`/`delta`/`tool_calls` members
  case-insensitively like `encoding/json` before selecting `choices[0]`. The
  shared suite is now 925 vectors; manifest regenerated.
- Fourteenth follow-ups: the reported loss view is maintained as a stable
  slice/vector instead of rebuilt lazily, so a reference from
  `Losses()`/`losses()` stays valid across feeds and the Rust
  `StreamDecoder`/`StreamEncoder` remain `Send + Sync`; polling losses after
  every chunk no longer re-scans the full list (12,000 chunks: Go ≈1.1 s,
  Rust ≈0.64 s, TypeScript ≈0.31 s, matching the end-only cost). The
  unreachable unbound-slot branch is removed in all five decoders. The
  feature stays targeted at 3.7.0.
- Fifteenth follow-ups: building the reported loss view is deferred until it
  is read, so binding n deferred extensions no longer rebuilds the history per
  slot (12,000 staged-reportable slots: TypeScript ≈3.4 s → ≈0.14 s, Go
  ≈0.53 s → ≈18 ms, Rust linear); a loss snapshot returned by Go or
  TypeScript stays stable while later feeds add or rebuild history; Go
  resolves coexisting case-variant envelope aliases with `encoding/json`'s
  last-match rule; C++ restores the `losses() const noexcept` contract with a
  lazily built, mutex-guarded view.
- Sixteenth follow-ups: Chat Completions now canonicalizes the chunk's
  `choices` and merged `delta` members before typed decoding, so case-variant
  aliases follow `encoding/json` (slices replace, objects merge) instead of the
  preprocessing choosing a different winner; C++ `StreamDecoder` is copyable
  and movable again (a shared mutex guard) and a moved-from decoder no longer
  dereferences a null guard; TypeScript reuses one loss snapshot per revision
  and adds `LossesSince()` for incremental reads.
- Seventeenth follow-ups: C++ no longer rebuilds the loss view on every
  cross-chunk binding merely because losses were read early, so deferred
  binding stays linear after an early read (8,000 slots ≈87 ms rather than
  ≈4.6 s); TypeScript `LossesSince()` tracks delivered losses by identity, so a
  deferred backfill is reported once in source order instead of repeating old
  entries or hiding new ones; Go's alias merge follows `encoding/json`'s null
  semantics before first-choice selection (null `role` is a no-op, null
  `choices` clears the slice, null optional fields clear their pointers).
- Eighteenth follow-ups: stream envelope members are recognized only by their
  exact lowercase names (spec/20 N-S-5), a case-variant member is audited as
  unknown and never reaches typed decoding, and a shared vector locks this in
  all five implementations; every decoder gains an incremental loss accessor
  (`LossesSince` / `losses_since`) that delivers each newly visible loss once
  in cumulative source order, so polling during deferred binding is linear
  (12,000 slots: Go ≈32 ms, TypeScript ≈156 ms) while a full `Losses()` read
  stays a snapshot of that call.
- Nineteenth follow-ups: N-S-5 now covers the chunk's own `id` / `object` /
  `created` / `model` / `usage` members and the usage detail members, and
  declares a chunk that repeats any object member name a structural error; Go
  and Python reject duplicate keys (Rust, TypeScript and C++ already did), Go
  keeps case-variant chunk members out of typed decoding, and a shared vector
  locks the chunk-member behavior in all five implementations (927 vectors).
- Twentieth follow-ups: Rust now rejects a stream chunk that repeats any
  object member name before typed decoding; previously only known struct
  fields were checked, so duplicate keys inside unknown members such as
  `extra_content` silently kept the last value, unlike the other four
  implementations.
- Twenty-first follow-ups: the non-streaming raw-JSON entrypoints for requests
  and responses now reject a document that repeats an object member name,
  matching the streaming rule and the TypeScript/C++ parsers. Go and Rust
  previously accepted duplicates inside unknown members, and Python silently
  kept the last value; a shared raw-JSON rule now covers both modes.
- Twenty-second follow-ups: the duplicate-member rule from spec/02 is now
  enforced by every face's raw-JSON entrypoints in Go, Python and Rust (a
  shared IR helper, Python `RawDocument`, and a shared `oxa-ir` helper), so
  Anthropic, Responses, Gemini and Jev no longer accept repeated keys that
  their Chat Completions face rejects; TypeScript and C++ parsers already
  rejected them globally.
- Twenty-third follow-ups: the duplicate-member rule now also covers the IR
  layer's raw JSON entrypoints in Go, Rust and Python, and Chat Completions no
  longer keeps a second scanner in either language: Go and Rust faces and IR
  all call one shared helper.
- Eighth follow-ups: decoding a reused streaming `ToolCallDelta` survives a
  failed decode untouched and replays `encoding/json`'s member-by-member merge
  (nulls bind nothing, case-variant keys apply in document order); a
  non-string streamed tool `type` binds no variant and is one
  `unsupported-semantic` unit whose later deltas are absorbed (spec/20 N-S-10),
  instead of a structural decode error in Go and Rust or a silent function
  call in C++; C++ rejects a tool-call slot whose wire `id` changes mid-stream
  as an identity disagreement, matching the other four implementations; Rust
  cross-stream runners clear both adapters' per-vector tags on return.
- Tenth follow-ups: an omitted streamed tool `type` is no longer a loss — the
  slot binds when later data or a string type arrives (Go/Rust/C++ dropped such
  calls before) — while a present invalid `type` on an established slot now
  drops that unit with one `unsupported-semantic` loss instead of converting
  silently; same-chunk continuations of a dropped slot are absorbed in Rust and
  Python too; Go's type scrub touches only real `choices[].delta.tool_calls[]`
  entries, so unrelated unknown metadata cannot corrupt a chunk; C++ ignores a
  custom object on an explicit function call and an empty `id` no longer opens
  an identity. Reused `ToolCallDelta` decoding now matches `encoding/json`
  exactly (nulls clear pointers, nested case-variant members apply) while a
  failed decode leaves the receiver untouched.
- Eleventh follow-ups: a bound streamed tool slot never changes variant on an
  omitted `type` (function data keeps its signature; custom data belongs to
  another variant and is ignored), only an unbound slot infers the variant
  from an object-valued custom member (Go now finishes implicit custom calls
  instead of failing), raw-JSON auditing picks the tool-call variant from the
  explicit `type` so `custom: null` no longer hides a function call or its
  extension siblings, `type: null` is a present invalid value in Python too,
  a dropped entry's malformed members are neutralized before the typed decode
  (Go and Rust no longer fail the chunk), and C++ rejects a tool slot that
  reaches closure without id or name.
- Chat Completions streams reject conflicting tool variants and audit
  unrelated fields against the bound variant. Custom tool declarations can
  precede their payload in Go. Go and Rust validate the original index and ID
  of unsupported entries, and Rust accepts JSON-escaped tool type strings.
- Streaming decoders preserve valid sibling calls when an ignored payload is
  malformed. C++ and Python reject invalid native indexes, and TypeScript
  accepts null tool placeholders. Extensions that arrive before type binding
  are reported at their original position if the slot binds as custom.
- Further follow-ups: a copy of a streaming `ToolCallDelta` no longer shares
  opaque `extra_content` storage with the original; C++ and Rust vector runners
  clear per-vector tags when a run ends; C++ records an unknown `finish_reason`
  loss with its chunk so it orders against the chunk's other members; a signed
  Chat response crosses to Gemini as the Part-level `thoughtSignature`
  (a sibling of `functionCall`) with no loss. A reused `ToolCallDelta`
  preserves `encoding/json`'s merge semantics for standard members, including
  nulls and case-variant sibling keys, while isolating the extension. C++ no
  longer maps an explicit unsupported tool type to a function call (the unit is
  dropped with its loss), treats `custom: null` as non-custom, and Rust roots
  that loss at the chunk's array position so ancestor absorption cannot hide a
  sibling call's loss.

## [v3.6.0] - 2026-12-05

### Added

- Gemini Interactions face ([spec/22](spec/22-mapping-gemini-interactions.md))
  across all five implementations. An independent face maps the Interactions
  `steps` schema (`POST /v1beta/interactions`) to IR and back: non-streaming
  requests and responses, the streaming `interaction.created` / step /
  `interaction.completed` event sequence, text, request-side images and PDFs,
  function tools and results, thought summaries and signatures, usage,
  generation settings, and structured output. Unrepresentable constructs
  (server-tool steps, URL/file documents, media in responses) report explicit
  losses; type strictness and tool-pairing rules follow spec/22.
- Cross-face vectors lock Interactions conversions with Chat Completions,
  Anthropic Messages, Responses, and Gemini in both directions. The shared
  golden suite is now 898 vectors; manifest regenerated.

## [v3.5.1] - 2026-12-02

### Fixed

- Chat Completions streaming now tolerates a repeated identical `delta.role`
  (sent by OpenAI-compatible Gemini gateways on every chunk, including the
  `finish_reason` chunk) instead of aborting with `chunk stream already
  started`, while a conflicting non-empty role after stream start remains a
  structural error (spec/20 §3, N-S-5). The shared golden suite is now 780
  vectors.

## [v3.5.0] - 2026-12-02

### Added

- Request-side audio input across all five implementations. `AudioBlock`
  carries inline base64 audio or a provider-qualified reference
  (`openai/file_id`, `google/file_uri`) in user content and ordinary or
  custom request tool results (spec/19). Chat Completions maps WAV/MP3
  `input_audio`; Responses maps Codex-compatible data URLs and file IDs;
  Gemini maps `inlineData`, `fileData`, and `functionResponse.parts`;
  Anthropic Messages and Jev report explicit unsupported losses. No audio
  output, stream events, transcoding, or reference fetching.
- The shared golden suite grows to 779 vectors; manifest regenerated.

### Fixed

- Gemini response decoding parses only the retained first candidate in both
  non-stream and stream entry points; a malformed dropped candidate can no
  longer lose the valid response.
- Responses audio MIME escaping now trims separator whitespace and escapes
  semicolons inside quoted parameter values, so generic MIME parsers read
  parameter names intact.
- Gemini encoders validate the exact `AudioSource` shape and native
  annotation hosts before writing wire JSON; retained candidates reject
  malformed audio sources instead of silently dropping them.
- Chat Completions and Responses emit the audio loss detail for dropped
  request and tool-result audio.

## [v3.4.0] - 2026-11-30

### Added

- Prepare the IR for part-level provider signatures: `TextBlock` and
  `ToolUseBlock` carry an optional opaque `signature`, and a trailing
  `signature_delta` may close `text` and `tool_use` blocks in event streams.
  Chat Completions, Responses, Anthropic Messages, and Jev omit the signature
  with one `unmapped-field` loss per block.
- Google native tool identity: a `source: "google"` definition is a one-member
  JSON object whose key is the tool name (spec/16 N-NT-1). It is not
  recoverable by the current faces.
- Add the Google Gemini face (spec/18) in Go, TypeScript, Rust, Python, and
  C++: native `generateContent` request, response, and streaming conversion
  with part signatures, function-call history, and Google native tool
  declarations.
- Map Gemini `functionResponse.parts[]` for multi-block and media tool
  results; the encoder writes those blocks to `parts[]` with an empty
  `response` projection.

### Fixed

- Thinking-block signatures now report at the part-level loss paths:
  `events[e].block` for a start-carried signature and `events[e].delta` for
  the first `signature_delta`, with `e` the 0-based event ordinal
  (spec/20 §9, §11.1).
- Preserve raw `functionCall.args` tokens in Gemini stream chunks through
  `gemini.EncodeStreamChunkJSON`; `encoding/json` otherwise compacts the
  opaque span.

## [v3.3.0] - 2026-11-12

### Added

- Preserve Responses `type: "compaction"` checkpoints on requests, responses,
  and streams, including checkpoints after segmented assistant messages.
  Preserve same-face Anthropic `compact_20260112` and Responses
  `context_management` compaction triggers as source-tagged native state.
- Preserve Anthropic `server_tool_use` and `web_search_tool_result` history
  with opaque canonical JSON text, including future result object types.
- Preserve Chat Completions request `logprobs`/`top_logprobs` and Responses
  request `top_logprobs` (N-R-24); carry Responses output `logprobs` as
  canonical opaque text on text blocks.

### Fixed

- Translate explicit cache breakpoints across faces only on capable hosts.
  Assistant text, `tool_result` children, tool declarations, and top-level
  request annotations now report the whole capability-gap loss.
- Omit compaction and web-search history blocks with losses on Chat
  Completions and Anthropic streams instead of failing the stream; keep
  Anthropic wire block indexes contiguous.
- Keep integers beyond 2^53 intact when canonicalizing opaque JSON.
- Coordinate all five implementation packages at version 3.3.0; the IR
  document contract remains 0.3.0 and the shared suite contains 646 vectors.

## [v3.1.0] - 2026-11-08

### Added

- Add the SystemOne Jev face (spec/17) across Go, TypeScript, Rust, Python,
  and C++: the TypeSafe AI `/v1/systemone` structured decision protocol
  projects `state + questions` onto the IR and parses model output back into
  typed answers. Jev is nonstream by protocol. All 22 Jev vectors and all
  four Jev cross-protocol pairs pass in the shared 589-vector suite.

### Changed

- Coordinate all five implementation packages at version 3.1.0; the IR
  document contract remains 0.3.0.
- Move the Go module path to `github.com/elkpi/oxa-protocol/go/v3`. Go
  consumers must update imports; old and new package paths have distinct
  Go type identities.

## [v3.0.1] - 2026-11-07

### Fixed

- Audit unknown fields in Responses `additional_tools` tool and container declarations in Go and TypeScript, while preserving item-level extensions and opaque JSON Schema payloads.
- Validate native annotations and their mutual exclusions in positional tool changes and compaction across all five implementations, with value-free indexed error paths.
- Report unknown native sources in Responses positional additions and unknown sources or kinds in retained Anthropic tool changes, including compaction.
- Correct the Go release version constant and check Go release tags against the constant and module major path.
- Keep the IR contract at `0.3.0` and pin behavior with 567 shared vectors.

## [v3.0.0] - 2026-11-06

### Added

- Add ordered `tool_change_groups` to the request IR for mid-conversation tool additions and removals, including Anthropic system messages and Responses `additional_tools`.
- Preserve Anthropic compaction blocks, replay metadata, and their tool changes in request history. Unsupported target faces report explicit losses rather than silently changing the tool inventory.
- Add shared regression vectors for positional function calls and container-grouping losses; the suite contains 564 vectors.

### Changed

- Responses `additional_tools` remain at their conversation position instead of being promoted to request-level `tools`; empty inventories are preserved.
- Bump the IR document contract to `0.3.0`. Consumers with exhaustive content-block matches must handle `CompactionBlock`.
- The Go module path is now `github.com/elkpi/oxa/go/v3`; Go consumers must update imports from `/go/v2`.
- All five language implementations target version 3.0.0.

## [v2.5.3] - 2026-11-05

### Added

- Add `ToolReferenceBlock` (`tool_reference`) across all five implementations to support Anthropic Messages tool search (N-AN-21). Preserves tool reference blocks inside `tool_result.content` (and request history) with native `cache_control` round-trip fidelity.
- Unsupported target faces (OpenAI Chat Completions and Responses) report exactly one whole-block `unsupported-semantic` loss per tool reference block, at the top level and nested in tool result content; annotations attached to the dropped block are not reported a second time.

### Changed

- Pin the `tool_reference` name-resolution and audit rules: a present `tool_name` key must carry a non-empty string (empty or null is a structural error even when `name` is present); `name` is an alias only when `tool_name` is absent; unrecognized properties on the block produce one `unmapped-field` loss each; encoders reject an empty `ToolName` as a structural error, including direct IR requests.
- `ToolReferenceBlock` is a valid request-side `cache_control` host (spec/15 §2); `prompt_cache_breakpoint` remains restricted to text/image/document hosts.
- Lock new tool search reference behavior across 548 shared vectors.
- Keep the IR document contract at `0.2.0`.

## [v2.5.2] - 2026-11-05

### Added

- Add `EncryptedContentBlock` to preserve OpenAI Responses reasoning `encrypted_content` as opaque replay state through IR and Responses request/response/stream round trips. Distinct reasoning items retain their own summaries and ciphertexts; unsupported target faces omit ciphertext with one safe `unsupported-semantic` loss.
- Decode and encode Responses streaming `web_search_call` items as atomic `WebSearchCallBlock`s. Provider progress events remain explicitly unsupported and produce one contained loss each.

### Changed

- Document Responses reasoning signature losses with stable cross-language details and lock new behavior with 539 shared vectors.
- Keep the IR document contract at `0.2.0`.

## [v2.5.1] - 2026-11-03

### Fixed

- OpenAI Responses accepts an explicit empty `additional_tools.tools` array as a no-op with one bounded loss. The item no longer splits assistant/tool-result runs or `apply_patch` call/result pairing. Missing or non-array `tools` values still fail, and named `namespace`/`toolbox` containers still require non-empty children.

## [v2.5.0] - 2026-11-01

### Added

- 在通用 IR 请求参数中增加可选 `verbosity`，OpenAI Chat Completions 与 Responses 之间双向映射（`low` | `medium` | `high`）；Anthropic 编码时明确报 `unmapped-field`。
- 请求 `metadata` 接入 `Request.Metadata`。OpenAI Chat Completions 与 Responses 字符串键值对双向零损失保真。Anthropic 映射 `user_id`，其余键逐条按源词法顺序报 `unmapped-field`。
- `SystemBlock` 扩展可选 `role: "developer"`。Responses 与 Chat Completions 的 developer 指令实现 1:1 双向保真回转。Anthropic 无 developer 角色，文本合入 system 并按块产生 `degraded` 角色损失。
- 扩展 `TextCitation.source` 支持 `"openai"`，无损承载 Responses 响应端 `output_text.annotations` 文本注释，多文本块区间完全隔离。Chat Completions 与 Anthropic 编码时记录单次 `unsupported-semantic` 损失；Anthropic 流式自动安全吸收原生事件。
- 用户文档与文件输入跨面打通（OpenAI Responses `input_file` ↔ OpenAI Chat Completions `file` ↔ Anthropic Messages `document` ↔ 通用 IR `DocumentBlock`），零损保留文件内容；Chat Completions 不支持 url 及非 PDF 数据流时产生明确报损。
- 深度对齐 Anthropic `thinking` 模式与 OpenAI Responses `reasoning`。`budget_tokens <= 1024` 统一映射为 `Params.ReasoningEffort "minimal"`，实现闭环对称；`thinking.type == "enabled"` 时非法或非正预算作为结构错误严格拒绝。
- 新增 `RefusalBlock` 内容块，打通 Chat Completions `message.refusal`、Responses `refusal` 与 Anthropic `stop_details.explanation`。Anthropic 策略分类 `category` 转入 OpenAI 时产生单次 `unsupported-semantic` 损失；Anthropic 编码端将拒绝块渲染为 `stop_details` 对象。
- 在 `ToolChoice` 中增加可选布尔字段 `disable_parallel`。OpenAI `parallel_tool_calls` 与 Anthropic `tool_choice.disable_parallel_tool_use` 按布尔极性取反实现跨面零损失保真。
- 支持 OpenAI 请求 prompt 缓存分区键 `prompt_cache_key`。Chat Completions 与 Responses 之间 1:1 双向零损回转；编码至 Anthropic 时产生 `unmapped-field` 遗漏损失。
- 支持 OpenAI 请求级缓存配置 `prompt_cache_options`（支持显式 null、已知 mode/ttl 校验）与内容块级显式缓存断点 `prompt_cache_breakpoint`（支持 TextBlock、ImageBlock、DocumentBlock、SystemBlock）。单文本块与系统块触发简写保护，严禁坍缩为纯文本，确保断点对象在 wire 上完整保真；编码至 Anthropic 时产生精确的 `unmapped-field` 损失。

### Changed

- 共享向量总库扩展至 530 个向量（其中 383 个规范 0.2.0 向量）。
- IR contract 保持 `0.2.0`。

## [v2.4.13] - 2026-10-30

### Added

- Anthropic Messages 原生 `output_config.format` JSON Schema 与通用 IR `ResponseFormat` 双向映射，支持与 `output_config.effort` 共存，并通过共享向量验证跨协议损失。
- 增加保留 schema 原始文本的 JSON 编码入口：Go `messages.EncodeRequestJSON`；Python `dump_request_json` / `encode_request_json`；Rust `request_from_json` / `request_to_json` / `encode_request_json`；C++ `parse_lossless` / `dump_request_json` / `encode_request_json`。TypeScript 使用 `parseJson` / `stringifyJson`。

### Changed

- 通用 IR 的 JSON Schema `name` 允许缺省；OpenAI 目标仍要求非空名称，不合成名称，并在无法映射时记录损失。Anthropic 无法表达的 `name`、`description` 和 `strict` 分别报损；`json_object` 继续显式报损。
- **Rust API 兼容性提示：** `ResponseFormat::JsonSchema` 新增 `schema_raw` 字段；直接构造该枚举变体的调用方需提供该字段，穷尽解构需相应调整，此为公开 API 兼容性变更。Rust 启用 `serde_json/arbitrary_precision` 以保留大数；Cargo 的特性合并可能同时改变同一依赖图中 `serde_json::Number` 的行为。
- Anthropic 请求的 `stream` 传输标记仍按既有策略单独记录 `unmapped-field`；它不影响 `output_config.format` 映射。
- Responses 非流式 `web_search_call` 历史项映射为 `WebSearchCallBlock`，保留 `id`、`status`、`action` 及可选顶层扩展字段 `extra`。Chat Completions 与 Anthropic 编码时省略并报 `unsupported-semantic`；流式仍整项报损。这是需要穷尽匹配更新的公开内容块扩展，IR contract 保持 `0.2.0`。

## [v2.4.12] - 2026-10-27

### Added

- 函数工具新增可选 `strict` 三态 IR 字段，在 Responses、Chat Completions 与 Anthropic Messages 之间保留缺省、`false` 和 `true`，包括 Responses 嵌套容器及 `additional_tools`。
- 扩充共享向量，覆盖三态、各协议编解码、嵌套工具及六个跨协议方向；结构化输出的 `ResponseFormat.Strict` 不变。
- C++ 增加 `ir::dump_request_checked`，在输出 canonical request 前校验工具 strict、native 约束及 loader 可接受性。

### Changed

- 移除原先针对 Responses 函数工具 strict 的 `unmapped-field` 损失；OpenAI wire `strict: null` 统一归一为缺省，Anthropic 普通工具的非布尔 strict 作为结构错误拒绝。IR contract 保持 `0.2.0`。

## [v2.4.11] - 2026-10-25

### Added

- Anthropic Messages 思考历史、请求控制与引文保真（spec/01, spec/02, spec/12 N-AN-17/18/19, spec/15 §3.1/3.3/3.8, spec/20 §4.4）：
  - **`RedactedThinkingBlock`（`redacted_thinking`）**:
    - 新增密封 IR 内容块 `RedactedThinkingBlock`，判别值为 `redacted_thinking`，携带不透明加密数据载荷 `data: string`。
    - 支持 Anthropic assistant 思考历史多轮往返保真；禁止出现在 user 消息中（作为结构错误拒绝）。
    - 流式事件中作为原子块（atomic block）支持 `content_block_start` 与 `content_block_stop`，拒绝接收任何 delta。
    - 跨协议转换至 OpenAI Chat Completions 或 Responses 时整块安全省略，并生成单条自描述 `unsupported-semantic` 损失（`detail: "anthropic encrypted thinking replay state; the target face cannot preserve this block"`），绝不泄露加密载荷。
  - **`between_tools` 思考模式**:
    - `thinking_mode` 原生注解扩展接受 `"between_tools"`，支持多步工具调用间的思考控制。
    - 严格校验互斥语义：`thinking: {"type": "between_tools"}` 禁止同时声明 `budget_tokens` 或 `display`，违反时作为结构错误拒绝。
  - **`top_k` 采样过滤参数**:
    - 在 IR `Request.native` 容器中保留原生非负安全整数 `top_k`（`0 <= top_k <= 9007199254740991`，含显式 `0`），Anthropic 同面解码与编码保真回转。
    - 跨面转换至 OpenAI 时安全省略并记录自描述 `unmapped-field` 遗漏损失。
  - **`disable_parallel_tool_use` 并行工具开关**:
    - 在 IR `Request.native` 容器中保留布尔值开关，Anthropic 解码时将 `tool_choice.disable_parallel_tool_use` 保真捕获；同面回转时精准恢复至 wire 上的 `tool_choice` 对象中。
    - 结构语义约束：禁止挂载在 `tool_choice: "none"`（或 `"type": "none"`）上，违反时作为结构错误拒绝。
    - 跨面转换至 OpenAI 时作为原生选项安全省略并记录 `unmapped-field` 损失。
  - **文本块引文 `citations` 与流式增量 `citation_delta`**:
    - 在 `TextBlock` 上定义 `citations: []TextCitation`，流式事件中扩展 `Delta` 联合支持 `citation_delta`（`DeltaTypeCitation`）。
    - 结构化校验涵盖 5 种位置类型：`char_location`、`page_location`、`content_block_location`、`web_search_result_location`、`search_result_location`，未知类型优雅报 `unsupported-semantic` 损失，未知属性报 `unmapped-field` 损失。
    - 引文仅允许挂载在 assistant 文本块与响应流中；禁止出现在 user 文本块或 `tool_result` 文本块中（返回结构错误拒绝）。
    - 请求回显保真：响应引文作为后续多轮对话的 assistant 消息回显时，剥离响应专属的 `file_id` 属性，并在 `file_id` 非空时报告明确的 `unmapped-field` 损失。
    - 跨面转换至 OpenAI Chat Completions 或 Responses 时，引文被安全剥离并记录单条 `unsupported-semantic` 损失。
  - Go、TypeScript、Python、Rust、C++ 全部 5 门语言 100% 对齐实现并全量绿灯通过。
- 新增 17 条共享黄金向量（389 → 406），覆盖思考历史往返、冲突校验、top_k、并行工具控制、文本引文结构化校验、回显剥离、流式引文增量及跨面损失。

### Changed

- Spec 版本、五种语言实现版本和状态矩阵统一更新至 `2.4.11`；IR contract 保持 `0.2.0`。
- `spec/schema/ir.schema.json` 扩充 `redactedThinkingBlock`、`textCitation` 与 `citationDelta` 定义。

## [v2.4.10] - 2026-10-24

### Added

- Anthropic Messages: 支持每工具 `eager_input_streaming` 原生三态保真（spec/12、spec/15 §3.6）：
  - 显式 `true` 记录为 `NativeAnnotation`（`source: "anthropic"`, `kind: "eager_input_streaming"`），跨面至 Chat Completions / Responses 时产生 `degraded` 损失（detail: `"target does not preserve eager tool input streaming semantics"`）。
  - 显式 `false` 记录为 `NativeAnnotation`，跨面至默认缓冲流式的目标面时享受双重保障零损（0 loss）放行。
  - wire 缺省时不生成注解，同面编码时严格按原样省略。
  - 非布尔类型输入校验为不可恢复结构类型错误；32 个工具声明携带该参数时彻底杜绝 loss 放大告警（0 解码损失）。
- OpenAI Chat Completions: 标准请求控制（`store`、`stream`、`stream_options`、`max_completion_tokens`）保真与解构（spec/10、spec/15 §3.7）：
  - `max_completion_tokens` 直接映射为通用 IR `Params.MaxTokens` 并通过原生注解保留拼写形态，同面回转精准恢复；与 `max_tokens` 同时出现时作为结构错误拒绝。
  - `store`（模型蒸馏数据留存）解码为原生注解，OpenAI 家族内无损保留；跨异构平台时 `store: true` 严格报 `unsupported-semantic` 损失，`store: false` 零损放行。
  - `stream` 传输标记解码为原生注解，非流式解码器安全接纳，跨面 0 loss，同面精确还原。
  - `stream_options`（`include_usage`、`include_obfuscation`）强类型结构校验，未知扩展子属性精确产生 `unmapped-field` 报损，跨面降级为 `degraded` 损失。
- 安全可观测性辅助工具（spec/15 §7）：
  - 在 IR 模块新增轻量只读损失指纹结构 `LossFingerprint` 与工具函数 `FingerprintLosses`，严格剔除包含潜在敏感数据的 `Detail`，支持按需上限截断，全 5 门语言 100% 同步提供。
- 新增 8 条共享黄金向量（381 → 389），覆盖工具细粒度流式三态回转与跨面降级、Token 限制映射与拼写记忆、标准请求控制回转与跨面转换。

### Changed

- Spec 版本、五种语言实现版本和状态矩阵统一更新至 `2.4.10`；IR contract 保持 `0.2.0`。

## [v2.4.9] - 2026-10-24

### Added

- OpenAI Responses 层级工具容器与原生工具支持（spec/11 N-R-15、spec/15 §3.4、spec/16 N-NT-5）：
  - 支持 `namespace` 与 `toolbox` 层级容器解码，子工具递归扁平化为点分工具名称（如 `editor.submit_patch`、`repo.read`），并通过 `NativeAnnotation` 保留容器类型以供高保真回写重组。
  - 支持 `input[]` 中 `additional_tools` 声明项的解包并提升至请求顶层 `Tools`。
  - 支持 `function_call` 与 `custom_tool_call` 的 `namespace` 属性解析、命名空间规范化与编码拆分。
  - 支持 `tool_choice` 对命名空间工具（包含嵌套与点分名称）的强类型选择与拆分回写。
  - 容器空数组、缺失/非法名称、展平后名称冲突严格校验为结构错误。
  - Responses 原生支持 `defer_loading`（仅限 `true`）无损回转，仅跨面至 Chat Completions 时产生 `degraded` 遗漏损失。
  - 扩展平台内置原生工具声明支持（`web_search`、`file_search`、`code_interpreter`、`computer`、`mcp`、`tool_search` 等），映射为 `type: "native"`、`source: "openai"`，原始 JSON 声明文本严格保真，同源回写，跨面安全省略并记录 `unsupported-semantic` 损失。
  - Go、TypeScript、Python、Rust、C++ 全部 5 门语言 100% 同步实现并全量绿灯通过。
- 新增 13 条共享黄金向量（359 → 372），覆盖命名空间、工具箱、动态注入、命名空间工具调用/选择、OpenAI 原生内置工具声明及其跨协议映射。

### Changed

- Spec 版本、五种语言实现版本和状态矩阵统一更新至 `2.4.9`；IR contract 保持 `0.2.0`。

## [v2.4.8] - 2026-10-23

### Added

- Anthropic Messages `document` 内容块的 typed IR 支持（spec/01、spec/12 N-AN-16、spec/15 §3.5）：
  - 新增请求侧 sealed `DocumentBlock`，以扁平 `media_type` + `data`、`url` 或 `file_id` 三选一建模 `base64`、`url`、`file` source；base64 payload 始终作为不透明文本保留，不解码、不重写。
  - Anthropic Messages 解码/编码支持三种 source 的无损回转，并支持嵌套于 `tool_result.content[]`；缺 source、缺必填字段、非法 citations/title/context 类型均为结构错误，未知 document source 整块产生 `unsupported-semantic` 损失。
  - `title`、`context`、`citations` 作为 document 级 `NativeAnnotation` 保留，`cache_control` 继续走块级原生注解；OpenAI Chat Completions 与 Responses 无 document 语义时整块省略并产生一条 `unsupported-semantic` 损失，不额外重复报告块内注解。
  - Go、TypeScript、Python、Rust、C++ 五种实现同步支持 canonical IR codec、native 校验、原始 JSON 审计、同面回转及跨面损失。
- 新增 7 条共享黄金向量（352 → 359），覆盖三种 document source 的双向映射、嵌套 tool result、未知 source 和两条跨面降级；原 `loss-unknown-block-to-ir` 向量改用真正未知的 `mystery_block`。

### Changed

- Spec 版本、五种实现版本和状态矩阵更新至 `2.4.8`；IR contract 保持 `0.2.0`。
- C++ CMake package version 从此前遗漏更新的 `2.4.5` 对齐至 `2.4.8`。

## [v2.4.7] - 2026-10-22

### Fixed

- Anthropic Messages 工具 GA 属性 `defer_loading` 保真与跨面降级 (spec/15 §3.4, N-NAT-2/3, N-AN-14)：
  - 修复 Anthropic Messages 解码器因审计白名单未包含 `defer_loading` 导致将合法延迟装载工具属性误判为致命 `unmapped-field` 损失（`path: "tools[N].defer_loading"`），阻塞 Claude Code 等使用 Tool Search 的客户端请求走 OXA 路径的问题。
  - 依据 spec/15 Native Request Options 规范制定扩展契约：
    - 在通用 IR 的 `Tool.native` 原生选项容器中建模 `kind: "defer_loading"`，Anthropic 解码时将 `defer_loading: true` 保真捕获，**无解码损失（0 decode loss）**。
    - 严格校验 `defer_loading` 类型（必须为布尔值，非布尔值返回结构解析错误）及 API 冲突语义（同一工具不可同时携带 `defer_loading: true` 与 `cache_control`，冲突时返回明确结构错误）。
    - 针对默认行为 `defer_loading: false` 或缺省，保持 API 缺省语义，不生成附加项与损失。
    - 原生回转保真：编码回 Anthropic 时依据 `Tool.native` 完整恢复 wire 上的 `"defer_loading": true`。
    - 跨协议中立降级：编码至无 Tool Search / 延迟装载支持的目标面（OpenAI Chat Completions、OpenAI Responses）时，由于工具定义本身已完整下发至目标上下文，仅按需装载优化退化，通过既有原生遗漏收集管线自动发射自描述的 `degraded` 损失（`field: "defer_loading", reason: "degraded"`）。
  - 在 Go、TypeScript、Python、Rust、C++ 全部五种语言中同步对齐上述审计白名单、校验、保真与跨面降级实现。
  - 新增 4 个共享黄金向量（向量总数 348 → 352）：
    - `anthropic.nonstream.native-tool-defer-loading-to-ir`
    - `anthropic.nonstream.native-tool-defer-loading-from-ir`
    - `cross.nonstream.anthropic-to-chatcompletions-tool-defer-loading`
    - `cross.nonstream.anthropic-to-responses-tool-defer-loading`
- 版本与规范状态：
  - 更新 Spec 版本至 `2.4.7`，IR contract 保持 `0.2.0`；
  - 更新 README、规范说明与各语言版本状态矩阵至 `v2.4.7` 准备态。

## [v2.4.6] - 2026-10-22

### Fixed

- PR #55 审查修订：
  - 修订 spec/12 N-AN-15：明确本版不识别 server-tool-result 例外（`assistant` 前驱一律结构错误，识别该例外推迟到后续版本）；文档化空 content 块数组的 system 消息行为（不产生 IR 文本块，仅记录 degraded loss）；规范固化 role 的 degraded loss 先于该消息 content 派生损失的输出顺序。
  - 修复 Go、Rust typed 解码路径的报损顺序：`messages[i].role` 的 degraded loss 现先于该消息 content 派生的损失（如非法 `cache_control` 的 unmapped-value），与 spec/02 源 encounter order 一致；TypeScript、Python、C++ 经审计层按源位置排序本就正确，补回归测试钉住。
  - 移除 Go 解码器中恒为 false 的 server tool 例外占位函数，对齐规范修订。
  - 新增共享黄金向量 `anthropic.nonstream.mid-conversation-system-blocks-to-ir`，锁定块数组 content 的 `cache_control` 原生注解保留语义（向量总数 347 → 348）。
- Anthropic Messages 会话中间 `role: "system"` 消息支持与降级折叠规范 (N-AN-15)：
  - 修复 Anthropic Messages 解码器将 `messages[]` 中合法的会话中间 `role: "system"` 消息直接作为未知角色拒绝（`unknown role "system"`），导致 Claude Code 等官方客户端请求无法走 OXA 路径的问题。
  - 依据 Anthropic 官方 GA 规范制定 N-AN-15 规则：
    - 严格校验 placement 约束（不可为 `messages[0]`，首个指令必须使用顶层 `system`；前驱必须为 `user` 角色；后继不可为 `user` 角色）；违规返回明确结构错误。
    - 严格校验 content 约束（仅允许纯文本字符串或 `type: "text"` 块数组，非文本块返回结构错误）。
    - 将会话中间 system 消息文本追加至 IR `Request.System[]`，并保留文本块上的 `cache_control` 原生注解。
    - 由于 IR 请求级 `system` 位于消息序列前缀、无法保留指令中间生效位置，逐条折叠消息记录一条自描述的 `degraded` 损失（`path: "messages[i].role", field: "role"`）。
  - 在 Go、TypeScript、Python、Rust、C++ 五种语言中同步实现上述校验与折叠契约，并通过新增共享黄金向量 `anthropic.nonstream.mid-conversation-system-to-ir`（向量总数达到 347）。
- 版本与规范状态：
  - 更新 Spec 版本至 `2.4.6`，IR contract 保持 `0.2.0`；
  - 更新 README、规范说明与各语言版本状态矩阵至 `v2.4.6` 准备态，标明最新已发布版本为 `v2.4.3`。

## [v2.4.5] - 2026-10-21

### Fixed

- PR #54 审查修正（原生工具声明与 custom 判定）：
  - 修正 TypeScript、Python、Rust、C++ 将 Anthropic 显式 `type:"custom"` 且携带真实 JSON Schema 的普通用户工具误判为自由文本 custom 工具的问题：此前 `input_schema` 被无损失丢弃，回写时替换为单属性包装 schema。现按 spec/16 §3 沿用 schema-wrapper 判定，新增共享黄金向量锁定该行为（向量总数 345 → 346）。
  - 修复 Rust typed 解码路径（`serde_json::from_str` + `decode_request`）丢弃 Advisor 声明中 `model`、`max_uses` 等配置且不报损失的问题；现通过 raw source 捕获完整声明原文。
  - 修复 Python 同协议回写原生声明时浮点字面量被静默取整的问题（如 `9007199254740993.0` → `9007199254740992.0`）；双精度无法精确表示的整数字面量现以精确整数恢复（spec/16 数值恢复语义澄清）。
  - 修复 Go 普通 `ToolWire` 的公开字段修改被 `Raw` 原文回写静默覆盖的问题；原文回写现限定在原生声明边界。
  - 为 TypeScript、Python、Rust、C++ 的 Anthropic 编码入口补齐原生声明身份校验（definition 必须为对象、native type、name 与外层一致），堵住悬空 `tool_choice` 与空工具对象输出；Rust IR 反序列化同步执行 N-NT-1 校验。
- Anthropic 原生命名工具声明保真与跨面损失报告（spec/16 / N-NT-1..4）：
  - 修复 Anthropic Messages 解码路径无条件要求工具声明携带 `input_schema`，导致合法的 Anthropic Advisor、服务端工具及客户端内置工具（如 `advisor_20260301`、`bash_20250124` 等）无法通过解码、直接报错且无 fallback losses 的阻断性问题。
  - 在 IR 中扩展来源限定的 `Tool[type=native]` 变体，字段为 `name`、`source`、`definition`，以完全不透明的原始 JSON 对象文本保存声明内容（含嵌套模型、最大调用次数、缓存及厂商私有配置），IR contract 保持 `0.2.0`。
  - 在 Anthropic Messages 解码阶段将带非空且非 function/custom 的 `type` 命名工具识别为 native 工具并完整保留原文；普通 function 工具维持严格对象 `input_schema` 检查，非字符串 `type`（含 null）与非对象声明维持结构错误拒绝。
  - 同协议回转时完整恢复 Anthropic 原生声明配置；跨协议编码至 OpenAI Chat Completions 或 OpenAI Responses 时，逐声明省略并产生精确自描述的 `unsupported-semantic` 损失；指向被省略原生声明的命名 `tool_choice` 联动省略并报损，避免悬空调用。
  - 在 Go、TypeScript、Python、Rust、C++ 五种语言中同步实现上述契约与字段审计规则，并通过 15 条新增共享黄金向量（涵盖 Advisor、内置工具、扩展配置、混合声明、同源往返与跨面报损，向量总数达 345）。
- 文档与版本状态：
  - 发布 Spec 16 原生工具声明规范，更新 Spec 版本至 `2.4.3`；更新 README、规范说明与各语言版本状态矩阵至 `v2.4.5` 准备态，标明最新已发布版本为 `v2.4.3`。

## [v2.4.4] - 2026-10-21

### Fixed

- OpenAI Responses 推理摘要 `summary_text` 解码保真（spec/11 §4 / N-R-13）：
  - 修复 Go 参考实现中 `OutputContent` 的 raw JSON 变体 schema 仅识别 `output_text` 而未包含 `summary_text`，导致 `DecodeRequestJSON` 与 `DecodeResponseJSON` 在原始 JSON 过滤阶段将 `summary[].text` 静默抹除且不报损的问题。
  - 在 Go `types.go` 补齐 `PartTypeSummaryText = "summary_text"` 常量定义，并在 `rawjson.go` 中将 `OutputContent` schema 变体对齐为同时接受 `output_text` 与 `summary_text`。
  - 补充请求侧、响应侧及多块混合场景下保留 `summary_text` 文本且与类型化解码保持一致的回归测试。
  - 对齐 TypeScript、Rust、Python、C++ 的非流式响应解码，使其与 Go 一样保留标准 `summary_text`，并继续兼容 `output_text`。
  - 统一五种语言的摘要边界报损：缺失或未知 `type` 跳过该摘要并产生一条逐项 `unsupported-semantic`，不生成空 ThinkingBlock；已识别摘要中的非空 `annotations` 产生一条 `unmapped-field`，空 annotations 继续免报损。
  - 新增 12 条共享黄金向量，覆盖请求和响应的标准摘要、混合摘要、未知类型、缺失类型、annotations 与未知扩展字段，总向量数为 330；Go 增加 typed/raw 完整 IR 与 loss 一致性测试。
  - 编码器、流式行为和既有 `id` / `status` / `encrypted_content` 等元数据报损策略保持不变。
- 文档与版本状态：
  - 更新项目 README、规范说明与各语言版本状态矩阵至 `v2.4.4` 准备态，标明最新已发布版本为 `v2.4.3`。

## [v2.4.3] - 2026-10-19

### Fixed

- Anthropic Messages 原生请求系统块缓存控制回转保真（spec/15 §3.2 / N-AN-14）：
  - 修复 Go 参考实现中 `getBlockCacheControl` 缺少 `ir.SystemBlock` 类型分支，导致 `system[]` 块上的 `cache_control` 在 Anthropic → IR → Anthropic 同协议往返编码时静默丢失的问题。
  - 为 Go 模块补充单个/多个系统块不同缓存配置（TTL 省略、5m、1h）以及直接构造 IR 系统块的往返回归测试。
- 文档与版本状态：
  - 更新项目 README、规范说明与各语言版本状态矩阵至 `v2.4.3` 准备态，标明最新已发布版本为 `v2.4.2`。

## [v2.4.2] - 2026-10-18

### Fixed

- 跨面通用遗漏报损缺省保障（spec/15 §4.1）：
  - 修复直接构造的 IR 或旧版 IR 在省略 `omission` 或其 `detail` 为空时，跨面编码至 Chat Completions / Responses 缺失自描述遗漏报损的问题。
  - 在 Go、TypeScript、Python、Rust、C++ 五门语言的通用遗漏收集 helper 中统一为 `cache_control` 提供缺省自描述 `unmapped-field` 报损与规范 `detail`。
  - 为五门语言参考实现补齐直接构造 IR 与空 detail 场景的显式断言测试。
- 依赖管理：
  - 恢复 `rust/Cargo.lock` 中意外升级的 7 个无关依赖版本，严格保持最小补丁边界。
- 文档状态：
  - 更新项目 README 与各语言版本状态矩阵至 `v2.4.2` 准备态，标明最新已发布版本为 `v2.4.1`。

## [v2.4.1] - 2026-10-18

### Added

- Anthropic `cache_control` 跨面遗漏自描述说明（spec/15 §3.2, §4）：
  - 当携带 `cache_control`（顶层、system 块、消息 content 块、嵌套 tool_result、tools）的 Anthropic 请求跨面编码至无 cache 断点表示的目标面（Chat Completions / Responses）时，`unmapped-field` 遗漏记录填充规范化 `detail`:
    `"anthropic-native cache breakpoint; the target face has no cache_control representation"`。
  - 明确该遗漏属于协议能力缺口（capability gap，目标面 wire 无法表达），而非实现缺失；调用方可据此按意图放行或区分该遗漏。
  - 保持目标面 wire 结构、loss 数量/path/field/reason 及 Anthropic 内部无损回转不变。
- 新增跨协议断点黄金向量 `cross.nonstream.anthropic-to-chatcompletions-cache-breakpoints-request`（总向量数扩充至 318 条，spec 0.2.0 向量达到 168 条）。
- Go、TypeScript、Python、Rust、C++ 五门语言参考实现 100% 保持一致与通过验证。

## [v2.4.0] - 2026-10-18

### Added

- Anthropic Messages 完整请求配置保真与原生回转（spec/15, N-AN-14）：
  - 推理模式保真：`thinking.type: "adaptive"`、`"disabled"` 与 `"enabled"` 完整保留至 IR `NativeAnnotation`，解决以前 adaptive thinking 被静默丢弃的问题。
  - 推理预算保真：`thinking.budget_tokens` 结合通用 effort 进行双向保真与降级覆盖去重；中间调用方修改 effort 后新值在输出时生效（显式编辑优先原则）。
  - 推理显示配置保真：支持 `thinking.display`（`summarized`、`omitted`、`updates`）解析与原生恢复。
  - 显式推理配置保真：支持 `output_config.effort`（`low`、`medium`、`high`、`xhigh`、`max`）解析与映射。
  - Prompt Caching 保真：支持顶层、system 块、消息 content 块及 tools 各层 `cache_control`（`ephemeral`，含 `ttl: "5m"/"1h"`）解析与原生恢复，解决以前 cache_control 被误判为 unmapped-field 的阻断性问题。
  - Context Management 保真：支持官方 Beta 特性 `context_management.edits`（`clear_tool_uses_20250919`、`clear_thinking_20251015`）解析与原生恢复。
- 通用 IR `Params.ReasoningEffort` 扩展支持 `xhigh` 与 `max`，在三大协议面（Anthropic、Chat Completions、Responses）间对等映射。
- 中立遗漏报损（Omission Metadata）：编码到不支持特性的目标 spoke（Chat Completions / Responses）时，由通用中立 helper 依据预存元数据在编码阶段准确报损。
- 请求专用 Schema 与上下文隔离：通过 `$defs/requestBlock` 确保 native 注解仅存在于请求侧，严格禁止污染响应块和流式事件。
- 新增 36 条原生请求配置黄金向量（总数从 281 条扩充至 317 条，spec 0.2.0 向量达到 167 条）。
- Go、TypeScript、Rust、Python、C++ 五门语言参考实现 100% 验证通过。

### Changed

- 协调版本号升级为 `v2.4.0`（次版本号升级），IR contract 维持 `0.2.0`（双向兼容读取 `0.1.0`）。

## [v2.3.1] - 2026-10-17

### Added

- OpenAI Chat Completions 官方原生 Custom Tools 支持（N-CC-14）：
  - 工具声明：支持 `type: "custom"` 工具规范（`name`、`description`、`format`）。
  - 工具选择：支持 `tool_choice: {type: "custom", custom: {name: "..."}}` 映射至 IR `ToolChoice`。
  - 工具调用：支持 `tool_calls[i]: {id, type: "custom", custom: {name, input}}` 双向保真映射至 `CustomToolUseBlock`。
  - 工具结果：支持 `role: "tool"` 消息承载字符串或 block 列表输出，正确映射至 `CustomToolResultBlock`。
  - 流式增量：`ChoiceDelta.tool_calls` 支持增量发射与解析 `custom.input` 片断，结束于 chunk `finish_reason: "tool_calls"`。
- Anthropic Messages 单属性结构化包装 Custom Tools 支持（N-AN-13）：
  - 工具声明：生成单属性 `input_schema: {type: "object", properties: {input: {type: "string"}}, required: ["input"]}` 包装。
  - 模型调用：文本输入无损包装为 `tool_use.input: {input: "<raw_text>"}`，解码时自动提取识别为 `CustomToolUseBlock`。
  - 工具结果：`tool_result.content` 承载纯文本或 block 列表，与调用 ID 关联解码为 `CustomToolResultBlock`。
  - 流式解包与回放：解码端缓冲 `input_json_delta`，闭合时解包提取原始文本并回放 `CustomToolUseBlock` 与 `CustomToolInputDelta`；编码端将 `CustomToolInputDelta` 包装发射为紧凑型 `input_json_delta`（`{"input":"..."}`）。
- 新增 18 条 Custom Tools 黄金向量（含 2 条跨协议跨模式向量），黄金向量总数由 263 条扩展至 281 条（其中 spec 0.2.0 向量达到 130 条）。
- Go、TypeScript、Python、Rust、C++ 五门语言参考实现 100% 验证通过。

### Changed

- 版本号升级为 `v2.3.1`（修订版本），IR contract 维持 `0.2.0`（双向兼容读取 `0.1.0`）。
- Chat Completions 与 Anthropic Messages 面对 Apply Patch 继续保持规范丢弃降级并记录 `unsupported-semantic` loss。

## [v2.3.0] - 2026-10-16

### Added

- OpenAI Responses Apply Patch 端到端实现（N-AP-1 ~ N-AP-5）：支持 `apply_patch` 专用声明、选择、调用与结果项。
- 引入强类型 `ApplyPatchOperation` 判别联合体（`create_file`、`delete_file`、`update_file`），严格禁止对 `delete_file` 附带 diff，保证 `path` 与 `diff` 不透明文本保真。
- 引入 `ApplyPatchToolUseBlock` 与 `ApplyPatchToolResultBlock`，解耦调用状态（`in_progress` / `completed`）与结果状态（`completed` / `failed`）。
- 实现同轮次请求项成对关联校验（N-AP-3, INV-3）与成对语义过滤；未知操作类型或未知状态成对丢弃并记录对应 loss，杜绝悬垂引用。
- 实现 Responses Apply Patch 原子项流式生命周期（N-AP-4），added 时暂存快照，done 时验证并回放单组 block start/stop，严禁虚假增量。
- 实现 Chat Completions 与 Anthropic Messages 面对 Apply Patch 的规范降级（N-AP-5），记录 `unsupported-semantic` loss 并正确降级 `stop_reason` 至 `end_turn`。
- 新增 58 条 Apply Patch 黄金向量，全仓库向量总数达到 263 条，覆盖 Go、TypeScript、Python、Rust、C++ 五门参考语言。

### Changed

- 版本号升级为 `v2.3.0`（次版本迭代），IR contract 维持 `0.2.0`（双向兼容读取 `0.1.0`）。
- Go、TypeScript、Python、Rust、C++ 五语言实现包版本统一升级为 `2.3.0`。

## [v2.2.0] - 2026-10-16

### Added

- Responses Custom Tools：独立 IR 调用、结果和文本 Delta；支持 text/Lark/regex format、custom tool_choice、call_id 关联及任意文本输入保真。
- 字符串与 text/image 内容列表结果保持区别；不能表达的文件等内容显式报告 loss；流式支持 delta/done、快照一致性校验及无 delta 回退。
- 新增 20 个共享向量，总数 205；目标 profile 暂不支持 custom 时显式降级，不将文本伪装成 function arguments。
- 计划在后续版本（如 v2.3.0）补齐 Chat Completions 与 Anthropic Messages 的 Custom Tools 支持。

### Changed

- 规范版本升级为 `2.2.0`，IR contract 保持 `0.2.0`（兼容读取 `0.1.0`）；遵循大的架构重构升级高位版本、同一框架下的补充扩展升级中间版本、BUG与小feature升级小版本的版本准则。
- Go、TypeScript、Rust、Python、C++ 协调准备版本为 `2.2.0`。

## [v2.1.2] - 2026-10-15

### Fixed

- 五种语言的 Responses 请求解码支持 `developer` 消息，包括字符串和文本 content parts；`instructions` 在前，`system`/`developer` 按共同输入顺序进入 IR system 区域，保持高于 user 的指令优先级。
- 现有 IR 无法区分 developer/system，每条 developer 消息显式记录 `input[i].role` 的 `degraded` loss；转换到 Chat Completions 或 Anthropic 时保留指令内容和该 loss。
- 仅含指令的 Responses 请求补充一条空 user 消息以满足 IR 约束，并记录额外的 `input` degradation，不再因缺少普通会话消息而拒绝转换。
- 新增 12 条共享 vectors，向量总数从 173 增至 185；IR schema 与 contract version 不变。

### Changed

- Go、TypeScript、Rust、Python、C++ 发行版本统一准备为 `2.1.2`；Spec 保持 `2.1.0`，IR contract 保持 `0.2.0`，Go module path 仍为 `github.com/elkpi/oxa/go/v2`。

## [v2.1.1] - 2026-10-14

### Fixed

- 五种语言对原始 provider JSON 的未知字段按属性存在记录 `unmapped-field`，包含嵌套属性、`null` 和 `store:false`；opaque payload 与整体 unsupported unit 不重复递归报损。
- Anthropic 请求的 `tool_use.input` 保留原始空白、键序、转义和数字拼写，避免 Go 大整数精度变化，以及 Rust/Python/C++ 的重新序列化。
- Python 按完整对象/数组路径定位 tool input，修复字段顺序变化时两个工具调用共享错误参数的问题。
- 共享套件增加到 173 vectors，并校正两条 cross vectors 的原始参数文本期望；IR contract 仍为 `0.2.0`，Spec 仍为 `2.1.0`。
- README 正确区分已发布的 v2.1.0 与未发布的 v2.1.1 源码。

### Added

- Go、TypeScript、Rust、Python 的 raw JSON request/response 入口和流事件入口；C++ 保留已有 raw nonstream overload，并新增 raw streaming overload。

## [v2.1.0] - 2026-09-27

### Added

- Spec 2.1.0 structured-output support across Go, TypeScript, Rust, Python, and C++.
  - Adds `Params.ResponseFormat` with `text`, `json_object`, and `json_schema` formats while retaining IR document `specVersion: "0.2.0"`.
  - Maps Chat Completions `response_format` and Responses `text.format` through IR without loss; Anthropic encoding records one `unmapped-field` loss without synthesizing tools.
  - Expands the shared golden suite from 154 to 163 vectors; all five language implementations pass the new cases.

## [v2.0.0] - 2026-09-26

### Added

- **Spec 2.0.0 Coordinated Milestone Release**: Reasoning Content and Usage Granularity across all five reference implementations (Go, TypeScript, Rust, Python, C++), verified against all 154 golden vectors.
  - IR contract version 0.2.0: first-class `ThinkingBlock`, `ThinkingDelta`, and `SignatureDelta` sealed variants. Dual-read compatibility accepting both `0.1.0` and `0.2.0`.
  - Request reasoning effort: closed enum `minimal`, `low`, `medium`, `high` mapped across all faces.
  - Granular usage: cache read/creation input tokens and token detail breakdowns (`input_tokens_details.cached_tokens`, `output_tokens_details.reasoning_tokens`), preserving absent vs. zero.
  - M9 streaming profile (N-S-11): streaming reasoning deltas, opaque provider signature deltas, and lifecycle closures across OpenAI Chat Completions, OpenAI Responses, and Anthropic Messages spokes.
  - Go (`github.com/elkpi/oxa/go/v2`): module path upgraded to `v2` with full semantic import versioning support.
  - TypeScript (`@elkpi/oxa`): package updated to 2.0.0 with typed root and subpath exports.
  - Rust (`elkpi-oxa`): workspace and 7 modular crates updated to 2.0.0.
  - Python (`elkpi-oxa`): package updated to 2.0.0.
  - C++ (`oxa`): CMake package updated to 2.0.0 with standard and `-fno-exceptions` support.

- Python (Wave 4): Spec 2.0 reasoning content and usage granularity support.
  - Implemented `ThinkingBlock`, `ThinkingDelta`, and `SignatureDelta` across all spokes and IR codec/checker.
  - Added request `reasoning_effort` mapping and dual-read support for IR specVersion `0.1.0` and `0.2.0`.
  - Added granular usage accounting (`cache_read_input_tokens`, `cache_creation_input_tokens`, `input_tokens_details`, `output_tokens_details`).
  - Implemented M9 streaming reasoning and signature lifecycle events across Chat Completions, Responses, and Anthropic Messages spokes.
  - Verified against all 154 golden vectors.

- C++ (Wave 5): Spec 2.0 reasoning content and usage granularity support under C++20 with `-fno-exceptions`.
  - Implemented `ThinkingBlock`, `ThinkingDelta`, and `SignatureDelta` across all spokes and IR codec/checker.
  - Added request `reasoning_effort` mapping, dual-read `specVersion` support, and granular usage details.
  - Implemented M9 streaming reasoning deltas and lifecycle closures across Chat Completions, Responses, and Anthropic Messages spokes.
  - Verified against all 154 golden vectors across standard and `-fno-exceptions` builds.

- Multi-language convergence: all five implementations (Go, TypeScript, Rust, Python, and C++) now validate the full 154 Spec 2.0 golden vector suite.

## [v1.0.1] - 2026-09-17

### Added

- Multi-language constant convergence: synchronized and type-safe IR and spoke protocol constants across Python (`oxa.ir.constants`), TypeScript (`@elkpi/oxa/ir`), C++ (`oxa::*`), Go (`ir.*`), and Rust (`oxa_ir::*`).
- Automated CI constant-drift verification (`scripts/check-constants.py`) ensuring 100% coverage of closed schema enums against `spec/schema/*.json`.
- TypeScript: ESM-only `@elkpi/oxa` package at version `1.0.1`, with typed root and focused subpath exports for the IR, JSON, SSE, stream adapters, and all three protocol faces. It has no runtime dependencies and supports Node.js 20+ and Web runtimes.
- TypeScript packaging gates: exact npm tarball-content validation plus a clean installed consumer that type-checks and imports every public ESM entry point.
- Rust: `elkpi-oxa` umbrella crate with `[lib] name = "oxa"` re-exporting all protocol faces and IR under `use oxa::...`.

### Changed

- Python: distribution package renamed to `elkpi-oxa` on PyPI (`pip install elkpi-oxa`); in-code imports remain `import oxa`.
- Downstream packaging: verified a clean consumer for the `@elkpi/oxa` npm tarball, and `elkpi-oxa` on both Python (wheel & sdist) and Rust.
- Release version 1.0.1 synchronized across Python, TypeScript, Rust, C++, and Go module tags.

## [v1.0.0] - 2026-09-04

### Added

- **oxa 1.0.0 Milestone Release**: At the original 2026-09-04 milestone, all four
  then-shipped reference implementations (Go, Rust, Python, C++)
  implement the complete pure in-process protocol-conversion specification across OpenAI Chat
  Completions, OpenAI Responses, and Anthropic Messages, verified against the identical 125 golden vectors.
  - Go, Python, and C++ have no third-party runtime dependencies; Rust production crates use `serde` and `serde_json`.
  - Hub-and-spoke intermediate representation (IR) with pure face ↔ IR converters.
  - Full non-streaming, streaming (M7 tool-argument aggregation), and cross-protocol conversion support.
  - Opaque tool input handling preserving byte-for-byte fidelity (INV-1).
  - Explicit loss tracking for unmapped fields and semantics (spec/02).
  - Multi-OS continuous integration across Linux (Ubuntu default and `-fno-exceptions`), macOS, and Windows.
  - Downstream packaging support: CMake `install()` and `find_package(oxa CONFIG REQUIRED)` exports for C++,
    workspace package versioning for Rust crates, and PEP 621 package metadata for Python.

## [v0.3.0] - 2026-09-04

### Added

- C++ implementation (`cpp/`): C++20 library (`oxa`) targeting the frozen spec
  baseline with zero third-party runtime dependencies and exception-free error handling.
  - `oxa::status`: Abseil-style `Status`, `StatusOr<T>`, and `Conversion<T>` types
    supporting `-fno-exceptions`.
  - `oxa::json`: lightweight self-contained JSON value type with source span
    tracking, byte-for-byte slice extraction (INV-1), float/int preservation (INV-7),
    and duplicate key rejection.
  - `oxa::ir`: neutral request, response, block, event, and loss types; document
    codec with `specVersion: "0.1.0"`; event-stream grammar (INV-5) and block
    indexing (INV-6) invariant validator.
  - `oxa::modelmap`: model renaming table with identity fallback (spec/03).
  - `oxa::openai::chatcompletions`: nonstream request/response converters, streaming
    `StreamDecoder` with tool call argument aggregation, and `StreamEncoder`.
  - `oxa::anthropic::messages`: nonstream request/response converters, streaming
    `StreamDecoder`, and `StreamEncoder`.
  - `oxa::openai::responses`: nonstream request/response converters, streaming
    `StreamDecoder` with function call argument aggregation, and `StreamEncoder`.
  - `oxa::sse`: standalone byte-level Server-Sent Events frame decoder and encoder
    (spec/20 §6).
  - `oxa::vectest`: test harness running all shared nonstream (105), cross-protocol
    (12), and stream (8) golden vectors against each C++ face with full INV-1
    lexical precision.
  - CI: CMake build and CTest execution on Ubuntu.

## [v0.2.0] - 2026-09-03

### Added

- Python implementation (`python/`): PEP 621 package (`oxa`) targeting the
  frozen spec baseline with zero runtime dependencies.
  - `oxa.ir`: neutral request, response, block, event, and loss types; document
    codec with `specVersion: "0.1.0"`; event-stream grammar (INV-5), block
    indexing (INV-6), and tool-argument concatenation (INV-1) invariant checker.
  - `oxa.modelmap`: model renaming table with identity fallback (spec/03).
  - `oxa.openai.chatcompletions`: nonstream request/response converters, streaming
    `StreamDecoder` with tool call argument aggregation, and `StreamEncoder`.
  - `oxa.anthropic.messages`: nonstream request/response converters, streaming
    `StreamDecoder`, and `StreamEncoder`.
  - `oxa.openai.responses`: nonstream request/response converters, streaming
    `StreamDecoder` with function call argument aggregation, and `StreamEncoder`.
  - `oxa.sse`: standalone byte-level Server-Sent Events frame decoder and encoder with zero
    external dependencies (spec/20 §6).
  - `oxa.vectest`: test harness running all shared nonstream, cross-protocol,
    and stream golden vectors against each Python face with full INV-1 lexical
    precision.
  - CI: matrix testing across Python 3.10, 3.11, 3.12, and 3.13.

## [v0.1.0] - 2026-09-03

### Added

- Rust implementation (`rust/`): Cargo workspace targeting the frozen spec
  baseline with zero cross-face dependencies.
  - `oxa-ir`: neutral request, response, block, event, and loss types;
    document codec with `specVersion: "0.1.0"`; event-stream grammar (INV-5)
    and block indexing (INV-6) invariant checker.
  - `oxa-modelmap`: model renaming table with identity fallback.
  - `oxa-chatcompletions`: nonstream request/response converters, streaming
    `StreamDecoder` with tool call argument aggregation, and `StreamEncoder`.
  - `oxa-anthropic`: nonstream request/response converters, streaming
    `StreamDecoder`, and `StreamEncoder`.
  - `oxa-responses`: nonstream request/response converters, streaming
    `StreamDecoder` with function call argument aggregation, and `StreamEncoder`.
  - `oxa-sse`: byte-level Server-Sent Events frame decoder and encoder with zero
    external dependencies (spec/20 §6).
  - `oxa-vectest`: test harness running all shared nonstream, cross-protocol,
    and stream golden vectors against each Rust face with full INV-1 lexical
    precision.

## [v0.0.1] - 2026-09-02

### Added

- Written protocol-conversion specification (`spec/`): hub-and-spoke IR,
  loss policy, model handling, per-face mappings for Chat Completions,
  Responses, and Anthropic Messages, and streaming semantics.
- Golden vector set (`vectors/`): per-face nonstream and stream vectors,
  cross-protocol (`protocol-to-protocol`) nonstream vectors, validated by
  `cmd/veccheck` and pinned by `manifest.json`.
- Go reference implementation (`go/`): face-neutral `ir` package; three
  protocol faces (`openai/chatcompletions`, `openai/responses`,
  `anthropic/messages`) with nonstream request/response conversion and
  incremental stream decoders/encoders; opaque SSE byte framing (`sse`);
  optional model-name mapping (`modelmap`).
- Streaming tool-argument aggregation: Chat Completions `tool_calls`
  index aggregation, Responses function-call argument deltas, and
  Anthropic `input_json_delta`, preserving tool inputs as opaque raw JSON.
- Public documentation: project README with support matrix and quick
  start, a compile-verified cross-face godoc example, and a release
  checklist.
