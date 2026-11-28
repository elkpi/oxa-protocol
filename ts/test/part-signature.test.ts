import assert from "node:assert/strict";
import test from "node:test";
import {
  assertEventSequence,
  decodeEventStream,
  decodeRequest,
  encodeEventStream,
  encodeRequest,
  type Event,
} from "../src/ir/index.js";
import { parseJson } from "../src/json/index.js";
import { ChatCompletionsStreamEncoder } from "../src/openai/chatcompletions/index.js";
import { ResponsesStreamEncoder } from "../src/openai/responses/index.js";

for (const [name, Encoder] of [
  ["Chat Completions", ChatCompletionsStreamEncoder],
  ["Responses", ResponsesStreamEncoder],
] as const) {
  for (const startSigned of [false, true]) {
    test(`${name} reports a thinking signature at the first carrier's event ordinal (start signed: ${startSigned})`, () => {
      const encoder = new Encoder();
      const events: Event[] = [
        { type: "message_start", id: "r", model: "m" },
        {
          type: "content_block_start",
          index: 0,
          block: {
            type: "thinking",
            thinking: "",
            ...(startSigned ? { signature: "start" } : {}),
          },
        },
        {
          type: "content_block_delta",
          index: 0,
          delta: { type: "thinking_delta", text: "think" },
        },
        {
          type: "content_block_delta",
          index: 0,
          delta: { type: "signature_delta", signature: "end" },
        },
        { type: "content_block_stop", index: 0 },
        {
          type: "message_delta",
          stop_reason: "end_turn",
          usage: { input_tokens: 0n, output_tokens: 0n },
        },
        { type: "message_done" },
      ];
      const losses = events.flatMap((event) => encoder.Apply(event).losses);
      assert.equal(losses.length, 1);
      assert.equal(
        losses[0]?.path,
        startSigned ? "events[1].block" : "events[3].delta",
      );
      assert.equal(losses[0]?.field, "signature");
      assert.equal(losses[0]?.reason, "unmapped-field");
      if (name === "Responses" && !startSigned)
        assert.equal(
          losses[0]?.detail,
          "Responses carries no signature delta in streaming reasoning",
        );
    });
  }
}

test("rejects an empty part-level signature", () => {
  const source = parseJson(
    '{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi","signature":""}]}]}',
  );
  assert.throws(() => decodeRequest(source));
});

test("request preserves signatures on text and tool calls", () => {
  const source = parseJson(
    '{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]},{"role":"assistant","content":[{"type":"text","text":"checking","signature":"text-sig"},{"type":"tool_use","id":"c","name":"f","input":"{}","signature":"call-sig"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","content":[]}]}]}',
  );
  assert.deepEqual(encodeRequest(decodeRequest(source)), source);
});

test("event stream preserves a signature on its start block", () => {
  const source = parseJson(
    '{"specVersion":"0.3.0","events":[{"type":"message_start","id":"id","model":"m"},{"type":"content_block_start","index":0,"block":{"type":"text","text":"","signature":"sig"}},{"type":"content_block_stop","index":0},{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},{"type":"message_done"}]}',
  );
  assert.deepEqual(encodeEventStream(decodeEventStream(source)), source);
});

test("text and tool calls accept a final signature delta only", () => {
  const start = { type: "message_start", id: "id", model: "m" } as const;
  const end = [
    { type: "content_block_stop", index: 0 },
    {
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: 0n, output_tokens: 0n },
    },
    { type: "message_done" },
  ] as const;
  const sig = {
    type: "content_block_delta",
    index: 0,
    delta: { type: "signature_delta", signature: "sig" },
  } as const;
  const text = {
    type: "content_block_start",
    index: 0,
    block: { type: "text", text: "" },
  } as const;
  const tool = {
    type: "content_block_start",
    index: 0,
    block: { type: "tool_use", id: "c", name: "f", input: "{}" },
  } as const;
  const delta = {
    type: "content_block_delta",
    index: 0,
    delta: { type: "text_delta", text: "hi" },
  } as const;
  const input = {
    type: "content_block_delta",
    index: 0,
    delta: { type: "input_json_delta", partial_json: "{}" },
  } as const;
  for (const block of [text, tool]) {
    assert.doesNotThrow(() =>
      assertEventSequence([start, block, sig, ...end] as Event[]),
    );
    assert.throws(() =>
      assertEventSequence([start, block, sig, sig, ...end] as Event[]),
    );
  }
  assert.throws(() =>
    assertEventSequence([start, text, sig, delta, ...end] as Event[]),
  );
  assert.throws(() =>
    assertEventSequence([start, tool, sig, input, ...end] as Event[]),
  );
});
