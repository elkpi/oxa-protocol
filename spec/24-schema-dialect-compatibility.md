# 24 — Schema Dialect Compatibility

Status: ready. The Level 1 rules are recorded in [the spec changelog](CHANGELOG.md)
under 4.2.0 and the §5a host validation under 4.3.0 there. The rules below
are pinned by golden vectors and the five implementations. This document adds
opt-in entry points; it changes no default conversion and no IR document
shape, except that the Table GJ cycle rule of §5a tightens what the Gemini
target refuses. The IR contract stays `0.3.0`. Rule IDs use `N-SC-*`.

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
`docs/research/schema-dialect.md`.

## 1. Scope and non-goals

Included: the two request schema sites defined in §2, on the Chat Completions,
Responses, Anthropic Messages, Gemini, and Interactions faces.

Not in scope:

- Model behavior. oxa does not know which model a request reaches and MUST NOT
  decide by model name.
- Provider keyword subsets that are documented only for hosts without a
  public subset list. Interactions is such a host; its restrictions remain
  the caller's responsibility. For OpenAI strict mode and for Anthropic
  structured outputs / strict tool use, which both publish a list, the
  optional host check of N-SC-18–N-SC-20 verifies the subset.
- Gemini tool `response` / `responseJsonSchema` annotations. They stay opaque
  native values.
- The Jev face. It has no strict-schema entry point.
- Tool-call arguments. They remain opaque text and are never parsed.

## 2. Terms

- **Schema site**: one schema carried by a request. A function tool's
  `InputSchema` is the site `tools[i].input_schema`; a `json_schema`
  `ResponseFormat.Schema` is the site `params.response_format.schema`. A
  function tool with an empty `InputSchema` is not a site. A tool carried in
  a tool-change group (a Responses `additional_tools` item, N-R-15, or an
  Interactions `system_input` step, N-IX-23) is not a site either: the strict encoder does not rewrite, verify, or bind source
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
`required`, `propertyOrdering`. Their shapes follow Table J, with four
differences:

- `enum` is an array whose elements are `string` or `number`.
- `$defs` is accepted at the schema root only.
- A subschema that carries `$ref` carries no other keyword whose name does not
  start with `$`.
- A subschema lying on a reference cycle violates this table when a cycle
  through it uses only required property edges; a cycle that uses a
  non-required property edge on every closure is allowed (N-SC-21).

**N-SC-7.** A schema position that holds `true`, `false`, `null`, or another
non-object instead of a subschema is a violation of the keyword that holds
it, reported at the pointer of the offending value. Boolean schemas have no
verified equivalent on any target host. `additionalProperties` is the one
keyword that also accepts a boolean.

### 5a. Host keyword subsets

**N-SC-18 (host check).** The caller enables the host check with one option
of the strict encoder; the face fixes the host profile: `openai-strict` on
the Chat Completions and Responses faces, `anthropic` on the Anthropic
Messages face. Callers do not name a profile. Leaving the option off is the
default and changes nothing above. With the check enabled and a
`json-schema` target, each site is additionally checked against the face's
profile table (N-SC-19 or N-SC-20) after the planning of §7 found no
violation for that site. If the planning of §7 reports any violation for a
site, that site's host check is not run and that site contributes only its
own planning violations; other sites are planned and checked independently.
When the host check runs, it sees the schema after the equivalence rewrites
of §6. The check walks every schema object in pre-order, including
subschemas under keywords the host table rejects; a rejected keyword's loss
does not suppress checks on its subschemas. The check is gated
by the site's own `strict` flag, which is
what the providers scope their restrictions to:

| Profile | `params.response_format.schema` site | `tools[i].input_schema` site |
|---|---|---|
| `openai-strict` | checked when the format's `strict` is `true` | checked when the tool's `strict` is `true` |
| `anthropic` | always checked | checked when the tool's `strict` is `true` |

A site that fails the gate keeps only its §7 checks. The `gemini` target
ignores the check: its host tables are Table G and Table GJ. A host
violation is a refusal like any other (N-SC-10), with losses shaped by
N-SC-11 and positioned by N-SC-22.

An object schema, for the structural rules below, is a subschema whose
`type` names `object` (alone or in an array) or that has no `type` but has
`properties`.

**N-SC-19 (Table O — OpenAI strict mode).** A checked site's members must
all appear in this table with the listed shapes (shapes as in §5):

| Group | Keywords and shapes |
|---|---|
| Reference | `$ref`: `string` naming an internal reference (N-SC-21); `$defs`, `definitions`: `schemas` |
| Object | `properties`: `schemas`; `required`: non-empty array of `string`; `additionalProperties`: `false` |
| Composition | `anyOf`: `schema[]`; `enum`, `const`: elements/values of `string`, `number`, `boolean`, or `null` only |
| String | `minLength`, `maxLength`: `integer>=0`; `pattern`: `string`; `format`: `string`, one of `date-time`, `time`, `date`, `duration`, `email`, `hostname`, `ipv4`, `ipv6`, `uuid` |
| Number | `multipleOf`: `number` greater than zero; `maximum`, `minimum`, `exclusiveMaximum`, `exclusiveMinimum`: `number` |
| Array | `items`: `schema`; `minItems`, `maxItems`: `integer>=0` |
| Annotation | `description`: `string` |
| Type | `type`: lowercase `type-name` or non-empty array of them, as in Table J |

Structural rules of Table O, each violation one loss:

1. The root must declare `type` as the single name `object`; a root that is
   an `anyOf` is also a violation (the root position, not the keyword).
2. Every object schema must carry `additionalProperties` with the value
   `false`. A missing member and a value other than `false` are both
   violations.
3. In every object schema, each name of `properties` must appear in
   `required` (one loss per missing name).

**N-SC-20 (Table A — Anthropic structured outputs and strict tool use).** A
checked site's members must all appear in this table with the listed shapes:

| Group | Keywords and shapes |
|---|---|
| Reference | `$ref`: `string` naming an internal reference (N-SC-21); `$defs`, `definitions`: `schemas` |
| Object | `properties`: `schemas`; `required`: non-empty array of `string`; `additionalProperties`: `false` |
| Composition | `anyOf`: `schema[]`; `allOf`: `schema[]` subject to rules 4 and 5 below; `enum`, `const`: elements/values of `string`, `number`, `boolean`, or `null` only |
| String | `pattern`: `string`; `format`: `string`, one of `date-time`, `time`, `date`, `duration`, `email`, `hostname`, `uri`, `ipv4`, `ipv6`, `uuid` |
| Array | `items`: `schema`; `minItems`: `integer>=0` whose numeric value is `0` or `1` (so `0.0` and `1.0` are accepted, and `-0` is `0`) |
| Annotation | `title`, `description`: `string`; `default`: `any` |
| Type | `type`: lowercase `type-name` or non-empty array of them, as in Table J |

Structural rules of Table A, each violation one loss:

1. Every object schema must carry `additionalProperties` with the value
   `false`, as in Table O rule 2.
2. No recursion: every subschema that lies on a reference cycle (N-SC-21)
   is a violation.
3. An `anyOf` must not share its subschema with a constraint keyword:
   `type`, `properties`, `additionalProperties`, `required`, `items`,
   `enum`, `const`, `multipleOf`, `maximum`, `minimum`,
   `exclusiveMaximum`, `exclusiveMinimum`, `maxLength`, `minLength`,
   `pattern`, `minItems`, `maxItems`, `allOf`, `oneOf`, `not`, `if`,
   `then`, `else`, and `$ref`. The annotations `title`, `description`,
   `default`, `$defs`, and `definitions` may share the subschema. The
   combination is one loss of this rule, reported at the anyOf member
   position; a constraint keyword outside the table is covered by this rule
   and is not reported a second time as an outside-table keyword.
4. Two `allOf` members whose declared `type` sets — the names a member's
   own `type` names, absent meaning unconstrained — are disjoint is a
   violation of `allOf` reported at the later member. Only directly
   declared types compare; a `$ref` is not followed. Each later member
   that is disjoint from at least one earlier member contributes one loss.
5. An `allOf` with two or more members, one of which directly carries
   `$ref`, `anyOf`, or `allOf`, is a violation of that keyword inside that
   member.
6. A `$ref` whose value does not begin with `#` is a violation on both
   tables.

**N-SC-21 (reference cycles).** A reference cycle is read from the site's
schema graph: an edge follows a `$ref` whose value is `#` or begins with
`#/`, resolved by pointer segments over the member names of `properties`,
`$defs`, and `definitions`, over the element indexes of `prefixItems`,
`anyOf`, `allOf`, and `oneOf`, through a single-schema `items` and an
object-valued `additionalProperties`; all other edges follow those same
container members. A `$ref` that cannot be resolved participates in no
cycle (Table A rule 6 covers external references on both tables).
`reachRequired(N)`
holds when N still lies on a directed cycle after the graph drops every
property edge that enters a non-required property; reference and container
edges are never dropped. In Table GJ, a subschema N whose `reachRequired(N)`
holds is a violation, and a cycle that uses a non-required property edge on
every closure can be unrolled and is allowed. Table A ignores
`reachRequired` and reports every subschema that lies on any reference
cycle; Table O checks no cycles. A cycle's members are reported once each,
at the pointer of each subschema on the cycle, with keyword `$ref`.

**N-SC-22 (host loss positions).** A host violation is reported at the
pointer of the offending member, as N-SC-11 does elsewhere, except:

- a missing `additionalProperties` member (Table O rule 2, Table A rule 1)
  is reported at the pointer of the object schema that lacks it;
- a name missing from `required` (Table O rule 3) is reported at
  `/properties/` followed by that name;
- a root violation (Table O rule 1) is reported at the root pointer;
- a Table A rule 3 loss is reported at the subschema's `anyOf` member
  position;
- a Table A rule 4 loss is reported at the pointer of the later `allOf`
  member;
- a Table A rule 5 loss is reported at the position of the keyword inside
  the member, `/allOf/` followed by the member index and the keyword name;
- a cycle member (N-SC-21, Table A rule 2, Table GJ cycle rule) is reported
  at the pointer of the subschema on the cycle, with keyword `$ref`.

Each loss at a subschema is emitted in the order of its schema members;
node-level structural losses follow them, checking Table A rule 3, then each
`allOf` member's rule 5 keywords followed by its rule 4 conflict, then the
missing `additionalProperties` check, then Table O missing `required` names
in property order, then the Table O root check. Cycle-member losses follow
the structural losses, and both precede the losses of its subschema
children. Table A rule 5 reports directly held `$ref`, `anyOf`, and
`allOf` keywords in their document order.

Unless a bullet above names another keyword, `Field` is the keyword of
the detail row: `type` for Table O rule 1, `additionalProperties` for
Table O rule 2 and Table A rule 1, `required` for Table O rule 3, `$ref`
for Table A rule 2 and cycle members, `anyOf` for Table A rule 3, `allOf`
for Table A rule 4, and the nested keyword for Table A rule 5.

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
| keyword outside the host table of N-SC-19 or N-SC-20 | `schema keyword "<keyword>" is not supported by the target host` |
| Table O rule 1 | `the schema root must declare type "object"` |
| Table O rule 2 / Table A rule 1, `additionalProperties` missing | `schema keyword "additionalProperties" must be set to false on objects` |
| Table O rule 3, name not in `required` | `every property of an object must be listed in "required"` |
| Table A rule 2 | `recursive schemas are not supported by the target host` |
| N-SC-21, Table GJ | `cyclic references are only supported in non-required properties` |
| Table A rule 3 | `schema keyword "anyOf" cannot be combined with constraint keywords` |
| Table A rule 4 | `schema keyword "allOf" cannot combine schemas with conflicting types` |
| Table A rule 5 | `schema keyword "allOf" cannot contain a member that directly holds "<keyword>"` |
| Table A rule 6, both tables | `schema keyword "$ref" must be an internal reference` |

Loss positions follow N-SC-22. A host value that is in the table but
outside a listed value domain — a `format` value, a Table A `minItems`
whose numeric value is not `0` or `1`, a Table O or Table A `enum` element
or `const` value that is not an allowed scalar, or an
`additionalProperties` other than `false` — uses the wrong-value-shape
text above.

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

**N-SC-14.** Strict-schema encoding verifies the schema language and, for a
`gemini` target whose source is not `gemini-schema`, the Table GJ cycle rule
of N-SC-21. When the caller enables
the host check (N-SC-18), it additionally verifies the published keyword
subsets of N-SC-19, N-SC-20, and the Table A cycle rule of N-SC-21 for the
gated sites. It does not verify, and MUST NOT be read as a promise of:

- restrictions on hosts without a public subset list, such as Interactions;
- uniqueness of `type`, `enum`, or `required` elements;
- complexity limits such as nesting, property counts, enum sizes, or
  grammar compilation;
- the contents of a `pattern` regular expression (backreferences,
  lookahead, word boundaries, and similar constructs remain the host's
  runtime judgment);
- whether a model enforces a constraint at all.

With the host check enabled and no loss, every restriction the two
providers publish for the gated hosts is satisfied by the schema as
written or as rewritten. Without the host check, a zero-loss strict
conversion means the schema is valid in the target's schema language and
was carried without loss, which does not mean the target accepts or
enforces it.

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

The host profile of N-SC-18 is a second strict-encoder option. In Go it is
`WithHostSchemaValidation`; in TypeScript a `hostSchemaValidation` option;
in Rust a `host_schema_validation` field of the strict encoding config; in
Python a `host_schema_validation` keyword argument of both strict entries;
in C++ a `host_schema_validation` field of the strict entry's options
struct. The face fixes the profile: the OpenAI faces select
`openai-strict`, Anthropic Messages selects `anthropic`. The option is off
by default; off, the strict encoders behave exactly as before this rule.
Gemini and Interactions have no host profile.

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
  support. A keyword that leaves a table is a breaking change. The same
  applies to the host tables of §5a and to the host profile option.
- The host check of N-SC-18 is off by default, so a call that does not
  select a profile gets no Table O or Table A check. The N-SC-21 cycle rule
  of Table GJ is part of the default `gemini` planning check, not the host
  option: a schema the Gemini face accepted before this rule can now be
  refused with one loss per subschema on a required-edge cycle.
