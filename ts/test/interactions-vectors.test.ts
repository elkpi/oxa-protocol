import assert from "node:assert/strict";
import test from "node:test";
import {
  decodeRequest as decodeIrRequest,
  decodeResponse as decodeIrResponse,
  encodeRequest as encodeIrRequest,
  encodeResponse as encodeIrResponse,
  type Request,
} from "../src/ir/index.js";
import {
  integer,
  isJsonArray,
  isJsonNumber,
  jsonText,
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
  encodeRequestStrictSchema,
  encodeResponse,
} from "../src/google/interactions/convert.js";
import {
  InteractionsStreamDecoder,
  InteractionsStreamEncoder,
} from "../src/google/interactions/stream.js";
import type { Event } from "../src/ir/index.js";

test("preserves raw function arguments in request and response encoding", () => {
  const argumentsText = '{ "city": "P\\u0061ris", "n": 1e+01 }';
  const call = `{"type":"function_call","id":"c1","name":"weather","arguments":${argumentsText}}`;
  const request = object(
    parseJson(
      `{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]},${call},{"type":"function_result","call_id":"c1","result":"ok"}]}`,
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

test("parsed objects without source text report degraded function arguments", () => {
  const request: JsonObject = {
    model: "m",
    input: [
      { type: "user_input", content: [{ type: "text", text: "hi" }] },
      {
        type: "function_call",
        id: "c1",
        name: "f",
        arguments: { a: integer(1n) },
      },
      { type: "function_result", call_id: "c1", result: "ok" },
    ],
  };
  const result = decodeRequest(request);
  const block = result.value.messages[1]!.content[0]!;
  assert.equal(block.type, "tool_use");
  if (block.type === "tool_use") assert.equal(block.input, '{"a":1}');
  assert.equal(
    result.losses.some(
      (loss) =>
        loss.path === "input[1]" &&
        loss.field === "arguments" &&
        loss.reason === "degraded",
    ),
    true,
  );
});

test("function tools require object parameters", () => {
  assert.throws(() =>
    decodeRequest({
      model: "m",
      input: "hi",
      tools: [{ type: "function", name: "f" }],
    }),
  );
});

test("named tool_choice reports a loss and empty thinking is an error", () => {
  const request = decodeIrRequest(
    object(
      parseJson(
        '{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tool_choice":{"mode":"tool","name":"f","tool_type":"function"}}',
      ),
      "request",
    ),
  );
  const encoded = encodeRequest(request);
  assert.equal(encoded.value.generation_config, undefined);
  assert.equal(
    encoded.losses.some(
      (loss) =>
        loss.path === "tool_choice" &&
        loss.field === "tool_choice" &&
        loss.reason === "unmapped-field",
    ),
    true,
  );
  assert.throws(() =>
    encodeRequest(
      decodeIrRequest(
        object(
          parseJson(
            '{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]},{"role":"assistant","content":[{"type":"thinking","thinking":""}]}]}',
          ),
          "request",
        ),
      ),
    ),
  );
});

test("stream encoder rejects out-of-grammar IR", () => {
  const start: Event = { type: "message_start", id: "s", model: "m" };
  const text = (index: number): Event => ({
    type: "content_block_start",
    index,
    block: { type: "text", text: "" },
  });
  const tool = (index: number): Event => ({
    type: "content_block_start",
    index,
    block: { type: "tool_use", id: "c", name: "f", input: jsonText("{}") },
  });
  const textDelta = (index: number): Event => ({
    type: "content_block_delta",
    index,
    delta: { type: "text_delta", text: "a" },
  });
  const inputDelta = (index: number): Event => ({
    type: "content_block_delta",
    index,
    delta: { type: "input_json_delta", partial_json: jsonText("{}") },
  });
  const stop = (index: number): Event => ({
    type: "content_block_stop",
    index,
  });
  const messageDelta: Event = {
    type: "message_delta",
    stop_reason: "end_turn",
    usage: { input_tokens: 0n, output_tokens: 0n },
  };
  const done: Event = { type: "message_done" };
  const cases: readonly (readonly Event[])[] = [
    [textDelta(0), messageDelta, done],
    [text(0), stop(0), messageDelta, done],
    [start, start, messageDelta, done],
    [start, text(1), messageDelta, done],
    [start, textDelta(0), messageDelta, done],
    [start, text(0), inputDelta(0), stop(0), messageDelta, done],
    [start, tool(0), textDelta(0), stop(0), messageDelta, done],
    [
      start,
      {
        type: "content_block_start",
        index: 0,
        block: { type: "image", media_type: "image/png", data: "QQ==" },
      },
      textDelta(0),
      stop(0),
      messageDelta,
      done,
    ],
    [start, text(0), textDelta(1), stop(0), messageDelta, done],
    [start, text(0), stop(1), messageDelta, done],
    [start, text(0), messageDelta],
    [start, done],
    [start, messageDelta, messageDelta, done],
  ];
  for (const events of cases) {
    const encoder = new InteractionsStreamEncoder();
    assert.throws(() => {
      for (const event of events) encoder.Apply(event);
    });
  }
  const encoder = new InteractionsStreamEncoder();
  for (const event of [
    start,
    text(0),
    textDelta(0),
    stop(0),
    tool(1),
    inputDelta(1),
    stop(1),
    {
      type: "message_delta",
      stop_reason: "tool_use",
      usage: { input_tokens: 0n, output_tokens: 0n },
    } as Event,
    done,
  ])
    encoder.Apply(event);
});

test("rejects mismatched native step indexes and tool fragments", () => {
  for (const kind of ["model_output", "google_search_call"]) {
    const decoder = new InteractionsStreamDecoder();
    decoder.Feed({
      event_type: "interaction.created",
      interaction: { id: "r", model: "m" },
    });
    decoder.Feed({
      event_type: "step.start",
      index: integer(0n),
      step: { type: kind },
    });
    assert.throws(() =>
      decoder.Feed({
        event_type: "step.delta",
        index: integer(8n),
        delta: { type: "text", text: "x" },
      }),
    );
    assert.throws(() =>
      decoder.Feed({ event_type: "step.stop", index: integer(8n) }),
    );
  }
  const encoder = new InteractionsStreamEncoder();
  encoder.Apply({ type: "message_start", id: "r", model: "m" });
  encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "tool_use", id: "c", name: "f", input: jsonText('{"n":7}') },
  });
  encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "input_json_delta", partial_json: jsonText("{}") },
  });
  assert.throws(() => encoder.Apply({ type: "content_block_stop", index: 0 }));
});

test("input audio is opt-in and preserves inline data and order", () => {
  const wire = object(
    parseJson(
      '{"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","data":"QUJD","mime_type":"audio/OGG","channels":2,"sample_rate":16000},{"type":"text","text":"after"}]}',
    ),
    "wire",
  );
  const legacy = decodeRequest(wire);
  assert.deepEqual(legacy.value.messages[0]!.content, [
    { type: "text", text: "Listen" },
    { type: "text", text: "after" },
  ]);
  assert.deepEqual(
    legacy.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [{ path: "input[1]", field: "type", reason: "unsupported-semantic" }],
  );

  const enabled = decodeRequest(wire, { inputAudio: true });
  assert.deepEqual(enabled.value.messages[0]!.content, [
    { type: "text", text: "Listen" },
    {
      type: "audio",
      source: { type: "inline", media_type: "audio/OGG", data: "QUJD" },
    },
    { type: "text", text: "after" },
  ]);
  assert.deepEqual(
    enabled.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [
      {
        path: "input[1].channels",
        field: "channels",
        reason: "unmapped-field",
      },
      {
        path: "input[1].sample_rate",
        field: "sample_rate",
        reason: "unmapped-field",
      },
    ],
  );

  const uri = decodeRequest(
    object(
      parseJson(
        '{"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","uri":"https://example.test/a.wav","mime_type":"audio/wav","channels":2}]}',
      ),
      "uri",
    ),
    { inputAudio: true },
  );
  assert.deepEqual(uri.value.messages[0]!.content, [
    { type: "text", text: "Listen" },
  ]);
  assert.equal(uri.losses.length, 1);
  assert.equal(uri.losses[0]!.path, "input[1]");
  assert.equal(
    uri.losses[0]!.detail,
    "audio input has no representation on the target face",
  );

  const step = decodeRequest(
    object(
      parseJson(
        '{"model":"m","input":[{"type":"user_input","content":[{"type":"audio","data":"QUJD","mime_type":"audio/ogg","channels":2,"sample_rate":16000}]}]}',
      ),
      "step",
    ),
    { inputAudio: true },
  );
  assert.deepEqual(step.value.messages[0]!.content, [
    {
      type: "audio",
      source: { type: "inline", media_type: "audio/ogg", data: "QUJD" },
    },
  ]);
  assert.deepEqual(
    step.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [
      {
        path: "input[0].content[0].channels",
        field: "channels",
        reason: "unmapped-field",
      },
      {
        path: "input[0].content[0].sample_rate",
        field: "sample_rate",
        reason: "unmapped-field",
      },
    ],
  );

  for (const item of [
    '{"type":"audio"}',
    '{"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":"https://x"}',
    '{"type":"audio","data":"","mime_type":"audio/wav"}',
    '{"type":"audio","data":5,"mime_type":"audio/wav"}',
    '{"type":"audio","data":"QQ=="}',
    '{"type":"audio","data":"QQ==","mime_type":""}',
    '{"type":"audio","data":"QQ==","mime_type":5}',
    '{"type":"audio","data":"QQ==","mime_type":"audio/"}',
    '{"type":"audio","data":"QQ==","mime_type":"image/png"}',
    '{"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":null}',
    '{"type":"audio","data":null,"mime_type":"audio/wav"}',
    '{"type":"audio","uri":5}',
    '{"type":"audio","uri":""}',
    '{"type":"audio","uri":"https://x","mime_type":"image/png"}',
  ])
    assert.throws(() =>
      decodeRequest(
        object(
          parseJson(
            `{"model":"m","input":[{"type":"text","text":"hi"},${item}]}`,
          ),
          "wire",
        ),
        { inputAudio: true },
      ),
    );
  // Without the option a malformed audio payload is absorbed by the old loss.
  const malformedDefault = decodeRequest(
    object(
      parseJson(
        '{"model":"m","input":[{"type":"text","text":"hi"},{"type":"audio","data":5,"mime_type":"image/png"}]}',
      ),
      "wire",
    ),
  );
  assert.equal(malformedDefault.losses.length, 1);

  const assistantAudio = decodeRequest(
    object(
      parseJson(
        '{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"model_output","content":[{"type":"audio","data":5,"uri":null}]}]}',
      ),
      "wire",
    ),
    { inputAudio: true },
  );
  assert.equal(assistantAudio.value.messages.length, 1);
  assert.equal(assistantAudio.losses[0]!.path, "input[1].content[0]");
});

test("input audio option maps inline AudioBlock and omits unsupported sources", () => {
  const ir = (content: string) =>
    decodeIrRequest(
      object(
        parseJson(
          `{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":${content}}]}`,
        ),
        "ir",
      ),
    );
  const request = ir(
    '[{"type":"text","text":"Listen"},{"type":"audio","source":{"type":"inline","media_type":"audio/ogg","data":"QUJD"}},{"type":"text","text":"after"}]',
  );
  const legacy = encodeRequest(request);
  assert.equal(stringifyJson(legacy.value).includes('"audio"'), false);
  assert.deepEqual(
    legacy.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [
      {
        path: "messages[0].content[1]",
        field: "type",
        reason: "unsupported-semantic",
      },
    ],
  );
  const enabled = encodeRequest(request, { inputAudio: true });
  assert.equal(
    stringifyJson(enabled.value),
    '{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"Listen"},{"type":"audio","mime_type":"audio/ogg","data":"QUJD"},{"type":"text","text":"after"}]}]}',
  );
  assert.equal(enabled.losses.length, 0);

  const unsupportedRequest: Request = {
    model: "m",
    messages: [
      {
        role: "user",
        content: [
          { type: "text", text: "Keep" },
          {
            type: "audio",
            source: {
              type: "reference",
              provider: "google",
              reference_type: "file_uri",
              value: "https://x",
              media_type: "audio/ogg",
            },
          },
          {
            type: "audio",
            source: { type: "inline", media_type: "image/png", data: "QQ==" },
          },
          {
            type: "audio",
            source: { type: "inline", media_type: "audio/wav", data: "" },
          },
        ],
      },
    ],
  };
  const unsupported = encodeRequest(unsupportedRequest, { inputAudio: true });
  assert.equal(JSON.stringify(unsupported.value).includes('"audio"'), false);
  assert.deepEqual(
    unsupported.losses.map(({ path, field, reason }) => ({
      path,
      field,
      reason,
    })),
    [
      {
        path: "messages[0].content[1]",
        field: "type",
        reason: "unsupported-semantic",
      },
      {
        path: "messages[0].content[2]",
        field: "type",
        reason: "unsupported-semantic",
      },
      {
        path: "messages[0].content[3]",
        field: "type",
        reason: "unsupported-semantic",
      },
    ],
  );

  const annotated = encodeRequest(
    ir(
      '[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="},"native":[{"source":"future_provider","kind":"marker","value":"true"}]}]',
    ),
    { inputAudio: true },
  );
  assert.deepEqual(
    annotated.losses.map(({ path, field }) => ({ path, field })),
    [{ path: "messages[0].content[0].native[0]", field: "source" }],
  );

  const inlineAudio = {
    type: "audio" as const,
    source: {
      type: "inline" as const,
      media_type: "audio/wav",
      data: "QQ==",
    },
  };
  const toolTurn: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "go" }] },
      {
        role: "assistant",
        content: [
          { type: "tool_use", id: "c", name: "f", input: jsonText("{}") },
          inlineAudio,
        ],
      },
      {
        role: "user",
        content: [
          {
            type: "tool_result",
            tool_use_id: "c",
            content: [
              { type: "text", text: "a" },
              inlineAudio,
              { type: "text", text: "b" },
            ],
          },
        ],
      },
    ],
  };
  const toolEncoded = encodeRequest(toolTurn, { inputAudio: true });
  assert.equal(
    stringifyJson(toolEncoded.value).includes('"result":"ab"'),
    true,
  );
  assert.deepEqual(
    toolEncoded.losses.map(({ path, field }) => ({ path, field })),
    [
      { path: "messages[1].content[1]", field: "type" },
      { path: "messages[2].content[0].content[1]", field: "type" },
    ],
  );
  assert.throws(() => encodeRequest(toolTurn));

  // The default assistant-audio loss anchors at the block path like the other
  // faces, and strict schema composes with the audio option.
  const assistantOnly: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "go" }] },
      {
        role: "assistant",
        content: [{ type: "text", text: "hi" }, inlineAudio],
      },
    ],
  };
  const legacyAssistant = encodeRequest(assistantOnly);
  assert.deepEqual(
    legacyAssistant.losses.map(({ path, field, detail }) => ({
      path,
      field,
      detail,
    })),
    [
      {
        path: "messages[1].content[1]",
        field: "type",
        detail: "Interactions has no representation for this block",
      },
    ],
  );
  const strictAudio = encodeRequestStrictSchema(request, { inputAudio: true });
  assert.deepEqual(strictAudio.losses, []);
  assert.equal(stringifyJson(strictAudio.value!).includes('"audio"'), true);
  const audioOnlyResult: Request = {
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "go" }] },
      {
        role: "user",
        content: [
          { type: "tool_result", tool_use_id: "c", content: [inlineAudio] },
        ],
      },
    ],
  };
  assert.throws(() => encodeRequest(audioOnlyResult, { inputAudio: true }));
});

test("runs all nonstream Interactions vectors", () => {
  const root = findRepoRoot(process.cwd());
  assert.ok(root);
  const vectors = loadVectors(root).filter((vector) =>
    vector.name.startsWith("interactions.nonstream."),
  );
  assert.equal(vectors.length, 63);
  for (const vector of vectors) {
    const input = object(vector.document.input, vector.name);
    const tags = strings(vector.document.tags, vector.name);
    const isResponse = tags.includes("response");
    const options = tags.includes("input-audio")
      ? { inputAudio: true }
      : undefined;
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
          : decodeRequest(input, options)
        : undefined;
    const result =
      vector.document.conversion === "to-ir"
        ? {
            value: isResponse
              ? encodeIrResponse(decodeResponse(input).value)
              : encodeIrRequest(decodeRequest(input, options).value),
            losses: decoded!.losses,
          }
        : isResponse
          ? encodeResponse(decodeIrResponse(input))
          : encodeRequest(decodeIrRequest(input), options);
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

test("rejects malformed field types on every Interactions input", () => {
  const requestCases = [
    `{"model":"m","input":"hi","system_instruction":null}`,
    `{"model":"m","input":"hi","tools":null}`,
    `{"model":"m","input":"hi","tools":{}}`,
    `{"model":"m","input":"hi","tools":[5]}`,
    `{"model":"m","input":"hi","generation_config":null}`,
    `{"model":"m","input":"hi","generation_config":{"temperature":"0.5"}}`,
    `{"model":"m","input":"hi","generation_config":{"temperature":null}}`,
    `{"model":"m","input":"hi","generation_config":{"top_p":true}}`,
    `{"model":"m","input":"hi","generation_config":{"max_output_tokens":1.7}}`,
    `{"model":"m","input":"hi","generation_config":{"max_output_tokens":"64"}}`,
    `{"model":"m","input":"hi","generation_config":{"stop_sequences":"END"}}`,
    `{"model":"m","input":"hi","generation_config":{"stop_sequences":[5]}}`,
    `{"model":"m","input":"hi","generation_config":{"stop_sequences":[null]}}`,
    `{"model":"m","input":[{"type":"text","text":null}]}`,
    `{"model":"m","input":"hi","generation_config":{"tool_choice":null}}`,
    `{"model":"m","input":"hi","generation_config":{"tool_choice":5}}`,
    `{"model":"m","input":"hi","response_format":null}`,
    `{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":null}}`,
    `{"model":"m","input":[{"type":"text"}]}`,
    `{"model":"m","input":[5]}`,
    `{"model":"m","input":[{"type":"thought","summary":[5]}]}`,
    `{"model":"m","input":[{"type":"thought","summary":[{"type":"text","text":"t"}],"signature":5}]}`,
    `{"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_result","call_id":"c","result":"ok","is_error":"false"}]}`,
    `{"model":"m","input":[{"type":"image","mime_type":"image/png"}]}`,
    `{"model":"m","input":[{"type":"image","mime_type":"image/png","data":""}]}`,
    `{"model":"m","input":[{"type":"image","mime_type":"","data":"QQ=="}]}`,
  ];
  for (const wire of requestCases)
    assert.throws(() => decodeRequest(object(parseJson(wire), wire)), wire);
  const responseCases = [
    `{"id":"r","model":"m","status":"completed","usage":[1,2]}`,
    `{"id":"r","model":"m","status":"completed","usage":{"total_input_tokens":"3"}}`,
    `{"id":"r","model":"m","status":"completed","usage":null}`,
    `{"id":"r","model":"m","status":"completed","steps":[5]}`,
  ];
  for (const wire of responseCases)
    assert.throws(() => decodeResponse(object(parseJson(wire), wire)), wire);
});

test("stream decoder requires delta fields and a consistent status", () => {
  const created = `{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`;
  const completed = `{"event_type":"interaction.completed","interaction":{"status":"completed"}}`;
  const start = (kind: string, extra = "") =>
    `{"event_type":"step.start","index":0,"step":{"type":"${kind}"${extra}}}`;
  const stop = `{"event_type":"step.stop","index":0}`;
  const run = (events: readonly string[]) => {
    const decoder = new InteractionsStreamDecoder();
    for (const event of events) decoder.Feed(object(parseJson(event), "event"));
    decoder.Flush();
  };
  const rejected = [
    [
      created,
      start("model_output"),
      `{"event_type":"step.delta","index":0,"delta":{"type":"text"}}`,
      stop,
      completed,
    ],
    [
      created,
      start("model_output"),
      `{"event_type":"step.delta","index":0,"delta":{"type":"text","text":null}}`,
      stop,
      completed,
    ],
    [
      created,
      start("thought"),
      `{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary"}}`,
      stop,
      completed,
    ],
    [
      created,
      start("function_call", `,"id":"c","name":"f"`),
      `{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":null}}`,
      stop,
      `{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`,
    ],
    [
      created,
      start("model_output"),
      `{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature"}}`,
      stop,
      completed,
    ],
    [
      created,
      `{"event_type":"interaction.completed","interaction":{"status":"completed","usage":null}}`,
    ],
    [
      created,
      start("model_output"),
      `{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"a"}}`,
      stop,
      `{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`,
    ],
  ];
  for (const events of rejected)
    assert.throws(() => run(events), JSON.stringify(events));
  run([
    created,
    start("model_output"),
    `{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"a"}}`,
    stop,
    completed,
  ]);
  run([
    created,
    start("function_call", `,"id":"c","name":"f"`),
    stop,
    `{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`,
  ]);
});

test("stream encoder validates identity and tool blocks", () => {
  const start = { type: "message_start", id: "i", model: "m" } as const;
  const toolStart = (id: string, name: string, input: string) =>
    ({
      type: "content_block_start",
      index: 0,
      block: { type: "tool_use", id, name, input: jsonText(input) },
    }) as const;
  const cases = [
    [{ type: "message_start", id: "", model: "m" }],
    [{ type: "message_start", id: "i", model: "" }],
    [start, toolStart("", "f", "{}")],
    [start, toolStart("c", "", "{}")],
    [start, toolStart("c", "f", "null")],
    [start, toolStart("c", "f", "[]")],
    [start, toolStart("c", "f", "{a:}")],
  ] as const;
  for (const events of cases) {
    const encoder = new InteractionsStreamEncoder();
    assert.throws(() => {
      for (const event of events) encoder.Apply(event as never);
    });
  }
});

test("validates encoded tools, tool_use, and unmapped params", () => {
  const user = [
    { role: "user", content: [{ type: "text", text: "hi" }] },
  ] as const;
  const invalid = [
    { model: "m", messages: user, tools: [{ type: "function", name: "f" }] },
    {
      model: "m",
      messages: user,
      tools: [{ type: "function", name: "f", input_schema: [] }],
    },
    {
      model: "m",
      messages: user,
      tools: [{ type: "function", name: "", input_schema: {} }],
    },
    {
      model: "m",
      messages: [
        {
          role: "assistant",
          content: [
            { type: "tool_use", id: "", name: "", input: jsonText("{}") },
          ],
        },
      ],
    },
  ];
  for (const request of invalid)
    assert.throws(() => encodeRequest(request as never));
  const request = decodeIrRequest(
    parseJson(
      `{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"params":{"verbosity":"low","logprobs":true,"top_logprobs":3}}`,
    ),
  );
  const encoded = encodeRequest(request);
  assert.deepEqual(encoded.losses.map((loss) => loss.path).sort(), [
    "params.logprobs",
    "params.top_logprobs",
    "params.verbosity",
  ]);
});

test("encoder reports media and signature losses", () => {
  const urlImage = encodeRequest(
    decodeIrRequest(
      parseJson(
        '{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image","url":"https://example.invalid/p.png"}]}]}',
      ),
    ),
  );
  assert.deepEqual(
    urlImage.losses.map((l) => [l.path, l.field, l.reason]),
    [["messages[0].content[1]", "type", "unsupported-semantic"]],
  );
  assert.deepEqual(urlImage.value.input, [
    { type: "user_input", content: [{ type: "text", text: "hi" }] },
  ]);

  const signed = encodeResponse(
    decodeIrResponse(
      parseJson(
        '{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"text","text":"hi","signature":"SIG"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}',
      ),
    ),
  );
  assert.deepEqual(
    signed.losses.map((l) => [l.path, l.field, l.reason]),
    [["content[0]", "signature", "unmapped-field"]],
  );
  assert.equal(stringifyJson(signed.value).includes("SIG"), false);
});

test("encoder rejects a status that disagrees with the calls", () => {
  assert.throws(() =>
    encodeResponse(
      decodeIrResponse(
        parseJson(
          '{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"custom_tool_use","id":"c","name":"f","input":"x"}],"stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}}',
        ),
      ),
    ),
  );
  assert.throws(() =>
    encodeResponse(
      decodeIrResponse(
        parseJson(
          '{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"tool_use","id":"c","name":"f","input":"{}"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}',
        ),
      ),
    ),
  );
  encodeResponse(
    decodeIrResponse(
      parseJson(
        '{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"tool_use","id":"c","name":"f","input":"{}"}],"stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}}',
      ),
    ),
  );
  const encoder = new InteractionsStreamEncoder();
  for (const event of [
    { type: "message_start", id: "r", model: "m" },
    {
      type: "content_block_start",
      index: 0,
      block: { type: "tool_use", id: "c", name: "f", input: jsonText("{}") },
    },
    { type: "content_block_stop", index: 0 },
  ] as Event[])
    encoder.Apply(event);
  assert.throws(() =>
    encoder.Apply({
      type: "message_delta",
      stop_reason: "end_turn",
      usage: { input_tokens: 0n, output_tokens: 0n },
    }),
  );
});

test("stream decoder rejects deltas after or a second signature", () => {
  const created =
    '{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}';
  const cases: readonly (readonly string[])[] = [
    [
      created,
      '{"event_type":"step.start","index":0,"step":{"type":"model_output"}}',
      '{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}',
      '{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"late"}}',
    ],
    [
      created,
      '{"event_type":"step.start","index":0,"step":{"type":"model_output"}}',
      '{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S1"}}',
      '{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S2"}}',
    ],
    [
      created,
      '{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}}',
      '{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}',
      '{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":"{}"}}',
    ],
  ];
  for (const events of cases) {
    const decoder = new InteractionsStreamDecoder();
    assert.throws(() => {
      for (const event of events)
        decoder.Feed(object(parseJson(event), "event"));
    });
  }
});

test("function results match exact call IDs even when IDs contain commas", () => {
  const first = {
    model: "m",
    input: [
      { type: "user_input", content: [{ type: "text", text: "hi" }] },
      { type: "function_call", id: "a,b", name: "f", arguments: {} },
      { type: "function_call", id: "c", name: "f", arguments: {} },
      { type: "function_result", call_id: "a", result: "1" },
      { type: "function_result", call_id: "b,c", result: "2" },
    ],
  };
  assert.throws(
    () => decodeRequest(object(parseJson(JSON.stringify(first)), "request")),
    /do not match/,
  );
  first.input[3]!.call_id = "a,b";
  first.input[4]!.call_id = "c";
  decodeRequest(object(parseJson(JSON.stringify(first)), "request"));
});

test("request losses follow raw member order across nested objects", () => {
  const raw =
    '{"z":1,"model":"m","input":[{"type":"text","text":"hi","future":null}],"a":3}';
  const result = decodeRequest(object(parseJson(raw), "request"));
  assert.deepEqual(
    result.losses.map((loss) => loss.path),
    ["z", "input[0].future", "a"],
  );
});

test("stream event_type null does not fall back to type", () => {
  const decoder = new InteractionsStreamDecoder();
  assert.throws(() =>
    decoder.Feed(
      object(
        parseJson(
          '{"event_type":null,"type":"interaction.created","interaction":{"id":"r","model":"m"}}',
        ),
        "event",
      ),
    ),
  );
});

test("empty signature does not poison the block", () => {
  const decoder = new InteractionsStreamDecoder();
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}',
      ),
      "event",
    ),
  );
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"step.start","index":0,"step":{"type":"model_output"}}',
      ),
      "event",
    ),
  );
  assert.throws(() =>
    decoder.Feed(
      object(
        parseJson(
          '{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":""}}',
        ),
        "event",
      ),
    ),
  );
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}',
      ),
      "event",
    ),
  );
});

test("completion identity mismatch is rejected", () => {
  const decoder = new InteractionsStreamDecoder();
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}',
      ),
      "event",
    ),
  );
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"step.start","index":0,"step":{"type":"model_output"}}',
      ),
      "event",
    ),
  );
  assert.throws(() =>
    decoder.Feed(
      object(
        parseJson(
          '{"event_type":"interaction.completed","interaction":{"id":"other","status":"completed"}}',
        ),
        "event",
      ),
    ),
  );
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"interaction.completed","interaction":{"id":"r","status":"completed"}}',
      ),
      "event",
    ),
  );
});

test("tool_choice object requires allowed_tools", () => {
  assert.throws(() =>
    decodeRequest(
      object(
        parseJson(
          '{"model":"m","input":"hi","generation_config":{"tool_choice":{"disable":true}}}',
        ),
        "request",
      ),
    ),
  );
  const result = decodeRequest(
    object(
      parseJson(
        '{"model":"m","input":"hi","generation_config":{"tool_choice":{"allowed_tools":[{"name":"f"}]}}}',
      ),
      "request",
    ),
  );
  assert.deepEqual(
    result.losses.map((loss) => [loss.path, loss.reason]),
    [["generation_config.tool_choice", "degraded"]],
  );
});

test("empty signature delta is rejected by the encoder", () => {
  const encoder = new InteractionsStreamEncoder();
  encoder.Apply({ type: "message_start", id: "s", model: "m" } as never);
  encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "text", text: "" },
  } as never);
  assert.throws(() =>
    encoder.Apply({
      type: "content_block_delta",
      index: 0,
      delta: { type: "signature_delta", signature: "" },
    } as never),
  );
});

test("tool call with a text run and thought round-trips", () => {
  const initial = { role: "user", content: [{ type: "text", text: "hi" }] };
  const answer = {
    role: "user",
    content: [
      {
        type: "tool_result",
        tool_use_id: "c",
        content: [{ type: "text", text: "ok" }],
      },
    ],
  };
  const request = {
    model: "m",
    messages: [
      initial,
      {
        role: "assistant",
        content: [
          { type: "tool_use", id: "c", name: "f", input: jsonText("{}") },
          { type: "text", text: "one" },
          { type: "text", text: "two" },
          { type: "thinking", thinking: "Hmm" },
        ],
      },
      answer,
    ],
  };
  const encoded = encodeRequest(request as never);
  const decoded = decodeRequest(
    object(parseJson(stringifyJson(encoded.value)), "wire"),
  );
  assert.deepEqual(
    decoded.value.messages.map((message) => [
      message.role,
      message.content.length,
    ]),
    [
      ["user", 1],
      ["assistant", 4],
      ["user", 1],
    ],
  );
});

test("response media is dropped with one loss each", () => {
  const raw =
    '{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"chart"},{"type":"image","mime_type":"image/png","data":"AA=="},{"type":"document","mime_type":"application/pdf","data":"AA=="}]}]}';
  const result = decodeResponse(object(parseJson(raw), "response"));
  assert.deepEqual(
    result.value.content.map((block) => block.type),
    ["text"],
  );
  assert.deepEqual(
    result.losses.map((loss) => [loss.path, loss.reason]),
    [
      ["steps[0].content[1]", "unsupported-semantic"],
      ["steps[0].content[2]", "unsupported-semantic"],
    ],
  );
});

test("completion empty id is rejected while null passes", () => {
  const decoder = new InteractionsStreamDecoder();
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}',
      ),
      "event",
    ),
  );
  assert.throws(() =>
    decoder.Feed(
      object(
        parseJson(
          '{"event_type":"interaction.completed","interaction":{"id":"","status":"completed"}}',
        ),
        "event",
      ),
    ),
  );
  decoder.Feed(
    object(
      parseJson(
        '{"event_type":"interaction.completed","interaction":{"id":null,"status":"completed"}}',
      ),
      "event",
    ),
  );
});

test("dropped step is transparent to same-side joining", () => {
  const raw =
    '{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"future_step"},{"type":"model_output","content":[{"type":"text","text":"check"}]},{"type":"function_result","call_id":"c","result":"ok"}]}';
  const result = decodeRequest(object(parseJson(raw), "request"));
  assert.equal(result.value.messages.length, 3);
  assert.equal(result.value.messages[1]!.content.length, 2);
  assert.ok(
    result.losses.some((loss) => loss.reason === "unsupported-semantic"),
  );
});

test("assistant-first and dropped-only inputs are structural errors", () => {
  for (const raw of [
    '{"model":"m","input":[{"type":"model_output","content":[{"type":"text","text":"hi"}]}]}',
    '{"model":"m","input":{"type":"future_step"}}',
  ])
    assert.throws(() => decodeRequest(object(parseJson(raw), "request")));
});

test("encoder rejects an assistant-first request", () => {
  assert.throws(() =>
    encodeRequest({
      model: "m",
      messages: [{ role: "assistant", content: [{ type: "text", text: "x" }] }],
    } as never),
  );
});

test("a huge merged content run decodes without a call-stack error", () => {
  const item = { type: "text", text: "x" };
  const steps = [
    { type: "user_input", content: [item] },
    { type: "model_output", content: [item] },
    { type: "model_output", content: Array(130000).fill(item) },
  ];
  const result = decodeRequest(
    object(parseJson(JSON.stringify({ model: "m", input: steps })), "request"),
  );
  // The second model_output merges into the first assistant message.
  assert.equal(result.value.messages[1]!.content.length, 130001);
});

test("a huge response content run decodes without a call-stack error", () => {
  const item = { type: "text", text: "x" };
  const response = {
    id: "r",
    model: "m",
    status: "completed",
    steps: [{ type: "model_output", content: Array(130000).fill(item) }],
  };
  const result = decodeResponse(
    object(parseJson(JSON.stringify(response)), "response"),
  );
  assert.equal(result.value.content.length, 130000);
});

test("rejects a dropped custom tool fragment mismatch and maps models", () => {
  const encoder = new InteractionsStreamEncoder();
  encoder.Apply({ type: "message_start", id: "r", model: "m" } as Event);
  encoder.Apply({
    type: "content_block_start",
    index: 0,
    block: { type: "custom_tool_use", id: "c", name: "f", input: "abc" },
  } as Event);
  encoder.Apply({
    type: "content_block_delta",
    index: 0,
    delta: { type: "custom_tool_input_delta", text: "xyz" },
  } as Event);
  assert.throws(() =>
    encoder.Apply({ type: "content_block_stop", index: 0 } as Event),
  );

  const decoder = new InteractionsStreamDecoder({
    modelMapper: (model) => (model === "in" ? "ir" : undefined),
  });
  const started = decoder.Feed({
    event_type: "interaction.created",
    interaction: { id: "r", model: "in" },
  });
  assert.equal((started[0] as { model: string }).model, "ir");

  const mapped = new InteractionsStreamEncoder({
    modelMapper: (model) => (model === "ir" ? "out" : undefined),
  });
  const created = mapped.Apply({
    type: "message_start",
    id: "r",
    model: "ir",
  } as Event);
  assert.match(JSON.stringify(created.value), /"out"/);
});

test("response text logprobs report a loss", () => {
  const response = {
    id: "r",
    model: "m",
    content: [
      { type: "text", text: "x", logprobs: '[{"token":"x","logprob":-1}]' },
    ],
    stop_reason: "end_turn",
    usage: { input_tokens: 0n, output_tokens: 0n },
  } as never;
  const encoded = (
    encodeResponse as unknown as (r: never) => {
      value: JsonObject;
      losses: readonly Loss[];
    }
  )(response);
  assert.deepEqual(encoded.value.steps, [
    { type: "model_output", content: [{ type: "text", text: "x" }] },
  ]);
  assert.deepEqual(
    compareLosses(
      [{ path: "content[0]", field: "logprobs", reason: "unmapped-field" }],
      encoded.losses,
    ),
    undefined,
  );
});
