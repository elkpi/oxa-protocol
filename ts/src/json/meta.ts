import type { JsonText } from "./types.js";

/** Source metadata retained for parsed or parser-owned JSON values. */
export interface JsonValueMeta {
  text?: JsonText;
  keys?: readonly string[];
  /** True when the value is a JSON object/array rather than a JsonNumber. */
  source?: boolean;
}

const metas = new WeakMap<object, JsonValueMeta>();

export function jsonValueMeta(value: object): JsonValueMeta | undefined {
  return metas.get(value);
}

export function setJsonValueMeta(value: object, meta: JsonValueMeta): void {
  metas.set(value, meta);
}

export function ensureJsonValueMeta(value: object): JsonValueMeta {
  let meta = metas.get(value);
  if (meta === undefined) {
    meta = {};
    metas.set(value, meta);
  }
  return meta;
}
