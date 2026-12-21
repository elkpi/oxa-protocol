import { OxaError } from "../../error.js";
import {
  isJsonArray,
  isJsonNumber,
  parseJson,
  type JsonObject,
} from "../../json/index.js";
import { orderJsonLosses } from "../../json/loss-order.js";
import { decodeRequest, type GeminiOptions } from "./request.js";
import {
  decodeResponse,
  decodeResponseWithCitations,
  decodeResponseWithSignatureBindings,
} from "./response.js";

function parseObject(raw: string): JsonObject {
  const value = parseJson(raw);
  if (
    value === null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    throw new OxaError("type-violation", "gemini: payload must be an object");
  return value;
}

export function decodeRequestJSON(raw: string, options: GeminiOptions = {}) {
  const wire = parseObject(raw);
  const result = decodeRequest(wire, options);
  return { ...result, losses: orderJsonLosses(wire, result.losses) };
}
export function decodeResponseJSON(raw: string, options: GeminiOptions = {}) {
  const wire = parseObject(raw);
  const result = decodeResponse(wire, options);
  return { ...result, losses: orderJsonLosses(wire, result.losses) };
}
export function decodeResponseJSONWithCitations(
  raw: string,
  options: GeminiOptions = {},
) {
  const wire = parseObject(raw);
  const result = decodeResponseWithCitations(wire, options);
  return { ...result, losses: orderJsonLosses(wire, result.losses) };
}
export function decodeResponseJSONWithSignatureBindings(
  raw: string,
  options: GeminiOptions = {},
) {
  const wire = parseObject(raw);
  const result = decodeResponseWithSignatureBindings(wire, options);
  return { ...result, losses: orderJsonLosses(wire, result.losses) };
}
export {
  decodeRequest,
  decodeResponse,
  decodeResponseWithCitations,
  decodeResponseWithSignatureBindings,
  type GeminiOptions,
};
export type { GeminiStreamDecoderOptions } from "./streamin.js";
export {
  encodeRequest,
  encodeRequestStrictSchema,
  encodeResponse,
  encodeResponseWithTerminal,
  type GeminiEncodeOptions,
} from "./encode.js";
export { GeminiStreamDecoder } from "./streamin.js";
export { GeminiStreamEncoder } from "./streamout.js";
