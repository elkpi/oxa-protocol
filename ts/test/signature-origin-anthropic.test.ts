import assert from "node:assert/strict";
import test from "node:test";

import {
  responseSignatureRef,
  signatureBindingMatches,
  signatureFingerprint,
} from "../src/ir/index.js";
import { parseJson, type JsonObject } from "../src/json/index.js";
import {
  AnthropicStreamDecoder,
  decodeResponseJSONWithSignatureBindings,
  decodeResponseWithSignatureBindings,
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
