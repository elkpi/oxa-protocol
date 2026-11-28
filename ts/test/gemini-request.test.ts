import assert from "node:assert/strict";
import test from "node:test";
import { parseJson, type JsonObject } from "../src/json/index.js";
import { decodeRequest } from "../src/google/gemini/request.js";
import { encodeRequest } from "../src/google/gemini/encode.js";
import * as api from "../src/index.js";

test("package root exposes the Gemini converters", () => {
  assert.equal(typeof api.gemini.decodeRequestJSON, "function");
  assert.equal(typeof api.gemini.GeminiStreamDecoder, "function");
  assert.equal(typeof api.gemini.GeminiStreamEncoder, "function");
});

test("Gemini tool declarations preserve native values and function schemas", () => {
  const body = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"Go"}]}],"tools":[{"googleSearch":{ "ttl" : 1e+02 }},{"functionDeclarations":[{"name":"clock","parameters":{ "type" : "object" }}]}]}',
  ) as JsonObject;
  const result = decodeRequest(body);
  assert.deepEqual(result.value.tools?.[0], {
    type: "native",
    name: "googleSearch",
    source: "google",
    definition: '{"googleSearch":{ "ttl" : 1e+02 }}',
  });
  assert.equal(result.value.tools?.[1]?.name, "clock");
  if (result.value.tools?.[1]?.type !== "native")
    assert.equal(result.value.tools?.[1]?.native?.[0]?.value, '"parameters"');
});

test("Gemini text request maps system, signed content and model", () => {
  const wire = parseJson(
    '{"model":"gemini","systemInstruction":{"parts":[{"text":"Be brief."}]},"contents":[{"role":"user","parts":[{"text":"Hello","thoughtSignature":"s"}]}]}',
  ) as JsonObject;
  const result = decodeRequest(wire);
  assert.deepEqual(result.value, {
    model: "gemini",
    system: [{ type: "text", text: "Be brief." }],
    messages: [
      {
        role: "user",
        content: [{ type: "text", text: "Hello", signature: "s" }],
      },
    ],
  });
  assert.deepEqual(result.losses, []);
});

test("Gemini generation settings map to IR sampling parameters", () => {
  const body = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"Hello"}]}],"generationConfig":{"temperature":0.2,"topP":0.9,"maxOutputTokens":64,"stopSequences":["END"]}}',
  ) as JsonObject;
  assert.deepEqual(decodeRequest(body).value.params, {
    temperature: 0.2,
    top_p: 0.9,
    max_tokens: 64n,
    stop_sequences: ["END"],
  });
});

test("Gemini request audits unknown nested fields without dropping content", () => {
  const wire = parseJson(
    '{"systemInstruction":{"parts":[{"text":"rules","mystery":true}],"extra":false},"contents":[{"role":"user","parts":[{"text":"hi"}],"extra":true}],"generationConfig":{"seed":42,"thinkingConfig":{"extra":true}}}',
  ) as JsonObject;
  const result = decodeRequest(wire);
  assert.deepEqual(result.losses.map((loss) => loss.path).sort(), [
    "contents[0].extra",
    "generationConfig.seed",
    "generationConfig.thinkingConfig.extra",
    "systemInstruction.extra",
    "systemInstruction.parts[0].mystery",
  ]);
});

test("Gemini response format and logprob settings map to IR", () => {
  const schema = parseJson('{"type":"object"}') as JsonObject;
  const body = parseJson('{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseMimeType":"application/json","responseJsonSchema":{ "type" : "object" },"responseLogprobs":true,"logprobs":3}}') as JsonObject;
  const result = decodeRequest(body);
  assert.deepEqual(result.value.params, { response_format: { type: "json_schema", schema }, logprobs: true, top_logprobs: 3n });
  assert.deepEqual(result.value.native?.map((ann) => [ann.kind, ann.value]), [["response_json_schema", '{ "type" : "object" }']]);
});

test("Gemini response schema conflict is a structural error", () => {
  const body = parseJson('{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{},"responseJsonSchema":{}}}') as JsonObject;
  assert.throws(() => decodeRequest(body));
});

test("Gemini response mime types map per the spec table", () => {
  const base = '{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":%s}';
  assert.deepEqual(decodeRequest(parseJson(base.replace("%s", '{"responseMimeType":"application/json"}')) as JsonObject).value.params, { response_format: { type: "json_object" } });
  assert.deepEqual(decodeRequest(parseJson(base.replace("%s", '{"responseMimeType":"text/plain"}')) as JsonObject).value.params, { response_format: { type: "text" } });
  const enumResult = decodeRequest(parseJson(base.replace("%s", '{"responseMimeType":"text/x.enum"}')) as JsonObject);
  assert.deepEqual(enumResult.value.native?.[0], { source: "google", kind: "text_enum_mime", value: '"text/x.enum"' });
  const unknown = decodeRequest(parseJson(base.replace("%s", '{"responseMimeType":"text/csv"}')) as JsonObject);
  assert.deepEqual(unknown.losses, [{ path: "generationConfig.responseMimeType", field: "responseMimeType", reason: "unmapped-field", detail: "Gemini responseMimeType has no IR equivalent" }]);
});

test("Gemini encode maps logprobs, max effort and audit-only params", () => {
  const result = encodeRequest({ model: "m", messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }], params: { logprobs: true, top_logprobs: 3n, reasoning_effort: "max", verbosity: "low", stop_sequences: ["A"] }, metadata: { k: "v" } });
  assert.deepEqual(result.value.generationConfig, parseJson('{"responseLogprobs":true,"logprobs":3,"stopSequences":["A"],"thinkingConfig":{"thinkingLevel":"XHIGH"}}'));
  assert.deepEqual(result.losses.map((loss) => [loss.path, loss.reason]).sort(), [["metadata", "unmapped-field"], ["params.reasoning_effort", "degraded"], ["params.verbosity", "unmapped-field"]]);
});

test("Gemini encode keeps thinking_budget only without a level and bounds stop sequences", () => {
  const base = { model: "m", messages: [{ role: "user" as const, content: [{ type: "text" as const, text: "hi" }] }] };
  const withBudget = encodeRequest({ ...base, native: [{ source: "google", kind: "thinking_budget", value: "512" }] });
  assert.deepEqual((withBudget.value.generationConfig as JsonObject).thinkingConfig, parseJson('{"thinkingBudget":512}'));
  const besideLevel = encodeRequest({ ...base, params: { reasoning_effort: "high" }, native: [{ source: "google", kind: "thinking_budget", value: "512" }] });
  assert.deepEqual((besideLevel.value.generationConfig as JsonObject).thinkingConfig, { thinkingLevel: "HIGH" });
  assert.deepEqual(besideLevel.losses, [{ path: "params.reasoning_effort", field: "thinking_budget", reason: "unmapped-field", detail: "thinking budget has no field when a thinking level is set" }]);
  assert.throws(() => encodeRequest({ ...base, params: { stop_sequences: ["1", "2", "3", "4", "5", "6"] } }));
});

test("Gemini named function choice maps both ways", () => {
  const wire = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"Go"}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["f"]}}}',
  ) as JsonObject;
  const decoded = decodeRequest(wire);
  assert.deepEqual(decoded.value.tool_choice, { mode: "tool", name: "f" });
  assert.deepEqual(
    encodeRequest(decoded.value).value.toolConfig,
    wire.toolConfig,
  );
});

test("Gemini model option applies only when the body omits model", () => {
  const body = parseJson(
    '{"contents":[{"parts":[{"text":"hello"}]}]}',
  ) as JsonObject;
  assert.equal(
    decodeRequest(body, { requestModel: "chosen" }).value.model,
    "chosen",
  );
});

test("Gemini request rejects a missing role after the first content", () => {
  const body = parseJson(
    '{"contents":[{"parts":[{"text":"one"}]},{"parts":[{"text":"two"}]}]}',
  ) as JsonObject;
  assert.throws(() => decodeRequest(body));
});
