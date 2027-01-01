//! Normalization rules N-AN-1 through N-AN-6 (spec/12 §5) and the shared
//! INV-1 input helpers.

use std::collections::BTreeSet;

use serde_json::value::RawValue;

use oxa_ir::{
    Block, Loss, LossReason, SystemBlock, TOOL_RESULT_STATUS_COMPLETED, TOOL_RESULT_STATUS_FAILED,
    TOOL_RESULT_STATUS_RUNNING, ToolChoice, ToolChoiceMode,
};

use crate::error::Error;
use crate::types::{
    BLOCK_TYPE_DOCUMENT, BLOCK_TYPE_IMAGE, BLOCK_TYPE_REDACTED_THINKING, BLOCK_TYPE_TEXT,
    BLOCK_TYPE_THINKING, BLOCK_TYPE_TOOL_RESULT, BLOCK_TYPE_TOOL_USE, BlockWire, ContentValue,
    SOURCE_TYPE_BASE64, SOURCE_TYPE_CONTENT, SOURCE_TYPE_FILE, SOURCE_TYPE_TEXT, SOURCE_TYPE_URL,
    SystemBlockWire, TOOL_CHOICE_TYPE_ANY, TOOL_CHOICE_TYPE_AUTO, TOOL_CHOICE_TYPE_NONE,
    TOOL_CHOICE_TYPE_TOOL, ToolChoiceWire,
};

pub(crate) fn extract_custom_input(raw: &str) -> Option<String> {
    let value: serde_json::Value = serde_json::from_str(raw).ok()?;
    let obj = value.as_object()?;
    if obj.len() == 1
        && let Some(serde_json::Value::String(s)) = obj.get("input")
    {
        return Some(s.clone());
    }
    None
}

pub(crate) fn loss(
    path: impl Into<String>,
    field: impl Into<String>,
    reason: LossReason,
    detail: impl Into<String>,
) -> Loss {
    Loss {
        path: path.into(),
        field: field.into(),
        reason,
        detail: detail.into(),
    }
}

/// Converts a wire `tool_use.input` raw JSON object into the IR string form
/// (INV-1): the exact source bytes become the string payload. The object
/// bytes are never parsed or re-serialized as an object.
pub(crate) fn input_to_ir_string(raw: &RawValue) -> String {
    raw.get().to_string()
}

/// Converts an IR `tool_use.input` string back into the raw JSON object bytes
/// it carries, verbatim (INV-1). The payload must be a JSON object.
pub(crate) fn input_from_ir_string(input: &str, path: &str) -> Result<Box<RawValue>, Error> {
    if input.is_empty() {
        return Err(Error::new("anthropic: tool_use input is required"));
    }
    let raw = RawValue::from_string(input.to_string())
        .map_err(|_| Error::new(format!("anthropic: {path}.input is not valid JSON")))?;
    require_json_object(raw.get(), &format!("{path}.input"))?;
    Ok(raw)
}

/// Requires the raw JSON text to be one JSON object (Go `requireJSONObject`).
fn canonical_json_text(value: &serde_json::Value, path: &str) -> Result<String, Error> {
    match value {
        serde_json::Value::Array(_) | serde_json::Value::Object(_) => {}
        _ => {
            return Err(Error::new(format!(
                "anthropic: {path} must be a JSON array or object"
            )));
        }
    }
    serde_json::to_string(&sorted_json(value))
        .map_err(|e| Error::new(format!("anthropic: {path}: {e}")))
}

fn sorted_json(value: &serde_json::Value) -> serde_json::Value {
    match value {
        serde_json::Value::Array(items) => {
            serde_json::Value::Array(items.iter().map(sorted_json).collect())
        }
        serde_json::Value::Object(map) if !map.contains_key("$serde_json::private::Number") => {
            let mut keys: Vec<&String> = map.keys().collect();
            keys.sort();
            let mut sorted = serde_json::Map::new();
            for key in keys {
                sorted.insert(key.clone(), sorted_json(&map[key]));
            }
            serde_json::Value::Object(sorted)
        }
        other => other.clone(),
    }
}

pub(crate) fn require_json_object(raw: &str, path: &str) -> Result<(), Error> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err(Error::new(format!("anthropic: {path} is required")));
    }
    if !trimmed.starts_with('{') || !trimmed.ends_with('}') {
        return Err(Error::new(format!(
            "anthropic: {path} must be a JSON object"
        )));
    }
    Ok(())
}

/// Decodes wire system content: a string becomes one text block; the block
/// array form maps near-identically with cache_control losses.
pub(crate) fn decode_system(
    system: Option<&crate::types::SystemValue>,
) -> Result<(Vec<SystemBlock>, Vec<Loss>), Error> {
    let Some(system) = system else {
        return Ok((Vec::new(), Vec::new()));
    };
    match system {
        crate::types::SystemValue::Text(text) => Ok((
            vec![SystemBlock::Text {
                text: text.clone(),
                role: String::new(),
                native: Vec::new(),
            }],
            Vec::new(),
        )),
        crate::types::SystemValue::Blocks(blocks) => {
            let mut out = Vec::with_capacity(blocks.len());
            let mut losses = Vec::new();
            for (index, block) in blocks.iter().enumerate() {
                if block.kind != BLOCK_TYPE_TEXT {
                    return Err(Error::new(format!(
                        "anthropic: system[{index}]: unsupported block type {:?}",
                        block.kind
                    )));
                }
                let mut native = Vec::new();
                if let Some(ref cc) = block.cache_control {
                    let path = format!("system[{index}].cache_control");
                    let (canon, l) = crate::native::parse_cache_control(cc, &path);
                    if let Some(loss) = l {
                        losses.push(loss);
                    }
                    if let Some(val) = canon {
                        native.push(oxa_ir::NativeAnnotation {
                            source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
                            kind: oxa_ir::NATIVE_KIND_CACHE_CONTROL.into(),
                            value: val,
                            omission: Some(oxa_ir::NativeOmission {
                                field: "cache_control".into(),
                                reason: LossReason::UnmappedField,
                                detail: Some(crate::native::CACHE_CONTROL_LOSS_DETAIL.into()),
                            }),
                            projection: None,
                        });
                    }
                }
                out.push(SystemBlock::Text {
                    text: block.text.clone(),
                    role: String::new(),
                    native,
                });
            }
            Ok((out, losses))
        }
    }
}

/// Renders IR system blocks as the wire block array form.
pub(crate) fn encode_system(system: &[SystemBlock]) -> Vec<SystemBlockWire> {
    system
        .iter()
        .map(|block| match block {
            SystemBlock::Text { text, native, .. } => SystemBlockWire {
                kind: BLOCK_TYPE_TEXT.to_string(),
                text: text.clone(),
                cache_control: crate::native::get_block_cache_control(native),
            },
        })
        .collect()
}

pub(crate) fn decode_text_citations(
    raw: Option<&serde_json::Value>,
    path: &str,
    _is_request: bool,
) -> Result<(Option<Vec<oxa_ir::TextCitation>>, Vec<Loss>), Error> {
    let Some(raw_val) = raw else {
        return Ok((None, Vec::new()));
    };
    if raw_val.is_null() {
        return Ok((None, Vec::new()));
    }
    let Some(arr) = raw_val.as_array() else {
        return Err(Error::new(format!("anthropic: {path} must be an array")));
    };
    if arr.is_empty() {
        return Ok((None, Vec::new()));
    }
    let mut cites = Vec::new();
    let mut losses = Vec::new();
    for (i, elem) in arr.iter().enumerate() {
        let item_path = format!("{path}[{i}]");
        let Some(obj) = elem.as_object() else {
            return Err(Error::new(format!(
                "anthropic: {item_path} must be an object"
            )));
        };
        let Some(type_val) = obj.get("type") else {
            return Err(Error::new(format!(
                "anthropic: {item_path}.type is required"
            )));
        };
        if type_val.is_null() {
            return Err(Error::new(format!(
                "anthropic: {item_path}.type is required"
            )));
        }
        let Some(cite_type) = type_val.as_str() else {
            return Err(Error::new(format!(
                "anthropic: {item_path}.type must be a string"
            )));
        };
        let mut clean = serde_json::Map::new();
        clean.insert(
            "type".to_string(),
            serde_json::Value::String(cite_type.to_string()),
        );

        match cite_type {
            "char_location" => {
                let cited_text =
                    obj.get("cited_text")
                        .and_then(|v| v.as_str())
                        .ok_or_else(|| {
                            Error::new(format!(
                                "anthropic: {item_path}.cited_text must be a string"
                            ))
                        })?;
                clean.insert(
                    "cited_text".to_string(),
                    serde_json::Value::String(cited_text.to_string()),
                );

                let doc_idx = obj
                    .get("document_index")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.document_index must be a non-negative integer"
                        ))
                    })?;
                if doc_idx < 0 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.document_index must be a non-negative integer"
                    )));
                }
                clean.insert(
                    "document_index".to_string(),
                    serde_json::Value::Number(doc_idx.into()),
                );

                let doc_title = obj.get("document_title").ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.document_title is required"))
                })?;
                if !doc_title.is_null() && !doc_title.is_string() {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.document_title must be null or string"
                    )));
                }
                clean.insert("document_title".to_string(), doc_title.clone());

                let start = obj
                    .get("start_char_index")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.start_char_index must be a non-negative integer"
                        ))
                    })?;
                if start < 0 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.start_char_index must be a non-negative integer"
                    )));
                }
                clean.insert(
                    "start_char_index".to_string(),
                    serde_json::Value::Number(start.into()),
                );

                let end = obj
                    .get("end_char_index")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.end_char_index must be an integer"
                        ))
                    })?;
                if end <= start {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.end_char_index must be > start_char_index"
                    )));
                }
                clean.insert(
                    "end_char_index".to_string(),
                    serde_json::Value::Number(end.into()),
                );

                if let Some(fid) = obj.get("file_id") {
                    clean.insert("file_id".to_string(), fid.clone());
                }
            }
            "page_location" => {
                let cited_text =
                    obj.get("cited_text")
                        .and_then(|v| v.as_str())
                        .ok_or_else(|| {
                            Error::new(format!(
                                "anthropic: {item_path}.cited_text must be a string"
                            ))
                        })?;
                clean.insert(
                    "cited_text".to_string(),
                    serde_json::Value::String(cited_text.to_string()),
                );

                let doc_idx = obj
                    .get("document_index")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.document_index must be a non-negative integer"
                        ))
                    })?;
                if doc_idx < 0 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.document_index must be a non-negative integer"
                    )));
                }
                clean.insert(
                    "document_index".to_string(),
                    serde_json::Value::Number(doc_idx.into()),
                );

                let doc_title = obj.get("document_title").ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.document_title is required"))
                })?;
                if !doc_title.is_null() && !doc_title.is_string() {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.document_title must be null or string"
                    )));
                }
                clean.insert("document_title".to_string(), doc_title.clone());

                let start = obj
                    .get("start_page_number")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.start_page_number must be an integer >= 1"
                        ))
                    })?;
                if start < 1 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.start_page_number must be >= 1"
                    )));
                }
                clean.insert(
                    "start_page_number".to_string(),
                    serde_json::Value::Number(start.into()),
                );

                let end = obj
                    .get("end_page_number")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.end_page_number must be an integer"
                        ))
                    })?;
                if end < start {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.end_page_number must be >= start_page_number"
                    )));
                }
                clean.insert(
                    "end_page_number".to_string(),
                    serde_json::Value::Number(end.into()),
                );

                if let Some(fid) = obj.get("file_id") {
                    clean.insert("file_id".to_string(), fid.clone());
                }
            }
            "content_block_location" => {
                let cited_text =
                    obj.get("cited_text")
                        .and_then(|v| v.as_str())
                        .ok_or_else(|| {
                            Error::new(format!(
                                "anthropic: {item_path}.cited_text must be a string"
                            ))
                        })?;
                clean.insert(
                    "cited_text".to_string(),
                    serde_json::Value::String(cited_text.to_string()),
                );

                let doc_idx = obj
                    .get("document_index")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.document_index must be a non-negative integer"
                        ))
                    })?;
                if doc_idx < 0 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.document_index must be a non-negative integer"
                    )));
                }
                clean.insert(
                    "document_index".to_string(),
                    serde_json::Value::Number(doc_idx.into()),
                );

                let doc_title = obj.get("document_title").ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.document_title is required"))
                })?;
                if !doc_title.is_null() && !doc_title.is_string() {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.document_title must be null or string"
                    )));
                }
                clean.insert("document_title".to_string(), doc_title.clone());

                let start = obj.get("start_block_index").and_then(|v| v.as_i64()).ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.start_block_index must be a non-negative integer"))
                })?;
                if start < 0 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.start_block_index must be a non-negative integer"
                    )));
                }
                clean.insert(
                    "start_block_index".to_string(),
                    serde_json::Value::Number(start.into()),
                );

                let end = obj
                    .get("end_block_index")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.end_block_index must be an integer"
                        ))
                    })?;
                if end <= start {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.end_block_index must be > start_block_index"
                    )));
                }
                clean.insert(
                    "end_block_index".to_string(),
                    serde_json::Value::Number(end.into()),
                );

                if let Some(fid) = obj.get("file_id") {
                    clean.insert("file_id".to_string(), fid.clone());
                }
            }
            "web_search_result_location" => {
                let cited_text =
                    obj.get("cited_text")
                        .and_then(|v| v.as_str())
                        .ok_or_else(|| {
                            Error::new(format!(
                                "anthropic: {item_path}.cited_text must be a string"
                            ))
                        })?;
                clean.insert(
                    "cited_text".to_string(),
                    serde_json::Value::String(cited_text.to_string()),
                );

                let enc_idx = obj
                    .get("encrypted_index")
                    .and_then(|v| v.as_str())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.encrypted_index must be a string"
                        ))
                    })?;
                clean.insert(
                    "encrypted_index".to_string(),
                    serde_json::Value::String(enc_idx.to_string()),
                );

                let title = obj.get("title").ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.title is required"))
                })?;
                if !title.is_null() && !title.is_string() {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.title must be null or string"
                    )));
                }
                clean.insert("title".to_string(), title.clone());

                let url = obj.get("url").and_then(|v| v.as_str()).ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.url must be a string"))
                })?;
                clean.insert(
                    "url".to_string(),
                    serde_json::Value::String(url.to_string()),
                );
            }
            "search_result_location" => {
                let cited_text =
                    obj.get("cited_text")
                        .and_then(|v| v.as_str())
                        .ok_or_else(|| {
                            Error::new(format!(
                                "anthropic: {item_path}.cited_text must be a string"
                            ))
                        })?;
                clean.insert(
                    "cited_text".to_string(),
                    serde_json::Value::String(cited_text.to_string()),
                );

                let sr_idx = obj.get("search_result_index").and_then(|v| v.as_i64()).ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.search_result_index must be a non-negative integer"))
                })?;
                if sr_idx < 0 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.search_result_index must be a non-negative integer"
                    )));
                }
                clean.insert(
                    "search_result_index".to_string(),
                    serde_json::Value::Number(sr_idx.into()),
                );

                let source = obj.get("source").and_then(|v| v.as_str()).ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.source must be a string"))
                })?;
                clean.insert(
                    "source".to_string(),
                    serde_json::Value::String(source.to_string()),
                );

                let title = obj.get("title").ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.title is required"))
                })?;
                if !title.is_null() && !title.is_string() {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.title must be null or string"
                    )));
                }
                clean.insert("title".to_string(), title.clone());

                let start = obj.get("start_block_index").and_then(|v| v.as_i64()).ok_or_else(|| {
                    Error::new(format!("anthropic: {item_path}.start_block_index must be a non-negative integer"))
                })?;
                if start < 0 {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.start_block_index must be a non-negative integer"
                    )));
                }
                clean.insert(
                    "start_block_index".to_string(),
                    serde_json::Value::Number(start.into()),
                );

                let end = obj
                    .get("end_block_index")
                    .and_then(|v| v.as_i64())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "anthropic: {item_path}.end_block_index must be an integer"
                        ))
                    })?;
                if end <= start {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.end_block_index must be > start_block_index"
                    )));
                }
                clean.insert(
                    "end_block_index".to_string(),
                    serde_json::Value::Number(end.into()),
                );
            }
            other => {
                losses.push(Loss {
                    path: item_path,
                    field: "type".to_string(),
                    reason: LossReason::UnsupportedSemantic,
                    detail: format!("unsupported citation type {other:?}"),
                });
                continue;
            }
        }

        let mut extra_keys: Vec<_> = obj
            .keys()
            .filter(|k| !clean.contains_key(*k))
            .cloned()
            .collect();
        extra_keys.sort();
        for k in extra_keys {
            losses.push(Loss {
                path: format!("{item_path}.{k}"),
                field: k,
                reason: LossReason::UnmappedField,
                detail: String::new(),
            });
        }

        let compact = serde_json::to_string(&clean).map_err(|e| Error::new(e.to_string()))?;
        cites.push(oxa_ir::TextCitation {
            source: "anthropic".to_string(),
            value: compact,
        });
    }
    Ok((Some(cites), losses))
}

/// Decodes wire message content: string or block array; a missing content is
/// a structural error.
pub(crate) fn decode_content(
    content: Option<&ContentValue>,
    path: &str,
    custom_tools: &BTreeSet<String>,
    custom_call_ids: &mut BTreeSet<String>,
    declared_tools: &BTreeSet<String>,
    is_request: bool,
    in_tool_result: bool,
) -> Result<(Vec<Block>, Vec<Loss>), Error> {
    let Some(content) = content else {
        return Err(Error::new(format!("anthropic: {path} is missing")));
    };
    match content {
        ContentValue::Null => Err(Error::new(format!("anthropic: {path} must not be null"))),
        ContentValue::Text(text) => Ok((
            vec![Block::Text {
                logprobs: None,
                text: text.clone(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
            Vec::new(),
        )),
        ContentValue::Json(_) => Err(Error::new(format!(
            "anthropic: {path} must not be a bare JSON value"
        ))),
        ContentValue::Blocks(blocks) => {
            let mut out = Vec::with_capacity(blocks.len());
            let mut losses = Vec::new();
            for (index, block) in blocks.iter().enumerate() {
                let (decoded, block_losses, mapped) = decode_block(
                    block,
                    &format!("{path}[{index}]"),
                    custom_tools,
                    custom_call_ids,
                    declared_tools,
                    is_request,
                    in_tool_result,
                )?;
                if mapped {
                    out.extend(decoded);
                }
                losses.extend(block_losses);
            }
            Ok((out, losses))
        }
    }
}

fn document_content_item_loss(path: &str) -> Loss {
    loss(
        path,
        "type",
        LossReason::UnsupportedSemantic,
        "Anthropic document content source item has no IR equivalent",
    )
}

fn attach_item_cache_control(
    block: &mut Block,
    wire: &BlockWire,
    path: &str,
    losses: &mut Vec<Loss>,
) {
    let Some(cc) = wire.cache_control.as_ref() else {
        return;
    };
    let (canon, parsed_loss) =
        crate::native::parse_cache_control(cc, &format!("{path}.cache_control"));
    if let Some(parsed_loss) = parsed_loss {
        losses.push(parsed_loss);
    }
    let Some(val) = canon else {
        return;
    };
    let ann = oxa_ir::NativeAnnotation {
        source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
        kind: oxa_ir::NATIVE_KIND_CACHE_CONTROL.into(),
        value: val,
        omission: Some(oxa_ir::NativeOmission {
            field: "cache_control".into(),
            reason: LossReason::UnmappedField,
            detail: Some(crate::native::CACHE_CONTROL_LOSS_DETAIL.into()),
        }),
        projection: None,
    };
    match block {
        Block::Text { native, .. } | Block::Image { native, .. } => native.push(ann),
        _ => {}
    }
}

/// Decodes a document `source.content` value. `Ok(Ok(_))` is the document;
/// `Ok(Err(loss))` drops the whole document as that one loss.
fn decode_document_content(
    source: &crate::types::SourceWire,
    path: &str,
) -> Result<Result<(Block, Vec<Loss>), Loss>, Error> {
    if !source.has_content_field() {
        return Err(Error::new(format!(
            "anthropic: {path}.source.content is required"
        )));
    }
    let Some(content) = source.content.as_ref() else {
        return Err(Error::new(format!(
            "anthropic: {path}.source.content must be a string or array"
        )));
    };
    if content.is_null() {
        return Err(Error::new(format!(
            "anthropic: {path}.source.content must be a string or array"
        )));
    }
    if let Some(text) = content.as_str() {
        if text.is_empty() {
            return Err(Error::new(format!(
                "anthropic: {path}.source.content is required"
            )));
        }
        return Ok(Ok((
            Block::Document {
                media_type: None,
                data: None,
                url: None,
                file_id: None,
                text: None,
                content_text: Some(text.to_string()),
                content: Vec::new(),
                native: Vec::new(),
            },
            Vec::new(),
        )));
    }
    let Some(items) = content.as_array() else {
        return Err(Error::new(format!(
            "anthropic: {path}.source.content must be a string or array"
        )));
    };
    if items.is_empty() {
        return Err(Error::new(format!(
            "anthropic: {path}.source.content is required"
        )));
    }
    let mut blocks = Vec::with_capacity(items.len());
    let mut extra = Vec::new();
    for (index, item) in items.iter().enumerate() {
        let item_path = format!("{path}.source.content[{index}]");
        if !item.is_object() {
            return Ok(Err(document_content_item_loss(path)));
        }
        let wire: BlockWire = serde_json::from_value(item.clone())
            .map_err(|err| Error::new(format!("anthropic: {item_path}: {err}")))?;
        let mut block = match wire.kind.as_str() {
            BLOCK_TYPE_TEXT => {
                let (citations, cite_losses) = decode_text_citations(
                    wire.citations.as_ref(),
                    &format!("{item_path}.citations"),
                    true,
                )?;
                extra.extend(cite_losses);
                Block::Text {
                    logprobs: None,
                    text: wire.text.clone(),
                    citations,
                    native: Vec::new(),
                    signature: None,
                    phase: None,
                }
            }
            BLOCK_TYPE_IMAGE => {
                let Some(image_source) = wire.source.as_ref() else {
                    return Err(Error::new(format!(
                        "anthropic: {item_path}.source is required"
                    )));
                };
                match image_source.kind.as_str() {
                    SOURCE_TYPE_BASE64 => {
                        if image_source.media_type.is_empty() {
                            return Err(Error::new(format!(
                                "anthropic: {item_path}.source.media_type is required"
                            )));
                        }
                        if image_source.data.is_empty() {
                            return Err(Error::new(format!(
                                "anthropic: {item_path}.source.data is required"
                            )));
                        }
                        Block::Image {
                            media_type: Some(image_source.media_type.clone()),
                            data: Some(image_source.data.clone()),
                            url: None,
                            native: Vec::new(),
                        }
                    }
                    SOURCE_TYPE_URL => {
                        if image_source.url.is_empty() {
                            return Err(Error::new(format!(
                                "anthropic: {item_path}.source.url is required"
                            )));
                        }
                        Block::Image {
                            media_type: None,
                            data: None,
                            url: Some(image_source.url.clone()),
                            native: Vec::new(),
                        }
                    }
                    _ => return Ok(Err(document_content_item_loss(path))),
                }
            }
            _ => return Ok(Err(document_content_item_loss(path))),
        };
        attach_item_cache_control(&mut block, &wire, &item_path, &mut extra);
        blocks.push(block);
    }
    Ok(Ok((
        Block::Document {
            media_type: None,
            data: None,
            url: None,
            file_id: None,
            text: None,
            content_text: None,
            content: blocks,
            native: Vec::new(),
        },
        extra,
    )))
}

/// Decodes one wire block. Returns the IR blocks (empty when the block was
/// dropped), the block's losses, and whether the block mapped at all (unknown
/// block types are dropped with a loss, N-AN-5).
pub(crate) fn decode_block(
    wire: &BlockWire,
    path: &str,
    custom_tools: &BTreeSet<String>,
    custom_call_ids: &mut BTreeSet<String>,
    declared_tools: &BTreeSet<String>,
    is_request: bool,
    in_tool_result: bool,
) -> Result<(Vec<Block>, Vec<Loss>, bool), Error> {
    let mut block: Option<Block> = None;
    let mut losses: Vec<Loss> = Vec::new();
    match wire.kind.as_str() {
        BLOCK_TYPE_TEXT => {
            if in_tool_result
                && let Some(c) = &wire.citations
                && !c.is_null()
                && c.as_array().is_some_and(|a| !a.is_empty())
            {
                return Err(Error::new(format!(
                    "anthropic: {path}.citations: citations are not permitted in tool_result"
                )));
            }
            let (citations, cite_losses) = decode_text_citations(
                wire.citations.as_ref(),
                &format!("{path}.citations"),
                is_request,
            )?;
            losses.extend(cite_losses);
            block = Some(Block::Text {
                logprobs: None,
                text: wire.text.clone(),
                citations,
                native: Vec::new(),
                signature: None,
                phase: None,
            });
        }
        BLOCK_TYPE_REDACTED_THINKING => {
            if in_tool_result {
                return Err(Error::new(format!(
                    "anthropic: {path}: redacted_thinking is not permitted in tool_result"
                )));
            }
            let Some(ref data) = wire.data else {
                return Err(Error::new(format!("anthropic: {path}.data is required")));
            };
            block = Some(Block::RedactedThinking {
                data: data.clone(),
                native: Vec::new(),
            });
        }
        BLOCK_TYPE_THINKING => {
            block = Some(Block::Thinking {
                thinking: wire.thinking.clone().unwrap_or_default(),
                signature: wire.signature.clone(),
                native: Vec::new(),
                kind: None,
            });
        }
        BLOCK_TYPE_IMAGE => {
            let Some(source) = wire.source.as_ref() else {
                return Err(Error::new(format!("anthropic: {path}.source is required")));
            };
            match source.kind.as_str() {
                SOURCE_TYPE_BASE64 => {
                    if source.media_type.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.media_type is required"
                        )));
                    }
                    if source.data.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.data is required"
                        )));
                    }
                    block = Some(Block::Image {
                        media_type: Some(source.media_type.clone()),
                        data: Some(source.data.clone()),
                        url: None,
                        native: Vec::new(),
                    });
                }
                SOURCE_TYPE_URL => {
                    if source.url.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.url is required"
                        )));
                    }
                    block = Some(Block::Image {
                        media_type: None,
                        data: None,
                        url: Some(source.url.clone()),
                        native: Vec::new(),
                    });
                }
                other => losses.push(loss(
                    format!("{path}.source"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!("Anthropic image source type {other:?} has no IR equivalent"),
                )),
            }
        }
        BLOCK_TYPE_DOCUMENT => {
            if !is_request {
                losses.push(loss(
                    path.to_string(),
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Anthropic block type \"document\" has no IR equivalent".to_string(),
                ));
                return Ok((Vec::new(), losses, false));
            }
            let Some(source) = wire.source.as_ref() else {
                return Err(Error::new(format!("anthropic: {path}.source is required")));
            };
            if source.kind.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: {path}.source.type is required"
                )));
            }
            let mut doc = match source.kind.as_str() {
                SOURCE_TYPE_BASE64 => {
                    if source.media_type.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.media_type is required"
                        )));
                    }
                    if source.data.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.data is required"
                        )));
                    }
                    if source.has_url
                        || !source.url.is_empty()
                        || source.has_file_id
                        || !source.file_id.is_empty()
                        || source.has_content_field()
                    {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source has conflicting source fields"
                        )));
                    }
                    Block::Document {
                        media_type: Some(source.media_type.clone()),
                        data: Some(source.data.clone()),
                        url: None,
                        file_id: None,
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }
                }
                SOURCE_TYPE_URL => {
                    if source.url.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.url is required"
                        )));
                    }
                    if source.has_media_type
                        || !source.media_type.is_empty()
                        || source.has_data
                        || !source.data.is_empty()
                        || source.has_file_id
                        || !source.file_id.is_empty()
                        || source.has_content_field()
                    {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source has conflicting source fields"
                        )));
                    }
                    Block::Document {
                        media_type: None,
                        data: None,
                        url: Some(source.url.clone()),
                        file_id: None,
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }
                }
                SOURCE_TYPE_FILE => {
                    if source.file_id.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.file_id is required"
                        )));
                    }
                    if source.has_media_type
                        || !source.media_type.is_empty()
                        || source.has_data
                        || !source.data.is_empty()
                        || source.has_url
                        || !source.url.is_empty()
                        || source.has_content_field()
                    {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source has conflicting source fields"
                        )));
                    }
                    Block::Document {
                        media_type: None,
                        data: None,
                        url: None,
                        file_id: Some(source.file_id.clone()),
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }
                }
                SOURCE_TYPE_TEXT => {
                    if source.media_type.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.media_type is required"
                        )));
                    }
                    if source.media_type != "text/plain" {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.media_type must be text/plain"
                        )));
                    }
                    if source.data.is_empty() {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source.data is required"
                        )));
                    }
                    if source.has_url
                        || !source.url.is_empty()
                        || source.has_file_id
                        || !source.file_id.is_empty()
                        || source.has_content_field()
                    {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source has conflicting source fields"
                        )));
                    }
                    Block::Document {
                        media_type: Some(source.media_type.clone()),
                        data: None,
                        url: None,
                        file_id: None,
                        text: Some(source.data.clone()),
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }
                }
                SOURCE_TYPE_CONTENT => {
                    if source.has_media_type
                        || !source.media_type.is_empty()
                        || source.has_data
                        || !source.data.is_empty()
                        || source.has_url
                        || !source.url.is_empty()
                        || source.has_file_id
                        || !source.file_id.is_empty()
                    {
                        return Err(Error::new(format!(
                            "anthropic: {path}.source has conflicting source fields"
                        )));
                    }
                    match decode_document_content(source, path)? {
                        Ok((doc, extra)) => {
                            losses.extend(extra);
                            doc
                        }
                        Err(drop_loss) => {
                            losses.push(drop_loss);
                            return Ok((Vec::new(), losses, false));
                        }
                    }
                }
                other => {
                    losses.push(loss(
                        path.to_string(),
                        "type",
                        LossReason::UnsupportedSemantic,
                        format!("Anthropic document source type {other:?} has no IR equivalent"),
                    ));
                    return Ok((Vec::new(), losses, false));
                }
            };
            let Block::Document { native, .. } = &mut doc else {
                unreachable!("document branch constructed a Document block");
            };
            if let Some(title) = wire.title.as_ref() {
                native.push(oxa_ir::NativeAnnotation {
                    source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
                    kind: oxa_ir::NATIVE_KIND_DOCUMENT_TITLE.into(),
                    value: serde_json::to_string(title).map_err(|e| Error::new(e.to_string()))?,
                    omission: Some(oxa_ir::NativeOmission {
                        field: "title".into(),
                        reason: LossReason::UnmappedField,
                        detail: Some(oxa_ir::DOCUMENT_TITLE_LOSS_DETAIL.into()),
                    }),
                    projection: None,
                });
            }
            if let Some(context) = wire.context.as_ref() {
                native.push(oxa_ir::NativeAnnotation {
                    source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
                    kind: oxa_ir::NATIVE_KIND_DOCUMENT_CONTEXT.into(),
                    value: serde_json::to_string(context).map_err(|e| Error::new(e.to_string()))?,
                    omission: Some(oxa_ir::NativeOmission {
                        field: "context".into(),
                        reason: LossReason::UnmappedField,
                        detail: Some(oxa_ir::DOCUMENT_CONTEXT_LOSS_DETAIL.into()),
                    }),
                    projection: None,
                });
            }
            if let Some(citations) = wire.citations.as_ref() {
                let Some(obj) = citations.as_object() else {
                    return Err(Error::new(format!(
                        "anthropic: {path}.citations must be a JSON object"
                    )));
                };
                if let Some(enabled) = obj.get("enabled")
                    && !enabled.is_boolean()
                {
                    return Err(Error::new(format!(
                        "anthropic: {path}.citations.enabled must be a boolean"
                    )));
                }
                native.push(oxa_ir::NativeAnnotation {
                    source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
                    kind: oxa_ir::NATIVE_KIND_DOCUMENT_CITATIONS.into(),
                    value: serde_json::to_string(citations)
                        .map_err(|e| Error::new(e.to_string()))?,
                    omission: Some(oxa_ir::NativeOmission {
                        field: "citations".into(),
                        reason: LossReason::UnsupportedSemantic,
                        detail: Some(oxa_ir::DOCUMENT_CITATIONS_LOSS_DETAIL.into()),
                    }),
                    projection: None,
                });
            }
            block = Some(doc);
        }
        BLOCK_TYPE_TOOL_USE => {
            if wire.id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if wire.name.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.name is required")));
            }
            let raw = wire.input.as_deref().map(RawValue::get).unwrap_or_default();
            require_json_object(raw, &format!("{path}.input"))?;
            let custom_input = extract_custom_input(raw);
            let is_custom = if custom_tools.contains(&wire.name) {
                true
            } else if declared_tools.contains(&wire.name) {
                false
            } else {
                custom_input.is_some()
            };
            if is_custom {
                custom_call_ids.insert(wire.id.clone());
                block = Some(Block::CustomToolUse {
                    id: wire.id.clone(),
                    name: wire.name.clone(),
                    input: custom_input.unwrap_or_default(),
                    native: Vec::new(),
                });
            } else {
                block = Some(Block::ToolUse {
                    id: wire.id.clone(),
                    name: wire.name.clone(),
                    input: input_to_ir_string(wire.input.as_deref().expect("input checked above")),
                    native: Vec::new(),
                    signature: None,
                });
            }
        }
        BLOCK_TYPE_TOOL_RESULT => {
            if wire.tool_use_id.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: {path}.tool_use_id is required"
                )));
            }
            let mut status: Option<String> = None;
            if let Some(raw_status) = wire.status.as_deref().filter(|s| !s.is_empty()) {
                if wire.is_error_set || wire.is_error {
                    return Err(Error::new(format!(
                        "anthropic: {path}.status cannot be combined with is_error"
                    )));
                }
                match raw_status {
                    TOOL_RESULT_STATUS_RUNNING
                    | TOOL_RESULT_STATUS_COMPLETED
                    | TOOL_RESULT_STATUS_FAILED => status = Some(raw_status.to_string()),
                    _ => losses.push(loss(
                        format!("{path}.status"),
                        "status",
                        LossReason::UnmappedValue,
                        "unknown async status treated as a final result (N-AN-24)",
                    )),
                }
            }
            let is_error = if status.as_deref() == Some(TOOL_RESULT_STATUS_FAILED) {
                Some(true)
            } else {
                wire.is_error.then_some(true)
            };
            if custom_call_ids.contains(&wire.tool_use_id) {
                let output = match wire.content.as_ref() {
                    Some(ContentValue::Text(t)) => oxa_ir::CustomToolOutput::Text(t.clone()),
                    _ => {
                        let (content, content_losses) = decode_content(
                            wire.content.as_ref(),
                            &format!("{path}.content"),
                            custom_tools,
                            custom_call_ids,
                            declared_tools,
                            is_request,
                            true,
                        )?;
                        losses.extend(content_losses);
                        oxa_ir::CustomToolOutput::Content(content)
                    }
                };
                block = Some(Block::CustomToolResult {
                    tool_use_id: wire.tool_use_id.clone(),
                    output,
                    status,
                    native: Vec::new(),
                });
            } else {
                let (content, content_losses) = decode_content(
                    wire.content.as_ref(),
                    &format!("{path}.content"),
                    custom_tools,
                    custom_call_ids,
                    declared_tools,
                    is_request,
                    true,
                )?;
                losses.extend(content_losses);
                block = Some(Block::ToolResult {
                    tool_use_id: wire.tool_use_id.clone(),
                    content,
                    is_error,
                    status,
                    native: Vec::new(),
                });
            }
        }
        "compaction" if is_request => {
            if in_tool_result {
                return Err(Error::new(format!(
                    "anthropic: {path}: compaction cannot be nested in a tool result"
                )));
            }
            let content = match wire.content.as_ref() {
                Some(ContentValue::Text(text)) if text.is_empty() => {
                    return Err(Error::new(format!(
                        "anthropic: {path}.content cannot be an empty string"
                    )));
                }
                Some(ContentValue::Text(text)) => Some(Some(text.clone())),
                Some(ContentValue::Null) => Some(None),
                Some(_) => {
                    return Err(Error::new(format!(
                        "anthropic: {path}.content must be a string or null"
                    )));
                }
                None => None,
            };
            let mut changes = Vec::new();
            if let Some(changes_wire) = &wire.tool_changes {
                for (i, raw) in changes_wire.iter().enumerate() {
                    let change_path = format!("{path}.tool_changes[{i}]");
                    if !raw.is_object() {
                        return Err(Error::new(format!(
                            "anthropic: {change_path} must be an object"
                        )));
                    }
                    let change_wire: BlockWire = serde_json::from_value(raw.clone())
                        .map_err(|e| Error::new(format!("anthropic: {change_path}: {e}")))?;
                    let (change, change_losses) =
                        crate::tool_change::decode_change(&change_wire, &change_path)?;
                    losses.extend(change_losses);
                    changes.push(change);
                }
            }
            let native = Vec::new();
            let encrypted_content = wire.encrypted_content.clone();
            block = Some(Block::Compaction {
                content,
                encrypted_content,
                signature: wire.signature.clone(),
                tool_changes: wire.tool_changes.as_ref().map(|_| changes),
                native,
                extra: wire.extra.clone(),
            });
        }
        "tool_reference" => {
            // N-AN-21: a present tool_name key must carry a non-empty string
            // (null/empty is a structural error even when name is present);
            // name is an alias only when tool_name is absent.
            let tool_name = match wire.tool_name.as_deref() {
                Some(tn) if !tn.is_empty() => tn.to_string(),
                Some(_) => {
                    return Err(Error::new(format!(
                        "anthropic: {path}.tool_name is required"
                    )));
                }
                None => match wire.name.as_str() {
                    "" => {
                        return Err(Error::new(format!(
                            "anthropic: {path}.tool_name is required"
                        )));
                    }
                    n => n.to_string(),
                },
            };
            block = Some(Block::ToolReference {
                tool_name,
                native: Vec::new(),
            });
        }
        "server_tool_use" => {
            if wire.id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if wire.name.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.name is required")));
            }
            if wire.name != "web_search" {
                losses.push(loss(
                    path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!("Anthropic server tool {:?} has no IR equivalent", wire.name),
                ));
                return Ok((Vec::new(), losses, false));
            }
            let input = wire
                .input
                .as_ref()
                .ok_or_else(|| Error::new(format!("anthropic: {path}.input is required")))?;
            let input_value: serde_json::Value = serde_json::from_str(input.get())
                .map_err(|e| Error::new(format!("anthropic: {path}.input: {e}")))?;
            let input_text = canonical_json_text(&input_value, &format!("{path}.input"))?;
            let caller_text = match &wire.caller {
                None | Some(serde_json::Value::Null) => None,
                Some(value) => Some(canonical_json_text(value, &format!("{path}.caller"))?),
            };
            block = Some(Block::ServerToolUse {
                id: wire.id.clone(),
                name: "web_search".to_string(),
                input: input_text,
                caller: caller_text,
                native: Vec::new(),
            });
        }
        "web_search_tool_result" => {
            if wire.tool_use_id.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: {path}.tool_use_id is required"
                )));
            }
            let content_value = match &wire.content {
                Some(ContentValue::Json(value)) => value.clone(),
                Some(ContentValue::Null) | None => {
                    return Err(Error::new(format!(
                        "anthropic: {path}.content must be a JSON array or object"
                    )));
                }
                Some(_) => {
                    return Err(Error::new(format!(
                        "anthropic: {path}.content must be a JSON array or object"
                    )));
                }
            };
            let content_text = canonical_json_text(&content_value, &format!("{path}.content"))?;
            let caller_text = match &wire.caller {
                None | Some(serde_json::Value::Null) => None,
                Some(value) => Some(canonical_json_text(value, &format!("{path}.caller"))?),
            };
            block = Some(Block::WebSearchToolResult {
                tool_use_id: wire.tool_use_id.clone(),
                content: content_text,
                caller: caller_text,
                native: Vec::new(),
            });
        }
        other => {
            losses.push(loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                format!("Anthropic block type {other:?} has no IR equivalent"),
            ));
            return Ok((Vec::new(), losses, false));
        }
    }
    if let Some(ref cc) = wire.cache_control {
        if is_request {
            let (canon, l) =
                crate::native::parse_cache_control(cc, &format!("{path}.cache_control"));
            if let Some(loss) = l {
                losses.push(loss);
            }
            if let Some(val) = canon
                && let Some(ref mut b) = block
            {
                let ann = oxa_ir::NativeAnnotation {
                    source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
                    kind: oxa_ir::NATIVE_KIND_CACHE_CONTROL.into(),
                    value: val,
                    omission: Some(oxa_ir::NativeOmission {
                        field: "cache_control".into(),
                        reason: LossReason::UnmappedField,
                        detail: Some(crate::native::CACHE_CONTROL_LOSS_DETAIL.into()),
                    }),
                    projection: None,
                };
                match b {
                    Block::WebSearchCall { .. }
                    | Block::CompactionItem { .. }
                    | Block::ServerToolUse { .. }
                    | Block::WebSearchToolResult { .. } => {}
                    Block::Text { native, .. }
                    | Block::Thinking { native, .. }
                    | Block::RedactedThinking { native, .. }
                    | Block::EncryptedContent { native, .. }
                    | Block::Image { native, .. }
                    | Block::Document { native, .. }
                    | Block::Audio { native, .. }
                    | Block::ToolReference { native, .. }
                    | Block::ToolUse { native, .. }
                    | Block::CustomToolUse { native, .. }
                    | Block::ApplyPatchToolUse { native, .. }
                    | Block::ApplyPatchToolResult { native, .. }
                    | Block::Refusal { native, .. }
                    | Block::ToolResult { native, .. }
                    | Block::CustomToolResult { native, .. }
                    | Block::Compaction { native, .. } => {
                        native.push(ann);
                    }
                }
            }
        } else {
            let (canon, l) =
                crate::native::parse_cache_control(cc, &format!("{path}.cache_control"));
            if let Some(loss) = l {
                losses.push(loss);
            }
            if canon.is_some() {
                losses.push(loss(
                    format!("{path}.cache_control"),
                    "cache_control",
                    LossReason::UnmappedField,
                    "Anthropic response block cache_control has no IR equivalent",
                ));
            }
        }
    }
    Ok((block.into_iter().collect(), losses, true))
}

/// Decodes the wire tool_choice object (N-AN-6).
pub(crate) fn decode_tool_choice(
    choice: Option<&ToolChoiceWire>,
    custom_tools: &BTreeSet<String>,
    native_tools: &BTreeSet<String>,
) -> Result<(Option<ToolChoice>, Vec<Loss>), Error> {
    let Some(choice) = choice else {
        return Ok((None, Vec::new()));
    };
    let mut decoded = None;
    let mut losses = Vec::new();
    match choice.kind.as_str() {
        TOOL_CHOICE_TYPE_AUTO => {
            decoded = Some(ToolChoice {
                mode: ToolChoiceMode::Auto,
                name: None,
                tool_type: None,
                disable_parallel: None,
            })
        }
        TOOL_CHOICE_TYPE_ANY => {
            decoded = Some(ToolChoice {
                mode: ToolChoiceMode::Any,
                name: None,
                tool_type: None,
                disable_parallel: None,
            })
        }
        TOOL_CHOICE_TYPE_NONE => {
            decoded = Some(ToolChoice {
                mode: ToolChoiceMode::None,
                name: None,
                tool_type: None,
                disable_parallel: None,
            })
        }
        TOOL_CHOICE_TYPE_TOOL => {
            if choice.name.is_empty() {
                return Err(Error::new(
                    "anthropic: tool_choice.name is required for type tool",
                ));
            }
            let tool_type = if native_tools.contains(&choice.name) {
                Some(oxa_ir::ToolType::Native)
            } else if custom_tools.contains(&choice.name) {
                Some(oxa_ir::ToolType::Custom)
            } else {
                None
            };
            decoded = Some(ToolChoice {
                mode: ToolChoiceMode::Tool,
                name: Some(choice.name.clone()),
                tool_type,
                disable_parallel: None,
            });
        }
        other => losses.push(loss(
            "tool_choice",
            "type",
            LossReason::UnsupportedSemantic,
            format!("Anthropic tool_choice type {other:?} has no IR equivalent"),
        )),
    }
    if let Some(dpu) = choice.disable_parallel_tool_use {
        if choice.kind == TOOL_CHOICE_TYPE_NONE {
            return Err(Error::new(
                "anthropic: cannot specify disable_parallel_tool_use with tool_choice type none",
            ));
        }
        if let Some(ref mut c) = decoded {
            c.disable_parallel = Some(dpu);
        }
    }
    Ok((decoded, losses))
}

/// Renders the IR tool_choice modes in wire form.
pub(crate) fn encode_tool_choice(
    choice: Option<&ToolChoice>,
) -> Result<(Option<ToolChoiceWire>, Vec<Loss>), Error> {
    let Some(choice) = choice else {
        return Ok((None, Vec::new()));
    };
    if choice.tool_type == Some(oxa_ir::ToolType::ApplyPatch) {
        return Ok((
            None,
            vec![loss(
                "tool_choice",
                "tool_choice",
                LossReason::UnsupportedSemantic,
                "tool choice has no equivalent",
            )],
        ));
    }
    let mut losses = Vec::new();
    let mut wire = match choice.mode {
        ToolChoiceMode::Auto => ToolChoiceWire {
            kind: TOOL_CHOICE_TYPE_AUTO.to_string(),
            ..ToolChoiceWire::default()
        },
        ToolChoiceMode::Any => ToolChoiceWire {
            kind: TOOL_CHOICE_TYPE_ANY.to_string(),
            ..ToolChoiceWire::default()
        },
        ToolChoiceMode::None => ToolChoiceWire {
            kind: TOOL_CHOICE_TYPE_NONE.to_string(),
            ..ToolChoiceWire::default()
        },
        ToolChoiceMode::Tool => {
            let Some(name) = choice.name.as_deref().filter(|name| !name.is_empty()) else {
                return Err(Error::new(
                    "anthropic: tool_choice.name is required for mode tool",
                ));
            };
            ToolChoiceWire {
                kind: TOOL_CHOICE_TYPE_TOOL.to_string(),
                name: name.to_string(),
                disable_parallel_tool_use: None,
            }
        }
    };
    if let Some(dp) = choice.disable_parallel {
        if choice.mode == ToolChoiceMode::None {
            losses.push(loss(
                "tool_choice",
                "disable_parallel_tool_use",
                LossReason::UnsupportedSemantic,
                "Anthropic does not support disable_parallel_tool_use with tool_choice type none",
            ));
        } else {
            wire.disable_parallel_tool_use = Some(dp);
        }
    }
    Ok((Some(wire), losses))
}

pub(crate) fn invalid_image_loss(path: &str, detail: &str) -> Loss {
    loss(
        path,
        "image",
        LossReason::UnsupportedSemantic,
        detail.to_string(),
    )
}

/// Records an IR block that Anthropic cannot represent at the given position.
pub(crate) fn unsupported_block_loss(path: &str, detail: String) -> Loss {
    loss(path, "type", LossReason::UnsupportedSemantic, detail)
}
