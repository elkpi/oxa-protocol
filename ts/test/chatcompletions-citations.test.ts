import assert from "node:assert/strict";
import test from "node:test";

import { OxaError } from "../src/error.js";
import type { Response, WebCitation } from "../src/ir/index.js";
import { stringifyJson, type JsonObject } from "../src/json/index.js";
import type { ConversionResult } from "../src/loss.js";
import {
  decodeResponseJSON,
  encodeResponse,
  encodeResponseWithCitations,
} from "../src/openai/chatcompletions/index.js";

function citationResponse(): Response {
  return {
    id: "resp_cite",
    model: "m",
    stop_reason: "end_turn",
    content: [
      { type: "text", text: "A🌍" },
      { type: "thinking", thinking: "plan" },
      { type: "text", text: "B" },
    ],
    usage: { input_tokens: 1n, output_tokens: 1n },
  };
}

function messageOf(encoded: ConversionResult<JsonObject>): {
  annotations?: readonly {
    type: string;
    url_citation: {
      start_index: number;
      end_index: number;
      title: string;
      url: string;
    };
  }[];
} {
  const parsed = JSON.parse(stringifyJson(encoded.value)) as {
    choices: { message: Record<string, unknown> }[];
  };
  return parsed.choices[0]!.message as {
    annotations?: readonly {
      type: string;
      url_citation: {
        start_index: number;
        end_index: number;
        title: string;
        url: string;
      };
    }[];
  };
}

test("explicit Chat citation encode writes nested url_citation with shifted UTF-16 offsets", () => {
  const citations: WebCitation[] = [
    {
      blockIndex: 2,
      url: "https://example.test/b",
      title: "",
      startIndex: 0,
      endIndex: 1,
    },
    {
      blockIndex: 0,
      url: "https://example.test/a",
      title: "A",
      startIndex: 1,
      endIndex: 2,
    },
  ];
  const encoded = encodeResponseWithCitations(citationResponse(), citations);
  assert.deepEqual(encoded.losses, []);
  const message = messageOf(encoded);
  assert.deepEqual(message.annotations, [
    {
      type: "url_citation",
      url_citation: {
        start_index: 3,
        end_index: 4,
        title: "",
        url: "https://example.test/b",
      },
    },
    {
      type: "url_citation",
      url_citation: {
        start_index: 1,
        end_index: 3,
        title: "A",
        url: "https://example.test/a",
      },
    },
  ]);
});

test("default Chat encode reads no companion and writes no annotations", () => {
  const encoded = encodeResponse(citationResponse());
  assert.equal("annotations" in messageOf(encoded), false);
  assert.equal(stringifyJson(encoded.value).includes('"annotations"'), false);
});

test("explicit Chat citation encode keeps TextBlock.Citations losses", () => {
  const response: Response = {
    ...citationResponse(),
    content: [
      {
        type: "text",
        text: "A🌍",
        citations: [{ source: "openai", value: '{"type":"url_citation"}' }],
      },
    ],
  };
  const encoded = encodeResponseWithCitations(response, [
    {
      blockIndex: 0,
      url: "https://example.test/a",
      title: "A",
      startIndex: 0,
      endIndex: 1,
    },
  ]);
  assert.equal(messageOf(encoded).annotations?.length, 1);
  assert.deepEqual(
    encoded.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [
      {
        path: "content[0].citations",
        field: "citations",
        reason: "unsupported-semantic",
      },
    ],
  );
});

test("explicit Chat citation encode omits annotations for an empty companion", () => {
  const encoded = encodeResponseWithCitations(citationResponse(), []);
  assert.equal("annotations" in messageOf(encoded), false);
  assert.equal(stringifyJson(encoded.value).includes('"annotations"'), false);
});

test("explicit Chat citation encode rejects malformed companions", () => {
  const response = citationResponse();
  const cases: readonly [string, readonly WebCitation[]][] = [
    [
      "empty url",
      [{ blockIndex: 0, url: "", title: "A", startIndex: 0, endIndex: 1 }],
    ],
    [
      "block out of range",
      [
        {
          blockIndex: 3,
          url: "https://example.test/a",
          title: "A",
          startIndex: 0,
          endIndex: 1,
        },
      ],
    ],
    [
      "negative block",
      [
        {
          blockIndex: -1,
          url: "https://example.test/a",
          title: "A",
          startIndex: 0,
          endIndex: 1,
        },
      ],
    ],
    [
      "negative start",
      [
        {
          blockIndex: 0,
          url: "https://example.test/a",
          title: "A",
          startIndex: -1,
          endIndex: 1,
        },
      ],
    ],
    [
      "out of bounds",
      [
        {
          blockIndex: 0,
          url: "https://example.test/a",
          title: "A",
          startIndex: 0,
          endIndex: 3,
        },
      ],
    ],
    [
      "inverted",
      [
        {
          blockIndex: 0,
          url: "https://example.test/a",
          title: "A",
          startIndex: 2,
          endIndex: 1,
        },
      ],
    ],
    [
      "empty range",
      [
        {
          blockIndex: 0,
          url: "https://example.test/a",
          title: "A",
          startIndex: 1,
          endIndex: 1,
        },
      ],
    ],
  ];
  for (const [name, citations] of cases) {
    assert.throws(
      () => encodeResponseWithCitations(response, citations),
      OxaError,
      name,
    );
  }
  const nonText: Response = {
    ...response,
    content: [{ type: "thinking", thinking: "x" }],
  };
  assert.throws(
    () =>
      encodeResponseWithCitations(nonText, [
        {
          blockIndex: 0,
          url: "https://example.test/a",
          title: "A",
          startIndex: 0,
          endIndex: 1,
        },
      ]),
    OxaError,
  );
});

test("default Chat response decode still reports message annotations as unmapped-field", () => {
  const decoded = decodeResponseJSON(
    JSON.stringify({
      id: "resp_cite",
      object: "chat.completion",
      created: 0,
      model: "m",
      choices: [
        {
          index: 0,
          message: {
            role: "assistant",
            content: "A",
            annotations: [
              {
                type: "url_citation",
                url_citation: {
                  start_index: 0,
                  end_index: 1,
                  title: "A",
                  url: "https://example.test/a",
                },
              },
            ],
          },
          finish_reason: "stop",
        },
      ],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 },
    }),
  );
  assert.deepEqual(
    decoded.losses.map(({ path, field, reason }) => ({ path, field, reason })),
    [
      {
        path: "choices[0].message.annotations",
        field: "annotations",
        reason: "unmapped-field",
      },
    ],
  );
});
