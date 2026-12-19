import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  moveSignatureBinding,
  requestSignatureRef,
  responseSignatureRef,
  signatureBindingMatches,
  type Block,
  type Event,
  type Message,
  type Request,
  type SignatureBinding,
  type SignatureOrigin,
} from "../src/ir/index.js";
import {
  decodeRequest as decodeIrRequest,
  encodeResponse as encodeIrResponse,
} from "../src/ir/index.js";
import {
  jsonText,
  parseJson,
  stringifyJson,
  type JsonObject,
  type JsonValue,
} from "../src/json/index.js";
import type { ConversionResult } from "../src/loss.js";
import {
  compareJson,
  findRepoRoot,
  loadVectors,
} from "../src/vectest/index.js";
import * as anthropic from "../src/anthropic/messages/index.js";
import * as chat from "../src/openai/chatcompletions/index.js";
import * as gemini from "../src/google/gemini/index.js";
import * as interactions from "../src/google/interactions/index.js";

function object(value: JsonValue | undefined, name: string): JsonObject {
  assert.ok(
    value !== undefined &&
      value !== null &&
      typeof value === "object" &&
      !Array.isArray(value),
    `${name} must be an object`,
  );
  return value as JsonObject;
}

function array(
  value: JsonValue | undefined,
  name: string,
): readonly JsonValue[] {
  assert.ok(Array.isArray(value), `${name} must be an array`);
  return value;
}

function string(value: JsonValue | undefined, name: string): string {
  assert.equal(typeof value, "string", `${name} must be a string`);
  return value as string;
}

function loadFixture(name: string): JsonValue {
  const root = findRepoRoot(process.cwd());
  assert.ok(root !== undefined);
  return parseJson(
    readFileSync(join(root, "testdata", "signature-origin", name), "utf8"),
  );
}

interface RequestCase {
  readonly origin: string | null;
  readonly expected_output: JsonValue;
  readonly expected_losses: JsonValue;
}

test("runs the checked signature-origin request cases in order", () => {
  const root = findRepoRoot(process.cwd());
  assert.ok(root !== undefined);
  const rawCases = object(loadFixture("request-cases.json"), "request-cases");
  const cases = new Map<string, RequestCase>();
  for (const [name, value] of Object.entries(rawCases)) {
    const entry = object(value, name);
    cases.set(name, {
      origin:
        entry.origin === null ? null : string(entry.origin, `${name}.origin`),
      expected_output: entry.expected_output!,
      expected_losses: entry.expected_losses!,
    });
  }
  assert.equal(cases.size, 6);

  const vectors = loadVectors(root).filter((vector) => {
    const tags = vector.document.tags;
    return Array.isArray(tags) && tags.includes("signature-origin");
  });
  assert.equal(vectors.length, 6);

  for (const vector of vectors) {
    const fixture = cases.get(vector.name);
    assert.ok(fixture, `missing case for ${vector.name}`);
    cases.delete(vector.name);
    const face = vector.name.split(".")[0]!;
    if (face !== "gemini")
      assert.ok(fixture.origin !== null, `missing origin for ${vector.name}`);
    const request = decodeIrRequest(
      object(vector.document.input, `${vector.name}.input`),
    );
    const origin = fixture.origin as SignatureOrigin;
    let result: ConversionResult<JsonObject>;
    switch (face) {
      case "gemini":
        result =
          fixture.origin === null
            ? gemini.encodeRequest(request, { signatureBindings: [] })
            : gemini.encodeRequest(request, {
                expectedSignatureOrigin: origin,
              });
        break;
      case "chatcompletions":
        assert.ok(
          (vector.document.tags as readonly string[]).includes(
            "gemini-compat-encode",
          ),
        );
        result = chat.encodeRequest(request, {
          geminiCompatOutput: true,
          expectedSignatureOrigin: origin,
        });
        break;
      case "anthropic":
        result = anthropic.encodeRequest(request, {
          expectedSignatureOrigin: origin,
        });
        break;
      case "interactions":
        result = interactions.encodeRequest(request, {
          expectedSignatureOrigin: origin,
        });
        break;
      default:
        assert.fail(`unexpected face ${face}`);
    }
    assert.equal(
      compareJson(fixture.expected_output, result.value),
      undefined,
      vector.name,
    );
    assert.deepEqual(
      result.losses,
      fixture.expected_losses,
      `${vector.name} ordered losses`,
    );
    assert.equal(
      JSON.stringify(result.losses).includes("SIG_"),
      false,
      `${vector.name} loss leaked signature text`,
    );
  }
  assert.equal(cases.size, 0);
});

test("runs the signed Gemini tool loop through the Chat compatibility stream", () => {
  const fixture = object(loadFixture("gemini-chat-tool-loop.json"), "loop");
  const geminiResponse = object(fixture.gemini_response, "gemini_response");
  const fragments = array(fixture.fragments, "fragments").map((value, index) =>
    string(value, `fragments[${index}]`),
  );
  const expectedRequest = object(
    fixture.expected_gemini_request,
    "expected_gemini_request",
  );
  const rawResponse = stringifyJson(geminiResponse);

  const native = gemini.decodeResponseJSONWithSignatureBindings(rawResponse);
  assert.equal(native.losses.length, 0);
  assert.equal(native.bindings.length, 1);
  assert.equal(native.bindings[0]!.origin, "generate_content");
  const resp = native.value;
  const legacy = gemini.decodeResponseJSON(rawResponse);
  assert.equal(
    stringifyJson(encodeIrResponse(resp)),
    stringifyJson(encodeIrResponse(legacy.value)),
  );
  const irJson = stringifyJson(encodeIrResponse(resp));
  for (const field of [
    "bindings",
    "signatureFingerprint",
    "callFingerprint",
    "signatureBinding",
  ])
    assert.equal(irJson.includes(field), false, `IR leaked ${field}`);

  const userObject = object(fixture.user_block, "user_block");
  const user: Block = {
    type: "text",
    text: string(userObject.text, "user_block.text"),
  };
  const resultObject = object(fixture.tool_result, "tool_result");
  const resultContent = array(resultObject.content, "tool_result.content").map(
    (entry, index) => {
      const part = object(entry, `tool_result.content[${index}]`);
      return {
        type: "text" as const,
        text: string(part.text, `tool_result.content[${index}].text`),
      };
    },
  );
  const answer: Block = {
    type: "tool_result",
    tool_use_id: string(resultObject.tool_use_id, "tool_result.tool_use_id"),
    content: resultContent,
  };
  const tool = resp.content[0]!;
  assert.equal(tool.type, "tool_use");
  if (tool.type !== "tool_use") return;
  const argsText = fragments.join("");
  assert.equal(tool.input, argsText);
  assert.equal(tool.signature, " SIG_TOOL+/= ");
  assert.equal(
    signatureBindingMatches(native.bindings[0]!, responseSignatureRef(0), tool),
    true,
  );
  assert.equal(
    JSON.stringify(native.bindings).includes(tool.signature!),
    false,
  );

  const events: Event[] = [
    { type: "message_start", id: resp.id, model: resp.model },
    { type: "content_block_start", index: 0, block: tool },
  ];
  for (const fragment of fragments)
    events.push({
      type: "content_block_delta",
      index: 0,
      delta: {
        type: "input_json_delta",
        partial_json: jsonText(fragment),
      },
    });
  events.push(
    { type: "content_block_stop", index: 0 },
    {
      type: "message_delta",
      stop_reason: resp.stop_reason,
      usage: resp.usage,
    },
    { type: "message_done" },
  );
  const encoder = new chat.ChatCompletionsStreamEncoder({
    geminiCompatOutput: true,
  });
  const chunks: chat.ChatCompletionsChunk[] = [];
  for (const event of events) {
    const result = encoder.Apply(event);
    assert.equal(result.losses.length, 0);
    chunks.push(...result.value);
  }
  let signatureCount = 0;
  for (const chunk of chunks)
    for (const choice of chunk.choices)
      for (const delta of choice.delta.tool_calls ?? [])
        if (delta.extra_content?.google?.thought_signature !== undefined)
          signatureCount += 1;
  assert.equal(signatureCount, 1);

  const modes = [
    "declared",
    "saved",
    "unverified",
    "foreign",
    "stale",
    "changed-token",
    "changed-id",
    "wrong-result",
    "duplicate-call",
  ] as const;
  for (const mode of modes) {
    const options: chat.ChatCompletionsStreamDecoderOptions = {
      signatureBindings: true,
      ...(mode === "declared"
        ? { expectedSignatureOrigin: "generate_content" as const }
        : mode === "foreign"
          ? { expectedSignatureOrigin: "interactions" as const }
          : {}),
    };
    const decoder = new chat.ChatCompletionsStreamDecoder(options);
    for (const chunk of chunks) {
      decoder.Feed(chunk);
      assert.equal(
        decoder.SignatureBindings().length,
        0,
        `${mode}: published before tool block stop`,
      );
    }
    const batch = decoder.Flush();
    assert.equal(decoder.Losses().length, 0, mode);
    let call: Extract<Block, { type: "tool_use" }> | undefined;
    const parts: string[] = [];
    for (const event of batch) {
      if (
        event.type === "content_block_start" &&
        event.block.type === "tool_use"
      )
        call = event.block;
      if (
        event.type === "content_block_delta" &&
        event.delta.type === "input_json_delta"
      )
        parts.push(event.delta.partial_json);
    }
    assert.ok(call, `${mode}: missing tool block`);
    assert.deepEqual(parts, fragments, mode);
    assert.equal(call.signature, tool.signature, mode);
    assert.equal(
      signatureBindingMatches(
        native.bindings[0]!,
        responseSignatureRef(0),
        call,
      ),
      true,
      mode,
    );

    let bindings = decoder.SignatureBindings();
    if (mode === "declared" || mode === "foreign") {
      assert.equal(bindings.length, 1, mode);
      assert.equal(
        signatureBindingMatches(bindings[0]!, responseSignatureRef(0), call),
        true,
        mode,
      );
    } else {
      assert.equal(bindings.length, 0, mode);
      if (mode !== "unverified") bindings = native.bindings;
    }
    const requestBindings: SignatureBinding[] =
      bindings.length > 0
        ? [moveSignatureBinding(bindings[0]!, requestSignatureRef(1, 0))]
        : [];

    let callBlock: Extract<Block, { type: "tool_use" }> = call;
    let answerBlock = answer;
    if (answerBlock.type !== "tool_result")
      assert.fail("fixture tool_result must decode to a tool_result block");
    switch (mode) {
      case "stale":
        callBlock = { ...callBlock, input: jsonText("{}") };
        break;
      case "changed-token":
        callBlock = { ...callBlock, signature: `${callBlock.signature!}!` };
        break;
      case "changed-id":
        callBlock = { ...callBlock, id: "other" };
        answerBlock = { ...answerBlock, tool_use_id: "other" };
        break;
      case "wrong-result":
        answerBlock = { ...answerBlock, tool_use_id: "other" };
        break;
    }
    const assistantContent: readonly Block[] =
      mode === "duplicate-call" ? [callBlock, callBlock] : [callBlock];
    const userContent: readonly Block[] =
      mode === "duplicate-call" ? [answerBlock, answerBlock] : [answerBlock];
    const messages: readonly Message[] = [
      { role: "user", content: [user] },
      { role: "assistant", content: assistantContent },
      { role: "user", content: userContent },
    ];
    const request: Request = { model: resp.model, messages };
    if (mode === "wrong-result" || mode === "duplicate-call") {
      assert.throws(
        () =>
          gemini.encodeRequest(request, {
            signatureBindings: requestBindings,
          }),
        (error: unknown) =>
          error instanceof OxaError && error.code === "invalid-input",
        mode,
      );
      continue;
    }
    const encoded = gemini.encodeRequest(request, {
      signatureBindings: requestBindings,
    });
    const raw = stringifyJson(encoded.value);
    if (mode === "saved" || mode === "declared") {
      assert.equal(encoded.losses.length, 0, mode);
      assert.equal(
        compareJson(expectedRequest, encoded.value),
        undefined,
        mode,
      );
      assert.equal(raw.includes(argsText), true, mode);
    } else {
      assert.equal(encoded.losses.length, 1, mode);
      assert.equal(
        encoded.losses[0]!.path,
        "messages[1].content[0].signature",
        mode,
      );
      assert.equal(encoded.losses[0]!.reason, "unmapped-field", mode);
      assert.equal(raw.includes("thoughtSignature"), false, mode);
      assert.equal(raw.includes("functionResponse"), true, mode);
      assert.equal(
        JSON.stringify(encoded.losses).includes(tool.signature!),
        false,
        mode,
      );
    }
  }
});
