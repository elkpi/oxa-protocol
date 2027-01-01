import { OxaError } from "../../error.js";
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
  withSourceText,
  type JsonObject,
  type JsonText,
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
  SCHEMA_HOST_ANTHROPIC,
  requestSignatureGate,
  requestSignatureRef,
  responseSignatureBindings,
  SCHEMA_TARGET_JSON_SCHEMA,
  terminalNotEncodableLoss,
  validateTerminal,
} from "../../ir/index.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";
import {
  parseUsageInteger,
  validateCitationValue,
  validateRequest,
  phaseOmissions,
  thinkingKindOmissions,
  cacheWriteUsageOmissions,
  validateBlockStandardFields,
  validateUsage,
  ENCRYPTED_CONTENT_LOSS_DETAIL,
  COMPACTION_ITEM_LOSS_DETAIL,
  type ConversionResultWithSignatureBindings,
  type SignatureBinding,
  type SignatureGate,
  type SignatureOrigin,
} from "../../ir/index.js";
import {
  auditWire,
  droppedUnits,
  mergeWireLosses,
} from "../../json/wire-audit.js";
import { ANTHROPIC_REQUEST, ANTHROPIC_RESPONSE } from "./audit.js";
import {
  decodeRequestNative,
  encodeRequestNative,
  getBlockCacheControl,
  attachBlockCacheControl,
  getToolDeferLoading,
  getToolEagerInputStreaming,
  DEFER_LOADING_LOSS_DETAIL,
  NATIVE_KIND_DEFER_LOADING,
  NATIVE_KIND_EAGER_INPUT_STREAMING,
  EAGER_INPUT_STREAMING_LOSS_DETAIL,
} from "./native.js";
import {
  NATIVE_SOURCE_ANTHROPIC,
  DOCUMENT_TITLE_LOSS_DETAIL,
  DOCUMENT_CONTEXT_LOSS_DETAIL,
  DOCUMENT_CITATIONS_LOSS_DETAIL,
  NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
  INCOMPLETE_CONTENT_LOSS_DETAIL,
  RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL,
  breakpointTranslationLosses,
} from "../../ir/native.js";
import type {
  Block,
  CustomToolResultBlock,
  CustomToolUseBlock,
  DocumentBlock,
  ImageBlock,
  Message,
  NativeAnnotation,
  ReasoningEffort,
  Request,
  Response,
  Resumption,
  Terminal,
  TextBlock,
  TextCitation,
  ThinkingBlock,
  RedactedThinkingBlock,
  RefusalBlock,
  ToolReferenceBlock,
  Tool,
  ToolChoice,
  ToolChange,
  ToolChangeGroup,
  ToolChangePart,
} from "../../ir/index.js";

function canonicalizeWebJson(value: JsonValue): JsonValue {
  if (Array.isArray(value)) return value.map(canonicalizeWebJson);
  if (value !== null && typeof value === "object") {
    const sorted: Record<string, JsonValue> = Object.create(null);
    for (const key of Object.keys(value).sort()) {
      sorted[key] = canonicalizeWebJson(
        (value as Record<string, JsonValue>)[key]!,
      );
    }
    return sorted;
  }
  return value;
}

function decodeToolChange(
  block: JsonObject,
  path: string,
  losses: Loss[],
): ToolChange {
  const op =
    block.type === "tool_addition"
      ? "add"
      : block.type === "tool_removal"
        ? "remove"
        : fail(`${path}: invalid tool change type`);
  const target = object(block.tool, `${path}.tool`);
  const kind = string(target.type, `${path}.tool.type`);
  const native = attachBlockCacheControl(block, path, losses);
  const extra = Object.fromEntries(
    Object.entries(block).filter(
      ([key]) => !["type", "tool", "cache_control"].includes(key),
    ),
  ) as JsonObject;
  const common = {
    ...(native ? { native } : {}),
    ...(Object.keys(extra).length ? { extra } : {}),
  };
  if (kind === "tool_definition") {
    if (op !== "add") fail(`${path}: removal cannot contain tool definition`);
    const definition = object(target.definition, `${path}.tool.definition`);
    const decoded = decodeRequestObject(
      {
        model: "m",
        max_tokens: integer(1n),
        messages: [{ role: "user", content: "x" }],
        tools: [definition],
      },
      {},
    );
    losses.push(
      ...decoded.losses.map((item) => ({
        ...item,
        path: `${path}.tool.definition${item.path.replace(/^tools\[0\]/, "")}`,
      })),
    );
    const tool = decoded.value.tools?.[0];
    if (tool === undefined) fail(`${path}: invalid tool definition`);
    const toolExtra = Object.fromEntries(
      Object.entries(target).filter(
        ([key]) => !["type", "definition"].includes(key),
      ),
    ) as JsonObject;
    const definitionExtra = Object.fromEntries(
      Object.entries(definition).filter(
        ([key]) =>
          ![
            "type",
            "name",
            "description",
            "input_schema",
            "strict",
            "cache_control",
            "defer_loading",
            "eager_input_streaming",
          ].includes(key),
      ),
    ) as JsonObject;
    return {
      op,
      tool,
      ...common,
      ...(Object.keys(toolExtra).length ? { tool_extra: toolExtra } : {}),
      ...(tool.type === "native" || !Object.keys(definitionExtra).length
        ? {}
        : { definition_extra: definitionExtra }),
    };
  }
  if (
    kind !== "tool_reference" &&
    kind !== "mcp_tool_reference" &&
    kind !== "mcp_toolset_reference"
  )
    fail(`${path}.tool.type is invalid`);
  const name =
    target.name === undefined
      ? undefined
      : string(target.name, `${path}.tool.name`);
  const server =
    target.server_name === undefined
      ? undefined
      : string(target.server_name, `${path}.tool.server_name`);
  if (
    (kind !== "mcp_toolset_reference" && !name) ||
    (kind !== "tool_reference" && !server) ||
    (kind === "tool_reference" && server !== undefined) ||
    (kind === "mcp_toolset_reference" && name !== undefined)
  )
    fail(`${path}.tool reference is invalid`);
  const refExtra = Object.fromEntries(
    Object.entries(target).filter(
      ([key]) => !["type", "name", "server_name"].includes(key),
    ),
  ) as JsonObject;
  return {
    op,
    ref: {
      type: kind,
      ...(name === undefined ? {} : { name }),
      ...(server === undefined ? {} : { server_name: server }),
      ...(Object.keys(refExtra).length ? { extra: refExtra } : {}),
    },
    ...common,
  };
}

function encodeToolChange(
  change: ToolChange,
  path: string,
  losses: Loss[],
): JsonObject {
  let tool: JsonObject;
  if (change.ref !== undefined) {
    tool = {
      ...change.ref.extra,
      type: change.ref.type,
      ...(change.ref.name === undefined ? {} : { name: change.ref.name }),
      ...(change.ref.server_name === undefined
        ? {}
        : { server_name: change.ref.server_name }),
    };
  } else if (change.op === "add" && change.tool !== undefined) {
    const result = encodeRequest({
      model: "m",
      params: { max_tokens: 1n },
      messages: [{ role: "user", content: [{ type: "text", text: "x" }] }],
      tools: [change.tool],
    });
    losses.push(
      ...result.losses.map((item) => ({
        ...item,
        path: `${path}.tool${item.path.replace(/^tools\[0\]/, "")}`,
      })),
    );
    const definition = object(array(result.value.tools, "tools")[0], "tool");
    tool = {
      ...change.tool_extra,
      type: "tool_definition",
      definition: { ...change.definition_extra, ...definition },
    };
  } else return fail("invalid tool change");
  (change.native ?? []).forEach((ann, index) => {
    if (ann.source === "anthropic" && ann.kind === "cache_control") return;
    losses.push({
      path: `${path}.native[${index}]`,
      field:
        ann.source === "anthropic" || ann.source === "openai"
          ? "kind"
          : "source",
      reason: "unsupported-semantic",
    });
  });
  const cc = change.native?.find(
    (ann) => ann.source === "anthropic" && ann.kind === "cache_control",
  );
  return {
    ...change.extra,
    type: change.op === "add" ? "tool_addition" : "tool_removal",
    tool,
    ...(cc === undefined
      ? {}
      : { cache_control: object(parseJson(cc.value), "cache_control") }),
  };
}

function isCustomToolInputSchema(schema: JsonObject): boolean {
  if (schema.type !== "object") return false;
  const props = schema.properties;
  if (typeof props !== "object" || props === null || Array.isArray(props))
    return false;
  const keys = Object.keys(props);
  if (keys.length !== 1 || keys[0] !== "input") return false;
  const inputProp = (props as Record<string, unknown>).input;
  if (
    typeof inputProp !== "object" ||
    inputProp === null ||
    Array.isArray(inputProp)
  )
    return false;
  return (inputProp as Record<string, unknown>).type === "string";
}

function extractCustomInput(input: JsonObject): string | undefined {
  const keys = Object.keys(input);
  if (
    keys.length === 1 &&
    keys[0] === "input" &&
    typeof input.input === "string"
  ) {
    return input.input;
  }
  return undefined;
}

export interface NonstreamOptions {
  readonly modelMapper?: ModelMapper;
  /** Declares the protocol of unbound request signatures. */
  readonly expectedSignatureOrigin?: SignatureOrigin;
}

export interface AnthropicEncodeOptions extends NonstreamOptions {
  /** Enables the host keyword-subset check of spec/24 N-SC-18 (Table A on
   * the format site always and on strict-flagged tools). Off by default. */
  readonly hostSchemaValidation?: boolean;
  /** Selects checked request encoding with these request-position bindings. */
  readonly signatureBindings?: readonly SignatureBinding[];
}

export function decodeRequest(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Request> {
  const result = decodeRequestObject(wire, options);
  const audit = auditWire(
    wire,
    ANTHROPIC_REQUEST,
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

function isServerToolResultType(type: string): boolean {
  return type.endsWith("_tool_result") && type !== "tool_result";
}

function contentBlockTypes(content: unknown): string[] | undefined {
  if (!Array.isArray(content)) return undefined;
  return content.map((item) => {
    if (
      typeof item === "object" &&
      item !== null &&
      !Array.isArray(item) &&
      typeof (item as { type?: unknown }).type === "string"
    ) {
      return (item as { type: string }).type;
    }
    return "";
  });
}

function assistantEndsWithServerToolResult(content: unknown): boolean {
  const types = contentBlockTypes(content);
  const last = types?.[types.length - 1];
  return last !== undefined && isServerToolResultType(last);
}

function systemRunIsTextOnly(messages: Array<{ content?: unknown }>): boolean {
  return messages.every((message) => {
    if (typeof message.content === "string") return true;
    const types = contentBlockTypes(message.content);
    return types !== undefined && types.every((type) => type === "text");
  });
}

function decodeRequestObject(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResult<Request> {
  const maxTokens = whole(wire.max_tokens, "max_tokens");
  if (maxTokens <= 0n) fail("max_tokens must be positive");
  const losses: Loss[] = [];
  const metadata = anthropicMetadata(wire.metadata, losses);
  const system: {
    readonly type: "text";
    readonly text: string;
    readonly native?: readonly NativeAnnotation[];
  }[] = [];
  if (typeof wire.system === "string") {
    system.push({ type: "text", text: wire.system });
  } else if (wire.system !== undefined && wire.system !== null) {
    const blocks = array(wire.system, "system");
    for (let index = 0; index < blocks.length; index += 1) {
      const block = object(blocks[index], `system[${index}]`);
      if (block.type !== "text") fail(`system[${index}].type must be text`);
      const native = attachBlockCacheControl(block, `system[${index}]`, losses);
      system.push({
        type: "text",
        text: string(block.text, `system[${index}].text`),
        ...(native ? { native } : {}),
      });
    }
  }
  const declaredTools = new Set<string>();
  const customTools = new Set<string>();
  const nativeTools = new Set<string>();
  const customCallIds = new Set<string>();
  const tools = optionalArray(wire.tools, "tools").map<Tool>((entry, index) => {
    const tool = object(entry, `tools[${index}]`);
    if (tool.name === undefined || tool.name === null) {
      fail(`tools[${index}].name is required`);
    }
    if (typeof tool.name !== "string") {
      fail(`tools[${index}].name must be a string`);
    }
    const name = tool.name;
    if (name.length === 0) {
      fail(`tools[${index}].name cannot be empty`);
    }
    declaredTools.add(name);

    if (tool.type !== undefined) {
      if (typeof tool.type !== "string") {
        fail(`tools[${index}].type must be a string`);
      }
      if (
        tool.type !== "" &&
        tool.type !== "function" &&
        tool.type !== "custom"
      ) {
        nativeTools.add(name);
        const definition = (sourceTextOf(tool) ??
          stringifyJson(tool)) as string;
        return {
          type: "native" as const,
          name,
          source: "anthropic",
          definition,
        };
      }
    }

    if ("defer_loading" in tool && tool.defer_loading !== undefined) {
      if (typeof tool.defer_loading !== "boolean") {
        fail(`tools[${index}].defer_loading must be a boolean`);
      }
      if (tool.defer_loading === true && tool.cache_control !== undefined) {
        fail(
          `tools[${index}]: cannot specify both defer_loading and cache_control`,
        );
      }
    }

    const schema = object(tool.input_schema, `tools[${index}].input_schema`);
    const native: NativeAnnotation[] = [];
    if (tool.defer_loading === true) {
      native.push({
        source: NATIVE_SOURCE_ANTHROPIC,
        kind: NATIVE_KIND_DEFER_LOADING,
        value: "true",
        omission: {
          field: "defer_loading",
          reason: "degraded" as const,
          detail: DEFER_LOADING_LOSS_DETAIL,
        },
      });
    } else {
      const cc = attachBlockCacheControl(tool, `tools[${index}]`, losses);
      if (cc) {
        native.push(...cc);
      }
    }
    if (
      "eager_input_streaming" in tool &&
      tool.eager_input_streaming !== undefined
    ) {
      if (typeof tool.eager_input_streaming !== "boolean") {
        fail(`tools[${index}].eager_input_streaming must be a boolean`);
      }
      native.push({
        source: NATIVE_SOURCE_ANTHROPIC,
        kind: NATIVE_KIND_EAGER_INPUT_STREAMING,
        value: tool.eager_input_streaming ? "true" : "false",
        ...(tool.eager_input_streaming
          ? {
              omission: {
                field: "eager_input_streaming",
                reason: "degraded" as const,
                detail: EAGER_INPUT_STREAMING_LOSS_DETAIL,
              },
            }
          : {}),
      });
    }
    if (tool.strict === undefined && isCustomToolInputSchema(schema)) {
      customTools.add(name);
      return {
        type: "custom" as const,
        name,
        ...(tool.description === undefined
          ? {}
          : {
              description: string(
                tool.description,
                `tools[${index}].description`,
              ),
            }),
        ...(native.length > 0 ? { native } : {}),
      };
    }
    return {
      name,
      ...(tool.description === undefined
        ? {}
        : {
            description: string(
              tool.description,
              `tools[${index}].description`,
            ),
          }),
      input_schema: schema,
      ...(tool.strict === undefined
        ? {}
        : { strict: boolean(tool.strict, `tools[${index}].strict`) }),
      ...(native.length > 0 ? { native } : {}),
    };
  });
  const toolChoice = decodeToolChoice(
    wire.tool_choice,
    losses,
    customTools,
    nativeTools,
  );
  const rawMessages = array(wire.messages, "messages").map((entry, index) => {
    const msg = object(entry, `messages[${index}]`);
    const role = string(msg.role, `messages[${index}].role`);
    return { msg, role, index };
  });

  for (let i = 0; i < rawMessages.length; i++) {
    const { role } = rawMessages[i]!;
    if (role === "system") {
      if (i === 0) {
        fail("messages[0]: system message cannot appear at messages[0]");
      }
      let lastInRun = i;
      while (
        lastInRun + 1 < rawMessages.length &&
        rawMessages[lastInRun + 1]!.role === "system"
      ) {
        lastInRun++;
      }
      const prevRole = rawMessages[i - 1]!.role;
      if (prevRole !== "user" && prevRole !== "system") {
        const prev = rawMessages[i - 1]!.msg;
        const run = rawMessages
          .slice(i, lastInRun + 1)
          .map((entry) => entry.msg);
        if (
          prevRole !== "assistant" ||
          !assistantEndsWithServerToolResult(prev.content) ||
          !systemRunIsTextOnly(run)
        ) {
          fail(`messages[${i}]: system message must follow a user turn`);
        }
      }
      if (lastInRun + 1 < rawMessages.length) {
        const nextRole = rawMessages[lastInRun + 1]!.role;
        if (nextRole !== "assistant") {
          fail(
            `messages[${i}]: system message must be followed by an assistant turn or be the last message`,
          );
        }
      }
    } else if (role !== "user" && role !== "assistant") {
      fail(`messages[${i}]: unknown role ${role}`);
    }
  }

  const messages: Message[] = [];
  const toolChangeGroups: ToolChangeGroup[] = [];
  for (const { msg, role, index } of rawMessages) {
    if (role === "system") {
      if (msg.clear_at !== undefined) {
        losses.push({
          path: `messages[${index}].clear_at`,
          field: "clear_at",
          reason: "unmapped-field",
          detail: "Anthropic system message clear_at has no IR equivalent",
        });
      }
      if (msg.output_config !== undefined) {
        losses.push({
          path: `messages[${index}].output_config`,
          field: "output_config",
          reason: "unmapped-field",
          detail: "Anthropic per-message output_config has no IR equivalent",
        });
      }
      if (msg.content === undefined || msg.content === null) {
        fail(`messages[${index}]: content is missing`);
      }
      if (
        Array.isArray(msg.content) &&
        msg.content.some(
          (v) =>
            typeof v === "object" &&
            v !== null &&
            !Array.isArray(v) &&
            !isJsonNumber(v) &&
            (v.type === "tool_addition" || v.type === "tool_removal"),
        )
      ) {
        const parts: ToolChangePart[] = msg.content.map((value, j) => {
          const path = `messages[${index}].content[${j}]`;
          const block = object(value, path);
          if (block.type === "text") {
            const native = attachBlockCacheControl(block, path, losses);
            return {
              type: "text",
              text: string(block.text, `${path}.text`),
              ...(native ? { native } : {}),
            };
          }
          const change = decodeToolChange(block, path, losses);
          if (change.tool?.name !== undefined) {
            declaredTools.add(change.tool.name);
            if (change.tool.type === "custom") {
              customTools.add(change.tool.name);
            } else {
              customTools.delete(change.tool.name);
            }
          }
          return { type: "tool_change", change };
        });
        toolChangeGroups.push({
          message_index: messages.length,
          content_index: -1,
          parts,
        });
        continue;
      }
      if (typeof msg.content === "string") {
        system.push({ type: "text", text: msg.content });
      } else if (Array.isArray(msg.content)) {
        for (let j = 0; j < msg.content.length; j++) {
          const block = object(
            msg.content[j],
            `messages[${index}].content[${j}]`,
          );
          const blockType = string(
            block.type,
            `messages[${index}].content[${j}].type`,
          );
          if (blockType !== "text") {
            fail(`messages[${index}]: system content must be text`);
          }
          const text = string(
            block.text,
            `messages[${index}].content[${j}].text`,
          );
          const native = attachBlockCacheControl(
            block,
            `messages[${index}].content[${j}]`,
            losses,
          );
          system.push({
            type: "text",
            text,
            ...(native ? { native } : {}),
          });
        }
      } else {
        fail(`messages[${index}]: system content must be text`);
      }
      losses.push({
        path: `messages[${index}].role`,
        field: "role",
        reason: "degraded",
        detail:
          "Anthropic mid-conversation system message is carried as request-level system content; mid-conversation position is not preserved.",
      });
      continue;
    }

    const normalizedRole = role as "user" | "assistant";
    const content = decodeContent(
      msg.content,
      `messages[${index}].content`,
      losses,
      customTools,
      customCallIds,
      declaredTools,
      true,
    );
    if (content.length === 0) content.push({ type: "text", text: "" });
    if (normalizedRole === "user") {
      content.forEach((b, bIdx) => {
        if (b.type === "redacted_thinking") {
          fail(
            `messages[${index}].content[${bIdx}]: redacted_thinking is not permitted in user messages`,
          );
        }
        if (b.type === "encrypted_content") {
          fail(
            `messages[${index}].content[${bIdx}]: encrypted_content is not permitted in user messages`,
          );
        }
        if (
          b.type === "text" &&
          (b as TextBlock).citations &&
          ((b as TextBlock).citations?.length ?? 0) > 0
        ) {
          fail(
            `messages[${index}].content[${bIdx}].citations: citations are not permitted on user text blocks`,
          );
        }
      });
    }
    messages.push({ role: normalizedRole, content });
  }
  let responseFormat: NonNullable<Request["params"]>["response_format"];
  if (wire.output_config !== undefined && wire.output_config !== null) {
    const config = object(wire.output_config, "output_config");
    if (config.format !== undefined) {
      const format = object(config.format, "output_config.format");
      const kind = string(format.type, "output_config.format.type");
      if (!kind) fail("output_config.format.type must be non-empty");
      if (kind === "json_schema") {
        responseFormat = {
          type: "json_schema",
          schema: object(format.schema, "output_config.format.schema"),
        };
      } else {
        losses.push(
          loss("output_config.format.type", "type", "unmapped-value"),
        );
      }
    }
  }
  const params = {
    ...(responseFormat === undefined
      ? {}
      : { response_format: responseFormat }),
    max_tokens: maxTokens,
    ...(wire.temperature === undefined
      ? {}
      : { temperature: number(wire.temperature, "temperature") }),
    ...(wire.top_p === undefined ? {} : { top_p: number(wire.top_p, "top_p") }),
    ...(wire.stop_sequences === undefined
      ? {}
      : {
          stop_sequences: strings(wire.stop_sequences, "stop_sequences"),
        }),
  };
  const baseRequest: Request = {
    model: mapModel(options.modelMapper, string(wire.model, "model")),
    ...(system.length === 0 ? {} : { system }),
    messages,
    ...(tools.length === 0 ? {} : { tools }),
    ...(toolChangeGroups.length === 0
      ? {}
      : { tool_change_groups: toolChangeGroups }),
    ...(toolChoice === undefined ? {} : { tool_choice: toolChoice }),
    params,
    ...(metadata === undefined ? {} : { metadata }),
  };
  const request = decodeRequestNative(wire, baseRequest, losses);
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
    ANTHROPIC_RESPONSE,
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

/** Explicit Anthropic decode entry returning native signature bindings. */
export function decodeResponseWithSignatureBindings(
  wire: JsonObject,
  options: NonstreamOptions = {},
): ConversionResultWithSignatureBindings<Response> {
  const result = decodeResponse(wire, options);
  return {
    ...result,
    bindings: responseSignatureBindings(result.value, "anthropic"),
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
  const losses: Loss[] = [];
  const content = decodeContent(
    wire.content,
    "content",
    losses,
    undefined,
    undefined,
    undefined,
    false,
  );
  const nativeStop = string(wire.stop_reason, "stop_reason");
  let stopReason: Response["stop_reason"];
  if (
    nativeStop === "end_turn" ||
    nativeStop === "max_tokens" ||
    nativeStop === "stop_sequence" ||
    nativeStop === "tool_use" ||
    nativeStop === "refusal"
  )
    stopReason = nativeStop;
  else {
    stopReason = "other";
    losses.push(loss("stop_reason", "stop_reason", "unmapped-value"));
  }
  let resumption: Resumption | undefined;
  if (wire.stop_details !== undefined && wire.stop_details !== null) {
    if (
      typeof wire.stop_details !== "object" ||
      Array.isArray(wire.stop_details)
    ) {
      fail("anthropic: stop_details must be an object");
    }
    const details = wire.stop_details as Record<string, JsonValue>;
    if ("resumption" in details && details.resumption !== undefined) {
      if (
        details.resumption === null ||
        typeof details.resumption !== "object" ||
        Array.isArray(details.resumption)
      ) {
        fail("anthropic: stop_details.resumption must be an object");
      }
      const r = details.resumption as Record<string, JsonValue>;
      if (typeof r.type !== "string" || r.type.length === 0) {
        fail(
          "anthropic: stop_details.resumption.type must be a non-empty string",
        );
      }
      if (
        "token" in r &&
        r.token !== undefined &&
        r.token !== null &&
        typeof r.token !== "string"
      ) {
        fail(
          "anthropic: stop_details.resumption.token must be a string or null",
        );
      }
      if (
        r.type !== "available" &&
        r.type !== "unavailable" &&
        r.type !== "available_on_other_model"
      ) {
        losses.push({
          path: "stop_details.resumption.type",
          field: "type",
          reason: "unmapped-value",
          detail: RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL,
        });
      }
      resumption = {
        type: r.type,
        ...(typeof r.token === "string" ? { token: r.token } : {}),
      };
    }
    if (nativeStop === "refusal") {
      if (typeof details.type !== "string") {
        fail("anthropic: stop_details.type must be a string");
      }
      if (details.type === "refusal") {
        let category: string | undefined;
        if (details.category !== undefined && details.category !== null) {
          if (typeof details.category !== "string") {
            fail("anthropic: stop_details.category must be a string or null");
          }
          category = details.category;
        }
        let explanation: string | undefined;
        if (details.explanation !== undefined && details.explanation !== null) {
          if (typeof details.explanation !== "string") {
            fail(
              "anthropic: stop_details.explanation must be a string or null",
            );
          }
          explanation = details.explanation;
        }
        if (explanation || category) {
          content.push({
            type: "refusal",
            refusal: explanation ?? "",
            ...(category === undefined ? {} : { category }),
          });
        }
      }
    }
  }
  if (wire.incomplete_content !== undefined) {
    losses.push({
      path: "incomplete_content",
      field: "incomplete_content",
      reason: "unmapped-field",
      detail: INCOMPLETE_CONTENT_LOSS_DETAIL,
    });
  }
  const usage = object(wire.usage, "usage");
  return {
    value: {
      id: string(wire.id, "id"),
      model: mapModel(options.modelMapper, string(wire.model, "model")),
      content,
      stop_reason: stopReason,
      ...(stopReason === "stop_sequence" && wire.stop_sequence !== undefined
        ? {
            stop_sequence: string(wire.stop_sequence, "stop_sequence"),
          }
        : {}),
      ...(resumption === undefined ? {} : { resumption }),
      usage: {
        input_tokens: whole(usage.input_tokens, "usage.input_tokens"),
        output_tokens: whole(usage.output_tokens, "usage.output_tokens"),
        ...(usage.cache_read_input_tokens === undefined
          ? {}
          : {
              cache_read_input_tokens: parseUsageInteger(
                whole(
                  usage.cache_read_input_tokens,
                  "usage.cache_read_input_tokens",
                ),
                "usage.cache_read_input_tokens",
              ),
            }),
        ...(usage.cache_creation_input_tokens === undefined
          ? {}
          : {
              cache_creation_input_tokens: parseUsageInteger(
                whole(
                  usage.cache_creation_input_tokens,
                  "usage.cache_creation_input_tokens",
                ),
                "usage.cache_creation_input_tokens",
              ),
            }),
      },
    },
    losses,
  };
}

/** encodeRequest with strict schema handling (spec/24 N-SC-2). Anthropic
 * Messages needs no response format name. */
export function encodeRequestStrictSchema(
  request: Request,
  options: AnthropicEncodeOptions = {},
): StrictConversionResult<JsonObject> {
  // N-SC-12: structural errors outrank a schema refusal. Probe only when the
  // plan refuses, so a successful strict encode runs once and maps the model
  // once.
  // A stale schema source fails before the plan rewrites it (spec/01
  // §3.7.1); otherwise the rewrite would launder the old text.
  for (const site of requestSchemaSites(request))
    assertSourceMatches(site.schema);
  const plan = planStrictRequest(request, SCHEMA_TARGET_JSON_SCHEMA, {
    responseFormatNameRequired: false,
    ...(options.hostSchemaValidation === true
      ? { hostSchema: SCHEMA_HOST_ANTHROPIC }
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
  options: AnthropicEncodeOptions = {},
): ConversionResult<JsonObject> {
  validateRequest(request);
  const losses: Loss[] = [];
  (request.compaction_items ?? []).forEach((_item, i) =>
    losses.push({
      path: `compaction_items[${i}]`,
      field: "type",
      reason: "unsupported-semantic",
      detail: COMPACTION_ITEM_LOSS_DETAIL,
    }),
  );
  const gate = requestSignatureGate(request, "anthropic", "anthropic", options);
  const metadata = encodeAnthropicMetadata(request.metadata, losses);
  const maxTokens = request.params?.max_tokens ?? 4096n;
  if (request.params?.max_tokens === undefined)
    losses.push({
      path: "params",
      field: "max_tokens",
      reason: "degraded",
      detail: "Anthropic Messages requires max_tokens; defaulting to 4096",
    });
  const firstBlock = request.messages[0]?.content[0];
  const shorthand =
    (request.system === undefined || request.system.length === 0) &&
    request.messages.length === 1 &&
    request.messages[0]!.content.length === 1 &&
    firstBlock?.type === "text" &&
    (firstBlock.citations === undefined || firstBlock.citations.length === 0) &&
    (firstBlock.native === undefined || firstBlock.native.length === 0);
  const encodedMessages = request.messages.map((message, index) => {
    if (message.role === "user") {
      message.content.forEach((b, bIdx) => {
        if (b.type === "redacted_thinking") {
          fail(
            `messages[${index}].content[${bIdx}]: redacted_thinking is not permitted in user messages`,
          );
        }
        if (b.type === "encrypted_content") {
          fail(
            `messages[${index}].content[${bIdx}]: encrypted_content is not permitted in user messages`,
          );
        }
        if (b.type === "text" && b.citations && b.citations.length > 0) {
          fail(
            `messages[${index}].content[${bIdx}].citations: citations are not permitted on user text blocks`,
          );
        }
      });
    }
    // The shorthand changes only the wire shape. The blocks are still encoded
    // so a signature without a host field keeps reporting its loss (spec/01
    // §3.4) instead of being dropped silently.
    const encodedBlocks = encodeContent(
      message.content,
      `messages[${index}].content`,
      losses,
      true,
      true,
      gate,
      index,
    );
    const encoded = shorthand
      ? (message.content[0] as { readonly text: string }).text
      : encodedBlocks;
    return {
      role: message.role,
      content:
        Array.isArray(encoded) && encoded.length === 0
          ? [{ type: "text", text: "" }]
          : encoded,
    };
  });
  const messages: JsonObject[] = [];
  for (let index = 0; index <= request.messages.length; index++) {
    for (const [groupIndex, group] of (
      request.tool_change_groups ?? []
    ).entries()) {
      if (group.message_index !== index) continue;
      const valid =
        group.content_index === -1 &&
        index > 0 &&
        request.messages[index - 1]?.role === "user" &&
        (index === request.messages.length ||
          request.messages[index]?.role === "assistant");
      if (!valid || group.parts.length === 0) {
        if (!group.parts.length)
          losses.push({
            path: `tool_change_groups[${groupIndex}]`,
            field: "tools",
            reason: "unsupported-semantic",
            detail:
              "empty positional tool group cannot be represented on the target face",
          });
        group.parts.forEach((part, j) =>
          losses.push({
            path: `tool_change_groups[${groupIndex}].parts[${j}]`,
            field: part.type === "text" ? "type" : "op",
            reason: "unsupported-semantic",
            detail:
              part.type === "text"
                ? "positional system text has no equivalent on the target face"
                : "positional tool availability change cannot be represented on the target face",
          }),
        );
        continue;
      }
      const content: JsonValue[] = group.parts.flatMap((part, partIndex) => {
        if (part.type === "tool_change") {
          if (
            part.change.tool?.type === "native" &&
            part.change.tool.source !== "anthropic"
          ) {
            losses.push({
              path: `tool_change_groups[${groupIndex}].parts[${partIndex}]`,
              field: "op",
              reason: "unsupported-semantic",
              detail:
                "positional tool availability change cannot be represented on the target face",
            });
            return [];
          }
          return [
            encodeToolChange(
              part.change,
              `tool_change_groups[${groupIndex}].parts[${partIndex}].change`,
              losses,
            ),
          ];
        }
        const cc = part.native?.find(
          (ann) => ann.source === "anthropic" && ann.kind === "cache_control",
        );
        return [
          {
            type: "text",
            text: part.text,
            ...(cc === undefined
              ? {}
              : {
                  cache_control: object(parseJson(cc.value), "cache_control"),
                }),
          },
        ];
      });
      if (content.length) {
        if (group.extra && Object.keys(group.extra).length) {
          losses.push({
            path: `tool_change_groups[${groupIndex}].extra`,
            field: "extra",
            reason: "unmapped-field",
            detail:
              "additional_tools item extensions have no equivalent on the target face",
          });
        }
        if (group.id !== undefined) {
          losses.push({
            path: `tool_change_groups[${groupIndex}].id`,
            field: "id",
            reason: "unmapped-field",
            detail:
              "additional_tools item id has no equivalent on the target face",
          });
        }
        messages.push({ role: "system", content });
      }
    }
    if (index < encodedMessages.length) messages.push(encodedMessages[index]!);
  }
  request.tools?.forEach((tool, i) => {
    tool.native?.forEach((ann, tAnnIdx) => {
      if (ann.source !== "anthropic" && ann.kind !== "defer_loading") {
        if (ann.omission) {
          losses.push({
            path: `tools[${i}].native[${tAnnIdx}]`,
            field: ann.omission.field,
            reason: ann.omission.reason,
            ...(ann.omission.detail ? { detail: ann.omission.detail } : {}),
          });
        } else {
          losses.push({
            path: `tools[${i}].native[${tAnnIdx}]`,
            field: "source",
            reason: "unsupported-semantic",
            detail: `unsupported native option source "${ann.source}"`,
          });
        }
      }
    });
  });

  const tools: JsonObject[] =
    request.tools?.flatMap<JsonObject>((tool, index) => {
      const cc = getBlockCacheControl(tool);
      const dl = getToolDeferLoading(tool);
      const es = getToolEagerInputStreaming(tool);
      if (cc && dl) {
        fail(
          `tools[${index}]: cannot specify both defer_loading and cache_control`,
        );
      }
      if (tool.type === "custom") {
        if (tool.format?.type === "grammar") {
          losses.push(
            loss(`tools[${index}].format`, "format", "unsupported-semantic"),
          );
        }
        return [
          {
            name: tool.name,
            ...(tool.description === undefined
              ? {}
              : { description: tool.description }),
            input_schema: {
              type: "object",
              properties: { input: { type: "string" } },
              required: ["input"],
            },
            ...(cc ? { cache_control: cc } : {}),
            ...(dl ? { defer_loading: true } : {}),
            ...(es !== undefined ? { eager_input_streaming: es } : {}),
          },
        ];
      }
      if (tool.type === "native") {
        if (tool.source !== "anthropic") {
          losses.push({
            path: `tools[${index}]`,
            field: "type",
            reason: "unsupported-semantic",
            detail: `native tool "${tool.name}" from "${tool.source}" cannot be represented by the target protocol`,
          });
          return [];
        }
        const parsed = parseJson(tool.definition);
        if (
          parsed === null ||
          typeof parsed !== "object" ||
          Array.isArray(parsed)
        ) {
          fail("native tool definition must be a JSON object");
        }
        const declaration = parsed as JsonObject;
        if (
          typeof declaration.type !== "string" ||
          declaration.type === "" ||
          declaration.type === "function" ||
          declaration.type === "custom"
        ) {
          fail("native tool definition requires a native type");
        }
        if (declaration.name !== tool.name) {
          fail("native tool definition name must match tool name");
        }
        return [declaration];
      }
      if (tool.type === "apply_patch") {
        losses.push(loss(`tools[${index}]`, "type", "unsupported-semantic"));
        return [];
      }
      return [
        {
          name: tool.name,
          ...(tool.description === undefined
            ? {}
            : { description: tool.description }),
          input_schema: tool.input_schema,
          ...(tool.strict === undefined ? {} : { strict: tool.strict }),
          ...(cc ? { cache_control: cc } : {}),
          ...(dl ? { defer_loading: true } : {}),
          ...(es !== undefined ? { eager_input_streaming: es } : {}),
        },
      ];
    }) ?? [];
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
    !tools.some((t) => t.name === choiceName);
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
  if (
    tools.length === 0 &&
    request.tool_choice?.disable_parallel !== undefined
  ) {
    losses.push({
      path: "tool_choice",
      field: "disable_parallel_tool_use",
      reason: "unsupported-semantic",
      detail:
        "Anthropic does not support disable_parallel_tool_use without tools",
    });
  }
  const params = request.params;
  const outValue: JsonObject = {
    model: mapModel(options.modelMapper, request.model),
    max_tokens: integer(maxTokens),
    ...(metadata === undefined ? {} : { metadata }),
    ...(request.system === undefined || request.system.length === 0
      ? {}
      : {
          system: request.system.map((block, index) => {
            if (block.role === "developer")
              losses.push({
                path: `system[${index}].role`,
                field: "role",
                reason: "degraded",
                detail:
                  "developer instruction is carried as Anthropic system content; Anthropic has no developer role",
              });
            let translated = false;
            block.native?.forEach((ann, sAnnIdx) => {
              if (
                ann.source === "openai" &&
                ann.kind === NATIVE_KIND_PROMPT_CACHE_BREAKPOINT
              ) {
                translated = true;
                for (const item of breakpointTranslationLosses(
                  ann.value,
                  `system[${index}].native[${sAnnIdx}]`,
                ))
                  losses.push(item);
              }
            });
            const cc =
              getBlockCacheControl(block) ??
              (translated ? { type: "ephemeral" } : undefined);
            return {
              type: "text",
              text: block.text,
              ...(cc ? { cache_control: cc } : {}),
            };
          }),
        }),
    messages,
    ...(params?.temperature === undefined
      ? {}
      : { temperature: fromValue(params.temperature) }),
    ...(params?.top_p === undefined ? {} : { top_p: fromValue(params.top_p) }),
    ...(params?.stop_sequences === undefined ||
    params.stop_sequences.length === 0
      ? {}
      : { stop_sequences: [...params.stop_sequences] }),
    ...(tools.length === 0 ? {} : { tools }),
    ...(toolChoice === undefined ? {} : { tool_choice: toolChoice }),
  };
  encodeRequestNative(request, outValue, losses);
  if (request.params?.verbosity !== undefined)
    losses.push(loss("params.verbosity", "verbosity", "unmapped-field"));
  if (request.params?.logprobs !== undefined)
    losses.push({
      path: "params.logprobs",
      field: "logprobs",
      reason: "unmapped-field",
      detail: "Anthropic Messages has no log-probability sampling parameter",
    });
  if (request.params?.top_logprobs !== undefined)
    losses.push({
      path: "params.top_logprobs",
      field: "top_logprobs",
      reason: "unmapped-field",
      detail: "Anthropic Messages has no log-probability sampling parameter",
    });
  const format = request.params?.response_format;
  let outputConfig: JsonObject | undefined;
  if (format?.type === "json_schema") {
    assertSourceMatches(format.schema);
    const config =
      outValue.output_config === undefined
        ? {}
        : object(outValue.output_config, "output_config");
    outputConfig = {
      ...config,
      format: { type: "json_schema", schema: format.schema },
    };
    if (format.name)
      losses.push(
        loss("params.response_format.name", "name", "unmapped-field"),
      );
    if (format.description)
      losses.push(
        loss(
          "params.response_format.description",
          "description",
          "unmapped-field",
        ),
      );
    if (format.strict !== undefined)
      losses.push(
        loss("params.response_format.strict", "strict", "unmapped-field"),
      );
  } else if (format !== undefined) {
    losses.push(
      loss("params.response_format", "response_format", "unmapped-field"),
    );
  }
  return {
    value:
      outputConfig === undefined
        ? outValue
        : { ...outValue, output_config: outputConfig },
    losses,
  };
}

export function encodeResponse(
  response: Response,
  options: NonstreamOptions = {},
): ConversionResult<JsonObject> {
  if (
    response.stop_reason !== "end_turn" &&
    response.stop_reason !== "max_tokens" &&
    response.stop_reason !== "stop_sequence" &&
    response.stop_reason !== "tool_use" &&
    response.stop_reason !== "refusal"
  )
    fail(`stop reason ${response.stop_reason} is unsupported`);
  validateUsage(response.usage);
  const losses: Loss[] = [...cacheWriteUsageOmissions(response.usage)];
  let refusalBlock: RefusalBlock | undefined;
  for (let i = 0; i < response.content.length; i += 1) {
    const block = response.content[i]!;
    if (block.type === "refusal") {
      losses.push(...phaseOmissions(`content[${i}].phase`, block.phase));
      if (refusalBlock === undefined) {
        refusalBlock = block;
      } else {
        losses.push({
          path: `content[${i}]`,
          field: "refusal",
          reason: "unsupported-semantic",
          detail:
            "Anthropic stop_details supports only a single refusal; subsequent refusal block dropped",
        });
      }
    }
  }
  const stopReason =
    response.stop_reason === "tool_use" &&
    !response.content.some(
      (block) => block.type === "tool_use" || block.type === "custom_tool_use",
    )
      ? (losses.push(loss("stop_reason", "stop_reason", "degraded")),
        "end_turn" as const)
      : refusalBlock !== undefined
        ? ("refusal" as const)
        : response.stop_reason;
  let wireResumption: JsonObject | undefined;
  if (response.resumption !== undefined) {
    if (!response.resumption.type) fail("ir: resumption type cannot be empty");
    if (
      response.resumption.token !== undefined &&
      typeof response.resumption.token !== "string"
    )
      fail("ir: resumption token must be a string");
    wireResumption = {
      type: response.resumption.type,
      ...(response.resumption.token === undefined
        ? {}
        : { token: response.resumption.token }),
    };
  }
  let stopDetails: JsonObject | undefined;
  if (stopReason === "refusal") {
    stopDetails = {
      type: "refusal",
      category:
        refusalBlock?.category && refusalBlock.category.length > 0
          ? refusalBlock.category
          : null,
      explanation:
        refusalBlock?.refusal && refusalBlock.refusal.length > 0
          ? refusalBlock.refusal
          : null,
    };
  }
  if (wireResumption !== undefined) {
    if (stopDetails === undefined) {
      stopDetails = {
        type: stopReason,
        category: null,
        explanation: null,
        resumption: wireResumption,
      };
    } else {
      stopDetails = { ...stopDetails, resumption: wireResumption };
    }
  }
  return {
    value: {
      id: response.id,
      type: "message",
      role: "assistant",
      model: mapModel(options.modelMapper, response.model),
      content: (() => {
        const encoded = encodeContent(
          response.content,
          "content",
          losses,
          false,
          false,
        );
        return encoded.length === 0 && stopReason !== "refusal"
          ? [{ type: "text", text: "" }]
          : encoded;
      })(),
      stop_reason: stopReason,
      ...(stopDetails === undefined ? {} : { stop_details: stopDetails }),
      ...(stopReason === "stop_sequence" && response.stop_sequence !== undefined
        ? { stop_sequence: response.stop_sequence }
        : {}),
      usage: {
        input_tokens: integer(response.usage.input_tokens),
        output_tokens: integer(response.usage.output_tokens),
        ...(response.usage.cache_read_input_tokens === undefined
          ? {}
          : {
              cache_read_input_tokens: integer(
                response.usage.cache_read_input_tokens,
              ),
            }),
        ...(response.usage.cache_creation_input_tokens === undefined
          ? {}
          : {
              cache_creation_input_tokens: integer(
                response.usage.cache_creation_input_tokens,
              ),
            }),
      },
    },
    losses,
  };
}

/** Explicit Anthropic Messages encode entry reading the non-document
 * terminal companion. Refusal returns no document and one response.status
 * loss. */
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
          "messages: requires_action terminal has no tool call block",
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
  customTools?: ReadonlySet<string>,
  customCallIds?: Set<string>,
  declaredTools?: ReadonlySet<string>,
  isRequest: boolean = false,
): Block[] {
  if (typeof value === "string") return [{ type: "text", text: value }];
  const blocks: Block[] = [];
  const items = array(value, path);
  for (let index = 0; index < items.length; index += 1) {
    const blockPath = `${path}[${index}]`;
    const block = object(items[index], blockPath);
    const type = string(block.type, `${blockPath}.type`);
    const lossesBeforeBlock = losses.length;
    const native = isRequest
      ? attachBlockCacheControl(block, blockPath, losses)
      : undefined;
    if (type === "compaction" && isRequest) {
      if (blockPath !== "messages[0].content[0]")
        fail(`${blockPath}: compaction must be first conversation block`);
      if (
        block.content !== undefined &&
        block.content !== null &&
        (typeof block.content !== "string" || block.content === "")
      )
        fail(`${blockPath}.content must be nonempty string or null`);
      const extra = Object.fromEntries(
        Object.entries(block).filter(
          ([key]) =>
            ![
              "type",
              "content",
              "encrypted_content",
              "signature",
              "tool_changes",
              "cache_control",
            ].includes(key),
        ),
      ) as JsonObject;
      blocks.push({
        type: "compaction",
        ...(block.content === undefined
          ? {}
          : { content: block.content as string | null }),
        ...(block.encrypted_content === undefined
          ? {}
          : {
              encrypted_content: string(
                block.encrypted_content,
                "encrypted_content",
              ),
            }),
        ...(block.signature === undefined
          ? {}
          : { signature: string(block.signature, "signature") }),
        ...(block.tool_changes === undefined
          ? {}
          : {
              tool_changes: array(block.tool_changes, "tool_changes").map(
                (value, i) =>
                  decodeToolChange(
                    object(value, "tool_change"),
                    `${blockPath}.tool_changes[${i}]`,
                    losses,
                  ),
              ),
            }),
        ...(native ? { native } : {}),
        ...(Object.keys(extra).length ? { extra } : {}),
      });
    } else if (type === "text") {
      let cites: TextCitation[] | undefined;
      if (block.citations !== undefined) {
        cites = decodeAnthropicTextCitations(
          block.citations,
          `${blockPath}.citations`,
          losses,
          isRequest,
        );
      }
      blocks.push({
        type: "text",
        text: string(block.text, `${blockPath}.text`),
        ...(cites && cites.length > 0 ? { citations: cites } : {}),
        ...(native ? { native } : {}),
      });
    } else if (type === "redacted_thinking") {
      if (block.data === undefined || typeof block.data !== "string") {
        fail(`${blockPath}.data is required`);
      }
      blocks.push({
        type: "redacted_thinking",
        data: block.data,
        ...(native ? { native } : {}),
      });
    } else if (type === "image") {
      const source = object(block.source, `${blockPath}.source`);
      if (source.type === "base64")
        blocks.push({
          type: "image",
          media_type: string(
            source.media_type,
            `${blockPath}.source.media_type`,
          ),
          data: string(source.data, `${blockPath}.source.data`),
          ...(native ? { native } : {}),
        });
      else if (source.type === "url")
        blocks.push({
          type: "image",
          url: string(source.url, `${blockPath}.source.url`),
          ...(native ? { native } : {}),
        });
      else {
        losses.push(loss(blockPath, "type", "unsupported-semantic"));
        continue;
      }
    } else if (type === "document") {
      if (!isRequest) {
        losses.push(loss(blockPath, "type", "unsupported-semantic"));
        continue;
      }
      const source = object(block.source, `${blockPath}.source`);
      const sourcePath = `${blockPath}.source`;
      if (source.type !== undefined && typeof source.type !== "string") {
        fail(`${sourcePath}.type must be a string`);
      }
      if (source.type === undefined || source.type === "") {
        fail(`${sourcePath}.type is required`);
      }
      const contentPresent = source.content !== undefined;
      if (
        (source.type === "base64" &&
          (source.url !== undefined ||
            source.file_id !== undefined ||
            contentPresent)) ||
        (source.type === "url" &&
          (source.media_type !== undefined ||
            source.data !== undefined ||
            source.file_id !== undefined ||
            contentPresent)) ||
        (source.type === "file" &&
          (source.media_type !== undefined ||
            source.data !== undefined ||
            source.url !== undefined ||
            contentPresent)) ||
        (source.type === "text" &&
          (source.url !== undefined ||
            source.file_id !== undefined ||
            contentPresent)) ||
        (source.type === "content" &&
          (source.media_type !== undefined ||
            source.data !== undefined ||
            source.url !== undefined ||
            source.file_id !== undefined))
      ) {
        fail(`${sourcePath} has conflicting source fields`);
      }
      let doc: DocumentBlock;
      if (source.type === "base64") {
        doc = {
          type: "document",
          media_type: nonEmptyString(
            source.media_type,
            `${blockPath}.source.media_type`,
          ),
          data: nonEmptyString(source.data, `${blockPath}.source.data`),
        };
      } else if (source.type === "url") {
        doc = {
          type: "document",
          url: nonEmptyString(source.url, `${blockPath}.source.url`),
        };
      } else if (source.type === "file") {
        doc = {
          type: "document",
          file_id: nonEmptyString(
            source.file_id,
            `${blockPath}.source.file_id`,
          ),
        };
      } else if (source.type === "text") {
        if (source.media_type === undefined || source.media_type === "")
          fail(`${sourcePath}.media_type is required`);
        const mediaType = string(source.media_type, `${sourcePath}.media_type`);
        if (mediaType !== "text/plain")
          fail(`${sourcePath}.media_type must be text/plain`);
        if (source.data === undefined || source.data === "")
          fail(`${sourcePath}.data is required`);
        doc = {
          type: "document",
          media_type: mediaType,
          text: string(source.data, `${sourcePath}.data`),
        };
      } else if (source.type === "content") {
        const decoded = decodeDocumentContent(
          source.content,
          contentPresent,
          blockPath,
          losses,
        );
        if (decoded === undefined) {
          losses.length = lossesBeforeBlock;
          losses.push({
            path: blockPath,
            field: "type",
            reason: "unsupported-semantic",
            detail:
              "Anthropic document content source item has no IR equivalent",
          });
          continue;
        }
        doc = decoded;
      } else {
        losses.length = lossesBeforeBlock;
        losses.push({
          path: blockPath,
          field: "type",
          reason: "unsupported-semantic",
          detail: `Anthropic document source type ${JSON.stringify(source.type)} has no IR equivalent`,
        });
        continue;
      }
      const docNative: NativeAnnotation[] = [];
      if (block.title !== undefined) {
        docNative.push({
          source: NATIVE_SOURCE_ANTHROPIC,
          kind: "document_title",
          value: JSON.stringify(string(block.title, `${blockPath}.title`)),
          omission: {
            field: "title",
            reason: "unmapped-field" as const,
            detail: DOCUMENT_TITLE_LOSS_DETAIL,
          },
        });
      }
      if (block.context !== undefined) {
        docNative.push({
          source: NATIVE_SOURCE_ANTHROPIC,
          kind: "document_context",
          value: JSON.stringify(string(block.context, `${blockPath}.context`)),
          omission: {
            field: "context",
            reason: "unmapped-field" as const,
            detail: DOCUMENT_CONTEXT_LOSS_DETAIL,
          },
        });
      }
      if (block.citations !== undefined) {
        const citations = object(block.citations, `${blockPath}.citations`);
        if (
          citations.enabled !== undefined &&
          typeof citations.enabled !== "boolean"
        ) {
          fail(`${blockPath}.citations.enabled must be a boolean`);
        }
        const canonCitations: Record<string, JsonValue> = {};
        for (const k of Object.keys(citations).sort()) {
          canonCitations[k] = citations[k]!;
        }
        docNative.push({
          source: NATIVE_SOURCE_ANTHROPIC,
          kind: "document_citations",
          value: stringifyJson(canonCitations),
          omission: {
            field: "citations",
            reason: "unsupported-semantic" as const,
            detail: DOCUMENT_CITATIONS_LOSS_DETAIL,
          },
        });
      }
      const mergedNative =
        docNative.length > 0 ? [...docNative, ...(native ?? [])] : native;
      blocks.push(mergedNative ? { ...doc, native: mergedNative } : doc);
    } else if (type === "thinking") {
      blocks.push({
        type: "thinking",
        thinking: string(block.thinking, `${blockPath}.thinking`),
        ...(block.signature === undefined || block.signature === null
          ? {}
          : {
              signature: nonEmptyString(
                block.signature,
                `${blockPath}.signature`,
              ),
            }),
        ...(native ? { native } : {}),
      });
    } else if (type === "tool_use") {
      const inputPath = `${blockPath}.input`;
      const input = object(block.input, inputPath);
      const id = string(block.id, `${blockPath}.id`);
      const name = string(block.name, `${blockPath}.name`);
      const customInput = extractCustomInput(input);
      if (customTools?.has(name)) {
        customCallIds?.add(id);
        blocks.push({
          type: "custom_tool_use",
          id,
          name,
          input: customInput ?? "",
          ...(native ? { native } : {}),
        });
      } else if (declaredTools?.has(name)) {
        const inputText =
          block.inputText === undefined
            ? (sourceTextOf(input) ?? jsonText(stringifyJson(input)))
            : toolInputText(block.inputText, `${blockPath}.inputText`);
        blocks.push({
          type: "tool_use",
          id,
          name,
          input: inputText,
          ...(native ? { native } : {}),
        });
      } else if (customInput !== undefined) {
        customCallIds?.add(id);
        blocks.push({
          type: "custom_tool_use",
          id,
          name,
          input: customInput,
          ...(native ? { native } : {}),
        });
      } else {
        const inputText =
          block.inputText === undefined
            ? (sourceTextOf(input) ?? jsonText(stringifyJson(input)))
            : toolInputText(block.inputText, `${blockPath}.inputText`);
        blocks.push({
          type: "tool_use",
          id,
          name,
          input: inputText,
          ...(native ? { native } : {}),
        });
      }
    } else if (type === "tool_result") {
      const toolUseId = string(block.tool_use_id, `${blockPath}.tool_use_id`);
      let status: "running" | "completed" | "failed" | undefined;
      if (block.status !== undefined && block.status !== null) {
        if (typeof block.status !== "string")
          fail(`${blockPath}.status must be a string`);
        if (block.status !== "") {
          if (Object.prototype.hasOwnProperty.call(block, "is_error"))
            fail(`${blockPath}.status cannot be combined with is_error`);
          if (
            block.status === "running" ||
            block.status === "completed" ||
            block.status === "failed"
          ) {
            status = block.status;
          } else {
            losses.push({
              path: `${blockPath}.status`,
              field: "status",
              reason: "unmapped-value",
              detail:
                "unknown async status treated as a final result (N-AN-24)",
            });
          }
        }
      }
      if (customCallIds?.has(toolUseId)) {
        const decoded =
          typeof block.content === "string"
            ? block.content
            : decodeContent(
                block.content,
                `${blockPath}.content`,
                losses,
                customTools,
                customCallIds,
                declaredTools,
                isRequest,
              );
        if (Array.isArray(decoded)) {
          decoded.forEach((cb, cIdx) => {
            if (cb.type === "redacted_thinking") {
              fail(
                `${blockPath}.content[${cIdx}]: redacted_thinking is not permitted in tool_result`,
              );
            }
            if (cb.type === "encrypted_content") {
              fail(
                `${blockPath}.content[${cIdx}]: encrypted_content is not permitted in tool_result`,
              );
            }
            if (
              cb.type === "text" &&
              (cb as TextBlock).citations &&
              ((cb as TextBlock).citations?.length ?? 0) > 0
            ) {
              fail(
                `${blockPath}.content[${cIdx}].citations: citations are not permitted in tool_result`,
              );
            }
          });
        }
        blocks.push({
          type: "custom_tool_result",
          tool_use_id: toolUseId,
          output:
            typeof decoded === "string"
              ? decoded
              : (decoded.filter(
                  (b): b is TextBlock | ImageBlock =>
                    b.type === "text" || b.type === "image",
                ) as readonly (TextBlock | ImageBlock)[]),
          ...(status === undefined ? {} : { status }),
          ...(native ? { native } : {}),
        });
      } else {
        const decoded = decodeContent(
          block.content,
          `${blockPath}.content`,
          losses,
          customTools,
          customCallIds,
          declaredTools,
          isRequest,
        );
        decoded.forEach((cb, cIdx) => {
          if (cb.type === "redacted_thinking") {
            fail(
              `${blockPath}.content[${cIdx}]: redacted_thinking is not permitted in tool_result`,
            );
          }
          if (cb.type === "encrypted_content") {
            fail(
              `${blockPath}.content[${cIdx}]: encrypted_content is not permitted in tool_result`,
            );
          }
          if (
            cb.type === "text" &&
            (cb as TextBlock).citations &&
            ((cb as TextBlock).citations?.length ?? 0) > 0
          ) {
            fail(
              `${blockPath}.content[${cIdx}].citations: citations are not permitted in tool_result`,
            );
          }
        });
        blocks.push({
          type: "tool_result",
          tool_use_id: toolUseId,
          content: decoded,
          ...(status === "failed"
            ? { is_error: true }
            : status !== undefined || block.is_error === undefined
              ? {}
              : {
                  is_error: boolean(block.is_error, `${blockPath}.is_error`),
                }),
          ...(status === undefined ? {} : { status }),
          ...(native ? { native } : {}),
        });
      }
    } else if (type === "server_tool_use") {
      const id = nonEmptyString(block.id, `${blockPath}.id`);
      const name = nonEmptyString(block.name, `${blockPath}.name`);
      if (name !== "web_search") {
        losses.push({
          path: blockPath,
          field: "type",
          reason: "unsupported-semantic",
          detail: `Anthropic server tool "${name}" has no IR equivalent`,
        });
        continue;
      }
      const input = object(block.input, `${blockPath}.input`);
      const caller =
        block.caller === undefined
          ? undefined
          : object(block.caller, `${blockPath}.caller`);
      blocks.push({
        type: "server_tool_use",
        id,
        name: "web_search",
        input: stringifyJson(canonicalizeWebJson(input)),
        ...(caller === undefined
          ? {}
          : { caller: stringifyJson(canonicalizeWebJson(caller)) }),
        ...(native ? { native } : {}),
      });
    } else if (type === "web_search_tool_result") {
      const toolUseId = nonEmptyString(
        block.tool_use_id,
        `${blockPath}.tool_use_id`,
      );
      const content = block.content;
      if (
        content === undefined ||
        content === null ||
        typeof content !== "object"
      )
        fail(`${blockPath}.content must be a JSON array or object`);
      const caller =
        block.caller === undefined
          ? undefined
          : object(block.caller, `${blockPath}.caller`);
      blocks.push({
        type: "web_search_tool_result",
        tool_use_id: toolUseId,
        content: stringifyJson(canonicalizeWebJson(content as JsonValue)),
        ...(caller === undefined
          ? {}
          : { caller: stringifyJson(canonicalizeWebJson(caller)) }),
        ...(native ? { native } : {}),
      });
    } else if (type === "tool_reference") {
      const toolName =
        (block.tool_name !== undefined
          ? string(block.tool_name, `${blockPath}.tool_name`)
          : undefined) ??
        (block.name !== undefined
          ? string(block.name, `${blockPath}.name`)
          : undefined);
      if (!toolName) {
        fail(`${blockPath}.tool_name is required`);
      }
      blocks.push({
        type: "tool_reference",
        tool_name: toolName,
        ...(native ? { native } : {}),
      });
    } else {
      losses.push(loss(blockPath, "type", "unsupported-semantic"));
      continue;
    }
  }
  return blocks;
}

function encodeContent(
  blocks: readonly Block[],
  path: string,
  losses: Loss[],
  replay: boolean,
  isRequest: boolean,
  gate?: SignatureGate,
  messageIndex?: number,
): JsonValue[] {
  const output: JsonValue[] = [];
  for (let index = 0; index < blocks.length; index += 1) {
    const block = blocks[index]!;
    validateBlockStandardFields(block, `${path}[${index}]`);
    if ("native" in block && block.native) {
      block.native.forEach((ann, bAnnIdx) => {
        if (
          ann.source === "openai" &&
          ann.kind === NATIVE_KIND_PROMPT_CACHE_BREAKPOINT
        ) {
          for (const item of breakpointTranslationLosses(
            ann.value,
            `${path}[${index}].native[${bAnnIdx}]`,
          ))
            losses.push(item);
        }
      });
    }
    const translated =
      "native" in block &&
      block.native?.some(
        (ann) =>
          ann.source === "openai" &&
          ann.kind === NATIVE_KIND_PROMPT_CACHE_BREAKPOINT,
      );
    const cc =
      getBlockCacheControl(block) ??
      (translated ? { type: "ephemeral" } : undefined);
    if (block.type === "compaction" && isRequest) {
      if (`${path}[${index}]` !== "messages[0].content[0]")
        fail(`${path}[${index}]: compaction must be first conversation block`);
      output.push({
        ...block.extra,
        type: "compaction",
        ...(block.content === undefined ? {} : { content: block.content }),
        ...(block.encrypted_content === undefined
          ? {}
          : { encrypted_content: block.encrypted_content }),
        ...(block.signature === undefined
          ? {}
          : { signature: block.signature }),
        ...(block.tool_changes === undefined
          ? {}
          : {
              tool_changes: block.tool_changes.map((change, i) =>
                encodeToolChange(
                  change,
                  `${path}[${index}].tool_changes[${i}]`,
                  losses,
                ),
              ),
            }),
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (block.type === "text") {
      if (block.signature !== undefined)
        losses.push(
          loss(`${path}[${index}].signature`, "signature", "unmapped-field"),
        );
      losses.push(...phaseOmissions(`${path}[${index}].phase`, block.phase));
      let rawCitations: JsonValue[] | undefined;
      if (block.citations && block.citations.length > 0) {
        let hasOpenAI = false;
        const wireCites: JsonValue[] = [];
        for (let cIdx = 0; cIdx < block.citations.length; cIdx += 1) {
          const c = block.citations[cIdx]!;
          if (c.source === "openai") {
            hasOpenAI = true;
            continue;
          }
          if (c.source !== "anthropic") {
            throw new OxaError(
              "invalid-input",
              `unknown citation source: ${c.source}`,
            );
          }
          validateCitationValue(c.value);
          const parsed = parseJson(c.value) as JsonObject;
          if (isRequest) {
            const mutable = { ...parsed };
            if (mutable.file_id !== undefined && mutable.file_id !== null) {
              losses.push({
                path: `${path}[${index}].citations[${cIdx}].file_id`,
                field: "file_id",
                reason: "unmapped-field",
                detail:
                  "response citation file_id has no request-side representation",
              });
            }
            delete (mutable as Record<string, JsonValue>).file_id;
            wireCites.push(mutable);
          } else {
            wireCites.push(parsed);
          }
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
        if (wireCites.length > 0) {
          rawCitations = wireCites;
        }
      }
      output.push({
        type: "text",
        text: block.text,
        ...(rawCitations && rawCitations.length > 0
          ? { citations: rawCitations }
          : {}),
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (block.type === "encrypted_content") {
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: ENCRYPTED_CONTENT_LOSS_DETAIL,
      });
      continue;
    } else if (block.type === "redacted_thinking") {
      output.push({
        type: "redacted_thinking",
        data: block.data,
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (block.type === "thinking") {
      losses.push(
        ...thinkingKindOmissions(`${path}[${index}].kind`, block.kind),
      );
      let signature = block.signature;
      let rejected = false;
      if (isRequest && gate !== undefined && messageIndex !== undefined) {
        const resolved = gate.resolve(
          requestSignatureRef(messageIndex, index),
          block,
          `${path}[${index}]`,
        );
        if (resolved.loss !== undefined) {
          losses.push(resolved.loss);
          rejected = true;
        }
        signature = resolved.signature === "" ? undefined : resolved.signature;
      }
      output.push({
        type: "thinking",
        thinking: block.thinking,
        ...(signature === undefined ? {} : { signature }),
        ...(cc ? { cache_control: cc } : {}),
      });
      if (
        !rejected &&
        (block.signature === undefined || block.signature === "")
      )
        losses.push({
          path: `${path}[${index}]`,
          field: "signature",
          reason: "degraded",
          detail: "unsigned thinking block; Anthropic may reject on replay",
        });
    } else if (block.type === "image") {
      const image = encodeImage(block);
      if (image === undefined)
        losses.push(loss(`${path}[${index}]`, "image", "unsupported-semantic"));
      else output.push({ ...image, ...(cc ? { cache_control: cc } : {}) });
    } else if (block.type === "audio") {
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: "audio input has no representation on the target face",
      });
    } else if (block.type === "document") {
      if (!isRequest) {
        losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
        continue;
      }
      const doc = encodeDocument(
        block as DocumentBlock,
        `${path}[${index}]`,
        losses,
      );
      if (doc !== undefined)
        output.push({ ...doc, ...(cc ? { cache_control: cc } : {}) });
    } else if (block.type === "tool_use") {
      if (block.signature !== undefined)
        losses.push(
          loss(`${path}[${index}].signature`, "signature", "unmapped-field"),
        );
      const value = parseJson(block.input);
      const inputPath = `${path}[${index}].input`;
      output.push({
        type: "tool_use",
        id: block.id,
        name: block.name,
        input: withSourceText(object(value, inputPath), block.input),
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (block.type === "tool_result") {
      const content: JsonValue[] = [];
      for (let child = 0; child < block.content.length; child += 1) {
        const nested = block.content[child]!;
        const nestedCc = getBlockCacheControl(nested);
        if (nested.type === "redacted_thinking") {
          fail(
            `${path}[${index}].content[${child}]: redacted_thinking is not permitted in tool_result`,
          );
        }
        if (nested.type === "encrypted_content") {
          fail(
            `${path}[${index}].content[${child}]: encrypted_content is not permitted in tool_result`,
          );
        }
        if (nested.type === "text") {
          if (nested.signature !== undefined)
            losses.push(
              loss(
                `${path}[${index}].content[${child}].signature`,
                "signature",
                "unmapped-field",
              ),
            );
          losses.push(
            ...phaseOmissions(
              `${path}[${index}].content[${child}].phase`,
              nested.phase,
            ),
          );
          if (nested.citations && nested.citations.length > 0) {
            fail(
              `${path}[${index}].content[${child}].citations: citations are not permitted in tool_result`,
            );
          }
          content.push({
            type: "text",
            text: nested.text,
            ...(nestedCc ? { cache_control: nestedCc } : {}),
          });
        } else if (nested.type === "image") {
          const image = encodeImage(nested);
          if (image === undefined)
            losses.push(
              loss(
                `${path}[${index}].content[${child}]`,
                "image",
                "unsupported-semantic",
              ),
            );
          else
            content.push({
              ...image,
              ...(nestedCc ? { cache_control: nestedCc } : {}),
            });
        } else if (nested.type === "audio") {
          losses.push({
            path: `${path}[${index}].content[${child}]`,
            field: "type",
            reason: "unsupported-semantic",
            detail: "audio input has no representation on the target face",
          });
        } else if (nested.type === "document") {
          const doc = encodeDocument(
            nested as DocumentBlock,
            `${path}[${index}].content[${child}]`,
            losses,
          );
          if (doc !== undefined)
            content.push({
              ...doc,
              ...(nestedCc ? { cache_control: nestedCc } : {}),
            });
        } else if (nested.type === "tool_reference") {
          if (!(nested as ToolReferenceBlock).tool_name) {
            fail(`${path}[${index}].content[${child}].tool_name is required`);
          }
          content.push({
            type: "tool_reference",
            tool_name: (nested as ToolReferenceBlock).tool_name,
            ...(nestedCc ? { cache_control: nestedCc } : {}),
          });
        } else
          losses.push(
            loss(
              `${path}[${index}].content[${child}]`,
              "content",
              "unsupported-semantic",
            ),
          );
      }
      output.push({
        type: "tool_result",
        tool_use_id: block.tool_use_id,
        content,
        ...(block.status !== undefined
          ? { status: block.status }
          : block.is_error === undefined
            ? {}
            : { is_error: block.is_error }),
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (block.type === "custom_tool_use") {
      output.push({
        type: "tool_use",
        id: block.id,
        name: block.name,
        input: { input: block.input },
      });
    } else if (block.type === "custom_tool_result") {
      if (typeof block.output === "string") {
        output.push({
          type: "tool_result",
          tool_use_id: block.tool_use_id,
          content: block.output,
          ...(block.status === undefined ? {} : { status: block.status }),
          ...(cc ? { cache_control: cc } : {}),
        });
      } else {
        const content: JsonValue[] = [];
        for (let child = 0; child < block.output.length; child += 1) {
          const nested = block.output[child]!;
          const nestedCc = getBlockCacheControl(nested);
          if (nested.type === "text") {
            losses.push(
              ...phaseOmissions(
                `${path}[${index}].output[${child}].phase`,
                nested.phase,
              ),
            );
            content.push({
              type: "text",
              text: nested.text,
              ...(nestedCc ? { cache_control: nestedCc } : {}),
            });
          } else if (nested.type === "image") {
            const image = encodeImage(nested);
            if (image !== undefined)
              content.push({
                ...image,
                ...(nestedCc ? { cache_control: nestedCc } : {}),
              });
          } else if (nested.type === "audio")
            losses.push({
              path: `${path}[${index}].output[${child}]`,
              field: "type",
              reason: "unsupported-semantic",
              detail: "audio input has no representation on the target face",
            });
        }
        output.push({
          type: "tool_result",
          tool_use_id: block.tool_use_id,
          content,
          ...(block.status === undefined ? {} : { status: block.status }),
          ...(cc ? { cache_control: cc } : {}),
        });
      }
    } else if (block.type === "refusal") {
      if (isRequest) {
        losses.push({
          path: `${path}[${index}]`,
          field: "type",
          reason: "unsupported-semantic",
          detail:
            "Anthropic does not support refusal content blocks in request history",
        });
      }
      continue;
    } else if (block.type === "server_tool_use") {
      output.push({
        type: "server_tool_use",
        id: block.id,
        name: "web_search",
        input: parseJson(block.input),
        ...(block.caller === undefined
          ? {}
          : { caller: parseJson(block.caller) }),
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (block.type === "web_search_tool_result") {
      output.push({
        type: "web_search_tool_result",
        tool_use_id: block.tool_use_id,
        content: parseJson(block.content),
        ...(block.caller === undefined
          ? {}
          : { caller: parseJson(block.caller) }),
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (block.type === "tool_reference") {
      if (!(block as ToolReferenceBlock).tool_name) {
        fail(`${path}[${index}].tool_name is required`);
      }
      output.push({
        type: "tool_reference",
        tool_name: (block as ToolReferenceBlock).tool_name,
        ...(cc ? { cache_control: cc } : {}),
      });
    } else if (
      block.type === "apply_patch_tool_use" ||
      block.type === "apply_patch_tool_result" ||
      block.type === "web_search_call"
    ) {
      losses.push(loss(`${path}[${index}]`, "type", "unsupported-semantic"));
    } else if (block.type === "compaction_item") {
      losses.push({
        path: `${path}[${index}]`,
        field: "type",
        reason: "unsupported-semantic",
        detail: COMPACTION_ITEM_LOSS_DETAIL,
      });
    }
  }
  return output;
}

function decodeDocumentContent(
  raw: JsonValue | undefined,
  present: boolean,
  path: string,
  losses: Loss[],
): DocumentBlock | undefined {
  if (!present) fail(`${path}.source.content is required`);
  if (raw === null || (typeof raw !== "string" && !isJsonArray(raw)))
    fail(`${path}.source.content must be a string or array`);
  if (typeof raw === "string") {
    if (raw === "") fail(`${path}.source.content is required`);
    return { type: "document", content_text: raw };
  }
  if (raw.length === 0) fail(`${path}.source.content is required`);
  const blocks: (TextBlock | ImageBlock)[] = [];
  for (let i = 0; i < raw.length; i += 1) {
    const item = raw[i];
    const itemPath = `${path}.source.content[${i}]`;
    if (
      item === null ||
      typeof item !== "object" ||
      isJsonArray(item) ||
      isJsonNumber(item)
    )
      return undefined;
    if (item.type === "text") {
      let cites: TextCitation[] | undefined;
      if (item.citations !== undefined) {
        cites = decodeAnthropicTextCitations(
          item.citations,
          `${itemPath}.citations`,
          losses,
          true,
        );
      }
      const itemNative = attachBlockCacheControl(item, itemPath, losses);
      blocks.push({
        type: "text",
        text: string(item.text, `${itemPath}.text`),
        ...(cites && cites.length > 0 ? { citations: cites } : {}),
        ...(itemNative ? { native: itemNative } : {}),
      });
    } else if (item.type === "image") {
      const image = decodeDocumentContentImage(
        item.source,
        `${itemPath}.source`,
      );
      if (image === undefined) return undefined;
      const itemNative = attachBlockCacheControl(item, itemPath, losses);
      blocks.push(itemNative ? { ...image, native: itemNative } : image);
    } else return undefined;
  }
  return { type: "document", content: blocks };
}

function decodeDocumentContentImage(
  sourceValue: JsonValue | undefined,
  path: string,
): ImageBlock | undefined {
  const source = object(sourceValue, path);
  if (source.type !== undefined && typeof source.type !== "string")
    fail(`${path}.type must be a string`);
  if (source.type === "base64") {
    const mediaType = string(source.media_type, `${path}.media_type`);
    if (mediaType === "") fail(`${path}.media_type is required`);
    const data = string(source.data, `${path}.data`);
    if (data === "") fail(`${path}.data is required`);
    return { type: "image", media_type: mediaType, data };
  }
  if (source.type === "url") {
    const url = string(source.url, `${path}.url`);
    if (url === "") fail(`${path}.url is required`);
    return { type: "image", url };
  }
  return undefined;
}

function encodeDocumentContentItem(
  block: Block,
  path: string,
  losses: Loss[],
): JsonObject | undefined {
  if (block.type === "text") {
    if (block.signature !== undefined)
      losses.push(loss(`${path}.signature`, "signature", "unmapped-field"));
    losses.push(...phaseOmissions(`${path}.phase`, block.phase));
    let rawCitations: JsonValue[] | undefined;
    if (block.citations && block.citations.length > 0) {
      const wireCites: JsonValue[] = [];
      let hasOpenAI = false;
      for (let cIdx = 0; cIdx < block.citations.length; cIdx += 1) {
        const c = block.citations[cIdx]!;
        if (c.source === "openai") {
          hasOpenAI = true;
          continue;
        }
        if (c.source !== "anthropic") {
          throw new OxaError(
            "invalid-input",
            `unknown citation source: ${c.source}`,
          );
        }
        validateCitationValue(c.value);
        const parsed = parseJson(c.value) as JsonObject;
        const mutable = { ...parsed };
        if (mutable.file_id !== undefined && mutable.file_id !== null) {
          losses.push({
            path: `${path}.citations[${cIdx}].file_id`,
            field: "file_id",
            reason: "unmapped-field",
            detail:
              "response citation file_id has no request-side representation",
          });
        }
        delete (mutable as Record<string, JsonValue>).file_id;
        wireCites.push(mutable);
      }
      if (hasOpenAI) {
        losses.push({
          path: `${path}.citations`,
          field: "citations",
          reason: "unsupported-semantic",
          detail:
            "openai text annotations; the target face cannot preserve source locations and replay metadata",
        });
      }
      if (wireCites.length > 0) rawCitations = wireCites;
    }
    const cc = getBlockCacheControl(block);
    return {
      type: "text",
      text: block.text,
      ...(rawCitations && rawCitations.length > 0
        ? { citations: rawCitations }
        : {}),
      ...(cc ? { cache_control: cc } : {}),
    };
  }
  if (block.type !== "image") return undefined;
  const image = encodeImage(block);
  if (image === undefined) return undefined;
  const cc = getBlockCacheControl(block);
  return cc ? { ...image, cache_control: cc } : image;
}

function encodeImage(image: ImageBlock): JsonObject | undefined {
  if (image.data !== undefined && image.url !== undefined) return undefined;
  if (image.data !== undefined && image.media_type !== undefined)
    return {
      type: "image",
      source: {
        type: "base64",
        media_type: image.media_type,
        data: image.data,
      },
    };
  if (image.url !== undefined && image.media_type === undefined)
    return {
      type: "image",
      source: { type: "url", url: image.url },
    };
  return undefined;
}

function encodeDocument(
  doc: DocumentBlock,
  path: string,
  losses: Loss[],
): JsonObject | undefined {
  let source: JsonObject;
  const hasData = typeof doc.data === "string" && doc.data.length > 0;
  const hasUrl = typeof doc.url === "string" && doc.url.length > 0;
  const hasFile = typeof doc.file_id === "string" && doc.file_id.length > 0;
  const hasText = typeof doc.text === "string" && doc.text.length > 0;
  const hasContentText =
    typeof doc.content_text === "string" && doc.content_text.length > 0;
  const hasContent = doc.content !== undefined && doc.content.length > 0;
  const sourceCount =
    (hasData ? 1 : 0) +
    (hasUrl ? 1 : 0) +
    (hasFile ? 1 : 0) +
    (hasText ? 1 : 0) +
    (hasContentText ? 1 : 0) +
    (hasContent ? 1 : 0);
  if (sourceCount !== 1) {
    losses.push({
      path,
      field: "document",
      reason: "unsupported-semantic",
      detail:
        "document must contain exactly one of data, url, file_id, text, content_text, or content",
    });
    return undefined;
  }
  if (hasData) {
    if (typeof doc.media_type !== "string" || doc.media_type.length === 0) {
      losses.push({
        path,
        field: "document",
        reason: "unsupported-semantic",
        detail: "base64 document data requires media_type",
      });
      return undefined;
    }
    source = { type: "base64", media_type: doc.media_type, data: doc.data };
  } else if (hasUrl) {
    if (doc.media_type !== undefined && doc.media_type.length > 0) {
      losses.push({
        path,
        field: "document",
        reason: "unsupported-semantic",
        detail: "url document must not carry media_type",
      });
      return undefined;
    }
    source = { type: "url", url: doc.url };
  } else if (hasFile) {
    if (doc.media_type !== undefined && doc.media_type.length > 0) {
      losses.push({
        path,
        field: "document",
        reason: "unsupported-semantic",
        detail: "file document must not carry media_type",
      });
      return undefined;
    }
    source = { type: "file", file_id: doc.file_id as string };
  } else if (hasText) {
    if (doc.media_type !== "text/plain") {
      losses.push({
        path,
        field: "document",
        reason: "unsupported-semantic",
        detail: "plain-text document requires media_type text/plain",
      });
      return undefined;
    }
    source = { type: "text", media_type: doc.media_type, data: doc.text };
  } else if (hasContentText) {
    if (doc.media_type !== undefined && doc.media_type.length > 0) {
      losses.push({
        path,
        field: "document",
        reason: "unsupported-semantic",
        detail: "content document must not carry media_type",
      });
      return undefined;
    }
    source = { type: "content", content: doc.content_text };
  } else {
    if (doc.media_type !== undefined && doc.media_type.length > 0) {
      losses.push({
        path,
        field: "document",
        reason: "unsupported-semantic",
        detail: "content document must not carry media_type",
      });
      return undefined;
    }
    const items: JsonValue[] = [];
    const itemLosses: Loss[] = [];
    for (let i = 0; i < doc.content!.length; i += 1) {
      const item = encodeDocumentContentItem(
        doc.content![i]!,
        `${path}.content[${i}]`,
        itemLosses,
      );
      if (item === undefined) {
        losses.push({
          path,
          field: "document",
          reason: "unsupported-semantic",
          detail: "document content item must be a text or image block",
        });
        return undefined;
      }
      items.push(item);
    }
    losses.push(...itemLosses);
    source = { type: "content", content: items };
  }
  let out: JsonObject = { type: "document", source };
  for (const n of doc.native ?? []) {
    if (n.source !== NATIVE_SOURCE_ANTHROPIC) continue;
    try {
      const parsed = JSON.parse(n.value) as unknown;
      if (n.kind === "document_title" && typeof parsed === "string") {
        out = { ...out, title: parsed };
      } else if (n.kind === "document_context" && typeof parsed === "string") {
        out = { ...out, context: parsed };
      } else if (
        n.kind === "document_citations" &&
        typeof parsed === "object" &&
        parsed !== null &&
        !Array.isArray(parsed)
      ) {
        out = { ...out, citations: parsed as JsonValue };
      }
    } catch {
      // malformed annotation values are unreachable for validated IR
    }
  }
  return out;
}

function decodeToolChoice(
  value: JsonValue | undefined,
  losses: Loss[],
  customTools?: ReadonlySet<string>,
  nativeTools?: ReadonlySet<string>,
): ToolChoice | undefined {
  if (value === undefined || value === null) return undefined;
  const choice = object(value, "tool_choice");
  const type = string(choice.type, "tool_choice.type");
  let disableParallel: boolean | undefined = undefined;
  if (choice.disable_parallel_tool_use !== undefined) {
    if (typeof choice.disable_parallel_tool_use !== "boolean") {
      fail("tool_choice.disable_parallel_tool_use must be a boolean");
    }
    if (type === "none") {
      fail(
        "anthropic: cannot specify disable_parallel_tool_use with tool_choice type none",
      );
    }
    disableParallel = choice.disable_parallel_tool_use;
  }
  if (type === "auto" || type === "any" || type === "none")
    return {
      mode: type,
      ...(disableParallel !== undefined
        ? { disable_parallel: disableParallel }
        : {}),
    };
  if (type === "tool") {
    const name = string(choice.name, "tool_choice.name");
    return {
      mode: "tool",
      name,
      ...(nativeTools?.has(name)
        ? { tool_type: "native" as const }
        : customTools?.has(name)
          ? { tool_type: "custom" as const }
          : {}),
      ...(disableParallel !== undefined
        ? { disable_parallel: disableParallel }
        : {}),
    };
  }
  losses.push(loss("tool_choice", "tool_choice", "unsupported-semantic"));
  return undefined;
}

function encodeToolChoice(
  value: ToolChoice | undefined,
  losses: Loss[],
): JsonObject | undefined {
  if (value === undefined) return undefined;
  let out: JsonObject | undefined;
  if (value.mode === "tool") {
    if (value.tool_type === "custom" || value.tool_type === "native") {
      if (value.name === "") fail("tool_choice.name must not be empty");
      out = { type: "tool", name: value.name };
    } else if (value.tool_type === "apply_patch") {
      losses.push(loss("tool_choice", "tool_choice", "unsupported-semantic"));
      return undefined;
    } else {
      if (value.name === "") fail("tool_choice.name must not be empty");
      out = { type: "tool", name: value.name };
    }
  } else {
    out = { type: value.mode };
  }
  if (out !== undefined && value.disable_parallel !== undefined) {
    if (value.mode === "none") {
      losses.push({
        path: "tool_choice",
        field: "disable_parallel_tool_use",
        reason: "unsupported-semantic",
        detail:
          "Anthropic does not support disable_parallel_tool_use with tool_choice type none",
      });
    } else {
      out = { ...out, disable_parallel_tool_use: value.disable_parallel };
    }
  }
  return out;
}

function anthropicMetadata(
  value: JsonValue | undefined,
  losses: Loss[],
): Record<string, string> | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "object" || Array.isArray(value) || isJsonNumber(value))
    fail("anthropic: metadata must be an object");
  const out: Record<string, string> = Object.create(null);
  for (const [key, child] of Object.entries(value)) {
    if (key.length === 0) fail("anthropic: metadata key cannot be empty");
    if (key === "user_id") {
      if (typeof child !== "string")
        fail("anthropic: metadata.user_id must be a string");
      out.user_id = child;
      continue;
    }
    losses.push({
      path: `metadata.${key}`,
      field: key,
      reason: "unmapped-field",
      detail:
        "Anthropic request metadata only preserves user_id; this key is dropped.",
    });
  }
  return out.user_id !== undefined ? { user_id: out.user_id } : undefined;
}

function encodeAnthropicMetadata(
  metadata: Readonly<Record<string, string>> | undefined,
  losses: Loss[],
): Record<string, string> | undefined {
  if (metadata === undefined) return undefined;
  let userID: string | undefined;
  for (const key of Object.keys(metadata).sort()) {
    if (key.length === 0) fail("anthropic: metadata key cannot be empty");
    if (key === "user_id") {
      userID = metadata[key];
      continue;
    }
    losses.push({
      path: `metadata.${key}`,
      field: key,
      reason: "unmapped-field",
      detail:
        "Anthropic request metadata only preserves user_id; this IR metadata key is dropped.",
    });
  }
  return userID === undefined ? undefined : { user_id: userID };
}

function loss(path: string, field: string, reason: LossReason): Loss {
  return { path, field, reason };
}
function optionalArray(
  value: JsonValue | undefined,
  name: string,
): readonly JsonValue[] {
  return value === undefined || value === null ? [] : array(value, name);
}
function strings(
  value: JsonValue | undefined,
  name: string,
): readonly string[] {
  return array(value, name).map((entry) => string(entry, name));
}
function toolInputText(value: JsonValue, name: string): JsonText {
  const source = string(value, name);
  try {
    object(parseJson(source), name);
  } catch {
    fail(`${name} must encode an object`);
  }
  return jsonText(source);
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
  return value as JsonObject;
}
function string(value: JsonValue | undefined, name: string): string {
  if (typeof value !== "string") fail(`${name} must be a string`);
  return value;
}
function nonEmptyString(value: JsonValue | undefined, name: string): string {
  const result = string(value, name);
  if (result.length === 0) fail(`${name} must not be empty`);
  return result;
}
function boolean(value: JsonValue | undefined, name: string): boolean {
  if (typeof value !== "boolean") fail(`${name} must be a boolean`);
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
  throw new OxaError("type-violation", `anthropic: ${message}`);
}

function objectOrThrow(value: JsonValue, name: string): JsonObject {
  if (
    value === null ||
    typeof value !== "object" ||
    Array.isArray(value) ||
    isJsonNumber(value)
  )
    fail(`${name} must be an object`);
  return value as JsonObject;
}

export function decodeAnthropicTextCitations(
  value: JsonValue | undefined,
  path: string,
  losses: Loss[],
  isRequest: boolean,
): TextCitation[] | undefined {
  if (value === undefined || value === null) return undefined;
  if (!Array.isArray(value)) {
    fail(`${path} must be an array`);
  }
  if (value.length === 0) return undefined;
  const cites: TextCitation[] = [];
  for (let i = 0; i < value.length; i++) {
    const itemPath = `${path}[${i}]`;
    const obj = object(value[i], itemPath);
    const rawType = obj.type;
    if (rawType === undefined || rawType === null) {
      fail(`${itemPath}.type is required`);
    }
    if (typeof rawType !== "string") {
      fail(`${itemPath}.type must be a string`);
    }

    const cleanObj: Record<string, any> = { type: rawType };
    switch (rawType) {
      case "char_location": {
        const text = string(obj.cited_text, `${itemPath}.cited_text`);
        const docIdx = integerNumber(
          obj.document_index,
          `${itemPath}.document_index`,
        );
        if (docIdx < 0) fail(`${itemPath}.document_index must be non-negative`);
        const title = nullableString(
          obj.document_title,
          `${itemPath}.document_title`,
        );
        const start = integerNumber(
          obj.start_char_index,
          `${itemPath}.start_char_index`,
        );
        if (start < 0)
          fail(`${itemPath}.start_char_index must be non-negative`);
        const end = integerNumber(
          obj.end_char_index,
          `${itemPath}.end_char_index`,
        );
        if (end <= start)
          fail(
            `${itemPath}.end_char_index must be greater than start_char_index`,
          );
        let fid: string | null | undefined;
        if (obj.file_id !== undefined) {
          fid = nullableString(obj.file_id, `${itemPath}.file_id`);
        }
        cleanObj.cited_text = text;
        cleanObj.document_index = docIdx;
        cleanObj.document_title = title;
        cleanObj.start_char_index = start;
        cleanObj.end_char_index = end;
        if (fid !== undefined) cleanObj.file_id = fid;
        break;
      }
      case "page_location": {
        const text = string(obj.cited_text, `${itemPath}.cited_text`);
        const docIdx = integerNumber(
          obj.document_index,
          `${itemPath}.document_index`,
        );
        if (docIdx < 0) fail(`${itemPath}.document_index must be non-negative`);
        const title = nullableString(
          obj.document_title,
          `${itemPath}.document_title`,
        );
        const start = integerNumber(
          obj.start_page_number,
          `${itemPath}.start_page_number`,
        );
        if (start < 1) fail(`${itemPath}.start_page_number must be at least 1`);
        const end = integerNumber(
          obj.end_page_number,
          `${itemPath}.end_page_number`,
        );
        if (end < start)
          fail(`${itemPath}.end_page_number must be >= start_page_number`);
        let fid: string | null | undefined;
        if (obj.file_id !== undefined) {
          fid = nullableString(obj.file_id, `${itemPath}.file_id`);
        }
        cleanObj.cited_text = text;
        cleanObj.document_index = docIdx;
        cleanObj.document_title = title;
        cleanObj.start_page_number = start;
        cleanObj.end_page_number = end;
        if (fid !== undefined) cleanObj.file_id = fid;
        break;
      }
      case "content_block_location": {
        const text = string(obj.cited_text, `${itemPath}.cited_text`);
        const docIdx = integerNumber(
          obj.document_index,
          `${itemPath}.document_index`,
        );
        if (docIdx < 0) fail(`${itemPath}.document_index must be non-negative`);
        const title = nullableString(
          obj.document_title,
          `${itemPath}.document_title`,
        );
        const start = integerNumber(
          obj.start_block_index,
          `${itemPath}.start_block_index`,
        );
        if (start < 0)
          fail(`${itemPath}.start_block_index must be non-negative`);
        const end = integerNumber(
          obj.end_block_index,
          `${itemPath}.end_block_index`,
        );
        if (end <= start)
          fail(
            `${itemPath}.end_block_index must be greater than start_block_index`,
          );
        let fid: string | null | undefined;
        if (obj.file_id !== undefined) {
          fid = nullableString(obj.file_id, `${itemPath}.file_id`);
        }
        cleanObj.cited_text = text;
        cleanObj.document_index = docIdx;
        cleanObj.document_title = title;
        cleanObj.start_block_index = start;
        cleanObj.end_block_index = end;
        if (fid !== undefined) cleanObj.file_id = fid;
        break;
      }
      case "web_search_result_location": {
        cleanObj.cited_text = string(obj.cited_text, `${itemPath}.cited_text`);
        cleanObj.encrypted_index = string(
          obj.encrypted_index,
          `${itemPath}.encrypted_index`,
        );
        cleanObj.title = nullableString(obj.title, `${itemPath}.title`);
        cleanObj.url = string(obj.url, `${itemPath}.url`);
        break;
      }
      case "search_result_location": {
        cleanObj.cited_text = string(obj.cited_text, `${itemPath}.cited_text`);
        const sIdx = integerNumber(
          obj.search_result_index,
          `${itemPath}.search_result_index`,
        );
        if (sIdx < 0)
          fail(`${itemPath}.search_result_index must be non-negative`);
        cleanObj.search_result_index = sIdx;
        cleanObj.source = string(obj.source, `${itemPath}.source`);
        cleanObj.title = nullableString(obj.title, `${itemPath}.title`);
        const start = integerNumber(
          obj.start_block_index,
          `${itemPath}.start_block_index`,
        );
        if (start < 0)
          fail(`${itemPath}.start_block_index must be non-negative`);
        const end = integerNumber(
          obj.end_block_index,
          `${itemPath}.end_block_index`,
        );
        if (end <= start)
          fail(
            `${itemPath}.end_block_index must be greater than start_block_index`,
          );
        cleanObj.start_block_index = start;
        cleanObj.end_block_index = end;
        break;
      }
      default:
        losses.push({
          path: itemPath,
          field: "type",
          reason: "unsupported-semantic",
          detail: `unsupported citation type "${rawType}"`,
        });
        continue;
    }

    const extraKeys = Object.keys(obj)
      .filter((k) => !(k in cleanObj))
      .sort();
    for (const k of extraKeys) {
      losses.push({
        path: `${itemPath}.${k}`,
        field: k,
        reason: "unmapped-field",
      });
    }

    const sortedKeys = Object.keys(cleanObj).sort();
    const sortedObj: Record<string, any> = {};
    for (const k of sortedKeys) {
      sortedObj[k] = cleanObj[k];
    }

    cites.push({
      source: "anthropic",
      value: JSON.stringify(sortedObj),
    });
  }
  return cites.length > 0 ? cites : undefined;
}

function nullableString(
  value: JsonValue | undefined,
  path: string,
): string | null {
  if (value === undefined) fail(`${path} is required`);
  if (value === null) return null;
  if (typeof value !== "string") fail(`${path} must be a string or null`);
  return value;
}

function integerNumber(value: JsonValue | undefined, path: string): number {
  if (value === undefined || value === null) fail(`${path} is required`);
  if (typeof value === "number") {
    if (!Number.isInteger(value)) fail(`${path} must be an integer`);
    return value;
  }
  if (isJsonNumber(value)) {
    if (!value.isInteger) fail(`${path} must be an integer`);
    return Number(value.token);
  }
  fail(`${path} must be an integer`);
}
