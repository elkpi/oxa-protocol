import type { WireAuditSpec } from "../../json/wire-audit.js";

const SUMMARY_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "output_text" || part.type === "summary_text")
      return {
        fields: {
          type: undefined,
          text: undefined,
          annotations: { items: undefined },
          logprobs: undefined,
        },
      };
    if (part.type === "reasoning_text")
      return { fields: { type: undefined, text: undefined } };
    if (part.type === "refusal")
      return { fields: { type: undefined, refusal: undefined } };
    return undefined;
  },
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

const CONTEXT_MANAGEMENT_ENTRY: WireAuditSpec = {
  variant: (entry) => {
    if (entry.type !== "compaction") return undefined;
    return { fields: { type: undefined, compact_threshold: undefined } };
  },
};

const INPUT_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text")
      return {
        fields: {
          type: undefined,
          text: undefined,
          prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
        },
      };
    if (part.type === "input_image")
      return {
        fields: {
          type: undefined,
          image_url: undefined,
          detail: undefined,
          prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
        },
      };
    if (part.type === "input_audio")
      return {
        fields: {
          type: undefined,
          audio_url: undefined,
          file_id: undefined,
          input_audio: { fields: { data: undefined, format: undefined } },
        },
      };
    if (part.type === "input_file")
      return {
        fields: {
          type: undefined,
          file_id: undefined,
          file_url: undefined,
          file_data: undefined,
          filename: undefined,
          detail: undefined,
          prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
        },
      };
    if (part.type === "refusal")
      return { fields: { type: undefined, refusal: undefined } };
    return undefined;
  },
};

const INPUT_CONTENT: WireAuditSpec = { items: INPUT_PART };

const FUNCTION_OUTPUT_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text")
      return { fields: { type: undefined, text: undefined } };
    if (part.type === "input_audio")
      return {
        fields: {
          type: undefined,
          audio_url: undefined,
          file_id: undefined,
          input_audio: { fields: { data: undefined, format: undefined } },
        },
      };
    return undefined;
  },
};

const CUSTOM_OUTPUT_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text")
      return { fields: { type: undefined, text: undefined } };
    if (part.type === "input_image")
      return {
        fields: { type: undefined, image_url: undefined, detail: undefined },
      };
    if (part.type === "input_audio")
      return {
        fields: {
          type: undefined,
          audio_url: undefined,
          file_id: undefined,
          input_audio: { fields: { data: undefined, format: undefined } },
        },
      };
    return undefined;
  },
};

const APPLY_PATCH_OPERATION: WireAuditSpec = {
  variant: (op) => {
    switch (op.type) {
      case "create_file":
      case "update_file":
        return {
          fields: {
            type: undefined,
            path: undefined,
            diff: undefined,
          },
        };
      case "delete_file":
        return {
          fields: {
            type: undefined,
            path: undefined,
          },
        };
      default:
        return undefined;
    }
  },
};

const INPUT_ITEM: WireAuditSpec = {
  variant: (item) => {
    const type = item.type === undefined ? "message" : item.type;
    switch (type) {
      case "message":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            role: undefined,
            phase: undefined,
            content: INPUT_CONTENT,
          },
        };
      case "apply_patch_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            operation: APPLY_PATCH_OPERATION,
          },
        };
      case "apply_patch_call_output":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            output: undefined,
          },
        };
      case "function_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            name: undefined,
            namespace: undefined,
            arguments: undefined,
          },
        };
      case "function_call_output":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            output: { items: FUNCTION_OUTPUT_PART },
          },
        };
      case "custom_tool_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            name: undefined,
            namespace: undefined,
            input: undefined,
          },
        };
      case "custom_tool_call_output":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            output: { items: CUSTOM_OUTPUT_PART },
          },
        };
      case "reasoning":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            summary: { items: SUMMARY_PART },
            content: { items: SUMMARY_PART },
            encrypted_content: undefined,
          },
        };
      case "web_search_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            action: undefined,
          },
        };
      case "compaction":
        return {
          fields: {
            type: undefined,
            id: undefined,
            encrypted_content: undefined,
            created_by: undefined,
          },
        };
      case "additional_tools":
        // Item-level unknown fields are retained for same-face replay
        // (spec/11 N-R-15); declarations inside tools[] are audited like
        // top-level tools (spec/02 s4).
        return {
          retainExtra: true,
          fields: {
            type: undefined,
            role: undefined,
            id: undefined,
            status: undefined,
            tools: { items: TOOL },
          },
        };
      default:
        return undefined;
    }
  },
};

const CUSTOM_FORMAT: WireAuditSpec = {
  variant: (format) =>
    format.type === "text"
      ? { fields: { type: undefined } }
      : format.type === "grammar"
        ? {
            fields: {
              type: undefined,
              syntax: undefined,
              definition: undefined,
            },
          }
        : undefined,
};

const TOOL: WireAuditSpec = {
  variant: (tool) => {
    if (tool.type === "apply_patch") {
      return {
        fields: {
          type: undefined,
        },
      };
    }
    if (tool.type === "function") {
      return {
        fields: {
          type: undefined,
          name: undefined,
          description: undefined,
          parameters: undefined,
          strict: undefined,
          defer_loading: undefined,
        },
      };
    }
    if (tool.type === "custom") {
      return {
        fields: {
          type: undefined,
          name: undefined,
          description: undefined,
          format: CUSTOM_FORMAT,
          defer_loading: undefined,
        },
      };
    }
    if (tool.type === "namespace" || tool.type === "toolbox") {
      return {
        fields: {
          type: undefined,
          name: undefined,
          description: undefined,
          tools: { items: TOOL },
        },
      };
    }
    if (typeof tool.type === "string" && tool.type !== "") {
      // Native tool declaration: all fields preserved opaquely
      return undefined;
    }
    return undefined;
  },
};

const TOOL_CHOICE: WireAuditSpec = {
  variant: (choice) => {
    if (choice.type === "apply_patch") return { fields: { type: undefined } };
    if (choice.type === "function" || choice.type === "custom")
      return {
        fields: { type: undefined, name: undefined, namespace: undefined },
      };
    return undefined;
  },
};

const FORMAT: WireAuditSpec = {
  variant: (format) => {
    if (format === null || typeof format !== "object" || Array.isArray(format))
      return undefined;
    return {
      fields: {
        type: undefined,
        name: undefined,
        description: undefined,
        schema: undefined,
        strict: undefined,
      },
    };
  },
};

const RESPONSE_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text")
      return { fields: { type: undefined, text: undefined } };
    if (part.type === "input_image")
      return {
        fields: { type: undefined, image_url: undefined, detail: undefined },
      };
    if (part.type === "refusal")
      return { fields: { type: undefined, refusal: undefined } };
    if (part.type !== "output_text") return undefined;
    return {
      fields: {
        type: undefined,
        text: undefined,
        annotations: { items: undefined },
        logprobs: undefined,
      },
    };
  },
};

const OUTPUT_ITEM: WireAuditSpec = {
  variant: (item) => {
    switch (item.type) {
      case "apply_patch_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            operation: APPLY_PATCH_OPERATION,
          },
        };
      case "apply_patch_call_output":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            output: undefined,
          },
        };
      case "message":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            role: undefined,
            phase: undefined,
            content: { items: RESPONSE_PART },
          },
        };
      case "function_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            name: undefined,
            namespace: undefined,
            arguments: undefined,
          },
        };
      case "custom_tool_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            name: undefined,
            namespace: undefined,
            input: undefined,
          },
        };
      case "custom_tool_call_output":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            call_id: undefined,
            output: { items: CUSTOM_OUTPUT_PART },
          },
        };
      case "reasoning":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            summary: { items: SUMMARY_PART },
            content: { items: SUMMARY_PART },
            encrypted_content: undefined,
          },
        };
      case "web_search_call":
        return {
          fields: {
            type: undefined,
            id: undefined,
            status: undefined,
            action: undefined,
          },
        };
      case "compaction":
        return {
          fields: {
            type: undefined,
            id: undefined,
            encrypted_content: undefined,
            created_by: undefined,
          },
        };
      default:
        return undefined;
    }
  },
};

const CACHE_WRITE_DETAILS: WireAuditSpec = {
  fields: { ttl_30m_tokens: undefined, ttl_12h_tokens: undefined },
};
const CACHED_DETAILS: WireAuditSpec = {
  fields: {
    cached_tokens: undefined,
    cache_write_tokens: undefined,
    cache_write_tokens_details: CACHE_WRITE_DETAILS,
  },
};
const REASONING_DETAILS: WireAuditSpec = {
  fields: { reasoning_tokens: undefined },
};

const USAGE: WireAuditSpec = {
  fields: {
    input_tokens: undefined,
    output_tokens: undefined,
    total_tokens: undefined,
    // The protocol's spelling and the earlier one this mapping once used.
    input_tokens_details: CACHED_DETAILS,
    input_token_details: CACHED_DETAILS,
    output_tokens_details: REASONING_DETAILS,
    output_token_details: REASONING_DETAILS,
  },
};

const RESPONSE: WireAuditSpec = {
  fields: {
    id: undefined,
    object: undefined,
    status: undefined,
    model: undefined,
    output: { items: OUTPUT_ITEM },
    usage: USAGE,
    incomplete_details: { fields: { reason: undefined } },
    error: { fields: { code: undefined, message: undefined } },
  },
  standard: ["service_tier"],
};

export const RESPONSES_REQUEST: WireAuditSpec = {
  fields: {
    model: undefined,
    input: { items: INPUT_ITEM },
    instructions: undefined,
    temperature: undefined,
    top_p: undefined,
    max_output_tokens: undefined,
    top_logprobs: undefined,
    tools: { items: TOOL },
    tool_choice: TOOL_CHOICE,
    parallel_tool_calls: undefined,
    prompt_cache_key: undefined,
    prompt_cache_options: PROMPT_CACHE_OPTIONS,
    context_management: { items: CONTEXT_MANAGEMENT_ENTRY },
    text: { fields: { format: FORMAT, verbosity: undefined } },
    reasoning: { fields: { effort: undefined, summary: undefined } },
    metadata: undefined,
  },
};

export const RESPONSES_RESPONSE: WireAuditSpec = RESPONSE;

const INDEXED_FIELDS = {
  type: undefined,
  item_id: undefined,
  output_index: undefined,
  content_index: undefined,
  sequence_number: undefined,
} as const;

export const RESPONSES_STREAM_EVENT: WireAuditSpec = {
  variant: (event) => {
    switch (event.type) {
      case "response.created":
      case "response.completed":
      case "response.incomplete":
      case "response.failed":
        return {
          fields: {
            type: undefined,
            response: RESPONSE,
            sequence_number: undefined,
          },
        };
      case "response.output_item.added":
      case "response.output_item.done":
        return {
          fields: {
            type: undefined,
            output_index: undefined,
            item: OUTPUT_ITEM,
            sequence_number: undefined,
          },
        };
      case "response.content_part.added":
      case "response.content_part.done":
      case "response.reasoning_summary_part.added":
      case "response.reasoning_summary_part.done":
        return {
          fields: {
            ...INDEXED_FIELDS,
            part: RESPONSE_PART,
          },
        };
      case "response.output_text.delta":
      case "response.reasoning_summary_text.delta":
      case "response.reasoning_text.delta":
        return {
          fields: {
            ...INDEXED_FIELDS,
            delta: undefined,
          },
        };
      case "response.output_text.done":
      case "response.reasoning_summary_text.done":
      case "response.reasoning_text.done":
        return {
          fields: {
            ...INDEXED_FIELDS,
            text: undefined,
          },
        };
      case "response.custom_tool_call_input.delta":
        return {
          fields: {
            type: undefined,
            item_id: undefined,
            output_index: undefined,
            delta: undefined,
            sequence_number: undefined,
          },
        };
      case "response.custom_tool_call_input.done":
        return {
          fields: {
            type: undefined,
            item_id: undefined,
            output_index: undefined,
            input: undefined,
            sequence_number: undefined,
          },
        };
      case "response.function_call_arguments.delta":
        return {
          fields: {
            type: undefined,
            item_id: undefined,
            output_index: undefined,
            delta: undefined,
            sequence_number: undefined,
          },
        };
      case "response.function_call_arguments.done":
        return {
          fields: {
            type: undefined,
            item_id: undefined,
            output_index: undefined,
            call_id: undefined,
            name: undefined,
            arguments: undefined,
            sequence_number: undefined,
          },
        };
      default:
        return undefined;
    }
  },
};
