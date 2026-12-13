import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  terminalNotEncodableLoss,
  type MessageDelta,
  type Response,
  type Terminal,
} from "../src/ir/index.js";
import {
  jsonText,
  type JsonObject,
  type JsonValue,
} from "../src/json/index.js";
import {
  decodeResponse,
  decodeResponseJSONWithTerminal,
  decodeResponseWithTerminal,
  encodeResponse,
  encodeResponseWithTerminal,
  InteractionsStreamDecoder,
  InteractionsStreamEncoder,
} from "../src/google/interactions/index.js";
import type { Event } from "../src/ir/index.js";

const interaction = (
  status: string,
  steps: readonly JsonValue[] = [],
): JsonObject => ({
  id: "r",
  model: "m",
  status,
  steps: [...steps],
});

const functionCall: JsonObject = {
  type: "function_call",
  id: "c",
  name: "f",
  arguments: {},
};

test("decodeResponseWithTerminal maps the Interactions native statuses", () => {
  const cases: readonly {
    readonly status: string;
    readonly steps: readonly JsonValue[];
    readonly losses: number;
  }[] = [
    { status: "completed", steps: [], losses: 0 },
    // TS IR keeps tool input as raw JSON text; decoding a JsonObject
    // function_call step reports one existing degraded loss.
    { status: "requires_action", steps: [functionCall], losses: 1 },
    { status: "failed", steps: [], losses: 1 },
    { status: "cancelled", steps: [], losses: 1 },
    { status: "budget_exceeded", steps: [], losses: 1 },
    { status: "incomplete", steps: [], losses: 1 },
  ];
  for (const tc of cases) {
    const result = decodeResponseWithTerminal(
      interaction(tc.status, [...tc.steps]),
    );
    assert.deepEqual(
      result.terminal,
      { category: tc.status, native: tc.status },
      tc.status,
    );
    assert.equal(result.losses.length, tc.losses, tc.status);
  }
});

test("unknown Interactions status returns no companion", () => {
  const result = decodeResponseWithTerminal(interaction("future_state"));
  assert.equal(result.value.stop_reason, "other");
  assert.equal(result.terminal, undefined);
  assert.equal(result.losses.length, 1);
  assert.equal(result.losses[0]!.reason, "unmapped-value");
});

test("the legacy Interactions entry is unchanged", () => {
  const legacy = decodeResponse(interaction("failed"));
  assert.equal(legacy.value.stop_reason, "other");
  assert.equal(legacy.losses.length, 1);
});

test("decodeResponseJSONWithTerminal parses and returns the companion", () => {
  const result = decodeResponseJSONWithTerminal(
    '{"id":"r","model":"m","status":"completed","steps":[]}',
  );
  assert.deepEqual(result.terminal, {
    category: "completed",
    native: "completed",
  });
});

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

test("encodeResponseWithTerminal writes the Interactions statuses", () => {
  const cases: readonly {
    readonly name: string;
    readonly response: Response;
    readonly terminal: Terminal;
    readonly status: string;
    readonly refused: boolean;
  }[] = [
    {
      name: "completed",
      response: irResponse("end_turn"),
      terminal: { category: "completed", native: "completed" },
      status: "completed",
      refused: false,
    },
    {
      name: "requires action",
      response: irResponse("tool_use", [toolCall]),
      terminal: { category: "requires_action", native: "requires_action" },
      status: "requires_action",
      refused: false,
    },
    {
      name: "failed",
      response: irResponse("other"),
      terminal: { category: "failed", native: "failed" },
      status: "failed",
      refused: false,
    },
    {
      name: "cancelled",
      response: irResponse("other"),
      terminal: { category: "cancelled", native: "cancelled" },
      status: "cancelled",
      refused: false,
    },
    {
      name: "budget exceeded",
      response: irResponse("other"),
      terminal: { category: "budget_exceeded", native: "budget_exceeded" },
      // BUDGET_EXCEEDED is deprecated; current Google responses use
      // INCOMPLETE for budget exhaustion.
      status: "incomplete",
      refused: false,
    },
    {
      name: "incomplete",
      response: irResponse("max_tokens"),
      terminal: { category: "incomplete", native: "incomplete" },
      status: "incomplete",
      refused: false,
    },
    {
      name: "refusal",
      response: irResponse("refusal", [{ type: "refusal", refusal: "no" }]),
      terminal: { category: "refusal", native: "refusal" },
      status: "",
      refused: true,
    },
  ];
  for (const tc of cases) {
    const result = encodeResponseWithTerminal(tc.response, tc.terminal);
    if (tc.refused) {
      assert.equal(result.value, null, tc.name);
      assert.deepEqual(
        result.losses,
        [terminalNotEncodableLoss(tc.terminal)],
        tc.name,
      );
      continue;
    }
    assert.notEqual(result.value, null, tc.name);
    assert.equal((result.value as JsonObject).status, tc.status, tc.name);
  }
});

test("encodeResponseWithTerminal rejects mismatches and missing calls", () => {
  assert.throws(
    () =>
      encodeResponseWithTerminal(irResponse("end_turn"), {
        category: "failed",
        native: "failed",
      }),
    (error: unknown) => error instanceof OxaError,
  );
  assert.throws(
    () =>
      encodeResponseWithTerminal(irResponse("tool_use"), {
        category: "requires_action",
        native: "requires_action",
      }),
    (error: unknown) =>
      error instanceof OxaError && error.message.includes("no tool call block"),
  );
  for (const content of [
    [
      {
        type: "custom_tool_use" as const,
        id: "c",
        name: "f",
        input: "x",
      },
    ],
    [
      {
        type: "apply_patch_tool_use" as const,
        id: "p",
        status: "completed" as const,
        operation: { type: "delete_file" as const, path: "a" },
      },
    ],
  ]) {
    const terminal: Terminal = {
      category: "requires_action",
      native: "requires_action",
    };
    const result = encodeResponseWithTerminal(
      irResponse("tool_use", content),
      terminal,
    );
    assert.equal(result.value, null);
    assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  }
});

test("exact-name status wins over case variants", () => {
  const failed = decodeResponseWithTerminal(
    JSON.parse(
      '{"id":"r","model":"m","status":"failed","STATUS":"cancelled","steps":[]}',
    ) as JsonObject,
  );
  assert.equal(failed.terminal?.category, "failed");
  const unknown = decodeResponseWithTerminal(
    JSON.parse(
      '{"id":"r","model":"m","status":"future","Status":"failed","steps":[]}',
    ) as JsonObject,
  );
  assert.equal(unknown.terminal, undefined);
  const completed = decodeResponseWithTerminal(
    JSON.parse(
      '{"id":"r","model":"m","status":"completed","Status":{},"steps":[]}',
    ) as JsonObject,
  );
  assert.equal(completed.terminal?.category, "completed");
  assert.ok(
    completed.losses.some(
      (item) => item.path === "Status" && item.reason === "unmapped-field",
    ),
  );
});

test("the legacy Interactions encoder is unchanged", () => {
  const result = encodeResponse(irResponse("end_turn"));
  assert.equal(result.value.status, "completed");
  assert.equal(result.losses.length, 0);
});

const createdStream = {
  event_type: "interaction.created",
  interaction: { id: "s", model: "m" },
} satisfies JsonObject;

const completedStream = (status: string): JsonObject => ({
  event_type: "interaction.completed",
  interaction: { status },
});

function terminalEvent(events: readonly Event[]): MessageDelta {
  const delta = events.find((event) => event.type === "message_delta");
  assert.ok(delta !== undefined);
  return delta as MessageDelta;
}

test("stream decoder with terminalFacts attaches the failed companion", () => {
  const decoder = new InteractionsStreamDecoder({ terminalFacts: true });
  decoder.Feed(createdStream);
  const events = decoder.Feed(completedStream("failed"));
  assert.deepEqual(terminalEvent(events).terminal, {
    category: "failed",
    native: "failed",
  });
});

test("stream decoder legacy leaves the companion absent", () => {
  const decoder = new InteractionsStreamDecoder();
  decoder.Feed(createdStream);
  const events = decoder.Feed(completedStream("failed"));
  assert.equal(terminalEvent(events).terminal, undefined);
});

test("stream decoder early EOF remains an error", () => {
  const decoder = new InteractionsStreamDecoder({ terminalFacts: true });
  decoder.Feed(createdStream);
  assert.throws(
    () => decoder.Flush(),
    (error: unknown) => error instanceof OxaError,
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

function startInteractionEncoder(
  options: { readonly terminalFacts?: boolean } = {},
): InteractionsStreamEncoder {
  const encoder = new InteractionsStreamEncoder(options);
  encoder.Apply({ type: "message_start", id: "s", model: "m" });
  return encoder;
}

test("stream encoder writes failed and closes", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  const result = encoder.Apply(
    irDelta("other", { category: "failed", native: "failed" }),
  );
  assert.equal(result.value.length, 1);
  assert.equal((result.value[0]!.interaction as JsonObject).status, "failed");
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder refuses refusal and closes", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "refusal", native: "refusal" };
  const result = encoder.Apply(irDelta("refusal", terminal));
  assert.deepEqual(result.value, []);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("stream encoder validates usage before committing a terminal", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(
        irDelta(
          "other",
          { category: "failed", native: "failed" },
          { input_tokens: -1n, output_tokens: 0n },
        ),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(
    irDelta(
      "other",
      { category: "failed", native: "failed" },
      { input_tokens: 3n, output_tokens: 4n },
    ),
  );
  assert.equal(retry.value.length, 1);
});

test("stream encoder requires a call block for requires_action", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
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
  assert.equal(retry.value.length, 1);
});

test("stream encoder refuses requires_action with only dropped calls", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "custom_tool_use", id: "c", name: "f", input: "x" },
  });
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

test("stream encoder writes requires_action with a retained call", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "tool_use", id: "c", name: "f", input: jsonText("{}") },
  });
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
  assert.equal(
    (result.value[0]!.interaction as JsonObject).status,
    "requires_action",
  );
});

test("stream encoder legacy ignores a supplied terminal", () => {
  const encoder = startInteractionEncoder();
  const result = encoder.Apply(
    irDelta("end_turn", { category: "failed", native: "failed" }),
  );
  assert.equal(
    (result.value[0]!.interaction as JsonObject).status,
    "completed",
  );
});

test("budget_exceeded encodes as incomplete in both entries", () => {
  const terminal: Terminal = {
    category: "budget_exceeded",
    native: "budget_exceeded",
  };
  const nonstream = encodeResponseWithTerminal(irResponse("other"), terminal);
  assert.equal((nonstream.value as JsonObject).status, "incomplete");
  const encoder = startInteractionEncoder({ terminalFacts: true });
  const stream = encoder.Apply(irDelta("other", terminal));
  assert.equal(
    (stream.value[0]!.interaction as JsonObject).status,
    "incomplete",
  );
});

test("explicit decode rejects a negative usage count", () => {
  assert.throws(
    () =>
      decodeResponseJSONWithTerminal(
        '{"id":"r","model":"m","status":"failed","usage":{"total_input_tokens":-1},"steps":[]}',
      ),
    (error: unknown) => error instanceof OxaError,
  );
});

test("stream terminal validation rejects an out-of-range usage count and retries", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "failed", native: "failed" };
  assert.throws(
    () =>
      encoder.Apply(
        irDelta("other", terminal, {
          input_tokens: 2n ** 63n,
          output_tokens: 0n,
        }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(irDelta("other", terminal));
  assert.equal(retry.value.length, 1);
});

test("a rejected tool start does not count as a call block", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  assert.throws(() =>
    encoder.Apply({
      type: "content_block_start",
      index: 0,
      block: { type: "tool_use", id: "", name: "f", input: jsonText("{}") },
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
  assert.equal(retry.value.length, 1);
});

test("a second message_done after a permanent refusal is an error", () => {
  const encoder = startInteractionEncoder({ terminalFacts: true });
  encoder.Apply(irDelta("refusal", { category: "refusal", native: "refusal" }));
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
  assert.throws(
    () => encoder.Apply({ type: "message_done" }),
    (error: unknown) => error instanceof OxaError,
  );
});
