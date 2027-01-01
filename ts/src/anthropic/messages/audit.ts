import type { WireAuditSpec } from "../../json/wire-audit.js";

const SYSTEM_BLOCK: WireAuditSpec = {
  fields: { type: undefined, text: undefined, cache_control: undefined },
};

const SOURCE_BASE64: WireAuditSpec = {
  fields: { type: undefined, media_type: undefined, data: undefined },
};

const SOURCE_URL: WireAuditSpec = {
  fields: { type: undefined, url: undefined },
};

const SOURCE: WireAuditSpec = {
  variant: (source) => {
    if (source.type === "base64") return SOURCE_BASE64;
    if (source.type === "url") return SOURCE_URL;
    return undefined;
  },
};

const DOCUMENT_CONTENT_ITEMS: { items?: WireAuditSpec } = {};

const DOCUMENT_SOURCE_KNOWN: WireAuditSpec = {
  fields: {
    type: undefined,
    media_type: undefined,
    data: undefined,
    url: undefined,
    file_id: undefined,
    content: DOCUMENT_CONTENT_ITEMS,
  },
};

const DOCUMENT_SOURCE: WireAuditSpec = {
  variant: (source) => {
    if (
      source.type === "base64" ||
      source.type === "url" ||
      source.type === "file" ||
      source.type === "text" ||
      source.type === "content"
    ) {
      return DOCUMENT_SOURCE_KNOWN;
    }
    return undefined;
  },
};

const CITATION_CHAR: WireAuditSpec = {
  fields: {
    type: undefined,
    cited_text: undefined,
    document_index: undefined,
    document_title: undefined,
    start_char_index: undefined,
    end_char_index: undefined,
    file_id: undefined,
  },
};

const CITATION_PAGE: WireAuditSpec = {
  fields: {
    type: undefined,
    cited_text: undefined,
    document_index: undefined,
    document_title: undefined,
    start_page_number: undefined,
    end_page_number: undefined,
    file_id: undefined,
  },
};

const CITATION_CONTENT_BLOCK: WireAuditSpec = {
  fields: {
    type: undefined,
    cited_text: undefined,
    document_index: undefined,
    document_title: undefined,
    start_block_index: undefined,
    end_block_index: undefined,
    file_id: undefined,
  },
};

const CITATION_WEB_SEARCH_RESULT: WireAuditSpec = {
  fields: {
    type: undefined,
    cited_text: undefined,
    encrypted_index: undefined,
    title: undefined,
    url: undefined,
  },
};

const CITATION_SEARCH_RESULT: WireAuditSpec = {
  fields: {
    type: undefined,
    cited_text: undefined,
    search_result_index: undefined,
    source: undefined,
    title: undefined,
    start_block_index: undefined,
    end_block_index: undefined,
  },
};

const CITATION: WireAuditSpec = {
  variant: (c) => {
    switch (c.type) {
      case "char_location":
        return CITATION_CHAR;
      case "page_location":
        return CITATION_PAGE;
      case "content_block_location":
        return CITATION_CONTENT_BLOCK;
      case "web_search_result_location":
        return CITATION_WEB_SEARCH_RESULT;
      case "search_result_location":
        return CITATION_SEARCH_RESULT;
      default:
        return undefined;
    }
  },
};

DOCUMENT_CONTENT_ITEMS.items = {
  variant: (block) => BLOCK.variant?.(block as never),
};

const BLOCK_TEXT: WireAuditSpec = {
  fields: {
    type: undefined,
    text: undefined,
    citations: { items: CITATION },
    cache_control: undefined,
  },
};

const BLOCK_REDACTED_THINKING: WireAuditSpec = {
  fields: { type: undefined, data: undefined, cache_control: undefined },
};

const BLOCK_THINKING: WireAuditSpec = {
  fields: {
    type: undefined,
    thinking: undefined,
    signature: undefined,
    cache_control: undefined,
  },
};

const BLOCK_IMAGE: WireAuditSpec = {
  fields: { type: undefined, source: SOURCE, cache_control: undefined },
};

const BLOCK_DOCUMENT: WireAuditSpec = {
  fields: {
    type: undefined,
    source: DOCUMENT_SOURCE,
    title: undefined,
    context: undefined,
    citations: undefined,
    cache_control: undefined,
  },
};

const BLOCK_TOOL_USE: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    name: undefined,
    input: undefined,
    cache_control: undefined,
  },
};

const BLOCK_TOOL_RESULT_CONTENT: { items?: WireAuditSpec } = {};

const BLOCK_TOOL_RESULT: WireAuditSpec = {
  fields: {
    type: undefined,
    tool_use_id: undefined,
    content: BLOCK_TOOL_RESULT_CONTENT,
    is_error: undefined,
    status: undefined,
    cache_control: undefined,
  },
};

const BLOCK_TOOL_REFERENCE: WireAuditSpec = {
  fields: {
    type: undefined,
    tool_name: undefined,
    name: undefined,
    cache_control: undefined,
  },
};

const BLOCK_SERVER_TOOL_USE: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    name: undefined,
    input: undefined,
    caller: undefined,
    cache_control: undefined,
  },
};

const BLOCK_WEB_SEARCH_TOOL_RESULT: WireAuditSpec = {
  fields: {
    type: undefined,
    tool_use_id: undefined,
    content: undefined,
    caller: undefined,
    cache_control: undefined,
  },
};

const BLOCK: WireAuditSpec = {
  variant: (block) => {
    switch (block.type) {
      case "text":
        return BLOCK_TEXT;
      case "redacted_thinking":
        return BLOCK_REDACTED_THINKING;
      case "thinking":
        return BLOCK_THINKING;
      case "image":
        return BLOCK_IMAGE;
      case "document":
        return BLOCK_DOCUMENT;
      case "tool_use":
        return BLOCK_TOOL_USE;
      case "tool_result":
        return BLOCK_TOOL_RESULT;
      case "tool_reference":
        return BLOCK_TOOL_REFERENCE;
      case "server_tool_use":
        return BLOCK_SERVER_TOOL_USE;
      case "web_search_tool_result":
        return BLOCK_WEB_SEARCH_TOOL_RESULT;
      default:
        return undefined;
    }
  },
};

BLOCK_TOOL_RESULT_CONTENT.items = BLOCK;

const TOOL_UNKNOWN: WireAuditSpec = {};

const TOOL_KNOWN: WireAuditSpec = {
  fields: {
    type: undefined,
    name: undefined,
    description: undefined,
    input_schema: undefined,
    strict: undefined,
    cache_control: undefined,
    defer_loading: undefined,
    eager_input_streaming: undefined,
  },
};

const TOOL: WireAuditSpec = {
  variant: (tool) => {
    if (
      typeof tool.type === "string" &&
      tool.type !== "" &&
      tool.type !== "function" &&
      tool.type !== "custom"
    ) {
      return TOOL_UNKNOWN;
    }
    return TOOL_KNOWN;
  },
};

const TOOL_CHOICE: WireAuditSpec = {
  fields: {
    type: undefined,
    name: undefined,
    disable_parallel_tool_use: undefined,
  },
};

const THINKING: WireAuditSpec = {
  fields: { type: undefined, budget_tokens: undefined, display: undefined },
};

const OUTPUT_CONFIG_JSON_SCHEMA: WireAuditSpec = {
  fields: { type: undefined, schema: undefined },
};

const OUTPUT_CONFIG_FORMAT: WireAuditSpec = {
  variant: (node) =>
    node.type === "json_schema" ? OUTPUT_CONFIG_JSON_SCHEMA : undefined,
};

const OUTPUT_CONFIG: WireAuditSpec = {
  fields: {
    effort: undefined,
    format: OUTPUT_CONFIG_FORMAT,
  },
};

const CONTEXT_MANAGEMENT: WireAuditSpec = {
  fields: { edits: undefined },
};

const MESSAGE: WireAuditSpec = {
  fields: {
    role: undefined,
    content: { items: BLOCK },
    clear_at: undefined,
    output_config: undefined,
  },
};

const USAGE: WireAuditSpec = {
  fields: {
    input_tokens: undefined,
    output_tokens: undefined,
    cache_read_input_tokens: undefined,
    cache_creation_input_tokens: undefined,
  },
};

const RESPONSE_BLOCK_TEXT: WireAuditSpec = {
  fields: {
    type: undefined,
    text: undefined,
    citations: { items: CITATION },
  },
};

const RESPONSE_BLOCK_REDACTED_THINKING: WireAuditSpec = {
  fields: { type: undefined, data: undefined },
};

const RESPONSE_BLOCK_THINKING: WireAuditSpec = {
  fields: {
    type: undefined,
    thinking: undefined,
    signature: undefined,
  },
};

const RESPONSE_BLOCK_IMAGE: WireAuditSpec = {
  fields: { type: undefined, source: SOURCE },
};

const RESPONSE_BLOCK_TOOL_USE: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    name: undefined,
    input: undefined,
  },
};

const RESPONSE_BLOCK_TOOL_RESULT_CONTENT: { items?: WireAuditSpec } = {};

const RESPONSE_BLOCK_TOOL_RESULT: WireAuditSpec = {
  fields: {
    type: undefined,
    tool_use_id: undefined,
    content: RESPONSE_BLOCK_TOOL_RESULT_CONTENT,
    is_error: undefined,
    status: undefined,
  },
};

const RESPONSE_BLOCK_TOOL_REFERENCE: WireAuditSpec = {
  fields: {
    type: undefined,
    tool_name: undefined,
    name: undefined,
  },
};

const RESPONSE_BLOCK_SERVER_TOOL_USE: WireAuditSpec = {
  fields: {
    type: undefined,
    id: undefined,
    name: undefined,
    input: undefined,
    caller: undefined,
  },
};

const RESPONSE_BLOCK_WEB_SEARCH_TOOL_RESULT: WireAuditSpec = {
  fields: {
    type: undefined,
    tool_use_id: undefined,
    content: undefined,
    caller: undefined,
  },
};

const RESPONSE_BLOCK: WireAuditSpec = {
  variant: (block) => {
    switch (block.type) {
      case "text":
        return RESPONSE_BLOCK_TEXT;
      case "redacted_thinking":
        return RESPONSE_BLOCK_REDACTED_THINKING;
      case "thinking":
        return RESPONSE_BLOCK_THINKING;
      case "image":
        return RESPONSE_BLOCK_IMAGE;
      case "tool_use":
        return RESPONSE_BLOCK_TOOL_USE;
      case "tool_result":
        return RESPONSE_BLOCK_TOOL_RESULT;
      case "tool_reference":
        return RESPONSE_BLOCK_TOOL_REFERENCE;
      case "server_tool_use":
        return RESPONSE_BLOCK_SERVER_TOOL_USE;
      case "web_search_tool_result":
        return RESPONSE_BLOCK_WEB_SEARCH_TOOL_RESULT;
      default:
        return undefined;
    }
  },
};

RESPONSE_BLOCK_TOOL_RESULT_CONTENT.items = RESPONSE_BLOCK;

const RESPONSE: WireAuditSpec = {
  fields: {
    id: undefined,
    type: undefined,
    role: undefined,
    model: undefined,
    content: { items: RESPONSE_BLOCK },
    stop_reason: undefined,
    stop_sequence: undefined,
    stop_details: {
      fields: {
        type: undefined,
        category: undefined,
        explanation: undefined,
        resumption: { fields: { type: undefined, token: undefined } },
      },
    },
    incomplete_content: undefined,
    usage: USAGE,
  },
};

export const ANTHROPIC_REQUEST: WireAuditSpec = {
  fields: {
    model: undefined,
    system: { items: SYSTEM_BLOCK },
    messages: { items: MESSAGE },
    max_tokens: undefined,
    temperature: undefined,
    top_p: undefined,
    top_k: undefined,
    stop_sequences: { items: undefined },
    tools: { items: TOOL },
    tool_choice: TOOL_CHOICE,
    thinking: THINKING,
    cache_control: undefined,
    output_config: OUTPUT_CONFIG,
    context_management: CONTEXT_MANAGEMENT,
    metadata: { fields: { user_id: undefined } },
    resumption: { fields: { type: undefined, token: undefined } },
  },
};

export const ANTHROPIC_RESPONSE: WireAuditSpec = RESPONSE;

const STREAM_DELTA_TEXT: WireAuditSpec = {
  fields: { type: undefined, text: undefined },
};

const STREAM_DELTA_INPUT_JSON: WireAuditSpec = {
  fields: { type: undefined, partial_json: undefined },
};

const STREAM_DELTA_THINKING: WireAuditSpec = {
  fields: { type: undefined, thinking: undefined },
};

const STREAM_DELTA_SIGNATURE: WireAuditSpec = {
  fields: { type: undefined, signature: undefined },
};

const STREAM_DELTA_CITATIONS: WireAuditSpec = {
  fields: { type: undefined, citation: CITATION },
};

const STREAM_DELTA: WireAuditSpec = {
  variant: (delta) => {
    switch (delta.type) {
      case "text_delta":
        return STREAM_DELTA_TEXT;
      case "input_json_delta":
        return STREAM_DELTA_INPUT_JSON;
      case "thinking_delta":
        return STREAM_DELTA_THINKING;
      case "signature_delta":
        return STREAM_DELTA_SIGNATURE;
      case "citations_delta":
        return STREAM_DELTA_CITATIONS;
      default:
        return undefined;
    }
  },
};

const MESSAGE_DELTA: WireAuditSpec = {
  fields: {
    stop_reason: undefined,
    stop_sequence: undefined,
    stop_details: {
      fields: {
        type: undefined,
        category: undefined,
        explanation: undefined,
        resumption: { fields: { type: undefined, token: undefined } },
      },
    },
  },
};

const STREAM_EVENT_MESSAGE_START: WireAuditSpec = {
  fields: { type: undefined, message: RESPONSE },
};

const STREAM_EVENT_CONTENT_BLOCK_START: WireAuditSpec = {
  fields: { type: undefined, index: undefined, content_block: BLOCK },
};

const STREAM_EVENT_CONTENT_BLOCK_DELTA: WireAuditSpec = {
  fields: { type: undefined, index: undefined, delta: STREAM_DELTA },
};

const STREAM_EVENT_CONTENT_BLOCK_STOP: WireAuditSpec = {
  fields: { type: undefined, index: undefined },
};

const STREAM_EVENT_MESSAGE_DELTA: WireAuditSpec = {
  fields: { type: undefined, delta: MESSAGE_DELTA, usage: USAGE },
};

const STREAM_EVENT_MESSAGE_STOP: WireAuditSpec = {
  fields: { type: undefined },
};

export const ANTHROPIC_STREAM_EVENT: WireAuditSpec = {
  variant: (event) => {
    switch (event.type) {
      case "message_start":
        return STREAM_EVENT_MESSAGE_START;
      case "content_block_start":
        return STREAM_EVENT_CONTENT_BLOCK_START;
      case "content_block_delta":
        return STREAM_EVENT_CONTENT_BLOCK_DELTA;
      case "content_block_stop":
        return STREAM_EVENT_CONTENT_BLOCK_STOP;
      case "message_delta":
        return STREAM_EVENT_MESSAGE_DELTA;
      case "message_stop":
        return STREAM_EVENT_MESSAGE_STOP;
      default:
        return undefined;
    }
  },
};
