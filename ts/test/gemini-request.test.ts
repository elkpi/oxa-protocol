import assert from "node:assert/strict";
import test from "node:test";
import {
  parseJson,
  stringifyJson,
  type JsonObject,
} from "../src/json/index.js";
import { decodeRequest } from "../src/google/gemini/request.js";
import { encodeRequest } from "../src/google/gemini/encode.js";
import { encodeRequest as encodeAnthropic } from "../src/anthropic/messages/index.js";
import { encodeRequest as encodeChat } from "../src/openai/chatcompletions/index.js";
import * as api from "../src/index.js";

test("Gemini orders nested audio field losses by source", () => {
  const raw =
    '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}]}';
  assert.deepEqual(
    api.gemini.decodeRequestJSON(raw).losses.map((loss) => loss.path),
    ["contents[0].parts[0].inlineData.nested", "contents[0].parts[0].sibling"],
  );
});

test("Gemini keeps dotted unknown fields after nested audio losses", () => {
  const raw =
    '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}],"contents[0].parts[0].inlineData.nested":false}';
  assert.deepEqual(
    api.gemini.decodeRequestJSON(raw).losses.map((loss) => loss.field),
    ["nested", "sibling", "contents[0].parts[0].inlineData.nested"],
  );
});

test("Gemini omits response audio and absorbs fields on a dropped part", () => {
  const dropped =
    '{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"sibling":false}]}]}';
  assert.deepEqual(
    api.gemini.decodeRequestJSON(dropped).losses.map((loss) => loss.path),
    ["contents[1].parts[0]"],
  );
  const response =
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f"}},{"functionResponse":{"id":"c","name":"f","response":{"output":""},"parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]}}]},"finishReason":"STOP"}]}';
  const decoded = api.gemini.decodeResponseJSON(response);
  const result = decoded.value.content[1];
  assert.equal(result?.type, "tool_result");
  if (result?.type === "tool_result") assert.equal(result.content.length, 0);
  assert.equal(decoded.losses.length, 1);
});

test("Gemini audits media metadata at exact paths and uses candidate paths", () => {
  const request =
    '{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAA","displayName":"cat.png","mediaExtra":1}},{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.test/a.pdf","fileExtra":2}}]}],"model":"gemini-2.5-flash"}';
  assert.deepEqual(
    api.gemini
      .decodeRequestJSON(request)
      .losses.map((loss) => [loss.path, loss.field]),
    [
      ["contents[0].parts[0].inlineData.displayName", "displayName"],
      ["contents[0].parts[0].inlineData.mediaExtra", "mediaExtra"],
      ["contents[0].parts[1].fileData.fileExtra", "fileExtra"],
    ],
  );
  const response =
    '{"responseId":"resp_audio","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hello"},{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}';
  const responseLosses = api.gemini.decodeResponseJSON(response).losses;
  assert.deepEqual(
    responseLosses.map((loss) => loss.path),
    ["candidates[0].content.parts[1]"],
  );
  assert.equal(
    responseLosses[0]?.detail,
    "audio input has no representation on the target face",
  );
});

test("Gemini rejects explicit null media members", () => {
  for (const raw of [
    '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":null}]}]}',
    '{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"name":"f","id":"c"}}]},{"role":"user","parts":[{"functionResponse":{"name":"f","id":"c","response":{"output":""},"parts":[{"fileData":null}]}}]}]}',
  ])
    assert.throws(
      () => api.gemini.decodeRequestJSON(raw),
      /media must be an object/,
    );
});

test("Gemini response losses follow source order", () => {
  const raw =
    '{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{},"callExtra":null},"partExtra":false},{"functionResponse":{"id":"c","name":"f","response":{"output":"ok"},"parts":[{"text":"detail","nestedExtra":1}],"afterParts":0}}]},"finishReason":"STOP"}]}';
  assert.deepEqual(
    api.gemini.decodeResponseJSON(raw).losses.map((loss) => loss.field),
    ["callExtra", "partExtra", "nestedExtra", "afterParts"],
  );
});

test("Gemini response order ignores a root key that spells a part path", () => {
  const raw =
    '{"candidates[0].content.parts[1]":false,"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"go","extra":false},{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]},"finishReason":"STOP"}]}';
  assert.deepEqual(
    api.gemini
      .decodeResponseJSON(raw)
      .losses.map((loss) => [loss.path, loss.field]),
    [
      ["candidates[0].content.parts[1]", "candidates[0].content.parts[1]"],
      ["candidates[0].content.parts[0].extra", "extra"],
      ["candidates[0].content.parts[1]", "type"],
    ],
  );
});

test("Gemini orders dotted media members by their full field name", () => {
  const raw =
    '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","x.y":false},"after":true}]}]}';
  assert.deepEqual(
    api.gemini.decodeRequestJSON(raw).losses.map((loss) => loss.field),
    ["x.y", "after"],
  );
  assert.throws(
    () =>
      api.gemini.decodeRequestJSON(
        '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"","data":"QQ=="}}]}]}',
      ),
    /mimeType must not be empty/,
  );
});

test("Gemini reports nested media errors at the nested path", () => {
  const raw =
    '{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c","name":"f"}}]},{"role":"user","parts":[{"functionResponse":{"id":"c","name":"f","response":{"output":""},"parts":[{"text":"keep"},{"inlineData":null}]}}]}]}';
  assert.throws(
    () => api.gemini.decodeRequestJSON(raw),
    /functionResponse\.parts\[1\]/,
  );
});

test("Gemini omits an image URL without a media type", () => {
  const request = api.ir.decodeRequest({
    specVersion: "0.3.0",
    model: "m",
    messages: [
      {
        role: "user",
        content: [
          { type: "text", text: "look" },
          { type: "image", url: "https://example.test/picture" },
        ],
      },
    ],
  });
  const encoded = encodeRequest(request);
  assert.deepEqual(encoded.value, {
    contents: [{ role: "user", parts: [{ text: "look" }] }],
  });
  assert.deepEqual(
    encoded.losses.map((loss) => [loss.path, loss.field, loss.reason]),
    [["messages[0].content[1]", "media_type", "unsupported-semantic"]],
  );
});

test("Gemini audits functionCall and functionResponse members", () => {
  const request =
    '{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{},"callInner":1}}]},{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"},"respInner":1}}]}]}';
  assert.deepEqual(
    api.gemini
      .decodeRequestJSON(request)
      .losses.map((loss) => [loss.path, loss.field]),
    [
      ["contents[1].parts[0].functionCall.callInner", "callInner"],
      ["contents[2].parts[0].functionResponse.respInner", "respInner"],
    ],
  );
  const response =
    '{"responseId":"resp_fr","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}},{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}}';
  const decoded = api.gemini.decodeResponseJSON(response);
  assert.deepEqual(decoded.losses, []);
  const result = decoded.value.content[1];
  assert.equal(result?.type, "tool_result");
  if (result?.type === "tool_result") assert.equal(result.native, undefined);
});

test("Gemini rejects conflicting audio sources in messages and tool results", () => {
  const conflict = {
    inlineData: { mimeType: "audio/wav", data: "QQ==" },
    fileData: { mimeType: "audio/wav", fileUri: "fixture" },
  };
  const inputs = [
    [{ role: "user", parts: [conflict] }],
    [
      { role: "user", parts: [{ text: "go" }] },
      { role: "model", parts: [{ functionCall: { name: "f", id: "c" } }] },
      {
        role: "user",
        parts: [
          {
            functionResponse: {
              name: "f",
              id: "c",
              response: { output: "" },
              parts: [conflict],
            },
          },
        ],
      },
    ],
  ];
  for (const contents of inputs)
    assert.throws(() =>
      api.gemini.decodeRequestJSON(JSON.stringify({ model: "m", contents })),
    );
});

test("Gemini rejects unanswered calls and results in model content", () => {
  const prefix = `{"contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"}}]}`;
  for (const suffix of [
    `]}`,
    `,{"role":"user","parts":[{"text":"next"}]}]}`,
    `,{"role":"model","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"ok"}}}]}]}`,
  ]) {
    assert.throws(
      () => decodeRequest(parseJson(prefix + suffix) as JsonObject),
      /preceding assistant calls/,
    );
  }
});

test("Gemini rejects responses assigned to a prior assistant turn", () => {
  const wire =
    '{"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}}}]},{"role":"user","parts":[{"text":"next"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}}},{"functionCall":{"id":"b","name":"f","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"A"}}},{"functionResponse":{"id":"c","name":"f","response":{"output":"C"}}}]}]}';
  assert.throws(
    () => decodeRequest(parseJson(wire) as JsonObject),
    /preceding assistant calls/,
  );
});

test("Gemini preserves compact function response source tokens", () => {
  const body = String.raw`{"output": { "2" : 1.00, "1": [1e400,{"z":"\u0061"}] }}`;
  const wire = `{"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}},"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":${body}}}]}]}`;
  const result = decodeRequest(parseJson(wire) as JsonObject).value;
  const block = result.messages[2]!.content[0]!;
  assert.equal(block.type, "tool_result");
  if (block.type !== "tool_result") throw new Error("expected result");
  assert.deepEqual(block.content, [
    { type: "text", text: String.raw`{"2":1.00,"1":[1e400,{"z":"\u0061"}]}` },
  ]);
  assert.ok(stringifyJson(encodeRequest(result).value).includes(body));
});

test("Gemini preserves empty text in non-stream requests", () => {
  const decoded = decodeRequest(
    parseJson('{"contents":[{"parts":[{"text":""}]}]}') as JsonObject,
  );
  assert.deepEqual(decoded.value.messages[0]?.content, [
    { type: "text", text: "" },
  ]);
  const encoded = encodeRequest(decoded.value).value;
  assert.deepEqual((encoded.contents as any)[0].parts, [{ text: "" }]);
});

test("Gemini rejects both tool response schema annotations", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"contents":[{"parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","response":{"type":"STRING"}}]}]}',
    ) as JsonObject,
  ).value;
  const tool = decoded.tools?.[0];
  if (tool === undefined || tool.type === "native" || tool.type === "custom")
    throw new Error("expected a function tool");
  assert.throws(
    () =>
      encodeRequest({
        ...decoded,
        tools: [
          {
            ...tool,
            native: [
              ...(tool.native ?? []),
              {
                source: "google" as const,
                kind: "response_json_schema",
                value: '{"type":"STRING"}',
              },
            ],
          },
        ],
      }),
    /both response_schema and response_json_schema/,
  );
});

test("Gemini rejects both response schema dialects", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}}',
    ) as JsonObject,
  ).value;
  for (const native of [
    [
      ...decoded.native!,
      {
        source: "google" as const,
        kind: "response_json_schema",
        value: '{"type":"STRING"}',
      },
    ],
    [
      {
        source: "google" as const,
        kind: "response_json_schema",
        value: '{"type":"STRING"}',
      },
      ...decoded.native!,
    ],
  ]) {
    assert.throws(
      () => encodeRequest({ ...decoded, native }),
      /mutually exclusive/,
    );
  }
  // The rule does not depend on params being present.
  const { params: _params, ...noParams } = decoded;
  assert.throws(
    () =>
      encodeRequest({
        ...noParams,
        native: [
          ...decoded.native!,
          {
            source: "google",
            kind: "response_json_schema",
            value: '{"type":"STRING"}',
          },
        ],
      } as Parameters<typeof encodeRequest>[0]),
    /mutually exclusive/,
  );
});

test("Gemini drops an orphan response schema annotation", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}}',
    ) as JsonObject,
  ).value;
  const { params: _params, ...rest } = decoded;
  const encoded = encodeRequest({
    ...rest,
    native: decoded.native,
  } as Parameters<typeof encodeRequest>[0]);
  assert.deepEqual(encoded.losses, []);
  assert.equal(encoded.value.generationConfig, undefined);
});

test("Gemini emits the current schema instead of stale annotation text", () => {
  const request = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseMimeType":"text/x.enum","responseSchema":{"type":"STRING","enum":["A"]}}}',
    ) as JsonObject,
  ).value;
  const edited = {
    ...request,
    params: {
      ...request.params,
      response_format: {
        type: "json_schema" as const,
        schema: { type: "STRING", enum: ["B"] },
      },
    },
  };
  const encoded = encodeRequest(edited).value;
  assert.deepEqual((encoded.generationConfig as JsonObject).responseSchema, {
    type: "STRING",
    enum: ["B"],
  });
});

test("Gemini rejects a schema mutated under its source text", () => {
  const request = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING","enum":["A"]}}}',
    ) as JsonObject,
  ).value;
  const format = request.params?.response_format as
    | { type: "json_schema"; schema: Record<string, unknown> }
    | undefined;
  format!.schema.enum = ["B"];
  assert.throws(() => encodeRequest(request), /no longer matches/);
});

test("Gemini budget projection reports degraded when encoded to Chat", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":8192}}}',
    ) as JsonObject,
  );
  const losses = encodeChat(decoded.value).losses;
  assert.deepEqual(
    losses.map(({ field, reason }) => [field, reason]),
    [["thinking_budget", "degraded"]],
  );
});

test("Gemini topK crosses to Anthropic without loss", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"topK":40,"maxOutputTokens":64}}',
    ) as JsonObject,
  );
  const encoded = encodeAnthropic(decoded.value);
  assert.deepEqual(encoded.losses, []);
  assert.equal(Number((encoded.value as any).top_k.token), 40);
});

test("Gemini native kinds report their own Anthropic loss fields", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":64,"thinkingConfig":{"includeThoughts":true}},"safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_NONE"}]}',
    ) as JsonObject,
  );
  const encoded = encodeAnthropic(decoded.value);
  assert.deepEqual(
    encoded.losses.map((loss) => [loss.field, loss.reason]).sort(),
    [
      ["safety_settings", "unsupported-semantic"],
      ["thinking_include_thoughts", "unmapped-field"],
    ],
  );
});

test("package root exposes the Gemini converters", () => {
  assert.equal(typeof api.gemini.decodeRequestJSON, "function");
  assert.equal(typeof api.gemini.GeminiStreamDecoder, "function");
  assert.equal(typeof api.gemini.GeminiStreamEncoder, "function");
});

test("Gemini tool declarations preserve native values and function schemas", () => {
  const body = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"Go"}]}],"tools":[{"googleSearch":{ "ttl" : 1e+02 }},{"functionDeclarations":[{"name":"clock","parameters":{ "type" : "object" }}]}]}',
  ) as JsonObject;
  const result = decodeRequest(body);
  assert.deepEqual(result.value.tools?.[0], {
    type: "native",
    name: "googleSearch",
    source: "google",
    definition: '{"googleSearch":{ "ttl" : 1e+02 }}',
  });
  assert.equal(result.value.tools?.[1]?.name, "clock");
  if (result.value.tools?.[1]?.type !== "native")
    assert.equal(result.value.tools?.[1]?.native?.[0]?.value, '"parameters"');
});

test("Gemini PDF URL maps to a document allowed by the IR schema", () => {
  const request = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}',
    ) as JsonObject,
  ).value;
  assert.deepEqual(request.messages[0]?.content[0], {
    type: "document",
    url: "https://example.com/a.pdf",
  });
});

test("Gemini text request maps system, signed content and model", () => {
  const wire = parseJson(
    '{"model":"gemini","systemInstruction":{"parts":[{"text":"Be brief."}]},"contents":[{"role":"user","parts":[{"text":"Hello","thoughtSignature":"s"}]}]}',
  ) as JsonObject;
  const result = decodeRequest(wire);
  assert.deepEqual(result.value, {
    model: "gemini",
    system: [{ type: "text", text: "Be brief." }],
    messages: [
      {
        role: "user",
        content: [{ type: "text", text: "Hello", signature: "s" }],
      },
    ],
  });
  assert.deepEqual(result.losses, []);
});

test("Gemini generation settings map to IR sampling parameters", () => {
  const body = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"Hello"}]}],"generationConfig":{"temperature":0.2,"topP":0.9,"maxOutputTokens":64,"stopSequences":["END"]}}',
  ) as JsonObject;
  assert.deepEqual(decodeRequest(body).value.params, {
    temperature: 0.2,
    top_p: 0.9,
    max_tokens: 64n,
    stop_sequences: ["END"],
  });
});

test("Gemini request audits unknown nested fields without dropping content", () => {
  const wire = parseJson(
    '{"systemInstruction":{"parts":[{"text":"rules","mystery":true}],"extra":false},"contents":[{"role":"user","parts":[{"text":"hi"}],"extra":true}],"generationConfig":{"seed":42,"thinkingConfig":{"extra":true}}}',
  ) as JsonObject;
  const result = decodeRequest(wire);
  assert.deepEqual(result.losses.map((loss) => loss.path).sort(), [
    "contents[0].extra",
    "generationConfig.seed",
    "generationConfig.thinkingConfig.extra",
    "systemInstruction.extra",
    "systemInstruction.parts[0].mystery",
  ]);
});

test("Gemini response format and logprob settings map to IR", () => {
  const schema = parseJson('{"type":"object"}') as JsonObject;
  const body = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseMimeType":"application/json","responseJsonSchema":{ "type" : "object" },"responseLogprobs":true,"logprobs":3}}',
  ) as JsonObject;
  const result = decodeRequest(body);
  assert.deepEqual(result.value.params, {
    response_format: { type: "json_schema", schema },
    logprobs: true,
    top_logprobs: 3n,
  });
  assert.deepEqual(
    result.value.native?.map((ann) => [ann.kind, ann.value]),
    [["response_json_schema", '{ "type" : "object" }']],
  );
});

test("Gemini response schema conflict is a structural error", () => {
  const body = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{},"responseJsonSchema":{}}}',
  ) as JsonObject;
  assert.throws(() => decodeRequest(body));
});

test("Gemini response mime types map per the spec table", () => {
  const base =
    '{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":%s}';
  assert.deepEqual(
    decodeRequest(
      parseJson(
        base.replace("%s", '{"responseMimeType":"application/json"}'),
      ) as JsonObject,
    ).value.params,
    { response_format: { type: "json_object" } },
  );
  assert.deepEqual(
    decodeRequest(
      parseJson(
        base.replace("%s", '{"responseMimeType":"text/plain"}'),
      ) as JsonObject,
    ).value.params,
    { response_format: { type: "text" } },
  );
  const enumResult = decodeRequest(
    parseJson(
      base.replace("%s", '{"responseMimeType":"text/x.enum"}'),
    ) as JsonObject,
  );
  assert.deepEqual(enumResult.value.native?.[0], {
    source: "google",
    kind: "text_enum_mime",
    value: '"text/x.enum"',
  });
  const unknown = decodeRequest(
    parseJson(
      base.replace("%s", '{"responseMimeType":"text/csv"}'),
    ) as JsonObject,
  );
  assert.deepEqual(unknown.losses, [
    {
      path: "generationConfig.responseMimeType",
      field: "responseMimeType",
      reason: "unmapped-field",
      detail: "Gemini responseMimeType has no IR equivalent",
    },
  ]);
});

test("Gemini encode maps logprobs, max effort and audit-only params", () => {
  const result = encodeRequest({
    model: "m",
    messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }],
    params: {
      logprobs: true,
      top_logprobs: 3n,
      reasoning_effort: "max",
      verbosity: "low",
      stop_sequences: ["A"],
    },
    metadata: { k: "v" },
  });
  assert.deepEqual(
    result.value.generationConfig,
    parseJson(
      '{"responseLogprobs":true,"logprobs":3,"stopSequences":["A"],"thinkingConfig":{"thinkingLevel":"XHIGH"}}',
    ),
  );
  assert.deepEqual(
    result.losses.map((loss) => [loss.path, loss.reason]).sort(),
    [
      ["metadata", "unmapped-field"],
      ["params.reasoning_effort", "degraded"],
      ["params.verbosity", "unmapped-field"],
    ],
  );
});

test("Gemini encode keeps thinking_budget only without a level and bounds stop sequences", () => {
  const base = {
    model: "m",
    messages: [
      {
        role: "user" as const,
        content: [{ type: "text" as const, text: "hi" }],
      },
    ],
  };
  const withBudget = encodeRequest({
    ...base,
    native: [{ source: "google", kind: "thinking_budget", value: "512" }],
  });
  assert.deepEqual(
    (withBudget.value.generationConfig as JsonObject).thinkingConfig,
    parseJson('{"thinkingBudget":512}'),
  );
  const besideLevel = encodeRequest({
    ...base,
    params: { reasoning_effort: "high" },
    native: [{ source: "google", kind: "thinking_budget", value: "512" }],
  });
  assert.deepEqual(
    (besideLevel.value.generationConfig as JsonObject).thinkingConfig,
    { thinkingLevel: "HIGH" },
  );
  assert.deepEqual(besideLevel.losses, [
    {
      path: "params.reasoning_effort",
      field: "thinking_budget",
      reason: "unmapped-field",
      detail: "thinking budget has no field when a thinking level is set",
    },
  ]);
  assert.throws(() =>
    encodeRequest({
      ...base,
      params: { stop_sequences: ["1", "2", "3", "4", "5", "6"] },
    }),
  );
});

test("Gemini named function choice maps both ways", () => {
  const wire = parseJson(
    '{"contents":[{"role":"user","parts":[{"text":"Go"}]}],"tools":[{"functionDeclarations":[{"name":"f","parameters":{"type":"object"}}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["f"]}}}',
  ) as JsonObject;
  const decoded = decodeRequest(wire);
  assert.deepEqual(decoded.value.tool_choice, { mode: "tool", name: "f" });
  assert.deepEqual(
    encodeRequest(decoded.value).value.toolConfig,
    wire.toolConfig,
  );
});

test("Gemini thinking budget projects an effort and round-trips exactly", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":8192}}}',
    ) as JsonObject,
  );
  assert.equal(decoded.value.params?.reasoning_effort, "medium");
  assert.deepEqual(decoded.value.native, [
    {
      source: "google",
      kind: "thinking_budget",
      value: "8192",
      projection: { origin: "budget", effort: "medium" },
    },
  ]);
  const encoded = encodeRequest(decoded.value);
  assert.deepEqual(encoded.losses, []);
  const thinkingConfig = (encoded.value.generationConfig as JsonObject)
    .thinkingConfig as JsonObject;
  assert.deepEqual(Object.keys(thinkingConfig), ["thinkingBudget"]);
  assert.equal(
    (thinkingConfig.thinkingBudget as { token: string }).token,
    "8192",
  );
});

test("Gemini drops a tool choice that names a dropped tool", () => {
  const decoded = decodeRequest(
    parseJson(
      '{"contents":[{"role":"user","parts":[{"text":"Go"}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["f"]}}}',
    ) as JsonObject,
  );
  const encoded = encodeRequest(decoded.value);
  assert.equal(encoded.value.toolConfig, undefined);
  assert.deepEqual(encoded.losses, [
    {
      path: "tool_choice",
      field: "tool_choice",
      reason: "unsupported-semantic",
      detail: "Gemini tool choice names a dropped tool",
    },
  ]);
});

test("Gemini model option applies only when the body omits model", () => {
  const body = parseJson(
    '{"contents":[{"parts":[{"text":"hello"}]}]}',
  ) as JsonObject;
  assert.equal(
    decodeRequest(body, { requestModel: "chosen" }).value.model,
    "chosen",
  );
});

test("Gemini request rejects a missing role after the first content", () => {
  const body = parseJson(
    '{"contents":[{"parts":[{"text":"one"}]},{"parts":[{"text":"two"}]}]}',
  ) as JsonObject;
  assert.throws(() => decodeRequest(body));
});

test("Gemini rejects empty audio source values", () => {
  for (const part of [
    { inlineData: { mimeType: "audio/wav", data: "" } },
    { fileData: { mimeType: "audio/wav", fileUri: "" } },
  ]) {
    assert.throws(
      () =>
        decodeRequest(
          parseJson(
            JSON.stringify({
              model: "m",
              contents: [{ role: "user", parts: [part] }],
            }),
          ) as JsonObject,
        ),
      /must not be empty/,
    );
  }
});

test("Gemini audits nested audio media fields in source order", () => {
  const { value, losses } = decodeRequest(
    parseJson(
      '{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","extension":true,"displayName":"clip","data":"QQ=="}},{"fileData":{"mimeType":"audio/wav","fileUri":"fixture","extension":false}}]}]}',
    ) as JsonObject,
  );
  assert.deepEqual(
    value.messages[0]?.content.map((block) => block.type),
    ["audio", "audio"],
  );
  assert.deepEqual(
    losses.map(({ path, reason }) => [path, reason]),
    [
      ["contents[0].parts[0].inlineData.extension", "unmapped-field"],
      ["contents[0].parts[0].inlineData.displayName", "unmapped-field"],
      ["contents[0].parts[1].fileData.extension", "unmapped-field"],
    ],
  );
});

test("Gemini response audio with a non-string source is a structural error", () => {
  assert.throws(
    () =>
      api.gemini.decodeResponseJSON(
        '{"candidates":[{"content":{"parts":[{"text":"ok"},{"inlineData":{"mimeType":"audio/wav","data":false}}]},"finishReason":"STOP"}]}',
      ),
    /audio source and MIME subtype|must be a string/,
  );
});
