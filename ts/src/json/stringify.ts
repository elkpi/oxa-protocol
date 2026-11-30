import { OxaError } from "../error.js";
import {
  isJsonArray,
  isJsonNumber,
  type JsonNumber,
  type JsonValue,
} from "./types.js";
import { sourceTextOf } from "./value.js";

const numberToken = new RegExp(
  "^-?(?:0|[1-9][0-9]*)(?:\\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$",
);

/** Serializes a lossless JSON value without normalizing number tokens. */
export function stringifyJson(value: JsonValue): string {
  if (value === null) return "null";
  if (typeof value === "boolean") return value ? "true" : "false";
  if (typeof value === "string") return quoteString(value);
  if (isJsonNumber(value)) return stringifyNumber(value);
  if (isJsonArray(value)) return `[${value.map(stringifyJson).join(",")}]`;
  const source = sourceTextOf(value);
  if (source !== undefined) return source;
  return `{${Object.keys(value)
    .map((key) => `${quoteString(key)}:${stringifyJson(value[key]!)}`)
    .join(",")}}`;
}

/**
 * Serializes a lossless JSON value to canonical compact text: whitespace-free,
 * number tokens preserved, and source spans ignored (unlike `stringifyJson`).
 */
export function canonicalJson(value: JsonValue): string {
  const source = sourceTextOf(value);
  if (source !== undefined) return compactSource(source);
  if (value === null) return "null";
  if (typeof value === "boolean") return value ? "true" : "false";
  if (typeof value === "string") return quoteString(value);
  if (isJsonNumber(value)) return stringifyNumber(value);
  if (isJsonArray(value)) return `[${value.map(canonicalJson).join(",")}]`;
  return `{${Object.keys(value)
    .map((key) => `${quoteString(key)}:${canonicalJson(value[key]!)}`)
    .join(",")}}`;
}

function compactSource(source: string): string {
  let output = "";
  let inString = false;
  let escaped = false;
  for (const character of source) {
    if (inString) {
      output += character;
      if (escaped) escaped = false;
      else if (character === "\\") escaped = true;
      else if (character === '"') inString = false;
    } else if (character === '"') {
      inString = true;
      output += character;
    } else if (!" \t\r\n".includes(character)) {
      output += character;
    }
  }
  return output;
}

function stringifyNumber(value: JsonNumber): string {
  if (
    typeof value.token !== "string" ||
    !numberToken.test(value.token) ||
    value.isInteger !== !/[.eE]/.test(value.token)
  ) {
    throw new OxaError("invalid-json", "invalid JsonNumber token");
  }
  return value.token;
}

function quoteString(value: string): string {
  let output = '"';
  for (const character of value) {
    switch (character) {
      case '"':
        output += '\\"';
        break;
      case "\\":
        output += "\\\\";
        break;
      case "\b":
        output += "\\b";
        break;
      case "\f":
        output += "\\f";
        break;
      case "\n":
        output += "\\n";
        break;
      case "\r":
        output += "\\r";
        break;
      case "\t":
        output += "\\t";
        break;
      default:
        if (character < " ") {
          output += `\\u${character.codePointAt(0)!.toString(16).padStart(4, "0")}`;
        } else {
          output += character;
        }
    }
  }
  return `${output}"`;
}
