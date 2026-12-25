import { readFileSync } from "node:fs";
import { join } from "node:path";

import {
  decodeRequestJSON as anthropicDecode,
  encodeRequest as anthropicEncode,
  encodeRequestStrictSchema as anthropicStrictEncode,
} from "../src/anthropic/messages/index.js";
import {
  GeminiStreamDecoder,
  GeminiStreamEncoder,
} from "../src/google/gemini/index.js";
import type { Event } from "../src/ir/index.js";
import { isJsonArray, type JsonObject } from "../src/json/index.js";
import {
  ChatCompletionsStreamDecoder,
  ChatCompletionsStreamEncoder,
  decodeRequestJSON as chatDecode,
  encodeRequest as chatEncode,
} from "../src/openai/chatcompletions/index.js";
import {
  ResponsesStreamDecoder,
  ResponsesStreamEncoder,
  decodeRequestJSON as responsesDecode,
  encodeRequest as responsesEncode,
} from "../src/openai/responses/index.js";
import { SseDecoder } from "../src/sse/index.js";

const CALIBRATION_NS = 20_000_000n;
const MAX_ITERATIONS = 1_000_000;

function expect(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message);
}

function arrayLength(
  value: JsonObject,
  key: string,
  expected: number,
  label: string,
): void {
  const entry = value[key];
  if (!isJsonArray(entry)) throw new Error(`${label}: ${key} is not an array`);
  if (entry.length !== expected) {
    throw new Error(`${label}: ${key} length ${entry.length} != ${expected}`);
  }
}

function measure(
  fn: () => unknown,
  sampleMs: number,
  samples: number,
): number[] {
  fn();
  let batch = 1;
  let elapsed = 0n;
  while (true) {
    const start = process.hrtime.bigint();
    for (let index = 0; index < batch; index += 1) fn();
    elapsed = process.hrtime.bigint() - start;
    if (elapsed >= CALIBRATION_NS || batch >= MAX_ITERATIONS) break;
    batch *= 2;
  }
  const nsPerOp = Number(elapsed) / batch;
  const iterations = Math.max(
    1,
    Math.min(
      MAX_ITERATIONS,
      Math.round((sampleMs * 1_000_000) / Math.max(nsPerOp, 1)),
    ),
  );
  const measured: number[] = [];
  for (let sample = 0; sample < samples; sample += 1) {
    const start = process.hrtime.bigint();
    for (let index = 0; index < iterations; index += 1) fn();
    measured.push(Number(process.hrtime.bigint() - start) / iterations);
  }
  return measured;
}

function emit(
  workload: string,
  operation: string,
  fn: () => unknown,
  sampleMs: number,
  samples: number,
): void {
  console.log(
    JSON.stringify({
      language: "ts",
      workload,
      operation,
      samples_ns_per_op: measure(fn, sampleMs, samples),
    }),
  );
}

function decodeChatStream(lines: readonly string[]): readonly Event[] {
  const decoder = new ChatCompletionsStreamDecoder();
  const events: Event[] = [];
  for (const line of lines) events.push(...decoder.feedJSON(line));
  events.push(...decoder.Flush());
  expect(decoder.Losses().length === 0, "chat stream decode produced losses");
  return events;
}

function encodeChatStream(events: readonly Event[]): void {
  const encoder = new ChatCompletionsStreamEncoder();
  for (const event of events) {
    const result = encoder.Apply(event);
    expect(result.losses.length === 0, "chat stream encode produced losses");
  }
}

function decodeResponsesStream(lines: readonly string[]): readonly Event[] {
  const decoder = new ResponsesStreamDecoder();
  const events: Event[] = [];
  for (const line of lines) events.push(...decoder.feedJSON(line));
  events.push(...decoder.Flush());
  expect(
    decoder.Losses().length === 0,
    "responses stream decode produced losses",
  );
  return events;
}

function encodeResponsesStream(events: readonly Event[]): void {
  const encoder = new ResponsesStreamEncoder();
  for (const event of events) {
    const result = encoder.Apply(event);
    expect(
      result.losses.length === 0,
      "responses stream encode produced losses",
    );
  }
}

function decodeGeminiStream(lines: readonly string[]): readonly Event[] {
  const decoder = new GeminiStreamDecoder();
  const events: Event[] = [];
  for (const line of lines) events.push(...decoder.feedJSON(line));
  events.push(...decoder.Flush());
  expect(decoder.Losses().length === 0, "gemini stream decode produced losses");
  return events;
}

function encodeGeminiStream(events: readonly Event[]): void {
  const encoder = new GeminiStreamEncoder();
  for (const event of events) {
    const result = encoder.Apply(event);
    expect(result.losses.length === 0, "gemini stream encode produced losses");
  }
}

function decodeSse(chunks: readonly Uint8Array[]): number {
  const decoder = new SseDecoder();
  let count = 0;
  for (const chunk of chunks) count += decoder.feed(chunk).length;
  count += decoder.flush().length;
  return count;
}

function parseArguments(): {
  workloads: string;
  sampleMs: number;
  samples: number;
} {
  let workloads = "";
  let sampleMs = 100;
  let samples = 5;
  const args = process.argv.slice(2);
  for (let index = 0; index < args.length; index += 1) {
    const arg = args[index];
    if (arg === "--workloads") workloads = args[++index] ?? "";
    else if (arg === "--sample-ms") sampleMs = Number(args[++index]);
    else if (arg === "--samples") samples = Number(args[++index]);
    else throw new Error(`unknown argument ${arg}`);
  }
  expect(workloads !== "", "--workloads is required");
  expect(
    Number.isFinite(sampleMs) && sampleMs > 0,
    "--sample-ms must be positive",
  );
  expect(
    Number.isInteger(samples) && samples > 0,
    "--samples must be a positive integer",
  );
  return { workloads, sampleMs, samples };
}

function main(): void {
  const { workloads, sampleMs, samples } = parseArguments();
  const readText = (name: string): string =>
    readFileSync(join(workloads, name), "utf8");
  const readLines = (name: string): string[] => {
    const lines = readText(name).split("\n");
    if (lines.at(-1) === "") lines.pop();
    return lines;
  };

  const chatTextRaw = readText("chat_text.json");
  const chatText = chatDecode(chatTextRaw);
  expect(chatText.losses.length === 0, "chat_text decode losses");
  expect(chatText.value.messages.length === 512, "chat_text message count");
  const chatTextWire = chatEncode(chatText.value);
  expect(chatTextWire.losses.length === 0, "chat_text encode losses");
  arrayLength(chatTextWire.value, "messages", 512, "chat_text encode");
  emit(
    "chat_text",
    "decode_request_json",
    () => chatDecode(chatTextRaw),
    sampleMs,
    samples,
  );
  emit(
    "chat_text",
    "encode_request",
    () => chatEncode(chatText.value),
    sampleMs,
    samples,
  );

  const chatToolsRaw = readText("chat_tools.json");
  const chatTools = chatDecode(chatToolsRaw);
  expect(chatTools.losses.length === 0, "chat_tools decode losses");
  expect(chatTools.value.tools?.length === 128, "chat_tools tool count");
  const chatToolsWire = chatEncode(chatTools.value);
  expect(chatToolsWire.losses.length === 0, "chat_tools encode losses");
  arrayLength(chatToolsWire.value, "tools", 128, "chat_tools encode");
  emit(
    "chat_tools",
    "decode_request_json",
    () => chatDecode(chatToolsRaw),
    sampleMs,
    samples,
  );
  emit(
    "chat_tools",
    "encode_request",
    () => chatEncode(chatTools.value),
    sampleMs,
    samples,
  );

  const responsesRaw = readText("responses_containers.json");
  const responses = responsesDecode(responsesRaw);
  expect(responses.losses.length === 0, "responses_containers decode losses");
  expect(
    responses.value.tools?.length === 64,
    "responses_containers tool count",
  );
  const responsesWire = responsesEncode(responses.value);
  expect(
    responsesWire.losses.length === 0,
    "responses_containers encode losses",
  );
  arrayLength(responsesWire.value, "tools", 1, "responses_containers encode");
  emit(
    "responses_containers",
    "decode_request_json",
    () => responsesDecode(responsesRaw),
    sampleMs,
    samples,
  );
  emit(
    "responses_containers",
    "encode_request",
    () => responsesEncode(responses.value),
    sampleMs,
    samples,
  );

  const anthropicRaw = readText("anthropic_nested_tool_result.json");
  const anthropic = anthropicDecode(anthropicRaw);
  expect(anthropic.losses.length === 0, "anthropic_nested decode losses");
  expect(
    anthropic.value.messages.length === 12,
    "anthropic_nested message count",
  );
  const anthropicWire = anthropicEncode(anthropic.value);
  expect(anthropicWire.losses.length === 0, "anthropic_nested encode losses");
  arrayLength(anthropicWire.value, "messages", 12, "anthropic_nested encode");
  emit(
    "anthropic_nested_tool_result",
    "decode_request_json",
    () => anthropicDecode(anthropicRaw),
    sampleMs,
    samples,
  );
  emit(
    "anthropic_nested_tool_result",
    "encode_request",
    () => anthropicEncode(anthropic.value),
    sampleMs,
    samples,
  );

  const schemaRaw = readText("anthropic_schema_no_ref.json");
  const schema = anthropicDecode(schemaRaw);
  expect(schema.losses.length === 0, "anthropic_schema decode losses");
  expect(schema.value.tools?.length === 1, "anthropic_schema tool count");
  const strictOptions = { hostSchemaValidation: true };
  const strict = anthropicStrictEncode(schema.value, strictOptions);
  expect(
    strict.value !== null && strict.losses.length === 0,
    "anthropic_schema strict encode",
  );
  emit(
    "anthropic_schema_no_ref",
    "encode_request_strict_schema",
    () => anthropicStrictEncode(schema.value, strictOptions),
    sampleMs,
    samples,
  );

  const chatStreamTextLines = readLines("chat_stream_text.jsonl");
  const chatStreamTextEvents = decodeChatStream(chatStreamTextLines);
  expect(chatStreamTextEvents.length === 2053, "chat_stream_text event count");
  encodeChatStream(chatStreamTextEvents);
  emit(
    "chat_stream_text",
    "stream_decode",
    () => decodeChatStream(chatStreamTextLines),
    sampleMs,
    samples,
  );
  emit(
    "chat_stream_text",
    "stream_encode",
    () => encodeChatStream(chatStreamTextEvents),
    sampleMs,
    samples,
  );

  const chatStreamToolsLines = readLines("chat_stream_tools.jsonl");
  const chatStreamToolsEvents = decodeChatStream(chatStreamToolsLines);
  expect(chatStreamToolsEvents.length === 483, "chat_stream_tools event count");
  encodeChatStream(chatStreamToolsEvents);
  emit(
    "chat_stream_tools",
    "stream_decode",
    () => decodeChatStream(chatStreamToolsLines),
    sampleMs,
    samples,
  );
  emit(
    "chat_stream_tools",
    "stream_encode",
    () => encodeChatStream(chatStreamToolsEvents),
    sampleMs,
    samples,
  );

  const responsesStreamLines = readLines("responses_stream_text.jsonl");
  const responsesStreamEvents = decodeResponsesStream(responsesStreamLines);
  expect(
    responsesStreamEvents.length === 1029,
    "responses_stream_text event count",
  );
  encodeResponsesStream(responsesStreamEvents);
  emit(
    "responses_stream_text",
    "stream_decode",
    () => decodeResponsesStream(responsesStreamLines),
    sampleMs,
    samples,
  );
  emit(
    "responses_stream_text",
    "stream_encode",
    () => encodeResponsesStream(responsesStreamEvents),
    sampleMs,
    samples,
  );

  const geminiStreamLines = readLines("gemini_stream_text.jsonl");
  const geminiStreamEvents = decodeGeminiStream(geminiStreamLines);
  expect(geminiStreamEvents.length === 1030, "gemini_stream_text event count");
  encodeGeminiStream(geminiStreamEvents);
  emit(
    "gemini_stream_text",
    "stream_decode",
    () => decodeGeminiStream(geminiStreamLines),
    sampleMs,
    samples,
  );
  emit(
    "gemini_stream_text",
    "stream_encode",
    () => encodeGeminiStream(geminiStreamEvents),
    sampleMs,
    samples,
  );

  const sseWorkload = JSON.parse(readText("sse_chunked.json")) as {
    events: number;
    chunks: string[];
  };
  const encoder = new TextEncoder();
  const sseChunks = sseWorkload.chunks.map((chunk) => encoder.encode(chunk));
  expect(
    decodeSse(sseChunks) === sseWorkload.events,
    "sse_chunked event count",
  );
  emit(
    "sse_chunked",
    "sse_decode",
    () => decodeSse(sseChunks),
    sampleMs,
    samples,
  );
}

main();
