import { OxaError } from "../error.js";
import { parseJson } from "./parse.js";
import {
  isJsonArray,
  isJsonNumber,
  type JsonObject,
  type JsonValue,
} from "./types.js";
import { sourceTextOf } from "./value.js";

function sameValue(a: JsonValue, b: JsonValue): boolean {
  if (a === b) return true;
  if (
    a === null ||
    b === null ||
    typeof a !== "object" ||
    typeof b !== "object"
  )
    return false;
  const aNumber = isJsonNumber(a);
  const bNumber = isJsonNumber(b);
  if (aNumber || bNumber) {
    return (
      aNumber && bNumber && a.token === b.token && a.isInteger === b.isInteger
    );
  }
  const aArray = isJsonArray(a);
  if (aArray || isJsonArray(b)) {
    if (!aArray || !isJsonArray(b) || a.length !== b.length) return false;
    for (let index = 0; index < a.length; index += 1) {
      if (!sameValue(a[index]!, b[index]!)) return false;
    }
    return true;
  }
  const aObject = a as JsonObject;
  const bObject = b as JsonObject;
  const keys = Object.keys(aObject);
  if (keys.length !== Object.keys(bObject).length) return false;
  for (let index = 0; index < keys.length; index += 1) {
    const key = keys[index]!;
    if (
      !Object.prototype.hasOwnProperty.call(bObject, key) ||
      !sameValue(aObject[key]!, bObject[key]!)
    )
      return false;
  }
  return true;
}

/** 原始文本与当前值不一致时拒绝使用过期文本。 */
export function assertSourceMatches(value: JsonObject): void {
  const visit = (node: JsonValue): void => {
    if (node === null || typeof node !== "object" || isJsonNumber(node)) return;
    if (isJsonArray(node)) {
      node.forEach(visit);
      return;
    }
    const source = sourceTextOf(node);
    if (source !== undefined) {
      if (!sameValue(parseJson(source), node)) {
        throw new OxaError(
          "invalid-json",
          "response format schema source no longer matches its value",
        );
      }
      return;
    }
    for (const key of Object.keys(node)) visit(node[key]!);
  };
  visit(value);
}
