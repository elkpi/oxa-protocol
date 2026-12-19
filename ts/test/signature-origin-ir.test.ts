import assert from "node:assert/strict";
import test from "node:test";
import { format } from "node:util";

import { OxaError } from "../src/error.js";
import {
  SignatureCollector,
  SignatureGate,
  bindSignature,
  callFingerprint,
  createSignatureCollector,
  moveSignatureBinding,
  requestSignatureGate,
  requestSignatureRef,
  responseSignatureBindings,
  responseSignatureRef,
  signatureBindingMatches,
  signatureFingerprint,
  signatureRefBlockPath,
  validateRequest,
  validateToolPairs,
  type Block,
  type Request,
  type Response,
  type SignatureBinding,
} from "../src/ir/index.js";
import { jsonText } from "../src/json/index.js";

type ToolUseBlock = Extract<Block, { type: "tool_use" }>;

const tool: ToolUseBlock = {
  type: "tool_use",
  id: "c",
  name: "weather",
  input: jsonText('{"city":"Paris"}'),
  signature: "opaque-test-token",
};

test("signature fingerprints match the reference vectors", () => {
  assert.equal(signatureFingerprint("SIG"), "97e4d819fa492642");
  assert.equal(
    callFingerprint("weather", '{"city":"Paris"}'),
    "7719e565d15636ef",
  );
  // Non-ASCII text is hashed over its UTF-8 bytes.
  assert.equal(signatureFingerprint("é"), signatureFingerprint("é"));
});

test("bindSignature captures position, block metadata and fingerprints", () => {
  const ref = responseSignatureRef(2);
  const binding = bindSignature("generate_content", ref, tool);
  assert.ok(binding);
  assert.equal(binding.origin, "generate_content");
  assert.deepEqual(binding.ref, { messageIndex: -1, blockIndex: 2 });
  assert.equal(binding.blockType, "tool_use");
  assert.equal(binding.callId, "c");
  assert.equal(binding.callFingerprint, "7719e565d15636ef");
  assert.equal(
    binding.signatureFingerprint,
    signatureFingerprint(tool.signature!),
  );
  assert.equal(signatureBindingMatches(binding, ref, tool), true);

  assert.equal(bindSignature("google" as never, ref, tool), undefined);
  assert.equal(
    bindSignature("anthropic", ref, { type: "thinking", thinking: "" }),
    undefined,
  );
  assert.equal(
    bindSignature("anthropic", ref, {
      type: "compaction",
      signature: tool.signature!,
    }),
    undefined,
  );

  const requestRef = requestSignatureRef(3, 1);
  const moved = moveSignatureBinding(binding, requestRef);
  assert.deepEqual(binding.ref, ref);
  assert.deepEqual(moved.ref, requestRef);
  assert.equal(signatureBindingMatches(moved, ref, tool), false);
  assert.equal(signatureBindingMatches(moved, requestRef, tool), true);
  assert.equal(
    signatureBindingMatches(moved, requestRef, {
      type: "text",
      text: "x",
      signature: tool.signature!,
    }),
    false,
  );

  for (const changed of [
    { ...tool, id: "other" },
    { ...tool, name: "other" },
    { ...tool, input: jsonText('{"city": "Paris"}') },
    { ...tool, signature: `${tool.signature!} ` },
  ]) {
    assert.equal(signatureBindingMatches(moved, requestRef, changed), false);
  }
  // The argument text is compared verbatim, never through a parsed form.
  assert.equal(
    signatureBindingMatches(moved, requestRef, {
      ...tool,
      input: jsonText('{"city":"Paris"}'),
    }),
    true,
  );
});

test("responseSignatureBindings binds only signed response blocks", () => {
  const response: Response = {
    id: "r",
    model: "m",
    content: [
      { type: "text", text: "plan", signature: "SIG_TEXT" },
      { type: "text", text: "plain" },
      { type: "thinking", thinking: "check", signature: "SIG_THINK" },
      tool,
    ],
    stop_reason: "end_turn",
    usage: { input_tokens: 0n, output_tokens: 0n },
  };
  const bindings = responseSignatureBindings(response, "generate_content");
  assert.equal(bindings.length, 3);
  assert.deepEqual(
    bindings.map((binding) => binding.ref),
    [0, 2, 3].map((index) => responseSignatureRef(index)),
  );
  assert.deepEqual(responseSignatureBindings(response, "nope" as never), []);
  assert.deepEqual(responseSignatureBindings(undefined, "anthropic"), []);
  assert.equal(signatureRefBlockPath(responseSignatureRef(2)), "content[2]");
  assert.equal(
    signatureRefBlockPath(requestSignatureRef(1, 0)),
    "messages[1].content[0]",
  );
});

test("SignatureGate resolves exact positions, origins and stale bindings", () => {
  assert.throws(
    () => new SignatureGate("interactions", "gemini", undefined, undefined),
    (error: unknown) =>
      error instanceof OxaError && error.code === "invalid-input",
  );
  const request: Request = {
    model: "m",
    messages: [{ role: "user", content: [{ type: "text", text: "q" }] }],
  };
  assert.throws(
    () =>
      requestSignatureGate(null, "generate_content", "gemini", {
        signatureBindings: [],
      }),
    (error: unknown) =>
      error instanceof OxaError && error.code === "invalid-input",
  );
  assert.equal(
    requestSignatureGate(request, "generate_content", "gemini", {}),
    undefined,
  );

  const origin = "generate_content" as const;
  const ref = requestSignatureRef(1, 0);
  const binding = bindSignature(origin, ref, tool);
  assert.ok(binding);
  const foreign: SignatureBinding = { ...binding, origin: "interactions" };
  const stale: SignatureBinding = { ...binding, callId: "other" };
  const unknown = tool.signature as unknown as "generate_content";

  const cases: readonly {
    readonly name: string;
    readonly bindings: readonly SignatureBinding[] | undefined;
    readonly declaration: "generate_content" | "interactions" | undefined;
    readonly detail?: string;
  }[] = [
    { name: "match", bindings: [binding], declaration: undefined },
    { name: "declared", bindings: undefined, declaration: origin },
    {
      name: "binding wins",
      bindings: [binding],
      declaration: "interactions",
    },
    {
      name: "different position",
      bindings: [moveSignatureBinding(binding, requestSignatureRef(1, 1))],
      declaration: undefined,
      detail: 'signature origin is not verified for target "gemini"',
    },
    {
      name: "unknown",
      bindings: undefined,
      declaration: unknown,
      detail: 'signature origin "unknown" is not accepted by target "gemini"',
    },
    {
      name: "foreign",
      bindings: [foreign],
      declaration: origin,
      detail:
        'signature origin "interactions" is not accepted by target "gemini"',
    },
    {
      name: "stale",
      bindings: [stale],
      declaration: origin,
      detail: "signature binding does not match this block",
    },
  ];
  for (const tc of cases) {
    const gate = new SignatureGate(
      origin,
      "gemini",
      tc.bindings,
      tc.declaration,
    );
    const resolved = gate.resolve(ref, tool, "messages[1].content[0]");
    if (tc.detail === undefined) {
      assert.equal(resolved.signature, tool.signature, tc.name);
      assert.equal(resolved.loss, undefined, tc.name);
    } else {
      assert.equal(resolved.signature, "", tc.name);
      assert.deepEqual(
        resolved.loss,
        {
          path: "messages[1].content[0].signature",
          field: "signature",
          reason: "unmapped-field",
          detail: tc.detail,
        },
        tc.name,
      );
      const serialized = `${JSON.stringify([tc.bindings ?? [], resolved.loss])} ${format(
        "%o %o",
        tc.bindings ?? [],
        resolved.loss,
      )}`;
      assert.equal(serialized.includes(tool.signature!), false, tc.name);
    }
  }

  for (const invalid of [
    [binding, binding],
    [moveSignatureBinding(binding, responseSignatureRef(0))],
    [moveSignatureBinding(binding, requestSignatureRef(0, -1))],
  ]) {
    assert.throws(
      () => new SignatureGate(origin, "gemini", invalid, undefined),
      (error: unknown) =>
        error instanceof OxaError && error.code === "invalid-input",
    );
  }
});

test("only checked replay enforces the INV-3 call identity rules", () => {
  const origin = "generate_content" as const;
  const ref = requestSignatureRef(1, 0);
  const binding = bindSignature(origin, ref, tool);
  assert.ok(binding);
  const duplicateCall: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "q" }] },
      { role: "assistant", content: [tool, { ...tool }] },
      {
        role: "user",
        content: [
          { type: "tool_result", tool_use_id: "c", content: [] },
          { type: "tool_result", tool_use_id: "c", content: [] },
        ],
      },
    ],
  };
  const callInUser: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "q" }] },
      { role: "user", content: [tool] },
    ],
  };
  for (const request of [duplicateCall, callInUser]) {
    // Checked replay rejects them before any signature is resolved.
    assert.throws(
      () =>
        requestSignatureGate(request, origin, "gemini", {
          signatureBindings: [binding],
        }),
      /INV-3/,
    );
    assert.throws(() => validateToolPairs(request), /INV-3/);
    // Without signature options default conversion is selected, and its
    // validation is unchanged: it keeps accepting these shapes.
    assert.equal(
      requestSignatureGate(request, origin, "gemini", {}),
      undefined,
    );
    assert.doesNotThrow(() => validateRequest(request));
  }
  assert.throws(
    () => validateToolPairs(callInUser),
    /tool calls require assistant role/,
  );
  assert.throws(
    () => validateToolPairs(duplicateCall),
    /duplicate or empty call id/,
  );
});

test("SignatureCollector publishes closed blocks in IR order with snapshots", () => {
  const collector = new SignatureCollector("generate_content");
  assert.ok(collector);
  collector.observe([
    {
      type: "content_block_start",
      index: 0,
      block: { type: "text", text: "" },
    },
    {
      type: "content_block_delta",
      index: 0,
      delta: { type: "signature_delta", signature: "S" },
    },
  ]);
  assert.deepEqual(collector.bindings(), []);
  collector.observe([{ type: "content_block_stop", index: 0 }]);
  const first = collector.bindings();
  assert.equal(first.length, 1);
  assert.equal(first[0]!.signatureFingerprint, signatureFingerprint("S"));
  assert.equal(first[0]!.ref.blockIndex, 0);

  // An unowned signature delta contributes no binding.
  collector.observe([
    {
      type: "content_block_delta",
      index: 1,
      delta: { type: "signature_delta", signature: "U" },
    },
    { type: "content_block_stop", index: 1 },
  ]);
  assert.equal(collector.bindings().length, 1);

  // The caller owns the returned snapshot.
  (first as SignatureBinding[])[0] = { ...first[0]!, callId: "mutated" };
  assert.equal(collector.bindings()[0]!.callId, "");
});

test("createSignatureCollector uses Chat's declaration only when opted in", () => {
  assert.equal(createSignatureCollector("generate_content", {}), undefined);
  assert.equal(
    createSignatureCollector("", {
      signatureBindings: true,
      expectedSignatureOrigin: "generate_content",
    })?.bindings().length,
    0,
  );
  assert.equal(
    createSignatureCollector("", {
      signatureBindings: true,
      expectedSignatureOrigin: "google" as never,
    }),
    undefined,
  );
  assert.ok(
    createSignatureCollector("", {
      signatureBindings: true,
      expectedSignatureOrigin: "interactions",
    }),
  );
  assert.ok(
    createSignatureCollector("anthropic", {
      signatureBindings: true,
      expectedSignatureOrigin: "interactions",
    }),
  );
});
