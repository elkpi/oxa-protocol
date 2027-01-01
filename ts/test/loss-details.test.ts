import assert from "node:assert/strict";
import test from "node:test";

import {
  decodeRequest as decodeIrRequest,
  decodeResponse as decodeIrResponse,
} from "../src/ir/index.js";
import { parseJson } from "../src/json/index.js";
import type { Loss } from "../src/loss.js";
import {
  encodeRequest as encodeGemini,
  encodeResponse as encodeGeminiResponse,
} from "../src/google/gemini/encode.js";
import {
  encodeRequest as encodeInteractions,
  encodeResponse as encodeInteractionsResponse,
} from "../src/google/interactions/convert.js";
import {
  decodeRequestJSON as decodeJevRequestJSON,
  encodeRequest as encodeJev,
  encodeResponse as encodeJevResponse,
} from "../src/systemone/jev/nonstream.js";
import type { Request } from "../src/ir/types.js";

const COMPACTION_ITEM_DETAIL =
  "Responses compaction item cannot be represented on the target face";
const annotation = {
  source: "anthropic",
  kind: "cache_control",
  value: '{"type":"ephemeral"}',
};

function assertDetail(
  losses: readonly Loss[],
  path: string,
  expected: string,
): void {
  const loss = losses.find((item) => item.path === path);
  assert.ok(loss, `missing loss at ${path}: ${JSON.stringify(losses)}`);
  assert.equal(loss.detail, expected, path);
}

test("interactions request losses use fixed details", () => {
  const request = decodeIrRequest(
    parseJson(
      JSON.stringify({
        specVersion: "0.3.0",
        model: "m",
        system: [{ type: "text", text: "sys", native: [annotation] }],
        messages: [
          {
            role: "user",
            content: [
              { type: "compaction", content: null },
              { type: "text", text: "hi" },
            ],
          },
        ],
        metadata: { user_id: "opaque" },
        compaction_items: [{ encrypted_content: "cipher", after_message: -1 }],
        tool_change_groups: [
          {
            message_index: 1,
            content_index: -1,
            parts: [
              {
                type: "tool_change",
                change: {
                  op: "add",
                  tool: {
                    name: "f",
                    input_schema: { type: "object" },
                    native: [annotation],
                  },
                  extra: { future: true },
                },
              },
            ],
          },
        ],
      }),
    ),
  );
  const { losses } = encodeInteractions(request);
  assertDetail(
    losses,
    "system[0].native[0]",
    "Interactions has no native annotation representation",
  );
  assertDetail(
    losses,
    "messages[0].content[0]",
    "Anthropic compaction block cannot be represented on the target face",
  );
  assertDetail(losses, "metadata", "Interactions has no metadata field");
  assertDetail(losses, "compaction_items[0]", COMPACTION_ITEM_DETAIL);
  assertDetail(
    losses,
    "tool_change_groups[0].parts[0].change.tool.native[0]",
    "Interactions has no native annotation representation",
  );
  assertDetail(
    losses,
    "tool_change_groups[0].parts[0].change.extra",
    "source-native tool change extension cannot be represented on the target face",
  );
});

test("gemini request losses use fixed details", () => {
  const request = decodeIrRequest(
    parseJson(
      JSON.stringify({
        specVersion: "0.3.0",
        model: "m",
        system: [{ type: "text", text: "sys", native: [annotation] }],
        messages: [
          {
            role: "user",
            content: [
              { type: "compaction", content: null },
              { type: "text", text: "hi" },
            ],
          },
        ],
        compaction_items: [{ encrypted_content: "cipher", after_message: -1 }],
      }),
    ),
  );
  const { losses } = encodeGemini(request);
  assertDetail(
    losses,
    "system[0].native.cache_control",
    "Gemini cache_control has no IR equivalent",
  );
  assertDetail(
    losses,
    "messages[0].content[0]",
    "Anthropic compaction block cannot be represented on the target face",
  );
  assertDetail(losses, "compaction_items[0]", COMPACTION_ITEM_DETAIL);
});

test("jev request losses use fixed details", () => {
  const base = decodeJevRequestJSON(
    '{"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}}',
  ).value;
  const request: Request = {
    ...base,
    system: [{ type: "text", text: "sys", native: [annotation] }],
    compaction_items: [{ encrypted_content: "cipher", after_message: 0 }],
  };
  const { losses } = encodeJev(request);
  assertDetail(
    losses,
    "system[0].native[0]",
    "Jev has no native annotation representation",
  );
  assertDetail(losses, "compaction_items[0]", COMPACTION_ITEM_DETAIL);
});

test("compaction item responses use the fixed detail on every target", () => {
  const response = decodeIrResponse(
    parseJson(
      JSON.stringify({
        specVersion: "0.3.0",
        id: "r",
        model: "m",
        content: [
          { type: "compaction_item", encrypted_content: "cipher" },
          { type: "text", text: '{"q":1}' },
        ],
        stop_reason: "end_turn",
        usage: { input_tokens: 1, output_tokens: 1 },
      }),
    ),
  );
  for (const encode of [
    encodeGeminiResponse,
    encodeInteractionsResponse,
    encodeJevResponse,
  ]) {
    const { losses } = encode(response);
    assertDetail(losses, "content[0]", COMPACTION_ITEM_DETAIL);
  }
});
