import assert from "node:assert/strict";
import test from "node:test";

import type { JsonObject } from "../src/json/index.js";
import { integer } from "../src/json/index.js";
import {
  decodeResponseWithTerminal,
  encodeResponseWithTerminal as encodeResponses,
  ResponsesStreamDecoder,
  ResponsesStreamEncoder,
  type ResponsesStreamEvent,
} from "../src/openai/responses/index.js";
import {
  decodeResponseWithTerminal as decodeInteractions,
  encodeResponseWithTerminal as encodeInteractions,
  InteractionsStreamDecoder,
  InteractionsStreamEncoder,
} from "../src/google/interactions/index.js";
import { encodeResponseWithTerminal as encodeChat } from "../src/openai/chatcompletions/index.js";

const interactionsWire = (
  status: string,
  steps: readonly JsonObject[] = [],
): JsonObject => ({ id: "r", model: "m", status, steps: [...steps] });

const textStep: JsonObject = {
  type: "model_output",
  content: [{ type: "text", text: "Hello" }],
};

test("Interactions failed crosses to Responses", () => {
  const decoded = decodeInteractions(interactionsWire("failed", [textStep]));
  const result = encodeResponses(decoded.value, decoded.terminal!);
  assert.equal(result.value!.status, "failed");
  assert.ok((result.value!.output as JsonObject[]).length > 0);
});

test("Responses failed crosses to Interactions", () => {
  const wire: JsonObject = {
    id: "r",
    object: "response",
    status: "failed",
    model: "m",
    output: [
      { type: "message", content: [{ type: "output_text", text: "Hi" }] },
    ],
    error: { code: "server_error", message: "down" },
  };
  const decoded = decodeResponseWithTerminal(wire);
  const result = encodeInteractions(decoded.value, decoded.terminal!);
  assert.equal(result.value!.status, "failed");
});

test("Interactions cancelled is refused by Responses", () => {
  const decoded = decodeInteractions(interactionsWire("cancelled"));
  const result = encodeResponses(decoded.value, decoded.terminal!);
  assert.equal(result.value, null);
  assert.equal(result.losses.length, 1);
  assert.equal(result.losses[0]!.path, "response.status");
});

test("Interactions budget exceeded is refused by Chat", () => {
  const decoded = decodeInteractions(interactionsWire("budget_exceeded"));
  const result = encodeChat(decoded.value, decoded.terminal!);
  assert.equal(result.value, null);
  assert.equal(result.losses.length, 1);
});

test("Responses tool call crosses to Interactions", () => {
  const wire: JsonObject = {
    id: "r",
    object: "response",
    status: "completed",
    model: "m",
    output: [
      {
        type: "function_call",
        id: "fc",
        call_id: "c",
        name: "f",
        arguments: "{}",
      },
    ],
  };
  const decoded = decodeResponseWithTerminal(wire);
  assert.equal(decoded.terminal?.category, "requires_action");
  const result = encodeInteractions(decoded.value, decoded.terminal!);
  assert.equal(result.value!.status, "requires_action");
});

test("Responses refusal is refused by Interactions", () => {
  const wire: JsonObject = {
    id: "r",
    object: "response",
    status: "failed",
    model: "m",
    output: [],
    error: { code: "refusal", message: "no" },
  };
  const decoded = decodeResponseWithTerminal(wire);
  const result = encodeInteractions(decoded.value, decoded.terminal!);
  assert.equal(result.value, null);
  assert.equal(result.losses.length, 1);
});

test("Responses incomplete round-trips on Responses", () => {
  const wire: JsonObject = {
    id: "r",
    object: "response",
    status: "incomplete",
    model: "m",
    output: [],
    incomplete_details: { reason: "max_output_tokens" },
  };
  const decoded = decodeResponseWithTerminal(wire);
  const result = encodeResponses(decoded.value, decoded.terminal!);
  assert.equal(result.value!.status, "incomplete");
  assert.deepEqual(result.value!.incomplete_details, {
    reason: "max_output_tokens",
  });
});

test("Interactions unknown status has no companion", () => {
  const decoded = decodeInteractions(interactionsWire("future_state"));
  assert.equal(decoded.terminal, undefined);
  assert.equal(decoded.losses.length, 1);
  assert.equal(decoded.losses[0]!.reason, "unmapped-value");
});

test("Interactions early EOF remains a structural error", () => {
  const decoder = new InteractionsStreamDecoder({ terminalFacts: true });
  decoder.Feed({
    event_type: "interaction.created",
    interaction: { id: "r", model: "m" },
  });
  assert.throws(() => decoder.Flush());
});

function interactionsEvents(status: string): readonly JsonObject[] {
  return [
    {
      event_type: "interaction.created",
      interaction: { id: "r", model: "m" },
    },
    {
      event_type: "step.start",
      index: integer(0n),
      step: { type: "model_output" },
    },
    {
      event_type: "step.delta",
      index: integer(0n),
      delta: { type: "text", text: "Hello" },
    },
    {
      event_type: "step.stop",
      index: integer(0n),
    },
    {
      event_type: "interaction.completed",
      interaction: { status },
    },
  ];
}

test("Interactions failed text stream crosses to Responses streaming", () => {
  const decoder = new InteractionsStreamDecoder({ terminalFacts: true });
  const ir = interactionsEvents("failed").flatMap((event) =>
    decoder.Feed(event),
  );
  ir.push(...decoder.Flush());
  const encoder = new ResponsesStreamEncoder({ terminalFacts: true });
  const output = ir.flatMap((event) => encoder.Apply(event).value);
  const terminal = output.at(-1);
  assert.equal(terminal?.type, "response.failed");
  const text = JSON.stringify(
    (terminal?.response as unknown as JsonObject).output,
  );
  assert.ok(text.includes("Hello"));
});

test("Interactions cancelled stream is refused by Responses without a terminal", () => {
  const decoder = new InteractionsStreamDecoder({ terminalFacts: true });
  const ir = interactionsEvents("cancelled").flatMap((event) =>
    decoder.Feed(event),
  );
  ir.push(...decoder.Flush());
  const encoder = new ResponsesStreamEncoder({ terminalFacts: true });
  const applied = ir.map((event) => encoder.Apply(event));
  const output = applied.flatMap((result) => result.value);
  assert.equal(
    output.some((event) =>
      ["response.completed", "response.incomplete", "response.failed"].includes(
        event.type,
      ),
    ),
    false,
  );
  const losses = applied.flatMap((result) => result.losses);
  assert.equal(losses.length, 1);
  assert.equal(losses[0]!.path, "response.status");
});

test("Responses refusal stream is refused by Interactions without success", () => {
  const refusal = { type: "refusal", refusal: "no" };
  const item = {
    type: "message",
    id: "msg",
    status: "completed",
    role: "assistant",
    content: [refusal],
  };
  const wire = {
    id: "r",
    object: "response",
    status: "completed",
    model: "m",
    output: [item],
  };
  const events = [
    { type: "response.created", response: { ...wire, status: "in_progress" } },
    {
      type: "response.output_item.added",
      output_index: 0,
      item: { ...item, status: "in_progress", content: [] },
    },
    {
      type: "response.content_part.added",
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: refusal,
    },
    {
      type: "response.content_part.done",
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: refusal,
    },
    { type: "response.output_item.done", output_index: 0, item },
    { type: "response.completed", response: wire },
  ] as unknown as ResponsesStreamEvent[];
  const decoder = new ResponsesStreamDecoder({ terminalFacts: true });
  const ir = events.flatMap((event) => decoder.Feed(event));
  ir.push(...decoder.Flush());
  const encoder = new InteractionsStreamEncoder({ terminalFacts: true });
  const applied = ir.map((event) => encoder.Apply(event));
  const output = applied.flatMap((result) => result.value);
  assert.equal(
    output.some((event) => event.event_type === "interaction.completed"),
    false,
  );
});
