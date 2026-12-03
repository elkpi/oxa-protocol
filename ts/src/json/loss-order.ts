import type { Loss } from "../loss.js";
import { parsePath, type PathSegment } from "./path.js";
import { isJsonArray, isJsonNumber, type JsonObject } from "./types.js";
import { sourceKeysOf } from "./value.js";

export function orderJsonLosses(
  wire: JsonObject,
  losses: readonly Loss[],
): Loss[] {
  if (losses.length < 2) return [...losses];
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
    const suffix = `.${loss.field}`;
    if (loss.path.endsWith(suffix))
      return JSON.stringify([
        parsePath(loss.path.slice(0, -suffix.length)),
        loss.field,
      ]);
    return JSON.stringify([parsePath(loss.path), loss.field]);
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
