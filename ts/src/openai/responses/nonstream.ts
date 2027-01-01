import { OxaError } from "../../error.js";
import {
  inspectWebSearchCall,
  validateWebSearchExtra,
} from "../../ir/web-search.js";
import { codePointLength } from "../../ir/citation.js";
import {
  assertSourceMatches,
  fromValue,
  integer,
  isJsonArray,
  isJsonNumber,
  jsonText,
  parseJson,
  sourceTextOf,
  stringifyJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import type {
  ConversionResult,
  Loss,
  LossReason,
  StrictConversionResult,
} from "../../loss.js";
import {
  classifyToolCalls,
  planStrictRequest,
  requestSchemaSites,
  SCHEMA_HOST_OPENAI_STRICT,
  SCHEMA_TARGET_JSON_SCHEMA,
  terminalNotEncodableLoss,
  validateTerminal,
} from "../../ir/index.js";
import {
  collectOmittedNativeRequestLosses,
  RESUMPTION_LOSS_DETAIL,
} from "../../ir/native.js";
import type { ToolChangeGroup, ToolChangePart } from "../../ir/types.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";
import {
  encodeCacheWriteTokensDetails,
  encodeUsageInteger,
  parseUsageInteger,
  validateCitation,
  validateRequest,
  hasRunningToolResults,
  validateWebCitation,
  validateWebCitations,
  ENCRYPTED_CONTENT_LOSS_DETAIL,
  DEFER_LOADING_LOSS_DETAIL,
  PROMPT_CACHE_KEY_LOSS_DETAIL,
  PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
  PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL,
  RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL,
  phaseOmissions,
  presentMessagePhase,
  thinkingKindOmissions,
  validateBlockStandardFields,
  validateUsage,
  WEB_SEARCH_HISTORY_LOSS_DETAIL,
  NATIVE_KIND_PROMPT_CACHE_OPTIONS,
  NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
  type NativeAnnotation,
} from "../../ir/index.js";
import {
  auditWire,
  droppedUnits,
  mergeWireLosses,
} from "../../json/wire-audit.js";
import { stringMetadata } from "../../json/metadata.js";
import { RESPONSES_REQUEST, RESPONSES_RESPONSE } from "./audit.js";
import {
  applyPhaseToBlocks,
  decodeCacheWriteTokensDetails,
  decodeMessagePhase,
  messagePhaseNoCarrierLoss,
} from "./standard-fields.js";
import type {
  ApplyPatchOperation,
  Block,
  ConversionResultWithTerminal,
  ImageBlock,
  Message,
  MessagePhase,
  ReasoningEffort,
  Request,
  Response,
  ResponseFormat,
  Terminal,
  Tool,
  ToolChoice,
  ToolResultBlock,
  TextCitation,
  WebCitation,
  WebSearchCallBlock,
} from "../../ir/index.js";

function canonicalizeJsonValue(value: JsonValue): JsonValue {
  if (Array.isArray(value)) return value.map(canonicalizeJsonValue);
  if (value !== null && typeof value === "object") {
    const sorted: Record<string, JsonValue> = Object.create(null);
    for (const key of Object.keys(value).sort()) {
      sorted[key] = canonicalizeJsonValue(
        (value as Record<string, JsonValue>)[key]!,
      );
    }
    return sorted;
  }
  return value;
}

function isAdditionalTools(value: unknown): boolean {
  if (
    typeof value !== "object" ||
    value === null ||
    Array.isArray(value) ||
    isJsonNumber(value)
  )
    return false;
  const item = value as JsonObject;
  return item.type === "additional_tools";
}

export function decodeWebSearchCall(
  item: JsonObject,
  path: string,
  losses: Loss[],
): WebSearchCallBlock {
  const id = nonEmptyString(item.id, `${path}.id`);
  const status = nonEmptyString(item.status, `${path}.status`);
  const { action, unknown } = inspectWebSearchCall(
    id,
    status,
    item.action,
    path,
  );
  for (const field of unknown)
    losses.push(loss(field.path, field.field, "unmapped-field"));
  const extra: Record<string, JsonValue> = Object.create(null) as Record<
    string,
    JsonValue
  >;
  for (const [key, value] of Object.entries(item)) {
    if (!["type", "id", "status", "action"].includes(key)) extra[key] = value;
  }
  return {
    type: "web_search_call",
    id,
    status,
    action,
    ...(Object.keys(extra).length ? { extra } : {}),
  };
}

export interface NonstreamOptions {
  readonly modelMapper?: ModelMapper;
  /** Names an anonymous json_schema response format. Only the strict-schema
   * entry point reads it (spec/24 N-SC-17). */
  readonly schemaFallbackName?: string;
  /** Enables the host keyword-subset check of spec/24 N-SC-18 (Table O on
   * strict-flagged sites). Off by default. */
  readonly hostSchemaValidation?: boolean;
  /** spec/19 N-AUD-2: opts request encoding into rendering plain wav/mp3
   * inline audio as the nested input_audio object; default off (inline audio
   * then stays an audio_url data URL). */
  readonly officialAudioOutput?: boolean;
}

export function decodeRequest(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Request> {
  const result = decodeRequestObject(wire, options);
  const audit = auditWire(
    wire,
    RESPONSES_REQUEST,
    droppedUnits(result.losses),
    undefined,
    result.losses.length > 0,
  );
  return { value: result.value, losses: mergeWireLosses(result.losses, audit) };
}

export function decodeRequestJSON(
  raw: string,
  options: NonstreamOptions = {},
): ConversionResult<Request> {
  return decodeRequest(objectOrThrow(parseJson(raw), "request"), options);
}

function decodeRequestObject(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Request> {
  const losses: Loss[] = [];
  let effortValue: ReasoningEffort | undefined;
  let formatValue: ResponseFormat | undefined;
  let verbosityValue: "low" | "medium" | "high" | undefined;
  if (wire.text !== undefined && wire.text !== null) {
    const text = object(wire.text, "text");
    if (text.verbosity !== undefined && text.verbosity !== null) {
      const verbosity = string(text.verbosity, "text.verbosity");
      if (verbosity === "low" || verbosity === "medium" || verbosity === "high")
        verbosityValue = verbosity;
      else losses.push(loss("text.verbosity", "verbosity", "unmapped-value"));
    }
    if (text.format !== undefined)
      formatValue = decodeTextFormat(text.format, losses);
  }
  if (wire.reasoning !== undefined) {
    const reasoning = object(wire.reasoning, "reasoning");
    if (reasoning.effort !== undefined && reasoning.effort !== null) {
      const effort = string(reasoning.effort, "reasoning.effort");
      if (
        effort === "minimal" ||
        effort === "low" ||
        effort === "medium" ||
        effort === "high" ||
        effort === "xhigh" ||
        effort === "max"
      )
        effortValue = effort;
      else losses.push(loss("reasoning.effort", "effort", "unmapped-value"));
    }
    if (reasoning.summary !== undefined)
      losses.push(loss("reasoning.summary", "summary", "unmapped-field"));
  }

  const system: {
    readonly type: "text";
    readonly text: string;
    readonly role?: "developer";
  }[] = [];
  if (wire.instructions !== undefined)
    system.push({
      type: "text",
      text: string(wire.instructions, "instructions"),
    });
  const seenNames = new Set<string>();
  const tools: Tool[] = [];
  const toolChangeGroups: ToolChangeGroup[] = [];
  for (const [index, entry] of optionalArray(wire.tools, "tools").entries()) {
    const decoded = decodeResponsesToolItem(
      entry,
      [],
      "",
      undefined,
      `tools[${index}]`,
      seenNames,
      losses,
    );
    tools.push(...decoded);
  }
  let toolChoice = decodeToolChoice(wire.tool_choice, losses);
  if (wire.parallel_tool_calls !== undefined) {
    if (typeof wire.parallel_tool_calls !== "boolean") {
      throw new TypeError("responses: parallel_tool_calls must be a boolean");
    }
    const dp = !wire.parallel_tool_calls;
    if (!toolChoice) {
      toolChoice = { mode: "auto", disable_parallel: dp };
    } else {
      toolChoice = { ...toolChoice, disable_parallel: dp };
    }
  }
  const messages: Message[] = [];
  const compactionItems: {
    encrypted_content: string;
    id?: string;
    created_by?: string;
    after_message: number;
  }[] = [];
  const addToolGroup = (
    item: JsonObject,
    index: number,
    contentIndex: number,
  ): void => {
    if (item.role !== "developer")
      fail(`input[${index}].role must be developer`);
    const entries = array(item.tools, `input[${index}].tools`);
    const names = new Set<string>();
    const parts: ToolChangePart[] = [];
    for (const [toolIndex, entry] of entries.entries()) {
      const decoded = decodeResponsesToolItem(
        entry,
        [],
        "",
        undefined,
        `input[${index}].tools[${toolIndex}]`,
        names,
        losses,
      );
      parts.push(
        ...decoded.map(
          (tool): ToolChangePart => ({
            type: "tool_change",
            change: { op: "add", tool },
          }),
        ),
      );
    }
    const extra = Object.fromEntries(
      Object.entries(item).filter(
        ([key]) => !["type", "role", "id", "tools"].includes(key),
      ),
    ) as JsonObject;
    toolChangeGroups.push({
      message_index: messages.length,
      content_index: contentIndex,
      parts,
      ...(item.id === undefined
        ? {}
        : { id: string(item.id, `input[${index}].id`) }),
      ...(Object.keys(extra).length ? { extra } : {}),
    });
  };
  if (typeof wire.input === "string") {
    messages.push({
      role: "user",
      content: [{ type: "text", text: wire.input }],
    });
  } else {
    const items = array(wire.input, "input");
    const {
      decodedCalls,
      decodedResults,
      dropped,
      losses: pairLosses,
    } = precheckApplyPatchPairs(items);
    losses.push(...pairLosses);

    for (let index = 0; index < items.length; ) {
      const item = object(items[index], `input[${index}]`);
      const type =
        item.type === undefined
          ? "message"
          : string(item.type, `input[${index}].type`);
      if (type === "compaction") {
        compactionItems.push({
          ...compactionFields(item, `input[${index}]`),
          after_message: messages.length - 1,
        });
        index += 1;
        continue;
      }
      if (
        type === "function_call" ||
        type === "custom_tool_call" ||
        type === "apply_patch_call" ||
        type === "reasoning" ||
        type === "web_search_call" ||
        (type === "message" && item.role === "assistant")
      ) {
        const thinking: Block[] = [];
        const texts: Block[] = [];
        const calls: Block[] = [];
        const markers: { group: number; calls: number }[] = [];
        while (index < items.length) {
          const current = object(items[index], `input[${index}]`);
          const currentType =
            current.type === undefined
              ? "message"
              : string(current.type, `input[${index}].type`);
          if (isAdditionalTools(current)) {
            addToolGroup(current, index, 0);
            markers.push({
              group: toolChangeGroups.length - 1,
              calls: calls.length,
            });
            index += 1;
            continue;
          }
          if (currentType === "reasoning") {
            const summary =
              current.summary === undefined
                ? []
                : array(current.summary, `input[${index}].summary`);
            for (
              let partIndex = 0;
              partIndex < summary.length;
              partIndex += 1
            ) {
              const partPath = `input[${index}].summary[${partIndex}]`;
              const part = object(summary[partIndex], partPath);
              if (part.type !== "output_text" && part.type !== "summary_text") {
                losses.push(loss(partPath, "type", "unsupported-semantic"));
                continue;
              }
              if (
                part.annotations !== undefined &&
                array(part.annotations, `${partPath}.annotations`).length > 0
              )
                losses.push(
                  loss(
                    `${partPath}.annotations`,
                    "annotations",
                    "unmapped-field",
                  ),
                );
              const text = string(part.text, `${partPath}.text`);
              if (text !== "")
                thinking.push({ type: "thinking", thinking: text });
            }
            if (current.content !== undefined && current.content !== null) {
              const contentParts = array(
                current.content,
                `input[${index}].content`,
              );
              thinking.push(
                ...decodeReasoningContent(
                  contentParts,
                  `input[${index}].content`,
                  losses,
                ),
              );
            }
            if (
              current.encrypted_content !== undefined &&
              current.encrypted_content !== null
            ) {
              const cipher = string(
                current.encrypted_content,
                `input[${index}].encrypted_content`,
              );
              if (cipher !== "") {
                thinking.push({ type: "encrypted_content", data: cipher });
              }
            }
            index += 1;
            continue;
          }
          if (currentType === "web_search_call") {
            calls.push(decodeWebSearchCall(current, `input[${index}]`, losses));
            index += 1;
            continue;
          }
          if (currentType === "apply_patch_call") {
            if (dropped.has(index)) {
              index += 1;
              continue;
            }
            const block = decodedCalls.get(index);
            if (block !== undefined) {
              calls.push(block);
              index += 1;
              continue;
            }
            fail(`input[${index}]: unpaired apply_patch_call (INV-3)`);
          }
          if (currentType === "function_call") {
            const rawName = nonEmptyString(
              current.name,
              `input[${index}].name`,
            );
            const ns =
              typeof current.namespace === "string" ? current.namespace : "";
            const finalName =
              ns !== "" && !rawName.startsWith(ns + ".")
                ? `${ns}.${rawName}`
                : rawName;
            calls.push({
              type: "tool_use",
              id: nonEmptyString(current.call_id, `input[${index}].call_id`),
              name: finalName,
              input: jsonText(
                string(current.arguments, `input[${index}].arguments`),
              ),
            });
            index += 1;
            continue;
          }
          if (currentType === "custom_tool_call") {
            const rawName = nonEmptyString(
              current.name,
              `input[${index}].name`,
            );
            const ns =
              typeof current.namespace === "string" ? current.namespace : "";
            const finalName =
              ns !== "" && !rawName.startsWith(ns + ".")
                ? `${ns}.${rawName}`
                : rawName;
            calls.push({
              type: "custom_tool_use",
              id: nonEmptyString(current.call_id, `input[${index}].call_id`),
              name: finalName,
              input: string(current.input, `input[${index}].input`),
            });
            index += 1;
            continue;
          }
          if (currentType !== "message" || current.role !== "assistant") break;
          const phaseResult = decodeMessagePhase(
            current.phase,
            `input[${index}]`,
          );
          losses.push(...phaseResult.losses);
          const decoded = decodeContent(
            current.content,
            `input[${index}].content`,
            losses,
            false,
          );
          const applied = applyPhaseToBlocks(decoded, phaseResult.phase);
          if (phaseResult.phase !== undefined && !applied.applied)
            losses.push(messagePhaseNoCarrierLoss(`input[${index}]`));
          texts.push(
            ...(applied.blocks.length === 0
              ? [{ type: "text" as const, text: "" }]
              : applied.blocks),
          );
          index += 1;
        }
        const content = [...thinking, ...texts, ...calls];
        for (const marker of markers) {
          const group = toolChangeGroups[marker.group]!;
          toolChangeGroups[marker.group] = {
            ...group,
            content_index: thinking.length + texts.length + marker.calls,
          };
        }
        if (content.length > 0) {
          messages.push({
            role: "assistant",
            content,
          });
        }
        continue;
      }
      if (
        type === "function_call_output" ||
        type === "custom_tool_call_output" ||
        type === "apply_patch_call_output"
      ) {
        const content: Block[] = [];
        while (index < items.length) {
          const current = object(items[index], `input[${index}]`);
          if (isAdditionalTools(current)) {
            addToolGroup(current, index, content.length);
            index += 1;
            continue;
          }
          if (
            current.type !== "function_call_output" &&
            current.type !== "custom_tool_call_output" &&
            current.type !== "apply_patch_call_output"
          )
            break;
          if (current.type === "apply_patch_call_output") {
            if (dropped.has(index)) {
              index += 1;
              continue;
            }
            const block = decodedResults.get(index);
            if (block !== undefined) {
              content.push(block);
              index += 1;
              continue;
            }
            fail(`input[${index}]: unpaired apply_patch_call_output (INV-3)`);
          }
          const callId = nonEmptyString(
            current.call_id,
            `input[${index}].call_id`,
          );
          if (current.type === "custom_tool_call_output")
            content.push({
              type: "custom_tool_result",
              tool_use_id: callId,
              output: decodeCustomOutput(
                current.output,
                `input[${index}].output`,
                losses,
              ),
            });
          else
            content.push({
              type: "tool_result",
              tool_use_id: callId,
              content: decodeFunctionOutput(
                current.output,
                `input[${index}].output`,
                losses,
              ),
            });
          index += 1;
        }
        if (content.length > 0) {
          messages.push({ role: "user", content });
        }
        continue;
      }
      if (type === "message") {
        const role = string(item.role, `input[${index}].role`);
        const content = decodeContent(
          item.content,
          `input[${index}].content`,
          losses,
          role === "user",
        );
        if (role === "system" || role === "developer") {
          const phaseResult = decodeMessagePhase(item.phase, `input[${index}]`);
          losses.push(...phaseResult.losses);
          if (phaseResult.phase !== undefined)
            losses.push(
              loss(`input[${index}].phase`, "phase", "unmapped-field"),
            );
          for (let child = 0; child < content.length; child += 1) {
            const block = content[child]!;
            if (block.type === "text")
              system.push(
                role === "developer"
                  ? { ...block, role: "developer" as const }
                  : block,
              );
            else
              losses.push(
                loss(
                  `input[${index}].content[${child}]`,
                  "content",
                  "unsupported-semantic",
                ),
              );
          }
        } else if (role === "user") {
          const phaseResult = decodeMessagePhase(item.phase, `input[${index}]`);
          losses.push(...phaseResult.losses);
          const base =
            content.length === 0
              ? [{ type: "text" as const, text: "" }]
              : content;
          const applied = applyPhaseToBlocks(base, phaseResult.phase);
          if (phaseResult.phase !== undefined && !applied.applied)
            losses.push(messagePhaseNoCarrierLoss(`input[${index}]`));
          messages.push({ role, content: applied.blocks });
        } else fail(`input[${index}]: unknown role ${role}`);
        index += 1;
        continue;
      }
      if (type === "additional_tools") {
        addToolGroup(item, index, -1);
        index += 1;
        continue;
      }
      losses.push(loss(`input[${index}]`, "type", "unsupported-semantic"));
      index += 1;
    }
  }
  if (messages.length === 0 && system.length > 0) {
    messages.push({ role: "user", content: [{ type: "text", text: "" }] });
    losses.push({
      path: "input",
      field: "input",
      reason: "degraded",
      detail:
        "An empty user message was added because the IR requires at least one conversation message.",
    });
  }
  const params = {
    ...(wire.temperature === undefined
      ? {}
      : { temperature: number(wire.temperature, "temperature") }),
    ...(wire.top_p === undefined ? {} : { top_p: number(wire.top_p, "top_p") }),
    ...(wire.max_output_tokens === undefined
      ? {}
      : {
          max_tokens: whole(wire.max_output_tokens, "max_output_tokens"),
        }),
    ...(wire.top_logprobs === undefined
      ? {}
      : {
          top_logprobs: whole(wire.top_logprobs, "top_logprobs"),
        }),
    ...(effortValue === undefined ? {} : { reasoning_effort: effortValue }),
    ...(verbosityValue === undefined ? {} : { verbosity: verbosityValue }),
    ...(formatValue === undefined ? {} : { response_format: formatValue }),
  };
  const native: NativeAnnotation[] = [];
  if (wire.prompt_cache_key !== undefined) {
    if (typeof wire.prompt_cache_key !== "string") {
      throw new TypeError("responses: prompt_cache_key must be a string");
    }
    native.push({
      source: "openai",
      kind: "prompt_cache_key",
      value: JSON.stringify(wire.prompt_cache_key),
      omission: {
        field: "prompt_cache_key",
        reason: "unmapped-field",
        detail: PROMPT_CACHE_KEY_LOSS_DETAIL,
      },
    });
  }
  if (wire.prompt_cache_options !== undefined) {
    if (
      wire.prompt_cache_options !== null &&
      (typeof wire.prompt_cache_options !== "object" ||
        Array.isArray(wire.prompt_cache_options))
    ) {
      throw new TypeError(
        "responses: prompt_cache_options must be an object or null",
      );
    }
    if (wire.prompt_cache_options !== null) {
      validatePromptCacheOptionsFields(
        wire.prompt_cache_options as JsonObject,
        "prompt_cache_options",
      );
    }
    native.push({
      source: "openai",
      kind: NATIVE_KIND_PROMPT_CACHE_OPTIONS,
      value: JSON.stringify(wire.prompt_cache_options),
      omission: {
        field: "prompt_cache_options",
        reason: "unmapped-field",
        detail: PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
      },
    });
  }
  if (wire.context_management !== undefined) {
    if (!Array.isArray(wire.context_management)) {
      throw new TypeError("responses: context_management must be an array");
    }
    const kept: JsonObject[] = [];
    wire.context_management.forEach((entry, i) => {
      const path = `context_management[${i}]`;
      const obj = object(entry, path);
      const entryType = object(entry, path).type;
      if (typeof entryType !== "string" || entryType === "")
        throw new TypeError(`responses: ${path}.type is required`);
      if (entryType !== "compaction") {
        losses.push({
          path: `${path}.type`,
          field: "type",
          reason: "unmapped-value",
          detail: `unknown context_management type "${entryType}"`,
        });
        return;
      }
      const threshold = obj.compact_threshold;
      if (threshold !== undefined) {
        if (!isJsonNumber(threshold) || !threshold.isInteger)
          throw new TypeError(
            `responses: ${path}.compact_threshold must be an integer`,
          );
        if (Number(threshold.token) < 1000)
          throw new TypeError(
            `responses: ${path}.compact_threshold must be at least 1000`,
          );
      }
      kept.push({
        type: "compaction",
        ...(threshold === undefined ? {} : { compact_threshold: threshold }),
      });
    });
    if (kept.length > 0) {
      native.push({
        source: "openai",
        kind: "context_management",
        value: stringifyJson(canonicalizeJsonValue(kept)),
        omission: {
          field: "context_management",
          reason: "unmapped-field",
          detail: RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL,
        },
      });
    }
  }
  const request: Request = {
    model: mapModel(options.modelMapper, string(wire.model, "model")),
    ...(system.length === 0 ? {} : { system }),
    messages,
    ...(tools.length === 0 ? {} : { tools }),
    ...(toolChangeGroups.length === 0
      ? {}
      : { tool_change_groups: toolChangeGroups }),
    ...(toolChoice === undefined ? {} : { tool_choice: toolChoice }),
    ...(Object.keys(params).length === 0 ? {} : { params }),
    ...stringMetadata(wire.metadata, "responses"),
    ...(native.length === 0 ? {} : { native }),
    ...(compactionItems.length === 0
      ? {}
      : { compaction_items: compactionItems }),
  };
  validateRequest(request);
  return { value: request, losses };
}

function precheckApplyPatchPairs(items: readonly JsonValue[]): {
  decodedCalls: Map<number, Block>;
  decodedResults: Map<number, Block>;
  dropped: Set<number>;
  losses: Loss[];
} {
  const decodedCalls = new Map<number, Block>();
  const decodedResults = new Map<number, Block>();
  const dropped = new Set<number>();
  const losses: Loss[] = [];

  let i = 0;
  while (i < items.length) {
    const item = items[i];
    if (
      typeof item !== "object" ||
      item === null ||
      isJsonArray(item) ||
      isJsonNumber(item)
    ) {
      i++;
      continue;
    }
    if (item.type === "apply_patch_call_output") {
      fail(
        `input[${i}]: apply_patch tool result without preceding tool calls (INV-3)`,
      );
    }
    const type = item.type === undefined ? "message" : item.type;
    const isAssistant =
      (type === "message" && item.role === "assistant") ||
      type === "function_call" ||
      type === "custom_tool_call" ||
      type === "apply_patch_call" ||
      type === "reasoning" ||
      type === "web_search_call";

    if (!isAssistant) {
      i++;
      continue;
    }

    const calls: { callId: string; kind: string; index: number }[] = [];
    const seenCallIds = new Set<string>();
    let aStart = i;
    while (aStart < items.length) {
      const it = items[aStart];
      if (isAdditionalTools(it)) {
        aStart++;
        continue;
      }
      if (
        typeof it !== "object" ||
        it === null ||
        isJsonArray(it) ||
        isJsonNumber(it)
      )
        break;
      const t = it.type === undefined ? "message" : it.type;
      let kind = "";
      if (t === "function_call") {
        kind = "function";
      } else if (t === "custom_tool_call") {
        kind = "custom";
      } else if (t === "apply_patch_call") {
        kind = "apply_patch";
      } else if (
        t === "reasoning" ||
        t === "web_search_call" ||
        (t === "message" && it.role === "assistant")
      ) {
        // assistant content
      } else {
        break;
      }
      if (kind !== "") {
        const callId = string(it.call_id, `input[${aStart}].call_id`);
        if (kind === "apply_patch" && callId === "") {
          fail(
            `input[${aStart}]: apply_patch tool call requires nonempty call_id (INV-3)`,
          );
        }
        if (seenCallIds.has(callId)) {
          fail(
            `input[${aStart}]: duplicate call_id "${callId}" in turn (INV-3)`,
          );
        }
        seenCallIds.add(callId);
        calls.push({ callId, kind, index: aStart });
      }
      aStart++;
    }

    const results: { callId: string; kind: string; index: number }[] = [];
    let oStart = aStart;
    while (oStart < items.length) {
      const it = items[oStart];
      if (isAdditionalTools(it)) {
        oStart++;
        continue;
      }
      if (
        typeof it !== "object" ||
        it === null ||
        isJsonArray(it) ||
        isJsonNumber(it)
      )
        break;
      const t = it.type;
      let matchedKind = "";
      if (t === "function_call_output") {
        matchedKind = "function";
      } else if (t === "custom_tool_call_output") {
        matchedKind = "custom";
      } else if (t === "apply_patch_call_output") {
        matchedKind = "apply_patch";
      } else {
        break;
      }
      const callId = string(it.call_id, `input[${oStart}].call_id`);
      if (matchedKind === "apply_patch" && callId === "") {
        fail(
          `input[${oStart}]: apply_patch tool result requires nonempty call_id (INV-3)`,
        );
      }
      results.push({ callId, kind: matchedKind, index: oStart });
      oStart++;
    }

    const hasApplyPatch =
      calls.some((c) => c.kind === "apply_patch") ||
      results.some((r) => r.kind === "apply_patch");

    if (hasApplyPatch) {
      if (calls.length !== results.length) {
        fail(
          `tool calls count (${calls.length}) and results count (${results.length}) mismatch (INV-3)`,
        );
      }
      for (let k = 0; k < calls.length; k++) {
        if (
          calls[k]!.callId !== results[k]!.callId ||
          calls[k]!.kind !== results[k]!.kind
        ) {
          fail("tool result identity/type/order mismatch (INV-3)");
        }
      }
      for (let k = 0; k < calls.length; k++) {
        if (calls[k]!.kind !== "apply_patch") continue;
        const cIdx = calls[k]!.index;
        const oIdx = results[k]!.index;
        const cItem = object(items[cIdx], `input[${cIdx}]`);
        const oItem = object(items[oIdx], `input[${oIdx}]`);

        const callOpResult = decodeApplyPatchOperationWire(
          cItem.operation,
          `input[${cIdx}]`,
        );
        const callStatusResult = decodeApplyPatchCallStatusWire(
          cItem.status,
          `input[${cIdx}]`,
        );
        const resStatusResult = decodeApplyPatchResultStatusWire(
          oItem.status,
          `input[${oIdx}]`,
        );
        const resOutputResult = decodeApplyPatchResultOutputWire(
          oItem.output,
          `input[${oIdx}]`,
        );

        const hasCallLoss =
          callOpResult.loss !== undefined ||
          callStatusResult.loss !== undefined;
        const hasResLoss = resStatusResult.loss !== undefined;

        if (hasCallLoss || hasResLoss) {
          dropped.add(cIdx);
          dropped.add(oIdx);
          if (hasCallLoss) {
            if (callOpResult.loss) losses.push(callOpResult.loss);
            if (callStatusResult.loss) losses.push(callStatusResult.loss);
          } else {
            losses.push(loss(`input[${cIdx}]`, "type", "unsupported-semantic"));
          }
          if (hasResLoss) {
            if (resStatusResult.loss) losses.push(resStatusResult.loss);
          } else {
            losses.push(loss(`input[${oIdx}]`, "type", "unsupported-semantic"));
          }
        } else {
          decodedCalls.set(cIdx, {
            type: "apply_patch_tool_use",
            id: string(cItem.call_id, `input[${cIdx}].call_id`),
            status: callStatusResult.status!,
            operation: callOpResult.operation!,
          });
          decodedResults.set(oIdx, {
            type: "apply_patch_tool_result",
            tool_use_id: string(oItem.call_id, `input[${oIdx}].call_id`),
            status: resStatusResult.status!,
            ...(resOutputResult.output !== undefined
              ? { output: resOutputResult.output }
              : {}),
          });
        }
      }
    }

    i = oStart;
  }

  return { decodedCalls, decodedResults, dropped, losses };
}

function decodeApplyPatchOperationWire(
  wire: JsonValue | undefined,
  path: string,
): { operation?: ApplyPatchOperation; loss?: Loss } {
  if (
    wire === undefined ||
    wire === null ||
    typeof wire !== "object" ||
    isJsonArray(wire) ||
    isJsonNumber(wire)
  ) {
    fail(`${path}.operation is required`);
  }
  const type = string(wire.type, `${path}.operation.type`);
  switch (type) {
    case "create_file":
    case "update_file":
      return {
        operation: {
          type,
          path: string(wire.path, `${path}.operation.path`),
          diff: string(wire.diff, `${path}.operation.diff`),
        },
      };
    case "delete_file":
      return {
        operation: {
          type,
          path: string(wire.path, `${path}.operation.path`),
        },
      };
    default:
      return { loss: loss(path, "operation", "unsupported-semantic") };
  }
}

function decodeApplyPatchCallStatusWire(
  status: JsonValue | undefined,
  path: string,
): { status?: "in_progress" | "completed"; loss?: Loss } {
  if (typeof status !== "string" || status === "") {
    fail(`${path}.status is required`);
  }
  if (status === "in_progress" || status === "completed") {
    return { status };
  }
  return { loss: loss(`${path}.status`, "status", "unmapped-value") };
}

function decodeApplyPatchResultStatusWire(
  status: JsonValue | undefined,
  path: string,
): { status?: "completed" | "failed"; loss?: Loss } {
  if (typeof status !== "string" || status === "") {
    fail(`${path}.status is required`);
  }
  if (status === "completed" || status === "failed") {
    return { status };
  }
  return { loss: loss(`${path}.status`, "status", "unmapped-value") };
}

function decodeApplyPatchResultOutputWire(
  output: JsonValue | undefined,
  path: string,
): { output?: string } {
  if (output === undefined || output === null) {
    return {};
  }
  if (typeof output === "string") {
    return { output };
  }
  fail(`${path}.output must be a string`);
}

function encodeApplyPatchOperation(op: ApplyPatchOperation): JsonObject {
  switch (op.type) {
    case "create_file":
    case "update_file":
      return { type: op.type, path: op.path, diff: op.diff };
    case "delete_file":
      return { type: op.type, path: op.path };
    default:
      fail("unknown apply_patch operation");
  }
}

export function decodeResponse(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Response> {
  return decodeResponseWithStatusMode(wire, options, "error");
}

export function decodeResponseJSON(
  raw: string,
  options: NonstreamOptions = {},
): ConversionResult<Response> {
  return decodeResponse(objectOrThrow(parseJson(raw), "response"), options);
}

function decodeResponseWithStatusMode(
  wire: JsonObject,
  options: NonstreamOptions,
  unknownStatus: "error" | "other",
): ConversionResult<Response> {
  const result = decodeResponseObject(wire, options, unknownStatus);
  const audit = auditWire(
    wire,
    RESPONSES_RESPONSE,
    droppedUnits(result.losses),
    undefined,
    result.losses.length > 0,
  );
  return { value: result.value, losses: mergeWireLosses(result.losses, audit) };
}

/** Explicit Responses decode entry returning the non-document terminal
 * companion (spec/11 N-R-11 extension). The IR response and its losses are
 * unchanged; the companion is additive. */
export function decodeResponseWithTerminal(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResultWithTerminal<Response> {
  const result = decodeResponseWithStatusMode(wire, options, "other");
  return {
    ...result,
    terminal: deriveTerminal(wire, result.value.stop_reason),
  };
}

export function decodeResponseJSONWithTerminal(
  raw: string,
  options: NonstreamOptions = {},
): ConversionResultWithTerminal<Response> {
  return decodeResponseWithTerminal(
    objectOrThrow(parseJson(raw), "response"),
    options,
  );
}

/** internal; not public API. Derives the companion from the same validated
 * response the IR projection used (spec/11 extended terminal table). */
export function deriveTerminal(
  wire: {
    readonly status?: unknown;
    readonly error?: unknown;
    readonly incomplete_details?: unknown;
  },
  stop: Response["stop_reason"],
): Terminal | undefined {
  const status = typeof wire.status === "string" ? wire.status : "";
  switch (stop) {
    case "refusal":
      return { category: "refusal", native: "refusal" };
    case "tool_use":
      return { category: "requires_action", native: status };
    case "max_tokens":
      return { category: "incomplete", native: "max_output_tokens" };
    case "end_turn":
    case "stop_sequence":
      return { category: "completed", native: status };
    case "other": {
      if (wire.error !== undefined && wire.error !== null)
        return { category: "failed", native: "failed" };
      if (status === "failed") return { category: "failed", native: "failed" };
      if (status === "incomplete") {
        const details = wire.incomplete_details;
        const reason =
          details !== undefined &&
          details !== null &&
          typeof details === "object" &&
          !Array.isArray(details)
            ? (details as JsonObject).reason
            : undefined;
        if (reason === "max_output_tokens" || reason === "content_filter")
          return { category: "incomplete", native: reason };
        return { category: "incomplete" };
      }
      return undefined;
    }
  }
}

function decodeResponseObject(
  wire: JsonObject,
  options: NonstreamOptions = {},
  unknownStatus: "error" | "other" = "error",
): ConversionResult<Response> {
  const losses: Loss[] = [];
  const texts: Block[] = [];
  const calls: Block[] = [];
  const compactions: Block[] = [];
  for (let index = 0; index < array(wire.output, "output").length; index += 1) {
    const item = object(
      array(wire.output, "output")[index],
      `output[${index}]`,
    );
    if (item.type === "message") {
      const phaseResult = decodeMessagePhase(item.phase, `output[${index}]`);
      losses.push(...phaseResult.losses);
      let phaseApplied = false;
      const content = array(item.content, `output[${index}].content`);
      for (let child = 0; child < content.length; child += 1) {
        const part = object(
          content[child],
          `output[${index}].content[${child}]`,
        );
        if (part.type === "refusal") {
          if (phaseResult.phase !== undefined) phaseApplied = true;
          texts.push({
            type: "refusal",
            refusal: string(
              part.refusal,
              `output[${index}].content[${child}].refusal`,
            ),
            ...(phaseResult.phase === undefined
              ? {}
              : { phase: phaseResult.phase }),
          });
          continue;
        }
        if (part.type !== "output_text") {
          losses.push(
            loss(
              `output[${index}].content[${child}]`,
              "type",
              "unsupported-semantic",
            ),
          );
          continue;
        }
        let citations: TextCitation[] | undefined;
        if (part.annotations !== undefined && part.annotations !== null) {
          const annList = array(
            part.annotations,
            `output[${index}].content[${child}].annotations`,
          );
          if (annList.length > 0) {
            citations = annList.map((ann, k) => {
              const annPath = `output[${index}].content[${child}].annotations[${k}]`;
              const obj = object(ann, annPath);
              const annType = string(obj.type, `${annPath}.type`);
              if (annType.length === 0) {
                throw new OxaError(
                  "type-violation",
                  `${annPath}.type must be a non-empty string`,
                );
              }
              const sorted: Record<string, JsonValue> = Object.create(null);
              for (const key of Object.keys(obj).sort()) {
                Object.defineProperty(sorted, key, {
                  value: obj[key]!,
                  enumerable: true,
                  writable: true,
                  configurable: true,
                });
              }
              return {
                source: "openai" as const,
                value: stringifyJson(sorted),
              };
            });
          }
        }
        if (phaseResult.phase !== undefined) phaseApplied = true;
        texts.push({
          type: "text",
          text: string(part.text, `output[${index}].content[${child}].text`),
          ...(phaseResult.phase === undefined
            ? {}
            : { phase: phaseResult.phase }),
          ...(citations && citations.length > 0 ? { citations } : {}),
          ...(part.logprobs === undefined || part.logprobs === null
            ? {}
            : {
                logprobs: stringifyJson(canonicalizeJsonValue(part.logprobs)),
              }),
        });
      }
      if (phaseResult.phase !== undefined && !phaseApplied)
        losses.push(messagePhaseNoCarrierLoss(`output[${index}]`));
    } else if (item.type === "reasoning") {
      const summary = item.summary;
      const parts =
        summary === undefined || summary === null
          ? []
          : array(summary, `output[${index}].summary`);
      for (let partIndex = 0; partIndex < parts.length; partIndex += 1) {
        const partPath = `output[${index}].summary[${partIndex}]`;
        const part = object(parts[partIndex], partPath);
        if (part.type !== "output_text" && part.type !== "summary_text") {
          losses.push(loss(partPath, "type", "unsupported-semantic"));
          continue;
        }
        if (
          part.annotations !== undefined &&
          array(part.annotations, `${partPath}.annotations`).length > 0
        )
          losses.push(
            loss(`${partPath}.annotations`, "annotations", "unmapped-field"),
          );
        texts.push({
          type: "thinking",
          thinking: string(part.text, `${partPath}.text`),
        });
      }
      const contentParts =
        item.content === undefined || item.content === null
          ? []
          : array(item.content, `output[${index}].content`);
      texts.push(
        ...decodeReasoningContent(
          contentParts,
          `output[${index}].content`,
          losses,
        ),
      );
      if (
        parts.length === 0 &&
        contentParts.length === 0 &&
        (item.encrypted_content === undefined ||
          item.encrypted_content === null)
      )
        losses.push({
          path: `output[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail:
            "Responses reasoning output item with empty summary carries no convertible content",
        });
      if (
        item.encrypted_content !== undefined &&
        item.encrypted_content !== null
      ) {
        const cipher = string(
          item.encrypted_content,
          `output[${index}].encrypted_content`,
        );
        if (cipher !== "") {
          texts.push({ type: "encrypted_content", data: cipher });
        }
      }
    } else if (item.type === "apply_patch_call") {
      nonEmptyString(item.id, `output[${index}].id`);
      const statusResult = decodeApplyPatchCallStatusWire(
        item.status,
        `output[${index}]`,
      );
      if (statusResult.loss) {
        losses.push(statusResult.loss);
        continue;
      }
      const opResult = decodeApplyPatchOperationWire(
        item.operation,
        `output[${index}]`,
      );
      if (opResult.loss) {
        losses.push(opResult.loss);
        continue;
      }
      calls.push({
        type: "apply_patch_tool_use",
        id: nonEmptyString(item.call_id, `output[${index}].call_id`),
        status: statusResult.status!,
        operation: opResult.operation!,
      });
    } else if (item.type === "apply_patch_call_output") {
      nonEmptyString(item.id, `output[${index}].id`);
      const statusResult = decodeApplyPatchResultStatusWire(
        item.status,
        `output[${index}]`,
      );
      if (statusResult.loss) {
        losses.push(statusResult.loss);
        continue;
      }
      const outResult = decodeApplyPatchResultOutputWire(
        item.output,
        `output[${index}]`,
      );
      calls.push({
        type: "apply_patch_tool_result",
        tool_use_id: nonEmptyString(item.call_id, `output[${index}].call_id`),
        status: statusResult.status!,
        ...(outResult.output !== undefined ? { output: outResult.output } : {}),
      });
    } else if (item.type === "web_search_call") {
      calls.push(decodeWebSearchCall(item, `output[${index}]`, losses));
    } else if (item.type === "compaction") {
      const fields = compactionFields(item, `output[${index}]`);
      compactions.push({ type: "compaction_item", ...fields });
    } else if (item.type === "function_call") {
      const rawName = nonEmptyString(item.name, `output[${index}].name`);
      const ns =
        typeof item.namespace === "string" && item.namespace
          ? item.namespace
          : "";
      const finalName =
        ns && !rawName.startsWith(ns + ".") ? `${ns}.${rawName}` : rawName;
      calls.push({
        type: "tool_use",
        id: nonEmptyString(item.call_id, `output[${index}].call_id`),
        name: finalName,
        input: jsonText(string(item.arguments, `output[${index}].arguments`)),
      });
    } else if (item.type === "custom_tool_call") {
      const rawName = nonEmptyString(item.name, `output[${index}].name`);
      const ns =
        typeof item.namespace === "string" && item.namespace
          ? item.namespace
          : "";
      const finalName =
        ns && !rawName.startsWith(ns + ".") ? `${ns}.${rawName}` : rawName;
      calls.push({
        type: "custom_tool_use",
        id: nonEmptyString(item.call_id, `output[${index}].call_id`),
        name: finalName,
        input: string(item.input, `output[${index}].input`),
      });
    } else if (item.type === "custom_tool_call_output") {
      calls.push({
        type: "custom_tool_result",
        tool_use_id: nonEmptyString(item.call_id, `output[${index}].call_id`),
        output: decodeCustomOutput(
          item.output,
          `output[${index}].output`,
          losses,
          false,
        ),
      });
    } else {
      losses.push(loss(`output[${index}]`, "type", "unsupported-semantic"));
    }
  }
  const status = string(wire.status, "status");
  let stopReason: Response["stop_reason"];
  const hasRefusal = texts.some((b) => b.type === "refusal");
  const recognizedStatus =
    status === "completed" || status === "incomplete" || status === "failed";
  if (wire.error !== undefined && wire.error !== null) {
    const errObj = object(wire.error, "error");
    if (errObj.code === "refusal") {
      stopReason = "refusal";
      if (
        !hasRefusal &&
        typeof errObj.message === "string" &&
        errObj.message !== ""
      ) {
        texts.push({
          type: "refusal",
          refusal: errObj.message,
        });
      }
    } else {
      stopReason = "other";
      losses.push(loss("error", "error", "unsupported-semantic"));
    }
  } else if (hasRefusal && (unknownStatus === "error" || recognizedStatus)) {
    stopReason = "refusal";
  } else if (status === "completed") {
    stopReason = calls.some(
      (block) =>
        block.type === "tool_use" ||
        block.type === "custom_tool_use" ||
        block.type === "apply_patch_tool_use",
    )
      ? "tool_use"
      : "end_turn";
  } else if (status === "incomplete") {
    const details =
      wire.incomplete_details === undefined || wire.incomplete_details === null
        ? undefined
        : object(wire.incomplete_details, "incomplete_details");
    if (
      details?.reason !== undefined &&
      details.reason !== null &&
      typeof details.reason !== "string"
    )
      fail("incomplete_details.reason must be a string");
    if (details?.reason === "max_output_tokens") stopReason = "max_tokens";
    else {
      stopReason = "other";
      losses.push(
        loss("incomplete_details.reason", "reason", "unmapped-value"),
      );
    }
  } else if (status === "failed") {
    stopReason = "other";
    losses.push(loss("error", "error", "unsupported-semantic"));
  } else if (unknownStatus === "other") {
    stopReason = "other";
    losses.push({
      path: "status",
      field: "status",
      reason: "unmapped-value",
      detail: `Responses status ${JSON.stringify(status)} has no IR equivalent`,
    });
  } else fail(`status ${status} has no IR equivalent`);
  const usage =
    wire.usage === undefined || wire.usage === null
      ? { input_tokens: 0n, output_tokens: 0n }
      : (() => {
          const value = object(wire.usage, "usage");
          // Two non-null spellings for one detail are ambiguous (spec/11 §4).
          if (
            value.input_tokens_details != null &&
            value.input_token_details != null
          )
            throw new OxaError(
              "type-violation",
              "responses: usage has both input_tokens_details and input_token_details",
            );
          if (
            value.output_tokens_details != null &&
            value.output_token_details != null
          )
            throw new OxaError(
              "type-violation",
              "responses: usage has both output_tokens_details and output_token_details",
            );
          const inputDetails =
            value.input_tokens_details ?? value.input_token_details;
          const outputDetails =
            value.output_tokens_details ?? value.output_token_details;
          const parsed: Response["usage"] = {
            // Totals share the detail counts' non-negative int64 range
            // (spec/01 §4.2).
            input_tokens: parseUsageInteger(
              value.input_tokens === undefined
                ? 0n
                : whole(value.input_tokens, "usage.input_tokens"),
              "usage.input_tokens",
            ),
            output_tokens: parseUsageInteger(
              value.output_tokens === undefined
                ? 0n
                : whole(value.output_tokens, "usage.output_tokens"),
              "usage.output_tokens",
            ),
            ...(inputDetails === undefined || inputDetails === null
              ? {}
              : {
                  input_tokens_details: decodeResponsesInputDetails(
                    object(inputDetails, "usage.input_tokens_details"),
                  ),
                }),
            ...(outputDetails === undefined || outputDetails === null
              ? {}
              : {
                  output_tokens_details: {
                    reasoning_tokens: parseUsageInteger(
                      whole(
                        object(outputDetails, "usage.output_tokens_details")
                          .reasoning_tokens,
                        "usage.output_tokens_details.reasoning_tokens",
                      ),
                      "usage.output_tokens_details.reasoning_tokens",
                    ),
                  },
                }),
          };
          validateUsage(parsed);
          return parsed;
        })();
  return {
    value: {
      id: string(wire.id, "id"),
      model: mapModel(options.modelMapper, string(wire.model, "model")),
      content: [...compactions, ...texts, ...calls],
      stop_reason: stopReason,
      usage,
    },
    losses,
  };
}

function getPromptCacheBreakpoint(item: {
  native?: readonly NativeAnnotation[];
}): JsonValue | undefined {
  const ann = item.native?.find(
    (n) =>
      n.source === "openai" && n.kind === NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
  );
  if (ann) {
    try {
      return JSON.parse(ann.value);
    } catch {
      return undefined;
    }
  }
  const cache = item.native?.find(
    (n) => n.source === "anthropic" && n.kind === "cache_control",
  );
  return cache ? { mode: "explicit" } : undefined;
}

/** encodeRequest with strict schema handling (spec/24 N-SC-2): every schema
 * is carried verbatim, rewritten by a documented equivalence, or the request
 * is refused. A refusal has no value and only its refusal losses. */
export function encodeRequestStrictSchema(
  request: Request,
  options: NonstreamOptions = {},
): StrictConversionResult<JsonObject> {
  // N-SC-12: structural errors outrank a schema refusal. Probe only when the
  // plan refuses, so a successful strict encode runs once and maps the model
  // once.
  // A stale schema source fails before the plan rewrites it (spec/01
  // §3.7.1); otherwise the rewrite would launder the old text.
  for (const site of requestSchemaSites(request))
    assertSourceMatches(site.schema);
  const plan = planStrictRequest(request, SCHEMA_TARGET_JSON_SCHEMA, {
    responseFormatNameRequired: true,
    ...(options.hostSchemaValidation === true
      ? { hostSchema: SCHEMA_HOST_OPENAI_STRICT }
      : {}),
    anonymousNameLossDetail: "Responses requires a non-empty schema name",
    ...(options.schemaFallbackName === undefined
      ? {}
      : { schemaFallbackName: options.schemaFallbackName }),
  });
  if (!plan.request) {
    const { modelMapper: _mapper, ...probeOptions } = options;
    encodeRequest(request, probeOptions);
    return { value: null, losses: plan.losses };
  }
  return encodeRequest(plan.request, options);
}

export function encodeRequest(
  request: Request,
  options: NonstreamOptions = {},
): ConversionResult<JsonObject> {
  if (hasRunningToolResults(request))
    fail(
      'async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)',
    );
  validateRequest(request);
  for (
    let messageIndex = 0;
    messageIndex < request.messages.length;
    messageIndex += 1
  )
    request.messages[messageIndex]!.content.forEach((block, contentIndex) =>
      validateBlockStandardFields(
        block,
        `messages[${messageIndex}].content[${contentIndex}]`,
      ),
    );
  const losses: Loss[] = [];
  const items: JsonValue[] = [];
  const officialAudioOutput = options.officialAudioOutput === true;
  const emitGroups = (
    messageIndex: number,
    contentIndex: number,
    target: JsonValue[],
  ): void => {
    (request.tool_change_groups ?? []).forEach((group, i) => {
      if (
        group.message_index !== messageIndex ||
        group.content_index !== contentIndex
      )
        return;
      const tools: Tool[] = [];
      group.parts.forEach((part, j) => {
        if (
          part.type === "tool_change" &&
          part.change.op === "add" &&
          part.change.tool !== undefined &&
          (part.change.tool.type !== "native" ||
            part.change.tool.source === "openai")
        ) {
          const base = `tool_change_groups[${i}].parts[${j}].change`;
          (part.change.native ?? []).forEach((annotation, k) => {
            if (
              annotation.source !== "anthropic" &&
              annotation.source !== "openai"
            )
              losses.push({
                path: `${base}.native[${k}]`,
                field: "source",
                reason: "unsupported-semantic",
              });
            if (
              annotation.source === "anthropic" &&
              annotation.kind === "cache_control"
            )
              losses.push({
                path: `${base}.native[${k}]`,
                field: "cache_control",
                reason: "unmapped-field",
                detail:
                  "anthropic-native cache breakpoint; the target face has no cache_control representation",
              });
          });
          (part.change.tool.native ?? []).forEach((annotation, k) => {
            if (
              annotation.source !== "anthropic" &&
              annotation.source !== "openai"
            )
              losses.push({
                path: `${base}.tool.native[${k}]`,
                field: "source",
                reason: "unsupported-semantic",
              });
            if (
              annotation.source === "anthropic" &&
              annotation.kind === "cache_control"
            )
              losses.push({
                path: `${base}.tool.native[${k}]`,
                field: "cache_control",
                reason: "unmapped-field",
                detail:
                  "anthropic-native cache breakpoint; the target face has no cache_control representation",
              });
          });
          for (const key of [
            "extra",
            "tool_extra",
            "definition_extra",
          ] as const) {
            const extra = part.change[key];
            if (extra && Object.keys(extra).length)
              losses.push({
                path: `${base}.${key}`,
                field: key,
                reason: "unmapped-field",
                detail:
                  "source-native tool change extension cannot be represented on the target face",
              });
          }
          tools.push(part.change.tool);
        } else
          losses.push({
            path: `tool_change_groups[${i}].parts[${j}]`,
            field: part.type === "text" ? "type" : "op",
            reason: "unsupported-semantic",
            detail:
              part.type === "text"
                ? "positional system text has no equivalent on the target face"
                : "positional tool availability change cannot be represented on the target face",
          });
      });
      if (group.parts.length && !tools.length) return;
      target.push({
        ...group.extra,
        type: "additional_tools",
        role: "developer",
        ...(group.id === undefined ? {} : { id: group.id }),
        tools: encodeResponsesGroupedTools(tools, losses),
      });
    });
  };
  let requestOrdinal = 0;
  appendCompactionItems(items, request, -1);
  for (let index = 0; index < request.messages.length; index += 1) {
    emitGroups(index, -1, items);
    const message = request.messages[index]!;
    if (message.role === "assistant") {
      const emitAssistantSegment = (start: number, end: number): void => {
        const groups: {
          phase: MessagePhase | undefined;
          text: string;
          hasText: boolean;
          hasRefusal: boolean;
          parts: JsonValue[];
        }[] = [];
        const groupFor = (rawPhase: MessagePhase | "" | undefined) => {
          const phase = presentMessagePhase(rawPhase);
          let group = groups[groups.length - 1];
          if (group === undefined || group.phase !== phase) {
            group = {
              phase,
              text: "",
              hasText: false,
              hasRefusal: false,
              parts: [],
            };
            groups.push(group);
          }
          return group;
        };
        const reasoning = new ReasoningBuilder();
        const calls: JsonValue[] = [];
        for (let child = start; child < end; child += 1) {
          const block = message.content[child]!;
          if (block.type === "refusal") {
            const group = groupFor(block.phase);
            group.hasRefusal = true;
            if (block.category) {
              losses.push({
                path: `messages[${index}].content[${child}].category`,
                field: "category",
                reason: "unsupported-semantic",
                detail:
                  "Anthropic refusal category has no Responses equivalent",
              });
            }
            group.parts.push({
              type: "refusal",
              refusal: block.refusal,
            });
          } else if (block.type === "text") {
            if (block.signature !== undefined)
              losses.push(
                loss(
                  `messages[${index}].content[${child}].signature`,
                  "signature",
                  "unmapped-field",
                ),
              );
            const group = groupFor(block.phase);
            group.text += block.text;
            group.hasText = true;
            group.parts.push({
              type: "output_text",
              text: block.text,
              ...(block.logprobs === undefined || block.logprobs === ""
                ? {}
                : { logprobs: parseJson(block.logprobs) }),
            });
            if (block.citations && block.citations.length > 0) {
              let hasAnthropic = false;
              let hasOpenAI = false;
              for (const c of block.citations) {
                validateCitation(c.source, c.value);
                if (c.source === "openai") hasOpenAI = true;
                else hasAnthropic = true;
              }
              if (hasAnthropic) {
                losses.push({
                  path: `messages[${index}].content[${child}].citations`,
                  field: "citations",
                  reason: "unsupported-semantic",
                  detail:
                    "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                });
              }
              if (hasOpenAI) {
                losses.push({
                  path: `messages[${index}].content[${child}].citations`,
                  field: "citations",
                  reason: "unsupported-semantic",
                  detail:
                    "openai text annotations; the target face cannot preserve source locations and replay metadata",
                });
              }
            }
          } else if (block.type === "redacted_thinking") {
            losses.push({
              path: `messages[${index}].content[${child}]`,
              field: "type",
              reason: "unsupported-semantic",
              detail:
                "anthropic encrypted thinking replay state; the target face cannot preserve this block",
            });
          } else if (block.type === "encrypted_content") {
            if (block.data === "") fail("encrypted_content data is required");
            reasoning.addCipher(block.data);
          } else if (
            block.type === "server_tool_use" ||
            block.type === "web_search_tool_result"
          ) {
            losses.push({
              path: `messages[${index}].content[${child}]`,
              field: "type",
              reason: "unsupported-semantic",
              detail: WEB_SEARCH_HISTORY_LOSS_DETAIL,
            });
          } else if (block.type === "tool_reference") {
            losses.push(
              loss(
                `messages[${index}].content[${child}]`,
                "type",
                "unsupported-semantic",
              ),
            );
          } else if (block.type === "thinking") {
            reasoning.addThinking(block.thinking, block.kind);
            if (block.signature !== undefined)
              losses.push({
                path: `messages[${index}].content[${child}].signature`,
                field: "signature",
                reason: "unmapped-field",
                detail:
                  "Responses request reasoning items carry no provider signature",
              });
          } else if (block.type === "apply_patch_tool_use") {
            calls.push({
              type: "apply_patch_call",
              call_id: block.id,
              status: block.status,
              operation: encodeApplyPatchOperation(block.operation),
            });
          } else if (block.type === "web_search_call") {
            inspectWebSearchCall(block.id, block.status, block.action);
            validateWebSearchExtra(block.extra);
            calls.push({
              ...block.extra,
              type: "web_search_call",
              id: block.id,
              status: block.status,
              action: block.action,
            });
          } else if (block.type === "tool_use") {
            if (block.signature !== undefined)
              losses.push(
                loss(
                  `messages[${index}].content[${child}].signature`,
                  "signature",
                  "unmapped-field",
                ),
              );
            const dotIdx = block.name.indexOf(".");
            calls.push({
              type: "function_call",
              call_id: block.id,
              name: dotIdx > 0 ? block.name.slice(dotIdx + 1) : block.name,
              ...(dotIdx > 0 ? { namespace: block.name.slice(0, dotIdx) } : {}),
              arguments: block.input,
            });
          } else if (block.type === "custom_tool_use") {
            const dotIdx = block.name.indexOf(".");
            calls.push({
              type: "custom_tool_call",
              call_id: block.id,
              name: dotIdx > 0 ? block.name.slice(dotIdx + 1) : block.name,
              ...(dotIdx > 0 ? { namespace: block.name.slice(0, dotIdx) } : {}),
              input: block.input,
            });
          } else
            losses.push(
              loss(
                `messages[${index}].content[${child}]`,
                "content",
                "unsupported-semantic",
              ),
            );
        }
        for (const item of reasoning.items) {
          requestOrdinal += 1;
          const summary = item.summary.map((entry) => ({
            type: "output_text",
            text: entry,
            annotations: [],
          }));
          const content = item.content.map((entry) => ({
            type: "reasoning_text",
            text: entry,
          }));
          items.push({
            type: "reasoning",
            id: `rs_abc${String(123 + 333 * (requestOrdinal - 1)).padStart(3, "0")}`,
            ...(summary.length > 0 ? { summary } : {}),
            ...(content.length > 0 ? { content } : {}),
            ...(item.cipher !== undefined
              ? { encrypted_content: item.cipher }
              : {}),
          });
        }
        for (const group of groups) {
          if (group.hasRefusal)
            items.push({
              role: "assistant",
              content: group.parts,
              ...(group.phase === undefined ? {} : { phase: group.phase }),
            });
          else if (group.hasText)
            items.push({
              role: "assistant",
              content: group.text,
              ...(group.phase === undefined ? {} : { phase: group.phase }),
            });
        }
        if (
          groups.length === 0 &&
          start === end &&
          reasoning.items.length === 0
        )
          items.push({ role: "assistant", content: "" });
        items.push(...calls);
      };
      const boundaries = [
        ...new Set(
          (request.tool_change_groups ?? [])
            .filter(
              (group) =>
                group.message_index === index && group.content_index >= 0,
            )
            .map((group) => group.content_index),
        ),
      ].sort((a, b) => a - b);
      let start = 0;
      for (const boundary of boundaries) {
        if (boundary < start || boundary > message.content.length)
          fail(`tool_change_groups content_index out of range`);
        if (boundary > start) emitAssistantSegment(start, boundary);
        emitGroups(index, boundary, items);
        start = boundary;
      }
      if (start < message.content.length || message.content.length === 0)
        emitAssistantSegment(start, message.content.length);
      appendCompactionItems(items, request, index);
      continue;
    }
    const boundaries = [
      ...new Set(
        (request.tool_change_groups ?? [])
          .filter((g) => g.message_index === index && g.content_index >= 0)
          .map((g) => g.content_index),
      ),
    ].sort((a, b) => a - b);
    if (boundaries.length === 0)
      encodeUserMessage(items, message, index, losses, 0, officialAudioOutput);
    else {
      let start = 0;
      for (const boundary of boundaries) {
        if (boundary < start || boundary > message.content.length)
          fail(`tool_change_groups content_index out of range`);
        if (boundary > start)
          encodeUserMessage(
            items,
            { ...message, content: message.content.slice(start, boundary) },
            index,
            losses,
            start,
            officialAudioOutput,
          );
        emitGroups(index, boundary, items);
        start = boundary;
      }
      if (start < message.content.length)
        encodeUserMessage(
          items,
          { ...message, content: message.content.slice(start) },
          index,
          losses,
          start,
          officialAudioOutput,
        );
    }
    appendCompactionItems(items, request, index);
  }
  emitGroups(request.messages.length, -1, items);
  const systemPlan = encodeSystemPlan(request.system);
  if (systemPlan.items.length > 0) items.unshift(...systemPlan.items);
  const firstItem =
    items.length === 1 ? object(items[0], "input[0]") : undefined;
  const shorthand =
    (request.system === undefined || request.system.length === 0) &&
    firstItem?.role === "user" &&
    (firstItem.phase === undefined || firstItem.phase === "") &&
    typeof firstItem.content === "string"
      ? firstItem.content
      : undefined;
  const tools = request.tools
    ? encodeResponsesGroupedTools(request.tools, losses)
    : [];
  const allToolsDropped =
    (request.tools?.length ?? 0) > 0 && tools.length === 0;
  const choiceName =
    request.tool_choice?.mode === "tool" && "name" in request.tool_choice
      ? request.tool_choice.name
      : undefined;
  const nativeNamedChoiceDropped =
    choiceName !== undefined &&
    ((request.tool_choice?.mode === "tool" &&
      request.tool_choice.tool_type === "native") ||
      request.tools?.some(
        (t) => t.type === "native" && t.name === choiceName,
      )) &&
    !request.tools?.some(
      (t) =>
        t.type === "native" && t.name === choiceName && t.source === "openai",
    );
  const toolChoice =
    request.tool_choice?.mode === "any" && allToolsDropped
      ? (losses.push(
          loss("tool_choice", "tool_choice", "unsupported-semantic"),
        ),
        undefined)
      : nativeNamedChoiceDropped
        ? (losses.push({
            path: "tool_choice",
            field: "tool_choice",
            reason: "unsupported-semantic",
            detail: `native tool choice "${choiceName}" cannot be represented by the target protocol`,
          }),
          undefined)
        : encodeToolChoice(request.tool_choice, losses);
  const params = request.params;
  const format = params?.response_format;
  const unnamedSchema = format?.type === "json_schema" && !format.name;
  if (unnamedSchema)
    losses.push(loss("params.response_format", "name", "unsupported-semantic"));
  if (params?.stop_sequences !== undefined && params.stop_sequences.length > 0)
    losses.push(
      loss("params.stop_sequences", "stop_sequences", "unmapped-field"),
    );
  let parallelToolCalls: boolean | undefined = undefined;
  if (request.tool_choice?.disable_parallel !== undefined) {
    parallelToolCalls = !request.tool_choice.disable_parallel;
  } else {
    const dpuAnn = request.native?.find(
      (n) => n.source === "anthropic" && n.kind === "disable_parallel_tool_use",
    );
    if (dpuAnn) {
      try {
        const val = JSON.parse(dpuAnn.value);
        if (typeof val === "boolean") {
          parallelToolCalls = !val;
        }
      } catch {}
    }
  }

  const omissionLosses = collectOmittedNativeRequestLosses(
    request,
    "responses",
  );
  for (const l of omissionLosses) {
    if (
      l.field === "disable_parallel_tool_use" &&
      parallelToolCalls !== undefined
    ) {
      continue;
    }
    losses.push(l);
  }
  const storeAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === "store",
  );
  let storeVal: boolean | null | undefined = undefined;
  if (storeAnn) {
    try {
      const parsed = JSON.parse(storeAnn.value);
      if (typeof parsed === "boolean" || parsed === null) {
        storeVal = parsed;
      }
    } catch {}
  }
  const promptCacheKeyAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === "prompt_cache_key",
  );
  const promptCacheOptionsAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === NATIVE_KIND_PROMPT_CACHE_OPTIONS,
  );
  let promptCacheOptionsVal: JsonValue | undefined = undefined;
  if (promptCacheOptionsAnn) {
    try {
      promptCacheOptionsVal = JSON.parse(promptCacheOptionsAnn.value);
    } catch {}
  }
  const contextManagementAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === "context_management",
  );
  let contextManagementVal: JsonValue | undefined = undefined;
  if (contextManagementAnn) {
    try {
      const parsed = JSON.parse(contextManagementAnn.value);
      if (Array.isArray(parsed)) contextManagementVal = fromValue(parsed);
    } catch {}
  }
  let promptCacheKeyVal: string | undefined = undefined;
  if (promptCacheKeyAnn) {
    try {
      const parsed = JSON.parse(promptCacheKeyAnn.value);
      if (typeof parsed === "string") {
        promptCacheKeyVal = parsed;
      }
    } catch {}
  }
  let sendTop = request.params?.top_logprobs;
  if (request.params?.logprobs !== undefined) {
    if (request.params.logprobs) {
      if (sendTop === undefined)
        losses.push({
          path: "params.logprobs",
          field: "logprobs",
          reason: "unmapped-field",
          detail:
            "Responses has no logprobs boolean; top_logprobs is the sampling switch",
        });
    } else {
      sendTop = undefined;
      losses.push({
        path: "params.logprobs",
        field: "logprobs",
        reason: "unmapped-field",
        detail: "Responses has no logprobs boolean; explicit false is dropped",
      });
    }
  }
  return {
    value: {
      model: mapModel(options.modelMapper, request.model),
      input: shorthand ?? items,
      ...(systemPlan.instructions === undefined
        ? {}
        : { instructions: systemPlan.instructions }),
      ...(storeVal !== undefined ? { store: storeVal } : {}),
      ...(promptCacheKeyVal !== undefined
        ? { prompt_cache_key: promptCacheKeyVal }
        : {}),
      ...(promptCacheOptionsVal !== undefined
        ? { prompt_cache_options: promptCacheOptionsVal }
        : {}),
      ...(contextManagementVal !== undefined
        ? { context_management: contextManagementVal }
        : {}),
      ...(parallelToolCalls !== undefined
        ? { parallel_tool_calls: parallelToolCalls }
        : {}),
      ...(params?.temperature === undefined
        ? {}
        : { temperature: fromValue(params.temperature) }),
      ...(params?.top_p === undefined
        ? {}
        : { top_p: fromValue(params.top_p) }),
      ...(params?.max_tokens === undefined
        ? {}
        : { max_output_tokens: integer(params.max_tokens) }),
      ...(sendTop === undefined ? {} : { top_logprobs: integer(sendTop) }),
      ...(params?.reasoning_effort === undefined
        ? {}
        : { reasoning: { effort: params.reasoning_effort } }),
      ...(params?.verbosity === undefined &&
      (format === undefined || unnamedSchema)
        ? {}
        : {
            text: {
              ...(params?.verbosity === undefined
                ? {}
                : { verbosity: params.verbosity }),
              ...(format === undefined || unnamedSchema
                ? {}
                : { format: encodeTextFormat(format) }),
            },
          }),
      ...(tools.length === 0 ? {} : { tools }),
      ...(toolChoice === undefined ? {} : { tool_choice: toolChoice }),
      ...(request.metadata === undefined ? {} : { metadata: request.metadata }),
    },
    losses,
  };
}

function utf16Offset(text: string, codePointOffset: number): number {
  let index = 0;
  let units = 0;
  for (const character of text) {
    if (index === codePointOffset) return units;
    const codePoint = character.codePointAt(0)!;
    units += codePoint > 0xffff ? 2 : 1;
    index += 1;
  }
  return units;
}

function webCitationAnnotation(
  text: string,
  citation: WebCitation,
): JsonObject {
  validateWebCitation(citation);
  if (citation.endIndex > codePointLength(text))
    throw new OxaError(
      "ir-invariant",
      `responses: web citation range is out of bounds for block ${citation.blockIndex}`,
    );
  return {
    type: "url_citation",
    url: citation.url,
    title: citation.title,
    start_index: integer(BigInt(utf16Offset(text, citation.startIndex))),
    end_index: integer(BigInt(utf16Offset(text, citation.endIndex))),
  };
}

export function encodeResponse(
  response: Response,
  options: NonstreamOptions = {},
): ConversionResult<JsonObject> {
  return encodeResponseInternal(response, [], options);
}

/** Explicit Responses encode entry accepting a non-document WebCitation
 * companion (spec/11 N-R-25). Default encode reads no companion. */
export function encodeResponseWithCitations(
  response: Response,
  citations: readonly WebCitation[],
  options: NonstreamOptions = {},
): ConversionResult<JsonObject> {
  validateWebCitations(response.content, citations);
  return encodeResponseInternal(response, citations, options);
}

function encodeResponseInternal(
  response: Response,
  citations: readonly WebCitation[],
  options: NonstreamOptions,
): ConversionResult<JsonObject> {
  response.content.forEach((block, index) =>
    validateBlockStandardFields(block, `content[${index}]`),
  );
  validateUsage(response.usage);
  const losses: Loss[] = [];
  const citationsByBlock = new Map<number, WebCitation[]>();
  for (const citation of citations) {
    const bucket = citationsByBlock.get(citation.blockIndex);
    if (bucket === undefined)
      citationsByBlock.set(citation.blockIndex, [citation]);
    else bucket.push(citation);
  }
  const reasoning = new ReasoningBuilder();
  const messageGroups: {
    phase: MessagePhase | undefined;
    parts: JsonValue[];
  }[] = [];
  const messageParts = (
    rawPhase: MessagePhase | "" | undefined,
  ): JsonValue[] => {
    const phase = presentMessagePhase(rawPhase);
    let group = messageGroups[messageGroups.length - 1];
    if (group === undefined || group.phase !== phase) {
      group = { phase, parts: [] };
      messageGroups.push(group);
    }
    return group.parts;
  };
  const calls: JsonValue[] = [];
  let apcIndex = 0;
  let apcoIndex = 0;
  let refusalMsg: string | undefined;
  const compactionOutput: JsonValue[] = [];
  for (let index = 0; index < response.content.length; index += 1) {
    const block = response.content[index]!;
    if (block.type === "refusal") {
      if (block.category) {
        losses.push({
          path: `content[${index}].category`,
          field: "category",
          reason: "unsupported-semantic",
          detail: "Anthropic refusal category has no Responses equivalent",
        });
      }
      messageParts(block.phase).push({
        type: "refusal",
        refusal: block.refusal,
      });
      if (!refusalMsg) refusalMsg = block.refusal;
    } else if (block.type === "text") {
      if (block.signature !== undefined)
        losses.push({
          path: `content[${index}].signature`,
          field: "signature",
          reason: "unmapped-field",
          detail:
            "Responses carries no signature on message content parts or function_call items",
        });
      const partAnnotations: JsonValue[] = [];
      if (block.citations && block.citations.length > 0) {
        let hasAnthropic = false;
        for (const c of block.citations) {
          validateCitation(c.source, c.value);
          if (c.source === "openai") {
            partAnnotations.push(parseJson(c.value));
          } else if (c.source === "anthropic") {
            hasAnthropic = true;
          }
        }
        if (hasAnthropic) {
          losses.push({
            path: `content[${index}].citations`,
            field: "citations",
            reason: "unsupported-semantic",
            detail:
              "anthropic text citations; the target face cannot preserve source locations and replay metadata",
          });
        }
      }
      for (const citation of citationsByBlock.get(index) ?? [])
        partAnnotations.push(webCitationAnnotation(block.text, citation));
      messageParts(block.phase).push({
        type: "output_text",
        text: block.text,
        annotations: partAnnotations,
      });
    } else if (block.type === "redacted_thinking") {
      losses.push({
        path: `content[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail:
          "anthropic encrypted thinking replay state; the target face cannot preserve this block",
      });
    } else if (block.type === "encrypted_content") {
      if (block.data === "") fail("encrypted_content data is required");
      reasoning.addCipher(block.data);
    } else if (
      block.type === "server_tool_use" ||
      block.type === "web_search_tool_result"
    ) {
      losses.push({
        path: `content[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: WEB_SEARCH_HISTORY_LOSS_DETAIL,
      });
    } else if (block.type === "tool_reference") {
      losses.push(loss(`content[${index}]`, "type", "unsupported-semantic"));
    } else if (block.type === "thinking") {
      reasoning.addThinking(block.thinking, block.kind);
      if (block.signature !== undefined)
        losses.push({
          path: `content[${index}].signature`,
          field: "signature",
          reason: "unmapped-field",
          detail: "Responses reasoning items carry no provider signature",
        });
    } else if (block.type === "apply_patch_tool_use") {
      calls.push({
        type: "apply_patch_call",
        id: `apc_${apcIndex}`,
        status: block.status,
        call_id: block.id,
        operation: encodeApplyPatchOperation(block.operation),
      });
      apcIndex += 1;
    } else if (block.type === "apply_patch_tool_result") {
      calls.push({
        type: "apply_patch_call_output",
        id: `apco_${apcoIndex}`,
        status: block.status,
        call_id: block.tool_use_id,
        ...(block.output !== undefined ? { output: block.output } : {}),
      });
      apcoIndex += 1;
    } else if (block.type === "compaction_item") {
      if (block.encrypted_content === "")
        fail("responses: content encrypted_content is required");
      compactionOutput.push({
        type: "compaction",
        ...(block.id === undefined || block.id === "" ? {} : { id: block.id }),
        encrypted_content: block.encrypted_content,
        ...(block.created_by === undefined || block.created_by === ""
          ? {}
          : { created_by: block.created_by }),
      });
    } else if (block.type === "web_search_call") {
      inspectWebSearchCall(block.id, block.status, block.action);
      validateWebSearchExtra(block.extra);
      calls.push({
        ...block.extra,
        type: "web_search_call",
        id: block.id,
        status: block.status,
        action: block.action,
      });
    } else if (block.type === "tool_use") {
      if (block.signature !== undefined)
        losses.push({
          path: `content[${index}].signature`,
          field: "signature",
          reason: "unmapped-field",
          detail:
            "Responses carries no signature on message content parts or function_call items",
        });
      const dotIdx = block.name.indexOf(".");
      calls.push({
        type: "function_call",
        id: "fc_abc123",
        status: "completed",
        call_id: block.id,
        name: dotIdx > 0 ? block.name.slice(dotIdx + 1) : block.name,
        ...(dotIdx > 0 ? { namespace: block.name.slice(0, dotIdx) } : {}),
        arguments: block.input,
      });
    } else if (block.type === "custom_tool_use") {
      const dotIdx = block.name.indexOf(".");
      calls.push({
        type: "custom_tool_call",
        id: "ctc_abc123",
        call_id: block.id,
        name: dotIdx > 0 ? block.name.slice(dotIdx + 1) : block.name,
        ...(dotIdx > 0 ? { namespace: block.name.slice(0, dotIdx) } : {}),
        input: block.input,
      });
    } else if (block.type === "custom_tool_result") {
      calls.push({
        type: "custom_tool_call_output",
        id: "ctco_abc123",
        call_id: block.tool_use_id,
        output: encodeCustomOutput(
          block.output,
          `content[${index}].output`,
          losses,
          false,
        ),
      });
    } else
      losses.push(loss(`content[${index}]`, "content", "unsupported-semantic"));
  }
  const output: JsonValue[] = [];
  for (let n = reasoning.items.length - 1; n >= 0; n--) {
    const item = reasoning.items[n]!;
    const summary = item.summary.map((entry) => ({
      type: "output_text",
      text: entry,
      annotations: [],
    }));
    const content = item.content.map((entry) => ({
      type: "reasoning_text",
      text: entry,
    }));
    output.unshift({
      type: "reasoning",
      id: `rs_abc${123 + n}`,
      ...(summary.length > 0 ? { summary } : {}),
      ...(content.length > 0 ? { content } : {}),
      ...(item.cipher !== undefined ? { encrypted_content: item.cipher } : {}),
    });
  }
  if (
    messageGroups.length > 0 ||
    (response.content.length === 0 && reasoning.items.length === 0)
  ) {
    if (messageGroups.length === 0)
      messageGroups.push({
        phase: undefined,
        parts: [{ type: "output_text", text: "", annotations: [] }],
      });
    for (const [n, group] of messageGroups.entries()) {
      output.push({
        type: "message",
        id: `msg_abc${String(123 + 333 * n).padStart(3, "0")}`,
        status: "completed",
        role: "assistant",
        ...(group.phase === undefined ? {} : { phase: group.phase }),
        content: group.parts,
      });
    }
  }
  output.push(...calls);
  output.unshift(...compactionOutput);
  let status = "completed";
  let incompleteDetails: JsonObject | undefined;
  let error: JsonObject | undefined;
  switch (response.stop_reason) {
    case "end_turn":
    case "tool_use":
      break;
    case "max_tokens":
      status = "incomplete";
      incompleteDetails = { reason: "max_output_tokens" };
      break;
    case "stop_sequence":
      losses.push(loss("", "stop_sequence", "unmapped-value"));
      break;
    case "refusal":
      status = "failed";
      error = { code: "refusal", message: refusalMsg ?? "" };
      break;
    default:
      fail(`stop reason ${response.stop_reason} is unsupported`);
  }
  if (response.resumption !== undefined)
    losses.push(
      loss(
        "stop_details.resumption",
        "resumption",
        "unsupported-semantic",
        RESUMPTION_LOSS_DETAIL,
      ),
    );
  return {
    value: {
      id: response.id,
      object: "response",
      status,
      ...(error === undefined ? {} : { error }),
      ...(incompleteDetails === undefined
        ? {}
        : { incomplete_details: incompleteDetails }),
      model: mapModel(options.modelMapper, response.model),
      output,
      usage: {
        input_tokens: integer(response.usage.input_tokens),
        output_tokens: integer(response.usage.output_tokens),
        total_tokens: integer(
          encodeUsageInteger(
            response.usage.input_tokens + response.usage.output_tokens,
            "usage.total_tokens",
          ),
        ),
        ...(response.usage.input_tokens_details === undefined
          ? {}
          : {
              input_tokens_details: {
                cached_tokens: integer(
                  response.usage.input_tokens_details.cached_tokens,
                ),
                ...(response.usage.input_tokens_details.cache_write_tokens ===
                undefined
                  ? {}
                  : {
                      cache_write_tokens: integer(
                        response.usage.input_tokens_details.cache_write_tokens,
                      ),
                    }),
                ...(response.usage.input_tokens_details
                  .cache_write_tokens_details === undefined
                  ? {}
                  : {
                      cache_write_tokens_details: encodeCacheWriteTokensDetails(
                        response.usage.input_tokens_details
                          .cache_write_tokens_details,
                        (value) => integer(value),
                      ),
                    }),
              },
            }),
        ...(response.usage.output_tokens_details === undefined
          ? {}
          : {
              output_tokens_details: {
                reasoning_tokens: integer(
                  response.usage.output_tokens_details.reasoning_tokens,
                ),
              },
            }),
      },
    },
    losses,
  };
}

/** Explicit Responses encode entry reading the non-document terminal
 * companion (spec/11 N-R-11 extension). Refusal returns no document and one
 * response.status loss; the default encoder never reads a companion. */
export function encodeResponseWithTerminal(
  response: Response,
  terminal: Terminal,
  options: NonstreamOptions = {},
): ConversionResult<JsonObject | null> {
  validateTerminal(terminal, response.stop_reason);
  validateUsage(response.usage);
  switch (terminal.category) {
    case "completed":
    case "refusal":
      return encodeResponse(response, options);
    case "requires_action":
      if (!classifyToolCalls(response.content).any)
        throw new OxaError(
          "invalid-input",
          "responses: requires_action terminal has no tool call block",
        );
      return encodeResponse(response, options);
    case "incomplete": {
      if (
        terminal.native !== "max_output_tokens" &&
        terminal.native !== "content_filter"
      )
        return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
      const result = encodeResponse(
        { ...response, stop_reason: "end_turn" },
        options,
      );
      return {
        value: {
          ...(result.value as JsonObject),
          status: "incomplete",
          incomplete_details: { reason: terminal.native },
        },
        losses: result.losses,
      };
    }
    case "failed": {
      const result = encodeResponse(
        { ...response, stop_reason: "end_turn" },
        options,
      );
      // A refusal part would otherwise decode back as `refusal`; the error
      // object keeps the failed terminal stable across a round-trip (N-R-11).
      const hasRefusal = response.content.some(
        (block) => block.type === "refusal",
      );
      return {
        value: {
          ...(result.value as JsonObject),
          status: "failed",
          ...(hasRefusal
            ? { error: { code: "server_error", message: "" } }
            : {}),
        },
        losses: result.losses,
      };
    }
    case "cancelled":
    case "budget_exceeded":
      return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
  }
}

function encodeUserMessage(
  items: JsonValue[],
  message: Message,
  messageIndex: number,
  losses: Loss[],
  offset = 0,
  officialAudioOutput = false,
): void {
  const normal: { block: Block; index: number }[] = [];
  const results: {
    readonly block:
      | ToolResultBlock
      | Extract<Block, { type: "custom_tool_result" }>
      | Extract<Block, { type: "apply_patch_tool_result" }>;
    readonly index: number;
  }[] = [];
  let firstNormal = -1;
  let lastResult = -1;
  for (let index = 0; index < message.content.length; index += 1) {
    const block = message.content[index]!;
    if (
      block.type === "tool_result" ||
      block.type === "custom_tool_result" ||
      block.type === "apply_patch_tool_result"
    ) {
      results.push({ block, index: index + offset });
      lastResult = index;
    } else {
      if (firstNormal < 0) firstNormal = index;
      normal.push({ block, index: index + offset });
    }
  }
  if (firstNormal >= 0 && firstNormal < lastResult)
    losses.push(loss(`messages[${messageIndex}]`, "ordering", "degraded"));
  for (const result of results) {
    if (result.block.type === "apply_patch_tool_result") {
      items.push({
        type: "apply_patch_call_output",
        call_id: result.block.tool_use_id,
        status: result.block.status,
        ...(result.block.output !== undefined
          ? { output: result.block.output }
          : {}),
      });
      continue;
    }
    if (result.block.type === "custom_tool_result") {
      items.push({
        type: "custom_tool_call_output",
        call_id: result.block.tool_use_id,
        output: encodeCustomOutput(
          result.block.output,
          `messages[${messageIndex}].content[${result.index}].output`,
          losses,
          true,
          officialAudioOutput,
        ),
      });
      if (result.block.status === "failed")
        losses.push(
          loss(
            `messages[${messageIndex}].content[${result.index}].status`,
            "status",
            "unmapped-field",
            "Responses custom_tool_call_output items have no status field",
          ),
        );
      continue;
    }
    let output = "";
    let hasNonText = false;
    const outputParts: JsonValue[] = [];
    for (let index = 0; index < result.block.content.length; index += 1) {
      const block = result.block.content[index]!;
      if (block.type === "text") {
        output += block.text;
        outputParts.push({ type: "input_text", text: block.text });
        if (block.signature !== undefined)
          losses.push(
            loss(
              `messages[${messageIndex}].content[${result.index}].content[${index}].signature`,
              "signature",
              "unmapped-field",
            ),
          );
        if (block.phase !== undefined)
          losses.push(
            ...phaseOmissions(
              `messages[${messageIndex}].content[${result.index}].content[${index}].phase`,
              block.phase,
            ),
          );
      } else if (block.type === "audio") {
        const encoded = encodeResponsesAudio(
          block,
          `messages[${messageIndex}].content[${result.index}].content[${index}]`,
          losses,
          officialAudioOutput,
        );
        if (encoded !== undefined) {
          hasNonText = true;
          outputParts.push(encoded);
        }
      } else
        losses.push(
          loss(
            `messages[${messageIndex}].content[${result.index}].content[${index}]`,
            "content",
            "unsupported-semantic",
          ),
        );
    }
    if (result.block.is_error === true)
      losses.push(
        loss(
          `messages[${messageIndex}].content[${result.index}].is_error`,
          "is_error",
          "unmapped-field",
        ),
      );
    items.push({
      type: "function_call_output",
      call_id: result.block.tool_use_id,
      output: hasNonText ? outputParts : output,
    });
  }
  if (normal.length > 0 || results.length === 0) {
    const groups: {
      phase: MessagePhase | undefined;
      blocks: { block: Block; index: number }[];
    }[] = [];
    for (const entry of normal) {
      const phase =
        entry.block.type === "text" || entry.block.type === "refusal"
          ? presentMessagePhase(entry.block.phase)
          : undefined;
      const last = groups[groups.length - 1];
      if (last === undefined || last.phase !== phase)
        groups.push({ phase, blocks: [entry] });
      else last.blocks.push(entry);
    }
    if (groups.length === 0) groups.push({ phase: undefined, blocks: [] });
    for (const group of groups)
      items.push({
        role: "user",
        content: encodeUserContent(
          group.blocks,
          `messages[${messageIndex}].content`,
          losses,
          officialAudioOutput,
        ),
        ...(group.phase === undefined ? {} : { phase: group.phase }),
      });
  }
}

function decodeCustomToolFormat(
  value: JsonValue,
  losses: Loss[],
  path: string,
): import("../../ir/index.js").CustomToolFormat | undefined {
  const format = object(value, path);
  if (format.type === "text") return { type: "text" };
  if (format.type !== "grammar") {
    losses.push(loss(`${path}.type`, "type", "unsupported-semantic"));
    return undefined;
  }
  const syntax = string(format.syntax, `${path}.syntax`);
  if (syntax !== "lark" && syntax !== "regex") {
    losses.push(loss(`${path}.syntax`, "syntax", "unsupported-semantic"));
    return undefined;
  }
  return {
    type: "grammar",
    syntax,
    definition: string(format.definition, `${path}.definition`),
  };
}
function encodeCustomToolFormat(
  format: import("../../ir/index.js").CustomToolFormat,
): JsonObject {
  return format.type === "text"
    ? { type: "text" }
    : { type: "grammar", syntax: format.syntax, definition: format.definition };
}
function decodeCustomOutput(
  value: JsonValue | undefined,
  path: string,
  losses: Loss[],
  allowAudio = true,
): string | import("../../ir/index.js").CustomToolResultOutput {
  if (typeof value === "string") return value;
  const parts = array(value, path);
  const output: (
    | Extract<Block, { type: "text" }>
    | ImageBlock
    | Extract<Block, { type: "audio" }>
  )[] = [];
  for (let i = 0; i < parts.length; i++) {
    const part = object(parts[i], `${path}[${i}]`);
    if (part.type === "input_text") {
      output.push({
        type: "text",
        text: string(part.text, `${path}[${i}].text`),
      });
      continue;
    }
    if (part.type === "input_image") {
      const raw = part.image_url;
      const url =
        typeof raw === "string"
          ? raw
          : string(
              object(raw, `${path}[${i}].image_url`).url,
              `${path}[${i}].image_url.url`,
            );
      const image = decodeImage(url);
      if (image === undefined)
        losses.push(
          loss(`${path}[${i}].image_url`, "image_url", "unsupported-semantic"),
        );
      else output.push(image);
      if (part.detail !== undefined)
        losses.push(loss(`${path}[${i}].detail`, "detail", "unmapped-field"));
      continue;
    }
    if (part.type === "input_audio" && allowAudio) {
      const audio = decodeResponsesAudio(part, `${path}[${i}]`);
      if (audio.loss !== undefined) losses.push(audio.loss);
      else output.push(audio.block!);
      continue;
    }
    if (part.type === "input_audio") {
      losses.push(audioLoss(`${path}[${i}]`));
      continue;
    }
    losses.push({
      path: `${path}[${i}]`,
      field: "type",
      reason: "unsupported-semantic",
      detail: "custom tool output content is not supported",
    });
  }
  return output;
}
function encodeCustomOutput(
  value: string | import("../../ir/index.js").CustomToolResultOutput,
  path: string,
  losses: Loss[],
  allowAudio = true,
  officialAudioOutput = false,
): JsonValue {
  if (typeof value === "string") return value;
  return value.flatMap<JsonValue>((part, i) => {
    if (part.type === "text") {
      if (part.phase !== undefined)
        losses.push(...phaseOmissions(`${path}[${i}].phase`, part.phase));
      return [{ type: "input_text", text: part.text }];
    }
    if (part.type === "audio" && allowAudio) {
      const encoded = encodeResponsesAudio(
        part,
        `${path}[${i}]`,
        losses,
        officialAudioOutput,
      );
      return encoded === undefined ? [] : [encoded];
    }
    if (part.type === "audio") {
      losses.push(audioLoss(`${path}[${i}]`));
      return [];
    }
    const image = encodeImage(part);
    if (image === undefined) {
      losses.push(loss(`${path}[${i}]`, "image", "unsupported-semantic"));
      return [];
    }
    return [{ type: "input_image", image_url: image }];
  });
}

function decodeResponsesInputDetails(
  details: JsonObject,
): NonNullable<Response["usage"]["input_tokens_details"]> {
  const path = "usage.input_tokens_details";
  const cachedTokens = parseUsageInteger(
    whole(details.cached_tokens, `${path}.cached_tokens`),
    `${path}.cached_tokens`,
  );
  const cacheWriteTokens =
    details.cache_write_tokens === undefined ||
    details.cache_write_tokens === null
      ? undefined
      : parseUsageInteger(
          whole(details.cache_write_tokens, `${path}.cache_write_tokens`),
          `${path}.cache_write_tokens`,
        );
  const cacheWriteDetails = decodeCacheWriteTokensDetails(
    details.cache_write_tokens_details,
    `${path}.cache_write_tokens_details`,
  );
  return {
    cached_tokens: cachedTokens,
    ...(cacheWriteTokens === undefined
      ? {}
      : { cache_write_tokens: cacheWriteTokens }),
    ...(cacheWriteDetails === undefined
      ? {}
      : { cache_write_tokens_details: cacheWriteDetails }),
  };
}

function decodeReasoningContent(
  parts: readonly JsonValue[],
  path: string,
  losses: Loss[],
): Block[] {
  const blocks: Block[] = [];
  for (let index = 0; index < parts.length; index += 1) {
    const partPath = `${path}[${index}]`;
    const part = object(parts[index], partPath);
    if (part.type !== "reasoning_text") {
      losses.push(loss(partPath, "type", "unsupported-semantic"));
      continue;
    }
    blocks.push({
      type: "thinking",
      thinking: string(part.text, `${partPath}.text`),
      kind: "reasoning_text",
    });
  }
  return blocks;
}

function decodeContent(
  value: JsonValue | undefined,
  path: string,
  losses: Loss[],
  isUser: boolean = true,
): Block[] {
  if (value === undefined || value === null)
    return [{ type: "text", text: "" }];
  if (typeof value === "string") return [{ type: "text", text: value }];
  const blocks: Block[] = [];
  const parts = array(value, path);
  for (let index = 0; index < parts.length; index += 1) {
    const part = object(parts[index], `${path}[${index}]`);
    let pcbAnn: NativeAnnotation | undefined = undefined;
    if (part.prompt_cache_breakpoint !== undefined) {
      if (
        part.prompt_cache_breakpoint === null ||
        typeof part.prompt_cache_breakpoint !== "object" ||
        Array.isArray(part.prompt_cache_breakpoint)
      ) {
        fail(
          `responses: ${path}[${index}].prompt_cache_breakpoint must be an object`,
        );
      }
      validatePromptCacheBreakpointFields(
        part.prompt_cache_breakpoint as JsonObject,
        `${path}[${index}].prompt_cache_breakpoint`,
      );
      pcbAnn = {
        source: "openai",
        kind: NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
        value: JSON.stringify(part.prompt_cache_breakpoint),
        omission: {
          field: "prompt_cache_breakpoint",
          reason: "unmapped-field",
          detail: PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL,
        },
      };
    }
    if (part.type === "input_text" || part.type === "output_text")
      blocks.push({
        type: "text",
        text:
          part.text === undefined
            ? ""
            : string(part.text, `${path}[${index}].text`),
        ...(pcbAnn ? { native: [pcbAnn] } : {}),
      });
    else if (part.type === "input_image") {
      const image = decodeImage(
        string(part.image_url, `${path}[${index}].image_url`),
      );
      if (image === undefined)
        losses.push(
          loss(
            `${path}[${index}].image_url`,
            "image_url",
            "unsupported-semantic",
          ),
        );
      else blocks.push(pcbAnn ? { ...image, native: [pcbAnn] } : image);
    } else if (part.type === "input_audio") {
      if (!isUser) {
        losses.push(audioLoss(`${path}[${index}]`));
        continue;
      }
      const audio = decodeResponsesAudio(part, `${path}[${index}]`);
      if (audio.loss !== undefined) losses.push(audio.loss);
      else blocks.push(audio.block!);
    } else if (part.type === "input_file") {
      if (!isUser) {
        losses.push({
          path: `${path}[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail:
            'Responses content part type "input_file" has no IR equivalent',
        });
        continue;
      }
      let count = 0;
      if (part.file_id !== undefined && part.file_id !== null) count++;
      if (part.file_url !== undefined && part.file_url !== null) count++;
      if (part.file_data !== undefined && part.file_data !== null) count++;
      if (count !== 1) {
        throw new OxaError(
          "type-violation",
          `responses: ${path}[${index}]: input_file must specify exactly one of file_id, file_url, or file_data`,
        );
      }
      if (part.filename !== undefined && part.filename !== null) {
        if (typeof part.filename !== "string") {
          throw new OxaError(
            "type-violation",
            `${path}[${index}].filename must be a string`,
          );
        }
        losses.push({
          path: `${path}[${index}].filename`,
          field: "filename",
          reason: "unmapped-field",
          detail: "Responses input_file filename has no IR equivalent",
        });
      }
      if (part.detail !== undefined && part.detail !== null) {
        if (typeof part.detail !== "string") {
          throw new OxaError(
            "type-violation",
            `${path}[${index}].detail must be a string`,
          );
        }
        losses.push({
          path: `${path}[${index}].detail`,
          field: "detail",
          reason: "unmapped-field",
          detail: "Responses input_file detail has no IR equivalent",
        });
      }
      if (part.file_id !== undefined && part.file_id !== null) {
        const fileId = string(part.file_id, `${path}[${index}].file_id`);
        if (fileId.length === 0)
          throw new OxaError(
            "type-violation",
            `${path}[${index}].file_id cannot be empty`,
          );
        blocks.push({
          type: "document",
          file_id: fileId,
          ...(pcbAnn ? { native: [pcbAnn] } : {}),
        });
      } else if (part.file_url !== undefined && part.file_url !== null) {
        const fileUrl = string(part.file_url, `${path}[${index}].file_url`);
        if (fileUrl.length === 0)
          throw new OxaError(
            "type-violation",
            `${path}[${index}].file_url cannot be empty`,
          );
        blocks.push({
          type: "document",
          url: fileUrl,
          ...(pcbAnn ? { native: [pcbAnn] } : {}),
        });
      } else {
        const fileData = string(part.file_data, `${path}[${index}].file_data`);
        if (fileData.length === 0)
          throw new OxaError(
            "type-violation",
            `${path}[${index}].file_data cannot be empty`,
          );
        let dataPayload = fileData;
        let mediaType = "application/pdf";
        if (fileData.startsWith("data:")) {
          const idx = fileData.indexOf(";base64,");
          if (idx === -1) {
            throw new OxaError(
              "type-violation",
              `responses: ${path}[${index}].file_data: malformed data file URL`,
            );
          }
          const mt = fileData.slice(5, idx);
          if (mt.length > 0) mediaType = mt;
          dataPayload = fileData.slice(idx + 8);
        }
        blocks.push({
          type: "document",
          data: dataPayload,
          media_type: mediaType,
          ...(pcbAnn ? { native: [pcbAnn] } : {}),
        });
      }
    } else if (part.type === "refusal") {
      if (part.refusal === undefined || typeof part.refusal !== "string") {
        throw new OxaError(
          "type-violation",
          `responses: ${path}[${index}].refusal must be a string`,
        );
      }
      if (isUser) {
        losses.push({
          path: `${path}[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail:
            'Responses content part type "refusal" has no IR equivalent in user messages',
        });
        continue;
      }
      blocks.push({
        type: "refusal",
        refusal: part.refusal,
      });
    } else
      losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
  }
  return blocks;
}

function encodeUserContent(
  blocks: readonly { block: Block; index: number }[],
  path: string,
  losses: Loss[],
  officialAudioOutput: boolean,
): JsonValue {
  let text = "";
  let textBlocks = 0;
  let otherBlocks = 0;
  const parts: JsonValue[] = [];
  for (const { block, index } of blocks) {
    if (block.type === "text") {
      text += block.text;
      if (block.signature !== undefined)
        losses.push(
          loss(`${path}[${index}].signature`, "signature", "unmapped-field"),
        );
      textBlocks += 1;
      const pcb = getPromptCacheBreakpoint(block);
      if (pcb !== undefined) otherBlocks += 1;
      parts.push({
        type: "input_text",
        text: block.text,
        ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
      });
      if (block.citations && block.citations.length > 0) {
        let hasAnthropic = false;
        let hasOpenAI = false;
        for (const c of block.citations) {
          validateCitation(c.source, c.value);
          if (c.source === "openai") hasOpenAI = true;
          else hasAnthropic = true;
        }
        if (hasAnthropic) {
          losses.push({
            path: `${path}[${index}].citations`,
            field: "citations",
            reason: "unsupported-semantic",
            detail:
              "anthropic text citations; the target face cannot preserve source locations and replay metadata",
          });
        }
        if (hasOpenAI) {
          losses.push({
            path: `${path}[${index}].citations`,
            field: "citations",
            reason: "unsupported-semantic",
            detail:
              "openai text annotations; the target face cannot preserve source locations and replay metadata",
          });
        }
      }
    } else if (block.type === "compaction") {
      otherBlocks += 1;
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail:
          "Anthropic compaction block cannot be represented on the target face",
      });
    } else if (block.type === "encrypted_content") {
      otherBlocks += 1;
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: ENCRYPTED_CONTENT_LOSS_DETAIL,
      });
    } else if (
      block.type === "server_tool_use" ||
      block.type === "web_search_tool_result"
    ) {
      otherBlocks += 1;
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: WEB_SEARCH_HISTORY_LOSS_DETAIL,
      });
    } else if (block.type === "tool_reference") {
      otherBlocks += 1;
      losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
    } else if (block.type === "redacted_thinking") {
      otherBlocks += 1;
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail:
          "anthropic encrypted thinking replay state; the target face cannot preserve this block",
      });
    } else if (block.type === "image") {
      const image = encodeImage(block);
      if (image === undefined)
        losses.push(loss(`${path}[${index}]`, "image", "unsupported-semantic"));
      else {
        otherBlocks += 1;
        const pcb = getPromptCacheBreakpoint(block);
        parts.push({
          type: "input_image",
          image_url: image,
          ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
        });
      }
    } else if (block.type === "audio") {
      const encoded = encodeResponsesAudio(
        block,
        `${path}[${index}]`,
        losses,
        officialAudioOutput,
      );
      if (encoded !== undefined) {
        otherBlocks += 1;
        parts.push(encoded);
      }
    } else if (block.type === "document") {
      otherBlocks += 1;
      let sCount = 0;
      if (block.file_id !== undefined && block.file_id !== "") sCount++;
      if (block.url !== undefined && block.url !== "") sCount++;
      if (block.data !== undefined && block.data !== "") sCount++;
      const altSource =
        (block.text !== undefined && block.text !== "") ||
        (block.content_text !== undefined && block.content_text !== "") ||
        (block.content !== undefined && block.content.length > 0);
      if (altSource) {
        losses.push({
          path: `${path}[${index}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail:
            sCount > 0
              ? "IR DocumentBlock carries conflicting file sources"
              : "IR DocumentBlock carries no supported file source",
        });
      } else if (sCount === 0) {
        losses.push({
          path: `${path}[${index}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail: "IR DocumentBlock carries no supported file source",
        });
      } else if (sCount > 1) {
        losses.push({
          path: `${path}[${index}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail: "IR DocumentBlock carries conflicting file sources",
        });
      } else {
        const pcb = getPromptCacheBreakpoint(block);
        if (block.file_id !== undefined && block.file_id !== "") {
          parts.push({
            type: "input_file",
            file_id: block.file_id,
            ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
          });
        } else if (block.url !== undefined && block.url !== "") {
          parts.push({
            type: "input_file",
            file_url: block.url,
            ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
          });
        } else {
          parts.push({
            type: "input_file",
            file_data: block.data!,
            ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
          });
        }
      }
    } else {
      otherBlocks += 1;
      losses.push(loss(`${path}[${index}]`, "content", "unsupported-semantic"));
    }
  }
  return textBlocks <= 1 && otherBlocks === 0 ? text : parts;
}

function decodeImage(value: string): ImageBlock | undefined {
  if (value.startsWith("https:")) {
    try {
      const url = new URL(value);
      if (url.protocol === "https:" && url.host !== "")
        return { type: "image", url: value };
    } catch {}
    return undefined;
  }
  if (!value.startsWith("data:")) return undefined;
  const comma = value.indexOf(",");
  if (comma < 0) return undefined;
  const metadata = value.slice(5, comma);
  if (!metadata.endsWith(";base64")) return undefined;
  const mediaType = metadata.slice(0, -7);
  if (!mediaType.toLowerCase().startsWith("image/") || mediaType === "image/")
    return undefined;
  return {
    type: "image",
    media_type: mediaType,
    data: value.slice(comma + 1),
  };
}

function encodeImage(image: ImageBlock): string | undefined {
  if (image.data !== undefined && image.url !== undefined) return undefined;
  if (image.data !== undefined) {
    if (
      image.media_type === undefined ||
      !image.media_type.toLowerCase().startsWith("image/") ||
      image.media_type === "image/"
    )
      return undefined;
    return `data:${image.media_type};base64,${image.data}`;
  }
  if (image.url !== undefined) {
    try {
      const url = new URL(image.url);
      if (url.protocol === "https:" && url.host !== "") return image.url;
    } catch {}
  }
  return undefined;
}

function decodeToolChoice(
  value: JsonValue | undefined,
  losses: Loss[],
): ToolChoice | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value === "string") {
    if (value === "auto" || value === "none") return { mode: value };
    if (value === "required") return { mode: "any" };
  } else if (
    typeof value === "object" &&
    !isJsonArray(value) &&
    !isJsonNumber(value)
  ) {
    if (value.type === "apply_patch") {
      return { mode: "tool", tool_type: "apply_patch" };
    }
    const ns = typeof value.namespace === "string" ? value.namespace : "";
    let name = typeof value.name === "string" ? value.name : "";
    if (ns !== "" && !name.startsWith(ns + ".")) {
      name = `${ns}.${name}`;
    }
    if ((value.type === "function" || value.type === "custom") && name !== "")
      return {
        mode: "tool",
        name,
        ...(value.type === "custom" ? { tool_type: "custom" } : {}),
      };
  }
  losses.push(loss("tool_choice", "tool_choice", "unsupported-semantic"));
  return undefined;
}

function encodeToolChoice(
  value: ToolChoice | undefined,
  losses: Loss[],
): JsonValue | undefined {
  if (value === undefined) return undefined;
  if (value.mode === "auto" || value.mode === "none") return value.mode;
  if (value.mode === "any") return "required";
  if (value.mode === "tool") {
    if (value.tool_type === "apply_patch") return { type: "apply_patch" };
    if (value.name !== "") {
      const dotIdx = value.name.indexOf(".");
      const kind = value.tool_type === "custom" ? "custom" : "function";
      if (dotIdx > 0) {
        return {
          type: kind,
          namespace: value.name.slice(0, dotIdx),
          name: value.name.slice(dotIdx + 1),
        };
      }
      return {
        type: kind,
        name: value.name,
      };
    }
  }
  losses.push(loss("tool_choice", "tool_choice", "unsupported-semantic"));
  return undefined;
}

interface ContainerEntry {
  readonly type: string;
  readonly name: string;
  readonly description?: string;
}

function isKnownOpenAINativeType(type: string): boolean {
  switch (type) {
    case "web_search":
    case "file_search":
    case "code_interpreter":
    case "computer":
    case "computer_use_preview":
    case "mcp":
    case "tool_search":
    case "image_generation":
    case "local_shell":
    case "shell":
    case "programmatic_tool_calling":
      return true;
  }
  if (
    type.startsWith("web_search_") ||
    type.startsWith("file_search_") ||
    type.startsWith("computer_")
  ) {
    return true;
  }
  return false;
}

function decodeResponsesToolItem(
  entry: JsonValue,
  pathStack: readonly ContainerEntry[],
  prefix: string,
  containerValue: string | undefined,
  path: string,
  seenNames: Set<string>,
  losses: Loss[],
): Tool[] {
  const tool = object(entry, path);
  const type = typeof tool.type === "string" ? tool.type : "function";

  if (type === "namespace" || type === "toolbox") {
    const name = string(tool.name, `${path}.name`);
    if (
      !name ||
      name.startsWith(".") ||
      name.endsWith(".") ||
      name.includes("..")
    ) {
      fail(`${path}: invalid ${type} name "${name}"`);
    }
    const tools = array(tool.tools, `${path}.tools`);
    if (tools.length === 0) {
      fail(`${path}: ${type} requires non-empty tools array`);
    }
    const desc =
      tool.description === undefined
        ? undefined
        : string(tool.description, `${path}.description`);
    const newStack = [
      ...pathStack,
      {
        type,
        name,
        ...(desc !== undefined ? { description: desc } : {}),
      },
    ];
    const nextPrefix = prefix === "" ? name : `${prefix}.${name}`;
    const nextContainerValue = JSON.stringify({ path: newStack });
    return tools.flatMap((child, idx) =>
      decodeResponsesToolItem(
        child,
        newStack,
        nextPrefix,
        nextContainerValue,
        `${path}.tools[${idx}]`,
        seenNames,
        losses,
      ),
    );
  }

  if (type === "apply_patch") {
    return [{ type: "apply_patch" as const }];
  }

  if (type === "custom") {
    const rawName = nonEmptyString(tool.name, `${path}.name`);
    const finalName =
      prefix && !rawName.startsWith(prefix + ".")
        ? `${prefix}.${rawName}`
        : rawName;
    if (seenNames.has(finalName)) {
      fail(`responses: duplicate tool name "${finalName}"`);
    }
    seenNames.add(finalName);

    const description =
      tool.description === undefined
        ? undefined
        : string(tool.description, `${path}.description`);
    const format =
      tool.format === undefined
        ? undefined
        : decodeCustomToolFormat(tool.format, losses, `${path}.format`);
    if (tool.format !== undefined && format === undefined) return [];

    const nativeAnnotations: import("../../ir/index.js").NativeAnnotation[] =
      [];
    if (containerValue !== undefined) {
      nativeAnnotations.push({
        source: "openai",
        kind: "container",
        value: containerValue,
        omission: {
          field: "type",
          reason: "degraded",
          detail:
            "tool container grouping was flattened into dotted tool names",
        },
      });
    }
    if (tool.defer_loading !== undefined) {
      if (typeof tool.defer_loading !== "boolean") {
        fail(`${path}.defer_loading must be a boolean`);
      }
      if (tool.defer_loading === true) {
        nativeAnnotations.push({
          source: "openai",
          kind: "defer_loading",
          value: "true",
          omission: {
            field: "defer_loading",
            reason: "degraded",
            detail: DEFER_LOADING_LOSS_DETAIL,
          },
        });
      }
    }

    return [
      {
        type: "custom" as const,
        name: finalName,
        ...(description === undefined ? {} : { description }),
        ...(format === undefined ? {} : { format }),
        ...(nativeAnnotations.length > 0 ? { native: nativeAnnotations } : {}),
      },
    ];
  }

  if (type === "function" || type === "") {
    const rawName = nonEmptyString(tool.name, `${path}.name`);
    const finalName =
      prefix && !rawName.startsWith(prefix + ".")
        ? `${prefix}.${rawName}`
        : rawName;
    if (seenNames.has(finalName)) {
      fail(`responses: duplicate tool name "${finalName}"`);
    }
    seenNames.add(finalName);

    const description =
      tool.description === undefined
        ? undefined
        : string(tool.description, `${path}.description`);
    const strict =
      tool.strict === undefined || tool.strict === null
        ? undefined
        : boolean(tool.strict, `${path}.strict`);

    const nativeAnnotations: import("../../ir/index.js").NativeAnnotation[] =
      [];
    if (containerValue !== undefined) {
      nativeAnnotations.push({
        source: "openai",
        kind: "container",
        value: containerValue,
        omission: {
          field: "type",
          reason: "degraded",
          detail:
            "tool container grouping was flattened into dotted tool names",
        },
      });
    }
    if (tool.defer_loading !== undefined) {
      if (typeof tool.defer_loading !== "boolean") {
        fail(`${path}.defer_loading must be a boolean`);
      }
      if (tool.defer_loading === true) {
        nativeAnnotations.push({
          source: "openai",
          kind: "defer_loading",
          value: "true",
          omission: {
            field: "defer_loading",
            reason: "degraded",
            detail: DEFER_LOADING_LOSS_DETAIL,
          },
        });
      }
    }

    return [
      {
        name: finalName,
        ...(description === undefined ? {} : { description }),
        input_schema: object(tool.parameters, `${path}.parameters`),
        ...(strict === undefined ? {} : { strict }),
        ...(nativeAnnotations.length > 0 ? { native: nativeAnnotations } : {}),
      },
    ];
  }

  // Native tool declaration or unsupported
  const hasName = typeof tool.name === "string" && tool.name.length > 0;
  const hasServerLabel =
    typeof tool.server_label === "string" && tool.server_label.length > 0;
  const isNative = hasName || hasServerLabel || isKnownOpenAINativeType(type);
  if (!isNative) {
    losses.push({
      path,
      field: "type",
      reason: "unsupported-semantic",
      detail: `Responses tool type "${type}" has no IR equivalent`,
    });
    return [];
  }

  const toolName = hasName
    ? (tool.name as string)
    : hasServerLabel
      ? (tool.server_label as string)
      : type;
  if (seenNames.has(toolName)) {
    fail(`responses: duplicate tool name "${toolName}"`);
  }
  seenNames.add(toolName);

  const rawSource = sourceTextOf(tool as JsonObject);
  const defRaw =
    rawSource !== undefined ? rawSource : stringifyJson(tool as JsonValue);
  const definition = compactJson(defRaw);

  return [
    {
      type: "native" as const,
      name: toolName,
      source: "openai",
      definition,
    },
  ];
}

function compactJson(raw: string): string {
  let out = "";
  let inString = false;
  let escape = false;
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i]!;
    if (inString) {
      out += ch;
      if (escape) {
        escape = false;
      } else if (ch === "\\") {
        escape = true;
      } else if (ch === '"') {
        inString = false;
      }
    } else {
      if (ch === '"') {
        inString = true;
        out += ch;
      } else if (ch !== " " && ch !== "\t" && ch !== "\n" && ch !== "\r") {
        out += ch;
      }
    }
  }
  return out;
}

function parseContainerPath(
  tool: Tool,
  cache?: Map<string, ContainerEntry[]>,
): ContainerEntry[] | undefined {
  if (!tool.native) return undefined;
  for (const ann of tool.native) {
    if (ann.source === "openai" && ann.kind === "container") {
      const cached = cache?.get(ann.value);
      if (cached !== undefined) return cached;
      try {
        const parsed = JSON.parse(ann.value);
        if (parsed && Array.isArray(parsed.path) && parsed.path.length > 0) {
          const path = parsed.path as ContainerEntry[];
          cache?.set(ann.value, path);
          return path;
        }
      } catch {}
      const single = ann.value.replace(/^"|"$/g, "");
      if (single) {
        const rawName = tool.name ?? "";
        const dotIdx = rawName.indexOf(".");
        const name = dotIdx > 0 ? rawName.slice(0, dotIdx) : rawName;
        return [{ type: single, name }];
      }
    }
  }
  return undefined;
}

function containerPrefix(
  pathStack: readonly ContainerEntry[],
  depth: number,
): string {
  let prefix = "";
  const end = Math.min(depth + 1, pathStack.length);
  for (let index = 0; index < end; index += 1) {
    prefix += (pathStack[index]!.name ?? "") + ".";
  }
  return prefix;
}

function sameContainerNamePrefix(
  a: readonly ContainerEntry[],
  b: readonly ContainerEntry[],
  depth: number,
): boolean {
  for (let index = 0; index <= depth; index += 1) {
    if ((a[index]!.name ?? "") !== (b[index]!.name ?? "")) return false;
  }
  return true;
}

function containerChild(subTool: Tool, prefix: string): JsonValue {
  const rawName = subTool.name ?? "";
  const strippedName = rawName.startsWith(prefix)
    ? rawName.slice(prefix.length)
    : (() => {
        const lastDot = rawName.lastIndexOf(".");
        return lastDot >= 0 ? rawName.slice(lastDot + 1) : rawName;
      })();
  const hasDefer = subTool.native?.some(
    (ann) => ann.kind === "defer_loading" && ann.value === "true",
  );
  if (subTool.type === "custom") {
    return {
      type: "custom",
      name: strippedName,
      ...(subTool.description !== undefined
        ? { description: subTool.description }
        : {}),
      ...(subTool.format !== undefined
        ? { format: encodeCustomToolFormat(subTool.format) }
        : {}),
      ...(hasDefer ? { defer_loading: true } : {}),
    };
  }
  return {
    type: "function",
    name: strippedName,
    ...(subTool.description !== undefined
      ? { description: subTool.description }
      : {}),
    parameters: (subTool as any).input_schema as JsonObject,
    ...((subTool as any).strict === undefined
      ? {}
      : { strict: (subTool as any).strict }),
    ...(hasDefer ? { defer_loading: true } : {}),
  };
}

function sameContainerEntry(a: ContainerEntry, b: ContainerEntry): boolean {
  return (
    a.type === b.type && a.name === b.name && a.description === b.description
  );
}

/** Grouping compares whole path entries, never the name alone: a tool whose
 * path ends at this level renders as a direct child of it, and tools sharing
 * the next entry recurse into a nested container built from their full path.
 * Every tool renders exactly once, in encounter order (N-R-15). */
function buildNestedContainer(
  pathStack: readonly ContainerEntry[],
  prefix: string,
  tools: readonly Tool[],
  paths: readonly (readonly ContainerEntry[] | undefined)[],
  start: number,
  end: number,
  depth: number,
): JsonValue {
  const curr = pathStack[depth]!;
  const childTools: JsonValue[] = [];
  let k = start;
  while (k < end) {
    const subPath = paths[k];
    if (!subPath || subPath.length <= depth + 1) {
      childTools.push(containerChild(tools[k]!, prefix));
      k++;
      continue;
    }
    const nextEntry = subPath[depth + 1]!;
    let m = k + 1;
    while (m < end) {
      const p = paths[m];
      if (
        !p ||
        p.length <= depth + 1 ||
        !sameContainerEntry(p[depth + 1]!, nextEntry)
      )
        break;
      m++;
    }
    const nextPrefix = sameContainerNamePrefix(pathStack, subPath, depth)
      ? prefix + (nextEntry.name ?? "") + "."
      : containerPrefix(subPath, depth + 1);
    childTools.push(
      buildNestedContainer(subPath, nextPrefix, tools, paths, k, m, depth + 1),
    );
    k = m;
  }
  return {
    type: curr.type,
    name: curr.name,
    ...(curr.description !== undefined
      ? { description: curr.description }
      : {}),
    tools: childTools,
  };
}

function encodeResponsesGroupedTools(
  tools: readonly Tool[],
  losses: Loss[],
): JsonValue[] {
  const out: JsonValue[] = [];
  const pathCache = new Map<string, ContainerEntry[]>();
  const paths: (readonly ContainerEntry[] | undefined)[] = tools.map((tool) =>
    tool.type === "native" || tool.type === "apply_patch"
      ? undefined
      : parseContainerPath(tool, pathCache),
  );
  let i = 0;
  while (i < tools.length) {
    const tool = tools[i]!;
    if (tool.type === "native") {
      if (tool.source === "openai") {
        out.push(parseJson(tool.definition));
      } else {
        losses.push({
          path: `tools[${i}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: `native tool "${tool.name}" from "${tool.source}" cannot be represented by the target protocol`,
        });
      }
      i++;
      continue;
    }

    if (tool.type === "apply_patch") {
      out.push({ type: "apply_patch" });
      i++;
      continue;
    }

    const containerPath = paths[i];
    const dotIdx = tool.name ? tool.name.indexOf(".") : -1;
    if (containerPath && containerPath.length > 0) {
      const root = containerPath[0]!;
      let j = i;
      while (j < tools.length) {
        const nextTool = tools[j]!;
        if (nextTool.type === "native" || nextTool.type === "apply_patch")
          break;
        const nextPath = paths[j];
        if (
          !nextPath ||
          nextPath.length === 0 ||
          !sameContainerEntry(nextPath[0]!, root)
        )
          break;
        j++;
      }
      out.push(
        buildNestedContainer(
          containerPath,
          containerPrefix(containerPath, 0),
          tools,
          paths,
          i,
          j,
          0,
        ),
      );
      i = j;
      continue;
    } else if (dotIdx > 0 && tool.name) {
      const prefix = tool.name.slice(0, dotIdx);
      let j = i;
      while (j < tools.length) {
        const nextTool = tools[j]!;
        if (nextTool.type === "native" || nextTool.type === "apply_patch")
          break;
        if (!nextTool.name || !nextTool.name.startsWith(prefix + ".")) break;
        j++;
      }
      out.push(
        buildNestedContainer(
          [{ type: "namespace", name: prefix }],
          prefix + ".",
          tools,
          paths,
          i,
          j,
          0,
        ),
      );
      i = j;
      continue;
    }

    const hasDefer = tool.native?.some(
      (ann) => ann.kind === "defer_loading" && ann.value === "true",
    );
    if (tool.type === "custom") {
      out.push({
        type: "custom",
        name: tool.name,
        ...(tool.description !== undefined
          ? { description: tool.description }
          : {}),
        ...(tool.format !== undefined
          ? { format: encodeCustomToolFormat(tool.format) }
          : {}),
        ...(hasDefer ? { defer_loading: true } : {}),
      });
    } else {
      out.push({
        type: "function",
        name: tool.name,
        ...(tool.description !== undefined
          ? { description: tool.description }
          : {}),
        parameters: (tool as any).input_schema as JsonObject,
        ...((tool as any).strict === undefined
          ? {}
          : { strict: (tool as any).strict }),
        ...(hasDefer ? { defer_loading: true } : {}),
      });
    }
    i++;
  }
  return out;
}

function getSystemBreakpoint(block: {
  native?: readonly NativeAnnotation[];
}): JsonValue | undefined {
  for (const ann of block.native ?? []) {
    if (ann.source === "openai" && ann.kind === "prompt_cache_breakpoint") {
      return parseJson(ann.value);
    }
  }
  return undefined;
}

function encodeSystemPlan(system: Request["system"]): {
  instructions?: string;
  items: JsonObject[];
} {
  if (system === undefined || system.length === 0) return { items: [] };
  const hasDeveloper = system.some((block) => block.role === "developer");
  const hasBreakpoint = system.some(
    (block) => getSystemBreakpoint(block) !== undefined,
  );
  if (hasBreakpoint) {
    // Breakpoints cannot survive the instructions string; render every block
    // as its own input item (spec/15 §3.7 shorthand protection).
    return {
      items: system.map((block) => {
        const pcb = getSystemBreakpoint(block);
        return {
          role: block.role === "developer" ? "developer" : "system",
          content:
            pcb !== undefined
              ? [
                  {
                    type: "input_text",
                    text: block.text,
                    prompt_cache_breakpoint: pcb,
                  },
                ]
              : block.text,
        };
      }),
    };
  }
  if (!hasDeveloper)
    return {
      instructions: system.map((block) => block.text).join(""),
      items: [],
    };
  let index = 0;
  let instructions: string | undefined;
  if (system[0]!.role !== "developer") {
    const text: string[] = [];
    while (index < system.length && system[index]!.role !== "developer") {
      text.push(system[index]!.text);
      index += 1;
    }
    instructions = text.join("");
  }
  const items: JsonObject[] = [];
  while (index < system.length) {
    const block = system[index]!;
    items.push({
      role: block.role === "developer" ? "developer" : "system",
      content: block.text,
    });
    index += 1;
  }
  return instructions === undefined ? { items } : { instructions, items };
}

function loss(
  path: string,
  field: string,
  reason: LossReason,
  detail?: string,
): Loss {
  return { path, field, reason, ...(detail === undefined ? {} : { detail }) };
}
function optionalArray(
  value: JsonValue | undefined,
  name: string,
): readonly JsonValue[] {
  return value === undefined || value === null ? [] : array(value, name);
}
function array(
  value: JsonValue | undefined,
  name: string,
): readonly JsonValue[] {
  if (!isJsonArray(value)) fail(`${name} must be an array`);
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
    fail(`${name} must be an object`);
  return value;
}
function objectOrThrow(value: JsonValue, name: string): JsonObject {
  return object(value, name);
}
function compactionFields(
  item: JsonObject,
  path: string,
): { encrypted_content: string; id?: string; created_by?: string } {
  const encrypted = nonEmptyString(
    item.encrypted_content,
    `${path}.encrypted_content`,
  );
  const id =
    item.id === undefined ? undefined : nonEmptyString(item.id, `${path}.id`);
  const createdBy =
    item.created_by === undefined
      ? undefined
      : nonEmptyString(item.created_by, `${path}.created_by`);
  return {
    encrypted_content: encrypted,
    ...(id === undefined ? {} : { id }),
    ...(createdBy === undefined ? {} : { created_by: createdBy }),
  };
}

function appendCompactionItems(
  items: JsonValue[],
  request: Request,
  after: number,
): void {
  for (const item of request.compaction_items ?? []) {
    if (item.after_message !== after) continue;
    if (item.encrypted_content === "")
      fail("responses: compaction item encrypted_content is required");
    items.push({
      type: "compaction",
      ...(item.id === undefined || item.id === "" ? {} : { id: item.id }),
      encrypted_content: item.encrypted_content,
      ...(item.created_by === undefined || item.created_by === ""
        ? {}
        : { created_by: item.created_by }),
    });
  }
}

function string(value: JsonValue | undefined, name: string): string {
  if (typeof value !== "string") fail(`${name} must be a string`);
  return value;
}
function number(value: JsonValue | undefined, name: string): number {
  if (!isJsonNumber(value)) fail(`${name} must be a number`);
  const result = Number(value.token);
  if (!Number.isFinite(result)) fail(`${name} must be finite`);
  return result;
}
function whole(value: JsonValue | undefined, name: string): bigint {
  if (!isJsonNumber(value) || !value.isInteger)
    fail(`${name} must be an integer`);
  return BigInt(value.token);
}
function fail(message: string): never {
  throw new OxaError("type-violation", `responses: ${message}`);
}
function validatePromptCacheOptionsFields(
  value: JsonObject,
  name: string,
): void {
  const mode = value.mode;
  if (mode !== undefined) {
    if (typeof mode !== "string") fail(`${name}.mode must be a string`);
    if (mode !== "implicit" && mode !== "explicit")
      fail(`${name}.mode must be 'implicit' or 'explicit'`);
  }
  const ttl = value.ttl;
  if (ttl !== undefined) {
    if (typeof ttl !== "string") fail(`${name}.ttl must be a string`);
    if (ttl !== "30m") fail(`${name}.ttl must be '30m'`);
  }
}
function validatePromptCacheBreakpointFields(
  value: JsonObject,
  name: string,
): void {
  const mode = value.mode;
  if (mode !== undefined) {
    if (typeof mode !== "string") fail(`${name}.mode must be a string`);
    if (mode !== "explicit") fail(`${name}.mode must be 'explicit'`);
  }
  const ttl = value.ttl;
  if (ttl !== undefined) {
    if (typeof ttl !== "string") fail(`${name}.ttl must be a string`);
    if (ttl !== "30m" && ttl !== "12h")
      fail(`${name}.ttl must be '30m' or '12h'`);
  }
}

function boolean(value: JsonValue | undefined, name: string): boolean {
  if (typeof value !== "boolean") fail(`${name} must be a boolean`);
  return value;
}

function nonEmptyString(value: JsonValue | undefined, name: string): string {
  const text = string(value, name);
  if (text.length === 0) fail(`${name} must not be empty`);
  return text;
}

function decodeTextFormat(
  value: JsonValue | undefined,
  losses: Loss[],
): ResponseFormat | undefined {
  if (value === undefined || value === null) return undefined;
  const wire = object(value, "text.format");
  const type = string(wire.type, "text.format.type");
  switch (type) {
    case "text":
      return { type: "text" };
    case "json_object":
      return { type: "json_object" };
    case "json_schema": {
      const name = nonEmptyString(wire.name, "text.format.name");
      const schema = object(wire.schema, "text.format.schema");
      const description =
        wire.description === undefined
          ? undefined
          : string(wire.description, "text.format.description");
      const strict =
        wire.strict === undefined
          ? undefined
          : boolean(wire.strict, "text.format.strict");
      return {
        type: "json_schema",
        name,
        ...(description === undefined ? {} : { description }),
        schema,
        ...(strict === undefined ? {} : { strict }),
      };
    }
    default:
      losses.push(loss("text.format.type", "type", "unmapped-value"));
      return undefined;
  }
}

function encodeTextFormat(format: ResponseFormat): JsonObject {
  switch (format.type) {
    case "text":
      return { type: "text" };
    case "json_object":
      return { type: "json_object" };
    case "json_schema":
      assertSourceMatches(format.schema);
      return {
        type: "json_schema",
        name: format.name!,
        ...(format.description === undefined
          ? {}
          : { description: format.description }),
        schema: format.schema,
        ...(format.strict === undefined ? {} : { strict: format.strict }),
      };
  }
}

class ReasoningBuilder {
  readonly items: { summary: string[]; content: string[]; cipher?: string }[] =
    [];
  #cur: { summary: string[]; content: string[]; cipher?: string } | undefined;

  addThinking(
    text: string,
    kind?: import("../../ir/index.js").ThinkingKind,
  ): void {
    if (this.#cur !== undefined && this.#cur.cipher !== undefined) {
      this.#cur = undefined;
    }
    if (this.#cur === undefined) {
      const item = { summary: [], content: [] };
      this.items.push(item);
      this.#cur = item;
    }
    if (kind === "reasoning_text") this.#cur.content.push(text);
    else this.#cur.summary.push(text);
  }

  addCipher(cipher: string): void {
    if (this.#cur !== undefined && this.#cur.cipher !== undefined) {
      this.#cur = undefined;
    }
    if (this.#cur === undefined) {
      const item = { summary: [], content: [] };
      this.items.push(item);
      this.#cur = item;
    }
    this.#cur.cipher = cipher;
    this.#cur = undefined;
  }
}

const AUDIO_LOSS_DETAIL =
  "audio input has no representation on the target face";

function audioLoss(path: string): Loss {
  return {
    path,
    field: "type",
    reason: "unsupported-semantic",
    detail: AUDIO_LOSS_DETAIL,
  };
}

function decodeResponsesAudio(
  part: JsonObject,
  path: string,
): {
  readonly block?: Extract<Block, { type: "audio" }>;
  readonly loss?: Loss;
} {
  const hasNested = part.input_audio !== undefined;
  const hasURL = part.audio_url !== undefined;
  const hasFile = part.file_id !== undefined;
  const sourceCount =
    (hasNested ? 1 : 0) + (hasURL ? 1 : 0) + (hasFile ? 1 : 0);
  if (sourceCount !== 1)
    throw new OxaError(
      "type-violation",
      `responses: ${path}: input_audio requires exactly one source`,
    );
  if (hasNested) {
    const nested = object(part.input_audio, `${path}.input_audio`);
    const data = string(nested.data, `${path}.input_audio.data`);
    const format = string(nested.format, `${path}.input_audio.format`);
    if (data.length === 0 || format.length === 0)
      throw new OxaError(
        "type-violation",
        `responses: ${path}: input_audio requires data and format`,
      );
    let media: string;
    switch (format) {
      case "wav":
        media = "audio/wav";
        break;
      case "mp3":
        media = "audio/mpeg";
        break;
      default:
        return { loss: audioLoss(path) };
    }
    return {
      block: {
        type: "audio",
        source: { type: "inline", media_type: media, data },
      },
    };
  }
  if (hasFile) {
    const id = nonEmptyString(
      string(part.file_id, `${path}.file_id`),
      `${path}.file_id`,
    );
    return {
      block: {
        type: "audio",
        source: {
          type: "reference",
          provider: "openai",
          reference_type: "file_id",
          value: id,
        },
      },
    };
  }
  const raw = string(part.audio_url, `${path}.audio_url`);
  const comma = raw.indexOf(",");
  const header = comma < 0 ? "" : raw.slice(5, comma);
  const marker = ";base64";
  if (
    raw.slice(0, 5).toLowerCase() !== "data:" ||
    comma < 0 ||
    header.length <= marker.length ||
    header.slice(-marker.length).toLowerCase() !== marker
  )
    return { loss: audioLoss(path) };
  let media: string;
  try {
    media = decodeURIComponent(header.slice(0, -marker.length));
  } catch {
    return { loss: audioLoss(path) };
  }
  const data = raw.slice(comma + 1);
  if (
    media.length <= 6 ||
    media.slice(0, 6).toLowerCase() !== "audio/" ||
    data.length === 0
  )
    return { loss: audioLoss(path) };
  return {
    block: {
      type: "audio",
      source: { type: "inline", media_type: media, data },
    },
  };
}

function escapeMimeToken(value: string, extra: string): string {
  let encoded = encodeURIComponent(value);
  for (const [code, char] of [
    ["%2F", "/"],
    ["%3D", "="],
  ] as const)
    if (extra.includes(char)) encoded = encoded.replaceAll(code, char);
  return encoded;
}

function splitMimeParameters(mime: string): string[] {
  const segments: string[] = [];
  let start = 0;
  let inQuotes = false;
  let escaped = false;
  for (let i = 0; i < mime.length; i++) {
    const char = mime[i]!;
    if (inQuotes) {
      if (escaped) escaped = false;
      else if (char === "\\") escaped = true;
      else if (char === '"') inQuotes = false;
      continue;
    }
    if (char === '"') inQuotes = true;
    else if (char === ";") {
      segments.push(mime.slice(start, i));
      start = i + 1;
    }
  }
  segments.push(mime.slice(start));
  return segments;
}

/** Remove ASCII whitespace used as padding around MIME separators (spec/19). */
function trimMimeSpace(value: string): string {
  return value.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, "");
}

function escapeAudioMime(mime: string): string {
  const [type, ...parameters] = splitMimeParameters(mime);
  const encoded = [escapeMimeToken(trimMimeSpace(type ?? ""), "/")];
  for (const parameter of parameters) {
    const separator = parameter.indexOf("=");
    if (separator < 0)
      encoded.push(escapeMimeToken(trimMimeSpace(parameter), ""));
    else
      encoded.push(
        `${escapeMimeToken(trimMimeSpace(parameter.slice(0, separator)), "")}=${escapeMimeToken(trimMimeSpace(parameter.slice(separator + 1)), "/=")}`,
      );
  }
  return encoded.join(";");
}

function inlineAudioNestedFormat(mediaType: string): "wav" | "mp3" | undefined {
  switch (mediaType.toLowerCase()) {
    case "audio/wav":
    case "audio/x-wav":
    case "audio/wave":
    case "audio/vnd.wave":
      return "wav";
    case "audio/mpeg":
    case "audio/mp3":
      return "mp3";
    default:
      return undefined;
  }
}

function encodeResponsesAudio(
  block: Extract<Block, { type: "audio" }>,
  path: string,
  losses: Loss[],
  officialAudioOutput: boolean,
): JsonValue | undefined {
  if (block.source.type === "inline") {
    const format = officialAudioOutput
      ? inlineAudioNestedFormat(block.source.media_type)
      : undefined;
    if (format !== undefined)
      return {
        type: "input_audio",
        input_audio: { data: block.source.data, format },
      };
    const media = escapeAudioMime(block.source.media_type);
    return {
      type: "input_audio",
      audio_url: `data:${media};base64,${block.source.data}`,
    };
  }
  if (
    block.source.provider === "openai" &&
    block.source.reference_type === "file_id"
  ) {
    if (block.source.media_type !== undefined)
      losses.push({
        path,
        field: "media_type",
        reason: "unmapped-field",
        detail: "OpenAI audio file references carry no media_type",
      });
    return { type: "input_audio", file_id: block.source.value };
  }
  losses.push({
    path,
    field: "type",
    reason: "unsupported-semantic",
    detail: AUDIO_LOSS_DETAIL,
  });
  return undefined;
}

function decodeFunctionOutput(
  value: JsonValue | undefined,
  path: string,
  losses: Loss[],
): Block[] {
  if (typeof value === "string") return [{ type: "text", text: value }];
  const parts = array(value, path);
  const blocks: Block[] = [];
  for (let index = 0; index < parts.length; index += 1) {
    const part = object(parts[index], `${path}[${index}]`);
    if (part.type === "input_text") {
      blocks.push({
        type: "text",
        text: string(part.text, `${path}[${index}].text`),
      });
      continue;
    }
    if (part.type === "input_audio") {
      const audio = decodeResponsesAudio(part, `${path}[${index}]`);
      if (audio.loss !== undefined) losses.push(audio.loss);
      else blocks.push(audio.block!);
      continue;
    }
    losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
  }
  return blocks;
}
