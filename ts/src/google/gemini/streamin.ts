import { OxaError } from "../../error.js";
import {
  createSignatureCollector,
  type Block,
  type Event,
  type SignatureBinding,
  type SignatureCollector,
  type StopReason,
  type Usage,
  type WebCitation,
} from "../../ir/index.js";
type ToolUseBlock = Extract<Block, { type: "tool_use" }>;
import {
  isJsonArray,
  isJsonNumber,
  parseJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import type { Loss } from "../../loss.js";
import { mapModel } from "../../modelmap.js";
import { CallRegistry } from "./call-registry.js";
import {
  extractWebCitations,
  type CitationPart,
  type PendingCitationMetadata,
} from "./citations.js";
import { decodePart } from "./parts.js";
import { decodeUsage, validateCandidateFieldTypes } from "./response.js";
import type { GeminiOptions } from "./request.js";

function object(value: JsonValue | undefined, path: string): JsonObject {
  if (
    value === undefined ||
    value === null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    throw new OxaError("type-violation", `gemini: ${path} must be an object`);
  return value;
}

/** Deep-copies a JSON value so the decoder's retained citation metadata
 * cannot change when the caller mutates a fed chunk afterwards. */
function deepCopyJsonValue(
  value: JsonValue | undefined,
): JsonValue | undefined {
  if (value === undefined) return undefined;
  return deepCopyDefined(value);
}

function deepCopyDefined(value: JsonValue): JsonValue {
  if (value === null || typeof value !== "object") return value;
  if (isJsonNumber(value)) return { ...value };
  if (isJsonArray(value)) return value.map(deepCopyDefined);
  const result: Record<string, JsonValue> = {};
  for (const [key, child] of Object.entries(value))
    result[key] = deepCopyDefined(child);
  return result;
}

export interface GeminiStreamDecoderOptions extends GeminiOptions {
  /** Opts the decoder into closed-block signature binding collection. */
  readonly signatureBindings?: boolean;
  /** Opts the decoder into the non-document WebCitation companion collected
   * from retained candidate metadata at the terminal chunk (spec/18 N-GM-66). */
  readonly citations?: boolean;
}

interface GeminiStreamDecoderSnapshot {
  readonly calls: CallRegistry | undefined;
  readonly buffered: readonly ToolUseBlock[] | undefined;
  readonly skippedCalls: ReadonlySet<string> | undefined;
  readonly usedCallIds: ReadonlySet<string> | undefined;
  readonly losses: readonly Loss[] | undefined;
  readonly lossSeen: ReadonlySet<string> | undefined;
  readonly started: boolean;
  readonly terminal: boolean;
  readonly flushed: boolean;
  readonly id: string;
  readonly model: string;
  readonly nextIndex: number;
  readonly openIndex: number;
  readonly openKind: "text" | "thinking" | undefined;
  readonly usage: Usage;
  readonly pendingMetadata: readonly PendingCitationMetadata[] | undefined;
  readonly textBlockSeen: boolean;
  readonly streamTextLength: number;
}

/** Incrementally decode Gemini chunks into ordered IR events. */
export class GeminiStreamDecoder {
  readonly #options: GeminiStreamDecoderOptions;
  readonly #signatures: SignatureCollector | undefined;
  #calls = new CallRegistry();
  readonly #buffered: ToolUseBlock[] = [];
  #skippedCalls = new Set<string>();
  #usedCallIds = new Set<string>();
  readonly #losses: Loss[] = [];
  #lossSeen = new Set<string>();
  #add(...losses: readonly Loss[]): void {
    for (const loss of losses) {
      const key = `${loss.path.replace(/\[\d+\]/g, "[]")}|${loss.field}|${loss.reason}`;
      if (!this.#lossSeen.has(key)) {
        this.#lossSeen.add(key);
        this.#losses.push(loss);
      }
    }
  }
  #started = false;
  #terminal = false;
  #flushed = false;
  #id = "";
  #model = "";
  #nextIndex = 0;
  #openIndex = -1;
  #openKind: "text" | "thinking" | undefined;
  #usage: Usage = { input_tokens: 0n, output_tokens: 0n };
  #pendingMetadata: PendingCitationMetadata[] = [];
  #textBlockSeen = false;
  #streamTextParts: string[] = [];
  constructor(options: GeminiStreamDecoderOptions = {}) {
    this.#options = options;
    this.#signatures = createSignatureCollector("generate_content", options);
  }
  #error(message: string): never {
    throw new OxaError("stream-lifecycle", `gemini: ${message}`);
  }
  #close(): Event[] {
    if (this.#openKind === undefined) return [];
    this.#openKind = undefined;
    return [{ type: "content_block_stop", index: this.#openIndex }];
  }
  feedJSON(raw: string): readonly Event[] {
    return this.Feed(object(parseJson(raw), "stream chunk"));
  }
  Feed(chunk: JsonObject): readonly Event[] {
    if (this.#terminal || this.#flushed)
      this.#error("chunk after stream termination");
    // Every chunk is transactional (spec/20 §2.6): a rejected chunk commits
    // nothing and can be retried. Only successful batches feed signature
    // binding collection; a rolled-back chunk contributes nothing.
    const snapshot = this.#snapshotState();
    let events: readonly Event[];
    try {
      events = this.#feedChunk(chunk);
    } catch (error) {
      this.#restoreState(snapshot);
      throw error;
    }
    this.#signatures?.observe(events);
    return events;
  }

  #snapshotState(): GeminiStreamDecoderSnapshot {
    return {
      calls: this.#calls.size === 0 ? undefined : this.#calls.clone(),
      buffered: this.#buffered.length === 0 ? undefined : [...this.#buffered],
      skippedCalls:
        this.#skippedCalls.size === 0 ? undefined : new Set(this.#skippedCalls),
      usedCallIds:
        this.#usedCallIds.size === 0 ? undefined : new Set(this.#usedCallIds),
      losses: this.#losses.length === 0 ? undefined : [...this.#losses],
      lossSeen: this.#lossSeen.size === 0 ? undefined : new Set(this.#lossSeen),
      started: this.#started,
      terminal: this.#terminal,
      flushed: this.#flushed,
      id: this.#id,
      model: this.#model,
      nextIndex: this.#nextIndex,
      openIndex: this.#openIndex,
      openKind: this.#openKind,
      usage: this.#usage,
      pendingMetadata:
        this.#pendingMetadata.length === 0
          ? undefined
          : [...this.#pendingMetadata],
      textBlockSeen: this.#textBlockSeen,
      streamTextLength: this.#streamTextParts.length,
    };
  }
  #restoreState(state: GeminiStreamDecoderSnapshot): void {
    this.#calls = state.calls ?? new CallRegistry();
    this.#buffered.length = 0;
    if (state.buffered !== undefined) this.#buffered.push(...state.buffered);
    this.#skippedCalls.clear();
    if (state.skippedCalls !== undefined)
      for (const value of state.skippedCalls) this.#skippedCalls.add(value);
    this.#usedCallIds.clear();
    if (state.usedCallIds !== undefined)
      for (const value of state.usedCallIds) this.#usedCallIds.add(value);
    this.#losses.length = 0;
    if (state.losses !== undefined) this.#losses.push(...state.losses);
    this.#lossSeen.clear();
    if (state.lossSeen !== undefined)
      for (const value of state.lossSeen) this.#lossSeen.add(value);
    this.#started = state.started;
    this.#terminal = state.terminal;
    this.#flushed = state.flushed;
    this.#id = state.id;
    this.#model = state.model;
    this.#nextIndex = state.nextIndex;
    this.#openIndex = state.openIndex;
    this.#openKind = state.openKind;
    this.#usage = state.usage;
    this.#pendingMetadata.length = 0;
    if (state.pendingMetadata !== undefined)
      this.#pendingMetadata.push(...state.pendingMetadata);
    this.#textBlockSeen = state.textBlockSeen;
    this.#streamTextParts.length = state.streamTextLength;
  }

  #feedChunk(chunk: JsonObject): readonly Event[] {
    const id = chunk.responseId === undefined ? "" : chunk.responseId;
    const model = chunk.modelVersion === undefined ? "" : chunk.modelVersion;
    if (typeof id !== "string" || typeof model !== "string")
      this.#error("invalid stream identity");
    const mapped = mapModel(this.#options.modelMapper, model);
    if (this.#started && (id !== this.#id || mapped !== this.#model))
      this.#error("chunk identity changed");
    // Validate usage before committing stream identity or losses so a
    // rejected first chunk can be retried (spec/18 §7, spec/20 N-S-1).
    const usage =
      chunk.usageMetadata === undefined
        ? undefined
        : decodeUsage(chunk.usageMetadata);
    const events: Event[] = [];
    if (!this.#started) {
      this.#started = true;
      this.#id = id;
      this.#model = mapped;
      events.push({ type: "message_start", id, model: mapped });
    }
    if (usage !== undefined) {
      this.#usage = usage.value;
      this.#add(...usage.losses);
    }
    if (!isJsonArray(chunk.candidates) || chunk.candidates.length === 0) {
      if (chunk.promptFeedback !== undefined) {
        const feedback = object(chunk.promptFeedback, "promptFeedback");
        if (
          typeof feedback.blockReason === "string" &&
          feedback.blockReason !== ""
        ) {
          this.#add({
            path: "promptFeedback.blockReason",
            field: "blockReason",
            reason: "degraded",
            detail: "promptFeedback block reason degrades to refusal",
          });
          events.push(
            ...this.#close(),
            {
              type: "message_delta",
              stop_reason: "refusal",
              usage: this.#usage,
            },
            { type: "message_done" },
          );
          this.#terminal = true;
        }
      }
      return events;
    }
    for (let i = 1; i < chunk.candidates.length; i++)
      this.#add({
        path: `candidates[${i}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: "additional candidates are not represented",
      });
    const candidate = object(chunk.candidates[0], "candidates[0]");
    validateCandidateFieldTypes(candidate);
    if (
      this.#options.citations === true &&
      (candidate.groundingMetadata !== undefined ||
        candidate.citationMetadata !== undefined)
    ) {
      // The decoder retains metadata across chunks, so it deep-copies the
      // caller's objects: mutating a fed chunk afterwards must not change
      // the collected companion.
      this.#pendingMetadata.push({
        grounding: deepCopyJsonValue(candidate.groundingMetadata),
        citation: deepCopyJsonValue(candidate.citationMetadata),
      });
    }
    if (candidate.content !== undefined) {
      const content = object(candidate.content, "candidate.content");
      if (!isJsonArray(content.parts))
        this.#error("candidate parts must be an array");
      const parts = content.parts;
      for (let index = 0; index < parts.length; index += 1) {
        if (!(index in parts)) continue;
        const value = parts[index];
        if (
          value === undefined ||
          value === null ||
          typeof value !== "object" ||
          isJsonArray(value) ||
          isJsonNumber(value)
        ) {
          this.#error(`candidate.parts[${index}] must be an object`);
        }
        const part = value as JsonObject;
        if (part.functionCall !== undefined) {
          const partPath = `candidates[0].content.parts[${index}]`;
          const call = object(part.functionCall, "functionCall");
          const key =
            typeof call.id === "string" && call.id !== ""
              ? `id:${call.id}`
              : `name:${String(call.name ?? "")}`;
          if (
            this.#skippedCalls.has(key) ||
            call.partialArgs !== undefined ||
            call.willContinue !== undefined
          ) {
            if (!this.#skippedCalls.has(key)) {
              this.#skippedCalls.add(key);
              this.#losses.push({
                path: partPath,
                field: "functionCall",
                reason: "unsupported-semantic",
                detail: "streamed function call arguments are not supported",
              });
            }
            continue;
          }
          const decoded = decodePart(
            part,
            {
              contentIndex: 0,
              partIndex: index,
              path: partPath,
            },
            this.#calls,
            "model",
            true,
          );
          if (decoded.value?.type !== "tool_use")
            this.#error("invalid function call");
          let block = decoded.value;
          if (typeof call.id !== "string" || call.id === "") {
            for (let suffix = 1; this.#usedCallIds.has(block.id); suffix++)
              block = { ...block, id: `gemini_call_${suffix}_${index}` };
          } else if (this.#usedCallIds.has(block.id)) {
            this.#error("duplicate function call id");
          }
          this.#usedCallIds.add(block.id);
          this.#buffered.push(block);
          this.#add(...decoded.losses);
          continue;
        }
        if (
          part.toolCall !== undefined ||
          part.toolResponse !== undefined ||
          part.executableCode !== undefined ||
          part.codeExecutionResult !== undefined
        ) {
          this.#add({
            path: `candidates[0].content.parts[${index}]`,
            field: "type",
            reason: "unsupported-semantic",
            detail: "Gemini server tool history has no IR equivalent",
          });
          continue;
        }
        if (part.inlineData !== undefined || part.fileData !== undefined) {
          this.#add({
            path: `candidates[0].content.parts[${index}]`,
            field: "type",
            reason: "unsupported-semantic",
            detail: "Gemini part has no supported IR representation",
          });
          continue;
        }
        const text = part.text;
        if (text === undefined)
          this.#error(
            `candidates[0].content.parts[${index}] carries no content`,
          );
        if (
          typeof text !== "string" ||
          (part.thoughtSignature !== undefined &&
            part.thoughtSignature !== null &&
            typeof part.thoughtSignature !== "string")
        )
          this.#error("invalid text part");
        const kind = part.thought === true ? "thinking" : "text";
        if (text === "" && !part.thoughtSignature) continue;
        if (text === "" && part.thoughtSignature && this.#openKind !== kind) {
          this.#add({
            path: `candidates[0].content.parts[${index}]`,
            field: "thoughtSignature",
            reason: "unsupported-semantic",
            detail: "stream part signature has no open block",
          });
          continue;
        }
        if (this.#openKind !== kind) {
          events.push(...this.#close());
          this.#openIndex = this.#nextIndex++;
          this.#openKind = kind;
          if (kind === "text") this.#textBlockSeen = true;
          events.push({
            type: "content_block_start",
            index: this.#openIndex,
            block:
              kind === "thinking"
                ? { type: "thinking", thinking: "" }
                : { type: "text", text: "" },
          });
        }
        if (text !== "") {
          events.push({
            type: "content_block_delta",
            index: this.#openIndex,
            delta:
              kind === "thinking"
                ? { type: "thinking_delta", text }
                : { type: "text_delta", text },
          });
          if (kind === "text" && this.#options.citations === true)
            this.#streamTextParts.push(text);
        }
        if (
          typeof part.thoughtSignature === "string" &&
          part.thoughtSignature !== ""
        ) {
          events.push({
            type: "content_block_delta",
            index: this.#openIndex,
            delta: {
              type: "signature_delta",
              signature: part.thoughtSignature,
            },
          });
          events.push(...this.#close());
        }
      }
    }
    if (candidate.finishReason !== undefined && candidate.finishReason !== "") {
      if (typeof candidate.finishReason !== "string")
        this.#error("invalid finish reason");
      const reason = candidate.finishReason;
      let stop: StopReason;
      if (reason === "STOP")
        stop = this.#buffered.length ? "tool_use" : "end_turn";
      else if (reason === "MAX_TOKENS") stop = "max_tokens";
      else if (
        [
          "SAFETY",
          "RECITATION",
          "LANGUAGE",
          "BLOCKLIST",
          "PROHIBITED_CONTENT",
          "SPII",
          "ESCALATION",
          "PUP_LIMITED_DISABLED",
        ].includes(reason) ||
        reason.startsWith("IMAGE_")
      ) {
        stop = "refusal";
        this.#add({
          path: "candidates[0].finishReason",
          field: "finishReason",
          reason: "degraded",
          detail: `filtered finish reason ${reason} has no IR equivalent`,
        });
      } else {
        stop = "other";
        this.#add({
          path: "candidates[0].finishReason",
          field: "finishReason",
          reason: "unmapped-value",
          detail: `unmapped finish reason ${reason}`,
        });
      }
      let citations: WebCitation[] = [];
      if (this.#options.citations === true) {
        const parts: CitationPart[] = [];
        if (
          this.#textBlockSeen &&
          this.#nextIndex === 1 &&
          this.#buffered.length === 0
        ) {
          parts.push({
            blockIndex: 0,
            text: this.#streamTextParts.join(""),
            isText: true,
          });
        }
        const extracted = extractWebCitations(this.#pendingMetadata, parts);
        this.#add(...extracted.losses);
        citations = [...extracted.citations];
      }
      events.push(...this.#close());
      for (const block of this.#buffered) {
        const index = this.#nextIndex++;
        events.push({ type: "content_block_start", index, block });
        if (block.input !== "{}" && block.input !== "")
          events.push({
            type: "content_block_delta",
            index,
            delta: { type: "input_json_delta", partial_json: block.input },
          });
        events.push({ type: "content_block_stop", index });
      }
      events.push(
        {
          type: "message_delta",
          stop_reason: stop,
          usage: this.#usage,
          ...(citations.length ? { citations } : {}),
        },
        { type: "message_done" },
      );
      this.#terminal = true;
    }
    return events;
  }
  Flush(): readonly Event[] {
    if (this.#flushed || !this.#terminal)
      this.#error("stream ended without terminal or was already flushed");
    this.#flushed = true;
    return [];
  }
  Losses(): readonly Loss[] {
    return [...this.#losses];
  }
  SignatureBindings(): readonly SignatureBinding[] {
    return this.#signatures?.bindings() ?? [];
  }
}
