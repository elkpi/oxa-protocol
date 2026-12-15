import assert from "node:assert/strict";
import test from "node:test";

import {
  bindSignature,
  callFingerprint,
  responseSignatureRef,
  signatureBindingMatches,
  signatureFingerprint,
  type Response,
} from "../src/ir/index.js";
import { jsonText, parseJson, type JsonObject } from "../src/json/index.js";
import {
  decodeResponseJSONWithSignatureBindings,
  decodeResponseWithSignatureBindings,
  GeminiStreamDecoder,
} from "../src/google/gemini/index.js";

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
