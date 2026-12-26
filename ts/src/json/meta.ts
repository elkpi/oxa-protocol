import type { JsonText } from "./types.js";

/** Source metadata retained for parsed or parser-owned JSON values. */
export interface JsonValueMeta {
  text?: JsonText;
  keys?: readonly string[];
  /** True when the value is a JSON object/array rather than a JsonNumber. */
  source?: boolean;
}

/** Hidden symbol property for metadata on extensible parser-owned values. */
const META = Symbol("oxa.jsonMeta");
const fallbackMetas = new WeakMap<object, JsonValueMeta>();

type WithMeta = { [META]?: JsonValueMeta };

export function jsonValueMeta(value: object): JsonValueMeta | undefined {
  return (value as WithMeta)[META] ?? fallbackMetas.get(value);
}

export function setJsonValueMeta(value: object, meta: JsonValueMeta): void {
  if (Object.isExtensible(value)) {
    Object.defineProperty(value, META, {
      value: meta,
      enumerable: false,
      writable: true,
      configurable: true,
    });
  } else {
    fallbackMetas.set(value, meta);
  }
}

export function ensureJsonValueMeta(value: object): JsonValueMeta {
  let meta = jsonValueMeta(value);
  if (meta === undefined) {
    meta = {};
    setJsonValueMeta(value, meta);
  }
  return meta;
}
