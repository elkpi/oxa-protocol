import assert from "node:assert/strict";
import test from "node:test";

import {
  canonicalJson,
  parseJson,
  type JsonObject,
} from "../src/json/index.js";
import { OxaError } from "../src/error.js";
import * as ir from "../src/ir/index.js";
import * as anthropic from "../src/anthropic/messages/index.js";
import * as chatcompletions from "../src/openai/chatcompletions/index.js";
import * as gemini from "../src/google/gemini/index.js";
import * as interactions from "../src/google/interactions/index.js";
import * as responses from "../src/openai/responses/index.js";

const GEMINI = ir.SCHEMA_DIALECT_GEMINI_SCHEMA;
const JSON_SCHEMA = ir.SCHEMA_DIALECT_JSON_SCHEMA;
const GEMINI_JSON_SCHEMA = ir.SCHEMA_DIALECT_GEMINI_JSON_SCHEMA;

function schema(text: string): JsonObject {
  return parseJson(text) as JsonObject;
}

function plan(
  source: ir.SchemaDialect,
  text: string,
  target: ir.SchemaTarget,
): ir.SchemaPlan {
  return ir.planSchema(
    { path: "tools[0].input_schema", schema: schema(text), source },
    target,
  );
}

function issues(
  source: ir.SchemaDialect,
  text: string,
  target: ir.SchemaTarget,
): readonly ir.SchemaIssue[] {
  const result = plan(source, text, target);
  assert.equal(result.schema, undefined, "want a refusal");
  assert.equal(result.host, "", "a refusal selects no host");
  return result.issues;
}

const noEquivalent = (keyword: string): string =>
  `schema keyword "${keyword}" has no verified equivalent on the target schema dialect`;
const invalidValue = (keyword: string): string =>
  `schema keyword "${keyword}" has an invalid value`;
const notObject = (keyword: string): string =>
  `schema keyword "${keyword}" requires a JSON object schema`;

test("planSchema rewrites the Gemini dialect for a JSON Schema target", () => {
  const source = schema(`{
    "type": "OBJECT",
    "properties": {
      "city": {"type": "STRING", "minLength": "1"},
      "days": {"type": "INTEGER", "nullable": true},
      "maybe": {"type": "BOOLEAN", "nullable": false},
      "units": {"type": "STRING", "format": "enum", "enum": ["C", "F"]},
      "hours": {"type": "ARRAY", "items": {"type": "NUMBER"}, "maxItems": "24"},
      "ratio": {"type": "NUMBER", "minimum": 0.50, "maximum": 1.50}
    },
    "required": ["city"]
  }`);
  const before = canonicalJson(source);
  const result = ir.planSchema(
    { path: "tools[0].input_schema", schema: source, source: GEMINI },
    ir.SCHEMA_TARGET_JSON_SCHEMA,
  );
  assert.equal(
    canonicalJson(result.schema!),
    '{"type":"object","properties":{"city":{"type":"string","minLength":1},"days":{"type":["integer","null"]},"maybe":{"type":"boolean"},"units":{"type":"string","enum":["C","F"]},"hours":{"type":"array","items":{"type":"number"},"maxItems":24},"ratio":{"type":"number","minimum":0.50,"maximum":1.50}},"required":["city"]}',
  );
  assert.deepEqual(result.issues, []);
  assert.equal(result.host, JSON_SCHEMA);
  assert.equal(canonicalJson(source), before, "planSchema modified its input");
});

test("planSchema keeps the schema when no rule applies", () => {
  const source = schema(
    `{"type":"object","description":"already JSON Schema"}`,
  );
  const result = ir.planSchema(
    {
      path: "params.response_format.schema",
      schema: source,
      source: JSON_SCHEMA,
    },
    ir.SCHEMA_TARGET_JSON_SCHEMA,
  );
  assert.equal(result.schema, source);
  assert.equal(result.host, JSON_SCHEMA);
  assert.deepEqual(result.issues, []);
});

test("planSchema refuses an uppercase type from a JSON Schema source", () => {
  assert.deepEqual(
    issues(
      JSON_SCHEMA,
      `{"type":"object","properties":{"q":{"type":"STRING"}}}`,
      ir.SCHEMA_TARGET_JSON_SCHEMA,
    ),
    [
      {
        pointer: "/properties/q/type",
        keyword: "type",
        detail: invalidValue("type"),
      },
    ],
  );
});

test("planSchema refuses unverifiable Gemini keywords in document order", () => {
  const found = issues(
    GEMINI,
    `{"type":"OBJECT","properties":{"due":{"type":"STRING","propertyOrdering":["due"]},"note":{"type":"STRING","example":"x"},"size":{"type":"INTEGER","format":"int32"},"flag":{"type":"TYPE_UNSPECIFIED"},"odd":{"type":"STRING","x-vendor":1}},"example":{"a":1},"propertyOrdering":["due","note","size","flag","odd"]}`,
    ir.SCHEMA_TARGET_JSON_SCHEMA,
  );
  assert.deepEqual(found, [
    {
      pointer: "/example",
      keyword: "example",
      detail: noEquivalent("example"),
    },
    {
      pointer: "/propertyOrdering",
      keyword: "propertyOrdering",
      detail: noEquivalent("propertyOrdering"),
    },
    {
      pointer: "/properties/due/propertyOrdering",
      keyword: "propertyOrdering",
      detail: noEquivalent("propertyOrdering"),
    },
    {
      pointer: "/properties/note/example",
      keyword: "example",
      detail: noEquivalent("example"),
    },
    {
      pointer: "/properties/size/format",
      keyword: "format",
      detail: noEquivalent("format"),
    },
    {
      pointer: "/properties/flag/type",
      keyword: "type",
      detail: "schema type TYPE_UNSPECIFIED is not a usable type",
    },
    {
      pointer: "/properties/odd/x-vendor",
      keyword: "x-vendor",
      detail: noEquivalent("x-vendor"),
    },
  ]);
  assert.deepEqual(ir.schemaLoss("tools[1].input_schema", found[2]!), {
    path: "tools[1].input_schema/properties/due/propertyOrdering",
    field: "propertyOrdering",
    reason: "unsupported-semantic",
    detail: noEquivalent("propertyOrdering"),
  });
});

test("planSchema does not treat property names as keywords", () => {
  const result = plan(
    GEMINI,
    `{"type":"OBJECT","properties":{"type":{"type":"STRING"},"propertyOrdering":{"type":"STRING"},"example":{"type":"STRING"}},"required":["type"]}`,
    ir.SCHEMA_TARGET_JSON_SCHEMA,
  );
  assert.equal(
    canonicalJson(result.schema!),
    '{"type":"object","properties":{"type":{"type":"string"},"propertyOrdering":{"type":"string"},"example":{"type":"string"}},"required":["type"]}',
  );
  assert.deepEqual(result.issues, []);
});

test("planSchema refuses invalid values", () => {
  const nullableDetail = `schema keyword "nullable" requires a single sibling type`;
  const cases: readonly [
    string,
    ir.SchemaDialect,
    string,
    readonly [string, string, string],
  ][] = [
    [
      "fractional integer text",
      GEMINI,
      `{"type":"OBJECT","properties":{"a":{"type":"STRING","minLength":"1.5"}}}`,
      ["/properties/a/minLength", "minLength", invalidValue("minLength")],
    ],
    [
      "required not an array",
      GEMINI,
      `{"type":"OBJECT","required":"a"}`,
      ["/required", "required", invalidValue("required")],
    ],
    [
      "items is an array",
      GEMINI,
      `{"type":"ARRAY","items":[{"type":"STRING"}]}`,
      ["/items", "items", invalidValue("items")],
    ],
    [
      "boolean schema",
      GEMINI,
      `{"type":"ARRAY","items":true}`,
      ["/items", "items", notObject("items")],
    ],
    [
      "nullable without a type",
      GEMINI,
      `{"nullable":true}`,
      ["/nullable", "nullable", nullableDetail],
    ],
    [
      "nullable beside a type array",
      GEMINI,
      `{"type":["STRING","NULL"],"nullable":true}`,
      ["/nullable", "nullable", nullableDetail],
    ],
    [
      "nullable not a boolean",
      GEMINI,
      `{"type":"STRING","nullable":"yes"}`,
      ["/nullable", "nullable", invalidValue("nullable")],
    ],
    [
      "format without enum",
      GEMINI,
      `{"type":"STRING","format":"date"}`,
      ["/format", "format", noEquivalent("format")],
    ],
    [
      "unknown type name",
      GEMINI,
      `{"type":"MONEY"}`,
      ["/type", "type", invalidValue("type")],
    ],
    [
      "number bound as text",
      JSON_SCHEMA,
      `{"type":"object","properties":{"a":{"type":"integer","maximum":"10"}}}`,
      ["/properties/a/maximum", "maximum", invalidValue("maximum")],
    ],
    [
      "OpenAPI nullable from a JSON Schema source",
      JSON_SCHEMA,
      `{"type":"object","nullable":true}`,
      ["/nullable", "nullable", noEquivalent("nullable")],
    ],
    [
      "negative count",
      JSON_SCHEMA,
      `{"type":"array","minItems":-1}`,
      ["/minItems", "minItems", invalidValue("minItems")],
    ],
    [
      "empty required",
      JSON_SCHEMA,
      `{"type":"object","properties":{"a":{"type":"string"}},"required":[]}`,
      ["/required", "required", invalidValue("required")],
    ],
    [
      "nested property is a boolean",
      JSON_SCHEMA,
      `{"type":"object","properties":{"a":false}}`,
      ["/properties/a", "properties", notObject("properties")],
    ],
    [
      "oneOf element is a string",
      JSON_SCHEMA,
      `{"oneOf":["string"]}`,
      ["/oneOf/0", "oneOf", notObject("oneOf")],
    ],
    [
      "escaped property name in the pointer",
      GEMINI,
      `{"type":"STRING","properties":{"a/b~c":{"type":"STRING","example":1}}}`,
      ["/properties/a~1b~0c/example", "example", noEquivalent("example")],
    ],
  ];
  for (const [name, source, text, [pointer, keyword, detail]] of cases)
    assert.deepEqual(
      issues(source, text, ir.SCHEMA_TARGET_JSON_SCHEMA),
      [{ pointer, keyword, detail }],
      name,
    );
});

test("planSchema accepts the JSON Schema vocabulary", () => {
  const text = `{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"},"any":{"anyOf":[{"const":1},{"type":["string","null"]}]},"one":{"oneOf":[{"type":"string"},{"not":{"type":"number"}}]}},"if":{"type":"string"},"then":{"minLength":1},"else":{"multipleOf":0.5},"additionalProperties":false,"dependentRequired":{"q":["any"]},"prefixItems":[{"type":"string"}],"unevaluatedItems":{"type":"string"},"examples":[{"a":1}],"title":"t","$comment":"c"}`;
  const source = schema(text);
  const result = ir.planSchema(
    { path: "x", schema: source, source: JSON_SCHEMA },
    ir.SCHEMA_TARGET_JSON_SCHEMA,
  );
  assert.equal(result.schema, source);
  assert.deepEqual(result.issues, []);
});

test("planSchema keeps number tokens through a rewrite", () => {
  const result = plan(
    GEMINI,
    `{"type":"OBJECT","properties":{"big":{"type":"NUMBER","maximum":0.12345678901234567890123456789},"exp":{"type":"NUMBER","maximum":1e+09},"neg":{"type":"INTEGER","minimum":-0},"caf\\u00e9":{"type":"STRING"},"text":{"type":"STRING","description":"a \\"quoted\\" \\n escape"}}}`,
    ir.SCHEMA_TARGET_JSON_SCHEMA,
  );
  const out = canonicalJson(result.schema!);
  assert.deepEqual(result.issues, []);
  assert.ok(out.includes('"maximum":0.12345678901234567890123456789'), out);
  assert.ok(out.includes('"maximum":1e+09'), out);
  assert.ok(out.includes('"minimum":-0'), out);
  // A number token longer than binary precision cannot be compared through
  // JSON.parse: the token itself is the contract, and it was asserted above.
  assert.deepEqual(
    JSON.parse(out.replace(/0\.12345678901234567890123456789/, "0")),
    {
      type: "object",
      properties: {
        big: { type: "number", maximum: 0 },
        exp: { type: "number", maximum: 1e9 },
        neg: { type: "integer", minimum: -0 },
        café: { type: "string" },
        text: { type: "string", description: 'a "quoted" \n escape' },
      },
    },
  );
});

test("planSchema rejects nesting beyond the limit", () => {
  const nest = (wrappers: number): string =>
    `{"properties":{"a":`.repeat(wrappers) +
    `{"type":"object"}` +
    `}}`.repeat(wrappers);
  // Each wrapper adds two JSON levels (the root is level 1).
  assert.doesNotThrow(() =>
    plan(JSON_SCHEMA, nest(63), ir.SCHEMA_TARGET_JSON_SCHEMA),
  );
  assert.throws(
    () => plan(JSON_SCHEMA, nest(64), ir.SCHEMA_TARGET_JSON_SCHEMA),
    /nesting/,
  );
  assert.throws(
    () =>
      ir.planSchema(
        {
          path: "x",
          schema: "not an object" as unknown as JsonObject,
          source: JSON_SCHEMA,
        },
        ir.SCHEMA_TARGET_JSON_SCHEMA,
      ),
    /JSON object/,
  );
  assert.throws(
    () => plan(JSON_SCHEMA, `{}`, "unknown" as ir.SchemaTarget),
    /unsupported schema target/,
  );
});

test("planSchema keeps a Gemini source on its host", () => {
  const source = schema(
    `{"type":"OBJECT","propertyOrdering":["b","a"],"example":{"b":"x"}}`,
  );
  const result = ir.planSchema(
    { path: "x", schema: source, source: GEMINI },
    ir.SCHEMA_TARGET_GEMINI,
  );
  assert.equal(result.host, GEMINI);
  assert.equal(result.schema, source);
  assert.deepEqual(result.issues, []);
});

test("planSchema prefers the Gemini JSON Schema host", () => {
  const source = schema(
    `{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"},"opt":{"type":["string","null"]}},"additionalProperties":false}`,
  );
  const result = ir.planSchema(
    { path: "x", schema: source, source: JSON_SCHEMA },
    ir.SCHEMA_TARGET_GEMINI,
  );
  assert.equal(result.host, GEMINI_JSON_SCHEMA);
  assert.equal(result.schema, source);
});

test("planSchema falls back to the Gemini OpenAPI host with the type rewritten", () => {
  const result = plan(
    JSON_SCHEMA,
    `{"type":"object","properties":{"q":{"type":"string","minLength":1,"default":"x"},"n":{"type":"integer","minimum":0.50}},"minProperties":1}`,
    ir.SCHEMA_TARGET_GEMINI,
  );
  assert.equal(result.host, GEMINI);
  assert.equal(
    canonicalJson(result.schema!),
    '{"type":"OBJECT","properties":{"q":{"type":"STRING","minLength":1,"default":"x"},"n":{"type":"INTEGER","minimum":0.50}},"minProperties":1}',
  );
});

test("planSchema keeps an uppercase type on the OpenAPI host without repairing it", () => {
  const upper = schema(`{"type":"STRING"}`);
  const kept = ir.planSchema(
    { path: "x", schema: upper, source: JSON_SCHEMA },
    ir.SCHEMA_TARGET_GEMINI,
  );
  assert.equal(kept.host, GEMINI);
  assert.equal(kept.schema, upper);
  // R1 only rewrites an already-lowercase type name (spec/24 §6). A mixed-case
  // spelling is not a documented type name of either host and must be refused,
  // never repaired by inferring the dialect from its text.
  for (const spelled of [
    `"String"`,
    `"sTrInG"`,
    "5",
    "true",
    "null",
    "[]",
    "{}",
  ]) {
    const refused = plan(
      JSON_SCHEMA,
      `{"type":${spelled}}`,
      ir.SCHEMA_TARGET_GEMINI,
    );
    assert.equal(refused.schema, undefined, spelled);
    assert.deepEqual(
      refused.issues.map((i) => [i.pointer, i.keyword, i.detail]),
      [["/type", "type", invalidValue("type")]],
      spelled,
    );
  }
});

test("a type array reaches the OpenAPI host only when the JSON Schema host refuses", () => {
  // N-SC-9 step 2: the JSON Schema host takes the array, so it is written
  // verbatim and never checked against Table G.
  const accepted = plan(
    JSON_SCHEMA,
    `{"type":["string","null"]}`,
    ir.SCHEMA_TARGET_GEMINI,
  );
  assert.equal(accepted.host, GEMINI_JSON_SCHEMA);
  // `default` is a Table G keyword only, so the plan falls back to the OpenAPI
  // host, which takes one type name. The hosts share no violation, so the JSON
  // Schema host's is reported (spec/24 N-SC-9 step 4).
  const refused = plan(
    JSON_SCHEMA,
    `{"type":["string"],"default":1}`,
    ir.SCHEMA_TARGET_GEMINI,
  );
  assert.equal(refused.schema, undefined);
  assert.deepEqual(
    refused.issues.map((i) => [i.pointer, i.keyword]),
    [["/default", "default"]],
  );
});

test("planSchema refuses for the Gemini target", () => {
  const refSibling = `schema keyword "$ref" cannot be combined with sibling keywords`;
  const defsRoot = `schema keyword "$defs" is only allowed at the schema root`;
  const cases: readonly [string, string, readonly ir.SchemaIssue[]][] = [
    [
      "keyword in neither host",
      `{"type":"object","properties":{"q":{"const":"x","minLength":1}}}`,
      [
        {
          pointer: "/properties/q/const",
          keyword: "const",
          detail: noEquivalent("const"),
        },
      ],
    ],
    [
      "ref with a sibling",
      `{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q","description":"x"}}}`,
      [{ pointer: "/properties/q", keyword: "$ref", detail: refSibling }],
    ],
    [
      "enum with an object",
      `{"type":"object","properties":{"q":{"enum":[{"x":1}]}}}`,
      [
        {
          pointer: "/properties/q/enum",
          keyword: "enum",
          detail: invalidValue("enum"),
        },
      ],
    ],
    [
      "defs below the root",
      `{"type":"object","properties":{"p":{"$defs":{"a":{"type":"string"}},"type":"object"}}}`,
      [{ pointer: "/properties/p/$defs", keyword: "$defs", detail: defsRoot }],
    ],
    [
      "keyword in neither host at the root",
      `{"$comment":"x","type":"object"}`,
      [
        {
          pointer: "/$comment",
          keyword: "$comment",
          detail: noEquivalent("$comment"),
        },
      ],
    ],
    [
      "invalid in both hosts",
      `{"type":"object","required":"q"}`,
      [
        {
          pointer: "/required",
          keyword: "required",
          detail: invalidValue("required"),
        },
      ],
    ],
  ];
  for (const [name, text, want] of cases)
    assert.deepEqual(
      issues(JSON_SCHEMA, text, ir.SCHEMA_TARGET_GEMINI),
      want,
      name,
    );
});

const GEMINI_PARAMETERS = {
  source: "google",
  kind: "function_parameters",
  value: '"parameters"',
};

function tool(
  inputSchema: JsonObject,
  native?: readonly ir.NativeAnnotation[],
): ir.Tool {
  return {
    name: "plan",
    input_schema: inputSchema,
    ...(native ? { native } : {}),
  };
}

function request(options: {
  tools?: readonly ir.Tool[];
  responseFormat?: ir.ResponseFormat;
  native?: readonly ir.NativeAnnotation[];
}): ir.Request {
  return {
    model: "m",
    messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
    ...(options.tools ? { tools: options.tools } : {}),
    ...(options.responseFormat
      ? { params: { response_format: options.responseFormat } }
      : {}),
    ...(options.native ? { native: options.native } : {}),
  };
}

test("source dialect helpers read the Gemini annotations", () => {
  assert.equal(
    ir.toolSchemaDialect(tool(schema(`{}`), [GEMINI_PARAMETERS])),
    GEMINI,
  );
  assert.equal(
    ir.toolSchemaDialect(
      tool(schema(`{}`), [
        { ...GEMINI_PARAMETERS, value: '"parametersJsonSchema"' },
      ]),
    ),
    JSON_SCHEMA,
  );
  assert.equal(ir.toolSchemaDialect(tool(schema(`{}`))), JSON_SCHEMA);
  const format: ir.ResponseFormat = {
    type: "json_schema",
    schema: schema(`{"type":"OBJECT"}`),
  };
  const native = [
    { source: "google", kind: "response_schema", value: '"responseSchema"' },
  ];
  const sites = ir.requestSchemaSites(
    request({
      tools: [
        {
          type: "custom",
          name: "custom",
          format: { type: "grammar", syntax: "lark", definition: "x" },
        },
        tool(schema(`{"type":"OBJECT"}`), [GEMINI_PARAMETERS]),
      ],
      responseFormat: format,
      native,
    }),
  );
  assert.deepEqual(
    sites.map((site) => [site.path, site.source]),
    [
      ["tools[1].input_schema", GEMINI],
      ["params.response_format.schema", GEMINI],
    ],
  );
  assert.deepEqual(
    ir.requestSchemaSites(request({ responseFormat: { type: "json_object" } })),
    [],
  );
  assert.equal(
    ir.responseSchemaDialect(
      request({
        responseFormat: format,
        native: [
          { source: "google", kind: "response_json_schema", value: '"x"' },
        ],
      }),
    ),
    JSON_SCHEMA,
  );
});

test("validateSchemaFallbackName accepts only names the OpenAI faces carry", () => {
  for (const name of ["a", "Weather_Result-2", "x".repeat(64)])
    assert.doesNotThrow(() => ir.validateSchemaFallbackName(name), name);
  for (const name of ["", "a b", "a.b", "名字", "x".repeat(65), "a/b"])
    assert.throws(() => ir.validateSchemaFallbackName(name), OxaError, name);
});

const anonymous = (): ir.ResponseFormatJsonSchema => ({
  type: "json_schema",
  schema: schema(`{"type":"object"}`),
});

test("a successful strict encode maps the model once", () => {
  let maps = 0;
  const encoded = chatcompletions.encodeRequestStrictSchema(request({}), {
    modelMapper: () => `m-${++maps}`,
  });
  assert.equal(maps, 1);
  assert.equal(encoded.value?.model, "m-1");
});

test("a stale schema source fails before the Gemini plan rewrites it", () => {
  const wire = parseJson(
    '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseMimeType":"application/json","responseJsonSchema":{"type":"string","pattern":"^x$","title":"original"}}}',
  );
  const { value: decoded } = gemini.decodeRequestJSON(JSON.stringify(wire));
  // Edit the decoded schema in place so its retained source no longer matches.
  const schema = (decoded.params!.response_format as { schema: JsonObject })
    .schema;
  (schema as { title?: string }).title = "edited";
  assert.throws(
    () => gemini.encodeRequestStrictSchema(decoded),
    /no longer matches/,
  );
});

test("a stale schema source fails for a non-Gemini target too", () => {
  const wire = parseJson(
    '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseMimeType":"application/json","responseJsonSchema":{"type":"string","pattern":"^x$","title":"original"}}}',
  );
  const { value } = gemini.decodeRequestJSON(JSON.stringify(wire));
  const schema = (value.params!.response_format as { schema: JsonObject })
    .schema;
  (schema as { title?: string }).title = "edited";
  const named = {
    ...value,
    params: {
      ...value.params,
      response_format: { ...value.params!.response_format, name: "named" },
    },
  };
  for (const encode of [
    chatcompletions.encodeRequestStrictSchema,
    responses.encodeRequestStrictSchema,
    anthropic.encodeRequestStrictSchema,
  ])
    assert.throws(() => encode(named as never), /no longer matches/);
});

test("strict encoders refuse an anonymous format without a fallback name", () => {
  const cc = chatcompletions.encodeRequestStrictSchema(
    request({ responseFormat: anonymous() }),
  );
  assert.equal(cc.value, null);
  assert.deepEqual(
    cc.losses.map((loss) => [loss.path, loss.field, loss.reason]),
    [["params.response_format", "name", "unsupported-semantic"]],
  );
  const re = responses.encodeRequestStrictSchema(
    request({ responseFormat: anonymous() }),
  );
  assert.equal(re.value, null);
  assert.deepEqual(
    re.losses.map((loss) => [loss.path, loss.field, loss.reason]),
    [["params.response_format", "name", "unsupported-semantic"]],
  );
  // The default encoders keep their behavior.
  const legacy = chatcompletions.encodeRequest(
    request({ responseFormat: anonymous() }),
  );
  assert.equal((legacy.value as JsonObject).response_format, undefined);
  assert.equal(legacy.losses.length, 1);
});

test("strict encoders write an anonymous format under a fallback name", () => {
  const cc = chatcompletions.encodeRequestStrictSchema(
    request({ responseFormat: anonymous() }),
    {
      schemaFallbackName: "weather_result",
    },
  );
  assert.deepEqual((cc.value as JsonObject).response_format, {
    type: "json_schema",
    json_schema: { name: "weather_result", schema: { type: "object" } },
  });
  assert.deepEqual(cc.losses, []);
  const named: ir.ResponseFormatJsonSchema = {
    ...anonymous(),
    name: "own_name",
  };
  const kept = responses.encodeRequestStrictSchema(
    request({ responseFormat: named }),
    {
      schemaFallbackName: "fallback",
    },
  );
  assert.equal(named.name, "own_name");
  const text = (kept.value as JsonObject).text as JsonObject;
  assert.equal((text.format as JsonObject).name, "own_name");
});

test("strict encoders reject a malformed fallback name", () => {
  for (const name of ["not valid", "x/y", "名字", "x".repeat(65)])
    assert.throws(
      () =>
        chatcompletions.encodeRequestStrictSchema(
          request({ responseFormat: anonymous() }),
          { schemaFallbackName: name },
        ),
      OxaError,
      name,
    );
});

test("strict encoders rewrite Gemini schemas and refuse only refusals", () => {
  const refused = chatcompletions.encodeRequestStrictSchema(
    request({
      tools: [
        tool(
          schema(
            `{"type":"OBJECT","properties":{"due":{"type":"STRING"}},"propertyOrdering":["due"]}`,
          ),
          [GEMINI_PARAMETERS],
        ),
      ],
    }),
  );
  assert.equal(refused.value, null);
  assert.deepEqual(
    refused.losses.map((loss) => [
      loss.path,
      loss.field,
      loss.reason,
      loss.detail,
    ]),
    [
      [
        "tools[0].input_schema/propertyOrdering",
        "propertyOrdering",
        "unsupported-semantic",
        noEquivalent("propertyOrdering"),
      ],
    ],
  );

  const source = schema(
    `{"type":"OBJECT","properties":{"due":{"type":"STRING","nullable":true}}}`,
  );
  const encoded = responses.encodeRequestStrictSchema(
    request({ tools: [tool(source, [GEMINI_PARAMETERS])] }),
  );
  const wireTools = (encoded.value as JsonObject)
    .tools as readonly JsonObject[];
  assert.equal(wireTools.length, 1);
  assert.equal(
    canonicalJson(wireTools[0]!.parameters as JsonObject),
    '{"type":"object","properties":{"due":{"type":["string","null"]}}}',
  );
  assert.deepEqual(encoded.losses, []);
  assert.equal(
    canonicalJson(source),
    '{"type":"OBJECT","properties":{"due":{"type":"STRING","nullable":true}}}',
  );

  // No annotation: the IR contract calls the schema JSON Schema.
  assert.deepEqual(
    chatcompletions
      .encodeRequestStrictSchema(
        request({
          tools: [
            tool(
              schema(`{"type":"object","properties":{"q":{"type":"STRING"}}}`),
            ),
          ],
        }),
      )
      .losses.map((loss) => [loss.path, loss.detail]),
    [["tools[0].input_schema/properties/q/type", invalidValue("type")]],
  );
});

test("Gemini strict encode chooses a host per schema", () => {
  const refs = `{"$defs":{"q":{"type":"string"}},"type":"object","properties":{"q":{"$ref":"#/$defs/q"}}}`;
  const lengths = `{"type":"object","properties":{"q":{"type":"string","minLength":1,"default":"x"}}}`;
  const openapi = `{"type":"OBJECT","properties":{"q":{"type":"STRING"}},"propertyOrdering":["q"]}`;
  const encoded = gemini.encodeRequestStrictSchema(
    request({
      tools: [
        tool(schema(refs)),
        tool(schema(lengths)),
        tool(schema(openapi), [GEMINI_PARAMETERS]),
      ],
      responseFormat: {
        type: "json_schema",
        name: "answer",
        schema: schema(refs),
      },
    }),
  );
  const value = encoded.value as JsonObject;
  const declarations = (value.tools as readonly JsonObject[]).map(
    (item) => (item.functionDeclarations as readonly JsonObject[])[0]!,
  );
  assert.equal(
    canonicalJson(declarations[0]!.parametersJsonSchema as JsonObject),
    refs,
  );
  assert.equal(declarations[0]!.parameters, undefined);
  assert.equal(
    canonicalJson(declarations[1]!.parameters as JsonObject),
    '{"type":"OBJECT","properties":{"q":{"type":"STRING","minLength":1,"default":"x"}}}',
  );
  assert.equal(declarations[1]!.parametersJsonSchema, undefined);
  assert.equal(
    canonicalJson(declarations[2]!.parameters as JsonObject),
    openapi,
  );
  assert.equal(
    canonicalJson(
      (value.generationConfig as JsonObject).responseJsonSchema as JsonObject,
    ),
    refs,
  );
  assert.deepEqual(
    encoded.losses.map((loss) => [loss.path, loss.reason]),
    [["params.response_format.name", "unmapped-field"]],
  );
  assert.equal(
    canonicalJson(
      request({ tools: [tool(schema(lengths))] }).tools![0]!
        .input_schema as JsonObject,
    ),
    lengths,
  );

  const refused = gemini.encodeRequestStrictSchema(
    request({
      tools: [
        tool(schema(`{"type":"object","properties":{"q":{"const":"x"}}}`)),
      ],
    }),
  );
  assert.equal(refused.value, null);
  assert.deepEqual(
    refused.losses.map((loss) => [loss.path, loss.field, loss.reason]),
    [
      [
        "tools[0].input_schema/properties/q/const",
        "const",
        "unsupported-semantic",
      ],
    ],
  );
});

test("Anthropic and Interactions strict encodes rewrite Gemini schemas", () => {
  const geminiNative = [
    { source: "google", kind: "response_schema", value: '"responseSchema"' },
  ];
  const req = request({
    tools: [
      tool(
        schema(
          `{"type":"OBJECT","properties":{"due":{"type":"STRING","nullable":true}}}`,
        ),
        [GEMINI_PARAMETERS],
      ),
    ],
    responseFormat: {
      type: "json_schema",
      schema: schema(`{"type":"OBJECT","properties":{"q":{"type":"STRING"}}}`),
    },
    native: geminiNative,
  });
  const an = anthropic.encodeRequestStrictSchema(req);
  const anValue = an.value as JsonObject;
  assert.equal(
    canonicalJson(
      (anValue.tools as readonly JsonObject[])[0]!.input_schema as JsonObject,
    ),
    '{"type":"object","properties":{"due":{"type":["string","null"]}}}',
  );
  const format = anValue.output_config as JsonObject;
  assert.equal(
    canonicalJson(format.format as JsonObject),
    '{"type":"json_schema","schema":{"type":"object","properties":{"q":{"type":"string"}}}}',
  );
  const ix = interactions.encodeRequestStrictSchema(req);
  assert.notEqual(ix.value, null);
  assert.ok(
    canonicalJson(ix.value as JsonObject).includes(
      '"parameters":{"type":"object","properties":{"due":{"type":["string","null"]}}}',
    ),
  );
  assert.deepEqual(
    anthropic
      .encodeRequestStrictSchema(
        request({
          tools: [
            tool(schema(`{"type":"OBJECT","example":{"a":1}}`), [
              GEMINI_PARAMETERS,
            ]),
          ],
        }),
      )
      .losses.map((loss) => [loss.path, loss.field, loss.reason]),
    [["tools[0].input_schema/example", "example", "unsupported-semantic"]],
  );
  assert.equal(
    interactions.encodeRequestStrictSchema(
      request({
        tools: [
          tool(schema(`{"type":"OBJECT","propertyOrdering":["a"]}`), [
            GEMINI_PARAMETERS,
          ]),
        ],
      }),
    ).value,
    null,
  );
});

test("a rewrite keeps a __proto__ property", () => {
  const source = schema(
    '{"type":"OBJECT","properties":{"__proto__":{"type":"STRING"},"z":{"type":"NUMBER"}}}',
  );
  const result = ir.planSchema(
    { path: "tools[0].input_schema", schema: source, source: GEMINI },
    ir.SCHEMA_TARGET_JSON_SCHEMA,
  );
  assert.deepEqual(result.issues, []);
  const properties = (result.schema!.properties ?? {}) as JsonObject;
  assert.equal(Object.hasOwn(properties, "__proto__"), true);
  assert.deepEqual(Object.keys(properties), ["__proto__", "z"]);
});

// --- spec/24 §5a: host keyword subsets (N-SC-18..22) ---

function hostedIssues(
  text: string,
  target: ir.SchemaTarget,
  host: string,
): readonly ir.SchemaIssue[] {
  const plan = ir.planSchemaHosted(
    {
      path: "tools[0].input_schema",
      schema: schema(text),
      source: JSON_SCHEMA,
    },
    target,
    host as ir.SchemaHost,
  );
  return plan.issues;
}

const OPENAI = ir.SCHEMA_HOST_OPENAI_STRICT;
const ANTHROPIC_HOST = ir.SCHEMA_HOST_ANTHROPIC;

test("planSchema keeps its signature and matches the hosted variant off", () => {
  const site = {
    path: "tools[0].input_schema",
    schema: schema(
      `{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}`,
    ),
    source: JSON_SCHEMA,
  };
  const refused = ir.planSchemaHosted(
    site,
    ir.SCHEMA_TARGET_JSON_SCHEMA,
    OPENAI,
  );
  assert.deepEqual(refused.issues, [
    {
      pointer: "/properties/x/oneOf",
      keyword: "oneOf",
      detail: `schema keyword "oneOf" is not supported by the target host`,
    },
  ]);
  const off = ir.planSchemaHosted(site, ir.SCHEMA_TARGET_JSON_SCHEMA, "");
  const base = ir.planSchema(site, ir.SCHEMA_TARGET_JSON_SCHEMA);
  assert.equal(off.issues.length, 0);
  assert.equal(base.issues.length, 0);
  assert.deepEqual(off.schema, base.schema);
});

test("Table O structural rules and value domains (N-SC-19, N-SC-22)", () => {
  const cases: readonly (readonly [string, ir.SchemaIssue])[] = [
    [
      "root array",
      {
        pointer: "",
        keyword: "type",
        detail: `the schema root must declare type "object"`,
      },
    ],
    [
      "missing additionalProperties",
      {
        pointer: "",
        keyword: "additionalProperties",
        detail: `schema keyword "additionalProperties" must be set to false on objects`,
      },
    ],
    [
      "property not in required",
      {
        pointer: "/properties/b",
        keyword: "required",
        detail: `every property of an object must be listed in "required"`,
      },
    ],
    [
      "format outside the domain",
      {
        pointer: "/properties/w/format",
        keyword: "format",
        detail: `schema keyword "format" has an invalid value`,
      },
    ],
    [
      "annotation outside the table",
      {
        pointer: "/properties/a/title",
        keyword: "title",
        detail: `schema keyword "title" is not supported by the target host`,
      },
    ],
    [
      "vendor keyword outside both tables",
      {
        pointer: "/properties/a/x-vendor",
        keyword: "x-vendor",
        detail: noEquivalent("x-vendor"),
      },
    ],
    [
      "non-scalar enum",
      {
        pointer: "/properties/e/enum",
        keyword: "enum",
        detail: `schema keyword "enum" has an invalid value`,
      },
    ],
    [
      "non-scalar const",
      {
        pointer: "/properties/e/const",
        keyword: "const",
        detail: `schema keyword "const" has an invalid value`,
      },
    ],
    [
      "external ref",
      {
        pointer: "/properties/x/$ref",
        keyword: "$ref",
        detail: `schema keyword "$ref" must be an internal reference`,
      },
    ],
  ];
  const schemas: readonly string[] = [
    `{"type":"array","items":{"type":"string"}}`,
    `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`,
    `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a"],"additionalProperties":false}`,
    `{"type":"object","properties":{"w":{"type":"string","format":"int64"}},"required":["w"],"additionalProperties":false}`,
    `{"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false}`,
    `{"type":"object","properties":{"a":{"type":"string","x-vendor":1}},"required":["a"],"additionalProperties":false}`,
    `{"type":"object","properties":{"e":{"enum":["a",{}]}},"required":["e"],"additionalProperties":false}`,
    `{"type":"object","properties":{"e":{"const":{}}},"required":["e"],"additionalProperties":false}`,
    `{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}`,
  ];
  for (const [index, [name, want]] of cases.entries()) {
    const got = hostedIssues(
      schemas[index]!,
      ir.SCHEMA_TARGET_JSON_SCHEMA,
      OPENAI,
    );
    assert.deepEqual(got, [want], name);
  }
  const pass = hostedIssues(
    `{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"anyOf":[{"$ref":"#/$defs/node"},{"type":"null"}]}},"required":["value","next"],"additionalProperties":false}},"type":"object","properties":{"root":{"$ref":"#/$defs/node","description":"root"},"tags":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":5},"id":{"type":"string","format":"uuid","pattern":"^[a-f0-9-]+$"},"kind":{"const":"pii"}},"required":["root","tags","id","kind"],"additionalProperties":false}`,
    ir.SCHEMA_TARGET_JSON_SCHEMA,
    OPENAI,
  );
  assert.deepEqual(pass, []);
});

test("Table A value domains and structural rules (N-SC-20, N-SC-22)", () => {
  const cases: readonly (readonly [string, ir.SchemaIssue])[] = [
    [
      "anyOf beside type",
      {
        pointer: "/anyOf",
        keyword: "anyOf",
        detail: `schema keyword "anyOf" cannot be combined with constraint keywords`,
      },
    ],
    [
      "anyOf beside ref",
      {
        pointer: "/properties/x/anyOf",
        keyword: "anyOf",
        detail: `schema keyword "anyOf" cannot be combined with constraint keywords`,
      },
    ],
    [
      "allOf conflicting types",
      {
        pointer: "/properties/u/allOf/1",
        keyword: "allOf",
        detail: `schema keyword "allOf" cannot combine schemas with conflicting types`,
      },
    ],
    [
      "allOf member holding a ref",
      {
        pointer: "/properties/u/allOf/0/$ref",
        keyword: "$ref",
        detail: `schema keyword "allOf" cannot contain a member that directly holds "$ref"`,
      },
    ],
    [
      "minItems beyond one",
      {
        pointer: "/properties/i/minItems",
        keyword: "minItems",
        detail: `schema keyword "minItems" has an invalid value`,
      },
    ],
    [
      "numeric constraint",
      {
        pointer: "/properties/n/minimum",
        keyword: "minimum",
        detail: `schema keyword "minimum" is not supported by the target host`,
      },
    ],
    [
      "external ref",
      {
        pointer: "/properties/x/$ref",
        keyword: "$ref",
        detail: `schema keyword "$ref" must be an internal reference`,
      },
    ],
  ];
  const schemas: readonly string[] = [
    `{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false}`,
    `{"type":"object","properties":{"x":{"anyOf":[{"type":"string"}],"$ref":"#/$defs/a"}},"required":["x"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}}`,
    `{"type":"object","properties":{"u":{"allOf":[{"type":"string"},{"type":"number"}]}},"required":["u"],"additionalProperties":false}`,
    `{"type":"object","properties":{"u":{"allOf":[{"$ref":"#/definitions/x"},{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}]}},"required":["u"],"additionalProperties":false}`,
    `{"type":"object","properties":{"i":{"type":"array","items":{"type":"string"},"minItems":2}},"required":["i"],"additionalProperties":false}`,
    `{"type":"object","properties":{"n":{"type":"number","minimum":0}},"required":["n"],"additionalProperties":false}`,
    `{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false}`,
  ];
  for (const [index, [name, want]] of cases.entries()) {
    const got = hostedIssues(
      schemas[index]!,
      ir.SCHEMA_TARGET_JSON_SCHEMA,
      ANTHROPIC_HOST,
    );
    assert.deepEqual(got, [want], name);
  }
  const pass = hostedIssues(
    `{"type":"object","properties":{"c":{"const":"pii","description":"marker"},"n":{"type":"string","default":"n/a","title":"N"},"r":{"type":"string","pattern":"^re:","format":"uri"},"i":{"type":"array","items":{"type":"string"},"minItems":0.0},"j":{"type":"array","items":{"type":"string"},"minItems":1.0},"k":{"type":"array","items":{"type":"string"},"minItems":-0}},"required":["c","n","r","i","j","k"],"additionalProperties":false}`,
    ir.SCHEMA_TARGET_JSON_SCHEMA,
    ANTHROPIC_HOST,
  );
  assert.deepEqual(pass, []);
});

test("host checking runs after planning and sees the rewritten schema (N-SC-18)", () => {
  assert.deepEqual(
    hostedIssues(
      `{"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false,"x-vendor":1}`,
      ir.SCHEMA_TARGET_JSON_SCHEMA,
      OPENAI,
    ),
    [
      {
        pointer: "/x-vendor",
        keyword: "x-vendor",
        detail: noEquivalent("x-vendor"),
      },
    ],
  );
  assert.deepEqual(
    hostedIssues(
      `{"type":"object","properties":{"w":{"type":"string","format":5}},"required":["w"],"additionalProperties":false}`,
      ir.SCHEMA_TARGET_JSON_SCHEMA,
      OPENAI,
    ),
    [
      {
        pointer: "/properties/w/format",
        keyword: "format",
        detail: `schema keyword "format" has an invalid value`,
      },
    ],
  );
  const geminiSite = (text: string) => ({
    path: "tools[0].input_schema",
    schema: schema(text),
    source: GEMINI,
  });
  assert.deepEqual(
    ir.planSchemaHosted(
      geminiSite(
        `{"type":"OBJECT","properties":{"x":{"type":"ARRAY","items":{"type":"STRING"},"minItems":"2"}},"additionalProperties":false}`,
      ),
      ir.SCHEMA_TARGET_JSON_SCHEMA,
      ANTHROPIC_HOST,
    ).issues,
    [
      {
        pointer: "/properties/x/minItems",
        keyword: "minItems",
        detail: `schema keyword "minItems" has an invalid value`,
      },
    ],
  );
  assert.deepEqual(
    ir.planSchemaHosted(
      geminiSite(
        `{"type":"OBJECT","nullable":true,"properties":{"a":{"type":"STRING"}},"required":["a"],"additionalProperties":false}`,
      ),
      ir.SCHEMA_TARGET_JSON_SCHEMA,
      OPENAI,
    ).issues,
    [
      {
        pointer: "",
        keyword: "type",
        detail: `the schema root must declare type "object"`,
      },
    ],
  );
  assert.deepEqual(
    ir.planSchemaHosted(
      geminiSite(
        `{"type":"OBJECT","properties":{"u":{"allOf":[{"type":"STRING","nullable":true},{"type":"NULL"}]}},"required":["u"],"additionalProperties":false}`,
      ),
      ir.SCHEMA_TARGET_JSON_SCHEMA,
      ANTHROPIC_HOST,
    ).issues,
    [],
  );
});

test("host cycle losses keep pre-order document order (N-SC-11, N-SC-22)", () => {
  const text = `{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"},"z":{"type":"string","minLength":1}},"required":["start","z"],"additionalProperties":false}`;
  assert.deepEqual(
    hostedIssues(text, ir.SCHEMA_TARGET_JSON_SCHEMA, ANTHROPIC_HOST),
    [
      {
        pointer: "/$defs/node",
        keyword: "$ref",
        detail: "recursive schemas are not supported by the target host",
      },
      {
        pointer: "/$defs/node/properties/next",
        keyword: "$ref",
        detail: "recursive schemas are not supported by the target host",
      },
      {
        pointer: "/properties/z/minLength",
        keyword: "minLength",
        detail: `schema keyword "minLength" is not supported by the target host`,
      },
    ],
  );
});

test("Table A rule 5 reports nested composition keywords in document order", () => {
  const text = `{"type":"object","properties":{"u":{"allOf":[{"allOf":[{"type":"string"}],"$ref":"#/$defs/a"},{"type":"string"}]}},"required":["u"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}}`;
  assert.deepEqual(
    hostedIssues(text, ir.SCHEMA_TARGET_JSON_SCHEMA, ANTHROPIC_HOST),
    [
      {
        pointer: "/properties/u/allOf/0/allOf",
        keyword: "allOf",
        detail: `schema keyword "allOf" cannot contain a member that directly holds "allOf"`,
      },
      {
        pointer: "/properties/u/allOf/0/$ref",
        keyword: "$ref",
        detail: `schema keyword "allOf" cannot contain a member that directly holds "$ref"`,
      },
    ],
  );
});

test("Table A refuses every cycle member; the check-off stays clean (N-SC-20 rule 2)", () => {
  const text = `{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"],"additionalProperties":false}`;
  assert.deepEqual(
    hostedIssues(text, ir.SCHEMA_TARGET_JSON_SCHEMA, ANTHROPIC_HOST),
    [
      {
        pointer: "/$defs/node",
        keyword: "$ref",
        detail: "recursive schemas are not supported by the target host",
      },
      {
        pointer: "/$defs/node/properties/next",
        keyword: "$ref",
        detail: "recursive schemas are not supported by the target host",
      },
    ],
  );
  assert.deepEqual(hostedIssues(text, ir.SCHEMA_TARGET_JSON_SCHEMA, ""), []);
});

test("Table GJ refuses a required closure and accepts an optional one (N-SC-21)", () => {
  const required = hostedIssues(
    `{"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}`,
    ir.SCHEMA_TARGET_GEMINI,
    "",
  );
  assert.deepEqual(required, [
    {
      pointer: "/$defs/node",
      keyword: "$ref",
      detail: "cyclic references are only supported in non-required properties",
    },
    {
      pointer: "/$defs/node/properties/next",
      keyword: "$ref",
      detail: "cyclic references are only supported in non-required properties",
    },
  ]);
  const optional = ir.planSchemaHosted(
    {
      path: "tools[0].input_schema",
      schema: schema(
        `{"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"$ref":"#/$defs/node"}},"required":["value"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]}`,
      ),
      source: JSON_SCHEMA,
    },
    ir.SCHEMA_TARGET_GEMINI,
    "",
  );
  assert.equal(optional.host, GEMINI_JSON_SCHEMA);
  assert.deepEqual(optional.issues, []);
});

test("requestSiteHost gates by the strict flag; Anthropic format is unconditional (N-SC-18)", () => {
  const strict = { strict: true } as never;
  const tool = (strictFlag: boolean | undefined) => ({
    name: "g",
    ...(strictFlag === undefined ? {} : { strict: strictFlag }),
    input_schema: schema(
      `{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}`,
    ),
  });
  const chatcompletionsRefusal = chatcompletions.encodeRequestStrictSchema(
    {
      model: "m",
      messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
      tools: [tool(true)],
    } as never,
    { hostSchemaValidation: true },
  );
  assert.equal(chatcompletionsRefusal.value, null);
  assert.deepEqual(chatcompletionsRefusal.losses, [
    {
      path: "tools[0].input_schema/properties/x/oneOf",
      field: "oneOf",
      reason: "unsupported-semantic",
      detail: `schema keyword "oneOf" is not supported by the target host`,
    },
  ]);
  const gated = chatcompletions.encodeRequestStrictSchema(
    {
      model: "m",
      messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
      tools: [tool(undefined)],
    } as never,
    { hostSchemaValidation: true },
  );
  assert.notEqual(gated.value, null);
  assert.deepEqual(gated.losses, []);
  const anthropicRefusal = anthropic.encodeRequestStrictSchema(
    {
      model: "m",
      messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
      params: {
        response_format: {
          type: "json_schema",
          schema: schema(
            `{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false}`,
          ),
        },
      },
    } as never,
    { hostSchemaValidation: true },
  );
  assert.equal(anthropicRefusal.value, null);
  assert.deepEqual(anthropicRefusal.losses, [
    {
      path: "params.response_format.schema/anyOf",
      field: "anyOf",
      reason: "unsupported-semantic",
      detail: `schema keyword "anyOf" cannot be combined with constraint keywords`,
    },
  ]);
  const anthropicGated = anthropic.encodeRequestStrictSchema(
    {
      model: "m",
      messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
      tools: [tool(undefined)],
      params: { max_tokens: { kind: "number", token: "64", isInteger: true } },
    } as never,
    { hostSchemaValidation: true },
  );
  assert.notEqual(anthropicGated.value, null);
  assert.deepEqual(anthropicGated.losses, []);
  void strict;
});
