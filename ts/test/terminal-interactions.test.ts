import assert from "node:assert/strict";
import test from "node:test";

import type { JsonObject, JsonValue } from "../src/json/index.js";
import {
  decodeResponse,
  decodeResponseJSONWithTerminal,
  decodeResponseWithTerminal,
} from "../src/google/interactions/index.js";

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
