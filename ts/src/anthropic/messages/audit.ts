import type { WireAuditSpec } from "../../json/wire-audit.js";

const SYSTEM_BLOCK: WireAuditSpec = {
  fields: { type: undefined, text: undefined, cache_control: undefined },
};

const SOURCE: WireAuditSpec = {
  variant: (source) => {
    if (source.type === "base64")
      return {
        fields: { type: undefined, media_type: undefined, data: undefined },
      };
    if (source.type === "url")
      return { fields: { type: undefined, url: undefined } };
    return undefined;
  },
};

const DOCUMENT_CONTENT_ITEMS: { items?: WireAuditSpec } = {};

const DOCUMENT_SOURCE: WireAuditSpec = {
  variant: (source) => {
    if (
      source.type === "base64" ||
      source.type === "url" ||
      source.type === "file" ||
      source.type === "text" ||
      source.type === "content"
    ) {
      return {
        fields: {
          type: undefined,
          media_type: undefined,
          data: undefined,
          url: undefined,
          file_id: undefined,
          content: DOCUMENT_CONTENT_ITEMS,
        },
      };
    }
    return undefined;
  },
};

const CITATION: WireAuditSpec = {
  variant: (c) => {
    switch (c.type) {
      case "char_location":
        return {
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
      case "page_location":
        return {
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
      case "content_block_location":
        return {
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
      case "web_search_result_location":
        return {
          fields: {
            type: undefined,
            cited_text: undefined,
            encrypted_index: undefined,
            title: undefined,
            url: undefined,
          },
        };
      case "search_result_location":
        return {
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
      default:
        return undefined;
    }
  },
};

DOCUMENT_CONTENT_ITEMS.items = {
  variant: (block) => BLOCK.variant?.(block as never),
};

const BLOCK: WireAuditSpec = {
  variant: (block) => {
    switch (block.type) {
      case "text":
        return {
          fields: {
            type: undefined,
            text: undefined,
            citations: { items: CITATION },
            cache_control: undefined,
          },
        };
      case "redacted_thinking":
        return {
          fields: {
            type: undefined,
            data: undefined,
            cache_control: undefined,
          },
        };
      case "thinking":
        return {
          fields: {
            type: undefined,
            thinking: undefined,
            signature: undefined,
            cache_control: undefined,
          },
        };
      case "image":
        return {
          fields: { type: undefined, source: SOURCE, cache_control: undefined },
        };
      case "document":
        return {
          fields: {
            type: undefined,
            source: DOCUMENT_SOURCE,
            title: undefined,
            context: undefined,
            citations: undefined,
            cache_control: undefined,
          },
        };
      case "tool_use":
        return {
          fields: {
            type: undefined,
            id: undefined,
            name: undefined,
            input: undefined,
            cache_control: undefined,
          },
        };
      case "tool_result":
        return {
          fields: {
            type: undefined,
            tool_use_id: undefined,
            content: { items: BLOCK },
            is_error: undefined,
            cache_control: undefined,
          },
        };
      case "tool_reference":
        return {
          fields: {
            type: undefined,
            tool_name: undefined,
            name: undefined,
            cache_control: undefined,
          },
        };
      case "server_tool_use":
        return {
          fields: {
            type: undefined,
            id: undefined,
            name: undefined,
            input: undefined,
            caller: undefined,
            cache_control: undefined,
          },
        };
      case "web_search_tool_result":
        return {
          fields: {
            type: undefined,
            tool_use_id: undefined,
            content: undefined,
            caller: undefined,
            cache_control: undefined,
          },
        };
      default:
        return undefined;
    }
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
      return {};
    }
    return {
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

const OUTPUT_CONFIG: WireAuditSpec = {
  fields: {
    effort: undefined,
    format: {
      variant: (node) =>
        node.type === "json_schema"
          ? { fields: { type: undefined, schema: undefined } }
          : undefined,
    },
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

const RESPONSE_BLOCK: WireAuditSpec = {
  variant: (block) => {
    switch (block.type) {
      case "text":
        return {
          fields: {
            type: undefined,
            text: undefined,
            citations: { items: CITATION },
          },
        };
      case "redacted_thinking":
        return { fields: { type: undefined, data: undefined } };
      case "thinking":
        return {
          fields: {
            type: undefined,
            thinking: undefined,
            signature: undefined,
          },
        };
      case "image":
        return { fields: { type: undefined, source: SOURCE } };
      case "tool_use":
        return {
          fields: {
            type: undefined,
            id: undefined,
            name: undefined,
            input: undefined,
          },
        };
      case "tool_result":
        return {
          fields: {
            type: undefined,
            tool_use_id: undefined,
            content: { items: RESPONSE_BLOCK },
            is_error: undefined,
          },
        };
      case "tool_reference":
        return {
          fields: {
            type: undefined,
            tool_name: undefined,
            name: undefined,
          },
        };
      case "server_tool_use":
        return {
          fields: {
            type: undefined,
            id: undefined,
            name: undefined,
            input: undefined,
            caller: undefined,
          },
        };
      case "web_search_tool_result":
        return {
          fields: {
            type: undefined,
            tool_use_id: undefined,
            content: undefined,
            caller: undefined,
          },
        };
      default:
        return undefined;
    }
  },
};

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
      },
    },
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
  },
};

export const ANTHROPIC_RESPONSE: WireAuditSpec = RESPONSE;

const STREAM_DELTA: WireAuditSpec = {
  variant: (delta) => {
    switch (delta.type) {
      case "text_delta":
        return { fields: { type: undefined, text: undefined } };
      case "input_json_delta":
        return { fields: { type: undefined, partial_json: undefined } };
      case "thinking_delta":
        return { fields: { type: undefined, thinking: undefined } };
      case "signature_delta":
        return { fields: { type: undefined, signature: undefined } };
      case "citations_delta":
        return { fields: { type: undefined, citation: CITATION } };
      default:
        return undefined;
    }
  },
};

const MESSAGE_DELTA: WireAuditSpec = {
  fields: { stop_reason: undefined, stop_sequence: undefined },
};

export const ANTHROPIC_STREAM_EVENT: WireAuditSpec = {
  variant: (event) => {
    switch (event.type) {
      case "message_start":
        return { fields: { type: undefined, message: RESPONSE } };
      case "content_block_start":
        return {
          fields: { type: undefined, index: undefined, content_block: BLOCK },
        };
      case "content_block_delta":
        return {
          fields: { type: undefined, index: undefined, delta: STREAM_DELTA },
        };
      case "content_block_stop":
        return { fields: { type: undefined, index: undefined } };
      case "message_delta":
        return {
          fields: { type: undefined, delta: MESSAGE_DELTA, usage: USAGE },
        };
      case "message_stop":
        return { fields: { type: undefined } };
      default:
        return undefined;
    }
  },
};
