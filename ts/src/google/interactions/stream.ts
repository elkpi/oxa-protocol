import { OxaError } from "../../error.js";
import {
  createSignatureCollector,
  phaseOmissions,
  thinkingKindOmissions,
  terminalNotEncodableLoss,
  validateBlockStandardFields,
  validateTerminal,
  validateUsage,
  type Block,
  type Delta,
  type Event,
  type SignatureBinding,
  type SignatureCollector,
  type SignatureOrigin,
  type Terminal,
  type Usage,
} from "../../ir/index.js";
import { RESUMPTION_LOSS_DETAIL } from "../../ir/native.js";
import { COMPACTION_ITEM_LOSS_DETAIL } from "../../ir/types.js";
import {
  integer,
  isJsonArray,
  isJsonNumber,
  jsonText,
  parseJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import type { ConversionResult, Loss } from "../../loss.js";
import { orderJsonLosses } from "../../json/loss-order.js";
import {
  auditUnknown,
  decodeTerminalStatus,
  usageLosses,
  type InteractionsOptions,
} from "./convert.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";

const servers = new Set([
  "google_search_call",
  "google_search_result",
  "code_execution_call",
  "code_execution_result",
  "file_search_call",
  "file_search_result",
  "url_context_call",
  "url_context_result",
  "google_maps_call",
  "google_maps_result",
  "mcp_server_tool_call",
  "mcp_server_tool_result",
  "retrieval_call",
  "retrieval_result",
  "processing_call",
  "processing_result",
]);

function fail(message: string): never {
  throw new OxaError("stream-lifecycle", message);
}

function object(value: JsonValue | undefined, path: string): JsonObject {
  if (
    value == null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  ) {
    fail(`interactions: ${path} must be an object`);
  }
  return value;
}

function requiredString(value: JsonValue | undefined, path: string): string {
  if (typeof value !== "string" || value === "")
    fail(`interactions: ${path} is required`);
  return value;
}

function count(value: JsonValue | undefined, path: string): bigint {
  if (value === undefined) return 0n;
  if (typeof value === "bigint") return value;
  if (typeof value === "number" && Number.isInteger(value))
    return BigInt(value);
  if (!isJsonNumber(value) || !value.isInteger)
    fail(`interactions: ${path} must be an integer`);
  return BigInt(value.token);
}

function usageOf(value: JsonValue | undefined): {
  usage: Event extends never
    ? never
    : { input_tokens: bigint; output_tokens: bigint };
  losses: Loss[];
} {
  if (value === undefined)
    return { usage: { input_tokens: 0n, output_tokens: 0n }, losses: [] };
  const fields = object(value, "usage");
  const losses: Loss[] = [];
  let input = 0n;
  let output = 0n;
  for (const key of Object.keys(fields).sort()) {
    if (key === "total_input_tokens" || key === "total_output_tokens") {
      const parsed = count(fields[key], `interaction.usage.${key}`);
      if (key === "total_input_tokens") input = parsed;
      else output = parsed;
    } else if (key === "total_thought_tokens") {
      losses.push({
        path: "interaction.usage.total_thought_tokens",
        field: "total_thought_tokens",
        reason: "unmapped-field",
        detail:
          "Interactions total_thought_tokens has no confirmed IR equivalent",
      });
    } else {
      losses.push({
        path: `interaction.usage.${key}`,
        field: key,
        reason: "unmapped-field",
        detail: `Interactions ${key} has no IR equivalent`,
      });
    }
  }
  const usage: Usage = { input_tokens: input, output_tokens: output };
  validateUsage(usage);
  return { usage, losses };
}

/** Incrementally converts parsed Interactions events into IR events. */
function streamBlockKind(block: Block): string {
  switch (block.type) {
    case "text":
      return "text";
    case "thinking":
      return "thinking";
    case "tool_use":
      return "tool";
    case "custom_tool_use":
      return "custom";
    case "apply_patch_tool_use":
      return "apply_patch";
    case "image":
      return "image";
    case "document":
      return "document";
    case "redacted_thinking":
      return "redacted";
    default:
      return "other";
  }
}

// Delta/block correspondence of spec/01 §5.2; any other combination is a
// structural error even when the block is dropped.
function deltaFitsBlock(kind: string, delta: Delta): boolean {
  switch (kind) {
    case "text":
      return (
        delta.type === "text_delta" ||
        delta.type === "citation_delta" ||
        delta.type === "signature_delta"
      );
    case "thinking":
      return (
        delta.type === "thinking_delta" || delta.type === "signature_delta"
      );
    case "tool":
      return (
        delta.type === "input_json_delta" || delta.type === "signature_delta"
      );
    case "custom":
      return delta.type === "custom_tool_input_delta";
    default:
      return false;
  }
}

function citationLoss(): Loss {
  return {
    path: "block",
    field: "citations",
    reason: "unsupported-semantic",
    detail: "Interactions has no text citation representation",
  };
}

export interface InteractionsStreamDecoderOptions extends InteractionsOptions {
  /** Opts the decoder into closed-block signature binding collection. */
  readonly signatureBindings?: boolean;
  readonly expectedSignatureOrigin?: SignatureOrigin;
}

export class InteractionsStreamDecoder {
  #modelMapper: ModelMapper | undefined;
  readonly #signatures: SignatureCollector | undefined;
  #id = "";
  #model = "";
  #started = false;
  #completed = false;
  #flushed = false;
  #next = 0;
  #nativeIndex = -1;
  #open = "";
  #toolId = "";
  #toolName = "";
  #args: string[] = [];
  #pending: Event[] = [];
  #calls = 0;
  #sigSeen = false;
  readonly #losses: Loss[] = [];
  #terminalFacts = false;

  constructor(options: InteractionsStreamDecoderOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#terminalFacts = options.terminalFacts === true;
    this.#signatures = createSignatureCollector("interactions", options);
  }

  Losses(): readonly Loss[] {
    return this.#losses;
  }

  SignatureBindings(): readonly SignatureBinding[] {
    return this.#signatures?.bindings() ?? [];
  }

  Feed(event: JsonObject): readonly Event[] {
    const before = this.#losses.length;
    const wasDropped = this.#open === "drop";
    const kind = this.#eventKind(event);
    let events: readonly Event[];
    try {
      events = this.#feed(event, kind);
    } catch (error) {
      this.#losses.length = before;
      throw error;
    }
    this.#auditEvent(event, kind, wasDropped);
    const ordered = orderJsonLosses(event, this.#losses.splice(before));
    for (const item of ordered) this.#losses.push(item);
    this.#signatures?.observe(events);
    return events;
  }

  #eventKind(event: JsonObject): string {
    if ("event_type" in event) {
      const kind = event.event_type;
      if (typeof kind !== "string" || kind === "")
        fail(
          "interactions: stream event event_type must be a non-empty string",
        );
      return kind;
    }
    const kind = event.type;
    if (typeof kind !== "string" || kind === "")
      fail("interactions: stream event type is required");
    return kind;
  }

  #auditEvent(event: JsonObject, kind: string, wasDropped: boolean): void {
    const envelope = ["event_type", "type"];
    if (kind === "interaction.created" || kind === "interaction.completed") {
      auditUnknown(event, [...envelope, "interaction"], "", this.#losses);
      auditUnknown(
        object(event.interaction, "interaction"),
        ["id", "model", "status", "object", "usage"],
        "interaction",
        this.#losses,
      );
    } else if (kind === "step.start") {
      auditUnknown(event, [...envelope, "index", "step"], "", this.#losses);
      if (this.#open === "drop") return;
      const step = object(event.step, "step");
      const members =
        step.type === "function_call"
          ? ["id", "name", "arguments"]
          : step.type === "thought"
            ? ["summary", "signature"]
            : ["content"];
      auditUnknown(step, ["type", ...members], "step", this.#losses);
    } else if (kind === "step.delta" && !wasDropped) {
      auditUnknown(event, [...envelope, "index", "delta"], "", this.#losses);
      const delta = object(event.delta, "delta");
      switch (delta.type) {
        case "text":
          auditUnknown(delta, ["type", "text"], "delta", this.#losses);
          break;
        case "thought_summary":
          auditUnknown(delta, ["type", "content"], "delta", this.#losses);
          auditUnknown(
            object(delta.content, "content"),
            ["type", "text"],
            "delta.content",
            this.#losses,
          );
          break;
        case "thought_signature":
          auditUnknown(delta, ["type", "signature"], "delta", this.#losses);
          break;
        case "arguments_delta":
          auditUnknown(delta, ["type", "arguments"], "delta", this.#losses);
          break;
      }
    } else if (kind === "step.stop" && !wasDropped) {
      auditUnknown(event, [...envelope, "index"], "", this.#losses);
    }
  }

  #feed(event: JsonObject, kind: string): readonly Event[] {
    if (this.#flushed) fail("interactions: event after Flush");
    if (this.#completed) fail("interactions: event after completion");
    if (kind === "interaction.created") return this.#created(event.interaction);
    if (kind === "interaction.status_update") return [];
    if (kind === "step.start") return this.#start(event);
    if (kind === "step.delta") return this.#delta(event);
    if (kind === "step.stop") {
      this.#checkIndex(event);
      return this.#stop();
    }
    if (kind === "interaction.completed")
      return this.#complete(event.interaction);
    this.#losses.push({
      path: "event_type",
      field: "event_type",
      reason: "unsupported-semantic",
      detail: `Interactions stream event ${kind} has no IR equivalent`,
    });
    return [];
  }

  Flush(): readonly Event[] {
    if (this.#flushed) fail("interactions: Flush called twice");
    this.#flushed = true;
    if (!this.#completed)
      fail("interactions: stream ended before interaction.completed");
    return [];
  }

  #created(raw: JsonValue | undefined): Event[] {
    const interaction = object(raw, "interaction");
    const id = requiredString(interaction.id, "interaction.id");
    const model = requiredString(interaction.model, "interaction.model");
    if (this.#started && (id !== this.#id || model !== this.#model))
      fail("interactions: stream identity changed");
    if (this.#started) return [];
    this.#started = true;
    this.#id = id;
    this.#model = model;
    return [
      { type: "message_start", id, model: mapModel(this.#modelMapper, model) },
    ];
  }

  #start(event: JsonObject): Event[] {
    if (!this.#started) fail("interactions: step before interaction.created");
    if (this.#open !== "") fail("interactions: step.start before step.stop");
    const rawIndex: unknown = event.index;
    const index =
      isJsonNumber(rawIndex) && rawIndex.isInteger
        ? Number(rawIndex.token)
        : rawIndex;
    if (typeof index !== "number" || !Number.isSafeInteger(index) || index < 0)
      fail("interactions: step.start requires a non-negative index");
    this.#nativeIndex = index;
    this.#sigSeen = false;
    const step = object(event.step, "step");
    const kind = requiredString(step.type, "step.type");
    if (kind === "model_output") {
      this.#open = "text";
      return [
        {
          type: "content_block_start",
          index: this.#next,
          block: { type: "text", text: "" },
        },
      ];
    }
    if (kind === "thought") {
      this.#open = "thinking";
      return [
        {
          type: "content_block_start",
          index: this.#next,
          block: { type: "thinking", thinking: "" },
        },
      ];
    }
    if (kind === "function_call") {
      this.#toolId = requiredString(step.id, "function_call.id");
      this.#toolName = requiredString(step.name, "function_call.name");
      this.#open = "tool";
      this.#args = [];
      this.#pending = [];
      return [];
    }
    this.#losses.push({
      path: "step",
      field: "type",
      reason: "unsupported-semantic",
      detail: servers.has(kind)
        ? "Interactions server tool step has no IR equivalent"
        : `Interactions stream step ${kind} has no IR equivalent`,
    });
    this.#open = "drop";
    return [];
  }

  #delta(event: JsonObject): Event[] {
    if (this.#open === "")
      fail("interactions: step.delta without an open step");
    this.#checkIndex(event);
    if (this.#open === "drop") return [];
    const delta = object(event.delta, "delta");
    const kind = requiredString(delta.type, "delta.type");
    if (kind === "text") {
      if (this.#open !== "text")
        fail("interactions: text delta outside model_output");
      if (this.#sigSeen) fail("interactions: text delta after signature");
      if (typeof delta.text !== "string")
        fail("interactions: text delta must be a string");
      return [
        {
          type: "content_block_delta",
          index: this.#next,
          delta: { type: "text_delta", text: delta.text },
        },
      ];
    }
    if (kind === "thought_summary") {
      if (this.#open !== "thinking")
        fail("interactions: thought summary outside thought");
      if (this.#sigSeen) fail("interactions: thought summary after signature");
      const content = object(delta.content, "content");
      if (typeof content.text !== "string")
        fail("interactions: thought summary requires content.text");
      const text = content.text;
      return [
        {
          type: "content_block_delta",
          index: this.#next,
          delta: { type: "thinking_delta", text },
        },
      ];
    }
    if (kind === "thought_signature") {
      if (
        this.#open !== "thinking" &&
        this.#open !== "text" &&
        this.#open !== "tool"
      ) {
        fail("interactions: signature has no open block");
      }
      if (typeof delta.signature !== "string" || delta.signature === "")
        fail("interactions: signature must be a non-empty string");
      if (this.#sigSeen) fail("interactions: second signature on one block");
      this.#sigSeen = true;
      const pending: Event = {
        type: "content_block_delta",
        index: this.#next,
        delta: { type: "signature_delta", signature: delta.signature },
      };
      if (this.#open === "tool") {
        this.#pending.push(pending);
        return [];
      }
      return [pending];
    }
    if (kind === "arguments_delta") {
      if (this.#open !== "tool")
        fail("interactions: arguments delta outside function_call");
      if (this.#sigSeen) fail("interactions: arguments delta after signature");
      if (typeof delta.arguments !== "string")
        fail("interactions: arguments delta must be a string");
      this.#args.push(delta.arguments);
      return [];
    }
    this.#losses.push({
      path: "delta.type",
      field: "type",
      reason: "unsupported-semantic",
      detail: `Interactions stream delta ${kind} has no IR equivalent`,
    });
    return [];
  }

  #checkIndex(event: JsonObject): void {
    const raw: unknown = event.index;
    const index = isJsonNumber(raw) && raw.isInteger ? Number(raw.token) : raw;
    if (this.#open === "" || index !== this.#nativeIndex)
      fail("interactions: step index does not match open step");
  }

  #stop(): Event[] {
    if (this.#open === "") fail("interactions: step.stop without an open step");
    if (this.#open === "drop") {
      this.#open = "";
      return [];
    }
    const events: Event[] = [];
    if (this.#open === "tool") {
      const fragments = this.#args.length === 0 ? ["{}"] : this.#args;
      events.push({
        type: "content_block_start",
        index: this.#next,
        block: {
          type: "tool_use",
          id: this.#toolId,
          name: this.#toolName,
          input: jsonText(fragments.join("")),
        },
      });
      for (const fragment of fragments) {
        events.push({
          type: "content_block_delta",
          index: this.#next,
          delta: { type: "input_json_delta", partial_json: jsonText(fragment) },
        });
      }
      events.push(...this.#pending);
      this.#calls += 1;
      this.#pending = [];
    }
    events.push({ type: "content_block_stop", index: this.#next });
    this.#next += 1;
    this.#open = "";
    this.#sigSeen = false;
    return events;
  }

  #complete(raw: JsonValue | undefined): Event[] {
    if (!this.#started)
      fail("interactions: completion before interaction.created");
    const interaction = object(raw, "interaction");
    const status = requiredString(interaction.status, "status");
    if (interaction.id !== undefined && interaction.id !== null) {
      if (typeof interaction.id !== "string")
        fail("interactions: interaction.completed id must be a string");
      if (this.#id && interaction.id !== this.#id)
        fail(
          "interactions: interaction.completed id does not match the stream identity",
        );
    }
    if (interaction.model !== undefined && interaction.model !== null) {
      if (typeof interaction.model !== "string")
        fail("interactions: interaction.completed model must be a string");
      if (this.#model && interaction.model !== this.#model)
        fail(
          "interactions: interaction.completed model does not match the stream identity",
        );
    }
    const parsed = usageOf(interaction.usage);
    if (this.#terminalFacts) validateUsage(parsed.usage);
    const retainedCalls = this.#calls + (this.#open === "tool" ? 1 : 0);
    let stop: "end_turn" | "tool_use" | "other" = "end_turn";
    if (status === "completed") {
      if (retainedCalls > 0)
        fail("interactions: completed stream contains a function call");
    } else if (status === "requires_action") {
      if (retainedCalls === 0)
        fail("interactions: requires_action stream has no function call");
      stop = "tool_use";
    } else {
      stop = "other";
      this.#losses.push({
        path: "interaction.status",
        field: "status",
        reason: "unmapped-value",
        detail: `unmapped interaction status ${status}`,
      });
    }
    this.#losses.push(...parsed.losses);
    const events: Event[] = [];
    if (this.#open !== "") events.push(...this.#stop());
    this.#completed = true;
    const terminal: Terminal | undefined = this.#terminalFacts
      ? decodeTerminalStatus(status)
      : undefined;
    events.push({
      type: "message_delta",
      stop_reason: stop,
      usage: parsed.usage,
      ...(terminal === undefined ? {} : { terminal }),
    });
    events.push({ type: "message_done" });
    return events;
  }
}

/** Renders IR events as parsed Interactions SSE payloads. */
export class InteractionsStreamEncoder {
  #modelMapper: ModelMapper | undefined;
  #customInput = "";
  #id = "";
  #model = "";
  #next = 0;
  #wireNext = 0;
  #open = "";
  #blockKind = "";
  #citationLossed = false;
  #signature = "";
  #signatureSeen = false;
  #signaturePending = "";
  #toolInput = "";
  #fragments: string[] = [];
  #calls = 0;
  #callBlocksSeen = false;
  #started = false;
  #finished = false;
  #done = false;
  #ordinal = 0;
  #terminalFacts = false;

  constructor(options: InteractionsOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#terminalFacts = options.terminalFacts === true;
  }

  Apply(event: Event): ConversionResult<readonly JsonObject[]> {
    const ordinal = this.#ordinal++;
    if (this.#done || (this.#finished && event.type !== "message_done"))
      fail("interactions: event after stream termination");
    if (!this.#started && event.type !== "message_start")
      fail("interactions: stream must start with message_start");
    if (event.type === "message_start") {
      if (this.#started) fail("interactions: duplicate message_start");
      if (!event.id || !event.model)
        fail("interactions: message_start requires id and model");
      this.#started = true;
      this.#id = event.id;
      this.#model = event.model;
      return {
        value: [
          {
            event_type: "interaction.created",
            interaction: {
              id: this.#id,
              model: mapModel(this.#modelMapper, this.#model),
              status: "in_progress",
              object: "interaction",
            },
          },
        ],
        losses: [],
      };
    }
    if (event.type === "content_block_start") {
      if (this.#open !== "")
        fail(
          "interactions: content block started before the previous block stopped",
        );
      if (event.index !== this.#next)
        fail(
          `interactions: content block index ${event.index}, want ${this.#next}`,
        );
      this.#signatureSeen = false;
      const block = event.block as Block;
      validateBlockStandardFields(block, `events[${ordinal}].block`);
      this.#blockKind = streamBlockKind(block);
      this.#citationLossed = false;
      const startLosses: Loss[] = [
        ...(block.type === "text"
          ? phaseOmissions(`events[${ordinal}].block.phase`, block.phase)
          : block.type === "thinking"
            ? thinkingKindOmissions(`events[${ordinal}].block.kind`, block.kind)
            : []),
      ];
      if (block.type === "text" && block.citations?.length) {
        startLosses.push(citationLoss());
        this.#citationLossed = true;
      }
      if (
        block.type === "text" ||
        block.type === "thinking" ||
        block.type === "tool_use"
      ) {
        this.#signature = block.signature ?? "";
      }
      if (block.type === "text") this.#open = "model_output";
      else if (block.type === "thinking") this.#open = "thought";
      else if (block.type === "tool_use") {
        if (!block.id || !block.name)
          fail("interactions: tool block requires id and name");
        let parsedInput: JsonValue;
        try {
          parsedInput = parseJson(block.input);
        } catch {
          fail("interactions: tool input must be a JSON object");
        }
        if (
          parsedInput == null ||
          typeof parsedInput !== "object" ||
          isJsonArray(parsedInput) ||
          isJsonNumber(parsedInput)
        )
          fail("interactions: tool input must be a JSON object");
        this.#toolInput = block.input;
        this.#fragments = [];
        this.#open = "function_call";
        this.#callBlocksSeen = true;
        return {
          value: [
            {
              event_type: "step.start",
              index: integer(BigInt(this.#wireNext)),
              step: {
                type: "function_call",
                id: block.id,
                name: block.name,
                arguments: {},
              },
            },
          ],
          losses: [],
        };
      } else if (block.type === "custom_tool_use") {
        this.#customInput = block.input;
        this.#fragments = [];
        this.#open = "drop";
        this.#callBlocksSeen = true;
        return {
          value: [],
          losses: [
            {
              path: "block",
              field: "type",
              reason: "unsupported-semantic",
              detail: "Interactions has no representation for this block",
            },
          ],
        };
      } else if (block.type === "compaction_item") {
        if (!block.encrypted_content)
          fail("interactions: compaction item encrypted_content is required");
        this.#open = "drop";
        return {
          value: [],
          losses: [
            {
              path: `events[${ordinal}].block`,
              field: "type",
              reason: "unsupported-semantic",
              detail: COMPACTION_ITEM_LOSS_DETAIL,
            },
          ],
        };
      } else {
        this.#open = "drop";
        if (this.#blockKind === "apply_patch") this.#callBlocksSeen = true;
        return {
          value: [],
          losses: [
            {
              path: "block",
              field: "type",
              reason: "unsupported-semantic",
              detail: "Interactions has no representation for this block",
            },
          ],
        };
      }
      const value: JsonObject[] = [
        {
          event_type: "step.start",
          index: integer(BigInt(this.#wireNext)),
          step: { type: this.#open },
        },
      ];
      if (block.type === "text" && block.text)
        value.push({
          event_type: "step.delta",
          index: integer(BigInt(this.#wireNext)),
          delta: { type: "text", text: block.text },
        });
      else if (block.type === "thinking" && block.thinking)
        value.push({
          event_type: "step.delta",
          index: integer(BigInt(this.#wireNext)),
          delta: {
            type: "thought_summary",
            content: { type: "text", text: block.thinking },
          },
        });
      return { value, losses: startLosses };
    }
    if (event.type === "content_block_delta") {
      if (this.#open === "" || event.index !== this.#next)
        fail("interactions: delta does not match open block");
      if (!deltaFitsBlock(this.#blockKind, event.delta))
        fail("interactions: delta type does not match the open block");
      if (this.#open === "drop") {
        if (this.#blockKind === "custom") {
          const delta = event.delta;
          if (delta.type !== "custom_tool_input_delta")
            fail("interactions: delta type does not match the open block");
          this.#fragments.push(delta.text);
        }
        return { value: [], losses: [] };
      }
      if (this.#signatureSeen) fail("interactions: delta after signature");
      const delta = event.delta;
      let payload: JsonObject;
      if (delta.type === "text_delta") {
        payload = { type: "text", text: delta.text };
      } else if (delta.type === "thinking_delta") {
        payload = {
          type: "thought_summary",
          content: { type: "text", text: delta.text },
        };
      } else if (delta.type === "signature_delta") {
        if (!delta.signature)
          fail("interactions: signature delta requires a non-empty signature");
        this.#signature = "";
        this.#signatureSeen = true;
        if (this.#open === "function_call") {
          this.#signaturePending = delta.signature;
          return { value: [], losses: [] };
        }
        payload = { type: "thought_signature", signature: delta.signature };
      } else if (delta.type === "input_json_delta") {
        this.#fragments.push(delta.partial_json);
        payload = { type: "arguments_delta", arguments: delta.partial_json };
      } else if (delta.type === "citation_delta") {
        if (this.#citationLossed) return { value: [], losses: [] };
        this.#citationLossed = true;
        return { value: [], losses: [citationLoss()] };
      } else fail("interactions: unsupported delta for the open block");
      return {
        value: [
          {
            event_type: "step.delta",
            index: integer(BigInt(this.#wireNext)),
            delta: payload,
          },
        ],
        losses: [],
      };
    }
    if (event.type === "content_block_stop") {
      if (this.#open === "" || event.index !== this.#next)
        fail("interactions: stop does not match open block");
      if (this.#open === "drop") {
        if (
          this.#blockKind === "custom" &&
          this.#fragments.length > 0 &&
          this.#fragments.join("") !== this.#customInput
        )
          fail(
            "interactions: custom tool input does not match delta fragments",
          );
        this.#next += 1;
        this.#open = "";
        this.#blockKind = "";
        this.#signature = "";
        this.#signatureSeen = false;
        this.#signaturePending = "";
        this.#citationLossed = false;
        this.#customInput = "";
        this.#fragments = [];
        return { value: [], losses: [] };
      }
      const events: JsonObject[] = [];
      if (this.#open === "function_call") {
        this.#calls += 1;
        if (
          this.#fragments.length &&
          this.#fragments.join("") !== this.#toolInput
        )
          fail("interactions: tool input does not match delta fragments");
        if (this.#fragments.length === 0)
          events.push({
            event_type: "step.delta",
            index: integer(BigInt(this.#wireNext)),
            delta: { type: "arguments_delta", arguments: this.#toolInput },
          });
      }
      if (this.#signature !== "") {
        events.push({
          event_type: "step.delta",
          index: integer(BigInt(this.#wireNext)),
          delta: { type: "thought_signature", signature: this.#signature },
        });
      }
      if (this.#signaturePending !== "") {
        events.push({
          event_type: "step.delta",
          index: integer(BigInt(this.#wireNext)),
          delta: {
            type: "thought_signature",
            signature: this.#signaturePending,
          },
        });
      }
      events.push({
        event_type: "step.stop",
        index: integer(BigInt(this.#wireNext)),
      });
      this.#next += 1;
      this.#wireNext += 1;
      this.#open = "";
      this.#blockKind = "";
      this.#signature = "";
      this.#signatureSeen = false;
      this.#signaturePending = "";
      this.#citationLossed = false;
      return { value: events, losses: [] };
    }
    if (event.type === "message_delta") {
      if (this.#open !== "")
        fail("interactions: message_delta with an open block");
      if (this.#finished) fail("interactions: duplicate message_delta");
      validateUsage(event.usage);
      const resumptionLosses: Loss[] =
        event.resumption === undefined
          ? []
          : [
              {
                path: "stop_details.resumption",
                field: "resumption",
                reason: "unsupported-semantic",
                detail: RESUMPTION_LOSS_DETAIL,
              },
            ];
      if (this.#terminalFacts && event.terminal !== undefined) {
        validateTerminal(event.terminal, event.stop_reason);
        switch (event.terminal.category) {
          case "completed":
            break;
          case "requires_action":
            if (!this.#callBlocksSeen)
              fail("interactions: requires_action terminal has no call block");
            if (this.#calls === 0) {
              this.#finished = true;
              return {
                value: [],
                losses: [
                  terminalNotEncodableLoss(event.terminal),
                  ...resumptionLosses,
                ],
              };
            }
            break;
          case "failed":
          case "cancelled":
          case "incomplete":
            this.#finished = true;
            return {
              value: [
                this.#completedEvent(event.terminal.category, event.usage),
              ],
              losses: [...usageLosses(event.usage), ...resumptionLosses],
            };
          case "budget_exceeded":
            // The status enum deprecates BUDGET_EXCEEDED; current Google
            // streaming returns INCOMPLETE for budget exhaustion.
            this.#finished = true;
            return {
              value: [this.#completedEvent("incomplete", event.usage)],
              losses: [...usageLosses(event.usage), ...resumptionLosses],
            };
          case "refusal":
            this.#finished = true;
            return {
              value: [],
              losses: [
                terminalNotEncodableLoss(event.terminal),
                ...resumptionLosses,
              ],
            };
        }
      }
      let status = "";
      if (event.stop_reason === "tool_use") {
        if (this.#calls === 0)
          fail("interactions: tool_use stream has no function call");
        status = "requires_action";
      } else if (event.stop_reason === "end_turn") {
        if (this.#calls > 0)
          fail("interactions: end_turn stream contains a function call");
        status = "completed";
      } else {
        fail(
          `interactions: stop reason ${event.stop_reason} cannot be encoded`,
        );
      }
      this.#finished = true;
      return {
        value: [this.#completedEvent(status, event.usage)],
        losses: [...usageLosses(event.usage), ...resumptionLosses],
      };
    }
    if (event.type === "message_done") {
      if (!this.#finished)
        fail("interactions: message_done before message_delta");
      this.#done = true;
      return { value: [], losses: [] };
    }
    fail("interactions: unsupported IR stream event");
  }

  /** The single interaction.completed envelope shared by the ordinary and
   * terminal-companion paths. */
  #completedEvent(status: string, usage: Usage): JsonObject {
    return {
      event_type: "interaction.completed",
      interaction: {
        id: this.#id,
        status,
        usage: {
          total_input_tokens: integer(usage.input_tokens),
          total_output_tokens: integer(usage.output_tokens),
        },
      },
    };
  }
}
