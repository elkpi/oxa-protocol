import assert from "node:assert/strict";

import {
  decodeRequest as decodeIrRequest,
  decodeResponse as decodeIrResponse,
  encodeRequest as encodeIrRequest,
  encodeResponse as encodeIrResponse,
  type Request,
  type Response,
} from "../src/ir/index.js";
import {
  isJsonArray,
  isJsonNumber,
  type JsonArray,
  type JsonObject,
  type JsonValue,
} from "../src/json/index.js";
import type { ConversionResult, Loss } from "../src/loss.js";
import {
  compareJson,
  compareLosses,
  findRepoRoot,
  loadVectors,
} from "../src/vectest/index.js";

export interface NonstreamEncodeOptions {
  readonly geminiCompatOutput?: boolean;
  readonly officialAudioOutput?: boolean;
  // Record-typed so face-specific option unions (which carry disjoint extra
  // fields) stay assignable across adapters.
  readonly [key: string]: unknown;
}

export interface NonstreamVectorAdapter {
  decodeRequest(input: JsonObject): ConversionResult<Request>;
  decodeResponse(input: JsonObject): ConversionResult<Response>;
  encodeRequest(
    input: Request,
    options?: Record<string, unknown>,
  ): ConversionResult<JsonObject>;
  encodeResponse(
    input: Response,
    options?: Record<string, unknown>,
  ): ConversionResult<JsonObject>;
}

// Encode options implied by a vector's tags. A face adapter reads only the
// options it defines and ignores the rest.
const TAGGED_ENCODE_OPTIONS: ReadonlyArray<
  readonly [tag: string, option: NonstreamEncodeOptions]
> = [
  // N-CC-18
  ["gemini-compat-encode", { geminiCompatOutput: true }],
  // spec/19 N-AUD-2
  ["official-audio-encode", { officialAudioOutput: true }],
];

function encodeOptionsFor(document: JsonObject): NonstreamEncodeOptions {
  const tags = (document.tags as readonly string[]) ?? [];
  const options: Record<string, unknown> = {};
  for (const [tag, option] of TAGGED_ENCODE_OPTIONS)
    if (tags.includes(tag)) Object.assign(options, option);
  return options;
}

export function runNonstreamVectors(
  face: "chatcompletions" | "responses" | "anthropic" | "jev",
  adapter: NonstreamVectorAdapter,
): number {
  const root = findRepoRoot(process.cwd());
  assert.ok(root !== undefined);
  const vectors = loadVectors(root).filter(
    ({ name, document }) =>
      name.startsWith(`${face}.nonstream.`) && document.mode === "nonstream",
  );
  assert.ok(vectors.length > 0);

  for (const vector of vectors) {
    const input = object(vector.document.input, `${vector.name}.input`);
    const expectedLosses = losses(vector.document.expected_losses, vector.name);
    const isRequest = !strings(
      vector.document.tags,
      `${vector.name}.tags`,
    ).includes("response");
    const conversion = vector.document.conversion;
    let actual: JsonObject;
    let actualLosses: readonly Loss[];
    if (conversion === "to-ir") {
      if (isRequest) {
        const result = adapter.decodeRequest(input);
        actual = encodeIrRequest(result.value);
        actualLosses = result.losses;
      } else {
        const result = adapter.decodeResponse(input);
        actual = encodeIrResponse(result.value);
        actualLosses = result.losses;
      }
    } else if (isRequest) {
      const result = adapter.encodeRequest(
        decodeIrRequest(input),
        encodeOptionsFor(vector.document),
      );
      actual = result.value;
      actualLosses = result.losses;
    } else {
      const result = adapter.encodeResponse(
        decodeIrResponse(input),
        encodeOptionsFor(vector.document),
      );
      actual = result.value;
      actualLosses = result.losses;
    }
    const expected = object(
      conversion === "to-ir"
        ? vector.document.expected_ir
        : vector.document.expected_output,
      `${vector.name}.expected`,
    );
    assert.equal(compareJson(expected, actual), undefined, vector.name);
    assert.equal(
      compareLosses(expectedLosses, actualLosses),
      undefined,
      vector.name,
    );
  }
  return vectors.length;
}

export function runCrossRequestVectors(
  sourceFace: string,
  source: NonstreamVectorAdapter,
  targets: Readonly<Record<string, NonstreamVectorAdapter>>,
): number {
  const root = findRepoRoot(process.cwd());
  assert.ok(root !== undefined);
  const vectors = loadVectors(root).filter(
    ({ document }) =>
      document.mode === "nonstream" &&
      document.conversion === "protocol-to-protocol" &&
      object(document.source, "source").protocol === sourceFace &&
      object(document.source, "source").protocol !== "gemini" &&
      object(document.target, "target").protocol !== "gemini" &&
      !strings(document.tags, "tags").includes("response"),
  );
  assert.ok(vectors.length > 0);
  for (const vector of vectors) {
    const document = vector.document;
    // The Gemini face is Go-only until its TypeScript wave lands (spec/18);
    // its cross vectors are skipped here.
    if (
      object(document.source, "source").protocol === "gemini" ||
      object(document.target, "target").protocol === "gemini"
    ) {
      continue;
    }
    const target =
      targets[
        string(object(document.target, "target").protocol, "target.protocol")
      ];
    assert.ok(target !== undefined, vector.name);
    const decoded = source.decodeRequest(object(document.input, "input"));
    // The vector's tags carry the target encoder's encode options.
    const encoded = target.encodeRequest(
      decoded.value,
      encodeOptionsFor(document),
    );
    assert.equal(
      compareJson(
        object(document.expected_output, "expected_output"),
        encoded.value,
      ),
      undefined,
      vector.name,
    );
    assert.equal(
      compareLosses(losses(document.expected_losses, vector.name), [
        ...decoded.losses,
        ...encoded.losses,
      ]),
      undefined,
      vector.name,
    );
  }
  return vectors.length;
}

export function runCrossResponseVectors(
  sourceFace: string,
  source: NonstreamVectorAdapter,
  targets: Readonly<Record<string, NonstreamVectorAdapter>>,
): number {
  const root = findRepoRoot(process.cwd());
  assert.ok(root !== undefined);
  const vectors = loadVectors(root).filter(
    ({ document }) =>
      document.mode === "nonstream" &&
      document.conversion === "protocol-to-protocol" &&
      object(document.source, "source").protocol === sourceFace &&
      object(document.source, "source").protocol !== "gemini" &&
      object(document.target, "target").protocol !== "gemini" &&
      strings(document.tags, "tags").includes("response"),
  );
  assert.ok(vectors.length > 0);
  for (const vector of vectors) {
    const document = vector.document;
    // The Gemini face is Go-only until its TypeScript wave lands (spec/18);
    // its cross vectors are skipped here.
    if (
      object(document.source, "source").protocol === "gemini" ||
      object(document.target, "target").protocol === "gemini"
    ) {
      continue;
    }
    const target =
      targets[
        string(object(document.target, "target").protocol, "target.protocol")
      ];
    assert.ok(target !== undefined, vector.name);
    const decoded = source.decodeResponse(object(document.input, "input"));
    const encoded = target.encodeResponse(decoded.value);
    assert.equal(
      compareJson(
        object(document.expected_output, "expected_output"),
        encoded.value,
      ),
      undefined,
      vector.name,
    );
    assert.equal(
      compareLosses(losses(document.expected_losses, vector.name), [
        ...decoded.losses,
        ...encoded.losses,
      ]),
      undefined,
      vector.name,
    );
  }
  return vectors.length;
}

function losses(value: JsonValue | undefined, name: string): readonly Loss[] {
  return array(value, `${name}.expected_losses`).map((entry, index) => {
    const item = object(entry, `${name}.expected_losses[${index}]`);
    return {
      path: string(item.path, "loss.path"),
      field: string(item.field, "loss.field"),
      reason: string(item.reason, "loss.reason") as Loss["reason"],
      ...(item.detail === undefined
        ? {}
        : { detail: string(item.detail, "loss.detail") }),
    };
  });
}

function strings(
  value: JsonValue | undefined,
  name: string,
): readonly string[] {
  return array(value, name).map((entry) => string(entry, name));
}

function array(value: JsonValue | undefined, name: string): JsonArray {
  if (!isJsonArray(value)) throw new Error(`${name}: expected array`);
  return value;
}

function object(value: JsonValue | undefined, name: string): JsonObject {
  if (
    value === undefined ||
    value === null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    throw new Error(`${name}: expected object`);
  return value;
}

function string(value: JsonValue | undefined, name: string): string {
  if (typeof value !== "string") throw new Error(`${name}: expected string`);
  return value;
}
