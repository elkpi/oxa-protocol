import assert from "node:assert/strict";
import test from "node:test";
import { parseJson, type JsonObject } from "../src/json/index.js";
import { decodeResponse } from "../src/google/gemini/response.js";

test("Gemini response retains thinking, text signature, and thought usage", () => {
  const wire = parseJson(
    '{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"think","thought":true},{"text":"answer"},{"text":"","thoughtSignature":"sig"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":7,"cachedContentTokenCount":2,"totalTokenCount":22}}',
  ) as JsonObject;
  const result = decodeResponse(wire);
  assert.deepEqual(result.value, {
    id: "r",
    model: "m",
    content: [
      { type: "thinking", thinking: "think" },
      { type: "text", text: "answer", signature: "sig" },
    ],
    stop_reason: "end_turn",
    usage: {
      input_tokens: 10n,
      output_tokens: 12n,
      input_tokens_details: { cached_tokens: 2n },
      output_tokens_details: { reasoning_tokens: 7n },
    },
  });
  assert.deepEqual(result.losses, []);
});

test("Gemini response audits unknown envelope fields", () => {
  const wire = parseJson(
    '{"responseId":"r","modelVersion":"m","modelStatus":"ok","candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}',
  ) as JsonObject;
  const result = decodeResponse(wire);
  assert.deepEqual(result.losses, [
    {
      path: "modelStatus",
      field: "modelStatus",
      reason: "unmapped-field",
      detail: "Gemini modelStatus has no IR equivalent",
    },
  ]);
  const blocked = decodeResponse(
    parseJson(
      '{"promptFeedback":{"blockReason":"SAFETY","filter":true}}',
    ) as JsonObject,
  );
  assert.deepEqual(
    blocked.losses.map((loss) => loss.path).sort(),
    ["promptFeedback.blockReason", "promptFeedback.filter"].sort(),
  );
});

test("Gemini extra candidates report one loss while keeping candidate zero", () => {
  const wire = parseJson(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"},{"finishReason":"STOP"}]}',
  ) as JsonObject;
  const result = decodeResponse(wire);
  assert.deepEqual(
    result.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [{ path: "candidates[1]", field: "type", reason: "unsupported-semantic" }],
  );
});

test("Gemini candidate field types and int64 ranges are structural errors", () => {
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
  for (const [member, message] of fields)
    assert.throws(
      () =>
        decodeResponse(
          parseJson(
            `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP",${member}}]}`,
          ) as JsonObject,
        ),
      message,
    );
  const nulls = decodeResponse(
    parseJson(
      '{"candidates":[{"index":null,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP","finishMessage":null,"continuationToken":null,"avgLogprobs":null,"tokenCount":null}]}',
    ) as JsonObject,
  );
  assert.deepEqual(nulls.losses, []);
});
