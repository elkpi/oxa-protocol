# Spec changelog

Version history of the oxa specification itself, independent of the
implementations. The spec follows [Semantic Versioning](https://semver.org/);
precedence between spec, vectors, and schemas is defined in
[README.md](README.md#source-of-truth-precedence).

## 4.6.0 - 2027-01-01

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

- Interactions `system_input` steps (spec/22 N-IX-23): a request
  `system_input` step maps to one `Request.ToolChangeGroups` entry
  (`message_index` at the step boundary, `content_index: -1`) with text
  parts from `content[]`, removals from `removed_tools[]` (before additions),
  and additions from `added_tools[]`; only function tools are mapped, a
  leading `system_input` is a structural error, and an empty `system_input`
  produces an empty group. A `content` audio item always reports the N-IX-4
  drop detail regardless of the input-audio option, and a dropped
  non-function `added_tools` entry is one unsupported unit that does not
  report its own members (N-IX-8). The request encoder rejects structurally
  invalid group positions with a structural error, and writes a valid group
  back as a `system_input` step before the user message at its position —
  or after the last step when `message_index` equals the message count —
  including group `id` and `extra` at the step top level. A representable
  part reports its native annotations and non-empty change extensions with
  `unmapped-field` losses; unrepresentable parts cover their own members.
  Invalid positions and unrepresentable parts report the N-CC-17 part-level
  losses. The Gemini
  and Jev encoders now report their positional tool-change losses instead
  of silently dropping `Request.ToolChangeGroups`; the Gemini encoder
  reports the Anthropic `resumption` native omission at
  `native[i]`/`resumption`. The IR contract stays `0.3.0`.

- Compaction and tool-native omission coverage (spec/18 N-GM-38, spec/22
  N-IX-24, spec/17 §8, spec/11 N-R-22): the Gemini, Interactions, and Jev
  encoders report each `Request.CompactionItems` entry at `compaction_items[i]`
  instead of silently dropping it; the Gemini and Interactions encoders name an
  Anthropic `CompactionBlock` with the N-CC-17 detail while the remaining
  blocks still encode; and function tools report their foreign native
  annotations instead of dropping them (Gemini at `tools[i].native.<kind>` for
  every implementation, Interactions at `tools[i].native[k]` in all
  languages). The IR contract stays `0.3.0`; the shared suite is 1207 vectors.

- Review corrections: positional-tool annotations include Google annotations
  on retained Interactions groups; request metadata and annotations on retained
  Interactions, Gemini and Jev hosts are reported when omitted. Invalid tool
  change shapes and positions are rejected by request encoders. Other faces
  use the N-R-22 compaction-item loss for responses and streams. Interactions
  retains its documented user-boundary placement rule for `system_input`.

## 4.5.0 - 2027-01-01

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

## 4.4.1 - 2026-12-26

- Cross-language performance optimizations only. No normative protocol rule,
  IR shape (`0.3.0`), wire format, loss behavior, or shared golden vector
  changes; the suite remains 1132 vectors.

## 4.4.0 - 2026-12-25

- Chat Completions gains an explicit response encode entry consuming the
  non-document `WebCitation` companion (spec/01 §4.3, spec/10 N-CC-19). It
  renders `choices[0].message.annotations[]` with outer `type: "url_citation"`
  and a nested `url_citation` object (`start_index`, `end_index`, `title`,
  `url`). Companion Unicode scalar offsets are shifted into the concatenated
  assistant `message.content` and written as UTF-16 code-unit offsets. Default
  response encode is unchanged, writes no `annotations`, and keeps the existing
  `TextBlock.Citations` losses. Official Chat Completions streaming carries no
  `annotations` delta field, so no streaming explicit entry is defined. The
  shared suite is 1132 vectors.

- N-AN-15 recognizes an assistant turn that ends in a server tool result as a
  valid predecessor of a text-only mid-conversation system run. The discriminator
  is a final block type with suffix `_tool_result` other than client `tool_result`.
  A run that contains `tool_addition`, `tool_removal`, or any other non-text block
  stays a structural error and is not a tool-change group. Folded text still
  records the existing `degraded` loss. No IR change.

- Anthropic document sources `text` and `content` (spec/01 `DocumentBlock`, spec/12 N-AN-16, spec/10 N-CC-14, spec/11 N-R-19). Plain text maps to `Text` with `media_type` `text/plain` and is not stored as base64 `data`. A content source keeps its wire shape: a JSON string is `ContentText`, and an array of text and image blocks is `Content`. Same-face encode restores that shape. Chat Completions and Responses still drop these forms as one whole-block `unsupported-semantic` loss (`IR DocumentBlock carries no supported file source`) and do not render `file` or `input_file`. The IR contract stays `0.3.0`; this adds source forms, not a block variant. The shared suite is 1132 vectors.

## 4.3.0 - 2026-12-24

- Gemini grounding web citations (spec/01 §4.3, spec/18 N-GM-63–66, spec/11 N-R-25, spec/20 N-S-13): explicit Gemini response decode entries return a non-document `WebCitation` companion extracted from `groundingMetadata` and `citationMetadata`, with UTF-8 byte ranges verified and normalized to Unicode scalar-value offsets bound to retained `TextBlock`s; explicit Responses response encode entries render verified web citations as `url_citation` annotations with UTF-16 code-unit offsets; explicit streaming Gemini decode returns late metadata as the non-document `MessageDelta` companion and explicit Responses streaming encode reports the N-R-25 encoding-gap loss per citation. Default entries, `TextBlock.Citations`, `CitationDelta`, and IR JSON documents are unchanged.
- Gemini N-GM-17 clarification: the default response decode audits all additional candidate fields with one `unmapped-field` loss each; `candidates[0].index` is structural position and reports no loss. For the retained candidate, `candidates[0].index`, when present and non-null, must be a signed 64-bit integer; its value is ignored. `finishMessage`/`continuationToken` count as present only when non-empty, `avgLogprobs`/`tokenCount` only when non-null, and raw JSON fields whenever present. Citation mapped integers are signed 64-bit; values outside that range are structural errors (spec/18 N-GM-63). Non-null `finishMessage`/`continuationToken` must be strings, `avgLogprobs` a finite binary64 number, and `tokenCount` a signed 64-bit integer.
- Schema dialect compatibility (spec/24 §5a, N-SC-18–N-SC-22): the strict-schema encoders gain an optional host check that verifies a site against the keyword subset its target host publishes. The caller enables the check with one option and the face fixes the profile — `openai-strict` on the Chat Completions and Responses faces, `anthropic` on Anthropic Messages — and the check applies per site only where the providers scope their restrictions: an OpenAI site only when its `strict` flag is `true`, the Anthropic response-format site always (structured outputs has no non-strict form), and an Anthropic tool only under `strict: true`. Table O (OpenAI strict mode) and Table A (Anthropic structured outputs and strict tool use) list the accepted keywords and value domains. Gemini's Table GJ gains a fourth rule refusing a `$ref` cycle that survives after dropping property edges into non-required properties.
- Schema dialect compatibility follow-up (spec/24 §5a, N-SC-18–N-SC-22): host validation runs only after §7 planning found no violation for that site and observes the schema after the equivalence rewrites; a site's planning failure suppresses its host losses while other sites are planned and checked independently; the host walk also checks subschemas under keywords the host table rejects. Both host tables limit `enum` elements and `const` values to scalars; Table A `minItems` is judged by numeric value (so `0.0`/`1.0`/`-0` are accepted); Table A rule 3 also treats `$ref` as a constraint sibling and `definitions` as an allowed annotation; losses follow the pinned member/structural/cycle order and Table A rule 5 uses document order; N-SC-14/§13 wording is clarified.
- Vector format: a vector may declare `expected_omitted: true` for a conversion that must return losses and no output document; the tag `strict-schema` routes a request through the target's strict-schema encoder; stream `to-ir` vectors tagged `grounding-citations` declare `expected_citations` for the non-document streaming `WebCitation` companion (spec/18 N-GM-66). The shared suite is 1119 vectors.

## 4.2.0 - 2026-12-21


- Responses response/request decoding and encoding now model standard OpenAI Responses members that were previously unknown or dropped: `ReasoningItem.content[]` (`reasoning_text`), `Message.phase` (`commentary` / `final_answer`, nullable), and `input_tokens_details.cache_write_tokens` with `cache_write_tokens_details` (`ttl_30m_tokens` / `ttl_12h_tokens`) (spec/01, spec/11 N-R-13 / N-R-13a / N-R-13b).
- IR adds optional `ThinkingBlock.Kind`, `TextBlock.Phase` / `RefusalBlock.Phase`, and `InputTokensDetails.CacheWriteTokens` / `CacheWriteTokensDetails`; the IR contract stays `0.3.0`. Responses round-trips all of them loss-free; Chat Completions maps `cache_write_tokens` and omits `cache_write_tokens_details`, while other faces report explicit `unmapped-field` omissions for fields they cannot represent. All face encoders reject invalid non-empty IR phases and unknown thinking kinds as structural errors (spec/01, spec/11 N-R-13/13a/13b, spec/21 §5).
- Responses streaming handles `response.reasoning_text.delta/done`, reasoning `content_part.added/done`, independent summary/content content indexes, initial `part.Text` on both summary and reasoning content part starts, message phase on output-item lifecycle and terminal snapshots (with one loss per unknown/late phase and strict snapshot agreement once a phase is established), and cache-write usage on terminal events, without duplicating text at snapshot absorption. Reasoning text.done, part.done, and snapshot text/type mismatches are structural errors; a reasoning part present only in `output_item.done` or a matched terminal snapshot records one snapshot-only `unsupported-semantic` loss and is not repeated at the terminal event. Every encoder preserves non-empty initial block text (`N-S-11.1a`), the Anthropic decoder preserves a non-empty native start thinking value on `ThinkingBlock`, and an initial snapshot text is never treated as a replacement for later deltas. Empty user messages carry a recognized phase on their synthesized empty text block; a phase with no text/refusal carrier records an `unmapped-field` loss (spec/20 §4, §11.1).
- Unknown reasoning content part types remain `unsupported-semantic`; an absent reasoning content part type is treated as unknown rather than a structural error; unknown members inside recognized reasoning parts, message phases, or cache-write detail objects remain `unmapped-field`; unknown usage extensions remain `unmapped-field`. A single user message with a phased text block renders as an item array rather than the input string shorthand (`N-R-2`). The Gemini stream decoder guarantees state atomicity for the first chunk and for a rejected terminal or refusal chunk; after a rejected non-terminal chunk the caller discards the stream (spec/18 N-GM-59, spec/20 §5a). A Gemini part with no content member recognized by the profile is a structural error rather than a loss, while unsupported media and server-tool history remain whole-part losses (spec/18 N-GM-18). The shared suite carries 1022 vectors. Go reference implementation first; other languages follow in staged waves.

- TypeScript's default Gemini request encoder now applies the N-GM-26 sole-block rule to the merged message group (an empty unsigned text block that was the sole block of its original message is omitted once that message merges with another block) and rejects duplicate synthesized function-call ids across turns as a structural error (spec/18 N-GM-8, N-GM-20, N-GM-26), matching the other implementations.
- Explicit signature bindings (spec/01 §3.10, Go reference; TypeScript, Rust, Python, and C++ delivered) track the credential protocol through a signed GenerateContent tool turn over Chat compatibility streaming. Checked request encoders omit unverified, foreign or changed signatures and report per-block losses; they compose with the strict-schema encoders and preserve response-format schema source bytes. Streaming decoders are transactional per chunk: a failed chunk commits nothing, so a signature recorded inside it neither enters IR events nor publishes a binding. Decode treats a JSON `null` in a signature host field as absent, as in the Go reference, while other non-string values stay structural errors. The default entries and IR JSON stay unchanged.

- Response terminal states (spec/01, 02, 11, 20, 21, 22): explicit entries carry a non-document `Terminal` companion for the native states `completed`, `requires_action`, `incomplete`, `failed`, `cancelled`, `budget_exceeded`, and `refusal`. Responses and Interactions map the categories their native statuses can represent; a target without a confirmed equivalent refuses with one `response.status` loss instead of writing a success terminal. A `requires_action` companion requires a retained tool call on every target, and a permanently refused streaming terminal consumes the final delta while `MessageDone` closes without a native terminal. IR JSON and all default entries are unchanged. The Interactions streaming carriers for `failed`, `cancelled`, `budget_exceeded`, and `incomplete` remain unverified and are marked for re-checking before another language ports them.
- Schema dialect compatibility (spec/24): every request-encoding face except Jev gains a strict-schema encoder next to its default encoder. A schema is carried verbatim, rewritten only by a documented equivalence between the Gemini OpenAPI-subset `Schema` dialect and JSON Schema (type case, `nullable`, the `format: "enum"` marker, integer text), or refused with one `unsupported-semantic` loss per violation, named by schema pointer and keyword. The Gemini face chooses between its OpenAPI host and its JSON Schema host per schema. An anonymous response format can be written under a caller-supplied fallback name. The strict entries change no default serialization; IR documents and existing loss anchors are unchanged.
- Responses tool-container encoding (spec/11 N-R-15): every ordinary or custom tool renders exactly once. Grouping compares whole container path entries, grouped children render in encounter order, two containers that share a name but differ in `type` or `description` stay distinct, and a child name keeps the segment the container chain removes (falling back to its last dotted segment).
- Vector format: a vector may declare `expected_omitted: true` for a conversion that must return losses and no output document; the tag `strict-schema` routes a request through the target's strict-schema encoder. The shared suite is 1034 vectors.
- Interactions request input audio (spec/19 N-AUD-5, spec/22 N-IX-4/15): an explicit opt-in option (Go `WithInputAudio`, TypeScript `inputAudio`, Rust `Config::input_audio`, Python `input_audio`, C++ `Options::input_audio`; vector tag `input-audio`) maps user-content inline `audio` items to `AudioBlock` across Interactions, Gemini, Chat Completions, and Responses, preserving MIME, opaque base64, and order. URIs, references, assistant audio, and default conversion keep their existing losses; tool-result audio becomes an omission loss only under the option — without it, encoding tool-result audio remains the pre-audio structural error. Malformed audio shapes are structural errors, and a JSON-`null` `data`, `uri`, or `mime_type` member is a structural error as an invalid value.
- Interactions media decoding (spec/22 N-IX-4): a `uri` member counts as present including an explicit `null` (the same rule as `annotations`), so a present `uri` drops the item with one `unsupported-semantic` loss. An `image` requires non-empty base64 `data` and non-empty `mime_type`, otherwise a structural error; a `document` with any other form — including an empty or non-string `data` or `mime_type` — is dropped with its loss. Go and Python now drop items with a present `uri` instead of keeping them (and Go reports a non-string `uri` as the same loss rather than a structural error); TypeScript, Rust, and C++ reject empty image fields and drop documents with empty `data`. An `image` `uri` is checked before its payload, so a present `uri` yields the URI loss even when `data` or `mime_type` is malformed. The N-IX-4 presence rule is locked by the shared suite.


## 4.1.1 - 2026-12-19

- Spec/23 publishes a read-only Codex field catalog in all five implementations: the carrier key, declared flat and turn keys with declared kinds, and observed turn keys, plus payload-free key classifiers. Collections are sorted, value/read-only, match the inspector's classification, and membership/classification/kind changes are release-visible. Inspection reports, Responses conversion, IR, and loss behavior are unchanged.

## 4.1.0 - 2026-12-17

- New optional, conversion-independent Codex client-metadata inspector (spec/23, profile 1): `inspect_request` / `inspect_turn` in all five implementations, a machine-readable field catalog (`docs/codex-metadata-fields.json`), and generated per-language field tables. Reports follow `spec/schema/codex-report.schema.json`; behavior is pinned by `testdata/codex-metadata.json`. Responses conversion, IR, and loss behavior are unchanged: `client_metadata` remains a single `unmapped-field` loss (spec/11 §3).
- Error priority is pinned: byte-size budget, source encoding validity, depth, and key budgets run before syntax, escape, and duplicate-key checks; a cross-layer `max_fields` budget (default 1,024, adjustable up to the hard cap 1,048,576) reports `field_limit`. A lone surrogate in a string input counts as 3 bytes for the byte budget. The nested turn byte budget is decided on the decoded carrier size before the carrier is decoded. Report strings never share storage with the input, and a request report with nested fields must contain the outer carrier field (schema-enforced); outer members are never `observed`.

## 4.0.0 - 2026-12-12

- Responses audio input now decodes the nested `{"type":"input_audio","input_audio":{"data","format":"wav"|"mp3"}}` content part alongside the Codex-compatible `audio_url` data URL and `file_id` forms (spec/19 N-AUD-2). The three sources are mutually exclusive; zero or multiple is a structural error, a non-object nested value is a structural error, and an unsupported `format` is a whole-block `unsupported-semantic` loss. Encoding is unchanged by default: inline audio still renders as a data URL. The opt-in `official_audio_output` option renders plain `wav`/`mp3` as the nested object in every audio position. Audio at a position that is not a request audio input is dropped with its loss without validating the payload. IR contract remains 0.3.0.
- A JSON `null` `encrypted_content` on a Responses reasoning item is absent, on a request, a response, and a streaming output-item snapshot; any other non-string on a reasoning item is a structural error, and a non-string on a non-reasoning item is that item's `unmapped-field` loss (spec/11 N-R-13). An `id` or `status` on a `message`, `function_call`, `function_call_output`, `reasoning`, `custom_tool_call`, or `custom_tool_call_output` item — in a request, a response, or a streamed output-item event — is recognized protocol identity and is dropped with no loss. A response `custom_tool_call_output` decodes to a `custom_tool_result` block (spec/13 N-C-3), and a response whose only recognized item is such a result keeps `end_turn`: a result is not a tool call. A non-object element in a custom or function tool output content list is a structural error; only an object element that cannot be expressed records a per-item `unsupported-semantic` loss (spec/13 N-C-2, spec/11 N-R-6). A streaming terminal snapshot may repeat only some streamed `custom_tool_call` items, in any order.
- Streaming absorption matches a terminal snapshot entry to its streamed item by the pair of a non-empty native id and type, unique on both the stream and the snapshot, and covers only that unit's own payload; a missing, empty, or duplicated identity is audited normally. A snapshot part matches by the recorded content index and native type. Reasoning summary parts of type `summary_text` or `output_text` decode as thinking text. A skipped reasoning summary part keeps the `output[i].summary[j]` loss path, is ordered through the event's `part` member, and closes only on `reasoning_summary_part.done`. A reasoning item that closes with no summary part and no `encrypted_content` records the same `unsupported-semantic` loss as the non-streaming response. The shared suite carries 970 vectors.
- New loss reason `unmapped-standard-field` (spec/02 §4.1) for a response member that the face's own protocol declares and the IR does not model. Chat reports `service_tier`, `system_fingerprint`, `choices[].logprobs` and the unmapped usage detail counts with it; Responses reports `service_tier` and the unmapped input-token cache-write counts. The member is still dropped; a member no protocol schema declares stays `unmapped-field`.
- Responses usage detail members are corrected to the protocol's spelling `input_tokens_details` and `output_tokens_details` (spec/11 §4). Decoding the protocol's spelling previously dropped `cached_tokens` and `reasoning_tokens` and reported the whole object as unknown. Both spellings decode to the same IR fields without a loss, and encoders emit the protocol's spelling.

- Standard unmapped response members are classified by their actual JSON position, not a path string (spec/02 §4.1 rules 6–7). Responses usage detail members define one null/conflict/type rule across spellings (spec/11 §4).
- A terminal stream event that fails validation does not commit terminal state or losses, so it can be retried (spec/20 §2.2 N-S-1).
- Responses usage details require a non-negative integer count under either spelling, an explicit zero is preserved, a missing count is a structural error, and a null usage object is absent (spec/11 §4).
- Streaming terminal status losses are rooted at the event's `response` member (`response.error`, `response.incomplete_details.reason`), matching other nested response members (spec/11 §4, spec/20 §4). A derived `usage.total_tokens` outside the signed 64-bit range is a structural error on both encoding entrypoints (spec/11 §5). An encoder validates a terminal `MessageDelta` before emitting or committing any event derived from it, so a rejected terminal event leaves no partial output (spec/20 §2.2). A `null` `error` member is absent (spec/11 §4).

## 3.7.0 - 2026-12-07

- Chat Completions maps Gemini's OpenAI-compatibility `extra_content.google.thought_signature` to IR tool signatures (spec/10 N-CC-18), with opt-in Gemini-compatible encoding.
- Streaming semantics cover tool-call variant binding, descendant absorption, deferred signature losses, first-choice-only typed decoding, exact-name envelope members, duplicate-key rejection, and incremental loss accessors (spec/20).
- The shared suite carries 927 vectors; the IR contract remains 0.3.0.

## 3.6.0 - 2026-12-05

- Interactions message-boundary and fidelity pass (spec/22): `user_input` joins the open user message only inside a tool turn (previous step would be a `function_result`), so two plain user messages, and two adjacent assistant messages, keep their wire form; the boundary that the wire cannot encode is documented as not lossless (§7). Dropped unknown/server steps are now transparent to the same-side joining history (N-IX-3). The projection must be non-empty and start with a user message, else it is a structural error (INV-2). `ResponseFormat.name` and `.description` report one `unmapped-field` loss each on encode (N-IX-15). Rust and C++ now preserve the `response_format.schema` source text across the JSON-text encode, and Python rejects a mutated schema whose source sidecar no longer matches by value (spec/01 §3.7.1).

- Interactions run-merging projection (spec/22 N-IX-3): consecutive same-side steps merge into one IR message — a `model_output` step joins an open assistant message, a `user_input` step joins an open user message — so a tool call followed by text, or text interleaved between tool results, survives decode/encode round-trips. Response-side media (`image`/`document`/`audio`/`video` in a response `model_output`) reports one `unsupported-semantic` loss instead of entering the IR (N-IX-12). Stream completion identity rejects an explicit empty `id`/`model` while absent or `null` stays accepted (N-IX-21).

- Interactions fidelity pass (spec/22): `input` step arrays now join a `model_output` step onto a preceding `function_call` message and a `user_input` step onto a preceding `function_result` message, and recognize a step array by a non-content string `type` at its head so an unknown first step is dropped without discarding later steps (N-IX-3). A `tool_choice` object is accepted only when it carries `allowed_tools`; other objects are structural errors (N-IX-9). Encoders report `unmapped-field` losses for a tool `strict` and `params.response_format.strict` (N-IX-15). Stream event `event_type` must be non-empty when the key is present and falls back to `type` only when the key is absent (N-IX-18). A `signature` member must be non-empty while empty `text` and `arguments` are preserved (N-IX-20). Stream decoders reject a completion whose `interaction.id`/`model` disagrees with the stream identity, and encoders reject an empty `signature` delta (N-IX-21).

- Interactions stream decoders audit unknown members on recognized events and payloads, reject null step indexes, and commit completion losses only after status and usage validate. Tool result IDs are compared individually in call order, and raw-input losses follow JSON encounter order.

- Gemini Interactions non-streaming face (spec/22 §1–§5, N-IX-1 through N-IX-17): an independent face maps the Interactions `steps` schema to IR and back. Text, request-side images and PDFs, function tools and results, thought summaries and signatures, usage, generation settings, structured output, and explicit losses for excluded constructs are covered by golden vectors in all five implementations.
- Interactions conversion also reports losses for media references it cannot carry (URL images, URL or file_id documents) and for text/function-call block signatures, rejects completion/encode statuses that disagree with the retained function calls, and rejects stream deltas that follow or repeat a signature on one block.
- Interactions conversion enforces unique function-call ids per turn and requires each tool result to immediately follow the assistant call it answers. Empty requests and non-function tool declarations on encode are structural errors and losses respectively. Stream decoding rejects an empty signature and, after a failed completion status, leaves the open step unclosed without recording usage losses so a retry reports them once. Unknown members are audited across content items, steps, thought summaries, function calls/results, tool declarations, generation_config, response_format, and usage, including an explicit `annotations: null`.
- Interactions type strictness: a present field of the wrong JSON type is a structural error, not a coerced default. This covers `system_instruction`, `input`, `tools`, `generation_config` members, `tool_choice`, `response_format` and its `schema`, `is_error`, thought `signature`, and usage totals. A non-object `tools` entry is a structural error while an object whose `type` is missing or not `"function"` reports a loss; a present `usage` that is not an object, including `null`, is a structural error. Stream decoding requires string `text`/`arguments`/`signature` members and a `content.text` string for `thought_summary`, and a completion status that disagrees with the retained function calls is a structural error. Encoders validate tool ids, names, and object schemas, require a non-empty `message_start` identity, and report `unmapped-field` losses for `Verbosity`, `Logprobs`, `TopLogprobs`, and the granular usage fields the Interactions envelope cannot carry. Numeric parameter bounds are not validated.
- Gemini Interactions streaming (spec/22 §6, N-IX-18 through N-IX-21): parsed SSE events map through `interaction.created`, step start/delta/stop, and `interaction.completed`. Stream encoders validate INV-5/INV-6 themselves, as spec/20 §2.1 and §2.3 require. Function-call argument fragments stay opaque. Server-tool steps, unknown steps, and unknown deltas record `unsupported-semantic` and produce no block. `requires_action` is `tool_use`; any other non-completed status is `other` plus `unmapped-value`. Completed-event usage follows N-IX-14.
- Interactions cross-face vectors lock text, function-tool, and thinking conversions with Chat Completions, Anthropic Messages, Responses, and Gemini in both directions. Composition stays face to IR to face. Unrepresentable blocks still report one loss.

## 3.5.1 - 2026-12-02

- Chat Completions streaming `delta.role` (N-S-5): the opening chunk establishes the stream role; a later identical `delta.role` is tolerated without a loss, while any other non-empty `delta.role` after stream start — including a first role seen when the opening chunk omitted `role` — remains a structural error. The IR contract stays `0.3.0`.

## 3.5.0 - 2026-12-02

- Request-side audio input: `AudioBlock` carries inline audio or an OpenAI `file_id` / Gemini `file_uri` reference (spec/01 §3.4, spec/19). It is permitted in user messages and in ordinary/custom request tool results; response and event blocks reject it. Chat Completions maps WAV/MP3 `input_audio`; the Codex-compatible Responses shapes map `audio_url` data URLs and `file_id`; Gemini maps audio `inlineData`/`fileData` and `functionResponse.parts`. Anthropic Messages and Jev record explicit losses for unrepresentable audio. References are never fetched, rewritten across providers, or converted to inline bytes.
- The IR contract stays `0.3.0`; the block union gains a variant, so exhaustive-match consumers must extend their matches (spec/README versioning policy).

## 3.4.0 - 2026-11-30

- Part-level signature (Gemini face preparation): `TextBlock` and `ToolUseBlock` gain an optional opaque `signature` and accept one trailing `signature_delta` in event streams (spec/01 §3.4, §5.2). Faces without a host field — Chat Completions, Responses, Anthropic Messages, and Jev text — omit it with one `unmapped-field` loss per block, field `signature`. The IR contract stays `0.3.0`; exhaustive-match consumers need no new variant. Gemini produces the field when its wire parts carry a signature.
- Google native tool identity: a `source: "google"` definition is a one-member JSON object whose key is the tool name (spec/16 N-NT-1). It is not recoverable by the current faces.
- Google Gemini face (spec/18): native `generateContent` joins the conversational faces in all five implementations with request, response, and streaming profiles; part signatures, function-call history, native Google tool declarations, and `N-GM-*` loss rules are defined here. Gemini native kinds join spec/15, the streaming profile is N-S-12, and spec/21 becomes a 4×4 matrix.
- Thinking-block signatures follow the part-level loss rule (spec/20 §9, §11.1): a signature on `content_block_start` records one `unmapped-field` loss at `events[e].block`, otherwise the first `signature_delta` records one at `events[e].delta`, with `e` the 0-based event ordinal; a block reports at most once. Anthropic keeps both carriers natively.
- Gemini `functionResponse.parts[]` carries multi-block and media tool results (spec/18 N-GM-9): text, `inlineData`, and `fileData` parts map to additional `ToolResultBlock` content; the encoder writes multiple or non-text blocks to `parts[]` with an empty `response` projection.

## 3.3.0 - 2026-11-12

- Log-probability sampling is preserved on the OpenAI family: Chat Completions request `logprobs`/`top_logprobs` map to `Params`, Responses request `top_logprobs` maps 1:1 with the documented boolean-loss rule (N-R-24), and Responses output_text `logprobs` payloads travel as canonical opaque JSON text on text blocks. Anthropic omits them with one `unmapped-field` loss each.
- Cache breakpoints are explicit cross-face markers on every host that can carry them (system blocks and non-tool_result user content). Hosts that cannot carry one (assistant text, tool_result children, tool declarations, top-level request) report the whole-annotation capability-gap loss instead of a `type`/`ttl` spelling loss.

- Same-face Anthropic web_search history (N-AN-23): `server_tool_use` (`name: "web_search"`) and `web_search_tool_result` map to `ServerToolUseBlock` and `WebSearchToolResultBlock` with canonical JSON text for `input`, `content`, and `caller`. They are never rewritten as Responses `web_search_call` or function calls, and the result ciphertext stays out of loss details. Chat Completions and Responses omit each block with one `unsupported-semantic` loss, including on streams, where the block is skipped with the same loss and Anthropic wire indexes stay contiguous.

- Same-face compaction triggers: Anthropic `context_management.edits[].type = "compact_20260112"` (with `trigger` and `pause_after_compaction`) joins the recognized edit whitelist, and Responses `context_management[]` (`type: "compaction"`, optional `compact_threshold` ≥ 1000) is preserved as an OpenAI native annotation (N-R-23). Both shapes are source-tagged and never cross-mapped. Chat Completions and Anthropic omit the Responses annotation with one `unmapped-field` loss.

- Responses compaction checkpoints (N-R-22): same-face `type: "compaction"` items round-trip as `Request.CompactionItems` on input and as `CompactionItemBlock` on output, including the atomic streaming item. The ciphertext stays opaque. Anthropic `CompactionBlock` placement rules do not apply. Other faces omit the checkpoint and record one `unsupported-semantic` loss whose detail does not contain the ciphertext.

## 3.2.0 - 2026-11-08

- Add the control-plane fidelity matrix ([21](21-capability-matrix.md)): a
  vendor-neutral inventory of ten control-plane semantics graded across the
  3×3 request and response directions (preserved / degraded / unsupported /
  envelope-regenerated), a streaming lifecycle contract summary, the
  `stream` request-flag transport declaration, and an upgraded loss
  stability commitment (closed reason set, root-relative deterministic
  paths, stable field names; new reasons are minor, meaning changes are
  major with a migration note). No new IR structure, loss reason, or
  conversion behavior: every grade anchors to existing rules in spec/02,
  10, 11, 12, 15, and 20. Grading evidence from v3.1.0 probes lives in
  `docs/research/capability-matrix.md`.
- The matrix requires vector locking for every degraded/unsupported cell
  and introduces `cross/stream` vectors (source native events → IR →
  target native events). All five implementations execute them through
  equivalent vectest cross-stream composition runners.

## 3.1.0 - 2026-11-07

- Add the SystemOne Jev face ([17](17-systemone-jev.md)): the TypeSafe AI
  `POST /v1/systemone` structured decision protocol (`state + questions →
  typed answers`) projected onto the IR conversation model. Nonstream only;
  no streaming converters, and spec/20 does not apply to this face.
- Request projection: `state` renders into the system text (object/array
  state serializes to canonical compact JSON with one `degraded` loss);
  `instructions`/`criteria` render into the user text in ascending
  lexicographic ID order; the supported question types synthesize one
  `Params.ResponseFormat` `json_schema` (name `jev_answers`) per spec/17
  §7.3. `assets` and `box` questions are experimental and record
  `unsupported-semantic` losses.
- Response projection: `answers` carry verbatim into one canonical text
  block (probabilities, confidence, and legend survive as data); encode
  parses the aggregated text back into typed answers, recovering types from
  `WithQuestions` context or inferring them from the carried value shape
  (a bare number infers `score` with one `degraded` ambiguity loss, and
  out-of-range values carry with one `degraded` loss each).
- `EncodeRequest` is the one authorized read-only consumer of
  `Params.ResponseFormat.Schema` (INV-1 still forbids mutation and
  re-ordering): questions reconstruct from the synthesized schema shapes,
  and choice/score criteria descriptions degrade to name-only or empty
  descriptions (N-JEV-9). The user-message text of a decoded request is
  derived data and is not re-carried into `state`.
- Decoded responses synthesize the envelope `id` `"jev"` because the IR
  document schema requires a non-empty id.
- All losses use the `N-JEV-*` catalog in spec/17 §8. The IR contract
  stays at `0.3.0` (`endpoint.protocol` gains `jev` in
  `spec/schema/vector.schema.json` only).

## 3.0.1 - 2026-11-07

- Clarify recursive unknown-field auditing for Responses `additional_tools` declarations while preserving item-level extensions.
- Require validation of native annotations on positional tool changes and compaction, including mutual exclusions and value-free indexed error paths.
- Require explicit losses for unknown native annotations on Anthropic tool changes, including compaction.
- Keep the IR contract at `0.3.0`.

## 3.0.0 - 2026-11-06

- IR contract bumped to `0.3.0`.
- Positional tool availability across Anthropic Messages, OpenAI Responses, and OpenAI Chat Completions:
  - Add `tool_change_groups` on `Request` to represent mid-conversation tool availability changes and system content associated with message/content boundaries (spec/01 §3.9).
  - Add `CompactionBlock` (`compaction`) to request content blocks at `messages[0].content[0]`, carrying `content`, `encrypted_content`, `signature`, and `tool_changes` (spec/01 §3.4, spec/12 N-AN-22).
  - Add `ToolChangeGroup`, `ToolChangePart`, `ToolChange`, `ToolChangeRef` types.
  - Responses `additional_tools` is no longer hoisted to `Request.Tools`; it is decoded into `tool_change_groups` at its exact position in the conversation. Empty `tools: []` is preserved as an empty group without losses and does not split runs (spec/11 N-R-15).
  - Anthropic mid-conversation system messages containing `tool_addition` or `tool_removal` are decoded into `tool_change_groups` with parts in original order; text is not folded into `Request.System` (spec/12 N-AN-15, N-AN-22).
  - Chat Completions records bounded `unsupported-semantic` losses per change/part and does not mutate request `tools` (spec/10 N-CC-17).
  - Cross-face encoding to Anthropic records `unsupported-semantic` losses for groups placed on invalid boundaries without shifting positions.

## 2.5.3 - 2026-11-05

- Add `ToolReferenceBlock` (`tool_reference`) for Anthropic Messages tool search (N-AN-21). Represents a reference to a declared tool inside `tool_result.content` (and request history). Round-trips 1:1 on Anthropic with native `cache_control` preservation. Omitted on Chat Completions and Responses with one `unsupported-semantic` loss; annotations attached to the dropped block are part of the whole-block loss and are not reported a second time. Exhaustive block matches must handle the new variant. IR contract remains `0.2.0`.
- Pin the `tool_reference` name-resolution and audit rules (N-AN-21): a present `tool_name` key must carry a non-empty string (empty or null is a structural error even when `name` is present); `name` is tolerated as an alias only when `tool_name` is absent; unrecognized properties produce one `unmapped-field` loss each; encoders reject an empty `ToolName` as a structural error.
- `ToolReferenceBlock` is a valid request-side `cache_control` host (spec/15 §2), including when nested in `tool_result.content`; `prompt_cache_breakpoint` remains restricted to text/image/document hosts.

## 2.5.2 - 2026-11-05

- Document the Responses signature losses that implementations already report (N-R-13, spec/20 §11.2). A non-empty `ThinkingBlock.signature` encoded to Responses is `unmapped-field`. Request detail is `Responses request reasoning items carry no provider signature`. Response detail is `Responses reasoning items carry no provider signature`. A streaming `SignatureDelta` uses `Responses carries no signature delta in streaming reasoning`. The signature is not stored in `encrypted_content`.
- Responses streaming decodes and encodes `web_search_call` as the same `WebSearchCallBlock` as non-streaming (N-R-16). The item's progress events (`response.web_search_call.in_progress`, `.searching`, `.completed`) each record one `unsupported-semantic` loss and leave valid state unchanged. Cross-face streaming still omits the block with one `unsupported-semantic` loss.
- Add `EncryptedContentBlock` (`encrypted_content`) for Responses reasoning `encrypted_content` (N-R-13). The ciphertext round-trips on Responses, including streaming onto the open reasoning item, and is omitted on Chat Completions and Anthropic with one `unsupported-semantic` loss whose detail does not contain the ciphertext. On encode, each contiguous group of `ThinkingBlock`s followed by an optional `EncryptedContentBlock` renders as one reasoning item carrying that `encrypted_content`; alternating thinking/ciphertext pairs therefore round-trip as separate reasoning items. It does not convert to `redacted_thinking` or a provider signature. Exhaustive block matches must handle the new variant. IR contract remains `0.2.0`.

## 2.5.1 - 2026-11-03

- Clarify Responses `additional_tools` handling in N-R-15. `tools` must still
  be an array, but an empty array is now a valid no-op inventory update: it
  contributes no tools or IR content and records one `unmapped-field` loss.
  The item is transparent to assistant/tool-result runs and `apply_patch`
  call/result pairing. Named `namespace` and `toolbox` containers continue to
  require non-empty `tools`. IR contract remains `0.2.0`.

## 2.5.0 - 2026-11-01

- 在 IR 请求参数中增加可选 `verbosity`，Chat Completions 与 Responses 双向映射；Anthropic 编码时明确报损。
- 请求 `metadata` 接通到 `Request.Metadata`。Chat Completions 与 Responses 的字符串图双向零损失。Anthropic 只保留 `user_id`；其余键逐条 `unmapped-field`。IR contract 保持 `0.2.0`。
- system 块可选 `role: "developer"`。Responses 的 developer 指令可以同脸回转。Anthropic 没有该角色时文本仍进入 system，并逐块记 `degraded`。没有 developer 块时，既有 system 折叠行为不变。
- 扩展 `TextCitation.source` 枚举支持 `"openai"`（与既有 `"anthropic"` 并立），用于承载 Responses `output_text.annotations` 文本注释（N-R-18）。Responses 非流式响应双向零损失保留注释对象并保持数值精度；每个 `TextBlock` 分别渲染其 `output_text` part，避免多块合并导致的引文区间偏移。Chat Completions 与 Anthropic 编码时对 `source: "openai"` 记录单次 `unsupported-semantic` 损失；Anthropic 流式遇到 `source: "openai"` 时省略/吸收原生事件并报损。穷尽匹配 `TextCitation.source` 的消费者必须增加对 `"openai"` 的处理分支。IR contract 保持 `0.2.0`。
- 用户文件与文档输入跨面打通（N-R-19, N-CC-14, N-AN-16）。OpenAI Responses `input_file`（`file_id`, `file_url`, `file_data`）与通用 IR `DocumentBlock` 双向零损失转换，`filename` 与 `detail` 按项记录 `unmapped-field`；OpenAI Chat Completions `file`（`file_id`, `file_data`）与 `DocumentBlock` 双向零损失转换，`file.filename` 记录 `unmapped-field`；当 IR 携带 `url` 形式文档编码至 Chat Completions 时，整块报 `unsupported-semantic` 损失。Anthropic `document` 与 OpenAI 双面互转零损失保留文件内容，存续块上的 Anthropic 原生文档注解按 spec/15 记录遗漏报损。IR contract 保持 `0.2.0`。
- 深度对齐 Anthropic `thinking` 模式与 OpenAI Responses `reasoning`（N-AN-11, N-R-13）。Anthropic 解码 `budget_tokens <= 1024` 映射为 `Params.ReasoningEffort "minimal"`（原映射表 `budget <= 2048` 映射为 `low`；1024 预算由此前 `low` 调整为 `minimal`，依赖 `low` 的消费者需适配新映射）；`thinking.type == "enabled"` 时缺少或非正预算（`<= 0`）作为结构类型错误（error）拒绝；补齐思考响应与推理请求的跨面测试向量矩阵。IR contract 保持 `0.2.0`。
- 接通拒绝正文与终止状态跨面保真（N-CC-15, N-R-20, N-AN-20）。新增通用 IR `RefusalBlock` 内容块变体（`refusal`，包含必填 `refusal` 文本与可选 Anthropic 策略分类 `category`）。Chat Completions 响应与助理回放中的 `message.refusal`、OpenAI Responses `content` 中的 `type: "refusal"` 块以及 Anthropic Messages `stop_details.explanation` 双向零损失互通；当来自 Anthropic 的拒绝携带 `category` 时，编码至 OpenAI（CC / Responses）在相应位置产生单次 `unsupported-semantic` 损失；Anthropic 编码时将 `RefusalBlock` 呈现为 `stop_details` 对象，而不在 `content` 数组中输出该块。穷尽匹配内容块的消费者须增加对 `RefusalBlock` 的处理分支。IR contract 保持 `0.2.0`。
- 接通并行工具调用开关跨面保真（N-CC-16, N-R-21, N-AN-19）。在通用 IR `ToolChoice` 中增加可选布尔字段 `disable_parallel`。OpenAI（Chat Completions / Responses）请求顶层的 `parallel_tool_calls: boolean` 与 Anthropic Messages 的 `tool_choice.disable_parallel_tool_use: boolean` 按照布尔极性取反实现跨面双向零损失互通（`parallel_tool_calls == !disable_parallel`）；当来源面未携带显式 `tool_choice` 但显式指定 `parallel_tool_calls` 时，归一化生成 `Mode: "auto"` 的 `ToolChoice`。当向 Anthropic 编码携带 `disable_parallel` 但 `tool_choice.type == "none"` 时，因 Anthropic 协议约束而记录 `unsupported-semantic` 损失。IR contract 保持 `0.2.0`。
- 支持 OpenAI 请求 prompt 缓存分区键 `prompt_cache_key`（N-NAT-2/3，spec/15 §3.7）。Chat Completions 与 Responses 之间 1:1 双向零损回转；编码至 Anthropic 时在 `Request.Native` 中产生 `unmapped-field` 遗漏损失。非字符串或显式 null 作为结构类型错误（error）拒绝。IR contract 保持 `0.2.0`。
- 支持 OpenAI 请求级缓存配置 `prompt_cache_options` 与内容显式缓存断点 `prompt_cache_breakpoint`（N-NAT-2/3，spec/15 §3.7）。Chat Completions 与 Responses 之间 1:1 双向零损回转；单文本块触发简写防护；编码至 Anthropic 时在对应宿主产生 `unmapped-field` 遗漏损失。非法类型或未知取值作为结构类型错误拒绝。IR contract 保持 `0.2.0`。

## 2.4.13 - 2026-10-30

- 更新 N-AN-12，映射 Anthropic `output_config.format` JSON Schema 并保留 schema 原文；未知类型与嵌套字段按规范报损。
- 通用 IR 的 JSON Schema 名称可选；OpenAI 编码要求名称，缺失时省略格式并记录损失，不合成名称。Anthropic 对无法承载的 OpenAI 外层字段分别报损。
- 明确原文 sidecar、过期数据校验和保真 JSON 文本接口的要求；IR contract 保持 `0.2.0`。
- 新增 `WebSearchCallBlock`，非流式映射 Responses `web_search_call` 历史项（N-R-16）。其他协议编码时省略并报 `unsupported-semantic`；流式仍整项报损。穷尽匹配内容块的消费者必须处理新变体。IR contract 保持 `0.2.0`。
- INV-2 为规则修订（2.4.13 起）：仅允许包含 `web_search_call` 的 assistant 首个消息保留以服务端搜索开头的 Responses 历史。该规则位于 JSON Schema 之外的序列层，文档形状不变，contract 仍为 `0.2.0`；严格校验 INV-2 的下游消费者须同步接受该例外。

## 2.4.12 - 2026-10-27

- `Tool.strict` 是仅适用于 function 的可选布尔值，区分缺省、显式 `false` 和 `true`；不检查或改写不透明的 `input_schema`。
- 三种协议的函数工具 `strict` 布尔值在 IR 和 wire 之间无损映射，Responses 容器与 `additional_tools` 包含在内；OpenAI wire 的 `null` 归一为缺省，编码时省略，不保留原始拼写。
- Anthropic 普通工具的 `strict` 若存在必须为布尔值；携带 `strict` 时，即使 schema 与 custom wrapper 相同也不得识别为 custom。
- IR contract 保持 `0.2.0`。

## 2.4.11 - 2026-10-25

### Added

- [01 — Intermediate Representation](01-intermediate-representation.md)：
  - §3.4 扩展块联合体，新增 `RedactedThinkingBlock`（`redacted_thinking`，包含必填不透明 `data`）。
  - §3.4 扩展 `TextBlock`，新增可选 `citations`（`TextCitation[]`），定义 `TextCitation{source, value}`。
  - §5.2 扩展 Delta 联合体，新增 `CitationDelta`（`citation_delta`，包含 `citation`）。
- [12 — Mapping Anthropic Messages](12-mapping-anthropic-messages.md)：
  - 新增 N-AN-17 规则：支持 `redacted_thinking` 在 assistant 历史、响应与流式中的 1:1 双向映射；跨面转 OpenAI 时省略并报单次 `unsupported-semantic` 损失，不暴露载荷。
  - 新增 N-AN-18 规则：支持五类文本 `citations`（`char_location`、`page_location`、`content_block_location`、`web_search_result_location`、`search_result_location`）解析、审计与回转；流式支持 `citations_delta`；跨面转 OpenAI 时省略引文并报单次 `unsupported-semantic` 损失；响应引文复用为 assistant 历史时对非空 `file_id` 报 `unmapped-field` 损失。
  - 新增 N-AN-19 规则：支持 `thinking.type = "between_tools"` 独立原生模式，禁止与 `budget_tokens`/`display` 冲突联用；支持顶层显式非负安全整数 `top_k`（含 `0`）原生注解保真；支持 `tool_choice` 的 `disable_parallel_tool_use` 布尔原生注解保真。
- [15 — Native Request Options](15-native-request-options.md)：
  - §2 宿主表在 `Request` 上增加 `top_k`、`disable_parallel_tool_use`，并在 `thinking_mode` 增加 `between_tools`。
  - §3.1 增加 `between_tools` 模式与互斥约束。
  - §3.7 规范定义 `top_k` 非负安全整数校验与跨面遗漏规则。
  - §3.8 规范定义 `disable_parallel_tool_use` 布尔校验、宿主约束与跨面遗漏规则。
- [20 — Streaming Semantics](20-streaming-semantics.md)：
  - §11.3 规范定义 `RedactedThinkingBlock` 流式 start/stop 生命周期（不接受任何 delta）与 OpenAI 跨面单次报损。
  - §11.4 规范定义 `CitationDelta` 在打开的 `TextBlock` 中的增量聚合规则与 OpenAI 跨面单次报损。
- [schema/ir.schema.json](schema/ir.schema.json)：
  - 增加 `redactedThinkingBlock`、`requestRedactedThinkingBlock`、`textCitation`、`citationDelta` 定义，并在联合体中闭合。

## 2.4.10 - 2026-10-24

### Added

- [12 — Mapping Anthropic Messages](12-mapping-anthropic-messages.md)：
  - 支持 `tools[].eager_input_streaming` 三态解析与回转（`true`/`false`/缺失）。
  - 非布尔类型输入校验为不可恢复结构类型错误。
- [10 — Mapping OpenAI Chat Completions](10-mapping-openai-chat-completions.md)：
  - 支持 `max_completion_tokens` 映射至 `Params.MaxTokens` 并通过原生注解保留拼写形态，与 `max_tokens` 冲突互斥报错。
  - 支持 `store`、`stream`、`stream_options` 标准请求控制参数解码为原生注解。
  - 支持 `stream_options`（`include_usage`、`include_obfuscation`）结构校验与未知子字段审计报损。
- [15 — Native Request Options](15-native-request-options.md)：
  - §2 表格新增 `Tool` 宿主 `eager_input_streaming` 原生选项，以及 `Request` 宿主 `max_completion_tokens`、`store`、`stream`、`stream_options` 原生选项。
  - §3.6 规范定义 `eager_input_streaming` 解析保真、正交性、原生回转以及跨面（OpenAI CC/Responses）时 `true` 报 `degraded` 损失、`false` 报 0 损失的双重过滤契约。
  - §3.7 规范定义 `max_completion_tokens` 拼写保真、`store` 跨面报损（`store:true` 报 `unsupported-semantic`，`store:false` 零损）、`stream` 传输标记零损、`stream_options` 降级报损。
  - §7 规范定义轻量且 PII 安全的损失指纹辅助工具 `FingerprintLosses`。

## 2.4.9 - 2026-10-24

### Added

- [11 — Mapping OpenAI Responses](11-mapping-openai-responses.md)：
  - 新增 N-R-15 规范规则，支持层级工具容器（`namespace`、`toolbox`）递归平铺为点分工具名称，并通过原生注解保留容器来源以支持编码时高保真重组。
  - 支持 `input[]` 中 `additional_tools` 声明项的解包并提升至请求顶层 `Tools`。
  - 支持 `function_call` 与 `custom_tool_call` 的 `namespace` 属性解析、命名规范化与编码拆分。
  - 支持 `tool_choice` 针对命名空间工具的解析与编码回写。
  - 容器展开后的重名冲突、空容器、缺失或非法命名空间名称严格校验为结构错误。
  - 跨面转换至不支持工具容器的协议（Chat Completions、Anthropic）时，记录容器层级降级 `degraded` 损失。
- [15 — Native Request Options](15-native-request-options.md)：
  - 明确 Responses 协议原生支持 `defer_loading`（仅限 `true`），支持双向无损回转；仅在跨面至 Chat Completions 时产生 `degraded` 遗漏损失。
- [16 — Native Tool Declarations](16-native-tool-declarations.md)：
  - 扩展原生工具声明来源至 `openai`（N-NT-5），覆盖 Responses `tools[]` 中的 `web_search`、`file_search`、`code_interpreter`、`computer`、`mcp`、`tool_search` 等平台原生/内置工具声明。
  - 原始声明 JSON 文本严格保真，同源无损回转，跨源省略并记录 `unsupported-semantic` 损失。

## 2.4.8 - 2026-10-23

### Added

- [01 — Intermediate Representation](01-intermediate-representation.md)：请求侧 sealed `Block` 联合新增 `DocumentBlock`；定义 `data` / `url` / `file_id` 三选一来源、base64 原文保留以及穷尽匹配消费者的迁移要求。
- [12 — Mapping Anthropic Messages](12-mapping-anthropic-messages.md)：新增 N-AN-16，规范 Anthropic `document` 的 source 映射、结构校验、tool_result 递归位置、原生回转及无 document 目标面的整块降级损失。
- [15 — Native Request Options](15-native-request-options.md)：新增 document `title`、`context`、`citations` 原生注解宿主、校验和跨面遗漏规则。
- IR JSON Schema 的 request block union 新增 `document` 变体；IR contract 维持 `0.2.0`。

## 2.4.7 - 2026-10-22

### Added

- [15 — Native Request Options](15-native-request-options.md)：
  - §2 表格新增 `Tool` 宿主支持的 `defer_loading`（仅限 `true`）原生选项。
  - §3.4 与 §6 规范定义 `defer_loading` 解析保真（允许合规 JSON 空白）、`false`/缺省默认行为、与 `cache_control` 的互斥性约束（解码与 IR 校验双向防御）、原生回转以及跨面至 OpenAI（Chat Completions / Responses）时的 `degraded` 降级遗漏损失。
- [12 — Mapping Anthropic Messages](12-mapping-anthropic-messages.md)：
  - 增加 `tools[].defer_loading` 的解码保真与跨面降级损失映射。
- [13 — Custom Tools](13-custom-tools.md)：
  - 明确 `defer_loading` 已由 `spec/15` NativeAnnotation 显式建模，移出未知字段审计列表。

## 2.4.2 - 2026-10-18

### Changed

- [15 — Native Request Options](15-native-request-options.md)：
  - §4.1 规范明确当 `cache_control` 的 `omission` 缺省或其 `detail` 为空时（如直接构造或旧版 IR），跨面编码至目标面时统一缺省补齐 §3.2 规定的规范化 `detail` 常量并报 `unmapped-field` 遗漏。

## 2.4.1 - 2026-10-18

### Changed

- [15 — Native Request Options](15-native-request-options.md)：
  - §3.2 规范定义 `cache_control` 跨面至不支持 cache 断点的目标面时的规范化 `detail` 常量文本。
  - §4 显式声明 Chat Completions 与 Responses 均无 cache 断点表示，跨面编码必然产生自描述的 `unmapped-field` 遗漏。
  - §4.1 修订遗漏元数据遍历规则，将 `detail` 与 `Field`、`Reason` 并列由附加项元数据提供。

## 2.4.0 - 2026-10-18

### Added

- [15 — Native Request Options](15-native-request-options.md) 定义通用 IR 请求原生配置受限保留机制（N-NAT-1～6）：Request、SystemBlock、Tool、及 Request content blocks 携带可选 `native: NativeAnnotation[]`。
- Anthropic Messages 请求原生配置保真（N-AN-14）：`thinking.type`（`adaptive` / `disabled` / `enabled`）、`thinking.budget_tokens`、`thinking.display`、`output_config.effort`、各层 `cache_control` 及 `context_management.edits` 在 Decode 时保留至 IR，并在 Encode 原生回转时完整恢复。
- 通用 IR `Params.ReasoningEffort` 扩展支持 `xhigh` 与 `max`，在 Anthropic、Chat Completions 与 Responses 间对等映射。
- 跨协议遗漏报损：当包含原生配置的请求转换为不支持对应特性的协议（Chat Completions / Responses）时，在 Encode 阶段按规范固定顺序和去重规则准确报损。
- 显式编辑优先原则：通用 IR effort 改变后旧预算不能覆盖新值，只恢复有效配置。
- IR contract 保持 `0.2.0`（兼容读取 `0.1.0`）。

## 2.3.1 - 2026-10-18

### Added

- OpenAI Chat Completions 原生 Custom Tools 支持（N-CC-14）：嵌套 `custom: {name, description?, format}` 声明、`custom: {name}` choice、`tool_calls[type=custom].custom.{name, input}` 调用、`role: "tool"` 结果及流式双向映射。
- Anthropic Messages 结构化包装 Custom Tools 支持（N-AN-13）：单属性 `input_schema: {"type":"object","properties":{"input":{"type":"string"}}}` 声明、`tool_use.input: {"input": "..."}` 调用、`tool_result` 结果及流式缓冲/解包回放双向映射。
- 消除 Responses ⇄ Chat Completions / Anthropic 转换中的 Custom Tools 降级损耗，达成跨三大协议面对等互通。
- IR contract 保持 `0.2.0`（兼容读取 `0.1.0`）。

## 2.3.0 - 2026-10-16

### Added

- [14 — Apply Patch](14-apply-patch.md) 定义专用的 `apply_patch` Tool/ToolChoice 声明、三种扁平 Operation 联合体、`ApplyPatchToolUseBlock` 与 `ApplyPatchToolResultBlock`。
- 请求端成对关联校验（N-AP-3, INV-3）与成对语义过滤；未知操作类型或未知状态成对丢弃并记录对应 loss，杜绝悬垂引用。
- Responses 原子项流式生命周期（N-AP-4），added 时暂存快照，done 时验证并回放单组 block start/stop，活跃期间严禁任何增量。
- Chat Completions 与 Anthropic Messages 面对 Apply Patch 的规范降级（N-AP-5），记录 `unsupported-semantic` loss 并正确降级 `stop_reason` 至 `end_turn`。
- 新增 58 条 Apply Patch 黄金向量，全仓库向量总数达到 263 条；IR contract 保持 `0.2.0`（兼容读取 `0.1.0`）。

## 2.2.0 - 2026-10-16

### Added

- [13 — Custom Tools](13-custom-tools.md) 定义独立的 custom 调用/结果 Block 和文本 Delta，扩展 Tool/ToolChoice 及 INV-1/3/4/5。
- Responses 非流式与流式双向映射，含任意文本、grammar、内容列表、关联及不支持目标的显式 loss。
- IR contract 保持 `0.2.0`（兼容读取 `0.1.0`）；新增 20 个共享向量，总数 205。
- 规划在后续版本（如 2.3.0）补齐 Chat Completions 与 Anthropic Messages 的对等能力支持。

## 2.1.x - Unreleased

### Added

- Responses input messages accept `developer` alongside `system`, `user`, and
  `assistant`. N-R-1 retains instruction precedence over user content and the
  shared system/developer encounter order after top-level `instructions`.
- Developer instructions map to the existing IR system field with one
  `degraded` loss per developer role; the role distinction cannot round-trip.
- Instruction-only requests gain an empty user message with an explicit
  `degraded` loss, preserving the existing IR request schema.
- Twelve shared vectors cover developer messages, content parts, ordering,
  instruction-only normalization, and conversion to Chat Completions and
  Anthropic Messages. No IR schema or contract version changes.

## 2.1.0 - 2026-09-27

Minor evolution adding structured-output format mapping across all protocol
faces. IR documents continue to use `specVersion: "0.2.0"`.

### Added

- `Params.ResponseFormat` supports `text`, `json_object`, and `json_schema`
  (`name`, optional `description`, verbatim `schema`, optional `strict`).
- Chat Completions `response_format` and Responses `text.format` map losslessly
  through IR; Anthropic encoding drops the preference with one documented
  `unmapped-field` loss and does not synthesize tools.
- Nine shared golden vectors cover the new face and cross-protocol mappings;
  all five language implementations validate 163 vectors.

### Clarified

- The existing spec/02 unknown-field rule applies recursively to recognized
  face objects and native stream event objects. A whole unsupported unit still
  produces only its whole-unit loss; opaque payloads are not inspected. No IR,
  schema, or loss reason is added.
- Raw JSON implementations preserve source encounter order when combining
  field-level and semantic losses.

## 2.0.0 - 2026-09-19

Major milestone extending the protocol-conversion specification with reasoning
content, request-side reasoning effort, and granular usage accounting.

### Added

- **Reasoning content**: `ThinkingBlock` with model reasoning text and optional
  opaque provider `signature` (spec/01 §3.4); streaming `ThinkingDelta` and
  `SignatureDelta` (spec/01 §5.2); M9 streaming reasoning profile (spec/20 §11,
  rule N-S-11).
- **Request reasoning effort**: `Params.ReasoningEffort` enum (`minimal`, `low`,
  `medium`, `high`), mapped natively to/from OpenAI CC and Responses, and mapped
  to/from Anthropic `thinking.budget_tokens` via documented approximation table.
- **Usage granularity**: optional `cache_read_input_tokens`,
  `cache_creation_input_tokens`, `input_tokens_details.cached_tokens`, and
  `output_tokens_details.reasoning_tokens` (spec/01 §4.2).
- Per-face mappings: N-CC-12 (Chat Completions `reasoning_content`), N-R-13
  (Responses `reasoning` item and summary parts), and N-AN-11 (Anthropic
  `thinking` blocks and budget mapping).

### Changed

- Specification version promoted to **2.0.0** following sealed-union extensions
  for `Block` and `Delta`.
- The IR contract `specVersion` supports both `"0.1.0"` and `"0.2.0"` on read;
  converters emit `"0.2.0"`.

## 1.0.1 - 2026-09-19

### Added

- Glossary (`spec/90-glossary.md`): shared cross-language terminology for
  faces, the IR, invariants, vectors, losses, and streaming profiles.
  Documentation only: no rule, schema, or vector change; the IR contract
  `specVersion` remains `0.1.0`.

### Changed

- Loss conventions: normative bucket taxonomy (derived, envelope, unmapped)
  migrated into `spec/02-loss-policy.md` §9; per-face mapping documents (10–12)
  and `vectors/README.md` cross-referenced accordingly with no behavioral change.

## 1.0.0 - 2026-09-04

All four supported languages — Go, Rust, Python, and C++ — implement the
specification against the identical 125 golden vectors. The specification reaches
1.0.0 stability.

### Changed

- Specification promoted to 1.0.0 following the multi-language implementation
  milestones (0.0.x Go, 0.1.0 Rust, 0.2.0 Python, 0.3.0 C++, 1.0.0 all languages).
- Future additions to sealed unions or enums will constitute major version bumps.

## 0.0.2 - 2026-09-02

The 0.0 series is **frozen** as the specification baseline for the Rust
implementation (see the versioning policy in [README.md](README.md)).

### Added

- Versioning policy (README): the two version axes (spec version vs. the
  IR contract `specVersion`), the cadence tied to the implementation
  roadmap (0.0.x Go baseline, 0.1.0 Rust, 0.2.0 Python, 0.3.0 C++, 1.0.0
  only once every supported language implements the spec against the same
  vectors), and the additive-only freeze rules.

### Changed

- Fixed stale forward references: mapping documents 10–12 are no longer
  marked "planned" in 00 §1 and no longer call 20 "planned" in their
  §6; 00 §3 cites document 20 as landed; the glossary (90) notes when it
  will land.
- Pinned the RE streaming encoder's zero-delta rule: a tool block with no
  supplied argument deltas synthesizes one full-arguments
  `response.function_call_arguments.delta`, matching the CC and AN
  encoders and the Go implementation (20 §10.1).
- Repointed the schema `$id` identifiers from the `oxa-protocol`
  placeholder to `elkpi` (01 §6): v0.0.1 already shipped the final module
  path. Identifier-only change; no validation behavior.

## 0.1.1 - 2026-08-28

### Changed

- Clarified N-AN-4: raw tool-input byte fidelity is normative for
  JSON-decoded (typed) paths; generic in-memory inputs convert with
  canonicalized bytes. No schema or vector-format change.

## 0.1.0 - 2026-08-28

Initial spec core (00–03, IR and loss schemas).

### Added

- `spec/00` — scope, non-goals, stream-equivalence principle, hub-and-spoke
  architecture.
- `spec/01` — the intermediate representation: request, message, block,
  response, and event types; invariants INV-1 through INV-9.
- `spec/02` — loss policy: the loss record, reason codes, the error/loss
  boundary, streaming rules.
- `spec/03` — model handling: verbatim pass-through, the modelmap
  injection point, protocol-parameter asymmetry principles.
- `spec/schema/ir.schema.json` and `spec/schema/loss.schema.json`
  (JSON Schema 2020-12).
