/** Strict-schema encoding: schema dialects, keyword tables, and the planner
 * (spec/23). Schemas are lossless JSON values; a rewrite builds new nodes and
 * never modifies the caller's request. */

import { OxaError } from "../error.js";
import { parseJson } from "../json/parse.js";
import { stringifyJson } from "../json/stringify.js";
import {
  isJsonNumber,
  type JsonObject,
  type JsonValue,
} from "../json/types.js";
import {
  jsonText,
  sourceKeysOf,
  withArraySourceText,
  withSourceKeys,
  withSourceText,
} from "../json/value.js";
import type { Loss } from "../loss.js";
import type { Request, ResponseFormatJsonSchema, Tool } from "./types.js";

/** The schema language of a wire host (spec/23 §2). */
export type SchemaDialect =
  | "json-schema"
  | "gemini-schema"
  | "gemini-json-schema";

/** The face family a schema is planned for. */
export type SchemaTarget = "json-schema" | "gemini";

/** JSON Schema: the OpenAI faces, Anthropic Messages, Interactions, and
 * Gemini's *JsonSchema members. */
export const SCHEMA_DIALECT_JSON_SCHEMA: SchemaDialect = "json-schema";
/** The OpenAPI-subset Schema object of Gemini parameters / responseSchema. */
export const SCHEMA_DIALECT_GEMINI_SCHEMA: SchemaDialect = "gemini-schema";
/** The documented JSON Schema subset of Gemini parametersJsonSchema /
 * responseJsonSchema. */
export const SCHEMA_DIALECT_GEMINI_JSON_SCHEMA: SchemaDialect =
  "gemini-json-schema";

/** The Chat Completions, Responses, Anthropic Messages, and Interactions
 * faces. */
export const SCHEMA_TARGET_JSON_SCHEMA: SchemaTarget = "json-schema";
/** The Gemini face, which chooses a host per schema. */
export const SCHEMA_TARGET_GEMINI: SchemaTarget = "gemini";

/** Bounds recursion over a schema (spec/23 N-SC-12). */
export const SCHEMA_MAX_DEPTH = 128;

/** One schema carried by a request (spec/23 §2–§3). */
export interface SchemaSite {
  readonly path: string;
  readonly schema: JsonObject;
  readonly source: SchemaDialect;
}

/** One strict-schema violation. `pointer` is relative to the schema root;
 * `detail` names the keyword and never quotes a schema value (spec/23 §8). */
export interface SchemaIssue {
  readonly pointer: string;
  readonly keyword: string;
  readonly detail: string;
}

/** The outcome of planning one site (spec/23 §7). Without issues `host` names
 * the dialect to write the schema in and `schema` is the value to write; with
 * issues the site is refused and `host` and `schema` are absent. */
export interface SchemaPlan {
  readonly host: string;
  readonly schema?: JsonObject;
  readonly issues: readonly SchemaIssue[];
}

const noEquivalent = (keyword: string): string =>
  `schema keyword "${keyword}" has no verified equivalent on the target schema dialect`;
const invalidValue = (keyword: string): string =>
  `schema keyword "${keyword}" has an invalid value`;
const notObject = (keyword: string): string =>
  `schema keyword "${keyword}" requires a JSON object schema`;
const TYPE_UNSPECIFIED_DETAIL =
  "schema type TYPE_UNSPECIFIED is not a usable type";
const NULLABLE_DETAIL = `schema keyword "nullable" requires a single sibling type`;
const REF_SIBLING_DETAIL = `schema keyword "$ref" cannot be combined with sibling keywords`;
const DEFS_ROOT_DETAIL = `schema keyword "$defs" is only allowed at the schema root`;

/** The default detail of the loss that refuses an anonymous response format
 * (spec/23 N-SC-16). */
export const ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL =
  "the target face requires a non-empty response format name";

/** Turns an issue of the site at sitePath into its loss record (spec/23
 * N-SC-11). */
export function schemaLoss(sitePath: string, issue: SchemaIssue): Loss {
  return {
    path: sitePath + issue.pointer,
    field: issue.keyword,
    reason: "unsupported-semantic",
    detail: issue.detail,
  };
}

const GOOGLE = "google";
const KIND_FUNCTION_PARAMETERS = "function_parameters";
const KIND_RESPONSE_SCHEMA = "response_schema";

/** The dialect a function tool's input schema was written in (spec/23
 * N-SC-1). The annotation value is the JSON text of the source member name. */
export function toolSchemaDialect(tool: Tool): SchemaDialect {
  for (const annotation of tool.native ?? []) {
    if (
      annotation.source !== GOOGLE ||
      annotation.kind !== KIND_FUNCTION_PARAMETERS
    )
      continue;
    try {
      if (parseJson(annotation.value) === "parameters")
        return SCHEMA_DIALECT_GEMINI_SCHEMA;
    } catch {
      // Malformed annotation text is not evidence of the Gemini dialect.
    }
  }
  return SCHEMA_DIALECT_JSON_SCHEMA;
}

/** The dialect a response format schema was written in (spec/23 N-SC-1). */
export function responseSchemaDialect(req: Request): SchemaDialect {
  for (const annotation of req.native ?? [])
    if (
      annotation.source === GOOGLE &&
      annotation.kind === KIND_RESPONSE_SCHEMA
    )
      return SCHEMA_DIALECT_GEMINI_SCHEMA;
  return SCHEMA_DIALECT_JSON_SCHEMA;
}

/** Lists the schema sites of a request in loss order: function tools by
 * index, then the response format (spec/23 §2, §8). */
export function requestSchemaSites(req: Request): readonly SchemaSite[] {
  const sites: SchemaSite[] = [];
  (req.tools ?? []).forEach((tool, index) => {
    if (tool.type !== undefined && tool.type !== "function") return;
    sites.push({
      path: `tools[${index}].input_schema`,
      schema: tool.input_schema,
      source: toolSchemaDialect(tool),
    });
  });
  const format = req.params?.response_format;
  if (format?.type === "json_schema")
    sites.push({
      path: "params.response_format.schema",
      schema: format.schema,
      source: responseSchemaDialect(req),
    });
  return sites;
}

/** Rejects a fallback name the OpenAI faces cannot carry: letters, digits,
 * underscores, and dashes, 1 to 64 of them (spec/23 N-SC-17). */
export function validateSchemaFallbackName(name: string): void {
  if (!/^[A-Za-z0-9_-]{1,64}$/.test(name))
    throw new OxaError(
      "invalid-input",
      "ir: schema fallback name must use 1 to 64 letters, digits, underscores, or dashes",
    );
}

function isObject(value: JsonValue | undefined): value is JsonObject {
  return (
    typeof value === "object" &&
    value !== null &&
    !Array.isArray(value) &&
    !isJsonNumber(value)
  );
}
function isString(value: JsonValue | undefined): value is string {
  return typeof value === "string";
}
function isBoolean(value: JsonValue | undefined): value is boolean {
  return typeof value === "boolean";
}

const TYPE_NAMES: ReadonlySet<string> = new Set([
  "string",
  "number",
  "integer",
  "boolean",
  "array",
  "object",
  "null",
]);

/** The Table G members that may arrive as integer text (spec/23 R4). */
const INTEGER_KEYWORDS: ReadonlySet<string> = new Set([
  "maxItems",
  "minItems",
  "minProperties",
  "maxProperties",
  "minLength",
  "maxLength",
]);

type Shape =
  | "any"
  | "string"
  | "boolean"
  | "number"
  | "positiveNumber"
  | "integer"
  | "array"
  | "stringArray"
  | "nonEmptyStringArray"
  | "stringMapArrays"
  | "enum"
  | "enumScalars"
  | "type"
  | "typeUpper"
  | "schema"
  | "booleanOrSchema"
  | "schemas"
  | "schemaArray";

/** Table J (spec/23 N-SC-4). */
const SHAPE_JSON_SCHEMA: Readonly<Record<string, Shape>> = {
  $id: "string",
  $schema: "string",
  $ref: "string",
  $anchor: "string",
  $dynamicRef: "string",
  $dynamicAnchor: "string",
  $comment: "string",
  $defs: "schemas",
  definitions: "schemas",

  items: "schema",
  contains: "schema",
  propertyNames: "schema",
  unevaluatedItems: "schema",
  unevaluatedProperties: "schema",
  not: "schema",
  if: "schema",
  then: "schema",
  else: "schema",
  contentSchema: "schema",
  additionalProperties: "booleanOrSchema",
  properties: "schemas",
  patternProperties: "schemas",
  dependentSchemas: "schemas",
  prefixItems: "schemaArray",
  allOf: "schemaArray",
  anyOf: "schemaArray",
  oneOf: "schemaArray",

  type: "type",
  const: "any",
  enum: "enum",
  multipleOf: "positiveNumber",
  maximum: "number",
  minimum: "number",
  exclusiveMaximum: "number",
  exclusiveMinimum: "number",
  maxLength: "integer",
  minLength: "integer",
  maxItems: "integer",
  minItems: "integer",
  maxContains: "integer",
  minContains: "integer",
  maxProperties: "integer",
  minProperties: "integer",
  pattern: "string",
  uniqueItems: "boolean",
  required: "nonEmptyStringArray",
  dependentRequired: "stringMapArrays",

  title: "string",
  description: "string",
  format: "string",
  contentEncoding: "string",
  contentMediaType: "string",
  default: "any",
  deprecated: "boolean",
  readOnly: "boolean",
  writeOnly: "boolean",
  examples: "array",
};

/** Table G (spec/23 N-SC-5): the OpenAPI-subset host. A type reaches this
 * table after R1, so it is the single uppercase name the host documents. */
const SHAPE_GEMINI_SCHEMA: Readonly<Record<string, Shape>> = {
  type: "typeUpper",
  format: "string",
  title: "string",
  description: "string",
  pattern: "string",
  nullable: "boolean",
  enum: "stringArray",
  items: "schema",
  maxItems: "integer",
  minItems: "integer",
  minProperties: "integer",
  maxProperties: "integer",
  maxLength: "integer",
  minLength: "integer",
  properties: "schemas",
  required: "nonEmptyStringArray",
  minimum: "number",
  maximum: "number",
  example: "any",
  default: "any",
  anyOf: "schemaArray",
  propertyOrdering: "stringArray",
};

/** Table GJ (spec/23 N-SC-6): a fixed keyword list whose shapes follow
 * Table J, with enum limited to strings and numbers. */
const SHAPE_GEMINI_JSON_SCHEMA: Readonly<Record<string, Shape>> = (() => {
  const table: Record<string, Shape> = {};
  for (const keyword of [
    "$id",
    "$defs",
    "$ref",
    "$anchor",
    "type",
    "format",
    "title",
    "description",
    "items",
    "prefixItems",
    "minItems",
    "maxItems",
    "minimum",
    "maximum",
    "anyOf",
    "oneOf",
    "properties",
    "additionalProperties",
    "required",
  ])
    table[keyword] = SHAPE_JSON_SCHEMA[keyword]!;
  table.enum = "enumScalars";
  table.propertyOrdering = "stringArray";
  return table;
})();

function shapeTable(dialect: SchemaDialect): Readonly<Record<string, Shape>> {
  switch (dialect) {
    case SCHEMA_DIALECT_GEMINI_SCHEMA:
      return SHAPE_GEMINI_SCHEMA;
    case SCHEMA_DIALECT_GEMINI_JSON_SCHEMA:
      return SHAPE_GEMINI_JSON_SCHEMA;
    default:
      return SHAPE_JSON_SCHEMA;
  }
}

/** Whether text is a usable type name spelled as dialect writes it (spec/23
 * §5–§6). In the OpenAPI-subset dialect the type is checked after R1, so the
 * uppercase spelling is required. */
function typeNameSpelled(text: string, dialect: SchemaDialect): boolean {
  if (dialect === SCHEMA_DIALECT_GEMINI_SCHEMA)
    return text === text.toUpperCase() && TYPE_NAMES.has(text.toLowerCase());
  return TYPE_NAMES.has(text);
}

function isIntegerText(text: string): boolean {
  return /^(?:0|[1-9][0-9]*)$/.test(text);
}

/** Whether a number token is an integer that is not negative (spec/23 §5). */
function isNonNegativeInteger(token: string): boolean {
  const negative = token.startsWith("-");
  const digits = negative ? token.slice(1) : token;
  if (digits.includes("e") || digits.includes("E")) return false;
  const dot = digits.indexOf(".");
  const integer = dot < 0 ? digits : digits.slice(0, dot);
  const fraction = dot < 0 ? "" : digits.slice(dot + 1);
  return (
    integer.length > 0 &&
    !/[1-9]/.test(fraction) &&
    !(negative && /[1-9]/.test(integer))
  );
}

/** Whether a number token is greater than zero. */
function isPositive(token: string): boolean {
  if (token.startsWith("-")) return false;
  const significand = token.split(/[eE]/, 1)[0] ?? token;
  return /[1-9]/.test(significand);
}

function escapePointer(name: string): string {
  return name.replaceAll("~", "~0").replaceAll("/", "~1");
}

interface Child {
  readonly node: JsonObject;
  readonly path: readonly string[];
  readonly depth: number;
}

/** One edit of a rewriting rule, addressed from the schema root. */
interface Edit {
  readonly path: readonly string[];
  readonly value?: JsonValue;
  readonly remove?: boolean;
}

class Planner {
  readonly issues: SchemaIssue[] = [];
  readonly edits: Edit[] = [];

  constructor(
    private readonly dialect: SchemaDialect,
    private readonly rewrite = false,
    private readonly upper = false,
    private readonly rules = false,
  ) {}

  private at(path: readonly string[]): string {
    return path.length === 0 ? "" : `/${path.map(escapePointer).join("/")}`;
  }

  private issue(
    path: readonly string[],
    keyword: string,
    detail: string,
  ): void {
    this.issues.push({ pointer: this.at(path), keyword, detail });
  }

  /** Checks one subschema. Members are visited in source order and edits are
   * recorded, not applied, so a rule can look at a sibling wherever it
   * appears (spec/23 N-SC-8, N-SC-9). */
  walk(object: JsonObject, path: readonly string[], depth: number): void {
    if (depth > SCHEMA_MAX_DEPTH)
      throw new OxaError(
        "invalid-input",
        `ir: schema nesting exceeds ${SCHEMA_MAX_DEPTH} levels`,
      );
    const keys = sourceKeysOf(object);
    const atRoot = path.length === 0;
    // typeState: 0 absent, 1 one type name, 2 a type array, 3 rejected.
    let typeState = 0;
    let typeName: string | undefined;
    // Type issues are found first because nullable needs the rewritten type,
    // then emitted when the walk reaches type (N-SC-11 document order).
    let deferredType: SchemaIssue[] = [];
    // The value Table G validates: R1 may have rewritten a type name.
    let upperType: JsonValue | undefined;
    if (keys.includes("type")) {
      const typePath = [...path, "type"];
      if (this.rewrite) {
        const saved = this.issues.splice(0);
        const next = this.rewriteType(object.type!, typePath);
        if (next !== undefined)
          this.edits.push({ path: typePath, value: next });
        const current = next ?? object.type!;
        if (
          Array.isArray(current) &&
          current.length === 0 &&
          this.issues.length === 0
        )
          this.issue(typePath, "type", invalidValue("type"));
        deferredType = this.issues.splice(0);
        this.issues.push(...saved);
        if (deferredType.length > 0) typeState = 3;
        else if (isString(current)) {
          typeState = 1;
          typeName = current;
        } else typeState = 2;
      } else if (this.upper) {
        // R1: only an already-lowercase type name is rewritten; anything else
        // is left for Table G to judge (spec/23 §6).
        const scalar = object.type;
        upperType = scalar;
        if (isString(scalar) && TYPE_NAMES.has(scalar)) {
          upperType = scalar.toUpperCase();
          this.edits.push({ path: typePath, value: upperType });
        }
      }
    }
    let dropFormat = false;
    let dropNullable = false;
    let widenType = false;
    const children: Child[] = [];
    for (const keyword of keys) {
      let value: JsonValue = object[keyword]!;
      const at = [...path, keyword];
      // R1 rewrites a lowercase type to uppercase; Table G validates the
      // rewritten spelling, not the source spelling.
      if (this.upper && keyword === "type" && upperType !== undefined)
        value = upperType;
      if (this.rewrite) {
        if (keyword === "type") {
          this.issues.push(...deferredType);
          continue;
        }
        if (keyword === "nullable") {
          if (value === false) dropNullable = true;
          else if (value !== true)
            this.issue(at, "nullable", invalidValue("nullable"));
          else if (typeState === 1) {
            widenType = true;
            dropNullable = true;
          } else if (typeState === 0 || typeState === 2) {
            this.issue(at, "nullable", NULLABLE_DETAIL);
            dropNullable = true;
          } else {
            // A rejected type already reported its own issue.
            dropNullable = true;
          }
          continue;
        }
        if (keyword === "format") {
          if (value === "enum" && Array.isArray(object.enum)) dropFormat = true;
          else this.issue(at, "format", noEquivalent("format"));
          continue;
        }
        if (
          INTEGER_KEYWORDS.has(keyword) &&
          isString(value) &&
          isIntegerText(value)
        ) {
          this.edits.push({
            path: at,
            value: { kind: "number", token: value, isInteger: true },
          });
          continue;
        }
      }
      const shape = shapeTable(this.dialect)[keyword];
      if (shape === undefined) {
        this.issue(at, keyword, noEquivalent(keyword));
        continue;
      }
      children.push(...this.checkShape(value, shape, at, keyword, depth));
    }
    if (dropFormat)
      this.edits.push({ path: [...path, "format"], remove: true });
    if (dropNullable)
      this.edits.push({ path: [...path, "nullable"], remove: true });
    if (widenType)
      this.edits.push({ path: [...path, "type"], value: [typeName!, "null"] });
    if (this.rules) {
      if (
        keys.includes("$ref") &&
        keys.some((key) => key !== "$ref" && !key.startsWith("$"))
      )
        this.issue(path, "$ref", REF_SIBLING_DETAIL);
      if (!atRoot && keys.includes("$defs"))
        this.issue([...path, "$defs"], "$defs", DEFS_ROOT_DETAIL);
    }
    for (const child of children)
      this.walk(child.node, child.path, child.depth);
  }

  /** Applies R1 and R5 to a type member of a Gemini source and returns its
   * replacement, or undefined when the member stays as it is. */
  private rewriteType(
    value: JsonValue,
    path: readonly string[],
  ): JsonValue | undefined {
    const convert = (text: string): string | undefined => {
      const name = text.toLowerCase();
      if (name === "type_unspecified") {
        this.issue(path, "type", TYPE_UNSPECIFIED_DETAIL);
        return undefined;
      }
      if (!TYPE_NAMES.has(name)) {
        this.issue(path, "type", invalidValue("type"));
        return undefined;
      }
      return name;
    };
    if (Array.isArray(value)) {
      const items: JsonValue[] = [];
      let changed = false;
      for (const item of value) {
        if (!isString(item)) {
          this.issue(path, "type", invalidValue("type"));
          return undefined;
        }
        const name = convert(item);
        if (name === undefined) return undefined;
        if (name === item) items.push(item);
        else {
          changed = true;
          items.push(name);
        }
      }
      return changed ? items : undefined;
    }
    if (!isString(value)) {
      this.issue(path, "type", invalidValue("type"));
      return undefined;
    }
    const name = convert(value);
    return name === undefined || name === value ? undefined : name;
  }

  /** Validates one member's value against its shape and returns the
   * subschemas it holds for the walk to continue into. */
  private checkShape(
    value: JsonValue,
    shape: Shape,
    path: readonly string[],
    keyword: string,
    depth: number,
  ): Child[] {
    const invalid = () => this.issue(path, keyword, invalidValue(keyword));
    const child = (
      node: JsonValue,
      childPath: readonly string[],
      childDepth: number,
    ): Child[] => {
      if (isObject(node)) return [{ node, path: childPath, depth: childDepth }];
      this.issue(childPath, keyword, notObject(keyword));
      return [];
    };
    if (!isObject(value) && !Array.isArray(value)) {
      switch (shape) {
        case "any":
          return [];
        case "string":
          if (!isString(value)) invalid();
          return [];
        case "boolean":
        case "booleanOrSchema":
          // additionalProperties is a boolean or a schema; the object case
          // returned below.
          if (!isBoolean(value)) invalid();
          return [];
        case "number":
          if (!isJsonNumber(value)) invalid();
          return [];
        case "positiveNumber":
          if (!isJsonNumber(value) || !isPositive(value.token)) invalid();
          return [];
        case "integer":
          if (!isJsonNumber(value) || !isNonNegativeInteger(value.token))
            invalid();
          return [];
        case "type":
        case "typeUpper":
          // R5 applies to every dialect.
          if (isString(value) && value.toLowerCase() === "type_unspecified") {
            this.issue(path, keyword, TYPE_UNSPECIFIED_DETAIL);
            return [];
          }
          if (!isString(value) || !typeNameSpelled(value, this.dialect)) {
            invalid();
          }
          return [];
        case "schemas":
        case "schema":
        case "schemaArray":
          // A schema position that holds a scalar (N-SC-7).
          this.issue(path, keyword, notObject(keyword));
          return [];
        default:
          invalid();
          return [];
      }
    }
    if (Array.isArray(value)) {
      switch (shape) {
        case "any":
        case "array":
        case "enum":
          return [];
        case "stringArray":
        case "nonEmptyStringArray":
        case "enumScalars":
          if (shape === "nonEmptyStringArray" && value.length === 0) {
            invalid();
            return [];
          }
          for (const item of value)
            if (
              !isString(item) &&
              !(shape === "enumScalars" && isJsonNumber(item))
            ) {
              invalid();
              break;
            }
          return [];
        case "type": {
          if (value.length === 0) {
            invalid();
            return [];
          }
          for (const item of value) {
            if (isString(item) && item.toLowerCase() === "type_unspecified")
              this.issue(path, keyword, TYPE_UNSPECIFIED_DETAIL);
            // Table GJ follows Table J: a type name must already be lowercase.
            else if (!isString(item) || !typeNameSpelled(item, this.dialect))
              invalid();
          }
          return [];
        }
        case "schemaArray":
          return value.flatMap((item, index) =>
            child(item, [...path, String(index)], depth + 2),
          );
        default:
          invalid();
          return [];
      }
    }
    switch (shape) {
      case "any":
        return [];
      case "schemas":
        return sourceKeysOf(value).flatMap((name) =>
          child(value[name]!, [...path, name], depth + 2),
        );
      case "stringMapArrays":
        for (const name of sourceKeysOf(value)) {
          const list = value[name]!;
          if (
            !Array.isArray(list) ||
            list.length === 0 ||
            !list.every(isString)
          )
            this.issue([...path, name], keyword, invalidValue(keyword));
        }
        return [];
      case "schema":
      case "booleanOrSchema":
        return child(value, path, depth + 1);
      default:
        invalid();
        return [];
    }
  }

  /** The planned value: the original when no rule changed it, otherwise the
   * original with the recorded edits applied (spec/23 N-SC-13). */
  apply(root: JsonObject): JsonObject {
    let node: JsonValue = root;
    for (const edit of this.edits) node = updatePath(node, edit.path, edit);
    return node as JsonObject;
  }
}

function serialize(value: JsonValue): string {
  if (Array.isArray(value)) return `[${value.map(serialize).join(",")}]`;
  if (isObject(value)) {
    const members = sourceKeysOf(value).map(
      (key) => `${stringifyJson(key)}:${serialize(value[key]!)}`,
    );
    return `{${members.join(",")}}`;
  }
  return stringifyJson(value);
}

/** Rebuilds a container with one member replaced or removed, keeping the
 * source member order and registering the compact text of the result. */
function setMember(
  container: JsonValue,
  key: string,
  update?: (old: JsonValue) => JsonValue,
): JsonValue {
  if (Array.isArray(container)) {
    const copy = [...container];
    const index = Number(key);
    if (update === undefined) copy.splice(index, 1);
    else copy[index] = update(container[index]!);
    return withArraySourceText(copy, jsonText(serialize(copy)));
  }
  const object = container as JsonObject;
  const keys = sourceKeysOf(object).filter(
    (name) => update !== undefined || name !== key,
  );
  // A null prototype and defineProperty: assigning "__proto__" would hit the
  // ordinary object's setter and drop the property (N-SC-13).
  const copy = Object.create(null) as Record<string, JsonValue>;
  for (const name of keys)
    Object.defineProperty(copy, name, {
      value: name === key ? update!(object[name]!) : object[name]!,
      enumerable: true,
      writable: true,
      configurable: true,
    });
  return withSourceText(
    withSourceKeys(copy as JsonObject, keys),
    jsonText(serialize(copy as JsonObject)),
  );
}

function updatePath(
  node: JsonValue,
  path: readonly string[],
  edit: Edit,
): JsonValue {
  if (path.length === 0) return edit.value!;
  const head = path[0]!;
  const rest = path.slice(1);
  const remove = rest.length === 0 && edit.remove === true;
  return setMember(
    node,
    head,
    remove ? undefined : (old) => updatePath(old, rest, edit),
  );
}

function commonIssues(
  preferred: readonly SchemaIssue[],
  fallback: readonly SchemaIssue[],
): readonly SchemaIssue[] {
  const common = preferred.filter((issue) =>
    fallback.some(
      (other) =>
        other.pointer === issue.pointer && other.keyword === issue.keyword,
    ),
  );
  return common.length > 0 ? common : preferred;
}

/** Prepares one site for a target (spec/23 §7). Throws an OxaError on a
 * structural error of N-SC-12; violations come back in `issues`. */
function assertContainerDepth(value: JsonValue, depth: number): void {
  if (!isObject(value) && !Array.isArray(value)) return;
  if (depth > SCHEMA_MAX_DEPTH)
    throw new OxaError(
      "invalid-input",
      `ir: schema nesting exceeds ${SCHEMA_MAX_DEPTH} levels`,
    );
  const children = Array.isArray(value)
    ? value
    : sourceKeysOf(value).map((name) => value[name]!);
  for (const child of children) assertContainerDepth(child, depth + 1);
}

export function planSchema(site: SchemaSite, target: SchemaTarget): SchemaPlan {
  if (!isObject(site.schema))
    throw new OxaError("type-violation", "ir: schema must be a JSON object");
  assertContainerDepth(site.schema, 1);
  const geminiSource = site.source === SCHEMA_DIALECT_GEMINI_SCHEMA;
  switch (target) {
    case SCHEMA_TARGET_JSON_SCHEMA: {
      // N-SC-8: rewrite a Gemini source, then check Table J.
      const planner = new Planner(SCHEMA_DIALECT_JSON_SCHEMA, geminiSource);
      planner.walk(site.schema, [], 1);
      if (planner.issues.length > 0)
        return { host: "", issues: planner.issues };
      return {
        host: SCHEMA_DIALECT_JSON_SCHEMA,
        schema: planner.apply(site.schema),
        issues: [],
      };
    }
    case SCHEMA_TARGET_GEMINI: {
      if (geminiSource)
        // N-SC-9: the schema came from this host and is written back as is.
        return {
          host: SCHEMA_DIALECT_GEMINI_SCHEMA,
          schema: site.schema,
          issues: [],
        };
      const preferred = new Planner(
        SCHEMA_DIALECT_GEMINI_JSON_SCHEMA,
        false,
        false,
        true,
      );
      preferred.walk(site.schema, [], 1);
      if (preferred.issues.length === 0)
        return {
          host: SCHEMA_DIALECT_GEMINI_JSON_SCHEMA,
          schema: site.schema,
          issues: [],
        };
      const fallback = new Planner(SCHEMA_DIALECT_GEMINI_SCHEMA, false, true);
      fallback.walk(site.schema, [], 1);
      if (fallback.issues.length === 0)
        return {
          host: SCHEMA_DIALECT_GEMINI_SCHEMA,
          schema: fallback.apply(site.schema),
          issues: [],
        };
      return {
        host: "",
        issues: commonIssues(preferred.issues, fallback.issues),
      };
    }
  }
  throw new OxaError(
    "invalid-input",
    `ir: unsupported schema target "${target}"`,
  );
}

/** Configures planStrictRequest. */
export interface StrictOptions {
  /** The target face requires a non-empty response format name: the OpenAI
   * faces (spec/23 N-SC-16). */
  readonly responseFormatNameRequired: boolean;
  /** Names an anonymous response format. */
  readonly schemaFallbackName?: string;
  /** The detail of the loss that refuses an anonymous response format. */
  readonly anonymousNameLossDetail?: string;
}

/** The strict-schema plan of a whole request (spec/23 N-SC-10). `request` is
 * the request to encode; `sites` holds, in requestSchemaSites order, the host
 * and value planned for each of its sites. A refused plan has no `request`:
 * `losses` then holds the refusals and nothing else. */
export interface StrictRequestPlan {
  readonly request?: Request;
  readonly sites: readonly SchemaPlan[];
  readonly losses: readonly Loss[];
  /** Host of tools[i], empty when that tool has no schema. */
  readonly toolHosts?: readonly string[];
  /** Host of the response format schema, empty when there is none. */
  readonly responseHost?: string;
}

function withToolSchema(
  req: Request,
  index: number,
  schema: JsonObject,
): Request {
  const tools = [...(req.tools ?? [])];
  // A schema site only exists on a function tool, so the spread stays in the
  // function member of the Tool union.
  tools[index] = {
    ...tools[index]!,
    input_schema: schema,
  } as Tool;
  return { ...req, tools };
}

function withResponseFormat(
  req: Request,
  format: ResponseFormatJsonSchema,
): Request {
  return { ...req, params: { ...req.params, response_format: format } };
}

function withSiteSchema(
  req: Request,
  path: string,
  schema: JsonObject,
): Request {
  const tool = /^tools\[(\d+)\]\.input_schema$/.exec(path);
  if (tool) return withToolSchema(req, Number(tool[1]), schema);
  const format = req.params?.response_format;
  if (format?.type !== "json_schema") return req;
  return withResponseFormat(req, { ...format, schema });
}

/** The host dialect planned for tools[index].input_schema, or "" when that
 * tool carries no schema site. */
export function toolHost(plan: StrictRequestPlan, index: number): string {
  return plan.toolHosts?.[index] ?? "";
}

/** The host dialect planned for the response format schema, or "" when the
 * request carries none. */
export function responseFormatHost(plan: StrictRequestPlan): string {
  return plan.responseHost ?? "";
}

/** Plans every schema site of a request for a target (spec/23 §7, §12). A
 * structural error of any site, or a malformed fallback name, throws. */
export function planStrictRequest(
  req: Request,
  target: SchemaTarget,
  options: StrictOptions,
): StrictRequestPlan {
  const fallback = options.schemaFallbackName ?? "";
  if (fallback !== "") validateSchemaFallbackName(fallback);
  const sites = requestSchemaSites(req);
  const planned: SchemaPlan[] = [];
  const losses: Loss[] = [];
  let request = req;
  let changed = false;
  for (const site of sites) {
    const result = planSchema(site, target);
    planned.push(result);
    if (result.issues.length > 0) {
      for (const issue of result.issues)
        losses.push(schemaLoss(site.path, issue));
      continue;
    }
    if (result.schema !== site.schema) {
      changed = true;
      request = withSiteSchema(request, site.path, result.schema!);
    }
  }
  // N-SC-16: an anonymous format needs a name on the faces that have one.
  const format = req.params?.response_format;
  const anonymous =
    options.responseFormatNameRequired &&
    format?.type === "json_schema" &&
    !format.name;
  if (anonymous && fallback === "")
    losses.push({
      path: "params.response_format",
      field: "name",
      reason: "unsupported-semantic",
      detail:
        options.anonymousNameLossDetail ??
        ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL,
    });
  const toolHosts = (req.tools ?? []).map(() => "");
  let responseHost = "";
  sites.forEach((site, index) => {
    const tool = /^tools\[(\d+)\]\.input_schema$/.exec(site.path);
    if (tool) {
      const at = Number(tool[1]);
      if (at < toolHosts.length) toolHosts[at] = planned[index]?.host ?? "";
    } else if (site.path === "params.response_format.schema") {
      responseHost = planned[index]?.host ?? "";
    }
  });
  if (losses.length > 0) return { sites: [], losses };
  if (!changed && !anonymous)
    return {
      request,
      sites: planned,
      losses: [],
      toolHosts,
      responseHost,
    };
  if (anonymous) {
    // The format may already carry a rewritten schema from the loop above;
    // the name is added on top of that, never on the caller's original.
    const current = request.params?.response_format;
    request = withResponseFormat(request, {
      ...(current?.type === "json_schema" ? current : format!),
      name: fallback,
    });
  }
  return {
    request,
    sites: planned,
    losses: [],
    toolHosts,
    responseHost,
  };
}
