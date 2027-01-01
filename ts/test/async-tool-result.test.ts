import assert from "node:assert/strict";
import test from "node:test";

import {
  decodeRequestJSON,
  encodeRequest as encodeAnthropicRequest,
} from "../src/anthropic/messages/index.js";
import { OxaError } from "../src/error.js";
import { encodeRequest as encodeGeminiRequest } from "../src/google/gemini/encode.js";
import { encodeRequest as encodeInteractionsRequest } from "../src/google/interactions/index.js";
import {
  decodeRequest as decodeIRRequest,
  encodeRequest as encodeIRRequest,
  encodeRequest as encodeIR,
} from "../src/ir/index.js";
import { encodeRequest as encodeChat } from "../src/openai/chatcompletions/index.js";
import { encodeRequest as encodeResponses } from "../src/openai/responses/index.js";
import { encodeRequest as encodeJev } from "../src/systemone/jev/index.js";
import type { Request } from "../src/ir/index.js";

function runningWire(withFinal: boolean): string {
  let s = `{"model":"m","max_tokens":10,"messages":[
    {"role":"user","content":"start"},
    {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Started job 12.","status":"running"}]},
    {"role":"assistant","content":[{"type":"text","text":"waiting"}]}`;
  if (withFinal) {
    s += `,
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Job 12 done."}]}`;
  }
  return s + "]}";
}

test("status combined with is_error (even false) is a structural error", () => {
  for (const extra of ['"is_error":true', '"is_error":false']) {
    const raw = `{"model":"m","max_tokens":10,"messages":[
      {"role":"user","content":"start"},
      {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
      {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":"running",${extra}}]}
    ]}`;
    assert.throws(
      () => decodeRequestJSON(raw),
      (error: unknown) =>
        error instanceof OxaError &&
        error.message.includes(
          "anthropic: messages[2].content[0].status cannot be combined with is_error",
        ),
    );
  }
});

test("running plus a later final decodes; closed-then-again fails INV-3", () => {
  assert.doesNotThrow(() => decodeRequestJSON(runningWire(true)));
  const closedTwice = `{"model":"m","max_tokens":10,"messages":[
    {"role":"user","content":"start"},
    {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"first","status":"running"}]},
    {"role":"assistant","content":[{"type":"text","text":"waiting"}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"second"}]},
    {"role":"assistant","content":[{"type":"text","text":"done"}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"third"}]}
  ]}`;
  assert.throws(
    () => decodeRequestJSON(closedTwice),
    (error: unknown) =>
      error instanceof OxaError && error.message.includes("INV-3"),
  );
});

test("running results are refused structurally on all five other faces", () => {
  const req = decodeRequestJSON(runningWire(false)).value;
  const encoders: Record<string, (r: Request) => unknown> = {
    chatcompletions: (r) => encodeChat(r),
    responses: (r) => encodeResponses(r),
    gemini: (r) => encodeGeminiRequest(r),
    interactions: (r) => encodeInteractionsRequest(r),
    jev: (r) => encodeJev(r),
  };
  for (const [face, encode] of Object.entries(encoders)) {
    assert.throws(
      () => encode(req),
      (error: unknown) =>
        error instanceof OxaError &&
        error.message.includes(
          `${face}: async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)`,
        ),
    );
  }
});

test("unknown status produces one unmapped-value loss and no IR status", () => {
  const raw = `{"model":"m","max_tokens":10,"messages":[
    {"role":"user","content":"start"},
    {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":"queued"}]}
  ]}`;
  const { value, losses } = decodeRequestJSON(raw);
  assert.equal(losses.length, 1);
  assert.equal(losses[0]!.reason, "unmapped-value");
  assert.equal(losses[0]!.field, "status");
  assert.equal(losses[0]!.path, "messages[2].content[0].status");
  const block = value.messages[2]!.content[0]!;
  assert.equal(block.type, "tool_result");
  if (block.type === "tool_result") {
    assert.equal(block.status, undefined);
    assert.notEqual(block.is_error, true);
  }
});

test("null status is absent with zero loss", () => {
  const raw = `{"model":"m","max_tokens":10,"messages":[
    {"role":"user","content":"start"},
    {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":null}]}
  ]}`;
  const { value, losses } = decodeRequestJSON(raw);
  assert.deepEqual(losses, []);
  const block = value.messages[2]!.content[0]!;
  assert.equal(block.type, "tool_result");
  if (block.type === "tool_result") assert.equal(block.status, undefined);
});

test("completed converts to Chat Completions with zero loss", () => {
  const raw = `{"model":"m","max_tokens":10,"messages":[
    {"role":"user","content":"start"},
    {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"done","status":"completed"}]}
  ]}`;
  const { value } = decodeRequestJSON(raw);
  const encoded = encodeChat(value);
  assert.equal(encoded.losses.length, 0);
});

test("failed status derives is_error, encodes status only, and IR codec checks consistency", () => {
  const raw = `{"model":"m","max_tokens":10,"messages":[
    {"role":"user","content":"start"},
    {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"bad","status":"failed"}]}
  ]}`;
  const { value, losses } = decodeRequestJSON(raw);
  assert.deepEqual(losses, []);
  const block = value.messages[2]!.content[0]!;
  if (block.type === "tool_result") {
    assert.equal(block.status, "failed");
    assert.equal(block.is_error, true);
  }
  const wire = encodeAnthropicRequest(value).value;
  const wireBlock = (
    (wire.messages as Record<string, unknown>[])[2]!.content as Record<
      string,
      unknown
    >[]
  )[0]!;
  assert.equal(wireBlock.status, "failed");
  assert.equal("is_error" in wireBlock, false);

  // IR JSON round-trip keeps status and is_error; contradictions reject.
  const irJson = encodeIRRequest(value);
  const roundTrip = decodeIRRequest(irJson);
  const rtBlock = roundTrip.messages[2]!.content[0]!;
  if (rtBlock.type === "tool_result") assert.equal(rtBlock.status, "failed");
  assert.throws(() =>
    encodeIR({
      ...value,
      messages: [
        ...value.messages.slice(0, 2),
        {
          role: "user",
          content: [
            {
              type: "tool_result",
              tool_use_id: "toolu_1",
              content: [{ type: "text", text: "x" }],
              status: "failed",
            },
          ],
        },
      ],
    } as Request),
  );
});
