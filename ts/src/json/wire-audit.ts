import { isJsonNumber, type JsonObject } from "./index.js";
import { parseJson, parseJsonLite } from "./parse.js";
import { sourceKeysOf } from "./value.js";
import { OxaError } from "../error.js";
import type { Loss } from "../loss.js";
import { parsePath, type PathSegment } from "./path.js";

/**
 * A field audit spec for one wire object shape. `fields` maps known property
 * names to the spec of their value; a missing key means the property is
 * unknown (one `unmapped-field` loss), and a `undefined` value means the
 * property is known but its value is opaque and never traversed. `variant`
 * derives the effective spec for discriminated unions from the node itself;
 * returning `undefined` stops the walk (the whole unit is unsupported and is
 * reported elsewhere as one loss).
 */
export interface WireAuditSpec {
  readonly fields?:
    | Readonly<Record<string, WireAuditSpec | undefined>>
    | undefined;
  /** Members that are standard for this position but that the IR does not
   * model; they report unmapped-standard-field (spec/02 §4.1). */
  readonly standard?: readonly string[] | undefined;
  readonly items?: WireAuditSpec | undefined;
  readonly variant?:
    | ((node: JsonObject) => WireAuditSpec | undefined)
    | undefined;
  /**
   * When true, unknown properties on this object are loss-free: their values
   * are retained by the decoder for same-face replay (spec/02 s4) instead of
   * being dropped and lossed. Known properties are still audited.
   */
  readonly retainExtra?: boolean | undefined;
}

export interface WireAudit {
  readonly losses: readonly Loss[];
  /** Opaque source-order map consumed by `mergeWireLosses`. */
  readonly keyOrder: ReadonlyMap<string, number>;
}

const EMPTY_ORDER: ReadonlyMap<string, number> = new Map();

function recordKey(keyOrder: Map<string, number>, key: string): void {
  if (!keyOrder.has(key)) keyOrder.set(key, keyOrder.size);
}

function pathOfSegments(segments: readonly PathSegment[]): string {
  let path = "";
  for (const segment of segments) {
    if (typeof segment === "number") path += `[${segment}]`;
    else path = path === "" ? segment : `${path}.${segment}`;
  }
  return path;
}

/**
 * Walks a parsed wire document and reports every unrecognized property as one
 * `unmapped-field` loss. Presence alone triggers a loss; values are never
 * type-checked or recursed into for unknown keys. Array elements and object
 * members are visited in source encounter order.
 */
export function auditWire(
  root: unknown,
  spec: WireAuditSpec,
  droppedUnits: readonly string[] = [],
  overrides?: WeakMap<object, WireAuditSpec>,
  recordOrder = true,
): WireAudit {
  const losses: Loss[] = [];
  const keyOrder = recordOrder ? new Map<string, number>() : undefined;
  const dropped = droppedUnits.length === 0 ? undefined : new Set(droppedUnits);
  const segments: PathSegment[] = [];
  const visit = (
    node: unknown,
    shape: WireAuditSpec | undefined,
    emptyPath: boolean,
  ): void => {
    if (!emptyPath && keyOrder !== undefined) {
      recordKey(keyOrder, nodeKey(segments));
    }
    if (node === null || typeof node !== "object" || shape === undefined)
      return;
    if (
      !emptyPath &&
      dropped !== undefined &&
      dropped.has(pathOfSegments(segments))
    )
      return;
    shape = overrides?.get(node) ?? shape;
    if (Array.isArray(node)) {
      const items = shape.items;
      if (items === undefined) return;
      for (let index = 0; index < node.length; index += 1) {
        if (!(index in node)) continue;
        segments.push(index);
        visit(node[index], items, false);
        segments.pop();
      }
      return;
    }
    const object = node as JsonObject;
    let effective = shape;
    if (shape.variant !== undefined) {
      const variant = shape.variant(object);
      if (variant === undefined) return;
      effective = variant;
    }
    const fields = effective.fields;
    if (fields === undefined) return;
    for (const key of sourceKeysOf(object)) {
      if (keyOrder !== undefined) {
        recordKey(keyOrder, fieldKey(segments, key));
      }
      if (!Object.prototype.hasOwnProperty.call(fields, key)) {
        if (!effective.retainExtra) {
          losses.push({
            path: joinPath(pathOfSegments(segments), key),
            field: key,
            reason: effective.standard?.includes(key)
              ? "unmapped-standard-field"
              : "unmapped-field",
          });
        }
        continue;
      }
      const childShape = fields[key];
      if (keyOrder === undefined && childShape === undefined) continue;
      segments.push(key);
      visit(object[key], childShape, emptyPath && key === "");
      segments.pop();
    }
  };
  visit(root, spec, true);
  return { losses, keyOrder: keyOrder ?? EMPTY_ORDER };
}

const nodeKey = (segments: readonly PathSegment[]): string =>
  JSON.stringify(["node", segments]);
const fieldKey = (parent: readonly PathSegment[], key: string): string =>
  JSON.stringify(["field", parent, key]);

function recordOrder(keyOrder: Map<string, number>, key: string): void {
  if (!keyOrder.has(key)) keyOrder.set(key, keyOrder.size);
}

/** Paths of whole units a converter reported as unsupported (spec/02 §4). */
export function droppedUnits(losses: readonly Loss[]): string[] {
  const dropped: string[] = [];
  for (const loss of losses)
    if (loss.reason === "unsupported-semantic") dropped.push(loss.path);
  // A parent-level extra_content loss covers the whole extension unit; do not
  // additionally audit its child keys (spec/10 N-CC-18).
  for (const loss of losses)
    if (loss.field === "extra_content")
      dropped.push(`${loss.path}.extra_content`);
  // A skipped part is carried as the event's `part` member; absorb its
  // children so an unmodeled field inside the dropped unit does not produce
  // a second loss. Mapped aliases are included so the same unit is absorbed
  // where an envelope spells it differently (spec/02 §4, spec/20 N-S-3).
  const initial = dropped.length;
  for (let index = 0; index < initial; index += 1) {
    const partSource = partSourcePath(dropped[index]!);
    if (partSource !== undefined) {
      dropped.push(partSource);
      dropped.push(`response.${dropped[index]}`);
      dropped.push(`response.${partSource}`);
    }
  }
  return dropped;
}

/** Maps a logical `output[i].content[j]` or `output[i].summary[j]` path to the
 * event's `part` member. */
function partSourcePath(path: string): string | undefined {
  if (!path.startsWith("output[")) return undefined;
  const close = path.indexOf("]");
  if (close === -1) return undefined;
  const tail = path.slice(close + 1);
  const member = tail.startsWith(".content[")
    ? ".content["
    : tail.startsWith(".summary[")
      ? ".summary["
      : undefined;
  if (member === undefined) return undefined;
  const partClose = tail.indexOf("]");
  if (partClose === -1) return undefined;
  return `part${tail.slice(partClose + 1)}`;
}

const lossKey = (loss: Loss): string =>
  `${loss.path}\u0000${loss.field}\u0000${loss.reason}`;

const maxOrder = Number.MAX_SAFE_INTEGER;

/**
 * Merges converter losses with audit losses in source encounter order.
 * Converter losses keep their relative order; audit losses already follow key
 * order. A loss the converter already reported suppresses the duplicate audit
 * loss for the same (path, field, reason); distinct source constructs are
 * never deduplicated.
 */
export function mergeWireLosses(
  converterLosses: readonly Loss[],
  audit: WireAudit,
): Loss[] {
  if (converterLosses.length === 0 && audit.losses.length === 0) return [];
  const seen = new Set<string>();
  const entries = converterLosses.map((loss, index) => ({
    loss,
    order: lossKeyOrder(loss, audit.keyOrder),
    index,
  }));
  for (const entry of entries) {
    seen.add(lossKey(entry.loss));
  }
  for (const loss of audit.losses) {
    const key = lossKey(loss);
    if (seen.has(key)) continue;
    seen.add(key);
    entries.push({
      loss,
      order: lossKeyOrder(loss, audit.keyOrder),
      index: entries.length,
    });
  }
  entries.sort((left, right) =>
    left.order === right.order
      ? left.index - right.index
      : left.order - right.order,
  );
  return entries.map((entry) => entry.loss);
}

/**
 * Lists the source-document paths a logical loss path may anchor at: the path
 * itself, its nested response/delta spellings, and the item/part remappings
 * streaming events use. Mapped aliases come before nothing here — callers
 * decide precedence (spec/02 §7).
 */
function lossPathCandidates(path: string): readonly string[] {
  const candidates = [path, `response.${path}`, `delta.${path}`];
  if (path.startsWith("output[")) {
    const close = path.indexOf("]");
    if (close !== -1) {
      const tail = path.slice(close + 1);
      candidates.push(`item${tail}`);
      if (tail.startsWith(".content[") || tail.startsWith(".summary[")) {
        const partClose = tail.indexOf("]");
        if (partClose !== -1)
          candidates.push(`part${tail.slice(partClose + 1)}`);
      }
    }
  }
  const block = path.indexOf(".content_block");
  if (block !== -1) candidates.push(path.slice(block + 1));
  return candidates;
}

function lossKeyOrder(
  loss: Loss,
  keyOrder: ReadonlyMap<string, number>,
): number {
  const candidates = lossPathCandidates(loss.path);
  for (const candidate of candidates) {
    let parent: PathSegment[] | undefined;
    if (candidate === loss.field) parent = [];
    else {
      const suffix = `.${loss.field}`;
      if (candidate.endsWith(suffix))
        parent = parsePath(candidate.slice(0, -suffix.length));
    }
    if (parent !== undefined) {
      const order = keyOrder.get(fieldKey(parent, loss.field));
      if (order !== undefined) return order;
    } else {
      // A loss rooted at its parent object (e.g. a malformed extra_content at
      // the tool-call path, field extra_content) orders by that member's key,
      // not by the parent object's.
      const direct = keyOrder.get(fieldKey(parsePath(candidate), loss.field));
      if (direct !== undefined) return direct;
    }
  }
  for (const candidate of candidates) {
    const order = keyOrder.get(nodeKey(parsePath(candidate)));
    if (order !== undefined) return order;
  }
  return maxOrder;
}

function joinPath(base: string, key: string): string {
  return base === "" ? key : `${base}.${key}`;
}

function normalizeEvent(node: unknown, shape: WireAuditSpec | undefined): void {
  if (node === null || typeof node !== "object" || shape === undefined) return;
  if (Array.isArray(node)) {
    const items = shape.items;
    if (items === undefined) return;
    for (let index = 0; index < node.length; index += 1) {
      if (index in node) normalizeEvent(node[index], items);
    }
    return;
  }
  const object = node as JsonObject;
  const effective = shape.variant === undefined ? shape : shape.variant(object);
  const fields = effective?.fields;
  if (fields === undefined) return;
  for (const key of sourceKeysOf(object)) {
    if (!Object.prototype.hasOwnProperty.call(fields, key)) continue;
    const value = object[key];
    if (
      (key === "index" || key === "output_index" || key === "content_index") &&
      isJsonNumber(value)
    ) {
      if (!value.isInteger || !Number.isSafeInteger(Number(value.token))) {
        throw new OxaError("type-violation", `${key} must be a safe integer`);
      }
      (object as Record<string, unknown>)[key] = Number(value.token);
    } else {
      const childShape = fields[key];
      if (childShape !== undefined) normalizeEvent(value, childShape);
    }
  }
}

export function parseWireEvent(
  raw: string,
  spec: WireAuditSpec,
  retainSource = true,
): unknown {
  const root = retainSource ? parseJson(raw) : parseJsonLite(raw);
  if (
    root === null ||
    typeof root !== "object" ||
    Array.isArray(root) ||
    isJsonNumber(root)
  ) {
    throw new OxaError("type-violation", "stream event must be an object");
  }
  normalizeEvent(root, spec);
  return root;
}
