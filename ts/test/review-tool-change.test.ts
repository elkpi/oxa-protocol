import assert from "node:assert/strict";
import test from "node:test";

import { encodeRequest as encodeAnthropic } from "../src/anthropic/messages/nonstream.js";
import { encodeRequest as encodeChatcompletions } from "../src/openai/chatcompletions/nonstream.js";
import { encodeRequest as encodeResponses } from "../src/openai/responses/nonstream.js";
import { encodeRequest as encodeGemini } from "../src/google/gemini/encode.js";
import { encodeRequest as encodeInteractions } from "../src/google/interactions/convert.js";
import {
  decodeRequestJSON,
  encodeRequest as encodeJev,
} from "../src/systemone/jev/nonstream.js";
import type { Request, ToolChangeGroup } from "../src/ir/types.js";

const base = decodeRequestJSON(
  '{"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}}',
).value;
const group: ToolChangeGroup = {
  message_index: 1,
  content_index: -1,
  parts: [
    {
      type: "tool_change",
      change: { op: "add", tool: { name: "f", input_schema: {} } },
    },
  ],
};

for (const [name, encode] of [
  ["gemini", encodeGemini],
  ["interactions", encodeInteractions],
  ["jev", encodeJev],
] as const) {
  test(`${name} rejects invalid positional tool changes`, () => {
    assert.doesNotThrow(() => encode({ ...base, tool_change_groups: [group] }));
    assert.throws(() =>
      encode({ ...base, tool_change_groups: [{ ...group, message_index: 2 }] }),
    );
    const bad = {
      ...group,
      parts: [
        {
          type: "tool_change",
          change: {
            op: "add",
            tool: { name: "f", input_schema: {} },
            ref: { type: "tool_reference", name: "f" },
          },
        },
      ],
    } as unknown as ToolChangeGroup;
    assert.throws(() =>
      encode({ ...base, tool_change_groups: [bad] } as Request),
    );
  });
}

for (const [name, encode] of [
  ["anthropic", encodeAnthropic],
  ["chatcompletions", encodeChatcompletions],
  ["responses", encodeResponses],
  ["gemini", encodeGemini],
  ["interactions", encodeInteractions],
  ["jev", encodeJev],
] as const) {
  test(`${name} rejects invalid compaction item placement`, () => {
    assert.doesNotThrow(() =>
      encode({
        ...base,
        compaction_items: [
          {
            encrypted_content: "cipher",
            after_message: -1,
            id: "cmp_1",
            created_by: "op",
          },
        ],
      }),
    );
    for (const item of [
      { encrypted_content: "cipher", after_message: -2 },
      { encrypted_content: "cipher", after_message: base.messages.length },
      { encrypted_content: "", after_message: -1 },
      { encrypted_content: "cipher", after_message: 0.5 },
      { encrypted_content: "cipher", after_message: -1, id: 5 },
      { encrypted_content: "cipher", after_message: -1, created_by: 5 },
    ]) {
      assert.throws(() =>
        encode({ ...base, compaction_items: [item] } as Request),
      );
    }
  });
}
