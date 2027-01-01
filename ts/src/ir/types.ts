import type { JsonObject, JsonText } from "../json/index.js";
import type { WebCitation } from "./citation.js";
import type { Terminal } from "./terminal.js";

export const specVersion = "0.3.0";

export type ReasoningEffort =
  | "minimal"
  | "low"
  | "medium"
  | "high"
  | "xhigh"
  | "max";
export type StopReason =
  | "end_turn"
  | "max_tokens"
  | "stop_sequence"
  | "tool_use"
  | "refusal"
  | "other";

export interface NativeOmission {
  readonly field: string;
  readonly reason:
    | "unmapped-field"
    | "unmapped-value"
    | "unsupported-semantic"
    | "degraded";
  readonly detail?: string;
}

export interface NativeProjection {
  readonly origin: "budget" | "explicit";
  readonly effort: ReasoningEffort;
}

export interface NativeAnnotation {
  readonly source: string;
  readonly kind: string;
  readonly value: string;
  readonly omission?: NativeOmission;
  readonly projection?: NativeProjection;
}

export type ThinkingKind = "summary" | "reasoning_text";
export type MessagePhase = "commentary" | "final_answer";

export interface CacheWriteTokensDetails {
  readonly ttl_30m_tokens?: bigint;
  readonly ttl_12h_tokens?: bigint;
}
export interface InputTokensDetails {
  readonly cached_tokens: bigint;
  readonly cache_write_tokens?: bigint;
  readonly cache_write_tokens_details?: CacheWriteTokensDetails;
}
export interface OutputTokensDetails {
  readonly reasoning_tokens: bigint;
}
export interface Usage {
  readonly input_tokens: bigint;
  readonly output_tokens: bigint;
  readonly cache_read_input_tokens?: bigint;
  readonly cache_creation_input_tokens?: bigint;
  readonly input_tokens_details?: InputTokensDetails;
  readonly output_tokens_details?: OutputTokensDetails;
}
export interface TextCitation {
  readonly source: "anthropic" | "openai";
  readonly value: string;
}
export interface TextBlock {
  readonly type: "text";
  readonly text: string;
  readonly role?: "developer";
  readonly citations?: readonly TextCitation[];
  readonly logprobs?: string;
  readonly signature?: string;
  readonly phase?: MessagePhase;
  readonly native?: readonly NativeAnnotation[];
}
export interface ThinkingBlock {
  readonly type: "thinking";
  readonly thinking: string;
  readonly signature?: string;
  readonly kind?: ThinkingKind;
  readonly native?: readonly NativeAnnotation[];
}
export const ENCRYPTED_CONTENT_LOSS_DETAIL =
  "responses encrypted reasoning replay state; the target face cannot preserve this block";

/** Cross-face omission text for Anthropic provider-hosted web_search history (spec/12 N-AN-23). */
export const WEB_SEARCH_HISTORY_LOSS_DETAIL =
  "Anthropic web_search history cannot be represented on the target face";

/** Cross-face omission text for a Responses compaction checkpoint (spec/11 N-R-22). */
export const COMPACTION_ITEM_LOSS_DETAIL =
  "Responses compaction item cannot be represented on the target face";

export interface RedactedThinkingBlock {
  readonly type: "redacted_thinking";
  readonly data: string;
  readonly native?: readonly NativeAnnotation[];
}
export interface EncryptedContentBlock {
  readonly type: "encrypted_content";
  readonly data: string;
  readonly native?: readonly NativeAnnotation[];
}
export interface ImageBlock {
  readonly type: "image";
  readonly media_type?: string;
  readonly data?: string;
  readonly url?: string;
  readonly native?: readonly NativeAnnotation[];
}
export interface DocumentBlock {
  readonly type: "document";
  readonly media_type?: string;
  readonly data?: string;
  readonly url?: string;
  readonly file_id?: string;
  /** Plain-text document source. Not base64; never stored in data. */
  readonly text?: string;
  /** Content-source document whose wire content is a JSON string. */
  readonly content_text?: string;
  /** Content-source document whose wire content is text and image blocks. */
  readonly content?: readonly (TextBlock | ImageBlock)[];
  readonly native?: readonly NativeAnnotation[];
}
export type AudioSource =
  | {
      readonly type: "inline";
      readonly media_type: string;
      readonly data: string;
    }
  | {
      readonly type: "reference";
      readonly provider: "openai";
      readonly reference_type: "file_id";
      readonly value: string;
      readonly media_type?: string;
    }
  | {
      readonly type: "reference";
      readonly provider: "google";
      readonly reference_type: "file_uri";
      readonly value: string;
      readonly media_type: string;
    };
export interface AudioBlock {
  readonly type: "audio";
  readonly source: AudioSource;
  readonly native?: readonly NativeAnnotation[];
}
export interface ToolUseBlock {
  readonly type: "tool_use";
  readonly id: string;
  readonly name: string;
  readonly input: JsonText;
  readonly signature?: string;
  readonly native?: readonly NativeAnnotation[];
}
export interface CustomToolUseBlock {
  readonly type: "custom_tool_use";
  readonly id: string;
  readonly name: string;
  readonly input: string;
  readonly native?: readonly NativeAnnotation[];
}
export type CustomToolResultOutput =
  | string
  | readonly (TextBlock | ImageBlock | AudioBlock)[];
export type ToolResultStatus = "running" | "completed" | "failed";
export interface CustomToolResultBlock {
  readonly type: "custom_tool_result";
  readonly tool_use_id: string;
  readonly output: CustomToolResultOutput;
  readonly status?: ToolResultStatus;
  readonly native?: readonly NativeAnnotation[];
}
export interface ToolResultBlock {
  readonly type: "tool_result";
  readonly tool_use_id: string;
  readonly content: readonly Block[];
  readonly is_error?: boolean;
  readonly status?: ToolResultStatus;
  readonly native?: readonly NativeAnnotation[];
}

export interface ApplyPatchCreateFileOperation {
  readonly type: "create_file";
  readonly path: string;
  readonly diff: string;
}
export interface ApplyPatchDeleteFileOperation {
  readonly type: "delete_file";
  readonly path: string;
}
export interface ApplyPatchUpdateFileOperation {
  readonly type: "update_file";
  readonly path: string;
  readonly diff: string;
}
export type ApplyPatchOperation =
  | ApplyPatchCreateFileOperation
  | ApplyPatchDeleteFileOperation
  | ApplyPatchUpdateFileOperation;

export interface ApplyPatchToolUseBlock {
  readonly type: "apply_patch_tool_use";
  readonly id: string;
  readonly status: "in_progress" | "completed";
  readonly operation: ApplyPatchOperation;
  readonly native?: readonly NativeAnnotation[];
}
export interface ApplyPatchToolResultBlock {
  readonly type: "apply_patch_tool_result";
  readonly tool_use_id: string;
  readonly status: "completed" | "failed";
  readonly output?: string;
  readonly native?: readonly NativeAnnotation[];
}
export interface WebSearchCallBlock {
  readonly type: "web_search_call";
  readonly id: string;
  readonly status: string;
  readonly action: JsonObject;
  readonly extra?: JsonObject;
}

export interface RefusalBlock {
  readonly type: "refusal";
  readonly refusal: string;
  readonly category?: string;
  readonly phase?: MessagePhase;
  readonly native?: readonly NativeAnnotation[];
}

export interface ToolReferenceBlock {
  readonly type: "tool_reference";
  readonly tool_name: string;
  readonly native?: readonly NativeAnnotation[];
}

export interface ServerToolUseBlock {
  readonly type: "server_tool_use";
  readonly id: string;
  readonly name: "web_search";
  /** Canonical compact JSON object text (spec/12 N-AN-23). */
  readonly input: string;
  /** Canonical compact JSON object text. */
  readonly caller?: string;
  readonly native?: readonly NativeAnnotation[];
}
export interface WebSearchToolResultBlock {
  readonly type: "web_search_tool_result";
  readonly tool_use_id: string;
  /** Canonical compact JSON array or error object text; opaque. */
  readonly content: string;
  /** Canonical compact JSON object text. */
  readonly caller?: string;
  readonly native?: readonly NativeAnnotation[];
}
export interface CompactionItemBlock {
  readonly type: "compaction_item";
  readonly encrypted_content: string;
  readonly id?: string;
  readonly created_by?: string;
}

export interface CompactionItem {
  readonly encrypted_content: string;
  readonly id?: string;
  readonly created_by?: string;
  readonly after_message: number;
}

export interface CompactionBlock {
  readonly type: "compaction";
  readonly content?: string | null;
  readonly encrypted_content?: string;
  readonly signature?: string;
  readonly tool_changes?: readonly ToolChange[];
  readonly native?: readonly NativeAnnotation[];
  readonly extra?: JsonObject;
}

export type Block =
  | TextBlock
  | ThinkingBlock
  | RedactedThinkingBlock
  | EncryptedContentBlock
  | ToolReferenceBlock
  | CompactionBlock
  | ImageBlock
  | DocumentBlock
  | AudioBlock
  | ToolUseBlock
  | ToolResultBlock
  | CustomToolUseBlock
  | CustomToolResultBlock
  | ApplyPatchToolUseBlock
  | ApplyPatchToolResultBlock
  | WebSearchCallBlock
  | RefusalBlock
  | CompactionItemBlock
  | ServerToolUseBlock
  | WebSearchToolResultBlock;
export interface TextDelta {
  readonly type: "text_delta";
  readonly text: string;
}
export interface ThinkingDelta {
  readonly type: "thinking_delta";
  readonly text: string;
}
export interface SignatureDelta {
  readonly type: "signature_delta";
  readonly signature: string;
}
export interface InputJsonDelta {
  readonly type: "input_json_delta";
  readonly partial_json: JsonText;
}
export interface CustomToolInputDelta {
  readonly type: "custom_tool_input_delta";
  readonly text: string;
}
export interface CitationDelta {
  readonly type: "citation_delta";
  readonly citation: TextCitation;
}
export type Delta =
  | TextDelta
  | ThinkingDelta
  | SignatureDelta
  | InputJsonDelta
  | CustomToolInputDelta
  | CitationDelta;
export interface MessageStart {
  readonly type: "message_start";
  readonly id: string;
  readonly model: string;
}
export interface ContentBlockStart {
  readonly type: "content_block_start";
  readonly index: number;
  readonly block: Block;
}
export interface ContentBlockDelta {
  readonly type: "content_block_delta";
  readonly index: number;
  readonly delta: Delta;
}
export interface ContentBlockStop {
  readonly type: "content_block_stop";
  readonly index: number;
}
export interface MessageDelta {
  readonly type: "message_delta";
  readonly stop_reason: StopReason;
  readonly stop_sequence?: string;
  readonly usage: Usage;
  /** Optional opaque Anthropic resumption token (spec/12 N-AN-25, since 4.6.0). */
  readonly resumption?: Resumption;
  /** Non-document companion carried only by an explicit streaming entry; the
   * IR codec never serializes it (spec/01 §5.1). */
  readonly terminal?: Terminal;
  /** Non-document web citation companion carried only by an explicit streaming
   * entry; the IR codec never serializes it (spec/01 §4.3). */
  readonly citations?: readonly WebCitation[];
}
export interface MessageDone {
  readonly type: "message_done";
}
export type Event =
  | MessageStart
  | ContentBlockStart
  | ContentBlockDelta
  | ContentBlockStop
  | MessageDelta
  | MessageDone;
export interface EventStream {
  readonly events: readonly Event[];
}
export interface Message {
  readonly role: "user" | "assistant";
  readonly content: readonly Block[];
}
export type CustomToolFormat =
  | { readonly type: "text" }
  | {
      readonly type: "grammar";
      readonly syntax: "lark" | "regex";
      readonly definition: string;
    };
export type Tool =
  | {
      readonly type?: "function";
      readonly name: string;
      readonly description?: string;
      readonly input_schema: JsonObject;
      readonly strict?: boolean;
      readonly format?: never;
      readonly native?: readonly NativeAnnotation[];
      readonly source?: never;
      readonly definition?: never;
    }
  | {
      readonly type: "custom";
      readonly name: string;
      readonly description?: string;
      readonly input_schema?: never;
      readonly strict?: never;
      readonly format?: CustomToolFormat;
      readonly native?: readonly NativeAnnotation[];
      readonly source?: never;
      readonly definition?: never;
    }
  | {
      readonly type: "apply_patch";
      readonly name?: never;
      readonly description?: never;
      readonly input_schema?: never;
      readonly strict?: never;
      readonly format?: never;
      readonly native?: readonly NativeAnnotation[];
      readonly source?: never;
      readonly definition?: never;
    }
  | {
      readonly type: "native";
      readonly name: string;
      readonly source: string;
      readonly definition: string;
      readonly description?: never;
      readonly input_schema?: never;
      readonly strict?: never;
      readonly format?: never;
      readonly native?: never;
    };
export type ToolChoice =
  | {
      readonly mode: "auto" | "any" | "none";
      readonly disable_parallel?: boolean;
    }
  | {
      readonly mode: "tool";
      readonly name: string;
      readonly tool_type?: "function" | "custom" | "native";
      readonly disable_parallel?: boolean;
    }
  | {
      readonly mode: "tool";
      readonly tool_type: "apply_patch";
      readonly name?: never;
      readonly disable_parallel?: boolean;
    };
export interface ResponseFormatText {
  readonly type: "text";
}
export interface ResponseFormatJsonObject {
  readonly type: "json_object";
}
export interface ResponseFormatJsonSchema {
  readonly type: "json_schema";
  readonly name?: string;
  readonly description?: string;
  readonly schema: JsonObject;
  readonly strict?: boolean;
}
export type ResponseFormat =
  | ResponseFormatText
  | ResponseFormatJsonObject
  | ResponseFormatJsonSchema;
export interface Params {
  readonly temperature?: number;
  readonly top_p?: number;
  readonly max_tokens?: bigint;
  readonly stop_sequences?: readonly string[];
  readonly reasoning_effort?: ReasoningEffort;
  readonly verbosity?: "low" | "medium" | "high";
  readonly response_format?: ResponseFormat;
  readonly logprobs?: boolean;
  readonly top_logprobs?: bigint;
}
export interface ToolChangeGroup {
  readonly message_index: number;
  readonly content_index: number;
  readonly id?: string;
  readonly parts: readonly ToolChangePart[];
  readonly extra?: JsonObject;
}
export type ToolChangePart =
  | {
      readonly type: "text";
      readonly text: string;
      readonly native?: readonly NativeAnnotation[];
    }
  | { readonly type: "tool_change"; readonly change: ToolChange };
export interface ToolChange {
  readonly op: "add" | "remove";
  readonly tool?: Tool;
  readonly ref?: {
    readonly type:
      | "tool_reference"
      | "mcp_tool_reference"
      | "mcp_toolset_reference";
    readonly name?: string;
    readonly server_name?: string;
    readonly extra?: JsonObject;
  };
  readonly native?: readonly NativeAnnotation[];
  readonly extra?: JsonObject;
  readonly tool_extra?: JsonObject;
  readonly definition_extra?: JsonObject;
}
export interface Request {
  readonly model: string;
  readonly system?: readonly TextBlock[];
  readonly messages: readonly Message[];
  readonly tools?: readonly Tool[];
  readonly tool_choice?: ToolChoice;
  readonly params?: Params;
  readonly metadata?: Readonly<Record<string, string>>;
  readonly native?: readonly NativeAnnotation[];
  readonly tool_change_groups?: readonly ToolChangeGroup[];
  readonly compaction_items?: readonly CompactionItem[];
}
export interface Response {
  readonly id: string;
  readonly model: string;
  readonly content: readonly Block[];
  readonly stop_reason: StopReason;
  readonly stop_sequence?: string;
  readonly usage: Usage;
  readonly resumption?: Resumption;
}

/** Opaque Anthropic Messages resumption token (spec/12 N-AN-25, since 4.6.0).
 * Token presence is preserved: an empty-string token is present. */
export interface Resumption {
  readonly type: string;
  readonly token?: string;
}
