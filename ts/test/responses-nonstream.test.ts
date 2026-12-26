import assert from "node:assert/strict";
import test from "node:test";
import { MIMEType } from "node:util";

import { chatcompletions, ir } from "../src/index.js";

import {
  decodeRequest,
  decodeRequestJSON,
  decodeResponse,
  decodeResponseJSON,
  ResponsesStreamDecoder,
  encodeRequest,
  encodeResponse,
} from "../src/openai/responses/index.js";

test("literal root keys do not steal a dropped unit's position", () => {
  const chat = chatcompletions.decodeRequestJSON(
    JSON.stringify({
      "messages[0].content[1]": false,
      model: "m",
      messages: [
        {
          role: "user",
          content: [
            { type: "text", text: "go", earlier: true },
            {
              type: "input_audio",
              input_audio: { format: "ogg", data: "QQ==" },
            },
          ],
        },
      ],
    }),
  );
  assert.deepEqual(
    chat.losses.map((loss) => [loss.path, loss.field]),
    [
      ["messages[0].content[1]", "messages[0].content[1]"],
      ["messages[0].content[0].earlier", "earlier"],
      ["messages[0].content[1]", "type"],
    ],
  );
  const responses = decodeRequestJSON(
    JSON.stringify({
      "input[0].content[1]": false,
      model: "m",
      input: [
        {
          role: "user",
          content: [
            { type: "input_text", text: "go", earlier: true },
            { type: "input_audio", audio_url: "https://example.test/clip" },
          ],
        },
      ],
    }),
  );
  assert.deepEqual(
    responses.losses.map((loss) => [loss.path, loss.field]),
    [
      ["input[0].content[1]", "input[0].content[1]"],
      ["input[0].content[0].earlier", "earlier"],
      ["input[0].content[1]", "type"],
    ],
  );
  const lateChat = chatcompletions.decodeRequestJSON(
    JSON.stringify({
      model: "m",
      messages: [
        {
          role: "user",
          content: [
            { type: "text", text: "go", earlier: true },
            {
              type: "input_audio",
              input_audio: { format: "ogg", data: "QQ==" },
            },
          ],
        },
      ],
      after: true,
      "messages[0].content[1]": false,
    }),
  );
  assert.deepEqual(
    lateChat.losses.map((loss) => [loss.path, loss.field]),
    [
      ["messages[0].content[0].earlier", "earlier"],
      ["messages[0].content[1]", "type"],
      ["after", "after"],
      ["messages[0].content[1]", "messages[0].content[1]"],
    ],
  );
});

test("reasoning ciphertext type rules", () => {
  const resp = (cipher: unknown) =>
    JSON.stringify({
      id: "r",
      object: "response",
      status: "completed",
      model: "m",
      output: [
        { type: "reasoning", id: "rs", summary: [], encrypted_content: cipher },
        {
          type: "message",
          role: "assistant",
          content: [{ type: "output_text", text: "Answer." }],
        },
      ],
    });
  const nulled = decodeResponseJSON(resp(null));
  assert.deepEqual(
    (nulled.losses ?? []).map((loss) => [loss.path, loss.reason]),
    [["output[0]", "unsupported-semantic"]],
  );
  assert.throws(() => decodeResponseJSON(resp(5)));
  const message = decodeResponseJSON(
    JSON.stringify({
      id: "r",
      object: "response",
      status: "completed",
      model: "m",
      output: [
        {
          type: "message",
          role: "assistant",
          content: [{ type: "output_text", text: "a" }],
          encrypted_content: 5,
        },
      ],
    }),
  );
  assert.deepEqual(
    (message.losses ?? []).map((loss) => [loss.path, loss.reason]),
    [["output[0].encrypted_content", "unmapped-field"]],
  );
  // The request entrypoint rejects a non-string reasoning ciphertext too.
  assert.throws(() =>
    decodeRequestJSON(
      JSON.stringify({
        model: "m",
        input: [
          { type: "message", role: "user", content: "go" },
          {
            type: "reasoning",
            id: "rs",
            summary: [{ type: "summary_text", text: "t" }],
            encrypted_content: 5,
          },
        ],
      }),
    ),
  );
  // The stream snapshot entrypoint rejects it as well.
  const decoder = new ResponsesStreamDecoder();
  decoder.feedJSON(
    JSON.stringify({
      type: "response.created",
      response: {
        id: "r",
        object: "response",
        status: "in_progress",
        model: "m",
        output: [],
      },
    }),
  );
  decoder.feedJSON(
    JSON.stringify({
      type: "response.output_item.added",
      output_index: 0,
      item: { type: "reasoning", id: "rs", summary: [] },
    }),
  );
  assert.throws(() =>
    decoder.feedJSON(
      JSON.stringify({
        type: "response.output_item.done",
        output_index: 0,
        item: {
          type: "reasoning",
          id: "rs",
          summary: [],
          encrypted_content: 5,
        },
      }),
    ),
  );
});

test("dropped audio keeps its source position ahead of later fields", () => {
  const chat = chatcompletions.decodeRequestJSON(
    JSON.stringify({
      model: "m",
      messages: [
        {
          role: "user",
          content: [
            {
              type: "input_audio",
              input_audio: { format: "ogg", data: "QQ==" },
            },
            { type: "text", text: "go", later: true },
          ],
        },
      ],
      after: true,
    }),
  );
  assert.deepEqual(
    chat.losses.map((loss) => loss.path),
    ["messages[0].content[0]", "messages[0].content[1].later", "after"],
  );
  const responses = decodeRequestJSON(
    JSON.stringify({
      model: "m",
      input: [
        {
          role: "user",
          content: [
            { type: "input_audio", audio_url: "https://example.test/clip" },
            { type: "input_text", text: "go", later: true },
          ],
        },
      ],
      after: true,
    }),
  );
  assert.deepEqual(
    responses.losses.map((loss) => loss.path),
    ["input[0].content[0]", "input[0].content[1].later", "after"],
  );
});
import {
  integer,
  jsonText,
  parseJson,
  stringifyJson,
  type JsonObject,
  type JsonValue,
} from "../src/json/index.js";
import { runNonstreamVectors } from "./nonstream-vector-runner.js";
import {
  encodeRequest as encodeIRRequest,
  decodeRequest as decodeIRRequest,
} from "../src/ir/index.js";

test("runs every Responses non-stream vector", () => {
  assert.ok(
    runNonstreamVectors("responses", {
      decodeRequest,
      decodeResponse,
      encodeRequest,
      encodeResponse,
    }) > 0,
  );
});

test("additional_tools remain at their conversation position", () => {
  const decoded = decodeRequest({
    model: "m",
    input: [
      { role: "user", content: "hello" },
      {
        type: "additional_tools",
        role: "developer",
        tools: [
          { type: "function", name: "later", parameters: { type: "object" } },
        ],
      },
    ],
  } as JsonObject);
  assert.equal(decoded.value.tools?.length ?? 0, 0);
  assert.deepEqual(
    (decoded.value as unknown as { tool_change_groups: unknown[] })
      .tool_change_groups,
    [
      {
        message_index: 1,
        content_index: -1,
        parts: [
          {
            type: "tool_change",
            change: {
              op: "add",
              tool: { name: "later", input_schema: { type: "object" } },
            },
          },
        ],
      },
    ],
  );
  assert.deepEqual(decoded.losses, []);
  assert.deepEqual(
    decodeIRRequest(encodeIRRequest(decoded.value)),
    decoded.value,
  );
});

test("additional_tools between tool results round-trips in order", () => {
  const input = {
    model: "m",
    input: [
      { role: "user", content: "go" },
      { type: "function_call", name: "a", call_id: "a", arguments: "{}" },
      { type: "function_call", name: "b", call_id: "b", arguments: "{}" },
      { type: "function_call_output", call_id: "a", output: "a" },
      {
        type: "additional_tools",
        role: "developer",
        id: "extra",
        tools: [
          { type: "function", name: "c", parameters: { type: "object" } },
        ],
      },
      { type: "function_call_output", call_id: "b", output: "b" },
    ],
  } as JsonObject;
  const decoded = decodeRequest(input);
  assert.deepEqual(
    decoded.value.tool_change_groups?.map((g) => [
      g.message_index,
      g.content_index,
    ]),
    [[2, 1]],
  );
  const encoded = encodeRequest(decoded.value);
  const items = encoded.value.input as readonly JsonObject[];
  assert.equal(items[3]?.type, "function_call_output");
  assert.equal(items[4]?.type, "additional_tools");
  assert.equal(items[5]?.type, "function_call_output");
  assert.deepEqual(encoded.losses, []);
});

test("preserves an empty additional_tools inventory at its position", () => {
  const existingTool = {
    type: "function",
    name: "existing",
    parameters: { type: "object" },
  };
  const withEmpty = {
    model: "m",
    input: [
      { type: "additional_tools", role: "developer", tools: [] },
      { type: "message", role: "user", content: "hello" },
    ],
    tools: [existingTool],
  };
  const withoutEmpty = {
    model: "m",
    input: [{ type: "message", role: "user", content: "hello" }],
    tools: [existingTool],
  };

  const decoded = decodeRequest(withEmpty as JsonObject);
  const expected = decodeRequest(withoutEmpty as JsonObject);
  assert.deepEqual(decoded.value.tool_change_groups, [
    { message_index: 0, content_index: -1, parts: [] },
  ]);
  assert.deepEqual(
    { ...decoded.value, tool_change_groups: undefined },
    { ...expected.value, tool_change_groups: undefined },
  );
  assert.deepEqual(decoded.losses, []);
});

test("requires an explicit additional_tools array", () => {
  for (const tools of [undefined, null, "not-array"]) {
    assert.throws(() =>
      decodeRequest({
        model: "m",
        input: [
          { type: "additional_tools", tools },
          { type: "message", role: "user", content: "hi" },
        ],
      } as JsonObject),
    );
  }
});

test("does not let an empty inventory split tool runs", () => {
  const empty = { type: "additional_tools", role: "developer", tools: [] };
  const callA = {
    type: "function_call",
    call_id: "a",
    name: "a",
    arguments: "{}",
  };
  const callB = {
    type: "function_call",
    call_id: "b",
    name: "b",
    arguments: "{}",
  };
  const resultA = { type: "function_call_output", call_id: "a", output: "a" };
  const resultB = { type: "function_call_output", call_id: "b", output: "b" };
  const user = { type: "message", role: "user", content: "hi" };

  const callsWith = decodeRequest({
    model: "m",
    input: [user, callA, empty, callB, resultA, resultB],
  } as JsonObject);
  const callsWithout = decodeRequest({
    model: "m",
    input: [user, callA, callB, resultA, resultB],
  } as JsonObject);
  assert.deepEqual(callsWith.value.tool_change_groups, [
    { message_index: 1, content_index: 1, parts: [] },
  ]);
  assert.deepEqual(
    { ...callsWith.value, tool_change_groups: undefined },
    { ...callsWithout.value, tool_change_groups: undefined },
  );
  assert.equal(callsWith.losses.length, 0);

  const resultsWith = decodeRequest({
    model: "m",
    input: [user, callA, callB, resultA, empty, resultB],
  } as JsonObject);
  const resultsWithout = decodeRequest({
    model: "m",
    input: [user, callA, callB, resultA, resultB],
  } as JsonObject);
  assert.deepEqual(resultsWith.value.tool_change_groups, [
    { message_index: 2, content_index: 1, parts: [] },
  ]);
  assert.deepEqual(
    { ...resultsWith.value, tool_change_groups: undefined },
    { ...resultsWithout.value, tool_change_groups: undefined },
  );
  assert.equal(resultsWith.losses.length, 0);
});

test("reports a present-false unknown request field once", () => {
  const raw = '{"model":"m","input":"hi","store":false}';
  const decoded = decodeRequest(parseJson(raw) as JsonObject);
  assert.deepEqual(
    decoded.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [{ path: "store", field: "store", reason: "unmapped-field" }],
  );
});

test("decodes a reasoning output item and preserves encrypted content", () => {
  const decoded = decodeResponse({
    id: "resp_reasoning1",
    object: "response",
    model: "o3-mini",
    status: "completed",
    output: [
      {
        type: "reasoning",
        id: "rs_01",
        summary: [
          { type: "output_text", text: "Step 1: analyze.", annotations: [] },
          { type: "output_text", text: "Step 2: conclude.", annotations: [] },
        ],
        encrypted_content: "gAAAAABnz...",
      },
      {
        type: "message",
        id: "msg_01",
        role: "assistant",
        status: "completed",
        content: [
          { type: "output_text", text: "Final answer is 42.", annotations: [] },
        ],
      },
    ],
    usage: {
      input_tokens: integer(12n),
      output_tokens: integer(18n),
      total_tokens: integer(30n),
    },
  });
  assert.deepEqual(decoded.value.content, [
    { type: "thinking", thinking: "Step 1: analyze." },
    { type: "thinking", thinking: "Step 2: conclude." },
    { type: "encrypted_content", data: "gAAAAABnz..." },
    { type: "text", text: "Final answer is 42." },
  ]);
  assert.deepEqual(
    decoded.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [],
  );
});

test("decodes reasoning request effort and drops the summary preference", () => {
  const decoded = decodeRequest({
    model: "o3-mini",
    input: "Solve this riddle.",
    reasoning: { effort: "high", summary: "auto" },
  });
  assert.equal(decoded.value.params?.reasoning_effort, "high");
  assert.deepEqual(
    decoded.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [{ path: "reasoning.summary", field: "summary", reason: "unmapped-field" }],
  );
});

test("drops an invalid reasoning effort with one unmapped-value loss", () => {
  const decoded = decodeRequest({
    model: "o3-mini",
    input: "Solve this riddle.",
    reasoning: { effort: "ultra" },
  });
  assert.equal(decoded.value.params?.reasoning_effort, undefined);
  assert.deepEqual(
    decoded.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [{ path: "reasoning.effort", field: "effort", reason: "unmapped-value" }],
  );
});

test("decodes reasoning input items into assistant thinking blocks", () => {
  const decoded = decodeRequest({
    model: "o3-mini",
    input: [
      { type: "message", role: "user", content: "question" },
      {
        type: "reasoning",
        id: "rs_9",
        summary: [{ type: "summary_text", text: "recap" }],
      },
      { type: "message", role: "assistant", content: "answer" },
    ],
  });
  assert.deepEqual(decoded.value.messages[1]?.content, [
    { type: "thinking", thinking: "recap" },
    { type: "text", text: "answer" },
  ]);
  assert.deepEqual(decoded.losses, []);
});

test("accepts reasoning request items with absent or empty summaries", () => {
  const summaries = [undefined, []] as const;
  for (const summary of summaries) {
    const decoded = decodeRequest({
      model: "o3-mini",
      input: [
        { type: "message", role: "user", content: "question" },
        {
          type: "reasoning",
          id: "rs_empty",
          ...(summary === undefined ? {} : { summary }),
        },
        { type: "message", role: "assistant", content: "answer" },
      ],
    });

    assert.deepEqual(decoded.value.messages[1]?.content, [
      { type: "text", text: "answer" },
    ]);
    assert.deepEqual(decoded.losses, []);
  }
});

test("encodes thinking blocks as reasoning items and reports signature loss", () => {
  const encoded = encodeResponse({
    id: "resp_reasoning1",
    model: "o3-mini",
    content: [
      { type: "thinking", thinking: "Step 1.", signature: "sig" },
      { type: "text", text: "Final answer is 42." },
    ],
    stop_reason: "end_turn",
    usage: { input_tokens: 12n, output_tokens: 18n },
  });
  assert.deepEqual(encoded.value.output, [
    {
      type: "reasoning",
      id: "rs_abc123",
      summary: [{ type: "output_text", text: "Step 1.", annotations: [] }],
    },
    {
      type: "message",
      id: "msg_abc123",
      status: "completed",
      role: "assistant",
      content: [
        { type: "output_text", text: "Final answer is 42.", annotations: [] },
      ],
    },
  ]);
  assert.deepEqual(
    encoded.losses.map(({ field, reason }) => ({ field, reason })),
    [{ field: "signature", reason: "unmapped-field" }],
  );
});

test("encodes request reasoning effort and thinking input items", () => {
  const encoded = encodeRequest({
    model: "o3-mini",
    messages: [
      { role: "user", content: [{ type: "text", text: "Solve this riddle." }] },
      {
        role: "assistant",
        content: [{ type: "thinking", thinking: "recap" }],
      },
    ],
    params: { reasoning_effort: "high" },
  });
  assert.equal(
    (encoded.value.reasoning as { effort?: string } | undefined)?.effort,
    "high",
  );
  const items = encoded.value.input as readonly Record<string, unknown>[];
  assert.deepEqual(items, [
    { role: "user", content: "Solve this riddle." },
    {
      type: "reasoning",
      id: "rs_abc123",
      summary: [{ type: "output_text", text: "recap", annotations: [] }],
    },
  ]);
  assert.deepEqual(encoded.losses, []);
});

test("rejects negative and out-of-range Responses usage details", () => {
  const invalidValues = [integer(-1n), integer(9_223_372_036_854_775_808n)];
  for (const value of invalidValues) {
    for (const usageDetail of [
      { input_token_details: { cached_tokens: value } },
      { output_token_details: { reasoning_tokens: value } },
    ]) {
      assert.throws(() =>
        decodeResponse({
          id: "resp_invalid_usage_details",
          object: "response",
          model: "o3-mini",
          status: "completed",
          output: [],
          usage: {
            input_tokens: integer(1n),
            output_tokens: integer(2n),
            total_tokens: integer(3n),
            ...usageDetail,
          },
        }),
      );
    }
  }
});

test("decodes responses usage token details", () => {
  const decoded = decodeResponse({
    id: "resp_details",
    object: "response",
    model: "o3-mini",
    status: "completed",
    output: [
      {
        type: "message",
        id: "msg_d1",
        role: "assistant",
        status: "completed",
        content: [
          { type: "output_text", text: "Detailed response.", annotations: [] },
        ],
      },
    ],
    usage: {
      input_tokens: integer(60n),
      output_tokens: integer(30n),
      total_tokens: integer(90n),
      input_token_details: { cached_tokens: integer(50n) },
      output_token_details: { reasoning_tokens: integer(20n) },
    },
  });
  assert.deepEqual(decoded.value.usage, {
    input_tokens: 60n,
    output_tokens: 30n,
    input_tokens_details: { cached_tokens: 50n },
    output_tokens_details: { reasoning_tokens: 20n },
  });
  assert.deepEqual(decoded.losses, []);
});

test("decodes empty assistant content as one empty text block", () => {
  const decoded = decodeRequest({
    model: "gpt-5",
    input: [
      { type: "message", role: "user", content: "hello" },
      { type: "message", role: "assistant", content: [] },
    ],
  });

  assert.deepEqual(decoded.value.messages, [
    { role: "user", content: [{ type: "text", text: "hello" }] },
    { role: "assistant", content: [{ type: "text", text: "" }] },
  ]);
  assert.deepEqual(decoded.losses, []);
});

test("decodes empty user content as one empty text block", () => {
  const decoded = decodeRequest({
    model: "gpt-5",
    input: [{ type: "message", role: "user", content: [] }],
  });

  assert.deepEqual(decoded.value.messages, [
    { role: "user", content: [{ type: "text", text: "" }] },
  ]);
  assert.deepEqual(decoded.losses, []);
});

test("decodes and encodes annotations preserving numeric tokens and multiple text blocks", () => {
  const raw = {
    id: "resp_ann_test",
    object: "response",
    model: "gpt-4o",
    status: "completed",
    output: [
      {
        type: "message",
        id: "msg_1",
        role: "assistant",
        status: "completed",
        content: [
          { type: "output_text", text: "AAAA", annotations: [] },
          {
            type: "output_text",
            text: "Docs",
            annotations: [
              {
                type: "url_citation",
                url: "https://example.test",
                title: "Docs",
                start_index: integer(0n),
                end_index: integer(4n),
              },
            ],
          },
        ],
      },
    ],
    usage: {
      input_tokens: integer(10n),
      output_tokens: integer(10n),
      total_tokens: integer(20n),
    },
  };

  const decoded = decodeResponse(raw);
  assert.equal(decoded.value.content.length, 2);
  const tb1 = decoded.value.content[0] as {
    type: "text";
    text: string;
    citations?: any[];
  };
  const tb2 = decoded.value.content[1] as {
    type: "text";
    text: string;
    citations?: any[];
  };
  assert.equal(tb1.text, "AAAA");
  assert.equal(tb1.citations, undefined);
  assert.equal(tb2.text, "Docs");
  assert.equal(tb2.citations?.length, 1);
  assert.equal(tb2.citations![0].source, "openai");
  assert.equal(
    tb2.citations![0].value,
    '{"end_index":4,"start_index":0,"title":"Docs","type":"url_citation","url":"https://example.test"}',
  );

  const encoded = encodeResponse(decoded.value);
  assert.equal(encoded.losses.length, 0);
  const msg = (encoded.value.output as any[])[0];
  assert.equal(msg.content.length, 2);
  assert.equal(msg.content[0].text, "AAAA");
  assert.deepEqual(msg.content[0].annotations, []);
  assert.equal(msg.content[1].text, "Docs");
  assert.equal(msg.content[1].annotations.length, 1);
  assert.equal(
    stringifyJson(msg.content[1].annotations[0]),
    '{"end_index":4,"start_index":0,"title":"Docs","type":"url_citation","url":"https://example.test"}',
  );
});

test("rejects non-array annotations and invalid typed citations", () => {
  assert.throws(
    () =>
      decodeResponse({
        id: "resp_bad_ann",
        object: "response",
        model: "m",
        status: "completed",
        output: [
          {
            type: "message",
            content: [
              { type: "output_text", text: "t", annotations: "not-an-array" },
            ],
          },
        ],
        usage: { input_tokens: integer(0n), output_tokens: integer(0n) },
      }),
    /annotations/,
  );

  for (const badVal of ["not-json", "[]", '{"type":4}']) {
    assert.throws(
      () =>
        encodeResponse({
          id: "r",
          model: "m",
          stop_reason: "end_turn",
          content: [
            {
              type: "text",
              text: "Docs",
              citations: [{ source: "openai", value: badVal }],
            },
          ],
          usage: { input_tokens: 0n, output_tokens: 0n },
        }),
      /citation/,
    );
  }
});

test("additional_tools are emitted at boundaries between assistant text blocks", () => {
  const result = encodeRequest({
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "go" }] },
      {
        role: "assistant",
        content: [
          { type: "text", text: "before" },
          { type: "text", text: "after" },
        ],
      },
    ],
    tool_change_groups: [{ message_index: 1, content_index: 1, parts: [] }],
  });
  assert.deepEqual(result.losses, []);
  assert.deepEqual(result.value.input, [
    { role: "user", content: "go" },
    { role: "assistant", content: "before" },
    { type: "additional_tools", role: "developer", tools: [] },
    { role: "assistant", content: "after" },
  ]);
});

test("audits unknown fields inside additional_tools declarations", () => {
  const { losses } = decodeRequestJSON(
    JSON.stringify({
      model: "m",
      input: [
        {
          type: "additional_tools",
          role: "developer",
          status: "queued",
          future_execution: true,
          tools: [
            {
              type: "function",
              name: "read",
              parameters: { type: "object" },
              future_execution: true,
            },
            { type: "custom", name: "run", future_execution: true },
            {
              type: "toolbox",
              name: "repo",
              future_execution: true,
              tools: [
                {
                  type: "function",
                  name: "read",
                  parameters: { type: "object" },
                },
              ],
            },
          ],
        },
        { role: "user", content: "go" },
      ],
    }),
  );
  const audited = losses.filter(
    (l) => l.field === "future_execution" && l.reason === "unmapped-field",
  );
  assert.equal(audited.length, 3);
  assert.deepEqual(
    audited.map((l) => l.path),
    [
      "input[0].tools[0].future_execution",
      "input[0].tools[1].future_execution",
      "input[0].tools[2].future_execution",
    ],
  );
});

test("rejects explicit null audio sources", () => {
  for (const source of ['"audio_url":null', '"file_id":null']) {
    assert.throws(
      () =>
        decodeRequestJSON(
          `{"model":"m","input":[{"role":"user","content":[{"type":"input_audio",${source}}]}]}`,
        ),
      /input_audio|must be a string|must be a non-empty string/,
    );
  }
});

test("nested input_audio plus an extension source is a structural error", () => {
  for (const extra of [
    '"audio_url":"data:audio/wav;base64,QQ=="',
    '"file_id":"f"',
  ]) {
    assert.throws(
      () =>
        decodeRequestJSON(
          `{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"},${extra}}]}]}`,
        ),
      /exactly one source/,
    );
  }
});

// Responses encoding is unchanged by default: inline audio stays a data URL
// (spec/19 N-AUD-2).
test("audio encodes as a data URL by default and nested with officialAudioOutput", () => {
  const decoded = chatcompletions.decodeRequestJSON(
    JSON.stringify({
      model: "m",
      messages: [
        {
          role: "user",
          content: [
            { type: "text", text: "Listen" },
            {
              type: "input_audio",
              input_audio: { data: "QUJD", format: "mp3" },
            },
          ],
        },
      ],
    }),
  );
  const audioOf = (options?: { officialAudioOutput: boolean }) => {
    const message = (
      encodeRequest(decoded.value, options).value.input as readonly JsonObject[]
    )[0];
    return (message?.content as readonly JsonObject[] | undefined)?.[1];
  };
  assert.deepEqual(audioOf(), {
    type: "input_audio",
    audio_url: "data:audio/mpeg;base64,QUJD",
  });
  assert.deepEqual(audioOf({ officialAudioOutput: true }), {
    type: "input_audio",
    input_audio: { data: "QUJD", format: "mp3" },
  });
  // Other inline MIME and file references keep their existing shapes.
  const mixed = encodeRequest(
    {
      model: "m",
      messages: [
        {
          role: "user",
          content: [
            {
              type: "audio",
              source: {
                type: "inline",
                media_type: "audio/ogg",
                data: "QQ==",
              },
            },
          ],
        },
      ],
    },
    { officialAudioOutput: true },
  ).value;
  assert.deepEqual(
    (
      (mixed.input as readonly JsonObject[])[0]?.content as
        | readonly JsonObject[]
        | undefined
    )?.[0],
    {
      type: "input_audio",
      audio_url: "data:audio/ogg;base64,QQ==",
    },
  );
});

// Audio at a position that is not a request audio input is dropped with its
// loss; its payload is not validated (spec/19 N-AUD-2).
test("audio in assistant history is dropped without validating its payload", () => {
  for (const source of [
    42,
    null,
    ["QQ==", "wav"],
    { data: "QQ==", format: "wav" },
  ]) {
    const { value, losses } = decodeRequest({
      model: "m",
      input: [
        { role: "user", content: "go" },
        {
          role: "assistant",
          content: [
            { type: "output_text", text: "keep" },
            { type: "input_audio", input_audio: source },
          ] as JsonValue,
        },
      ],
    });
    assert.deepEqual(value.messages[1]?.content, [
      { type: "text", text: "keep" },
    ]);
    assert.deepEqual(losses, [
      {
        path: "input[1].content[1]",
        field: "type",
        reason: "unsupported-semantic",
        detail: "audio input has no representation on the target face",
      },
    ]);
  }
});

test("response custom output rejects request-only audio", () => {
  const decoded = decodeResponse({
    id: "resp_audio",
    object: "response",
    model: "m",
    status: "completed",
    output: [
      {
        type: "custom_tool_call_output",
        call_id: "call_1",
        output: [{ type: "input_audio", file_id: "file_1" }],
      },
    ],
  });
  assert.equal(decoded.value.content[0]?.type, "custom_tool_result");
  assert.deepEqual(decoded.value.content[0]?.output, []);
  const audioLosses = decoded.losses.filter(
    (item) => item.field === "type" && item.reason === "unsupported-semantic",
  );
  assert.deepEqual(audioLosses, [
    {
      path: "output[0].output[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "audio input has no representation on the target face",
    },
  ]);
});

test("invalid Responses audio MIME escapes report the audio loss detail", () => {
  const decoded = decodeRequest({
    model: "m",
    input: [
      {
        role: "user",
        content: [
          {
            type: "input_audio",
            audio_url: "data:audio/wav;name=%GG;base64,QQ==",
          },
          { type: "input_text", text: "go" },
        ],
      },
    ],
  } as JsonObject);
  assert.deepEqual(decoded.value.messages[0]?.content, [
    { type: "text", text: "go" },
  ]);
  assert.deepEqual(decoded.losses, [
    {
      path: "input[0].content[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "audio input has no representation on the target face",
    },
  ]);
});

test("Responses audio MIME escaping keeps parameter separators intact", () => {
  const encoded = encodeRequest({
    model: "m",
    messages: [
      {
        role: "user",
        content: [
          {
            type: "audio",
            source: {
              type: "inline",
              media_type: 'audio/wav; name="café;50%+"; rate=2',
              data: "QQ%2B==",
            },
          },
        ],
      },
    ],
  });
  assert.deepEqual(encoded.losses, []);
  assert.deepEqual(encoded.value.input, [
    {
      role: "user",
      content: [
        {
          type: "input_audio",
          audio_url:
            "data:audio/wav;name=%22caf%C3%A9%3B50%25%2B%22;rate=2;base64,QQ%2B==",
        },
      ],
    },
  ]);
  const audioURL = (
    (encoded.value.input as readonly JsonObject[])[0]!
      .content as readonly JsonObject[]
  )[0]!.audio_url as string;
  const mime = new MIMEType(audioURL.slice(5, audioURL.indexOf(";base64,")));
  assert.equal(mime.params.get("name"), "%22caf%C3%A9%3B50%25%2B%22");
  assert.equal(mime.params.get("rate"), "2");
  assert.equal(mime.params.get("%20name"), null);
});

test("Chat audio with an unsupported format reports the audio loss detail", () => {
  const decoded = chatcompletions.decodeRequestJSON(
    JSON.stringify({
      model: "m",
      messages: [
        {
          role: "user",
          content: [
            {
              type: "input_audio",
              input_audio: { format: "ogg", data: "QQ==" },
            },
            { type: "text", text: "go" },
          ],
        },
      ],
    }),
  );
  assert.deepEqual(decoded.value.messages[0]?.content, [
    { type: "text", text: "go" },
  ]);
  assert.deepEqual(decoded.losses, [
    {
      path: "messages[0].content[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "audio input has no representation on the target face",
    },
  ]);
});

test("Chat tool result audio reports the audio loss detail", () => {
  const audio = {
    type: "audio" as const,
    source: { type: "inline" as const, media_type: "audio/wav", data: "QQ==" },
  };
  const ordinary = chatcompletions.encodeRequest({
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "go" }] },
      {
        role: "assistant",
        content: [
          { type: "tool_use", id: "call_1", name: "f", input: jsonText("{}") },
        ],
      },
      {
        role: "user",
        content: [
          { type: "tool_result", tool_use_id: "call_1", content: [audio] },
        ],
      },
    ],
  });
  assert.deepEqual(ordinary.losses, [
    {
      path: "messages[2].content[0].content[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "audio input has no representation on the target face",
    },
  ]);
  const custom = chatcompletions.encodeRequest({
    model: "m",
    messages: [
      { role: "user", content: [{ type: "text", text: "go" }] },
      {
        role: "assistant",
        content: [
          {
            type: "custom_tool_use",
            id: "call_2",
            name: "f",
            input: jsonText("{}"),
          },
        ],
      },
      {
        role: "user",
        content: [
          {
            type: "custom_tool_result",
            tool_use_id: "call_2",
            output: [audio],
          },
        ],
      },
    ],
  });
  assert.deepEqual(custom.losses, [
    {
      path: "messages[2].content[0].output[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "audio input has no representation on the target face",
    },
  ]);
});

test("Chat user audio that cannot be encoded reports the audio loss detail", () => {
  const encoded = chatcompletions.encodeRequest({
    model: "m",
    messages: [
      {
        role: "user",
        content: [
          {
            type: "audio",
            source: {
              type: "reference",
              provider: "openai",
              reference_type: "file_id",
              value: "file_1",
            },
          },
          { type: "text", text: "go" },
        ],
      },
    ],
  });
  assert.deepEqual(encoded.losses, [
    {
      path: "messages[0].content[0]",
      field: "type",
      reason: "unsupported-semantic",
      detail: "audio input has no representation on the target face",
    },
  ]);
});

test("IR request validation rejects invalid audio sources", () => {
  const audioRequest = (source: unknown) =>
    ({
      model: "m",
      messages: [{ role: "user", content: [{ type: "audio", source }] }],
    }) as never;
  const inline = {
    type: "inline",
    media_type: "audio/wav",
    data: "QQ==",
  };
  assert.throws(
    () => ir.encodeRequest(audioRequest({ ...inline, value: "file_1" })),
    /invalid audio source fields/,
  );
  assert.throws(
    () => ir.encodeRequest(audioRequest({ ...inline, data: "" })),
    /invalid inline audio source/,
  );
  assert.throws(
    () => encodeRequest(audioRequest({ ...inline, data: "" })),
    /invalid inline audio source/,
  );
  const nested = {
    model: "m",
    messages: [
      {
        role: "user",
        content: [{ type: "text", text: "go" }],
      },
      {
        role: "assistant",
        content: [
          {
            type: "tool_use",
            id: "call_1",
            name: "f",
            input: jsonText("{}"),
          },
        ],
      },
      {
        role: "user",
        content: [
          {
            type: "tool_result",
            tool_use_id: "call_1",
            content: [{ type: "audio", source: { ...inline, data: "" } }],
          },
        ],
      },
    ],
  };
  assert.throws(
    () => encodeRequest(nested as never),
    /invalid inline audio source/,
  );
});

test("audio native annotations follow target support", () => {
  const annotation = [{ source: "future", kind: "marker", value: "true" }];
  const inline = {
    type: "inline",
    media_type: "audio/wav",
    data: "QQ==",
  };
  const google = {
    type: "reference",
    provider: "google",
    reference_type: "file_uri",
    value: "fixture",
    media_type: "audio/wav",
  };
  const request = (source: unknown) =>
    ({
      model: "m",
      messages: [
        {
          role: "user",
          content: [
            { type: "audio", source, native: annotation },
            { type: "text", text: "ok" },
          ],
        },
      ],
    }) as never;
  const nativeLosses = (result: {
    readonly losses: readonly { readonly path: string }[];
  }) => result.losses.filter((loss) => loss.path.endsWith(".native[0]"));
  assert.equal(nativeLosses(encodeRequest(request(inline))).length, 1);
  assert.equal(
    nativeLosses(encodeRequest(request({ ...inline, media_type: "audio/ogg" })))
      .length,
    1,
  );
  assert.equal(nativeLosses(encodeRequest(request(google))).length, 0);
  assert.equal(
    nativeLosses(chatcompletions.encodeRequest(request(inline))).length,
    1,
  );
  assert.equal(
    nativeLosses(
      chatcompletions.encodeRequest(
        request({ ...inline, media_type: "audio/ogg" }),
      ),
    ).length,
    0,
  );
});

test("usage detail legacy spelling follows the protocol spelling's rules", () => {
  const base = {
    id: "r",
    object: "response",
    status: "completed",
    model: "m",
    output: [
      {
        type: "message",
        role: "assistant",
        content: [{ type: "output_text", text: "OK" }],
      },
    ],
    usage: {
      input_tokens: integer(1n),
      output_tokens: integer(1n),
      total_tokens: integer(2n),
    },
  };
  const body = (extra: Record<string, unknown>) =>
    ({
      ...base,
      usage: { ...base.usage, ...extra },
    }) as unknown as JsonObject;
  assert.throws(() => decodeResponse(body({ input_token_details: "bad" })));
  assert.equal(
    decodeResponse(body({ input_token_details: null })).value.usage
      .input_tokens_details,
    undefined,
  );
  assert.throws(() =>
    decodeResponse(
      body({
        input_tokens_details: { cached_tokens: 1 },
        input_token_details: { cached_tokens: 2 },
      }),
    ),
  );
});

test("a present usage detail requires its count", () => {
  const base = {
    id: "r",
    object: "response",
    status: "completed",
    model: "m",
    output: [],
    usage: {
      input_tokens: integer(1n),
      output_tokens: integer(1n),
      total_tokens: integer(2n),
    },
  };
  for (const name of ["input_tokens_details", "input_token_details"]) {
    assert.throws(() =>
      decodeResponse({
        ...base,
        usage: { ...base.usage, [name]: {} },
      } as unknown as JsonObject),
    );
    for (const bad of [-1n, 9_223_372_036_854_775_808n])
      assert.throws(() =>
        decodeResponse({
          ...base,
          usage: { ...base.usage, [name]: { cached_tokens: bad } },
        } as unknown as JsonObject),
      );
  }
});

type ContainerPathEntry = {
  readonly type: string;
  readonly name: string;
  readonly description?: string;
};

function containerTool(
  path: readonly ContainerPathEntry[],
  leaf: string,
  description?: string,
): ir.Tool {
  return {
    type: "function",
    name: [...path.map((entry) => entry.name), leaf].join("."),
    ...(description === undefined ? {} : { description }),
    input_schema: { type: "object" },
    native: [
      {
        source: "openai",
        kind: "container",
        value: JSON.stringify({ path }),
      },
    ],
  };
}

function requestWithTools(tools: readonly ir.Tool[]): ir.Request {
  return {
    model: "m",
    messages: [{ role: "user", content: [{ type: "text", text: "go" }] }],
    tools,
  };
}

test("encodes nested containers with at most one path parse per tool", () => {
  const path: ContainerPathEntry[] = Array.from({ length: 8 }, (_, index) => ({
    type: index % 2 === 0 ? "namespace" : "toolbox",
    name: `group_${index}`,
  }));
  const tools = Array.from({ length: 64 }, (_, index) =>
    containerTool(path, `tool_${index}`),
  );
  const originalParse = JSON.parse;
  let pathParses = 0;
  JSON.parse = ((
    text: string,
    reviver?: (this: unknown, key: string, value: unknown) => unknown,
  ) => {
    if (
      typeof text === "string" &&
      text.startsWith('{"path":') &&
      new Error().stack?.includes("parseContainerPath") === true
    ) {
      pathParses += 1;
    }
    return originalParse(text, reviver as never);
  }) as typeof JSON.parse;
  let result: ReturnType<typeof encodeRequest>;
  try {
    result = encodeRequest(requestWithTools(tools));
  } finally {
    JSON.parse = originalParse;
  }
  assert.deepEqual(result.losses, []);
  let node = (result.value.tools as JsonObject[])[0]!;
  for (let level = 0; level < path.length; level += 1) {
    const entry = path[level]!;
    assert.equal(node.type, entry.type);
    assert.equal(node.name, entry.name);
    const children = node.tools as JsonObject[];
    if (level === path.length - 1) {
      assert.equal(children.length, 64);
      assert.deepEqual(children[0], {
        type: "function",
        name: "tool_0",
        parameters: { type: "object" },
      });
      assert.deepEqual(children[63], {
        type: "function",
        name: "tool_63",
        parameters: { type: "object" },
      });
    } else {
      assert.equal(children.length, 1);
      node = children[0]!;
    }
  }
  assert.ok(
    pathParses > 0 && pathParses <= tools.length,
    `container path parsed ${pathParses} times for ${tools.length} tools`,
  );
});

test("keeps container order for mixed direct and nested tools", () => {
  const outer: ContainerPathEntry = { type: "namespace", name: "outer" };
  const result = encodeRequest(
    requestWithTools([
      containerTool([outer, { type: "toolbox", name: "inner" }], "deep"),
      containerTool([outer], "direct"),
      containerTool(
        [outer, { type: "namespace", name: "n", description: "left" }],
        "a",
      ),
      containerTool([outer], "middle"),
      containerTool(
        [outer, { type: "namespace", name: "n", description: "right" }],
        "b",
      ),
      containerTool([outer, { type: "namespace", name: "n" }], "c"),
    ]),
  );
  assert.deepEqual(result.losses, []);
  assert.deepEqual(result.value.tools, [
    {
      type: "namespace",
      name: "outer",
      tools: [
        {
          type: "toolbox",
          name: "inner",
          tools: [
            {
              type: "function",
              name: "deep",
              parameters: { type: "object" },
            },
          ],
        },
        { type: "function", name: "direct", parameters: { type: "object" } },
        {
          type: "namespace",
          name: "n",
          description: "left",
          tools: [
            { type: "function", name: "a", parameters: { type: "object" } },
          ],
        },
        { type: "function", name: "middle", parameters: { type: "object" } },
        {
          type: "namespace",
          name: "n",
          description: "right",
          tools: [
            { type: "function", name: "b", parameters: { type: "object" } },
          ],
        },
        {
          type: "namespace",
          name: "n",
          tools: [
            { type: "function", name: "c", parameters: { type: "object" } },
          ],
        },
      ],
    },
  ]);
});

test("keeps source order for unknown array-index keys", () => {
  const result = decodeRequestJSON(
    '{"model":"m","input":"hi","2":1,"0":2,"a":3,"1":4}',
  );
  assert.deepEqual(
    result.losses.map((loss) => [loss.path, loss.field]),
    [
      ["2", "2"],
      ["0", "0"],
      ["a", "a"],
      ["1", "1"],
    ],
  );
});
