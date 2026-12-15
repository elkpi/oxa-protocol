import { OxaError } from "../../error.js";
import type {
  Block,
  Message,
  Request,
  SignatureOrigin,
  TextBlock,
} from "../../ir/index.js";
import {
  isJsonArray,
  isJsonNumber,
  sourceTextOf,
  stringifyJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import type { ConversionResult, Loss } from "../../loss.js";
import { mapModel, type ModelMapper } from "../../modelmap.js";
import { CallRegistry } from "./call-registry.js";
import { decodePart } from "./parts.js";
import { decodeTools } from "./tools.js";

export interface GeminiOptions {
  readonly requestModel?: string;
  readonly modelMapper?: ModelMapper;
  /** Enables the non-document terminal companion on the streaming encoder. */
  readonly terminalFacts?: boolean;
  /** Declares the protocol of unbound request signatures. */
  readonly expectedSignatureOrigin?: SignatureOrigin;
}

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
function array(
  value: JsonValue | undefined,
  path: string,
): readonly JsonValue[] {
  if (!isJsonArray(value))
    throw new OxaError("type-violation", `gemini: ${path} must be an array`);
  return value;
}

/** Decode Gemini request content into IR. Remaining control-plane fields are not yet implemented. */
export function decodeRequest(
  wire: JsonObject,
  options: GeminiOptions = {},
): ConversionResult<Request> {
  if (wire.model !== undefined && typeof wire.model !== "string")
    throw new OxaError("type-violation", "gemini: model must be a string");
  const losses: Loss[] = [];
  const audit = (
    value: JsonObject,
    path: string,
    known: readonly string[],
  ): void => {
    for (const key of Object.keys(value))
      if (!known.includes(key))
        losses.push({
          path: `${path}.${key}`,
          field: key,
          reason: "unmapped-field",
          detail: `Gemini ${key} has no IR equivalent`,
        });
  };
  const system: TextBlock[] = [];
  if (wire.systemInstruction !== undefined) {
    const instruction = object(wire.systemInstruction, "systemInstruction");
    if (instruction.role !== undefined && instruction.role !== "user")
      throw new OxaError(
        "type-violation",
        "gemini: systemInstruction role must be user",
      );
    for (const [i, value] of array(
      instruction.parts,
      "systemInstruction.parts",
    ).entries()) {
      const part = object(value, `systemInstruction.parts[${i}]`);
      if (typeof part.text !== "string")
        throw new OxaError(
          "type-violation",
          "gemini: systemInstruction requires text parts",
        );
      system.push({ type: "text", text: part.text });
      audit(part, `systemInstruction.parts[${i}]`, ["text"]);
    }
    audit(instruction, "systemInstruction", ["parts", "role"]);
  }
  let params: Request["params"];
  const native: NonNullable<Request["native"]>[number][] = [];
  if (wire.generationConfig !== undefined) {
    const gen = object(wire.generationConfig, "generationConfig");
    for (const key of Object.keys(gen)) {
      if (
        ![
          "temperature",
          "topP",
          "maxOutputTokens",
          "stopSequences",
          "topK",
          "thinkingConfig",
          "responseSchema",
          "responseJsonSchema",
          "responseMimeType",
          "responseLogprobs",
          "logprobs",
        ].includes(key)
      )
        losses.push({
          path: `generationConfig.${key}`,
          field: key,
          reason: "unmapped-field",
          detail: `Gemini ${key} has no IR equivalent`,
        });
    }
    const numeric = (
      value: JsonValue | undefined,
      path: string,
    ): number | undefined => {
      if (value === undefined) return undefined;
      if (!isJsonNumber(value) || !Number.isFinite(Number(value.token)))
        throw new OxaError(
          "type-violation",
          `gemini: ${path} must be a finite number`,
        );
      return Number(value.token);
    };
    const temperature = numeric(gen.temperature, "temperature");
    const topP = numeric(gen.topP, "topP");
    let maxTokens: bigint | undefined;
    if (gen.maxOutputTokens !== undefined) {
      if (!isJsonNumber(gen.maxOutputTokens) || !gen.maxOutputTokens.isInteger)
        throw new OxaError(
          "type-violation",
          "gemini: maxOutputTokens must be an integer",
        );
      maxTokens = BigInt(gen.maxOutputTokens.token);
    }
    const stops =
      gen.stopSequences === undefined
        ? undefined
        : array(gen.stopSequences, "stopSequences").map((v) => {
            if (typeof v !== "string")
              throw new OxaError(
                "type-violation",
                "gemini: stopSequences must contain strings",
              );
            return v;
          });
    let effort: "minimal" | "low" | "medium" | "high" | "xhigh" | undefined;
    if (gen.topK !== undefined)
      native.push({
        source: "google",
        kind: "top_k",
        value: stringifyJson(gen.topK),
      });
    if (gen.thinkingConfig !== undefined) {
      const thinking = object(gen.thinkingConfig, "thinkingConfig");
      if (thinking.thinkingLevel !== undefined) {
        if (
          typeof thinking.thinkingLevel !== "string" ||
          !["MINIMAL", "LOW", "MEDIUM", "HIGH", "XHIGH"].includes(
            thinking.thinkingLevel,
          )
        )
          throw new OxaError("type-violation", "gemini: invalid thinkingLevel");
        effort = thinking.thinkingLevel.toLowerCase() as typeof effort;
        native.push({
          source: "google",
          kind: "thinking_level",
          value: JSON.stringify(thinking.thinkingLevel),
        });
      }
      if (thinking.thinkingBudget !== undefined) {
        if (
          !isJsonNumber(thinking.thinkingBudget) ||
          !thinking.thinkingBudget.isInteger
        )
          throw new OxaError(
            "type-violation",
            "gemini: thinkingBudget must be an integer",
          );
        const budget = BigInt(thinking.thinkingBudget.token);
        const annotation = {
          source: "google" as const,
          kind: "thinking_budget",
          value: stringifyJson(thinking.thinkingBudget),
        };
        // N-NAT-3 §3.1: a budget without an explicit level approximates the
        // IR effort and records the projection for exact same-face restore.
        if (thinking.thinkingLevel === undefined && budget >= 0n) {
          const mapped =
            budget <= 1024n
              ? "minimal"
              : budget <= 2048n
                ? "low"
                : budget <= 8192n
                  ? "medium"
                  : "high";
          effort = mapped;
          native.push({
            ...annotation,
            projection: { origin: "budget", effort: mapped },
          });
        } else {
          native.push(annotation);
        }
      }
      audit(thinking, "generationConfig.thinkingConfig", [
        "thinkingLevel",
        "thinkingBudget",
        "includeThoughts",
      ]);
      if (thinking.includeThoughts !== undefined) {
        if (typeof thinking.includeThoughts !== "boolean")
          throw new OxaError(
            "type-violation",
            "gemini: includeThoughts must be boolean",
          );
        native.push({
          source: "google",
          kind: "thinking_include_thoughts",
          value: stringifyJson(thinking.includeThoughts),
        });
      }
    }
    if (
      gen.responseSchema !== undefined &&
      gen.responseJsonSchema !== undefined
    )
      throw new OxaError(
        "type-violation",
        "gemini: generationConfig carries both responseSchema and responseJsonSchema",
      );
    let responseFormat: NonNullable<Request["params"]>["response_format"];
    const schemaKey =
      gen.responseSchema !== undefined
        ? "responseSchema"
        : gen.responseJsonSchema !== undefined
          ? "responseJsonSchema"
          : undefined;
    if (schemaKey !== undefined) {
      const schema = object(gen[schemaKey], `generationConfig.${schemaKey}`);
      responseFormat = { type: "json_schema", schema };
      native.push({
        source: "google",
        kind:
          schemaKey === "responseSchema"
            ? "response_schema"
            : "response_json_schema",
        value: sourceTextOf(schema) ?? stringifyJson(schema),
      });
    }
    if (gen.responseMimeType !== undefined) {
      if (typeof gen.responseMimeType !== "string")
        throw new OxaError(
          "type-violation",
          "gemini: responseMimeType must be a string",
        );
      switch (gen.responseMimeType) {
        case "":
          break;
        case "application/json":
          responseFormat ??= { type: "json_object" };
          break;
        case "text/plain":
          responseFormat = { type: "text" };
          break;
        case "text/x.enum":
          native.push({
            source: "google",
            kind: "text_enum_mime",
            value: JSON.stringify(gen.responseMimeType),
          });
          break;
        default:
          losses.push({
            path: "generationConfig.responseMimeType",
            field: "responseMimeType",
            reason: "unmapped-field",
            detail: "Gemini responseMimeType has no IR equivalent",
          });
      }
    }
    const flag = (field: string): boolean | undefined => {
      if (gen[field] === undefined) return undefined;
      if (typeof gen[field] !== "boolean")
        throw new OxaError(
          "type-violation",
          `gemini: ${field} must be boolean`,
        );
      return gen[field];
    };
    const logprobs = flag("responseLogprobs");
    let topLogprobs: bigint | undefined;
    if (gen.logprobs !== undefined) {
      if (!isJsonNumber(gen.logprobs) || !gen.logprobs.isInteger)
        throw new OxaError(
          "type-violation",
          "gemini: logprobs must be an integer",
        );
      topLogprobs = BigInt(gen.logprobs.token);
    }
    params = {
      ...(effort === undefined ? {} : { reasoning_effort: effort }),
      ...(temperature === undefined ? {} : { temperature }),
      ...(topP === undefined ? {} : { top_p: topP }),
      ...(maxTokens === undefined ? {} : { max_tokens: maxTokens }),
      ...(stops === undefined ? {} : { stop_sequences: stops }),
      ...(responseFormat === undefined
        ? {}
        : { response_format: responseFormat }),
      ...(logprobs === undefined ? {} : { logprobs }),
      ...(topLogprobs === undefined ? {} : { top_logprobs: topLogprobs }),
    };
  }
  let choice: Request["tool_choice"];
  if (wire.toolConfig !== undefined) {
    const cfg = object(wire.toolConfig, "toolConfig");
    if (cfg.functionCallingConfig !== undefined) {
      const fc = object(
        cfg.functionCallingConfig,
        "toolConfig.functionCallingConfig",
      );
      const mode = fc.mode ?? "AUTO";
      const names =
        fc.allowedFunctionNames === undefined
          ? []
          : array(fc.allowedFunctionNames, "allowedFunctionNames").map(
              (name) => {
                if (typeof name !== "string")
                  throw new OxaError(
                    "type-violation",
                    "gemini: function name must be a string",
                  );
                return name;
              },
            );
      if (mode === "AUTO" || mode === "MODE_UNSPECIFIED")
        choice = { mode: "auto" };
      else if (mode === "NONE") choice = { mode: "none" };
      else if (mode === "ANY") {
        choice =
          names.length === 1
            ? { mode: "tool", name: names[0]! }
            : { mode: "any" };
        if (names.length > 1)
          losses.push({
            path: "toolConfig.functionCallingConfig.allowedFunctionNames",
            field: "allowedFunctionNames",
            reason: "degraded",
            detail: "multiple allowed function names degrade to any",
          });
      } else if (mode === "VALIDATED") {
        choice = { mode: "auto" };
        losses.push({
          path: "toolConfig.functionCallingConfig.mode",
          field: "mode",
          reason: "degraded",
          detail: "VALIDATED tool mode degrades to auto",
        });
      } else
        throw new OxaError(
          "type-violation",
          "gemini: invalid function calling mode",
        );
    }
  }
  const calls = new CallRegistry();
  let messages: Message[] = [];
  const contents = array(wire.contents, "contents");
  for (const [i, value] of contents.entries()) {
    const content = object(value, `contents[${i}]`);
    const role = content.role === undefined && i === 0 ? "user" : content.role;
    if (role !== "user" && role !== "model")
      throw new OxaError(
        "type-violation",
        `gemini: contents[${i}] has an invalid role`,
      );
    const blocks: Block[] = [];
    for (const [j, item] of array(
      content.parts,
      `contents[${i}].parts`,
    ).entries()) {
      const result = decodePart(
        object(item, `contents[${i}].parts[${j}]`),
        { contentIndex: i, partIndex: j },
        calls,
        role,
      );
      if (result.value !== undefined) blocks.push(result.value);
      losses.push(...result.losses);
    }
    audit(content, `contents[${i}]`, ["role", "parts"]);
    messages.push({
      role: role === "model" ? "assistant" : "user",
      content: blocks,
    });
  }
  messages = mergeToolResultContents(messages).map((message) =>
    message.content.length === 0
      ? { ...message, content: [{ type: "text", text: "" }] }
      : message,
  );
  orderToolResults(messages);
  if (wire.safetySettings !== undefined) {
    if (!isJsonArray(wire.safetySettings))
      throw new OxaError(
        "type-violation",
        "gemini: safetySettings must be an array",
      );
    native.push({
      source: "google",
      kind: "safety_settings",
      value:
        sourceTextOf(wire.safetySettings) ?? stringifyJson(wire.safetySettings),
    });
  }
  const tools = wire.tools === undefined ? undefined : decodeTools(wire.tools);
  if (tools !== undefined) losses.push(...tools.losses);
  for (const key of Object.keys(wire)) {
    if (
      ![
        "model",
        "contents",
        "systemInstruction",
        "generationConfig",
        "tools",
        "safetySettings",
        "toolConfig",
      ].includes(key)
    )
      losses.push({
        path: key,
        field: key,
        reason: "unmapped-field",
        detail: `Gemini ${key} has no IR equivalent`,
      });
  }
  return {
    value: {
      model: mapModel(
        options.modelMapper,
        (wire.model as string | undefined) ?? options.requestModel ?? "",
      ),
      ...(system.length ? { system } : {}),
      messages,
      ...(tools === undefined ? {} : { tools: tools.value }),
      ...(choice === undefined ? {} : { tool_choice: choice }),
      ...(native.length === 0 ? {} : { native }),
      ...(params === undefined ? {} : { params }),
    },
    losses,
  };
}

/**
 * Restores call order inside an answering user message (INV-3): wire
 * responses may arrive in any order, but IR tool results must follow the
 * preceding assistant's tool_use order.
 */
function mergeToolResultContents(messages: Message[]): Message[] {
  const out: Message[] = [];
  for (let start = 0; start < messages.length; ) {
    if (messages[start]!.role !== "user") {
      out.push(messages[start++]!);
      continue;
    }
    let end = start;
    let first = -1;
    let last = -1;
    while (end < messages.length && messages[end]!.role === "user") {
      if (
        messages[end]!.content.some((block) => block.type === "tool_result")
      ) {
        if (first < 0) first = end;
        last = end;
      }
      end++;
    }
    if (first < 0) {
      for (let i = start; i < end; i++) out.push(messages[i]!);
    } else {
      const mergeStart = Math.max(start, first - 1);
      for (let i = start; i < mergeStart; i++) out.push(messages[i]!);
      const content: Block[] = [];
      for (let i = mergeStart; i <= last; i++) {
        for (const block of messages[i]!.content) content.push(block);
      }
      out.push({ role: "user", content });
      for (let i = last + 1; i < end; i++) out.push(messages[i]!);
    }
    start = end;
  }
  return out;
}

function orderToolResults(messages: Message[]): void {
  const mismatch =
    "gemini: function responses do not match the preceding assistant calls";
  let order: string[] = [];
  for (const [i, message] of messages.entries()) {
    if (message.role === "assistant") {
      if (
        order.length ||
        message.content.some((block) => block.type === "tool_result")
      )
        throw new OxaError("invalid-input", mismatch);
      for (const block of message.content) {
        if (block.type === "tool_use") order.push(block.id);
      }
      continue;
    }
    const byId = new Map<string, Block>();
    const slots: number[] = [];
    message.content.forEach((block, index) => {
      if (block.type === "tool_result") {
        byId.set(block.tool_use_id, block);
        slots.push(index);
      }
    });
    if (slots.length === 0 && order.length === 0) continue;
    const ordered = order.map((id) => byId.get(id));
    if (
      slots.length !== order.length ||
      byId.size !== order.length ||
      new Set(order).size !== order.length ||
      ordered.some((block) => block === undefined)
    )
      throw new OxaError("invalid-input", mismatch);
    const content = [...message.content];
    slots.forEach((slot, index) => {
      content[slot] = ordered[index]!;
    });
    messages[i] = { ...message, content };
    order = [];
  }
  if (order.length) throw new OxaError("invalid-input", mismatch);
}
