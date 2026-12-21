import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";

import {
  ResponsesStreamDecoder,
  ResponsesStreamEncoder,
  type ResponsesOutputItem,
  type ResponsesStreamEvent,
} from "../src/openai/responses/index.js";
import { responses } from "../src/index.js";
import { jsonText } from "../src/json/index.js";
import { OxaError } from "../src/error.js";
import { maxUsageTokens, type Event } from "../src/ir/index.js";
import { findRepoRoot } from "../src/vectest/index.js";

function streamVectorEvents(name: string): Record<string, unknown>[] {
  const root = findRepoRoot(process.cwd());
  if (root === undefined) throw new Error("repository root not found");
  const vector = JSON.parse(
    readFileSync(
      join(root, "vectors", "responses", "stream", `${name}.json`),
      "utf8",
    ),
  ) as { input: { events: Record<string, unknown>[] } };
  return vector.input.events;
}

function created(id: string, model: string): ResponsesStreamEvent {
  return {
    type: "response.created",
    response: {
      id,
      object: "response",
      status: "in_progress",
      model,
      output: [],
    },
  };
}

test("rejects invalid usage as OxaError and allows terminal retry", () => {
  for (const usage of [42, { input_tokens: null, output_tokens: 0 }]) {
    const decoder = new ResponsesStreamDecoder();
    decoder.Feed(created("r", "m"));
    const response = {
      id: "r",
      object: "response",
      status: "completed",
      model: "m",
      output: [],
      usage,
    };
    assert.throws(
      () =>
        decoder.feedJSON(
          JSON.stringify({ type: "response.completed", response }),
        ),
      OxaError,
    );
    const events = decoder.feedJSON(
      JSON.stringify({
        type: "response.completed",
        response: { ...response, usage: { output_tokens: 1 } },
      }),
    );
    assert.equal(events[0]?.type, "message_delta");
  }
});

test("treats a null error as absent in terminal events", () => {
  const completed = new ResponsesStreamDecoder();
  completed.Feed(created("r", "m"));
  const events = completed.feedJSON(
    JSON.stringify({
      type: "response.completed",
      response: {
        id: "r",
        object: "response",
        status: "completed",
        model: "m",
        output: [],
        error: null,
      },
    }),
  );
  assert.equal(events[0]?.type, "message_delta");
  assert.equal(
    events[0]?.type === "message_delta" && events[0].stop_reason,
    "end_turn",
  );

  const incomplete = new ResponsesStreamDecoder();
  incomplete.Feed(created("r", "m"));
  const stopped = incomplete.feedJSON(
    JSON.stringify({
      type: "response.incomplete",
      response: {
        id: "r",
        object: "response",
        status: "incomplete",
        model: "m",
        output: [],
        error: null,
        incomplete_details: { reason: "max_output_tokens" },
      },
    }),
  );
  assert.equal(
    stopped[0]?.type === "message_delta" && stopped[0].stop_reason,
    "max_tokens",
  );
});

test("roots terminal losses at response and keeps source order", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("r", "m"));
  decoder.feedJSON(
    JSON.stringify({
      type: "response.failed",
      response: {
        id: "r",
        object: "response",
        status: "failed",
        model: "m",
        error: { code: "server_error", message: "boom" },
        service_tier: "default",
        output: [],
      },
      vendor_extra: null,
    }),
  );
  assert.deepEqual(
    decoder.Losses().map((loss) => loss.path),
    ["response.error", "response.service_tier", "vendor_extra"],
  );
});

test("rejects a derived total outside int64 and permits a retry", () => {
  const response = {
    id: "r",
    model: "m",
    content: [],
    stop_reason: "end_turn",
    usage: { input_tokens: maxUsageTokens, output_tokens: 1n },
  };
  assert.throws(() => responses.encodeResponse(response as never), OxaError);
  const encoder = new ResponsesStreamEncoder();
  const decoder = new ResponsesStreamDecoder();
  const apply = (event: Event): readonly ResponsesStreamEvent[] => {
    const chunks = encoder.Apply(event).value;
    for (const chunk of chunks) decoder.Feed(chunk);
    return chunks;
  };
  apply({ type: "message_start", id: "r", model: "m" });
  apply({
    type: "content_block_start",
    index: 0,
    block: { type: "text", text: "ok" },
  });
  apply({ type: "content_block_stop", index: 0 });
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "end_turn",
        usage: { input_tokens: maxUsageTokens, output_tokens: 1n },
      }),
    OxaError,
  );
  const chunks = apply({
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 1n, output_tokens: 1n },
  });
  assert.deepEqual(
    chunks.map((chunk) => chunk.type),
    ["response.output_item.done", "response.completed"],
  );
  const completed = chunks[1];
  assert(completed !== undefined && completed.type === "response.completed");
  if (completed.type !== "response.completed") return;
  assert.equal(completed.response?.output.length, 1);
});

test("rejects a terminal stop reason and detail before state changes", () => {
  const encoder = new ResponsesStreamEncoder();
  const decoder = new ResponsesStreamDecoder();
  const apply = (event: Event): readonly ResponsesStreamEvent[] => {
    const chunks = encoder.Apply(event).value;
    for (const chunk of chunks) decoder.Feed(chunk);
    return chunks;
  };
  apply({ type: "message_start", id: "r", model: "m" });
  apply({
    type: "content_block_start",
    index: 0,
    block: { type: "text", text: "ok" },
  });
  // A terminal event submitted while a block is still open is a grammar
  // rejection; it must roll the loss ordinal back as well (spec/20 §2.2).
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "end_turn",
        usage: { input_tokens: 1n, output_tokens: 1n },
      }),
    OxaError,
  );
  apply({ type: "content_block_stop", index: 0 });
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "other",
        usage: { input_tokens: 1n, output_tokens: 1n },
      }),
    OxaError,
  );
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "end_turn",
        usage: {
          input_tokens: 1n,
          output_tokens: 1n,
          input_tokens_details: { cached_tokens: -1n },
        },
      }),
    OxaError,
  );
  // A runtime stop reason outside the IR union is also rejected before any
  // state changes.
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "future_stop",
        usage: { input_tokens: 1n, output_tokens: 1n },
      } as unknown as Event),
    OxaError,
  );
  // A rejected event must not advance the loss ordinal (spec/20 §2.2).
  const signed = encoder.Apply({
    type: "content_block_start",
    index: 1,
    block: { type: "text", text: "more", signature: "sig" },
  });
  assert.deepEqual(
    signed.losses.map((loss) => loss.path),
    ["events[3].block"],
  );
  for (const chunk of signed.value) decoder.Feed(chunk);
  const stopped = encoder.Apply({ type: "content_block_stop", index: 1 });
  for (const chunk of stopped.value) decoder.Feed(chunk);
  const chunks = apply({
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 1n, output_tokens: 1n },
  });
  assert.deepEqual(
    chunks.map((chunk) => chunk.type),
    ["response.output_item.done", "response.completed"],
  );
});

test("accepts a typed Feed of an error-null terminal event", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("r", "m"));
  const events = decoder.Feed({
    type: "response.completed",
    response: {
      id: "r",
      object: "response",
      status: "completed",
      model: "m",
      output: [],
      error: null,
    },
  } as ResponsesStreamEvent);
  const delta = events.find((event) => event.type === "message_delta");
  assert.equal(
    delta?.type === "message_delta" && delta.stop_reason,
    "end_turn",
  );
});

test("absorbs unmodeled fields inside a skipped part", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.feedJSON(JSON.stringify(created("r", "m")));
  decoder.feedJSON(
    JSON.stringify({
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    }),
  );
  const part = { type: "refusal", refusal: "no", vendor_detail: null };
  const ident = { output_index: 0, item_id: "msg_1", content_index: 0 };
  decoder.feedJSON(
    JSON.stringify({
      type: "response.content_part.added",
      ...ident,
      part,
      vendor_added: null,
    }),
  );
  decoder.feedJSON(
    JSON.stringify({
      type: "response.content_part.done",
      ...ident,
      part: { ...part, vendor_done: null },
    }),
  );
  decoder.feedJSON(
    JSON.stringify({
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "completed",
        content: [part],
      },
    }),
  );
  assert.deepEqual(
    decoder.Losses().map((loss) => [loss.path, loss.field, loss.reason]),
    [
      ["output[0].content[0]", "type", "unsupported-semantic"],
      ["vendor_added", "vendor_added", "unmapped-field"],
    ],
  );
});

test("absorbs only each skipped unit's own payload", () => {
  const decoder = new ResponsesStreamDecoder();
  for (const event of streamVectorEvents("skipped-unit-absorption-to-ir"))
    decoder.feedJSON(JSON.stringify(event));
  assert.deepEqual(
    decoder.Losses().map((loss) => [loss.path, loss.reason]),
    [
      ["output[0].content[0]", "unsupported-semantic"],
      ["vendor_event", "unmapped-field"],
      ["output[0].content[1]", "unsupported-semantic"],
      ["part.vendor_added", "unmapped-field"],
      ["part.vendor_done", "unmapped-field"],
      ["item.content[2].vendor_out", "unmapped-field"],
      ["response.output[0].content[2].vendor_term_out", "unmapped-field"],
    ],
  );

  const skippedItem = new ResponsesStreamDecoder();
  const feedItem = (event: object) =>
    skippedItem.feedJSON(JSON.stringify(event));
  feedItem({
    type: "response.created",
    response: {
      id: "r",
      object: "response",
      status: "in_progress",
      model: "m",
      output: [],
    },
  });
  const output = {
    type: "function_call_output",
    id: "out_1",
    call_id: "c",
    output: "done",
  };
  feedItem({
    type: "response.output_item.added",
    output_index: 0,
    item: { ...output, vendor_item: null },
  });
  feedItem({
    type: "response.output_item.done",
    output_index: 0,
    item: { ...output, vendor_snap: null },
    vendor_event: null,
  });
  assert.deepEqual(
    skippedItem.Losses().map((loss) => [loss.path, loss.reason]),
    [
      ["output[0]", "unsupported-semantic"],
      ["vendor_event", "unmapped-field"],
    ],
  );

  // The terminal snapshot is matched by item id and type, not array position:
  // omitting the skipped first item must not absorb the message that shifts
  // into its place.
  const shifted = new ResponsesStreamDecoder();
  for (const event of [
    created("r", "m"),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "function_call_output",
        id: "out_1",
        call_id: "c",
        output: "done",
      },
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "function_call_output",
        id: "out_1",
        call_id: "c",
        output: "done",
      },
    },
    {
      type: "response.output_item.added",
      output_index: 1,
      item: {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    },
    {
      type: "response.content_part.added",
      output_index: 1,
      item_id: "msg_1",
      content_index: 0,
      part: { type: "output_text", text: "" },
    },
    {
      type: "response.output_text.delta",
      output_index: 1,
      item_id: "msg_1",
      content_index: 0,
      delta: "ok",
    },
    {
      type: "response.output_text.done",
      output_index: 1,
      item_id: "msg_1",
      content_index: 0,
      text: "ok",
    },
    {
      type: "response.content_part.done",
      output_index: 1,
      item_id: "msg_1",
      content_index: 0,
      part: { type: "output_text", text: "ok" },
    },
    {
      type: "response.output_item.done",
      output_index: 1,
      item: {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "completed",
        content: [{ type: "output_text", text: "ok" }],
      },
    },
    {
      type: "response.completed",
      response: {
        id: "r",
        object: "response",
        status: "completed",
        model: "m",
        output: [
          {
            type: "message",
            id: "msg_1",
            role: "assistant",
            status: "completed",
            content: [{ type: "output_text", text: "ok", vendor_term: null }],
          },
        ],
        usage: { input_tokens: 1, output_tokens: 2, total_tokens: 3 },
      },
    },
  ])
    shifted.feedJSON(JSON.stringify(event));
  assert.deepEqual(
    shifted.Losses().map((loss) => [loss.path, loss.reason]),
    [
      ["output[0]", "unsupported-semantic"],
      ["response.output[0].content[0].vendor_term", "unmapped-field"],
    ],
  );

  // A snapshot part that no longer matches the dropped part's native type is
  // not inside the dropped unit.
  const retyped = new ResponsesStreamDecoder();
  for (const event of [
    created("r", "m"),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    },
    {
      type: "response.content_part.added",
      output_index: 0,
      item_id: "msg_1",
      content_index: 0,
      part: { type: "refusal", refusal: "a", vendor_a: null },
    },
    {
      type: "response.content_part.done",
      output_index: 0,
      item_id: "msg_1",
      content_index: 0,
      part: { type: "refusal", refusal: "a" },
    },
    {
      type: "response.content_part.added",
      output_index: 0,
      item_id: "msg_1",
      content_index: 1,
      part: { type: "output_text", text: "" },
    },
    {
      type: "response.output_text.delta",
      output_index: 0,
      item_id: "msg_1",
      content_index: 1,
      delta: "ok",
    },
    {
      type: "response.output_text.done",
      output_index: 0,
      item_id: "msg_1",
      content_index: 1,
      text: "ok",
    },
    {
      type: "response.content_part.done",
      output_index: 0,
      item_id: "msg_1",
      content_index: 1,
      part: { type: "output_text", text: "ok" },
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "completed",
        content: [
          { type: "output_text", text: "replaced", vendor_snap: null },
          { type: "output_text", text: "ok" },
        ],
      },
    },
    {
      type: "response.completed",
      response: {
        id: "r",
        object: "response",
        status: "completed",
        model: "m",
        output: [],
        usage: { input_tokens: 1, output_tokens: 2, total_tokens: 3 },
      },
    },
  ])
    retyped.feedJSON(JSON.stringify(event));
  assert.deepEqual(
    retyped.Losses().map((loss) => [loss.path, loss.reason]),
    [
      ["output[0].content[0]", "unsupported-semantic"],
      ["item.content[0].vendor_snap", "unmapped-field"],
    ],
  );

  // A skipped reasoning summary part keeps its `summary[i]` path and is
  // anchored at the event's `part` member; it does not add an empty-summary
  // item loss on top.
  const summary = new ResponsesStreamDecoder();
  for (const event of [
    created("r", "m"),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: { type: "reasoning", id: "reason", summary: [] },
    },
    {
      type: "response.reasoning_summary_part.added",
      output_index: 0,
      item_id: "reason",
      content_index: 0,
      part: { type: "vendor_summary", text: "x" },
      vendor_after_part: null,
    },
    {
      type: "response.reasoning_summary_part.done",
      output_index: 0,
      item_id: "reason",
      content_index: 0,
      part: { type: "vendor_summary", text: "x" },
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "reasoning",
        id: "reason",
        status: "completed",
        summary: [{ type: "vendor_summary", text: "x", vendor_snap: null }],
      },
    },
    {
      type: "response.completed",
      response: {
        id: "r",
        object: "response",
        status: "completed",
        model: "m",
        output: [],
        usage: { input_tokens: 1, output_tokens: 2, total_tokens: 3 },
      },
    },
  ])
    summary.feedJSON(JSON.stringify(event));
  assert.deepEqual(
    summary.Losses().map((loss) => [loss.path, loss.reason]),
    [
      ["output[0].summary[0]", "unsupported-semantic"],
      ["vendor_after_part", "unmapped-field"],
    ],
  );

  // An empty item id cannot identify a snapshot entry when another streamed
  // item has the same empty id and type: the message keeps its loss.
  const emptyIds = new ResponsesStreamDecoder();
  for (const event of [
    created("r", "m"),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "",
        role: "user",
        status: "in_progress",
        content: [],
      },
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "message",
        id: "",
        role: "user",
        status: "completed",
        content: [],
      },
    },
    {
      type: "response.output_item.added",
      output_index: 1,
      item: {
        type: "message",
        id: "",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    },
    {
      type: "response.content_part.added",
      output_index: 1,
      item_id: "",
      content_index: 0,
      part: { type: "output_text", text: "" },
    },
    {
      type: "response.output_text.delta",
      output_index: 1,
      item_id: "",
      content_index: 0,
      delta: "ok",
    },
    {
      type: "response.output_text.done",
      output_index: 1,
      item_id: "",
      content_index: 0,
      text: "ok",
    },
    {
      type: "response.content_part.done",
      output_index: 1,
      item_id: "",
      content_index: 0,
      part: { type: "output_text", text: "ok" },
    },
    {
      type: "response.output_item.done",
      output_index: 1,
      item: {
        type: "message",
        id: "",
        role: "assistant",
        status: "completed",
        content: [{ type: "output_text", text: "ok" }],
      },
    },
    {
      type: "response.completed",
      response: {
        id: "r",
        object: "response",
        status: "completed",
        model: "m",
        output: [
          {
            type: "message",
            id: "",
            role: "assistant",
            status: "completed",
            content: [{ type: "output_text", text: "ok", vendor_term: null }],
          },
        ],
        usage: { input_tokens: 1, output_tokens: 2, total_tokens: 3 },
      },
    },
  ])
    emptyIds.feedJSON(JSON.stringify(event));
  assert.deepEqual(
    emptyIds.Losses().map((loss) => [loss.path, loss.reason]),
    [
      ["output[0]", "unsupported-semantic"],
      ["response.output[0].content[0].vendor_term", "unmapped-field"],
    ],
  );

  // A skipped reasoning summary part must close before another part or the
  // item.
  const openSummary = new ResponsesStreamDecoder();
  openSummary.feedJSON(JSON.stringify(created("r", "m")));
  openSummary.feedJSON(
    JSON.stringify({
      type: "response.output_item.added",
      output_index: 0,
      item: { type: "reasoning", id: "reason", summary: [] },
    }),
  );
  openSummary.feedJSON(
    JSON.stringify({
      type: "response.reasoning_summary_part.added",
      output_index: 0,
      item_id: "reason",
      content_index: 0,
      part: { type: "vendor_summary", text: "x" },
    }),
  );
  assert.throws(
    () =>
      openSummary.feedJSON(
        JSON.stringify({
          type: "response.content_part.added",
          output_index: 0,
          item_id: "reason",
          content_index: 0,
          part: { type: "reasoning_text", text: "" },
        }),
      ),
    /part still open/,
  );
  assert.throws(
    () =>
      openSummary.feedJSON(
        JSON.stringify({
          type: "response.output_item.done",
          output_index: 0,
          item: {
            type: "reasoning",
            id: "reason",
            status: "completed",
            summary: [{ type: "vendor_summary", text: "x" }],
          },
        }),
      ),
    /part still open/,
  );
});

test("anchors a streamed part loss at its source position", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.feedJSON(JSON.stringify(created("r", "m")));
  decoder.feedJSON(
    JSON.stringify({
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    }),
  );
  decoder.feedJSON(
    JSON.stringify({
      type: "response.content_part.added",
      output_index: 0,
      item_id: "msg_1",
      content_index: 0,
      part: { type: "output_image" },
      vendor_extra: null,
      "output[0].content[0]": null,
    }),
  );
  assert.deepEqual(
    decoder.Losses().map((loss) => [loss.path, loss.field, loss.reason]),
    [
      ["output[0].content[0]", "type", "unsupported-semantic"],
      ["vendor_extra", "vendor_extra", "unmapped-field"],
      ["output[0].content[0]", "output[0].content[0]", "unmapped-field"],
    ],
  );
});

test("round-trips a streamed refusal without a loss", () => {
  const encoder = new ResponsesStreamEncoder();
  const decoder = new ResponsesStreamDecoder();
  const chunks: ResponsesStreamEvent[] = [];
  for (const event of [
    { type: "message_start", id: "r", model: "m" },
    {
      type: "message_delta",
      stop_reason: "refusal",
      usage: { input_tokens: 0n, output_tokens: 0n },
    },
  ] as Event[]) {
    chunks.push(...encoder.Apply(event).value);
  }
  const decoded = chunks.flatMap((chunk) => decoder.Feed(chunk));
  const delta = decoded.find((event) => event.type === "message_delta");
  assert.equal(delta?.type === "message_delta" && delta.stop_reason, "refusal");
  assert.deepEqual(decoder.Losses(), []);
});

test("decodes the M7 Responses function call vector with exact opaque fragments", () => {
  const decoder = new ResponsesStreamDecoder();
  const events: ResponsesStreamEvent[] = [
    created("resp_fc1", "gpt-4o-mini"),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "function_call",
        id: "fc_1",
        call_id: "call_1",
        name: "weather",
        status: "in_progress",
        arguments: '{"city":',
      },
    },
    {
      type: "response.function_call_arguments.delta",
      item_id: "fc_1",
      output_index: 0,
      delta: ' "P\\u0041ris",',
    },
    {
      type: "response.function_call_arguments.delta",
      item_id: "fc_1",
      output_index: 0,
      delta: "",
    },
    {
      type: "response.function_call_arguments.delta",
      item_id: "fc_1",
      output_index: 0,
      delta: ' "days": 1e+01}',
    },
    {
      type: "response.function_call_arguments.done",
      item_id: "fc_1",
      output_index: 0,
      call_id: "call_1",
      name: "weather",
      arguments: '{"city": "P\\u0041ris", "days": 1e+01}',
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "function_call",
        id: "fc_1",
        call_id: "call_1",
        name: "weather",
        status: "completed",
        arguments: '{"city": "P\\u0041ris", "days": 1e+01}',
      },
    },
    {
      type: "response.completed",
      response: {
        id: "resp_fc1",
        object: "response",
        status: "completed",
        model: "gpt-4o-mini",
        output: [],
        usage: { input_tokens: 9n, output_tokens: 4n, total_tokens: 13n },
      },
    },
  ];

  const actual = events.flatMap((event) => decoder.Feed(event));
  assert.deepEqual(actual, [
    { type: "message_start", id: "resp_fc1", model: "gpt-4o-mini" },
    {
      type: "content_block_start",
      index: 0,
      block: {
        type: "tool_use",
        id: "call_1",
        name: "weather",
        input: jsonText('{"city": "P\\u0041ris", "days": 1e+01}'),
      },
    },
    ...['{"city":', ' "P\\u0041ris",', "", ' "days": 1e+01}'].map(
      (partial_json) => ({
        type: "content_block_delta" as const,
        index: 0,
        delta: {
          type: "input_json_delta" as const,
          partial_json: jsonText(partial_json),
        },
      }),
    ),
    { type: "content_block_stop", index: 0 },
    {
      type: "message_delta",
      stop_reason: "tool_use",
      usage: { input_tokens: 9n, output_tokens: 4n },
    },
    { type: "message_done" },
  ] satisfies readonly Event[]);
  assert.deepEqual(decoder.Flush(), []);
  assert.deepEqual(decoder.Losses(), []);
});

test("absorbs an M7 function_call_output item with exactly one vector loss", () => {
  const decoder = new ResponsesStreamDecoder();
  const actual = [
    created("resp_fco1", "gpt-4o-mini"),
    {
      type: "response.output_item.added" as const,
      output_index: 0,
      item: {
        type: "function_call_output",
        id: "fco_1",
        call_id: "call_1",
        status: "in_progress",
        output: "",
      },
    },
    {
      type: "response.output_item.done" as const,
      output_index: 0,
      item: {
        type: "function_call_output",
        id: "fco_1",
        call_id: "call_1",
        status: "completed",
        output: "Sunny, 22",
      },
    },
    {
      type: "response.completed" as const,
      response: {
        id: "resp_fco1",
        object: "response",
        status: "completed",
        model: "gpt-4o-mini",
        output: [],
        usage: { input_tokens: 4n, output_tokens: 2n, total_tokens: 6n },
      },
    },
  ].flatMap((event) => decoder.Feed(event));

  assert.deepEqual(actual, [
    { type: "message_start", id: "resp_fco1", model: "gpt-4o-mini" },
    {
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: 4n, output_tokens: 2n },
    },
    { type: "message_done" },
  ]);
  assert.deepEqual(decoder.Losses(), [
    {
      path: "output[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail:
        "N-S-10: Responses function_call_output has no supported IR block mapping; response.output_item.done completes and is absorbed for this item-only lifecycle vector",
    },
  ]);
});

test("keeps output_text strict while accepting unknown content parts", () => {
  type OutputPart = NonNullable<ResponsesStreamEvent["part"]>;
  const textPart: OutputPart = {
    type: "output_text",
    text: "hello",
    annotations: [],
  };
  const imagePart: OutputPart = { type: "output_image" };
  const partValue = (part: OutputPart): string =>
    part.type === "output_text" ? part.text : part.type;
  // @ts-expect-error output_text requires both text and annotations.
  const incompleteText: OutputPart = { type: "output_text" };

  assert.equal(partValue(textPart), "hello");
  assert.equal(partValue(imagePart), "output_image");
  void incompleteText;
});

test("contains a skipped output_image part and its unknown descendant in one loss", () => {
  const decoder = new ResponsesStreamDecoder();
  const imagePart = { type: "output_image" } as const;
  const actual = [
    created("resp_image", "gpt-4o-mini"),
    {
      type: "response.output_item.added" as const,
      output_index: 0,
      item: {
        type: "message",
        id: "msg_image",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    },
    {
      type: "response.content_part.added" as const,
      item_id: "msg_image",
      output_index: 0,
      content_index: 0,
      part: imagePart,
    },
    {
      type: "response.output_image.delta" as const,
      item_id: "msg_image",
      output_index: 0,
      content_index: 0,
      delta: "opaque-image-fragment",
    },
    {
      type: "response.content_part.done" as const,
      item_id: "msg_image",
      output_index: 0,
      content_index: 0,
      part: imagePart,
    },
    {
      type: "response.output_item.done" as const,
      output_index: 0,
      item: {
        type: "message",
        id: "msg_image",
        role: "assistant",
        status: "completed",
        content: [],
      },
    },
    {
      type: "response.completed" as const,
      response: {
        id: "resp_image",
        object: "response",
        status: "completed",
        model: "gpt-4o-mini",
        output: [],
        usage: { input_tokens: 3n, output_tokens: 1n, total_tokens: 4n },
      },
    },
  ].flatMap((event) => decoder.Feed(event));

  assert.deepEqual(actual, [
    { type: "message_start", id: "resp_image", model: "gpt-4o-mini" },
    {
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: 3n, output_tokens: 1n },
    },
    { type: "message_done" },
  ]);
  assert.deepEqual(decoder.Flush(), []);
  assert.deepEqual(decoder.Losses(), [
    {
      path: "output[0].content[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail:
        'Responses streaming content type "output_image" is not decoded in the Responses stream profile',
    },
  ]);
});

test("rejects an unknown descendant with mismatched skipped part identity", () => {
  const mismatches: readonly Partial<ResponsesStreamEvent>[] = [
    { item_id: "msg_other" },
    { output_index: 1 },
    { content_index: 1 },
  ];

  for (const mismatch of mismatches) {
    const decoder = new ResponsesStreamDecoder();
    decoder.Feed(created("resp_image_mismatch", "gpt-4o-mini"));
    decoder.Feed({
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_image",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    });
    decoder.Feed({
      type: "response.content_part.added",
      item_id: "msg_image",
      output_index: 0,
      content_index: 0,
      part: { type: "output_image" },
    });

    assert.throws(
      () =>
        decoder.Feed({
          type: "response.output_image.delta",
          item_id: "msg_image",
          output_index: 0,
          content_index: 0,
          delta: "opaque-image-fragment",
          ...mismatch,
        }),
      { code: "stream-lifecycle" },
    );
    assert.equal(decoder.Losses().length, 1);
  }
});

test("rejects unknown events with mismatched supported item identity", () => {
  const mismatches: readonly Partial<ResponsesStreamEvent>[] = [
    { item_id: "msg_other" },
    { output_index: 1 },
  ];

  for (const mismatch of mismatches) {
    const decoder = new ResponsesStreamDecoder();
    decoder.Feed(created("resp_item_mismatch", "gpt-4o-mini"));
    decoder.Feed({
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_supported",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    });

    assert.throws(
      () =>
        decoder.Feed({
          type: "response.unknown_item_child",
          item_id: "msg_supported",
          output_index: 0,
          ...mismatch,
        }),
      { code: "stream-lifecycle" },
    );
    assert.deepEqual(decoder.Losses(), []);
  }
});

test("rejects unknown events with mismatched supported part identity", () => {
  const mismatches: readonly Partial<ResponsesStreamEvent>[] = [
    { item_id: "msg_other" },
    { output_index: 1 },
    { content_index: 1 },
  ];

  for (const mismatch of mismatches) {
    const decoder = new ResponsesStreamDecoder();
    decoder.Feed(created("resp_part_mismatch", "gpt-4o-mini"));
    decoder.Feed({
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_supported",
        role: "assistant",
        status: "in_progress",
        content: [],
      },
    });
    decoder.Feed({
      type: "response.content_part.added",
      item_id: "msg_supported",
      output_index: 0,
      content_index: 0,
      part: { type: "output_text", text: "", annotations: [] },
    });

    assert.throws(
      () =>
        decoder.Feed({
          type: "response.unknown_part_child",
          item_id: "msg_supported",
          output_index: 0,
          content_index: 0,
          ...mismatch,
        }),
      { code: "stream-lifecycle" },
    );
    assert.deepEqual(decoder.Losses(), []);
  }
});

test("rejects a late unknown descendant after a skipped part closes", () => {
  const decoder = new ResponsesStreamDecoder();
  const imagePart = { type: "output_image" } as const;
  decoder.Feed(created("resp_late_image", "gpt-4o-mini"));
  decoder.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: {
      type: "message",
      id: "msg_image",
      role: "assistant",
      status: "in_progress",
      content: [],
    },
  });
  decoder.Feed({
    type: "response.content_part.added",
    item_id: "msg_image",
    output_index: 0,
    content_index: 0,
    part: imagePart,
  });
  decoder.Feed({
    type: "response.content_part.done",
    item_id: "msg_image",
    output_index: 0,
    content_index: 0,
    part: imagePart,
  });

  assert.throws(
    () =>
      decoder.Feed({
        type: "response.output_image.delta",
        item_id: "msg_image",
        output_index: 0,
        content_index: 0,
        delta: "late-fragment",
      }),
    { code: "stream-lifecycle" },
  );
  assert.equal(decoder.Losses().length, 1);
});

test("rejects an identity-bearing unknown event after the output item closes", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("resp_late_item", "gpt-4o-mini"));
  decoder.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: {
      type: "message",
      id: "msg_closed",
      role: "assistant",
      status: "in_progress",
      content: [],
    },
  });
  decoder.Feed({
    type: "response.output_item.done",
    output_index: 0,
    item: {
      type: "message",
      id: "msg_closed",
      role: "assistant",
      status: "completed",
      content: [],
    },
  });

  assert.throws(
    () =>
      decoder.Feed({
        type: "response.unknown_item_child",
        item_id: "msg_closed",
        output_index: 0,
      }),
    { code: "stream-lifecycle" },
  );
  assert.deepEqual(decoder.Losses(), []);
});

test("records an identity-less standalone unknown event with an item open", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("resp_standalone", "gpt-4o-mini"));
  decoder.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: {
      type: "message",
      id: "msg_open",
      role: "assistant",
      status: "in_progress",
      content: [],
    },
  });

  assert.deepEqual(decoder.Feed({ type: "response.heartbeat" }), []);
  assert.deepEqual(decoder.Losses(), [
    {
      path: "type",
      field: "type",
      reason: "unsupported-semantic",
      detail:
        'Responses stream event type "response.heartbeat" is not decoded in the Responses stream profile',
    },
  ]);
  assert.deepEqual(
    decoder.Feed({
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_open",
        role: "assistant",
        status: "completed",
        content: [],
      },
    }),
    [],
  );
  assert.deepEqual(
    decoder.Feed({
      type: "response.completed",
      response: {
        id: "resp_standalone",
        object: "response",
        status: "completed",
        model: "gpt-4o-mini",
        output: [],
      },
    }),
    [
      {
        type: "message_delta",
        stop_reason: "end_turn",
        usage: { input_tokens: 0n, output_tokens: 0n },
      },
      { type: "message_done" },
    ],
  );
  assert.deepEqual(decoder.Flush(), []);
});

test("decodes reasoning summary parts into a thinking block with text.done validation", () => {
  const decoder = new ResponsesStreamDecoder();
  const actual = [
    created("resp_think_stream", "o3-mini"),
    {
      type: "response.output_item.added" as const,
      output_index: 0,
      item: { type: "reasoning", id: "rs_1", summary: [] },
    },
    {
      type: "response.reasoning_summary_part.added" as const,
      item_id: "rs_1",
      output_index: 0,
      content_index: 0,
      part: { type: "output_text" as const, text: "" },
    },
    {
      type: "response.reasoning_summary_text.delta" as const,
      item_id: "rs_1",
      output_index: 0,
      content_index: 0,
      delta: "Analyzing...",
    },
    {
      type: "response.reasoning_summary_text.done" as const,
      item_id: "rs_1",
      output_index: 0,
      content_index: 0,
      text: "Analyzing...",
    },
    {
      type: "response.reasoning_summary_part.done" as const,
      item_id: "rs_1",
      output_index: 0,
      content_index: 0,
      part: { type: "output_text" as const, text: "Analyzing..." },
    },
    {
      type: "response.output_item.done" as const,
      output_index: 0,
      item: {
        type: "reasoning",
        id: "rs_1",
        summary: [{ type: "output_text" as const, text: "Analyzing..." }],
      },
    },
    {
      type: "response.completed" as const,
      response: {
        id: "resp_think_stream",
        object: "response",
        status: "completed",
        model: "o3-mini",
        output: [],
        usage: { input_tokens: 10n, output_tokens: 15n, total_tokens: 25n },
      },
    },
  ].flatMap((event) => decoder.Feed(event));

  assert.deepEqual(actual, [
    { type: "message_start", id: "resp_think_stream", model: "o3-mini" },
    {
      type: "content_block_start",
      index: 0,
      block: { type: "thinking", thinking: "" },
    },
    {
      type: "content_block_delta",
      index: 0,
      delta: { type: "thinking_delta", text: "Analyzing..." },
    },
    { type: "content_block_stop", index: 0 },
    {
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: 10n, output_tokens: 15n },
    },
    { type: "message_done" },
  ]);
  assert.deepEqual(decoder.Flush(), []);
  assert.deepEqual(decoder.Losses(), []);
});

test("rejects reasoning summary deltas after text.done", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("resp_late_reasoning_delta", "o3-mini"));
  decoder.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: { type: "reasoning", id: "rs_late", status: "in_progress" },
  });
  decoder.Feed({
    type: "response.reasoning_summary_part.added",
    item_id: "rs_late",
    output_index: 0,
    content_index: 0,
    part: { type: "output_text", text: "" },
  });
  decoder.Feed({
    type: "response.reasoning_summary_text.delta",
    item_id: "rs_late",
    output_index: 0,
    content_index: 0,
    delta: "reasoning",
  });
  decoder.Feed({
    type: "response.reasoning_summary_text.done",
    item_id: "rs_late",
    output_index: 0,
    content_index: 0,
    text: "reasoning",
  });

  assert.throws(
    () =>
      decoder.Feed({
        type: "response.reasoning_summary_text.delta",
        item_id: "rs_late",
        output_index: 0,
        content_index: 0,
        delta: "late",
      }),
    { code: "stream-lifecycle" },
  );
});

test("rejects duplicate reasoning summary text.done", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("resp_duplicate_reasoning_done", "o3-mini"));
  decoder.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: { type: "reasoning", id: "rs_duplicate", status: "in_progress" },
  });
  decoder.Feed({
    type: "response.reasoning_summary_part.added",
    item_id: "rs_duplicate",
    output_index: 0,
    content_index: 0,
    part: { type: "output_text", text: "" },
  });
  decoder.Feed({
    type: "response.reasoning_summary_text.done",
    item_id: "rs_duplicate",
    output_index: 0,
    content_index: 0,
    text: "",
  });

  assert.throws(
    () =>
      decoder.Feed({
        type: "response.reasoning_summary_text.done",
        item_id: "rs_duplicate",
        output_index: 0,
        content_index: 0,
        text: "",
      }),
    { code: "stream-lifecycle" },
  );
});

test("rejects mismatched reasoning text.done and snapshots", () => {
  const summary = new ResponsesStreamDecoder();
  summary.Feed(created("resp_summary_mismatch", "o3-mini"));
  summary.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: { type: "reasoning", id: "rs", summary: [] },
  });
  summary.Feed({
    type: "response.reasoning_summary_part.added",
    item_id: "rs",
    output_index: 0,
    content_index: 0,
    part: { type: "summary_text", text: "" },
  });
  summary.Feed({
    type: "response.reasoning_summary_text.delta",
    item_id: "rs",
    output_index: 0,
    content_index: 0,
    delta: "sum",
  });
  assert.throws(
    () =>
      summary.Feed({
        type: "response.reasoning_summary_text.done",
        item_id: "rs",
        output_index: 0,
        content_index: 0,
        text: "other",
      }),
    { code: "stream-lifecycle" },
  );

  const content = new ResponsesStreamDecoder();
  content.Feed(created("resp_content_mismatch", "o3-mini"));
  content.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: { type: "reasoning", id: "rs", summary: [] },
  });
  content.Feed({
    type: "response.content_part.added",
    item_id: "rs",
    output_index: 0,
    content_index: 0,
    part: { type: "reasoning_text", text: "" },
  });
  content.Feed({
    type: "response.reasoning_text.delta",
    item_id: "rs",
    output_index: 0,
    content_index: 0,
    delta: "step",
  });
  assert.throws(
    () =>
      content.Feed({
        type: "response.reasoning_text.done",
        item_id: "rs",
        output_index: 0,
        content_index: 0,
        text: "other",
      }),
    { code: "stream-lifecycle" },
  );
  content.Feed({
    type: "response.reasoning_text.done",
    item_id: "rs",
    output_index: 0,
    content_index: 0,
    text: "step",
  });
  content.Feed({
    type: "response.content_part.done",
    item_id: "rs",
    output_index: 0,
    content_index: 0,
    part: { type: "reasoning_text", text: "step" },
  });
  assert.throws(
    () =>
      content.Feed({
        type: "response.output_item.done",
        output_index: 0,
        item: {
          type: "reasoning",
          id: "rs",
          status: "completed",
          content: [{ type: "reasoning_text", text: "changed" }],
        },
      }),
    { code: "stream-lifecycle" },
  );

  const terminal = new ResponsesStreamDecoder();
  [
    created("resp_terminal_mismatch", "o3-mini"),
    {
      type: "response.output_item.added" as const,
      output_index: 0,
      item: { type: "reasoning", id: "rs", summary: [] },
    },
    {
      type: "response.content_part.added" as const,
      item_id: "rs",
      output_index: 0,
      content_index: 0,
      part: { type: "reasoning_text" as const, text: "" },
    },
    {
      type: "response.reasoning_text.delta" as const,
      item_id: "rs",
      output_index: 0,
      content_index: 0,
      delta: "step",
    },
    {
      type: "response.reasoning_text.done" as const,
      item_id: "rs",
      output_index: 0,
      content_index: 0,
      text: "step",
    },
    {
      type: "response.content_part.done" as const,
      item_id: "rs",
      output_index: 0,
      content_index: 0,
      part: { type: "reasoning_text" as const, text: "step" },
    },
    {
      type: "response.output_item.done" as const,
      output_index: 0,
      item: {
        type: "reasoning",
        id: "rs",
        status: "completed",
        content: [{ type: "reasoning_text" as const, text: "step" }],
      },
    },
  ].forEach((event) => terminal.Feed(event));
  assert.throws(
    () =>
      terminal.Feed({
        type: "response.completed",
        response: {
          id: "resp_terminal_mismatch",
          object: "response",
          status: "completed",
          model: "o3-mini",
          output: [
            {
              type: "reasoning",
              id: "rs",
              status: "completed",
              content: [{ type: "reasoning_text", text: "changed" }],
            },
          ],
          usage: { input_tokens: 0n, output_tokens: 0n, total_tokens: 0n },
        },
      }),
    { code: "stream-lifecycle" },
  );
});

test("records snapshot-only reasoning parts without duplicating terminal losses", () => {
  const decoder = new ResponsesStreamDecoder();
  [
    created("resp_snapshot_only", "o3-mini"),
    {
      type: "response.output_item.added" as const,
      output_index: 0,
      item: { type: "reasoning", id: "rs", summary: [] },
    },
    {
      type: "response.output_item.done" as const,
      output_index: 0,
      item: {
        type: "reasoning",
        id: "rs",
        status: "completed",
        summary: [{ type: "summary_text" as const, text: "only" }],
      },
    },
    {
      type: "response.completed" as const,
      response: {
        id: "resp_snapshot_only",
        object: "response",
        status: "completed",
        model: "o3-mini",
        output: [
          {
            type: "reasoning",
            id: "rs",
            status: "completed",
            summary: [{ type: "summary_text" as const, text: "only" }],
          },
        ],
        usage: { input_tokens: 0n, output_tokens: 0n, total_tokens: 0n },
      },
    },
  ].forEach((event) => decoder.Feed(event));
  assert.deepEqual(decoder.Losses(), [
    {
      path: "output[0].summary[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail:
        "Responses reasoning summary part appears only in the output item snapshot and is not decoded from the stream",
    },
  ]);
});

test("preserves terminal reasoning and cache usage details", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("resp_usage_details", "o3-mini"));

  assert.deepEqual(
    decoder.Feed({
      type: "response.completed",
      response: {
        id: "resp_usage_details",
        object: "response",
        status: "completed",
        model: "o3-mini",
        output: [],
        usage: {
          input_tokens: 10n,
          output_tokens: 15n,
          total_tokens: 25n,
          input_token_details: { cached_tokens: 4n },
          output_token_details: { reasoning_tokens: 8n },
        },
      },
    }),
    [
      {
        type: "message_delta",
        stop_reason: "end_turn",
        usage: {
          input_tokens: 10n,
          output_tokens: 15n,
          input_tokens_details: { cached_tokens: 4n },
          output_tokens_details: { reasoning_tokens: 8n },
        },
      },
      { type: "message_done" },
    ],
  );
});

test("records one loss for a reasoning item closed without summary parts", () => {
  const decoder = new ResponsesStreamDecoder();
  [
    created("resp_empty_reasoning", "o3-mini"),
    {
      type: "response.output_item.added" as const,
      output_index: 0,
      item: { type: "reasoning", id: "rs_empty", summary: [] },
    },
    {
      type: "response.output_item.done" as const,
      output_index: 0,
      item: { type: "reasoning", id: "rs_empty", summary: [] },
    },
  ].forEach((event) => decoder.Feed(event));

  assert.deepEqual(decoder.Losses(), [
    {
      path: "output[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail:
        "Responses reasoning output item with empty summary carries no convertible content",
    },
  ]);
});

test("rejects thinking deltas after a Responses signature delta", () => {
  const encoder = new ResponsesStreamEncoder();
  encoder.Apply({ type: "message_start", id: "resp_late", model: "o3-mini" });
  encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "thinking", thinking: "" },
  });
  encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "signature_delta", signature: "sig" },
  });

  assert.throws(
    () =>
      encoder.Apply({
        type: "content_block_delta",
        index: 0,
        delta: { type: "thinking_delta", text: "late" },
      }),
    { code: "stream-lifecycle" },
  );
});

test("rejects duplicate Responses signature deltas", () => {
  const encoder = new ResponsesStreamEncoder();
  encoder.Apply({
    type: "message_start",
    id: "resp_duplicate_signature",
    model: "o3-mini",
  });
  encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "thinking", thinking: "" },
  });
  encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "signature_delta", signature: "sig_1" },
  });

  assert.throws(
    () =>
      encoder.Apply({
        type: "content_block_delta",
        index: 0,
        delta: { type: "signature_delta", signature: "sig_2" },
      }),
    { code: "stream-lifecycle" },
  );
});

test("encodes a thinking stream as a reasoning summary item", () => {
  const encoder = new ResponsesStreamEncoder();
  const actual = [
    encoder.Apply({
      type: "message_start",
      id: "resp_think_from",
      model: "o3-mini",
    }),
    encoder.Apply({
      type: "content_block_start",
      index: 0,
      block: { type: "thinking", thinking: "" },
    }),
    encoder.Apply({
      type: "content_block_delta",
      index: 0,
      delta: { type: "thinking_delta", text: "Analyzing..." },
    }),
    encoder.Apply({ type: "content_block_stop", index: 0 }),
    encoder.Apply({
      type: "content_block_start",
      index: 1,
      block: { type: "text", text: "" },
    }),
    encoder.Apply({
      type: "content_block_delta",
      index: 1,
      delta: { type: "text_delta", text: "Done." },
    }),
    encoder.Apply({ type: "content_block_stop", index: 1 }),
    encoder.Apply({
      type: "message_delta",
      stop_reason: "end_turn",
      usage: {
        input_tokens: 10n,
        output_tokens: 15n,
        input_tokens_details: { cached_tokens: 5n },
        output_tokens_details: { reasoning_tokens: 10n },
      },
    }),
    encoder.Apply({ type: "message_done" }),
  ];
  for (const result of actual) assert.deepEqual(result.losses, []);

  const events = actual.flatMap(({ value }) => value);
  assert.deepEqual(events, [
    {
      type: "response.created",
      response: {
        id: "resp_think_from",
        object: "response",
        status: "in_progress",
        model: "o3-mini",
        output: [],
      },
    },
    {
      type: "response.output_item.added",
      output_index: 0,
      item: { type: "reasoning", id: "rs_abc123", status: "in_progress" },
    },
    {
      type: "response.reasoning_summary_part.added",
      item_id: "rs_abc123",
      output_index: 0,
      content_index: 0,
      part: { type: "output_text", text: "", annotations: [] },
    },
    {
      type: "response.reasoning_summary_text.delta",
      item_id: "rs_abc123",
      output_index: 0,
      content_index: 0,
      delta: "Analyzing...",
    },
    {
      type: "response.reasoning_summary_part.done",
      item_id: "rs_abc123",
      output_index: 0,
      content_index: 0,
      part: { type: "output_text", text: "Analyzing...", annotations: [] },
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "reasoning",
        id: "rs_abc123",
        status: "completed",
        summary: [
          { type: "output_text", text: "Analyzing...", annotations: [] },
        ],
      },
    },
    {
      type: "response.output_item.added",
      output_index: 1,
      item: {
        type: "message",
        id: "msg_abc123",
        status: "in_progress",
        role: "assistant",
      },
    },
    {
      type: "response.content_part.added",
      item_id: "msg_abc123",
      output_index: 1,
      content_index: 0,
      part: { type: "output_text", text: "", annotations: [] },
    },
    {
      type: "response.output_text.delta",
      item_id: "msg_abc123",
      output_index: 1,
      content_index: 0,
      delta: "Done.",
    },
    {
      type: "response.output_text.done",
      item_id: "msg_abc123",
      output_index: 1,
      content_index: 0,
      text: "Done.",
    },
    {
      type: "response.content_part.done",
      item_id: "msg_abc123",
      output_index: 1,
      content_index: 0,
      part: { type: "output_text", text: "Done.", annotations: [] },
    },
    {
      type: "response.output_item.done",
      output_index: 1,
      item: {
        type: "message",
        id: "msg_abc123",
        status: "completed",
        role: "assistant",
        content: [{ type: "output_text", text: "Done.", annotations: [] }],
      },
    },
    {
      type: "response.completed",
      response: {
        id: "resp_think_from",
        object: "response",
        status: "completed",
        model: "o3-mini",
        output: [
          {
            type: "reasoning",
            id: "rs_abc123",
            status: "completed",
            summary: [
              { type: "output_text", text: "Analyzing...", annotations: [] },
            ],
          },
          {
            type: "message",
            id: "msg_abc123",
            status: "completed",
            role: "assistant",
            content: [{ type: "output_text", text: "Done.", annotations: [] }],
          },
        ],
        usage: {
          input_tokens: 10n,
          output_tokens: 15n,
          total_tokens: 25n,
          input_tokens_details: { cached_tokens: 5n },
          output_tokens_details: { reasoning_tokens: 10n },
        },
      },
    },
  ]);
});

test("reports each stream signature source exactly once for reasoning blocks", () => {
  const encoder = new ResponsesStreamEncoder();
  encoder.Apply({
    type: "message_start",
    id: "resp_signature",
    model: "o3-mini",
  });
  const started = encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "thinking", thinking: "", signature: "start-sig" },
  });
  assert.deepEqual(
    started.losses.map(({ field, reason }) => ({ field, reason })),
    [{ field: "signature", reason: "unmapped-field" }],
  );
  const signed = encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "signature_delta", signature: "delta-sig" },
  });
  assert.deepEqual(signed.value, []);
  assert.deepEqual(signed.losses, []);
  const stopped = encoder.Apply({ type: "content_block_stop", index: 0 });
  assert.deepEqual(
    stopped.losses.map(({ field, reason }) => ({ field, reason })),
    [],
  );

  const unsigned = new ResponsesStreamEncoder();
  unsigned.Apply({
    type: "message_start",
    id: "resp_signature2",
    model: "o3-mini",
  });
  const cached = unsigned.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "thinking", thinking: "", signature: "cached-sig" },
  });
  assert.deepEqual(
    cached.losses.map(({ field, reason }) => ({ field, reason })),
    [{ field: "signature", reason: "unmapped-field" }],
  );
  const stoppedCached = unsigned.Apply({
    type: "content_block_stop",
    index: 0,
  });
  assert.deepEqual(
    stoppedCached.value.at(-1)?.type,
    "response.reasoning_summary_part.done",
  );
  assert.deepEqual(stoppedCached.losses, []);
  const terminal = unsigned.Apply({
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 1n, output_tokens: 1n },
  });
  assert.deepEqual(terminal.value.at(0)?.type, "response.output_item.done");
});

test("encodes the M7 Responses function call vector with synthesized envelopes", () => {
  const encoder = new ResponsesStreamEncoder();
  const input: Event[] = [
    { type: "message_start", id: "resp_fc2", model: "gpt-4o-mini" },
    {
      type: "content_block_start",
      index: 0,
      block: { type: "text", text: "" },
    },
    {
      type: "content_block_delta",
      index: 0,
      delta: { type: "text_delta", text: "Look" },
    },
    {
      type: "content_block_delta",
      index: 0,
      delta: { type: "text_delta", text: "ing." },
    },
    { type: "content_block_stop", index: 0 },
    {
      type: "content_block_start",
      index: 1,
      block: {
        type: "tool_use",
        id: "call_7",
        name: "clock",
        input: jsonText('{"tz": "Asia\\/Shanghai", "hour": 1e+01}'),
      },
    },
    {
      type: "content_block_delta",
      index: 1,
      delta: { type: "input_json_delta", partial_json: jsonText('{"tz":') },
    },
    {
      type: "content_block_delta",
      index: 1,
      delta: {
        type: "input_json_delta",
        partial_json: jsonText(' "Asia\\/Shanghai",'),
      },
    },
    {
      type: "content_block_delta",
      index: 1,
      delta: {
        type: "input_json_delta",
        partial_json: jsonText(' "hour": 1e+01}'),
      },
    },
    { type: "content_block_stop", index: 1 },
    {
      type: "content_block_start",
      index: 2,
      block: { type: "text", text: "" },
    },
    {
      type: "content_block_delta",
      index: 2,
      delta: { type: "text_delta", text: "Done." },
    },
    { type: "content_block_stop", index: 2 },
    {
      type: "message_delta",
      stop_reason: "tool_use",
      usage: { input_tokens: 6n, output_tokens: 8n },
    },
    { type: "message_done" },
  ];
  const actual = input.flatMap((event) => {
    const result = encoder.Apply(event);
    assert.deepEqual(result.losses, []);
    return result.value;
  });

  assert.deepEqual(actual, [
    created("resp_fc2", "gpt-4o-mini"),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_abc123",
        status: "in_progress",
        role: "assistant",
      },
    },
    {
      type: "response.content_part.added",
      item_id: "msg_abc123",
      output_index: 0,
      content_index: 0,
      part: { type: "output_text", text: "", annotations: [] },
    },
    {
      type: "response.output_text.delta",
      item_id: "msg_abc123",
      output_index: 0,
      content_index: 0,
      delta: "Look",
    },
    {
      type: "response.output_text.delta",
      item_id: "msg_abc123",
      output_index: 0,
      content_index: 0,
      delta: "ing.",
    },
    {
      type: "response.output_text.done",
      item_id: "msg_abc123",
      output_index: 0,
      content_index: 0,
      text: "Looking.",
    },
    {
      type: "response.content_part.done",
      item_id: "msg_abc123",
      output_index: 0,
      content_index: 0,
      part: { type: "output_text", text: "Looking.", annotations: [] },
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "message",
        id: "msg_abc123",
        status: "completed",
        role: "assistant",
        content: [{ type: "output_text", text: "Looking.", annotations: [] }],
      },
    },
    {
      type: "response.output_item.added",
      output_index: 1,
      item: {
        type: "function_call",
        id: "fc_abc123",
        call_id: "call_7",
        name: "clock",
        status: "in_progress",
      },
    },
    {
      type: "response.function_call_arguments.delta",
      item_id: "fc_abc123",
      output_index: 1,
      delta: '{"tz":',
    },
    {
      type: "response.function_call_arguments.delta",
      item_id: "fc_abc123",
      output_index: 1,
      delta: ' "Asia\\/Shanghai",',
    },
    {
      type: "response.function_call_arguments.delta",
      item_id: "fc_abc123",
      output_index: 1,
      delta: ' "hour": 1e+01}',
    },
    {
      type: "response.function_call_arguments.done",
      item_id: "fc_abc123",
      output_index: 1,
      call_id: "call_7",
      name: "clock",
      arguments: '{"tz": "Asia\\/Shanghai", "hour": 1e+01}',
    },
    {
      type: "response.output_item.done",
      output_index: 1,
      item: {
        type: "function_call",
        id: "fc_abc123",
        call_id: "call_7",
        name: "clock",
        status: "completed",
        arguments: '{"tz": "Asia\\/Shanghai", "hour": 1e+01}',
      },
    },
    {
      type: "response.output_item.added",
      output_index: 2,
      item: {
        type: "message",
        id: "msg_abc456",
        status: "in_progress",
        role: "assistant",
      },
    },
    {
      type: "response.content_part.added",
      item_id: "msg_abc456",
      output_index: 2,
      content_index: 0,
      part: { type: "output_text", text: "", annotations: [] },
    },
    {
      type: "response.output_text.delta",
      item_id: "msg_abc456",
      output_index: 2,
      content_index: 0,
      delta: "Done.",
    },
    {
      type: "response.output_text.done",
      item_id: "msg_abc456",
      output_index: 2,
      content_index: 0,
      text: "Done.",
    },
    {
      type: "response.content_part.done",
      item_id: "msg_abc456",
      output_index: 2,
      content_index: 0,
      part: { type: "output_text", text: "Done.", annotations: [] },
    },
    {
      type: "response.output_item.done",
      output_index: 2,
      item: {
        type: "message",
        id: "msg_abc456",
        status: "completed",
        role: "assistant",
        content: [{ type: "output_text", text: "Done.", annotations: [] }],
      },
    },
    {
      type: "response.completed",
      response: {
        id: "resp_fc2",
        object: "response",
        status: "completed",
        model: "gpt-4o-mini",
        output: [
          {
            type: "message",
            id: "msg_abc123",
            status: "completed",
            role: "assistant",
            content: [
              { type: "output_text", text: "Looking.", annotations: [] },
            ],
          },
          {
            type: "function_call",
            id: "fc_abc123",
            call_id: "call_7",
            name: "clock",
            status: "completed",
            arguments: '{"tz": "Asia\\/Shanghai", "hour": 1e+01}',
          },
          {
            type: "message",
            id: "msg_abc456",
            status: "completed",
            role: "assistant",
            content: [{ type: "output_text", text: "Done.", annotations: [] }],
          },
        ],
        usage: { input_tokens: 6n, output_tokens: 8n, total_tokens: 14n },
      },
    },
  ]);
});

test("exports Responses stream converters from the package root", () => {
  assert.equal(typeof responses.ResponsesStreamDecoder, "function");
  assert.equal(typeof responses.ResponsesStreamEncoder, "function");
});

test("accepts a function call whose optional arguments.done event is omitted", () => {
  const decoder = new ResponsesStreamDecoder();
  assert.deepEqual(decoder.Feed(created("resp_optional_done", "gpt-4o-mini")), [
    { type: "message_start", id: "resp_optional_done", model: "gpt-4o-mini" },
  ]);
  assert.deepEqual(
    decoder.Feed({
      type: "response.output_item.added",
      output_index: 0,
      item: {
        type: "function_call",
        id: "fc_optional",
        call_id: "call_optional",
        name: "weather",
        status: "in_progress",
        arguments: '{"city":',
      },
    }),
    [],
  );
  assert.deepEqual(
    decoder.Feed({
      type: "response.function_call_arguments.delta",
      item_id: "fc_optional",
      output_index: 0,
      delta: ' "Paris"}',
    }),
    [],
  );
  assert.deepEqual(
    decoder.Feed({
      type: "response.output_item.done",
      output_index: 0,
      item: {
        type: "function_call",
        id: "fc_optional",
        call_id: "call_optional",
        name: "weather",
        status: "completed",
        arguments: '{"city": "Paris"}',
      },
    }),
    [
      {
        type: "content_block_start",
        index: 0,
        block: {
          type: "tool_use",
          id: "call_optional",
          name: "weather",
          input: jsonText('{"city": "Paris"}'),
        },
      },
      {
        type: "content_block_delta",
        index: 0,
        delta: { type: "input_json_delta", partial_json: jsonText('{"city":') },
      },
      {
        type: "content_block_delta",
        index: 0,
        delta: {
          type: "input_json_delta",
          partial_json: jsonText(' "Paris"}'),
        },
      },
      { type: "content_block_stop", index: 0 },
    ],
  );
  assert.deepEqual(decoder.Losses(), []);
});

test("rejects a supplied arguments.done value that differs from raw fragments", () => {
  const decoder = new ResponsesStreamDecoder();
  decoder.Feed(created("resp_bad_done", "gpt-4o-mini"));
  decoder.Feed({
    type: "response.output_item.added",
    output_index: 0,
    item: {
      type: "function_call",
      id: "fc_bad",
      call_id: "call_bad",
      name: "weather",
      status: "in_progress",
      arguments: '{"city": "Paris"}',
    },
  });

  assert.throws(
    () =>
      decoder.Feed({
        type: "response.function_call_arguments.done",
        item_id: "fc_bad",
        output_index: 0,
        call_id: "call_bad",
        name: "weather",
        arguments: '{"city": "Lyon"}',
      }),
    { code: "stream-lifecycle" },
  );
});

test("Responses stream usage preserves lossless int64 values", () => {
  for (const value of [9_007_199_254_740_993n, 9_223_372_036_854_775_807n]) {
    const decoder = new ResponsesStreamDecoder();
    decoder.Feed(created("resp_usage", "gpt-4o-mini"));
    const events = decoder.Feed({
      type: "response.completed",
      response: {
        id: "resp_usage",
        object: "response",
        status: "completed",
        model: "gpt-4o-mini",
        output: [],
        usage: {
          input_tokens: value,
          output_tokens: 0n,
          total_tokens: value,
        },
      },
    });
    assert.deepEqual(events[0], {
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: value, output_tokens: 0n },
    });
  }

  const encoder = new ResponsesStreamEncoder();
  encoder.Apply({
    type: "message_start",
    id: "resp_usage",
    model: "gpt-4o-mini",
  });
  const encoded = encoder.Apply({
    type: "message_delta",
    stop_reason: "end_turn",
    usage: {
      input_tokens: 9_223_372_036_854_775_807n,
      output_tokens: 0n,
    },
  }).value;
  assert.deepEqual(encoded.at(-1)?.response?.usage, {
    input_tokens: 9_223_372_036_854_775_807n,
    output_tokens: 0n,
    total_tokens: 9_223_372_036_854_775_807n,
  });
});

test("Responses stream usage rejects invalid values", () => {
  const invalid = [
    9_223_372_036_854_775_808n,
    -1n,
    { kind: "number", token: "1.5", isInteger: false },
  ] as const;
  for (const value of invalid) {
    const decoder = new ResponsesStreamDecoder();
    decoder.Feed(created("resp_invalid_usage", "gpt-4o-mini"));
    assert.throws(
      () =>
        decoder.Feed({
          type: "response.completed",
          response: {
            id: "resp_invalid_usage",
            object: "response",
            status: "completed",
            model: "gpt-4o-mini",
            output: [],
            usage: {
              input_tokens: value,
              output_tokens: 0n,
              total_tokens: 0n,
            },
          },
        }),
      { code: "invalid-input" },
    );
  }

  const encoder = new ResponsesStreamEncoder();
  encoder.Apply({
    type: "message_start",
    id: "resp_invalid_usage",
    model: "gpt-4o-mini",
  });
  assert.throws(
    () =>
      encoder.Apply({
        type: "message_delta",
        stop_reason: "end_turn",
        usage: {
          input_tokens: 9_223_372_036_854_775_808n,
          output_tokens: 0n,
        },
      }),
    { code: "invalid-input" },
  );
});

test("a rejected terminal usage event can be retried", () => {
  const completed = (extra: Record<string, unknown>) =>
    JSON.stringify({
      type: "response.completed",
      response: {
        id: "r",
        object: "response",
        status: "completed",
        model: "m",
        output: [],
        usage: {
          input_tokens: 10,
          output_tokens: 2,
          total_tokens: 12,
          ...extra,
        },
      },
    });
  const decoder = new ResponsesStreamDecoder();
  decoder.feedJSON(JSON.stringify(created("r", "m")));
  assert.throws(() =>
    decoder.feedJSON(
      completed({
        input_tokens_details: { cached_tokens: 2 },
        input_token_details: { cached_tokens: 3 },
      }),
    ),
  );
  assert.deepEqual(
    decoder.feedJSON(completed({})).map((event) => event.type),
    ["message_delta", "message_done"],
  );
  assert.deepEqual(decoder.Flush(), []);

  // A null legacy member is absent, not a crash.
  const nullDecoder = new ResponsesStreamDecoder();
  nullDecoder.feedJSON(JSON.stringify(created("r", "m")));
  assert.deepEqual(
    nullDecoder
      .feedJSON(completed({ input_token_details: null }))
      .map((event) => event.type),
    ["message_delta", "message_done"],
  );
});

test("stream usage detail validation precedes the terminal commit", () => {
  const base = {
    id: "r",
    object: "response",
    status: "completed",
    model: "m",
    output: [],
    usage: { input_tokens: 10, output_tokens: 2, total_tokens: 12 },
  };
  const createdEvent = JSON.stringify({
    type: "response.created",
    response: { ...base, status: "in_progress", usage: undefined },
  });
  const completed = (usage: unknown) =>
    JSON.stringify({
      type: "response.completed",
      response: { ...base, usage },
    });

  for (const usage of [
    {
      input_tokens: 10,
      output_tokens: 2,
      total_tokens: 12,
      input_tokens_details: {},
    },
    {
      input_tokens: 10,
      output_tokens: 2,
      total_tokens: 12,
      input_tokens_details: { cached_tokens: -1 },
    },
  ]) {
    const decoder = new ResponsesStreamDecoder();
    decoder.feedJSON(createdEvent);
    assert.throws(() => decoder.feedJSON(completed(usage)));
    assert.deepEqual(
      decoder.feedJSON(completed(base.usage)).map((event) => event.type),
      ["message_delta", "message_done"],
    );
    assert.deepEqual(decoder.Flush(), []);
  }

  // A null usage member is absent.
  const decoder = new ResponsesStreamDecoder();
  decoder.feedJSON(createdEvent);
  const events = decoder.feedJSON(completed(null));
  assert.deepEqual(
    events.map((event) => event.type),
    ["message_delta", "message_done"],
  );
  assert.equal(
    events[0]?.type === "message_delta" && events[0].usage.input_tokens,
    0n,
  );
});

test("encodes encrypted-only reasoning item without empty summary", () => {
  const encoder = new ResponsesStreamEncoder();
  const events: Event[] = [
    { type: "message_start", id: "r", model: "m" },
    {
      type: "content_block_start",
      index: 0,
      block: { type: "encrypted_content", data: "cipher" },
    },
    { type: "content_block_stop", index: 0 },
    {
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: 1n, output_tokens: 1n },
    },
    { type: "message_done" },
  ];
  const emitted = events.flatMap((event) => encoder.Apply(event).value);
  const added = emitted.find(
    (event) => event.type === "response.output_item.added",
  );
  assert.deepEqual(added?.item, {
    type: "reasoning",
    id: "rs_abc123",
    status: "in_progress",
  });
});

test("deduplicates a late done phase and validates terminal agreement", () => {
  const prelude: ResponsesStreamEvent[] = [
    created("r", "m"),
    {
      type: "response.output_item.added" as const,
      output_index: 0,
      item: { type: "message", id: "msg", role: "assistant", content: [] },
    },
    {
      type: "response.content_part.added" as const,
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: { type: "output_text" as const, text: "", annotations: [] },
    },
    {
      type: "response.output_text.done" as const,
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      text: "",
    },
    {
      type: "response.content_part.done" as const,
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: { type: "output_text" as const, text: "", annotations: [] },
    },
    {
      type: "response.output_item.done" as const,
      output_index: 0,
      item: {
        type: "message",
        id: "msg",
        role: "assistant",
        status: "completed",
        phase: "final_answer",
        content: [{ type: "output_text" as const, text: "", annotations: [] }],
      },
    },
  ];
  const terminal = (phase: string): ResponsesStreamEvent => ({
    type: "response.completed",
    response: {
      id: "r",
      object: "response",
      status: "completed",
      model: "m",
      output: [
        {
          type: "message",
          id: "msg",
          role: "assistant",
          status: "completed",
          phase,
          content: [{ type: "output_text", text: "", annotations: [] }],
        },
      ],
      usage: { input_tokens: 0n, output_tokens: 0n, total_tokens: 0n },
    },
  });
  const decode = (events: readonly ResponsesStreamEvent[]) => {
    const decoder = new ResponsesStreamDecoder();
    for (const event of events) decoder.Feed(event);
    return decoder;
  };
  const same = decode([...prelude, terminal("final_answer")]);
  assert.deepEqual(
    same.Losses().map((loss) => [loss.path, loss.field, loss.reason]),
    [["output[0].phase", "phase", "unsupported-semantic"]],
  );
  assert.throws(() => decode([...prelude, terminal("commentary")]), OxaError);
});

test("validates stream phase lifecycle and snapshot variants", () => {
  const messageItem = (
    phase: string | null | undefined,
    inProgress: boolean,
  ): ResponsesOutputItem => ({
    type: "message",
    id: "msg",
    role: "assistant",
    status: inProgress ? "in_progress" : "completed",
    ...(phase === undefined ? {} : { phase }),
    content: inProgress
      ? []
      : [{ type: "output_text", text: "", annotations: [] }],
  });
  const events = (
    addedPhase: string | null | undefined,
    donePhase: string | null | undefined,
    terminalPhase: string | null | undefined,
    terminalHasMessage = true,
  ): ResponsesStreamEvent[] => [
    created("r", "m"),
    {
      type: "response.output_item.added",
      output_index: 0,
      item: messageItem(addedPhase, true),
    },
    {
      type: "response.content_part.added",
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: { type: "output_text", text: "", annotations: [] },
    },
    {
      type: "response.output_text.done",
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      text: "",
    },
    {
      type: "response.content_part.done",
      output_index: 0,
      item_id: "msg",
      content_index: 0,
      part: { type: "output_text", text: "", annotations: [] },
    },
    {
      type: "response.output_item.done",
      output_index: 0,
      item: messageItem(donePhase, false),
    },
    {
      type: "response.completed",
      response: {
        id: "r",
        object: "response",
        status: "completed",
        model: "m",
        output: terminalHasMessage ? [messageItem(terminalPhase, false)] : [],
        usage: { input_tokens: 0n, output_tokens: 0n, total_tokens: 0n },
      },
    },
  ];
  const decode = (stream: readonly ResponsesStreamEvent[]) => {
    const decoder = new ResponsesStreamDecoder();
    for (const event of stream) decoder.Feed(event);
    return decoder;
  };
  const lossTriples = (stream: readonly ResponsesStreamEvent[]) =>
    decode(stream)
      .Losses()
      .map((loss) => [loss.path, loss.field, loss.reason]);

  assert.deepEqual(
    decode(events("commentary", "commentary", "commentary")).Losses(),
    [],
  );
  assert.deepEqual(
    lossTriples(events("draft", "final_answer", undefined, false)),
    [
      ["output[0].phase", "phase", "unmapped-value"],
      ["output[0].phase", "phase", "unsupported-semantic"],
    ],
  );
  assert.deepEqual(lossTriples(events(undefined, "draft", "draft")), [
    ["output[0].phase", "phase", "unmapped-value"],
  ]);
  assert.deepEqual(
    lossTriples(events(undefined, "final_answer", "final_answer")),
    [["output[0].phase", "phase", "unsupported-semantic"]],
  );
  assert.throws(
    () => decode(events(undefined, "final_answer", "commentary")),
    OxaError,
  );
  assert.throws(
    () => decode(events("commentary", undefined, "commentary")),
    OxaError,
  );
  assert.throws(
    () => decode(events("commentary", "commentary", undefined)),
    OxaError,
  );
});
