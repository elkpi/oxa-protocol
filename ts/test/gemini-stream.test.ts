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

test("Gemini stream decoder preflights usage before committing identity", () => {
  const decoder = new GeminiStreamDecoder();
  for (const raw of [
    '{"responseId":"r","modelVersion":"m","usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":-1}}',
    '{"responseId":"r","modelVersion":"m","usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":9223372036854775807,"thoughtsTokenCount":1}}',
  ])
    assert.throws(() => decoder.feedJSON(raw));
  assert.deepEqual(decoder.Losses(), []);
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}',
  );
  assert.equal(events[0]?.type, "message_start");
});

test("Gemini stream refusal keeps cumulative usage and usage losses", () => {
  const decoder = new GeminiStreamDecoder();
  decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"vendor":3}}',
  );
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"}}',
  );
  const delta = events.find((event) => event.type === "message_delta");
  assert.ok(delta?.type === "message_delta");
  assert.deepEqual(delta.usage, { input_tokens: 1n, output_tokens: 2n });
  assert.ok(
    decoder.Losses().some((loss) => loss.path === "usageMetadata.vendor"),
  );
  assert.ok(
    decoder.Losses().some((loss) => loss.path === "promptFeedback.blockReason"),
  );
});

test("Gemini stream encoder rejects total usage overflow", () => {
  const encoder = new GeminiStreamEncoder();
  encoder.Apply({ type: "message_start", id: "r", model: "m" });
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "end_turn",
        usage: {
          input_tokens: 9223372036854775807n,
          output_tokens: 1n,
        },
      }),
    { code: "stream-lifecycle" },
  );
});

test("Gemini stream rejects invalid refusal usage without committing state", () => {
  const decoder = new GeminiStreamDecoder();
  decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2}}',
  );
  assert.throws(() =>
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":-1}}',
    ),
  );
  assert.deepEqual(decoder.Losses(), []);
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"vendor":1}}',
  );
  const delta = events.find((event) => event.type === "message_delta");
  assert.ok(delta?.type === "message_delta");
  assert.deepEqual(delta.usage, { input_tokens: 3n, output_tokens: 4n });
  assert.equal(decoder.Losses().length, 2);
});

test("Gemini stream retries first chunk after non-usage error", () => {
  const decoder = new GeminiStreamDecoder();
  assert.throws(() =>
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{}]}}]}',
    ),
  );
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}',
  );
  assert.equal(events[0]?.type, "message_start");
});

test("Gemini stream rolls back a rejected refusal chunk", () => {
  const decoder = new GeminiStreamDecoder();
  assert.throws(() =>
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","promptFeedback":5,"usageMetadata":{"vendor":1}}',
    ),
  );
  assert.deepEqual(decoder.Losses(), []);
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}',
  );
  assert.equal(events[0]?.type, "message_start");
});

test("Gemini stream rolls back a rejected terminal chunk", () => {
  const decoder = new GeminiStreamDecoder();
  decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"hi"}]}}]}',
  );
  assert.throws(() =>
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"vendor":1}}',
    ),
  );
  assert.deepEqual(decoder.Losses(), []);
  decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3}}',
  );
  assert.deepEqual(decoder.Losses(), []);
});

test("Gemini stream restores call registry state after a rejected first chunk", () => {
  const decoder = new GeminiStreamDecoder();
  assert.throws(() =>
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c1","name":"f","args":{}}},{}]}}]}',
    ),
  );
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c1","name":"f","args":{}}}]},"finishReason":"STOP"}]}',
  );
  assert.equal(events[0]?.type, "message_start");
});

test("Gemini stream restores non-empty call state after a rejected terminal chunk", () => {
  const decoder = new GeminiStreamDecoder();
  decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c1","name":"f","args":{}}}]}}]}',
  );
  assert.throws(() =>
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c2","name":"g","args":{}}},{}]},"finishReason":"STOP"}]}',
    ),
  );
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c2","name":"g","args":{}}}]},"finishReason":"STOP"}]}',
  );
  const ids = events.flatMap((event) =>
    event.type === "content_block_start" && event.block.type === "tool_use"
      ? [event.block.id]
      : [],
  );
  assert.deepEqual(ids, ["c1", "c2"]);
});

test("Gemini stream classifies unsupported and unrecognized parts", () => {
  const media = new GeminiStreamDecoder();
  media.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"video/mp4","data":"QQ=="}}]},"finishReason":"STOP"}]}',
  );
  assert.deepEqual(
    media
      .Losses()
      .map((loss) => [loss.path, loss.field, loss.reason, loss.detail]),
    [
      [
        "candidates[0].content.parts[0]",
        "type",
        "unsupported-semantic",
        "Gemini part has no supported IR representation",
      ],
    ],
  );
  const server = new GeminiStreamDecoder();
  server.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"toolCall":{}}]},"finishReason":"STOP"}]}',
  );
  assert.deepEqual(
    server.Losses().map((loss) => [loss.path, loss.detail]),
    [
      [
        "candidates[0].content.parts[0]",
        "Gemini server tool history has no IR equivalent",
      ],
    ],
  );
  const unknown = new GeminiStreamDecoder();
  assert.throws(
    () =>
      unknown.feedJSON(
        '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"vendor":1}]}}]}',
      ),
    { code: "stream-lifecycle" },
  );
  assert.deepEqual(unknown.Losses(), []);
});

test("Gemini stream decoder validates retained candidate fields and rolls back", () => {
  const fields: readonly [string, RegExp][] = [
    ['"index":"0"', /candidates\[0\]\.index must be an integer/],
    [
      '"index":9223372036854775808',
      /candidates\[0\]\.index must be an integer/,
    ],
    ['"finishMessage":5', /candidates\[0\]\.finishMessage must be a string/],
    [
      '"continuationToken":[]',
      /candidates\[0\]\.continuationToken must be a string/,
    ],
    ['"avgLogprobs":"x"', /candidates\[0\]\.avgLogprobs must be a number/],
    ['"avgLogprobs":1e400', /candidates\[0\]\.avgLogprobs must be a number/],
    ['"tokenCount":1.5', /candidates\[0\]\.tokenCount must be an integer/],
    [
      '"tokenCount":9223372036854775808',
      /candidates\[0\]\.tokenCount must be an integer/,
    ],
  ];
  for (const [member, message] of fields) {
    const decoder = new GeminiStreamDecoder();
    assert.throws(
      () =>
        decoder.feedJSON(
          `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"ok"}]},${member}}]}`,
        ),
      message,
    );
    const events = decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP","finishMessage":null}]}',
    );
    assert.equal(events.at(-1)?.type, "message_done");
    assert.deepEqual(decoder.Losses(), []);
  }
});
