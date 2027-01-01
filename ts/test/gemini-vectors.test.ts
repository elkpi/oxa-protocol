import assert from "node:assert/strict";
import test from "node:test";
import {
  encodeRequest as encodeIrRequest,
  encodeResponse as encodeIrResponse,
} from "../src/ir/index.js";
import type { JsonObject } from "../src/json/index.js";
import {
  compareJson,
  compareLosses,
  findRepoRoot,
  loadVectors,
} from "../src/vectest/index.js";
import { decodeRequest } from "../src/google/gemini/request.js";
import {
  decodeResponse,
  decodeResponseWithCitations,
} from "../src/google/gemini/response.js";
import { GeminiStreamEncoder } from "../src/google/gemini/streamout.js";
import { decodeEventStream, encodeEventStream } from "../src/ir/index.js";
import { GeminiStreamDecoder } from "../src/google/gemini/streamin.js";
import type { Loss } from "../src/loss.js";
import {
  encodeRequest,
  encodeRequestStrictSchema,
  encodeResponse,
} from "../src/google/gemini/encode.js";
import {
  decodeRequest as decodeIrRequest,
  decodeResponse as decodeIrResponse,
} from "../src/ir/index.js";
import * as anthropic from "../src/anthropic/messages/index.js";
import * as chatcompletions from "../src/openai/chatcompletions/index.js";
import * as responses from "../src/openai/responses/index.js";
import * as interactions from "../src/google/interactions/convert.js";
import * as jev from "../src/systemone/jev/index.js";

test("runs all nonstream Gemini cross-face shared vectors", () => {
  const root = findRepoRoot(process.cwd());
  assert.ok(root);
  const faces = {
    gemini: {
      decodeRequest,
      encodeRequest,
      encodeRequestStrictSchema,
      decodeResponse,
      encodeResponse,
    },
    anthropic,
    chatcompletions,
    responses,
    interactions,
    jev,
  };
  const vectors = loadVectors(root).filter(
    (v) =>
      v.name.startsWith("cross.nonstream.") &&
      ((v.document.source as JsonObject).protocol === "gemini" ||
        (v.document.target as JsonObject).protocol === "gemini"),
  );
  assert.ok(vectors.length > 0);
  for (const vector of vectors) {
    const source =
      faces[
        (vector.document.source as JsonObject).protocol as keyof typeof faces
      ];
    const target =
      faces[
        (vector.document.target as JsonObject).protocol as keyof typeof faces
      ];
    const tags = vector.document.tags as readonly string[];
    const isResponse = tags.includes("response");
    let decoded:
      | ReturnType<typeof decodeRequest>
      | ReturnType<typeof decodeResponse>;
    let encoded: { value: JsonObject | null; losses: readonly Loss[] };
    // N-CC-18: a chatcompletions target honors gemini-compat-encode.
    // spec/24: a strict-schema vector runs the target's strict encoder and
    // carries the caller's fallback name.
    const fallback = tags
      .find((tag) => tag.startsWith("schema-fallback-name:"))
      ?.slice("schema-fallback-name:".length);
    const inputAudio = tags.includes("input-audio");
    const encodeOptions = {
      ...((vector.document.target as JsonObject).protocol ===
        "chatcompletions" && tags.includes("gemini-compat-encode")
        ? { geminiCompatOutput: true }
        : {}),
      ...(inputAudio ? { inputAudio: true } : {}),
      ...(tags.includes("host-schema-validation")
        ? { hostSchemaValidation: true }
        : {}),
      ...(fallback === undefined ? {} : { schemaFallbackName: fallback }),
    };
    const strict = tags.includes("strict-schema");
    const omitted = vector.document.expected_omitted === true;
    if (isResponse && tags.includes("grounding-citations")) {
      assert.equal(
        (vector.document.source as JsonObject).protocol,
        "gemini",
        vector.name,
      );
      const targetProtocol = (vector.document.target as JsonObject).protocol;
      assert.ok(
        targetProtocol === "responses" || targetProtocol === "chatcompletions",
        vector.name,
      );
      const decodedCitations = decodeResponseWithCitations(
        vector.document.input as JsonObject,
      );
      const encodeWithCitations =
        targetProtocol === "chatcompletions"
          ? chatcompletions.encodeResponseWithCitations
          : responses.encodeResponseWithCitations;
      const encodedCitations = encodeWithCitations(
        decodedCitations.value,
        decodedCitations.citations,
      );
      assert.equal(
        compareJson(vector.document.expected_output!, encodedCitations.value),
        undefined,
        vector.name,
      );
      assert.equal(
        compareLosses(
          vector.document.expected_losses as unknown as readonly Loss[],
          [...decodedCitations.losses, ...encodedCitations.losses],
        ),
        undefined,
        vector.name,
      );
      continue;
    }
    try {
      decoded = isResponse
        ? source.decodeResponse(vector.document.input as JsonObject)
        : inputAudio
          ? (
              source.decodeRequest as unknown as (
                value: JsonObject,
                options?: Record<string, unknown>,
              ) => ReturnType<typeof decodeRequest>
            )(vector.document.input as JsonObject, { inputAudio: true })
          : source.decodeRequest(vector.document.input as JsonObject);
      encoded = (
        isResponse
          ? (target.encodeResponse as unknown as (
              value: JsonObject,
              options?: Record<string, unknown>,
            ) => { value: JsonObject; losses: readonly Loss[] })
          : ((strict
              ? "encodeRequestStrictSchema" in target
                ? target.encodeRequestStrictSchema
                : undefined
              : target.encodeRequest) as unknown as (
              value: JsonObject,
              options?: Record<string, unknown>,
            ) => { value: JsonObject | null; losses: readonly Loss[] })
      )(decoded.value as unknown as JsonObject, encodeOptions);
    } catch (error) {
      assert.fail(`${vector.name}: ${String(error)}`);
    }
    if (omitted) {
      assert.equal(encoded.value, null, vector.name);
    } else
      assert.equal(
        compareJson(vector.document.expected_output!, encoded.value!),
        undefined,
        vector.name,
      );
    assert.equal(
      compareLosses(
        vector.document.expected_losses as unknown as readonly Loss[],
        [...decoded.losses, ...encoded.losses],
      ),
      undefined,
      vector.name,
    );
  }
});

for (const name of [
  "gemini.stream.text-to-ir",
  "gemini.stream.tools-to-ir",
  "gemini.stream.refusal-to-ir",
]) {
  test(`shared vector ${name}`, () => {
    const root = findRepoRoot(process.cwd());
    assert.ok(root);
    const vector = loadVectors(root).find((v) => v.name === name);
    assert.ok(vector);
    const decoder = new GeminiStreamDecoder();
    const input = vector.document.input as {
      readonly events: readonly JsonObject[];
    };
    const events = input.events.flatMap((event) => decoder.Feed(event));
    events.push(...decoder.Flush());
    assert.equal(
      compareJson(vector.document.expected_ir!, encodeEventStream({ events })),
      undefined,
    );
    assert.equal(
      compareLosses(
        vector.document.expected_losses as unknown as readonly Loss[],
        decoder.Losses(),
      ),
      undefined,
    );
  });
}

for (const name of [
  "gemini.stream.text-from-ir",
  "gemini.stream.tools-from-ir",
  "gemini.stream.thinking-from-ir",
]) {
  test(`shared vector ${name}`, () => {
    const root = findRepoRoot(process.cwd());
    assert.ok(root);
    const vector = loadVectors(root).find((v) => v.name === name);
    assert.ok(vector);
    const encoder = new GeminiStreamEncoder();
    const output: JsonObject[] = [];
    const losses = decodeEventStream(vector.document.input!).events.flatMap(
      (event) => {
        const result = encoder.Apply(event);
        output.push(...result.value);
        return result.losses;
      },
    );
    assert.equal(
      compareJson(vector.document.expected_output!, { events: output }),
      undefined,
    );
    assert.equal(compareLosses([], losses), undefined);
  });
}

for (const [name, mode] of [
  ["gemini.nonstream.text-request-from-ir", "request"],
  ["gemini.nonstream.tool-loop-request-from-ir", "request"],
  ["gemini.nonstream.signature-origin-accepted-from-ir", "request"],
  ["gemini.nonstream.signature-origin-foreign-rejected-from-ir", "request"],
  ["gemini.nonstream.signature-origin-unverified-rejected-from-ir", "request"],
  ["gemini.nonstream.text-response-from-ir", "response"],
  ["gemini.nonstream.tool-response-from-ir", "response"],
  ["gemini.nonstream.compaction-item-loss-response-from-ir", "response"],
  ["gemini.nonstream.request-native-host-losses-from-ir", "request"],
  ["gemini.nonstream.multimodal-request-from-ir", "request"],
  ["gemini.nonstream.unsigned-tool-loop-request-from-ir", "request"],
  ["gemini.nonstream.refusal-response-from-ir", "response"],
  ["gemini.nonstream.native-tools-request-from-ir", "request"],
  ["gemini.nonstream.dropped-tool-choice-from-ir", "request"],
  ["gemini.nonstream.thinking-budget-request-from-ir", "request"],
  ["gemini.nonstream.enum-schema-request-from-ir", "request"],
  ["gemini.nonstream.orphan-schema-annotation-from-ir", "request"],
  ["gemini.nonstream.object-response-from-ir", "request"],
  ["gemini.nonstream.tool-response-schema-request-from-ir", "request"],
  ["gemini.nonstream.null-output-tool-result-from-ir", "request"],
  ["gemini.nonstream.unwrapped-tool-result-from-ir", "request"],
  ["gemini.nonstream.edited-error-tool-result-from-ir", "request"],
  ["gemini.nonstream.edited-error-dual-payload-from-ir", "request"],
] as const) {
  test(`shared vector ${name}`, () => {
    const root = findRepoRoot(process.cwd());
    assert.ok(root);
    const vector = loadVectors(root).find((v) => v.name === name);
    assert.ok(vector);
    const result =
      mode === "request"
        ? encodeRequest(decodeIrRequest(vector.document.input!))
        : encodeResponse(decodeIrResponse(vector.document.input!));
    assert.equal(
      compareJson(vector.document.expected_output!, result.value),
      undefined,
    );
    assert.equal(
      compareLosses(
        vector.document.expected_losses as unknown as readonly Loss[],
        result.losses,
      ),
      undefined,
    );
  });
}

const cases = [
  ["gemini.nonstream.text-request-to-ir", "request"],
  ["gemini.nonstream.tool-loop-request-to-ir", "request"],
  ["gemini.nonstream.scattered-tool-results-request-to-ir", "request"],
  ["gemini.nonstream.reversed-tool-results-request-to-ir", "request"],
  ["gemini.nonstream.object-response-to-ir", "request"],
  ["gemini.nonstream.text-response-to-ir", "response"],
  ["gemini.nonstream.tool-response-to-ir", "response"],
  ["gemini.nonstream.multimodal-request-to-ir", "request"],
  ["gemini.nonstream.refusal-response-to-ir", "response"],
  ["gemini.nonstream.native-tools-request-to-ir", "request"],
  ["gemini.nonstream.thinking-budget-request-to-ir", "request"],
  ["gemini.nonstream.enum-schema-request-to-ir", "request"],
  ["gemini.nonstream.interleaved-tool-results-request-to-ir", "request"],
  ["gemini.nonstream.interleaved-media-tool-results-request-to-ir", "request"],
  ["gemini.nonstream.null-output-tool-result-to-ir", "request"],
  ["gemini.nonstream.response-only-id-request-to-ir", "request"],
  ["gemini.nonstream.empty-output-with-error-and-parts-to-ir", "request"],
  ["gemini.nonstream.unwrapped-tool-result-to-ir", "request"],
] as const;
for (const [name, mode] of cases) {
  test(`shared vector ${name}`, () => {
    const root = findRepoRoot(process.cwd());
    assert.ok(root);
    const vector = loadVectors(root).find((v) => v.name === name);
    assert.ok(vector);
    const input = vector.document.input as JsonObject;
    const result =
      mode === "request" ? decodeRequest(input) : decodeResponse(input);
    const actual =
      mode === "request"
        ? encodeIrRequest(result.value as Parameters<typeof encodeIrRequest>[0])
        : encodeIrResponse(
            result.value as Parameters<typeof encodeIrResponse>[0],
          );
    assert.equal(compareJson(vector.document.expected_ir!, actual), undefined);
    assert.equal(
      compareLosses(
        vector.document.expected_losses as unknown as readonly Loss[],
        result.losses,
      ),
      undefined,
    );
  });
}
