import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  bindSignature,
  callFingerprint,
  requestSignatureRef,
  responseSignatureRef,
  signatureBindingMatches,
  signatureFingerprint,
  type Request,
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
  InteractionsStreamDecoder,
} from "../src/google/interactions/index.js";

function object(value: unknown): JsonObject {
  assert.ok(value !== null && typeof value === "object");
  return value as JsonObject;
}

test("Interactions explicit decode binds native thought signatures", () => {
  const raw =
    '{"id":"r","model":"m","status":"completed","steps":[{"type":"thought","signature":"S"}]}';
  const decoded = decodeResponseJSONWithSignatureBindings(raw);
  assert.equal(decoded.losses.length, 0);
  assert.equal(decoded.bindings.length, 1);
  assert.equal(decoded.bindings[0]!.origin, "interactions");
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

test("Interactions stream publishes bindings only at successful block stops", () => {
  const typed = decodeResponseJSONWithSignatureBindings(
    '{"id":"r","model":"m","status":"completed","steps":[{"type":"thought","signature":"S"}]}',
  );
  const decoder = new InteractionsStreamDecoder({
    signatureBindings: true,
    terminalFacts: true,
  });
  for (const event of [
    '{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}',
    '{"event_type":"step.start","index":4,"step":{"type":"thought"}}',
    '{"event_type":"step.delta","index":4,"delta":{"type":"thought_signature","signature":"S"}}',
  ]) {
    decoder.Feed(object(parseJson(event)));
  }
  assert.throws(() =>
    decoder.Feed(object(parseJson('{"event_type":"step.stop","index":5}'))),
  );
  assert.equal(decoder.SignatureBindings().length, 0);
  decoder.Feed(object(parseJson('{"event_type":"step.stop","index":4}')));
  assert.deepEqual(decoder.SignatureBindings(), typed.bindings);

  for (const event of [
    '{"event_type":"step.start","index":7,"step":{"type":"function_call","id":"call","name":"f"}}',
    '{"event_type":"step.delta","index":7,"delta":{"type":"arguments_delta","arguments":"{ }"}}',
    '{"event_type":"step.delta","index":7,"delta":{"type":"thought_signature","signature":"T"}}',
    '{"event_type":"step.stop","index":7}',
  ]) {
    decoder.Feed(object(parseJson(event)));
  }
  const bindings = decoder.SignatureBindings();
  assert.equal(bindings.length, 2);
  assert.equal(bindings[1]!.origin, "interactions");
  assert.deepEqual(bindings[1]!.ref, responseSignatureRef(1));
  assert.equal(bindings[1]!.callFingerprint, callFingerprint("f", "{ }"));
  assert.equal(bindings[1]!.signatureFingerprint, signatureFingerprint("T"));
  const legacy = new InteractionsStreamDecoder();
  legacy.Feed(
    object(
      parseJson(
        '{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}',
      ),
    ),
  );
  assert.deepEqual(legacy.SignatureBindings(), []);
});

test("Interactions request encoding gates thought signatures and drops empty steps", () => {
  const thought = {
    type: "thinking" as const,
    thinking: "",
    signature: "SIG",
  };
  const request: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      {
        role: "assistant",
        content: [thought, { type: "text", text: "A", signature: "no-host" }],
      },
    ],
  };
  const binding = bindSignature(
    "interactions",
    requestSignatureRef(1, 0),
    thought,
  );
  assert.ok(binding);
  for (const options of [
    { signatureBindings: [binding] },
    { expectedSignatureOrigin: "interactions" as const },
  ]) {
    for (const encode of [encodeRequest, encodeRequestStrictSchema]) {
      const result = encode(request, options);
      assert.ok(result.value);
      assert.equal(
        stringifyJson(result.value).includes('"signature":"SIG"'),
        true,
      );
      assert.equal(result.losses.length, 1);
      assert.equal(result.losses[0]!.path, "messages[1].content[1]");
    }
  }
  for (const options of [
    { signatureBindings: [] },
    { expectedSignatureOrigin: "generate_content" as const },
  ]) {
    for (const encode of [encodeRequest, encodeRequestStrictSchema]) {
      const result = encode(request, options);
      assert.ok(result.value);
      const raw = stringifyJson(result.value);
      assert.equal(raw.includes('"thought"'), false);
      assert.equal(raw.includes('"A"'), true);
      assert.equal(result.losses.length, 2);
      assert.equal(result.losses[0]!.path, "messages[1].content[0].signature");
      assert.equal(result.losses[1]!.path, "messages[1].content[1]");
    }
  }
  const emptyRequest: Request = {
    ...request,
    messages: [
      request.messages[0]!,
      {
        role: "assistant",
        content: [{ type: "thinking", thinking: "" }],
      },
    ],
  };
  assert.throws(() =>
    encodeRequest(emptyRequest, { signatureBindings: [binding] }),
  );
});

test("Interactions checked encoding adds the INV-3 call identity check", () => {
  const call = {
    type: "tool_use" as const,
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
      () => encodeRequest(request, { signatureBindings: [] }),
      (error: unknown) =>
        error instanceof OxaError && error.code === "invalid-input",
    );
  }
});

test("Interactions rejection keeps the thought summary and drops the signature", () => {
  const request: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "Q" }] },
      {
        role: "assistant",
        content: [{ type: "thinking", thinking: "plan", signature: "SIG" }],
      },
    ],
  };
  const rejected = encodeRequest(request, { signatureBindings: [] });
  assert.ok(rejected.value);
  assert.deepEqual(rejected.value.input, [
    { type: "user_input", content: [{ type: "text", text: "Q" }] },
    { type: "thought", summary: [{ type: "text", text: "plan" }] },
  ]);
  assert.equal(rejected.losses.length, 1);
  assert.equal(rejected.losses[0]!.path, "messages[1].content[0].signature");
  const accepted = encodeRequest(request, {
    expectedSignatureOrigin: "interactions",
  });
  assert.ok(accepted.value);
  assert.equal(
    stringifyJson(accepted.value).includes('"signature":"SIG"'),
    true,
  );
  assert.equal(accepted.losses.length, 0);
});

test("Interactions treats a null thought signature as absent", () => {
  const raw =
    '{"id":"r","model":"m","status":"completed","steps":[{"type":"thought","summary":[{"type":"text","text":"plan"}],"signature":null}]}';
  const decoded = decodeResponseJSONWithSignatureBindings(raw);
  assert.equal(decoded.losses.length, 0);
  assert.equal(decoded.bindings.length, 0);
  assert.deepEqual(decoded.value.content, [
    { type: "thinking", thinking: "plan" },
  ]);
  assert.throws(() =>
    decodeResponseJSONWithSignatureBindings(
      '{"id":"r","model":"m","status":"completed","steps":[{"type":"thought","summary":[{"type":"text","text":"plan"}],"signature":5}]}',
    ),
  );
});
