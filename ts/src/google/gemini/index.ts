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

type PathSegment = string | number;
const PATH_PART = /([^.[\]]+)|\[(\d+)\]/g;

/** Splits a loss path into segments; a root key containing dots stays one segment. */
function parsePath(path: string): PathSegment[] {
  const segments: PathSegment[] = [];
  for (const match of path.matchAll(PATH_PART))
    segments.push(match[1] !== undefined ? match[1] : Number(match[2]));
  return segments;
}

function orderLosses(wire: JsonObject, losses: readonly Loss[]): Loss[] {
  const positions = new Map<string, number>();
  const fields = new Map<string, number>();
  let order = 0;
  const visit = (value: unknown, segments: PathSegment[]): void => {
    const nodeKey = JSON.stringify(segments);
    if (!positions.has(nodeKey)) positions.set(nodeKey, order);
    order += 1;
    if (isJsonArray(value)) {
      value.forEach((child, i) => visit(child, [...segments, i]));
    } else if (
      value !== null &&
      typeof value === "object" &&
      !isJsonNumber(value)
    ) {
      const obj = value as JsonObject;
      for (const key of sourceKeysOf(obj)) {
        fields.set(JSON.stringify([segments, key]), order);
        visit(obj[key], [...segments, key]);
      }
    }
  };
  visit(wire, []);
  const fieldKey = (loss: Loss): string => {
    if (loss.path === loss.field) return JSON.stringify([[], loss.field]);
    const segments = parsePath(loss.path);
    const last = segments[segments.length - 1];
    if (last !== undefined && String(last) === loss.field)
      return JSON.stringify([segments.slice(0, -1), loss.field]);
    return JSON.stringify([segments, loss.field]);
  };
  const position = (loss: Loss): number => {
    if (loss.reason !== "unsupported-semantic") {
      const found = fields.get(fieldKey(loss));
      if (found !== undefined) return found;
    }
    return (
      positions.get(JSON.stringify(parsePath(loss.path))) ??
      Number.MAX_SAFE_INTEGER
    );
  };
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
