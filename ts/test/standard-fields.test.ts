import assert from "node:assert/strict";
import test from "node:test";

import {
  anthropic,
  chatcompletions,
  gemini,
  interactions,
  ir,
  jev,
  responses,
} from "../src/index.js";
import { OxaError } from "../src/error.js";
import { parseJson } from "../src/json/index.js";

const validUsage = { input_tokens: 1n, output_tokens: 1n };
const textBlock = { type: "text" as const, text: '{"a":1}' };
const invalidPhase = { type: "text" as const, text: "x", phase: "vendor" };
const invalidRefusalPhase = {
  type: "refusal" as const,
  refusal: "no",
  phase: "vendor",
};
const invalidKind = {
  type: "thinking" as const,
  thinking: "x",
  kind: "vendor",
};

function responseWith(content: unknown, usage: unknown = validUsage): never {
  return {
    id: "r",
    model: "m",
    stop_reason: "end_turn",
    content: [content],
    usage,
  } as never;
}

test("IR JSON rejects invalid standard fields and usage shapes", () => {
  assert.throws(
    () =>
      ir.decodeRequest(
        parseJson(
          '{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"text","text":"x","phase":"vendor"}]}]}',
        ),
      ),
    OxaError,
  );
  assert.throws(
    () =>
      ir.decodeResponse(
        parseJson(
          '{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"thinking","thinking":"x","kind":"vendor"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}',
        ),
      ),
    OxaError,
  );
  assert.throws(
    () =>
      ir.decodeResponse(
        parseJson(
          '{"specVersion":"0.3.0","id":"r","model":"m","content":[],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0,"input_tokens_details":{}}}',
        ),
      ),
    OxaError,
  );
  assert.throws(
    () =>
      ir.validateUsage({
        input_tokens: 1n,
        output_tokens: 1n,
        output_tokens_details: {},
      } as never),
    OxaError,
  );
});

test("face encoders reject invalid phase, kind, and usage shapes", () => {
  const encodeResponse: readonly [string, (response: never) => unknown][] = [
    ["chatcompletions", (response) => chatcompletions.encodeResponse(response)],
    ["anthropic", (response) => anthropic.encodeResponse(response)],
    ["gemini", (response) => gemini.encodeResponse(response)],
    ["interactions", (response) => interactions.encodeResponse(response)],
    ["responses", (response) => responses.encodeResponse(response)],
    ["jev", (response) => jev.encodeResponse(response)],
  ];
  for (const [name, encode] of encodeResponse) {
    for (const [label, block] of [
      ["phase", invalidPhase],
      ["refusal phase", invalidRefusalPhase],
      ["kind", invalidKind],
    ] as const) {
      assert.throws(
        () => encode(responseWith(block)),
        OxaError,
        `${name}/${label}`,
      );
    }
    for (const [label, usage] of [
      [
        "missing cached",
        {
          input_tokens: 1n,
          output_tokens: 1n,
          input_tokens_details: {
            cache_write_tokens_details: { ttl_30m_tokens: 1n },
          },
        },
      ],
      [
        "negative cached",
        {
          input_tokens: 1n,
          output_tokens: 1n,
          input_tokens_details: { cached_tokens: -1n },
        },
      ],
    ] as const) {
      assert.throws(
        () => encode(responseWith(textBlock, usage)),
        OxaError,
        `${name}/${label}`,
      );
    }
  }
});

test("Chat Completions maps cache_write_tokens and reports details loss", () => {
  const encoded = chatcompletions.encodeResponse(
    responseWith(textBlock, {
      input_tokens: 10n,
      output_tokens: 2n,
      input_tokens_details: {
        cached_tokens: 4n,
        cache_write_tokens: 3n,
        cache_write_tokens_details: { ttl_30m_tokens: 1n },
      },
    }),
  );
  assert.deepEqual(
    encoded.losses.map((loss) => [loss.path, loss.field, loss.reason]),
    [
      [
        "usage.input_tokens_details.cache_write_tokens_details",
        "cache_write_tokens_details",
        "unmapped-field",
      ],
    ],
  );
});

test("Responses request phase carriers follow empty and no-carrier rules", () => {
  const decoded = responses.decodeRequest({
    model: "m",
    input: [
      { type: "message", role: "user", phase: "commentary", content: [] },
      {
        type: "message",
        role: "user",
        phase: "final_answer",
        content: [
          { type: "input_image", image_url: "https://example.test/i.jpg" },
        ],
      },
    ],
  } as never);
  assert.equal(decoded.losses.length, 1);
  assert.equal(decoded.losses[0]?.path, "input[1].phase");
  assert.equal(decoded.losses[0]?.reason, "unmapped-field");
  const first = decoded.value.messages[0]?.content[0];
  assert.equal(first?.type, "text");
  if (first?.type === "text") assert.equal(first.phase, "commentary");
});

test("empty phase and kind values are treated as absent", () => {
  const phaseResponse = {
    id: "r",
    model: "m",
    stop_reason: "end_turn",
    content: [
      { type: "text", text: "a", phase: "" },
      { type: "text", text: "b" },
    ],
    usage: validUsage,
  } as never;
  const chat = chatcompletions.encodeResponse(phaseResponse);
  assert.deepEqual(chat.losses, []);
  const encoded = responses.encodeResponse(phaseResponse);
  assert.deepEqual(encoded.losses, []);
  const output = encoded.value.output as readonly Record<string, unknown>[];
  assert.equal(output.length, 1);
  assert.equal(Object.hasOwn(output[0]!, "phase"), false);
  const irDocument = ir.encodeResponse(phaseResponse) as {
    content: readonly Record<string, unknown>[];
  };
  assert.equal(Object.hasOwn(irDocument.content[0]!, "phase"), false);

  const thinkingResponse = responseWith({
    type: "thinking",
    thinking: "t",
    kind: "",
  });
  const chatThinking = chatcompletions.encodeResponse(thinkingResponse);
  assert.deepEqual(chatThinking.losses, []);
  const irThinking = ir.encodeResponse(thinkingResponse) as {
    content: readonly Record<string, unknown>[];
  };
  assert.equal(Object.hasOwn(irThinking.content[0]!, "kind"), false);
});
