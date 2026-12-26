import { OxaError } from "../error.js";
import {
  ensureJsonValueMeta,
  jsonValueMeta,
  setJsonValueMeta,
} from "./meta.js";
import {
  isJsonNumber,
  type JsonInput,
  type JsonNumber,
  type JsonObject,
  type JsonText,
  type JsonValue,
} from "./types.js";

export function sourceKeysOf(value: object): readonly string[] {
  const meta = jsonValueMeta(value);
  if (meta?.keys !== undefined) return meta.keys;
  const keys = Object.keys(value);
  if (meta?.source === true) meta.keys = keys;
  return keys;
}

export function withSourceKeys(
  value: JsonObject,
  keys: readonly string[],
): JsonObject {
  ensureJsonValueMeta(value).keys = keys;
  return value;
}

/** Returns the exact source token registered for a lossless JSON object. */
export function sourceTextOf(value: JsonValue): JsonText | undefined {
  return typeof value === "object" && value !== null
    ? jsonValueMeta(value)?.text
    : undefined;
}

/** Registers exact source text for an object without changing its identity. */
export function withSourceText(
  value: JsonObject,
  source: JsonText,
): JsonObject {
  const meta = ensureJsonValueMeta(value);
  meta.text = source;
  meta.source = true;
  return value;
}

/** Registers the original JSON token for a parsed array. */
export function withArraySourceText<T extends readonly JsonValue[]>(
  value: T,
  source: JsonText,
): T {
  setJsonValueMeta(value, { text: source });
  return value;
}

/** Registers parsed object source text and optional source key order at once. */
export function withSourceObject(
  value: JsonObject,
  source: JsonText,
  keys?: readonly string[],
): JsonObject {
  setJsonValueMeta(
    value,
    keys === undefined
      ? { text: source, source: true }
      : { text: source, keys, source: true },
  );
  return value;
}

/** Constructs an integer JSON token without number precision loss. */
export function integer(value: bigint): JsonNumber {
  return { kind: "number", token: value.toString(), isInteger: true };
}

/** Marks caller-owned JSON source text as opaque converter input. */
export function jsonText(value: string): JsonText {
  return value as JsonText;
}

/** Explicitly canonicalizes ordinary JavaScript values into lossless JSON. */
export function fromValue(value: JsonInput): JsonValue {
  if (value === null || typeof value === "boolean" || typeof value === "string")
    return value;
  if (typeof value === "bigint") return integer(value);
  if (typeof value === "number") {
    if (!Number.isFinite(value))
      throw new OxaError("invalid-json", "JSON numbers must be finite");
    const token = value.toString();
    return { kind: "number", token, isInteger: Number.isInteger(value) };
  }
  if (isJsonNumber(value)) return value;
  if (Array.isArray(value)) return value.map(fromValue);
  const object: Record<string, JsonValue> = {};
  for (const [key, child] of Object.entries(value))
    object[key] = fromValue(child);
  return object;
}
