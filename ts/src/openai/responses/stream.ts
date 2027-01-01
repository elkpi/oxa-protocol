import { OxaError } from "../../error.js";
import {
  encodeCacheWriteTokensDetails,
  encodeUsageInteger,
  parseUsageInteger,
  presentMessagePhase,
  validateBlockStandardFields,
  terminalNotEncodableLoss,
  validateTerminal,
  validateUsage,
  validateWebCitation,
  type ApplyPatchOperation,
  type Block,
  type Event,
  type MessagePhase,
  type Resumption,
  type StopReason,
  type Terminal,
  type Usage,
  type WebCitation,
} from "../../ir/index.js";
import { RESUMPTION_LOSS_DETAIL } from "../../ir/native.js";
import {
  isJsonNumber,
  jsonText,
  parseJson,
  type JsonObject,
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
import { RESPONSES_STREAM_EVENT } from "./audit.js";
import {
  inspectWebSearchCall,
  validateWebSearchExtra,
} from "../../ir/web-search.js";
import { decodeWebSearchCall, deriveTerminal } from "./nonstream.js";
import {
  decodeCacheWriteTokensDetails,
  decodeMessagePhase,
} from "./standard-fields.js";
import type {
  ApplyPatchOperationWire,
  ResponsesOutputContentPart,
  ResponsesOutputItem,
  ResponsesReasoningTextPart,
  ResponsesOutputTextPart,
  ResponsesResponse,
  ResponsesStreamEvent,
} from "./types.js";

export interface ResponsesStreamDecoderOptions {
  readonly modelMapper?: ModelMapper;
  /** Enables the non-document terminal companion on the final message_delta
   * and the event-type/status consistency check it depends on. */
  readonly terminalFacts?: boolean;
}

interface FunctionCallState {
  readonly itemId: string;
  readonly outputIndex: number;
  readonly callId: string;
  readonly name: string;
  readonly fragments: string[];
  argumentsDone: boolean;
}
interface CustomCallState {
  readonly itemId: string;
  readonly outputIndex: number;
  readonly callId: string;
  readonly name: string;
  readonly fragments: string[];
  readonly snapshots: string[];
  sawDelta: boolean;
}
interface ApplyPatchCallState {
  readonly itemId: string;
  readonly outputIndex: number;
  readonly callId: string;
  readonly status: string;
  readonly operation: ApplyPatchOperationWire;
}
interface ApplyPatchResultState {
  readonly itemId: string;
  readonly outputIndex: number;
  readonly callId: string;
  readonly status: string;
  readonly output?: string | undefined;
}

type SkippedUnit =
  | {
      readonly kind: "item";
      readonly outputIndex: number;
      readonly itemId: string;
    }
  | {
      readonly kind: "part";
      readonly outputIndex: number;
      readonly itemId: string;
      readonly contentIndex: number;
      readonly member: "content" | "summary";
    };

interface MessagePhaseState {
  phase: string;
  set: boolean;
  unknownReported: boolean;
  lateReported: boolean;
}

const NO_LOSSES: readonly Loss[] = [];
const NO_STRINGS: readonly string[] = [];

function emptyMessagePhaseState(): MessagePhaseState {
  return { phase: "", set: false, unknownReported: false, lateReported: false };
}

function contentPartText(part: ResponsesOutputContentPart): string {
  return "text" in part && typeof part.text === "string" ? part.text : "";
}

function contentPartType(part: ResponsesOutputContentPart): string {
  const type = (part as { readonly type?: unknown }).type;
  return typeof type === "string" ? type : "";
}

interface ReasoningSnapshotPending {
  readonly outputIndex: number;
  readonly index: number;
  readonly member: "content" | "summary";
  readonly partType: string;
}

interface ReasoningSnapshotResult {
  readonly losses: Loss[];
  readonly pending: ReasoningSnapshotPending[];
}

/** Incrementally converts Responses event objects to IR stream events. */
// A token count inside a usage detail object; a present value that is not an
// integer is a structural error (spec/11 §4).
function usageDetailInteger(value: bigint | JsonValue, path: string): bigint {
  if (typeof value !== "bigint" && !isJsonNumber(value))
    throw new OxaError(
      "type-violation",
      `responses: ${path} must be an integer`,
    );
  return parseUsageInteger(value, path);
}

export class ResponsesStreamDecoder {
  readonly #modelMapper: ModelMapper | undefined;
  #losses: Loss[] = [];
  #started = false;
  #terminated = false;
  #flushed = false;
  #nextOutputIndex = 0;
  #nextBlockIndex = 0;
  #itemOpen = false;
  #skipped: SkippedUnit | undefined;
  // Streamed item identities let a terminal snapshot be matched by id and
  // type rather than array position, and skipped parts remember their native
  // type so a reused snapshot position is not absorbed (spec/20 N-S-3).
  readonly #itemIdentities = new Map<
    number,
    { readonly id: string; readonly kind: string }
  >();
  readonly #skippedItems = new Set<number>();
  readonly #skippedParts = new Map<
    number,
    Map<
      string,
      {
        readonly member: "content" | "summary";
        readonly partType: string;
        readonly index: number;
      }
    >
  >();
  // Delivered recognized reasoning parts and their accumulated text, keyed by
  // output index and member-local part index (spec/20 N-S-11).
  readonly #reasoningParts = new Map<
    number,
    Map<
      string,
      {
        readonly member: "content" | "summary";
        readonly partType: string;
        readonly index: number;
        text: string;
      }
    >
  >();
  #itemType = "";
  #itemId = "";
  #skippedCallId = "";
  #reasoningOpen = false;
  #reasoningPartsSeen = false;
  #reasoningTextDoneSeen = false;
  #outputIndex = 0;
  #nextContentIndex = 0;
  #nextSummaryIndex = 0;
  #activeMember: "" | "content" | "summary" = "";
  #itemPhase: MessagePhase | "" = "";
  readonly #itemPhases = new Map<number, MessagePhaseState>();
  #functionCall: FunctionCallState | undefined;
  #customCall: CustomCallState | undefined;
  #applyPatchCall: ApplyPatchCallState | undefined;
  #applyPatchResult: ApplyPatchResultState | undefined;
  readonly #completedItems = new Map<string, ResponsesOutputItem>();
  #toolUseSeen = false;
  #blockOpen = false;
  #blockIndex = 0;
  #contentIndex = 0;
  #textDone = false;
  #refusalSeen = false;
  #terminalFacts = false;

  constructor(options: ResponsesStreamDecoderOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#terminalFacts = options.terminalFacts === true;
  }

  Feed(event: ResponsesStreamEvent): readonly Event[] {
    const before = this.#losses.length;
    const events = this.#feed(event);
    const added =
      this.#losses.length === before ? NO_LOSSES : this.#losses.slice(before);
    let dropped: string[] | undefined =
      added.length === 0 ? undefined : droppedUnits(added);
    // A skipped unit stays open across its done and snapshot events; absorb
    // its source members wherever this event carries them, without absorbing
    // a later supported part (spec/20 N-S-3).
    const absorbed = this.#absorbedEventPaths(event);
    if (absorbed !== undefined) {
      dropped ??= [];
      for (const path of absorbed) dropped.push(path);
    }
    const audit = auditWire(
      event,
      RESPONSES_STREAM_EVENT,
      dropped ?? NO_STRINGS,
      undefined,
      added.length > 0,
    );
    const produced =
      added.length === 0 && audit.losses.length === 0
        ? NO_LOSSES
        : mergeWireLosses(added, audit);
    this.#losses.length = before;
    for (const loss of produced) this.#losses.push(loss);
    return events;
  }

  feedJSON(raw: string): readonly Event[] {
    return this.Feed(
      parseWireEvent(
        raw,
        RESPONSES_STREAM_EVENT,
        false,
      ) as ResponsesStreamEvent,
    );
  }

  #feed(event: ResponsesStreamEvent): readonly Event[] {
    if (this.#flushed) this.#lifecycle("event fed after stream flush");
    if (this.#terminated) this.#lifecycle("event fed after terminal response");

    if (
      this.#customCall !== undefined &&
      (event.type.startsWith("response.content_part.") ||
        event.type.startsWith("response.output_text.") ||
        event.type.startsWith("response.reasoning_summary_") ||
        event.type.startsWith("response.reasoning_text."))
    ) {
      this.#lifecycle("content event on custom tool item");
    }
    if (
      (this.#applyPatchCall !== undefined ||
        this.#applyPatchResult !== undefined) &&
      (event.type.startsWith("response.content_part.") ||
        event.type.startsWith("response.output_text.") ||
        event.type.startsWith("response.reasoning_summary_") ||
        event.type.startsWith("response.reasoning_text.") ||
        event.type.startsWith("response.function_call_arguments.") ||
        event.type.startsWith("response.custom_tool_call_input."))
    ) {
      this.#lifecycle("content or delta event on apply patch item");
    }

    switch (event.type) {
      case "response.created":
        if (this.#started) this.#lifecycle("duplicate response.created");
        if (event.response === undefined)
          this.#lifecycle("response.created without response");
        this.#started = true;
        return [
          {
            type: "message_start",
            id: event.response.id,
            model: mapModel(this.#modelMapper, event.response.model),
          },
        ];
      case "response.output_item.added":
        return this.#itemAdded(event);
      case "response.reasoning_summary_part.added":
        return this.#reasoningPartAdded(event);
      case "response.reasoning_summary_text.delta":
        return this.#reasoningTextDelta(event);
      case "response.reasoning_summary_text.done":
        return this.#reasoningTextDone(event);
      case "response.reasoning_summary_part.done":
        return this.#reasoningPartDone(event);
      case "response.reasoning_text.delta":
        return this.#reasoningContentDelta(event);
      case "response.reasoning_text.done":
        return this.#reasoningContentDone(event);
      case "response.custom_tool_call_input.delta":
        return this.#customInputDelta(event);
      case "response.custom_tool_call_input.done":
        return this.#customInputDone(event);
      case "response.function_call_arguments.delta":
        return this.#argumentDelta(event);
      case "response.function_call_arguments.done":
        return this.#argumentDone(event);
      case "response.content_part.added":
        return this.#partAdded(event);
      case "response.output_text.delta":
        return this.#textDelta(event);
      case "response.output_text.done":
        return this.#textDoneEvent(event);
      case "response.content_part.done":
        return this.#partDone(event);
      case "response.output_item.done":
        return this.#itemDone(event);
      case "response.completed":
      case "response.incomplete":
      case "response.failed":
        return this.#terminal(event);
      default:
        if (this.#skipped !== undefined && this.#hasNativeUnitIdentity(event)) {
          this.#requireSkippedDescendant(event, this.#skipped);
          return [];
        }
        this.#requireUnknownEventIdentity(event);
        this.#losses.push({
          path: "type",
          field: "type",
          reason: "unsupported-semantic",
          detail: `Responses stream event type ${JSON.stringify(event.type)} is not decoded in the Responses stream profile`,
        });
        return [];
    }
  }

  Flush(): readonly Event[] {
    if (this.#flushed) this.#lifecycle("stream flushed twice");
    if (!this.#terminated)
      this.#lifecycle("stream ended without a terminal response event");
    this.#flushed = true;
    return [];
  }

  Losses(): readonly Loss[] {
    return this.#losses;
  }

  #itemAdded(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireStarted(event.type);
    if (this.#itemOpen)
      this.#lifecycle("response.output_item.added with an item still open");
    const index = this.#outputIndexOf(event);
    if (index !== this.#nextOutputIndex)
      this.#lifecycle(
        `output_item.added output_index ${index}, want ${this.#nextOutputIndex}`,
      );
    if (event.item === undefined)
      this.#lifecycle("response.output_item.added without item");
    this.#nextOutputIndex += 1;
    this.#itemOpen = true;
    this.#itemType = event.item.type;
    this.#itemId = event.item.id ?? event.item_id ?? "";
    this.#outputIndex = index;
    this.#itemIdentities.set(index, {
      id: this.#itemId,
      kind: event.item.type,
    });
    this.#skipped = undefined;
    this.#skippedCallId = "";
    this.#nextContentIndex = 0;
    this.#nextSummaryIndex = 0;
    this.#reasoningPartsSeen = false;
    this.#activeMember = "";
    this.#itemPhase = "";
    this.#functionCall = undefined;
    this.#customCall = undefined;
    this.#applyPatchCall = undefined;
    this.#applyPatchResult = undefined;
    if (event.item.type === "message" && event.item.role === "assistant") {
      const state = emptyMessagePhaseState();
      if (event.item.phase !== undefined && event.item.phase !== null) {
        const result = decodeMessagePhase(event.item.phase, `output[${index}]`);
        this.#losses.push(...result.losses);
        this.#itemPhase = result.phase ?? "";
        state.phase = result.phase ?? "";
        state.set = result.phase !== undefined;
        state.unknownReported = result.losses.length > 0;
      }
      this.#itemPhases.set(index, state);
      return [];
    }
    if (event.item.type === "web_search_call") {
      return [];
    }
    if (event.item.type === "compaction") {
      return [];
    }
    if (event.item.type === "reasoning") {
      this.#reasoningOpen = true;
      this.#reasoningPartsSeen = false;
      return [];
    }
    if (event.item.type === "apply_patch_call") {
      const callId = event.item.call_id ?? "";
      if (
        this.#itemId === "" ||
        callId === "" ||
        event.item.status === undefined ||
        event.item.operation === undefined
      )
        this.#lifecycle(
          "apply_patch_call requires id, call_id, status, and operation",
        );
      this.#applyPatchCall = {
        itemId: this.#itemId,
        outputIndex: index,
        callId,
        status: event.item.status,
        operation: event.item.operation,
      };
      return [];
    }
    if (event.item.type === "apply_patch_call_output") {
      const callId = event.item.call_id ?? "";
      if (
        this.#itemId === "" ||
        callId === "" ||
        event.item.status === undefined
      )
        this.#lifecycle(
          "apply_patch_call_output requires id, call_id, and status",
        );
      this.#applyPatchResult = {
        itemId: this.#itemId,
        outputIndex: index,
        callId,
        status: event.item.status,
        output:
          typeof event.item.output === "string" ? event.item.output : undefined,
      };
      return [];
    }
    if (event.item.type === "custom_tool_call") {
      const callId = event.item.call_id ?? "";
      const rawName = event.item.name ?? "";
      if (callId === "" || rawName === "" || event.item.input !== "")
        this.#lifecycle(
          "custom_tool_call added requires id, call_id, name, and input empty string",
        );
      const ns =
        typeof event.item.namespace === "string" && event.item.namespace
          ? event.item.namespace
          : "";
      const name =
        ns && !rawName.startsWith(ns + ".") ? `${ns}.${rawName}` : rawName;
      this.#customCall = {
        itemId: this.#itemId,
        outputIndex: index,
        callId,
        name,
        fragments: [],
        snapshots: [],
        sawDelta: false,
      };
      return [];
    }
    if (event.item.type === "function_call") {
      const callId = event.item.call_id ?? "";
      const rawName = event.item.name ?? "";
      if (this.#itemId === "" || callId === "" || rawName === "")
        this.#lifecycle("function_call item requires id, call_id, and name");
      const ns =
        typeof event.item.namespace === "string" && event.item.namespace
          ? event.item.namespace
          : "";
      const name =
        ns && !rawName.startsWith(ns + ".") ? `${ns}.${rawName}` : rawName;
      this.#functionCall = {
        itemId: this.#itemId,
        outputIndex: index,
        callId,
        name,
        fragments: [event.item.arguments ?? ""],
        argumentsDone: false,
      };
      return [];
    }
    this.#skipped = {
      kind: "item",
      outputIndex: index,
      itemId: this.#itemId,
    };
    this.#skippedItems.add(index);
    if (event.item.type === "function_call_output")
      this.#skippedCallId = event.item.call_id ?? "";
    this.#losses.push(this.#unsupportedItemLoss(index, event.item.type));
    return [];
  }

  #reasoningPartAdded(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireReasoningItem(event);
    const contentIndex = this.#contentIndexOf(event);
    if (this.#blockOpen || this.#skipped?.kind === "part")
      this.#lifecycle("reasoning_summary_part.added with a part still open");
    if (contentIndex !== this.#nextSummaryIndex)
      this.#lifecycle(
        `reasoning_summary_part.added content_index ${contentIndex}, want ${this.#nextSummaryIndex}`,
      );
    if (event.part === undefined)
      this.#lifecycle("response.reasoning_summary_part.added without part");
    this.#nextSummaryIndex += 1;
    this.#contentIndex = contentIndex;
    this.#activeMember = "summary";
    this.#reasoningPartsSeen = true;
    this.#reasoningTextDoneSeen = false;
    const partType = contentPartType(event.part);
    if (partType !== "output_text" && partType !== "summary_text") {
      this.#skipped = {
        kind: "part",
        outputIndex: this.#outputIndex,
        itemId: this.#itemId,
        contentIndex,
        member: "summary",
      };
      this.#markSkippedPart(contentIndex, "summary", partType);
      this.#losses.push({
        path: `output[${this.#outputIndex}].summary[${contentIndex}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: `Responses reasoning summary part type ${JSON.stringify(partType)} is not decoded in the Responses stream profile`,
      });
      return [];
    }
    this.#blockOpen = true;
    this.#blockIndex = this.#nextBlockIndex;
    this.#nextBlockIndex += 1;
    this.#recordReasoningPart(
      contentIndex,
      "summary",
      partType,
      contentPartText(event.part),
    );
    return [
      {
        type: "content_block_start",
        index: this.#blockIndex,
        block: { type: "thinking", thinking: contentPartText(event.part) },
      },
    ];
  }

  #reasoningTextDelta(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireReasoningItem(event);
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped !== undefined) {
      if (skipped.kind !== "part")
        this.#lifecycle(
          "reasoning_summary_text.delta does not match open content part",
        );
      if (skipped.member !== "summary")
        this.#lifecycle(
          "reasoning_summary_text.delta does not match open content part",
        );
      this.#requireSkippedDescendant(event, skipped);
      return [];
    }
    if (
      !this.#blockOpen ||
      this.#activeMember !== "summary" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle(
        "reasoning_summary_text.delta does not match open content part",
      );
    if (this.#reasoningTextDoneSeen)
      this.#lifecycle(
        "reasoning_summary_text.delta after reasoning_summary_text.done",
      );
    if (event.delta === undefined)
      this.#lifecycle("response.reasoning_summary_text.delta without delta");
    this.#appendReasoningPartText(contentIndex, "summary", event.delta);
    return [
      {
        type: "content_block_delta",
        index: this.#blockIndex,
        delta: { type: "thinking_delta", text: event.delta },
      },
    ];
  }

  #reasoningTextDone(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireReasoningItem(event);
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped !== undefined) {
      if (skipped.kind !== "part")
        this.#lifecycle(
          "reasoning_summary_text.done does not match open content part",
        );
      if (skipped.member !== "summary")
        this.#lifecycle(
          "reasoning_summary_text.done does not match open content part",
        );
      this.#requireSkippedDescendant(event, skipped);
      return [];
    }
    if (
      !this.#blockOpen ||
      this.#activeMember !== "summary" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle(
        "reasoning_summary_text.done does not match open content part",
      );
    if (this.#reasoningTextDoneSeen)
      this.#lifecycle("duplicate reasoning_summary_text.done");
    const streamedSummary = this.#reasoningPartText(contentIndex, "summary");
    if (streamedSummary !== undefined && (event.text ?? "") !== streamedSummary)
      this.#lifecycle(
        "reasoning_summary_text.done text does not match the streamed reasoning summary",
      );
    this.#reasoningTextDoneSeen = true;
    return [];
  }

  #reasoningPartDone(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireReasoningItem(event);
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped?.kind === "part") {
      if (skipped.member !== "summary")
        this.#lifecycle(
          "reasoning_summary_part.done does not match open content part",
        );
      this.#requireSkippedDescendant(event, skipped);
      this.#skipped = undefined;
      this.#activeMember = "";
      return [];
    }
    if (
      !this.#blockOpen ||
      this.#activeMember !== "summary" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle(
        "reasoning_summary_part.done does not match open content part",
      );
    if (event.part !== undefined) {
      const streamedSummary = this.#reasoningPartText(contentIndex, "summary");
      if (
        streamedSummary !== undefined &&
        contentPartText(event.part) !== streamedSummary
      )
        this.#lifecycle(
          "reasoning_summary_part.done part text does not match the streamed reasoning summary",
        );
    }
    this.#blockOpen = false;
    this.#activeMember = "";
    return [{ type: "content_block_stop", index: this.#blockIndex }];
  }

  #reasoningContentDelta(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireReasoningItem(event);
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped !== undefined) {
      if (skipped.kind === "part" && skipped.member !== "content")
        this.#lifecycle(
          "reasoning_text.delta does not match the open content part",
        );
      this.#requireSkippedDescendant(event, skipped);
      return [];
    }
    if (
      !this.#blockOpen ||
      this.#activeMember !== "content" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle(
        "reasoning_text.delta does not match the open content part",
      );
    if (this.#textDone)
      this.#lifecycle("reasoning_text.delta after reasoning_text.done");
    if (event.delta === undefined)
      this.#lifecycle("response.reasoning_text.delta without delta");
    this.#appendReasoningPartText(contentIndex, "content", event.delta);
    return [
      {
        type: "content_block_delta",
        index: this.#blockIndex,
        delta: { type: "thinking_delta", text: event.delta },
      },
    ];
  }

  #reasoningContentDone(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireReasoningItem(event);
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped !== undefined) {
      if (skipped.kind === "part" && skipped.member !== "content")
        this.#lifecycle(
          "reasoning_text.done does not match the open content part",
        );
      this.#requireSkippedDescendant(event, skipped);
      return [];
    }
    if (
      !this.#blockOpen ||
      this.#activeMember !== "content" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle(
        "reasoning_text.done does not match the open content part",
      );
    if (this.#textDone) this.#lifecycle("duplicate reasoning_text.done");
    const streamedContent = this.#reasoningPartText(contentIndex, "content");
    if (streamedContent !== undefined && (event.text ?? "") !== streamedContent)
      this.#lifecycle(
        "reasoning_text.done text does not match the streamed reasoning content",
      );
    this.#textDone = true;
    return [];
  }

  #requireReasoningItem(event: ResponsesStreamEvent): void {
    this.#requireActiveItem(event);
    if (!this.#reasoningOpen || this.#itemType !== "reasoning")
      this.#lifecycle(`${event.type} without an active reasoning item`);
  }

  #customInputDelta(event: ResponsesStreamEvent): readonly Event[] {
    const call = this.#requireCustomCall(event);
    if (typeof event.delta !== "string")
      this.#lifecycle("custom_tool_call_input.delta without string delta");
    call.sawDelta = true;
    call.fragments.push(event.delta);
    return [];
  }

  #customInputDone(event: ResponsesStreamEvent): readonly Event[] {
    const call = this.#requireCustomCall(event);
    if (typeof event.input !== "string")
      this.#lifecycle(
        "custom_tool_call_input.done without string input snapshot",
      );
    if (call.snapshots.some((snapshot) => snapshot !== event.input))
      this.#lifecycle("conflicting custom_tool_call_input.done snapshots");
    call.snapshots.push(event.input);
    return [];
  }

  #argumentDelta(event: ResponsesStreamEvent): readonly Event[] {
    if (this.#skipped?.kind === "item") {
      this.#requireSkippedDescendant(event, this.#skipped);
      return [];
    }
    const call = this.#requireFunctionCall(event);
    if (call.argumentsDone)
      this.#lifecycle(
        "response.function_call_arguments.delta after arguments.done",
      );
    if (event.delta === undefined)
      this.#lifecycle("response.function_call_arguments.delta without delta");
    call.fragments.push(event.delta);
    return [];
  }

  #argumentDone(event: ResponsesStreamEvent): readonly Event[] {
    if (this.#skipped?.kind === "item") {
      this.#requireSkippedDescendant(event, this.#skipped);
      return [];
    }
    const call = this.#requireFunctionCall(event);
    if (call.argumentsDone)
      this.#lifecycle("duplicate response.function_call_arguments.done");
    const rawName = event.name ?? "";
    const ns =
      typeof event.namespace === "string" && event.namespace
        ? event.namespace
        : "";
    const fullName =
      ns && !rawName.startsWith(ns + ".") ? `${ns}.${rawName}` : rawName;
    const nameMatches =
      event.name === call.name ||
      fullName === call.name ||
      call.name.endsWith("." + rawName);
    if (
      event.call_id !== call.callId ||
      !nameMatches ||
      event.arguments !== call.fragments.join("")
    )
      this.#lifecycle(
        "response.function_call_arguments.done does not match the active function call",
      );
    call.argumentsDone = true;
    return [];
  }

  #partAdded(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireActiveItem(event);
    if (this.#functionCall !== undefined)
      this.#lifecycle("response.content_part.added on function_call item");
    if (this.#blockOpen || this.#skipped?.kind === "part")
      this.#lifecycle("response.content_part.added with a part still open");
    const contentIndex = this.#contentIndexOf(event);
    if (contentIndex !== this.#nextContentIndex)
      this.#lifecycle(
        `content_part.added content_index ${contentIndex}, want ${this.#nextContentIndex}`,
      );
    if (event.part === undefined)
      this.#lifecycle("response.content_part.added without part");
    this.#nextContentIndex += 1;
    this.#contentIndex = contentIndex;
    this.#activeMember = "content";
    if (this.#skipped?.kind === "item") {
      this.#requireSkippedDescendant(event, this.#skipped);
      if (this.#itemType === "reasoning") this.#reasoningPartsSeen = true;
      return [];
    }
    if (this.#itemType === "reasoning") {
      this.#reasoningPartsSeen = true;
      const partType = contentPartType(event.part);
      if (partType !== "reasoning_text") {
        this.#skipped = {
          kind: "part",
          outputIndex: this.#outputIndex,
          itemId: this.#itemId,
          contentIndex,
          member: "content",
        };
        this.#markSkippedPart(contentIndex, "content", partType);
        this.#losses.push({
          path: `output[${this.#outputIndex}].content[${contentIndex}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: `Responses reasoning content type ${JSON.stringify(partType)} is not decoded in the Responses stream profile`,
        });
        return [];
      }
      this.#blockOpen = true;
      this.#blockIndex = this.#nextBlockIndex;
      this.#nextBlockIndex += 1;
      this.#textDone = false;
      this.#recordReasoningPart(
        contentIndex,
        "content",
        partType,
        contentPartText(event.part),
      );
      return [
        {
          type: "content_block_start",
          index: this.#blockIndex,
          block: {
            type: "thinking",
            thinking: contentPartText(event.part),
            kind: "reasoning_text",
          },
        },
      ];
    }
    const partType = contentPartType(event.part);
    if (partType !== "output_text") {
      if (this.#terminalFacts && (event.part.type as string) === "refusal")
        this.#refusalSeen = true;
      this.#skipped = {
        kind: "part",
        outputIndex: this.#outputIndex,
        itemId: this.#itemId,
        contentIndex,
        member: "content",
      };
      // The part is carried as the event's `part` member and, on the item
      // snapshot, as `item.content[i]`; both absorb the unit's unmodeled
      // members across its lifecycle (spec/20 N-S-3).
      this.#markSkippedPart(contentIndex, "content", partType);
      this.#losses.push({
        path: `output[${this.#outputIndex}].content[${contentIndex}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: `Responses streaming content type ${JSON.stringify(partType)} is not decoded in the Responses stream profile`,
      });
      return [];
    }
    this.#blockOpen = true;
    this.#blockIndex = this.#nextBlockIndex;
    this.#nextBlockIndex += 1;
    this.#textDone = false;
    return [
      {
        type: "content_block_start",
        index: this.#blockIndex,
        block: {
          type: "text",
          text: contentPartText(event.part),
          ...(this.#itemPhase === "" ? {} : { phase: this.#itemPhase }),
        },
      },
    ];
  }

  #textDelta(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireActiveItem(event);
    if (this.#functionCall !== undefined)
      this.#lifecycle("response.output_text.delta on function_call item");
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped !== undefined) {
      if (skipped.kind === "part" && skipped.member !== "content")
        this.#lifecycle(
          "output_text.delta does not match the open content part",
        );
      this.#requireSkippedDescendant(event, skipped);
      return [];
    }
    if (this.#itemType === "reasoning")
      this.#lifecycle("response.output_text.delta on reasoning item");
    if (
      !this.#blockOpen ||
      this.#activeMember !== "content" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle("output_text.delta does not match the open content part");
    if (this.#textDone)
      this.#lifecycle("output_text.delta after output_text.done");
    if (event.delta === undefined)
      this.#lifecycle("response.output_text.delta without delta");
    return [
      {
        type: "content_block_delta",
        index: this.#blockIndex,
        delta: { type: "text_delta", text: event.delta },
      },
    ];
  }

  #textDoneEvent(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireActiveItem(event);
    if (this.#functionCall !== undefined)
      this.#lifecycle("response.output_text.done on function_call item");
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped !== undefined) {
      if (skipped.kind === "part" && skipped.member !== "content")
        this.#lifecycle(
          "output_text.done does not match the open content part",
        );
      this.#requireSkippedDescendant(event, skipped);
      return [];
    }
    if (this.#itemType === "reasoning")
      this.#lifecycle("response.output_text.done on reasoning item");
    if (
      !this.#blockOpen ||
      this.#activeMember !== "content" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle("output_text.done does not match the open content part");
    if (this.#textDone) this.#lifecycle("duplicate output_text.done");
    this.#textDone = true;
    return [];
  }

  #partDone(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireActiveItem(event);
    if (this.#functionCall !== undefined)
      this.#lifecycle("response.content_part.done on function_call item");
    if (event.part === undefined)
      this.#lifecycle("response.content_part.done without part");
    const contentIndex = this.#contentIndexOf(event);
    const skipped = this.#skipped;
    if (skipped !== undefined) {
      if (skipped.kind === "part") {
        if (skipped.member !== "content")
          this.#lifecycle(
            "content_part.done does not match the open content part",
          );
        this.#requireSkippedDescendant(event, skipped);
        this.#skipped = undefined;
        return [];
      }
      this.#requireSkippedDescendant(event, skipped);
      return [];
    }
    if (
      !this.#blockOpen ||
      this.#activeMember !== "content" ||
      contentIndex !== this.#contentIndex
    )
      this.#lifecycle("content_part.done does not match the open content part");
    if (!this.#textDone)
      this.#lifecycle(
        this.#itemType === "reasoning"
          ? "content_part.done before reasoning_text.done"
          : "content_part.done before output_text.done",
      );
    if (this.#itemType === "reasoning") {
      const streamedContent = this.#reasoningPartText(contentIndex, "content");
      if (
        streamedContent !== undefined &&
        contentPartText(event.part) !== streamedContent
      )
        this.#lifecycle(
          "content_part.done part text does not match the streamed reasoning content",
        );
    }
    this.#blockOpen = false;
    this.#activeMember = "";
    return [{ type: "content_block_stop", index: this.#blockIndex }];
  }

  #itemDone(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireStarted(event.type);
    const index = this.#outputIndexOf(event);
    if (!this.#itemOpen || index !== this.#outputIndex)
      this.#lifecycle("response.output_item.done does not match the open item");
    if (
      event.item === undefined ||
      event.item.type !== this.#itemType ||
      (this.#itemType !== "custom_tool_call"
        ? event.item.id !== this.#itemId
        : event.item.id !== undefined &&
          this.#itemId !== "" &&
          event.item.id !== this.#itemId)
    )
      this.#lifecycle("response.output_item.done does not match the open item");
    if (
      this.#skipped?.kind === "item" &&
      this.#itemType === "function_call_output" &&
      event.item.call_id !== this.#skippedCallId
    )
      this.#lifecycle(
        "response.output_item.done does not match the active function_call_output",
      );
    if (this.#skipped?.kind === "item")
      this.#requireSkippedDescendant(event, this.#skipped);
    if (this.#blockOpen || this.#skipped?.kind === "part")
      this.#lifecycle(
        "response.output_item.done with a content part still open",
      );
    if (this.#itemType === "message") {
      const state = this.#itemPhases.get(index) ?? emptyMessagePhaseState();
      if (event.item.phase === undefined || event.item.phase === null) {
        if (state.set)
          this.#lifecycle(
            `output_item.done message phase is absent but output_item.added had ${JSON.stringify(state.phase)}`,
          );
      } else {
        const result = decodeMessagePhase(event.item.phase, `output[${index}]`);
        if (result.losses.length > 0 && !state.unknownReported) {
          this.#losses.push(...result.losses);
          state.unknownReported = true;
        }
        if (result.phase !== undefined) {
          if (state.set) {
            if (state.phase !== result.phase)
              this.#lifecycle(
                `output_item.done message phase ${JSON.stringify(result.phase)} does not match ${JSON.stringify(state.phase)}`,
              );
          } else {
            if (!state.lateReported) {
              this.#losses.push({
                path: `output[${index}].phase`,
                field: "phase",
                reason: "unsupported-semantic",
                detail:
                  "Responses message phase arrived after content blocks were emitted",
              });
              state.lateReported = true;
            }
            state.phase = result.phase;
            state.set = true;
            this.#itemPhase = result.phase;
          }
        }
      }
      this.#itemPhases.set(index, state);
    }
    let events: readonly Event[] = [];
    if (this.#applyPatchCall !== undefined) {
      const call = this.#applyPatchCall;
      if (
        event.item.call_id !== call.callId ||
        event.item.status === undefined ||
        event.item.operation === undefined
      )
        this.#lifecycle(
          "response.output_item.done does not match active apply_patch_call",
        );
      const statusResult = decodeStreamApplyPatchCallStatus(
        event.item.status,
        `output[${index}]`,
      );
      const opResult = decodeStreamApplyPatchOperation(
        event.item.operation,
        `output[${index}].operation`,
      );
      if (statusResult.loss !== undefined || opResult.loss !== undefined) {
        if (statusResult.loss !== undefined)
          this.#losses.push(statusResult.loss);
        if (opResult.loss !== undefined) this.#losses.push(opResult.loss);
      } else {
        const blockIndex = this.#nextBlockIndex++;
        events = [
          {
            type: "content_block_start",
            index: blockIndex,
            block: {
              type: "apply_patch_tool_use",
              id: call.callId,
              status: statusResult.status!,
              operation: opResult.operation!,
            },
          },
          { type: "content_block_stop", index: blockIndex },
        ];
        this.#toolUseSeen = true;
      }
      this.#completedItems.set(event.item.id!, event.item);
      this.#applyPatchCall = undefined;
    }
    if (this.#applyPatchResult !== undefined) {
      const result = this.#applyPatchResult;
      if (
        event.item.call_id !== result.callId ||
        event.item.status === undefined
      )
        this.#lifecycle(
          "response.output_item.done does not match active apply_patch_call_output",
        );
      const statusResult = decodeStreamApplyPatchResultStatus(
        event.item.status,
        `output[${index}]`,
      );
      if (statusResult.loss !== undefined) {
        this.#losses.push(statusResult.loss);
      } else {
        const blockIndex = this.#nextBlockIndex++;
        const output =
          typeof event.item.output === "string" ? event.item.output : undefined;
        events = [
          {
            type: "content_block_start",
            index: blockIndex,
            block: {
              type: "apply_patch_tool_result",
              tool_use_id: result.callId,
              status: statusResult.status!,
              ...(output !== undefined ? { output } : {}),
            },
          },
          { type: "content_block_stop", index: blockIndex },
        ];
      }
      this.#completedItems.set(event.item.id!, event.item);
      this.#applyPatchResult = undefined;
    }
    if (this.#customCall !== undefined) {
      const call = this.#customCall;
      const input = event.item.input;
      const rawName = event.item.name ?? "";
      const ns =
        typeof event.item.namespace === "string" && event.item.namespace
          ? event.item.namespace
          : "";
      const fullName =
        ns && !rawName.startsWith(ns + ".") ? `${ns}.${rawName}` : rawName;
      const nameMatches =
        event.item.name === call.name ||
        fullName === call.name ||
        call.name.endsWith("." + rawName);
      if (
        event.item.call_id !== call.callId ||
        !nameMatches ||
        typeof input !== "string"
      )
        this.#lifecycle(
          "response.output_item.done does not match the active custom_tool_call",
        );
      if (call.snapshots.some((snapshot) => snapshot !== input))
        this.#lifecycle("custom tool input snapshots conflict");
      const fragments = call.sawDelta ? call.fragments : [input];
      if (fragments.join("") !== input)
        this.#lifecycle(
          "custom tool input does not equal concatenated delta fragments",
        );
      const blockIndex = this.#nextBlockIndex++;
      events = [
        {
          type: "content_block_start",
          index: blockIndex,
          block: {
            type: "custom_tool_use",
            id: call.callId,
            name: call.name,
            input,
          },
        },
        ...fragments.map((text) => ({
          type: "content_block_delta" as const,
          index: blockIndex,
          delta: { type: "custom_tool_input_delta" as const, text },
        })),
        { type: "content_block_stop", index: blockIndex },
      ];
      this.#toolUseSeen = true;
    }
    if (this.#functionCall !== undefined) {
      const call = this.#functionCall;
      const arguments_ = call.fragments.join("");
      const rawName = event.item.name ?? "";
      const ns =
        typeof event.item.namespace === "string" && event.item.namespace
          ? event.item.namespace
          : "";
      const fullName =
        ns && !rawName.startsWith(ns + ".") ? `${ns}.${rawName}` : rawName;
      const nameMatches =
        event.item.name === call.name ||
        fullName === call.name ||
        call.name.endsWith("." + rawName);
      if (
        event.item.call_id !== call.callId ||
        !nameMatches ||
        event.item.arguments !== arguments_
      )
        this.#lifecycle(
          "response.output_item.done does not match the active function call",
        );
      const blockIndex = this.#nextBlockIndex;
      this.#nextBlockIndex += 1;
      events = [
        {
          type: "content_block_start",
          index: blockIndex,
          block: {
            type: "tool_use",
            id: call.callId,
            name: call.name,
            input: jsonText(arguments_),
          },
        },
        ...call.fragments.map((fragment) => ({
          type: "content_block_delta" as const,
          index: blockIndex,
          delta: {
            type: "input_json_delta" as const,
            partial_json: jsonText(fragment),
          },
        })),
        { type: "content_block_stop", index: blockIndex },
      ];
      this.#toolUseSeen = true;
    }
    if (this.#itemType === "compaction") {
      const cipher = event.item?.encrypted_content;
      if (typeof cipher !== "string" || cipher === "")
        this.#lifecycle(
          "responses: compaction item encrypted_content is required",
        );
      const createdBy = event.item?.created_by;
      if (createdBy !== undefined && typeof createdBy !== "string")
        this.#lifecycle("responses: compaction created_by must be a string");
      const blockIndex = this.#nextBlockIndex;
      this.#nextBlockIndex += 1;
      const id = event.item?.id;
      events = [
        {
          type: "content_block_start",
          index: blockIndex,
          block: {
            type: "compaction_item",
            encrypted_content: cipher,
            ...(id === undefined || id === "" ? {} : { id }),
            ...(typeof createdBy === "string" && createdBy !== ""
              ? { created_by: createdBy }
              : {}),
          },
        },
        { type: "content_block_stop", index: blockIndex },
      ];
    }
    if (this.#itemType === "web_search_call") {
      const block = decodeWebSearchCall(
        event.item as unknown as JsonObject,
        `output[${index}]`,
        this.#losses,
      );
      const blockIndex = this.#nextBlockIndex;
      this.#nextBlockIndex += 1;
      events = [
        {
          type: "content_block_start",
          index: blockIndex,
          block,
        },
        { type: "content_block_stop", index: blockIndex },
      ];
    }
    if (this.#itemType === "reasoning") {
      if (!this.#reasoningOpen)
        this.#lifecycle("reasoning item closed without being opened");
      const snapshot = this.#inspectReasoningSnapshot(
        event.item,
        index,
        `output[${index}]`,
        "output item snapshot",
      );
      this.#losses.push(...snapshot.losses);
      for (const part of snapshot.pending)
        this.#markSkippedPartAt(index, part.index, part.member, part.partType);
      if (
        (event.item.summary?.length ?? 0) > 0 ||
        (event.item.content?.length ?? 0) > 0
      )
        this.#reasoningPartsSeen = true;
      const cipher = event.item.encrypted_content;
      if (cipher !== undefined && cipher !== null && typeof cipher !== "string")
        this.#lifecycle("output encrypted_content must be a string");
      if (
        !this.#reasoningPartsSeen &&
        (cipher === undefined || cipher === null || cipher === "")
      )
        this.#losses.push({
          path: `output[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail:
            "Responses reasoning output item with empty summary carries no convertible content",
        });
      this.#reasoningOpen = false;
      this.#reasoningPartsSeen = false;
      if (typeof cipher === "string" && cipher !== "") {
        const blockIndex = this.#nextBlockIndex;
        this.#nextBlockIndex += 1;
        events = [
          ...events,
          {
            type: "content_block_start",
            index: blockIndex,
            block: {
              type: "encrypted_content",
              data: cipher,
            },
          },
          { type: "content_block_stop", index: blockIndex },
        ];
      }
    }
    this.#itemOpen = false;
    this.#skipped = undefined;
    this.#itemType = "";
    this.#itemId = "";
    this.#skippedCallId = "";
    this.#nextSummaryIndex = 0;
    this.#reasoningPartsSeen = false;
    this.#activeMember = "";
    this.#itemPhase = "";
    this.#functionCall = undefined;
    this.#customCall = undefined;
    this.#applyPatchCall = undefined;
    this.#applyPatchResult = undefined;
    return events;
  }

  #terminal(event: ResponsesStreamEvent): readonly Event[] {
    this.#requireStarted(event.type);
    if (this.#itemOpen || this.#blockOpen || this.#skipped !== undefined)
      this.#lifecycle(`${event.type} before output lifecycle completed`);
    if (event.response === undefined)
      this.#lifecycle(`${event.type} without response`);

    for (const item of event.response.output) {
      if (
        item.type === "apply_patch_call" ||
        item.type === "apply_patch_call_output"
      ) {
        const prior = this.#completedItems.get(item.id ?? "");
        if (
          prior === undefined ||
          item.call_id !== prior.call_id ||
          item.status !== prior.status
        )
          this.#lifecycle("terminal apply patch snapshot mismatch");
        if (item.type === "apply_patch_call") {
          if (
            item.operation === undefined ||
            prior.operation === undefined ||
            item.operation.type !== prior.operation.type
          )
            this.#lifecycle("terminal apply patch operation mismatch");
          if (
            item.operation.type !== "create_file" &&
            item.operation.type !== "update_file" &&
            item.operation.type !== "delete_file"
          ) {
            if (
              JSON.stringify(item.operation) !== JSON.stringify(prior.operation)
            )
              this.#lifecycle("terminal apply patch operation mismatch");
          } else {
            if (
              item.operation.path !== prior.operation.path ||
              (item.operation.type !== "delete_file" &&
                item.operation.diff !== prior.operation.diff)
            )
              this.#lifecycle("terminal apply patch operation mismatch");
          }
        } else {
          if (item.output !== prior.output)
            this.#lifecycle("terminal apply patch output mismatch");
        }
      }
    }

    if (this.#terminalFacts && event.response.status !== "") {
      const expected =
        event.type === "response.completed"
          ? "completed"
          : event.type === "response.incomplete"
            ? "incomplete"
            : event.type === "response.failed"
              ? "failed"
              : undefined;
      if (expected !== undefined && event.response.status !== expected)
        this.#lifecycle(
          `${event.type} with status ${JSON.stringify(event.response.status)}`,
        );
    }
    const snapshotRefusal =
      this.#terminalFacts &&
      event.response.output.some(
        (item) =>
          item.type === "message" &&
          item.content?.some((part) => (part.type as string) === "refusal"),
      );
    const [stopReason, losses] = this.#decodeStatus(
      event.response,
      this.#refusalSeen || snapshotRefusal,
    );
    // A null usage member is absent.
    // The usage member is absent, null, or an object; any other shape is a
    // structural error (spec/11 §4).
    const nativeUsage = event.response.usage ?? undefined;
    if (
      nativeUsage !== undefined &&
      (typeof nativeUsage !== "object" ||
        Array.isArray(nativeUsage) ||
        isJsonNumber(nativeUsage))
    )
      throw new OxaError(
        "type-violation",
        "responses: usage must be an object",
      );
    if (nativeUsage !== undefined) {
      // Two non-null spellings for one detail are ambiguous (spec/11 §4).
      if (
        nativeUsage.input_tokens_details != null &&
        nativeUsage.input_token_details != null
      )
        throw new OxaError(
          "type-violation",
          "responses: usage has both input_tokens_details and input_token_details",
        );
      if (
        nativeUsage.output_tokens_details != null &&
        nativeUsage.output_token_details != null
      )
        throw new OxaError(
          "type-violation",
          "responses: usage has both output_tokens_details and output_token_details",
        );
    }
    const inputDetails =
      nativeUsage?.input_tokens_details ??
      nativeUsage?.input_token_details ??
      undefined;
    const outputDetails =
      nativeUsage?.output_tokens_details ??
      nativeUsage?.output_token_details ??
      undefined;
    const usage: Usage =
      nativeUsage === undefined
        ? { input_tokens: 0n, output_tokens: 0n }
        : {
            input_tokens:
              nativeUsage.input_tokens === undefined
                ? 0n
                : usageDetailInteger(
                    nativeUsage.input_tokens,
                    "response.usage.input_tokens",
                  ),
            output_tokens:
              nativeUsage.output_tokens === undefined
                ? 0n
                : usageDetailInteger(
                    nativeUsage.output_tokens,
                    "response.usage.output_tokens",
                  ),
            ...(inputDetails === undefined
              ? {}
              : {
                  input_tokens_details: {
                    cached_tokens: usageDetailInteger(
                      inputDetails.cached_tokens,
                      "response.usage.input_tokens_details.cached_tokens",
                    ),
                    ...(inputDetails.cache_write_tokens === undefined ||
                    inputDetails.cache_write_tokens === null
                      ? {}
                      : {
                          cache_write_tokens: usageDetailInteger(
                            inputDetails.cache_write_tokens,
                            "response.usage.input_tokens_details.cache_write_tokens",
                          ),
                        }),
                    ...(inputDetails.cache_write_tokens_details === undefined ||
                    inputDetails.cache_write_tokens_details === null
                      ? {}
                      : {
                          cache_write_tokens_details:
                            decodeCacheWriteTokensDetails(
                              inputDetails.cache_write_tokens_details,
                              "response.usage.input_tokens_details.cache_write_tokens_details",
                            )!,
                        }),
                  },
                }),
            ...(outputDetails === undefined
              ? {}
              : {
                  output_tokens_details: {
                    reasoning_tokens: usageDetailInteger(
                      outputDetails.reasoning_tokens,
                      "response.usage.output_tokens_details.reasoning_tokens",
                    ),
                  },
                }),
          };
    validateUsage(usage);
    const phaseLosses = this.#terminalMessagePhaseLosses(event.response);
    const reasoningSnapshot = this.#terminalReasoningPartLosses(event.response);
    // The terminal state and its losses commit only after the usage payload
    // validates, so a rejected event can be retried.
    for (const part of reasoningSnapshot.pending)
      this.#markSkippedPartAt(
        part.outputIndex,
        part.index,
        part.member,
        part.partType,
      );
    this.#losses.push(...phaseLosses, ...reasoningSnapshot.losses, ...losses);
    this.#refusalSeen ||= snapshotRefusal;
    this.#terminated = true;
    const terminal: Terminal | undefined = this.#terminalFacts
      ? deriveTerminal(event.response, stopReason)
      : undefined;
    return [
      {
        type: "message_delta",
        stop_reason: stopReason,
        usage,
        ...(terminal === undefined ? {} : { terminal }),
      },
      { type: "message_done" },
    ];
  }

  #terminalMessagePhaseLosses(response: ResponsesResponse): readonly Loss[] {
    if (response.output.length === 0) return [];
    const { identities, snapshotCounts } =
      this.#terminalSnapshotLookup(response);
    const losses: Loss[] = [];
    response.output.forEach((item, position) => {
      if (item.type !== "message") return;
      const streamedIndex = this.#streamedOutputIndex(
        identities,
        snapshotCounts,
        item,
      );
      const state =
        streamedIndex === undefined
          ? emptyMessagePhaseState()
          : (this.#itemPhases.get(streamedIndex) ?? emptyMessagePhaseState());
      if (item.phase === undefined || item.phase === null) {
        if (streamedIndex !== undefined && state.set)
          throw new OxaError(
            "stream-lifecycle",
            `responses: terminal message phase is absent but streamed item had ${JSON.stringify(state.phase)}`,
          );
        return;
      }
      const result = decodeMessagePhase(
        item.phase,
        `response.output[${position}]`,
      );
      if (
        result.losses.length > 0 &&
        !(streamedIndex !== undefined && state.unknownReported)
      )
        losses.push(...result.losses);
      if (result.phase === undefined || streamedIndex === undefined) return;
      if (state.set) {
        if (state.phase !== result.phase)
          throw new OxaError(
            "stream-lifecycle",
            `responses: terminal message phase ${JSON.stringify(result.phase)} does not match ${JSON.stringify(state.phase)}`,
          );
        return;
      }
      if (!state.lateReported)
        losses.push({
          path: `response.output[${position}].phase`,
          field: "phase",
          reason: "unsupported-semantic",
          detail:
            "Responses message phase arrived after content blocks were emitted",
        });
    });
    return losses;
  }

  #decodeStatus(
    response: ResponsesResponse,
    refusalSeen: boolean,
  ): readonly [StopReason, readonly Loss[]] {
    if (response.error?.code === "refusal") return ["refusal", []];
    if (response.error != null)
      return [
        "other",
        [
          {
            path: "response.error",
            field: "error",
            reason: "unsupported-semantic",
            detail: `Responses response failed${response.error.code === undefined ? "" : ` with ${JSON.stringify(response.error.code)}`}`,
          },
        ],
      ];
    if (this.#terminalFacts && refusalSeen) return ["refusal", []];
    if (response.status === "failed")
      return [
        "other",
        [
          {
            path: "response.error",
            field: "error",
            reason: "unsupported-semantic",
            detail: "Responses response failed",
          },
        ],
      ];
    if (response.status === "completed")
      return [this.#toolUseSeen ? "tool_use" : "end_turn", []];
    if (response.status === "incomplete") {
      if (response.incomplete_details?.reason === "max_output_tokens")
        return ["max_tokens", []];
      return [
        "other",
        [
          {
            path: "response.incomplete_details.reason",
            field: "reason",
            reason: "unmapped-value",
            detail:
              "Responses incomplete reason has no IR stop reason equivalent",
          },
        ],
      ];
    }
    this.#lifecycle(
      `unknown Responses response status ${JSON.stringify(response.status)}`,
    );
  }

  #requireStarted(eventType: string): void {
    if (!this.#started) this.#lifecycle(`${eventType} before response.created`);
  }

  #requireActiveItem(event: ResponsesStreamEvent): void {
    this.#requireStarted(event.type);
    if (
      this.#customCall !== undefined &&
      this.#itemId === "" &&
      event.item_id !== undefined
    )
      this.#itemId = event.item_id;
    if (
      !this.#itemOpen ||
      this.#outputIndexOf(event) !== this.#outputIndex ||
      (this.#itemId === ""
        ? event.item_id !== undefined && event.item_id !== ""
        : event.item_id !== this.#itemId)
    )
      this.#lifecycle(`${event.type} does not match the open output item`);
  }

  #requireCustomCall(event: ResponsesStreamEvent): CustomCallState {
    this.#requireActiveItem(event);
    if (this.#customCall === undefined)
      this.#lifecycle(`${event.type} without an active custom_tool_call item`);
    return this.#customCall;
  }

  #requireFunctionCall(event: ResponsesStreamEvent): FunctionCallState {
    this.#requireActiveItem(event);
    if (this.#functionCall === undefined)
      this.#lifecycle(`${event.type} without an active function_call item`);
    return this.#functionCall;
  }

  #markSkippedPart(
    contentIndex: number,
    member: "content" | "summary",
    partType: string,
  ): void {
    this.#markSkippedPartAt(this.#outputIndex, contentIndex, member, partType);
  }

  #markSkippedPartAt(
    outputIndex: number,
    contentIndex: number,
    member: "content" | "summary",
    partType: string,
  ): void {
    let parts = this.#skippedParts.get(outputIndex);
    if (parts === undefined) {
      parts = new Map();
      this.#skippedParts.set(outputIndex, parts);
    }
    parts.set(`${member}\u0000${contentIndex}`, {
      member,
      partType,
      index: contentIndex,
    });
  }

  #reasoningPartTypeRecognized(
    member: "content" | "summary",
    partType: string,
  ): boolean {
    return member === "summary"
      ? partType === "output_text" || partType === "summary_text"
      : partType === "reasoning_text";
  }

  #recordReasoningPart(
    contentIndex: number,
    member: "content" | "summary",
    partType: string,
    text: string,
  ): void {
    let parts = this.#reasoningParts.get(this.#outputIndex);
    if (parts === undefined) {
      parts = new Map();
      this.#reasoningParts.set(this.#outputIndex, parts);
    }
    parts.set(`${member}\u0000${contentIndex}`, {
      member,
      partType,
      index: contentIndex,
      text,
    });
  }

  #appendReasoningPartText(
    contentIndex: number,
    member: "content" | "summary",
    delta: string,
  ): void {
    const part = this.#reasoningParts
      .get(this.#outputIndex)
      ?.get(`${member}\u0000${contentIndex}`);
    if (part !== undefined) part.text += delta;
  }

  #reasoningPartText(
    contentIndex: number,
    member: "content" | "summary",
  ): string | undefined {
    return this.#reasoningParts
      .get(this.#outputIndex)
      ?.get(`${member}\u0000${contentIndex}`)?.text;
  }

  #inspectReasoningSnapshot(
    item: ResponsesOutputItem,
    outputIndex: number,
    prefix: string,
    snapshotLabel: string,
  ): ReasoningSnapshotResult {
    const losses: Loss[] = [];
    const pending: ReasoningSnapshotPending[] = [];
    const delivered = this.#reasoningParts.get(outputIndex);
    const skipped = this.#skippedParts.get(outputIndex);
    for (const member of ["summary", "content"] as const) {
      const parts = (member === "summary" ? item.summary : item.content) ?? [];
      parts.forEach((part, index) => {
        const key = `${member}\u0000${index}`;
        if (skipped?.has(key)) return;
        const state = delivered?.get(key);
        const partType = contentPartType(part);
        if (state !== undefined) {
          if (
            !this.#reasoningPartTypeRecognized(member, partType) ||
            contentPartText(part) !== state.text
          )
            this.#lifecycle(
              `${prefix}.${member}[${index}] does not match the streamed reasoning ${member}`,
            );
          return;
        }
        losses.push({
          path: `${prefix}.${member}[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: `Responses reasoning ${member} part appears only in the ${snapshotLabel} and is not decoded from the stream`,
        });
        pending.push({
          outputIndex,
          index,
          member,
          partType,
        });
      });
    }
    return { losses, pending };
  }

  #terminalSnapshotLookup(response: ResponsesResponse): {
    identities: Map<string, number[]>;
    snapshotCounts: Map<string, number>;
  } {
    const identities = this.#streamedIdentities();
    const snapshotCounts = new Map<string, number>();
    for (const item of response.output) {
      const id = item.id ?? "";
      if (id === "") continue;
      const key = `${item.type}\u0000${id}`;
      snapshotCounts.set(key, (snapshotCounts.get(key) ?? 0) + 1);
    }
    return { identities, snapshotCounts };
  }

  #terminalReasoningPartLosses(
    response: ResponsesResponse,
  ): ReasoningSnapshotResult {
    if (response.output.length === 0) return { losses: [], pending: [] };
    const { identities, snapshotCounts } =
      this.#terminalSnapshotLookup(response);
    const losses: Loss[] = [];
    const pending: ReasoningSnapshotPending[] = [];
    response.output.forEach((item, position) => {
      if (item.type !== "reasoning") return;
      const streamedIndex = this.#streamedOutputIndex(
        identities,
        snapshotCounts,
        item,
      );
      if (streamedIndex === undefined) return;
      const snapshot = this.#inspectReasoningSnapshot(
        item,
        streamedIndex,
        `response.output[${position}]`,
        "terminal response snapshot",
      );
      losses.push(...snapshot.losses);
      pending.push(...snapshot.pending);
    });
    return { losses, pending };
  }

  #partAt(
    item: ResponsesOutputItem | undefined,
    member: "content" | "summary",
    index: number,
  ): ResponsesOutputContentPart | undefined {
    if (item === undefined || index < 0) return undefined;
    const parts = member === "content" ? item.content : item.summary;
    return parts?.[index];
  }

  // Groups the streamed output indexes by native identity so a terminal
  // snapshot entry is absorbed only when that identity is unique.
  #streamedIdentities(): Map<string, number[]> {
    const identities = new Map<string, number[]>();
    for (let index = 0; index < this.#nextOutputIndex; index += 1) {
      const identity = this.#itemIdentities.get(index);
      if (identity === undefined || identity.id === "") continue;
      const key = `${identity.kind}\u0000${identity.id}`;
      const matches = identities.get(key);
      if (matches === undefined) identities.set(key, [index]);
      else matches.push(index);
    }
    return identities;
  }

  // Matches a terminal snapshot entry to the output index the stream assigned
  // to that item. A missing or duplicated identity is ambiguous and is not
  // absorbed; the snapshot member is audited normally.
  #streamedOutputIndex(
    identities: ReadonlyMap<string, readonly number[]>,
    snapshotCounts: ReadonlyMap<string, number>,
    item: ResponsesOutputItem,
  ): number | undefined {
    const id = item.id ?? "";
    if (id === "") return undefined;
    const key = `${item.type}\u0000${id}`;
    const matches = identities.get(key);
    if (matches?.length !== 1 || snapshotCounts.get(key) !== 1)
      return undefined;
    return matches[0];
  }

  // Source members of already-dropped units that this event carries, so the
  // raw audit does not report their unmodeled members again (spec/20 N-S-3).
  // Absorption is scoped to the unit's own payload and verified against the
  // snapshot identity and part type: a reused position or an event-level
  // extension still reports its own losses.
  #absorbedEventPaths(
    event: ResponsesStreamEvent,
  ): readonly string[] | undefined {
    switch (event.type) {
      case "response.output_item.added":
      case "response.output_item.done": {
        const outputIndex = this.#outputIndexOf(event);
        if (this.#skippedItems.has(outputIndex)) return ["item"];
        const parts = this.#skippedParts.get(outputIndex);
        if (parts === undefined) return undefined;
        const paths: string[] = [];
        for (const part of parts.values()) {
          if (
            this.#partAt(event.item, part.member, part.index)?.type ===
            part.partType
          )
            paths.push(`item.${part.member}[${part.index}]`);
        }
        return paths.length === 0 ? undefined : paths;
      }
      case "response.content_part.added":
      case "response.content_part.done":
      case "response.reasoning_summary_part.added":
      case "response.reasoning_summary_part.done": {
        const outputIndex = this.#outputIndexOf(event);
        if (this.#skippedItems.has(outputIndex)) return ["part"];
        const contentIndex = this.#contentIndexOf(event);
        const member = event.type.startsWith("response.reasoning_summary_part.")
          ? "summary"
          : "content";
        const part = this.#skippedParts
          .get(outputIndex)
          ?.get(`${member}\u0000${contentIndex}`);
        return part !== undefined && event.part?.type === part.partType
          ? ["part"]
          : undefined;
      }
      case "response.completed":
      case "response.incomplete":
      case "response.failed": {
        const response = event.response;
        if (
          response === undefined ||
          (this.#skippedItems.size === 0 && this.#skippedParts.size === 0)
        )
          return undefined;
        const { identities, snapshotCounts } =
          this.#terminalSnapshotLookup(response);
        const paths: string[] = [];
        response.output.forEach((item, position) => {
          const outputIndex = this.#streamedOutputIndex(
            identities,
            snapshotCounts,
            item,
          );
          if (outputIndex === undefined) return;
          if (this.#skippedItems.has(outputIndex)) {
            paths.push(`response.output[${position}]`);
            return;
          }
          for (const part of this.#skippedParts.get(outputIndex)?.values() ??
            []) {
            if (
              this.#partAt(item, part.member, part.index)?.type ===
              part.partType
            )
              paths.push(
                `response.output[${position}].${part.member}[${part.index}]`,
              );
          }
        });
        return paths.length === 0 ? undefined : paths;
      }
      default:
        return undefined;
    }
  }

  #outputIndexOf(event: ResponsesStreamEvent): number {
    if (
      !Number.isInteger(event.output_index) ||
      event.output_index === undefined
    )
      this.#lifecycle(`${event.type} without an output_index`);
    return event.output_index;
  }

  #contentIndexOf(event: ResponsesStreamEvent): number {
    if (
      !Number.isInteger(event.content_index) ||
      event.content_index === undefined
    )
      this.#lifecycle(`${event.type} without a content_index`);
    return event.content_index;
  }

  #hasNativeUnitIdentity(event: ResponsesStreamEvent): boolean {
    return (
      event.output_index !== undefined ||
      event.item_id !== undefined ||
      event.content_index !== undefined
    );
  }

  #requireUnknownEventIdentity(event: ResponsesStreamEvent): void {
    if (!this.#hasNativeUnitIdentity(event)) return;
    if (!this.#itemOpen)
      this.#lifecycle(event.type + " has no open output item");
    this.#requireActiveItem(event);
    if (this.#blockOpen) {
      if (this.#contentIndexOf(event) !== this.#contentIndex)
        this.#lifecycle(event.type + " does not match the open content part");
      return;
    }
    if (event.content_index !== undefined)
      this.#lifecycle(event.type + " has no open content part");
  }

  #requireSkippedDescendant(
    event: ResponsesStreamEvent,
    unit: SkippedUnit,
  ): true {
    this.#requireStarted(event.type);
    const itemId = event.item_id ?? event.item?.id;
    if (
      !this.#itemOpen ||
      this.#outputIndexOf(event) !== unit.outputIndex ||
      itemId !== unit.itemId
    )
      this.#lifecycle(`${event.type} does not match the skipped output item`);
    if (
      unit.kind === "part" &&
      this.#contentIndexOf(event) !== unit.contentIndex
    )
      this.#lifecycle(`${event.type} does not match the skipped content part`);
    return true;
  }

  #unsupportedItemLoss(outputIndex: number, itemType: string): Loss {
    const detail =
      itemType === "function_call_output"
        ? "N-S-10: Responses function_call_output has no supported IR block mapping; response.output_item.done completes and is absorbed for this item-only lifecycle vector"
        : `Responses streaming output item type ${JSON.stringify(itemType)} is not decoded`;
    return {
      path: `output[${outputIndex}]`,
      field: "type",
      reason: "unsupported-semantic",
      detail,
    };
  }

  #lifecycle(message: string): never {
    throw new OxaError("stream-lifecycle", `responses: ${message}`);
  }
}

function decodeStreamApplyPatchOperation(
  wire: any,
  path: string,
): { operation?: ApplyPatchOperation; loss?: Loss } {
  if (wire === undefined || wire === null || typeof wire !== "object") {
    throw new OxaError(
      "type-violation",
      `${path}.operation is missing or not an object`,
    );
  }
  const type = wire.type;
  if (typeof type !== "string") {
    throw new OxaError(
      "type-violation",
      `${path}.operation requires string type`,
    );
  }
  const filePath = wire.path;
  switch (type) {
    case "create_file":
    case "update_file":
      if (typeof filePath !== "string" || typeof wire.diff !== "string") {
        throw new OxaError(
          "type-violation",
          `${path}.operation requires string diff for ${type}`,
        );
      }
      return { operation: { type, path: filePath, diff: wire.diff } };
    case "delete_file":
      if (typeof filePath !== "string") {
        throw new OxaError(
          "type-violation",
          `${path}.operation requires string path for delete_file`,
        );
      }
      return { operation: { type, path: filePath } };
    default:
      return {
        loss: {
          path,
          field: "operation",
          reason: "unsupported-semantic",
          detail: `unsupported operation type ${type}`,
        },
      };
  }
}

function decodeStreamApplyPatchCallStatus(
  status: any,
  path: string,
): { status?: "in_progress" | "completed"; loss?: Loss } {
  if (typeof status !== "string") {
    throw new OxaError(
      "type-violation",
      `${path}.status is invalid: ${status}`,
    );
  }
  if (status === "in_progress" || status === "completed") {
    return { status };
  }
  return {
    loss: {
      path: `${path}.status`,
      field: "status",
      reason: "unmapped-value",
      detail: `unknown apply_patch_call status ${status}`,
    },
  };
}

function decodeStreamApplyPatchResultStatus(
  status: any,
  path: string,
): { status?: "completed" | "failed"; loss?: Loss } {
  if (typeof status !== "string") {
    throw new OxaError(
      "type-violation",
      `${path}.status is invalid: ${status}`,
    );
  }
  if (status === "completed" || status === "failed") {
    return { status };
  }
  return {
    loss: {
      path: `${path}.status`,
      field: "status",
      reason: "unmapped-value",
      detail: `unknown apply_patch_call_output status ${status}`,
    },
  };
}

function encodeApplyPatchOperation(
  op: ApplyPatchOperation,
): ApplyPatchOperationWire {
  switch (op.type) {
    case "create_file":
    case "update_file":
      return { type: op.type, path: op.path, diff: op.diff };
    case "delete_file":
      return { type: op.type, path: op.path };
    default:
      throw new OxaError("type-violation", "unknown apply patch operation");
  }
}

export interface ResponsesStreamEncoderOptions {
  readonly modelMapper?: ModelMapper;
  /** Enables the non-document terminal companion on message_delta input. */
  readonly terminalFacts?: boolean;
  /** Reports the target encoding gap for the non-document WebCitation
   * companion on message_delta input (spec/11 N-R-25). */
  readonly citations?: boolean;
}

type EncoderItem =
  | {
      readonly kind: "message";
      readonly id: string;
      readonly outputIndex: number;
      readonly content: ResponsesOutputTextPart[];
      nextContentIndex: number;
      readonly phase?: MessagePhase;
    }
  | {
      readonly kind: "reasoning";
      readonly id: string;
      readonly outputIndex: number;
      readonly summary: ResponsesOutputTextPart[];
      nextSummaryIndex: number;
      readonly content: ResponsesReasoningTextPart[];
      nextContentIndex: number;
      encryptedContent?: string;
    }
  | {
      readonly kind: "function_call";
      readonly id: string;
      readonly outputIndex: number;
      readonly callId: string;
      readonly name: string;
      readonly namespace?: string;
    }
  | {
      readonly kind: "custom_tool_call";
      readonly id: string;
      readonly outputIndex: number;
      readonly callId: string;
      readonly name: string;
      readonly namespace?: string;
      readonly input: string;
    }
  | {
      readonly kind: "apply_patch_call";
      readonly id: string;
      readonly outputIndex: number;
      readonly block: Extract<Block, { type: "apply_patch_tool_use" }>;
    }
  | {
      readonly kind: "apply_patch_call_output";
      readonly id: string;
      readonly outputIndex: number;
      readonly block: Extract<Block, { type: "apply_patch_tool_result" }>;
    }
  | {
      readonly kind: "web_search_call";
      readonly id: string;
      readonly outputIndex: number;
      readonly item: any;
    }
  | {
      readonly kind: "compaction";
      readonly id: string;
      readonly outputIndex: number;
      readonly item: ResponsesOutputItem;
    };

type EncoderBlock =
  | {
      readonly kind: "text";
      readonly index: number;
      readonly contentIndex: number;
      text: string;
      citationLossSeen?: boolean;
    }
  | {
      readonly kind: "redacted_thinking";
      readonly index: number;
    }
  | {
      readonly kind: "encrypted_content";
      readonly index: number;
    }
  | {
      readonly kind: "web_search_call";
      readonly index: number;
    }
  | {
      readonly kind: "compaction";
      readonly index: number;
    }
  | {
      readonly kind: "thinking";
      readonly index: number;
      readonly contentIndex: number;
      text: string;
      sawSignatureDelta: boolean;
      readonly reasoningContent: boolean;
    }
  | {
      readonly kind: "tool";
      readonly index: number;
      readonly input: string;
      readonly fragments: string[];
    }
  | {
      readonly kind: "custom";
      readonly index: number;
      readonly input: string;
      readonly fragments: string[];
    }
  | {
      readonly kind: "apply_patch_call";
      readonly index: number;
      readonly block: Extract<Block, { type: "apply_patch_tool_use" }>;
    }
  | {
      readonly kind: "apply_patch_call_output";
      readonly index: number;
      readonly block: Extract<Block, { type: "apply_patch_tool_result" }>;
    };

/** Incrementally converts IR events to typed Responses streaming events. */
export class ResponsesStreamEncoder {
  readonly #modelMapper: ModelMapper | undefined;
  #id = "";
  #model = "";
  #started = false;
  #terminal = false;
  #done = false;
  #nextBlockIndex = 0;
  #nextOutputIndex = 0;
  #nextMessageItem = 0;
  #nextFunctionItem = 0;
  #nextCustomItem = 0;
  #nextApplyPatchCallItem = 0;
  #nextApplyPatchResultItem = 0;
  #nextReasoningItem = 0;
  #activeItem: EncoderItem | undefined;
  #activeBlock: EncoderBlock | undefined;
  readonly #completed: ResponsesOutputItem[] = [];
  #eventOrdinal = 0;
  #partSignatureLossSeen = false;
  #partSignatureDeltaSeen = false;
  #terminalFacts = false;
  #citations = false;
  #toolCalls = 0;

  constructor(options: ResponsesStreamEncoderOptions = {}) {
    this.#modelMapper = options.modelMapper;
    this.#terminalFacts = options.terminalFacts === true;
    this.#citations = options.citations === true;
  }

  Apply(event: Event): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (this.#done || (this.#terminal && event.type !== "message_done"))
      this.#lifecycle("event applied after stream termination");
    const ordinal = this.#eventOrdinal++;
    switch (event.type) {
      case "message_start":
        if (this.#started) this.#lifecycle("duplicate message_start");
        this.#started = true;
        this.#id = event.id;
        this.#model = mapModel(this.#modelMapper, event.model);
        return this.#result([
          { type: "response.created", response: this.#response("in_progress") },
        ]);
      case "content_block_start": {
        const result = this.#startBlock(event, ordinal);
        this.#partSignatureDeltaSeen = false;
        const hasSignature =
          (event.block.type === "text" ||
            event.block.type === "tool_use" ||
            event.block.type === "thinking") &&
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
          this.#activeBlock !== undefined &&
          event.index === this.#activeBlock.index &&
          (this.#activeBlock.kind === "text" ||
            this.#activeBlock.kind === "thinking" ||
            this.#activeBlock.kind === "tool")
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
                  ...(this.#activeBlock.kind === "thinking"
                    ? {
                        detail:
                          "Responses carries no signature delta in streaming reasoning",
                      }
                    : {}),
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
        return this.#messageDelta(
          event.stop_reason,
          event.usage,
          this.#terminalFacts ? event.terminal : undefined,
          this.#citations ? event.citations : undefined,
          event.resumption,
        );
      case "message_done":
        if (!this.#terminal)
          this.#lifecycle("message_done out of grammar order");
        this.#done = true;
        return this.#result([]);
    }
  }

  #startBlock(
    event: Extract<Event, { type: "content_block_start" }>,
    ordinal: number,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (!this.#started || this.#terminal || this.#activeBlock !== undefined)
      this.#lifecycle("content_block_start out of grammar order");
    if (event.index !== this.#nextBlockIndex)
      this.#lifecycle(
        `content_block_start index ${event.index}, want ${this.#nextBlockIndex}`,
      );
    validateBlockStandardFields(event.block, `events[${ordinal}].block`);
    this.#nextBlockIndex += 1;
    if (event.block.type === "text")
      return this.#startText(
        event.index,
        event.block.text,
        presentMessagePhase(event.block.phase),
        ordinal,
        (event.block as any).citations,
      );
    if (event.block.type === "redacted_thinking") {
      this.#activeBlock = {
        kind: "redacted_thinking",
        index: event.index,
      };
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
    if (event.block.type === "thinking")
      return this.#startThinking(event.index, event.block);
    if (event.block.type === "apply_patch_tool_use")
      return this.#startApplyPatchCall(event.index, event.block);
    if (event.block.type === "apply_patch_tool_result")
      return this.#startApplyPatchResult(event.index, event.block);
    if (event.block.type === "tool_use")
      return this.#startTool(
        event.index,
        event.block.id,
        event.block.name,
        event.block.input,
      );
    if (event.block.type === "custom_tool_use")
      return this.#startCustomTool(
        event.index,
        event.block.id,
        event.block.name,
        event.block.input,
      );
    if (event.block.type === "web_search_call") {
      return this.#startWebSearchCall(event.index, event.block);
    }
    if (event.block.type === "compaction_item") {
      return this.#startCompaction(event.index, event.block);
    }
    if (event.block.type === "encrypted_content") {
      return this.#startEncryptedContent(event.index, event.block);
    }
    this.#lifecycle(`unsupported content block ${event.block.type}`);
  }

  #startThinking(
    index: number,
    block: Extract<Block, { type: "thinking" }>,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    const events: ResponsesStreamEvent[] = [];
    const losses: Loss[] = [];
    if (this.#activeItem !== undefined) {
      if (this.#activeItem.kind === "message") {
        events.push(this.#closeMessageItem());
      } else if (this.#activeItem.kind === "reasoning") {
        if (this.#activeItem.encryptedContent !== undefined) {
          events.push(this.#closeReasoningItem());
        }
      } else {
        this.#lifecycle(
          "thinking block cannot open before the active item completes",
        );
      }
    }
    let itemAdded = false;
    if (this.#activeItem === undefined) {
      const ordinal = this.#nextReasoningItem++;
      const item: Extract<EncoderItem, { kind: "reasoning" }> = {
        kind: "reasoning",
        id: this.#generatedId("rs", ordinal),
        outputIndex: this.#nextOutputIndex++,
        summary: [],
        nextSummaryIndex: 0,
        content: [],
        nextContentIndex: 0,
      };
      this.#activeItem = item;
      itemAdded = true;
    }
    const item = this.#activeItem as Extract<
      EncoderItem,
      { kind: "reasoning" }
    >;
    const reasoningContent = block.kind === "reasoning_text";
    const contentIndex = reasoningContent
      ? item.nextContentIndex++
      : item.nextSummaryIndex++;
    this.#activeBlock = {
      kind: "thinking",
      index,
      contentIndex,
      text: block.thinking,
      sawSignatureDelta: false,
      reasoningContent,
    };
    if (itemAdded) {
      events.push({
        type: "response.output_item.added",
        output_index: item.outputIndex,
        item: { type: "reasoning", id: item.id, status: "in_progress" },
      });
    }
    if (reasoningContent) {
      const part: ResponsesReasoningTextPart = {
        type: "reasoning_text",
        text: block.thinking,
      };
      item.content.push(part);
      events.push({
        type: "response.content_part.added",
        item_id: item.id,
        output_index: item.outputIndex,
        content_index: contentIndex,
        part,
      });
    } else {
      const part: ResponsesOutputTextPart = {
        type: "output_text",
        text: block.thinking,
        annotations: [],
      };
      item.summary.push(part);
      events.push({
        type: "response.reasoning_summary_part.added",
        item_id: item.id,
        output_index: item.outputIndex,
        content_index: contentIndex,
        part,
      });
    }
    return { value: events, losses };
  }

  #startText(
    index: number,
    initial: string,
    phase: MessagePhase | undefined,
    ordinal: number,
    citations?: readonly unknown[],
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined) {
      if (this.#activeItem.kind === "reasoning") {
        events.push(this.#closeReasoningItem());
      } else if (this.#activeItem.kind === "message") {
        if (this.#activeItem.phase !== phase)
          events.push(this.#closeMessageItem());
      } else {
        this.#lifecycle(
          "text block cannot open before the active item completes",
        );
      }
    }
    if (this.#activeItem === undefined) {
      const item = this.#openMessageItem(phase);
      this.#activeItem = item;
      events.push({
        type: "response.output_item.added",
        output_index: item.outputIndex,
        item: {
          type: "message",
          id: item.id,
          status: "in_progress",
          role: "assistant",
          ...(phase === undefined ? {} : { phase }),
        },
      });
    }
    const messageItem = this.#activeItem as Extract<
      EncoderItem,
      { kind: "message" }
    >;
    const contentIndex = messageItem.nextContentIndex;
    messageItem.nextContentIndex += 1;
    const part: ResponsesOutputTextPart = {
      type: "output_text",
      text: initial,
      annotations: [],
    };
    messageItem.content.push(part);
    this.#activeBlock = {
      kind: "text",
      index,
      contentIndex,
      text: initial,
      citationLossSeen: false,
    };
    events.push({
      type: "response.content_part.added",
      item_id: this.#activeItem.id,
      output_index: this.#activeItem.outputIndex,
      content_index: contentIndex,
      part,
    });
    const losses: Loss[] = [];
    if (citations && citations.length > 0) {
      this.#activeBlock.citationLossSeen = true;
      losses.push({
        path: `events[${ordinal}].block.citations`,
        field: "citations",
        reason: "unsupported-semantic",
        detail:
          "anthropic text citations; the target face cannot preserve source locations and replay metadata",
      });
    }
    return { value: events, losses };
  }

  #startTool(
    index: number,
    callId: string,
    name: string,
    input: string,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (callId === "" || name === "")
      this.#lifecycle("tool_use requires nonempty id and name");
    this.#toolCalls++;
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined) {
      if (this.#activeItem.kind === "message") {
        events.push(this.#closeMessageItem());
      } else if (this.#activeItem.kind === "reasoning") {
        events.push(this.#closeReasoningItem());
      } else {
        this.#lifecycle("item cannot open before active item completes");
      }
    }
    const dotIdx = name.indexOf(".");
    const rawName = dotIdx > 0 ? name.slice(dotIdx + 1) : name;
    const namespace = dotIdx > 0 ? name.slice(0, dotIdx) : undefined;
    const item = this.#openFunctionCallItem(callId, rawName, namespace);
    this.#activeItem = item;
    this.#activeBlock = { kind: "tool", index, input, fragments: [] };
    events.push({
      type: "response.output_item.added",
      output_index: item.outputIndex,
      item: {
        type: "function_call",
        id: item.id,
        call_id: callId,
        name: rawName,
        ...(namespace !== undefined ? { namespace } : {}),
        status: "in_progress",
      },
    });
    return this.#result(events);
  }

  #startCustomTool(
    index: number,
    callId: string,
    name: string,
    input: string,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (callId === "" || name === "")
      this.#lifecycle("custom_tool_use requires nonempty id and name");
    this.#toolCalls++;
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined) {
      if (this.#activeItem.kind === "message") {
        events.push(this.#closeMessageItem());
      } else if (this.#activeItem.kind === "reasoning") {
        events.push(this.#closeReasoningItem());
      } else {
        this.#lifecycle("item cannot open before active item completes");
      }
    }
    const dotIdx = name.indexOf(".");
    const rawName = dotIdx > 0 ? name.slice(dotIdx + 1) : name;
    const namespace = dotIdx > 0 ? name.slice(0, dotIdx) : undefined;
    const ordinal = this.#nextCustomItem++;
    const item: Extract<EncoderItem, { kind: "custom_tool_call" }> = {
      kind: "custom_tool_call",
      id: `ctc_${ordinal}`,
      outputIndex: this.#nextOutputIndex++,
      callId,
      name: rawName,
      ...(namespace !== undefined ? { namespace } : {}),
      input,
    };
    this.#activeItem = item;
    this.#activeBlock = { kind: "custom", index, input, fragments: [] };
    events.push({
      type: "response.output_item.added",
      output_index: item.outputIndex,
      item: {
        type: "custom_tool_call",
        id: item.id,
        call_id: callId,
        name: rawName,
        ...(namespace !== undefined ? { namespace } : {}),
        input: "",
      },
    });
    return this.#result(events);
  }

  #startApplyPatchCall(
    index: number,
    block: Extract<Block, { type: "apply_patch_tool_use" }>,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    const operation = encodeApplyPatchOperation(block.operation);
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined) {
      if (this.#activeItem.kind !== "message")
        this.#lifecycle(
          "apply patch block cannot open before the active call completes",
        );
      events.push(this.#closeMessageItem());
    }
    const ordinal = this.#nextApplyPatchCallItem++;
    const item: Extract<EncoderItem, { kind: "apply_patch_call" }> = {
      kind: "apply_patch_call",
      id: `apc_${ordinal}`,
      outputIndex: this.#nextOutputIndex++,
      block,
    };
    this.#activeItem = item;
    this.#activeBlock = { kind: "apply_patch_call", index, block };
    this.#toolCalls++;
    events.push({
      type: "response.output_item.added",
      output_index: item.outputIndex,
      item: {
        type: "apply_patch_call",
        id: item.id,
        call_id: block.id,
        status: "in_progress",
        operation,
      },
    });
    return this.#result(events);
  }

  #startApplyPatchResult(
    index: number,
    block: Extract<Block, { type: "apply_patch_tool_result" }>,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined) {
      if (this.#activeItem.kind !== "message")
        this.#lifecycle(
          "apply patch result block cannot open before the active item completes",
        );
      events.push(this.#closeMessageItem());
    }
    const ordinal = this.#nextApplyPatchResultItem++;
    const item: Extract<EncoderItem, { kind: "apply_patch_call_output" }> = {
      kind: "apply_patch_call_output",
      id: `apco_${ordinal}`,
      outputIndex: this.#nextOutputIndex++,
      block,
    };
    this.#activeItem = item;
    this.#activeBlock = { kind: "apply_patch_call_output", index, block };
    events.push({
      type: "response.output_item.added",
      output_index: item.outputIndex,
      item: {
        type: "apply_patch_call_output",
        id: item.id,
        call_id: block.tool_use_id,
        status: block.status,
        ...(block.output !== undefined ? { output: block.output } : {}),
      },
    });
    return this.#result(events);
  }

  #delta(
    event: Extract<Event, { type: "content_block_delta" }>,
    ordinal: number,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (
      this.#activeBlock === undefined ||
      event.index !== this.#activeBlock.index
    )
      this.#lifecycle("content_block_delta out of grammar order");
    if (
      this.#activeBlock.kind === "redacted_thinking" ||
      this.#activeBlock.kind === "encrypted_content" ||
      this.#activeBlock.kind === "web_search_call" ||
      this.#activeBlock.kind === "compaction"
    ) {
      this.#lifecycle(
        `${this.#activeBlock.kind} block received unexpected delta`,
      );
    }
    if (this.#activeItem === undefined)
      this.#lifecycle("content block has no active item");
    if (this.#activeBlock.kind === "text") {
      if (event.delta.type === "citation_delta") {
        if (!this.#activeBlock.citationLossSeen) {
          this.#activeBlock.citationLossSeen = true;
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
      if (event.delta.type !== "text_delta")
        this.#lifecycle("text block received non-text delta");
      if (this.#activeItem.kind !== "message")
        this.#lifecycle("text block has non-message item");
      this.#activeBlock.text += event.delta.text;
      return this.#result([
        {
          type: "response.output_text.delta",
          item_id: this.#activeItem.id,
          output_index: this.#activeItem.outputIndex,
          content_index: this.#activeBlock.contentIndex,
          delta: event.delta.text,
        },
      ]);
    }
    if (this.#activeBlock.kind === "thinking") {
      if (event.delta.type === "thinking_delta") {
        if (this.#activeBlock.sawSignatureDelta)
          this.#lifecycle("thinking_delta after signature_delta");
        this.#activeBlock.text += event.delta.text;
        if (this.#activeItem.kind !== "reasoning")
          this.#lifecycle("thinking block has non-reasoning item");
        return this.#result([
          {
            type: this.#activeBlock.reasoningContent
              ? "response.reasoning_text.delta"
              : "response.reasoning_summary_text.delta",
            item_id: this.#activeItem.id,
            output_index: this.#activeItem.outputIndex,
            content_index: this.#activeBlock.contentIndex,
            delta: event.delta.text,
          },
        ]);
      }
      this.#lifecycle("thinking block received non-thinking delta");
    }
    if (this.#activeBlock.kind === "custom") {
      if (
        event.delta.type !== "custom_tool_input_delta" ||
        typeof event.delta.text !== "string"
      )
        this.#lifecycle(
          "custom tool block received invalid custom-input delta",
        );
      if (this.#activeItem.kind !== "custom_tool_call")
        this.#lifecycle("custom tool block has non-custom item");
      this.#activeBlock.fragments.push(event.delta.text);
      return this.#result([
        {
          type: "response.custom_tool_call_input.delta",
          item_id: this.#activeItem.id,
          output_index: this.#activeItem.outputIndex,
          delta: event.delta.text,
        },
      ]);
    }
    if (
      this.#activeBlock.kind === "apply_patch_call" ||
      this.#activeBlock.kind === "apply_patch_call_output"
    ) {
      this.#lifecycle("apply patch block does not accept deltas");
    }
    if (event.delta.type !== "input_json_delta")
      this.#lifecycle("tool block received non-input-json delta");
    if (this.#activeItem.kind !== "function_call")
      this.#lifecycle("tool block has non-function item");
    const fragment = event.delta.partial_json as string;
    this.#activeBlock.fragments.push(fragment);
    return this.#result([
      {
        type: "response.function_call_arguments.delta",
        item_id: this.#activeItem.id,
        output_index: this.#activeItem.outputIndex,
        delta: fragment,
      },
    ]);
  }

  #stopBlock(index: number): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (this.#activeBlock === undefined || index !== this.#activeBlock.index)
      this.#lifecycle("content_block_stop out of grammar order");
    if (
      this.#activeBlock.kind === "redacted_thinking" ||
      this.#activeBlock.kind === "encrypted_content"
    ) {
      this.#activeBlock = undefined;
      return this.#result([]);
    }
    if (this.#activeBlock.kind === "web_search_call") {
      return this.#stopWebSearchCall();
    }
    if (this.#activeBlock.kind === "compaction") {
      return this.#stopCompaction();
    }
    if (this.#activeItem === undefined)
      this.#lifecycle("content block has no active item");
    if (this.#activeBlock.kind === "text") return this.#stopText();
    if (this.#activeBlock.kind === "thinking") return this.#stopThinking();
    if (this.#activeBlock.kind === "apply_patch_call")
      return this.#stopApplyPatchCall();
    if (this.#activeBlock.kind === "apply_patch_call_output")
      return this.#stopApplyPatchResult();
    if (this.#activeBlock.kind === "custom") return this.#stopCustomTool();
    return this.#stopTool();
  }

  #stopThinking(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (
      this.#activeBlock?.kind !== "thinking" ||
      this.#activeItem?.kind !== "reasoning"
    )
      this.#lifecycle("thinking block without active reasoning item");
    const block = this.#activeBlock;
    const item = this.#activeItem;
    this.#activeBlock = undefined;
    if (block.reasoningContent) {
      const part: ResponsesReasoningTextPart = {
        type: "reasoning_text",
        text: block.text,
      };
      item.content[block.contentIndex] = part;
      return this.#result([
        {
          type: "response.reasoning_text.done",
          item_id: item.id,
          output_index: item.outputIndex,
          content_index: block.contentIndex,
          text: block.text,
        },
        {
          type: "response.content_part.done",
          item_id: item.id,
          output_index: item.outputIndex,
          content_index: block.contentIndex,
          part,
        },
      ]);
    }
    const part: ResponsesOutputTextPart = {
      type: "output_text",
      text: block.text,
      annotations: [],
    };
    item.summary[block.contentIndex] = part;
    return this.#result([
      {
        type: "response.reasoning_summary_part.done",
        item_id: item.id,
        output_index: item.outputIndex,
        content_index: block.contentIndex,
        part,
      },
    ]);
  }

  #stopText(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (
      this.#activeBlock?.kind !== "text" ||
      this.#activeItem?.kind !== "message"
    )
      this.#lifecycle("text block without active message item");
    const block = this.#activeBlock;
    const item = this.#activeItem;
    const part: ResponsesOutputTextPart = {
      type: "output_text",
      text: block.text,
      annotations: [],
    };
    item.content[block.contentIndex] = part;
    this.#activeBlock = undefined;
    return this.#result([
      {
        type: "response.output_text.done",
        item_id: item.id,
        output_index: item.outputIndex,
        content_index: block.contentIndex,
        text: block.text,
      },
      {
        type: "response.content_part.done",
        item_id: item.id,
        output_index: item.outputIndex,
        content_index: block.contentIndex,
        part,
      },
    ]);
  }

  #stopCustomTool(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (
      this.#activeBlock?.kind !== "custom" ||
      this.#activeItem?.kind !== "custom_tool_call"
    )
      this.#lifecycle("custom tool block without active custom call");
    const block = this.#activeBlock;
    const item = this.#activeItem;
    const events: ResponsesStreamEvent[] = [];
    if (block.fragments.length === 0) {
      block.fragments.push(block.input);
      events.push({
        type: "response.custom_tool_call_input.delta",
        item_id: item.id,
        output_index: item.outputIndex,
        delta: block.input,
      });
    }
    if (block.fragments.join("") !== block.input)
      this.#lifecycle(
        "custom_tool_use input does not equal concatenated custom_input_delta fragments",
      );
    const completed: ResponsesOutputItem = {
      type: "custom_tool_call",
      id: item.id,
      call_id: item.callId,
      name: item.name,
      ...(item.namespace !== undefined ? { namespace: item.namespace } : {}),
      input: block.input,
    };
    events.push(
      {
        type: "response.custom_tool_call_input.done",
        item_id: item.id,
        output_index: item.outputIndex,
        input: block.input,
      },
      {
        type: "response.output_item.done",
        output_index: item.outputIndex,
        item: completed,
      },
    );
    this.#completed.push(completed);
    this.#activeBlock = undefined;
    this.#activeItem = undefined;
    return this.#result(events);
  }

  #stopApplyPatchCall(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (
      this.#activeBlock?.kind !== "apply_patch_call" ||
      this.#activeItem?.kind !== "apply_patch_call"
    )
      this.#lifecycle("apply patch call block without active call item");
    const block = this.#activeBlock.block;
    const item = this.#activeItem;
    const completed: ResponsesOutputItem = {
      type: "apply_patch_call",
      id: item.id,
      call_id: block.id,
      status: block.status,
      operation: encodeApplyPatchOperation(block.operation),
    };
    this.#completed.push(completed);
    this.#activeBlock = undefined;
    this.#activeItem = undefined;
    return this.#result([
      {
        type: "response.output_item.done",
        output_index: item.outputIndex,
        item: completed,
      },
    ]);
  }

  #stopApplyPatchResult(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (
      this.#activeBlock?.kind !== "apply_patch_call_output" ||
      this.#activeItem?.kind !== "apply_patch_call_output"
    )
      this.#lifecycle("apply patch result block without active result item");
    const block = this.#activeBlock.block;
    const item = this.#activeItem;
    const completed: ResponsesOutputItem = {
      type: "apply_patch_call_output",
      id: item.id,
      call_id: block.tool_use_id,
      status: block.status,
      ...(block.output !== undefined ? { output: block.output } : {}),
    };
    this.#completed.push(completed);
    this.#activeBlock = undefined;
    this.#activeItem = undefined;
    return this.#result([
      {
        type: "response.output_item.done",
        output_index: item.outputIndex,
        item: completed,
      },
    ]);
  }

  #stopTool(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (
      this.#activeBlock?.kind !== "tool" ||
      this.#activeItem?.kind !== "function_call"
    )
      this.#lifecycle("tool block without active function_call item");
    const block = this.#activeBlock;
    const item = this.#activeItem;
    const events: ResponsesStreamEvent[] = [];
    if (block.fragments.length === 0) {
      block.fragments.push(block.input);
      events.push({
        type: "response.function_call_arguments.delta",
        item_id: item.id,
        output_index: item.outputIndex,
        delta: block.input,
      });
    }
    const arguments_ = block.fragments.join("");
    if (arguments_ !== block.input)
      this.#lifecycle(
        "tool_use input does not equal concatenated input_json_delta fragments",
      );
    const completed: ResponsesOutputItem = {
      type: "function_call",
      id: item.id,
      call_id: item.callId,
      name: item.name,
      ...(item.namespace !== undefined ? { namespace: item.namespace } : {}),
      status: "completed",
      arguments: arguments_,
    };
    events.push(
      {
        type: "response.function_call_arguments.done",
        item_id: item.id,
        output_index: item.outputIndex,
        call_id: item.callId,
        name: item.name,
        arguments: arguments_,
      },
      {
        type: "response.output_item.done",
        output_index: item.outputIndex,
        item: completed,
      },
    );
    this.#completed.push(completed);
    this.#activeBlock = undefined;
    this.#activeItem = undefined;
    return this.#result(events);
  }

  #messageDelta(
    stopReason: StopReason,
    usage: Usage,
    terminal?: Terminal,
    citations?: readonly WebCitation[],
    resumption?: Resumption,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    try {
      // Build and fully validate the terminal event before mutating any
      // state, so a rejected event — grammar order, usage shape, counts,
      // derived total, or stop reason — leaves no partial output, rolls the
      // loss ordinal back, and can be retried (spec/20 §2.2).
      if (!this.#started || this.#terminal || this.#activeBlock !== undefined)
        this.#lifecycle("message_delta out of grammar order");
      validateUsage(usage);
      let terminalLoss: Loss | undefined;
      if (this.#terminalFacts && terminal !== undefined) {
        validateTerminal(terminal, stopReason);
        switch (terminal.category) {
          case "completed":
          case "refusal":
          case "failed":
            break;
          case "requires_action":
            if (this.#toolCalls === 0)
              this.#lifecycle("requires_action terminal has no retained call");
            break;
          case "incomplete":
            if (
              terminal.native !== "max_output_tokens" &&
              terminal.native !== "content_filter"
            )
              terminalLoss = terminalNotEncodableLoss(terminal);
            break;
          case "cancelled":
          case "budget_exceeded":
            terminalLoss = terminalNotEncodableLoss(terminal);
            break;
        }
      }
      const citationLosses: Loss[] = [];
      if (this.#citations && citations !== undefined) {
        for (const [k, citation] of citations.entries()) {
          validateWebCitation(citation);
          citationLosses.push({
            path: `events[${this.#eventOrdinal - 1}].delta.citations[${k}]`,
            field: "citations",
            reason: "unsupported-semantic",
            detail:
              "Responses streaming cannot attach citations after the text block closed",
          });
        }
      }
      if (resumption !== undefined) {
        citationLosses.push({
          path: "stop_details.resumption",
          field: "resumption",
          reason: "unsupported-semantic",
          detail: RESUMPTION_LOSS_DETAIL,
        });
      }
      if (terminalLoss !== undefined) {
        this.#terminal = true;
        return { value: [], losses: [terminalLoss, ...citationLosses] };
      }
      const result = this.#terminalEvent(
        stopReason,
        usage,
        this.#terminalFacts ? terminal : undefined,
      );
      const events: ResponsesStreamEvent[] = [];
      if (this.#activeItem !== undefined) {
        if (this.#activeItem.kind === "message") {
          events.push(this.#closeMessageItem());
        } else if (this.#activeItem.kind === "reasoning") {
          events.push(this.#closeReasoningItem());
        } else {
          this.#lifecycle("message_delta with an uncompleted item");
        }
      }
      events.push(result.value);
      this.#terminal = true;
      return {
        value: events,
        losses: [...result.losses, ...citationLosses],
      };
    } catch (error) {
      this.#eventOrdinal--;
      throw error;
    }
  }

  #openMessageItem(
    phase?: MessagePhase,
  ): Extract<EncoderItem, { kind: "message" }> {
    const ordinal = this.#nextMessageItem++;
    return {
      kind: "message",
      id: this.#generatedId("msg", ordinal),
      outputIndex: this.#nextOutputIndex++,
      content: [],
      nextContentIndex: 0,
      ...(phase === undefined ? {} : { phase }),
    };
  }

  #openFunctionCallItem(
    callId: string,
    name: string,
    namespace?: string,
  ): Extract<EncoderItem, { kind: "function_call" }> {
    const ordinal = this.#nextFunctionItem++;
    return {
      kind: "function_call",
      id: this.#generatedId("fc", ordinal),
      outputIndex: this.#nextOutputIndex++,
      callId,
      name,
      ...(namespace !== undefined ? { namespace } : {}),
    };
  }

  #closeReasoningItem(): ResponsesStreamEvent {
    const item = this.#activeItem as Extract<
      EncoderItem,
      { kind: "reasoning" }
    >;
    this.#activeItem = undefined;
    const completed: ResponsesOutputItem = {
      type: "reasoning",
      id: item.id,
      status: "completed",
      ...(item.summary.length > 0 ? { summary: item.summary } : {}),
      ...(item.content.length > 0 ? { content: item.content } : {}),
      ...(item.encryptedContent !== undefined
        ? { encrypted_content: item.encryptedContent }
        : {}),
    };
    this.#completed.push(completed);
    return {
      type: "response.output_item.done",
      output_index: item.outputIndex,
      item: completed,
    };
  }

  #closeMessageItem(): ResponsesStreamEvent {
    if (this.#activeItem?.kind !== "message")
      this.#lifecycle("no active message item");
    const item = this.#activeItem;
    const completed: ResponsesOutputItem = {
      type: "message",
      id: item.id,
      status: "completed",
      role: "assistant",
      ...(item.phase === undefined ? {} : { phase: item.phase }),
      content: item.content,
    };
    this.#completed.push(completed);
    this.#activeItem = undefined;
    return {
      type: "response.output_item.done",
      output_index: item.outputIndex,
      item: completed,
    };
  }

  #terminalEvent(
    stopReason: StopReason,
    usage: Usage,
    terminal?: Terminal,
  ): ConversionResult<ResponsesStreamEvent> {
    validateUsage(usage);
    const response = this.#response("completed", usage, this.#completed);
    if (terminal?.category === "failed")
      return this.#result({
        type: "response.failed",
        response: { ...response, status: "failed" },
      });
    if (terminal?.category === "incomplete" && terminal.native !== undefined)
      return this.#result({
        type: "response.incomplete",
        response: {
          ...response,
          status: "incomplete",
          incomplete_details: { reason: terminal.native },
        },
      });
    switch (stopReason) {
      case "end_turn":
      case "tool_use":
        return this.#result({ type: "response.completed", response });
      case "max_tokens":
        return this.#result({
          type: "response.incomplete",
          response: {
            ...response,
            status: "incomplete",
            incomplete_details: { reason: "max_output_tokens" },
          },
        });
      case "refusal":
        return this.#result({
          type: "response.failed",
          response: {
            ...response,
            status: "failed",
            error: { code: "refusal", message: "" },
          },
        });
      case "stop_sequence":
        return {
          value: { type: "response.completed", response },
          losses: [
            {
              path: "",
              field: "stop_sequence",
              reason: "unmapped-value",
              detail:
                "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost",
            },
          ],
        };
      default:
        this.#lifecycle(
          `stop reason ${JSON.stringify(stopReason)} has no Responses equivalent`,
        );
    }
  }

  #response(
    status: string,
    usage?: Usage,
    output: readonly ResponsesOutputItem[] = [],
  ): ResponsesResponse {
    const encodedUsage =
      usage === undefined
        ? undefined
        : {
            input_tokens: encodeUsageInteger(
              usage.input_tokens,
              "usage.input_tokens",
            ),
            output_tokens: encodeUsageInteger(
              usage.output_tokens,
              "usage.output_tokens",
            ),
            ...(usage.input_tokens_details === undefined
              ? {}
              : {
                  input_tokens_details: {
                    cached_tokens: encodeUsageInteger(
                      usage.input_tokens_details.cached_tokens,
                      "usage.input_tokens_details.cached_tokens",
                    ),
                    ...(usage.input_tokens_details.cache_write_tokens ===
                    undefined
                      ? {}
                      : {
                          cache_write_tokens: encodeUsageInteger(
                            usage.input_tokens_details.cache_write_tokens,
                            "usage.input_tokens_details.cache_write_tokens",
                          ),
                        }),
                    ...(usage.input_tokens_details
                      .cache_write_tokens_details === undefined
                      ? {}
                      : {
                          cache_write_tokens_details:
                            encodeCacheWriteTokensDetails(
                              usage.input_tokens_details
                                .cache_write_tokens_details,
                              (value, path) => encodeUsageInteger(value, path),
                            ),
                        }),
                  },
                }),
            ...(usage.output_tokens_details === undefined
              ? {}
              : {
                  output_tokens_details: {
                    reasoning_tokens: encodeUsageInteger(
                      usage.output_tokens_details.reasoning_tokens,
                      "usage.output_tokens_details.reasoning_tokens",
                    ),
                  },
                }),
          };
    return {
      id: this.#id,
      object: "response",
      status,
      model: this.#model,
      output,
      ...(encodedUsage === undefined
        ? {}
        : {
            usage: {
              input_tokens: encodedUsage.input_tokens,
              output_tokens: encodedUsage.output_tokens,
              total_tokens: encodeUsageInteger(
                encodedUsage.input_tokens + encodedUsage.output_tokens,
                "usage.total_tokens",
              ),
              ...(encodedUsage.input_tokens_details === undefined
                ? {}
                : {
                    input_tokens_details: encodedUsage.input_tokens_details,
                  }),
              ...(encodedUsage.output_tokens_details === undefined
                ? {}
                : {
                    output_tokens_details: encodedUsage.output_tokens_details,
                  }),
            },
          }),
    };
  }

  #generatedId(prefix: string, ordinal: number): string {
    return `${prefix}_abc${String(123 + 333 * ordinal).padStart(3, "0")}`;
  }

  #result<T>(value: T): ConversionResult<T> {
    return { value, losses: [] };
  }

  #lifecycle(message: string): never {
    throw new OxaError("stream-lifecycle", `responses: ${message}`);
  }

  #startEncryptedContent(
    index: number,
    block: Extract<Block, { type: "encrypted_content" }>,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (block.data === "")
      this.#lifecycle("encrypted_content data is required");
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined && this.#activeItem.kind === "message") {
      events.push(this.#closeMessageItem());
    }
    if (
      this.#activeItem !== undefined &&
      this.#activeItem.kind !== "reasoning"
    ) {
      this.#lifecycle(
        "encrypted_content cannot open before active item completes",
      );
    }
    if (
      this.#activeItem !== undefined &&
      (this.#activeItem as any).encryptedContent !== undefined
    ) {
      events.push(this.#closeReasoningItem());
    }
    if (this.#activeItem === undefined) {
      const ordinal = this.#nextReasoningItem++;
      const outputIndex = this.#nextOutputIndex++;
      const id = this.#generatedId("rs", ordinal);
      const item: Extract<EncoderItem, { kind: "reasoning" }> = {
        kind: "reasoning",
        id,
        outputIndex,
        summary: [],
        nextSummaryIndex: 0,
        content: [],
        nextContentIndex: 0,
        encryptedContent: block.data,
      };
      this.#activeItem = item;
      events.push({
        type: "response.output_item.added",
        output_index: outputIndex,
        item: {
          id,
          type: "reasoning",
          status: "in_progress",
        },
      });
    } else {
      (this.#activeItem as any).encryptedContent = block.data;
    }
    this.#activeBlock = { kind: "encrypted_content", index };
    return this.#result(events);
  }

  #startWebSearchCall(
    index: number,
    block: Extract<Block, { type: "web_search_call" }>,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    inspectWebSearchCall(block.id, block.status, block.action);
    validateWebSearchExtra(block.extra);
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined && this.#activeItem.kind === "message") {
      events.push(this.#closeMessageItem());
    }
    const outputIndex = this.#nextOutputIndex++;
    const item = {
      type: "web_search_call" as const,
      id: block.id,
      status: block.status,
      action: block.action,
      ...(block.extra ?? {}),
    };
    this.#activeItem = {
      kind: "web_search_call",
      id: block.id,
      outputIndex,
      item,
    };
    this.#activeBlock = {
      kind: "web_search_call",
      index,
    };
    events.push({
      type: "response.output_item.added",
      output_index: outputIndex,
      item,
    });
    return this.#result(events);
  }

  #startCompaction(
    index: number,
    block: Extract<Block, { type: "compaction_item" }>,
  ): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (block.encrypted_content === "")
      this.#lifecycle(
        "responses: compaction item encrypted_content is required",
      );
    const events: ResponsesStreamEvent[] = [];
    if (this.#activeItem !== undefined) {
      if (this.#activeItem.kind === "message") {
        events.push(this.#closeMessageItem());
      } else {
        this.#lifecycle(
          "responses: compaction cannot open before the active item completes",
        );
      }
    }
    const id =
      block.id === undefined || block.id === "" ? "cmp_abc123" : block.id;
    const item: ResponsesOutputItem = {
      type: "compaction",
      id,
      encrypted_content: block.encrypted_content,
      ...(block.created_by === undefined || block.created_by === ""
        ? {}
        : { created_by: block.created_by }),
    };
    const outputIndex = this.#nextOutputIndex++;
    this.#activeItem = { kind: "compaction", id, outputIndex, item };
    this.#activeBlock = { kind: "compaction", index };
    events.push({
      type: "response.output_item.added",
      output_index: outputIndex,
      item,
    });
    return this.#result(events);
  }

  #stopCompaction(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (this.#activeItem?.kind !== "compaction") {
      this.#lifecycle("responses: compaction stop without an active item");
    }
    const item = this.#activeItem;
    this.#completed.push(item.item);
    const outputIndex = item.outputIndex;
    this.#activeItem = undefined;
    this.#activeBlock = undefined;
    return this.#result([
      {
        type: "response.output_item.done",
        output_index: outputIndex,
        item: item.item,
      },
    ]);
  }

  #stopWebSearchCall(): ConversionResult<readonly ResponsesStreamEvent[]> {
    if (this.#activeItem?.kind !== "web_search_call") {
      this.#lifecycle("web_search_call stop without active item");
    }
    const item = this.#activeItem;
    this.#completed.push(item.item);
    this.#activeItem = undefined;
    this.#activeBlock = undefined;
    return this.#result([
      {
        type: "response.output_item.done",
        output_index: item.outputIndex,
        item: item.item,
      },
    ]);
  }
}
