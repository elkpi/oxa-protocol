//! Chat Completions wire types for the supported non-streaming subset. JSON
//! property names are pinned with explicit `serde(rename)`; presence-only
//! loss fields are `Option<Value>` so their presence can be detected without
//! interpreting them (spec/02 §4).

use serde::ser::{SerializeMap, Serializer};
use serde::{Deserialize, Serialize};
use serde_json::Value;

pub const ROLE_SYSTEM: &str = "system";
pub const ROLE_USER: &str = "user";
pub const ROLE_ASSISTANT: &str = "assistant";
pub const ROLE_TOOL: &str = "tool";

pub const TOOL_TYPE_FUNCTION: &str = "function";
pub const TOOL_TYPE_CUSTOM: &str = "custom";
/// Marker a non-string streamed tool `type` is rewritten to so the typed
/// decode succeeds and the decoder reports one unsupported unit
/// (spec/20 N-S-10).
pub const INVALID_STREAM_TOOL_TYPE: &str = "__oxa_invalid_tool_type__";

pub const CONTENT_PART_TYPE_TEXT: &str = "text";
pub const CONTENT_PART_TYPE_IMAGE_URL: &str = "image_url";
pub const CONTENT_PART_TYPE_FILE: &str = "file";

pub const TOOL_CHOICE_AUTO: &str = "auto";
pub const TOOL_CHOICE_NONE: &str = "none";
pub const TOOL_CHOICE_REQUIRED: &str = "required";

pub const FINISH_REASON_STOP: &str = "stop";
pub const FINISH_REASON_LENGTH: &str = "length";
pub const FINISH_REASON_CONTENT_FILTER: &str = "content_filter";
pub const FINISH_REASON_TOOL_CALLS: &str = "tool_calls";

pub const OBJECT_CHAT_COMPLETION: &str = "chat.completion";
pub const OBJECT_CHAT_COMPLETION_CHUNK: &str = "chat.completion.chunk";

fn deserialize_optional_value<'de, D>(deserializer: D) -> Result<Option<Value>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    Value::deserialize(deserializer).map(Some)
}

/// The Chat Completions wire request for the supported non-streaming subset.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Request {
    #[serde(rename = "model")]
    pub model: String,
    #[serde(rename = "messages")]
    pub messages: Vec<Message>,
    #[serde(rename = "temperature", skip_serializing_if = "Option::is_none")]
    pub temperature: Option<f64>,
    #[serde(rename = "top_p", skip_serializing_if = "Option::is_none")]
    pub top_p: Option<f64>,
    #[serde(rename = "max_tokens", skip_serializing_if = "Option::is_none")]
    pub max_tokens: Option<i64>,
    #[serde(
        rename = "max_completion_tokens",
        skip_serializing_if = "Option::is_none"
    )]
    pub max_completion_tokens: Option<i64>,
    #[serde(rename = "store", skip_serializing_if = "Option::is_none")]
    pub store: Option<Value>,
    #[serde(rename = "stream", skip_serializing_if = "Option::is_none")]
    pub stream: Option<Value>,
    #[serde(rename = "stream_options", skip_serializing_if = "Option::is_none")]
    pub stream_options: Option<Value>,
    #[serde(rename = "stop", skip_serializing_if = "Option::is_none")]
    pub stop: Option<Vec<String>>,
    #[serde(rename = "reasoning_effort", skip_serializing_if = "Option::is_none")]
    pub reasoning_effort: Option<String>,
    #[serde(rename = "verbosity", skip_serializing_if = "Option::is_none")]
    pub verbosity: Option<String>,
    #[serde(rename = "tools", skip_serializing_if = "Option::is_none")]
    pub tools: Option<Vec<ToolWire>>,
    /// auto | none | required | a named-function object; kept raw so the
    /// decode side can mirror the documented loss behavior for unsupported
    /// forms.
    #[serde(rename = "tool_choice", skip_serializing_if = "Option::is_none")]
    pub tool_choice: Option<Value>,

    // The remaining fields have no IR equivalent in v1; their presence is
    // dropped with an unmapped-field loss (N-CC-9, spec/02 §4).
    #[serde(
        rename = "parallel_tool_calls",
        default,
        deserialize_with = "deserialize_optional_value",
        skip_serializing_if = "Option::is_none"
    )]
    pub parallel_tool_calls: Option<Value>,
    #[serde(
        rename = "prompt_cache_key",
        default,
        deserialize_with = "deserialize_optional_value",
        skip_serializing_if = "Option::is_none"
    )]
    pub prompt_cache_key: Option<Value>,
    #[serde(
        rename = "prompt_cache_options",
        default,
        deserialize_with = "deserialize_optional_value",
        skip_serializing_if = "Option::is_none"
    )]
    pub prompt_cache_options: Option<Value>,
    #[serde(rename = "functions", skip_serializing_if = "Option::is_none")]
    pub functions: Option<Value>,
    #[serde(rename = "function_call", skip_serializing_if = "Option::is_none")]
    pub function_call: Option<Value>,
    #[serde(rename = "response_format", skip_serializing_if = "Option::is_none")]
    pub response_format: Option<Value>,
    #[serde(rename = "logprobs", skip_serializing_if = "Option::is_none")]
    pub logprobs: Option<Value>,
    #[serde(rename = "top_logprobs", skip_serializing_if = "Option::is_none")]
    pub top_logprobs: Option<Value>,
    #[serde(rename = "metadata", skip_serializing_if = "Option::is_none")]
    pub metadata: Option<Value>,
}

/// One element of a wire tools array. The supported tool variant is
/// type:function.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct ToolWire {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "function", skip_serializing_if = "Option::is_none")]
    pub function: Option<FunctionWire>,
    #[serde(rename = "custom", skip_serializing_if = "Option::is_none")]
    pub custom: Option<CustomToolWire>,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct CustomToolWire {
    #[serde(rename = "name")]
    pub name: String,
    #[serde(rename = "description", skip_serializing_if = "Option::is_none")]
    pub description: Option<String>,
    #[serde(rename = "format", skip_serializing_if = "Option::is_none")]
    pub format: Option<CustomFormatWire>,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct CustomFormatWire {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "syntax", skip_serializing_if = "Option::is_none")]
    pub syntax: Option<String>,
    #[serde(rename = "definition", skip_serializing_if = "Option::is_none")]
    pub definition: Option<String>,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct CustomCallWire {
    #[serde(rename = "name", skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
    #[serde(rename = "input", skip_serializing_if = "Option::is_none")]
    pub input: Option<String>,
}

/// A Chat Completions function definition or call payload. `parameters` is a
/// JSON-Schema-shaped object carried verbatim; `arguments` is raw JSON text
/// held as a plain string and copied into the IR without parsing (INV-1).
#[derive(Clone, Debug, Default, PartialEq, Deserialize)]
#[serde(default)]
pub struct FunctionWire {
    #[serde(rename = "name")]
    pub name: String,
    #[serde(rename = "description", skip_serializing_if = "String::is_empty")]
    pub description: String,
    #[serde(rename = "parameters", skip_serializing_if = "Option::is_none")]
    pub parameters: Option<Value>,
    /// Schema text written instead of `parameters` when it still matches, so a
    /// strict encode keeps member order and number tokens (N-SC-13).
    #[serde(skip)]
    pub parameters_raw: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strict: Option<bool>,
    #[serde(rename = "arguments", skip_serializing_if = "String::is_empty")]
    pub arguments: String,
}

impl Serialize for FunctionWire {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        let mut len = 1;
        if !self.description.is_empty() {
            len += 1;
        }
        if self.parameters.is_some() {
            len += 1;
        }
        if self.strict.is_some() {
            len += 1;
        }
        if !self.arguments.is_empty() {
            len += 1;
        }
        let mut map = serializer.serialize_map(Some(len))?;
        map.serialize_entry("name", &self.name)?;
        if !self.description.is_empty() {
            map.serialize_entry("description", &self.description)?;
        }
        if let Some(parameters) = &self.parameters {
            if let Some(raw) = self
                .parameters_raw
                .as_ref()
                .filter(|raw| oxa_ir::schema_text_matches(raw, parameters))
            {
                let text = serde_json::value::RawValue::from_string(raw.clone())
                    .map_err(serde::ser::Error::custom)?;
                map.serialize_entry("parameters", &text)?;
            } else {
                map.serialize_entry("parameters", parameters)?;
            }
        }
        if let Some(strict) = self.strict {
            map.serialize_entry("strict", &strict)?;
        }
        if !self.arguments.is_empty() {
            map.serialize_entry("arguments", &self.arguments)?;
        }
        map.end()
    }
}

/// A wire message. `content` is a string or an array of content parts;
/// `tool_calls` is populated on assistant messages, `tool_call_id` on
/// role:"tool" result messages.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Message {
    #[serde(rename = "role")]
    pub role: String,
    #[serde(rename = "content", skip_serializing_if = "Option::is_none")]
    pub content: Option<ContentValue>,
    #[serde(rename = "refusal", skip_serializing_if = "Option::is_none")]
    pub refusal: Option<String>,
    #[serde(rename = "reasoning_content", skip_serializing_if = "Option::is_none")]
    pub reasoning_content: Option<String>,
    #[serde(rename = "tool_calls", skip_serializing_if = "Option::is_none")]
    pub tool_calls: Option<Vec<ToolCall>>,
    #[serde(rename = "tool_call_id", skip_serializing_if = "String::is_empty")]
    pub tool_call_id: String,
    #[serde(rename = "function_call", skip_serializing_if = "Option::is_none")]
    pub function_call: Option<Value>,
}

/// An assistant function invocation. `arguments` is opaque raw JSON text
/// (INV-1); it is never parsed on any conversion path.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct ToolCall {
    #[serde(rename = "id")]
    pub id: String,
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "function", skip_serializing_if = "Option::is_none")]
    pub function: Option<FunctionWire>,
    #[serde(rename = "custom", skip_serializing_if = "Option::is_none")]
    pub custom: Option<CustomCallWire>,
    // Opaque vendor extension kept as a Value so any malformed shape decodes
    // without error; the decoder interprets only google.thought_signature
    // (spec/10 N-CC-18). deserialize_with distinguishes a present null from an
    // absent field so a null extra_content is reported, not silently dropped.
    #[serde(
        rename = "extra_content",
        default,
        deserialize_with = "deserialize_optional_value",
        skip_serializing_if = "Option::is_none"
    )]
    pub extra_content: Option<Value>,
}

/// One element of a parts-array message content.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct ContentPart {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "text", skip_serializing_if = "String::is_empty")]
    pub text: String,
    #[serde(rename = "image_url", skip_serializing_if = "Option::is_none")]
    pub image_url: Option<ImageURLWire>,
    #[serde(rename = "file", skip_serializing_if = "Option::is_none")]
    pub file: Option<FileWire>,
    #[serde(rename = "input_audio", skip_serializing_if = "Option::is_none")]
    pub input_audio: Option<InputAudioWire>,
    #[serde(
        rename = "prompt_cache_breakpoint",
        default,
        deserialize_with = "deserialize_optional_value",
        skip_serializing_if = "Option::is_none"
    )]
    pub prompt_cache_breakpoint: Option<Value>,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct InputAudioWire {
    #[serde(rename = "data")]
    pub data: String,
    #[serde(rename = "format")]
    pub format: String,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct FileWire {
    #[serde(rename = "file_id", skip_serializing_if = "Option::is_none")]
    pub file_id: Option<String>,
    #[serde(rename = "file_data", skip_serializing_if = "Option::is_none")]
    pub file_data: Option<String>,
    #[serde(rename = "filename", skip_serializing_if = "Option::is_none")]
    pub filename: Option<String>,
}

/// Holds the URL of an image_url content part: either an https URL or a
/// data:<image MIME>;base64,<payload> URL in the supported set.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct ImageURLWire {
    #[serde(rename = "url")]
    pub url: String,
}

/// Message content: a plain string or a parts array (N-CC-1).
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
#[serde(untagged)]
pub enum ContentValue {
    Text(String),
    Parts(Vec<ContentPart>),
    Null(()),
}

/// The Chat Completions wire response object.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Response {
    #[serde(rename = "id")]
    pub id: String,
    #[serde(rename = "object")]
    pub object: String,
    #[serde(rename = "created")]
    pub created: i64,
    #[serde(rename = "model")]
    pub model: String,
    #[serde(rename = "choices")]
    pub choices: Vec<Choice>,
    #[serde(rename = "usage")]
    pub usage: Option<UsageWire>,
}

/// One element of a wire response's choices array.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Choice {
    #[serde(rename = "index")]
    pub index: i64,
    #[serde(rename = "message")]
    pub message: Message,
    #[serde(rename = "finish_reason")]
    pub finish_reason: String,
}

/// Prompt-token breakdown from a Chat Completions usage object.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct PromptTokensDetailsWire {
    #[serde(rename = "cached_tokens")]
    pub cached_tokens: i64,
}

/// Completion-token breakdown from a Chat Completions usage object.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct CompletionTokensDetailsWire {
    #[serde(rename = "reasoning_tokens")]
    pub reasoning_tokens: i64,
}

/// The wire usage object. `total_tokens` is derived (prompt + completion) and
/// recomputed on encode, so its absence on the IR side carries no loss
/// (vectors/README.md loss conventions, DERIVED fields).
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct UsageWire {
    #[serde(rename = "prompt_tokens")]
    pub prompt_tokens: i64,
    #[serde(rename = "completion_tokens")]
    pub completion_tokens: i64,
    #[serde(rename = "total_tokens")]
    pub total_tokens: i64,
    #[serde(
        rename = "prompt_tokens_details",
        skip_serializing_if = "Option::is_none"
    )]
    pub prompt_tokens_details: Option<PromptTokensDetailsWire>,
    #[serde(
        rename = "completion_tokens_details",
        skip_serializing_if = "Option::is_none"
    )]
    pub completion_tokens_details: Option<CompletionTokensDetailsWire>,
}

/// One Chat Completions streamed chunk (object "chat.completion.chunk").
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Chunk {
    #[serde(rename = "id")]
    pub id: String,
    #[serde(rename = "object")]
    pub object: String,
    #[serde(rename = "created")]
    pub created: i64,
    #[serde(rename = "model")]
    pub model: String,
    #[serde(rename = "choices")]
    pub choices: Vec<ChoiceDelta>,
    #[serde(rename = "usage", skip_serializing_if = "Option::is_none")]
    pub usage: Option<UsageWire>,
}

/// One element of a wire chunk's choices array.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct ChoiceDelta {
    #[serde(rename = "index")]
    pub index: i64,
    #[serde(rename = "delta")]
    pub delta: DeltaPayload,
    #[serde(rename = "finish_reason")]
    pub finish_reason: Option<String>,
}

/// The incremental delta object of a chunk choice.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct DeltaPayload {
    #[serde(rename = "role", skip_serializing_if = "String::is_empty")]
    pub role: String,
    #[serde(rename = "content", skip_serializing_if = "Option::is_none")]
    pub content: Option<String>,
    #[serde(rename = "reasoning_content", skip_serializing_if = "Option::is_none")]
    pub reasoning_content: Option<String>,
    #[serde(rename = "tool_calls", skip_serializing_if = "Option::is_none")]
    pub tool_calls: Option<Vec<ToolCallDelta>>,
}

/// One incremental Chat Completions tool call.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct ToolCallDelta {
    #[serde(rename = "index")]
    pub index: usize,
    #[serde(rename = "id", skip_serializing_if = "Option::is_none")]
    pub id: Option<String>,
    #[serde(rename = "type", skip_serializing_if = "Option::is_none")]
    pub kind: Option<String>,
    #[serde(rename = "function", skip_serializing_if = "Option::is_none")]
    pub function: Option<FunctionDelta>,
    #[serde(rename = "custom", skip_serializing_if = "Option::is_none")]
    pub custom: Option<CustomCallWire>,
    #[serde(
        rename = "extra_content",
        default,
        deserialize_with = "deserialize_optional_value",
        skip_serializing_if = "Option::is_none"
    )]
    pub extra_content: Option<Value>,
}

/// The incremental function payload of a tool call.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct FunctionDelta {
    #[serde(rename = "name", skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
    #[serde(rename = "arguments", skip_serializing_if = "Option::is_none")]
    pub arguments: Option<String>,
}
