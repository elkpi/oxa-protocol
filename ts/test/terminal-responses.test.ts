import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import type { JsonObject } from "../src/json/index.js";
import {
  decodeResponse,
  decodeResponseJSONWithTerminal,
  decodeResponseWithTerminal,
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

test("unknown Responses status stays a structural error", () => {
  assert.throws(
    () => decodeResponseWithTerminal(response("queued")),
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
