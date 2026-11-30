import test from "node:test";
import assert from "node:assert/strict";
import {
  decodeRequestJSON,
  encodeRequest,
} from "../src/anthropic/messages/nonstream.js";
import { encodeRequest as encodeCCRequest } from "../src/openai/chatcompletions/nonstream.js";
import { encodeRequest as encodeRERequest } from "../src/openai/responses/nonstream.js";
import { decodeRequest as decodeIRRequest } from "../src/ir/nonstream.js";

import { stringifyJson } from "../src/json/index.js";

test("preserves native tool declaration fidelity", () => {
  const definition = `{ "type" : "advisor_20260301", "name":"advisor", "model":"opus", "max_uses":2, "vendor":{"n":1e+03}, "cache_control":{"type":"ephemeral"} }`;
  const raw = `{"model":"m","max_tokens":32,"tools":[${definition}],"messages":[{"role":"user","content":"hi"}]}`;
  const decoded = decodeRequestJSON(raw);
  assert.equal(decoded.losses.length, 0);
  assert.equal(decoded.value.tools?.length, 1);
  const tool = decoded.value.tools![0]!;
  assert.equal(tool.type, "native");
  assert.equal(tool.name, "advisor");
  assert.equal(tool.source, "anthropic");
  assert.equal(tool.definition, definition);

  const encoded = encodeRequest(decoded.value);
  assert.equal(encoded.losses.length, 0);
  const toolStr = stringifyJson((encoded.value.tools as any[])[0]);
  assert.ok(toolStr.includes('"model":"opus"'));
  assert.ok(toolStr.includes('"max_uses":2'));
  assert.ok(toolStr.includes("1e+03"));
});

test("rejects malformed native and function tool declarations", () => {
  const invalid = [
    `{"name":"function"}`,
    `{"name":"function","input_schema":[]}`,
    `{"type":null,"name":"function","input_schema":{}}`,
    `{"type":7,"name":"function","input_schema":{}}`,
    `{"type":"advisor_20260301","name":""}`,
    `{"type":"advisor_20260301","name":7}`,
  ];
  for (const tool of invalid) {
    const raw = `{"model":"m","max_tokens":32,"tools":[${tool}],"messages":[{"role":"user","content":"hi"}]}`;
    assert.throws(() => decodeRequestJSON(raw));
  }
});

test("omits native tool choice without explicit tool_type across target protocols", () => {
  const raw = `{"model":"m","max_tokens":32,"tools":[{"type":"advisor_20260301","name":"advisor","model":"opus"}],"tool_choice":{"type":"tool","name":"advisor"},"messages":[{"role":"user","content":"hi"}]}`;
  const decoded = decodeRequestJSON(raw);
  const req = {
    ...decoded.value,
    tool_choice: { mode: "tool" as const, name: "advisor" },
  };

  const cc = encodeCCRequest(req);
  assert.equal(cc.value.tools, undefined);
  assert.equal(cc.value.tool_choice, undefined);
  assert.equal(cc.losses.length, 2);

  const re = encodeRERequest(req);
  assert.equal(re.value.tools, undefined);
  assert.equal(re.value.tool_choice, undefined);
  assert.equal(re.losses.length, 2);
});

test("rejects invalid native tool in IR decode", () => {
  const valid = {
    type: "native",
    name: "advisor",
    source: "anthropic",
    definition: '{"type":"advisor_20260301","name":"advisor"}',
  };
  const invalidIR = [
    { ...valid, source: "" },
    { ...valid, definition: '{"type":"advisor_20260301","name":"other"}' },
    { ...valid, definition: "[]" },
    { ...valid, input_schema: {} },
  ];
  for (const tool of invalidIR) {
    assert.throws(() =>
      decodeIRRequest({
        specVersion: "0.2.0",
        model: "m",
        messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
        tools: [tool as any],
      }),
    );
  }
});

test("keeps the JSON Schema for an explicit Anthropic custom label", () => {
  const schema = {
    type: "object",
    properties: { city: { type: "string" } },
    required: ["city"],
  };
  const raw = `{"model":"m","max_tokens":32,"tools":[{"type":"custom","name":"lookup","description":"Look up a city.","input_schema":${JSON.stringify(schema)}}],"messages":[{"role":"user","content":"hi"}]}`;
  const decoded = decodeRequestJSON(raw);
  assert.equal(decoded.losses.length, 0);
  const tool = decoded.value.tools![0]!;
  assert.notEqual(tool.type, "custom");
  assert.deepEqual(tool.input_schema, schema);

  const encoded = encodeRequest(decoded.value);
  assert.equal(encoded.losses.length, 0);
  const wireTool = (encoded.value.tools as any[])[0]!;
  assert.deepEqual(wireTool.input_schema, schema);
});

test("rejects native definitions whose identity contradicts the IR tool", () => {
  const raw = `{"model":"m","max_tokens":32,"tools":[{"type":"advisor_20260301","name":"advisor","model":"opus"}],"messages":[{"role":"user","content":"hi"}]}`;
  const decoded = decodeRequestJSON(raw);
  const nativeTool = decoded.value.tools![0]!;
  assert.equal(nativeTool.type, "native");
  const mismatched = {
    ...decoded.value,
    tools: [
      {
        type: "native" as const,
        name: nativeTool.name,
        source: nativeTool.source,
        definition: '{"type":"advisor_20260301","name":"other","model":"opus"}',
      },
    ],
  };
  assert.throws(() => encodeRequest(mismatched));

  const emptyObject = {
    ...decoded.value,
    tools: [
      {
        type: "native" as const,
        name: nativeTool.name,
        source: nativeTool.source,
        definition: "{}",
      },
    ],
  };
  assert.throws(() => encodeRequest(emptyObject));
});

const googleDefinition = `{"googleSearch":{}}`;
const advisorDefinition = `{"type":"advisor_20260301","name":"advisor"}`;

function decodeNativeTool(tool: Record<string, unknown>) {
  return decodeIRRequest({
    specVersion: "0.3.0",
    model: "m",
    messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
    tools: [{ type: "native", ...tool }],
  } as any);
}

test("accepts a google native tool member key and preserves its definition", () => {
  const spaced = `{"googleSearch" : {"timeRangeFilter":"PAST_HOUR"}}`;
  for (const definition of [
    googleDefinition,
    spaced,
    `{"googleSearch":null}`,
  ]) {
    const decoded = decodeNativeTool({
      name: "googleSearch",
      source: "google",
      definition,
    });
    assert.equal(decoded.tools?.length, 1);
    assert.equal(decoded.tools![0]!.definition, definition);
  }
});

test("rejects malformed google native tool identities", () => {
  const cases: Array<[string, Record<string, unknown>, string]> = [
    [
      "empty",
      { name: "googleSearch", definition: "{}" },
      "exactly one member key",
    ],
    [
      "two members",
      {
        name: "googleSearch",
        definition: `{"googleSearch":{},"codeExecution":{}}`,
      },
      "exactly one member key",
    ],
    [
      "function",
      { name: "function", definition: `{"function":{}}` },
      "exactly one member key",
    ],
    [
      "custom",
      { name: "custom", definition: `{"custom":{}}` },
      "exactly one member key",
    ],
    [
      "namespace",
      { name: "namespace", definition: `{"namespace":{}}` },
      "exactly one member key",
    ],
    [
      "toolbox",
      { name: "toolbox", definition: `{"toolbox":{}}` },
      "exactly one member key",
    ],
    [
      "type key",
      { name: "googleSearch", definition: `{"type":"googleSearch"}` },
      "exactly one member key",
    ],
    [
      "mismatched key",
      { name: "search", definition: googleDefinition },
      "key must match the tool name",
    ],
  ];
  for (const [label, tool, message] of cases) {
    assert.throws(
      () => decodeNativeTool({ source: "google", ...tool }),
      (error: unknown) => String(error).includes(message),
      label,
    );
  }
  const advisor = decodeNativeTool({
    name: "advisor",
    source: "anthropic",
    definition: advisorDefinition,
  });
  assert.equal(advisor.tools?.length, 1);
});

test("drops a google native tool when encoding Chat Completions", () => {
  const decoded = decodeNativeTool({
    name: "googleSearch",
    source: "google",
    definition: googleDefinition,
  });
  const cc = encodeCCRequest(decoded);
  assert.equal(cc.value.tools, undefined);
  assert.equal(cc.losses.length, 1);
  assert.equal(cc.losses[0]!.path, "tools[0]");
  assert.equal(cc.losses[0]!.field, "type");
  assert.equal(cc.losses[0]!.reason, "unsupported-semantic");
  assert.equal(
    cc.losses[0]!.detail,
    `native tool "googleSearch" from "google" cannot be represented by the target protocol`,
  );
});
