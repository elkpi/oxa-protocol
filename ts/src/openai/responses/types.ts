import type { JsonNumber } from "../../json/index.js";

export interface ResponsesUsage {
  readonly input_tokens: bigint | JsonNumber;
  readonly output_tokens: bigint | JsonNumber;
  readonly total_tokens: bigint | JsonNumber;
  /** The protocol's spelling (spec/11 §4). */
  readonly input_tokens_details?: {
    readonly cached_tokens: bigint | JsonNumber;
    readonly cache_write_tokens?: bigint | JsonNumber;
    readonly cache_write_tokens_details?: {
      readonly ttl_30m_tokens?: bigint | JsonNumber;
      readonly ttl_12h_tokens?: bigint | JsonNumber;
    };
  };
  /** The earlier spelling this mapping once used; still decoded. */
  readonly input_token_details?: {
    readonly cached_tokens: bigint | JsonNumber;
    readonly cache_write_tokens?: bigint | JsonNumber;
    readonly cache_write_tokens_details?: {
      readonly ttl_30m_tokens?: bigint | JsonNumber;
      readonly ttl_12h_tokens?: bigint | JsonNumber;
    };
  };
  readonly output_tokens_details?: {
    readonly reasoning_tokens: bigint | JsonNumber;
  };
  readonly output_token_details?: {
    readonly reasoning_tokens: bigint | JsonNumber;
  };
}

export interface ResponsesOutputTextPart {
  readonly type: "output_text";
  readonly text: string;
  readonly annotations?: readonly unknown[];
}
export interface ResponsesSummaryTextPart {
  readonly type: "summary_text";
  readonly text: string;
  readonly annotations?: readonly unknown[];
}
export interface ResponsesReasoningTextPart {
  readonly type: "reasoning_text";
  readonly text: string;
}
export interface ResponsesInputTextPart {
  readonly type: "input_text";
  readonly text: string;
}
export interface ResponsesInputImagePart {
  readonly type: "input_image";
  readonly image_url: string | { readonly url?: string };
  readonly detail?: string;
}

/** An opaque content part unsupported by the current Responses profile. */
export interface ResponsesUnknownContentPart {
  readonly type: "output_image";
  readonly [field: string]: unknown;
}

export type ResponsesOutputContentPart =
  | ResponsesOutputTextPart
  | ResponsesSummaryTextPart
  | ResponsesReasoningTextPart
  | ResponsesInputTextPart
  | ResponsesInputImagePart
  | ResponsesUnknownContentPart;

export interface ApplyPatchOperationWire {
  readonly type: string;
  readonly path: string;
  readonly diff?: string;
}

export interface ResponsesOutputItem {
  readonly type: string;
  readonly id?: string;
  readonly status?: string;
  readonly role?: string;
  readonly phase?: string | null;
  readonly content?: readonly ResponsesOutputContentPart[];
  /** Summary text parts for reasoning output items (N-R-13). */
  readonly summary?: readonly ResponsesOutputContentPart[];
  /** Opaque provider integrity token; `null` is absent (N-R-13). */
  readonly encrypted_content?: string | null;
  readonly created_by?: string;
  readonly call_id?: string;
  readonly name?: string;
  readonly namespace?: string;
  /** Opaque JSON text for function_call items. */
  readonly arguments?: string;
  readonly output?: string | readonly ResponsesOutputContentPart[];
  readonly input?: string;
  readonly format?: Readonly<Record<string, unknown>>;
  readonly operation?: ApplyPatchOperationWire;
}

export interface ResponsesResponse {
  readonly id: string;
  readonly object: string;
  readonly status: string;
  readonly model: string;
  readonly output: readonly ResponsesOutputItem[];
  readonly usage?: ResponsesUsage;
  readonly incomplete_details?: { readonly reason?: string };
  readonly error?: { readonly code?: string; readonly message?: string } | null;
}

/** A typed Responses streaming event envelope. */
export interface ResponsesStreamEvent {
  readonly type: string;
  readonly response?: ResponsesResponse;
  readonly item_id?: string;
  readonly output_index?: number;
  readonly content_index?: number;
  readonly item?: ResponsesOutputItem;
  readonly part?: ResponsesOutputContentPart;
  readonly delta?: string;
  readonly text?: string;
  readonly call_id?: string;
  readonly name?: string;
  readonly namespace?: string;
  /** Opaque JSON text used only by arguments.done. */
  readonly arguments?: string;
  readonly input?: string;
  readonly sequence_number?: number;
}
