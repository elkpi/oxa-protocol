import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import type { Response, Terminal, Usage } from "../src/ir/index.js";
import { encodeResponseWithTerminal as encodeChat } from "../src/openai/chatcompletions/index.js";
import { encodeResponseWithTerminal as encodeAnthropic } from "../src/anthropic/messages/index.js";
import { encodeResponseWithTerminal as encodeGemini } from "../src/google/gemini/index.js";
import { encodeResponseWithTerminal as encodeResponses } from "../src/openai/responses/index.js";

const completed: Terminal = { category: "completed", native: "completed" };

const irResponse = (usage: Usage): Response => ({
  id: "r",
  model: "m",
  content: [{ type: "text", text: "hi" }],
  stop_reason: "end_turn",
  usage,
});

const encoders = [
  ["chatcompletions", encodeChat],
  ["anthropic", encodeAnthropic],
  ["gemini", encodeGemini],
  ["responses", encodeResponses],
] as const;

for (const [name, encode] of encoders) {
  test(`${name} rejects negative usage on the explicit non-streaming entry`, () => {
    assert.throws(
      () =>
        encode(irResponse({ input_tokens: -1n, output_tokens: 0n }), completed),
      OxaError,
    );
  });
}

test("chatcompletions rejects a derived total beyond int64", () => {
  assert.throws(
    () =>
      encodeChat(
        irResponse({
          input_tokens: 9_223_372_036_854_775_807n,
          output_tokens: 1n,
        }),
        completed,
      ),
    OxaError,
  );
});
