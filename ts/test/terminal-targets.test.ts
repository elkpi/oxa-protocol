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
  usage: Response["usage"] = { input_tokens: 0n, output_tokens: 0n },
): Event => ({
  type: "message_delta",
  stop_reason: stop,
  usage,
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

const targetEncoders = {
  chat: () => startChatEncoder({ terminalFacts: true }),
  anthropic: () => startAnthropicEncoder({ terminalFacts: true }),
  gemini: () => startGeminiEncoder({ terminalFacts: true }),
} as const;

test("permanent refusal validates usage before consuming the delta on every target", () => {
  for (const [name, make] of Object.entries(targetEncoders)) {
    const encoder = make();
    const terminal: Terminal = { category: "cancelled", native: "cancelled" };
    assert.throws(
      () =>
        encoder.Apply(
          irDelta("other", terminal, { input_tokens: -1n, output_tokens: 0n }),
        ),
      (error: unknown) => error instanceof OxaError,
    );
    const retry = encoder.Apply(irDelta("other", terminal));
    assert.deepEqual(retry.value, [], name);
    assert.deepEqual(retry.losses, [terminalNotEncodableLoss(terminal)], name);
    assert.deepEqual(encoder.Apply({ type: "message_done" }).value, [], name);
  }
});

test("a second message_done after a permanent refusal errors on Chat and Anthropic", () => {
  for (const make of [targetEncoders.chat, targetEncoders.anthropic]) {
    const encoder = make();
    encoder.Apply(irDelta("other", { category: "failed", native: "failed" }));
    encoder.Apply({ type: "message_done" });
    assert.throws(
      () => encoder.Apply({ type: "message_done" }),
      (error: unknown) => error instanceof OxaError,
    );
  }
});

test("a rejected tool start does not count as a call block on Chat and Anthropic", () => {
  for (const make of [targetEncoders.chat, targetEncoders.anthropic]) {
    const encoder = make();
    assert.throws(() =>
      encoder.Apply({
        type: "content_block_start",
        index: 3,
        block: { type: "tool_use", id: "c", name: "f", input: jsonText("{}") },
      }),
    );
    assert.throws(
      () =>
        encoder.Apply(
          irDelta("tool_use", {
            category: "requires_action",
            native: "requires_action",
          }),
        ),
      (error: unknown) =>
        error instanceof OxaError && error.message.includes("no call block"),
    );
    const retry = encoder.Apply(
      irDelta("end_turn", { category: "completed", native: "completed" }),
    );
    assert.ok(retry.value.length > 0);
  }
});

function signatureLossPath(
  encoder: {
    Apply: (event: Event) => {
      readonly losses: readonly { readonly path: string }[];
    };
  },
  options: { readonly citation: boolean },
): string | undefined {
  const start = encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "text", text: "", signature: "sig" },
  });
  if (!options.citation) return start.losses[0]?.path;
  return encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: {
      type: "citation_delta",
      citation: { source: "openai", value: "{}" },
    },
  }).losses[0]?.path;
}

test("terminal rejection does not shift later loss ordinals", () => {
  for (const [name, make] of Object.entries(targetEncoders)) {
    const control = make();
    const controlPath = signatureLossPath(control, {
      citation: name === "gemini",
    });
    const encoder = make();
    assert.throws(() =>
      encoder.Apply(
        irDelta("end_turn", { category: "failed", native: "failed" }),
      ),
    );
    const path = signatureLossPath(encoder, {
      citation: name === "gemini",
    });
    assert.equal(path, controlPath, name);
  }
});

test("the default Chat encoder never reads the companion getter", () => {
  const encoder = startChatEncoder();
  const event = {
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 0n, output_tokens: 0n },
    get terminal(): never {
      throw new Error("unexpected terminal access");
    },
  } as unknown as Event;
  assert.doesNotThrow(() => encoder.Apply(event));
});

test("Gemini streaming rejects a non-tool block before terminal validation", () => {
  const encoder = startGeminiEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply({
        type: "content_block_start",
        index: 0,
        block: applyPatch,
      }),
    (error: unknown) =>
      error instanceof OxaError && error.message.includes("unsupported block"),
  );
});

test("usage detail rejection leaves the terminal retryable", () => {
  const terminal: Terminal = { category: "completed", native: "completed" };
  const cases = [
    {
      encoder: startChatEncoder({ terminalFacts: true }),
      invalid: {
        input_tokens: 0n,
        output_tokens: 0n,
        input_tokens_details: { cached_tokens: -1n },
      },
    },
    {
      encoder: startAnthropicEncoder({ terminalFacts: true }),
      invalid: {
        input_tokens: 0n,
        output_tokens: 0n,
        cache_creation_input_tokens: -1n,
      },
    },
    {
      encoder: startGeminiEncoder({ terminalFacts: true }),
      invalid: {
        input_tokens: 0n,
        output_tokens: 0n,
        output_tokens_details: { reasoning_tokens: -1n },
      },
    },
  ];
  for (const { encoder, invalid } of cases) {
    assert.throws(
      () => encoder.Apply(irDelta("end_turn", terminal, invalid)),
      (error: unknown) => error instanceof OxaError,
    );
    const retry = encoder.Apply(irDelta("end_turn", terminal));
    assert.ok(retry.value.length > 0);
  }
});

test("gemini requires message_start before a terminal", () => {
  const encoder = new GeminiStreamEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(irDelta("other", { category: "failed", native: "failed" })),
    (error: unknown) => error instanceof OxaError,
  );
  encoder.Apply({ type: "message_start", id: "s", model: "m" });
  const result = encoder.Apply(
    irDelta("other", { category: "failed", native: "failed" }),
  );
  assert.deepEqual(result.value, []);
  assert.equal(result.losses.length, 1);
});

test("gemini rejects empty function-call ids and names", () => {
  const encoder = startGeminiEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply({
        type: "content_block_start",
        index: 0,
        block: { ...toolCall, name: "" },
      }),
    (error: unknown) => error instanceof OxaError,
  );
  assert.throws(
    () =>
      encoder.Apply({
        type: "content_block_start",
        index: 0,
        block: { ...toolCall, id: "" },
      }),
    (error: unknown) => error instanceof OxaError,
  );
  encoder.Apply({ type: "content_block_start", index: 0, block: toolCall });
  encoder.Apply({ type: "content_block_stop", index: 0 });
  const terminal: Terminal = {
    category: "requires_action",
    native: "requires_action",
  };
  const result = encoder.Apply(irDelta("tool_use", terminal));
  assert.equal(geminiFinish(result.value.at(-1) ?? null), "STOP");
  assert.throws(
    () =>
      encodeGeminiResponseWithTerminal(
        irResponse("tool_use", [{ ...toolCall, name: "" }]),
        terminal,
      ),
    (error: unknown) => error instanceof OxaError,
  );
});
