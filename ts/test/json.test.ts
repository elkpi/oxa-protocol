import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import {
  fromValue,
  integer,
  isJsonNumber,
  jsonText,
  parseJson,
  stringifyJson,
  type JsonNumber,
  type JsonObject,
  type JsonValue,
} from "../src/json/index.js";
import { parseJsonLite } from "../src/json/parse.js";
import { sourceKeysOf, sourceTextOf } from "../src/json/value.js";

function expectNumber(value: JsonValue | undefined): JsonNumber {
  assert.ok(value !== null && typeof value === "object" && "kind" in value);
  assert.equal(value.kind, "number");
  return value as JsonNumber;
}

test("preserves non-integer spelling and large integers", () => {
  const value = parseJson('{"a":1.0,"b":9007199254740993}') as JsonObject;

  assert.equal(stringifyJson(value), '{"a":1.0,"b":9007199254740993}');
  assert.equal(expectNumber(value.a).token, "1.0");
  assert.equal(expectNumber(value.b).isInteger, true);
});

test("rejects malformed JSON with a stable error code", () => {
  assert.throws(
    () => parseJson("{"),
    (error: unknown) =>
      error instanceof OxaError && error.code === "invalid-json",
  );
});

test("rejects forged invalid numeric tokens during serialization", () => {
  const forged = { kind: "number", token: "01", isInteger: true } as JsonNumber;

  assert.throws(
    () => stringifyJson(forged),
    (error: unknown) =>
      error instanceof OxaError && error.code === "invalid-json",
  );
});

test("keeps __proto__ as an own parsed property", () => {
  const value = parseJson('{"__proto__":{"x":1},"a":2}') as JsonObject;

  assert.equal(Object.prototype.hasOwnProperty.call(value, "__proto__"), true);
  assert.equal(stringifyJson(value), '{"__proto__":{"x":1},"a":2}');
  assert.equal(Object.getPrototypeOf(value), Object.prototype);
  assert.equal(expectNumber(value.a).token, "2");
});

test("constructs JSON values only through explicit canonicalization helpers", () => {
  assert.equal(stringifyJson(integer(9007199254740993n)), "9007199254740993");
  assert.equal(
    stringifyJson(fromValue({ enabled: true, count: 1 })),
    '{"enabled":true,"count":1}',
  );
  assert.equal(jsonText('{"tool":1.0}'), '{"tool":1.0}');
  assert.throws(
    () => fromValue(Number.NaN),
    (error: unknown) =>
      error instanceof OxaError && error.code === "invalid-json",
  );
});

test("lite parsing keeps key order and number classification without source text", () => {
  const lite = parseJsonLite(
    '{"2":{"kind":"number","token":"1","isInteger":true},"0":1}',
  ) as JsonObject;

  assert.deepEqual(sourceKeysOf(lite), ["2", "0"]);
  assert.equal(sourceTextOf(lite), undefined);
  assert.equal(isJsonNumber(lite["2"]), false);
  assert.deepEqual((lite["2"] as JsonObject)["kind"], "number");
});
