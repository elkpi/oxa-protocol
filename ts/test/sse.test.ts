import assert from "node:assert/strict";
import test from "node:test";

import { OxaError, sse } from "../src/index.js";
import { SseDecoder, encodeSse } from "../src/sse/index.js";

const encoder = new TextEncoder();
const decoder = new TextDecoder();

test("frames UTF-8 data split inside a code point", () => {
  const bytes = encoder.encode("data: 你\n\n");
  const stream = new SseDecoder();
  assert.deepEqual(stream.feed(bytes.slice(0, 7)), []);
  assert.deepEqual(stream.feed(bytes.slice(7)), [{ data: "你" }]);
});

test("keeps DONE opaque while supporting CRLF and multiline data", () => {
  const stream = new SseDecoder();
  assert.deepEqual(
    stream.feed(
      encoder.encode(
        "event: delta\r\ndata: first\r\ndata: second\r\n\r\ndata: [DONE]\n\n",
      ),
    ),
    [{ event: "delta", data: "first\nsecond" }, { data: "[DONE]" }],
  );
});

test("encodes opaque frames", () => {
  assert.equal(
    decoder.decode(encodeSse({ event: "delta", data: "a\nb" })),
    "event: delta\ndata: a\ndata: b\n\n",
  );
});

test("flushes a trailing frame and exposes SSE at the package root", () => {
  const stream = new sse.SseDecoder();
  assert.deepEqual(stream.feed(encoder.encode("data: tail")), []);
  assert.deepEqual(stream.flush(), [{ data: "tail" }]);
});

test("frames long lines split into tiny chunks without losing boundaries", () => {
  const payload = "x".repeat(300);
  const text =
    "event: delta\r\ndata: first\r\ndata: " +
    payload +
    "\n: comment\nid: 7\n\n" +
    "data: second\n\ndata: [DONE]\n\n";
  const bytes = encoder.encode(text);
  const stream = new SseDecoder();
  const events = [];
  for (let index = 0; index < bytes.length; index += 1) {
    events.push(...stream.feed(bytes.slice(index, index + 1)));
  }
  events.push(...stream.flush());
  assert.deepEqual(events, [
    { event: "delta", data: "first\n" + payload },
    { data: "second" },
    { data: "[DONE]" },
  ]);
});

test("ignores comment and unknown-field-only frames and trims trailing CR", () => {
  const stream = new SseDecoder();
  assert.deepEqual(
    stream.feed(
      encoder.encode(": ping\r\nid: 1\r\nretry: 1000\r\n\r\ndata: tail\r"),
    ),
    [],
  );
  assert.deepEqual(stream.flush(), [{ data: "tail" }]);
});

test("flushes idempotently and accepts empty chunks", () => {
  const stream = new SseDecoder();
  assert.deepEqual(stream.feed(new Uint8Array()), []);
  assert.deepEqual(stream.feed(encoder.encode("data: a\n\n")), [{ data: "a" }]);
  assert.deepEqual(stream.flush(), []);
  assert.deepEqual(stream.flush(), []);
});

test("rejects invalid UTF-8 in a complete line", () => {
  const stream = new SseDecoder();
  assert.throws(
    () =>
      stream.feed(
        new Uint8Array([0x64, 0x61, 0x74, 0x61, 0x3a, 0x20, 0xff, 0x0a]),
      ),
    (error: unknown) =>
      error instanceof OxaError && error.code === "invalid-json",
  );
});
