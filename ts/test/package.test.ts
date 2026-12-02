import assert from "node:assert/strict";
import test from "node:test";

import * as oxa from "../src/index.js";
import { ir, json, packageName } from "../src/index.js";

test("exports its npm package name", () => {
  assert.equal(packageName, "@elkpi/oxa");
});

test("re-exports the lossless JSON namespace", () => {
  assert.equal(json.stringifyJson(json.parseJson("1.0")), "1.0");
});

test("exports Interactions converters through the package root", () => {
  const interactions: unknown = Reflect.get(oxa, "interactions");
  assert.ok(interactions && typeof interactions === "object");
  assert.equal(typeof Reflect.get(interactions, "decodeRequest"), "function");
  assert.equal(typeof Reflect.get(interactions, "encodeResponse"), "function");
  assert.equal(
    typeof Reflect.get(interactions, "InteractionsStreamDecoder"),
    "function",
  );
  assert.equal(
    typeof Reflect.get(interactions, "InteractionsStreamEncoder"),
    "function",
  );
});

test("re-exports the IR namespace", () => {
  assert.equal(ir.specVersion, "0.3.0");
});
