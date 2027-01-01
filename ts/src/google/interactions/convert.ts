import { OxaError } from "../../error.js";
import type {
  Block,
  Message,
  NativeAnnotation,
  Request,
  Response,
  Tool,
  ToolChange,
  ToolChangeGroup,
  ToolChangePart,
  Usage,
} from "../../ir/types.js";
import {
  canonicalJson,
  fromValue,
  integer,
  isJsonArray,
  isJsonNumber,
  jsonText,
  parseJson,
  sourceTextOf,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import type {
  ConversionResult,
  Loss,
  StrictConversionResult,
} from "../../loss.js";
import {
  classifyToolCalls,
  planStrictRequest,
  requestSignatureGate,
  requestSignatureRef,
  responseSignatureBindings,
  SCHEMA_TARGET_JSON_SCHEMA,
  terminalNotEncodableLoss,
  validateTerminal,
  validateToolChangeAvailability,
  COMPACTION_ITEM_LOSS_DETAIL,
  type ConversionResultWithSignatureBindings,
  type ConversionResultWithTerminal,
  type SignatureBinding,
  type SignatureGate,
  type SignatureOrigin,
  type Terminal,
} from "../../ir/index.js";
import { orderJsonLosses } from "../../json/loss-order.js";
import {
  audioNativeOmissionLosses,
  RESUMPTION_LOSS_DETAIL,
} from "../../ir/native.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";
import {
  phaseOmissions,
  thinkingKindOmissions,
  cacheWriteUsageOmissions,
  validateBlockStandardFields,
  validateUsage,
  hasRunningToolResults,
} from "../../ir/index.js";

export interface InteractionsOptions {
  readonly modelMapper?: ModelMapper;
  /** Enables the non-document terminal companion on the streaming decoder
   * and encoder. */
  readonly terminalFacts?: boolean;
  /** Declares the protocol of unbound request signatures. */
  readonly expectedSignatureOrigin?: SignatureOrigin;
  /** Opts request decode and encode into Interactions input audio
   * (spec/19 N-AUD-5). Off by default. */
  readonly inputAudio?: boolean;
}

export interface InteractionsEncodeOptions extends InteractionsOptions {
  /** Selects checked request encoding with these request-position bindings. */
  readonly signatureBindings?: readonly SignatureBinding[];
}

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
const steps = new Set([
  ...servers,
  "user_input",
  "model_output",
  "thought",
  "function_call",
  "function_result",
  "system_input",
]);

function fail(message: string): never {
  throw new OxaError("type-violation", message);
}

function citationLossAt(path: string): Loss {
  return loss(
    path,
    "citations",
    "unsupported-semantic",
    "Interactions has no text citation representation",
  );
}
function obj(value: JsonValue | undefined, path: string): JsonObject {
  if (
    value == null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    fail(`interactions: ${path} must be an object`);
  return value;
}
function list(
  value: JsonValue | undefined,
  path: string,
): readonly JsonValue[] {
  if (!isJsonArray(value)) fail(`interactions: ${path} must be an array`);
  return value;
}
function text(value: JsonValue | undefined, path: string): string {
  if (typeof value !== "string") fail(`interactions: ${path} must be a string`);
  return value;
}
function loss(
  path: string,
  field: string,
  reason: Loss["reason"],
  detail: string,
): Loss {
  return { path, field, reason, detail };
}

export function auditUnknown(
  obj: JsonObject,
  known: readonly string[],
  path: string,
  losses: Loss[],
): void {
  for (const key of Object.keys(obj)) {
    if (known.includes(key)) continue;
    const target = path === "" ? key : `${path}.${key}`;
    losses.push(
      loss(
        target,
        key,
        "unmapped-field",
        `Interactions ${key} has no IR equivalent`,
      ),
    );
  }
}
function num(value: JsonValue, path: string): number {
  if (!isJsonNumber(value)) fail(`interactions: ${path} must be a number`);
  return Number(value.token);
}
function int(value: JsonValue, path: string): bigint {
  if (!isJsonNumber(value) || !value.isInteger)
    fail(`interactions: ${path} must be an integer`);
  return BigInt(value.token);
}
const contentKinds = new Set(["text", "image", "document", "audio", "video"]);

// The message side a step keeps open: assistant steps are model_output,
// thought, and function_call; user steps are user_input and function_result.
// A step of that side joins the currently open message instead of starting a
// new one.
// A step array is recognized by a non-content string `type` at its head, so an
// unknown step reports one loss instead of rejecting the whole input as an
// unknown content type.
function stepLike(value: JsonValue): boolean {
  if (
    value == null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    return false;
  const kind = value.type;
  return (
    typeof kind === "string" &&
    kind !== "" &&
    (steps.has(kind) || !contentKinds.has(kind))
  );
}

export function decodeRequest(
  wire: JsonObject,
  options: InteractionsOptions = {},
): ConversionResult<Request> {
  const losses: Loss[] = [];
  if (typeof wire.model !== "string" || !wire.model)
    fail("interactions: request model is required");
  if (wire.input === undefined) fail("interactions: input is required");
  const { messages, groups } = decodeInput(
    wire.input,
    losses,
    options.inputAudio === true,
  );
  // INV-2: the projection must start with a user message. Interactions has no
  // web-search history exception, so an assistant-first projection is invalid.
  if (!messages.length || messages[0]!.role !== "user")
    fail("interactions: input must begin with a user message (INV-2)");
  validate(messages);
  const generated =
    wire.generation_config === undefined
      ? undefined
      : generation(obj(wire.generation_config, "generation_config"), losses);
  const format =
    wire.response_format === undefined
      ? undefined
      : responseFormat(wire.response_format, losses);
  const params = {
    ...generated?.params,
    ...(format ? { response_format: format } : {}),
  };
  const native = [];
  if (wire.previous_interaction_id !== undefined) {
    const previous = text(
      wire.previous_interaction_id,
      "previous_interaction_id",
    );
    if (!previous)
      fail("interactions: previous_interaction_id must be a non-empty string");
    native.push({
      source: "google",
      kind: "previous_interaction_id",
      value: JSON.stringify(previous),
      omission: {
        field: "previous_interaction_id",
        reason: "unsupported-semantic" as const,
        detail: "Interactions previous_interaction_id has no target equivalent",
      },
    });
    losses.push(
      loss(
        "previous_interaction_id",
        "previous_interaction_id",
        "unsupported-semantic",
        "Interactions previous_interaction_id does not include conversation history",
      ),
    );
  }
  for (const [key, detail] of [
    ["store", "Interactions store has no IR equivalent"],
    [
      "response_mime_type",
      "Interactions response_mime_type is deprecated and has no IR equivalent",
    ],
    [
      "response_modalities",
      "Interactions response_modalities is deprecated and has no IR equivalent",
    ],
  ] as const) {
    if (wire[key] !== undefined)
      losses.push(loss(key, key, "unmapped-field", detail));
  }
  for (const key of Object.keys(wire)) {
    if (
      ![
        "model",
        "system_instruction",
        "input",
        "tools",
        "generation_config",
        "response_format",
        "previous_interaction_id",
        "store",
        "response_mime_type",
        "response_modalities",
      ].includes(key)
    )
      losses.push(
        loss(
          key,
          key,
          "unmapped-field",
          `Interactions ${key} has no IR equivalent`,
        ),
      );
  }
  return {
    value: {
      model: mapModel(options.modelMapper, wire.model),
      ...(wire.system_instruction === undefined
        ? {}
        : {
            system: [
              {
                type: "text",
                text: text(wire.system_instruction, "system_instruction"),
              },
            ],
          }),
      messages,
      ...(groups.length ? { tool_change_groups: groups } : {}),
      ...(wire.tools === undefined ? {} : { tools: tools(wire.tools, losses) }),
      ...(generated?.tool_choice ? { tool_choice: generated.tool_choice } : {}),
      ...(Object.keys(params).length ? { params } : {}),
      ...(native.length ? { native } : {}),
    },
    losses: orderJsonLosses(wire, losses),
  };
}

export function decodeResponse(
  wire: JsonObject,
  options: InteractionsOptions = {},
): ConversionResult<Response> {
  const losses: Loss[] = [];
  if (
    typeof wire.id !== "string" ||
    !wire.id ||
    typeof wire.model !== "string" ||
    !wire.model ||
    typeof wire.status !== "string" ||
    !wire.status
  )
    fail("interactions: response id, model, and status are required");
  const content: Block[] = [];
  let calls = 0;
  for (const [index, step] of (wire.steps === undefined
    ? []
    : list(wire.steps, "steps")
  ).entries()) {
    const decoded = responseStep(
      obj(step, `steps[${index}]`),
      `steps[${index}]`,
      losses,
    );
    // Push one at a time: spreading a raw content array can exceed the
    // call-stack argument limit and drop a valid large response.
    for (const block of decoded.blocks) content.push(block);
    calls += decoded.calls;
  }
  for (const key of Object.keys(wire))
    if (
      ![
        "id",
        "model",
        "status",
        "steps",
        "usage",
        "output_text",
        "output_image",
        "output_audio",
        "output_video",
      ].includes(key)
    )
      losses.push(
        loss(
          key,
          key,
          "unmapped-field",
          `Interactions ${key} has no IR equivalent`,
        ),
      );
  return {
    value: {
      id: wire.id,
      model: mapModel(options.modelMapper, wire.model),
      content,
      stop_reason: statusOf(wire.status, calls, losses),
      usage: usageOf(wire.usage, losses),
    },
    losses: orderJsonLosses(wire, losses),
  };
}

/** Explicit Interactions decode entry returning the non-document terminal
 * companion. The companion comes from the same exact-name status the decoder
 * validated (spec/22 N-IX-13 extension). */
export function decodeResponseWithTerminal(
  wire: JsonObject,
  options: InteractionsOptions = {},
): ConversionResultWithTerminal<Response> {
  const result = decodeResponse(wire, options);
  validateUsage(result.value.usage);
  const status = typeof wire.status === "string" ? wire.status : "";
  return { ...result, terminal: decodeTerminalStatus(status) };
}

export function decodeResponseJSONWithTerminal(
  raw: string,
  options: InteractionsOptions = {},
): ConversionResultWithTerminal<Response> {
  const parsed = parseJson(raw);
  if (
    parsed === null ||
    typeof parsed !== "object" ||
    isJsonArray(parsed) ||
    isJsonNumber(parsed)
  )
    fail("interactions: response must be an object");
  return decodeResponseWithTerminal(parsed as JsonObject, options);
}

/** Explicit Interactions decode entry returning native signature bindings. */
export function decodeResponseWithSignatureBindings(
  wire: JsonObject,
  options: InteractionsOptions = {},
): ConversionResultWithSignatureBindings<Response> {
  const result = decodeResponse(wire, options);
  return {
    ...result,
    bindings: responseSignatureBindings(result.value, "interactions"),
  };
}

export function decodeResponseJSONWithSignatureBindings(
  raw: string,
  options: InteractionsOptions = {},
): ConversionResultWithSignatureBindings<Response> {
  const parsed = parseJson(raw);
  if (
    parsed === null ||
    typeof parsed !== "object" ||
    isJsonArray(parsed) ||
    isJsonNumber(parsed)
  )
    fail("interactions: response must be an object");
  return decodeResponseWithSignatureBindings(parsed as JsonObject, options);
}

export function decodeTerminalStatus(status: string): Terminal | undefined {
  switch (status) {
    case "completed":
      return { category: "completed", native: status };
    case "requires_action":
      return { category: "requires_action", native: status };
    case "failed":
      return { category: "failed", native: status };
    case "cancelled":
      return { category: "cancelled", native: status };
    case "budget_exceeded":
      return { category: "budget_exceeded", native: status };
    case "incomplete":
      return { category: "incomplete", native: status };
    default:
      return undefined;
  }
}

/** encodeRequest with strict schema handling (spec/24 N-SC-2). Interactions
 * needs no response format name. */
export function encodeRequestStrictSchema(
  request: Request,
  options: InteractionsEncodeOptions = {},
): StrictConversionResult<JsonObject> {
  // N-SC-12: structural errors outrank a schema refusal. Probe only when the
  // plan refuses, so a successful strict encode runs once and maps the model
  // once.
  const plan = planStrictRequest(request, SCHEMA_TARGET_JSON_SCHEMA, {
    responseFormatNameRequired: false,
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
  options: InteractionsEncodeOptions = {},
): ConversionResult<JsonObject> {
  if (hasRunningToolResults(request))
    fail(
      'interactions: async tool result "running" has no equivalent on the target face (spec/12 N-AN-24)',
    );
  validateToolChangeAvailability(request);
  const losses: Loss[] = [];
  if (Object.keys(request.metadata ?? {}).length > 0)
    losses.push(
      loss(
        "metadata",
        "metadata",
        "unmapped-field",
        "Interactions has no metadata field",
      ),
    );
  for (const [i] of (request.compaction_items ?? []).entries())
    losses.push(
      loss(
        `compaction_items[${i}]`,
        "type",
        "unsupported-semantic",
        COMPACTION_ITEM_LOSS_DETAIL,
      ),
    );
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
  const gate = requestSignatureGate(
    request,
    "interactions",
    "interactions",
    options,
  );
  const out: Record<string, JsonValue> = {
    model: mapModel(options.modelMapper, request.model),
  };
  if (request.system?.length)
    out.system_instruction = request.system
      .map((block, index) => {
        if (block.role === "developer")
          losses.push(
            loss(
              `system[${index}]`,
              "role",
              "degraded",
              "Interactions has no developer system tier",
            ),
          );
        nativeAnnotationLosses(block.native, `system[${index}].native`, losses);
        return block.text;
      })
      .join("\n\n");
  const requestStepValues = requestSteps(
    request.messages,
    request.tool_change_groups ?? [],
    losses,
    gate,
    options.inputAudio === true,
  );
  if (!requestStepValues.length)
    fail("interactions: request has no encodable input");
  if ((requestStepValues[0] as JsonObject).type !== "user_input")
    fail("interactions: request must begin with a user message (INV-2)");
  out.input = requestStepValues;
  if (request.tools?.length) {
    const encoded = encodeTools(request.tools, losses);
    if (encoded.length) out.tools = encoded;
  }
  const gen = encodeGeneration(request, losses);
  if (Object.keys(gen).length) out.generation_config = gen;
  if (request.params?.response_format) {
    const rf = request.params.response_format;
    if (rf.type === "json_schema" && rf.name !== undefined && rf.name !== "")
      losses.push(
        loss(
          "params.response_format.name",
          "name",
          "unmapped-field",
          "Interactions response format has no name field",
        ),
      );
    if (
      rf.type === "json_schema" &&
      rf.description !== undefined &&
      rf.description !== ""
    )
      losses.push(
        loss(
          "params.response_format.description",
          "description",
          "unmapped-field",
          "Interactions response format has no description field",
        ),
      );
    if (rf.type === "json_schema" && rf.strict !== undefined)
      losses.push(
        loss(
          "params.response_format.strict",
          "strict",
          "unmapped-field",
          "Interactions has no strict field",
        ),
      );
    out.response_format = encodeFormat(rf);
  }
  for (const [index, annotation] of (request.native ?? []).entries()) {
    if (
      annotation.source === "google" &&
      annotation.kind === "previous_interaction_id"
    ) {
      const previous = parseJson(annotation.value);
      if (typeof previous !== "string" || !previous)
        fail("interactions: previous_interaction_id annotation is invalid");
      out.previous_interaction_id = previous;
    } else if (
      request.tool_choice?.disable_parallel !== undefined &&
      annotation.source === "anthropic" &&
      annotation.kind === "disable_parallel_tool_use"
    ) {
      continue;
    } else
      losses.push(
        annotation.omission
          ? loss(
              `native[${index}]`,
              annotation.omission.field,
              annotation.omission.reason,
              annotation.omission.detail ?? "",
            )
          : loss(
              `native[${index}]`,
              annotation.kind,
              "unsupported-semantic",
              `Interactions has no destination for native annotation ${annotation.kind}`,
            ),
      );
  }
  return { value: out as JsonObject, losses };
}

// Usage details the Interactions wire envelope cannot carry, shared by the
// non-streaming response encoder and the streaming encoder.
export function usageLosses(usage: Usage): Loss[] {
  const losses: Loss[] = [];
  if (usage.output_tokens_details?.reasoning_tokens !== undefined)
    losses.push(
      loss(
        "usage.reasoning_tokens",
        "reasoning_tokens",
        "unmapped-field",
        "Interactions reasoning token detail has no confirmed wire field",
      ),
    );
  if (usage.cache_read_input_tokens !== undefined)
    losses.push(
      loss(
        "usage.cache_read_input_tokens",
        "cache_read_input_tokens",
        "unmapped-field",
        "Interactions has no cache read token field",
      ),
    );
  if (usage.cache_creation_input_tokens !== undefined)
    losses.push(
      loss(
        "usage.cache_creation_input_tokens",
        "cache_creation_input_tokens",
        "unmapped-field",
        "Interactions has no cache creation token field",
      ),
    );
  if (usage.input_tokens_details?.cached_tokens !== undefined)
    losses.push(
      loss(
        "usage.cached_tokens",
        "cached_tokens",
        "unmapped-field",
        "Interactions has no cached token detail field",
      ),
    );
  losses.push(...cacheWriteUsageOmissions(usage));
  return losses;
}

export function encodeResponse(
  response: Response,
  options: InteractionsOptions = {},
): ConversionResult<JsonObject> {
  return encodeResponseWithStatus(response, "", options);
}

function encodeResponseWithStatus(
  response: Response,
  statusOverride: string,
  options: InteractionsOptions,
): ConversionResult<JsonObject> {
  validateUsage(response.usage);
  response.content.forEach((block, index) =>
    validateBlockStandardFields(block, `content[${index}]`),
  );
  const losses: Loss[] = [];
  losses.push(...usageLosses(response.usage));
  const steps = responseSteps(response.content, losses);
  const calls = steps.filter(
    (step) => (step as JsonObject).type === "function_call",
  ).length;
  if (response.stop_reason === "tool_use" && calls === 0)
    fail("interactions: tool_use response has no retained function call");
  if (response.stop_reason === "end_turn" && calls > 0)
    fail("interactions: end_turn response contains a function call");
  if (response.resumption !== undefined)
    losses.push(
      loss(
        "stop_details.resumption",
        "resumption",
        "unsupported-semantic",
        RESUMPTION_LOSS_DETAIL,
      ),
    );
  const status =
    statusOverride === "" ? encodeStatus(response.stop_reason) : statusOverride;
  return {
    value: {
      id: response.id,
      model: mapModel(options.modelMapper, response.model),
      status,
      steps,
      usage: {
        total_input_tokens: integer(response.usage.input_tokens),
        total_output_tokens: integer(response.usage.output_tokens),
      },
    },
    losses,
  };
}

/** Explicit Interactions encode entry reading the non-document terminal
 * companion (spec/22 N-IX-13 extension). Refusal returns no document and one
 * response.status loss; the default encoder never reads a companion. */
export function encodeResponseWithTerminal(
  response: Response,
  terminal: Terminal,
  options: InteractionsOptions = {},
): ConversionResult<JsonObject | null> {
  validateTerminal(terminal, response.stop_reason);
  validateUsage(response.usage);
  switch (terminal.category) {
    case "completed":
      return encodeResponse(response, options);
    case "requires_action": {
      const calls = classifyToolCalls(response.content);
      if (!calls.any)
        throw new OxaError(
          "invalid-input",
          "interactions: requires_action terminal has no tool call block",
        );
      if (!calls.function)
        return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
      return encodeResponse(response, options);
    }
    case "failed":
    case "cancelled":
    case "incomplete": {
      const planned: Response = {
        ...response,
        stop_reason: classifyToolCalls(response.content).function
          ? "tool_use"
          : "end_turn",
      };
      return encodeResponseWithStatus(planned, terminal.category, options);
    }
    case "budget_exceeded": {
      // The status enum deprecates BUDGET_EXCEEDED; current Google responses
      // return INCOMPLETE for budget exhaustion.
      const planned: Response = {
        ...response,
        stop_reason: classifyToolCalls(response.content).function
          ? "tool_use"
          : "end_turn",
      };
      return encodeResponseWithStatus(planned, "incomplete", options);
    }
    case "refusal":
      return { value: null, losses: [terminalNotEncodableLoss(terminal)] };
  }
}

function decodeInput(
  value: JsonValue,
  losses: Loss[],
  inputAudio: boolean,
): { messages: Message[]; groups: ToolChangeGroup[] } {
  if (typeof value === "string")
    return {
      messages: [{ role: "user", content: [{ type: "text", text: value }] }],
      groups: [],
    };
  if (isJsonArray(value)) {
    if (!value.length) fail("interactions: input is empty");
    if (stepLike(value[0]!)) {
      const messages: Message[] = [];
      const groups: ToolChangeGroup[] = [];
      let prevKind = "";
      value.forEach((step, index) => {
        const current = obj(step, `input[${index}]`);
        if (index === 0 && current.type === "system_input")
          fail("interactions: input[0] cannot be a system_input step");
        const projected = requestStep(
          current,
          `input[${index}]`,
          messages,
          groups,
          losses,
          prevKind,
          inputAudio,
        );
        // Only a step that projected IR content advances the joining history.
        if (projected) prevKind = current.type as string;
      });
      if (!messages.length)
        fail("interactions: input has no representable content");
      return { messages, groups };
    }
    const content = value.flatMap((item, index) => {
      const block = contentBlock(
        item,
        `input[${index}]`,
        losses,
        false,
        inputAudio,
        true,
      );
      return block ? [block] : [];
    });
    if (!content.length)
      fail("interactions: input has no representable content");
    return { messages: [{ role: "user", content }], groups: [] };
  }
  const single = obj(value, "input");
  if (stepLike(single)) {
    const messages: Message[] = [];
    const groups: ToolChangeGroup[] = [];
    if (single.type === "system_input")
      fail("interactions: input cannot begin with a system_input step");
    requestStep(single, "input", messages, groups, losses, "", inputAudio);
    if (!messages.length)
      fail("interactions: input has no representable content");
    return { messages, groups };
  }
  const block = contentBlock(single, "input", losses, false, inputAudio, true);
  if (!block) fail("interactions: input has no representable content");
  return { messages: [{ role: "user", content: [block] }], groups: [] };
}

function requestStep(
  step: JsonObject,
  path: string,
  messages: Message[],
  groups: ToolChangeGroup[],
  losses: Loss[],
  prevKind: string,
  inputAudio: boolean,
): boolean {
  const kind = text(step.type, `${path}.type`);
  // The message content arrays we build here are mutable even though the
  // Message type exposes them as readonly; append in place to avoid copying the
  // accumulated blocks on every step (quadratic for long histories).
  const appendToOpen = (
    role: "user" | "assistant",
    blocks: readonly Block[],
  ) => {
    const last = messages.at(-1);
    if (last?.role === role) {
      // Push one at a time: a spread call has a maximum-argument limit that a
      // single huge content array can exceed (RangeError); both forms stay
      // linear.
      const target = last.content as Block[];
      for (const block of blocks) target.push(block);
    } else messages.push({ role, content: [...blocks] });
  };
  if (kind === "model_output") {
    const content = contentList(
      step.content,
      `${path}.content`,
      losses,
      false,
      inputAudio,
      false,
    );
    if (content.length) {
      auditUnknown(step, ["type", "content"], path, losses);
      appendToOpen("assistant", content);
      return true;
    }
    return false;
  }
  if (kind === "user_input") {
    const content = contentList(
      step.content,
      `${path}.content`,
      losses,
      false,
      inputAudio,
      true,
    );
    if (content.length) {
      auditUnknown(step, ["type", "content"], path, losses);
      // Join the open user message only inside a tool turn (previous step was
      // function_result); two plain user messages stay separate.
      if (prevKind === "function_result" && messages.at(-1)?.role === "user")
        appendToOpen("user", content);
      else messages.push({ role: "user", content: [...content] });
      return true;
    }
    return false;
  }
  if (kind === "thought") {
    const block = thought(step, path, losses);
    if (block) appendToOpen("assistant", [block]);
    return block !== undefined;
  }
  if (kind === "function_call") {
    appendToOpen("assistant", [call(step, path, losses)]);
    return true;
  }
  if (kind === "function_result") {
    const block = result(step, path, losses);
    if (block) appendToOpen("user", [block]);
    return block !== undefined;
  }
  if (kind === "system_input") {
    groups.push(systemInput(step, path, messages.length, losses, inputAudio));
    return false;
  }
  losses.push(
    loss(
      path,
      "type",
      "unsupported-semantic",
      servers.has(kind)
        ? "Interactions server tool step has no IR equivalent"
        : "Interactions step has no supported IR representation",
    ),
  );
  return false;
}
function systemInput(
  step: JsonObject,
  path: string,
  messageIndex: number,
  losses: Loss[],
  inputAudio: boolean,
): ToolChangeGroup {
  const parts: ToolChangePart[] = [];
  if (step.content !== undefined) {
    list(step.content, `${path}.content`).forEach((item, index) => {
      const itemPath = `${path}.content[${index}]`;
      // A system_input is not user content, so an audio item always takes the
      // N-IX-4 drop detail regardless of the input-audio option.
      if (
        item !== null &&
        typeof item === "object" &&
        !isJsonArray(item) &&
        !isJsonNumber(item) &&
        (item as JsonObject).type === "audio"
      ) {
        losses.push(
          loss(
            itemPath,
            "type",
            "unsupported-semantic",
            "Interactions media has no supported IR representation",
          ),
        );
        return;
      }
      const block = contentBlock(
        item,
        itemPath,
        losses,
        false,
        inputAudio,
        false,
      );
      if (!block) return;
      if (block.type === "text") parts.push({ type: "text", text: block.text });
      else
        losses.push(
          loss(
            itemPath,
            "type",
            "unsupported-semantic",
            "Interactions system_input content has no supported IR representation",
          ),
        );
    });
  }
  if (step.removed_tools !== undefined) {
    list(step.removed_tools, `${path}.removed_tools`).forEach((item, index) => {
      const itemPath = `${path}.removed_tools[${index}]`;
      const entry = obj(item, itemPath);
      if (entry.type !== "function")
        fail(`interactions: ${itemPath} requires type function`);
      const name = text(entry.name, `${itemPath}.name`);
      if (!name) fail(`interactions: ${itemPath} requires a non-empty name`);
      auditUnknown(entry, ["type", "name"], itemPath, losses);
      parts.push({
        type: "tool_change",
        change: { op: "remove", ref: { type: "tool_reference", name } },
      });
    });
  }
  if (step.added_tools !== undefined) {
    list(step.added_tools, `${path}.added_tools`).forEach((item, index) => {
      const itemPath = `${path}.added_tools[${index}]`;
      const entry = obj(item, itemPath);
      if (entry.type !== "function") {
        losses.push(
          loss(
            itemPath,
            "type",
            "unsupported-semantic",
            "Interactions tool has no supported IR representation",
          ),
        );
        return;
      }
      const name = text(entry.name, `${itemPath}.name`);
      if (!name) fail(`interactions: ${itemPath} function requires a name`);
      const parameters = obj(entry.parameters, `${itemPath}.parameters`);
      auditUnknown(
        entry,
        ["type", "name", "description", "parameters"],
        itemPath,
        losses,
      );
      parts.push({
        type: "tool_change",
        change: {
          op: "add",
          tool: {
            name,
            input_schema: parameters,
            ...(typeof entry.description === "string"
              ? { description: entry.description }
              : {}),
          },
        },
      });
    });
  }
  auditUnknown(
    step,
    ["type", "content", "added_tools", "removed_tools"],
    path,
    losses,
  );
  return { message_index: messageIndex, content_index: -1, parts };
}
function responseStep(
  step: JsonObject,
  path: string,
  losses: Loss[],
): { blocks: Block[]; calls: number } {
  const kind = text(step.type, `${path}.type`);
  if (kind === "user_input" || kind === "function_result")
    fail(`interactions: ${path} ${kind} is not response content`);
  if (kind === "model_output") {
    const blocks = contentList(step.content, `${path}.content`, losses, true);
    auditUnknown(step, ["type", "content"], path, losses);
    return { blocks, calls: 0 };
  }
  if (kind === "thought") {
    const block = thought(step, path, losses);
    return { blocks: block ? [block] : [], calls: 0 };
  }
  if (kind === "function_call")
    return { blocks: [call(step, path, losses)], calls: 1 };
  losses.push(
    loss(
      path,
      "type",
      "unsupported-semantic",
      servers.has(kind)
        ? "Interactions server tool step has no IR equivalent"
        : "Interactions step has no supported IR representation",
    ),
  );
  return { blocks: [], calls: 0 };
}
function contentList(
  value: JsonValue | undefined,
  path: string,
  losses: Loss[],
  response = false,
  inputAudio = false,
  user = !response,
): Block[] {
  return value === undefined
    ? []
    : list(value, path).flatMap((item, index) => {
        const block = contentBlock(
          item,
          `${path}[${index}]`,
          losses,
          response,
          inputAudio,
          user,
        );
        return block ? [block] : [];
      });
}

const INTERACTIONS_AUDIO_LOSS_DETAIL =
  "audio input has no representation on the target face";

function isAudioMime(value: string): boolean {
  const lower = value.toLowerCase();
  return lower.startsWith("audio/") && lower.length > "audio/".length;
}

function audioContent(
  item: JsonObject,
  path: string,
  losses: Loss[],
): Block | undefined {
  const hasData = item.data !== undefined;
  const hasURI = item.uri !== undefined;
  if (hasData && hasURI)
    fail(`interactions: ${path} audio requires exactly one of data or uri`);
  if (!hasData && !hasURI)
    fail(`interactions: ${path} audio requires data or uri`);
  if (hasData) {
    const data = item.data;
    if (typeof data !== "string" || data === "")
      fail(`interactions: ${path} audio data must be a non-empty string`);
    const mime = item.mime_type;
    if (typeof mime !== "string" || !isAudioMime(mime))
      fail(
        `interactions: ${path} audio mime_type must be a non-empty audio/* string`,
      );
    auditUnknown(item, ["type", "data", "mime_type", "uri"], path, losses);
    return {
      type: "audio",
      source: { type: "inline", media_type: mime, data },
    };
  }
  const uri = item.uri;
  if (typeof uri !== "string" || uri === "")
    fail(`interactions: ${path} audio uri must be a non-empty string`);
  if (item.mime_type !== undefined) {
    const mime = item.mime_type;
    if (typeof mime !== "string" || !isAudioMime(mime))
      fail(
        `interactions: ${path} audio mime_type must be a non-empty audio/* string`,
      );
  }
  losses.push(
    loss(path, "type", "unsupported-semantic", INTERACTIONS_AUDIO_LOSS_DETAIL),
  );
  return undefined;
}

function contentBlock(
  value: JsonValue,
  path: string,
  losses: Loss[],
  response = false,
  inputAudio = false,
  user = true,
): Block | undefined {
  const item = obj(value, path);
  const kind = text(item.type, `${path}.type`);
  if (
    response &&
    (kind === "image" ||
      kind === "document" ||
      kind === "audio" ||
      kind === "video")
  ) {
    // Interactions media is request-side only in this face.
    losses.push(
      loss(
        path,
        "type",
        "unsupported-semantic",
        "Interactions media is request-side only and has no response representation",
      ),
    );
    return undefined;
  }
  if (kind === "audio" && inputAudio) {
    if (!user) {
      losses.push(
        loss(
          path,
          "type",
          "unsupported-semantic",
          INTERACTIONS_AUDIO_LOSS_DETAIL,
        ),
      );
      return undefined;
    }
    return audioContent(item, path, losses);
  }
  if (kind === "text") {
    if (item.annotations !== undefined)
      losses.push(
        loss(
          `${path}.annotations`,
          "annotations",
          "unmapped-field",
          "Interactions text annotations have no IR equivalent",
        ),
      );
    const textBlock = {
      type: "text" as const,
      text: text(item.text, `${path}.text`),
    };
    auditUnknown(item, ["type", "text", "annotations"], path, losses);
    return textBlock;
  }
  if (kind === "image") {
    if (item.uri !== undefined) {
      losses.push(
        loss(
          path,
          "type",
          "unsupported-semantic",
          "Interactions image URI has no supported IR representation",
        ),
      );
      return undefined;
    }
    const img = {
      type: "image" as const,
      media_type: text(item.mime_type, `${path}.mime_type`),
      data: text(item.data, `${path}.data`),
    };
    if (!img.media_type || !img.data)
      fail(`interactions: ${path} image requires data and mime_type`);
    auditUnknown(item, ["type", "data", "mime_type", "uri"], path, losses);
    return img;
  }
  if (kind === "document") {
    if (
      item.uri !== undefined ||
      item.mime_type !== "application/pdf" ||
      typeof item.data !== "string" ||
      item.data === ""
    ) {
      losses.push(
        loss(
          path,
          "type",
          "unsupported-semantic",
          "Interactions document has no supported IR representation",
        ),
      );
      return undefined;
    }
    auditUnknown(item, ["type", "data", "mime_type", "uri"], path, losses);
    return { type: "document", media_type: "application/pdf", data: item.data };
  }
  losses.push(
    loss(
      path,
      "type",
      "unsupported-semantic",
      kind === "audio" || kind === "video"
        ? "Interactions media has no supported IR representation"
        : "Interactions content has no supported IR representation",
    ),
  );
  return undefined;
}
function thought(
  step: JsonObject,
  path: string,
  losses: Loss[],
): Block | undefined {
  let thinking = "";
  const summary =
    step.summary === undefined ? [] : list(step.summary, `${path}.summary`);
  summary.forEach((item, index) => {
    const entry = obj(item, `${path}.summary[${index}]`);
    if (entry.type !== "text")
      losses.push(
        loss(
          `${path}.summary[${index}]`,
          "type",
          "unsupported-semantic",
          "Interactions thought summary has no supported IR representation",
        ),
      );
    else {
      auditUnknown(
        entry,
        ["type", "text"],
        `${path}.summary[${index}]`,
        losses,
      );
      thinking += text(entry.text, `${path}.summary[${index}].text`);
    }
  });
  const signature =
    step.signature === undefined || step.signature === null
      ? undefined
      : text(step.signature, `${path}.signature`);
  if (!thinking && !signature)
    fail(`interactions: ${path} thought requires summary text or a signature`);
  auditUnknown(step, ["type", "summary", "signature"], path, losses);
  return { type: "thinking", thinking, ...(signature ? { signature } : {}) };
}
function call(step: JsonObject, path: string, losses: Loss[]): Block {
  const id = text(step.id, `${path}.id`),
    name = text(step.name, `${path}.name`);
  if (!id || !name)
    fail(`interactions: ${path} function_call requires id and name`);
  const args = obj(step.arguments, `${path}.arguments`);
  const source = sourceTextOf(args);
  if (source === undefined)
    losses.push(
      loss(
        path,
        "arguments",
        "degraded",
        "Interactions function_call arguments have no source JSON text",
      ),
    );
  auditUnknown(step, ["type", "id", "name", "arguments"], path, losses);
  return {
    type: "tool_use",
    id,
    name,
    input: source ?? jsonText(canonicalJson(args)),
  };
}
function result(
  step: JsonObject,
  path: string,
  losses: Loss[],
): Block | undefined {
  const callId = text(step.call_id, `${path}.call_id`);
  if (!callId) fail(`interactions: ${path} function_result requires call_id`);
  if (step.is_error !== undefined && typeof step.is_error !== "boolean")
    fail(`interactions: ${path}.is_error must be a boolean`);
  if (typeof step.result !== "string") {
    losses.push(
      loss(
        `${path}.result`,
        "result",
        "unsupported-semantic",
        "Interactions function result value has no supported IR representation",
      ),
    );
    return undefined;
  }
  auditUnknown(step, ["type", "call_id", "result", "is_error"], path, losses);
  return {
    type: "tool_result",
    tool_use_id: callId,
    content: [{ type: "text", text: step.result }],
    ...(step.is_error === true ? { is_error: true } : {}),
  };
}
function tools(value: JsonValue, losses: Loss[]): Tool[] {
  return list(value, "tools").flatMap((item, index) => {
    const tool = obj(item, `tools[${index}]`);
    if (tool.type !== "function") {
      losses.push(
        loss(
          `tools[${index}]`,
          "type",
          "unsupported-semantic",
          "Interactions tool has no supported IR representation",
        ),
      );
      return [];
    }
    auditUnknown(
      tool,
      ["type", "name", "description", "parameters"],
      `tools[${index}]`,
      losses,
    );
    return [
      {
        name: toolName(text(tool.name, `tools[${index}].name`), index),
        input_schema: obj(tool.parameters, `tools[${index}].parameters`),
        ...(typeof tool.description === "string"
          ? { description: tool.description }
          : {}),
      },
    ];
  });
}
function toolName(name: string, index: number): string {
  if (!name) fail(`interactions: tools[${index}].name must be non-empty`);
  return name;
}
function generation(value: JsonObject, losses: Loss[]) {
  const params: NonNullable<Request["params"]> = {};
  if (value.temperature !== undefined)
    Object.assign(params, {
      temperature: num(value.temperature, "temperature"),
    });
  if (value.top_p !== undefined)
    Object.assign(params, { top_p: num(value.top_p, "top_p") });
  if (value.max_output_tokens !== undefined)
    Object.assign(params, {
      max_tokens: int(value.max_output_tokens, "max_output_tokens"),
    });
  if (value.stop_sequences !== undefined) {
    const stops = list(value.stop_sequences, "stop_sequences");
    if (stops.some((item) => typeof item !== "string"))
      fail("interactions: stop_sequences must be strings");
    Object.assign(params, { stop_sequences: stops });
  }
  let toolChoice: Request["tool_choice"];
  if (typeof value.tool_choice === "string") {
    if (value.tool_choice === "validated") {
      losses.push(
        loss(
          "generation_config.tool_choice",
          "tool_choice",
          "degraded",
          "validated tool choice degrades to auto",
        ),
      );
      toolChoice = { mode: "auto" };
    } else if (
      value.tool_choice === "auto" ||
      value.tool_choice === "any" ||
      value.tool_choice === "none"
    )
      toolChoice = { mode: value.tool_choice };
    else
      fail(`interactions: tool_choice ${value.tool_choice} is not supported`);
  } else if (value.tool_choice !== undefined) {
    const choiceObj = obj(value.tool_choice, "generation_config.tool_choice");
    if (!("allowed_tools" in choiceObj))
      fail("interactions: tool_choice object requires allowed_tools");
    for (const key of Object.keys(choiceObj))
      if (key !== "allowed_tools")
        losses.push(
          loss(
            `generation_config.tool_choice.${key}`,
            key,
            "unmapped-field",
            `Interactions ${key} has no IR equivalent`,
          ),
        );
    losses.push(
      loss(
        "generation_config.tool_choice",
        "tool_choice",
        "degraded",
        "allowed tools degrade to auto",
      ),
    );
    toolChoice = { mode: "auto" };
  }
  for (const key of Object.keys(value))
    if (
      ![
        "temperature",
        "top_p",
        "max_output_tokens",
        "stop_sequences",
        "tool_choice",
      ].includes(key)
    )
      losses.push(
        loss(
          `generation_config.${key}`,
          key,
          "unmapped-field",
          `Interactions ${key} has no IR equivalent`,
        ),
      );
  return {
    ...(Object.keys(params).length ? { params } : {}),
    ...(toolChoice ? { tool_choice: toolChoice } : {}),
  };
}
function responseFormat(value: JsonValue, losses: Loss[]) {
  if (isJsonArray(value)) {
    losses.push(
      loss(
        "response_format",
        "type",
        "unsupported-semantic",
        "Interactions response format has no supported IR representation",
      ),
    );
    return undefined;
  }
  const format = obj(value, "response_format");
  if (format.type !== "text") {
    losses.push(
      loss(
        "response_format",
        "type",
        "unsupported-semantic",
        "Interactions response format has no supported IR representation",
      ),
    );
    return undefined;
  }
  if (format.mime_type === "application/json") {
    auditUnknown(
      format,
      ["type", "mime_type", "schema"],
      "response_format",
      losses,
    );
    return format.schema === undefined
      ? { type: "json_object" as const }
      : {
          type: "json_schema" as const,
          schema: obj(format.schema, "response_format.schema"),
        };
  }
  if (format.mime_type === undefined || format.mime_type === "text/plain") {
    auditUnknown(
      format,
      ["type", "mime_type", "schema"],
      "response_format",
      losses,
    );
    return { type: "text" as const };
  }
  losses.push(
    loss(
      "response_format.mime_type",
      "mime_type",
      "unmapped-value",
      "Interactions response MIME type has no IR equivalent",
    ),
  );
  return undefined;
}
function statusOf(
  status: string,
  calls: number,
  losses: Loss[],
): Response["stop_reason"] {
  if (status === "completed") {
    if (calls)
      fail("interactions: completed response contains a function call");
    return "end_turn";
  }
  if (status === "requires_action") {
    if (!calls)
      fail("interactions: requires_action response has no function call");
    return "tool_use";
  }
  if (status === "in_progress" || status === "queued")
    fail(`interactions: status ${status} is not a completed response`);
  losses.push(
    loss(
      "status",
      "status",
      "unmapped-value",
      `unmapped interaction status ${status}`,
    ),
  );
  return "other";
}
function usageOf(
  value: JsonValue | undefined,
  losses: Loss[],
): Response["usage"] {
  if (value === undefined) return { input_tokens: 0n, output_tokens: 0n };
  const usage = obj(value, "usage");
  for (const key of Object.keys(usage)) {
    if (key === "total_thought_tokens")
      losses.push(
        loss(
          "usage.total_thought_tokens",
          key,
          "unmapped-field",
          "Interactions total_thought_tokens has no confirmed IR equivalent",
        ),
      );
    else if (key !== "total_input_tokens" && key !== "total_output_tokens")
      losses.push(
        loss(
          `usage.${key}`,
          key,
          "unmapped-field",
          `Interactions usage field ${key} has no IR equivalent`,
        ),
      );
  }
  const parsed: Usage = {
    input_tokens:
      usage.total_input_tokens === undefined
        ? 0n
        : int(usage.total_input_tokens, "total_input_tokens"),
    output_tokens:
      usage.total_output_tokens === undefined
        ? 0n
        : int(usage.total_output_tokens, "total_output_tokens"),
  };
  validateUsage(parsed);
  return parsed;
}
function validate(messages: readonly Message[]): void {
  let index = 0;
  while (index < messages.length) {
    const message = messages[index]!;
    const calls = message.content.flatMap((block) =>
      block.type === "tool_use" ? [block.id] : [],
    );
    if (!calls.length) {
      if (message.content.some((block) => block.type === "tool_result"))
        fail(
          "interactions: tool result does not answer the immediately preceding assistant message",
        );
      index += 1;
      continue;
    }
    if (new Set(calls).size !== calls.length || calls.some((id) => id === ""))
      fail("interactions: duplicate or empty function call id");
    const next = messages[index + 1];
    const results =
      next?.role === "user"
        ? next.content.flatMap((block) =>
            block.type === "tool_result" ? [block.tool_use_id] : [],
          )
        : [];
    if (
      results.length !== calls.length ||
      calls.some((id, i) => id !== results[i])
    )
      fail("interactions: function results do not match the preceding calls");
    index += 2;
  }
}
function requestSteps(
  messages: readonly Message[],
  groups: readonly ToolChangeGroup[],
  losses: Loss[],
  gate?: SignatureGate,
  inputAudio = false,
): JsonValue[] {
  const stepsOut: JsonValue[] = [];
  const groupSteps = toolChangeSteps(messages, groups, losses);
  messages.forEach((message, i) => {
    if (message.role === "user") {
      const pending = groupSteps.get(i);
      if (pending?.length) stepsOut.push(...pending);
      let content: JsonValue[] = [];
      message.content.forEach((block, j) => {
        if (block.type === "tool_result") {
          if (content.length) stepsOut.push({ type: "user_input", content });
          content = [];
          if (!block.content.length)
            fail("interactions: function result content must be text");
          let resultText = "";
          let kept = 0;
          nativeAnnotationLosses(
            block.native,
            `messages[${i}].content[${j}].native`,
            losses,
            true,
          );
          block.content.forEach((part, k) => {
            if (part.type === "text") {
              nativeAnnotationLosses(
                part.native,
                `messages[${i}].content[${j}].content[${k}].native`,
                losses,
              );
              if (part.citations?.length)
                losses.push(
                  citationLossAt(`messages[${i}].content[${j}].content[${k}]`),
                );
              losses.push(
                ...phaseOmissions(
                  `messages[${i}].content[${j}].content[${k}].phase`,
                  part.phase,
                ),
              );
              resultText += part.text;
              kept++;
            } else if (part.type === "audio" && inputAudio) {
              losses.push(
                loss(
                  `messages[${i}].content[${j}].content[${k}]`,
                  "type",
                  "unsupported-semantic",
                  INTERACTIONS_AUDIO_LOSS_DETAIL,
                ),
              );
            } else fail("interactions: function result content must be text");
          });
          if (!kept) fail("interactions: function result content must be text");
          stepsOut.push({
            type: "function_result",
            call_id: block.tool_use_id,
            result: resultText,
            ...(block.is_error ? { is_error: true } : {}),
          });
        } else {
          const item = encodeContent(
            block,
            losses,
            `messages[${i}].content[${j}]`,
            inputAudio,
          );
          if (item) content.push(item);
        }
      });
      if (content.length) stepsOut.push({ type: "user_input", content });
    } else
      message.content.forEach((block, j) => {
        if (block.type === "text") {
          nativeAnnotationLosses(
            block.native,
            `messages[${i}].content[${j}].native`,
            losses,
          );
          if (block.signature)
            losses.push(
              loss(
                `messages[${i}].content[${j}]`,
                "signature",
                "unmapped-field",
                "Interactions model_output steps have no signature field",
              ),
            );
          losses.push(
            ...phaseOmissions(
              `messages[${i}].content[${j}].phase`,
              block.phase,
            ),
          );
          if (block.citations?.length)
            losses.push(citationLossAt(`messages[${i}].content[${j}]`));
          stepsOut.push({
            type: "model_output",
            content: [{ type: "text", text: block.text }],
          });
        } else if (block.type === "thinking") {
          losses.push(
            ...thinkingKindOmissions(
              `messages[${i}].content[${j}].kind`,
              block.kind,
            ),
          );
          const path = `messages[${i}].content[${j}]`;
          let signature = block.signature;
          let rejected = false;
          if (gate !== undefined) {
            const resolved = gate.resolve(
              requestSignatureRef(i, j),
              block,
              path,
            );
            if (resolved.loss !== undefined) {
              losses.push(resolved.loss);
              rejected = true;
            }
            signature =
              resolved.signature === "" ? undefined : resolved.signature;
          }
          if (!(rejected && !block.thinking)) {
            nativeAnnotationLosses(block.native, `${path}.native`, losses);
            stepsOut.push(
              encodeThought(
                signature === undefined
                  ? { type: "thinking", thinking: block.thinking }
                  : { type: "thinking", thinking: block.thinking, signature },
              ),
            );
          }
        } else if (block.type === "tool_use") {
          if (!block.id || !block.name)
            fail("interactions: tool_use requires id and name");
          nativeAnnotationLosses(
            block.native,
            `messages[${i}].content[${j}].native`,
            losses,
          );
          if (block.signature)
            losses.push(
              loss(
                `messages[${i}].content[${j}]`,
                "signature",
                "unmapped-field",
                "Interactions function_call steps have no signature field",
              ),
            );
          stepsOut.push({
            type: "function_call",
            id: block.id,
            name: block.name,
            arguments: parsedObject(block.input),
          });
        } else if (block.type === "audio" && inputAudio) {
          losses.push(
            loss(
              `messages[${i}].content[${j}]`,
              "type",
              "unsupported-semantic",
              INTERACTIONS_AUDIO_LOSS_DETAIL,
            ),
          );
        } else if (block.type === "compaction") {
          losses.push(
            loss(
              `messages[${i}].content[${j}]`,
              "type",
              "unsupported-semantic",
              "Anthropic compaction block cannot be represented on the target face",
            ),
          );
        } else
          losses.push(
            loss(
              `messages[${i}].content[${j}]`,
              "type",
              "unsupported-semantic",
              "Interactions has no representation for this block",
            ),
          );
      });
  });
  const pending = groupSteps.get(messages.length);
  if (pending?.length) stepsOut.push(...pending);
  return stepsOut;
}
function toolChangeSteps(
  messages: readonly Message[],
  groups: readonly ToolChangeGroup[],
  losses: Loss[],
): Map<number, JsonObject[]> {
  const byIndex = new Map<number, JsonObject[]>();
  groups.forEach((group, i) => {
    const valid =
      group.content_index === -1 &&
      group.message_index > 0 &&
      group.message_index <= messages.length &&
      (group.message_index === messages.length ||
        messages[group.message_index]!.role === "user");
    if (!group.parts.length) {
      losses.push(
        loss(
          `tool_change_groups[${i}]`,
          "tools",
          "unsupported-semantic",
          "empty positional tool group cannot be represented on the target face",
        ),
      );
      return;
    }
    if (!valid) {
      group.parts.forEach((part, j) => {
        const textPart = part.type === "text";
        losses.push(
          loss(
            `tool_change_groups[${i}].parts[${j}]`,
            textPart ? "type" : "op",
            "unsupported-semantic",
            textPart
              ? "positional system text has no equivalent on the target face"
              : "positional tool availability change cannot be represented on the target face",
          ),
        );
      });
      return;
    }
    const content: JsonValue[] = [];
    const removedTools: JsonValue[] = [];
    const addedTools: JsonValue[] = [];
    for (const [j, part] of group.parts.entries()) {
      const partPath = `tool_change_groups[${i}].parts[${j}]`;
      if (part.type === "text") {
        nativeAnnotationLosses(part.native, `${partPath}.native`, losses);
        content.push({ type: "text", text: part.text });
        continue;
      }
      if (part.type !== "tool_change" || part.change === undefined)
        fail(`interactions: ${partPath} is invalid`);
      const change = part.change;
      if (change.op === "add") {
        if (
          change.tool !== undefined &&
          (change.tool.type === undefined || change.tool.type === "function") &&
          "input_schema" in change.tool
        ) {
          if (!change.tool.name)
            fail(`interactions: ${partPath}.change.tool requires a name`);
          const parameters = obj(
            change.tool.input_schema,
            `${partPath}.change.tool.parameters`,
          );
          if (change.tool.strict !== undefined)
            losses.push(
              loss(
                `${partPath}.change.tool.strict`,
                "strict",
                "unmapped-field",
                "Interactions has no strict field",
              ),
            );
          changeMemberLosses(change, partPath, losses);
          addedTools.push({
            type: "function",
            name: change.tool.name,
            ...(change.tool.description
              ? { description: change.tool.description }
              : {}),
            parameters,
          });
        } else
          losses.push(
            loss(
              partPath,
              "op",
              "unsupported-semantic",
              "positional tool availability change cannot be represented on the target face",
            ),
          );
      } else if (change.op === "remove") {
        if (
          change.ref?.type === "tool_reference" &&
          change.ref.name !== undefined
        ) {
          if (!change.ref.name)
            fail(`interactions: ${partPath}.change.ref requires a name`);
          changeMemberLosses(change, partPath, losses);
          removedTools.push({ type: "function", name: change.ref.name });
        } else
          losses.push(
            loss(
              partPath,
              "op",
              "unsupported-semantic",
              "positional tool availability change cannot be represented on the target face",
            ),
          );
      } else fail(`interactions: ${partPath}.change op is invalid`);
    }
    if (!content.length && !removedTools.length && !addedTools.length) return;
    const step: Record<string, JsonValue> = {
      ...(group.extra ?? {}),
      type: "system_input",
      ...(content.length ? { content } : {}),
      ...(removedTools.length ? { removed_tools: removedTools } : {}),
      ...(addedTools.length ? { added_tools: addedTools } : {}),
      ...(group.id !== undefined && group.id !== "" ? { id: group.id } : {}),
    };
    const bucket = byIndex.get(group.message_index);
    if (bucket) bucket.push(step as JsonObject);
    else byIndex.set(group.message_index, [step as JsonObject]);
  });
  return byIndex;
}

/** Reports each annotation the Interactions face cannot carry (N-IX-23). */
function nativeAnnotationLosses(
  native: readonly NativeAnnotation[] | undefined,
  basePath: string,
  losses: Loss[],
  skipProjectedFunctionResponse = false,
): void {
  (native ?? []).forEach((annotation, k) => {
    if (
      skipProjectedFunctionResponse &&
      annotation.source === "google" &&
      annotation.kind === "function_response"
    )
      return;
    losses.push(
      loss(
        `${basePath}[${k}]`,
        annotation.kind,
        "unmapped-field",
        "Interactions has no native annotation representation",
      ),
    );
  });
}

/** Reports the native annotations and non-empty extension members a
 * representable tool change carries (N-IX-23). An unrepresentable part is one
 * unsupported-semantic unit and never reaches this helper. */
function changeMemberLosses(
  change: ToolChange,
  partPath: string,
  losses: Loss[],
): void {
  if (change.tool !== undefined)
    nativeAnnotationLosses(
      change.tool.native,
      `${partPath}.change.tool.native`,
      losses,
    );
  if (change.ref?.extra !== undefined && Object.keys(change.ref.extra).length)
    losses.push(
      loss(
        `${partPath}.change.ref.extra`,
        "extra",
        "unmapped-field",
        "source-native tool change extension cannot be represented on the target face",
      ),
    );
  nativeAnnotationLosses(change.native, `${partPath}.change.native`, losses);
  for (const [field, extra] of [
    ["extra", change.extra],
    ["tool_extra", change.tool_extra],
    ["definition_extra", change.definition_extra],
  ] as const) {
    if (extra !== undefined && Object.keys(extra).length)
      losses.push(
        loss(
          `${partPath}.change.${field}`,
          field,
          "unmapped-field",
          "source-native tool change extension cannot be represented on the target face",
        ),
      );
  }
}

function responseSteps(blocks: readonly Block[], losses: Loss[]): JsonValue[] {
  const stepsOut: JsonValue[] = [];
  let content: JsonValue[] = [];
  const flush = () => {
    if (content.length) stepsOut.push({ type: "model_output", content });
    content = [];
  };
  blocks.forEach((block, index) => {
    if (block.type === "text") {
      if (block.signature)
        losses.push(
          loss(
            `content[${index}]`,
            "signature",
            "unmapped-field",
            "Interactions model_output steps have no signature field",
          ),
        );
      losses.push(...phaseOmissions(`content[${index}].phase`, block.phase));
      if (block.citations?.length)
        losses.push(citationLossAt(`content[${index}]`));
      if (block.logprobs)
        losses.push(
          loss(
            `content[${index}]`,
            "logprobs",
            "unmapped-field",
            "Interactions has no logprobs field",
          ),
        );
      content.push({ type: "text", text: block.text });
    } else if (block.type === "thinking") {
      losses.push(
        ...thinkingKindOmissions(`content[${index}].kind`, block.kind),
      );
      flush();
      stepsOut.push(encodeThought(block));
    } else if (block.type === "tool_use") {
      flush();
      if (!block.id || !block.name)
        fail("interactions: tool_use requires id and name");
      if (block.signature)
        losses.push(
          loss(
            `content[${index}]`,
            "signature",
            "unmapped-field",
            "Interactions function_call steps have no signature field",
          ),
        );
      stepsOut.push({
        type: "function_call",
        id: block.id,
        name: block.name,
        arguments: parsedObject(block.input),
      });
    } else if (block.type === "compaction_item")
      losses.push(
        loss(
          `content[${index}]`,
          "type",
          "unsupported-semantic",
          COMPACTION_ITEM_LOSS_DETAIL,
        ),
      );
    else
      losses.push(
        loss(
          `content[${index}]`,
          "type",
          "unsupported-semantic",
          "Interactions has no representation for this block",
        ),
      );
  });
  flush();
  return stepsOut;
}
function encodeContent(
  block: Block,
  losses: Loss[],
  path: string,
  inputAudio = false,
): JsonObject | undefined {
  if (block.type === "text") {
    nativeAnnotationLosses(block.native, `${path}.native`, losses);
    if (block.signature)
      losses.push(
        loss(
          path,
          "signature",
          "unmapped-field",
          "Interactions text content has no signature field",
        ),
      );
    losses.push(...phaseOmissions(`${path}.phase`, block.phase));
    if (block.citations?.length) losses.push(citationLossAt(path));
    return { type: "text", text: block.text };
  }
  if (block.type === "image" && block.data && block.media_type) {
    nativeAnnotationLosses(block.native, `${path}.native`, losses);
    return { type: "image", mime_type: block.media_type, data: block.data };
  }
  if (
    block.type === "document" &&
    block.data &&
    block.media_type === "application/pdf"
  ) {
    nativeAnnotationLosses(block.native, `${path}.native`, losses);
    return { type: "document", mime_type: block.media_type, data: block.data };
  }
  if (block.type === "audio") {
    if (
      inputAudio &&
      block.source.type === "inline" &&
      isAudioMime(block.source.media_type) &&
      block.source.data.length > 0
    ) {
      losses.push(...audioNativeOmissionLosses(block, path, "interactions"));
      return {
        type: "audio",
        mime_type: block.source.media_type,
        data: block.source.data,
      };
    }
    losses.push(
      loss(
        path,
        "type",
        "unsupported-semantic",
        inputAudio
          ? INTERACTIONS_AUDIO_LOSS_DETAIL
          : "Interactions has no representation for this block",
      ),
    );
    return undefined;
  }
  if (block.type === "compaction") {
    losses.push(
      loss(
        path,
        "type",
        "unsupported-semantic",
        "Anthropic compaction block cannot be represented on the target face",
      ),
    );
    return undefined;
  }
  losses.push(
    loss(
      path,
      "type",
      "unsupported-semantic",
      "Interactions has no representation for this block",
    ),
  );
  return undefined;
}
function encodeThought(
  block: Extract<Block, { type: "thinking" }>,
): JsonObject {
  if (!block.thinking && !block.signature)
    fail("interactions: thought is empty");
  return {
    type: "thought",
    ...(block.thinking
      ? { summary: [{ type: "text", text: block.thinking }] }
      : {}),
    ...(block.signature ? { signature: block.signature } : {}),
  };
}
function encodeTools(toolsIn: readonly Tool[], losses: Loss[]): JsonObject[] {
  return toolsIn.flatMap((tool, index) => {
    if (tool.type && tool.type !== "function") {
      losses.push(
        loss(
          `tools[${index}]`,
          "type",
          "unsupported-semantic",
          "Interactions has no representation for this tool",
        ),
      );
      return [];
    }
    if (!("name" in tool) || !tool.name)
      fail("interactions: tool requires a name");
    if (!("input_schema" in tool) || !tool.input_schema)
      fail(`interactions: tools[${index}] requires an object input_schema`);
    obj(tool.input_schema, `tools[${index}].input_schema`);
    if ("strict" in tool && tool.strict !== undefined)
      losses.push(
        loss(
          `tools[${index}].strict`,
          "strict",
          "unmapped-field",
          "Interactions has no strict field",
        ),
      );
    for (const [k, annotation] of (tool.native ?? []).entries())
      if (annotation.source !== "google")
        losses.push(
          loss(
            `tools[${index}].native[${k}]`,
            annotation.kind,
            "unmapped-field",
            "Interactions has no native annotation representation",
          ),
        );
    return [
      {
        type: "function",
        name: tool.name,
        ...("description" in tool && tool.description
          ? { description: tool.description }
          : {}),
        parameters: tool.input_schema,
      },
    ];
  });
}
function encodeGeneration(request: Request, losses: Loss[]): JsonObject {
  const out: Record<string, JsonValue> = {};
  const params = request.params;
  if (params?.temperature !== undefined)
    out.temperature = fromValue(params.temperature);
  if (params?.top_p !== undefined) out.top_p = fromValue(params.top_p);
  if (params?.max_tokens !== undefined)
    out.max_output_tokens = integer(params.max_tokens);
  if (params?.stop_sequences?.length)
    out.stop_sequences = [...params.stop_sequences];
  const paramLosses: ReadonlyArray<readonly [boolean, string, string, string]> =
    [
      [
        Boolean(params?.reasoning_effort),
        "params.reasoning_effort",
        "reasoning_effort",
        "Interactions has no reasoning_effort field",
      ],
      [
        Boolean(params?.verbosity),
        "params.verbosity",
        "verbosity",
        "Interactions has no verbosity field",
      ],
      [
        params?.logprobs !== undefined,
        "params.logprobs",
        "logprobs",
        "Interactions has no logprobs field",
      ],
      [
        params?.top_logprobs !== undefined,
        "params.top_logprobs",
        "top_logprobs",
        "Interactions has no top_logprobs field",
      ],
    ];
  for (const [present, path, field, detail] of paramLosses)
    if (present) losses.push(loss(path, field, "unmapped-field", detail));
  if (request.tool_choice) {
    if (
      request.tool_choice.mode === "auto" ||
      request.tool_choice.mode === "any" ||
      request.tool_choice.mode === "none"
    )
      out.tool_choice = request.tool_choice.mode;
    else
      losses.push(
        loss(
          "tool_choice",
          "tool_choice",
          "unmapped-field",
          "Interactions has no equivalent tool choice",
        ),
      );
    if (request.tool_choice.disable_parallel !== undefined)
      losses.push(
        loss(
          "tool_choice",
          "disable_parallel",
          "unmapped-field",
          "Interactions has no parallel tool control",
        ),
      );
  }
  return out as JsonObject;
}
function encodeFormat(
  format: NonNullable<NonNullable<Request["params"]>["response_format"]>,
): JsonObject {
  if (format.type === "json_schema")
    return {
      type: "text",
      mime_type: "application/json",
      schema: format.schema,
    };
  if (format.type === "json_object")
    return { type: "text", mime_type: "application/json" };
  return { type: "text", mime_type: "text/plain" };
}
function parsedObject(raw: string): JsonValue {
  const parsed = parseJson(raw);
  if (
    parsed == null ||
    typeof parsed !== "object" ||
    isJsonArray(parsed) ||
    isJsonNumber(parsed)
  )
    fail("interactions: tool arguments must be a JSON object");
  return parsed;
}
function encodeStatus(stop: Response["stop_reason"]): string {
  if (stop === "end_turn") return "completed";
  if (stop === "tool_use") return "requires_action";
  fail(`interactions: stop reason ${stop} cannot be encoded`);
}
