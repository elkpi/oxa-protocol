//! Document-layer JSON codec (spec/01 §6). The `specVersion` property is a
//! property of the serialized document, not of the in-memory types: the
//! codec inserts it on encode and validates the const on decode.

use serde::Serialize;
use serde::de::DeserializeOwned;
use serde_json::Value;

use crate::signature::{
    TOOL_RESULT_STATUS_COMPLETED, TOOL_RESULT_STATUS_FAILED, TOOL_RESULT_STATUS_RUNNING,
};

/// The IR contract version emitted by this crate (spec/01 §6).
pub const SPEC_VERSION: &str = "0.3.0";

/// Codec and validation errors.
#[derive(Debug)]
pub enum Error {
    /// The JSON text is not valid JSON or does not match an IR shape.
    Json(serde_json::Error),
    /// The document carries no `specVersion` property.
    MissingSpecVersion,
    /// The document carries a `specVersion` other than [`SPEC_VERSION`].
    SpecVersionMismatch(String),
    /// A general validation error.
    Custom(String),
    /// Native annotations are forbidden in response and event content blocks.
    NativeForbidden(String),
    /// Document blocks are request-side only and forbidden in response content.
    DocumentForbidden(String),
}

impl std::fmt::Display for Error {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Error::Json(e) => write!(f, "IR JSON: {e}"),
            Error::MissingSpecVersion => write!(f, "IR document carries no specVersion"),
            Error::SpecVersionMismatch(got) => write!(
                f,
                "IR document specVersion {got:?}, want \"0.1.0\", \"0.2.0\", or \"0.3.0\""
            ),
            Error::Custom(msg) => write!(f, "{msg}"),
            Error::NativeForbidden(msg) => write!(f, "{msg}"),
            Error::DocumentForbidden(msg) => write!(f, "{msg}"),
        }
    }
}

impl std::error::Error for Error {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        match self {
            Error::Json(e) => Some(e),
            _ => None,
        }
    }
}

impl From<serde_json::Error> for Error {
    fn from(e: serde_json::Error) -> Self {
        Error::Json(e)
    }
}

fn check_no_native(val: &Value) -> Result<(), Error> {
    if let Value::Object(map) = val {
        if map.contains_key("native") {
            return Err(Error::NativeForbidden(
                "ir: native annotations are forbidden in response and event content blocks (spec/15)".into(),
            ));
        }
        if map.get("type").and_then(Value::as_str) == Some("web_search_call") {
            return Ok(());
        }
        for v in map.values() {
            check_no_native(v)?;
        }
    } else if let Value::Array(arr) = val {
        for v in arr {
            check_no_native(v)?;
        }
    }
    Ok(())
}

/// Rejects `document` blocks in response content: `DocumentBlock` is
/// request-side only (spec/01 §3.4). Only `Response` documents carry a
/// top-level `content` array.
fn check_no_document(val: &Value) -> Result<(), Error> {
    if let Value::Object(map) = val
        && let Some(Value::Array(content)) = map.get("content")
    {
        for block in content {
            if block.get("type").and_then(Value::as_str) == Some("compaction") {
                return Err(Error::Custom(
                    "ir: compaction blocks are request-side only".into(),
                ));
            }
            if block.get("type").and_then(Value::as_str) == Some("document") {
                return Err(Error::DocumentForbidden(
                    "ir: document blocks are request-side only and forbidden in response content (spec/01)"
                        .into(),
                ));
            }
        }
    }
    if let Some(events) = val.get("events").and_then(Value::as_array) {
        for event in events {
            if event
                .get("block")
                .and_then(|block| block.get("type"))
                .and_then(Value::as_str)
                == Some("compaction")
            {
                return Err(Error::Custom(
                    "ir: compaction blocks are request-side only".into(),
                ));
            }
        }
    }
    Ok(())
}

/// Rejects `tool_reference` blocks with an empty `tool_name`: the IR shape
/// requires a non-empty string (spec/01 s3.4, since 2.5.3).
fn check_audio_source(source: Option<&Value>) -> Result<(), Error> {
    let invalid = || Error::Custom("ir: invalid audio source (spec/19)".into());
    let source = source.and_then(Value::as_object).ok_or_else(invalid)?;
    let field = |key| source.get(key).and_then(Value::as_str);
    let media_ok = field("media_type").is_some_and(|media| {
        media.len() > 6 && media.as_bytes()[..6].eq_ignore_ascii_case(b"audio/")
    });
    let allowed = match field("type") {
        Some("inline") if media_ok && field("data").is_some_and(|v| !v.is_empty()) => {
            &["type", "media_type", "data"][..]
        }
        Some("reference") if field("value").is_some_and(|v| !v.is_empty()) => {
            match (field("provider"), field("reference_type")) {
                (Some("openai"), Some("file_id"))
                    if !source.contains_key("media_type") || media_ok => {}
                (Some("google"), Some("file_uri")) if media_ok => {}
                _ => return Err(invalid()),
            }
            &["type", "provider", "reference_type", "value", "media_type"][..]
        }
        _ => return Err(invalid()),
    };
    if source.keys().any(|key| !allowed.contains(&key.as_str())) {
        return Err(invalid());
    }
    Ok(())
}

fn check_block_shapes(document: &Value) -> Result<(), Error> {
    fn check_blocks(blocks: &Value, allow_audio: bool) -> Result<(), Error> {
        if let Some(blocks) = blocks.as_array() {
            for block in blocks {
                check_block(block, allow_audio)?;
            }
        }
        Ok(())
    }

    fn check_block(block: &Value, allow_audio: bool) -> Result<(), Error> {
        match block.get("type").and_then(Value::as_str) {
            Some("text") | Some("refusal") => {
                if let Some(phase) = block.get("phase").and_then(Value::as_str)
                    && !crate::standard_fields::valid_message_phase(phase)
                {
                    return Err(Error::Custom(format!(
                        "ir: unknown message phase {phase:?}"
                    )));
                }
            }
            Some("thinking") => {
                if let Some(kind) = block.get("kind").and_then(Value::as_str)
                    && !crate::standard_fields::valid_thinking_kind(kind)
                {
                    return Err(Error::Custom(format!("ir: unknown thinking kind {kind:?}")));
                }
            }
            Some("compaction") => {
                if block
                    .get("content")
                    .is_some_and(|v| !v.is_null() && v.as_str().is_none_or(str::is_empty))
                {
                    return Err(Error::Custom(
                        "ir: compaction content must be nonempty string or null".into(),
                    ));
                }
                for key in ["signature", "encrypted_content"] {
                    if block.get(key).is_some_and(|v| !v.is_string()) {
                        return Err(Error::Custom(format!(
                            "ir: compaction {key} must be a string"
                        )));
                    }
                }
                if block.get("tool_changes").is_some_and(|v| !v.is_array()) {
                    return Err(Error::Custom(
                        "ir: compaction tool_changes must be an array".into(),
                    ));
                }
            }
            Some("tool_reference") => {
                if !block
                    .get("tool_name")
                    .and_then(Value::as_str)
                    .is_some_and(|name| !name.is_empty())
                {
                    return Err(Error::Custom(
                        "ir: tool_reference tool_name is required".into(),
                    ));
                }
            }
            Some("audio") => {
                if !allow_audio {
                    return Err(Error::Custom(
                        "ir: audio is permitted only in user request content (spec/19)".into(),
                    ));
                }
                check_audio_source(block.get("source"))?;
            }
            Some("tool_result") => {
                if let Some(content) = block.get("content") {
                    check_blocks(content, allow_audio)?;
                }
                let status = block.get("status").and_then(Value::as_str).unwrap_or("");
                let is_error = block
                    .get("is_error")
                    .and_then(Value::as_bool)
                    .unwrap_or(false);
                match status {
                    "" => {}
                    TOOL_RESULT_STATUS_FAILED if !is_error => {
                        return Err(Error::Custom(
                            "ir: tool_result status \"failed\" implies is_error".into(),
                        ));
                    }
                    TOOL_RESULT_STATUS_RUNNING | TOOL_RESULT_STATUS_COMPLETED if is_error => {
                        return Err(Error::Custom(format!(
                            "ir: tool_result status {status:?} conflicts with is_error"
                        )));
                    }
                    TOOL_RESULT_STATUS_FAILED
                    | TOOL_RESULT_STATUS_RUNNING
                    | TOOL_RESULT_STATUS_COMPLETED => {}
                    other => {
                        return Err(Error::Custom(format!(
                            "ir: invalid tool_result status {other:?}"
                        )));
                    }
                }
            }
            Some("custom_tool_result") => {
                if let Some(output) = block.get("output") {
                    check_blocks(output, allow_audio)?;
                }
                let status = block.get("status").and_then(Value::as_str).unwrap_or("");
                if !matches!(
                    status,
                    "" | TOOL_RESULT_STATUS_RUNNING
                        | TOOL_RESULT_STATUS_COMPLETED
                        | TOOL_RESULT_STATUS_FAILED
                ) {
                    return Err(Error::Custom(format!(
                        "ir: invalid custom_tool_result status {status:?}"
                    )));
                }
            }
            _ => {}
        }
        Ok(())
    }

    if let Some(messages) = document.get("messages").and_then(Value::as_array) {
        for message in messages {
            if let Some(content) = message.get("content") {
                check_blocks(
                    content,
                    message.get("role").and_then(Value::as_str) == Some("user"),
                )?;
            }
        }
    }
    if let Some(content) = document.get("content") {
        check_blocks(content, false)?;
    }
    if let Some(events) = document.get("events").and_then(Value::as_array) {
        for event in events {
            if event.get("type").and_then(Value::as_str) == Some("content_block_start")
                && let Some(block) = event.get("block")
            {
                check_block(block, false)?;
            }
        }
    }
    Ok(())
}

fn validate_citation_value(val_str: &str) -> Result<(), Error> {
    if val_str.is_empty() {
        return Err(Error::Custom("ir: citation value cannot be empty".into()));
    }
    let val: serde_json::Value = serde_json::from_str(val_str)
        .map_err(|e| Error::Custom(format!("ir: citation value must be a JSON object: {e}")))?;
    let Some(map) = val.as_object() else {
        return Err(Error::Custom(
            "ir: citation value must be a JSON object".into(),
        ));
    };
    let Some(cite_type) = map.get("type").and_then(|v| v.as_str()) else {
        return Err(Error::Custom(
            "ir: citation value requires type field".into(),
        ));
    };
    match cite_type {
        "char_location" => {
            for k in map.keys() {
                if ![
                    "type",
                    "cited_text",
                    "document_index",
                    "document_title",
                    "start_char_index",
                    "end_char_index",
                    "file_id",
                ]
                .contains(&k.as_str())
                {
                    return Err(Error::Custom(format!(
                        "ir: unknown property {k:?} on char_location citation"
                    )));
                }
            }
            if !map.get("cited_text").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: char_location requires cited_text".into(),
                ));
            }
            if !map
                .get("document_index")
                .is_some_and(|v| v.as_i64().is_some_and(|n| n >= 0))
            {
                return Err(Error::Custom(
                    "ir: char_location requires document_index >= 0".into(),
                ));
            }
            if !map
                .get("document_title")
                .is_some_and(|v| v.is_null() || v.is_string())
            {
                return Err(Error::Custom(
                    "ir: char_location requires document_title".into(),
                ));
            }
            let start = map.get("start_char_index").and_then(|v| v.as_i64());
            let end = map.get("end_char_index").and_then(|v| v.as_i64());
            if start.is_none() || start.unwrap() < 0 {
                return Err(Error::Custom(
                    "ir: char_location requires start_char_index >= 0".into(),
                ));
            }
            if end.is_none() || end.unwrap() <= start.unwrap() {
                return Err(Error::Custom(
                    "ir: char_location requires end_char_index > start_char_index".into(),
                ));
            }
        }
        "page_location" => {
            for k in map.keys() {
                if ![
                    "type",
                    "cited_text",
                    "document_index",
                    "document_title",
                    "start_page_number",
                    "end_page_number",
                    "file_id",
                ]
                .contains(&k.as_str())
                {
                    return Err(Error::Custom(format!(
                        "ir: unknown property {k:?} on page_location citation"
                    )));
                }
            }
            if !map.get("cited_text").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: page_location requires cited_text".into(),
                ));
            }
            if !map
                .get("document_index")
                .is_some_and(|v| v.as_i64().is_some_and(|n| n >= 0))
            {
                return Err(Error::Custom(
                    "ir: page_location requires document_index >= 0".into(),
                ));
            }
            if !map
                .get("document_title")
                .is_some_and(|v| v.is_null() || v.is_string())
            {
                return Err(Error::Custom(
                    "ir: page_location requires document_title".into(),
                ));
            }
            let start = map.get("start_page_number").and_then(|v| v.as_i64());
            let end = map.get("end_page_number").and_then(|v| v.as_i64());
            if start.is_none() || start.unwrap() < 1 {
                return Err(Error::Custom(
                    "ir: page_location requires start_page_number >= 1".into(),
                ));
            }
            if end.is_none() || end.unwrap() < start.unwrap() {
                return Err(Error::Custom(
                    "ir: page_location requires end_page_number >= start_page_number".into(),
                ));
            }
        }
        "content_block_location" => {
            for k in map.keys() {
                if ![
                    "type",
                    "cited_text",
                    "document_index",
                    "document_title",
                    "start_block_index",
                    "end_block_index",
                    "file_id",
                ]
                .contains(&k.as_str())
                {
                    return Err(Error::Custom(format!(
                        "ir: unknown property {k:?} on content_block_location citation"
                    )));
                }
            }
            if !map.get("cited_text").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: content_block_location requires cited_text".into(),
                ));
            }
            if !map
                .get("document_index")
                .is_some_and(|v| v.as_i64().is_some_and(|n| n >= 0))
            {
                return Err(Error::Custom(
                    "ir: content_block_location requires document_index >= 0".into(),
                ));
            }
            if !map
                .get("document_title")
                .is_some_and(|v| v.is_null() || v.is_string())
            {
                return Err(Error::Custom(
                    "ir: content_block_location requires document_title".into(),
                ));
            }
            let start = map.get("start_block_index").and_then(|v| v.as_i64());
            let end = map.get("end_block_index").and_then(|v| v.as_i64());
            if start.is_none() || start.unwrap() < 0 {
                return Err(Error::Custom(
                    "ir: content_block_location requires start_block_index >= 0".into(),
                ));
            }
            if end.is_none() || end.unwrap() <= start.unwrap() {
                return Err(Error::Custom(
                    "ir: content_block_location requires end_block_index > start_block_index"
                        .into(),
                ));
            }
        }
        "web_search_result_location" => {
            for k in map.keys() {
                if !["type", "cited_text", "encrypted_index", "title", "url"].contains(&k.as_str())
                {
                    return Err(Error::Custom(format!(
                        "ir: unknown property {k:?} on web_search_result_location citation"
                    )));
                }
            }
            if !map.get("cited_text").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: web_search_result_location requires cited_text".into(),
                ));
            }
            if !map.get("encrypted_index").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: web_search_result_location requires encrypted_index".into(),
                ));
            }
            if !map
                .get("title")
                .is_some_and(|v| v.is_null() || v.is_string())
            {
                return Err(Error::Custom(
                    "ir: web_search_result_location requires title".into(),
                ));
            }
            if !map.get("url").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: web_search_result_location requires url".into(),
                ));
            }
        }
        "search_result_location" => {
            for k in map.keys() {
                if ![
                    "type",
                    "cited_text",
                    "search_result_index",
                    "source",
                    "title",
                    "start_block_index",
                    "end_block_index",
                ]
                .contains(&k.as_str())
                {
                    return Err(Error::Custom(format!(
                        "ir: unknown property {k:?} on search_result_location citation"
                    )));
                }
            }
            if !map.get("cited_text").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: search_result_location requires cited_text".into(),
                ));
            }
            if !map
                .get("search_result_index")
                .is_some_and(|v| v.as_i64().is_some_and(|n| n >= 0))
            {
                return Err(Error::Custom(
                    "ir: search_result_location requires search_result_index >= 0".into(),
                ));
            }
            if !map.get("source").is_some_and(|v| v.is_string()) {
                return Err(Error::Custom(
                    "ir: search_result_location requires source".into(),
                ));
            }
            if !map
                .get("title")
                .is_some_and(|v| v.is_null() || v.is_string())
            {
                return Err(Error::Custom(
                    "ir: search_result_location requires title".into(),
                ));
            }
            let start = map.get("start_block_index").and_then(|v| v.as_i64());
            let end = map.get("end_block_index").and_then(|v| v.as_i64());
            if start.is_none() || start.unwrap() < 0 {
                return Err(Error::Custom(
                    "ir: search_result_location requires start_block_index >= 0".into(),
                ));
            }
            if end.is_none() || end.unwrap() <= start.unwrap() {
                return Err(Error::Custom(
                    "ir: search_result_location requires end_block_index > start_block_index"
                        .into(),
                ));
            }
        }
        _ => {
            return Err(Error::Custom(format!(
                "ir: unknown citation type {cite_type:?}"
            )));
        }
    }
    Ok(())
}

fn validate_citation(src: &str, val_str: &str) -> Result<(), Error> {
    match src {
        "anthropic" => validate_citation_value(val_str),
        "openai" => {
            if val_str.is_empty() {
                return Err(Error::Custom("ir: citation value cannot be empty".into()));
            }
            let obj: Value = serde_json::from_str(val_str).map_err(|e| {
                Error::Custom(format!("ir: citation value must be a JSON object: {e}"))
            })?;
            let Value::Object(map) = obj else {
                return Err(Error::Custom(
                    "ir: citation value must be a JSON object".into(),
                ));
            };
            let Some(Value::String(cite_type)) = map.get("type") else {
                return Err(Error::Custom(
                    "ir: citation value requires type field".into(),
                ));
            };
            if cite_type.is_empty() {
                return Err(Error::Custom(
                    "ir: citation type must be a non-empty string".into(),
                ));
            }
            Ok(())
        }
        _ => Err(Error::Custom(format!(
            "ir: unknown citation source {src:?}"
        ))),
    }
}

fn check_citations(val: &Value) -> Result<(), Error> {
    if let Value::Object(map) = val {
        if map.get("type").and_then(Value::as_str) == Some("web_search_call") {
            return Ok(());
        }
        if let Some(Value::Array(cites)) = map.get("citations") {
            for c in cites {
                if let Some(src) = c.get("source").and_then(Value::as_str) {
                    if src != "anthropic" && src != "openai" {
                        return Err(Error::Custom(format!(
                            "ir: unknown citation source {src:?}"
                        )));
                    }
                    if let Some(v) = c.get("value").and_then(Value::as_str) {
                        validate_citation(src, v)?;
                    }
                }
            }
        }
        if let Some(delta) = map.get("delta")
            && delta.get("type").and_then(Value::as_str) == Some("citation_delta")
            && let Some(c) = delta.get("citation")
            && let Some(src) = c.get("source").and_then(Value::as_str)
        {
            if src != "anthropic" && src != "openai" {
                return Err(Error::Custom(format!(
                    "ir: unknown citation source {src:?}"
                )));
            }
            if let Some(v) = c.get("value").and_then(Value::as_str) {
                validate_citation(src, v)?;
            }
        }
        for v in map.values() {
            check_citations(v)?;
        }
    } else if let Value::Array(arr) = val {
        for v in arr {
            check_citations(v)?;
        }
    }
    Ok(())
}

fn check_params(val: &Value) -> Result<(), Error> {
    if let Some(verb) = val
        .get("params")
        .and_then(Value::as_object)
        .and_then(|params| params.get("verbosity"))
        && (verb.is_null()
            || !verb
                .as_str()
                .is_some_and(|s| s == "low" || s == "medium" || s == "high"))
    {
        return Err(Error::Custom("ir: invalid params.verbosity".into()));
    }
    Ok(())
}

fn check_system(val: &Value) -> Result<(), Error> {
    if let Some(system) = val.get("system").and_then(Value::as_array) {
        for s in system {
            if let Some(role) = s.get("role")
                && (role.is_null() || role.as_str() != Some("developer"))
            {
                return Err(Error::Custom("ir: invalid system role".into()));
            }
        }
    }
    if let Some(messages) = val.get("messages").and_then(Value::as_array) {
        for m in messages {
            if let Some(content) = m.get("content").and_then(Value::as_array) {
                for b in content {
                    if b.get("role").is_some() {
                        return Err(Error::Custom(
                            "ir: role is only permitted on system blocks".into(),
                        ));
                    }
                }
            }
        }
    }
    Ok(())
}

fn check_metadata(val: &Value) -> Result<(), Error> {
    if let Some(metadata) = val.get("metadata").and_then(Value::as_object) {
        for (key, v) in metadata {
            if key.is_empty() {
                return Err(Error::Custom("ir: metadata key cannot be empty".into()));
            }
            if !v.is_string() {
                return Err(Error::Custom(format!(
                    "ir: metadata.{key} must be a string"
                )));
            }
        }
    }
    Ok(())
}

fn check_resumption(document: &Value) -> Result<(), Error> {
    let check = |value: &Value| -> Result<(), Error> {
        let Some(obj) = value.as_object() else {
            return Err(Error::Custom("ir: resumption must be an object".into()));
        };
        for key in obj.keys() {
            if key != "type" && key != "token" {
                return Err(Error::Custom(format!(
                    "ir: unknown resumption member {key:?}"
                )));
            }
        }
        match obj.get("type") {
            Some(Value::String(kind)) if !kind.is_empty() => {}
            _ => {
                return Err(Error::Custom(
                    "ir: resumption type must be a non-empty string".into(),
                ));
            }
        }
        if let Some(token) = obj.get("token")
            && !token.is_string()
        {
            return Err(Error::Custom(
                "ir: resumption token must be a string".into(),
            ));
        }
        Ok(())
    };
    if let Some(resumption) = document.get("resumption") {
        check(resumption)?;
    }
    if let Some(events) = document.get("events").and_then(Value::as_array) {
        for event in events {
            if let Some(resumption) = event.get("resumption") {
                check(resumption)?;
            }
        }
    }
    Ok(())
}

/// Validates every usage object in the document through the shared IR usage
/// invariants (spec/01 §4.2): non-negative counts, `input_tokens_details`
/// implies `cached_tokens`, `output_tokens_details` implies `reasoning_tokens`.
fn check_usage(document: &Value) -> Result<(), Error> {
    let validate = |usage: &Value| -> Result<(), Error> {
        let parsed: crate::Usage = serde_json::from_value(usage.clone()).map_err(|error| {
            Error::Custom(format!("ir: usage does not match the IR shape: {error}"))
        })?;
        crate::standard_fields::validate_usage(&parsed).map_err(Error::Custom)
    };
    if let Some(usage) = document.get("usage")
        && !usage.is_null()
    {
        validate(usage)?;
    }
    if let Some(events) = document.get("events").and_then(Value::as_array) {
        for event in events {
            if let Some(usage) = event.get("usage")
                && !usage.is_null()
            {
                validate(usage)?;
            }
        }
    }
    Ok(())
}

/// Serializes one IR document (`Request`, `Response`, or `EventStream`) to
/// its JSON form, inserting the `specVersion` property.
pub fn to_json<T: Serialize>(value: &T) -> Result<String, Error> {
    let mut document = serde_json::to_value(value)?;
    if document.get("content").is_some() || document.get("events").is_some() {
        check_no_native(&document)?;
    }
    check_no_document(&document)?;
    check_block_shapes(&document)?;
    check_usage(&document)?;
    check_resumption(&document)?;
    if document.get("messages").is_some() {
        let request: crate::Request = serde_json::from_str(&serde_json::to_string(&document)?)?;
        crate::validate_tool_availability(&request)?;
        crate::validate_custom_conversation(&request)?;
    }
    check_citations(&document)?;
    check_params(&document)?;
    check_system(&document)?;
    check_metadata(&document)?;
    crate::web_search::check_web_search_blocks(&document)?;
    let object = document.as_object_mut().ok_or(Error::MissingSpecVersion)?;
    object.insert(
        "specVersion".to_string(),
        Value::String(SPEC_VERSION.to_string()),
    );
    Ok(serde_json::to_string(&document)?)
}

/// Deserializes one IR document from its JSON form, validating the
/// `specVersion` const first.
pub fn from_json<T: DeserializeOwned>(json: &str) -> Result<T, Error> {
    crate::reject_duplicate_keys(json)
        .map_err(|error| Error::Custom(format!("IR JSON: {error}")))?;
    let document: Value = serde_json::from_str(json)?;
    if document.get("content").is_some() || document.get("events").is_some() {
        check_no_native(&document)?;
    }
    check_no_document(&document)?;
    check_block_shapes(&document)?;
    check_usage(&document)?;
    check_resumption(&document)?;
    if document.get("messages").is_some() {
        let request: crate::Request = serde_json::from_str(&serde_json::to_string(&document)?)?;
        crate::validate_tool_availability(&request)?;
        crate::validate_custom_conversation(&request)?;
    }
    check_citations(&document)?;
    check_params(&document)?;
    check_system(&document)?;
    check_metadata(&document)?;
    crate::web_search::check_web_search_blocks(&document)?;
    if let Some(format) = document
        .get("params")
        .and_then(|p| p.get("response_format"))
        && format.get("type").and_then(Value::as_str) == Some("json_schema")
        && let Some(name) = format.get("name")
        && name.as_str().is_none_or(str::is_empty)
    {
        return Err(Error::Custom(
            "params.response_format name must be non-empty when present".into(),
        ));
    }
    match document.get("specVersion") {
        None => Err(Error::MissingSpecVersion),
        Some(v) if v == "0.1.0" || v == "0.2.0" || v == "0.3.0" => Ok(serde_json::from_str(json)?),
        Some(other) => Err(Error::SpecVersionMismatch(
            other.as_str().unwrap_or_default().to_string(),
        )),
    }
}
