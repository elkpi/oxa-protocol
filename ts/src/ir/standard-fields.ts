import { OxaError } from "../error.js";
import { maxUsageTokens } from "./usage.js";
import type { JsonValue } from "../json/index.js";
import type { Loss } from "../loss.js";
import type {
  Block,
  CacheWriteTokensDetails,
  InputTokensDetails,
  MessagePhase,
  ThinkingKind,
  Usage,
} from "./types.js";

function checkInt64Count(value: bigint, name: string): void {
  if (value > maxUsageTokens)
    fail(`${name} must be a non-negative signed int64 integer`);
}

export function validMessagePhase(phase: string | undefined): boolean {
  return (
    phase === undefined ||
    phase === "" ||
    phase === "commentary" ||
    phase === "final_answer"
  );
}

export function validThinkingKind(kind: string | undefined): boolean {
  return (
    kind === undefined ||
    kind === "" ||
    kind === "summary" ||
    kind === "reasoning_text"
  );
}

type OptionalMessagePhase = MessagePhase | "" | undefined;
type OptionalThinkingKind = ThinkingKind | "" | undefined;

export function presentMessagePhase(
  phase: OptionalMessagePhase,
): MessagePhase | undefined {
  return phase === undefined || phase === "" ? undefined : phase;
}

export function presentThinkingKind(
  kind: OptionalThinkingKind,
): ThinkingKind | undefined {
  return kind === undefined || kind === "" ? undefined : kind;
}

function fail(message: string): never {
  throw new OxaError("invalid-input", message);
}

function typeViolation(message: string): never {
  throw new OxaError("type-violation", message);
}

export function decodeOptionalMessagePhase(
  value: JsonValue | undefined,
  name: string,
): MessagePhase | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "string") typeViolation(`${name} must be a string`);
  if (value === "") return undefined;
  if (!validMessagePhase(value))
    typeViolation(`${name} "${value}" is not supported`);
  return value as MessagePhase;
}

export function decodeOptionalThinkingKind(
  value: JsonValue | undefined,
  name: string,
): ThinkingKind | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "string") typeViolation(`${name} must be a string`);
  if (value === "") return undefined;
  if (!validThinkingKind(value))
    typeViolation(`${name} "${value}" is not supported`);
  return value as ThinkingKind;
}

export function validateBlockStandardFields(block: Block, path: string): void {
  switch (block.type) {
    case "text":
      if (!validMessagePhase(block.phase))
        fail(`${path}.phase "${block.phase}" is not supported`);
      return;
    case "refusal":
      if (!validMessagePhase(block.phase))
        fail(`${path}.phase "${block.phase}" is not supported`);
      return;
    case "thinking":
      if (!validThinkingKind(block.kind))
        fail(`${path}.kind "${block.kind}" is not supported`);
      return;
    case "tool_result":
      block.content.forEach((child, index) =>
        validateBlockStandardFields(child, `${path}.content[${index}]`),
      );
      return;
    case "custom_tool_result":
      if (typeof block.output !== "string")
        block.output.forEach((child, index) =>
          validateBlockStandardFields(child, `${path}.output[${index}]`),
        );
      return;
  }
}

export function validateInputTokensDetails(
  details: InputTokensDetails | undefined,
): void {
  if (details === undefined) return;
  if (details.cached_tokens === undefined)
    fail("usage.input_tokens_details.cached_tokens is required");
  if (details.cached_tokens < 0n)
    fail(
      "usage.input_tokens_details.cached_tokens must be a non-negative integer",
    );
  checkInt64Count(
    details.cached_tokens,
    "usage.input_tokens_details.cached_tokens",
  );
  if (
    details.cache_write_tokens !== undefined &&
    details.cache_write_tokens < 0n
  )
    fail(
      "usage.input_tokens_details.cache_write_tokens must be a non-negative integer",
    );
  if (details.cache_write_tokens !== undefined)
    checkInt64Count(
      details.cache_write_tokens,
      "usage.input_tokens_details.cache_write_tokens",
    );
  const cw = details.cache_write_tokens_details;
  if (cw?.ttl_30m_tokens !== undefined && cw.ttl_30m_tokens < 0n)
    fail(
      "usage.input_tokens_details.cache_write_tokens_details.ttl_30m_tokens must be a non-negative integer",
    );
  if (cw?.ttl_30m_tokens !== undefined)
    checkInt64Count(
      cw.ttl_30m_tokens,
      "usage.input_tokens_details.cache_write_tokens_details.ttl_30m_tokens",
    );
  if (cw?.ttl_12h_tokens !== undefined && cw.ttl_12h_tokens < 0n)
    fail(
      "usage.input_tokens_details.cache_write_tokens_details.ttl_12h_tokens must be a non-negative integer",
    );
  if (cw?.ttl_12h_tokens !== undefined)
    checkInt64Count(
      cw.ttl_12h_tokens,
      "usage.input_tokens_details.cache_write_tokens_details.ttl_12h_tokens",
    );
}

export function validateUsage(usage: Usage): void {
  if (usage.input_tokens < 0n)
    fail("usage.input_tokens must be a non-negative integer");
  checkInt64Count(usage.input_tokens, "usage.input_tokens");
  if (usage.output_tokens < 0n)
    fail("usage.output_tokens must be a non-negative integer");
  checkInt64Count(usage.output_tokens, "usage.output_tokens");
  if (
    usage.cache_read_input_tokens !== undefined &&
    usage.cache_read_input_tokens < 0n
  )
    fail("usage.cache_read_input_tokens must be a non-negative integer");
  if (usage.cache_read_input_tokens !== undefined)
    checkInt64Count(
      usage.cache_read_input_tokens,
      "usage.cache_read_input_tokens",
    );
  if (
    usage.cache_creation_input_tokens !== undefined &&
    usage.cache_creation_input_tokens < 0n
  )
    fail("usage.cache_creation_input_tokens must be a non-negative integer");
  if (usage.cache_creation_input_tokens !== undefined)
    checkInt64Count(
      usage.cache_creation_input_tokens,
      "usage.cache_creation_input_tokens",
    );
  validateInputTokensDetails(usage.input_tokens_details);
  const out = usage.output_tokens_details;
  if (out !== undefined) {
    if (out.reasoning_tokens === undefined)
      fail("usage.output_tokens_details.reasoning_tokens is required");
    if (out.reasoning_tokens < 0n)
      fail(
        "usage.output_tokens_details.reasoning_tokens must be a non-negative integer",
      );
    checkInt64Count(
      out.reasoning_tokens,
      "usage.output_tokens_details.reasoning_tokens",
    );
  }
}

export function phaseOmissions(
  path: string,
  phase: OptionalMessagePhase,
): readonly Loss[] {
  if (presentMessagePhase(phase) === undefined) return [];
  return [
    {
      path,
      field: "phase",
      reason: "unmapped-field",
      detail:
        "Responses message phase has no representation on the target face",
    },
  ];
}

export function thinkingKindOmissions(
  path: string,
  kind: OptionalThinkingKind,
): readonly Loss[] {
  if (presentThinkingKind(kind) === undefined) return [];
  return [
    {
      path,
      field: "kind",
      reason: "unmapped-field",
      detail:
        "Responses reasoning part kind has no representation on the target face",
    },
  ];
}

export function cacheWriteDetailsOmissions(usage: Usage): readonly Loss[] {
  if (usage.input_tokens_details?.cache_write_tokens_details === undefined)
    return [];
  return [
    {
      path: "usage.input_tokens_details.cache_write_tokens_details",
      field: "cache_write_tokens_details",
      reason: "unmapped-field",
      detail:
        "cache-write token detail breakdown has no representation on the target face",
    },
  ];
}

export function cacheWriteUsageOmissions(usage: Usage): readonly Loss[] {
  const losses: Loss[] = [];
  if (usage.input_tokens_details?.cache_write_tokens !== undefined)
    losses.push({
      path: "usage.input_tokens_details.cache_write_tokens",
      field: "cache_write_tokens",
      reason: "unmapped-field",
      detail:
        "cache-write token usage has no representation on the target face",
    });
  losses.push(...cacheWriteDetailsOmissions(usage));
  return losses;
}

export function encodeCacheWriteTokensDetails<E>(
  details: CacheWriteTokensDetails,
  encodeCount: (value: bigint, path: string) => E,
  path = "usage.input_tokens_details.cache_write_tokens_details",
): { ttl_30m_tokens?: E; ttl_12h_tokens?: E } {
  return {
    ...(details.ttl_30m_tokens === undefined
      ? {}
      : {
          ttl_30m_tokens: encodeCount(
            details.ttl_30m_tokens,
            `${path}.ttl_30m_tokens`,
          ),
        }),
    ...(details.ttl_12h_tokens === undefined
      ? {}
      : {
          ttl_12h_tokens: encodeCount(
            details.ttl_12h_tokens,
            `${path}.ttl_12h_tokens`,
          ),
        }),
  };
}
