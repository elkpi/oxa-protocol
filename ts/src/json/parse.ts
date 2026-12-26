import { OxaError } from "../error.js";
import { setJsonValueMeta } from "./meta.js";
import type { JsonNumber, JsonObject, JsonValue } from "./types.js";
import { jsonText, withArraySourceText, withSourceObject } from "./value.js";

const numberPattern = /-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?/y;

const QUOTE = 0x22;
const BACKSLASH = 0x5c;
const LEFT_BRACE = 0x7b;
const RIGHT_BRACE = 0x7d;
const LEFT_BRACKET = 0x5b;
const RIGHT_BRACKET = 0x5d;
const COLON = 0x3a;
const COMMA = 0x2c;

/** Parses JSON while retaining every number token exactly as supplied. */
export function parseJson(source: string): JsonValue {
  return new Parser(source, true).parse();
}

/** Parses JSON without retaining source text, for decoders that never replay
 * raw event nodes. Source-key order and JsonNumber classification stay exact. */
export function parseJsonLite(source: string): JsonValue {
  return new Parser(source, false).parse();
}

/** Whether a parsed object could otherwise be mistaken for a JsonNumber. */
function looksLikeJsonNumber(object: Record<string, JsonValue>): boolean {
  return (
    object.kind === "number" &&
    typeof object.token === "string" &&
    typeof object.isInteger === "boolean"
  );
}

/** Object.keys sorts array-index keys first; source order needs the keys. */
function isArrayIndexKey(key: string): boolean {
  const length = key.length;
  if (length === 0 || length > 10) return false;
  const first = key.charCodeAt(0);
  if (first < 0x30 || first > 0x39) return false;
  if (length > 1 && first === 0x30) return false;
  const value = Number(key);
  return (
    Number.isInteger(value) && value <= 4294967294 && String(value) === key
  );
}

class Parser {
  #position = 0;

  constructor(
    private readonly source: string,
    private readonly retainSource: boolean,
  ) {}

  parse(): JsonValue {
    this.skipWhitespace();
    const value = this.parseValue();
    this.skipWhitespace();
    if (this.#position !== this.source.length) {
      this.fail("unexpected trailing JSON input");
    }
    return value;
  }

  private parseValue(): JsonValue {
    const source = this.source;
    const code = source.charCodeAt(this.#position);
    if (code === QUOTE) return this.parseString();
    if (code === LEFT_BRACE) return this.parseObject();
    if (code === LEFT_BRACKET) {
      if (!this.retainSource) return this.parseArray();
      const start = this.#position;
      const value = this.parseArray();
      return withArraySourceText(
        value,
        jsonText(source.slice(start, this.#position)),
      );
    }
    if (code === 0x74) return this.parseKeyword("true", true);
    if (code === 0x66) return this.parseKeyword("false", false);
    if (code === 0x6e) return this.parseKeyword("null", null);
    if (code === 0x2d || (code >= 0x30 && code <= 0x39)) {
      return this.parseNumber();
    }
    this.fail("expected a JSON value");
  }

  private parseKeyword<T extends null | boolean>(keyword: string, value: T): T {
    if (!this.source.startsWith(keyword, this.#position)) {
      this.fail(`expected ${keyword}`);
    }
    this.#position += keyword.length;
    return value;
  }

  private parseObject(): JsonObject {
    const source = this.source;
    const start = this.#position;
    this.#position += 1;
    this.skipWhitespace();
    const object: Record<string, JsonValue> = {};
    let keys: string[] | undefined;
    if (source.charCodeAt(this.#position) === RIGHT_BRACE) {
      this.#position += 1;
      if (this.retainSource)
        return withSourceObject(
          object,
          jsonText(source.slice(start, this.#position)),
        );
      return object;
    }
    for (;;) {
      if (source.charCodeAt(this.#position) !== QUOTE) {
        this.fail("object key must be a string");
      }
      const key = this.parseString();
      if (Object.prototype.hasOwnProperty.call(object, key)) {
        this.fail("duplicate object key");
      }
      this.skipWhitespace();
      if (source.charCodeAt(this.#position) !== COLON) {
        this.fail("expected :");
      }
      this.#position += 1;
      this.skipWhitespace();
      const value = this.parseValue();
      if (keys === undefined && isArrayIndexKey(key)) {
        keys = Object.keys(object);
      }
      if (key === "__proto__") {
        Object.defineProperty(object, key, {
          value,
          enumerable: true,
          writable: true,
          configurable: true,
        });
      } else {
        object[key] = value;
      }
      if (keys !== undefined) keys.push(key);
      this.skipWhitespace();
      const next = source.charCodeAt(this.#position);
      if (next === RIGHT_BRACE) {
        this.#position += 1;
        if (this.retainSource)
          return withSourceObject(
            object,
            jsonText(source.slice(start, this.#position)),
            keys,
          );
        if (keys !== undefined || looksLikeJsonNumber(object)) {
          setJsonValueMeta(
            object,
            keys === undefined ? { source: true } : { keys, source: true },
          );
        }
        return object;
      }
      if (next !== COMMA) this.fail("expected ,");
      this.#position += 1;
      this.skipWhitespace();
    }
  }

  private parseArray(): JsonValue[] {
    const source = this.source;
    this.#position += 1;
    this.skipWhitespace();
    const array: JsonValue[] = [];
    if (source.charCodeAt(this.#position) === RIGHT_BRACKET) {
      this.#position += 1;
      return array;
    }
    for (;;) {
      array.push(this.parseValue());
      this.skipWhitespace();
      const code = source.charCodeAt(this.#position);
      if (code === RIGHT_BRACKET) {
        this.#position += 1;
        return array;
      }
      if (code !== COMMA) this.fail("expected ,");
      this.#position += 1;
      this.skipWhitespace();
    }
  }

  private parseString(): string {
    const source = this.source;
    this.#position += 1;
    let start = this.#position;
    let pos = start;
    let output = "";
    for (;;) {
      if (pos >= source.length) {
        this.#position = pos;
        this.fail("unterminated string");
      }
      const code = source.charCodeAt(pos);
      if (code === QUOTE) {
        const tail = source.slice(start, pos);
        this.#position = pos + 1;
        return output === "" ? tail : output + tail;
      }
      if (code === BACKSLASH) {
        output += source.slice(start, pos);
        this.#position = pos + 1;
        output += this.parseEscape();
        start = this.#position;
        pos = start;
        continue;
      }
      if (code < 0x20) {
        this.#position = pos + 1;
        this.fail("unescaped control character in string");
      }
      pos += 1;
    }
  }

  private parseEscape(): string {
    const escape = this.peek();
    if (escape === undefined) this.fail("unterminated string escape");
    this.#position += 1;
    switch (escape) {
      case '"':
      case "\\":
      case "/":
        return escape;
      case "b":
        return "\b";
      case "f":
        return "\f";
      case "n":
        return "\n";
      case "r":
        return "\r";
      case "t":
        return "\t";
      case "u":
        return this.parseUnicodeEscape();
      default:
        this.fail("invalid string escape");
    }
  }

  private parseUnicodeEscape(): string {
    const hex = this.source.slice(this.#position, this.#position + 4);
    if (!/^[0-9a-fA-F]{4}$/.test(hex)) {
      this.fail("invalid unicode escape");
    }
    this.#position += 4;
    return String.fromCharCode(Number.parseInt(hex, 16));
  }

  private parseNumber(): JsonNumber {
    numberPattern.lastIndex = this.#position;
    const match = numberPattern.exec(this.source);
    if (match?.[0] === undefined) this.fail("invalid number");
    const token = match[0];
    this.#position += token.length;
    return { kind: "number", token, isInteger: !/[.eE]/.test(token) };
  }

  private skipWhitespace(): void {
    const source = this.source;
    let pos = this.#position;
    while (pos < source.length) {
      const code = source.charCodeAt(pos);
      if (code === 0x20 || code === 0x0a || code === 0x0d || code === 0x09) {
        pos += 1;
      } else {
        break;
      }
    }
    this.#position = pos;
  }

  private peek(): string | undefined {
    return this.source[this.#position];
  }

  private fail(message: string): never {
    throw new OxaError(
      "invalid-json",
      `${message} at offset ${this.#position}`,
    );
  }
}
