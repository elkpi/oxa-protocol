import { OxaError } from "../error.js";
import type { Loss } from "../loss.js";
import type { Block, StopReason } from "./types.js";

/** Normalized class of a native response terminal state (spec/01 §4.1). */
export type TerminalCategory =
  | "completed"
  | "requires_action"
  | "incomplete"
  | "failed"
  | "cancelled"
  | "budget_exceeded"
  | "refusal";

/** Non-document companion data for an explicit response entry. It is never
 * serialized into IR JSON, and default entries neither return nor infer it. */
export interface Terminal {
  readonly category: TerminalCategory;
  /** Recognized source token: "max_output_tokens" or "content_filter" for a
   * Responses incomplete reason, "refusal" for a refusal signal, otherwise
   * the native status. Absent when no token was recognized. */
  readonly native?: string;
}

/** Tool-call block forms present in content. `any` covers all three,
 * `functionLike` ordinary and custom calls, `function` only ordinary calls. */
export interface ToolCallPresence {
  readonly any: boolean;
  readonly functionLike: boolean;
  readonly function: boolean;
}

export function classifyToolCalls(blocks: readonly Block[]): ToolCallPresence {
  let any = false;
  let functionLike = false;
  let functionCall = false;
  for (const block of blocks) {
    if (block.type === "tool_use") {
      any = true;
      functionLike = true;
      functionCall = true;
    } else if (block.type === "custom_tool_use") {
      any = true;
      functionLike = true;
    } else if (block.type === "apply_patch_tool_use") {
      any = true;
    }
  }
  return { any, functionLike, function: functionCall };
}

/** The single refusal loss of a terminal state the target face cannot
 * represent (spec/02 §4.2). The detail carries only the closed-set category. */
export function terminalNotEncodableLoss(terminal: Terminal): Loss {
  return {
    path: "response.status",
    field: "status",
    reason: "unsupported-semantic",
    detail: `terminal state "${terminal.category}" has no equivalent on the target face`,
  };
}

/** Reports a structural error when a terminal companion disagrees with its
 * response's stop reason (spec/01 §4.1). */
export function validateTerminal(terminal: Terminal, stop: StopReason): void {
  let ok = false;
  switch (terminal.category) {
    case "completed":
      ok = stop === "end_turn";
      break;
    case "requires_action":
      ok = stop === "tool_use";
      break;
    case "refusal":
      ok = stop === "refusal";
      break;
    case "incomplete":
      if (terminal.native === "max_output_tokens") ok = stop === "max_tokens";
      else if (terminal.native === "content_filter") ok = stop === "other";
      else ok = stop === "max_tokens" || stop === "other";
      break;
    case "failed":
    case "cancelled":
    case "budget_exceeded":
      ok = stop === "other";
      break;
  }
  if (!ok)
    throw new OxaError(
      "ir-invariant",
      `ir: terminal category "${terminal.category}" does not match stop reason "${stop}"`,
    );
}

/** Conversion output with the non-document terminal companion returned by an
 * explicit decode entry. */
export interface ConversionResultWithTerminal<T> {
  readonly value: T;
  readonly terminal: Terminal | undefined;
  readonly losses: readonly Loss[];
}
