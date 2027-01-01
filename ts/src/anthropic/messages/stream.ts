import { OxaError } from "../../error.js";
import {
  classifyToolCalls,
  createSignatureCollector,
  encodeUsageInteger,
  parseUsageInteger,
  phaseOmissions,
  thinkingKindOmissions,
  cacheWriteUsageOmissions,
  validateBlockStandardFields,
  terminalNotEncodableLoss,
  validateTerminal,
  validateUsage,
  ENCRYPTED_CONTENT_LOSS_DETAIL,
  COMPACTION_ITEM_LOSS_DETAIL,
  WEB_SEARCH_HISTORY_LOSS_DETAIL,
  type Event,
  type SignatureBinding,
  type SignatureCollector,
  type SignatureOrigin,
  type StopReason,
  type Resumption,
  type Terminal,
  type TextCitation,
  type Usage,
} from "../../ir/index.js";
import { RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL } from "../../ir/native.js";
import {
  isJsonArray,
  isJsonNumber,
  jsonText,
  parseJson,
  stringifyJson,
  type JsonObject,
  type JsonText,
  type JsonValue,
} from "../../json/index.js";
import type { ConversionResult, Loss } from "../../loss.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";
import {
  auditWire,
  droppedUnits,
  mergeWireLosses,
  parseWireEvent,
} from "../../json/wire-audit.js";
import { ANTHROPIC_STREAM_EVENT } from "./audit.js";
import { decodeAnthropicTextCitations } from "./nonstream.js";
import type { AnthropicStreamEvent } from "./types.js";

export interface AnthropicStreamDecoderOptions {
  readonly modelMapper?: ModelMapper;
  /** Opts the decoder into closed-block signature binding collection. */
  readonly signatureBindings?: boolean;
  readonly expectedSignatureOrigin?: SignatureOrigin;
}

const NO_LOSSES: readonly Loss[] = [];
const NO_STRINGS: readonly string[] = [];

/** Incrementally converts Anthropic Messages event objects to IR events. */
export class AnthropicStreamDecoder {
  readonly #modelMapper: ModelMapper | undefined;
  readonly #signatures: SignatureCollector | undefined;
  #losses: Loss[] = [];
  #started = false;
  #stopped = false;
  #flushed = false;
  #nextNativeIndex = 0;
  #nextIrIndex = 0;
  #openNativeIndex: number | undefined;
  #openIrIndex = 0;
  #openKind:
    | "text"
    | "thinking"
    | "redacted_thinking"
    | "tool"
    | "skipped"
    | undefined;
  #thinkingStartSignature: string | undefined;
  #thinkingSignatureDeltaSeen = false;
  #toolId = "";
  #toolName = "";
  #toolStartInput = "";
  #toolFragments: string[] = [];
  #messageDeltaSeen = false;
  #stopReason: StopReason = "other";
  #stopSequence: string | undefined;
  #usage: Usage = { input_tokens: 0n, output_tokens: 0n };
  #resumption: Resumption | undefined;

  constructor(options: AnthropicStreamDecoderOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#signatures = createSignatureCollector("anthropic", options);
  }

  Feed(event: AnthropicStreamEvent): readonly Event[] {
    const before = this.#losses.length;
    const events = this.#feed(event);
    const added =
      this.#losses.length === before ? NO_LOSSES : this.#losses.slice(before);
    const audit = auditWire(
      event,
      ANTHROPIC_STREAM_EVENT,
      added.length === 0 ? NO_STRINGS : droppedUnits(added),
      undefined,
      added.length > 0,
    );
    const produced =
      added.length === 0 && audit.losses.length === 0
        ? NO_LOSSES
        : mergeWireLosses(added, audit);
    this.#losses.length = before;
    for (const loss of produced) this.#losses.push(loss);
    this.#signatures?.observe(events);
    return events;
  }

  feedJSON(raw: string): readonly Event[] {
    return this.Feed(
      parseWireEvent(raw, ANTHROPIC_STREAM_EVENT) as AnthropicStreamEvent,
    );
  }

  #feed(event: AnthropicStreamEvent): readonly Event[] {
    if (this.#flushed) this.#lifecycle("event fed after stream flush");
    if (this.#stopped) this.#lifecycle("event fed after message_stop");
    switch (event.type) {
      case "message_start":
        return this.#messageStart(event);
      case "content_block_start":
        return this.#blockStart(event);
      case "content_block_delta":
        return this.#blockDelta(event);
      case "content_block_stop":
        return this.#blockStop(event);
      case "message_delta":
        return this.#messageDelta(event);
      case "message_stop":
        return this.#messageStop();
      default:
        this.#losses.push({
          path: "type",
          field: "type",
          reason: "unsupported-semantic",
          detail: `Anthropic stream event type ${JSON.stringify(event.type)} is not decoded in this milestone`,
        });
        return [];
    }
  }

  Flush(): readonly Event[] {
    if (this.#flushed) this.#lifecycle("stream flushed twice");
    if (!this.#stopped) this.#lifecycle("stream ended without message_stop");
    this.#flushed = true;
    return [];
  }

  Losses(): readonly Loss[] {
    return [...this.#losses];
  }

  SignatureBindings(): readonly SignatureBinding[] {
    return this.#signatures?.bindings() ?? [];
  }

  #messageStart(event: AnthropicStreamEvent): readonly Event[] {
    if (this.#started) this.#lifecycle("duplicate message_start");
    if (event.message === undefined)
      this.#lifecycle("message_start without message");
    this.#started = true;
    return [
      {
        type: "message_start",
        id: event.message.id,
        model: mapModel(this.#modelMapper, event.message.model),
      },
    ];
  }

  #blockStart(event: AnthropicStreamEvent): readonly Event[] {
    this.#requireStarted(event.type);
    if (this.#messageDeltaSeen)
      this.#lifecycle("content_block_start after message_delta");
    if (event.content_block === undefined)
      this.#lifecycle("content_block_start without content_block");
    if (this.#openKind !== undefined)
      this.#lifecycle("content_block_start with a block still open");
    const nativeIndex = this.#index(event);
    if (nativeIndex !== this.#nextNativeIndex)
      this.#lifecycle(
        `content_block_start index ${nativeIndex}, want ${this.#nextNativeIndex}`,
      );
    this.#nextNativeIndex += 1;
    this.#openNativeIndex = nativeIndex;
    const block = event.content_block;
    if (block.type === "tool_use") {
      if (block.id === undefined || block.id === "")
        this.#lifecycle(
          `content_block_start[${nativeIndex}].content_block.id is required`,
        );
      if (block.name === undefined || block.name === "")
        this.#lifecycle(
          `content_block_start[${nativeIndex}].content_block.name is required`,
        );
      this.#openKind = "tool";
      this.#openIrIndex = this.#nextIrIndex++;
      this.#toolId = block.id;
      this.#toolName = block.name;
      this.#toolStartInput = this.#inputText(block.input);
      this.#toolFragments = [];
      return [];
    }
    if (block.type === "thinking") {
      const rawSignature: unknown = block.signature;
      if (
        rawSignature !== undefined &&
        rawSignature !== null &&
        typeof rawSignature !== "string"
      )
        this.#lifecycle(
          `content_block_start[${nativeIndex}].content_block.signature must be a string`,
        );
      const signature =
        typeof rawSignature === "string" ? rawSignature : undefined;
      this.#openKind = "thinking";
      this.#openIrIndex = this.#nextIrIndex++;
      this.#thinkingStartSignature = signature;
      this.#thinkingSignatureDeltaSeen = false;
      return [
        {
          type: "content_block_start",
          index: this.#openIrIndex,
          block: {
            type: "thinking",
            thinking: block.thinking ?? "",
            ...(signature === undefined ? {} : { signature }),
          },
        },
      ];
    }
    if (block.type === "redacted_thinking") {
      if (block.data === undefined || typeof block.data !== "string") {
        this.#lifecycle(
          `content_block_start[${nativeIndex}].content_block.data is required`,
        );
      }
      this.#openKind = "redacted_thinking";
      this.#openIrIndex = this.#nextIrIndex++;
      return [
        {
          type: "content_block_start",
          index: this.#openIrIndex,
          block: {
            type: "redacted_thinking",
            data: block.data,
          },
        },
      ];
    }
    if (block.type !== "text") {
      this.#openKind = "skipped";
      this.#losses.push({
        path: `content_block_start[${nativeIndex}].content_block.type`,
        field: "content_block.type",
        reason: "unsupported-semantic",
        detail: `Anthropic streaming block type ${JSON.stringify(block.type)} is not decodable in M7; the index is skipped`,
      });
      return [];
    }
    this.#openKind = "text";
    this.#openIrIndex = this.#nextIrIndex++;
    let cites: TextCitation[] | undefined;
    if (block.citations !== undefined) {
      const rawCites = decodeAnthropicTextCitations(
        block.citations as readonly JsonValue[],
        `content_block_start[${nativeIndex}].content_block.citations`,
        this.#losses,
        false,
      );
      if (rawCites && rawCites.length > 0) {
        cites = rawCites;
      }
    }
    return [
      {
        type: "content_block_start",
        index: this.#openIrIndex,
        block: {
          type: "text",
          text: block.text ?? "",
          ...(cites ? { citations: cites } : {}),
        },
      },
    ];
  }

  #blockDelta(event: AnthropicStreamEvent): readonly Event[] {
    this.#requireStarted(event.type);
    const nativeIndex = this.#index(event);
    if (event.delta === undefined)
      this.#lifecycle("content_block_delta without delta");
    if (this.#openKind === undefined || nativeIndex !== this.#openNativeIndex)
      this.#lifecycle(
        `content_block_delta index ${nativeIndex} does not match the open block`,
      );
    if (this.#openKind === "skipped") return [];
    if (this.#openKind === "redacted_thinking") {
      this.#lifecycle("content_block_delta on redacted_thinking block");
    }
    if (this.#openKind === "thinking") {
      if (event.delta.type === "thinking_delta") {
        if (this.#thinkingSignatureDeltaSeen)
          this.#lifecycle("thinking_delta after signature_delta");
        if (event.delta.thinking === undefined)
          this.#lifecycle("thinking_delta without thinking");
        return [
          {
            type: "content_block_delta",
            index: this.#openIrIndex,
            delta: { type: "thinking_delta", text: event.delta.thinking },
          },
        ];
      }
      if (event.delta.type === "signature_delta") {
        if (this.#thinkingSignatureDeltaSeen)
          this.#lifecycle("duplicate signature_delta");
        const rawSignature: unknown = event.delta.signature;
        if (
          rawSignature === undefined ||
          rawSignature === null ||
          typeof rawSignature !== "string"
        )
          this.#lifecycle("signature_delta without signature");
        this.#thinkingSignatureDeltaSeen = true;
        this.#thinkingStartSignature = undefined;
        return [
          {
            type: "content_block_delta",
            index: this.#openIrIndex,
            delta: {
              type: "signature_delta",
              signature: rawSignature,
            },
          },
        ];
      }
      this.#unknownDelta(nativeIndex, event.delta.type);
      return [];
    }
    if (this.#openKind === "tool") {
      if (event.delta.type === "text_delta")
        this.#lifecycle("text_delta on tool_use block");
      if (event.delta.type === "input_json_delta") {
        if (event.delta.partial_json === undefined)
          this.#lifecycle("input_json_delta without partial_json");
        this.#toolFragments.push(event.delta.partial_json);
        return [];
      }
      this.#unknownDelta(nativeIndex, event.delta.type);
      return [];
    }
    if (event.delta.type === "input_json_delta")
      this.#lifecycle("input_json_delta on non-tool block");
    if (event.delta.type === "text_delta") {
      if (event.delta.text === undefined)
        this.#lifecycle("text_delta without text");
      return [
        {
          type: "content_block_delta",
          index: this.#openIrIndex,
          delta: { type: "text_delta", text: event.delta.text },
        },
      ];
    }
    if (event.delta.type === "citations_delta") {
      if (event.delta.citation === undefined) {
        this.#lifecycle("citations_delta without citation");
      }
      const rawCites = decodeAnthropicTextCitations(
        [event.delta.citation as JsonValue],
        `content_block_delta[${nativeIndex}].delta.citation`,
        this.#losses,
        false,
      );
      if (rawCites && rawCites.length > 0) {
        return [
          {
            type: "content_block_delta",
            index: this.#openIrIndex,
            delta: {
              type: "citation_delta",
              citation: rawCites[0]!,
            },
          },
        ];
      }
      return [];
    }
    this.#unknownDelta(nativeIndex, event.delta.type);
    return [];
  }

  #blockStop(event: AnthropicStreamEvent): readonly Event[] {
    this.#requireStarted(event.type);
    const nativeIndex = this.#index(event);
    if (this.#openKind === undefined || nativeIndex !== this.#openNativeIndex)
      this.#lifecycle(
        `content_block_stop index ${nativeIndex} does not match the open block`,
      );
    if (this.#openKind === "skipped") {
      this.#clearBlock();
      return [];
    }
    if (
      this.#openKind === "thinking" ||
      this.#openKind === "redacted_thinking"
    ) {
      const index = this.#openIrIndex;
      this.#clearBlock();
      return [{ type: "content_block_stop", index }];
    }
    if (this.#openKind === "text") {
      const index = this.#openIrIndex;
      this.#clearBlock();
      return [{ type: "content_block_stop", index }];
    }
    const fragments =
      this.#toolFragments.length === 0
        ? [this.#toolStartInput]
        : [...this.#toolFragments];
    const rawJoined = fragments.join("");
    let customInput: string | undefined;
    try {
      const parsed = JSON.parse(rawJoined);
      if (
        typeof parsed === "object" &&
        parsed !== null &&
        !Array.isArray(parsed)
      ) {
        const keys = Object.keys(parsed);
        if (
          keys.length === 1 &&
          keys[0] === "input" &&
          typeof parsed.input === "string"
        ) {
          customInput = parsed.input;
        }
      }
    } catch {}

    const index = this.#openIrIndex;
    const id = this.#toolId;
    const name = this.#toolName;
    this.#clearBlock();
    if (customInput !== undefined) {
      return [
        {
          type: "content_block_start",
          index,
          block: { type: "custom_tool_use", id, name, input: customInput },
        },
        {
          type: "content_block_delta",
          index,
          delta: {
            type: "custom_tool_input_delta",
            text: customInput,
          },
        },
        { type: "content_block_stop", index },
      ];
    }
    const input = jsonText(rawJoined);
    return [
      {
        type: "content_block_start",
        index,
        block: { type: "tool_use", id, name, input },
      },
      ...fragments.map((partial_json) => ({
        type: "content_block_delta" as const,
        index,
        delta: {
          type: "input_json_delta" as const,
          partial_json: jsonText(partial_json),
        },
      })),
      { type: "content_block_stop", index },
    ];
  }

  #messageDelta(event: AnthropicStreamEvent): readonly Event[] {
    this.#requireStarted(event.type);
    if (this.#openKind !== undefined)
      this.#lifecycle("message_delta with a block still open");
    if (this.#messageDeltaSeen) this.#lifecycle("duplicate message_delta");
    if (event.delta === undefined)
      this.#lifecycle("message_delta without delta");
    const nativeStop = event.delta.stop_reason;
    if (nativeStop === undefined || nativeStop === "")
      this.#lifecycle("message_delta without stop_reason");
    this.#stopReason = this.#decodeStopReason(nativeStop);
    this.#stopSequence =
      this.#stopReason === "stop_sequence" &&
      typeof event.delta.stop_sequence === "string" &&
      event.delta.stop_sequence !== ""
        ? event.delta.stop_sequence
        : undefined;
    const stopDetails = event.delta.stop_details;
    if (stopDetails !== undefined && stopDetails !== null) {
      if (typeof stopDetails !== "object" || Array.isArray(stopDetails)) {
        throw new OxaError(
          "invalid-input",
          "anthropic: delta.stop_details must be an object",
        );
      }
      if ("resumption" in stopDetails && stopDetails.resumption !== undefined) {
        const raw = stopDetails.resumption;
        if (raw === null || typeof raw !== "object" || Array.isArray(raw)) {
          throw new OxaError(
            "invalid-input",
            "anthropic: delta.stop_details.resumption must be an object",
          );
        }
        const r = raw as Record<string, JsonValue>;
        if (typeof r.type !== "string" || r.type.length === 0) {
          throw new OxaError(
            "invalid-input",
            "anthropic: delta.stop_details.resumption.type must be a non-empty string",
          );
        }
        if (
          "token" in r &&
          r.token !== undefined &&
          r.token !== null &&
          typeof r.token !== "string"
        ) {
          throw new OxaError(
            "invalid-input",
            "anthropic: delta.stop_details.resumption.token must be a string or null",
          );
        }
        if (
          r.type !== "available" &&
          r.type !== "unavailable" &&
          r.type !== "available_on_other_model"
        ) {
          this.#losses.push({
            path: "delta.stop_details.resumption.type",
            field: "type",
            reason: "unmapped-value",
            detail: RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL,
          });
        }
        this.#resumption = {
          type: r.type,
          ...(typeof r.token === "string" ? { token: r.token } : {}),
        };
      } else {
        this.#losses.push({
          path: "delta.stop_details",
          field: "stop_details",
          reason: "unmapped-field",
          detail:
            "stop_details is not mapped on the streaming path without a resumption object",
        });
      }
    }
    this.#usage = this.#decodeUsage(event);
    this.#messageDeltaSeen = true;
    return [];
  }

  #messageStop(): readonly Event[] {
    this.#requireStarted("message_stop");
    if (this.#openKind !== undefined)
      this.#lifecycle("message_stop with a block still open");
    if (!this.#messageDeltaSeen)
      this.#lifecycle("message_stop without a preceding message_delta");
    this.#stopped = true;
    return [
      {
        type: "message_delta",
        stop_reason: this.#stopReason,
        ...(this.#stopReason === "stop_sequence" &&
        this.#stopSequence !== undefined
          ? { stop_sequence: this.#stopSequence }
          : {}),
        usage: this.#usage,
        ...(this.#resumption === undefined
          ? {}
          : { resumption: this.#resumption }),
      },
      { type: "message_done" },
    ];
  }

  #decodeStopReason(native: string): StopReason {
    if (
      native === "end_turn" ||
      native === "max_tokens" ||
      native === "stop_sequence" ||
      native === "tool_use" ||
      native === "refusal"
    )
      return native;
    this.#losses.push({
      path: "stop_reason",
      field: "stop_reason",
      reason: "unmapped-value",
      detail: `Anthropic stop_reason ${JSON.stringify(native)} maps to other`,
    });
    return "other";
  }

  #decodeUsage(event: AnthropicStreamEvent): Usage {
    if (event.usage === undefined)
      this.#lifecycle("message_delta without usage");
    const usage: Usage = {
      input_tokens: parseUsageInteger(
        event.usage.input_tokens,
        "usage.input_tokens",
      ),
      output_tokens: parseUsageInteger(
        event.usage.output_tokens,
        "usage.output_tokens",
      ),
      ...(event.usage.cache_read_input_tokens === undefined
        ? {}
        : {
            cache_read_input_tokens: parseUsageInteger(
              event.usage.cache_read_input_tokens,
              "usage.cache_read_input_tokens",
            ),
          }),
      ...(event.usage.cache_creation_input_tokens === undefined
        ? {}
        : {
            cache_creation_input_tokens: parseUsageInteger(
              event.usage.cache_creation_input_tokens,
              "usage.cache_creation_input_tokens",
            ),
          }),
    };
    validateUsage(usage);
    return usage;
  }

  #inputText(input: JsonText | JsonObject | undefined): string {
    if (typeof input === "string") return input;
    if (
      input !== undefined &&
      input !== null &&
      typeof input === "object" &&
      !isJsonArray(input) &&
      !isJsonNumber(input)
    )
      return stringifyJson(input);
    this.#lifecycle("tool_use input must be an object or opaque JSON text");
  }

  #unknownDelta(index: number, type: string | undefined): void {
    this.#losses.push({
      path: `content_block_delta[${index}].delta.type`,
      field: "delta.type",
      reason: "unsupported-semantic",
      detail: `Anthropic delta type ${JSON.stringify(type)} has no IR equivalent`,
    });
  }

  #clearBlock(): void {
    this.#openNativeIndex = undefined;
    this.#openKind = undefined;
    this.#thinkingStartSignature = undefined;
    this.#thinkingSignatureDeltaSeen = false;
    this.#toolId = "";
    this.#toolName = "";
    this.#toolStartInput = "";
    this.#toolFragments = [];
  }

  #requireStarted(eventType: string): void {
    if (!this.#started) this.#lifecycle(`${eventType} before message_start`);
  }

  #index(event: AnthropicStreamEvent): number {
    if (
      event.index === undefined ||
      !Number.isInteger(event.index) ||
      event.index < 0
    )
      this.#lifecycle(`${event.type} without a valid index`);
    return event.index;
  }

  #lifecycle(message: string): never {
    throw new OxaError("stream-lifecycle", `anthropic: ${message}`);
  }
}

export interface AnthropicStreamEncoderOptions {
  readonly modelMapper?: ModelMapper;
  /** Enables the non-document terminal companion on message_delta input. */
  readonly terminalFacts?: boolean;
}

type EncoderBlock =
  | {
      readonly kind: "text";
      readonly index: number;
      readonly irIndex: number;
      citationLossSeen?: boolean;
    }
  | {
      readonly kind: "redacted_thinking";
      readonly index: number;
      readonly irIndex: number;
    }
  | {
      readonly kind: "custom";
      readonly index: number;
      readonly irIndex: number;
      readonly blockType:
        | "custom_tool_result"
        | "apply_patch_tool_use"
        | "apply_patch_tool_result"
        | "web_search_call"
        | "encrypted_content"
        | "compaction_item"
        | "server_tool_use"
        | "web_search_tool_result";
    }
  | {
      readonly kind: "thinking";
      readonly index: number;
      readonly irIndex: number;
      thinking: string;
      signature: string | undefined;
      sawThinkingDelta: boolean;
      sawSignatureDelta: boolean;
    }
  | {
      readonly kind: "tool";
      readonly index: number;
      readonly irIndex: number;
      readonly input: string;
      readonly fragments: string[];
    }
  | {
      readonly kind: "custom_tool";
      readonly index: number;
      readonly irIndex: number;
      readonly input: string;
      readonly fragments: string[];
    };

/** Incrementally converts IR events to typed Anthropic streaming events. */
export class AnthropicStreamEncoder {
  readonly #modelMapper: ModelMapper | undefined;
  #started = false;
  #messageDeltaSeen = false;
  #done = false;
  #nextIndex = 0;
  #skippedBlocks = 0;
  #toolSeen = false;
  #openBlock: EncoderBlock | undefined;
  #eventOrdinal = 0;
  #partSignatureLossSeen = false;
  #partSignatureDeltaSeen = false;
  #terminalFacts = false;
  #terminalRefused = false;
  #callBlocksSeen = false;

  constructor(options: AnthropicStreamEncoderOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#terminalFacts = options.terminalFacts === true;
  }

  Apply(event: Event): ConversionResult<readonly AnthropicStreamEvent[]> {
    if (this.#terminalRefused && event.type !== "message_done")
      this.#lifecycle("event after a refused terminal");
    if (this.#done) this.#lifecycle("event applied after message_done");
    const ordinal = this.#eventOrdinal++;
    switch (event.type) {
      case "message_start":
        if (this.#started) this.#lifecycle("duplicate message_start");
        this.#started = true;
        return this.#result([
          {
            type: "message_start",
            message: {
              id: event.id,
              type: "message",
              role: "assistant",
              model: mapModel(this.#modelMapper, event.model),
              content: [],
              stop_reason: null,
              usage: { input_tokens: 0n, output_tokens: 0n },
            },
          },
        ]);
      case "content_block_start": {
        const result = this.#blockStart(event, ordinal);
        if (classifyToolCalls([event.block]).any) this.#callBlocksSeen = true;
        this.#partSignatureDeltaSeen = false;
        const hasSignature =
          (event.block.type === "text" || event.block.type === "tool_use") &&
          event.block.signature !== undefined;
        this.#partSignatureLossSeen = hasSignature;
        return hasSignature
          ? {
              value: result.value,
              losses: [
                ...result.losses,
                {
                  path: `events[${ordinal}].block`,
                  field: "signature",
                  reason: "unmapped-field",
                },
              ],
            }
          : result;
      }
      case "content_block_delta": {
        if (
          this.#openBlock !== undefined &&
          event.index === this.#openBlock.irIndex &&
          (this.#openBlock.kind === "text" || this.#openBlock.kind === "tool")
        ) {
          if (event.delta.type === "signature_delta") {
            if (this.#partSignatureDeltaSeen)
              this.#lifecycle("duplicate signature_delta");
            this.#partSignatureDeltaSeen = true;
            if (this.#partSignatureLossSeen) return this.#result([]);
            this.#partSignatureLossSeen = true;
            return {
              value: [],
              losses: [
                {
                  path: `events[${ordinal}].delta`,
                  field: "signature",
                  reason: "unmapped-field",
                },
              ],
            };
          }
          if (this.#partSignatureDeltaSeen)
            this.#lifecycle("content delta after signature_delta");
        }
        return this.#blockDelta(event);
      }
      case "content_block_stop":
        return this.#blockStop(event.index);
      case "message_delta":
        try {
          return this.#messageDelta(event);
        } catch (error) {
          this.#eventOrdinal--;
          throw error;
        }
      case "message_done":
        if (!this.#messageDeltaSeen)
          this.#lifecycle("message_done out of grammar order");
        this.#done = true;
        if (this.#terminalRefused) return this.#result([]);
        return this.#result([{ type: "message_stop" }]);
    }
  }

  #blockStart(
    event: Extract<Event, { type: "content_block_start" }>,
    ordinal: number,
  ): ConversionResult<readonly AnthropicStreamEvent[]> {
    if (
      !this.#started ||
      this.#messageDeltaSeen ||
      this.#openBlock !== undefined
    )
      this.#lifecycle("content_block_start out of grammar order");
    if (event.index !== this.#nextIndex)
      this.#lifecycle(
        `content_block_start index ${event.index}, want ${this.#nextIndex}`,
      );
    validateBlockStandardFields(event.block, `events[${ordinal}].block`);
    const nativeIndex = event.index - this.#skippedBlocks;
    this.#nextIndex += 1;
    if (event.block.type === "text") {
      let citationLossSeen = false;
      let cites: JsonValue[] | undefined;
      const losses: Loss[] = [
        ...phaseOmissions(`events[${ordinal}].block.phase`, event.block.phase),
      ];
      if (event.block.citations && event.block.citations.length > 0) {
        let hasOpenAI = false;
        const validAnthropic: JsonValue[] = [];
        for (const c of event.block.citations) {
          if (c.source === "openai") {
            hasOpenAI = true;
          } else if (c.source === "anthropic") {
            validAnthropic.push(JSON.parse(c.value));
          }
        }
        if (hasOpenAI) {
          citationLossSeen = true;
          losses.push({
            path: `content[${event.index}].citations`,
            field: "citations",
            reason: "unsupported-semantic",
            detail:
              "openai text annotations; the target face cannot preserve source locations and replay metadata",
          });
        }
        if (validAnthropic.length > 0) {
          cites = validAnthropic;
        }
      }
      this.#openBlock = {
        kind: "text",
        index: nativeIndex,
        irIndex: event.index,
        citationLossSeen,
      };
      return this.#result(
        [
          {
            type: "content_block_start",
            index: nativeIndex,
            content_block: {
              type: "text",
              ...(event.block.text === "" ? {} : { text: event.block.text }),
              ...(cites ? { citations: cites } : {}),
            },
          },
        ],
        losses,
      );
    }
    if (event.block.type === "thinking") {
      const hasInitialText = event.block.thinking !== "";
      this.#openBlock = {
        kind: "thinking",
        index: nativeIndex,
        irIndex: event.index,
        thinking: event.block.thinking,
        signature: event.block.signature,
        sawThinkingDelta: hasInitialText,
        sawSignatureDelta: false,
      };
      const events: AnthropicStreamEvent[] = [
        {
          type: "content_block_start",
          index: nativeIndex,
          content_block: { type: "thinking" },
        },
      ];
      if (hasInitialText)
        events.push({
          type: "content_block_delta",
          index: nativeIndex,
          delta: {
            type: "thinking_delta",
            thinking: event.block.thinking,
          },
        });
      return this.#result(
        events,
        thinkingKindOmissions(
          `events[${ordinal}].block.kind`,
          event.block.kind,
        ),
      );
    }
    if (event.block.type === "redacted_thinking") {
      this.#openBlock = {
        kind: "redacted_thinking",
        index: nativeIndex,
        irIndex: event.index,
      };
      return this.#result([
        {
          type: "content_block_start",
          index: nativeIndex,
          content_block: {
            type: "redacted_thinking",
            data: event.block.data,
          },
        },
      ]);
    }
    if (event.block.type === "tool_use") {
      if (event.block.id === "" || event.block.name === "")
        this.#lifecycle("tool_use requires nonempty id and name");
      if (typeof event.block.input !== "string")
        this.#lifecycle("tool_use input must be opaque JSON text");
      this.#toolSeen = true;
      this.#openBlock = {
        kind: "tool",
        index: nativeIndex,
        irIndex: event.index,
        input: event.block.input,
        fragments: [],
      };
      return this.#result([
        {
          type: "content_block_start",
          index: nativeIndex,
          content_block: {
            type: "tool_use",
            id: event.block.id,
            name: event.block.name,
            input: {},
          },
        },
      ]);
    }
    if (event.block.type === "custom_tool_use") {
      if (event.block.id === "" || event.block.name === "")
        this.#lifecycle("custom_tool_use requires nonempty id and name");
      this.#toolSeen = true;
      this.#openBlock = {
        kind: "custom_tool",
        index: nativeIndex,
        irIndex: event.index,
        input: event.block.input,
        fragments: [],
      };
      return this.#result([
        {
          type: "content_block_start",
          index: nativeIndex,
          content_block: {
            type: "tool_use",
            id: event.block.id,
            name: event.block.name,
            input: {},
          },
        },
      ]);
    }
    if (
      event.block.type === "custom_tool_result" ||
      event.block.type === "apply_patch_tool_use" ||
      event.block.type === "apply_patch_tool_result" ||
      event.block.type === "web_search_call" ||
      event.block.type === "encrypted_content" ||
      event.block.type === "compaction_item" ||
      event.block.type === "server_tool_use" ||
      event.block.type === "web_search_tool_result"
    ) {
      if (
        event.block.type === "custom_tool_result" &&
        event.block.tool_use_id === ""
      )
        this.#lifecycle("custom_tool_result requires nonempty tool_use_id");
      this.#skippedBlocks++;
      this.#openBlock = {
        kind: "custom",
        index: nativeIndex,
        irIndex: event.index,
        blockType: event.block.type,
      };
      const detail =
        event.block.type === "encrypted_content"
          ? ENCRYPTED_CONTENT_LOSS_DETAIL
          : event.block.type === "compaction_item"
            ? COMPACTION_ITEM_LOSS_DETAIL
            : event.block.type === "server_tool_use" ||
                event.block.type === "web_search_tool_result"
              ? WEB_SEARCH_HISTORY_LOSS_DETAIL
              : undefined;
      return {
        value: [],
        losses: [
          {
            path: `events[${event.index}].block`,
            field: "type",
            reason: "unsupported-semantic",
            ...(detail !== undefined ? { detail } : {}),
          },
        ],
      };
    }
    this.#lifecycle(`unsupported content block ${event.block.type}`);
  }

  #blockDelta(
    event: Extract<Event, { type: "content_block_delta" }>,
  ): ConversionResult<readonly AnthropicStreamEvent[]> {
    if (
      this.#openBlock === undefined ||
      event.index !== this.#openBlock.irIndex
    )
      this.#lifecycle("content_block_delta out of grammar order");
    if (this.#openBlock.kind === "custom") {
      this.#lifecycle("delta does not match skipped custom block");
    }
    if (this.#openBlock.kind === "redacted_thinking") {
      this.#lifecycle("redacted_thinking block received unexpected delta");
    }
    if (this.#openBlock.kind === "custom_tool") {
      if (event.delta.type !== "custom_tool_input_delta")
        this.#lifecycle("custom tool block received non-custom-input delta");
      this.#openBlock.fragments.push(event.delta.text);
      return this.#result([]);
    }
    if (this.#openBlock.kind === "text") {
      if (event.delta.type === "text_delta") {
        return this.#result([
          {
            type: "content_block_delta",
            index: this.#openBlock.index,
            delta: { type: "text_delta", text: event.delta.text },
          },
        ]);
      }
      if (event.delta.type === "citation_delta") {
        if (event.delta.citation.source === "openai") {
          const deltaLosses: Loss[] = [];
          if (!this.#openBlock.citationLossSeen) {
            this.#openBlock.citationLossSeen = true;
            deltaLosses.push({
              path: `content[${this.#openBlock.irIndex}].citations`,
              field: "citations",
              reason: "unsupported-semantic",
              detail:
                "openai text annotations; the target face cannot preserve source locations and replay metadata",
            });
          }
          return this.#result([], deltaLosses);
        }
        const citeObj = JSON.parse(event.delta.citation.value);
        return this.#result([
          {
            type: "content_block_delta",
            index: this.#openBlock.index,
            delta: { type: "citations_delta", citation: citeObj },
          },
        ]);
      }
      this.#lifecycle("text block received non-text delta");
    }
    if (this.#openBlock.kind === "thinking") {
      if (event.delta.type === "thinking_delta") {
        if (this.#openBlock.sawSignatureDelta)
          this.#lifecycle("thinking_delta after signature_delta");
        this.#openBlock.sawThinkingDelta = true;
        return this.#result([
          {
            type: "content_block_delta",
            index: this.#openBlock.index,
            delta: { type: "thinking_delta", thinking: event.delta.text },
          },
        ]);
      }
      if (event.delta.type === "signature_delta") {
        if (this.#openBlock.sawSignatureDelta)
          this.#lifecycle("duplicate signature_delta");
        this.#openBlock.sawSignatureDelta = true;
        this.#openBlock.signature = event.delta.signature;
        return this.#result([
          {
            type: "content_block_delta",
            index: this.#openBlock.index,
            delta: {
              type: "signature_delta",
              signature: event.delta.signature,
            },
          },
        ]);
      }
      this.#lifecycle("thinking block received non-thinking delta");
    }
    if (event.delta.type !== "input_json_delta")
      this.#lifecycle("tool block received non-input-json delta");
    const fragment = event.delta.partial_json as string;
    this.#openBlock.fragments.push(fragment);
    return this.#result([
      {
        type: "content_block_delta",
        index: this.#openBlock.index,
        delta: { type: "input_json_delta", partial_json: fragment },
      },
    ]);
  }

  #blockStop(index: number): ConversionResult<readonly AnthropicStreamEvent[]> {
    if (this.#openBlock === undefined || index !== this.#openBlock.irIndex)
      this.#lifecycle("content_block_stop out of grammar order");
    const block = this.#openBlock;
    if (block.kind === "custom") {
      this.#openBlock = undefined;
      return this.#result([]);
    }
    if (block.kind === "redacted_thinking") {
      this.#openBlock = undefined;
      return this.#result([{ type: "content_block_stop", index: block.index }]);
    }
    if (block.kind === "custom_tool") {
      const events: AnthropicStreamEvent[] = [];
      let fullInput = block.input;
      if (block.fragments.length === 0) {
        block.fragments.push(block.input);
      } else {
        fullInput = block.fragments.join("");
        if (fullInput !== block.input) {
          this.#lifecycle(
            "custom_tool_use input does not equal concatenated fragments",
          );
        }
      }
      events.push({
        type: "content_block_delta",
        index: block.index,
        delta: {
          type: "input_json_delta",
          partial_json: jsonText(JSON.stringify({ input: fullInput })),
        },
      });
      events.push({ type: "content_block_stop", index: block.index });
      this.#openBlock = undefined;
      return this.#result(events);
    }
    if (block.kind === "text") {
      this.#openBlock = undefined;
      return this.#result([{ type: "content_block_stop", index: block.index }]);
    }
    if (block.kind === "thinking") {
      const events: AnthropicStreamEvent[] = [];
      if (!block.sawThinkingDelta && block.thinking !== "")
        events.push({
          type: "content_block_delta",
          index: block.index,
          delta: { type: "thinking_delta", thinking: block.thinking },
        });
      if (!block.sawSignatureDelta && block.signature !== undefined)
        events.push({
          type: "content_block_delta",
          index: block.index,
          delta: { type: "signature_delta", signature: block.signature },
        });
      events.push({ type: "content_block_stop", index: block.index });
      this.#openBlock = undefined;
      return this.#result(events);
    }
    const events: AnthropicStreamEvent[] = [];
    if (block.fragments.length === 0) {
      block.fragments.push(block.input);
      events.push({
        type: "content_block_delta",
        index,
        delta: { type: "input_json_delta", partial_json: block.input },
      });
    }
    if (block.fragments.join("") !== block.input)
      this.#lifecycle(
        "tool_use input does not equal concatenated input_json_delta fragments",
      );
    events.push({ type: "content_block_stop", index: block.index });
    this.#openBlock = undefined;
    return this.#result(events);
  }

  #messageDelta(
    event: Extract<Event, { type: "message_delta" }>,
  ): ConversionResult<readonly AnthropicStreamEvent[]> {
    if (
      !this.#started ||
      this.#openBlock !== undefined ||
      this.#messageDeltaSeen
    )
      this.#lifecycle("message_delta out of grammar order");
    validateUsage(event.usage);
    if (this.#terminalFacts && event.terminal !== undefined) {
      validateTerminal(event.terminal, event.stop_reason);
      switch (event.terminal.category) {
        case "completed":
        case "refusal":
          break;
        case "requires_action":
          if (!this.#callBlocksSeen)
            this.#lifecycle("requires_action terminal has no call block");
          if (!this.#toolSeen) {
            this.#terminalRefused = true;
            this.#messageDeltaSeen = true;
            return {
              value: [],
              losses: [terminalNotEncodableLoss(event.terminal)],
            };
          }
          break;
        default:
          this.#terminalRefused = true;
          this.#messageDeltaSeen = true;
          return {
            value: [],
            losses: [terminalNotEncodableLoss(event.terminal)],
          };
      }
    }
    let stopReason = event.stop_reason;
    const losses: Loss[] = [];
    if (stopReason === "tool_use" && !this.#toolSeen) {
      stopReason = "end_turn";
      losses.push({
        path: "stop_reason",
        field: "stop_reason",
        reason: "degraded",
      });
    }
    if (stopReason === "other")
      this.#lifecycle("stop reason other has no Anthropic equivalent");
    validateUsage(event.usage);
    if (
      event.stop_reason === "stop_sequence" &&
      event.stop_sequence !== undefined &&
      event.stop_sequence === ""
    )
      this.#lifecycle("stop_sequence must be nonempty when present");
    losses.push(...cacheWriteUsageOmissions(event.usage));
    let wireResumption: { type: string; token?: string } | undefined;
    if (event.resumption !== undefined) {
      if (!event.resumption.type)
        throw new OxaError(
          "invalid-input",
          "ir: resumption type cannot be empty",
        );
      if (
        event.resumption.token !== undefined &&
        typeof event.resumption.token !== "string"
      )
        throw new OxaError(
          "invalid-input",
          "ir: resumption token must be a string",
        );
      wireResumption = {
        type: event.resumption.type,
        ...(event.resumption.token === undefined
          ? {}
          : { token: event.resumption.token }),
      };
    }
    const inputTokens = encodeUsageInteger(
      event.usage.input_tokens,
      "usage.input_tokens",
    );
    const outputTokens = encodeUsageInteger(
      event.usage.output_tokens,
      "usage.output_tokens",
    );
    this.#messageDeltaSeen = true;
    return {
      value: [
        {
          type: "message_delta",
          delta: {
            stop_reason: stopReason,
            ...(stopReason === "stop_sequence" &&
            event.stop_sequence !== undefined
              ? { stop_sequence: event.stop_sequence }
              : {}),
            ...(wireResumption === undefined
              ? {}
              : {
                  stop_details: {
                    type: stopReason,
                    category: null,
                    explanation: null,
                    resumption: wireResumption,
                  },
                }),
          },
          usage: {
            input_tokens: inputTokens,
            output_tokens: outputTokens,
            ...(event.usage.cache_read_input_tokens === undefined
              ? {}
              : {
                  cache_read_input_tokens: encodeUsageInteger(
                    event.usage.cache_read_input_tokens,
                    "usage.cache_read_input_tokens",
                  ),
                }),
            ...(event.usage.cache_creation_input_tokens === undefined
              ? {}
              : {
                  cache_creation_input_tokens: encodeUsageInteger(
                    event.usage.cache_creation_input_tokens,
                    "usage.cache_creation_input_tokens",
                  ),
                }),
          },
        },
      ],
      losses,
    };
  }

  #result<T>(value: T, losses: readonly Loss[] = []): ConversionResult<T> {
    return { value, losses };
  }

  #lifecycle(message: string): never {
    throw new OxaError("stream-lifecycle", `anthropic: ${message}`);
  }
}
