# oxa golden vectors

Golden vectors are the **behavioral source of truth** for oxa conversion. Per
the precedence rules in [spec/README.md](../spec/README.md): when artifacts
disagree, `vectors/` wins on behavior, `spec/schema/*.json` wins on structure,
and `spec/*.md` carries semantics and rationale. A vector contradicting a
schema is a schema bug; a converter disagreeing with a vector is a converter
bug.

Every file in `vectors/` except `manifest.json` is one vector and validates
against [spec/schema/vector.schema.json](../spec/schema/vector.schema.json).

## Layout and naming

Vectors live at `vectors/<face>/<mode>/<area>-<case>.json`, where:

- `<face>` is one of `chatcompletions`, `responses`, `anthropic`, `jev`,
  or `cross`
- `<mode>` is `nonstream` or `stream`
- `<area>-<case>` is a short kebab-case slug, e.g. `minimal-text-to-ir`

The vector's `name` field equals the file path relative to `vectors/` with
slashes replaced by dots and the `.json` suffix removed:

```
vectors/anthropic/nonstream/multiturn-to-ir.json
  -> "anthropic.nonstream.multiturn-to-ir"
```

veccheck enforces `name == <dotted relative path>` and global name
uniqueness.

## Signed tool turns

`signature-origin` request vectors lock the default wire result, including
`gemini-compat-encode` where tagged. Each has a second, explicit request
case in `testdata/signature-origin/request-cases.json`, keyed by vector
name. Reuse the vector input and options, add the indicated origin (null
means explicitly empty bindings), and check the second output and ordered
losses including details. The separate `gemini-chat-tool-loop.json` fixture
drives the public stream and next-request APIs, including negative modes
(stale binding, changed token or id, wrong result pairing, duplicate call)
that must fail structurally or omit the credential. These companion cases
use in-memory bindings and do not add a persistence format to IR JSON.

## Grounding citation companions

Cross vectors tagged `grounding-citations` run the explicit Gemini citation
response decode into the explicit target citation encoder (Responses or Chat
Completions), combining the
decode and encode losses. Stream `to-ir` vectors tagged `grounding-citations`
run the explicit Gemini streaming decoder with citations enabled and declare
`expected_citations`, an ordered array of `WebCitation` records
(`block_index`, `url`, `title`, `start_index`, `end_index`); the harness
compares it with the non-document companion delivered at the terminal delta,
while the IR event JSON remains companion-free. The shared
`testdata/grounding-citations/cases.json` fixture is an additional companion
suite for the same behavior (including streaming and negative cases);
`gemini.nonstream.additional-candidate-fields-response-to-ir` locks the default
N-GM-17 candidate-field audit, and
`gemini.stream.grounding-web-citations-to-ir` and
`gemini.stream.grounding-web-citation-losses-to-ir` lock the streaming
companion and its partial-loss path.

## Comparison rules (normative)

These rules are the single source of truth for how expected and actual
outputs are compared. Future language harnesses (Rust, Python, C++) MUST copy
them verbatim:

1. **Structural JSON equality.** Object key order is irrelevant; arrays are
   ordered and compare element-wise; string values compare by exact
   code-point sequence.
2. **Integers stay integers.** Numeric leaves compare numerically but with
   type fidelity: expected `1` does not match actual `1.0`. A converter that
   coerces an integer to a floating-point form fails vector comparison even
   though its output remains schema-valid (spec/01 INV-7). Non-integers compare
   by exact decimal value, never through a binary float: `0.5` matches `0.50`
   and `10.0` matches `1e+01`, but `0.12345678901234567890123456789` does not
   match its double-rounded spelling `0.12345678901234568`. Zero matches any
   spelling of zero, however large the exponent (`0.0e-99999999999999999999`
   equals `0e-99999999999999999999`). A non-zero token whose exponent magnitude
   exceeds `10^18 - 1` MUST fail the comparison rather than be compared through
   a rounded double; every harness rejects the same inputs.
3. **Raw-JSON strings compare as strings.** `tool_use.input` and
   `input_json_delta.partial_json` are opaque JSON *text* (spec/01 INV-1).
   They compare by exact string equality; the JSON inside them is never
   structurally compared. The same applies to face-side tool-argument strings
   (Chat Completions `tool_calls[].function.arguments`, Responses
   `arguments`, Anthropic `tool_use.input`).
4. **Losses compare as unordered sets.** `expected_losses` and the reported
   losses match as sets keyed on `(path, field, reason)`; `detail` is
   informational and not compared. Every expected loss must be reported and
   every reported loss must be expected.

## Loss conventions

Normative loss buckets (derived, envelope, unmapped) are defined in
[spec/02 §9](../spec/02-loss-policy.md#9-loss-conventions--derived-and-envelope-fields).
The concrete per-face derived and envelope fields and from-IR rendering
defaults are codified in the respective mapping documents
([spec/10](../spec/10-mapping-openai-chat-completions.md#8-loss-catalog),
[spec/11](../spec/11-mapping-openai-responses.md#8-loss-catalog), and
[spec/12](../spec/12-mapping-anthropic-messages.md#8-loss-catalog)).

## Stream self-consistency assertions

For `stream` vectors, the harness validates the following assertions in
order:

- the vector document and its `expected_ir` / `expected_output` match
  their respective JSON schemas;
- the event sequence obeys the INV-5 grammar and INV-6 contiguous-index
  discipline (spec/01 §7);
- every tool-use block's `ToolUseBlock.input` equals the exact
  concatenation of its `InputJSONDelta.partial_json` fragments in
  encounter order;
- text and tool-argument fragments remain in their received order;
- native events compare as ordered arrays in `input.events` and
  `expected_output.events`; and
- losses compare as unordered sets keyed on `(path, field, reason)`.

Tool argument payloads compare as exact opaque JSON strings (spec/01
INV-1); neither the vector format nor the checker re-parses or
re-serializes them. No assertion compares stream text fragments against
a generated non-stream aggregate, because a stream vector carries the
event sequence directly rather than delegating to an aggregated response.

## Cross vectors

`vectors/cross/nonstream/` holds `protocol-to-protocol` vectors: a source
wire document is decoded to the IR and re-encoded to a target face in one
composition (`source.Decode → IR → target.Encode`). Each vector names its
`source` and `target` protocols; `input` is the source wire document and
`expected_output` is the target wire document. `expected_ir` is forbidden
by the vector schema: the intermediate IR is not part of the cross
contract — the per-face vectors already lock each stage separately.

`expected_losses` is the concatenation of the source-decode losses
followed by the target-encode losses (spec/02 §6); it still compares as
an unordered set keyed on `(path, field, reason)`. This section describes
`vectors/cross/nonstream/`; `vectors/cross/stream/` has its own comparison
rules below.

## Cross stream vectors

`vectors/cross/stream/` holds `protocol-to-protocol` vectors with
`mode: "stream"`: the source face's native events decode to an IR event
stream and the IR events encode into the target face's native events in
one composition (`source.DecodeNativeEvent + FlushDecoder → IR events →
target.ApplyIREvent`). The same stream self-consistency assertions apply;
`input` is the source `{"events": [...]}` envelope, `expected_output` is
the target `{"events": [...]}` envelope, and both compare as ordered
arrays. `expected_ir` is forbidden: the intermediate IR stream is not
part of the cross contract. `expected_losses` concatenates the source
decoder losses followed by the target encoder losses and compares as an
unordered set. Target-side envelope fields (chunk/item ids, indexes) are
encoder-regenerated; a same-face round-trip vector is the only place
where such a field can be asserted to survive, and only for faces whose
spec mapping pins it. Jev has no streaming face (spec/17) and takes no
part in cross stream vectors. All five language harnesses run this lane
through equivalent composition runners; a harness MUST NOT hand this
directory to nonstream cross or face-local stream lanes, and MUST NOT
skip individual vectors silently.

## manifest.json

`vectors/manifest.json` is generated, never hand-edited:

    cd go && go run ./cmd/veccheck -root .. -write-manifest

It lists every vector (`name`, `file`, `tags`, `sha256`) sorted by name, with
no timestamps, so it is byte-stable across runs. It is committed. CI verifies
it with:

    cd go && go run ./cmd/veccheck -root .. -check-manifest

which recomputes the manifest and fails on any drift (new, removed, modified,
or renamed vectors).

## How implementations locate vectors

Converters' vector-driven tests walk up from the implementation directory
(parent by parent) looking for a directory that contains both `vectors/` and
`.git/`; that directory is the repo root. If none is found before the
filesystem root, the tests skip (the module is being consumed as a dependency
outside the monorepo). Never hardcode an absolute path.
