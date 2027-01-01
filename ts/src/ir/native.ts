import { OxaError } from "../error.js";
import type { Loss } from "../loss.js";
import type {
  Block,
  NativeAnnotation,
  Request,
  Tool,
  ToolResultBlock,
  CustomToolResultBlock,
} from "./types.js";

export const NATIVE_KIND_THINKING_MODE = "thinking_mode";
export const NATIVE_KIND_THINKING_BUDGET = "thinking_budget";
export const NATIVE_KIND_THINKING_DISPLAY = "thinking_display";
export const NATIVE_KIND_OUTPUT_EFFORT = "output_effort";
export const NATIVE_KIND_CACHE_CONTROL = "cache_control";
export const NATIVE_KIND_CONTEXT_MANAGEMENT = "context_management";
export const NATIVE_KIND_DEFER_LOADING = "defer_loading";
export const NATIVE_KIND_DOCUMENT_TITLE = "document_title";
export const NATIVE_KIND_DOCUMENT_CONTEXT = "document_context";
export const NATIVE_KIND_DOCUMENT_CITATIONS = "document_citations";
export const NATIVE_KIND_CONTAINER = "container";
export const NATIVE_KIND_EAGER_INPUT_STREAMING = "eager_input_streaming";
export const NATIVE_KIND_STORE = "store";
export const NATIVE_KIND_STREAM = "stream";
export const NATIVE_KIND_STREAM_OPTIONS = "stream_options";
export const NATIVE_KIND_MAX_COMPLETION_TOKENS = "max_completion_tokens";
export const NATIVE_KIND_TOP_K = "top_k";
export const NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE =
  "disable_parallel_tool_use";
export const NATIVE_KIND_RESUMPTION = "resumption";
export const RESUMPTION_LOSS_DETAIL =
  "Anthropic resumption token has no equivalent on the target face";
export const RESUMPTION_DECODE_LOSS_DETAIL =
  "Anthropic resumption has no IR equivalent";
export const RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL =
  "unknown Anthropic resumption type preserved as written";
export const INCOMPLETE_CONTENT_LOSS_DETAIL =
  "Anthropic incomplete_content is view-only and has no IR equivalent";
export const NATIVE_KIND_PROMPT_CACHE_KEY = "prompt_cache_key";
export const NATIVE_KIND_PROMPT_CACHE_OPTIONS = "prompt_cache_options";
export const NATIVE_KIND_PROMPT_CACHE_BREAKPOINT = "prompt_cache_breakpoint";
export const NATIVE_SOURCE_ANTHROPIC = "anthropic";
export const NATIVE_SOURCE_OPENAI = "openai";

export const CACHE_CONTROL_LOSS_DETAIL =
  "anthropic-native cache breakpoint; the target face has no cache_control representation";

export const RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL =
  "Responses context_management has no equivalent on the target face";

export const PROMPT_CACHE_KEY_LOSS_DETAIL =
  "Anthropic Messages has no prompt_cache_key parameter; prompt cache key is dropped";

export const PROMPT_CACHE_OPTIONS_LOSS_DETAIL =
  "Anthropic Messages has no prompt_cache_options parameter; prompt cache options are dropped";

export const PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL =
  "Anthropic Messages has no prompt_cache_breakpoint parameter; prompt cache breakpoint is dropped";

export const DEFER_LOADING_LOSS_DETAIL =
  "deferred tool loading is a provider-side context-assembly instruction; the tool definition is unchanged and loads up front when the target has no tool search";

export const EAGER_INPUT_STREAMING_LOSS_DETAIL =
  "target does not preserve eager tool input streaming semantics";

export const STREAM_OPTIONS_LOSS_DETAIL =
  "target does not emit the requested final usage chunk";

export interface LossFingerprint {
  path: string;
  field: string;
  reason: string;
}

export function fingerprintLosses(
  losses: readonly Loss[],
  limit = 0,
): LossFingerprint[] {
  const n = limit > 0 && limit < losses.length ? limit : losses.length;
  const out: LossFingerprint[] = [];
  for (let i = 0; i < n; i++) {
    const l = losses[i]!;
    out.push({
      path: l.path,
      field: l.field,
      reason: l.reason,
    });
  }
  return out;
}

export const DOCUMENT_TITLE_LOSS_DETAIL =
  "anthropic-native document title; the target face has no document representation";

export const DOCUMENT_CONTEXT_LOSS_DETAIL =
  "anthropic-native document context; the target face has no document representation";

export const DOCUMENT_CITATIONS_LOSS_DETAIL =
  "anthropic-native document citations; citations alter response semantics and the target face has no document representation";

type HostType = "request" | "system" | "content" | "tool";

export function validateNativeRequest(request: Request): void {
  if (request.native) {
    validateAnnotations(request.native, "request", "request");
  }

  let budgetProjCount = 0;
  let explicitProjCount = 0;
  for (const n of request.native ?? []) {
    if (n.projection) {
      const orig = n.projection.origin;
      if (orig !== "budget" && orig !== "explicit") {
        throw new OxaError(
          "invalid-input",
          `ir: native projection origin "${orig}" invalid`,
        );
      }
      const eff = n.projection.effort;
      if (
        eff !== "minimal" &&
        eff !== "low" &&
        eff !== "medium" &&
        eff !== "high" &&
        eff !== "xhigh" &&
        eff !== "max"
      ) {
        throw new OxaError(
          "invalid-input",
          `ir: native projection effort "${eff}" invalid`,
        );
      }
      if (orig === "budget") {
        if (n.kind !== NATIVE_KIND_THINKING_BUDGET) {
          throw new OxaError(
            "invalid-input",
            "ir: budget projection is only allowed on thinking_budget",
          );
        }
        budgetProjCount++;
        if (budgetProjCount > 1) {
          throw new OxaError(
            "invalid-input",
            "ir: duplicate budget projection on request",
          );
        }
      } else if (orig === "explicit") {
        if (n.kind !== NATIVE_KIND_OUTPUT_EFFORT) {
          throw new OxaError(
            "invalid-input",
            "ir: explicit projection is only allowed on output_effort",
          );
        }
        explicitProjCount++;
        if (explicitProjCount > 1) {
          throw new OxaError(
            "invalid-input",
            "ir: duplicate explicit projection on request",
          );
        }
      }
    }
  }

  if (budgetProjCount > 0 && explicitProjCount > 0) {
    throw new OxaError(
      "invalid-input",
      "ir: conflicting effort projections on request",
    );
  }

  let hasBetweenTools = false;
  let hasBudgetOrDisplay = false;
  let hasDisableParallel = false;
  if (request.native) {
    for (const n of request.native) {
      if (n.source === NATIVE_SOURCE_ANTHROPIC) {
        if (
          n.kind === NATIVE_KIND_THINKING_MODE &&
          n.value === '"between_tools"'
        ) {
          hasBetweenTools = true;
        } else if (
          n.kind === NATIVE_KIND_THINKING_BUDGET ||
          n.kind === NATIVE_KIND_THINKING_DISPLAY
        ) {
          hasBudgetOrDisplay = true;
        } else if (n.kind === NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE) {
          hasDisableParallel = true;
        }
      }
    }
  }
  if (hasBetweenTools && hasBudgetOrDisplay) {
    throw new OxaError(
      "invalid-input",
      "anthropic: cannot specify budget_tokens or display with thinking.type between_tools",
    );
  }
  if (hasDisableParallel) {
    if (!request.tool_choice || request.tool_choice.mode === "none") {
      throw new OxaError(
        "invalid-input",
        "anthropic: cannot specify disable_parallel_tool_use when tool_choice is none or not specified",
      );
    }
  }

  request.system?.forEach((sb, i) => {
    if (sb.native) {
      validateAnnotations(sb.native, "system", `system[${i}]`);
    }
  });

  request.messages.forEach((msg, mIdx) => {
    msg.content.forEach((blk, cIdx) => {
      validateBlockNative(blk, "content", `messages[${mIdx}].content[${cIdx}]`);
    });
  });

  request.tools?.forEach((t, tIdx) => {
    validateToolNative(t, `tools[${tIdx}]`);
  });

  request.tool_change_groups?.forEach((group, gIdx) => {
    group.parts.forEach((part, pIdx) => {
      const partPath = `tool_change_groups[${gIdx}].parts[${pIdx}]`;
      // Part-level native round-trips only on text parts; tool_change parts
      // carry annotations on the change and its tool instead.
      if (part.type === "text" && part.native) {
        validatePositionalAnnotations(part.native, "content", partPath);
      }
      if (part.type === "tool_change") {
        if (part.change.native) {
          validateToolAnnotations(
            part.change.native,
            `${partPath}.change`,
            true,
          );
        }
        if (part.change.tool) {
          validateToolNative(part.change.tool, `${partPath}.change.tool`, true);
        }
      }
    });
  });

  request.messages.forEach((msg, mIdx) => {
    msg.content.forEach((blk, cIdx) => {
      if (blk.type !== "compaction") return;
      const base = `messages[${mIdx}].content[${cIdx}]`;
      blk.tool_changes?.forEach((change, k) => {
        const changePath = `${base}.tool_changes[${k}]`;
        if (change.native) {
          validateToolAnnotations(change.native, changePath, true);
        }
        if (change.tool) {
          validateToolNative(change.tool, `${changePath}.tool`, true);
        }
      });
    });
  });
}

function validateToolNative(
  tool: Tool,
  path: string,
  positional = false,
): void {
  if (tool.native) validateToolAnnotations(tool.native, path, positional);
}

function validateToolAnnotations(
  native: readonly NativeAnnotation[],
  path: string,
  positional: boolean,
): void {
  if (positional) validatePositionalAnnotations(native, "tool", path);
  else validateAnnotations(native, "tool", path);
  let hasCacheControl = false;
  let hasDeferLoading = false;
  for (const n of native) {
    if (n.source === NATIVE_SOURCE_ANTHROPIC) {
      if (n.kind === NATIVE_KIND_CACHE_CONTROL) {
        hasCacheControl = true;
      } else if (n.kind === NATIVE_KIND_DEFER_LOADING) {
        hasDeferLoading = true;
      }
    }
  }
  if (hasCacheControl && hasDeferLoading) {
    throw new OxaError(
      "invalid-input",
      `ir: ${path}: cannot specify both defer_loading and cache_control`,
    );
  }
}

function validatePositionalAnnotations(
  annotations: readonly NativeAnnotation[],
  host: HostType,
  path: string,
): void {
  try {
    validateAnnotations(annotations, host, path);
  } catch {
    for (let index = 0; index < annotations.length; index++) {
      try {
        validateAnnotations(annotations.slice(0, index + 1), host, path);
      } catch {
        throw new OxaError(
          "invalid-input",
          `ir: ${path}.native[${index}]: invalid native annotation`,
        );
      }
    }
    throw new OxaError(
      "invalid-input",
      `ir: ${path}.native: invalid native annotation`,
    );
  }
}

const annotationValueCache = new Map<string, unknown>();
const ANNOTATION_CACHE_LIMIT = 64;
const ANNOTATION_CACHE_MAX_LENGTH = 4096;

/** Validation only reads the parsed value, so identical annotation payloads
 * (such as one container path repeated by every flattened tool) can share it. */
function parseAnnotationValue(value: string): unknown {
  const cached = annotationValueCache.get(value);
  if (cached !== undefined) return cached;
  const parsed = JSON.parse(value);
  if (value.length <= ANNOTATION_CACHE_MAX_LENGTH) {
    if (annotationValueCache.size >= ANNOTATION_CACHE_LIMIT) {
      annotationValueCache.clear();
    }
    annotationValueCache.set(value, parsed);
  }
  return parsed;
}

function validateAnnotations(
  annotations: readonly NativeAnnotation[],
  host: HostType,
  path: string,
): void {
  const checkDuplicates = annotations.length > 1;
  const seen =
    checkDuplicates && annotations.length > 8 ? new Set<string>() : undefined;
  for (let i = 0; i < annotations.length; i += 1) {
    const ann = annotations[i]!;
    if (!ann.source) {
      throw new OxaError(
        "invalid-input",
        `${path}.native[${i}]: source cannot be empty`,
      );
    }
    if (!ann.kind) {
      throw new OxaError(
        "invalid-input",
        `${path}.native[${i}]: kind cannot be empty`,
      );
    }
    let parsedJson: any;
    try {
      parsedJson = parseAnnotationValue(ann.value);
    } catch {
      throw new OxaError(
        "invalid-input",
        `${path}.native[${i}]: value is not valid JSON text`,
      );
    }
    if (ann.omission) {
      if (!ann.omission.field) {
        throw new OxaError(
          "invalid-input",
          `${path}.native[${i}]: omission field cannot be empty`,
        );
      }
      const r = ann.omission.reason;
      if (
        r !== "unmapped-field" &&
        r !== "unmapped-value" &&
        r !== "unsupported-semantic" &&
        r !== "degraded"
      ) {
        throw new OxaError(
          "invalid-input",
          `${path}.native[${i}]: invalid omission reason`,
        );
      }
    }
    if (checkDuplicates) {
      if (seen !== undefined) {
        const key = `${ann.source}:${ann.kind}`;
        if (seen.has(key)) {
          throw new OxaError(
            "invalid-input",
            `${path}: duplicate native annotation for ${key}`,
          );
        }
        seen.add(key);
      } else {
        for (let j = 0; j < i; j += 1) {
          const prev = annotations[j]!;
          if (prev.source === ann.source && prev.kind === ann.kind) {
            throw new OxaError(
              "invalid-input",
              `${path}: duplicate native annotation for ${ann.source}:${ann.kind}`,
            );
          }
        }
      }
    }

    if (ann.source === NATIVE_SOURCE_ANTHROPIC) {
      switch (ann.kind) {
        case NATIVE_KIND_THINKING_MODE:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            typeof parsedJson !== "string" ||
            (parsedJson !== "adaptive" &&
              parsedJson !== "enabled" &&
              parsedJson !== "disabled" &&
              parsedJson !== "between_tools")
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid thinking_mode ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_TOP_K:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            typeof parsedJson !== "number" ||
            !Number.isInteger(parsedJson) ||
            parsedJson < 0 ||
            parsedJson > Number.MAX_SAFE_INTEGER
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid top_k ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (typeof parsedJson !== "boolean") {
            throw new OxaError(
              "invalid-input",
              `invalid disable_parallel_tool_use ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_THINKING_BUDGET:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            (typeof parsedJson !== "number" &&
              typeof parsedJson !== "string") ||
            Number(parsedJson) <= 0 ||
            !Number.isInteger(Number(parsedJson))
          ) {
            throw new OxaError(
              "invalid-input",
              "anthropic thinking_budget must be a positive integer",
            );
          }
          break;
        case NATIVE_KIND_THINKING_DISPLAY:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            typeof parsedJson !== "string" ||
            (parsedJson !== "summarized" &&
              parsedJson !== "omitted" &&
              parsedJson !== "updates")
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid thinking_display ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_OUTPUT_EFFORT:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            typeof parsedJson !== "string" ||
            (parsedJson !== "low" &&
              parsedJson !== "medium" &&
              parsedJson !== "high" &&
              parsedJson !== "xhigh" &&
              parsedJson !== "max")
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid output_effort ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_CONTEXT_MANAGEMENT:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            parsedJson === null ||
            typeof parsedJson !== "object" ||
            !Array.isArray(parsedJson.edits)
          ) {
            throw new OxaError(
              "invalid-input",
              "context_management requires edits array",
            );
          }
          break;
        case NATIVE_KIND_CACHE_CONTROL:
          if (
            parsedJson === null ||
            typeof parsedJson !== "object" ||
            Array.isArray(parsedJson) ||
            parsedJson.type !== "ephemeral"
          ) {
            throw new OxaError("invalid-input", "invalid cache_control object");
          }
          if (
            "ttl" in parsedJson &&
            parsedJson.ttl !== "5m" &&
            parsedJson.ttl !== "1h"
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid cache_control ttl ${String(parsedJson.ttl)}`,
            );
          }
          break;
        case NATIVE_KIND_DOCUMENT_TITLE:
        case NATIVE_KIND_DOCUMENT_CONTEXT:
          if (host !== "content") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on content blocks`,
            );
          }
          if (typeof parsedJson !== "string") {
            throw new OxaError(
              "invalid-input",
              `anthropic ${ann.kind} value must be a JSON string`,
            );
          }
          break;
        case NATIVE_KIND_DOCUMENT_CITATIONS:
          if (host !== "content") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on content blocks`,
            );
          }
          if (
            typeof parsedJson !== "object" ||
            parsedJson === null ||
            Array.isArray(parsedJson)
          ) {
            throw new OxaError(
              "invalid-input",
              `anthropic ${ann.kind} value must be a JSON object`,
            );
          }
          if (
            parsedJson.enabled !== undefined &&
            typeof parsedJson.enabled !== "boolean"
          ) {
            throw new OxaError(
              "invalid-input",
              `anthropic ${ann.kind} enabled must be a boolean`,
            );
          }
          break;
        case NATIVE_KIND_DEFER_LOADING:
          if (host !== "tool") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Tool`,
            );
          }
          if (parsedJson !== true) {
            throw new OxaError(
              "invalid-input",
              `invalid defer_loading ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_EAGER_INPUT_STREAMING:
          if (host !== "tool") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Tool`,
            );
          }
          if (typeof parsedJson !== "boolean") {
            throw new OxaError(
              "invalid-input",
              `invalid eager_input_streaming ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_RESUMPTION: {
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: anthropic ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            parsedJson === null ||
            typeof parsedJson !== "object" ||
            Array.isArray(parsedJson)
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid resumption ${JSON.stringify(parsedJson)}`,
            );
          }
          const obj = parsedJson as Record<string, unknown>;
          for (const key of Object.keys(obj)) {
            if (key !== "type" && key !== "token") {
              throw new OxaError(
                "invalid-input",
                `invalid resumption member "${key}"`,
              );
            }
          }
          if (obj.type !== "enabled" && obj.type !== "disabled") {
            throw new OxaError(
              "invalid-input",
              `invalid resumption type ${JSON.stringify(obj.type)}`,
            );
          }
          if ("token" in obj) {
            if (obj.type === "disabled") {
              throw new OxaError(
                "invalid-input",
                "resumption token is not allowed with disabled",
              );
            }
            if (typeof obj.token !== "string") {
              throw new OxaError(
                "invalid-input",
                `invalid resumption token ${JSON.stringify(obj.token)}`,
              );
            }
          }
          break;
        }
      }
    } else if (ann.source === NATIVE_SOURCE_OPENAI) {
      switch (ann.kind) {
        case NATIVE_KIND_MAX_COMPLETION_TOKENS:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai ${ann.kind} is only allowed on Request`,
            );
          }
          if (parsedJson !== true) {
            throw new OxaError(
              "invalid-input",
              `invalid max_completion_tokens ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_STORE:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai ${ann.kind} is only allowed on Request`,
            );
          }
          if (typeof parsedJson !== "boolean" && parsedJson !== null) {
            throw new OxaError(
              "invalid-input",
              `invalid store ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_STREAM:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai ${ann.kind} is only allowed on Request`,
            );
          }
          if (typeof parsedJson !== "boolean" && parsedJson !== null) {
            throw new OxaError(
              "invalid-input",
              `invalid stream ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_STREAM_OPTIONS:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai ${ann.kind} is only allowed on Request`,
            );
          }
          if (parsedJson === null) {
            // explicit null is allowed
          } else if (
            typeof parsedJson !== "object" ||
            Array.isArray(parsedJson)
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid stream_options ${JSON.stringify(parsedJson)}`,
            );
          } else {
            const so = parsedJson as Record<string, unknown>;
            for (const [k, v] of Object.entries(so)) {
              if (k === "include_usage" || k === "include_obfuscation") {
                if (typeof v !== "boolean") {
                  throw new OxaError(
                    "invalid-input",
                    `invalid stream_options ${JSON.stringify(parsedJson)}: ${k} must be a boolean`,
                  );
                }
              }
            }
          }
          break;
        case NATIVE_KIND_CONTAINER:
          if (host !== "tool") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai container is only allowed on Tool`,
            );
          }
          if (
            typeof parsedJson !== "object" ||
            parsedJson === null ||
            (!("path" in parsedJson) && typeof parsedJson !== "string")
          ) {
            throw new OxaError(
              "invalid-input",
              `${path}: openai container must be an object with path array or string`,
            );
          }
          break;
        case NATIVE_KIND_DEFER_LOADING:
          if (host !== "tool") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai defer_loading is only allowed on Tool`,
            );
          }
          if (parsedJson !== true) {
            throw new OxaError(
              "invalid-input",
              `invalid defer_loading ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_PROMPT_CACHE_KEY:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai ${ann.kind} is only allowed on Request`,
            );
          }
          if (typeof parsedJson !== "string") {
            throw new OxaError(
              "invalid-input",
              `invalid prompt_cache_key ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_PROMPT_CACHE_OPTIONS:
          if (host !== "request") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai ${ann.kind} is only allowed on Request`,
            );
          }
          if (
            parsedJson !== null &&
            (typeof parsedJson !== "object" || Array.isArray(parsedJson))
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid prompt_cache_options ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
        case NATIVE_KIND_PROMPT_CACHE_BREAKPOINT:
          if (host !== "content" && host !== "system") {
            throw new OxaError(
              "invalid-input",
              `${path}: openai ${ann.kind} is only allowed on content or system blocks`,
            );
          }
          if (
            parsedJson === null ||
            typeof parsedJson !== "object" ||
            Array.isArray(parsedJson)
          ) {
            throw new OxaError(
              "invalid-input",
              `invalid prompt_cache_breakpoint ${JSON.stringify(parsedJson)}`,
            );
          }
          break;
      }
    }
  }
}

const BREAKPOINT_ALLOWED_BLOCK_TYPES = new Set(["text", "image", "document"]);

function validateBlockNative(blk: Block, host: HostType, path: string): void {
  if ("native" in blk && blk.native) {
    validateAnnotations(blk.native, host, path);
    if (!BREAKPOINT_ALLOWED_BLOCK_TYPES.has(blk.type)) {
      blk.native.forEach((ann, i) => {
        if (
          ann.source === NATIVE_SOURCE_OPENAI &&
          ann.kind === NATIVE_KIND_PROMPT_CACHE_BREAKPOINT
        ) {
          throw new OxaError(
            "invalid-input",
            `${path}.native[${i}]: openai prompt_cache_breakpoint is only allowed on text, image, or document blocks`,
          );
        }
      });
    }
  }
  if (blk.type === "tool_result") {
    (blk as ToolResultBlock).content.forEach((child, k) => {
      validateBlockNative(child, host, `${path}.content[${k}]`);
    });
  } else if (blk.type === "custom_tool_result") {
    const out = (blk as CustomToolResultBlock).output;
    if (Array.isArray(out)) {
      out.forEach((child, k) => {
        validateBlockNative(child, host, `${path}.output.content[${k}]`);
      });
    }
  }
}

export function omittedNativeRequestLosses(
  request: Request,
  target: string,
): readonly Loss[] {
  validateNativeRequest(request);
  return collectOmittedNativeRequestLosses(request, target);
}

/** Collects omission losses for a request already validated by the caller. */
export function collectOmittedNativeRequestLosses(
  request: Request,
  target: string,
): readonly Loss[] {
  const losses: Loss[] = [];
  const hasActiveBudgetProj =
    request.native?.some(
      (n) =>
        n.source === NATIVE_SOURCE_ANTHROPIC &&
        n.kind === NATIVE_KIND_THINKING_BUDGET &&
        n.projection?.origin === "budget" &&
        n.projection?.effort === request.params?.reasoning_effort,
    ) ?? false;

  request.native?.forEach((ann, i) => {
    appendOmissionLoss(
      losses,
      ann,
      `native[${i}]`,
      hasActiveBudgetProj,
      request.params?.reasoning_effort,
      target,
    );
  });

  request.system?.forEach((sb, sIdx) => {
    sb.native?.forEach((ann, i) => {
      appendOmissionLoss(
        losses,
        ann,
        `system[${sIdx}].native[${i}]`,
        false,
        undefined,
        target,
        true,
      );
    });
  });

  request.messages.forEach((msg, mIdx) => {
    msg.content.forEach((blk, cIdx) => {
      if (blk.type === "document" && msg.role !== "user") {
        return;
      }
      collectBlockOmissions(
        losses,
        blk,
        `messages[${mIdx}].content[${cIdx}]`,
        target,
        msg.role === "user",
      );
    });
  });

  request.tools?.forEach((t, tIdx) => {
    t.native?.forEach((ann, i) => {
      appendOmissionLoss(
        losses,
        ann,
        `tools[${tIdx}].native[${i}]`,
        false,
        undefined,
        target,
      );
    });
  });

  return losses;
}

const CHAT_AUDIO_MEDIA_TYPES = new Set([
  "audio/wav",
  "audio/x-wav",
  "audio/wave",
  "audio/vnd.wave",
  "audio/mpeg",
  "audio/mp3",
]);

/** Whether the source survives the target encoder (spec/15 §4.1). */
function audioRetainedOnTarget(
  blk: Extract<Block, { type: "audio" }>,
  target: string,
): boolean {
  const source = blk.source;
  if (target === "responses")
    return (
      source.type === "inline" ||
      (source.provider === "openai" && source.reference_type === "file_id")
    );
  if (target === "gemini")
    return (
      source.type === "inline" ||
      (source.provider === "google" && source.reference_type === "file_uri")
    );
  if (target === "interactions") return source.type === "inline";
  if (target === "chatcompletions")
    return (
      source.type === "inline" &&
      CHAT_AUDIO_MEDIA_TYPES.has(source.media_type.toLowerCase())
    );
  return false;
}

function collectBlockOmissions(
  losses: Loss[],
  blk: Block,
  path: string,
  target: string,
  breakpointHost: boolean,
): void {
  if (
    blk.type === "redacted_thinking" ||
    blk.type === "encrypted_content" ||
    blk.type === "web_search_call" ||
    blk.type === "compaction_item" ||
    (blk.type === "audio" && !audioRetainedOnTarget(blk, target)) ||
    (blk.type === "tool_reference" && target !== "anthropic") ||
    (blk.type === "document" &&
      ((target === "chatcompletions" &&
        ((blk.text !== undefined && blk.text !== "") ||
          (blk.content_text !== undefined && blk.content_text !== "") ||
          (blk.content !== undefined && blk.content.length > 0) ||
          blk.url !== undefined ||
          (blk.media_type !== undefined &&
            blk.media_type !== "application/pdf"))) ||
        (target === "responses" &&
          ((blk.text !== undefined && blk.text !== "") ||
            (blk.content_text !== undefined && blk.content_text !== "") ||
            (blk.content !== undefined && blk.content.length > 0)))))
  ) {
    // whole-block drop; annotations not reported a second time
    return;
  }
  const host =
    breakpointHost &&
    (blk.type === "text" || blk.type === "image" || blk.type === "document");
  blk.native?.forEach((ann, i) => {
    appendOmissionLoss(
      losses,
      ann,
      `${path}.native[${i}]`,
      false,
      undefined,
      target,
      host,
    );
  });
  if (blk.type === "tool_result") {
    (blk as ToolResultBlock).content.forEach((child, k) => {
      if (
        child.type === "document" ||
        (child.type === "audio" &&
          (target === "chatcompletions" || target === "interactions"))
      )
        return;
      collectBlockOmissions(
        losses,
        child,
        `${path}.content[${k}]`,
        target,
        false,
      );
    });
  } else if (blk.type === "custom_tool_result") {
    const out = (blk as CustomToolResultBlock).output;
    if (Array.isArray(out)) {
      out.forEach((child, k) => {
        if (
          child.type === "audio" &&
          (target === "chatcompletions" || target === "interactions")
        )
          return;
        collectBlockOmissions(
          losses,
          child,
          `${path}.output[${k}]`,
          target,
          false,
        );
      });
    }
  }
}

export function audioNativeOmissionLosses(
  block: Extract<Block, { type: "audio" }>,
  path: string,
  target: string,
): readonly Loss[] {
  const losses: Loss[] = [];
  collectBlockOmissions(losses, block, path, target, false);
  return losses;
}

export function appendGoogleNativeOmissionLoss(
  losses: Loss[],
  ann: NativeAnnotation,
  path: string,
  target: string,
): void {
  if (
    [
      "function_response",
      "function_parameters",
      "response_schema",
      "response_json_schema",
      "response_mime_type",
      "thinking_level",
      "text_enum_mime",
    ].includes(ann.kind)
  )
    return;
  if (ann.kind === "top_k" && target === "anthropic") return;
  if (ann.kind === "safety_settings")
    losses.push({
      path,
      field: "safety_settings",
      reason: "unsupported-semantic",
      detail: "Gemini safety settings have no target equivalent",
    });
  else if (ann.kind === "top_k")
    losses.push({
      path,
      field: "top_k",
      reason: "unmapped-field",
      detail: "Gemini topK has no target equivalent",
    });
  else if (ann.kind === "thinking_include_thoughts")
    losses.push({
      path,
      field: "thinking_include_thoughts",
      reason: "unmapped-field",
      detail: "Gemini thinking includeThoughts has no target equivalent",
    });
  else if (ann.kind === "thinking_budget")
    losses.push({
      path,
      field: "thinking_budget",
      reason:
        ann.projection?.origin === "budget" ? "degraded" : "unmapped-field",
      detail:
        ann.projection?.origin === "budget"
          ? "thinking budget was projected to a reasoning effort"
          : "thinking budget has no field when a thinking level is set",
    });
  else
    losses.push({
      path,
      field: "kind",
      reason: "unsupported-semantic",
      detail: `unsupported google native option kind "${ann.kind}"`,
    });
  return;
}

function appendOmissionLoss(
  losses: Loss[],
  ann: NativeAnnotation,
  path: string,
  hasActiveBudgetProj: boolean,
  currentEffort: string | undefined,
  target: string,
  breakpointHost = false,
): void {
  if (ann.source === "google") {
    appendGoogleNativeOmissionLoss(losses, ann, path, target);
    return;
  }
  if (ann.source === NATIVE_SOURCE_OPENAI) {
    switch (ann.kind) {
      case NATIVE_KIND_MAX_COMPLETION_TOKENS:
      case NATIVE_KIND_STREAM:
        return;
      case NATIVE_KIND_STREAM_OPTIONS: {
        if (target === "chatcompletions") {
          return;
        }
        let hasUsageTrue = false;
        try {
          const parsed = JSON.parse(ann.value);
          if (
            parsed &&
            typeof parsed === "object" &&
            parsed.include_usage === true
          ) {
            hasUsageTrue = true;
          }
        } catch {}
        if (hasUsageTrue) {
          const field = ann.omission?.field || "stream_options";
          const reason = ann.omission?.reason || "degraded";
          const detail = ann.omission?.detail || STREAM_OPTIONS_LOSS_DETAIL;
          losses.push({
            path,
            field,
            reason,
            ...(detail ? { detail } : {}),
          });
        }
        return;
      }
      case NATIVE_KIND_STORE: {
        if (target === "chatcompletions" || target === "responses") {
          return;
        }
        let isTrue = false;
        try {
          isTrue = JSON.parse(ann.value) === true;
        } catch {}
        if (isTrue) {
          const field = ann.omission?.field || "store";
          const reason = ann.omission?.reason || "unsupported-semantic";
          const detail =
            ann.omission?.detail || "target does not support output retention";
          losses.push({
            path,
            field,
            reason,
            ...(detail ? { detail } : {}),
          });
        }
        return;
      }
      case NATIVE_KIND_PROMPT_CACHE_KEY: {
        if (target === "chatcompletions" || target === "responses") {
          return;
        }
        const field = ann.omission?.field || "prompt_cache_key";
        const reason = ann.omission?.reason || "unmapped-field";
        const detail = ann.omission?.detail || PROMPT_CACHE_KEY_LOSS_DETAIL;
        losses.push({
          path,
          field,
          reason,
          ...(detail ? { detail } : {}),
        });
        return;
      }
      case NATIVE_KIND_PROMPT_CACHE_OPTIONS: {
        if (target === "chatcompletions" || target === "responses") {
          return;
        }
        const field = ann.omission?.field || "prompt_cache_options";
        const reason = ann.omission?.reason || "unmapped-field";
        const detail = ann.omission?.detail || PROMPT_CACHE_OPTIONS_LOSS_DETAIL;
        losses.push({
          path,
          field,
          reason,
          ...(detail ? { detail } : {}),
        });
        return;
      }
      case NATIVE_KIND_PROMPT_CACHE_BREAKPOINT: {
        if (target === "chatcompletions" || target === "responses") {
          return;
        }
        if (target === "anthropic" && breakpointHost) {
          for (const loss of breakpointTranslationLosses(ann.value, path))
            losses.push(loss);
          return;
        }
        const field = ann.omission?.field || "prompt_cache_breakpoint";
        const reason = ann.omission?.reason || "unmapped-field";
        const detail =
          ann.omission?.detail || PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL;
        losses.push({
          path,
          field,
          reason,
          ...(detail ? { detail } : {}),
        });
        return;
      }
      default:
        if (target === "responses") {
          return;
        }
        if (target === "anthropic" && ann.kind === NATIVE_KIND_DEFER_LOADING) {
          return;
        }
        if (ann.omission) {
          losses.push({
            path,
            field: ann.omission.field,
            reason: ann.omission.reason,
            ...(ann.omission.detail ? { detail: ann.omission.detail } : {}),
          });
        }
        return;
    }
  }
  if (ann.source !== NATIVE_SOURCE_ANTHROPIC) {
    losses.push({
      path,
      field: "source",
      reason: "unsupported-semantic",
      detail: `unsupported native option source "${ann.source}"`,
    });
    return;
  }

  switch (ann.kind) {
    case NATIVE_KIND_OUTPUT_EFFORT:
      return;
    case NATIVE_KIND_THINKING_MODE:
      if (hasActiveBudgetProj) {
        return;
      }
      if (ann.omission) {
        losses.push({
          path,
          field: ann.omission.field,
          reason: ann.omission.reason,
          ...(ann.omission.detail ? { detail: ann.omission.detail } : {}),
        });
      } else {
        losses.push({
          path,
          field: "type",
          reason: "unmapped-field",
        });
      }
      return;
    case NATIVE_KIND_THINKING_BUDGET:
      if (ann.projection?.origin === "budget") {
        if (ann.projection.effort === currentEffort) {
          if (ann.omission) {
            losses.push({
              path,
              field: ann.omission.field,
              reason: ann.omission.reason,
              ...(ann.omission.detail ? { detail: ann.omission.detail } : {}),
            });
          }
        }
        return;
      }
      if (ann.omission) {
        losses.push({
          path,
          field: ann.omission.field,
          reason: ann.omission.reason,
          ...(ann.omission.detail ? { detail: ann.omission.detail } : {}),
        });
      }
      return;
    case NATIVE_KIND_CACHE_CONTROL: {
      if (
        breakpointHost &&
        (target === "chatcompletions" || target === "responses")
      ) {
        for (const loss of cacheControlTranslationLosses(ann.value, path))
          losses.push(loss);
        return;
      }
      const field = ann.omission?.field || "cache_control";
      const reason = ann.omission?.reason || "unmapped-field";
      const detail = ann.omission?.detail || CACHE_CONTROL_LOSS_DETAIL;
      losses.push({
        path,
        field,
        reason,
        detail,
      });
      return;
    }
    case NATIVE_KIND_DEFER_LOADING: {
      if (target === "responses" || target === "anthropic") {
        return;
      }
      const field = ann.omission?.field || "defer_loading";
      const reason = ann.omission?.reason || "degraded";
      const detail = ann.omission?.detail || DEFER_LOADING_LOSS_DETAIL;
      losses.push({
        path,
        field,
        reason,
        detail,
      });
      return;
    }
    case NATIVE_KIND_EAGER_INPUT_STREAMING: {
      if (target === "anthropic") {
        return;
      }
      let isTrue = false;
      try {
        isTrue = JSON.parse(ann.value) === true;
      } catch {}
      if (isTrue) {
        const field = ann.omission?.field || "eager_input_streaming";
        const reason = ann.omission?.reason || "degraded";
        const detail =
          ann.omission?.detail || EAGER_INPUT_STREAMING_LOSS_DETAIL;
        losses.push({
          path,
          field,
          reason,
          detail,
        });
      }
      return;
    }
    case NATIVE_KIND_TOP_K: {
      const field = ann.omission?.field || "top_k";
      const reason = ann.omission?.reason || "unmapped-field";
      losses.push({
        path,
        field,
        reason,
        ...(ann.omission?.detail ? { detail: ann.omission.detail } : {}),
      });
      return;
    }
    case NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE: {
      const field = ann.omission?.field || "disable_parallel_tool_use";
      const reason = ann.omission?.reason || "unmapped-field";
      losses.push({
        path,
        field,
        reason,
        ...(ann.omission?.detail ? { detail: ann.omission.detail } : {}),
      });
      return;
    }
    case NATIVE_KIND_RESUMPTION: {
      if (target === "anthropic") return;
      losses.push({
        path,
        field: ann.omission?.field || "resumption",
        reason: ann.omission?.reason || "unsupported-semantic",
        detail: ann.omission?.detail || RESUMPTION_LOSS_DETAIL,
      });
      return;
    }
    case NATIVE_KIND_THINKING_DISPLAY:
    case NATIVE_KIND_CONTEXT_MANAGEMENT:
    case NATIVE_KIND_DOCUMENT_TITLE:
    case NATIVE_KIND_DOCUMENT_CONTEXT:
    case NATIVE_KIND_DOCUMENT_CITATIONS:
      if (ann.omission) {
        losses.push({
          path,
          field: ann.omission.field,
          reason: ann.omission.reason,
          ...(ann.omission.detail ? { detail: ann.omission.detail } : {}),
        });
      }
      return;
    default:
      losses.push({
        path,
        field: "kind",
        reason: "unsupported-semantic",
        detail: `unsupported native option kind "${ann.kind}"`,
      });
  }
}

export const CACHE_CONTROL_TYPE_LOSS_DETAIL =
  "cache_control.type is not represented by prompt_cache_breakpoint";
export const BREAKPOINT_MODE_LOSS_DETAIL =
  "prompt_cache_breakpoint.mode is not represented by cache_control";

export function cacheControlTranslationLosses(
  value: string,
  path: string,
): Loss[] {
  const losses: Loss[] = [
    {
      path,
      field: "type",
      reason: "unmapped-field",
      detail: CACHE_CONTROL_TYPE_LOSS_DETAIL,
    },
  ];
  try {
    const parsed = JSON.parse(value) as { ttl?: unknown };
    if (parsed && typeof parsed === "object" && "ttl" in parsed) {
      losses.push({
        path,
        field: "ttl",
        reason: "unmapped-field",
        detail: "cache_control.ttl has no equivalent prompt cache ttl",
      });
    }
  } catch {
    /* ignore */
  }
  return losses;
}

export function breakpointTranslationLosses(
  value: string,
  path: string,
): Loss[] {
  const losses: Loss[] = [];
  try {
    const parsed = JSON.parse(value) as { mode?: unknown; ttl?: unknown };
    if (parsed && typeof parsed === "object") {
      if ("mode" in parsed) {
        losses.push({
          path,
          field: "mode",
          reason: "unmapped-field",
          detail: BREAKPOINT_MODE_LOSS_DETAIL,
        });
      }
      if ("ttl" in parsed) {
        losses.push({
          path,
          field: "ttl",
          reason: "unmapped-field",
          detail:
            "prompt_cache_breakpoint.ttl has no equivalent cache_control ttl",
        });
      }
    }
  } catch {
    /* ignore */
  }
  return losses;
}
