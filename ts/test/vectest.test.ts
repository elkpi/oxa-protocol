import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { resolve } from "node:path";

import {
  compareJson,
  compareLosses,
  compareStreams,
  findRepoRoot,
  loadVectors,
} from "../src/vectest/index.js";
import { jsonText, parseJson } from "../src/json/index.js";

test("distinguishes integers while normalizing decimal spelling", () => {
  assert.notEqual(compareJson(parseJson("1"), parseJson("1.0")), undefined);
  assert.equal(compareJson(parseJson("0.50"), parseJson("0.5")), undefined);
  assert.equal(compareJson(parseJson("1e+01"), parseJson("10.0")), undefined);
});

test("compares decimals exactly, including beyond-precision exponents", () => {
  // vectors/README.md rule 2: numbers compare numerically and exactly.
  // A long decimal is not equal to its double-rounded spelling.
  assert.notEqual(
    compareJson(
      parseJson("0.12345678901234567890123456789"),
      parseJson("0.12345678901234568"),
    ),
    undefined,
  );
  // Exponents beyond 2^53 stay distinct instead of rounding to one number.
  assert.notEqual(
    compareJson(
      parseJson("1e9007199254740993"),
      parseJson("1e9007199254740992"),
    ),
    undefined,
  );
  // An exponent sign and leading zeros are spelling, not value.
  assert.equal(compareJson(parseJson("1e+007"), parseJson("1e7")), undefined);
  assert.equal(
    compareJson(
      parseJson("1e9007199254740993"),
      parseJson("1e9007199254740993"),
    ),
    undefined,
  );
});

test("rejects exponents a double cannot hold, like Rust and C++", () => {
  // Beyond 10^18 - 1 the token is rejected rather than compared through a
  // rounded double — the same inputs Rust and C++ reject.
  for (const token of [
    "1e1000000000000000000",
    "1e-1000000000000000000",
    "1.5e-9223372036854775807",
  ]) {
    assert.throws(
      () => compareJson(parseJson(token), parseJson(token)),
      /invalid JSON number token/,
    );
  }
  // At the bound the value still compares exactly.
  assert.equal(
    compareJson(
      parseJson("1e999999999999999999"),
      parseJson("1e999999999999999999"),
    ),
    undefined,
  );
});

test("accepts zero at any exponent, like Rust and C++", () => {
  // Zero equals any spelling of zero, however large the exponent (rule 2) —
  // checked before the exponent bound.
  const cases: [string, string][] = [
    ["0.0e-9223372036854775807", "0.0e-9223372036854775806"],
    ["0e9999999999999999999999", "0.0"],
    ["0.0e-9223372036854775807", "0e9999999999999999999999"],
  ];
  for (const [a, b] of cases) {
    assert.equal(compareJson(parseJson(a), parseJson(b)), undefined);
  }
});

test("compares losses as unordered semantic sets", () => {
  const left = [
    {
      path: "output[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "source wording",
    },
    { path: "params", field: "top_k", reason: "unmapped-field" },
  ] as const;
  const right = [
    { path: "params", field: "top_k", reason: "unmapped-field" },
    {
      path: "output[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "other wording",
    },
  ] as const;

  assert.equal(compareLosses(left, right), undefined);
  assert.notEqual(compareLosses(left, right.slice(1)), undefined);
});

test("normalizes equivalent text and tool stream chunking", () => {
  const first = {
    events: [
      { type: "message_start", id: "m", model: "model" },
      {
        type: "content_block_start",
        index: 0,
        block: { type: "text", text: "" },
      },
      {
        type: "content_block_delta",
        index: 0,
        delta: { type: "text_delta", text: "Hel" },
      },
      {
        type: "content_block_delta",
        index: 0,
        delta: { type: "text_delta", text: "lo" },
      },
      { type: "content_block_stop", index: 0 },
      {
        type: "content_block_start",
        index: 1,
        block: {
          type: "tool_use",
          id: "call_1",
          name: "weather",
          input: jsonText('{"city":"Paris"}'),
        },
      },
      {
        type: "content_block_delta",
        index: 1,
        delta: { type: "input_json_delta", partial_json: jsonText('{"city":') },
      },
      {
        type: "content_block_delta",
        index: 1,
        delta: { type: "input_json_delta", partial_json: jsonText('"Paris"}') },
      },
      { type: "content_block_stop", index: 1 },
      {
        type: "message_delta",
        stop_reason: "tool_use",
        usage: { input_tokens: 3n, output_tokens: 2n },
      },
      { type: "message_done" },
    ],
  } as const;
  const second = {
    events: [
      { type: "message_start", id: "m", model: "model" },
      {
        type: "content_block_start",
        index: 0,
        block: { type: "text", text: "" },
      },
      {
        type: "content_block_delta",
        index: 0,
        delta: { type: "text_delta", text: "Hello" },
      },
      { type: "content_block_stop", index: 0 },
      {
        type: "content_block_start",
        index: 1,
        block: {
          type: "tool_use",
          id: "call_1",
          name: "weather",
          input: jsonText('{"city":"Paris"}'),
        },
      },
      {
        type: "content_block_delta",
        index: 1,
        delta: {
          type: "input_json_delta",
          partial_json: jsonText('{"city":"Paris"}'),
        },
      },
      { type: "content_block_stop", index: 1 },
      {
        type: "message_delta",
        stop_reason: "tool_use",
        usage: { input_tokens: 3n, output_tokens: 2n },
      },
      { type: "message_done" },
    ],
  } as const;

  assert.equal(compareStreams(first, second), undefined);
});

test("distinguishes tool-use signatures in equivalent stream chunking", () => {
  // spec/10 N-CC-18: the tool signature is part of the normalized block, so a
  // stream that drops or changes it must not compare equal to one that keeps
  // it, even when the call shape and input are identical.
  const withSignature = (signature?: string) =>
    ({
      events: [
        { type: "message_start", id: "m", model: "model" },
        {
          type: "content_block_start",
          index: 0,
          block: {
            type: "tool_use",
            id: "call_1",
            name: "weather",
            input: jsonText('{"city":"Paris"}'),
            ...(signature === undefined ? {} : { signature }),
          },
        },
        { type: "content_block_stop", index: 0 },
        {
          type: "message_delta",
          stop_reason: "tool_use",
          usage: { input_tokens: 1n, output_tokens: 1n },
        },
        { type: "message_done" },
      ],
    }) as const;
  assert.equal(
    compareStreams(withSignature("sig-a"), withSignature("sig-a")),
    undefined,
  );
  assert.notEqual(
    compareStreams(withSignature("sig-a"), withSignature("sig-b")),
    undefined,
  );
  assert.notEqual(
    compareStreams(withSignature("sig-a"), withSignature()),
    undefined,
  );
});

test("finds and loads repository vectors without native JSON coercion", () => {
  const root = findRepoRoot(process.cwd());
  assert.equal(root, resolve(process.cwd(), ".."));
  assert.ok(root !== undefined);
  const vectors = loadVectors(root);
  // SystemOne Jev vectors are Go-only until that face joins the TypeScript
  // wave (spec/17); the loader walks the whole vectors/ tree.
  const manifest = JSON.parse(
    readFileSync(resolve(root, "vectors/manifest.json"), "utf8"),
  ) as { vectors: readonly { file: string }[] };
  assert.equal(vectors.length, manifest.vectors.length);
  assert.equal(
    vectors.filter((vector) => vector.document.spec_version === "0.2.0").length,
    manifest.vectors.filter(
      (entry) =>
        (
          JSON.parse(
            readFileSync(resolve(root, "vectors", entry.file), "utf8"),
          ) as { spec_version: string }
        ).spec_version === "0.2.0",
    ).length,
  );
  assert.ok(
    vectors.some(
      (vector) =>
        vector.name === "responses.stream.m9-reasoning-summary-from-ir",
    ),
  );
  assert.ok(
    vectors.some(
      (vector) => vector.name === "chatcompletions.stream.m7-tool-calls-to-ir",
    ),
  );
});
