import { OxaError } from "../../error.js";
import { derivedUsageTotal } from "../../ir/usage.js";
import { classifyExtraContentValue } from "./extra-content.js";
import {
  classifyToolCalls,
  createSignatureCollector,
  encodeUsageInteger,
  parseUsageInteger,
  phaseOmissions,
  thinkingKindOmissions,
  cacheWriteDetailsOmissions,
  validateBlockStandardFields,
  terminalNotEncodableLoss,
  validateTerminal,
  validateUsage,
  ENCRYPTED_CONTENT_LOSS_DETAIL,
  COMPACTION_ITEM_LOSS_DETAIL,
  WEB_SEARCH_HISTORY_LOSS_DETAIL,
  type Event,
  type Resumption,
  type SignatureBinding,
  type SignatureCollector,
  type SignatureOrigin,
  type StopReason,
  type Terminal,
  type Usage,
} from "../../ir/index.js";
import { RESUMPTION_LOSS_DETAIL } from "../../ir/native.js";
import {
  isJsonNumber,
  jsonText,
  parseJson,
  type JsonObject,
  type JsonNumber,
  type JsonValue,
} from "../../json/index.js";
import type { ConversionResult, Loss } from "../../loss.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";
import {
  auditWire,
  droppedUnits,
  mergeWireLosses,
  parseWireEvent,
  type WireAuditSpec,
} from "../../json/wire-audit.js";
import { CHAT_CHUNK, toolDeltaAuditShape } from "./audit.js";

export interface ChatCompletionsChunk {
  readonly object?: "chat.completion.chunk";
  readonly created?: number;
  readonly id: string;
  readonly model: string;
  readonly choices: readonly ChatCompletionsChoice[];
  readonly usage?: ChatCompletionsUsage;
}
export interface ChatCompletionsChoice {
  readonly index?: number;
  readonly delta: ChatCompletionsDelta;
  readonly finish_reason: string | null;
}
export interface ChatCompletionsDelta {
  readonly role?: string;
  readonly content?: string;
  readonly reasoning_content?: string;
  readonly tool_calls?: readonly ChatCompletionsToolCallDelta[];
}
export interface ChatCompletionsToolCallDelta {
  readonly index: number;
  readonly id?: string;
  readonly type?: string;
  readonly function?: { readonly name?: string; readonly arguments?: string };
  readonly custom?: { readonly name?: string; readonly input?: string };
  readonly extra_content?: {
    readonly google?: { readonly thought_signature?: string };
  };
}
export interface ChatCompletionsUsage {
  readonly prompt_tokens: bigint | JsonNumber;
  readonly completion_tokens: bigint | JsonNumber;
  readonly total_tokens: bigint | JsonNumber;
  readonly prompt_tokens_details?: {
    readonly cached_tokens: bigint | JsonNumber;
    readonly cache_write_tokens?: bigint | JsonNumber;
  };
  readonly completion_tokens_details?: {
    readonly reasoning_tokens: bigint | JsonNumber;
  };
}
export interface ChatCompletionsStreamDecoderOptions {
  readonly modelMapper?: ModelMapper;
  /** Opts the decoder into closed-block signature binding collection. */
  readonly signatureBindings?: boolean;
  /** Declares the protocol of the compatibility channel's tool signatures. */
  readonly expectedSignatureOrigin?: SignatureOrigin;
}
interface ToolExtensionOccurrence {
  readonly marker: Loss;
  readonly markerIndex: number;
  readonly children: Loss[];
  readonly childIndexes: number[];
  readonly parent: Loss;
}

interface ToolCall {
  readonly nativeIndex: number;
  id: string | undefined;
  name: string;
  type?: "function" | "custom";
  readonly fragments: string[];
  skipped: boolean;
  signature?: string;
  extensions?: ToolExtensionOccurrence[];
  dirty?: boolean;
}

/** One buffered call record as it was before the current chunk. */
interface ToolCallSnapshot {
  readonly ref: ToolCall;
  readonly data: {
    id: string | undefined;
    name: string;
    type?: "function" | "custom";
    fragmentsLength: number;
    skipped: boolean;
    signature?: string;
    extensions?: ToolExtensionOccurrence[];
    dirty?: boolean;
  };
}

/** The mutable decoder state one chunk may change (spec/20 §2.6). */
interface ChatSnapshot {
  readonly lossesLength: number;
  readonly started: boolean;
  readonly role: string;
  readonly id: string;
  readonly nativeModel: string;
  readonly finishSeen: boolean;
  readonly stopReason: StopReason;
  readonly usage: Usage;
  readonly textOpen: boolean;
  readonly textIndex: number;
  readonly thinkingOpen: boolean;
  readonly thinkingIndex: number;
  readonly nextIrIndex: number;
  readonly toolCalls: readonly ToolCallSnapshot[];
  readonly stagedExtensionKeys: readonly Loss[];
  readonly resolutionQueue: readonly ToolCall[];
  readonly hidden: readonly Loss[];
  readonly droppedPaths: readonly string[];
  readonly visibleRevision: number;
}

const NO_TOOL_CALL_DELTAS: readonly ChatCompletionsToolCallDelta[] = [];
const NO_TOOL_CALL_SNAPSHOTS: readonly ToolCallSnapshot[] = [];
const NO_LOSSES: readonly Loss[] = [];
const NO_TOOL_CALL_REFS: readonly ToolCall[] = [];
const NO_STRINGS: readonly string[] = [];

function toolExtensionLoss(path: string): Loss {
  return { path, field: "extra_content", reason: "unmapped-field" };
}

/** Incrementally converts Chat Completions chunks to IR stream events. */
export class ChatCompletionsStreamDecoder {
  readonly #modelMapper: ModelMapper | undefined;
  readonly #signatures: SignatureCollector | undefined;
  #losses: Loss[] = [];
  #stagedExtensions = new Map<Loss, ToolCall>();
  #resolutionQueue = new Set<ToolCall>();
  #hidden = new Set<Loss>();
  #visible: Loss[] | null = null;
  #visibleRevision = 0;
  #snapshot: Loss[] | null = null;
  #snapshotRevision = -1;
  #fresh: { index: number; loss: Loss }[] = [];
  #freshSeen = new Set<number>();
  #droppedPaths: string[] = [];
  readonly #toolCalls: ToolCall[] = [];
  #started = false;
  #role = "";
  #id = "";
  #nativeModel = "";
  #flushed = false;
  #finishSeen = false;
  #textOpen = false;
  #textIndex = 0;
  #thinkingOpen = false;
  #thinkingIndex = 0;
  #nextIrIndex = 0;
  #stopReason: StopReason = "other";
  #usage: Usage = { input_tokens: 0n, output_tokens: 0n };

  constructor(options: ChatCompletionsStreamDecoderOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#signatures = createSignatureCollector("", options);
  }

  Feed(chunk: ChatCompletionsChunk): readonly Event[] {
    const before = this.#losses.length;
    const snapshot = this.#takeSnapshot();
    try {
      const events = this.#feed(chunk);
      const added =
        this.#losses.length === before ? NO_LOSSES : this.#losses.slice(before);
      let dropped: string[] | undefined =
        added.length === 0 ? undefined : droppedUnits(added);
      let overrides: WeakMap<object, WireAuditSpec> | undefined;
      const deltas = chunk.choices[0]?.delta.tool_calls;
      if (deltas !== undefined) {
        for (let position = 0; position < deltas.length; position += 1) {
          if (!(position in deltas)) continue;
          const delta = deltas[position]!;
          const record = this.#toolCalls[delta.index];
          if (record?.skipped) {
            dropped ??= [];
            dropped.push(`choices[0].delta.tool_calls[${position}]`);
          } else if (record?.type !== undefined) {
            overrides ??= new WeakMap();
            overrides.set(delta, toolDeltaAuditShape(record.type));
          }
        }
      }
      const audit = auditWire(
        chunk,
        CHAT_CHUNK,
        dropped ?? NO_STRINGS,
        overrides,
        added.length > 0,
      );
      const produced =
        added.length === 0 && audit.losses.length === 0
          ? NO_LOSSES
          : mergeWireLosses(added, audit);
      // Truncate instead of copying the whole prefix: staged markers stay in
      // the array across chunks, so re-copying it every chunk would be
      // quadratic.
      this.#losses.length = before;
      for (const loss of produced) this.#losses.push(loss);
      this.#signatures?.observe(events);
      this.#finishToolExtensions(before);
      return events;
    } catch (error) {
      // A failed chunk commits nothing (spec/20 §2.6): buffered call
      // records, terminal state, and losses roll back so the caller can
      // correct and retry.
      this.#rollback(snapshot);
      throw error;
    }
  }

  #takeSnapshot(): ChatSnapshot {
    return {
      lossesLength: this.#losses.length,
      started: this.#started,
      role: this.#role,
      id: this.#id,
      nativeModel: this.#nativeModel,
      finishSeen: this.#finishSeen,
      stopReason: this.#stopReason,
      usage: this.#usage,
      textOpen: this.#textOpen,
      textIndex: this.#textIndex,
      thinkingOpen: this.#thinkingOpen,
      thinkingIndex: this.#thinkingIndex,
      nextIrIndex: this.#nextIrIndex,
      toolCalls:
        this.#toolCalls.length === 0
          ? NO_TOOL_CALL_SNAPSHOTS
          : this.#toolCalls.map((call) => ({
              ref: call,
              data: {
                id: call.id,
                name: call.name,
                ...(call.type === undefined ? {} : { type: call.type }),
                fragmentsLength: call.fragments.length,
                skipped: call.skipped,
                ...(call.signature === undefined
                  ? {}
                  : { signature: call.signature }),
                ...(call.extensions === undefined
                  ? {}
                  : { extensions: call.extensions }),
                ...(call.dirty === undefined ? {} : { dirty: call.dirty }),
              },
            })),
      stagedExtensionKeys:
        this.#stagedExtensions.size === 0
          ? NO_LOSSES
          : [...this.#stagedExtensions.keys()],
      resolutionQueue:
        this.#resolutionQueue.size === 0
          ? NO_TOOL_CALL_REFS
          : [...this.#resolutionQueue],
      hidden: this.#hidden.size === 0 ? NO_LOSSES : [...this.#hidden],
      droppedPaths:
        this.#droppedPaths.length === 0 ? NO_STRINGS : [...this.#droppedPaths],
      visibleRevision: this.#visibleRevision,
    };
  }

  #rollback(snapshot: ChatSnapshot): void {
    this.#losses.length = snapshot.lossesLength;
    this.#started = snapshot.started;
    this.#role = snapshot.role;
    this.#id = snapshot.id;
    this.#nativeModel = snapshot.nativeModel;
    this.#finishSeen = snapshot.finishSeen;
    this.#stopReason = snapshot.stopReason;
    this.#usage = snapshot.usage;
    this.#textOpen = snapshot.textOpen;
    this.#textIndex = snapshot.textIndex;
    this.#thinkingOpen = snapshot.thinkingOpen;
    this.#thinkingIndex = snapshot.thinkingIndex;
    this.#nextIrIndex = snapshot.nextIrIndex;
    this.#toolCalls.length = snapshot.toolCalls.length;
    for (const [index, record] of snapshot.toolCalls.entries()) {
      // Restore into the original record object so map keys stay valid.
      const call = record.ref;
      this.#toolCalls[index] = call;
      call.id = record.data.id;
      call.name = record.data.name;
      if (record.data.type !== undefined) call.type = record.data.type;
      else delete call.type;
      call.fragments.length = record.data.fragmentsLength;
      call.skipped = record.data.skipped;
      if (record.data.signature !== undefined)
        call.signature = record.data.signature;
      else delete call.signature;
      if (record.data.extensions !== undefined)
        call.extensions = record.data.extensions;
      else delete call.extensions;
      if (record.data.dirty !== undefined) call.dirty = record.data.dirty;
      else delete call.dirty;
    }
    for (const key of this.#stagedExtensions.keys())
      if (!snapshot.stagedExtensionKeys.includes(key))
        this.#stagedExtensions.delete(key);
    for (const entry of snapshot.resolutionQueue)
      this.#resolutionQueue.add(entry);
    for (const entry of [...this.#resolutionQueue])
      if (!snapshot.resolutionQueue.includes(entry))
        this.#resolutionQueue.delete(entry);
    for (const entry of snapshot.hidden) this.#hidden.add(entry);
    for (const entry of [...this.#hidden])
      if (!snapshot.hidden.includes(entry)) this.#hidden.delete(entry);
    this.#droppedPaths = [...snapshot.droppedPaths];
    // Cached visible-loss views and one-shot snapshots predate the rollback;
    // reset both revision guards so the next Losses() call rebuilds instead
    // of returning the cleared snapshot.
    this.#visible = null;
    this.#snapshot = null;
    this.#snapshotRevision = -1;
    this.#visibleRevision = snapshot.visibleRevision;
  }

  feedJSON(raw: string): readonly Event[] {
    return this.Feed(
      parseWireEvent(raw, CHAT_CHUNK, false) as ChatCompletionsChunk,
    );
  }

  #feed(chunk: ChatCompletionsChunk): readonly Event[] {
    if (this.#flushed) this.#lifecycle("chunk fed after stream flush");
    if (
      this.#started &&
      (chunk.id !== this.#id || chunk.model !== this.#nativeModel)
    )
      this.#lifecycle("chunk has a conflicting stream identity");
    if (chunk.usage !== undefined) {
      const usage: Usage = {
        input_tokens: parseUsageInteger(
          chunk.usage.prompt_tokens,
          "usage.prompt_tokens",
        ),
        output_tokens: parseUsageInteger(
          chunk.usage.completion_tokens,
          "usage.completion_tokens",
        ),
        ...(chunk.usage.prompt_tokens_details === undefined
          ? {}
          : {
              input_tokens_details: {
                cached_tokens: parseUsageInteger(
                  chunk.usage.prompt_tokens_details.cached_tokens,
                  "usage.prompt_tokens_details.cached_tokens",
                ),
                ...(chunk.usage.prompt_tokens_details.cache_write_tokens ===
                  undefined ||
                chunk.usage.prompt_tokens_details.cache_write_tokens === null
                  ? {}
                  : {
                      cache_write_tokens: parseUsageInteger(
                        chunk.usage.prompt_tokens_details.cache_write_tokens,
                        "usage.prompt_tokens_details.cache_write_tokens",
                      ),
                    }),
              },
            }),
        ...(chunk.usage.completion_tokens_details === undefined
          ? {}
          : {
              output_tokens_details: {
                reasoning_tokens: parseUsageInteger(
                  chunk.usage.completion_tokens_details.reasoning_tokens,
                  "usage.completion_tokens_details.reasoning_tokens",
                ),
              },
            }),
      };
      validateUsage(usage);
      this.#usage = usage;
    }
    const choice = chunk.choices[0];
    if (choice === undefined) return [];
    // delta.role is envelope metadata (spec/20 §3): the opening chunk
    // establishes the stream role; a later identical role is tolerated, while
    // any other non-empty role after start is a genuine conflict.
    if (!this.#started) {
      this.#role = choice.delta.role ?? "";
    } else if (
      choice.delta.role !== undefined &&
      choice.delta.role !== "" &&
      choice.delta.role !== this.#role
    ) {
      this.#lifecycle(
        this.#finishSeen
          ? "chunk stream restarted after finish_reason"
          : "chunk stream already started",
      );
    }
    const events: Event[] = [];
    if (!this.#started) {
      this.#started = true;
      this.#id = chunk.id;
      this.#nativeModel = chunk.model;
      events.push({
        type: "message_start",
        id: chunk.id,
        model: mapModel(this.#modelMapper, chunk.model),
      });
    }
    this.#recordToolCalls(choice.delta.tool_calls);
    if (choice.delta.reasoning_content !== undefined) {
      if (this.#textOpen) {
        events.push({ type: "content_block_stop", index: this.#textIndex });
        this.#textOpen = false;
      }
      if (!this.#thinkingOpen) {
        this.#thinkingOpen = true;
        this.#thinkingIndex = this.#nextIrIndex;
        this.#nextIrIndex += 1;
        events.push({
          type: "content_block_start",
          index: this.#thinkingIndex,
          block: { type: "thinking", thinking: "" },
        });
      }
      if (choice.delta.reasoning_content !== "")
        events.push({
          type: "content_block_delta",
          index: this.#thinkingIndex,
          delta: {
            type: "thinking_delta",
            text: choice.delta.reasoning_content,
          },
        });
    }
    if (choice.delta.content !== undefined) {
      if (this.#thinkingOpen) {
        events.push({ type: "content_block_stop", index: this.#thinkingIndex });
        this.#thinkingOpen = false;
      }
      if (!this.#textOpen) {
        this.#textOpen = true;
        this.#textIndex = this.#nextIrIndex;
        this.#nextIrIndex += 1;
        events.push({
          type: "content_block_start",
          index: this.#textIndex,
          block: { type: "text", text: "" },
        });
      }
      events.push({
        type: "content_block_delta",
        index: this.#textIndex,
        delta: { type: "text_delta", text: choice.delta.content },
      });
    }
    if (choice.finish_reason !== null) {
      if (this.#finishSeen) this.#lifecycle("duplicate finish_reason");
      this.#stopReason = this.#finish(choice.finish_reason);
      this.#finishSeen = true;
    }
    return events;
  }

  Flush(): readonly Event[] {
    if (this.#flushed) this.#lifecycle("stream flushed twice");
    if (!this.#finishSeen)
      this.#lifecycle("stream ended without finish_reason");
    this.#flushed = true;
    const events: Event[] = [];
    if (this.#thinkingOpen) {
      events.push({ type: "content_block_stop", index: this.#thinkingIndex });
      this.#thinkingOpen = false;
    }
    if (this.#textOpen) {
      events.push({ type: "content_block_stop", index: this.#textIndex });
      this.#textOpen = false;
    }
    let index = this.#nextIrIndex;
    for (const call of this.#toolCalls) {
      if (call.skipped) continue;
      if (call.id === undefined)
        this.#lifecycle(`tool_calls[${call.nativeIndex}] is missing final ID`);
      if (call.name === "")
        this.#lifecycle(
          `tool_calls[${call.nativeIndex}] is missing final function name`,
        );
      if (call.type === "custom") {
        events.push({
          type: "content_block_start",
          index,
          block: {
            type: "custom_tool_use",
            id: call.id,
            name: call.name,
            input: call.fragments.join(""),
          },
        });
        for (const fragment of call.fragments)
          events.push({
            type: "content_block_delta",
            index,
            delta: { type: "custom_tool_input_delta", text: fragment },
          });
        events.push({ type: "content_block_stop", index });
      } else {
        events.push({
          type: "content_block_start",
          index,
          block: {
            type: "tool_use",
            id: call.id,
            name: call.name,
            input: jsonText(call.fragments.join("")),
            ...(call.signature === undefined
              ? {}
              : { signature: call.signature }),
          },
        });
        for (const fragment of call.fragments)
          events.push({
            type: "content_block_delta",
            index,
            delta: {
              type: "input_json_delta",
              partial_json: jsonText(fragment),
            },
          });
        events.push({ type: "content_block_stop", index });
      }
      index += 1;
      this.#nextIrIndex = index;
    }
    events.push(
      {
        type: "message_delta",
        stop_reason: this.#stopReason,
        usage: this.#usage,
      },
      { type: "message_done" },
    );
    this.#signatures?.observe(events);
    return events;
  }

  SignatureBindings(): readonly SignatureBinding[] {
    return this.#signatures?.bindings() ?? [];
  }

  Losses(): readonly Loss[] {
    if (this.#visible === null)
      this.#visible = this.#losses.filter((loss) => !this.#hidden.has(loss));
    if (this.#snapshotRevision !== this.#visibleRevision) {
      // One snapshot per revision: repeated reads without a feed reuse it, so
      // later feeds cannot mutate a previously returned result.
      this.#snapshot = this.#visible.slice();
      this.#snapshotRevision = this.#visibleRevision;
    }
    this.#fresh = [];
    return this.#snapshot!;
  }

  /** Returns losses that became visible since the previous Losses() or
   * LossesSince() call, in cumulative source order (spec/20 §2.1). */
  LossesSince(): readonly Loss[] {
    const ordered = [...this.#fresh].sort((a, b) => a.index - b.index);
    this.#fresh = [];
    return ordered.map((entry) => entry.loss);
  }

  #pushFresh(index: number, loss: Loss): void {
    if (this.#freshSeen.has(index)) return;
    this.#freshSeen.add(index);
    this.#fresh.push({ index, loss });
  }

  #finishToolExtensions(before: number): void {
    if (this.#stagedExtensions.size !== 0) {
      for (let index = before; index < this.#losses.length; ) {
        const item = this.#losses[index]!;
        const call =
          item.field === "" ? this.#stagedExtensions.get(item) : undefined;
        if (call === undefined) {
          index++;
          continue;
        }
        const children: Loss[] = [];
        const childIndexes: number[] = [];
        for (let child = index + 1; child < this.#losses.length; child++) {
          const entry = this.#losses[child]!;
          const parent = entry.path.endsWith(`.${entry.field}`)
            ? entry.path.slice(0, -entry.field.length - 1)
            : entry.path;
          if (parent !== item.path && parent !== `${item.path}.google`) break;
          children.push(entry);
          childIndexes.push(child);
        }
        // Withhold the marker and its children until the slot binds.
        this.#hidden.add(item);
        for (const child of children) this.#hidden.add(child);
        (call.extensions ??= []).push({
          marker: item,
          markerIndex: index,
          children,
          childIndexes,
          parent: toolExtensionLoss(
            item.path.slice(0, -".extra_content".length),
          ),
        });
        index += 1 + children.length;
      }
      this.#stagedExtensions.clear();
    }

    // Native extension losses for an earlier entry of a slot dropped later in
    // this chunk are absorbed with the unit (spec/20 N-S-10).
    if (this.#droppedPaths.length !== 0) {
      const dropped = new Set(this.#droppedPaths);
      for (let index = before; index < this.#losses.length; index++) {
        const item = this.#losses[index]!;
        if (item.field === "extra_content" && dropped.has(item.path))
          this.#hidden.add(item);
      }
      this.#droppedPaths = [];
    }

    const tail = new Set(this.#losses.slice(before));
    let crossVisible = false;
    for (const call of this.#resolutionQueue) {
      call.dirty = false;
      const extensions = call.extensions ?? [];
      call.extensions = [];
      if (call.skipped) {
        for (const occurrence of extensions) {
          this.#hidden.add(occurrence.marker);
          for (const child of occurrence.children) this.#hidden.add(child);
        }
        continue;
      }
      for (const occurrence of extensions) {
        if (call.type === "custom") {
          Object.assign(occurrence.marker, occurrence.parent);
          this.#hidden.delete(occurrence.marker);
          this.#pushFresh(occurrence.markerIndex, occurrence.marker);
          if (!tail.has(occurrence.marker)) crossVisible = true;
          for (const child of occurrence.children) this.#hidden.add(child);
        } else {
          occurrence.children.forEach((child, position) => {
            this.#hidden.delete(child);
            this.#pushFresh(occurrence.childIndexes[position]!, child);
            if (!tail.has(child)) crossVisible = true;
          });
        }
      }
    }
    this.#resolutionQueue = new Set();
    for (let index = before; index < this.#losses.length; index++) {
      const loss = this.#losses[index]!;
      if (!this.#hidden.has(loss)) this.#pushFresh(index, loss);
    }
    if (crossVisible) {
      // Invalidate; the next read rebuilds once, so binding n deferred units
      // stays linear when losses are read at the end.
      this.#visible = null;
      this.#visibleRevision++;
      return;
    }
    if (this.#visible === null) return;
    let changed = false;
    for (let index = before; index < this.#losses.length; index++) {
      const loss = this.#losses[index]!;
      if (!this.#hidden.has(loss)) {
        this.#visible.push(loss);
        changed = true;
      }
    }
    if (changed) this.#visibleRevision++;
  }

  #queueResolution(call: ToolCall): void {
    if (call.dirty) return;
    call.dirty = true;
    this.#resolutionQueue.add(call);
  }

  #recordToolCalls(
    calls: readonly ChatCompletionsToolCallDelta[] | undefined,
  ): void {
    if (calls === undefined) return;
    calls.forEach((delta, position) => {
      if (
        !Number.isInteger(delta.index) ||
        delta.index < 0 ||
        delta.index > this.#toolCalls.length
      )
        this.#lifecycle(
          `tool_calls index ${delta.index} is not the next consecutive native index`,
        );
      let call = this.#toolCalls[delta.index];
      if (call === undefined) {
        call = {
          nativeIndex: delta.index,
          id: undefined,
          name: "",
          fragments: [],
          skipped: false,
        };
        this.#toolCalls.push(call);
      }
      if (delta.id != null && typeof delta.id !== "string")
        this.#lifecycle(`tool_calls[${delta.index}] id must be a string`);
      if (delta.id != null && delta.id !== "") {
        if (call.id !== undefined && call.id !== delta.id)
          this.#lifecycle(`tool_calls[${delta.index}] has conflicting IDs`);
        call.id = delta.id;
      }
      // A string type binds the variant; only an unbound slot infers it from
      // its own data, and a bound slot never changes variant on an omitted
      // type (spec/20 N-S-10).
      if (call.skipped) return;
      const wasBound = call.type !== undefined;
      if (delta.type === "custom" || delta.type === "function") {
        if (call.type !== undefined && call.type !== delta.type)
          this.#lifecycle(
            `tool_calls[${delta.index}] has conflicting tool types`,
          );
        call.type = delta.type;
      } else if (delta.type === undefined && call.type === undefined) {
        const customValue = delta.custom as unknown;
        if (
          customValue !== null &&
          typeof customValue === "object" &&
          !Array.isArray(customValue) &&
          !isJsonNumber(customValue)
        )
          call.type = "custom";
        else if (delta.function != null) call.type = "function";
      }
      if (
        delta.type !== undefined &&
        delta.type !== "function" &&
        delta.type !== "custom"
      ) {
        this.#losses.push({
          path: `choices[0].delta.tool_calls[${position}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: `Chat Completions streamed tool type ${JSON.stringify(delta.type)} has no IR equivalent`,
        });
        call.skipped = true;
      }
      if (call.skipped || (!wasBound && call.type !== undefined))
        this.#queueResolution(call);
      if (call.skipped) return;
      if (delta.extra_content !== undefined) {
        const { signature: sig, invalid } = classifyExtraContentValue(
          delta.extra_content,
        );
        const path = `choices[0].delta.tool_calls[${position}]`;
        if (invalid || call.type === "custom") {
          this.#losses.push(toolExtensionLoss(path));
        } else {
          if (call.type === undefined) {
            // The marker retains source order while the audit walks the children.
            const marker: Loss = {
              path: `${path}.extra_content`,
              field: "",
              reason: "unmapped-field",
            };
            this.#stagedExtensions.set(marker, call);
            this.#losses.push(marker);
          }
          if (sig !== undefined) call.signature = sig;
        }
      }
      if (call.type === "custom") {
        if (delta.custom?.name !== undefined) call.name += delta.custom.name;
        if (delta.custom?.input !== undefined)
          call.fragments.push(delta.custom.input);
        return;
      }
      if (delta.function == null) return;
      if (delta.function.name !== undefined) call.name += delta.function.name;
      if (delta.function.arguments !== undefined)
        call.fragments.push(delta.function.arguments);
    });
    // A slot dropped later in the same chunk absorbs losses recorded for its
    // earlier entries (spec/20 N-S-10).
    this.#droppedPaths = [];
    calls.forEach((delta, position) => {
      if (this.#toolCalls[delta.index]?.skipped)
        this.#droppedPaths.push(`choices[0].delta.tool_calls[${position}]`);
    });
  }

  #finish(reason: string): StopReason {
    switch (reason) {
      case "stop":
        return "end_turn";
      case "length":
        return "max_tokens";
      case "content_filter":
        return "refusal";
      case "tool_calls":
        return "tool_use";
      default:
        this.#losses.push({
          path: "choices[0]",
          field: "finish_reason",
          reason: "unmapped-value",
          detail: `Chat Completions finish_reason ${JSON.stringify(reason)} maps to other`,
        });
        return "other";
    }
  }
  #lifecycle(message: string): never {
    throw new OxaError("stream-lifecycle", `chatcompletions: ${message}`);
  }
}

export interface ChatCompletionsStreamEncoderOptions {
  readonly modelMapper?: ModelMapper;
  /** N-CC-18: opts tool-call signatures into extra_content; default off. */
  readonly geminiCompatOutput?: boolean;
  /** Enables the non-document terminal companion on message_delta input. */
  readonly terminalFacts?: boolean;
}

type EncoderBlock =
  | {
      readonly kind: "text";
      readonly index: number;
      citationLossSeen?: boolean;
    }
  | { readonly kind: "redacted_thinking"; readonly index: number }
  | {
      readonly kind: "custom";
      readonly index: number;
      readonly blockType:
        | "custom_tool_result"
        | "apply_patch_tool_use"
        | "apply_patch_tool_result"
        | "compaction_item"
        | "server_tool_use"
        | "web_search_tool_result";
    }
  | {
      readonly kind: "thinking";
      readonly index: number;
      sawSignatureDelta: boolean;
    }
  | {
      readonly kind: "tool";
      readonly index: number;
      readonly id: string;
      readonly name: string;
      readonly input: string;
      readonly nativeIndex: number;
      readonly fragments: string[];
      readonly toolType?: "function" | "custom";
      started: boolean;
      signature?: string;
      signatureEmitted?: boolean;
    };

/** Incrementally converts IR stream events to Chat Completions chunks. */
export class ChatCompletionsStreamEncoder {
  readonly #modelMapper: ModelMapper | undefined;
  readonly #geminiCompatOutput: boolean;
  #id = "";
  #model = "";
  #started = false;
  #finished = false;
  #done = false;
  #active: EncoderBlock | undefined;
  #nextIrIndex = 0;
  #nextNativeTool = 0;
  #toolSeen = false;
  #orderingDegrade = false;
  #pendingTools: ChatCompletionsChunk[] = [];
  #eventOrdinal = 0;
  #partSignatureLossSeen = false;
  #toolSignatureLossOrdinal: number | undefined;
  #toolSignatureLossEmitted = false;
  #partSignatureDeltaSeen = false;
  #terminalFacts = false;
  #terminalRefused = false;
  #callBlocksSeen = false;

  constructor(options: ChatCompletionsStreamEncoderOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#geminiCompatOutput = options.geminiCompatOutput === true;
    this.#terminalFacts = options.terminalFacts === true;
  }

  Apply(event: Event): ConversionResult<readonly ChatCompletionsChunk[]> {
    if (this.#terminalRefused && event.type !== "message_done")
      this.#lifecycle("event after a refused terminal");
    if (this.#done || (this.#finished && event.type !== "message_done"))
      this.#lifecycle("event applied after stream termination");
    const ordinal = this.#eventOrdinal++;
    switch (event.type) {
      case "message_start":
        if (this.#started) this.#lifecycle("duplicate message_start");
        this.#started = true;
        this.#id = event.id;
        this.#model = mapModel(this.#modelMapper, event.model);
        return this.#result([this.#chunk({ role: "assistant" })]);
      case "content_block_start": {
        this.#partSignatureDeltaSeen = false;
        this.#toolSignatureLossEmitted = false;
        this.#toolSignatureLossOrdinal = undefined;
        const result = this.#startBlock(event, ordinal);
        if (classifyToolCalls([event.block]).any) this.#callBlocksSeen = true;
        const hasSignature =
          (event.block.type === "text" || event.block.type === "thinking") &&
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
          this.#active !== undefined &&
          event.index === this.#active.index &&
          (this.#active.kind === "text" ||
            this.#active.kind === "thinking" ||
            (this.#active.kind === "tool" &&
              this.#active.toolType !== "custom"))
        ) {
          if (event.delta.type === "signature_delta") {
            if (this.#partSignatureDeltaSeen)
              this.#lifecycle("duplicate signature_delta");
            this.#partSignatureDeltaSeen = true;
            if (this.#active.kind === "tool") {
              return this.#queueToolSignature(
                this.#active,
                event.delta.signature,
                ordinal,
              );
            }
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
        return this.#delta(event, ordinal);
      }
      case "content_block_stop":
        return this.#stopBlock(event.index);
      case "message_delta":
        try {
          return this.#terminal(
            event.stop_reason,
            event.usage,
            this.#terminalFacts ? event.terminal : undefined,
            event.resumption,
          );
        } catch (error) {
          this.#eventOrdinal--;
          throw error;
        }
      case "message_done":
        if (!this.#finished)
          this.#lifecycle("message_done out of grammar order");
        this.#done = true;
        return this.#result([]);
    }
  }

  #startBlock(
    event: Extract<Event, { type: "content_block_start" }>,
    ordinal: number,
  ): ConversionResult<readonly ChatCompletionsChunk[]> {
    if (!this.#started || this.#active !== undefined)
      this.#lifecycle("content_block_start out of grammar order");
    validateBlockStandardFields(event.block, `events[${ordinal}].block`);
    if (event.index !== this.#nextIrIndex)
      this.#lifecycle(
        `content_block_start index ${event.index}, want ${this.#nextIrIndex}`,
      );
    this.#nextIrIndex += 1;
    if (event.block.type === "text") {
      if (this.#toolSeen) this.#orderingDegrade = true;
      this.#active = {
        kind: "text",
        index: event.index,
        citationLossSeen: false,
      };
      const losses: Loss[] = [
        ...phaseOmissions(`events[${ordinal}].block.phase`, event.block.phase),
      ];
      if (event.block.citations && event.block.citations.length > 0) {
        this.#active.citationLossSeen = true;
        losses.push({
          path: `events[${ordinal}].block.citations`,
          field: "citations",
          reason: "unsupported-semantic",
          detail:
            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
        });
      }
      return {
        value:
          event.block.text === ""
            ? []
            : [this.#chunk({ content: event.block.text })],
        losses,
      };
    }
    if (event.block.type === "web_search_call") {
      this.#active = { kind: "redacted_thinking", index: event.index };
      return {
        value: [],
        losses: [
          {
            path: `events[${ordinal}].block`,
            field: "type",
            reason: "unsupported-semantic",
            detail:
              "Responses web_search_call has no Chat Completions equivalent",
          },
        ],
      };
    }
    if (event.block.type === "encrypted_content") {
      this.#active = { kind: "redacted_thinking", index: event.index };
      return {
        value: [],
        losses: [
          {
            path: `events[${ordinal}].block`,
            field: "type",
            reason: "unsupported-semantic",
            detail: ENCRYPTED_CONTENT_LOSS_DETAIL,
          },
        ],
      };
    }
    if (event.block.type === "redacted_thinking") {
      this.#active = { kind: "redacted_thinking", index: event.index };
      return {
        value: [],
        losses: [
          {
            path: `events[${ordinal}].block`,
            field: "type",
            reason: "unsupported-semantic",
            detail:
              "anthropic encrypted thinking replay state; the target face cannot preserve this block",
          },
        ],
      };
    }
    if (event.block.type === "thinking") {
      this.#active = {
        kind: "thinking",
        index: event.index,
        sawSignatureDelta: false,
      };
      return {
        value:
          event.block.thinking === ""
            ? []
            : [this.#chunk({ reasoning_content: event.block.thinking })],
        losses: [
          ...thinkingKindOmissions(
            `events[${ordinal}].block.kind`,
            event.block.kind,
          ),
        ],
      };
    }
    if (event.block.type === "custom_tool_use") {
      if (event.block.id === "" || event.block.name === "")
        this.#lifecycle("custom_tool_use requires nonempty id and name");
      this.#active = {
        kind: "tool",
        index: event.index,
        id: event.block.id,
        name: event.block.name,
        input: event.block.input,
        nativeIndex: this.#nextNativeTool++,
        fragments: [],
        toolType: "custom",
        started: false,
      };
      this.#toolSeen = true;
      return this.#result([]);
    }
    if (
      event.block.type === "custom_tool_result" ||
      event.block.type === "apply_patch_tool_use" ||
      event.block.type === "apply_patch_tool_result" ||
      event.block.type === "compaction_item" ||
      event.block.type === "server_tool_use" ||
      event.block.type === "web_search_tool_result"
    ) {
      if (
        event.block.type === "custom_tool_result" &&
        event.block.tool_use_id === ""
      )
        this.#lifecycle("custom_tool_result requires nonempty tool_use_id");
      this.#active = {
        kind: "custom",
        index: event.index,
        blockType: event.block.type,
      };
      const detail =
        event.block.type === "compaction_item"
          ? COMPACTION_ITEM_LOSS_DETAIL
          : event.block.type === "server_tool_use" ||
              event.block.type === "web_search_tool_result"
            ? WEB_SEARCH_HISTORY_LOSS_DETAIL
            : undefined;
      return {
        value: [],
        losses: [
          {
            path: `events[${ordinal}].block`,
            field: "type",
            reason: "unsupported-semantic",
            ...(detail !== undefined ? { detail } : {}),
          },
        ],
      };
    }
    if (event.block.type !== "tool_use")
      this.#lifecycle(`unsupported content block ${event.block.type}`);
    if (event.block.id === "" || event.block.name === "")
      this.#lifecycle("tool_use requires nonempty id and name");
    this.#active = {
      kind: "tool",
      index: event.index,
      id: event.block.id,
      name: event.block.name,
      input: event.block.input,
      nativeIndex: this.#nextNativeTool++,
      fragments: [],
      started: false,
      ...(event.block.signature === undefined
        ? {}
        : { signature: event.block.signature }),
    };
    this.#toolSeen = true;
    if (event.block.signature !== undefined && event.block.signature !== "") {
      if (!this.#geminiCompatOutput) {
        if (!this.#toolSignatureLossEmitted) {
          this.#toolSignatureLossEmitted = true;
          this.#toolSignatureLossOrdinal = ordinal;
          return {
            value: [],
            losses: [
              {
                path: `events[${ordinal}].block`,
                field: "signature",
                reason: "unmapped-field",
              },
            ],
          };
        }
      }
    }
    return this.#result([]);
  }

  #delta(
    event: Extract<Event, { type: "content_block_delta" }>,
    ordinal: number,
  ): ConversionResult<readonly ChatCompletionsChunk[]> {
    if (this.#active === undefined || event.index !== this.#active.index)
      this.#lifecycle("content_block_delta out of grammar order");
    if (this.#active.kind === "text") {
      if (event.delta.type === "text_delta") {
        return this.#result([this.#chunk({ content: event.delta.text })]);
      }
      if (event.delta.type === "citation_delta") {
        if (!this.#active.citationLossSeen) {
          this.#active.citationLossSeen = true;
          return {
            value: [],
            losses: [
              {
                path: `events[${ordinal}].delta.citation`,
                field: "citations",
                reason: "unsupported-semantic",
                detail:
                  "anthropic text citations; the target face cannot preserve source locations and replay metadata",
              },
            ],
          };
        }
        return this.#result([]);
      }
      this.#lifecycle("text block received non-text delta");
    }
    if (this.#active.kind === "redacted_thinking") {
      this.#lifecycle("RedactedThinkingBlock received unexpected delta");
    }
    if (this.#active.kind === "custom") {
      this.#lifecycle("delta does not match skipped custom block");
    }
    if (this.#active.kind === "thinking") {
      if (event.delta.type === "thinking_delta") {
        if (this.#active.sawSignatureDelta)
          this.#lifecycle("thinking_delta after signature_delta");
        return this.#result([
          this.#chunk({ reasoning_content: event.delta.text }),
        ]);
      }
      this.#lifecycle("thinking block received non-thinking delta");
    }
    if (this.#active.kind === "tool") {
      if (this.#active.toolType === "custom") {
        if (event.delta.type !== "custom_tool_input_delta")
          this.#lifecycle("custom tool block received non-custom-input delta");
        const fragment = event.delta.text;
        this.#active.fragments.push(fragment);
        this.#queueCustomToolArguments(this.#active, fragment);
        return this.#result([]);
      }
      if (event.delta.type !== "input_json_delta")
        this.#lifecycle("tool block received non-input-json delta");
      const fragment = event.delta.partial_json as string;
      this.#active.fragments.push(fragment);
      this.#queueToolArguments(this.#active, fragment);
      return this.#result([]);
    }
    return this.#result([]);
  }

  #stopBlock(index: number): ConversionResult<readonly ChatCompletionsChunk[]> {
    if (this.#active === undefined || index !== this.#active.index)
      this.#lifecycle("content_block_stop out of grammar order");
    if (this.#active.kind === "custom") {
      this.#active = undefined;
      return this.#result([]);
    }
    if (this.#active.kind === "redacted_thinking") {
      this.#active = undefined;
      return this.#result([]);
    }
    if (this.#active.kind === "tool") {
      if (this.#active.fragments.length === 0) {
        this.#active.fragments.push(this.#active.input);
        if (this.#active.toolType === "custom") {
          this.#queueCustomToolArguments(this.#active, this.#active.input);
        } else {
          this.#queueToolArguments(this.#active, this.#active.input);
        }
      }
      if (this.#active.fragments.join("") !== this.#active.input)
        this.#lifecycle("tool_use input does not equal concatenated fragments");
    }
    this.#active = undefined;
    return this.#result([]);
  }

  #terminal(
    stopReason: StopReason,
    usage: Usage,
    terminal?: Terminal,
    resumption?: Resumption,
  ): ConversionResult<readonly ChatCompletionsChunk[]> {
    if (!this.#started || this.#active !== undefined)
      this.#lifecycle("message_delta out of grammar order");
    validateUsage(usage);
    if (this.#terminalFacts && terminal !== undefined) {
      validateTerminal(terminal, stopReason);
      switch (terminal.category) {
        case "completed":
        case "refusal":
          break;
        case "requires_action":
          if (!this.#callBlocksSeen)
            this.#lifecycle("requires_action terminal has no call block");
          if (!this.#toolSeen) {
            this.#terminalRefused = true;
            this.#finished = true;
            return {
              value: [],
              losses: [terminalNotEncodableLoss(terminal)],
            };
          }
          break;
        default:
          this.#terminalRefused = true;
          this.#finished = true;
          return { value: [], losses: [terminalNotEncodableLoss(terminal)] };
      }
    }
    const inputTokens = encodeUsageInteger(
      usage.input_tokens,
      "usage.input_tokens",
    );
    const outputTokens = encodeUsageInteger(
      usage.output_tokens,
      "usage.output_tokens",
    );
    const losses: Loss[] = [];
    let effectiveStopReason = stopReason;
    if (stopReason === "tool_use" && !this.#toolSeen) {
      effectiveStopReason = "end_turn";
      losses.push({
        path: "stop_reason",
        field: "stop_reason",
        reason: "degraded",
      });
    }
    const finishReason = this.#finishReason(effectiveStopReason, losses);
    losses.push(...cacheWriteDetailsOmissions(usage));
    if (resumption !== undefined)
      losses.push({
        path: "stop_details.resumption",
        field: "resumption",
        reason: "unsupported-semantic",
        detail: RESUMPTION_LOSS_DETAIL,
      });
    if (this.#orderingDegrade)
      losses.push({
        path: "events",
        field: "ordering",
        reason: "degraded",
        detail:
          "N-S-10: the text block after a tool block is normalized ahead of the tool calls; IR source order is not preserved",
      });
    const chunks = this.#pendingTools;
    this.#pendingTools = [];
    chunks.push({
      id: this.#id,
      object: "chat.completion.chunk",
      created: 0,
      model: this.#model,
      choices: [{ index: 0, delta: {}, finish_reason: finishReason }],
      usage: {
        prompt_tokens: inputTokens,
        completion_tokens: outputTokens,
        total_tokens: derivedUsageTotal(inputTokens, outputTokens),
        ...(usage.input_tokens_details === undefined
          ? {}
          : {
              prompt_tokens_details: {
                cached_tokens: encodeUsageInteger(
                  usage.input_tokens_details.cached_tokens,
                  "usage.input_tokens_details.cached_tokens",
                ),
                ...(usage.input_tokens_details.cache_write_tokens === undefined
                  ? {}
                  : {
                      cache_write_tokens: encodeUsageInteger(
                        usage.input_tokens_details.cache_write_tokens,
                        "usage.input_tokens_details.cache_write_tokens",
                      ),
                    }),
              },
            }),
        ...(usage.output_tokens_details === undefined
          ? {}
          : {
              completion_tokens_details: {
                reasoning_tokens: encodeUsageInteger(
                  usage.output_tokens_details.reasoning_tokens,
                  "usage.output_tokens_details.reasoning_tokens",
                ),
              },
            }),
      },
    });
    this.#finished = true;
    return { value: chunks, losses };
  }

  #queueToolArguments(
    block: Extract<EncoderBlock, { kind: "tool" }>,
    arguments_: string,
  ): void {
    const emitSignature =
      this.#geminiCompatOutput &&
      !block.started &&
      block.signature !== undefined &&
      block.signatureEmitted !== true;
    const toolCall: ChatCompletionsToolCallDelta = !block.started
      ? {
          index: block.nativeIndex,
          id: block.id,
          type: "function",
          function: { name: block.name, arguments: arguments_ },
          ...(emitSignature
            ? {
                extra_content: {
                  google: { thought_signature: block.signature! },
                },
              }
            : {}),
        }
      : { index: block.nativeIndex, function: { arguments: arguments_ } };
    if (emitSignature) block.signatureEmitted = true;
    block.started = true;
    this.#pendingTools.push(this.#chunk({ tool_calls: [toolCall] }));
  }

  // Carries a tool-block signature that arrives as a signature_delta rather than
  // on the block start. A block-start signature is authoritative, so this is
  // absorbed when the block already carries one; otherwise it emits a
  // supplemental tool_calls delta carrying extra_content.google.thought_signature.
  #queueToolSignature(
    block: Extract<EncoderBlock, { kind: "tool" }>,
    signature: string,
    ordinal: number,
  ): ConversionResult<readonly ChatCompletionsChunk[]> {
    if (
      signature === "" ||
      block.signature !== undefined ||
      block.signatureEmitted === true
    )
      return this.#result([]);
    if (!this.#geminiCompatOutput) {
      if (!this.#toolSignatureLossEmitted) {
        this.#toolSignatureLossEmitted = true;
        this.#toolSignatureLossOrdinal = ordinal;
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
      return this.#result([]);
    }
    if (!block.started) {
      // No declaration emitted yet: attach to the first (synthesized) argument
      // delta so extra_content never precedes id/type/function.
      block.signature = signature;
      return this.#result([]);
    }
    block.signatureEmitted = true;
    this.#pendingTools.push(
      this.#chunk({
        tool_calls: [
          {
            index: block.nativeIndex,
            extra_content: { google: { thought_signature: signature } },
          },
        ],
      }),
    );
    return this.#result([]);
  }

  #queueCustomToolArguments(
    block: Extract<EncoderBlock, { kind: "tool" }>,
    input: string,
  ): void {
    const toolCall: ChatCompletionsToolCallDelta = !block.started
      ? {
          index: block.nativeIndex,
          id: block.id,
          type: "custom",
          custom: { name: block.name, input },
        }
      : { index: block.nativeIndex, custom: { input } };
    block.started = true;
    this.#pendingTools.push(this.#chunk({ tool_calls: [toolCall] }));
  }

  #chunk(delta: ChatCompletionsDelta): ChatCompletionsChunk {
    return {
      id: this.#id,
      object: "chat.completion.chunk",
      created: 0,
      model: this.#model,
      choices: [{ index: 0, delta, finish_reason: null }],
    };
  }

  #result(
    value: readonly ChatCompletionsChunk[],
  ): ConversionResult<readonly ChatCompletionsChunk[]> {
    return { value, losses: [] };
  }

  #finishReason(stopReason: StopReason, losses: Loss[]): string {
    switch (stopReason) {
      case "end_turn":
        return "stop";
      case "max_tokens":
        return "length";
      case "refusal":
        return "content_filter";
      case "tool_use":
        return "tool_calls";
      case "stop_sequence":
        losses.push({
          path: "",
          field: "stop_sequence",
          reason: "unmapped-value",
          detail:
            'Chat Completions finish_reason "stop" does not identify the matched stop sequence',
        });
        return "stop";
      default:
        this.#lifecycle(
          `stop reason ${JSON.stringify(stopReason)} has no Chat Completions equivalent`,
        );
    }
  }

  #lifecycle(message: string): never {
    throw new OxaError("stream-lifecycle", `chatcompletions: ${message}`);
  }
}
