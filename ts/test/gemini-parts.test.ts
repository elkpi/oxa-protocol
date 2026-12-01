import assert from "node:assert/strict";
import test from "node:test";
import { parseJson, type JsonObject } from "../src/json/index.js";
import { CallRegistry } from "../src/google/gemini/call-registry.js";
import { decodePart } from "../src/google/gemini/parts.js";

const obj = (raw: string): JsonObject => parseJson(raw) as JsonObject;

test("Gemini signed text and thoughts map to their respective IR blocks", () => {
  const calls = new CallRegistry();
  assert.deepEqual(
    decodePart(
      obj('{"text":"hi","thoughtSignature":"s"}'),
      { contentIndex: 0, partIndex: 0 },
      calls,
    ).value,
    { type: "text", text: "hi", signature: "s" },
  );
  assert.deepEqual(
    decodePart(
      obj('{"text":"think","thought":true,"thoughtSignature":"t"}'),
      { contentIndex: 0, partIndex: 1 },
      calls,
    ).value,
    { type: "thinking", thinking: "think", signature: "t" },
  );
});

test("Gemini function calls preserve opaque args and pair a response", () => {
  const calls = new CallRegistry();
  const result = decodePart(
    obj(
      '{"functionCall":{"name":"f","args":{ "n" : 1e+02 }},"thoughtSignature":"s"}',
    ),
    { contentIndex: 1, partIndex: 2 },
    calls,
  );
  assert.deepEqual(result.value, {
    type: "tool_use",
    id: "gemini_call_1_2",
    name: "f",
    input: '{ "n" : 1e+02 }',
    signature: "s",
  });
  const response = decodePart(
    obj('{"functionResponse":{"name":"f","response":{"output":"ok"}}}'),
    { contentIndex: 2, partIndex: 0 },
    calls,
  );
  assert.equal(response.value?.type, "tool_result");
  if (response.value?.type === "tool_result") {
    assert.equal(response.value.tool_use_id, "gemini_call_1_2");
    assert.deepEqual(response.value.content, [{ type: "text", text: "ok" }]);
  }
});

test("Gemini function response parts preserve text and images", () => {
  const calls = new CallRegistry();
  calls.add("c", "f", "c");
  const result = decodePart(
    obj(
      '{"functionResponse":{"id":"c","name":"f","response":{"output":""},"parts":[{"text":"detail"},{"inlineData":{"mimeType":"image/png","data":"QQ=="}}]}}',
    ),
    { contentIndex: 1, partIndex: 0 },
    calls,
  );
  assert.equal(result.value?.type, "tool_result");
  if (result.value?.type === "tool_result")
    assert.deepEqual(result.value.content, [
      { type: "text", text: "detail" },
      { type: "image", media_type: "image/png", data: "QQ==" },
    ]);
});

test("Gemini image parts map to IR and unsupported audio is reported", () => {
  const calls = new CallRegistry();
  assert.deepEqual(
    decodePart(
      obj('{"inlineData":{"mimeType":"image/png","data":"QQ=="}}'),
      { contentIndex: 0, partIndex: 0 },
      calls,
    ).value,
    { type: "image", media_type: "image/png", data: "QQ==" },
  );
  const audio = decodePart(
    obj('{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}'),
    { contentIndex: 0, partIndex: 1 },
    calls,
  );
  assert.equal(audio.value, undefined);
  assert.deepEqual(
    audio.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [
      {
        path: "contents[0].parts[1]",
        field: "type",
        reason: "unsupported-semantic",
      },
    ],
  );
});
