import assert from "node:assert/strict";
import test from "node:test";
import { CallRegistry } from "../src/google/gemini/call-registry.js";

test("Gemini function responses pair by native id and validate the name", () => {
  const calls = new CallRegistry();
  calls.add("call-1", "weather", "call-1");
  calls.add("call-2", "clock", "call-2");
  assert.throws(() => calls.resolve("call-2", "weather"));
  assert.equal(calls.resolve("call-2", "clock"), "call-2");
  assert.equal(calls.resolve("call-1", "weather"), "call-1");
  assert.throws(() => calls.resolve("missing", "weather"));
});

test("a native response id falls back to name for a call without a native id", () => {
  const calls = new CallRegistry();
  calls.add("gemini_call_0_0", "weather");
  assert.equal(
    calls.resolve("native-response-id", "weather"),
    "gemini_call_0_0",
  );
});

test("Gemini function responses without id match calls by name and encounter order", () => {
  const calls = new CallRegistry();
  calls.add("gemini_call_0_0", "weather");
  calls.add("gemini_call_0_1", "clock");
  calls.add("gemini_call_0_2", "weather");
  assert.equal(calls.resolve(undefined, "weather"), "gemini_call_0_0");
  assert.equal(calls.resolve(undefined, "weather"), "gemini_call_0_2");
  assert.equal(calls.resolve(undefined, "clock"), "gemini_call_0_1");
  assert.throws(() => calls.resolve(undefined, "weather"));
});
