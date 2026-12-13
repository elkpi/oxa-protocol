import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  terminalNotEncodableLoss,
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
      status: "budget_exceeded",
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
