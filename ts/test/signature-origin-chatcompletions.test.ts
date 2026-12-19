import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  bindSignature,
  callFingerprint,
  moveSignatureBinding,
  requestSignatureRef,
  responseSignatureRef,
  signatureBindingMatches,
  signatureFingerprint,
  type Block,
  type Request,
} from "../src/ir/index.js";
import {
  jsonText,
  parseJson,
  stringifyJson,
  type JsonObject,
} from "../src/json/index.js";
import {
  ChatCompletionsStreamDecoder,
  decodeResponseJSONWithSignatureBindings,
  decodeResponseWithSignatureBindings,
  encodeRequest,
  encodeRequestStrictSchema,
  type ChatCompletionsChunk,
} from "../src/openai/chatcompletions/index.js";

type ToolUseBlock = Extract<Block, { type: "tool_use" }>;

function object(value: unknown): JsonObject {
  assert.ok(value !== null && typeof value === "object");
  return value as JsonObject;
}

test("Chat explicit decode requires a valid declared origin for bindings", () => {
  const raw =
    '{"id":"r","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok","tool_calls":[{"id":"c","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"S"}}}]},"finish_reason":"tool_calls"}]}';
  const cases = [
    { options: {}, want: 0 },
    { options: { expectedSignatureOrigin: "google" as never }, want: 0 },
    {
      options: { expectedSignatureOrigin: "generate_content" as const },
      want: 1,
    },
  ];
  for (const tc of cases) {
    const decoded = decodeResponseJSONWithSignatureBindings(raw, tc.options);
    assert.equal(decoded.losses.length, 0);
    assert.equal(decoded.bindings.length, tc.want);
    const block = decoded.value.content[1]!;
    assert.equal(block.type, "tool_use");
    if (block.type === "tool_use") assert.equal(block.signature, "S");
    if (tc.want === 1) {
      assert.equal(decoded.bindings[0]!.origin, "generate_content");
      assert.equal(
        signatureBindingMatches(
          decoded.bindings[0]!,
          responseSignatureRef(1),
          block,
        ),
        true,
      );
    }
    const typed = decodeResponseWithSignatureBindings(
      object(parseJson(raw)),
      tc.options,
    );
    assert.deepEqual(typed.bindings, decoded.bindings);
  }
});

test("Chat stream publishes compat bindings at Flush for closed tool blocks", () => {
  const decoder = new ChatCompletionsStreamDecoder({
    signatureBindings: true,
    expectedSignatureOrigin: "generate_content",
  });
  const chunks: readonly ChatCompletionsChunk[] = [
    {
      id: "r",
      model: "m",
      choices: [
        {
          index: 0,
          delta: { role: "assistant", content: "ok" },
          finish_reason: null,
        },
      ],
    },
    {
      id: "r",
      model: "m",
      choices: [
        {
          index: 0,
          delta: {
            tool_calls: [
              {
                index: 0,
                id: "c",
                type: "function",
                function: { name: "f", arguments: "{" },
              },
            ],
          },
          finish_reason: null,
        },
      ],
    },
    {
      id: "r",
      model: "m",
      choices: [
        {
          index: 0,
          delta: {
            tool_calls: [
              {
                index: 0,
                function: { arguments: "}" },
                extra_content: {
                  google: { thought_signature: "S" },
                },
              },
            ],
          },
          finish_reason: "tool_calls",
        },
      ],
    },
  ];
  for (const chunk of chunks) {
    decoder.Feed(chunk);
    assert.equal(decoder.SignatureBindings().length, 0);
  }
  decoder.Flush();
  const bindings = decoder.SignatureBindings();
  assert.equal(bindings.length, 1);
  assert.deepEqual(bindings[0]!.ref, responseSignatureRef(1));
  assert.equal(bindings[0]!.callFingerprint, callFingerprint("f", "{}"));
  assert.equal(bindings[0]!.signatureFingerprint, signatureFingerprint("S"));

  const unverified = new ChatCompletionsStreamDecoder({
    signatureBindings: true,
  });
  const unverifiedChunks: readonly ChatCompletionsChunk[] = [
    {
      id: "r",
      model: "m",
      choices: [
        {
          index: 0,
          delta: {
            tool_calls: [
              {
                index: 0,
                id: "c",
                type: "function",
                function: { name: "f", arguments: "{}" },
                extra_content: { google: { thought_signature: "S" } },
              },
            ],
          },
          finish_reason: "tool_calls",
        },
      ],
    },
  ];
  for (const chunk of unverifiedChunks) unverified.Feed(chunk);
  const events = unverified.Flush();
  assert.equal(unverified.SignatureBindings().length, 0);
  const start = events.find((event) => event.type === "content_block_start");
  assert.ok(start !== undefined && start.type === "content_block_start");
  assert.equal(
    start.block.type === "tool_use" ? start.block.signature : undefined,
    "S",
  );
});

test("Chat request encoding gates compat tool signatures only when enabled", () => {
  const tool: ToolUseBlock = {
    type: "tool_use",
    id: "c",
    name: "f",
    input: jsonText("{}"),
    signature: "T",
  };
  const request: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      {
        role: "assistant",
        content: [{ type: "text", text: "A", signature: "S" }, tool],
      },
      {
        role: "user",
        content: [{ type: "tool_result", tool_use_id: "c", content: [] }],
      },
    ],
  };
  const binding = bindSignature(
    "generate_content",
    requestSignatureRef(1, 1),
    tool,
  );
  assert.ok(binding);
  const cases: readonly {
    readonly name: string;
    readonly options: Parameters<typeof encodeRequest>[1];
    readonly allow: boolean;
  }[] = [
    {
      name: "standard",
      options: { signatureBindings: [binding] },
      allow: false,
    },
    { name: "compat", options: { geminiCompatOutput: true }, allow: true },
    {
      name: "bound",
      options: {
        signatureBindings: [binding],
        geminiCompatOutput: true,
      },
      allow: true,
    },
    {
      name: "declared",
      options: {
        expectedSignatureOrigin: "generate_content",
        geminiCompatOutput: true,
      },
      allow: true,
    },
    {
      name: "foreign",
      options: {
        expectedSignatureOrigin: "interactions",
        geminiCompatOutput: true,
      },
      allow: false,
    },
    {
      name: "empty",
      options: { signatureBindings: [], geminiCompatOutput: true },
      allow: false,
    },
    {
      name: "moved",
      options: {
        signatureBindings: [
          moveSignatureBinding(binding, requestSignatureRef(1, 0)),
        ],
        geminiCompatOutput: true,
      },
      allow: false,
    },
  ];
  for (const tc of cases) {
    for (const encode of [encodeRequest, encodeRequestStrictSchema]) {
      const result = encode(request, tc.options);
      assert.ok(result.value, tc.name);
      const messages = result.value.messages as readonly JsonObject[];
      const assistant = messages[1]!;
      const calls = assistant.tool_calls as readonly JsonObject[];
      const call = calls[0]!;
      const extra = call.extra_content as
        | { google?: { thought_signature?: string } }
        | undefined;
      const signature = extra?.google?.thought_signature;
      assert.equal(signature, tc.allow ? tool.signature : undefined, tc.name);
      assert.equal(
        result.losses[0]!.path,
        "messages[1].content[0].signature",
        tc.name,
      );
      if (tc.allow) {
        assert.equal(result.losses.length, 1, tc.name);
      } else {
        assert.equal(result.losses.length, 2, tc.name);
        assert.equal(
          result.losses[1]!.path,
          "messages[1].content[1].signature",
          tc.name,
        );
        assert.equal(result.losses[1]!.reason, "unmapped-field", tc.name);
        assert.equal(
          stringifyJson(result.value).includes("thought_signature"),
          false,
          tc.name,
        );
        assert.equal(
          result.losses[1]!.detail?.includes(tool.signature!) ?? false,
          false,
          tc.name,
        );
      }
    }
  }
});

test("Chat checked encoding adds the INV-3 call identity check", () => {
  const call: ToolUseBlock = {
    type: "tool_use",
    id: "c",
    name: "f",
    input: jsonText("{}"),
  };
  const result = { type: "text" as const, text: "r" };
  const duplicateCall: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      { role: "assistant", content: [call, call] },
      {
        role: "user",
        content: [
          { type: "tool_result", tool_use_id: "c", content: [result] },
          { type: "tool_result", tool_use_id: "c", content: [result] },
        ],
      },
    ],
  };
  const callInUser: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      { role: "user", content: [call] },
    ],
  };
  for (const request of [duplicateCall, callInUser]) {
    // Default conversion does not gain the checked-path validation.
    assert.doesNotThrow(() => encodeRequest(request));
    assert.throws(
      () =>
        encodeRequest(request, {
          geminiCompatOutput: true,
          signatureBindings: [],
        }),
      (error: unknown) =>
        error instanceof OxaError && error.code === "invalid-input",
    );
  }
});

test("a failed chunk commits nothing and can be retried", () => {
  const decoder = new ChatCompletionsStreamDecoder({
    signatureBindings: true,
    expectedSignatureOrigin: "generate_content",
  });
  decoder.feedJSON(
    '{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}',
  );
  assert.throws(
    () =>
      decoder.feedJSON(
        '{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"T"}}},{"index":0,"id":"other"}]}}]}',
      ),
    /conflicting IDs/,
  );
  decoder.feedJSON(
    '{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}',
  );
  const events = decoder.Flush();
  for (const event of events) {
    if (
      event.type === "content_block_start" &&
      event.block.type === "tool_use"
    ) {
      assert.equal(
        event.block.signature,
        undefined,
        "failed batch replayed a signed call",
      );
    }
  }
  assert.equal(decoder.SignatureBindings().length, 0);
  assert.equal(decoder.Losses().length, 0);
});

test("a duplicate finish_reason chunk commits nothing", () => {
  const decoder = new ChatCompletionsStreamDecoder({
    signatureBindings: true,
    expectedSignatureOrigin: "generate_content",
  });
  decoder.feedJSON(
    '{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}',
  );
  decoder.feedJSON(
    '{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}',
  );
  assert.throws(
    () =>
      decoder.feedJSON(
        '{"id":"m","model":"m","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"T"}}}]}}]}',
      ),
    /duplicate finish_reason/,
  );
  const events = decoder.Flush();
  for (const event of events) {
    if (
      event.type === "content_block_start" &&
      event.block.type === "tool_use"
    ) {
      assert.equal(
        event.block.signature,
        undefined,
        "failed batch replayed a signed call",
      );
    }
  }
  assert.equal(decoder.SignatureBindings().length, 0);
  assert.equal(decoder.Losses().length, 0);
});

test("a failed chunk leaves no stale loss snapshot", () => {
  const declare =
    '{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}';
  const failing =
    '{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":1,"type":"mystery"},{"index":5,"id":"x"}]}}]}';
  const finish =
    '{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}';
  for (const readBefore of [true, false]) {
    const decoder = new ChatCompletionsStreamDecoder();
    decoder.feedJSON(declare);
    if (readBefore) assert.deepEqual(decoder.Losses(), []);
    assert.throws(() => decoder.feedJSON(failing), /consecutive|tool_calls/);
    assert.deepEqual(
      decoder.Losses(),
      [],
      `readBefore=${readBefore}: failed chunk left a stale loss snapshot`,
    );
    assert.deepEqual(decoder.LossesSince(), [], `readBefore=${readBefore}`);
    decoder.feedJSON(finish);
    decoder.Flush();
    assert.deepEqual(
      decoder.Losses(),
      [],
      `readBefore=${readBefore} after flush`,
    );
  }
});
