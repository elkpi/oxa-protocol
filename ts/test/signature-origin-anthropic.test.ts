import assert from "node:assert/strict";
import test from "node:test";

import {
  bindSignature,
  moveSignatureBinding,
  requestSignatureRef,
  responseSignatureRef,
  signatureBindingMatches,
  signatureFingerprint,
  type Request,
} from "../src/ir/index.js";
import {
  parseJson,
  stringifyJson,
  type JsonObject,
} from "../src/json/index.js";
import {
  AnthropicStreamDecoder,
  decodeResponseJSONWithSignatureBindings,
  decodeResponseWithSignatureBindings,
  encodeRequest,
  encodeRequestStrictSchema,
} from "../src/anthropic/messages/index.js";

function object(value: unknown): JsonObject {
  assert.ok(value !== null && typeof value === "object");
  return value as JsonObject;
}

test("Anthropic explicit decode binds native thinking signatures", () => {
  const raw =
    '{"id":"r","type":"message","role":"assistant","model":"m","content":[{"type":"thinking","thinking":"plan","signature":"S"},{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}}';
  const decoded = decodeResponseJSONWithSignatureBindings(raw);
  assert.equal(decoded.losses.length, 0);
  assert.equal(decoded.bindings.length, 1);
  assert.equal(decoded.bindings[0]!.origin, "anthropic");
  assert.equal(
    signatureBindingMatches(
      decoded.bindings[0]!,
      responseSignatureRef(0),
      decoded.value.content[0]!,
    ),
    true,
  );
  const typed = decodeResponseWithSignatureBindings(object(parseJson(raw)));
  assert.deepEqual(typed.bindings, decoded.bindings);
});

test("Anthropic stream publishes thinking bindings at content_block_stop", () => {
  const typed = decodeResponseJSONWithSignatureBindings(
    '{"id":"r","type":"message","role":"assistant","model":"m","content":[{"type":"thinking","thinking":"plan","signature":"S"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}}',
  );
  const decoder = new AnthropicStreamDecoder({ signatureBindings: true });
  for (const event of [
    '{"type":"message_start","message":{"id":"r","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":0,"output_tokens":0}}}',
    '{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}',
    '{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}',
    '{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"S"}}',
  ]) {
    decoder.feedJSON(event);
    assert.equal(decoder.SignatureBindings().length, 0);
  }
  decoder.feedJSON('{"type":"content_block_stop","index":0}');
  assert.deepEqual(decoder.SignatureBindings(), typed.bindings);
  assert.equal(
    decoder.SignatureBindings()[0]!.signatureFingerprint,
    signatureFingerprint("S"),
  );
  const legacy = new AnthropicStreamDecoder();
  legacy.feedJSON(
    '{"type":"message_start","message":{"id":"r","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":0,"output_tokens":0}}}',
  );
  assert.deepEqual(legacy.SignatureBindings(), []);
});

test("Anthropic request encoding gates thinking signatures by origin", () => {
  const thought = {
    type: "thinking" as const,
    thinking: "plan",
    signature: "SIG",
  };
  const request: Request = {
    model: "m",
    params: { max_tokens: 10n },
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      {
        role: "assistant",
        content: [thought, { type: "thinking", thinking: "unsigned" }],
      },
    ],
  };
  const binding = bindSignature(
    "anthropic",
    requestSignatureRef(1, 0),
    thought,
  );
  assert.ok(binding);
  for (const options of [
    { signatureBindings: [binding] },
    { expectedSignatureOrigin: "anthropic" as const },
  ]) {
    for (const encode of [encodeRequest, encodeRequestStrictSchema]) {
      const result = encode(request, options);
      assert.ok(result.value);
      assert.equal(
        stringifyJson(result.value).includes('"signature":"SIG"'),
        true,
      );
      assert.equal(result.losses.length, 1);
      assert.equal(result.losses[0]!.reason, "degraded");
    }
  }
  for (const options of [
    { signatureBindings: [] },
    { expectedSignatureOrigin: "interactions" as const },
    {
      signatureBindings: [
        moveSignatureBinding(binding, requestSignatureRef(1, 1)),
      ],
    },
  ]) {
    for (const encode of [encodeRequest, encodeRequestStrictSchema]) {
      const result = encode(request, options);
      assert.ok(result.value);
      const raw = stringifyJson(result.value);
      assert.equal(raw.includes('"signature"'), false);
      assert.equal(raw.includes('"plan"'), true);
      assert.equal(result.losses.length, 2);
      assert.equal(result.losses[0]!.reason, "unmapped-field");
      assert.equal(result.losses[1]!.reason, "degraded");
    }
  }
});

test("Anthropic string shorthand still reports the text signature loss", () => {
  const request: Request = {
    model: "m",
    params: { max_tokens: 100n },
    messages: [
      {
        role: "user",
        content: [{ type: "text", text: "Weather?", signature: "SIG_TEXT" }],
      },
    ],
  };
  // Default and checked conversion agree: text has no host field, so the
  // signature is omitted with exactly one loss instead of silently dropped.
  for (const options of [
    {},
    { signatureBindings: [] },
    { expectedSignatureOrigin: "anthropic" as const },
  ]) {
    const result = encodeRequest(request, options);
    assert.deepEqual(result.value, {
      model: "m",
      max_tokens: { kind: "number", token: "100", isInteger: true },
      messages: [{ role: "user", content: "Weather?" }],
    });
    assert.deepEqual(
      result.losses.map(({ path, field, reason }) => ({
        path,
        field,
        reason,
      })),
      [
        {
          path: "messages[0].content[0].signature",
          field: "signature",
          reason: "unmapped-field",
        },
      ],
    );
  }
});

test("Anthropic treats null signature fields as absent", () => {
  const decoded = decodeResponseJSONWithSignatureBindings(
    '{"id":"r","type":"message","role":"assistant","model":"m","content":[{"type":"thinking","thinking":"plan","signature":null}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}}',
  );
  assert.equal(decoded.losses.length, 0);
  assert.equal(decoded.bindings.length, 0);
  assert.deepEqual(decoded.value.content, [
    { type: "thinking", thinking: "plan" },
  ]);

  const decoder = new AnthropicStreamDecoder({ signatureBindings: true });
  decoder.feedJSON(
    '{"type":"message_start","message":{"id":"r","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":0,"output_tokens":0}}}',
  );
  assert.deepEqual(
    decoder.feedJSON(
      '{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":null}}',
    ),
    [
      {
        type: "content_block_start",
        index: 0,
        block: { type: "thinking", thinking: "" },
      },
    ],
  );
  assert.throws(
    () =>
      decoder.feedJSON(
        '{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":null}}',
      ),
    /signature_delta without signature/,
  );
  decoder.feedJSON(
    '{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"S"}}',
  );
  decoder.feedJSON('{"type":"content_block_stop","index":0}');
  assert.equal(decoder.SignatureBindings().length, 1);
  assert.equal(
    decoder.SignatureBindings()[0]!.signatureFingerprint,
    signatureFingerprint("S"),
  );

  assert.throws(() =>
    decodeResponseJSONWithSignatureBindings(
      '{"id":"r","type":"message","role":"assistant","model":"m","content":[{"type":"thinking","thinking":"plan","signature":5}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}}',
    ),
  );
});
