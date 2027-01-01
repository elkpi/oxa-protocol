import { OxaError } from "../../error.js";
import { derivedUsageTotal } from "../../ir/usage.js";
import {
  assertSourceMatches,
  fromValue,
  integer,
  isJsonArray,
  isJsonNumber,
  jsonText,
  parseJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import type {
  ConversionResult,
  Loss,
  LossReason,
  StrictConversionResult,
} from "../../loss.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";
import {
  classifyToolCalls,
  isSignatureOrigin,
  planStrictRequest,
  requestSchemaSites,
  requestSignatureGate,
  requestSignatureRef,
  responseSignatureBindings,
  SCHEMA_HOST_OPENAI_STRICT,
  SCHEMA_TARGET_JSON_SCHEMA,
  terminalNotEncodableLoss,
  validateTerminal,
  validateWebCitations,
} from "../../ir/index.js";
import {
  collectOmittedNativeRequestLosses,
  RESUMPTION_LOSS_DETAIL,
} from "../../ir/native.js";
import {
  parseUsageInteger,
  validateRequest,
  hasRunningToolResults,
  ENCRYPTED_CONTENT_LOSS_DETAIL,
  STREAM_OPTIONS_LOSS_DETAIL,
  PROMPT_CACHE_KEY_LOSS_DETAIL,
  PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
  PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL,
  COMPACTION_ITEM_LOSS_DETAIL,
  WEB_SEARCH_HISTORY_LOSS_DETAIL,
  NATIVE_KIND_PROMPT_CACHE_OPTIONS,
  NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
  type ConversionResultWithSignatureBindings,
  type NativeAnnotation,
  phaseOmissions,
  thinkingKindOmissions,
  cacheWriteDetailsOmissions,
  validateBlockStandardFields,
  validateUsage,
  type SignatureBinding,
  type SignatureGate,
  type SignatureOrigin,
} from "../../ir/index.js";
import {
  auditWire,
  droppedUnits,
  mergeWireLosses,
} from "../../json/wire-audit.js";
import { stringMetadata } from "../../json/metadata.js";
import { CHAT_REQUEST, CHAT_RESPONSE } from "./audit.js";
import type {
  Block,
  CustomToolResultBlock,
  CustomToolUseBlock,
  ImageBlock,
  Message,
  ReasoningEffort,
  Request,
  Response,
  ResponseFormat,
  Terminal,
  TextBlock,
  Tool,
  ToolChoice,
  ToolResultBlock,
  WebCitation,
} from "../../ir/index.js";

export interface NonstreamOptions {
  readonly modelMapper?: ModelMapper;
  /** N-CC-18: opts encode into rendering tool signatures as
   * extra_content.google.thought_signature; default off (standard Chat
   * targets never receive the non-standard field). */
  readonly geminiCompatOutput?: boolean;
  /** Names an anonymous json_schema response format. Only the strict-schema
   * entry point reads it (spec/24 N-SC-17). */
  readonly schemaFallbackName?: string;
  /** Enables the host keyword-subset check of spec/24 N-SC-18 (Table O on
   * strict-flagged sites). Off by default. */
  readonly hostSchemaValidation?: boolean;
  /** Declares the protocol of the compatibility channel's tool signatures. */
  readonly expectedSignatureOrigin?: SignatureOrigin;
}

export interface ChatCompletionsEncodeOptions extends NonstreamOptions {
  /** Selects checked request encoding with these request-position bindings. */
  readonly signatureBindings?: readonly SignatureBinding[];
}

import { classifyExtraContentValue } from "./extra-content.js";

const AUDIO_LOSS_DETAIL =
  "audio input has no representation on the target face";

export function decodeRequest(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Request> {
  const result = decodeRequestObject(wire, options);
  const audit = auditWire(
    wire,
    CHAT_REQUEST,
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
  for (const field of ["functions", "function_call"])
    if (wire[field] !== undefined)
      losses.push(loss(field, field, "unmapped-field"));

  const tools = optionalArray(wire.tools, "tools").flatMap<Tool>(
    (value, index) => {
      const tool = object(value, `tools[${index}]`);
      if (tool.type === "custom") {
        const c = object(tool.custom, `tools[${index}].custom`);
        const fmt =
          c.format !== undefined
            ? object(c.format, `tools[${index}].custom.format`)
            : undefined;
        let format:
          | {
              readonly type: "grammar";
              readonly syntax: "lark" | "regex";
              readonly definition: string;
            }
          | { readonly type: "text" }
          | undefined;
        if (fmt !== undefined) {
          if (fmt.type === "grammar") {
            if (fmt.syntax === "lark" || fmt.syntax === "regex") {
              format = {
                type: "grammar",
                syntax: fmt.syntax,
                definition: string(
                  fmt.definition,
                  `tools[${index}].custom.format.definition`,
                ),
              };
            } else {
              losses.push(
                loss(
                  `tools[${index}].custom.format`,
                  "syntax",
                  "unsupported-semantic",
                ),
              );
            }
          } else if (fmt.type === "text") {
            format = { type: "text" };
          } else {
            losses.push(
              loss(
                `tools[${index}].custom.format`,
                "type",
                "unsupported-semantic",
              ),
            );
          }
        }
        return [
          {
            type: "custom" as const,
            name: string(c.name, `tools[${index}].custom.name`),
            ...(c.description === undefined
              ? {}
              : {
                  description: string(
                    c.description,
                    `tools[${index}].custom.description`,
                  ),
                }),
            ...(format === undefined ? {} : { format }),
          },
        ];
      }
      if (tool.type !== "function") {
        losses.push(loss(`tools[${index}]`, "type", "unsupported-semantic"));
        return [];
      }
      const fn = object(tool.function, `tools[${index}].function`);
      return [
        {
          name: string(fn.name, `tools[${index}].function.name`),
          ...(fn.description === undefined
            ? {}
            : {
                description: string(
                  fn.description,
                  `tools[${index}].function.description`,
                ),
              }),
          input_schema: object(
            fn.parameters,
            `tools[${index}].function.parameters`,
          ),
          ...(fn.strict === undefined || fn.strict === null
            ? {}
            : {
                strict: boolean(fn.strict, `tools[${index}].function.strict`),
              }),
        },
      ];
    },
  );
  let toolChoice = decodeToolChoice(wire.tool_choice, losses);
  if (wire.parallel_tool_calls !== undefined) {
    if (typeof wire.parallel_tool_calls !== "boolean") {
      throw new TypeError(
        "chatcompletions: parallel_tool_calls must be a boolean",
      );
    }
    const dp = !wire.parallel_tool_calls;
    if (!toolChoice) {
      toolChoice = { mode: "auto", disable_parallel: dp };
    } else {
      toolChoice = { ...toolChoice, disable_parallel: dp };
    }
  }
  const messages: Message[] = [];
  const system: Request["system"] extends readonly (infer T)[] | undefined
    ? T[]
    : never = [];
  const nativeMessages = array(wire.messages, "messages");
  const customCallIds = new Set<string>();
  for (let i = 0; i < nativeMessages.length; i += 1) {
    const msg = object(nativeMessages[i], `messages[${i}]`);
    if (msg.role === "assistant" && Array.isArray(msg.tool_calls)) {
      for (const call of msg.tool_calls) {
        if (
          typeof call === "object" &&
          call !== null &&
          (call as any).type === "custom"
        ) {
          customCallIds.add(String((call as any).id));
        }
      }
    }
  }
  for (let index = 0; index < nativeMessages.length; index += 1) {
    const message = object(nativeMessages[index], `messages[${index}]`);
    const role = string(message.role, `messages[${index}].role`);
    if (role === "tool") {
      const content: Block[] = [];
      while (index < nativeMessages.length) {
        const item = object(nativeMessages[index], `messages[${index}]`);
        if (item.role !== "tool") break;
        const decoded = decodeContent(
          item.content,
          `messages[${index}].content`,
          losses,
          false,
        );
        const toolCallId = string(
          item.tool_call_id,
          `messages[${index}].tool_call_id`,
        );
        if (customCallIds.has(toolCallId)) {
          content.push({
            type: "custom_tool_result",
            tool_use_id: toolCallId,
            output:
              typeof item.content === "string"
                ? item.content
                : decoded.filter(
                    (b): b is TextBlock | ImageBlock =>
                      b.type === "text" || b.type === "image",
                  ),
          });
        } else {
          content.push({
            type: "tool_result",
            tool_use_id: toolCallId,
            content: decoded,
          });
        }
        if (item.function_call !== undefined)
          losses.push(
            loss(
              `messages[${index}].function_call`,
              "function_call",
              "unmapped-field",
            ),
          );
        index += 1;
      }
      index -= 1;
      messages.push({ role: "user", content });
      continue;
    }
    let content = decodeContent(
      message.content,
      `messages[${index}].content`,
      losses,
      role === "user",
    );
    if (role === "system" || role === "developer") {
      for (let blockIndex = 0; blockIndex < content.length; blockIndex += 1) {
        const block = content[blockIndex]!;
        if (block.type === "text")
          system.push(
            role === "developer" ? { ...block, role: "developer" } : block,
          );
        else
          losses.push(
            loss(
              `messages[${index}].content[${blockIndex}]`,
              "content",
              "unsupported-semantic",
            ),
          );
      }
    } else if (role === "user") {
      if (content.length === 0) content = [{ type: "text", text: "" }];
      messages.push({ role, content });
    } else if (role === "assistant") {
      if (
        message.reasoning_content !== undefined &&
        message.reasoning_content !== null
      ) {
        const reasoning = string(
          message.reasoning_content,
          `messages[${index}].reasoning_content`,
        );
        if (reasoning !== "")
          content = [{ type: "thinking", thinking: reasoning }, ...content];
      }
      const calls = decodeToolCalls(
        message.tool_calls,
        `messages[${index}].tool_calls`,
        losses,
      );
      if (message.refusal !== undefined && message.refusal !== null) {
        if (typeof message.refusal !== "string") {
          fail(`messages[${index}].refusal must be a string`);
        }
        if (message.refusal !== "") {
          if (message.content === null) {
            content = content.filter(
              (block) => block.type !== "text" || block.text !== "",
            );
          }
          content.push({ type: "refusal", refusal: message.refusal });
        }
      }
      if (message.content === null && calls.length > 0)
        content = content.filter(
          (block) => block.type !== "text" || block.text !== "",
        );
      content.push(...calls);
      if (content.length === 0) content.push({ type: "text", text: "" });
      messages.push({ role, content });
    } else {
      fail(`messages[${index}]: unknown role ${role}`);
    }
    if (message.function_call !== undefined)
      losses.push(
        loss(
          `messages[${index}].function_call`,
          "function_call",
          "unmapped-field",
        ),
      );
  }
  if (
    wire.max_tokens !== undefined &&
    wire.max_completion_tokens !== undefined
  ) {
    fail(
      "chatcompletions: cannot specify both max_tokens and max_completion_tokens",
    );
  }
  const maxTokens =
    wire.max_tokens !== undefined
      ? whole(wire.max_tokens, "max_tokens")
      : wire.max_completion_tokens !== undefined
        ? whole(wire.max_completion_tokens, "max_completion_tokens")
        : undefined;
  if (
    wire.max_completion_tokens !== undefined &&
    maxTokens !== undefined &&
    maxTokens <= 0n
  ) {
    fail("max_completion_tokens must be a positive integer");
  }

  const native: NativeAnnotation[] = [];
  if (wire.max_completion_tokens !== undefined) {
    native.push({
      source: "openai",
      kind: "max_completion_tokens",
      value: "true",
    });
  }
  if (wire.store !== undefined) {
    if (wire.store !== null && typeof wire.store !== "boolean") {
      fail("store must be a boolean or null");
    }
    native.push({
      source: "openai",
      kind: "store",
      value: wire.store === null ? "null" : wire.store ? "true" : "false",
    });
  }
  if (wire.stream !== undefined) {
    if (wire.stream !== null && typeof wire.stream !== "boolean") {
      fail("stream must be a boolean or null");
    }
    native.push({
      source: "openai",
      kind: "stream",
      value: wire.stream === null ? "null" : wire.stream ? "true" : "false",
    });
  }
  if (wire.stream_options !== undefined) {
    if (wire.stream_options !== null) {
      if (
        typeof wire.stream_options !== "object" ||
        Array.isArray(wire.stream_options)
      ) {
        fail("stream_options must be an object or null");
      }
      const so = wire.stream_options as Record<string, unknown>;
      if (
        so.include_usage !== undefined &&
        typeof so.include_usage !== "boolean"
      ) {
        fail("stream_options.include_usage must be a boolean");
      }
      if (
        so.include_obfuscation !== undefined &&
        typeof so.include_obfuscation !== "boolean"
      ) {
        fail("stream_options.include_obfuscation must be a boolean");
      }
      const cleanSo: Record<string, boolean> = {};
      if (typeof so.include_obfuscation === "boolean")
        cleanSo.include_obfuscation = so.include_obfuscation;
      if (typeof so.include_usage === "boolean")
        cleanSo.include_usage = so.include_usage;
      native.push({
        source: "openai",
        kind: "stream_options",
        value: JSON.stringify(cleanSo),
        ...(cleanSo.include_usage === true
          ? {
              omission: {
                field: "stream_options",
                reason: "degraded",
                detail: STREAM_OPTIONS_LOSS_DETAIL,
              },
            }
          : {}),
      });
    } else {
      native.push({
        source: "openai",
        kind: "stream_options",
        value: "null",
      });
    }
  }
  if (wire.prompt_cache_key !== undefined) {
    if (typeof wire.prompt_cache_key !== "string") {
      fail("chatcompletions: prompt_cache_key must be a string");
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
      fail("chatcompletions: prompt_cache_options must be an object or null");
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

  const responseFormat = decodeResponseFormat(wire.response_format, losses);
  const params = {
    ...(wire.temperature === undefined
      ? {}
      : { temperature: number(wire.temperature, "temperature") }),
    ...(wire.top_p === undefined ? {} : { top_p: number(wire.top_p, "top_p") }),
    ...(maxTokens === undefined ? {} : { max_tokens: maxTokens }),
    ...(wire.stop === undefined
      ? {}
      : { stop_sequences: strings(wire.stop, "stop") }),
    ...decodeReasoningEffort(wire.reasoning_effort, losses),
    ...decodeVerbosity(wire.verbosity, "verbosity", losses),
    ...(responseFormat === undefined
      ? {}
      : { response_format: responseFormat }),
    ...(wire.logprobs === undefined
      ? {}
      : { logprobs: wire.logprobs === true }),
    ...(wire.top_logprobs === undefined
      ? {}
      : { top_logprobs: whole(wire.top_logprobs, "top_logprobs") }),
  };
  const request: Request = {
    model: mapModel(options.modelMapper, string(wire.model, "model")),
    ...(system.length === 0 ? {} : { system }),
    messages,
    ...(tools.length === 0 ? {} : { tools }),
    ...(toolChoice === undefined ? {} : { tool_choice: toolChoice }),
    ...(Object.keys(params).length === 0 ? {} : { params }),
    ...(native.length === 0 ? {} : { native }),
    ...stringMetadata(wire.metadata, "chatcompletions"),
  };
  validateRequest(request);
  return { value: request, losses };
}

export function decodeResponse(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Response> {
  const result = decodeResponseObject(wire, options);
  const audit = auditWire(
    wire,
    CHAT_RESPONSE,
    droppedUnits(result.losses),
    undefined,
    result.losses.length > 0,
  );
  return { value: result.value, losses: mergeWireLosses(result.losses, audit) };
}

export function decodeResponseJSON(
  raw: string,
  options: NonstreamOptions = {},
): ConversionResult<Response> {
  return decodeResponse(objectOrThrow(parseJson(raw), "response"), options);
}

/** Explicit Chat Completions decode entry returning signature bindings only
 * for a valid declared compatibility-channel origin. */
export function decodeResponseWithSignatureBindings(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResultWithSignatureBindings<Response> {
  const result = decodeResponse(wire, options);
  const origin = options.expectedSignatureOrigin;
  return {
    ...result,
    bindings:
      origin !== undefined && isSignatureOrigin(origin)
        ? responseSignatureBindings(result.value, origin)
        : [],
  };
}

export function decodeResponseJSONWithSignatureBindings(
  raw: string,
  options: NonstreamOptions = {},
): ConversionResultWithSignatureBindings<Response> {
  return decodeResponseWithSignatureBindings(
    objectOrThrow(parseJson(raw), "response"),
    options,
  );
}

function decodeResponseObject(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Response> {
  const choices = array(wire.choices, "choices");
  if (choices.length === 0) fail("response carries no choices");
  const choice = object(choices[0], "choices[0]");
  const message = object(choice.message, "choices[0].message");
  const losses: Loss[] = [];
  let content = decodeContent(
    message.content,
    "choices[0].message.content",
    losses,
    false,
  );
  if (
    message.reasoning_content !== undefined &&
    message.reasoning_content !== null
  ) {
    const reasoning = string(
      message.reasoning_content,
      "choices[0].message.reasoning_content",
    );
    if (reasoning !== "")
      content = [{ type: "thinking", thinking: reasoning }, ...content];
  }
  const calls = decodeToolCalls(
    message.tool_calls,
    "choices[0].message.tool_calls",
    losses,
  );
  if (message.refusal !== undefined && message.refusal !== null) {
    if (typeof message.refusal !== "string") {
      fail("choices[0].message.refusal must be a string");
    }
    if (message.refusal !== "") {
      if (message.content === null) {
        content = content.filter(
          (block) => block.type !== "text" || block.text !== "",
        );
      }
      content.push({ type: "refusal", refusal: message.refusal });
    }
  }
  if (message.content === null && calls.length > 0)
    content = content.filter(
      (block) => block.type !== "text" || block.text !== "",
    );
  content.push(...calls);
  if (message.function_call !== undefined)
    losses.push(
      loss(
        "choices[0].message.function_call",
        "function_call",
        "unmapped-field",
      ),
    );
  const finish = string(choice.finish_reason, "choices[0].finish_reason");
  let stopReason: Response["stop_reason"];
  switch (finish) {
    case "stop":
      stopReason = "end_turn";
      break;
    case "length":
      stopReason = "max_tokens";
      break;
    case "content_filter":
      stopReason = "refusal";
      break;
    case "tool_calls":
      stopReason = "tool_use";
      break;
    default:
      stopReason = "other";
      losses.push(
        loss("choices[0].finish_reason", "finish_reason", "unmapped-value"),
      );
  }
  const usage =
    wire.usage === undefined || wire.usage === null
      ? { input_tokens: 0n, output_tokens: 0n }
      : (() => {
          const value = object(wire.usage, "usage");
          const parsed = {
            input_tokens: parseUsageInteger(
              whole(value.prompt_tokens, "usage.prompt_tokens"),
              "usage.prompt_tokens",
            ),
            output_tokens: parseUsageInteger(
              whole(value.completion_tokens, "usage.completion_tokens"),
              "usage.completion_tokens",
            ),
            ...decodeUsageDetails(value),
          };
          validateUsage(parsed);
          return parsed;
        })();
  return {
    value: {
      id: string(wire.id, "id"),
      model: mapModel(options.modelMapper, string(wire.model, "model")),
      content,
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
  options: ChatCompletionsEncodeOptions = {},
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
    anonymousNameLossDetail:
      "Chat Completions requires a non-empty schema name",
    ...(options.schemaFallbackName === undefined
      ? {}
      : { schemaFallbackName: options.schemaFallbackName }),
    ...(options.hostSchemaValidation === true
      ? { hostSchema: SCHEMA_HOST_OPENAI_STRICT }
      : {}),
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
  options: ChatCompletionsEncodeOptions = {},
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
  (request.compaction_items ?? []).forEach((_item, i) =>
    losses.push({
      path: `compaction_items[${i}]`,
      field: "type",
      reason: "unsupported-semantic",
      detail: COMPACTION_ITEM_LOSS_DETAIL,
    }),
  );
  (request.tool_change_groups ?? []).forEach((group, i) => {
    if (group.parts.length === 0)
      losses.push({
        path: `tool_change_groups[${i}]`,
        field: "tools",
        reason: "unsupported-semantic",
        detail:
          "empty positional tool group cannot be represented on the target face",
      });
    group.parts.forEach((part, j) =>
      losses.push({
        path: `tool_change_groups[${i}].parts[${j}]`,
        field: part.type === "text" ? "type" : "op",
        reason: "unsupported-semantic",
        detail:
          part.type === "text"
            ? "positional system text has no equivalent on the target face"
            : "positional tool availability change cannot be represented on the target face",
      }),
    );
  });
  const gate = requestSignatureGate(
    request,
    "generate_content",
    "chatcompletions",
    options,
  );
  const messages: JsonValue[] = [];
  if (request.system !== undefined && request.system.length > 0) {
    const hasDeveloper = request.system.some(
      (block) => block.role === "developer",
    );
    const hasBreakpoint = request.system.some(
      (block) => getPromptCacheBreakpoint(block) !== undefined,
    );
    if (hasDeveloper || hasBreakpoint) {
      for (const block of request.system) {
        const role = block.role === "developer" ? "developer" : "system";
        const pcb = getPromptCacheBreakpoint(block);
        if (pcb !== undefined) {
          messages.push({
            role,
            content: [
              {
                type: "text",
                text: block.text,
                prompt_cache_breakpoint: pcb,
              },
            ],
          });
        } else {
          messages.push({ role, content: block.text });
        }
      }
    } else {
      messages.push({
        role: "system",
        content: request.system.map((block) => block.text).join(""),
      });
    }
  }
  for (let index = 0; index < request.messages.length; index += 1) {
    const message = request.messages[index]!;
    if (message.role === "assistant") {
      messages.push(
        encodeAssistant(
          message.content,
          `messages[${index}].content`,
          losses,
          options.geminiCompatOutput === true,
          gate,
          index,
        ),
      );
      continue;
    }
    const normal: Block[] = [];
    const normalPositions: number[] = [];
    const results: {
      readonly block: ToolResultBlock | CustomToolResultBlock;
      readonly index: number;
    }[] = [];
    let firstNormal = -1;
    let lastResult = -1;
    for (
      let blockIndex = 0;
      blockIndex < message.content.length;
      blockIndex += 1
    ) {
      const block = message.content[blockIndex]!;
      if (block.type === "tool_result" || block.type === "custom_tool_result") {
        results.push({ block, index: blockIndex });
        lastResult = blockIndex;
      } else if (block.type === "apply_patch_tool_result") {
        losses.push(
          loss(
            `messages[${index}].content[${blockIndex}]`,
            "type",
            "unsupported-semantic",
          ),
        );
      } else {
        if (firstNormal < 0) firstNormal = blockIndex;
        normal.push(block);
        normalPositions.push(blockIndex);
      }
    }
    if (firstNormal >= 0 && firstNormal < lastResult)
      losses.push(loss(`messages[${index}]`, "ordering", "degraded"));
    for (const result of results) {
      if (result.block.type === "custom_tool_result") {
        messages.push(
          encodeCustomToolResult(
            result.block,
            `messages[${index}].content[${result.index}]`,
            losses,
          ),
        );
        if (result.block.status === "failed")
          losses.push(
            loss(
              `messages[${index}].content[${result.index}].status`,
              "status",
              "unmapped-field",
              "Chat Completions tool messages have no status field",
            ),
          );
      } else {
        messages.push(
          encodeToolResult(
            result.block,
            `messages[${index}].content[${result.index}]`,
            losses,
          ),
        );
      }
    }
    if (normal.length > 0 || results.length === 0)
      messages.push({
        role: "user",
        content: encodeUserContent(
          normal,
          normalPositions,
          `messages[${index}].content`,
          losses,
        ),
      });
  }
  const tools: JsonObject[] =
    request.tools?.flatMap<JsonObject>((tool, index) => {
      if (tool.type === "native") {
        losses.push({
          path: `tools[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: `native tool "${tool.name}" from "${tool.source}" cannot be represented by the target protocol`,
        });
        return [];
      }
      if (tool.type === "custom") {
        return [
          {
            type: "custom",
            custom: {
              name: tool.name,
              ...(tool.description === undefined
                ? {}
                : { description: tool.description }),
              ...(tool.format === undefined
                ? {}
                : {
                    format:
                      tool.format.type === "grammar"
                        ? {
                            type: "grammar",
                            syntax: tool.format.syntax,
                            definition: tool.format.definition,
                          }
                        : { type: "text" },
                  }),
            },
          },
        ];
      }
      if (tool.type === "apply_patch") {
        losses.push(loss(`tools[${index}]`, "type", "unsupported-semantic"));
        return [];
      }
      return [
        {
          type: "function",
          function: {
            name: tool.name,
            ...(tool.description === undefined
              ? {}
              : { description: tool.description }),
            parameters: tool.input_schema,
            ...(tool.strict === undefined ? {} : { strict: tool.strict }),
          },
        },
      ];
    }) ?? [];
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
    !tools.some(
      (t) =>
        (t as any).function?.name === choiceName ||
        (t as any).custom?.name === choiceName,
    );
  const toolChoice =
    request.tool_choice?.mode === "any" &&
    request.tools !== undefined &&
    request.tools.length > 0 &&
    tools.length === 0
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
  const hasMaxCompletionTokens = request.native?.some(
    (n) => n.source === "openai" && n.kind === "max_completion_tokens",
  );
  const storeAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === "store",
  );
  const streamAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === "stream",
  );
  const streamOptionsAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === "stream_options",
  );
  const promptCacheKeyAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === "prompt_cache_key",
  );
  const promptCacheOptionsAnn = request.native?.find(
    (n) => n.source === "openai" && n.kind === NATIVE_KIND_PROMPT_CACHE_OPTIONS,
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
  let streamVal: boolean | null | undefined = undefined;
  if (streamAnn) {
    try {
      const parsed = JSON.parse(streamAnn.value);
      if (typeof parsed === "boolean" || parsed === null) {
        streamVal = parsed;
      }
    } catch {}
  }
  let streamOptionsVal: JsonValue | undefined = undefined;
  if (streamOptionsAnn) {
    try {
      const parsed = JSON.parse(streamOptionsAnn.value);
      if (
        parsed === null ||
        (typeof parsed === "object" && !Array.isArray(parsed))
      ) {
        streamOptionsVal = parsed as JsonValue;
      }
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
  let promptCacheOptionsVal: JsonValue | undefined = undefined;
  if (promptCacheOptionsAnn) {
    try {
      promptCacheOptionsVal = JSON.parse(promptCacheOptionsAnn.value);
    } catch {}
  }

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

  const outValue: JsonObject = {
    model: mapModel(options.modelMapper, request.model),
    messages,
    ...(params?.temperature === undefined
      ? {}
      : { temperature: fromValue(params.temperature) }),
    ...(params?.top_p === undefined ? {} : { top_p: fromValue(params.top_p) }),
    ...(params?.max_tokens === undefined
      ? {}
      : hasMaxCompletionTokens
        ? { max_completion_tokens: integer(params.max_tokens) }
        : { max_tokens: integer(params.max_tokens) }),
    ...(storeVal !== undefined ? { store: storeVal } : {}),
    ...(streamVal !== undefined ? { stream: streamVal } : {}),
    ...(streamOptionsVal !== undefined
      ? { stream_options: streamOptionsVal }
      : {}),
    ...(params?.stop_sequences === undefined ||
    params.stop_sequences.length === 0
      ? {}
      : { stop: [...params.stop_sequences] }),
    ...(params?.reasoning_effort === undefined
      ? {}
      : { reasoning_effort: params.reasoning_effort }),
    ...(params?.verbosity === undefined ? {} : { verbosity: params.verbosity }),
    ...(params?.logprobs === undefined ? {} : { logprobs: params.logprobs }),
    ...(params?.top_logprobs === undefined
      ? {}
      : { top_logprobs: integer(params.top_logprobs) }),
    ...(format === undefined || unnamedSchema
      ? {}
      : { response_format: encodeResponseFormat(format) }),
    ...(tools.length === 0 ? {} : { tools }),
    ...(toolChoice === undefined ? {} : { tool_choice: toolChoice }),
    ...(parallelToolCalls === undefined
      ? {}
      : { parallel_tool_calls: parallelToolCalls }),
    ...(promptCacheKeyVal !== undefined
      ? { prompt_cache_key: promptCacheKeyVal }
      : {}),
    ...(promptCacheOptionsVal !== undefined
      ? { prompt_cache_options: promptCacheOptionsVal }
      : {}),
    ...(request.metadata === undefined ? {} : { metadata: request.metadata }),
  };
  const omissionLosses = collectOmittedNativeRequestLosses(
    request,
    "chatcompletions",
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
  return {
    value: outValue,
    losses,
  };
}

export function encodeResponse(
  response: Response,
  options: NonstreamOptions = {},
): ConversionResult<JsonObject> {
  return encodeResponseInternal(response, [], options);
}

/** Explicit Chat Completions encode entry accepting a non-document WebCitation
 * companion (spec/10 N-CC-19). Default encode reads no companion. */
export function encodeResponseWithCitations(
  response: Response,
  citations: readonly WebCitation[],
  options: NonstreamOptions = {},
): ConversionResult<JsonObject> {
  validateWebCitations(response.content, citations);
  return encodeResponseInternal(response, citations, options);
}

interface WebCitationOffsetRequest {
  readonly annotation: number;
  readonly end: boolean;
  readonly scalar: number;
}

function webCitationAnnotations(
  blocks: readonly Block[],
  citations: readonly WebCitation[],
): JsonValue[] {
  const starts = new Array<number>(citations.length);
  const ends = new Array<number>(citations.length);
  const groups = new Map<number, WebCitationOffsetRequest[]>();
  citations.forEach((citation, annotation) => {
    let requests = groups.get(citation.blockIndex);
    if (requests === undefined) {
      requests = [];
      groups.set(citation.blockIndex, requests);
    }
    requests.push(
      { annotation, end: false, scalar: citation.startIndex },
      { annotation, end: true, scalar: citation.endIndex },
    );
  });
  for (const requests of groups.values())
    requests.sort((a, b) => a.scalar - b.scalar);
  let base = 0;
  blocks.forEach((block, blockIndex) => {
    if (block.type !== "text") return;
    const requests = groups.get(blockIndex);
    let next = 0;
    let scalar = 0;
    let localUnits = 0;
    const resolve = () => {
      if (requests === undefined) return;
      while (next < requests.length && requests[next]!.scalar === scalar) {
        const request = requests[next]!;
        if (request.end) ends[request.annotation] = base + localUnits;
        else starts[request.annotation] = base + localUnits;
        next += 1;
      }
    };
    for (const character of block.text) {
      resolve();
      localUnits += character.codePointAt(0)! > 0xffff ? 2 : 1;
      scalar += 1;
    }
    resolve();
    base += localUnits;
  });
  return citations.map((citation, annotation) => ({
    type: "url_citation",
    url_citation: {
      start_index: integer(BigInt(starts[annotation]!)),
      end_index: integer(BigInt(ends[annotation]!)),
      title: citation.title,
      url: citation.url,
    },
  }));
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
  const message = encodeAssistant(
    response.content,
    "content",
    losses,
    options.geminiCompatOutput === true,
  );
  const encodedMessage =
    citations.length > 0
      ? {
          ...message,
          annotations: webCitationAnnotations(response.content, citations),
        }
      : message;
  let finishReason: string;
  switch (response.stop_reason) {
    case "end_turn":
      finishReason = "stop";
      break;
    case "max_tokens":
      finishReason = "length";
      break;
    case "refusal":
      finishReason = "content_filter";
      break;
    case "tool_use":
      if (
        response.content.some(
          (block) =>
            block.type === "tool_use" || block.type === "custom_tool_use",
        )
      )
        finishReason = "tool_calls";
      else {
        finishReason = "stop";
        losses.push(loss("stop_reason", "stop_reason", "degraded"));
      }
      break;
    case "stop_sequence":
      finishReason = "stop";
      losses.push(loss("", "stop_sequence", "unmapped-value"));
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
      object: "chat.completion",
      created: integer(0n),
      model: mapModel(options.modelMapper, response.model),
      choices: [
        {
          index: integer(0n),
          message: encodedMessage,
          finish_reason: finishReason,
        },
      ],
      usage: {
        prompt_tokens: integer(response.usage.input_tokens),
        completion_tokens: integer(response.usage.output_tokens),
        total_tokens: integer(
          derivedUsageTotal(
            response.usage.input_tokens,
            response.usage.output_tokens,
          ),
        ),
        ...(response.usage.input_tokens_details === undefined
          ? {}
          : {
              prompt_tokens_details: {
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
              },
            }),
        ...(response.usage.output_tokens_details === undefined
          ? {}
          : {
              completion_tokens_details: {
                reasoning_tokens: integer(
                  response.usage.output_tokens_details.reasoning_tokens,
                ),
              },
            }),
      },
    },
    losses: [...losses, ...cacheWriteDetailsOmissions(response.usage)],
  };
}

/** Explicit Chat Completions encode entry reading the non-document terminal
 * companion. Refusal returns no document and one response.status loss. */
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
    case "requires_action": {
      const calls = classifyToolCalls(response.content);
      if (!calls.any)
        throw new OxaError(
          "invalid-input",
          "chatcompletions: requires_action terminal has no tool call block",
        );
      if (!calls.functionLike)
        return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
      return encodeResponse(response, options);
    }
    default:
      return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
  }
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
  const parts = array(value, path);
  const blocks: Block[] = [];
  for (let index = 0; index < parts.length; index += 1) {
    const part = object(parts[index], `${path}[${index}]`);
    const type = string(part.type, `${path}[${index}].type`);
    let pcbAnn: NativeAnnotation | undefined = undefined;
    if (part.prompt_cache_breakpoint !== undefined) {
      if (
        part.prompt_cache_breakpoint === null ||
        typeof part.prompt_cache_breakpoint !== "object" ||
        Array.isArray(part.prompt_cache_breakpoint)
      ) {
        fail(
          `chatcompletions: ${path}[${index}].prompt_cache_breakpoint must be an object`,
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
    if (type === "text")
      blocks.push({
        type: "text",
        text: string(part.text, `${path}[${index}].text`),
        ...(pcbAnn ? { native: [pcbAnn] } : {}),
      });
    else if (type === "image_url") {
      const image = decodeImage(
        object(part.image_url, `${path}[${index}].image_url`),
        `${path}[${index}].image_url`,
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
    } else if (type === "input_audio" && isUser) {
      const audio = object(part.input_audio, `${path}[${index}].input_audio`);
      const data = string(audio.data, `${path}[${index}].input_audio.data`);
      const format = string(
        audio.format,
        `${path}[${index}].input_audio.format`,
      );
      if (data.length === 0 || format.length === 0)
        throw new OxaError(
          "type-violation",
          `chatcompletions: ${path}[${index}].input_audio requires data and format`,
        );
      const mediaType =
        format === "wav"
          ? "audio/wav"
          : format === "mp3"
            ? "audio/mpeg"
            : undefined;
      if (mediaType === undefined) {
        losses.push({
          path: `${path}[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: AUDIO_LOSS_DETAIL,
        });
      } else {
        blocks.push({
          type: "audio",
          source: { type: "inline", media_type: mediaType, data },
        });
      }
    } else if (type === "file") {
      if (!isUser) {
        losses.push({
          path: `${path}[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail:
            'Chat Completions content part type "file" has no IR equivalent',
        });
        continue;
      }
      const fileObj = object(part.file, `${path}[${index}].file`);
      let count = 0;
      if (fileObj.file_id !== undefined && fileObj.file_id !== null) count++;
      if (fileObj.file_data !== undefined && fileObj.file_data !== null)
        count++;
      if (count !== 1) {
        throw new OxaError(
          "type-violation",
          `chatcompletions: ${path}[${index}].file must specify exactly one of file_id or file_data`,
        );
      }
      if (fileObj.filename !== undefined && fileObj.filename !== null) {
        if (typeof fileObj.filename !== "string") {
          throw new OxaError(
            "type-violation",
            `${path}[${index}].file.filename must be a string`,
          );
        }
        losses.push({
          path: `${path}[${index}].file.filename`,
          field: "filename",
          reason: "unmapped-field",
          detail: "Chat Completions file filename has no IR equivalent",
        });
      }
      if (fileObj.file_id !== undefined && fileObj.file_id !== null) {
        const fileId = string(
          fileObj.file_id,
          `${path}[${index}].file.file_id`,
        );
        if (fileId.length === 0)
          throw new OxaError(
            "type-violation",
            `${path}[${index}].file.file_id cannot be empty`,
          );
        blocks.push({
          type: "document",
          file_id: fileId,
          ...(pcbAnn ? { native: [pcbAnn] } : {}),
        });
      } else {
        const fileData = string(
          fileObj.file_data,
          `${path}[${index}].file.file_data`,
        );
        if (fileData.length === 0)
          throw new OxaError(
            "type-violation",
            `${path}[${index}].file.file_data cannot be empty`,
          );
        let dataPayload = fileData;
        let mediaType = "application/pdf";
        if (fileData.startsWith("data:")) {
          const idx = fileData.indexOf(";base64,");
          if (idx === -1) {
            throw new OxaError(
              "type-violation",
              `chatcompletions: ${path}[${index}].file.file_data: malformed data file URL`,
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
    } else
      losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
  }
  return blocks;
}

function decodeToolCalls(
  value: JsonValue | undefined,
  path: string,
  losses: Loss[],
): Block[] {
  if (value === undefined || value === null) return [];
  const calls = array(value, path);
  const blocks: Block[] = [];
  for (let index = 0; index < calls.length; index += 1) {
    const call = object(calls[index], `${path}[${index}]`);
    const type = string(call.type, `${path}[${index}].type`);
    if (type === "custom") {
      if (call.extra_content !== undefined)
        losses.push(
          loss(`${path}[${index}]`, "extra_content", "unmapped-field"),
        );
      const c = object(call.custom, `${path}[${index}].custom`);
      blocks.push({
        type: "custom_tool_use",
        id: string(call.id, `${path}[${index}].id`),
        name: string(c.name, `${path}[${index}].custom.name`),
        input: string(c.input, `${path}[${index}].custom.input`),
      });
      continue;
    }
    if (type !== "function") {
      losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
      continue;
    }
    const fn = object(call.function, `${path}[${index}].function`);
    const { signature, invalid } = classifyExtraContentValue(
      call.extra_content,
    );
    if (invalid)
      losses.push(loss(`${path}[${index}]`, "extra_content", "unmapped-field"));
    blocks.push({
      type: "tool_use",
      id: string(call.id, `${path}[${index}].id`),
      name: string(fn.name, `${path}[${index}].function.name`),
      input: jsonText(
        string(fn.arguments, `${path}[${index}].function.arguments`),
      ),
      ...(signature === undefined ? {} : { signature }),
    });
  }
  return blocks;
}

function encodeUserContent(
  blocks: readonly Block[],
  positions: readonly number[],
  path: string,
  losses: Loss[],
): JsonValue {
  let text = "";
  let hasImage = false;
  const parts: JsonValue[] = [];
  for (let index = 0; index < blocks.length; index += 1) {
    const block = blocks[index]!;
    const originalIndex = positions[index] ?? index;
    if (block.type === "text") {
      text += block.text;
      losses.push(
        ...phaseOmissions(`${path}[${originalIndex}].phase`, block.phase),
      );
      if (block.signature !== undefined)
        losses.push(
          loss(
            `${path}[${originalIndex}].signature`,
            "signature",
            "unmapped-field",
          ),
        );
      const pcb = getPromptCacheBreakpoint(block);
      if (pcb !== undefined) hasImage = true;
      parts.push({
        type: "text",
        text: block.text,
        ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
      });
      if (block.citations && block.citations.length > 0) {
        let hasAnthropic = false;
        let hasOpenAI = false;
        for (const c of block.citations) {
          if (c.source === "openai") hasOpenAI = true;
          else hasAnthropic = true;
        }
        if (hasAnthropic) {
          losses.push({
            path: `${path}[${originalIndex}].citations`,
            field: "citations",
            reason: "unsupported-semantic",
            detail:
              "anthropic text citations; the target face cannot preserve source locations and replay metadata",
          });
        }
        if (hasOpenAI) {
          losses.push({
            path: `${path}[${originalIndex}].citations`,
            field: "citations",
            reason: "unsupported-semantic",
            detail:
              "openai text annotations; the target face cannot preserve source locations and replay metadata",
          });
        }
      }
    } else if (block.type === "compaction") {
      losses.push({
        path: `${path}[${originalIndex}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail:
          "Anthropic compaction block cannot be represented on the target face",
      });
    } else if (block.type === "encrypted_content") {
      losses.push({
        path: `${path}[${originalIndex}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: ENCRYPTED_CONTENT_LOSS_DETAIL,
      });
    } else if (block.type === "tool_reference") {
      losses.push(
        loss(`${path}[${originalIndex}]`, "type", "unsupported-semantic"),
      );
    } else if (
      block.type === "server_tool_use" ||
      block.type === "web_search_tool_result"
    ) {
      losses.push({
        path: `${path}[${originalIndex}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: WEB_SEARCH_HISTORY_LOSS_DETAIL,
      });
    } else if (block.type === "redacted_thinking") {
      losses.push({
        path: `${path}[${originalIndex}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail:
          "anthropic encrypted thinking replay state; the target face cannot preserve this block",
      });
    } else if (block.type === "image") {
      const image = encodeImage(block, `${path}[${originalIndex}]`);
      if (image === undefined)
        losses.push(
          loss(
            `${path}[${originalIndex}]`,
            "media_type",
            "unsupported-semantic",
          ),
        );
      else {
        hasImage = true;
        const pcb = getPromptCacheBreakpoint(block);
        parts.push({
          type: "image_url",
          image_url: image,
          ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
        });
      }
    } else if (block.type === "audio") {
      let format: "wav" | "mp3" | undefined;
      const inlineSource =
        block.source.type === "inline" ? block.source : undefined;
      if (inlineSource !== undefined) {
        const media = inlineSource.media_type.toLowerCase();
        if (
          media === "audio/wav" ||
          media === "audio/x-wav" ||
          media === "audio/wave" ||
          media === "audio/vnd.wave"
        )
          format = "wav";
        else if (media === "audio/mpeg" || media === "audio/mp3")
          format = "mp3";
      }
      if (format === undefined || inlineSource === undefined)
        losses.push({
          path: `${path}[${originalIndex}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: AUDIO_LOSS_DETAIL,
        });
      else {
        hasImage = true;
        parts.push({
          type: "input_audio",
          input_audio: { data: inlineSource.data, format },
        });
      }
    } else if (block.type === "document") {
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
          path: `${path}[${originalIndex}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail:
            sCount > 0
              ? "IR DocumentBlock carries conflicting file sources"
              : "IR DocumentBlock carries no supported file source",
        });
        continue;
      }
      if (sCount === 0) {
        losses.push({
          path: `${path}[${originalIndex}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail: "IR DocumentBlock carries no supported file source",
        });
        continue;
      }
      if (sCount > 1) {
        losses.push({
          path: `${path}[${originalIndex}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail: "IR DocumentBlock carries conflicting file sources",
        });
        continue;
      }
      if (block.url !== undefined && block.url !== "") {
        losses.push({
          path: `${path}[${originalIndex}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail:
            "Chat Completions file content parts do not support url sources; file dropped",
        });
        continue;
      }
      if (
        block.data !== undefined &&
        block.media_type !== undefined &&
        block.media_type !== "application/pdf"
      ) {
        losses.push({
          path: `${path}[${originalIndex}]`,
          field: "content",
          reason: "unsupported-semantic",
          detail:
            "Chat Completions file content parts do not support non-PDF media types; file dropped",
        });
        continue;
      }
      hasImage = true;
      const pcb = getPromptCacheBreakpoint(block);
      if (block.file_id !== undefined && block.file_id !== "") {
        parts.push({
          type: "file",
          file: { file_id: block.file_id },
          ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
        });
      } else {
        parts.push({
          type: "file",
          file: { file_data: block.data! },
          ...(pcb !== undefined ? { prompt_cache_breakpoint: pcb } : {}),
        });
      }
    } else {
      losses.push(
        loss(`${path}[${originalIndex}]`, "content", "unsupported-semantic"),
      );
    }
  }
  return !hasImage ? text : parts;
}

function encodeAssistant(
  blocks: readonly Block[],
  path: string,
  losses: Loss[],
  geminiCompatOutput = false,
  gate?: SignatureGate,
  messageIndex?: number,
): JsonObject {
  let content = "";
  let hasText = false;
  let refusal: string | undefined;
  let reasoning: string | undefined;
  const toolCalls: JsonValue[] = [];
  for (let index = 0; index < blocks.length; index += 1) {
    const block = blocks[index]!;
    if (block.type === "refusal") {
      losses.push(...phaseOmissions(`${path}[${index}].phase`, block.phase));
      if (refusal === undefined) {
        refusal = block.refusal;
        if (block.category) {
          losses.push({
            path: `${path}[${index}].category`,
            field: "category",
            reason: "unsupported-semantic",
            detail:
              "Anthropic refusal category has no Chat Completions equivalent",
          });
        }
      } else {
        losses.push({
          path: `${path}[${index}]`,
          field: "refusal",
          reason: "unsupported-semantic",
          detail:
            "Chat Completions supports only a single refusal; subsequent refusal block dropped",
        });
      }
    } else if (block.type === "text") {
      hasText = true;
      content += block.text;
      losses.push(...phaseOmissions(`${path}[${index}].phase`, block.phase));
      if (block.signature !== undefined)
        losses.push(
          loss(`${path}[${index}].signature`, "signature", "unmapped-field"),
        );
      if (block.citations && block.citations.length > 0) {
        let hasAnthropic = false;
        let hasOpenAI = false;
        for (const c of block.citations) {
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
    } else if (block.type === "encrypted_content") {
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: ENCRYPTED_CONTENT_LOSS_DETAIL,
      });
    } else if (block.type === "tool_reference") {
      losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
    } else if (
      block.type === "server_tool_use" ||
      block.type === "web_search_tool_result"
    ) {
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: WEB_SEARCH_HISTORY_LOSS_DETAIL,
      });
    } else if (block.type === "redacted_thinking") {
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail:
          "anthropic encrypted thinking replay state; the target face cannot preserve this block",
      });
    } else if (block.type === "thinking") {
      reasoning = (reasoning ?? "") + block.thinking;
      losses.push(
        ...thinkingKindOmissions(`${path}[${index}].kind`, block.kind),
      );
      if (block.signature !== undefined)
        losses.push(
          loss(`${path}[${index}].signature`, "signature", "unmapped-field"),
        );
    } else if (block.type === "tool_use") {
      if (block.signature !== undefined && block.signature !== "") {
        if (geminiCompatOutput) {
          if (gate !== undefined && messageIndex !== undefined) {
            const resolved = gate.resolve(
              requestSignatureRef(messageIndex, index),
              block,
              `${path}[${index}]`,
            );
            if (resolved.loss !== undefined) {
              losses.push(resolved.loss);
            } else if (resolved.signature !== "") {
              toolCalls.push({
                id: block.id,
                type: "function",
                function: { name: block.name, arguments: block.input },
                extra_content: {
                  google: { thought_signature: resolved.signature },
                },
              });
              continue;
            }
          } else {
            toolCalls.push({
              id: block.id,
              type: "function",
              function: { name: block.name, arguments: block.input },
              extra_content: {
                google: { thought_signature: block.signature },
              },
            });
            continue;
          }
        } else {
          losses.push(
            loss(`${path}[${index}].signature`, "signature", "unmapped-field"),
          );
        }
      }
      toolCalls.push({
        id: block.id,
        type: "function",
        function: { name: block.name, arguments: block.input },
      });
    } else if (block.type === "web_search_call")
      losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
    else if (block.type === "compaction_item")
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: COMPACTION_ITEM_LOSS_DETAIL,
      });
    else if (block.type === "custom_tool_use") {
      toolCalls.push({
        id: block.id,
        type: "custom",
        custom: {
          name: block.name,
          input: block.input,
        },
      });
    } else if (block.type === "document") {
      losses.push({
        path: `${path}[${index}]`,
        field: "content",
        reason: "unsupported-semantic",
        detail:
          "IR DocumentBlock cannot be rendered in a Chat Completions assistant message",
      });
    } else
      losses.push(loss(`${path}[${index}]`, "content", "unsupported-semantic"));
  }
  return {
    role: "assistant",
    content: !hasText && refusal !== undefined ? null : content,
    ...(refusal === undefined ? {} : { refusal }),
    ...(reasoning === undefined ? {} : { reasoning_content: reasoning }),
    ...(toolCalls.length === 0 ? {} : { tool_calls: toolCalls }),
  };
}

function encodeCustomToolResult(
  result: CustomToolResultBlock,
  path: string,
  losses: Loss[],
): JsonObject {
  let content: JsonValue;
  if (typeof result.output === "string") {
    content = result.output;
  } else {
    const parts: JsonValue[] = [];
    for (let index = 0; index < result.output.length; index += 1) {
      const block = result.output[index]!;
      if (block.type === "text") {
        losses.push(
          ...phaseOmissions(`${path}.output[${index}].phase`, block.phase),
        );
        parts.push({ type: "text", text: block.text });
      } else if (block.type === "image") {
        const image = encodeImage(block, `${path}.output[${index}]`);
        if (image === undefined)
          losses.push(
            loss(
              `${path}.output[${index}]`,
              "media_type",
              "unsupported-semantic",
            ),
          );
        else {
          parts.push({ type: "image_url", image_url: image });
        }
      } else if (block.type === "audio") {
        losses.push({
          path: `${path}.output[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail: AUDIO_LOSS_DETAIL,
        });
      } else {
        losses.push(
          loss(`${path}.output[${index}]`, "content", "unsupported-semantic"),
        );
      }
    }
    content = parts;
  }
  return {
    role: "tool",
    tool_call_id: result.tool_use_id,
    content,
  };
}

function encodeToolResult(
  result: ToolResultBlock,
  path: string,
  losses: Loss[],
): JsonObject {
  let content = "";
  for (let index = 0; index < result.content.length; index += 1) {
    const block = result.content[index]!;
    if (block.type === "text") {
      content += block.text;
      losses.push(
        ...phaseOmissions(`${path}.content[${index}].phase`, block.phase),
      );
      if (block.signature !== undefined)
        losses.push(
          loss(
            `${path}.content[${index}].signature`,
            "signature",
            "unmapped-field",
          ),
        );
    } else if (block.type === "audio")
      losses.push({
        path: `${path}.content[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: AUDIO_LOSS_DETAIL,
      });
    else
      losses.push(
        loss(`${path}.content[${index}]`, "content", "unsupported-semantic"),
      );
  }
  if (result.is_error === true)
    losses.push(loss(`${path}.is_error`, "is_error", "unmapped-field"));
  return {
    role: "tool",
    tool_call_id: result.tool_use_id,
    content,
  };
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
    !isJsonNumber(value) &&
    value.type === "custom" &&
    typeof object(value.custom, "tool_choice.custom").name === "string"
  ) {
    return {
      mode: "tool",
      name: string(
        object(value.custom, "tool_choice.custom").name,
        "tool_choice.custom.name",
      ),
      tool_type: "custom",
    };
  } else if (
    typeof value === "object" &&
    !isJsonArray(value) &&
    !isJsonNumber(value) &&
    value.type === "function" &&
    typeof object(value.function, "tool_choice.function").name === "string"
  )
    return {
      mode: "tool",
      name: string(
        object(value.function, "tool_choice.function").name,
        "tool_choice.function.name",
      ),
    };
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
  if (value.mode === "tool" && value.name !== "") {
    if (value.tool_type === "custom") {
      return { type: "custom", custom: { name: value.name } };
    }
    if (value.tool_type === "apply_patch") {
      losses.push(loss("tool_choice", "tool_choice", "unsupported-semantic"));
      return undefined;
    }
    return { type: "function", function: { name: value.name } };
  }
  losses.push(loss("tool_choice", "tool_choice", "unsupported-semantic"));
  return undefined;
}

function decodeResponseFormat(
  value: JsonValue | undefined,
  losses: Loss[],
): ResponseFormat | undefined {
  if (value === undefined || value === null) return undefined;
  const format = object(value, "response_format");
  const type = string(format.type, "response_format.type");
  switch (type) {
    case "text":
      return { type: "text" };
    case "json_object":
      return { type: "json_object" };
    case "json_schema": {
      const schema = object(format.json_schema, "response_format.json_schema");
      const name = string(schema.name, "response_format.json_schema.name");
      if (!name) fail("response_format.json_schema.name must be non-empty");
      return {
        type: "json_schema",
        name,
        ...(schema.description === undefined
          ? {}
          : {
              description: string(
                schema.description,
                "response_format.json_schema.description",
              ),
            }),
        schema: object(schema.schema, "response_format.json_schema.schema"),
        ...(schema.strict === undefined
          ? {}
          : {
              strict: boolean(
                schema.strict,
                "response_format.json_schema.strict",
              ),
            }),
      };
    }
    default:
      losses.push(loss("response_format.type", "type", "unmapped-value"));
      return undefined;
  }
}

function encodeResponseFormat(format: ResponseFormat): JsonObject {
  switch (format.type) {
    case "text":
      return { type: "text" };
    case "json_object":
      return { type: "json_object" };
    case "json_schema":
      assertSourceMatches(format.schema);
      return {
        type: "json_schema",
        json_schema: {
          name: format.name!,
          ...(format.description === undefined
            ? {}
            : { description: format.description }),
          schema: format.schema,
          ...(format.strict === undefined ? {} : { strict: format.strict }),
        },
      };
  }
}

function decodeReasoningEffort(
  value: JsonValue | undefined,
  losses: Loss[],
): { readonly reasoning_effort?: ReasoningEffort } {
  if (value === undefined || value === null) return {};
  const effort = string(value, "reasoning_effort");
  if (
    effort === "minimal" ||
    effort === "low" ||
    effort === "medium" ||
    effort === "high" ||
    effort === "xhigh" ||
    effort === "max"
  )
    return { reasoning_effort: effort };
  losses.push(loss("reasoning_effort", "reasoning_effort", "unmapped-value"));
  return {};
}

function decodeUsageDetails(usage: JsonObject): {
  readonly input_tokens_details?: {
    readonly cached_tokens: bigint;
    readonly cache_write_tokens?: bigint;
  };
  readonly output_tokens_details?: { readonly reasoning_tokens: bigint };
} {
  const promptDetails = usage.prompt_tokens_details;
  const completionDetails = usage.completion_tokens_details;
  const promptObj =
    promptDetails === undefined || promptDetails === null
      ? undefined
      : object(promptDetails, "usage.prompt_tokens_details");
  return {
    ...(promptObj === undefined
      ? {}
      : {
          input_tokens_details: {
            cached_tokens: parseUsageInteger(
              whole(
                promptObj.cached_tokens,
                "usage.prompt_tokens_details.cached_tokens",
              ),
              "usage.prompt_tokens_details.cached_tokens",
            ),
            ...(promptObj.cache_write_tokens === undefined ||
            promptObj.cache_write_tokens === null
              ? {}
              : {
                  cache_write_tokens: parseUsageInteger(
                    whole(
                      promptObj.cache_write_tokens,
                      "usage.prompt_tokens_details.cache_write_tokens",
                    ),
                    "usage.prompt_tokens_details.cache_write_tokens",
                  ),
                }),
          },
        }),
    ...(completionDetails === undefined || completionDetails === null
      ? {}
      : {
          output_tokens_details: {
            reasoning_tokens: parseUsageInteger(
              whole(
                object(completionDetails, "usage.completion_tokens_details")
                  .reasoning_tokens,
                "usage.completion_tokens_details.reasoning_tokens",
              ),
              "usage.completion_tokens_details.reasoning_tokens",
            ),
          },
        }),
  };
}

function decodeImage(image: JsonObject, path: string): ImageBlock | undefined {
  const url = string(image.url, `${path}.url`);
  if (url.startsWith("https:")) {
    try {
      const parsed = new URL(url);
      if (parsed.protocol === "https:" && parsed.host !== "")
        return { type: "image", url };
    } catch {}
    return undefined;
  }
  if (!url.startsWith("data:")) return undefined;
  const comma = url.indexOf(",");
  if (comma < 0) return undefined;
  const metadata = url.slice(5, comma);
  if (!metadata.endsWith(";base64")) return undefined;
  const mediaType = metadata.slice(0, -7);
  if (!mediaType.toLowerCase().startsWith("image/") || mediaType === "image/")
    return undefined;
  return {
    type: "image",
    media_type: mediaType,
    data: url.slice(comma + 1),
  };
}

function encodeImage(image: ImageBlock, path: string): JsonObject | undefined {
  if (image.data !== undefined && image.url !== undefined) return undefined;
  if (image.data !== undefined) {
    if (
      image.media_type === undefined ||
      !image.media_type.toLowerCase().startsWith("image/") ||
      image.media_type === "image/"
    )
      return undefined;
    return { url: `data:${image.media_type};base64,${image.data}` };
  }
  if (image.url !== undefined) {
    try {
      const url = new URL(image.url);
      if (url.protocol === "https:" && url.host !== "")
        return { url: image.url };
    } catch {}
  }
  return undefined;
}

function decodeVerbosity(
  value: JsonValue | undefined,
  path: string,
  losses: Loss[],
): { verbosity?: "low" | "medium" | "high" } {
  if (value === undefined || value === null) return {};
  const v = string(value, path);
  if (v === "low" || v === "medium" || v === "high") return { verbosity: v };
  losses.push(loss(path, "verbosity", "unmapped-value"));
  return {};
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
function string(value: JsonValue | undefined, name: string): string {
  if (typeof value !== "string") fail(`${name} must be a string`);
  return value;
}
function strings(
  value: JsonValue | undefined,
  name: string,
): readonly string[] {
  if (typeof value === "string") return [value];
  return array(value, name).map((item, index) =>
    string(item, `${name}[${index}]`),
  );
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
function boolean(value: JsonValue | undefined, name: string): boolean {
  if (typeof value !== "boolean") fail(`${name} must be a boolean`);
  return value;
}
function fail(message: string): never {
  throw new OxaError("type-violation", `chatcompletions: ${message}`);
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
