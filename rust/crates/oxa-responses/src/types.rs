//! OpenAI Responses wire types, intentionally distinct from `oxa-ir` types.

use std::collections::BTreeMap;

use serde::{Deserialize, Serialize};
use serde_json::Value;

pub const ROLE_SYSTEM: &str = "system";
pub const ROLE_USER: &str = "user";
pub const ROLE_ASSISTANT: &str = "assistant";
pub const ROLE_DEVELOPER: &str = "developer";

pub const TOOL_TYPE_FUNCTION: &str = "function";
pub const TOOL_TYPE_CUSTOM: &str = "custom";
pub const TOOL_TYPE_APPLY_PATCH: &str = "apply_patch";

pub const TOOL_CHOICE_AUTO: &str = "auto";
pub const TOOL_CHOICE_NONE: &str = "none";
pub const TOOL_CHOICE_REQUIRED: &str = "required";

pub const ITEM_TYPE_MESSAGE: &str = "message";
pub const ITEM_TYPE_FUNCTION_CALL: &str = "function_call";
pub const ITEM_TYPE_FUNCTION_CALL_OUTPUT: &str = "function_call_output";
pub const ITEM_TYPE_CUSTOM_TOOL_CALL: &str = "custom_tool_call";
pub const ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT: &str = "custom_tool_call_output";
pub const ITEM_TYPE_APPLY_PATCH_CALL: &str = "apply_patch_call";
pub const ITEM_TYPE_APPLY_PATCH_CALL_OUTPUT: &str = "apply_patch_call_output";
pub const ITEM_TYPE_REASONING: &str = "reasoning";
pub const ITEM_TYPE_WEB_SEARCH_CALL: &str = "web_search_call";
pub const ITEM_TYPE_COMPACTION: &str = "compaction";

pub const PART_TYPE_INPUT_TEXT: &str = "input_text";
pub const PART_TYPE_OUTPUT_TEXT: &str = "output_text";
pub const PART_TYPE_SUMMARY_TEXT: &str = "summary_text";
pub const PART_TYPE_REASONING_TEXT: &str = "reasoning_text";
pub const PART_TYPE_INPUT_IMAGE: &str = "input_image";
pub const PART_TYPE_INPUT_FILE: &str = "input_file";
pub const PART_TYPE_INPUT_AUDIO: &str = "input_audio";

/// `commentary`, a Responses message-item phase value (spec/11 N-R-13a,
/// since 4.2.0).
pub const MESSAGE_PHASE_COMMENTARY: &str = "commentary";
/// `final_answer`, a Responses message-item phase value (spec/11 N-R-13a,
/// since 4.2.0).
pub const MESSAGE_PHASE_FINAL_ANSWER: &str = "final_answer";

pub const STATUS_IN_PROGRESS: &str = "in_progress";
pub const STATUS_COMPLETED: &str = "completed";
pub const STATUS_INCOMPLETE: &str = "incomplete";
pub const STATUS_FAILED: &str = "failed";

pub const INCOMPLETE_REASON_MAX_OUTPUT_TOKENS: &str = "max_output_tokens";

pub const ERROR_CODE_REFUSAL: &str = "refusal";

pub const OBJECT_RESPONSE: &str = "response";

pub const EVENT_TYPE_RESPONSE_CREATED: &str = "response.created";
pub const EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED: &str = "response.output_item.added";
pub const EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE: &str = "response.output_item.done";
pub const EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED: &str = "response.content_part.added";
pub const EVENT_TYPE_RESPONSE_CONTENT_PART_DONE: &str = "response.content_part.done";
pub const EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA: &str = "response.output_text.delta";
pub const EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE: &str = "response.output_text.done";
pub const EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED: &str =
    "response.reasoning_summary_part.added";
pub const EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE: &str =
    "response.reasoning_summary_part.done";
pub const EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA: &str =
    "response.reasoning_summary_text.delta";
pub const EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE: &str =
    "response.reasoning_summary_text.done";
pub const EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA: &str = "response.reasoning_text.delta";
pub const EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE: &str = "response.reasoning_text.done";
pub const EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA: &str =
    "response.function_call_arguments.delta";
pub const EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE: &str =
    "response.function_call_arguments.done";
pub const EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA: &str =
    "response.custom_tool_call_input.delta";
pub const EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE: &str = "response.custom_tool_call_input.done";
pub const EVENT_TYPE_RESPONSE_COMPLETED: &str = "response.completed";
pub const EVENT_TYPE_RESPONSE_INCOMPLETE: &str = "response.incomplete";
pub const EVENT_TYPE_RESPONSE_FAILED: &str = "response.failed";

fn deserialize_optional_value<'de, D>(deserializer: D) -> Result<Option<Value>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    Value::deserialize(deserializer).map(Some)
}

/// A reasoning `encrypted_content` is `string | null` (spec/11 N-R-13). Null is
/// absent, the same as a missing member; any other non-string is an error.
fn deserialize_nullable_string<'de, D>(deserializer: D) -> Result<String, D::Error>
where
    D: serde::Deserializer<'de>,
{
    Ok(Option::<String>::deserialize(deserializer)?.unwrap_or_default())
}

/// A Responses request.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Request {
    #[serde(rename = "model")]
    pub model: String,
    #[serde(rename = "input", default)]
    pub input: Input,
    #[serde(
        rename = "instructions",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub instructions: Option<String>,
    #[serde(
        rename = "temperature",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub temperature: Option<f64>,
    #[serde(rename = "top_p", default, skip_serializing_if = "Option::is_none")]
    pub top_p: Option<f64>,
    #[serde(
        rename = "max_output_tokens",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub max_output_tokens: Option<i64>,
    #[serde(
        rename = "top_logprobs",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub top_logprobs: Option<i64>,
    #[serde(rename = "store", default, skip_serializing_if = "Option::is_none")]
    pub store: Option<bool>,
    #[serde(rename = "tools", default, skip_serializing_if = "Vec::is_empty")]
    pub tools: Vec<ToolDef>,
    #[serde(
        rename = "tool_choice",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub tool_choice: Option<Value>,
    #[serde(rename = "metadata", default, skip_serializing_if = "Option::is_none")]
    pub metadata: Option<BTreeMap<String, String>>,
    #[serde(rename = "text", default, skip_serializing_if = "Option::is_none")]
    pub text: Option<TextParams>,
    #[serde(rename = "reasoning", default, skip_serializing_if = "Option::is_none")]
    pub reasoning: Option<Value>,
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
    #[serde(
        rename = "context_management",
        default,
        skip_serializing_if = "Vec::is_empty"
    )]
    pub context_management: Vec<Value>,
}

/// Responses accepts a string shorthand or an ordered item array as input.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
#[serde(untagged)]
pub enum Input {
    Text(String),
    Items(Vec<InputItem>),
}

impl Default for Input {
    fn default() -> Self {
        Input::Items(Vec::new())
    }
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct ApplyPatchOperationWire {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "path", default, skip_serializing_if = "Option::is_none")]
    pub path: Option<serde_json::Value>,
    #[serde(rename = "diff", default, skip_serializing_if = "Option::is_none")]
    pub diff: Option<serde_json::Value>,
}

/// One Responses input item.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct InputItem {
    #[serde(rename = "type", default, skip_serializing_if = "String::is_empty")]
    pub kind: String,
    #[serde(rename = "id", default, skip_serializing_if = "String::is_empty")]
    pub id: String,
    #[serde(rename = "status", default, skip_serializing_if = "String::is_empty")]
    pub status: String,
    #[serde(rename = "role", default, skip_serializing_if = "String::is_empty")]
    pub role: String,
    #[serde(rename = "content", default, skip_serializing_if = "Option::is_none")]
    pub content: Option<ContentValue>,
    #[serde(
        rename = "summary",
        default,
        skip_serializing_if = "Vec::is_empty",
        deserialize_with = "deserialize_summary_parts"
    )]
    pub summary: Vec<OutputPart>,
    #[serde(
        rename = "encrypted_content",
        default,
        deserialize_with = "deserialize_nullable_string",
        skip_serializing_if = "String::is_empty"
    )]
    pub encrypted_content: String,
    #[serde(
        rename = "created_by",
        default,
        skip_serializing_if = "String::is_empty"
    )]
    pub created_by: String,
    #[serde(rename = "call_id", default, skip_serializing_if = "String::is_empty")]
    pub call_id: String,
    #[serde(rename = "name", default, skip_serializing_if = "String::is_empty")]
    pub name: String,
    #[serde(rename = "namespace", default, skip_serializing_if = "Option::is_none")]
    pub namespace: Option<String>,
    #[serde(
        rename = "arguments",
        default,
        skip_serializing_if = "String::is_empty"
    )]
    pub arguments: String,
    #[serde(rename = "input", default, skip_serializing_if = "Option::is_none")]
    pub input: Option<String>,
    #[serde(rename = "output", default, skip_serializing_if = "Option::is_none")]
    pub output: Option<OutputValue>,
    #[serde(rename = "operation", default, skip_serializing_if = "Option::is_none")]
    pub operation: Option<ApplyPatchOperationWire>,
    #[serde(rename = "tools", default, skip_serializing_if = "Option::is_none")]
    pub tools: Option<Vec<Value>>,
    #[serde(rename = "action", default, skip_serializing_if = "Option::is_none")]
    pub action: Option<Value>,
    #[serde(rename = "phase", default, skip_serializing_if = "Option::is_none")]
    pub phase: Option<String>,
    #[serde(flatten, default, skip_serializing_if = "BTreeMap::is_empty")]
    pub extra: BTreeMap<String, Value>,
}

/// Responses message content, either text shorthand or a part array.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
#[serde(untagged)]
pub enum ContentValue {
    Text(String),
    Parts(Vec<ContentPart>),
}

/// One Responses input content part.
#[derive(Clone, Debug, Default, PartialEq, Serialize)]
pub struct ContentPart {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "text", default, skip_serializing_if = "String::is_empty")]
    pub text: String,
    #[serde(rename = "refusal", default, skip_serializing_if = "Option::is_none")]
    pub refusal: Option<String>,
    #[serde(
        rename = "image_url",
        default,
        skip_serializing_if = "String::is_empty"
    )]
    pub image_url: String,
    #[serde(rename = "detail", default, skip_serializing_if = "Option::is_none")]
    pub detail: Option<String>,
    #[serde(rename = "audio_url", default, skip_serializing_if = "Option::is_none")]
    pub audio_url: Option<String>,
    /// The nested `input_audio` object, when the source carried a JSON
    /// object there. A source member that is present but is not an object is
    /// recorded by `input_audio_present` alone, so the payload is validated
    /// only where audio is a recognized request input (spec/19 N-AUD-2).
    #[serde(
        rename = "input_audio",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub input_audio: Option<AudioInputWire>,
    #[serde(rename = "file_id", default, skip_serializing_if = "Option::is_none")]
    pub file_id: Option<String>,
    #[serde(rename = "file_url", default, skip_serializing_if = "Option::is_none")]
    pub file_url: Option<String>,
    #[serde(rename = "file_data", default, skip_serializing_if = "Option::is_none")]
    pub file_data: Option<String>,
    #[serde(rename = "filename", default, skip_serializing_if = "Option::is_none")]
    pub filename: Option<String>,
    #[serde(
        rename = "prompt_cache_breakpoint",
        default,
        deserialize_with = "deserialize_optional_value",
        skip_serializing_if = "Option::is_none"
    )]
    pub prompt_cache_breakpoint: Option<Value>,
    /// Whether `audio_url` was explicitly null in the input.
    #[serde(skip)]
    pub audio_url_present: bool,
    /// Whether `file_id` was explicitly null in the input.
    #[serde(skip)]
    pub file_id_present: bool,
    /// Whether `input_audio` was present in the input but was not a
    /// well-formed `{data, format}` object (null, another JSON type, or an
    /// object whose members are missing or not strings).
    #[serde(skip)]
    pub input_audio_present: bool,
}

/// The nested Responses input-audio payload: the same `{data, format}` object
/// Chat Completions uses.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct AudioInputWire {
    #[serde(default)]
    pub data: String,
    #[serde(default)]
    pub format: String,
}

#[derive(Deserialize)]
struct ContentPartWire {
    #[serde(rename = "type", default)]
    kind: String,
    #[serde(default)]
    text: String,
    #[serde(default)]
    refusal: Option<String>,
    #[serde(rename = "image_url", default)]
    image_url: String,
    #[serde(default)]
    detail: Option<String>,
    #[serde(rename = "audio_url", default)]
    audio_url: Option<Value>,
    #[serde(rename = "input_audio", default)]
    input_audio: Option<Value>,
    #[serde(rename = "file_id", default)]
    file_id: Option<Value>,
    #[serde(rename = "file_url", default)]
    file_url: Option<String>,
    #[serde(rename = "file_data", default)]
    file_data: Option<String>,
    #[serde(default)]
    filename: Option<String>,
    #[serde(
        rename = "prompt_cache_breakpoint",
        default,
        deserialize_with = "deserialize_optional_value"
    )]
    prompt_cache_breakpoint: Option<Value>,
}

impl<'de> Deserialize<'de> for ContentPart {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        let value = Value::deserialize(deserializer)?;
        let is_audio = value
            .as_object()
            .and_then(|object| object.get("type"))
            .and_then(Value::as_str)
            == Some("input_audio");
        let present = value
            .as_object()
            .map(|object| {
                (
                    // Present but not a string (null included): at an audio
                    // position decode_audio_part raises the structural error;
                    // elsewhere the part's loss absorbs it.
                    is_audio
                        && object
                            .get("audio_url")
                            .is_some_and(|value| !value.is_string()),
                    is_audio
                        && object
                            .get("file_id")
                            .is_some_and(|value| !value.is_string()),
                    // A nested member that is present but is not a well-formed
                    // {data, format} object.
                    is_audio
                        && object.get("input_audio").is_some_and(|value| {
                            !value.is_object()
                                || serde_json::from_value::<AudioInputWire>(value.clone()).is_err()
                        }),
                )
            })
            .unwrap_or((false, false, false));
        let wire: ContentPartWire = serde_json::from_value(value)
            .map_err(|error| serde::de::Error::custom(error.to_string()))?;
        Ok(ContentPart {
            kind: wire.kind,
            text: wire.text,
            refusal: wire.refusal,
            image_url: wire.image_url,
            detail: wire.detail,
            audio_url: wire_string(wire.audio_url, is_audio, "audio_url")?,
            // Record the nested object verbatim. Its members are validated
            // only where audio is a recognized request input.
            input_audio: match wire.input_audio {
                // A malformed object is left as None; decode_audio_part turns
                // it into a structural error at the audio positions only.
                Some(value) if value.is_object() => {
                    serde_json::from_value::<AudioInputWire>(value).ok()
                }
                _ => None,
            },
            file_id: wire_string(wire.file_id, is_audio, "file_id")?,
            file_url: wire.file_url,
            file_data: wire.file_data,
            filename: wire.filename,
            prompt_cache_breakpoint: wire.prompt_cache_breakpoint,
            audio_url_present: present.0,
            file_id_present: present.1,
            input_audio_present: present.2,
        })
    }
}

// A string member. For an input_audio part a wrong type is deferred to
// decode_audio_part; for any other part it stays a structural error, so
// input_file.file_id keeps its strict typing.
fn wire_string<E>(value: Option<Value>, is_audio: bool, name: &str) -> Result<Option<String>, E>
where
    E: serde::de::Error,
{
    match value {
        None | Some(Value::Null) => Ok(None),
        Some(Value::String(text)) => Ok(Some(text)),
        Some(_) if is_audio => Ok(None),
        Some(_) => Err(serde::de::Error::custom(format!("{name} must be a string"))),
    }
}

#[derive(Clone, Debug, Default, PartialEq)]
pub struct ToolDef {
    pub kind: String,
    pub name: String,
    pub description: String,
    pub parameters: Option<Value>,
    pub format: Option<Value>,
    pub strict: Option<bool>,
    pub defer_loading: Option<bool>,
    pub tools: Option<Vec<Value>>,
    pub raw: Option<Value>,
    pub raw_definition: Option<String>,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
struct ToolDefWire {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "name", default, skip_serializing_if = "String::is_empty")]
    pub name: String,
    #[serde(
        rename = "description",
        default,
        skip_serializing_if = "String::is_empty"
    )]
    pub description: String,
    #[serde(
        rename = "parameters",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub parameters: Option<Value>,
    #[serde(rename = "format", default, skip_serializing_if = "Option::is_none")]
    pub format: Option<Value>,
    #[serde(rename = "strict", default, skip_serializing_if = "Option::is_none")]
    pub strict: Option<bool>,
    #[serde(
        rename = "defer_loading",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub defer_loading: Option<bool>,
    #[serde(rename = "tools", default, skip_serializing_if = "Option::is_none")]
    pub tools: Option<Vec<Value>>,
}

impl Serialize for ToolDef {
    fn serialize<S>(&self, serializer: S) -> Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        if let Some(ref raw) = self.raw {
            return raw.serialize(serializer);
        }
        let wire = ToolDefWire {
            kind: self.kind.clone(),
            name: self.name.clone(),
            description: self.description.clone(),
            parameters: self.parameters.clone(),
            format: self.format.clone(),
            strict: self.strict,
            defer_loading: self.defer_loading,
            tools: self.tools.clone(),
        };
        wire.serialize(serializer)
    }
}

impl<'de> Deserialize<'de> for ToolDef {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        let raw_val: Box<serde_json::value::RawValue> = Box::deserialize(deserializer)?;
        let raw_str = raw_val.get();
        let val: Value = serde_json::from_str(raw_str).map_err(serde::de::Error::custom)?;
        let wire: ToolDefWire = serde_json::from_str(raw_str).map_err(serde::de::Error::custom)?;
        Ok(ToolDef {
            kind: wire.kind,
            name: wire.name,
            description: wire.description,
            parameters: wire.parameters,
            format: wire.format,
            strict: wire.strict,
            defer_loading: wire.defer_loading,
            tools: wire.tools,
            raw: Some(val),
            raw_definition: Some(raw_str.to_string()),
        })
    }
}

/// Responses text-output configuration that has no v1 IR equivalent.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct TextParams {
    #[serde(rename = "verbosity", default, skip_serializing_if = "Option::is_none")]
    pub verbosity: Option<String>,
    #[serde(rename = "format", default, skip_serializing_if = "Option::is_none")]
    pub format: Option<Value>,
}

/// A Responses response envelope.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Response {
    #[serde(rename = "id")]
    pub id: String,
    #[serde(rename = "object", default, skip_serializing_if = "String::is_empty")]
    pub object: String,
    #[serde(rename = "status")]
    pub status: String,
    #[serde(rename = "model")]
    pub model: String,
    #[serde(rename = "output", default)]
    pub output: Vec<OutputItem>,
    #[serde(rename = "usage", default, skip_serializing_if = "Option::is_none")]
    pub usage: Option<UsageWire>,
    #[serde(
        rename = "incomplete_details",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub incomplete_details: Option<IncompleteWire>,
    #[serde(rename = "error", default, skip_serializing_if = "Option::is_none")]
    pub error: Option<ErrorWire>,
}

/// One Responses output item.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct OutputItem {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "id", default, skip_serializing_if = "String::is_empty")]
    pub id: String,
    #[serde(rename = "status", default, skip_serializing_if = "String::is_empty")]
    pub status: String,
    #[serde(rename = "role", default, skip_serializing_if = "String::is_empty")]
    pub role: String,
    #[serde(rename = "content", default, skip_serializing_if = "Vec::is_empty")]
    pub content: Vec<OutputPart>,
    #[serde(
        rename = "summary",
        default,
        skip_serializing_if = "Vec::is_empty",
        deserialize_with = "deserialize_summary_parts"
    )]
    pub summary: Vec<OutputPart>,
    #[serde(
        rename = "encrypted_content",
        default,
        deserialize_with = "deserialize_nullable_string",
        skip_serializing_if = "String::is_empty"
    )]
    pub encrypted_content: String,
    #[serde(
        rename = "created_by",
        default,
        skip_serializing_if = "String::is_empty"
    )]
    pub created_by: String,
    #[serde(rename = "call_id", default, skip_serializing_if = "String::is_empty")]
    pub call_id: String,
    #[serde(rename = "name", default, skip_serializing_if = "String::is_empty")]
    pub name: String,
    #[serde(rename = "namespace", default, skip_serializing_if = "Option::is_none")]
    pub namespace: Option<String>,
    #[serde(
        rename = "arguments",
        default,
        skip_serializing_if = "String::is_empty"
    )]
    pub arguments: String,
    #[serde(rename = "input", default, skip_serializing_if = "Option::is_none")]
    pub input: Option<String>,
    #[serde(rename = "output", default, skip_serializing_if = "Option::is_none")]
    pub output: Option<OutputValue>,
    #[serde(rename = "operation", default, skip_serializing_if = "Option::is_none")]
    pub operation: Option<ApplyPatchOperationWire>,
    #[serde(rename = "action", default, skip_serializing_if = "Option::is_none")]
    pub action: Option<Value>,
    #[serde(rename = "phase", default, skip_serializing_if = "Option::is_none")]
    pub phase: Option<String>,
    #[serde(flatten, default, skip_serializing_if = "BTreeMap::is_empty")]
    pub extra: BTreeMap<String, Value>,
}

/// A custom-tool output string or ordered input-content list. Any other JSON
/// value is kept so a decoder can reject it as a structural error instead of
/// failing the whole wire decode.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
#[serde(untagged)]
pub enum OutputValue {
    Text(String),
    Parts(#[serde(serialize_with = "serialize_tool_output_parts")] Vec<ContentPart>),
    Other(Value),
}

fn serialize_tool_output_parts<S>(parts: &[ContentPart], serializer: S) -> Result<S::Ok, S::Error>
where
    S: serde::Serializer,
{
    use serde::ser::SerializeSeq;

    #[derive(Serialize)]
    struct EmptyTextPart<'a> {
        #[serde(flatten)]
        part: &'a ContentPart,
        text: &'static str,
    }

    let mut sequence = serializer.serialize_seq(Some(parts.len()))?;
    for part in parts {
        if part.kind == PART_TYPE_INPUT_TEXT && part.text.is_empty() {
            sequence.serialize_element(&EmptyTextPart { part, text: "" })?;
        } else {
            sequence.serialize_element(part)?;
        }
    }
    sequence.end()
}

/// One Responses message-output content part.
#[derive(Clone, Debug, Default, PartialEq, Deserialize)]
pub struct OutputPart {
    #[serde(rename = "type", default)]
    pub kind: String,
    #[serde(rename = "text", default)]
    pub text: String,
    #[serde(rename = "refusal", default)]
    pub refusal: Option<String>,
    #[serde(rename = "annotations", default)]
    pub annotations: Vec<Value>,
    #[serde(rename = "logprobs", default)]
    pub logprobs: Option<Value>,
}

impl Serialize for OutputPart {
    fn serialize<S>(&self, serializer: S) -> Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        if self.kind == "refusal" {
            let mut state = serializer.serialize_struct("OutputPart", 2)?;
            state.serialize_field("type", &self.kind)?;
            state.serialize_field("refusal", self.refusal.as_deref().unwrap_or(""))?;
            state.end()
        } else if self.kind == PART_TYPE_REASONING_TEXT {
            // A reasoning_text part carries only text (spec/11 N-R-13a).
            let mut state = serializer.serialize_struct("OutputPart", 2)?;
            state.serialize_field("type", &self.kind)?;
            state.serialize_field("text", &self.text)?;
            state.end()
        } else if self.logprobs.is_some() {
            let mut state = serializer.serialize_struct("OutputPart", 4)?;
            state.serialize_field("type", &self.kind)?;
            state.serialize_field("text", &self.text)?;
            state.serialize_field("annotations", &self.annotations)?;
            state.serialize_field("logprobs", &self.logprobs)?;
            state.end()
        } else {
            let mut state = serializer.serialize_struct("OutputPart", 3)?;
            state.serialize_field("type", &self.kind)?;
            state.serialize_field("text", &self.text)?;
            state.serialize_field("annotations", &self.annotations)?;
            state.end()
        }
    }
}

fn deserialize_summary_parts<'de, D>(deserializer: D) -> Result<Vec<OutputPart>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    #[derive(Deserialize)]
    struct SummaryPart {
        #[serde(rename = "type", default)]
        kind: String,
        #[serde(default)]
        text: String,
        #[serde(default)]
        annotations: Vec<Value>,
    }

    Ok(Vec::<SummaryPart>::deserialize(deserializer)?
        .into_iter()
        .map(|part| OutputPart {
            kind: part.kind,
            text: part.text,
            annotations: part.annotations,
            ..Default::default()
        })
        .collect())
}

/// Cache-write retention breakdown from Responses (since 4.2.0).
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize)]
pub struct CacheWriteTokensDetailsWire {
    #[serde(rename = "ttl_30m_tokens", skip_serializing_if = "Option::is_none")]
    pub ttl_30m_tokens: Option<i64>,
    #[serde(rename = "ttl_12h_tokens", skip_serializing_if = "Option::is_none")]
    pub ttl_12h_tokens: Option<i64>,
}

impl<'de> Deserialize<'de> for CacheWriteTokensDetailsWire {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        let value = Value::deserialize(deserializer)?;
        let details = parse_cache_write_tokens_details(&value)
            .map_err(serde::de::Error::custom)?
            .ok_or_else(|| {
                serde::de::Error::custom(
                    "input_tokens_details.cache_write_tokens_details must be an object",
                )
            })?;
        Ok(details)
    }
}

/// Parses a cache-write retention breakdown; a JSON null is absent and any
/// other non-object is an error (spec/11 §4, since 4.2.0).
fn parse_cache_write_tokens_details(
    value: &Value,
) -> Result<Option<CacheWriteTokensDetailsWire>, String> {
    if value.is_null() {
        return Ok(None);
    }
    let fields = value.as_object().ok_or_else(|| {
        "input_tokens_details.cache_write_tokens_details must be an object".to_string()
    })?;
    let mut details = CacheWriteTokensDetailsWire::default();
    for (name, raw) in fields {
        match name.as_str() {
            "ttl_30m_tokens" => {
                details.ttl_30m_tokens = parse_optional_usage_count(
                    raw,
                    "input_tokens_details.cache_write_tokens_details",
                    "ttl_30m_tokens",
                )?;
            }
            "ttl_12h_tokens" => {
                details.ttl_12h_tokens = parse_optional_usage_count(
                    raw,
                    "input_tokens_details.cache_write_tokens_details",
                    "ttl_12h_tokens",
                )?;
            }
            _ => {}
        }
    }
    Ok(Some(details))
}

/// A present count member: a JSON null is absent, an integer is kept, and any
/// other value is an error (spec/11 §4).
fn parse_optional_usage_count(
    value: &Value,
    object: &str,
    name: &str,
) -> Result<Option<i64>, String> {
    if value.is_null() {
        return Ok(None);
    }
    let count = serde_json::from_value::<i64>(value.clone())
        .map_err(|_| format!("{object}.{name} must be an integer"))?;
    if count < 0 {
        return Err(format!("{object}.{name} must be a non-negative integer"));
    }
    Ok(Some(count))
}

/// Cached input-token breakdown from Responses.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize)]
pub struct InputTokenDetailsWire {
    #[serde(rename = "cached_tokens")]
    pub cached_tokens: i64,
    #[serde(rename = "cache_write_tokens", skip_serializing_if = "Option::is_none")]
    pub cache_write_tokens: Option<i64>,
    #[serde(
        rename = "cache_write_tokens_details",
        skip_serializing_if = "Option::is_none"
    )]
    pub cache_write_tokens_details: Option<CacheWriteTokensDetailsWire>,
}

impl<'de> Deserialize<'de> for InputTokenDetailsWire {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        // Only a JSON object is valid; a present count must be an integer
        // (spec/11 §4).
        let value = Value::deserialize(deserializer)?;
        let fields = value
            .as_object()
            .ok_or_else(|| serde::de::Error::custom("input_tokens_details must be an object"))?;
        let cached_tokens = fields
            .get("cached_tokens")
            .ok_or_else(|| {
                serde::de::Error::custom("input_tokens_details.cached_tokens is required")
            })?
            .clone();
        let cached_tokens = serde_json::from_value::<i64>(cached_tokens)
            .map_err(|error| serde::de::Error::custom(error.to_string()))?;
        if cached_tokens < 0 {
            return Err(serde::de::Error::custom(
                "input_tokens_details.cached_tokens must be a non-negative integer",
            ));
        }
        let cache_write_tokens = fields
            .get("cache_write_tokens")
            .map(|raw| {
                parse_optional_usage_count(raw, "input_tokens_details", "cache_write_tokens")
            })
            .transpose()
            .map_err(serde::de::Error::custom)?
            .flatten();
        let cache_write_tokens_details = fields
            .get("cache_write_tokens_details")
            .map(parse_cache_write_tokens_details)
            .transpose()
            .map_err(serde::de::Error::custom)?
            .flatten();
        Ok(InputTokenDetailsWire {
            cached_tokens,
            cache_write_tokens,
            cache_write_tokens_details,
        })
    }
}

/// Reasoning output-token breakdown from Responses.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize)]
pub struct OutputTokenDetailsWire {
    #[serde(rename = "reasoning_tokens")]
    pub reasoning_tokens: i64,
}

impl<'de> Deserialize<'de> for OutputTokenDetailsWire {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        let value = Value::deserialize(deserializer)?;
        let fields = value
            .as_object()
            .ok_or_else(|| serde::de::Error::custom("output_tokens_details must be an object"))?;
        let reasoning_tokens = fields
            .get("reasoning_tokens")
            .ok_or_else(|| {
                serde::de::Error::custom("output_tokens_details.reasoning_tokens is required")
            })?
            .clone();
        let reasoning_tokens = serde_json::from_value::<i64>(reasoning_tokens)
            .map_err(|error| serde::de::Error::custom(error.to_string()))?;
        if reasoning_tokens < 0 {
            return Err(serde::de::Error::custom(
                "output_tokens_details.reasoning_tokens must be a non-negative integer",
            ));
        }
        Ok(OutputTokenDetailsWire { reasoning_tokens })
    }
}

/// Responses token usage. `total_tokens` is an envelope-derived field.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize)]
#[serde(default)]
pub struct UsageWire {
    #[serde(rename = "input_tokens")]
    pub input_tokens: i64,
    #[serde(rename = "output_tokens")]
    pub output_tokens: i64,
    #[serde(rename = "total_tokens")]
    pub total_tokens: i64,
    // The protocol spells these input_tokens_details / output_tokens_details;
    // the earlier input_token_details / output_token_details spelling is still
    // accepted on decode (spec/11 §4).
    #[serde(
        rename = "input_tokens_details",
        skip_serializing_if = "Option::is_none"
    )]
    pub input_token_details: Option<InputTokenDetailsWire>,
    #[serde(
        rename = "output_tokens_details",
        skip_serializing_if = "Option::is_none"
    )]
    pub output_token_details: Option<OutputTokenDetailsWire>,
}

impl<'de> Deserialize<'de> for UsageWire {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Raw {
            input_tokens: i64,
            output_tokens: i64,
            total_tokens: i64,
            input_tokens_details: Option<Value>,
            input_token_details: Option<Value>,
            output_tokens_details: Option<Value>,
            output_token_details: Option<Value>,
        }
        // One detail under the protocol's spelling or the earlier one: null is
        // absent; two non-null spellings are ambiguous (spec/11 §4).
        fn take<T, E>(
            primary: Option<Value>,
            legacy: Option<Value>,
            primary_name: &str,
            legacy_name: &str,
        ) -> Result<Option<T>, E>
        where
            T: serde::de::DeserializeOwned,
            E: serde::de::Error,
        {
            if primary.is_some() && legacy.is_some() {
                return Err(E::custom(format!(
                    "responses: usage has both {primary_name} and {legacy_name}"
                )));
            }
            match primary.or(legacy) {
                None => Ok(None),
                Some(value) => serde_json::from_value(value)
                    .map(Some)
                    .map_err(|error| E::custom(error.to_string())),
            }
        }
        // Only a JSON object is valid: a derived implementation would also
        // accept the positional sequence form (spec/11 §4).
        let value = Value::deserialize(deserializer)?;
        if !value.is_object() {
            return Err(serde::de::Error::custom("usage must be an object"));
        }
        let raw =
            Raw::deserialize(value).map_err(|error| serde::de::Error::custom(error.to_string()))?;
        Ok(UsageWire {
            input_tokens: raw.input_tokens,
            output_tokens: raw.output_tokens,
            total_tokens: raw.total_tokens,
            input_token_details: take(
                raw.input_tokens_details,
                raw.input_token_details,
                "input_tokens_details",
                "input_token_details",
            )?,
            output_token_details: take(
                raw.output_tokens_details,
                raw.output_token_details,
                "output_tokens_details",
                "output_token_details",
            )?,
        })
    }
}

/// Why a Responses response was incomplete.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct IncompleteWire {
    #[serde(rename = "reason")]
    pub reason: String,
}

/// A failed Responses response's error identity.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct ErrorWire {
    #[serde(rename = "code", default)]
    pub code: String,
    #[serde(rename = "message", default)]
    pub message: String,
}

/// One OpenAI Responses streaming event.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct StreamEvent {
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "response", skip_serializing_if = "Option::is_none")]
    pub response: Option<Response>,
    #[serde(rename = "item_id", skip_serializing_if = "Option::is_none")]
    pub item_id: Option<String>,
    #[serde(rename = "output_index", skip_serializing_if = "Option::is_none")]
    pub output_index: Option<i64>,
    #[serde(rename = "content_index", skip_serializing_if = "Option::is_none")]
    pub content_index: Option<i64>,
    #[serde(rename = "item", skip_serializing_if = "Option::is_none")]
    pub item: Option<OutputItem>,
    #[serde(rename = "part", skip_serializing_if = "Option::is_none")]
    pub part: Option<OutputPart>,
    #[serde(rename = "delta", skip_serializing_if = "Option::is_none")]
    pub delta: Option<String>,
    #[serde(rename = "text", skip_serializing_if = "Option::is_none")]
    pub text: Option<String>,
    #[serde(rename = "call_id", skip_serializing_if = "Option::is_none")]
    pub call_id: Option<String>,
    #[serde(rename = "name", skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
    #[serde(rename = "namespace", skip_serializing_if = "Option::is_none")]
    pub namespace: Option<String>,
    #[serde(rename = "arguments", skip_serializing_if = "Option::is_none")]
    pub arguments: Option<String>,
    #[serde(rename = "input", skip_serializing_if = "Option::is_none")]
    pub input: Option<String>,
    #[serde(rename = "sequence_number", skip_serializing_if = "Option::is_none")]
    pub sequence_number: Option<i64>,
}
