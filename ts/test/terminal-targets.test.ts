import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  terminalNotEncodableLoss,
  type Event,
  type Response,
  type Terminal,
} from "../src/ir/index.js";
import { jsonText, type JsonObject } from "../src/json/index.js";
import {
  ChatCompletionsStreamEncoder,
  encodeResponseWithTerminal,
} from "../src/openai/chatcompletions/index.js";
import {
  AnthropicStreamEncoder,
  encodeResponseWithTerminal as encodeAnthropicResponseWithTerminal,
} from "../src/anthropic/messages/index.js";
import {
  GeminiStreamEncoder,
  encodeResponseWithTerminal as encodeGeminiResponseWithTerminal,
} from "../src/google/gemini/index.js";

const irResponse = (
  stop: Response["stop_reason"],
  content: Response["content"] = [{ type: "text", text: "hi" }],
): Response => ({
  id: "r",
  model: "m",
  content,
  stop_reason: stop,
  usage: { input_tokens: 0n, output_tokens: 0n },
});

const toolCall = {
  type: "tool_use" as const,
  id: "c",
  name: "f",
  input: jsonText("{}"),
};

const applyPatch = {
  type: "apply_patch_tool_use" as const,
  id: "p",
  status: "completed" as const,
  operation: { type: "delete_file" as const, path: "a" },
};

test("encodeResponseWithTerminal delegates on Chat for completed and refusal", () => {
  const completed = encodeResponseWithTerminal(irResponse("end_turn"), {
    category: "completed",
    native: "completed",
  });
  assert.equal(
    (completed.value!.choices as JsonObject[])[0]!.finish_reason,
    "stop",
  );
  const refusal = encodeResponseWithTerminal(
    irResponse("refusal", [{ type: "refusal", refusal: "no" }]),
    { category: "refusal", native: "refusal" },
  );
  assert.notEqual(refusal.value, null);
});

test("encodeResponseWithTerminal refuses failed on Chat", () => {
  const terminal: Terminal = { category: "failed", native: "failed" };
  const result = encodeResponseWithTerminal(irResponse("other"), terminal);
  assert.equal(result.value, null);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
});

test("encodeResponseWithTerminal requires a retained call on Chat", () => {
  const terminal: Terminal = {
    category: "requires_action",
    native: "requires_action",
  };
  assert.throws(
    () => encodeResponseWithTerminal(irResponse("tool_use"), terminal),
    (error: unknown) =>
      error instanceof OxaError && error.message.includes("no tool call block"),
  );
  const patch = encodeResponseWithTerminal(
    irResponse("tool_use", [applyPatch]),
    terminal,
  );
  assert.equal(patch.value, null);
  assert.deepEqual(patch.losses, [terminalNotEncodableLoss(terminal)]);
  const call = encodeResponseWithTerminal(
    irResponse("tool_use", [toolCall]),
    terminal,
  );
  assert.equal(
    (call.value!.choices as JsonObject[])[0]!.finish_reason,
    "tool_calls",
  );
});

const irDelta = (
  stop: Response["stop_reason"],
  terminal?: Terminal,
): Event => ({
  type: "message_delta",
  stop_reason: stop,
  usage: { input_tokens: 0n, output_tokens: 0n },
  ...(terminal === undefined ? {} : { terminal }),
});

function startChatEncoder(
  options: {
    readonly terminalFacts?: boolean;
  } = {},
): ChatCompletionsStreamEncoder {
  const encoder = new ChatCompletionsStreamEncoder(options);
  encoder.Apply({ type: "message_start", id: "s", model: "m" });
  return encoder;
}

test("stream encoder refuses failed on Chat and closes", () => {
  const encoder = startChatEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "failed", native: "failed" };
  const result = encoder.Apply(irDelta("other", terminal));
  assert.deepEqual(result.value, []);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder rejects requires_action without a call on Chat", () => {
  const encoder = startChatEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(
        irDelta("tool_use", {
          category: "requires_action",
          native: "requires_action",
        }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(
    irDelta("end_turn", { category: "completed", native: "completed" }),
  );
  assert.ok(retry.value.length > 0);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder refuses requires_action with only dropped calls on Chat", () => {
  const encoder = startChatEncoder({ terminalFacts: true });
  encoder.Apply({ type: "content_block_start", index: 0, block: applyPatch });
  encoder.Apply({ type: "content_block_stop", index: 0 });
  const terminal: Terminal = {
    category: "requires_action",
    native: "requires_action",
  };
  const result = encoder.Apply(irDelta("tool_use", terminal));
  assert.deepEqual(result.value, []);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder writes requires_action with a retained call on Chat", () => {
  const encoder = startChatEncoder({ terminalFacts: true });
  encoder.Apply({ type: "content_block_start", index: 0, block: toolCall });
  encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "input_json_delta", partial_json: jsonText("{}") },
  });
  encoder.Apply({ type: "content_block_stop", index: 0 });
  const result = encoder.Apply(
    irDelta("tool_use", {
      category: "requires_action",
      native: "requires_action",
    }),
  );
  const chunk = result.value.at(-1);
  assert.equal(chunk?.choices[0]?.finish_reason, "tool_calls");
});

test("stream encoder legacy ignores a supplied terminal on Chat", () => {
  const encoder = startChatEncoder();
  const result = encoder.Apply(
    irDelta("end_turn", { category: "failed", native: "failed" }),
  );
  assert.ok(result.value.length > 0);
});

test("stream encoder retries after a terminal mismatch on Chat", () => {
  const encoder = startChatEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(
        irDelta("end_turn", { category: "failed", native: "failed" }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(
    irDelta("end_turn", { category: "completed", native: "completed" }),
  );
  assert.ok(retry.value.length > 0);
  assert.ok(encoder.Apply({ type: "message_done" }).value.length === 0);
});

test("encodeResponseWithTerminal delegates on Anthropic for completed and refusal", () => {
  const completed = encodeAnthropicResponseWithTerminal(
    irResponse("end_turn"),
    {
      category: "completed",
      native: "completed",
    },
  );
  assert.equal(completed.value!.stop_reason, "end_turn");
  const refusal = encodeAnthropicResponseWithTerminal(
    irResponse("refusal", [{ type: "refusal", refusal: "no" }]),
    { category: "refusal", native: "refusal" },
  );
  assert.equal(refusal.value!.stop_reason, "refusal");
});

test("encodeResponseWithTerminal refuses failed on Anthropic", () => {
  const terminal: Terminal = { category: "failed", native: "failed" };
  const result = encodeAnthropicResponseWithTerminal(
    irResponse("other"),
    terminal,
  );
  assert.equal(result.value, null);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
});

test("encodeResponseWithTerminal requires a retained call on Anthropic", () => {
  const terminal: Terminal = {
    category: "requires_action",
    native: "requires_action",
  };
  assert.throws(
    () => encodeAnthropicResponseWithTerminal(irResponse("tool_use"), terminal),
    (error: unknown) =>
      error instanceof OxaError && error.message.includes("no tool call block"),
  );
  const patch = encodeAnthropicResponseWithTerminal(
    irResponse("tool_use", [applyPatch]),
    terminal,
  );
  assert.equal(patch.value, null);
  assert.deepEqual(patch.losses, [terminalNotEncodableLoss(terminal)]);
  const call = encodeAnthropicResponseWithTerminal(
    irResponse("tool_use", [toolCall]),
    terminal,
  );
  assert.equal(call.value!.stop_reason, "tool_use");
});

function startAnthropicEncoder(
  options: {
    readonly terminalFacts?: boolean;
  } = {},
): AnthropicStreamEncoder {
  const encoder = new AnthropicStreamEncoder(options);
  encoder.Apply({ type: "message_start", id: "s", model: "m" });
  return encoder;
}

test("stream encoder refuses failed on Anthropic and closes", () => {
  const encoder = startAnthropicEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "failed", native: "failed" };
  const result = encoder.Apply(irDelta("other", terminal));
  assert.deepEqual(result.value, []);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder rejects requires_action without a call on Anthropic", () => {
  const encoder = startAnthropicEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(
        irDelta("tool_use", {
          category: "requires_action",
          native: "requires_action",
        }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(
    irDelta("end_turn", { category: "completed", native: "completed" }),
  );
  assert.ok(retry.value.length > 0);
  assert.equal(encoder.Apply({ type: "message_done" }).value.length, 1);
});

test("stream encoder refuses requires_action with only dropped calls on Anthropic", () => {
  const encoder = startAnthropicEncoder({ terminalFacts: true });
  encoder.Apply({ type: "content_block_start", index: 0, block: applyPatch });
  encoder.Apply({ type: "content_block_stop", index: 0 });
  const terminal: Terminal = {
    category: "requires_action",
    native: "requires_action",
  };
  const result = encoder.Apply(irDelta("tool_use", terminal));
  assert.deepEqual(result.value, []);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder writes requires_action with a retained call on Anthropic", () => {
  const encoder = startAnthropicEncoder({ terminalFacts: true });
  encoder.Apply({ type: "content_block_start", index: 0, block: toolCall });
  encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "input_json_delta", partial_json: jsonText("{}") },
  });
  encoder.Apply({ type: "content_block_stop", index: 0 });
  const result = encoder.Apply(
    irDelta("tool_use", {
      category: "requires_action",
      native: "requires_action",
    }),
  );
  const delta = result.value.find((event) => event.type === "message_delta");
  assert.equal(delta?.delta?.stop_reason, "tool_use");
});

test("stream encoder legacy ignores a supplied terminal on Anthropic", () => {
  const encoder = startAnthropicEncoder();
  const result = encoder.Apply(
    irDelta("end_turn", { category: "failed", native: "failed" }),
  );
  assert.ok(result.value.length > 0);
});

test("stream encoder retries after a terminal mismatch on Anthropic", () => {
  const encoder = startAnthropicEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(
        irDelta("end_turn", { category: "failed", native: "failed" }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(
    irDelta("end_turn", { category: "completed", native: "completed" }),
  );
  assert.ok(retry.value.length > 0);
  assert.equal(encoder.Apply({ type: "message_done" }).value.length, 1);
});

const geminiFinish = (value: JsonObject | null): string | undefined =>
  (value?.candidates as JsonObject[] | undefined)?.[0]?.finishReason as
    | string
    | undefined;

test("encodeResponseWithTerminal delegates on Gemini for completed and refusal", () => {
  const completed = encodeGeminiResponseWithTerminal(irResponse("end_turn"), {
    category: "completed",
    native: "completed",
  });
  assert.equal(geminiFinish(completed.value), "STOP");
  const refusal = encodeGeminiResponseWithTerminal(
    irResponse("refusal", [{ type: "refusal", refusal: "no" }]),
    { category: "refusal", native: "refusal" },
  );
  assert.equal(geminiFinish(refusal.value), "SAFETY");
});

test("encodeResponseWithTerminal refuses failed on Gemini", () => {
  const terminal: Terminal = { category: "failed", native: "failed" };
  const result = encodeGeminiResponseWithTerminal(
    irResponse("other"),
    terminal,
  );
  assert.equal(result.value, null);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
});

test("encodeResponseWithTerminal requires a retained function call on Gemini", () => {
  const terminal: Terminal = {
    category: "requires_action",
    native: "requires_action",
  };
  assert.throws(
    () => encodeGeminiResponseWithTerminal(irResponse("tool_use"), terminal),
    (error: unknown) =>
      error instanceof OxaError && error.message.includes("no tool call block"),
  );
  const custom = encodeGeminiResponseWithTerminal(
    irResponse("tool_use", [
      { type: "custom_tool_use", id: "c", name: "f", input: "x" },
    ]),
    terminal,
  );
  assert.equal(custom.value, null);
  assert.deepEqual(custom.losses, [terminalNotEncodableLoss(terminal)]);
  const patch = encodeGeminiResponseWithTerminal(
    irResponse("tool_use", [applyPatch]),
    terminal,
  );
  assert.equal(patch.value, null);
  assert.deepEqual(patch.losses, [terminalNotEncodableLoss(terminal)]);
  const call = encodeGeminiResponseWithTerminal(
    irResponse("tool_use", [toolCall]),
    terminal,
  );
  assert.equal(geminiFinish(call.value), "STOP");
  assert.equal(
    call.losses.some((loss) => loss.path === "response.status"),
    false,
  );
});

function startGeminiEncoder(
  options: {
    readonly terminalFacts?: boolean;
  } = {},
): GeminiStreamEncoder {
  const encoder = new GeminiStreamEncoder(options);
  encoder.Apply({ type: "message_start", id: "s", model: "m" });
  return encoder;
}

test("stream encoder refuses failed on Gemini and closes", () => {
  const encoder = startGeminiEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "failed", native: "failed" };
  const result = encoder.Apply(irDelta("other", terminal));
  assert.deepEqual(result.value, []);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder rejects requires_action without a call on Gemini", () => {
  const encoder = startGeminiEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(
        irDelta("tool_use", {
          category: "requires_action",
          native: "requires_action",
        }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(
    irDelta("end_turn", { category: "completed", native: "completed" }),
  );
  assert.ok(retry.value.length > 0);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder writes requires_action with a retained call on Gemini", () => {
  const encoder = startGeminiEncoder({ terminalFacts: true });
  encoder.Apply({ type: "content_block_start", index: 0, block: toolCall });
  encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "input_json_delta", partial_json: jsonText("{}") },
  });
  encoder.Apply({ type: "content_block_stop", index: 0 });
  const result = encoder.Apply(
    irDelta("tool_use", {
      category: "requires_action",
      native: "requires_action",
    }),
  );
  assert.equal(geminiFinish(result.value.at(-1) ?? null), "STOP");
});

test("stream encoder legacy ignores a supplied terminal on Gemini", () => {
  const encoder = startGeminiEncoder();
  const result = encoder.Apply(
    irDelta("end_turn", { category: "failed", native: "failed" }),
  );
  assert.equal(geminiFinish(result.value.at(-1) ?? null), "STOP");
});
