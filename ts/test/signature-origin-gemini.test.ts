import assert from "node:assert/strict";
import test from "node:test";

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
  type Response,
} from "../src/ir/index.js";
import {
  jsonText,
  parseJson,
  stringifyJson,
  type JsonObject,
} from "../src/json/index.js";
import {
  decodeResponseJSONWithSignatureBindings,
  decodeResponseWithSignatureBindings,
  encodeRequest,
  encodeRequestStrictSchema,
  GeminiStreamDecoder,
} from "../src/google/gemini/index.js";

type ToolUseBlock = Extract<Block, { type: "tool_use" }>;
type Event = Parameters<
  InstanceType<typeof GeminiStreamDecoder>["Feed"]
>[0] extends never
  ? never
  : ReturnType<InstanceType<typeof GeminiStreamDecoder>["Feed"]>[number];

function object(value: unknown): JsonObject {
  assert.ok(value !== null && typeof value === "object");
  return value as JsonObject;
}

test("Gemini explicit decode binds native signatures after merging", () => {
  const raw =
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"plan","thought":true,"thoughtSignature":"A"},{"text":"answer"},{"text":"","thoughtSignature":"B"},{"functionCall":{"name":"f","args":{}},"thoughtSignature":"C"}]},"finishReason":"STOP"}]}';
  const decoded = decodeResponseJSONWithSignatureBindings(raw, {
    expectedSignatureOrigin: "anthropic",
  });
  assert.equal(decoded.losses.length, 0);
  assert.equal(decoded.bindings.length, 3);
  assert.equal(decoded.value.content.length, 3);
  decoded.bindings.forEach((binding, index) => {
    assert.equal(binding.origin, "generate_content");
    assert.equal(
      signatureBindingMatches(
        binding,
        responseSignatureRef(index),
        decoded.value.content[index]!,
      ),
      true,
    );
  });
  const typed = decodeResponseWithSignatureBindings(object(parseJson(raw)));
  assert.deepEqual(typed.bindings, decoded.bindings);
  assert.throws(() =>
    decodeResponseJSONWithSignatureBindings(
      '{"responseId":"r","responseId":"s"}',
    ),
  );
});

test("Gemini stream collects closed-block bindings only when opted in", () => {
  for (const enabled of [true, false]) {
    const decoder = new GeminiStreamDecoder(
      enabled ? { signatureBindings: true } : {},
    );
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"start"},{"text":"","thoughtSignature":"S"},{"functionCall":{"id":"c","name":"f","args":{"x":1}},"thoughtSignature":"T"}]}}]}',
    );
    if (enabled)
      assert.equal(
        decoder.SignatureBindings().length,
        1,
        "buffered call published before finish or text not bound",
      );
    decoder.feedJSON(
      '{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}',
    );
    const bindings = decoder.SignatureBindings();
    if (!enabled) {
      assert.equal(bindings.length, 0);
      continue;
    }
    assert.equal(bindings.length, 2);
    assert.deepEqual(bindings[0]!.ref, responseSignatureRef(0));
    assert.equal(bindings[0]!.signatureFingerprint, signatureFingerprint("S"));
    assert.deepEqual(bindings[1]!.ref, responseSignatureRef(1));
    assert.equal(bindings[1]!.callId, "c");
    assert.equal(bindings[1]!.callFingerprint, callFingerprint("f", '{"x":1}'));
    assert.equal(bindings[1]!.signatureFingerprint, signatureFingerprint("T"));
    // The accessor returns a caller-owned snapshot.
    (bindings as unknown as { origin: string }[])[0]!.origin = "mutated";
    assert.equal(decoder.SignatureBindings()[0]!.origin, "generate_content");
  }
});

test("Gemini signature binding matches an IR tool block", () => {
  const response: Response = {
    id: "r",
    model: "m",
    content: [
      {
        type: "tool_use",
        id: "c",
        name: "f",
        input: jsonText('{"x":1}'),
        signature: "T",
      },
    ],
    stop_reason: "tool_use",
    usage: { input_tokens: 0n, output_tokens: 0n },
  };
  const binding = bindSignature(
    "generate_content",
    responseSignatureRef(0),
    response.content[0]!,
  );
  assert.ok(binding);
  assert.equal(
    signatureBindingMatches(
      binding,
      responseSignatureRef(0),
      response.content[0]!,
    ),
    true,
  );
});

test("Gemini request encoding gates signatures by origin and position", () => {
  const tool: ToolUseBlock = {
    type: "tool_use",
    id: "c",
    name: "f",
    input: jsonText("{ }"),
    signature: "SIG_CALL",
  };
  const request: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      { role: "assistant", content: [tool] },
      {
        role: "user",
        content: [{ type: "tool_result", tool_use_id: "c", content: [] }],
      },
    ],
  };
  const origin = "generate_content" as const;
  const binding = bindSignature(origin, requestSignatureRef(1, 0), tool);
  assert.ok(binding);
  const stale = {
    ...binding,
    callFingerprint: callFingerprint(tool.name, "{}"),
  };
  const foreign = { ...binding, origin: "interactions" as const };
  const cases: readonly {
    readonly name: string;
    readonly options: Parameters<typeof encodeRequest>[1];
    readonly allow: boolean;
  }[] = [
    { name: "legacy", options: {}, allow: true },
    { name: "bound", options: { signatureBindings: [binding] }, allow: true },
    {
      name: "declared",
      options: { expectedSignatureOrigin: origin },
      allow: true,
    },
    {
      name: "unverified",
      options: { signatureBindings: [] },
      allow: false,
    },
    {
      name: "invalid",
      options: { expectedSignatureOrigin: "google" as never },
      allow: false,
    },
    {
      name: "moved",
      options: {
        signatureBindings: [
          moveSignatureBinding(binding, requestSignatureRef(1, 1)),
        ],
      },
      allow: false,
    },
    {
      name: "stale",
      options: {
        signatureBindings: [stale],
        expectedSignatureOrigin: origin,
      },
      allow: false,
    },
    {
      name: "foreign",
      options: {
        expectedSignatureOrigin: origin,
        signatureBindings: [foreign],
      },
      allow: false,
    },
  ];
  for (const tc of cases) {
    for (const encode of [encodeRequest, encodeRequestStrictSchema]) {
      const result = encode(request, tc.options);
      assert.ok(result.value, tc.name);
      const raw = stringifyJson(result.value);
      assert.equal(
        raw.includes(tool.signature!),
        tc.allow,
        `${tc.name}: signature`,
      );
      assert.equal(
        raw.includes('"thoughtSignature"'),
        tc.allow,
        `${tc.name}: field`,
      );
      if (tc.allow) assert.equal(result.losses.length, 0, tc.name);
      else {
        assert.equal(result.losses.length, 1, tc.name);
        assert.equal(
          result.losses[0]!.path,
          "messages[1].content[0].signature",
          tc.name,
        );
        assert.equal(result.losses[0]!.reason, "unmapped-field", tc.name);
        assert.equal(
          result.losses[0]!.detail?.includes(tool.signature!),
          false,
          tc.name,
        );
      }
    }
  }
  assert.throws(() =>
    encodeRequest(request, { signatureBindings: [binding, binding] }),
  );
  const { signature: _signature, ...unsignedTool } = tool;
  const unsignedRequest: Request = {
    ...request,
    messages: [
      request.messages[0]!,
      { role: "assistant", content: [unsignedTool] },
      request.messages[2]!,
    ],
  };
  const unsigned = encodeRequest(unsignedRequest, {
    signatureBindings: [binding],
  });
  assert.equal(
    stringifyJson(unsigned.value).includes("thoughtSignature"),
    false,
  );
  assert.equal(unsigned.losses.length, 1);
  assert.equal(unsigned.losses[0]!.reason, "degraded");
});

test("Gemini request encoding gates at original positions after merging", () => {
  const text = {
    type: "text" as const,
    text: "A",
    signature: "TEXT",
  };
  const thought = {
    type: "thinking" as const,
    thinking: "B",
    signature: "THINK",
  };
  const request: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      { role: "assistant", content: [text] },
      { role: "assistant", content: [thought] },
    ],
  };
  const binding = bindSignature(
    "generate_content",
    requestSignatureRef(2, 0),
    thought,
  );
  assert.ok(binding);
  const result = encodeRequest(request, { signatureBindings: [binding] });
  assert.equal(result.losses.length, 1);
  assert.equal(result.losses[0]!.path, "messages[1].content[0].signature");
  const contents = result.value.contents as readonly JsonObject[];
  assert.equal(contents.length, 2);
  const parts = contents[1]!.parts as readonly JsonObject[];
  assert.equal(parts.length, 2);
  assert.equal(parts[0]!.thoughtSignature, undefined);
  assert.equal(parts[1]!.thoughtSignature, "THINK");
});

test("a failed chunk commits nothing and can be retried", () => {
  const decoder = new GeminiStreamDecoder({ signatureBindings: true });
  decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"x"}]}}]}',
  );
  assert.throws(
    () =>
      decoder.feedJSON(
        '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"},{"functionCall":{"id":"c","name":"f","args":{}}}]}}]}',
      ),
    /duplicate function call id/,
  );
  assert.equal(decoder.SignatureBindings().length, 0);
  assert.equal(decoder.Losses().length, 0);
  // The terminal chunk must not replay the failed batch's buffered call.
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}',
  );
  decoder.Flush();
  for (const event of events) {
    if (
      event.type === "content_block_start" &&
      event.block.type === "tool_use"
    ) {
      assert.equal(
        event.block.type,
        "tool_use",
        "unreachable: the filter above checked",
      );
      assert.equal(
        event.block.signature,
        undefined,
        "failed batch replayed a signed call",
      );
    }
  }
  assert.equal(decoder.SignatureBindings().length, 0);
  assert.equal(decoder.Losses().length, 0);

  // The corrected chunk commits cleanly.
  const retried = new GeminiStreamDecoder({ signatureBindings: true });
  retried.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"x"}]}}]}',
  );
  assert.throws(
    () =>
      retried.feedJSON(
        '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"},{"functionCall":{"id":"c","name":"f","args":{}}}]}}]}',
      ),
    /duplicate function call id/,
  );
  retried.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"}]}}]}',
  );
  const batch = retried.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}',
  );
  retried.Flush();
  const calls = batch.filter(
    (event): event is Extract<Event, { type: "content_block_start" }> =>
      event.type === "content_block_start" && event.block.type === "tool_use",
  );
  assert.equal(calls.length, 1);
  assert.equal(
    calls[0]!.block.type,
    "tool_use",
    "unreachable: the filter above checked",
  );
  assert.equal(
    calls[0]!.block.signature,
    "T",
    "retried call lost its signature",
  );
  assert.equal(retried.SignatureBindings().length, 1);
  assert.equal(retried.Losses().length, 0);
});

test("a rejected signature-only empty text block disappears after merging", () => {
  // Two adjacent assistant turns merge; the empty text block with a
  // signature-only credential is the sole block of its ORIGINAL message, so
  // after a rejection it must disappear rather than render {"text":""}
  // (spec/18 N-GM-26/27, spec/01 §3.10).
  const history: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      { role: "assistant", content: [{ type: "text", text: "A" }] },
      {
        role: "assistant",
        content: [{ type: "text", text: "", signature: "probe-token" }],
      },
    ],
  };
  const legacy = encodeRequest(history, {});
  const legacyContents = legacy.value.contents as JsonObject[];
  assert.equal((legacyContents[1]!.parts as unknown[]).length, 2);
  const rejected = encodeRequest(history, { signatureBindings: [] });
  assert.equal(rejected.losses.length, 1);
  const rejectedContents = rejected.value.contents as JsonObject[];
  assert.equal(
    (rejectedContents[1]!.parts as unknown[]).length,
    1,
    "the rejected signature-only block must vanish",
  );
  assert.equal(JSON.stringify(rejected.value).includes("probe-token"), false);
});

test("two id-less native calls in one history keep their turn pairing", () => {
  // Two id-less GenerateContent turns synthesize the same gemini_call_0_0 id.
  // The synthesized id is positional within one turn, so a later function
  // response cannot address the second call by id: the request must be a
  // structural error, not a silent rename to the second call's name.
  const history: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      {
        role: "assistant",
        content: [
          {
            type: "tool_use",
            id: "gemini_call_0_0",
            name: "weather",
            input: jsonText("{}"),
          },
        ],
      },
      {
        role: "user",
        content: [
          {
            type: "tool_result",
            tool_use_id: "gemini_call_0_0",
            content: [{ type: "text", text: "18 C" }],
          },
        ],
      },
      {
        role: "assistant",
        content: [
          {
            type: "tool_use",
            id: "gemini_call_0_0",
            name: "clock",
            input: jsonText("{}"),
          },
        ],
      },
      {
        role: "user",
        content: [
          {
            type: "tool_result",
            tool_use_id: "gemini_call_0_0",
            content: [{ type: "text", text: "10:00" }],
          },
        ],
      },
    ],
  };
  assert.throws(
    () => encodeRequest(history, {}),
    /duplicate tool-use id/,
    "duplicate synthesized ids across turns must be structural",
  );
});

test("Gemini treats null thoughtSignature fields as absent", () => {
  const raw =
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"answer","thoughtSignature":null},{"text":"plan","thought":true,"thoughtSignature":null},{"functionCall":{"name":"f","args":{}},"thoughtSignature":null}]},"finishReason":"STOP"}]}';
  const decoded = decodeResponseJSONWithSignatureBindings(raw);
  assert.equal(decoded.losses.length, 0);
  assert.equal(decoded.bindings.length, 0);
  assert.deepEqual(decoded.value.content, [
    { type: "text", text: "answer" },
    { type: "thinking", thinking: "plan" },
    { type: "tool_use", id: "gemini_call_0_2", name: "f", input: "{}" },
  ]);

  const decoder = new GeminiStreamDecoder({ signatureBindings: true });
  const events = decoder.feedJSON(
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":null}]},"finishReason":"STOP"}]}',
  );
  decoder.Flush();
  assert.equal(decoder.SignatureBindings().length, 0);
  assert.equal(decoder.Losses().length, 0);
  const calls = events.filter(
    (event): event is Extract<Event, { type: "content_block_start" }> =>
      event.type === "content_block_start" && event.block.type === "tool_use",
  );
  assert.equal(calls.length, 1);
  assert.equal(
    calls[0]!.block.type,
    "tool_use",
    "unreachable: the filter above checked",
  );
  assert.equal(calls[0]!.block.signature, undefined);

  assert.throws(() =>
    decodeResponseJSONWithSignatureBindings(
      '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"x","thoughtSignature":5}]},"finishReason":"STOP"}]}',
    ),
  );
});
