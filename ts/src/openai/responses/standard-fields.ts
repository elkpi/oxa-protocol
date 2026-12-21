import { OxaError } from "../../error.js";
import { isJsonNumber } from "../../json/index.js";
import {
  parseUsageInteger,
  type Block,
  type CacheWriteTokensDetails,
  type MessagePhase,
} from "../../ir/index.js";
import type { Loss } from "../../loss.js";

export function decodeMessagePhase(
  value: unknown,
  path: string,
): { phase?: MessagePhase; losses: Loss[] } {
  if (value === undefined || value === null) return { losses: [] };
  if (typeof value !== "string")
    throw new OxaError(
      "type-violation",
      `responses: ${path}.phase must be a string`,
    );
  if (value === "commentary" || value === "final_answer")
    return { phase: value, losses: [] };
  return {
    losses: [
      {
        path: `${path}.phase`,
        field: "phase",
        reason: "unmapped-value",
      },
    ],
  };
}

export function applyPhaseToBlocks(
  blocks: readonly Block[],
  phase: MessagePhase | undefined,
): { blocks: Block[]; applied: boolean } {
  if (phase === undefined) return { blocks: [...blocks], applied: false };
  let applied = false;
  const out = blocks.map((block) => {
    if (block.type === "text" || block.type === "refusal") {
      applied = true;
      return { ...block, phase };
    }
    return block;
  });
  return { blocks: out, applied };
}

export function messagePhaseNoCarrierLoss(path: string): Loss {
  return {
    path: `${path}.phase`,
    field: "phase",
    reason: "unmapped-field",
    detail: "Responses message phase has no text or refusal block carrier",
  };
}

function parseCount(value: unknown, path: string): bigint {
  if (typeof value !== "bigint" && !isJsonNumber(value))
    throw new OxaError(
      "type-violation",
      `responses: ${path} must be an integer`,
    );
  return parseUsageInteger(value, path);
}

export function decodeCacheWriteTokensDetails(
  value: unknown,
  path: string,
): CacheWriteTokensDetails | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "object" || Array.isArray(value) || isJsonNumber(value))
    throw new OxaError(
      "type-violation",
      `responses: ${path} must be an object`,
    );
  const obj = value as Record<string, unknown>;
  return {
    ...(obj.ttl_30m_tokens === undefined || obj.ttl_30m_tokens === null
      ? {}
      : {
          ttl_30m_tokens: parseCount(
            obj.ttl_30m_tokens,
            `${path}.ttl_30m_tokens`,
          ),
        }),
    ...(obj.ttl_12h_tokens === undefined || obj.ttl_12h_tokens === null
      ? {}
      : {
          ttl_12h_tokens: parseCount(
            obj.ttl_12h_tokens,
            `${path}.ttl_12h_tokens`,
          ),
        }),
  };
}
