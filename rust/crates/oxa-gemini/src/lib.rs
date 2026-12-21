//! Google Gemini face of the oxa conversion library (spec/18): native
//! `generateContent` requests, responses, and stream chunks converted to and
//! from the IR. Wire types are strictly separate from IR types; this crate
//! imports `oxa-ir`, `oxa-modelmap`, and the standard library plus serde
//! only, never another face.

pub mod interactions;

mod citations;
mod config;
mod decode;
mod encode;
mod error;
mod streamin;
mod streamout;
mod types;
mod usage;

pub use config::Config;
pub use decode::{
    decode_request, decode_request_json, decode_response, decode_response_json,
    decode_response_json_with_citations, decode_response_json_with_signature_bindings,
    decode_response_with_citations, decode_response_with_signature_bindings,
};
pub use encode::{
    encode_request, encode_request_json, encode_request_json_strict_schema,
    encode_request_json_strict_schema_with_signatures, encode_request_json_with_signatures,
    encode_request_strict_schema, encode_request_strict_schema_with_signatures, encode_response,
    encode_response_json, encode_response_with_terminal,
};
pub use error::Error;
pub use streamin::StreamDecoder;
pub use streamout::StreamEncoder;
pub use types::{
    Blob, Candidate, Content, FileData, FunctionCall, FunctionCallingConfig, FunctionDeclaration,
    FunctionResponse, GenerationConfig, Part, PromptFeedback, Request, Response, ThinkingConfig,
    Tool, ToolConfig, UsageMetadata,
};
