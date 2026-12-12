# 23 — Schema Dialect Compatibility

Status: ready. Listed under Unreleased in [the spec changelog](CHANGELOG.md);
the release that ships it records the exact version there. The rules below
are pinned by golden vectors and the five implementations. This document adds
opt-in entry points; it changes no default conversion and no IR document
shape. The IR contract stays `0.3.0`. Rule IDs use `N-SC-*`.

Default request encoding performs no schema dialect rewriting or
dialect-specific validation: a function tool's `input_schema` and
`Params.ResponseFormat.Schema` reach the target face unchanged as schema
language, and no loss is introduced solely because the source and target
dialects differ. Existing face-specific omission and loss rules still apply
(an anonymous response format, for example, §12). The serialization contract
is the one each face released, from byte-exact source text to compact text of
the parsed value; the strict entries of §11 write a schema's arrived bytes
whenever its source text was retained and no rule changed it. Providers do not
share one schema language. Gemini's `parameters` / `responseSchema` use the
OpenAPI-subset `Schema` object, whose `type` is an uppercase enum name, while
the OpenAI and Anthropic faces, Interactions, and Gemini's
`parametersJsonSchema` / `responseJsonSchema` expect JSON Schema. A schema
that one provider accepts can therefore be rejected by another after a
lossless-looking conversion.

This document defines **strict-schema encoding**: an explicit way to encode a
request in which each schema is either carried verbatim, rewritten only by a
documented equivalence, or refused together with a precise loss. The facts
behind the keyword tables are recorded in
`docs/research/2026-12-08-schema-dialect-compatibility.md`.

## 1. Scope and non-goals

Included: the two request schema sites defined in §2, on the Chat Completions,
Responses, Anthropic Messages, Gemini, and Interactions faces.

Not in scope:

- Model behavior. oxa does not know which model a request reaches and MUST NOT
  decide by model name.
- Provider keyword subsets that are documented only for some hosts or only
  for strict modes. Anthropic structured outputs and strict tool use, and
  OpenAI strict mode, each restrict JSON Schema further. Those restrictions
  are the caller's responsibility; §10 lists them.
- Gemini tool `response` / `responseJsonSchema` annotations. They stay opaque
  native values.
- The Jev face. It has no strict-schema entry point.
- Tool-call arguments. They remain opaque text and are never parsed.

## 2. Terms

- **Schema site**: one schema carried by a request. A function tool's
  `InputSchema` is the site `tools[i].input_schema`; a `json_schema`
  `ResponseFormat.Schema` is the site `params.response_format.schema`. A
  function tool with an empty `InputSchema` is not a site. A tool carried in
  a tool-change group (a Responses `additional_tools` item, N-R-15) is not a
  site either: the strict encoder does not rewrite, verify, or bind source
  text for it, and the default encoding renders it as decoded.
- **Dialect**: the schema language of a wire host.
  `json-schema` (J) is JSON Schema as the OpenAI faces, Anthropic Messages,
  Interactions, and Gemini's `*JsonSchema` members accept it.
  `gemini-schema` (G) is the OpenAPI-subset `Schema` object of Gemini
  `parameters` and `responseSchema`.
  `gemini-json-schema` (GJ) is the documented JSON Schema subset of Gemini
  `parametersJsonSchema` and `responseJsonSchema`.
- **Source dialect**: the dialect a site's schema was written in (§3).
- **Target**: `json-schema` for the Chat Completions, Responses, Anthropic
  Messages, and Interactions faces; `gemini` for the Gemini face.
- **Pointer**: an RFC 6901 JSON Pointer relative to the schema root. The root
  itself is the empty string. Property names are escaped (`~` as `~0`, `/` as
  `~1`).
- **Subschema**: the schema root and every schema-valued member reachable
  from it: members of `properties`, `patternProperties`, `dependentSchemas`,
  `$defs`, `definitions`; elements of `items`, `additionalProperties` when it
  is an object, `prefixItems`, `contains`, `propertyNames`,
  `unevaluatedItems`, `unevaluatedProperties`, `allOf`, `anyOf`, `oneOf`,
  `not`, `if`, `then`, `else`, `contentSchema`.

A keyword is only a keyword in a subschema. A member of `properties` that
happens to be named `type` or `propertyOrdering` is a property name and MUST
NOT be treated as a keyword.

## 3. Source dialect

**N-SC-1.** The source dialect of a site is read from the native annotations
that Gemini decoding leaves on the IR ([15](15-native-request-options.md),
[18](18-mapping-google-gemini.md)):

- `tools[i].input_schema`: a `google` / `function_parameters` annotation whose
  value is the JSON string `"parameters"` makes the source `gemini-schema`.
  Any other value, and the absence of the annotation, make it `json-schema`.
- `params.response_format.schema`: a `google` / `response_schema` annotation
  makes the source `gemini-schema`. A `google` / `response_json_schema`
  annotation, and the absence of both, make it `json-schema`.

The IR contract defines `InputSchema` as a JSON-Schema-shaped object, so
`json-schema` is the source whenever no annotation says otherwise. An
implementation MUST NOT infer the source dialect from the schema text.

## 4. Entry points and outcomes

**N-SC-2.** Each request-encoding face in §1 provides a strict-schema request
encoder alongside its default encoder (names in §11). The default encoders
and their outputs are unchanged by this document.

A strict encoder returns exactly one of:

- **Encoded.** A complete request and its losses. Losses unrelated to schema
  dialect (for example a `strict` flag the target lacks) are reported as
  before. Every schema in the request was carried verbatim or rewritten by a
  rule in §6.
- **Refused.** No request, and the refusal losses of §7. Nothing else is
    returned: no partial request and no unrelated losses.

Malformed input is neither. It is a structural error, as in the default
encoder (§9).

**N-SC-3.** Streaming encoders, response encoders, and decoders are not
affected. They carry no request schema site.

## 5. Keyword tables

A value shape is one of: `string`, `boolean`, `number` (a JSON number),
`integer>=0` (a number token without a fraction or exponent part, or with an
all-zero fraction part, and not negative), `any`, `schema` (a JSON object
that is a subschema), `schemas` (an object whose members are all `schema`),
`schema[]` (an array whose elements are all `schema`), `type-name` (one of
`string`, `number`, `integer`, `boolean`, `array`, `object`, `null`).

**N-SC-4 (Table J — `json-schema`).** A member of a subschema is accepted
when its keyword is in the table and its value has the listed shape. Any other
member is a violation.

| Group | Keywords and shapes |
|---|---|
| Core | `$id`, `$schema`, `$ref`, `$anchor`, `$dynamicRef`, `$dynamicAnchor`, `$comment`: `string`; `$defs`, `definitions`: `schemas` |
| Applicator | `items`, `additionalProperties`, `contains`, `propertyNames`, `unevaluatedItems`, `unevaluatedProperties`, `not`, `if`, `then`, `else`, `contentSchema`: `schema`, except `additionalProperties`, which is `boolean` or `schema`; `properties`, `patternProperties`, `dependentSchemas`: `schemas`; `prefixItems`, `allOf`, `anyOf`, `oneOf`: `schema[]` |
| Validation | `type`: `type-name` or a non-empty array of `type-name`; `const`: `any`; `enum`: array; `multipleOf`: `number` greater than zero, judged on the significand so `0e1` is not and `1e-3` is; `maximum`, `minimum`, `exclusiveMaximum`, `exclusiveMinimum`: `number`; `maxLength`, `minLength`, `maxItems`, `minItems`, `maxContains`, `minContains`, `maxProperties`, `minProperties`: `integer>=0`; `pattern`: `string`; `uniqueItems`: `boolean`; `required`: non-empty array of `string`; `dependentRequired`: object whose values are non-empty arrays of `string` |
| Metadata and annotation | `title`, `description`, `format`, `contentEncoding`, `contentMediaType`: `string`; `default`: `any`; `deprecated`, `readOnly`, `writeOnly`: `boolean`; `examples`: array |

In Table J a `type-name` MUST already be lowercase. An uppercase spelling is
a violation, because it is evidence of a Gemini-dialect schema that lost its
annotation; it MUST NOT be repaired.

**N-SC-5 (Table G — `gemini-schema`).** The same rule for the Gemini
`parameters` / `responseSchema` host.

| Keyword | Shape |
|---|---|
| `type` | `type-name` |
| `format`, `title`, `description`, `pattern` | `string` |
| `nullable` | `boolean` |
| `enum` | array of `string` |
| `items` | `schema` |
| `maxItems`, `minItems`, `minProperties`, `maxProperties`, `minLength`, `maxLength` | `integer>=0`; in a `gemini-schema` source also a `string` holding one (rule R4) |
| `properties` | `schemas` |
| `required` | non-empty array of `string` |
| `minimum`, `maximum` | `number` |
| `example`, `default` | `any` |
| `anyOf` | `schema[]` |
| `propertyOrdering` | array of `string` |

**N-SC-6 (Table GJ — `gemini-json-schema`).** The Gemini
`parametersJsonSchema` / `responseJsonSchema` host accepts these keywords
only: `$id`, `$defs`, `$ref`, `$anchor`, `type`, `format`, `title`,
`description`, `enum`, `items`, `prefixItems`, `minItems`, `maxItems`,
`minimum`, `maximum`, `anyOf`, `oneOf`, `properties`, `additionalProperties`,
`required`, `propertyOrdering`. Their shapes follow Table J, with three
differences:

- `enum` is an array whose elements are `string` or `number`.
- `$defs` is accepted at the schema root only.
- A subschema that carries `$ref` carries no other keyword whose name does not
  start with `$`.

**N-SC-7.** A schema position that holds `true`, `false`, `null`, or another
non-object instead of a subschema is a violation of the keyword that holds
it, reported at the pointer of the offending value. Boolean schemas have no
verified equivalent on any target host. `additionalProperties` is the one
keyword that also accepts a boolean.

## 6. Equivalence rewrites

A rewrite applies to one subschema and changes only what its rule names. All
other members, their order, and every scalar token are untouched (§8).

| Rule | Applies when | Condition | Result |
|---|---|---|---|
| R1 `type` case | source `gemini-schema`, target `json-schema` | the value is a `type-name` in any letter case, alone or inside a `type` array | the lowercase spelling |
| | source `json-schema`, target `gemini-schema` | the value is a lowercase `type-name`, alone | the uppercase spelling |
| R2 `nullable` | source `gemini-schema`, target `json-schema` | `true` and the same subschema has a `type` that R1 turned into one `type-name` | `type` becomes `[T,"null"]` and `nullable` is removed |
| | | `false` | `nullable` is removed |
| | | otherwise | violation of `nullable` |
| R3 `format` marker | source `gemini-schema`, target `json-schema` | the value is the string `enum` and the same subschema has an `enum` array | `format` is removed |
| | | otherwise | violation of `format` |
| R4 integer text | source `gemini-schema`, target `json-schema` | one of the six count/length keywords of Table G is a string holding a JSON integer token (`0` or `[1-9][0-9]*`) | the string becomes that number token. A leading zero is an invalid value, not a rewrite |
| R5 unspecified type | always | a `type` element is `TYPE_UNSPECIFIED` in any letter case | violation of `type` |

When the source and the target dialect are the same, R1 does not apply: the
schema keeps its spelling. An uppercase `type` in a `json-schema` source is
never rewritten, so a `json-schema` target refuses it (N-SC-4). An
implementation MUST NOT repair a schema by inferring its dialect from its
text.

A `type` array in a `gemini-schema` target is a violation: that host takes
one `type-name`.

## 7. Planning

**N-SC-8 (target `json-schema`).** For each site:

1. Source `gemini-schema`: apply R1–R5 to every subschema, then check Table J.
2. Any other source: check Table J with no rewriting.
3. No violation: the schema is the rewritten text when a rule changed it, and
   the original text otherwise. Any violation: the site is refused.

**N-SC-9 (target `gemini`).** For each site:

1. Source `gemini-schema`: the host is `gemini-schema` and the schema is
   written verbatim. It came from this host; it is not checked or rewritten.
2. Any other source: check Table GJ. No violation: the host is
   `gemini-json-schema` and the schema is written verbatim.
3. Otherwise apply R1 to every subschema and check Table G. No violation: the
   host is `gemini-schema` and the schema is the rewritten text when R1
   changed it, and the original text otherwise.
4. Otherwise the site is refused. Its violations are those present in both
   the Table GJ check and the Table G check, compared by pointer and keyword:
   a problem that only one host has is solved by using the other host. When
   the two checks share none, the Table GJ violations are reported: fixing
   them is always enough for the JSON Schema host to accept the schema.

The encoder writes a `gemini-schema` host to `parameters` / `responseSchema`
and a `gemini-json-schema` host to `parametersJsonSchema` /
`responseJsonSchema`, whichever member the default encoder would have chosen.
The two members stay mutually exclusive.

**N-SC-10.** The strict encoder plans every site before it writes anything.
One refused site refuses the whole request.

## 8. Refusals

**N-SC-11.** Each violation becomes one loss:

- `Path`: the site path followed by the pointer, for example
  `tools[0].input_schema/properties/due/propertyOrdering`.
- `Field`: the keyword.
- `Reason`: `unsupported-semantic`.
- `Detail`: one of the fixed texts below. It names the keyword and MUST NOT
  quote a schema value, because schema values can hold user data.

| Situation | Detail |
|---|---|
| keyword outside the target's table | `schema keyword "<keyword>" has no verified equivalent on the target schema dialect` |
| keyword in the table, wrong value shape | `schema keyword "<keyword>" has an invalid value` |
| R5 | `schema type TYPE_UNSPECIFIED is not a usable type` |
| R2 otherwise | `schema keyword "nullable" requires a single sibling type` |
| N-SC-7 | `schema keyword "<keyword>" requires a JSON object schema` |
| GJ `$ref` siblings | `schema keyword "$ref" cannot be combined with sibling keywords` |
| GJ `$defs` below the root | `schema keyword "$defs" is only allowed at the schema root` |

Losses are ordered by site — `tools[i]` by ascending `i`, then
`params.response_format.schema` — and inside a site by a pre-order walk of
the schema, members in document order.

## 9. Structural errors

**N-SC-12.** These are structural errors, not losses, and produce no request:

- a site's text is not valid JSON, or its root is not a JSON object;
- a repeated member name anywhere inside a schema ([02](02-loss-policy.md)
  §4);
- a schema whose JSON nesting — every object or array below the root counts
  one level, the root is level 1 — exceeds 128 levels;
- an empty schema where the default encoder already reports an error.

The default encoder's own structural rules continue to apply.

## 10. Rewritten text and what is not verified

**N-SC-13.** A rewritten schema is the compact serialization of the lossless
parse of the original: object members in source order and no insignificant
whitespace. Every number keeps its exact token and every string keeps its
value. An implementation that keeps schemas as source text also keeps each
token's spelling, escape spelling included; one that keeps them as parsed
values may write a string in canonical escapes. Either way the result
compares equal to the original as JSON apart from what the rule changed. A
schema that no rule changed is written exactly as it arrived, including the
whitespace inside its outer braces. This applies independently to each site,
even when another site is rewritten. The input is never modified in place.

**N-SC-14.** Strict-schema encoding verifies the schema language only. It
does not verify, and MUST NOT be read as a promise of:

- constraints a provider documents for a host or mode — for Anthropic
  structured outputs and strict tool use (`additionalProperties: false`, no
  `oneOf`, `not`, numeric or string constraints, and more), for OpenAI strict
  mode (every field `required`, `additionalProperties: false`, a limited
  composition vocabulary), and for Gemini JSON Schema hosts (a fixed keyword
  list; cyclic references only in non-required properties);
- uniqueness of `type`, `enum`, or `required` elements;
- complexity limits such as nesting, property counts, or enum sizes;
- whether a model enforces a constraint at all.

A zero-loss strict conversion means the schema is valid in the target's
schema language and was carried without loss. It does not mean the target
accepts or enforces it.

## 11. Entry points

**N-SC-15.** The strict encoder of each face takes the same options as the
default encoder and adds a schema fallback name where the target requires a
name (§12):

| Language | Strict request encoder | Fallback name |
|---|---|---|
| Go | `EncodeRequestStrictSchema` except on Interactions; `EncodeRequestJSONStrictSchema` on Anthropic Messages, Gemini and Interactions | `WithSchemaFallbackName` |
| TypeScript | `encodeRequestStrictSchema` | `schemaFallbackName` option |
| Python | `encode_request_strict_schema` returns `(wire, losses)`; `encode_request_json_strict_schema` returns `(text, losses)`. Both return `(None, losses)` on refusal. | `schema_fallback_name` |
| Rust | `encode_request_strict_schema` returning `Result<(Option<Wire>, Vec<Loss>), Error>` except on Interactions; `encode_request_json_strict_schema` on all five faces | argument `schema_fallback_name` |
| C++ | `encode_request_strict_schema` returning `StatusOr<ir::StrictWire>` (an empty value is the refusal) | argument `schema_fallback_name` |

Where available, use the **JSON** strict entry for N-SC-13 byte fidelity.
It writes each verified schema source into the serialized document. In Go
and Rust, Interactions provides only the JSON strict entry.

A typed encoder that reduces a number to a native numeric value cannot in
general recover its original spelling, such as `-0`. A typed wire value may
instead retain the schema text: in Go, Chat Completions and Responses carry
schemas in `json.RawMessage` fields and have no separate JSON strict entry.
Those fields preserve the schema tokens, but a general-purpose serializer
may reformat the enclosing document or compact embedded JSON.

A language whose default encoder reports structural failures by exception
keeps doing so. A refusal is not an exception: it is the `Refused` outcome
with its losses. Jev has no request schema dialect and no strict entry
(§1). A test adapter refuses a strict vector aimed at Jev instead of calling
the default encoder.

## 12. Anonymous response formats

**N-SC-16.** The OpenAI faces require a non-empty `ResponseFormat.Name`; other
faces have none, so a format that arrives from them is anonymous. The default
encoder omits an anonymous format and reports
`unsupported-semantic | params.response_format | name` (N-CC-13, N-R-14).

In the strict encoder an anonymous `json_schema` format is refused with the
same loss, unless the caller supplied a fallback name. With a fallback name
the format is written under that name; the schema follows §7 like any other
site. oxa MUST NOT invent a name and MUST NOT write an anonymous format as
`json_object`.

**N-SC-17.** A fallback name MUST match `^[A-Za-z0-9_-]{1,64}$`; anything
else is a structural error. A name already present on the format is kept; a
fallback never replaces it. The fallback is read by the strict encoders only
and is ignored by the default ones.

## 13. Compatibility

- No default serialization changes. Every vector that predates this document
  keeps its expected output and losses. The default encoders keep the
  serialization each face released, including the byte-level details above;
  this document adds opt-in entries only. Where a released face did not
  preserve a schema's source bytes, the byte-for-byte promise of N-SC-13 is
  carried by the face's strict entry (§11), not by a default-encoder change.
- No IR document changes. `specVersion` stays `0.3.0` and no IR type gains a
  serialized member.
- No new loss reason, and no change to an existing loss anchor. The new
  anchors of §8 exist only in the refused outcome of a strict encoder.
- A caller that exhaustively matches the strict outcome handles two cases:
  encoded and refused.
- The keyword tables may grow in a minor version when a provider documents
  support. A keyword that leaves a table is a breaking change.
