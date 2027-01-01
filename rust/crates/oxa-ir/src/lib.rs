//! oxa-ir: the face-neutral intermediate representation defined by
//! spec/01-intermediate-representation.md. Types mirror the Go reference
//! field-for-field; JSON property names are pinned explicitly; tool inputs
//! and argument fragments are opaque raw JSON text (INV-1).
//!
//! This crate is the Rust side of the IR contract version pinned by
//! `spec/schema/ir.schema.json`; behavior is locked by the shared
//! `vectors/` golden set, not by this crate alone.

mod checker;
mod citation;
mod codec;
mod event;
mod loss;
mod native;
mod raw_schema;
mod request;
mod response;
mod schema_dialect;
mod signature;
mod standard_fields;
mod terminal;
mod tool_change;
pub use tool_change::validate_tool_availability;
mod web_search;
pub use web_search::{inspect_web_search_call, validate_web_search_extra};

pub use checker::{Violation, validate_event_stream, validate_event_stream_for_encoder};
pub use citation::{WebCitation, validate_web_citation, validate_web_citations};
pub use codec::{Error, SPEC_VERSION, from_json, to_json};
pub use event::{Delta, Event, EventStream};
pub use loss::{Loss, LossReason};
pub use native::{
    CACHE_CONTROL_LOSS_DETAIL, DEFER_LOADING_LOSS_DETAIL, DOCUMENT_CITATIONS_LOSS_DETAIL,
    DOCUMENT_CONTEXT_LOSS_DETAIL, DOCUMENT_TITLE_LOSS_DETAIL, EAGER_INPUT_STREAMING_LOSS_DETAIL,
    INCOMPLETE_CONTENT_LOSS_DETAIL, LossFingerprint, NATIVE_KIND_CACHE_CONTROL,
    NATIVE_KIND_CONTAINER, NATIVE_KIND_CONTEXT_MANAGEMENT, NATIVE_KIND_DEFER_LOADING,
    NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE, NATIVE_KIND_DOCUMENT_CITATIONS,
    NATIVE_KIND_DOCUMENT_CONTEXT, NATIVE_KIND_DOCUMENT_TITLE, NATIVE_KIND_EAGER_INPUT_STREAMING,
    NATIVE_KIND_MAX_COMPLETION_TOKENS, NATIVE_KIND_OUTPUT_EFFORT,
    NATIVE_KIND_PROMPT_CACHE_BREAKPOINT, NATIVE_KIND_PROMPT_CACHE_KEY,
    NATIVE_KIND_PROMPT_CACHE_OPTIONS, NATIVE_KIND_RESUMPTION, NATIVE_KIND_STORE,
    NATIVE_KIND_STREAM, NATIVE_KIND_STREAM_OPTIONS, NATIVE_KIND_THINKING_BUDGET,
    NATIVE_KIND_THINKING_DISPLAY, NATIVE_KIND_THINKING_MODE, NATIVE_KIND_TOP_K,
    NATIVE_SOURCE_ANTHROPIC, NATIVE_SOURCE_OPENAI, PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL,
    PROMPT_CACHE_KEY_LOSS_DETAIL, PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
    RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL, RESUMPTION_DECODE_LOSS_DETAIL,
    RESUMPTION_LOSS_DETAIL, RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL, STREAM_OPTIONS_LOSS_DETAIL,
    audio_native_omission_losses, breakpoint_translation_losses, fingerprint_losses,
    omitted_native_request_losses, openai_breakpoint_wire, validate_native_request,
};
pub use raw_schema::{
    ToolSchemaSplice, WirePath, insert_schema_raw, insert_schema_raw_wire, raw_json_at,
    raw_json_at_wire, reject_duplicate_keys, request_from_json, request_to_json,
    splice_named_tool_schemas, splice_schema_spans_at,
};
pub use request::{
    ApplyPatchCallStatus, ApplyPatchOperation, ApplyPatchResultStatus, AudioSource, Block,
    COMPACTION_ITEM_LOSS_DETAIL, CompactionItem, CustomToolFormat, CustomToolOutput,
    ENCRYPTED_CONTENT_LOSS_DETAIL, Message, NativeAnnotation, NativeOmission, NativeProjection,
    Params, ReasoningEffort, Request, ResponseFormat, Role, SystemBlock, TextCitation, Tool,
    ToolChange, ToolChangeGroup, ToolChangeOp, ToolChangePart, ToolChangeRef, ToolChoice,
    ToolChoiceMode, ToolType, WEB_SEARCH_HISTORY_LOSS_DETAIL,
};
pub use response::{
    CacheWriteTokensDetails, InputTokensDetails, OutputTokensDetails, Response, Resumption,
    StopReason, Usage,
};
pub use schema_dialect::{
    ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL, SCHEMA_DIALECT_GEMINI_JSON_SCHEMA,
    SCHEMA_DIALECT_GEMINI_SCHEMA, SCHEMA_DIALECT_JSON_SCHEMA, SCHEMA_HOST_ANTHROPIC,
    SCHEMA_HOST_OPENAI_STRICT, SCHEMA_TARGET_GEMINI, SCHEMA_TARGET_JSON_SCHEMA, SchemaIssue,
    SchemaPlan, SchemaSite, StrictOptions, StrictRequestPlan, plan_schema, plan_schema_hosted,
    plan_strict_request, request_schema_sites, response_schema_dialect, schema_loss,
    schema_source_matches_value, tool_schema_dialect, validate_schema_fallback_name,
    verify_schema_source,
};
pub use signature::{
    SignatureBinding, SignatureCollector, SignatureGate, SignatureOptions, SignatureOrigin,
    SignatureRef, SignatureSubject, SignatureTarget, bind_signature, block_signature,
    call_fingerprint, encode_strict_request_with_signatures, has_running_tool_results,
    request_signature_ref, response_signature_bindings, response_signature_ref,
    signature_fingerprint, signature_subject, validate_async_tool_pairing,
    validate_custom_conversation, validate_tool_pairs,
};
pub use signature::{
    TOOL_RESULT_STATUS_COMPLETED, TOOL_RESULT_STATUS_FAILED, TOOL_RESULT_STATUS_RUNNING,
};
pub use standard_fields::{
    MESSAGE_PHASE_COMMENTARY, MESSAGE_PHASE_FINAL_ANSWER, THINKING_KIND_REASONING_TEXT,
    THINKING_KIND_SUMMARY, cache_write_details_omissions, cache_write_usage_omissions,
    phase_omissions, thinking_kind_omissions, valid_message_phase, valid_thinking_kind,
    validate_block_standard_fields, validate_input_tokens_details, validate_usage,
};
pub use terminal::{
    Terminal, TerminalCategory, ToolCallPresence, classify_tool_calls, terminal_not_encodable_loss,
    validate_terminal,
};
