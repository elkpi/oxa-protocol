import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  terminalNotEncodableLoss,
  type Block,
  type MessageDelta,
  type Response,
  type Terminal,
} from "../src/ir/index.js";
import { integer, jsonText, type JsonObject } from "../src/json/index.js";
import {
  decodeResponse,
  decodeResponseJSONWithTerminal,
  decodeResponseWithTerminal,
  encodeResponseWithTerminal,
  ResponsesStreamDecoder,
  ResponsesStreamEncoder,
  type ResponsesOutputContentPart,
  type ResponsesOutputItem,
  type ResponsesResponse,
  type ResponsesStreamEvent,
} from "../src/openai/responses/index.js";

const response = (status: string, extra: JsonObject = {}): JsonObject => ({
  id: "r",
  object: "response",
  status,
  model: "m",
  output: [],
  ...extra,
});

test("decodeResponseWithTerminal maps the Responses native statuses", () => {
  const cases: readonly {
    readonly name: string;
    readonly wire: JsonObject;
    readonly stop: string;
    readonly terminal: { category: string; native?: string } | undefined;
    readonly losses: number;
  }[] = [
    {
      name: "completed",
      wire: response("completed"),
      stop: "end_turn",
      terminal: { category: "completed", native: "completed" },
      losses: 0,
    },
    {
      name: "completed with a call",
      wire: response("completed", {
        output: [
          {
            type: "function_call",
            id: "fc",
            call_id: "c",
            name: "f",
            arguments: "{}",
          },
        ],
      }),
      stop: "tool_use",
      terminal: { category: "requires_action", native: "completed" },
      losses: 0,
    },
    {
      name: "incomplete max output",
      wire: response("incomplete", {
        incomplete_details: { reason: "max_output_tokens" },
      }),
      stop: "max_tokens",
      terminal: { category: "incomplete", native: "max_output_tokens" },
      losses: 0,
    },
    {
      name: "incomplete content filter",
      wire: response("incomplete", {
        incomplete_details: { reason: "content_filter" },
      }),
      stop: "other",
      terminal: { category: "incomplete", native: "content_filter" },
      losses: 1,
    },
    {
      name: "incomplete unknown reason",
      wire: response("incomplete", {
        incomplete_details: { reason: "future_reason" },
      }),
      stop: "other",
      terminal: { category: "incomplete" },
      losses: 1,
    },
    {
      name: "refusal error",
      wire: response("failed", {
        error: { code: "refusal", message: "no" },
      }),
      stop: "refusal",
      terminal: { category: "refusal", native: "refusal" },
      losses: 0,
    },
    {
      name: "refusal content",
      wire: response("completed", {
        output: [
          {
            type: "message",
            content: [{ type: "refusal", refusal: "no" }],
          },
        ],
      }),
      stop: "refusal",
      terminal: { category: "refusal", native: "refusal" },
      losses: 0,
    },
    {
      name: "failed with error",
      wire: response("failed", {
        error: { code: "server_error", message: "down" },
      }),
      stop: "other",
      terminal: { category: "failed", native: "failed" },
      losses: 1,
    },
    {
      name: "failed without error",
      wire: response("failed"),
      stop: "other",
      terminal: { category: "failed", native: "failed" },
      losses: 1,
    },
  ];
  for (const tc of cases) {
    const result = decodeResponseWithTerminal(tc.wire);
    assert.equal(result.value.stop_reason, tc.stop, tc.name);
    assert.equal(result.losses.length, tc.losses, tc.name);
    assert.deepEqual(result.terminal, tc.terminal, tc.name);
  }
});

test("unknown Responses status returns other with no companion", () => {
  const result = decodeResponseWithTerminal(response("queued"));
  assert.equal(result.value.stop_reason, "other");
  assert.equal(result.terminal, undefined);
  assert.equal(result.losses.length, 1);
  assert.deepEqual(
    [result.losses[0]!.path, result.losses[0]!.field, result.losses[0]!.reason],
    ["status", "status", "unmapped-value"],
  );
  // The default entry keeps its existing structural rejection.
  assert.throws(
    () => decodeResponse(response("queued")),
    (error: unknown) => error instanceof OxaError,
  );
});

test("the legacy Responses entry keeps its projection", () => {
  const wire = response("failed");
  const legacy = decodeResponse(wire);
  assert.equal(legacy.value.stop_reason, "other");
  assert.equal(legacy.losses.length, 1);
});

test("decodeResponseJSONWithTerminal returns the companion", () => {
  const result = decodeResponseJSONWithTerminal(
    '{"id":"r","object":"response","status":"completed","model":"m","output":[]}',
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

test("encodeResponseWithTerminal writes the Responses terminal table", () => {
  const cases: readonly {
    readonly name: string;
    readonly response: Response;
    readonly terminal: Terminal;
    readonly status: string;
    readonly reason?: string;
    readonly code?: string;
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
      response: irResponse("tool_use", [
        { type: "tool_use", id: "c", name: "f", input: jsonText("{}") },
      ]),
      terminal: { category: "requires_action", native: "requires_action" },
      status: "completed",
      refused: false,
    },
    {
      name: "incomplete max tokens",
      response: irResponse("max_tokens"),
      terminal: { category: "incomplete", native: "max_output_tokens" },
      status: "incomplete",
      reason: "max_output_tokens",
      refused: false,
    },
    {
      name: "incomplete content filter",
      response: irResponse("other"),
      terminal: { category: "incomplete", native: "content_filter" },
      status: "incomplete",
      reason: "content_filter",
      refused: false,
    },
    {
      name: "incomplete unknown reason",
      response: irResponse("other"),
      terminal: { category: "incomplete" },
      status: "",
      refused: true,
    },
    {
      name: "failed",
      response: irResponse("other"),
      terminal: { category: "failed", native: "failed" },
      status: "failed",
      refused: false,
    },
    {
      name: "refusal",
      response: irResponse("refusal", [{ type: "refusal", refusal: "no" }]),
      terminal: { category: "refusal", native: "refusal" },
      status: "failed",
      code: "refusal",
      refused: false,
    },
    {
      name: "cancelled",
      response: irResponse("other"),
      terminal: { category: "cancelled", native: "cancelled" },
      status: "",
      refused: true,
    },
    {
      name: "budget exceeded",
      response: irResponse("other"),
      terminal: { category: "budget_exceeded", native: "budget_exceeded" },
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
    const wire = result.value as JsonObject;
    assert.equal(wire.status, tc.status, tc.name);
    if (tc.reason !== undefined)
      assert.equal(
        (wire.incomplete_details as JsonObject).reason,
        tc.reason,
        tc.name,
      );
    if (tc.code !== undefined)
      assert.equal((wire.error as JsonObject).code, tc.code, tc.name);
  }
});

test("encodeResponseWithTerminal rejects mismatches and missing calls", () => {
  assert.throws(
    () =>
      encodeResponseWithTerminal(irResponse("tool_use"), {
        category: "completed",
        native: "completed",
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
});

const created = (): ResponsesStreamEvent => ({
  type: "response.created",
  response: {
    id: "s",
    object: "response",
    status: "in_progress",
    model: "m",
    output: [],
  },
});

const streamTerminal = (
  type: string,
  status: string,
  extra: JsonObject = {},
): ResponsesStreamEvent => ({
  type,
  response: {
    id: "s",
    object: "response",
    status,
    model: "m",
    output: [],
    ...extra,
  },
});

function terminalDelta(events: readonly { type: string }[]): MessageDelta {
  const delta = events.find((event) => event.type === "message_delta");
  assert.ok(delta !== undefined);
  return delta as MessageDelta;
}

test("stream decoder with terminalFacts attaches the failed companion", () => {
  const decoder = new ResponsesStreamDecoder({ terminalFacts: true });
  decoder.Feed(created());
  const events = decoder.Feed(
    streamTerminal("response.failed", "failed", {
      error: { code: "server_error", message: "down" },
    }),
  );
  assert.deepEqual(terminalDelta(events).terminal, {
    category: "failed",
    native: "failed",
  });
});

test("stream decoder legacy leaves the companion absent", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created());
  const events = decoder.Feed(
    streamTerminal("response.failed", "failed", {
      error: { code: "server_error", message: "down" },
    }),
  );
  assert.equal(terminalDelta(events).terminal, undefined);
});

test("default stream decoder keeps the legacy status projection", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created());
  const events = decoder.Feed(streamTerminal("response.failed", "completed"));
  assert.equal(events.length, 2);
  assert.equal(terminalDelta(events).stop_reason, "end_turn");
  assert.deepEqual(decoder.Losses(), []);
});

test("terminalFacts rejects an event type that contradicts its status", () => {
  const decoder = new ResponsesStreamDecoder({ terminalFacts: true });
  decoder.Feed(created());
  assert.throws(
    () => decoder.Feed(streamTerminal("response.failed", "completed")),
    (error: unknown) => error instanceof OxaError,
  );
  assert.deepEqual(decoder.Losses(), []);
  const events = decoder.Feed(streamTerminal("response.failed", "failed"));
  assert.deepEqual(terminalDelta(events).terminal, {
    category: "failed",
    native: "failed",
  });
});

const streamDelta = (
  stop: Response["stop_reason"],
  terminal?: Terminal,
): {
  readonly type: "message_delta";
  readonly stop_reason: Response["stop_reason"];
  readonly usage: Response["usage"];
  readonly terminal?: Terminal;
} => ({
  type: "message_delta",
  stop_reason: stop,
  usage: { input_tokens: 0n, output_tokens: 0n },
  ...(terminal === undefined ? {} : { terminal }),
});

function startEncoder(
  options: { readonly terminalFacts?: boolean } = {},
): ResponsesStreamEncoder {
  const encoder = new ResponsesStreamEncoder(options);
  encoder.Apply({ type: "message_start", id: "s", model: "m" });
  return encoder;
}

test("stream encoder writes a failed terminal", () => {
  const encoder = startEncoder({ terminalFacts: true });
  const result = encoder.Apply(
    streamDelta("other", { category: "failed", native: "failed" }),
  );
  assert.equal(result.losses.length, 0);
  assert.equal(result.value.length, 1);
  assert.equal(result.value[0]!.type, "response.failed");
  assert.equal(result.value[0]!.response?.status, "failed");
});

test("stream encoder refuses cancelled and closes without a terminal", () => {
  const encoder = startEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "cancelled", native: "cancelled" };
  const result = encoder.Apply(streamDelta("other", terminal));
  assert.deepEqual(result.value, []);
  assert.deepEqual(result.losses, [terminalNotEncodableLoss(terminal)]);
  const done = encoder.Apply({ type: "message_done" });
  assert.deepEqual(done.value, []);
  assert.deepEqual(done.losses, []);
});

test("stream encoder writes requires_action only with a retained call", () => {
  const encoder = startEncoder({ terminalFacts: true });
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
    streamDelta("tool_use", {
      category: "requires_action",
      native: "requires_action",
    }),
  );
  assert.equal(result.losses.length, 0);
  assert.equal(result.value.at(-1)?.type, "response.completed");
});

test("stream encoder rejects requires_action without any call", () => {
  const encoder = startEncoder({ terminalFacts: true });
  assert.throws(
    () =>
      encoder.Apply(
        streamDelta("tool_use", {
          category: "requires_action",
          native: "requires_action",
        }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(
    streamDelta("end_turn", { category: "completed", native: "completed" }),
  );
  assert.equal(retry.value.at(-1)?.type, "response.completed");
});

test("stream encoder legacy ignores a supplied terminal", () => {
  const encoder = startEncoder();
  const result = encoder.Apply(
    streamDelta("end_turn", { category: "failed", native: "failed" }),
  );
  assert.equal(result.value.at(-1)?.type, "response.completed");
});

test("stream encoder writes a recognized incomplete terminal", () => {
  const encoder = startEncoder({ terminalFacts: true });
  const result = encoder.Apply(
    streamDelta("max_tokens", {
      category: "incomplete",
      native: "max_output_tokens",
    }),
  );
  assert.equal(result.value.length, 1);
  assert.equal(result.value[0]!.type, "response.incomplete");
  assert.deepEqual(result.value[0]!.response?.incomplete_details, {
    reason: "max_output_tokens",
  });
});

const refusalContent = [
  { type: "refusal", refusal: "no" },
] as unknown as readonly ResponsesOutputContentPart[];
const refusalItem: ResponsesOutputItem = {
  type: "message",
  id: "msg",
  status: "completed",
  role: "assistant",
  content: refusalContent,
};

function refusalStream(): ResponsesStreamEvent[] {
  const wire: ResponsesResponse = {
    id: "r",
    object: "response",
    status: "completed",
    model: "m",
    output: [refusalItem],
  };
  return [
    created(),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: { ...refusalItem, status: "in_progress", content: [] },
    },
    {
      type: "response.content_part.added",
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: {
        type: "refusal",
        refusal: "no",
      } as unknown as ResponsesOutputContentPart,
    },
    {
      type: "response.content_part.done",
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: {
        type: "refusal",
        refusal: "no",
      } as unknown as ResponsesOutputContentPart,
    },
    { type: "response.output_item.done", output_index: 0, item: refusalItem },
    { type: "response.completed", response: wire },
  ];
}

test("explicit stream decoder treats refusal content as refusal", () => {
  const decoder = new ResponsesStreamDecoder({ terminalFacts: true });
  const events = refusalStream().flatMap((event) => decoder.Feed(event));
  const delta = terminalDelta(events);
  assert.equal(delta.stop_reason, "refusal");
  assert.deepEqual(delta.terminal, {
    category: "refusal",
    native: "refusal",
  });
});

test("default stream decoder keeps skipping refusal content", () => {
  const decoder = new ResponsesStreamDecoder();
  const events = refusalStream().flatMap((event) => decoder.Feed(event));
  assert.equal(terminalDelta(events).stop_reason, "end_turn");
  assert.equal(terminalDelta(events).terminal, undefined);
});

test("a failed terminal with refusal content round-trips as failed", () => {
  const responseIR = irResponse("other", [{ type: "refusal", refusal: "no" }]);
  const encoded = encodeResponseWithTerminal(responseIR, {
    category: "failed",
    native: "failed",
  });
  assert.equal((encoded.value as JsonObject).status, "failed");
  assert.notEqual((encoded.value as JsonObject).error, undefined);
  const decoded = decodeResponseWithTerminal(encoded.value as JsonObject);
  assert.equal(decoded.terminal?.category, "failed");
});

test("permanent refusal validates usage before consuming the delta", () => {
  const encoder = startEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "cancelled", native: "cancelled" };
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "other",
        usage: { input_tokens: -1n, output_tokens: 0n },
        terminal,
      }),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(streamDelta("other", terminal));
  assert.deepEqual(retry.value, []);
  assert.deepEqual(retry.losses, [terminalNotEncodableLoss(terminal)]);
  assert.deepEqual(encoder.Apply({ type: "message_done" }).value, []);
});

test("the default Responses encoder never reads the companion getter", () => {
  const encoder = startEncoder();
  const event = {
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 0n, output_tokens: 0n },
    get terminal(): never {
      throw new Error("unexpected terminal access");
    },
  } as unknown as MessageDelta;
  assert.doesNotThrow(() => encoder.Apply(event));
});

test("Responses usage detail rejection leaves the terminal retryable", () => {
  const encoder = startEncoder({ terminalFacts: true });
  const terminal: Terminal = { category: "completed", native: "completed" };
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "end_turn",
        usage: {
          input_tokens: 0n,
          output_tokens: 0n,
          input_tokens_details: { cached_tokens: -1n },
        },
        terminal,
      }),
    (error: unknown) => error instanceof OxaError,
  );
  const retry = encoder.Apply(streamDelta("end_turn", terminal));
  assert.equal(retry.value.length, 1);
});

test("a rejected apply_patch start does not count as a call", () => {
  const encoder = startEncoder({ terminalFacts: true });
  const invalid = {
    type: "apply_patch_tool_use",
    id: "p",
    status: "completed",
    operation: { type: "future_operation" },
  } as unknown as Block;
  assert.throws(
    () =>
      encoder.Apply({
        type: "content_block_start",
        index: 0,
        block: invalid,
      }),
    (error: unknown) => error instanceof OxaError,
  );
  assert.throws(
    () =>
      encoder.Apply(
        streamDelta("tool_use", {
          category: "requires_action",
          native: "requires_action",
        }),
      ),
    (error: unknown) =>
      error instanceof OxaError && error.message.includes("no retained call"),
  );
  const retry = encoder.Apply(
    streamDelta("end_turn", { category: "completed", native: "completed" }),
  );
  assert.equal(retry.value.length, 1);
});

test("rejected terminal refusal content does not poison retry", () => {
  const decoder = new ResponsesStreamDecoder({ terminalFacts: true });
  decoder.Feed(created());
  const refusal = {
    type: "message",
    id: "msg",
    status: "completed",
    role: "assistant",
    content: [{ type: "refusal", refusal: "no" }],
  } as unknown as ResponsesOutputItem;
  assert.throws(
    () =>
      decoder.Feed({
        type: "response.completed",
        response: {
          id: "s",
          object: "response",
          status: "completed",
          model: "m",
          output: [refusal],
          usage: { input_tokens: -1n, output_tokens: 0n, total_tokens: -1n },
        },
      }),
    (error: unknown) => error instanceof OxaError,
  );
  const events = decoder.Feed(
    streamTerminal("response.completed", "completed"),
  );
  const delta = terminalDelta(events);
  assert.equal(delta.stop_reason, "end_turn");
  assert.deepEqual(delta.terminal, {
    category: "completed",
    native: "completed",
  });
});

test("explicit refusal content keeps a valid pair only for recognized statuses", () => {
  const refusalOutput = [
    {
      type: "message",
      content: [{ type: "refusal", refusal: "no" }],
    },
  ];
  const failed = decodeResponseWithTerminal(
    response("failed", { output: refusalOutput }),
  );
  assert.equal(failed.value.stop_reason, "refusal");
  assert.deepEqual(failed.terminal, {
    category: "refusal",
    native: "refusal",
  });
  assert.equal(failed.losses.length, 0);

  const unknown = decodeResponseWithTerminal(
    response("queued", { output: refusalOutput }),
  );
  assert.equal(unknown.value.stop_reason, "other");
  assert.equal(unknown.terminal, undefined);
  assert.equal(unknown.losses.length, 1);
  assert.equal(unknown.losses[0]?.path, "status");
});

test("malformed incomplete reason is a structural error", () => {
  assert.throws(
    () =>
      decodeResponseWithTerminal(
        response("incomplete", { incomplete_details: { reason: integer(2n) } }),
      ),
    (error: unknown) => error instanceof OxaError,
  );
});
