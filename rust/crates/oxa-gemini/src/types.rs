//! Gemini wire types. Every object captures its unknown members so decode
//! can audit them per field; opaque payloads (`args`, `response`,
//! `safetySettings`) are kept as exact source text via `RawValue` (INV-1).
//!
//! Each type deserializes through its exact source text and re-serializes
//! from typed fields; unknown members are carried in `extra` and never
//! re-emitted.

use serde::de::Error as _;
use serde::{Deserialize, Deserializer, Serialize, Serializer};
use serde_json::{Map, Value, value::RawValue};

use crate::error::Error;

pub(crate) type Extra = Vec<(String, Box<RawValue>)>;

pub(crate) fn object_text(raw: &RawValue, what: &str) -> Result<String, Error> {
    let text = raw.get();
    let parsed: Value =
        serde_json::from_str(text).map_err(|err| Error::new(format!("gemini: {what}: {err}")))?;
    if !parsed.is_object() {
        return Err(Error::new(format!("gemini: {what} must be a JSON object")));
    }
    Ok(text.to_string())
}

/// Parses an object into ordered `(key, raw)` pairs, keeping the source
/// member order. Borrowed `RawValue` values work under `arbitrary_precision`;
/// owned ones do not, so ownership is taken afterwards.
pub(crate) fn borrowed_pairs<'a>(
    text: &'a str,
    what: &str,
) -> Result<Vec<(String, &'a RawValue)>, Error> {
    struct OrderedObject<'a>(Vec<(String, &'a RawValue)>);

    impl<'de> serde::Deserialize<'de> for OrderedObject<'de> {
        fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
            struct ObjectVisitor;
            impl<'de> serde::de::Visitor<'de> for ObjectVisitor {
                type Value = OrderedObject<'de>;
                fn expecting(&self, formatter: &mut std::fmt::Formatter) -> std::fmt::Result {
                    formatter.write_str("a JSON object")
                }
                fn visit_map<M: serde::de::MapAccess<'de>>(
                    self,
                    mut map: M,
                ) -> Result<Self::Value, M::Error> {
                    let mut entries = Vec::new();
                    while let Some(key) = map.next_key::<String>()? {
                        entries.push((key, map.next_value::<&'de RawValue>()?));
                    }
                    Ok(OrderedObject(entries))
                }
            }
            deserializer.deserialize_map(ObjectVisitor)
        }
    }

    let parsed: OrderedObject =
        serde_json::from_str(text).map_err(|err| Error::new(format!("gemini: {what}: {err}")))?;
    Ok(parsed.0)
}

pub(crate) fn pairs_of(text: &str, what: &str) -> Result<Extra, Error> {
    Ok(borrowed_pairs(text, what)?
        .into_iter()
        .map(|(key, value)| (key, raw_of(value)))
        .collect())
}

pub(crate) fn unknown_pairs(pairs: Extra, known: &[&str]) -> Extra {
    pairs
        .into_iter()
        .filter(|(key, _)| !known.contains(&key.as_str()))
        .collect()
}

pub(crate) trait FromText: Sized {
    fn from_text(text: &str) -> Result<Self, Error>;
}

pub(crate) fn member<'a>(pairs: &'a Extra, key: &str) -> Option<&'a RawValue> {
    pairs
        .iter()
        .find(|(k, _)| k == key)
        .map(|(_, v)| v.as_ref())
}

fn opt_object<T: FromText>(pairs: &Extra, key: &str, what: &str) -> Result<Option<T>, Error> {
    match member(pairs, key) {
        Some(raw) => T::from_text(raw.get())
            .map(Some)
            .map_err(|err| Error::new(format!("gemini: {what}: {err}"))),
        None => Ok(None),
    }
}

fn vec_of<T: FromText>(raw: &RawValue, what: &str) -> Result<Vec<T>, Error> {
    let items: Vec<Box<RawValue>> = serde_json::from_str(raw.get())
        .map_err(|err| Error::new(format!("gemini: {what}: {err}")))?;
    items
        .into_iter()
        .map(|item| {
            T::from_text(item.get()).map_err(|err| Error::new(format!("gemini: {what}: {err}")))
        })
        .collect()
}

fn opt_vec_of<T: FromText>(pairs: &Extra, key: &str, what: &str) -> Result<Vec<T>, Error> {
    match member(pairs, key) {
        Some(raw) => vec_of(raw, what),
        None => Ok(Vec::new()),
    }
}

/// Parses only the retained first candidate. Additional candidates are
/// replaced with placeholders so a malformed dropped candidate cannot fail the
/// response (N-GM-15).
fn candidates_of(pairs: &Extra) -> Result<Vec<Candidate>, Error> {
    let Some(raw) = member(pairs, "candidates") else {
        return Ok(Vec::new());
    };
    let items: Vec<Box<RawValue>> = serde_json::from_str(raw.get())
        .map_err(|err| Error::new(format!("gemini: candidates: {err}")))?;
    let mut candidates = Vec::with_capacity(items.len());
    for (index, item) in items.into_iter().enumerate() {
        if index == 0 {
            candidates.push(
                Candidate::from_text(item.get())
                    .map_err(|err| Error::new(format!("gemini: candidates: {err}")))?,
            );
        } else {
            candidates.push(Candidate::default());
        }
    }
    Ok(candidates)
}

/// Reads a required member that must be a JSON string. A missing member,
/// `null`, or any other type is an error.
fn required_string_member(pairs: &Extra, key: &str, what: &str) -> Result<String, Error> {
    let Some(raw) = member(pairs, key) else {
        return Err(Error::new(format!("gemini: {what}.{key} is required")));
    };
    let value: Value =
        serde_json::from_str(raw.get()).map_err(|err| Error::new(err.to_string()))?;
    match value {
        Value::String(text) if !text.is_empty() => Ok(text),
        Value::String(_) => Err(Error::new(format!(
            "gemini: {what}.{key} must not be empty"
        ))),
        _ => Err(Error::new(format!("gemini: {what}.{key} must be a string"))),
    }
}

fn string_of(raw: &RawValue) -> String {
    serde_json::from_str::<Value>(raw.get())
        .ok()
        .and_then(|value| value.as_str().map(str::to_string))
        .unwrap_or_default()
}

fn bool_of(raw: &RawValue) -> Option<bool> {
    serde_json::from_str::<Value>(raw.get())
        .ok()
        .and_then(|value| value.as_bool())
}

fn i64_of(raw: &RawValue) -> Option<i64> {
    serde_json::from_str::<Value>(raw.get())
        .ok()
        .and_then(|value| value.as_i64())
}

fn f64_of(raw: &RawValue) -> Option<f64> {
    serde_json::from_str::<Value>(raw.get())
        .ok()
        .and_then(|value| value.as_f64())
}

fn value_of(raw: &RawValue) -> Value {
    serde_json::from_str(raw.get()).unwrap_or(Value::Null)
}

fn raw_of(raw: &RawValue) -> Box<RawValue> {
    RawValue::from_string(raw.get().to_string()).expect("raw value")
}

fn strings_of(raw: &RawValue) -> Vec<String> {
    serde_json::from_str::<Value>(raw.get())
        .ok()
        .and_then(|value| {
            value.as_array().map(|items| {
                items
                    .iter()
                    .filter_map(|v| v.as_str().map(str::to_string))
                    .collect()
            })
        })
        .unwrap_or_default()
}

/// Serializes an `extra` list onto a JSON object under construction.
pub(crate) fn apply_extra(map: &mut Map<String, Value>, extra: &Extra) {
    for (key, raw) in extra {
        map.insert(
            key.clone(),
            serde_json::from_str(raw.get()).unwrap_or(Value::Null),
        );
    }
}

/// Generates the `Deserialize` (via exact source text) and `Serialize` (via
/// typed fields) impls shared by every wire type.
macro_rules! wire_type {
    ($name:ident) => {
        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
                let raw = Box::<RawValue>::deserialize(deserializer)?;
                let text = object_text(&raw, stringify!($name)).map_err(D::Error::custom)?;
                $name::from_text(&text).map_err(D::Error::custom)
            }
        }
        impl Serialize for $name {
            fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
                self.to_value().serialize(serializer)
            }
        }
    };
}

#[derive(Clone, Debug, Default)]
pub struct Request {
    pub contents: Vec<Content>,
    pub system_instruction: Option<Content>,
    pub tools: Vec<Tool>,
    pub tool_config: Option<ToolConfig>,
    pub generation_config: Option<GenerationConfig>,
    pub safety_settings: Option<Box<RawValue>>,
    pub model: String,
    pub extra: Extra,
}

impl Request {
    const KNOWN: &'static [&'static str] = &[
        "contents",
        "systemInstruction",
        "tools",
        "toolConfig",
        "generationConfig",
        "safetySettings",
        "model",
    ];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "request")?;
        Ok(Request {
            contents: opt_vec_of(&pairs, "contents", "contents")?,
            system_instruction: opt_object(&pairs, "systemInstruction", "systemInstruction")?,
            tools: opt_vec_of(&pairs, "tools", "tools")?,
            tool_config: opt_object(&pairs, "toolConfig", "toolConfig")?,
            generation_config: opt_object(&pairs, "generationConfig", "generationConfig")?,
            safety_settings: member(&pairs, "safetySettings").map(raw_of),
            model: member(&pairs, "model").map(string_of).unwrap_or_default(),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.contents.is_empty() {
            map.insert(
                "contents".into(),
                serde_json::to_value(&self.contents).expect("contents"),
            );
        }
        if let Some(instruction) = &self.system_instruction {
            map.insert(
                "systemInstruction".into(),
                serde_json::to_value(instruction).expect("systemInstruction"),
            );
        }
        if !self.tools.is_empty() {
            map.insert(
                "tools".into(),
                serde_json::to_value(&self.tools).expect("tools"),
            );
        }
        if let Some(config) = &self.tool_config {
            map.insert(
                "toolConfig".into(),
                serde_json::to_value(config).expect("toolConfig"),
            );
        }
        if let Some(config) = &self.generation_config {
            map.insert(
                "generationConfig".into(),
                serde_json::to_value(config).expect("generationConfig"),
            );
        }
        if let Some(settings) = &self.safety_settings {
            map.insert(
                "safetySettings".into(),
                serde_json::from_str(settings.get()).expect("safetySettings"),
            );
        }
        if !self.model.is_empty() {
            map.insert("model".into(), Value::String(self.model.clone()));
        }
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct Content {
    pub role: String,
    pub parts: Vec<Part>,
    pub extra: Extra,
}

impl Content {
    const KNOWN: &'static [&'static str] = &["role", "parts"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "content")?;
        Ok(Content {
            role: member(&pairs, "role").map(string_of).unwrap_or_default(),
            parts: opt_vec_of(&pairs, "parts", "parts")?,
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.role.is_empty() {
            map.insert("role".into(), Value::String(self.role.clone()));
        }
        map.insert(
            "parts".into(),
            serde_json::to_value(&self.parts).expect("parts"),
        );
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct Blob {
    pub mime_type: String,
    pub data: String,
    pub extra: Extra,
}

impl Blob {
    const KNOWN: &'static [&'static str] = &["mimeType", "data"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "blob")?;
        Ok(Blob {
            mime_type: required_string_member(&pairs, "mimeType", "blob")?,
            data: member(&pairs, "data").map(string_of).unwrap_or_default(),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.mime_type.is_empty() {
            map.insert("mimeType".into(), Value::String(self.mime_type.clone()));
        }
        if !self.data.is_empty() {
            map.insert("data".into(), Value::String(self.data.clone()));
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct FileData {
    pub mime_type: String,
    pub file_uri: String,
    pub extra: Extra,
}

impl FileData {
    const KNOWN: &'static [&'static str] = &["mimeType", "fileUri"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "fileData")?;
        Ok(FileData {
            mime_type: required_string_member(&pairs, "mimeType", "fileData")?,
            file_uri: member(&pairs, "fileUri").map(string_of).unwrap_or_default(),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.mime_type.is_empty() {
            map.insert("mimeType".into(), Value::String(self.mime_type.clone()));
        }
        if !self.file_uri.is_empty() {
            map.insert("fileUri".into(), Value::String(self.file_uri.clone()));
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct FunctionCall {
    pub id: String,
    pub name: String,
    pub args: Option<Box<RawValue>>,
    pub extra: Extra,
}

impl FunctionCall {
    const KNOWN: &'static [&'static str] = &["id", "name", "args"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "functionCall")?;
        Ok(FunctionCall {
            id: member(&pairs, "id").map(string_of).unwrap_or_default(),
            name: member(&pairs, "name").map(string_of).unwrap_or_default(),
            args: member(&pairs, "args").map(raw_of),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.id.is_empty() {
            map.insert("id".into(), Value::String(self.id.clone()));
        }
        map.insert("name".into(), Value::String(self.name.clone()));
        if let Some(args) = &self.args {
            map.insert(
                "args".into(),
                serde_json::from_str(args.get()).expect("args"),
            );
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct FunctionResponse {
    pub id: String,
    pub name: String,
    pub response: Option<Box<RawValue>>,
    pub parts: Vec<Part>,
    pub extra: Extra,
}

impl FunctionResponse {
    const KNOWN: &'static [&'static str] = &["id", "name", "response", "parts"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "functionResponse")?;
        Ok(FunctionResponse {
            id: member(&pairs, "id").map(string_of).unwrap_or_default(),
            name: member(&pairs, "name").map(string_of).unwrap_or_default(),
            response: member(&pairs, "response").map(raw_of),
            parts: opt_vec_of(&pairs, "parts", "parts")?,
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.id.is_empty() {
            map.insert("id".into(), Value::String(self.id.clone()));
        }
        map.insert("name".into(), Value::String(self.name.clone()));
        if let Some(response) = &self.response {
            map.insert(
                "response".into(),
                serde_json::from_str(response.get()).expect("response"),
            );
        }
        if !self.parts.is_empty() {
            map.insert(
                "parts".into(),
                serde_json::to_value(&self.parts).expect("parts"),
            );
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct Part {
    pub text: Option<String>,
    pub thought: Option<bool>,
    pub thought_signature: Option<String>,
    pub inline_data: Option<Blob>,
    pub file_data: Option<FileData>,
    pub function_call: Option<FunctionCall>,
    pub function_response: Option<FunctionResponse>,
    pub executable_code: Option<Box<RawValue>>,
    pub code_execution_result: Option<Box<RawValue>>,
    pub tool_call: Option<Box<RawValue>>,
    pub tool_response: Option<Box<RawValue>>,
    pub extra: Extra,
}

impl Part {
    const KNOWN: &'static [&'static str] = &[
        "text",
        "thought",
        "thoughtSignature",
        "inlineData",
        "fileData",
        "functionCall",
        "functionResponse",
        "executableCode",
        "codeExecutionResult",
        "toolCall",
        "toolResponse",
    ];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "part")?;
        Ok(Part {
            text: member(&pairs, "text").map(string_of),
            thought: member(&pairs, "thought").and_then(bool_of),
            thought_signature: member(&pairs, "thoughtSignature").map(string_of),
            inline_data: opt_object(&pairs, "inlineData", "inlineData")?,
            file_data: opt_object(&pairs, "fileData", "fileData")?,
            function_call: opt_object(&pairs, "functionCall", "functionCall")?,
            function_response: opt_object(&pairs, "functionResponse", "functionResponse")?,
            executable_code: member(&pairs, "executableCode").map(raw_of),
            code_execution_result: member(&pairs, "codeExecutionResult").map(raw_of),
            tool_call: member(&pairs, "toolCall").map(raw_of),
            tool_response: member(&pairs, "toolResponse").map(raw_of),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if let Some(text) = &self.text {
            map.insert("text".into(), Value::String(text.clone()));
        }
        if let Some(thought) = self.thought {
            map.insert("thought".into(), Value::Bool(thought));
        }
        if let Some(signature) = &self.thought_signature {
            map.insert("thoughtSignature".into(), Value::String(signature.clone()));
        }
        if let Some(inline) = &self.inline_data {
            map.insert(
                "inlineData".into(),
                serde_json::to_value(inline).expect("inlineData"),
            );
        }
        if let Some(file) = &self.file_data {
            map.insert(
                "fileData".into(),
                serde_json::to_value(file).expect("fileData"),
            );
        }
        if let Some(call) = &self.function_call {
            map.insert(
                "functionCall".into(),
                serde_json::to_value(call).expect("functionCall"),
            );
        }
        if let Some(response) = &self.function_response {
            map.insert(
                "functionResponse".into(),
                serde_json::to_value(response).expect("functionResponse"),
            );
        }
        for (key, member) in [
            ("executableCode", &self.executable_code),
            ("codeExecutionResult", &self.code_execution_result),
            ("toolCall", &self.tool_call),
            ("toolResponse", &self.tool_response),
        ] {
            if let Some(raw) = member {
                map.insert(
                    key.into(),
                    serde_json::from_str(raw.get()).expect("raw member"),
                );
            }
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

/// One `tools[]` item. `functionDeclarations` is the recognized member; the
/// remaining members keep their source order and raw values.
#[derive(Clone, Debug, Default)]
pub struct Tool {
    pub function_declarations: Vec<FunctionDeclaration>,
    pub members: Vec<(String, Box<RawValue>)>,
}

impl Tool {
    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "tool")?;
        let function_declarations = match member(&pairs, "functionDeclarations") {
            Some(raw) => vec_of(raw, "functionDeclarations")?,
            None => Vec::new(),
        };
        let members = pairs
            .iter()
            .filter(|(key, _)| key != "functionDeclarations")
            .map(|(key, value)| (key.clone(), raw_of(value)))
            .collect();
        Ok(Tool {
            function_declarations,
            members,
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.function_declarations.is_empty() {
            map.insert(
                "functionDeclarations".into(),
                serde_json::to_value(&self.function_declarations).expect("functionDeclarations"),
            );
        }
        for (key, raw) in &self.members {
            map.insert(
                key.clone(),
                serde_json::from_str(raw.get()).expect("tool member"),
            );
        }
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct FunctionDeclaration {
    pub name: String,
    pub description: Option<String>,
    pub parameters: Option<Value>,
    /// Source text of `parameters` when the declaration was parsed from wire JSON.
    pub parameters_raw: Option<String>,
    pub parameters_json_schema: Option<Value>,
    /// Source text of `parametersJsonSchema` when parsed from wire JSON.
    pub parameters_json_schema_raw: Option<String>,
    pub response: Option<Value>,
    pub response_json_schema: Option<Value>,
    pub extra: Extra,
}

impl FunctionDeclaration {
    const KNOWN: &'static [&'static str] = &[
        "name",
        "description",
        "parameters",
        "parametersJsonSchema",
        "response",
        "responseJsonSchema",
    ];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "functionDeclaration")?;
        Ok(FunctionDeclaration {
            name: member(&pairs, "name").map(string_of).unwrap_or_default(),
            description: member(&pairs, "description").map(string_of),
            parameters: member(&pairs, "parameters").map(value_of),
            parameters_raw: member(&pairs, "parameters").map(|raw| raw.get().to_string()),
            parameters_json_schema: member(&pairs, "parametersJsonSchema").map(value_of),
            parameters_json_schema_raw: member(&pairs, "parametersJsonSchema")
                .map(|raw| raw.get().to_string()),
            response: member(&pairs, "response").map(value_of),
            response_json_schema: member(&pairs, "responseJsonSchema").map(value_of),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        map.insert("name".into(), Value::String(self.name.clone()));
        if let Some(description) = &self.description {
            map.insert("description".into(), Value::String(description.clone()));
        }
        for (key, value) in [
            ("parameters", &self.parameters),
            ("parametersJsonSchema", &self.parameters_json_schema),
            ("response", &self.response),
            ("responseJsonSchema", &self.response_json_schema),
        ] {
            if let Some(schema) = value {
                map.insert(key.into(), schema.clone());
            }
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct ToolConfig {
    pub function_calling_config: Option<FunctionCallingConfig>,
    pub extra: Extra,
}

impl ToolConfig {
    const KNOWN: &'static [&'static str] = &["functionCallingConfig"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "toolConfig")?;
        Ok(ToolConfig {
            function_calling_config: opt_object(
                &pairs,
                "functionCallingConfig",
                "functionCallingConfig",
            )?,
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if let Some(config) = &self.function_calling_config {
            map.insert(
                "functionCallingConfig".into(),
                serde_json::to_value(config).expect("functionCallingConfig"),
            );
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct FunctionCallingConfig {
    pub mode: String,
    pub allowed_function_names: Vec<String>,
    pub extra: Extra,
}

impl FunctionCallingConfig {
    const KNOWN: &'static [&'static str] = &["mode", "allowedFunctionNames"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "functionCallingConfig")?;
        Ok(FunctionCallingConfig {
            mode: member(&pairs, "mode").map(string_of).unwrap_or_default(),
            allowed_function_names: member(&pairs, "allowedFunctionNames")
                .map(strings_of)
                .unwrap_or_default(),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.mode.is_empty() {
            map.insert("mode".into(), Value::String(self.mode.clone()));
        }
        if !self.allowed_function_names.is_empty() {
            map.insert(
                "allowedFunctionNames".into(),
                serde_json::to_value(&self.allowed_function_names).expect("allowedFunctionNames"),
            );
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct GenerationConfig {
    pub temperature: Option<f64>,
    pub top_p: Option<f64>,
    pub top_k: Option<i64>,
    pub max_output_tokens: Option<i64>,
    pub stop_sequences: Vec<String>,
    pub candidate_count: Option<i64>,
    pub seed: Option<i64>,
    pub presence_penalty: Option<f64>,
    pub frequency_penalty: Option<f64>,
    pub response_mime_type: String,
    pub response_schema: Option<Box<RawValue>>,
    pub response_json_schema: Option<Box<RawValue>>,
    pub response_logprobs: Option<bool>,
    pub logprobs: Option<i64>,
    pub thinking_config: Option<ThinkingConfig>,
    pub extra: Extra,
}

impl GenerationConfig {
    const KNOWN: &'static [&'static str] = &[
        "temperature",
        "topP",
        "topK",
        "maxOutputTokens",
        "stopSequences",
        "candidateCount",
        "seed",
        "presencePenalty",
        "frequencyPenalty",
        "responseMimeType",
        "responseSchema",
        "responseJsonSchema",
        "responseLogprobs",
        "logprobs",
        "thinkingConfig",
    ];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "generationConfig")?;
        Ok(GenerationConfig {
            temperature: member(&pairs, "temperature").and_then(f64_of),
            top_p: member(&pairs, "topP").and_then(f64_of),
            top_k: member(&pairs, "topK").and_then(i64_of),
            max_output_tokens: member(&pairs, "maxOutputTokens").and_then(i64_of),
            stop_sequences: member(&pairs, "stopSequences")
                .map(strings_of)
                .unwrap_or_default(),
            candidate_count: member(&pairs, "candidateCount").and_then(i64_of),
            seed: member(&pairs, "seed").and_then(i64_of),
            presence_penalty: member(&pairs, "presencePenalty").and_then(f64_of),
            frequency_penalty: member(&pairs, "frequencyPenalty").and_then(f64_of),
            response_mime_type: member(&pairs, "responseMimeType")
                .map(string_of)
                .unwrap_or_default(),
            response_schema: member(&pairs, "responseSchema").map(raw_of),
            response_json_schema: member(&pairs, "responseJsonSchema").map(raw_of),
            response_logprobs: member(&pairs, "responseLogprobs").and_then(bool_of),
            logprobs: member(&pairs, "logprobs").and_then(i64_of),
            thinking_config: opt_object(&pairs, "thinkingConfig", "thinkingConfig")?,
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        put_number(&mut map, "temperature", self.temperature);
        put_number(&mut map, "topP", self.top_p);
        put_integer(&mut map, "topK", self.top_k);
        put_integer(&mut map, "maxOutputTokens", self.max_output_tokens);
        if !self.stop_sequences.is_empty() {
            map.insert(
                "stopSequences".into(),
                serde_json::to_value(&self.stop_sequences).expect("stopSequences"),
            );
        }
        put_integer(&mut map, "candidateCount", self.candidate_count);
        put_integer(&mut map, "seed", self.seed);
        put_number(&mut map, "presencePenalty", self.presence_penalty);
        put_number(&mut map, "frequencyPenalty", self.frequency_penalty);
        if !self.response_mime_type.is_empty() {
            map.insert(
                "responseMimeType".into(),
                Value::String(self.response_mime_type.clone()),
            );
        }
        for (key, value) in [
            ("responseSchema", &self.response_schema),
            ("responseJsonSchema", &self.response_json_schema),
        ] {
            if let Some(schema) = value {
                map.insert(
                    key.into(),
                    serde_json::from_str(schema.get()).expect("response schema"),
                );
            }
        }
        if let Some(logprobs) = self.response_logprobs {
            map.insert("responseLogprobs".into(), Value::Bool(logprobs));
        }
        put_integer(&mut map, "logprobs", self.logprobs);
        if let Some(thinking) = &self.thinking_config {
            map.insert(
                "thinkingConfig".into(),
                serde_json::to_value(thinking).expect("thinkingConfig"),
            );
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct ThinkingConfig {
    pub thinking_level: String,
    pub thinking_budget: Option<i64>,
    pub include_thoughts: Option<bool>,
    pub extra: Extra,
}

impl ThinkingConfig {
    const KNOWN: &'static [&'static str] = &["thinkingLevel", "thinkingBudget", "includeThoughts"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "thinkingConfig")?;
        Ok(ThinkingConfig {
            thinking_level: member(&pairs, "thinkingLevel")
                .map(string_of)
                .unwrap_or_default(),
            thinking_budget: member(&pairs, "thinkingBudget").and_then(i64_of),
            include_thoughts: member(&pairs, "includeThoughts").and_then(bool_of),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.thinking_level.is_empty() {
            map.insert(
                "thinkingLevel".into(),
                Value::String(self.thinking_level.clone()),
            );
        }
        if let Some(budget) = self.thinking_budget {
            map.insert("thinkingBudget".into(), Value::Number(budget.into()));
        }
        if let Some(include) = self.include_thoughts {
            map.insert("includeThoughts".into(), Value::Bool(include));
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct Response {
    pub response_id: String,
    pub model_version: String,
    pub candidates: Vec<Candidate>,
    pub prompt_feedback: Option<PromptFeedback>,
    pub usage_metadata: Option<UsageMetadata>,
    pub model_status: String,
    pub service_tier: Option<Box<RawValue>>,
    pub extra: Extra,
}

impl Response {
    const KNOWN: &'static [&'static str] = &[
        "responseId",
        "modelVersion",
        "candidates",
        "promptFeedback",
        "usageMetadata",
        "modelStatus",
        "serviceTier",
    ];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        Self::parse(text, false)
    }

    pub(crate) fn from_text_retained_candidate(text: &str) -> Result<Self, Error> {
        Self::parse(text, true)
    }

    fn parse(text: &str, retained_only: bool) -> Result<Self, Error> {
        let pairs = pairs_of(text, "response")?;
        Ok(Response {
            response_id: member(&pairs, "responseId")
                .map(string_of)
                .unwrap_or_default(),
            model_version: member(&pairs, "modelVersion")
                .map(string_of)
                .unwrap_or_default(),
            candidates: if retained_only {
                candidates_of(&pairs)?
            } else {
                opt_vec_of(&pairs, "candidates", "candidates")?
            },
            prompt_feedback: opt_object(&pairs, "promptFeedback", "promptFeedback")?,
            usage_metadata: opt_object(&pairs, "usageMetadata", "usageMetadata")?,
            model_status: member(&pairs, "modelStatus")
                .map(string_of)
                .unwrap_or_default(),
            service_tier: member(&pairs, "serviceTier").map(raw_of),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.response_id.is_empty() {
            map.insert("responseId".into(), Value::String(self.response_id.clone()));
        }
        if !self.model_version.is_empty() {
            map.insert(
                "modelVersion".into(),
                Value::String(self.model_version.clone()),
            );
        }
        if !self.candidates.is_empty() {
            map.insert(
                "candidates".into(),
                serde_json::to_value(&self.candidates).expect("candidates"),
            );
        }
        if let Some(feedback) = &self.prompt_feedback {
            map.insert(
                "promptFeedback".into(),
                serde_json::to_value(feedback).expect("promptFeedback"),
            );
        }
        if let Some(usage) = &self.usage_metadata {
            map.insert(
                "usageMetadata".into(),
                serde_json::to_value(usage).expect("usageMetadata"),
            );
        }
        if !self.model_status.is_empty() {
            map.insert(
                "modelStatus".into(),
                Value::String(self.model_status.clone()),
            );
        }
        if let Some(tier) = &self.service_tier {
            map.insert(
                "serviceTier".into(),
                serde_json::from_str(tier.get()).expect("serviceTier"),
            );
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct Candidate {
    pub index: i64,
    pub content: Option<Content>,
    pub finish_reason: String,
    pub finish_message: String,
    pub safety_ratings: Option<Value>,
    pub citation_metadata: Option<Value>,
    pub grounding_metadata: Option<Value>,
    pub url_context_metadata: Option<Value>,
    pub avg_logprobs: Option<f64>,
    pub logprobs_result: Option<Value>,
    pub token_count: Option<i64>,
    pub continuation_token: String,
    pub extra: Extra,
}

impl Candidate {
    const KNOWN: &'static [&'static str] = &[
        "index",
        "content",
        "finishReason",
        "finishMessage",
        "safetyRatings",
        "citationMetadata",
        "groundingMetadata",
        "urlContextMetadata",
        "avgLogprobs",
        "logprobsResult",
        "tokenCount",
        "continuationToken",
    ];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "candidate")?;
        Ok(Candidate {
            index: member(&pairs, "index").and_then(i64_of).unwrap_or_default(),
            content: opt_object(&pairs, "content", "content")?,
            finish_reason: member(&pairs, "finishReason")
                .map(string_of)
                .unwrap_or_default(),
            finish_message: member(&pairs, "finishMessage")
                .map(string_of)
                .unwrap_or_default(),
            safety_ratings: member(&pairs, "safetyRatings").map(value_of),
            citation_metadata: member(&pairs, "citationMetadata").map(value_of),
            grounding_metadata: member(&pairs, "groundingMetadata").map(value_of),
            url_context_metadata: member(&pairs, "urlContextMetadata").map(value_of),
            avg_logprobs: member(&pairs, "avgLogprobs").and_then(f64_of),
            logprobs_result: member(&pairs, "logprobsResult").map(value_of),
            token_count: member(&pairs, "tokenCount").and_then(i64_of),
            continuation_token: member(&pairs, "continuationToken")
                .map(string_of)
                .unwrap_or_default(),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        map.insert("index".into(), Value::Number(self.index.into()));
        if let Some(content) = &self.content {
            map.insert(
                "content".into(),
                serde_json::to_value(content).expect("content"),
            );
        }
        if !self.finish_reason.is_empty() {
            map.insert(
                "finishReason".into(),
                Value::String(self.finish_reason.clone()),
            );
        }
        if !self.finish_message.is_empty() {
            map.insert(
                "finishMessage".into(),
                Value::String(self.finish_message.clone()),
            );
        }
        for (key, value) in [
            ("safetyRatings", &self.safety_ratings),
            ("citationMetadata", &self.citation_metadata),
            ("groundingMetadata", &self.grounding_metadata),
            ("urlContextMetadata", &self.url_context_metadata),
            ("logprobsResult", &self.logprobs_result),
        ] {
            if let Some(value) = value {
                map.insert(key.into(), value.clone());
            }
        }
        if let Some(logprobs) = self.avg_logprobs
            && let Some(number) = serde_json::Number::from_f64(logprobs)
        {
            map.insert("avgLogprobs".into(), Value::Number(number));
        }
        if let Some(count) = self.token_count {
            map.insert("tokenCount".into(), Value::Number(count.into()));
        }
        if !self.continuation_token.is_empty() {
            map.insert(
                "continuationToken".into(),
                Value::String(self.continuation_token.clone()),
            );
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct PromptFeedback {
    pub block_reason: String,
    pub safety_ratings: Option<Value>,
    pub extra: Extra,
}

impl PromptFeedback {
    const KNOWN: &'static [&'static str] = &["blockReason", "safetyRatings"];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "promptFeedback")?;
        Ok(PromptFeedback {
            block_reason: member(&pairs, "blockReason")
                .map(string_of)
                .unwrap_or_default(),
            safety_ratings: member(&pairs, "safetyRatings").map(value_of),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        if !self.block_reason.is_empty() {
            map.insert(
                "blockReason".into(),
                Value::String(self.block_reason.clone()),
            );
        }
        if let Some(ratings) = &self.safety_ratings {
            map.insert("safetyRatings".into(), ratings.clone());
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

#[derive(Clone, Debug, Default)]
pub struct UsageMetadata {
    pub prompt_token_count: Option<i64>,
    pub candidates_token_count: Option<i64>,
    pub total_token_count: Option<i64>,
    pub thoughts_token_count: Option<i64>,
    pub tool_use_prompt_token_count: Option<i64>,
    pub cached_content_token_count: Option<i64>,
    pub prompt_tokens_details: Option<Value>,
    pub candidates_tokens_details: Option<Value>,
    pub extra: Extra,
}

impl UsageMetadata {
    const KNOWN: &'static [&'static str] = &[
        "promptTokenCount",
        "candidatesTokenCount",
        "totalTokenCount",
        "thoughtsTokenCount",
        "toolUsePromptTokenCount",
        "cachedContentTokenCount",
        "promptTokensDetails",
        "candidatesTokensDetails",
    ];

    pub fn from_text(text: &str) -> Result<Self, Error> {
        let pairs = pairs_of(text, "usageMetadata")?;
        Ok(UsageMetadata {
            prompt_token_count: member(&pairs, "promptTokenCount").and_then(i64_of),
            candidates_token_count: member(&pairs, "candidatesTokenCount").and_then(i64_of),
            total_token_count: member(&pairs, "totalTokenCount").and_then(i64_of),
            thoughts_token_count: member(&pairs, "thoughtsTokenCount").and_then(i64_of),
            tool_use_prompt_token_count: member(&pairs, "toolUsePromptTokenCount").and_then(i64_of),
            cached_content_token_count: member(&pairs, "cachedContentTokenCount").and_then(i64_of),
            prompt_tokens_details: member(&pairs, "promptTokensDetails").map(value_of),
            candidates_tokens_details: member(&pairs, "candidatesTokensDetails").map(value_of),
            extra: unknown_pairs(pairs, Self::KNOWN),
        })
    }

    pub fn to_value(&self) -> Value {
        let mut map = Map::new();
        put_integer(&mut map, "promptTokenCount", self.prompt_token_count);
        put_integer(
            &mut map,
            "candidatesTokenCount",
            self.candidates_token_count,
        );
        put_integer(&mut map, "totalTokenCount", self.total_token_count);
        put_integer(&mut map, "thoughtsTokenCount", self.thoughts_token_count);
        put_integer(
            &mut map,
            "toolUsePromptTokenCount",
            self.tool_use_prompt_token_count,
        );
        put_integer(
            &mut map,
            "cachedContentTokenCount",
            self.cached_content_token_count,
        );
        if let Some(details) = &self.prompt_tokens_details {
            map.insert("promptTokensDetails".into(), details.clone());
        }
        if let Some(details) = &self.candidates_tokens_details {
            map.insert("candidatesTokensDetails".into(), details.clone());
        }
        apply_extra(&mut map, &self.extra);
        Value::Object(map)
    }
}

// FromText delegates to each type's inherent constructor.
impl FromText for Request {
    fn from_text(text: &str) -> Result<Self, Error> {
        Request::from_text(text)
    }
}
impl FromText for Content {
    fn from_text(text: &str) -> Result<Self, Error> {
        Content::from_text(text)
    }
}
impl FromText for Blob {
    fn from_text(text: &str) -> Result<Self, Error> {
        Blob::from_text(text)
    }
}
impl FromText for FileData {
    fn from_text(text: &str) -> Result<Self, Error> {
        FileData::from_text(text)
    }
}
impl FromText for FunctionCall {
    fn from_text(text: &str) -> Result<Self, Error> {
        FunctionCall::from_text(text)
    }
}
impl FromText for FunctionResponse {
    fn from_text(text: &str) -> Result<Self, Error> {
        FunctionResponse::from_text(text)
    }
}
impl FromText for Part {
    fn from_text(text: &str) -> Result<Self, Error> {
        Part::from_text(text)
    }
}
impl FromText for Tool {
    fn from_text(text: &str) -> Result<Self, Error> {
        Tool::from_text(text)
    }
}
impl FromText for FunctionDeclaration {
    fn from_text(text: &str) -> Result<Self, Error> {
        FunctionDeclaration::from_text(text)
    }
}
impl FromText for ToolConfig {
    fn from_text(text: &str) -> Result<Self, Error> {
        ToolConfig::from_text(text)
    }
}
impl FromText for FunctionCallingConfig {
    fn from_text(text: &str) -> Result<Self, Error> {
        FunctionCallingConfig::from_text(text)
    }
}
impl FromText for GenerationConfig {
    fn from_text(text: &str) -> Result<Self, Error> {
        GenerationConfig::from_text(text)
    }
}
impl FromText for ThinkingConfig {
    fn from_text(text: &str) -> Result<Self, Error> {
        ThinkingConfig::from_text(text)
    }
}
impl FromText for Response {
    fn from_text(text: &str) -> Result<Self, Error> {
        Response::from_text(text)
    }
}
impl FromText for Candidate {
    fn from_text(text: &str) -> Result<Self, Error> {
        Candidate::from_text(text)
    }
}
impl FromText for PromptFeedback {
    fn from_text(text: &str) -> Result<Self, Error> {
        PromptFeedback::from_text(text)
    }
}
impl FromText for UsageMetadata {
    fn from_text(text: &str) -> Result<Self, Error> {
        UsageMetadata::from_text(text)
    }
}

// Serialize a wire type directly from its typed fields, so that opaque
// RawValue fields are written verbatim and no intermediate Value tree is
// built. Every known key names its field and a presence marker: `some` for
// Option, `nonempty` for strings/vectors, and `always` for mandatory fields.
// `extra` carries unknown members (already raw) when the type has them. Use
// this for every type that owns a RawValue field, directly or through a
// nested type.
macro_rules! wire_present {
    (some, $value:expr) => {
        $value.is_some()
    };
    (nonempty, $value:expr) => {
        !$value.is_empty()
    };
    (always, $value:expr) => {{
        let _ = $value;
        true
    }};
}

macro_rules! wire_serialize_fields {
    ($name:ident, { $($key:literal => $field:ident : $kind:ident),+ $(,)? }) => {
        impl Serialize for $name {
            fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
                use serde::ser::SerializeMap;
                let count = 0usize $(+ if wire_present!($kind, self.$field) { 1 } else { 0 })+;
                let mut map = serializer.serialize_map(Some(count))?;
                $(
                    if wire_present!($kind, self.$field) {
                        map.serialize_entry($key, &self.$field)?;
                    }
                )+
                map.end()
            }
        }
    };
    ($name:ident, { $($key:literal => $field:ident : $kind:ident),+ $(,)? }, extra: $extra:ident) => {
        impl Serialize for $name {
            fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
                use serde::ser::SerializeMap;
                let mut count = 0usize $(+ if wire_present!($kind, self.$field) { 1 } else { 0 })+;
                count += self.$extra.len();
                let mut map = serializer.serialize_map(Some(count))?;
                $(
                    if wire_present!($kind, self.$field) {
                        map.serialize_entry($key, &self.$field)?;
                    }
                )+
                for (key, raw) in &self.$extra {
                    map.serialize_entry(key, raw)?;
                }
                map.end()
            }
        }
    };
}

macro_rules! wire_deserialize {
    ($name:ident) => {
        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
                let raw = Box::<RawValue>::deserialize(deserializer)?;
                let text = object_text(&raw, stringify!($name)).map_err(D::Error::custom)?;
                $name::from_text(&text).map_err(D::Error::custom)
            }
        }
    };
}

wire_deserialize!(Request);
wire_serialize_fields!(Request, {
    "contents" => contents : nonempty,
    "systemInstruction" => system_instruction : some,
    "tools" => tools : nonempty,
    "toolConfig" => tool_config : some,
    "generationConfig" => generation_config : some,
    "safetySettings" => safety_settings : some,
    "model" => model : nonempty,
});

wire_deserialize!(Content);
wire_serialize_fields!(Content, {
    "role" => role : nonempty,
    "parts" => parts : always,
}, extra: extra);

wire_type!(Blob);
wire_type!(FileData);

wire_deserialize!(FunctionCall);
wire_serialize_fields!(FunctionCall, {
    "id" => id : nonempty,
    "name" => name : always,
    "args" => args : some,
}, extra: extra);

wire_deserialize!(FunctionResponse);
wire_serialize_fields!(FunctionResponse, {
    "id" => id : nonempty,
    "name" => name : always,
    "response" => response : some,
    "parts" => parts : nonempty,
}, extra: extra);

wire_deserialize!(Part);
wire_serialize_fields!(Part, {
    "text" => text : some,
    "thought" => thought : some,
    "thoughtSignature" => thought_signature : some,
    "inlineData" => inline_data : some,
    "fileData" => file_data : some,
    "functionCall" => function_call : some,
    "functionResponse" => function_response : some,
    "executableCode" => executable_code : some,
    "codeExecutionResult" => code_execution_result : some,
    "toolCall" => tool_call : some,
    "toolResponse" => tool_response : some,
}, extra: extra);

impl<'de> Deserialize<'de> for Tool {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let raw = Box::<RawValue>::deserialize(deserializer)?;
        let text = object_text(&raw, "Tool").map_err(D::Error::custom)?;
        Tool::from_text(&text).map_err(D::Error::custom)
    }
}

impl Serialize for Tool {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        // Serialize declarations through their own impl so a matching schema
        // source is spliced. `to_value` would parse that text back into a map.
        use serde::ser::SerializeMap;
        let mut count = usize::from(!self.function_declarations.is_empty());
        count += self.members.len();
        let mut map = serializer.serialize_map(Some(count))?;
        if !self.function_declarations.is_empty() {
            map.serialize_entry("functionDeclarations", &self.function_declarations)?;
        }
        for (key, raw) in &self.members {
            map.serialize_entry(key, raw)?;
        }
        map.end()
    }
}

fn schema_source(raw: &Option<String>, value: &Option<Value>) -> Option<String> {
    match (raw, value) {
        (Some(raw), Some(value))
            if serde_json::from_str::<Value>(raw).ok().as_ref() == Some(value) =>
        {
            Some(raw.clone())
        }
        (_, Some(value)) => serde_json::to_string(value).ok(),
        _ => None,
    }
}

impl<'de> Deserialize<'de> for FunctionDeclaration {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let raw = Box::<RawValue>::deserialize(deserializer)?;
        let text = object_text(&raw, "FunctionDeclaration").map_err(D::Error::custom)?;
        FunctionDeclaration::from_text(&text).map_err(D::Error::custom)
    }
}

impl Serialize for FunctionDeclaration {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        // Keys stay in the alphabetical order `to_value` produced. A retained
        // schema source is spliced in so its tokens and member order survive.
        let mut pairs: Vec<(String, Box<RawValue>)> = Vec::new();
        let mut push = |key: &str, text: String| -> Result<(), S::Error> {
            pairs.push((
                key.to_string(),
                RawValue::from_string(text).map_err(serde::ser::Error::custom)?,
            ));
            Ok(())
        };
        push(
            "name",
            serde_json::to_string(&self.name).map_err(serde::ser::Error::custom)?,
        )?;
        if let Some(description) = &self.description {
            push(
                "description",
                serde_json::to_string(description).map_err(serde::ser::Error::custom)?,
            )?;
        }
        if let Some(text) = schema_source(&self.parameters_raw, &self.parameters) {
            push("parameters", text)?;
        }
        if let Some(text) = schema_source(
            &self.parameters_json_schema_raw,
            &self.parameters_json_schema,
        ) {
            push("parametersJsonSchema", text)?;
        }
        if let Some(value) = &self.response {
            push(
                "response",
                serde_json::to_string(value).map_err(serde::ser::Error::custom)?,
            )?;
        }
        if let Some(value) = &self.response_json_schema {
            push(
                "responseJsonSchema",
                serde_json::to_string(value).map_err(serde::ser::Error::custom)?,
            )?;
        }
        for (key, raw) in &self.extra {
            pairs.push((key.clone(), raw.clone()));
        }
        pairs.sort_by(|left, right| left.0.cmp(&right.0));
        use serde::ser::SerializeMap;
        let mut map = serializer.serialize_map(Some(pairs.len()))?;
        for (key, raw) in &pairs {
            map.serialize_entry(key, raw)?;
        }
        map.end()
    }
}

wire_type!(ToolConfig);
wire_type!(FunctionCallingConfig);

wire_deserialize!(GenerationConfig);
wire_serialize_fields!(GenerationConfig, {
    "temperature" => temperature : some,
    "topP" => top_p : some,
    "topK" => top_k : some,
    "maxOutputTokens" => max_output_tokens : some,
    "stopSequences" => stop_sequences : nonempty,
    "candidateCount" => candidate_count : some,
    "seed" => seed : some,
    "presencePenalty" => presence_penalty : some,
    "frequencyPenalty" => frequency_penalty : some,
    "responseMimeType" => response_mime_type : nonempty,
    "responseSchema" => response_schema : some,
    "responseJsonSchema" => response_json_schema : some,
    "responseLogprobs" => response_logprobs : some,
    "logprobs" => logprobs : some,
    "thinkingConfig" => thinking_config : some,
}, extra: extra);

wire_type!(ThinkingConfig);

wire_deserialize!(Response);
wire_serialize_fields!(Response, {
    "responseId" => response_id : nonempty,
    "modelVersion" => model_version : nonempty,
    "candidates" => candidates : nonempty,
    "promptFeedback" => prompt_feedback : some,
    "usageMetadata" => usage_metadata : some,
    "modelStatus" => model_status : nonempty,
    "serviceTier" => service_tier : some,
}, extra: extra);

wire_deserialize!(Candidate);
wire_serialize_fields!(Candidate, {
    "index" => index : always,
    "content" => content : some,
    "finishReason" => finish_reason : nonempty,
    "finishMessage" => finish_message : nonempty,
    "safetyRatings" => safety_ratings : some,
    "citationMetadata" => citation_metadata : some,
    "groundingMetadata" => grounding_metadata : some,
    "urlContextMetadata" => url_context_metadata : some,
    "avgLogprobs" => avg_logprobs : some,
    "logprobsResult" => logprobs_result : some,
    "tokenCount" => token_count : some,
    "continuationToken" => continuation_token : nonempty,
}, extra: extra);

wire_type!(PromptFeedback);
wire_type!(UsageMetadata);

// PartialEq via the serialized form: RawValue boxes do not implement
// structural equality, and wire-level equality is JSON equality.
impl PartialEq for Request {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for Content {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for Blob {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for FileData {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for FunctionCall {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for FunctionResponse {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for Part {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for Tool {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for FunctionDeclaration {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for ToolConfig {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for FunctionCallingConfig {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for GenerationConfig {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for ThinkingConfig {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for Response {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for Candidate {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for PromptFeedback {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}
impl PartialEq for UsageMetadata {
    fn eq(&self, other: &Self) -> bool {
        self.to_value() == other.to_value()
    }
}

fn put_number(map: &mut Map<String, Value>, key: &str, value: Option<f64>) {
    if let Some(value) = value {
        map.insert(
            key.into(),
            serde_json::Number::from_f64(value)
                .map(Value::Number)
                .expect("finite number"),
        );
    }
}

fn put_integer(map: &mut Map<String, Value>, key: &str, value: Option<i64>) {
    if let Some(value) = value {
        map.insert(key.into(), Value::Number(value.into()));
    }
}
