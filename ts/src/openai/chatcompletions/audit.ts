import { isJsonNumber, type JsonObject } from "../../json/index.js";
import type { WireAuditSpec } from "../../json/wire-audit.js";

/** The tool-call variant is decided by an explicit type; only an absent type
 * defers to an object-valued custom member (spec/20 N-S-10). */
const customVariant = (call: JsonObject): boolean => {
  const custom = call.custom;
  const customObject =
    custom !== undefined &&
    custom !== null &&
    typeof custom === "object" &&
    !Array.isArray(custom) &&
    !isJsonNumber(custom);
  return call.type === "custom" || (call.type === undefined && customObject);
};

const PROMPT_CACHE_BREAKPOINT: WireAuditSpec = {
  fields: {
    mode: undefined,
    ttl: undefined,
  },
};

const PROMPT_CACHE_OPTIONS: WireAuditSpec = {
  fields: {
    mode: undefined,
    ttl: undefined,
  },
};

const PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "text")
      return {
        fields: {
          type: undefined,
          text: undefined,
          prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
        },
      };
    if (part.type === "image_url")
      return {
        fields: {
          type: undefined,
          image_url: { fields: { url: undefined } },
          prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
        },
      };
    if (part.type === "input_audio")
      return {
        fields: {
          type: undefined,
          input_audio: { fields: { data: undefined, format: undefined } },
        },
      };
    if (part.type === "file")
      return {
        fields: {
          type: undefined,
          file: {
            fields: {
              file_id: undefined,
              file_data: undefined,
              filename: undefined,
            },
          },
          prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
        },
      };
    return undefined;
  },
};

const FUNCTION: WireAuditSpec = {
  fields: {
    name: undefined,
    description: undefined,
    parameters: undefined,
    strict: undefined,
    arguments: undefined,
  },
};

const FUNCTION_CALL: WireAuditSpec = {
  fields: {
    name: undefined,
    description: undefined,
    parameters: undefined,
    arguments: undefined,
  },
};

const CUSTOM: WireAuditSpec = {
  fields: {
    name: undefined,
    description: undefined,
    format: {
      fields: {
        type: undefined,
        syntax: undefined,
        definition: undefined,
      },
    },
    input: undefined,
  },
};

const EXTRA_CONTENT: WireAuditSpec = {
  fields: {
    google: { fields: { thought_signature: undefined } },
  },
};

const TOOL_CALL: WireAuditSpec = {
  variant: (call) => {
    if (customVariant(call)) {
      // N-CC-18: extra_content on a custom tool call reports one parent-level
      // loss in the decoder; its children are not audited separately.
      return {
        fields: {
          id: undefined,
          type: undefined,
          custom: CUSTOM,
          extra_content: undefined,
        },
      };
    }
    return {
      fields: {
        id: undefined,
        type: undefined,
        function: FUNCTION_CALL,
        extra_content: EXTRA_CONTENT,
      },
    };
  },
};

const MESSAGE: WireAuditSpec = {
  fields: {
    role: undefined,
    content: { items: PART },
    refusal: undefined,
    reasoning_content: undefined,
    tool_calls: { items: TOOL_CALL },
    tool_call_id: undefined,
  },
};

const TOOL: WireAuditSpec = {
  variant: (tool) => {
    if (tool.type === "function") {
      return { fields: { type: undefined, function: FUNCTION } };
    }
    if (tool.type === "custom") {
      return { fields: { type: undefined, custom: CUSTOM } };
    }
    return undefined;
  },
};

const FUNCTION_CHOICE: WireAuditSpec = {
  fields: { name: undefined },
};

const CUSTOM_CHOICE: WireAuditSpec = {
  fields: { name: undefined },
};

const TOOL_CHOICE: WireAuditSpec = {
  variant: (choice) => {
    if (choice.type === "function") {
      return { fields: { type: undefined, function: FUNCTION_CHOICE } };
    }
    if (choice.type === "custom") {
      return { fields: { type: undefined, custom: CUSTOM_CHOICE } };
    }
    return undefined;
  },
};

const RESPONSE_FORMAT: WireAuditSpec = {
  variant: (format) => {
    if (format === null || typeof format !== "object" || Array.isArray(format))
      return undefined;
    return {
      fields: {
        type: undefined,
        json_schema: {
          fields: {
            name: undefined,
            description: undefined,
            schema: undefined,
            strict: undefined,
          },
        },
      },
    };
  },
};

const USAGE: WireAuditSpec = {
  fields: {
    prompt_tokens: undefined,
    completion_tokens: undefined,
    total_tokens: undefined,
    prompt_tokens_details: {
      fields: { cached_tokens: undefined },
      standard: [
        "audio_tokens",
        "cache_write_tokens",
        "image_tokens",
        "text_tokens",
      ],
    },
    completion_tokens_details: {
      fields: { reasoning_tokens: undefined },
      standard: [
        "accepted_prediction_tokens",
        "audio_tokens",
        "rejected_prediction_tokens",
        "text_tokens",
      ],
    },
  },
};

const CHOICE: WireAuditSpec = {
  fields: { index: undefined, message: MESSAGE, finish_reason: undefined },
  standard: ["logprobs"],
};

const STREAM_OPTIONS: WireAuditSpec = {
  fields: {
    include_usage: undefined,
    include_obfuscation: undefined,
  },
};

export const CHAT_REQUEST: WireAuditSpec = {
  fields: {
    model: undefined,
    messages: { items: MESSAGE },
    temperature: undefined,
    top_p: undefined,
    max_tokens: undefined,
    max_completion_tokens: undefined,
    store: undefined,
    stream: undefined,
    stream_options: STREAM_OPTIONS,
    stop: { items: undefined },
    reasoning_effort: undefined,
    verbosity: undefined,
    tools: { items: TOOL },
    tool_choice: TOOL_CHOICE,
    parallel_tool_calls: undefined,
    prompt_cache_key: undefined,
    prompt_cache_options: PROMPT_CACHE_OPTIONS,
    response_format: RESPONSE_FORMAT,
    logprobs: undefined,
    top_logprobs: undefined,
    metadata: undefined,
  },
};

export const CHAT_RESPONSE: WireAuditSpec = {
  fields: {
    id: undefined,
    object: undefined,
    created: undefined,
    model: undefined,
    choices: { items: CHOICE },
    usage: USAGE,
  },
  standard: ["service_tier", "system_fingerprint"],
};

const FUNCTION_TOOL_DELTA: WireAuditSpec = {
  fields: {
    index: undefined,
    id: undefined,
    type: undefined,
    function: FUNCTION_CALL,
    extra_content: EXTRA_CONTENT,
  },
};

const CUSTOM_TOOL_DELTA: WireAuditSpec = {
  fields: {
    index: undefined,
    id: undefined,
    type: undefined,
    custom: CUSTOM,
    extra_content: undefined,
  },
};

export function toolDeltaAuditShape(
  type: "function" | "custom",
): WireAuditSpec {
  return type === "custom" ? CUSTOM_TOOL_DELTA : FUNCTION_TOOL_DELTA;
}

const TOOL_CALL_DELTA: WireAuditSpec = {
  variant: (call) =>
    toolDeltaAuditShape(customVariant(call) ? "custom" : "function"),
};

const DELTA: WireAuditSpec = {
  fields: {
    role: undefined,
    content: undefined,
    reasoning_content: undefined,
    tool_calls: { items: TOOL_CALL_DELTA },
  },
};

const CHOICE_DELTA: WireAuditSpec = {
  fields: { index: undefined, delta: DELTA, finish_reason: undefined },
  standard: ["logprobs"],
};

export const CHAT_CHUNK: WireAuditSpec = {
  fields: {
    id: undefined,
    object: undefined,
    created: undefined,
    model: undefined,
    choices: { items: CHOICE_DELTA },
    usage: USAGE,
  },
  standard: ["service_tier", "system_fingerprint"],
};
