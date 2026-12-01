import { OxaError } from "../../error.js";
import {
  isJsonArray,
  isJsonNumber,
  parseJson,
  type JsonObject,
} from "../../json/index.js";
import { sourceKeysOf } from "../../json/value.js";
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

export function decodeRequestJSON(raw: string, options: GeminiOptions = {}) {
  const wire = parseObject(raw);
  const result = decodeRequest(wire, options);
  const positions = new Map<string, number>();
  const visit = (value: unknown, path: string): void => {
    positions.set(path, positions.size);
    if (isJsonArray(value)) {
      value.forEach((child, i) => visit(child, `${path}[${i}]`));
    } else if (
      value !== null &&
      typeof value === "object" &&
      !isJsonNumber(value)
    ) {
      const obj = value as JsonObject;
      for (const key of sourceKeysOf(obj))
        visit(obj[key], path === "" ? key : `${path}.${key}`);
    }
  };
  visit(wire, "");
  return {
    ...result,
    losses: [...result.losses].sort(
      (a, b) =>
        (positions.get(a.path) ?? Number.MAX_SAFE_INTEGER) -
        (positions.get(b.path) ?? Number.MAX_SAFE_INTEGER),
    ),
  };
}
export function decodeResponseJSON(raw: string, options: GeminiOptions = {}) {
  return decodeResponse(parseObject(raw), options);
}
export { decodeRequest, decodeResponse, type GeminiOptions };
export { encodeRequest, encodeResponse } from "./encode.js";
export { GeminiStreamDecoder } from "./streamin.js";
export { GeminiStreamEncoder } from "./streamout.js";
