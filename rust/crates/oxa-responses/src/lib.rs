//! The OpenAI Responses face of the oxa conversion library.
//!
//! Wire types remain separate from IR types, and this face depends only on
//! `oxa-ir` and `oxa-modelmap`, never another face crate.

mod audit;
pub mod codex;
mod config;
mod rawjson;
pub use rawjson::{decode_request_json, decode_response_json, decode_response_json_with_terminal};
mod decode;
mod encode;
mod error;
mod normalize;
mod standard_fields;
mod streamin;
mod streamout;
mod types;

pub use config::Config;
pub use decode::{decode_request, decode_response, decode_response_with_terminal};
pub use encode::{
    encode_request, encode_request_json_strict_schema, encode_request_strict_schema,
    encode_response, encode_response_with_citations, encode_response_with_terminal,
};
pub use error::Error;
pub use streamin::StreamDecoder;
pub use streamout::StreamEncoder;
pub use types::{
    AudioInputWire, CacheWriteTokensDetailsWire, ContentPart, ContentValue, ERROR_CODE_REFUSAL,
    EVENT_TYPE_RESPONSE_COMPLETED, EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED,
    EVENT_TYPE_RESPONSE_CONTENT_PART_DONE, EVENT_TYPE_RESPONSE_CREATED, EVENT_TYPE_RESPONSE_FAILED,
    EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA, EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE,
    EVENT_TYPE_RESPONSE_INCOMPLETE, EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED,
    EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE, EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE, EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA,
    EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE, ErrorWire, INCOMPLETE_REASON_MAX_OUTPUT_TOKENS,
    ITEM_TYPE_FUNCTION_CALL, ITEM_TYPE_FUNCTION_CALL_OUTPUT, ITEM_TYPE_MESSAGE, IncompleteWire,
    Input, InputItem, InputTokenDetailsWire, MESSAGE_PHASE_COMMENTARY, MESSAGE_PHASE_FINAL_ANSWER,
    OBJECT_RESPONSE, OutputItem, OutputPart, OutputTokenDetailsWire, OutputValue,
    PART_TYPE_INPUT_IMAGE, PART_TYPE_INPUT_TEXT, PART_TYPE_OUTPUT_TEXT, PART_TYPE_REASONING_TEXT,
    PART_TYPE_SUMMARY_TEXT, ROLE_ASSISTANT, ROLE_DEVELOPER, ROLE_SYSTEM, ROLE_USER, Request,
    Response, STATUS_COMPLETED, STATUS_FAILED, STATUS_IN_PROGRESS, STATUS_INCOMPLETE, StreamEvent,
    TOOL_CHOICE_AUTO, TOOL_CHOICE_NONE, TOOL_CHOICE_REQUIRED, TOOL_TYPE_FUNCTION, TextParams,
    ToolDef, UsageWire,
};
