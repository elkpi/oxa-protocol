import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  classifyToolCalls,
  decodeEventStream,
  encodeEventStream,
  terminalNotEncodableLoss,
  validateTerminal,
  type Block,
  type MessageDelta,
  type StopReason,
  type Terminal,
} from "../src/ir/index.js";
import { jsonText } from "../src/json/index.js";

const textBlock: Block = { type: "text", text: "x" };
const toolBlock: Block = {
  type: "tool_use",
  id: "c",
  name: "f",
  input: jsonText("{}"),
};
const customBlock: Block = {
  type: "custom_tool_use",
  id: "c",
  name: "f",
  input: "x",
};
const applyPatchBlock: Block = {
  type: "apply_patch_tool_use",
  id: "p",
  status: "completed",
  operation: { type: "delete_file", path: "a" },
};

test("classifyToolCalls reports the call forms present", () => {
  assert.deepEqual(classifyToolCalls([textBlock]), {
    any: false,
    functionLike: false,
    function: false,
  });
  assert.deepEqual(classifyToolCalls([toolBlock]), {
    any: true,
    functionLike: true,
    function: true,
  });
  assert.deepEqual(classifyToolCalls([customBlock]), {
    any: true,
    functionLike: true,
    function: false,
  });
  assert.deepEqual(classifyToolCalls([applyPatchBlock]), {
    any: true,
    functionLike: false,
    function: false,
  });
  assert.deepEqual(
    classifyToolCalls([textBlock, applyPatchBlock, customBlock]),
    { any: true, functionLike: true, function: false },
  );
});

test("terminalNotEncodableLoss uses the closed-set detail", () => {
  assert.deepEqual(terminalNotEncodableLoss({ category: "cancelled" }), {
    path: "response.status",
    field: "status",
    reason: "unsupported-semantic",
    detail: 'terminal state "cancelled" has no equivalent on the target face',
  });
});

function assertTerminalMismatch(fn: () => void): void {
  assert.throws(fn, (error: unknown) => {
    return error instanceof OxaError && error.code === "ir-invariant";
  });
}

test("validateTerminal accepts matching category and stop reason", () => {
  const pairs: readonly [Terminal, StopReason][] = [
    [{ category: "completed" }, "end_turn"],
    [{ category: "requires_action" }, "tool_use"],
    [{ category: "incomplete" }, "max_tokens"],
    [{ category: "incomplete" }, "other"],
    [{ category: "failed" }, "other"],
    [{ category: "cancelled" }, "other"],
    [{ category: "budget_exceeded" }, "other"],
    [{ category: "refusal" }, "refusal"],
  ];
  for (const [terminal, stop] of pairs) {
    assert.doesNotThrow(() => validateTerminal(terminal, stop));
  }
  assertTerminalMismatch(() =>
    validateTerminal({ category: "completed" }, "tool_use"),
  );
  assertTerminalMismatch(() =>
    validateTerminal({ category: "failed" }, "end_turn"),
  );
  assertTerminalMismatch(() =>
    validateTerminal({ category: "refusal" }, "other"),
  );
});

test("validateTerminal binds the recognized incomplete native reasons", () => {
  assertTerminalMismatch(() =>
    validateTerminal(
      { category: "incomplete", native: "max_output_tokens" },
      "other",
    ),
  );
  assertTerminalMismatch(() =>
    validateTerminal(
      { category: "incomplete", native: "content_filter" },
      "max_tokens",
    ),
  );
  assert.doesNotThrow(() =>
    validateTerminal(
      { category: "incomplete", native: "max_output_tokens" },
      "max_tokens",
    ),
  );
  assert.doesNotThrow(() =>
    validateTerminal(
      { category: "incomplete", native: "content_filter" },
      "other",
    ),
  );
});

test("the terminal companion never enters IR JSON", () => {
  const document = encodeEventStream({
    events: [
      { type: "message_start", id: "r", model: "m" },
      {
        type: "message_delta",
        stop_reason: "other",
        usage: { input_tokens: 0n, output_tokens: 0n },
        terminal: { category: "failed", native: "failed" },
      },
      { type: "message_done" },
    ],
  });
  assert.equal(JSON.stringify(document).includes("terminal"), false);
  const back = decodeEventStream(document);
  assert.equal((back.events[1] as MessageDelta).terminal, undefined);
});
