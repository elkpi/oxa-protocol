import { OxaError } from "../../error.js";
import type { NativeAnnotation, Tool } from "../../ir/index.js";
import {
  isJsonArray,
  isJsonNumber,
  sourceTextOf,
  stringifyJson,
  type JsonObject,
  type JsonValue,
} from "../../json/index.js";
import { sourceKeysOf } from "../../json/value.js";
import type { ConversionResult, Loss } from "../../loss.js";

function object(value: JsonValue | undefined, path: string): JsonObject {
  if (
    value === undefined ||
    value === null ||
    typeof value !== "object" ||
    isJsonArray(value) ||
    isJsonNumber(value)
  )
    throw new OxaError("type-violation", `gemini: ${path} must be an object`);
  return value;
}
function raw(value: JsonValue): string {
  return sourceTextOf(value) ?? stringifyJson(value);
}

/** Split Gemini native and function tool declarations without rewriting their payloads. */
export function decodeTools(
  input: JsonValue,
): ConversionResult<readonly Tool[]> {
  if (!isJsonArray(input))
    throw new OxaError("type-violation", "gemini: tools must be an array");
  const tools: Tool[] = [];
  const losses: Loss[] = [];
  input.forEach((value, index) => {
    const item = object(value, `tools[${index}]`);
    const keys = sourceKeysOf(item);
    if (keys.length === 0)
      throw new OxaError(
        "type-violation",
        `gemini: tools[${index}] has no members`,
      );
    if (item.functionDeclarations !== undefined) {
      if (!isJsonArray(item.functionDeclarations))
        throw new OxaError(
          "type-violation",
          "gemini: functionDeclarations must be an array",
        );
      item.functionDeclarations.forEach((value, declarationIndex) => {
        const path = `tools[${index}].functionDeclarations[${declarationIndex}]`;
        const declaration = object(value, path);
        if (typeof declaration.name !== "string" || declaration.name === "")
          throw new OxaError("type-violation", `gemini: ${path} requires name`);
        if (
          (declaration.parameters !== undefined &&
            declaration.parametersJsonSchema !== undefined) ||
          (declaration.response !== undefined &&
            declaration.responseJsonSchema !== undefined)
        )
          throw new OxaError(
            "type-violation",
            `gemini: ${path} contains conflicting schemas`,
          );
        const schemaKey =
          declaration.parameters !== undefined
            ? "parameters"
            : declaration.parametersJsonSchema !== undefined
              ? "parametersJsonSchema"
              : undefined;
        const schema =
          schemaKey === undefined
            ? {}
            : object(declaration[schemaKey], `${path}.${schemaKey}`);
        const native: NativeAnnotation[] = [];
        if (schemaKey !== undefined)
          native.push({
            source: "google",
            kind: "function_parameters",
            value: JSON.stringify(schemaKey),
          });
        for (const [key, kind] of [
          ["response", "response_schema"],
          ["responseJsonSchema", "response_json_schema"],
        ] as const) {
          const schemaValue = declaration[key];
          if (schemaValue !== undefined)
            native.push({ source: "google", kind, value: raw(schemaValue) });
        }
        if (
          declaration.description !== undefined &&
          typeof declaration.description !== "string"
        )
          throw new OxaError(
            "type-violation",
            `gemini: ${path}.description must be string`,
          );
        tools.push({
          name: declaration.name,
          input_schema: schema,
          ...(declaration.description === undefined
            ? {}
            : { description: declaration.description }),
          ...(native.length ? { native } : {}),
        });
        for (const key of sourceKeysOf(declaration))
          if (
            ![
              "name",
              "description",
              "parameters",
              "parametersJsonSchema",
              "response",
              "responseJsonSchema",
            ].includes(key)
          )
            losses.push({
              path: `${path}.${key}`,
              field: key,
              reason: "unmapped-field",
              detail: `Gemini ${key} has no IR equivalent`,
            });
      });
    }
    for (const key of keys) {
      if (key === "functionDeclarations") continue;
      if (
        !key ||
        ["function", "custom", "namespace", "toolbox", "type"].includes(key)
      )
        throw new OxaError(
          "type-violation",
          `gemini: invalid native tool key ${JSON.stringify(key)}`,
        );
      tools.push({
        type: "native",
        source: "google",
        name: key,
        definition: `{${JSON.stringify(key)}:${raw(item[key]!)}}`,
      });
    }
  });
  return { value: tools, losses };
}
