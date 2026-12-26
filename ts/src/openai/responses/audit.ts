import type { WireAuditSpec } from "../../json/wire-audit.js";

const SUMMARY_PART_TEXT: WireAuditSpec = {
  fields: {
    type: undefined,
    text: undefined,
    annotations: { items: undefined },
    logprobs: undefined,
  },
};

const SUMMARY_PART_REASONING_TEXT: WireAuditSpec = {
  fields: { type: undefined, text: undefined },
};

const SUMMARY_PART_REFUSAL: WireAuditSpec = {
  fields: { type: undefined, refusal: undefined },
};

const SUMMARY_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "output_text" || part.type === "summary_text")
      return SUMMARY_PART_TEXT;
    if (part.type === "reasoning_text") return SUMMARY_PART_REASONING_TEXT;
    if (part.type === "refusal") return SUMMARY_PART_REFUSAL;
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

const CONTEXT_MANAGEMENT_COMPACTION: WireAuditSpec = {
  fields: { type: undefined, compact_threshold: undefined },
};

const CONTEXT_MANAGEMENT_ENTRY: WireAuditSpec = {
  variant: (entry) =>
    entry.type === "compaction" ? CONTEXT_MANAGEMENT_COMPACTION : undefined,
};

const INPUT_PART_TEXT: WireAuditSpec = {
  fields: {
    type: undefined,
    text: undefined,
    prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
  },
};

const INPUT_PART_IMAGE: WireAuditSpec = {
  fields: {
    type: undefined,
    image_url: undefined,
    detail: undefined,
    prompt_cache_breakpoint: PROMPT_CACHE_BREAKPOINT,
  },
};

const INPUT_PART_AUDIO: WireAuditSpec = {
  fields: {
    type: undefined,
    audio_url: undefined,
    file_id: undefined,
    input_audio: { fields: { data: undefined, format: undefined } },
  },
};

const INPUT_PART_FILE: WireAuditSpec = {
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

const INPUT_PART_REFUSAL: WireAuditSpec = {
  fields: { type: undefined, refusal: undefined },
};

const INPUT_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text") return INPUT_PART_TEXT;
    if (part.type === "input_image") return INPUT_PART_IMAGE;
    if (part.type === "input_audio") return INPUT_PART_AUDIO;
    if (part.type === "input_file") return INPUT_PART_FILE;
    if (part.type === "refusal") return INPUT_PART_REFUSAL;
    return undefined;
  },
};

const INPUT_CONTENT: WireAuditSpec = { items: INPUT_PART };

const FUNCTION_OUTPUT_PART_TEXT: WireAuditSpec = {
  fields: { type: undefined, text: undefined },
};

const FUNCTION_OUTPUT_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text") return FUNCTION_OUTPUT_PART_TEXT;
    if (part.type === "input_audio") return INPUT_PART_AUDIO;
    return undefined;
  },
};

const CUSTOM_OUTPUT_PART_IMAGE: WireAuditSpec = {
  fields: { type: undefined, image_url: undefined, detail: undefined },
};

const CUSTOM_OUTPUT_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text") return FUNCTION_OUTPUT_PART_TEXT;
    if (part.type === "input_image") return CUSTOM_OUTPUT_PART_IMAGE;
    if (part.type === "input_audio") return INPUT_PART_AUDIO;
    return undefined;
  },
};

const APPLY_PATCH_OPERATION_DIFF: WireAuditSpec = {
  fields: {
    type: undefined,
    path: undefined,
    diff: undefined,
  },
};

const APPLY_PATCH_OPERATION_DELETE: WireAuditSpec = {
  fields: {
    type: undefined,
    path: undefined,
  },
};

const APPLY_PATCH_OPERATION: WireAuditSpec = {
  variant: (op) => {
    switch (op.type) {
      case "create_file":
      case "update_file":
        return APPLY_PATCH_OPERATION_DIFF;
      case "delete_file":
        return APPLY_PATCH_OPERATION_DELETE;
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

const CUSTOM_FORMAT_TEXT: WireAuditSpec = {
  fields: { type: undefined },
};

const CUSTOM_FORMAT_GRAMMAR: WireAuditSpec = {
  fields: {
    type: undefined,
    syntax: undefined,
    definition: undefined,
  },
};

const CUSTOM_FORMAT: WireAuditSpec = {
  variant: (format) =>
    format.type === "text"
      ? CUSTOM_FORMAT_TEXT
      : format.type === "grammar"
        ? CUSTOM_FORMAT_GRAMMAR
        : undefined,
};

const TOOL_APPLY_PATCH: WireAuditSpec = {
  fields: {
    type: undefined,
  },
};

const TOOL_FUNCTION_SPEC: WireAuditSpec = {
  fields: {
    type: undefined,
    name: undefined,
    description: undefined,
    parameters: undefined,
    strict: undefined,
    defer_loading: undefined,
  },
};

const TOOL_CUSTOM_SPEC: WireAuditSpec = {
  fields: {
    type: undefined,
    name: undefined,
    description: undefined,
    format: CUSTOM_FORMAT,
    defer_loading: undefined,
  },
};

const TOOL: WireAuditSpec = {
  variant: (tool) => {
    if (tool.type === "apply_patch") return TOOL_APPLY_PATCH;
    if (tool.type === "function") return TOOL_FUNCTION_SPEC;
    if (tool.type === "custom") return TOOL_CUSTOM_SPEC;
    if (tool.type === "namespace" || tool.type === "toolbox")
      return TOOL_CONTAINER;
    if (typeof tool.type === "string" && tool.type !== "") {
      // Native tool declaration: all fields preserved opaquely
      return undefined;
    }
    return undefined;
  },
};

const TOOL_CONTAINER: WireAuditSpec = {
  fields: {
    type: undefined,
    name: undefined,
    description: undefined,
    tools: { items: TOOL },
  },
};

const TOOL_CHOICE_APPLY_PATCH: WireAuditSpec = {
  fields: { type: undefined },
};

const TOOL_CHOICE_NAMED: WireAuditSpec = {
  fields: { type: undefined, name: undefined, namespace: undefined },
};

const TOOL_CHOICE: WireAuditSpec = {
  variant: (choice) => {
    if (choice.type === "apply_patch") return TOOL_CHOICE_APPLY_PATCH;
    if (choice.type === "function" || choice.type === "custom")
      return TOOL_CHOICE_NAMED;
    return undefined;
  },
};

const FORMAT_SPEC: WireAuditSpec = {
  fields: {
    type: undefined,
    name: undefined,
    description: undefined,
    schema: undefined,
    strict: undefined,
  },
};

const FORMAT: WireAuditSpec = {
  variant: (format) => {
    if (format === null || typeof format !== "object" || Array.isArray(format))
      return undefined;
    return FORMAT_SPEC;
  },
};

const RESPONSE_PART_INPUT_TEXT: WireAuditSpec = {
  fields: { type: undefined, text: undefined },
};

const RESPONSE_PART_INPUT_IMAGE: WireAuditSpec = {
  fields: { type: undefined, image_url: undefined, detail: undefined },
};

const RESPONSE_PART_OUTPUT_TEXT: WireAuditSpec = SUMMARY_PART_TEXT;

const RESPONSE_PART: WireAuditSpec = {
  variant: (part) => {
    if (part.type === "input_text") return RESPONSE_PART_INPUT_TEXT;
    if (part.type === "input_image") return RESPONSE_PART_INPUT_IMAGE;
    if (part.type === "refusal") return SUMMARY_PART_REFUSAL;
    if (part.type !== "output_text") return undefined;
    return RESPONSE_PART_OUTPUT_TEXT;
  },
};

const OUTPUT_ITEM_APPLY_PATCH_CALL: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    status: undefined,
    call_id: undefined,
    operation: APPLY_PATCH_OPERATION,
  },
};

const OUTPUT_ITEM_APPLY_PATCH_OUTPUT: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    status: undefined,
    call_id: undefined,
    output: undefined,
  },
};

const OUTPUT_ITEM_MESSAGE: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    status: undefined,
    role: undefined,
    phase: undefined,
    content: { items: RESPONSE_PART },
  },
};

const OUTPUT_ITEM_FUNCTION_CALL: WireAuditSpec = {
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

const OUTPUT_ITEM_CUSTOM_TOOL_CALL: WireAuditSpec = {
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

const OUTPUT_ITEM_CUSTOM_TOOL_OUTPUT: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    status: undefined,
    call_id: undefined,
    output: { items: CUSTOM_OUTPUT_PART },
  },
};

const OUTPUT_ITEM_REASONING: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    status: undefined,
    summary: { items: SUMMARY_PART },
    content: { items: SUMMARY_PART },
    encrypted_content: undefined,
  },
};

const OUTPUT_ITEM_WEB_SEARCH_CALL: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    status: undefined,
    action: undefined,
  },
};

const OUTPUT_ITEM_COMPACTION: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    encrypted_content: undefined,
    created_by: undefined,
  },
};

const OUTPUT_ITEM: WireAuditSpec = {
  variant: (item) => {
    switch (item.type) {
      case "apply_patch_call":
        return OUTPUT_ITEM_APPLY_PATCH_CALL;
      case "apply_patch_call_output":
        return OUTPUT_ITEM_APPLY_PATCH_OUTPUT;
      case "message":
        return OUTPUT_ITEM_MESSAGE;
      case "function_call":
        return OUTPUT_ITEM_FUNCTION_CALL;
      case "custom_tool_call":
        return OUTPUT_ITEM_CUSTOM_TOOL_CALL;
      case "custom_tool_call_output":
        return OUTPUT_ITEM_CUSTOM_TOOL_OUTPUT;
      case "reasoning":
        return OUTPUT_ITEM_REASONING;
      case "web_search_call":
        return OUTPUT_ITEM_WEB_SEARCH_CALL;
      case "compaction":
        return OUTPUT_ITEM_COMPACTION;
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

const STREAM_EVENT_RESPONSE: WireAuditSpec = {
  fields: {
    type: undefined,
    response: RESPONSE,
    sequence_number: undefined,
  },
};

const STREAM_EVENT_ITEM: WireAuditSpec = {
  fields: {
    type: undefined,
    output_index: undefined,
    item: OUTPUT_ITEM,
    sequence_number: undefined,
  },
};

const STREAM_EVENT_PART: WireAuditSpec = {
  fields: {
    ...INDEXED_FIELDS,
    part: RESPONSE_PART,
  },
};

const STREAM_EVENT_DELTA: WireAuditSpec = {
  fields: {
    ...INDEXED_FIELDS,
    delta: undefined,
  },
};

const STREAM_EVENT_TEXT: WireAuditSpec = {
  fields: {
    ...INDEXED_FIELDS,
    text: undefined,
  },
};

const STREAM_EVENT_CUSTOM_INPUT_DELTA: WireAuditSpec = {
  fields: {
    type: undefined,
    item_id: undefined,
    output_index: undefined,
    delta: undefined,
    sequence_number: undefined,
  },
};

const STREAM_EVENT_CUSTOM_INPUT_DONE: WireAuditSpec = {
  fields: {
    type: undefined,
    item_id: undefined,
    output_index: undefined,
    input: undefined,
    sequence_number: undefined,
  },
};

const STREAM_EVENT_ARGUMENTS_DELTA: WireAuditSpec = {
  fields: {
    type: undefined,
    item_id: undefined,
    output_index: undefined,
    delta: undefined,
    sequence_number: undefined,
  },
};

const STREAM_EVENT_ARGUMENTS_DONE: WireAuditSpec = {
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

export const RESPONSES_STREAM_EVENT: WireAuditSpec = {
  variant: (event) => {
    switch (event.type) {
      case "response.created":
      case "response.completed":
      case "response.incomplete":
      case "response.failed":
        return STREAM_EVENT_RESPONSE;
      case "response.output_item.added":
      case "response.output_item.done":
        return STREAM_EVENT_ITEM;
      case "response.content_part.added":
      case "response.content_part.done":
      case "response.reasoning_summary_part.added":
      case "response.reasoning_summary_part.done":
        return STREAM_EVENT_PART;
      case "response.output_text.delta":
      case "response.reasoning_summary_text.delta":
      case "response.reasoning_text.delta":
        return STREAM_EVENT_DELTA;
      case "response.output_text.done":
      case "response.reasoning_summary_text.done":
      case "response.reasoning_text.done":
        return STREAM_EVENT_TEXT;
      case "response.custom_tool_call_input.delta":
        return STREAM_EVENT_CUSTOM_INPUT_DELTA;
      case "response.custom_tool_call_input.done":
        return STREAM_EVENT_CUSTOM_INPUT_DONE;
      case "response.function_call_arguments.delta":
        return STREAM_EVENT_ARGUMENTS_DELTA;
      case "response.function_call_arguments.done":
        return STREAM_EVENT_ARGUMENTS_DONE;
      default:
        return undefined;
    }
  },
};
