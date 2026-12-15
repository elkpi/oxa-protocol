import assert from "node:assert/strict";
import test from "node:test";

import {
  callFingerprint,
  responseSignatureRef,
  signatureBindingMatches,
  signatureFingerprint,
} from "../src/ir/index.js";
import { parseJson, type JsonObject } from "../src/json/index.js";
import {
  ChatCompletionsStreamDecoder,
  decodeResponseJSONWithSignatureBindings,
  decodeResponseWithSignatureBindings,
  type ChatCompletionsChunk,
} from "../src/openai/chatcompletions/index.js";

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
