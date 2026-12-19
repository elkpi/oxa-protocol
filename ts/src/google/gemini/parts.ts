import { OxaError } from "../../error.js";
import type { Block } from "../../ir/index.js";
import {
  canonicalJson,
  isJsonArray,
  isJsonNumber,
  jsonText,
  sourceTextOf,
  stringifyJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import { sourceKeysOf } from "../../json/value.js";
import type { ConversionResult, Loss } from "../../loss.js";
import { CallRegistry } from "./call-registry.js";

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
function text(value: JsonValue | undefined, path: string): string {
  if (typeof value !== "string")
    throw new OxaError("type-violation", `gemini: ${path} must be a string`);
  return value;
}
function raw(value: JsonValue): string {
  return sourceTextOf(value) ?? stringifyJson(value);
}

/** Where a part sits: request indexes and, for responses, its source path. */
export interface PartLocation {
  readonly contentIndex: number;
  readonly partIndex: number;
  /** Source path for losses; defaults to `contents[i].parts[j]`. */
  readonly path?: string;
}

/** Decode a Gemini request/response part; tool calls share a conversation registry. */
export function decodePart(
  part: JsonObject,
  location: PartLocation,
  calls: CallRegistry,
  role: "user" | "model" | "tool" = "model",
  inResponse = false,
): ConversionResult<Block | undefined> {
  const { contentIndex, partIndex } = location;
  const path = location.path ?? `contents[${contentIndex}].parts[${partIndex}]`;
  const losses: Loss[] = [];
  const kinds = [
    "text",
    "inlineData",
    "fileData",
    "functionCall",
    "functionResponse",
    "executableCode",
    "codeExecutionResult",
    "toolCall",
    "toolResponse",
  ].filter((key) => part[key] !== undefined);
  if (kinds.length !== 1)
    throw new OxaError(
      "type-violation",
      `gemini: ${path} must contain exactly one content member`,
    );
  const signature =
    part.thoughtSignature === undefined || part.thoughtSignature === null
      ? undefined
      : text(part.thoughtSignature, `${path}.thoughtSignature`);
  if (signature === "")
    throw new OxaError(
      "type-violation",
      `gemini: ${path} signature must not be empty`,
    );
  for (const key of Object.keys(part)) {
    if (![...kinds, "thought", "thoughtSignature"].includes(key))
      losses.push({
        path: `${path}.${key}`,
        field: key,
        reason: "unmapped-field",
        detail: `Gemini part field ${key} has no IR equivalent`,
      });
  }
  if (part.text !== undefined) {
    const value = text(part.text, `${path}.text`);
    if (part.thought !== undefined && typeof part.thought !== "boolean")
      throw new OxaError(
        "type-violation",
        `gemini: ${path}.thought must be boolean`,
      );
    return {
      value:
        part.thought === true
          ? {
              type: "thinking",
              thinking: value,
              ...(signature === undefined ? {} : { signature }),
            }
          : {
              type: "text",
              text: value,
              ...(signature === undefined ? {} : { signature }),
            },
      losses,
    };
  }
  if (part.functionCall !== undefined) {
    const call = object(part.functionCall, `${path}.functionCall`);
    const name = text(call.name, `${path}.functionCall.name`);
    if (!name)
      throw new OxaError(
        "type-violation",
        `gemini: ${path} functionCall requires name`,
      );
    const args =
      call.args === undefined
        ? "{}"
        : raw(object(call.args, `${path}.functionCall.args`));
    const nativeId =
      call.id === undefined
        ? undefined
        : text(call.id, `${path}.functionCall.id`);
    const id = nativeId || `gemini_call_${contentIndex}_${partIndex}`;
    calls.add(id, name, nativeId);
    for (const key of sourceKeysOf(call))
      if (key !== "id" && key !== "name" && key !== "args")
        losses.push({
          path: `${path}.functionCall.${key}`,
          field: key,
          reason: "unmapped-field",
          detail: `Gemini ${key} has no IR equivalent`,
        });
    return {
      value: {
        type: "tool_use",
        id,
        name,
        input: jsonText(args),
        ...(signature === undefined ? {} : { signature }),
      },
      losses,
    };
  }
  if (part.functionResponse !== undefined) {
    const response = object(part.functionResponse, `${path}.functionResponse`);
    const name = text(response.name, `${path}.functionResponse.name`);
    const id =
      response.id === undefined
        ? undefined
        : text(response.id, `${path}.functionResponse.id`);
    const body = object(response.response, `${path}.functionResponse.response`);
    const isError = !("output" in body) && "error" in body;
    const payload = isError ? body.error : body.output;
    const projection =
      payload === undefined
        ? canonicalJson(body)
        : typeof payload === "string"
          ? payload
          : canonicalJson(payload);
    if (response.parts !== undefined && !isJsonArray(response.parts))
      throw new OxaError(
        "type-violation",
        `gemini: ${path}.functionResponse.parts must be an array`,
      );
    const nested =
      response.parts === undefined
        ? []
        : (response.parts as readonly JsonValue[]);
    const content: Block[] =
      projection !== "" || nested.length === 0
        ? [{ type: "text", text: projection }]
        : [];
    nested.forEach((value, index) => {
      const nestedPath = `${path}.functionResponse.parts[${index}]`;
      const child = object(value, nestedPath);
      if (
        child.text === undefined &&
        child.inlineData === undefined &&
        child.fileData === undefined
      ) {
        losses.push({
          path: nestedPath,
          field: "type",
          reason: "unsupported-semantic",
          detail: "Gemini part has no supported IR representation",
        });
        return;
      }
      const decoded = decodePart(
        child,
        { contentIndex, partIndex, path: nestedPath },
        calls,
        role === "user" ? "tool" : "model",
        inResponse,
      );
      if (decoded.value !== undefined) content.push(decoded.value);
      losses.push(...decoded.losses);
    });
    for (const key of sourceKeysOf(response))
      if (
        key !== "id" &&
        key !== "name" &&
        key !== "response" &&
        key !== "parts"
      )
        losses.push({
          path: `${path}.functionResponse.${key}`,
          field: key,
          reason: "unmapped-field",
          detail: `Gemini ${key} has no IR equivalent`,
        });
    return {
      value: {
        type: "tool_result",
        tool_use_id: calls.resolve(id, name),
        content,
        ...(isError ? { is_error: true } : {}),
        ...(role === "user"
          ? {
              native: [
                {
                  source: "google",
                  kind: "function_response",
                  value: raw(body),
                },
              ],
            }
          : {}),
      },
      losses,
    };
  }
  const inline = part.inlineData !== undefined;
  if (inline || part.fileData !== undefined) {
    if (part.inlineData === null || part.fileData === null)
      throw new OxaError(
        "type-violation",
        `gemini: ${path} media must be an object`,
      );
    if (signature !== undefined)
      throw new OxaError(
        "type-violation",
        `gemini: ${path} media must not carry a signature`,
      );
    const mediaObject = object(inline ? part.inlineData : part.fileData, path);
    const mediaPath = `${path}.${inline ? "inlineData" : "fileData"}`;
    const sourceKey = inline ? "data" : "fileUri";
    const mime = text(mediaObject.mimeType, `${mediaPath}.mimeType`);
    if (mime === "")
      throw new OxaError(
        "type-violation",
        `gemini: ${mediaPath}.mimeType must not be empty`,
      );
    for (const key of sourceKeysOf(mediaObject)) {
      if (key !== "mimeType" && key !== sourceKey)
        losses.push({
          path: `${mediaPath}.${key}`,
          field: key,
          reason: "unmapped-field",
          detail: `Gemini ${key} has no IR equivalent`,
        });
    }
    if (
      (role === "user" || role === "tool") &&
      mime.toLowerCase().startsWith("audio/")
    ) {
      const value = text(mediaObject[sourceKey], `${mediaPath}.${sourceKey}`);
      if (value === "" || mime.length === "audio/".length)
        throw new OxaError(
          "type-violation",
          `gemini: ${mediaPath} audio source and MIME subtype must not be empty`,
        );
      return {
        value: {
          type: "audio",
          source: inline
            ? { type: "inline", media_type: mime, data: value }
            : {
                type: "reference",
                provider: "google",
                reference_type: "file_uri",
                value,
                media_type: mime,
              },
        },
        losses,
      };
    }
    if (inResponse && mime.toLowerCase().startsWith("audio/")) {
      const value = text(mediaObject[sourceKey], `${mediaPath}.${sourceKey}`);
      if (value === "" || mime.length === "audio/".length)
        throw new OxaError(
          "type-violation",
          `gemini: ${mediaPath} audio source and MIME subtype must not be empty`,
        );
      return {
        value: undefined,
        losses: [
          {
            path,
            field: "type",
            reason: "unsupported-semantic",
            detail: "audio input has no representation on the target face",
          },
        ],
      };
    }
    if (mime.startsWith("image/") || mime === "application/pdf") {
      const location = inline
        ? { data: text(mediaObject.data, `${mediaPath}.data`) }
        : { url: text(mediaObject.fileUri, `${mediaPath}.fileUri`) };
      return {
        value: {
          type: mime === "application/pdf" ? "document" : "image",
          ...(mime === "application/pdf" && !inline
            ? {}
            : { media_type: mime }),
          ...location,
        },
        losses,
      };
    }
  }
  const server = [
    "executableCode",
    "codeExecutionResult",
    "toolCall",
    "toolResponse",
  ].some((key) => part[key] !== undefined);
  return {
    value: undefined,
    losses: [
      {
        path,
        field: "type",
        reason: "unsupported-semantic",
        detail: server
          ? "Gemini server tool history has no IR equivalent"
          : "Gemini part has no supported IR representation",
      },
    ],
  };
}
