import { OxaError } from "../error.js";
import { setJsonValueMeta } from "./meta.js";
import type { JsonNumber, JsonObject, JsonValue } from "./types.js";
import { jsonText, withArraySourceText, withSourceObject } from "./value.js";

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

function skipWhitespaceFrom(source: string, pos: number): number {
  while (pos < source.length) {
    const code = source.charCodeAt(pos);
    if (code === 0x20 || code === 0x0a || code === 0x0d || code === 0x09) {
      pos += 1;
    } else {
      break;
    }
  }
  return pos;
}

class Parser {
  #position = 0;

  constructor(
    private readonly source: string,
    private readonly retainSource: boolean,
  ) {}

  parse(): JsonValue {
    this.#position = skipWhitespaceFrom(this.source, 0);
    const value = this.parseValue();
    this.#position = skipWhitespaceFrom(this.source, this.#position);
    if (this.#position !== this.source.length) {
      this.fail("unexpected trailing JSON input");
    }
    return value;
  }

  private parseValue(): JsonValue {
    const source = this.source;
    const start = this.#position;
    const code = source.charCodeAt(start);
    if (code === QUOTE) return this.parseString();
    if (code === LEFT_BRACE) return this.parseObject();
    if (code === LEFT_BRACKET) {
      if (!this.retainSource) return this.parseArray();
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
    let pos = skipWhitespaceFrom(source, start + 1);
    const object: Record<string, JsonValue> = {};
    let keys: string[] | undefined;
    if (source.charCodeAt(pos) === RIGHT_BRACE) {
      this.#position = pos + 1;
      if (this.retainSource)
        return withSourceObject(
          object,
          jsonText(source.slice(start, this.#position)),
        );
      return object;
    }
    for (;;) {
      if (source.charCodeAt(pos) !== QUOTE) {
        this.#position = pos;
        this.fail("object key must be a string");
      }
      this.#position = pos;
      const key = this.parseString();
      pos = this.#position;
      if (Object.prototype.hasOwnProperty.call(object, key)) {
        this.#position = pos;
        this.fail("duplicate object key");
      }
      pos = skipWhitespaceFrom(source, pos);
      if (source.charCodeAt(pos) !== COLON) {
        this.#position = pos;
        this.fail("expected :");
      }
      pos = skipWhitespaceFrom(source, pos + 1);
      this.#position = pos;
      const value = this.parseValue();
      pos = this.#position;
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
      pos = skipWhitespaceFrom(source, pos);
      const next = source.charCodeAt(pos);
      if (next === RIGHT_BRACE) {
        this.#position = pos + 1;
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
      if (next !== COMMA) {
        this.#position = pos;
        this.fail("expected ,");
      }
      pos = skipWhitespaceFrom(source, pos + 1);
    }
  }

  private parseArray(): JsonValue[] {
    const source = this.source;
    let pos = skipWhitespaceFrom(source, this.#position + 1);
    const array: JsonValue[] = [];
    if (source.charCodeAt(pos) === RIGHT_BRACKET) {
      this.#position = pos + 1;
      return array;
    }
    for (;;) {
      this.#position = pos;
      array.push(this.parseValue());
      pos = skipWhitespaceFrom(source, this.#position);
      const code = source.charCodeAt(pos);
      if (code === RIGHT_BRACKET) {
        this.#position = pos + 1;
        return array;
      }
      if (code !== COMMA) {
        this.#position = pos;
        this.fail("expected ,");
      }
      pos = skipWhitespaceFrom(source, pos + 1);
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
    const source = this.source;
    const start = this.#position;
    let pos = start;
    let isInteger = true;
    if (source.charCodeAt(pos) === 0x2d) pos += 1;
    const first = source.charCodeAt(pos);
    if (first === 0x30) {
      pos += 1;
    } else if (first >= 0x31 && first <= 0x39) {
      pos += 1;
      while (pos < source.length) {
        const code = source.charCodeAt(pos);
        if (code < 0x30 || code > 0x39) break;
        pos += 1;
      }
    } else {
      this.fail("invalid number");
    }
    if (source.charCodeAt(pos) === 0x2e) {
      const next = source.charCodeAt(pos + 1);
      if (next >= 0x30 && next <= 0x39) {
        isInteger = false;
        pos += 2;
        while (pos < source.length) {
          const code = source.charCodeAt(pos);
          if (code < 0x30 || code > 0x39) break;
          pos += 1;
        }
      }
    }
    const expCode = source.charCodeAt(pos);
    if (expCode === 0x65 || expCode === 0x45) {
      let expPos = pos + 1;
      const sign = source.charCodeAt(expPos);
      if (sign === 0x2b || sign === 0x2d) expPos += 1;
      const digit = source.charCodeAt(expPos);
      if (digit >= 0x30 && digit <= 0x39) {
        isInteger = false;
        pos = expPos + 1;
        while (pos < source.length) {
          const code = source.charCodeAt(pos);
          if (code < 0x30 || code > 0x39) break;
          pos += 1;
        }
      }
    }
    this.#position = pos;
    return {
      kind: "number",
      token: source.slice(start, pos),
      isInteger,
    };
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
