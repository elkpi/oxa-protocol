import { OxaError } from "../../error.js";
import {
  isJsonArray,
  isJsonNumber,
  parseJson,
  type JsonObject,
} from "../../json/index.js";
import { sourceKeysOf } from "../../json/value.js";
import type { Loss } from "../../loss.js";
import { decodeRequest, type GeminiOptions } from "./request.js";
import { decodeResponse } from "./response.js";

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

function orderLosses(wire: JsonObject, losses: readonly Loss[]): Loss[] {
  const positions = new Map<string, number>();
  const fields = new Map<string, number>();
  let order = 0;
  const visit = (value: unknown, path: string): void => {
    if (!positions.has(path)) positions.set(path, order);
    order += 1;
    if (isJsonArray(value)) {
      value.forEach((child, i) => visit(child, `${path}[${i}]`));
    } else if (
      value !== null &&
      typeof value === "object" &&
      !isJsonNumber(value)
    ) {
      const obj = value as JsonObject;
      for (const key of sourceKeysOf(obj)) {
        const childPath = path === "" ? key : `${path}.${key}`;
        fields.set(JSON.stringify([childPath, key]), order);
        visit(obj[key], childPath);
      }
    }
  };
  visit(wire, "");
  const position = (loss: Loss): number =>
    (loss.reason === "unsupported-semantic"
      ? undefined
      : fields.get(JSON.stringify([loss.path, loss.field]))) ??
    positions.get(loss.path) ??
    Number.MAX_SAFE_INTEGER;
  return [...losses].sort((a, b) => position(a) - position(b));
}
export function decodeRequestJSON(raw: string, options: GeminiOptions = {}) {
  const wire = parseObject(raw);
  const result = decodeRequest(wire, options);
  return { ...result, losses: orderLosses(wire, result.losses) };
}
export function decodeResponseJSON(raw: string, options: GeminiOptions = {}) {
  const wire = parseObject(raw);
  const result = decodeResponse(wire, options);
  return { ...result, losses: orderLosses(wire, result.losses) };
}
export { decodeRequest, decodeResponse, type GeminiOptions };
export { encodeRequest, encodeResponse } from "./encode.js";
export { GeminiStreamDecoder } from "./streamin.js";
export { GeminiStreamEncoder } from "./streamout.js";
