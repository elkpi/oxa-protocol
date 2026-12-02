import assert from "node:assert/strict";
import test from "node:test";
import {
  decodeRequest as decodeIrRequest,
  decodeResponse as decodeIrResponse,
  encodeRequest as encodeIrRequest,
  encodeResponse as encodeIrResponse,
} from "../src/ir/index.js";
import {
  isJsonArray,
  isJsonNumber,
  parseJson,
  stringifyJson,
  type JsonArray,
  type JsonObject,
  type JsonValue,
} from "../src/json/index.js";
import type { Loss } from "../src/loss.js";
import {
  compareJson,
  compareLosses,
  findRepoRoot,
  loadVectors,
} from "../src/vectest/index.js";
import {
  decodeRequest,
  decodeResponse,
  encodeRequest,
  encodeResponse,
} from "../src/google/interactions/convert.js";

test("preserves raw function arguments in request and response encoding", () => {
  const argumentsText = '{ "city": "P\\u0061ris", "n": 1e+01 }';
  const call = `{"type":"function_call","id":"c1","name":"weather","arguments":${argumentsText}}`;
  const request = object(
    parseJson(
      `{"model":"m","input":[${call},{"type":"function_result","call_id":"c1","result":"ok"}]}`,
    ),
    "request",
  );
  const response = object(
    parseJson(
      `{"id":"r","model":"m","status":"requires_action","steps":[${call}]}`,
    ),
    "response",
  );
  const requestResult = encodeRequest(decodeRequest(request).value);
  const responseResult = encodeResponse(decodeResponse(response).value);
  assert.ok(stringifyJson(requestResult.value).includes(argumentsText));
  assert.ok(stringifyJson(responseResult.value).includes(argumentsText));
});

test("runs all nonstream Interactions vectors", () => {
  const root = findRepoRoot(process.cwd());
  assert.ok(root);
  const vectors = loadVectors(root).filter((vector) =>
    vector.name.startsWith("interactions.nonstream."),
  );
  assert.equal(vectors.length, 16);
  for (const vector of vectors) {
    const input = object(vector.document.input, vector.name);
    const isResponse = strings(vector.document.tags, vector.name).includes(
      "response",
    );
    const expected = object(
      vector.document.conversion === "to-ir"
        ? vector.document.expected_ir
        : vector.document.expected_output,
      vector.name,
    );
    const decoded =
      vector.document.conversion === "to-ir"
        ? isResponse
          ? decodeResponse(input)
          : decodeRequest(input)
        : undefined;
    const result =
      vector.document.conversion === "to-ir"
        ? {
            value: isResponse
              ? encodeIrResponse(decodeResponse(input).value)
              : encodeIrRequest(decodeRequest(input).value),
            losses: decoded!.losses,
          }
        : isResponse
          ? encodeResponse(decodeIrResponse(input))
          : encodeRequest(decodeIrRequest(input));
    assert.equal(compareJson(expected, result.value), undefined, vector.name);
    assert.equal(
      compareLosses(
        lossRecords(vector.document.expected_losses, vector.name),
        result.losses,
      ),
      undefined,
      vector.name,
    );
  }
});

function lossRecords(
  value: JsonValue | undefined,
  name: string,
): readonly Loss[] {
  return array(value, name).map((entry) => {
    const item = object(entry, name);
    return {
      path: string(item.path, "path"),
      field: string(item.field, "field"),
      reason: string(item.reason, "reason") as Loss["reason"],
      ...(item.detail === undefined
        ? {}
        : { detail: string(item.detail, "detail") }),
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
