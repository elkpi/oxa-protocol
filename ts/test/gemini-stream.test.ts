import assert from "node:assert/strict";
import test from "node:test";
import { GeminiStreamEncoder } from "../src/google/gemini/streamout.js";
import { GeminiStreamDecoder } from "../src/google/gemini/streamin.js";
import { parseJson, type JsonObject } from "../src/json/index.js";
import { jsonText, stringifyJson } from "../src/json/index.js";

test("Gemini stream reports an unowned signature", () => {
  const decoder = new GeminiStreamDecoder();
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"","thoughtSignature":"sig"}]},"finishReason":"STOP"}]}',
  );
  assert.equal(
    events.some((event) => event.type === "content_block_start"),
    false,
  );
  assert.deepEqual(
    decoder.Losses().map((loss) => [loss.field, loss.reason]),
    [["thoughtSignature", "unsupported-semantic"]],
  );
});

test("Gemini stream reports each unsupported preview call once", () => {
  const decoder = new GeminiStreamDecoder();
  decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"a","name":"f","partialArgs":[]}},{"functionCall":{"id":"b","name":"g","partialArgs":[]}}]},"finishReason":"STOP"}]}',
  );
  assert.deepEqual(
    decoder.Losses().map((loss) => loss.path),
    ["candidates[0].content.parts[0]", "candidates[0].content.parts[1]"],
  );
});

test("Gemini stream suppresses unsupported call continuations", () => {
  const d = new GeminiStreamDecoder();
  d.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","partialArgs":[],"willContinue":true}}]}}]}',
  );
  const events = d.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{"x":1}}}]},"finishReason":"STOP"}]}',
  );
  assert.equal(
    events.some(
      (e) => e.type === "content_block_start" && e.block.type === "tool_use",
    ),
    false,
  );
  assert.equal(d.Losses().length, 1);
});

test("Gemini stream assigns distinct synthetic call IDs across chunks", () => {
  const d = new GeminiStreamDecoder();
  d.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"a","args":{}}}]}}]}',
  );
  const events = d.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"b","args":{}}}]},"finishReason":"STOP"}]}',
  );
  const ids = events.flatMap((e) =>
    e.type === "content_block_start" && e.block.type === "tool_use"
      ? [e.block.id]
      : [],
  );
  assert.equal(ids.length, 2);
  assert.equal(new Set(ids).size, 2);
});

test("Gemini stream JSON entry preserves raw function arguments", () => {
  const decoder = new GeminiStreamDecoder();
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":{ "x":1e+02 }}}]},"finishReason":"STOP"}]}',
  );
  const start = events.find((event) => event.type === "content_block_start");
  assert.equal(
    start?.type === "content_block_start" && start.block.type === "tool_use"
      ? start.block.input
      : undefined,
    '{ "x":1e+02 }',
  );
});

test("Gemini stream decoder reports repeated usage losses once", () => {
  const decoder = new GeminiStreamDecoder();
  decoder.Feed(
    parseJson(
      '{"responseId":"r","modelVersion":"m","usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"toolUsePromptTokenCount":1}}',
    ) as JsonObject,
  );
  decoder.Feed(
    parseJson(
      '{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"toolUsePromptTokenCount":2}}',
    ) as JsonObject,
  );
  decoder.Flush();
  assert.equal(
    decoder.Losses().filter((loss) => loss.field === "toolUsePromptTokenCount")
      .length,
    1,
  );
});

test("Gemini stream decoder rejects flush before a finish reason", () => {
  const decoder = new GeminiStreamDecoder();
  decoder.Feed(
    parseJson(
      '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}]}',
    ) as JsonObject,
  );
  assert.throws(() => decoder.Flush());
});

test("Gemini stream encoder buffers tool arguments and preserves their raw text", () => {
  const e = new GeminiStreamEncoder();
  e.Apply({ type: "message_start", id: "r", model: "m" });
  e.Apply({
    type: "content_block_start",
    index: 0,
    block: {
      type: "tool_use",
      id: "call1",
      name: "f",
      input: jsonText('{ "x":1e+02 }'),
      signature: "sig",
    },
  });
  e.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "input_json_delta", partial_json: jsonText('{ "x":') },
  });
  e.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "input_json_delta", partial_json: jsonText("1e+02 }") },
  });
  const result = e.Apply({ type: "content_block_stop", index: 0 });
  assert.equal(result.value.length, 1);
  assert.ok(stringifyJson(result.value[0]!).includes('{ "x":1e+02 }'));
  assert.deepEqual(result.losses, []);
});

test("Gemini stream encoder rejects terminal event with an open block", () => {
  const e = new GeminiStreamEncoder();
  e.Apply({ type: "message_start", id: "r", model: "m" });
  e.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "text", text: "" },
  });
  assert.throws(() =>
    e.Apply({
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: 0n, output_tokens: 0n },
    }),
  );
});
