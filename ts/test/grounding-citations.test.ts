import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  encodeEventStream,
  encodeResponse as encodeIrResponse,
  type Event,
  type Response,
  type WebCitation,
} from "../src/ir/index.js";
import type { Loss } from "../src/loss.js";
import {
  jsonText,
  parseJson,
  stringifyJson,
  type JsonObject,
  type JsonValue,
} from "../src/json/index.js";
import { compareJson, findRepoRoot } from "../src/vectest/index.js";
import {
  decodeResponseJSON,
  decodeResponseJSONWithCitations,
  decodeResponseWithCitations,
  GeminiStreamDecoder,
  type GeminiStreamDecoderOptions,
} from "../src/google/gemini/index.js";
import {
  encodeResponse,
  encodeResponseWithCitations,
  ResponsesStreamEncoder,
} from "../src/openai/responses/index.js";

interface FixtureCitation {
  readonly block_index: number;
  readonly url: string;
  readonly title: string;
  readonly start_index: number;
  readonly end_index: number;
}

interface FixtureLoss {
  readonly path: string;
  readonly field: string;
  readonly reason: string;
  readonly detail?: string;
}

interface NonstreamCase {
  readonly name: string;
  readonly gemini_response: unknown;
  readonly expected_ir: unknown;
  readonly expected_citations: readonly FixtureCitation[];
  readonly expected_losses: readonly FixtureLoss[];
  readonly default_losses: readonly FixtureLoss[];
  readonly responses_output: unknown;
  readonly responses_encode_losses: readonly FixtureLoss[];
}

interface StreamCase {
  readonly name: string;
  readonly chunks: readonly unknown[];
  readonly expected_events: unknown;
  readonly expected_citations: readonly FixtureCitation[];
  readonly expected_losses: readonly FixtureLoss[];
  readonly default_losses: readonly FixtureLoss[];
  readonly responses_stream_losses: readonly FixtureLoss[];
}

interface FixtureFile {
  readonly nonstream_cases: readonly NonstreamCase[];
  readonly stream_cases: readonly StreamCase[];
}

function jsonValue(value: unknown): JsonValue {
  return parseJson(JSON.stringify(value));
}

function wireObject(value: unknown): JsonObject {
  const parsed = jsonValue(value);
  assert.ok(parsed !== null && typeof parsed === "object");
  return parsed as JsonObject;
}

function citationJson(citations: readonly WebCitation[]) {
  return citations.map((citation) => ({
    block_index: citation.blockIndex,
    url: citation.url,
    title: citation.title,
    start_index: citation.startIndex,
    end_index: citation.endIndex,
  }));
}

function lossKeys(losses: readonly FixtureLoss[]): string[] {
  return losses
    .map(
      (loss) =>
        `${loss.path}\u0000${loss.field}\u0000${loss.reason}\u0000${loss.detail ?? ""}`,
    )
    .sort();
}

function assertLosses(
  label: string,
  actual: readonly Loss[],
  expected: readonly FixtureLoss[] | undefined,
): void {
  assert.deepEqual(lossKeys(actual), lossKeys(expected ?? []), label);
}

function loadFixture(): FixtureFile {
  const root = findRepoRoot(process.cwd());
  assert.ok(root !== undefined);
  return JSON.parse(
    readFileSync(
      join(root, "testdata", "grounding-citations", "cases.json"),
      "utf8",
    ),
  ) as FixtureFile;
}

test("runs all nonstream grounding citation fixture cases", () => {
  const fixture = loadFixture();
  for (const tc of fixture.nonstream_cases) {
    const raw = JSON.stringify(tc.gemini_response);
    const wire = wireObject(tc.gemini_response);
    const expectedIR = jsonValue(tc.expected_ir);

    const result = decodeResponseJSONWithCitations(raw);
    assert.equal(
      compareJson(expectedIR, encodeIrResponse(result.value)),
      undefined,
      `${tc.name}: explicit IR`,
    );
    assert.deepEqual(citationJson(result.citations), tc.expected_citations);
    assertLosses(
      `${tc.name}: explicit decode`,
      result.losses,
      tc.expected_losses,
    );

    const typed = decodeResponseWithCitations(wire);
    assert.equal(
      compareJson(expectedIR, encodeIrResponse(typed.value)),
      undefined,
      `${tc.name}: typed IR`,
    );
    assert.deepEqual(citationJson(typed.citations), tc.expected_citations);
    assertLosses(`${tc.name}: typed decode`, typed.losses, tc.expected_losses);

    const fallback = decodeResponseJSON(raw);
    assert.equal(
      compareJson(expectedIR, encodeIrResponse(fallback.value)),
      undefined,
      `${tc.name}: default IR`,
    );
    assertLosses(
      `${tc.name}: default decode`,
      fallback.losses,
      tc.default_losses,
    );

    const encoded = encodeResponseWithCitations(result.value, result.citations);
    assertLosses(
      `${tc.name}: responses encode`,
      encoded.losses,
      tc.responses_encode_losses,
    );
    assert.equal(
      compareJson(jsonValue(tc.responses_output), encoded.value),
      undefined,
      `${tc.name}: responses output`,
    );

    // Default Responses encode reads no companion; its losses are exactly the
    // encode losses above (the companion adds none).
    const plain = encodeResponse(result.value);
    assertLosses(
      `${tc.name}: default encode`,
      plain.losses,
      tc.responses_encode_losses,
    );
    assert.ok(
      !stringifyJson(plain.value).includes("url_citation"),
      `${tc.name}: default encode must not emit citation annotations`,
    );
  }
});

test("runs all streaming grounding citation fixture cases", () => {
  const fixture = loadFixture();
  for (const tc of fixture.stream_cases) {
    const chunks = tc.chunks.map(wireObject);
    const decode = (options: GeminiStreamDecoderOptions = {}) => {
      const decoder = new GeminiStreamDecoder(options);
      const events: Event[] = [];
      for (const chunk of chunks) events.push(...decoder.Feed(chunk));
      let citations: readonly WebCitation[] = [];
      for (const event of events)
        if (
          event.type === "message_delta" &&
          event.citations !== undefined &&
          event.citations.length > 0
        )
          citations = event.citations;
      return { events, citations, losses: decoder.Losses() };
    };
    const expectedEvents = jsonValue(tc.expected_events);

    const explicit = decode({ citations: true });
    assert.equal(
      compareJson(
        expectedEvents,
        encodeEventStream({ events: explicit.events }).events!,
      ),
      undefined,
      `${tc.name}: explicit events`,
    );
    assert.deepEqual(citationJson(explicit.citations), tc.expected_citations);
    assertLosses(
      `${tc.name}: explicit stream`,
      explicit.losses,
      tc.expected_losses,
    );

    const fallback = decode();
    assert.equal(
      compareJson(
        expectedEvents,
        encodeEventStream({ events: fallback.events }).events!,
      ),
      undefined,
      `${tc.name}: default events`,
    );
    assertLosses(
      `${tc.name}: default stream`,
      fallback.losses,
      tc.default_losses,
    );

    const encoder = new ResponsesStreamEncoder({ citations: true });
    const losses: Loss[] = [];
    for (const event of explicit.events)
      losses.push(...encoder.Apply(event).losses);
    assertLosses(
      `${tc.name}: responses stream encode`,
      losses,
      tc.responses_stream_losses,
    );
  }
});

test("streaming decoder isolates retained metadata from caller chunks", () => {
  // The decoder retains metadata across chunks, so it must deep-copy the
  // caller's objects: mutating a fed chunk afterwards must not change the
  // companion collected at the terminal delta.
  const chunk = wireObject({
    responseId: "r",
    modelVersion: "m",
    candidates: [
      {
        content: { parts: [{ text: "Hi" }] },
        finishReason: "STOP",
        groundingMetadata: {
          groundingChunks: [
            { web: { uri: "https://example.test/x", title: "X" } },
          ],
          groundingSupports: [
            {
              segment: { startIndex: 0, endIndex: 2 },
              groundingChunkIndices: [0],
            },
          ],
        },
      },
    ],
  });
  const decoder = new GeminiStreamDecoder({ citations: true });
  const events = decoder.Feed(chunk);
  const web = (
    (chunk.candidates as unknown as readonly Record<string, unknown>[])[0]!
      .groundingMetadata as unknown as {
      groundingChunks: { web: { uri: string } }[];
    }
  ).groundingChunks[0]!.web;
  web.uri = "mutated";
  const delta = events.find((event) => event.type === "message_delta");
  assert.ok(delta && delta.type === "message_delta");
  assert.deepEqual(delta.citations, [
    {
      blockIndex: 0,
      url: "https://example.test/x",
      title: "X",
      startIndex: 0,
      endIndex: 2,
    },
  ]);
});

test("explicit citation entries reject malformed companions structurally", () => {
  const wire: JsonObject = {
    candidates: [
      {
        content: { parts: [{ text: "Hello" }] },
        finishReason: "STOP",
      },
    ],
  };
  const decoded = decodeResponseWithCitations(wire);
  assert.equal(decoded.citations.length, 0);
  assert.throws(
    () =>
      encodeResponseWithCitations(decoded.value, [
        {
          blockIndex: 0,
          url: "https://example.test/x",
          title: "",
          startIndex: 0,
          endIndex: 6,
        },
      ]),
    (error: unknown) =>
      error instanceof OxaError && error.code === "ir-invariant",
  );
  assert.throws(
    () =>
      encodeResponseWithCitations(decoded.value, [
        {
          blockIndex: 0,
          url: "",
          title: "",
          startIndex: 0,
          endIndex: 1,
        },
      ]),
    (error: unknown) =>
      error instanceof OxaError && error.code === "ir-invariant",
  );
  assert.throws(
    () =>
      decodeResponseWithCitations({
        candidates: [
          {
            content: { parts: [{ text: "Hello" }] },
            finishReason: "STOP",
            groundingMetadata: "invalid",
          },
        ],
      }),
    (error: unknown) =>
      error instanceof OxaError && error.code === "type-violation",
  );
  assert.throws(
    () =>
      decodeResponseJSONWithCitations(
        '{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"u"}}],"groundingSupports":[{"segment":{"startIndex":0,"endIndex":99999999999999999999},"groundingChunkIndices":[0]}]}}]}',
      ),
    (error: unknown) =>
      error instanceof OxaError && error.code === "type-violation",
  );
  assert.throws(
    () =>
      decodeResponseJSONWithCitations(
        '{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":5}]}',
      ),
    (error: unknown) =>
      error instanceof OxaError && error.code === "type-violation",
  );
  // A companion bound to a non-TextBlock is a structural error.
  const toolResponse: Response = {
    id: "r",
    model: "m",
    content: [{ type: "tool_use", id: "t", name: "f", input: jsonText("{}") }],
    stop_reason: "tool_use",
    usage: { input_tokens: 0n, output_tokens: 0n },
  };
  assert.throws(
    () =>
      encodeResponseWithCitations(toolResponse, [
        {
          blockIndex: 0,
          url: "https://example.test/x",
          title: "",
          startIndex: 0,
          endIndex: 1,
        },
      ]),
    (error: unknown) =>
      error instanceof OxaError && error.code === "ir-invariant",
  );
});

test("streaming Responses encoder rejects an invalid companion and retries", () => {
  const decoder = new GeminiStreamDecoder({ citations: true });
  const events: Event[] = [];
  const chunks = [
    {
      responseId: "r",
      modelVersion: "m",
      candidates: [{ content: { parts: [{ text: "Hi" }] } }],
    },
    {
      responseId: "r",
      modelVersion: "m",
      candidates: [
        {
          content: { parts: [{ text: " there" }] },
          finishReason: "STOP",
          groundingMetadata: {
            groundingChunks: [
              { web: { uri: "https://example.test/a" } },
              { web: { uri: "https://example.test/b" } },
            ],
            groundingSupports: [
              {
                segment: { startIndex: 0, endIndex: 2 },
                groundingChunkIndices: [0, 1],
              },
            ],
          },
        },
      ],
    },
  ].map(wireObject);
  for (const chunk of chunks) events.push(...decoder.Feed(chunk));
  const encoder = new ResponsesStreamEncoder({ citations: true });
  for (const event of events.slice(0, -2))
    encoder.Apply(event).losses.forEach(() => {});
  const invalid: Event = {
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 0n, output_tokens: 0n },
    citations: [
      { blockIndex: 0, url: "", title: "", startIndex: 0, endIndex: 1 },
    ],
  };
  assert.throws(
    () => encoder.Apply(invalid),
    (error: unknown) =>
      error instanceof OxaError && error.code === "ir-invariant",
  );
  const retry = encoder.Apply({
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 0n, output_tokens: 0n },
    citations: [
      {
        blockIndex: 0,
        url: "https://example.test/a",
        title: "",
        startIndex: 0,
        endIndex: 1,
      },
      {
        blockIndex: 0,
        url: "https://example.test/b",
        title: "",
        startIndex: 0,
        endIndex: 1,
      },
    ],
  });
  assert.ok(retry.value.length > 0);
  assertLosses("retry", retry.losses, [
    {
      path: "events[5].delta.citations[0]",
      field: "citations",
      reason: "unsupported-semantic",
      detail:
        "Responses streaming cannot attach citations after the text block closed",
    },
    {
      path: "events[5].delta.citations[1]",
      field: "citations",
      reason: "unsupported-semantic",
      detail:
        "Responses streaming cannot attach citations after the text block closed",
    },
  ]);
});

test("streaming Responses encoder ignores the companion by default", () => {
  const decoder = new GeminiStreamDecoder({ citations: true });
  const events: Event[] = [];
  const chunks = [
    {
      responseId: "r",
      modelVersion: "m",
      candidates: [{ content: { parts: [{ text: "Hello" }] } }],
    },
    {
      responseId: "r",
      modelVersion: "m",
      candidates: [
        {
          content: { parts: [{ text: " world" }] },
          finishReason: "STOP",
          groundingMetadata: {
            groundingChunks: [
              { web: { uri: "https://example.test/x", title: "X" } },
            ],
            groundingSupports: [
              {
                segment: { startIndex: 0, endIndex: 5 },
                groundingChunkIndices: [0],
              },
            ],
          },
        },
      ],
    },
  ].map(wireObject);
  for (const chunk of chunks) events.push(...decoder.Feed(chunk));
  const encoder = new ResponsesStreamEncoder();
  const losses: Loss[] = [];
  for (const event of events) losses.push(...encoder.Apply(event).losses);
  assert.deepEqual(losses, []);
});
