import { OxaError } from "../error.js";
import type { JsonNumber } from "../json/index.js";
import type { Usage } from "./types.js";

export const maxUsageTokens = 9_223_372_036_854_775_807n;

export function parseUsageInteger(
  value: bigint | JsonNumber,
  path: string,
): bigint {
  const parsed =
    typeof value === "bigint"
      ? value
      : value.isInteger
        ? BigInt(value.token)
        : 0n;
  if (
    (typeof value !== "bigint" && !value.isInteger) ||
    parsed < 0n ||
    parsed > maxUsageTokens
  )
    throw new OxaError(
      "invalid-input",
      `${path} must be a non-negative signed int64 integer`,
    );
  return parsed;
}

export function encodeUsageInteger(value: bigint, path: string): bigint {
  return parseUsageInteger(value, path);
}

/** Validates every present usage count before a terminal event commits. */
export function validateUsage(usage: Usage): void {
  encodeUsageInteger(usage.input_tokens, "usage.input_tokens");
  encodeUsageInteger(usage.output_tokens, "usage.output_tokens");
  if (usage.cache_read_input_tokens !== undefined)
    encodeUsageInteger(
      usage.cache_read_input_tokens,
      "usage.cache_read_input_tokens",
    );
  if (usage.cache_creation_input_tokens !== undefined)
    encodeUsageInteger(
      usage.cache_creation_input_tokens,
      "usage.cache_creation_input_tokens",
    );
  if (usage.input_tokens_details?.cached_tokens !== undefined)
    encodeUsageInteger(
      usage.input_tokens_details.cached_tokens,
      "usage.input_tokens_details.cached_tokens",
    );
  if (usage.output_tokens_details?.reasoning_tokens !== undefined)
    encodeUsageInteger(
      usage.output_tokens_details.reasoning_tokens,
      "usage.output_tokens_details.reasoning_tokens",
    );
}

/** Sums input and output tokens, rejecting a total beyond signed int64. */
export function derivedUsageTotal(input: bigint, output: bigint): bigint {
  encodeUsageInteger(input, "usage.input_tokens");
  encodeUsageInteger(output, "usage.output_tokens");
  const total = input + output;
  if (total > maxUsageTokens)
    throw new OxaError("invalid-input", "usage.total_tokens exceeds int64");
  return total;
}
