//! Normalization rules N-CC-1 through N-CC-10 (spec/10 §5).

use std::collections::BTreeSet;

use serde_json::{Value, json};

use oxa_ir::{
    AudioSource, Block, Loss, LossReason, Message as IrMessage, Role, SystemBlock,
    TOOL_RESULT_STATUS_FAILED, ToolChoice, ToolChoiceMode, ToolType,
};

use crate::error::Error;
use crate::types::{
    CONTENT_PART_TYPE_FILE, CONTENT_PART_TYPE_IMAGE_URL, CONTENT_PART_TYPE_TEXT, ContentPart,
    ContentValue, CustomCallWire, FileWire, FunctionWire, ImageURLWire, InputAudioWire, Message,
    ROLE_ASSISTANT, ROLE_TOOL, TOOL_CHOICE_AUTO, TOOL_CHOICE_NONE, TOOL_CHOICE_REQUIRED,
    TOOL_TYPE_CUSTOM, TOOL_TYPE_FUNCTION, ToolCall,
};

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

/// N-CC-1 normalizes Chat Completions string and parts-array content into IR
/// blocks, dropping unknown parts as semantic losses.
pub(crate) fn decode_content(
    content: Option<&ContentValue>,
    path: &str,
    is_user: bool,
) -> Result<(Vec<Block>, Vec<Loss>), crate::error::Error> {
    let Some(content) = content else {
        return Ok((
            vec![Block::Text {
                logprobs: None,
                text: String::new(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
            Vec::new(),
        ));
    };
    match content {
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
        ContentValue::Parts(parts) => {
            let mut blocks = Vec::with_capacity(parts.len());
            let mut losses = Vec::new();
            for (index, part) in parts.iter().enumerate() {
                let (decoded, part_losses) = decode_content_part(part, path, index, is_user)?;
                blocks.extend(decoded);
                losses.extend(part_losses);
            }
            Ok((blocks, losses))
        }
        ContentValue::Null(_) => Ok((
            vec![Block::Text {
                logprobs: None,
                text: String::new(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
            Vec::new(),
        )),
    }
}

fn decode_content_part(
    part: &ContentPart,
    path: &str,
    index: usize,
    is_user: bool,
) -> Result<(Vec<Block>, Vec<Loss>), Error> {
    let pcb_ann = if let Some(ref pcb) = part.prompt_cache_breakpoint {
        let Some(pcb_obj) = pcb.as_object() else {
            return Err(Error::new(format!(
                "chatcompletions: {path}[{index}].prompt_cache_breakpoint must be an object"
            )));
        };
        if let Some(m) = pcb_obj.get("mode") {
            let Some(s) = m.as_str() else {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].prompt_cache_breakpoint.mode must be a string"
                )));
            };
            if s != "explicit" {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].prompt_cache_breakpoint.mode must be 'explicit'"
                )));
            }
        }
        if let Some(t) = pcb_obj.get("ttl") {
            let Some(s) = t.as_str() else {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].prompt_cache_breakpoint.ttl must be a string"
                )));
            };
            if s != "30m" && s != "12h" {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].prompt_cache_breakpoint.ttl must be '30m' or '12h'"
                )));
            }
        }
        let val_str = serde_json::to_string(pcb_obj).map_err(|e| Error::new(e.to_string()))?;
        Some(oxa_ir::NativeAnnotation {
            source: oxa_ir::NATIVE_SOURCE_OPENAI.into(),
            kind: oxa_ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT.into(),
            value: val_str,
            omission: Some(oxa_ir::NativeOmission {
                field: "prompt_cache_breakpoint".into(),
                reason: LossReason::UnmappedField,
                detail: Some(oxa_ir::PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL.into()),
            }),
            projection: None,
        })
    } else {
        None
    };

    let (mut blocks, losses) = match part.kind.as_str() {
        CONTENT_PART_TYPE_TEXT => (
            vec![Block::Text {
                logprobs: None,
                text: part.text.clone(),
                citations: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
            Vec::new(),
        ),
        CONTENT_PART_TYPE_IMAGE_URL => {
            let raw = part
                .image_url
                .as_ref()
                .map(|image| image.url.as_str())
                .unwrap_or_default();
            match decode_image_url(raw, &format!("{path}[{index}].image_url")) {
                Ok(block) => (vec![block], Vec::new()),
                Err(image_loss) => (Vec::new(), vec![image_loss]),
            }
        }
        "input_audio" => {
            if !is_user {
                return Ok((
                    Vec::new(),
                    vec![loss(
                        format!("{path}[{index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "audio input has no representation on the target face",
                    )],
                ));
            }
            let Some(ref audio) = part.input_audio else {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].input_audio is required"
                )));
            };
            if audio.invalid {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].input_audio must be an object with string data and format"
                )));
            }
            if audio.data.is_empty() || audio.format.is_empty() {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].input_audio requires data and format"
                )));
            }
            let media_type = match audio.format.as_str() {
                "wav" => "audio/wav",
                "mp3" => "audio/mpeg",
                _ => {
                    return Ok((
                        Vec::new(),
                        vec![loss(
                            format!("{path}[{index}]"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            "audio input has no representation on the target face",
                        )],
                    ));
                }
            };
            (
                vec![Block::Audio {
                    source: AudioSource::Inline {
                        media_type: media_type.into(),
                        data: audio.data.clone(),
                    },
                    native: Vec::new(),
                }],
                Vec::new(),
            )
        }
        CONTENT_PART_TYPE_FILE => {
            if !is_user {
                return Ok((
                    Vec::new(),
                    vec![loss(
                        format!("{path}[{index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "Chat Completions content part type \"file\" has no IR equivalent",
                    )],
                ));
            }
            let Some(ref file_wire) = part.file else {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].file is required"
                )));
            };
            let mut count = 0;
            if file_wire.file_id.is_some() {
                count += 1;
            }
            if file_wire.file_data.is_some() {
                count += 1;
            }
            if count != 1 {
                return Err(Error::new(format!(
                    "chatcompletions: {path}[{index}].file must specify exactly one of file_id or file_data"
                )));
            }
            let mut losses = Vec::new();
            if file_wire.filename.is_some() {
                losses.push(loss(
                    format!("{path}[{index}].file.filename"),
                    "filename",
                    LossReason::UnmappedField,
                    "Chat Completions file filename has no IR equivalent",
                ));
            }
            if let Some(ref fid) = file_wire.file_id {
                if fid.is_empty() {
                    return Err(Error::new(format!(
                        "chatcompletions: {path}[{index}].file.file_id cannot be empty"
                    )));
                }
                (
                    vec![Block::Document {
                        media_type: None,
                        data: None,
                        url: None,
                        file_id: Some(fid.clone()),
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }],
                    losses,
                )
            } else if let Some(ref fdata) = file_wire.file_data {
                if fdata.is_empty() {
                    return Err(Error::new(format!(
                        "chatcompletions: {path}[{index}].file.file_data cannot be empty"
                    )));
                }
                let (data, media_type) = if let Some(rest) = fdata.strip_prefix("data:") {
                    let Some(idx) = rest.find(";base64,") else {
                        return Err(Error::new(format!(
                            "chatcompletions: {path}[{index}].file.file_data: malformed data file URL"
                        )));
                    };
                    let mt = if idx == 0 {
                        "application/pdf".to_string()
                    } else {
                        rest[..idx].to_string()
                    };
                    let payload = rest[idx + ";base64,".len()..].to_string();
                    (payload, mt)
                } else {
                    (fdata.clone(), "application/pdf".to_string())
                };
                (
                    vec![Block::Document {
                        media_type: Some(media_type),
                        data: Some(data),
                        url: None,
                        file_id: None,
                        text: None,
                        content_text: None,
                        content: Vec::new(),
                        native: Vec::new(),
                    }],
                    losses,
                )
            } else {
                unreachable!()
            }
        }
        other => (
            Vec::new(),
            vec![loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                format!("Chat Completions content part type {other:?} has no IR equivalent"),
            )],
        ),
    };

    if let Some(ann) = pcb_ann {
        for block in &mut blocks {
            match block {
                Block::Text { native, .. }
                | Block::Image { native, .. }
                | Block::Document { native, .. } => native.push(ann.clone()),
                _ => {}
            }
        }
    }
    Ok((blocks, losses))
}

/// N-CC-2 normalizes supported https and data image URLs into image blocks.
fn decode_image_url(raw: &str, path: &str) -> Result<Block, Loss> {
    if raw.starts_with("https:") {
        if is_valid_https_url(raw) {
            return Ok(Block::Image {
                media_type: None,
                data: None,
                url: Some(raw.to_string()),
                native: Vec::new(),
            });
        }
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "malformed https image URL has no IR equivalent",
        ));
    }
    let Some(data_part) = raw.strip_prefix("data:") else {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "only https and base64 data image URLs are supported",
        ));
    };
    let Some((metadata, data)) = data_part.split_once(',') else {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "malformed data image URL has no IR equivalent",
        ));
    };
    let Some(media_type) = metadata.strip_suffix(";base64") else {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "malformed data image URL has no IR equivalent",
        ));
    };
    if !media_type.to_lowercase().starts_with("image/") || media_type == "image/" {
        return Err(loss(
            path,
            "image_url",
            LossReason::UnsupportedSemantic,
            "non-image data URL has no IR equivalent",
        ));
    }
    Ok(Block::Image {
        media_type: Some(media_type.to_string()),
        data: Some(data.to_string()),
        url: None,
        native: Vec::new(),
    })
}

/// Mirrors the https acceptance of Go's `url.ParseRequestURI` closely enough
/// for vector behavior: an explicit https scheme with a non-empty host and no
/// whitespace or control characters.
fn is_valid_https_url(raw: &str) -> bool {
    let Some(rest) = raw.strip_prefix("https://") else {
        return false;
    };
    if rest.chars().any(|c| c.is_whitespace() || c.is_control()) {
        return false;
    }
    let host = rest.split(['/', '?', '#']).next().unwrap_or_default();
    !host.is_empty()
}

/// N-CC-3 appends function tool calls after the assistant's normal content.
/// The opaque arguments text becomes the IR raw input text directly (INV-1;
/// the Rust IR carries the text without its JSON string envelope).
/// Classifies an opaque extra_content value. Returns the mapped signature
/// (empty when none) and whether the present value is an unrecognized shape
/// that must be reported as an unmapped-field loss: a non-object wrapper, a
/// non-object google, a null wrapper/signature, or a non-string
/// thought_signature. Only exact key names (lowercase "google",
/// "thought_signature") are recognized; unknown sibling keys — including
/// different case — are left to the raw JSON audit (spec/10 N-CC-18).
pub(crate) fn classify_extra_content(extra: Option<&serde_json::Value>) -> (Option<String>, bool) {
    let Some(ec) = extra else {
        return (None, false);
    };
    if ec.is_null() {
        return (None, true);
    }
    let Some(obj) = ec.as_object() else {
        return (None, true);
    };
    let Some(google) = obj.get("google") else {
        return (None, false);
    };
    if google.is_null() {
        return (None, true);
    }
    let Some(go) = google.as_object() else {
        return (None, true);
    };
    match go.get("thought_signature") {
        None => (None, false),
        Some(v) if v.is_null() => (None, true),
        Some(v) => match v.as_str() {
            Some(s) if !s.is_empty() => (Some(s.to_string()), false),
            Some(_) => (None, false),
            None => (None, true),
        },
    }
}

pub(crate) fn decode_tool_calls(calls: &[ToolCall], path: &str) -> (Vec<Block>, Vec<Loss>) {
    let mut blocks = Vec::with_capacity(calls.len());
    let mut losses = Vec::new();
    for (index, call) in calls.iter().enumerate() {
        if call.kind == TOOL_TYPE_CUSTOM && call.extra_content.is_some() {
            losses.push(loss(
                format!("{path}[{index}]"),
                "extra_content",
                LossReason::UnmappedField,
                "extra_content is not supported on custom tool calls",
            ));
        }
        if call.kind == TOOL_TYPE_CUSTOM
            && let Some(custom) = &call.custom
        {
            blocks.push(Block::CustomToolUse {
                id: call.id.clone(),
                name: custom.name.clone().unwrap_or_default(),
                input: custom.input.clone().unwrap_or_default(),
                native: Vec::new(),
            });
            continue;
        }
        if call.kind != TOOL_TYPE_FUNCTION {
            losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                format!(
                    "Chat Completions tool call type {:?} has no IR equivalent",
                    call.kind
                ),
            ));
            continue;
        }
        let func = call.function.clone().unwrap_or_default();
        let (signature, invalid) = classify_extra_content(call.extra_content.as_ref());
        if invalid {
            losses.push(loss(
                format!("{path}[{index}]"),
                "extra_content",
                LossReason::UnmappedField,
                "unrecognized extra_content shape; only google.thought_signature is modeled",
            ));
        }
        blocks.push(Block::ToolUse {
            id: call.id.clone(),
            name: func.name,
            input: func.arguments,
            native: Vec::new(),
            signature,
        });
    }
    (blocks, losses)
}

/// N-CC-4 merges consecutive role:tool messages into one user message of
/// tool_result blocks, as required by INV-4. Returns the merged message, the
/// index of the first message after the run, and the run's losses.
pub(crate) fn decode_tool_result_run(
    messages: &[Message],
    start: usize,
    custom_call_ids: &BTreeSet<String>,
) -> Result<(IrMessage, usize, Vec<Loss>), crate::error::Error> {
    let mut content: Vec<Block> = Vec::new();
    let mut losses = Vec::new();
    let mut index = start;
    while index < messages.len() && messages[index].role == ROLE_TOOL {
        let (blocks, block_losses) = decode_content(
            messages[index].content.as_ref(),
            &format!("messages[{index}].content"),
            false,
        )?;
        losses.extend(block_losses);
        let call_id = messages[index].tool_call_id.clone();
        if custom_call_ids.contains(&call_id) {
            let output = match &messages[index].content {
                Some(ContentValue::Text(t)) => oxa_ir::CustomToolOutput::Text(t.clone()),
                _ => oxa_ir::CustomToolOutput::Content(blocks),
            };
            content.push(Block::CustomToolResult {
                tool_use_id: call_id,
                output,
                status: None,
                native: Vec::new(),
            });
        } else {
            content.push(Block::ToolResult {
                tool_use_id: call_id,
                content: blocks,
                is_error: None,
                status: None,
                native: Vec::new(),
            });
        }
        if messages[index].function_call.is_some() {
            losses.push(loss(
                format!("messages[{index}].function_call"),
                "function_call",
                LossReason::UnmappedField,
                "legacy Chat Completions function_call has no IR equivalent",
            ));
        }
        if messages[index].annotations.is_some() {
            losses.push(loss(
                format!("messages[{index}].annotations"),
                "annotations",
                LossReason::UnmappedField,
                "",
            ));
        }
        index += 1;
    }
    Ok((
        IrMessage {
            role: Role::User,
            content,
        },
        index,
        losses,
    ))
}

/// N-CC-5 maps the Chat Completions tool_choice forms to the IR modes.
pub(crate) fn decode_tool_choice(value: Option<&Value>) -> (Option<ToolChoice>, Vec<Loss>) {
    let Some(value) = value else {
        return (None, Vec::new());
    };
    match value {
        Value::String(choice) => match choice.as_str() {
            TOOL_CHOICE_AUTO => (
                Some(ToolChoice {
                    mode: ToolChoiceMode::Auto,
                    name: None,
                    tool_type: None,
                    disable_parallel: None,
                }),
                Vec::new(),
            ),
            TOOL_CHOICE_NONE => (
                Some(ToolChoice {
                    mode: ToolChoiceMode::None,
                    name: None,
                    tool_type: None,
                    disable_parallel: None,
                }),
                Vec::new(),
            ),
            TOOL_CHOICE_REQUIRED => (
                Some(ToolChoice {
                    mode: ToolChoiceMode::Any,
                    name: None,
                    tool_type: None,
                    disable_parallel: None,
                }),
                Vec::new(),
            ),
            other => (
                None,
                vec![loss(
                    "tool_choice",
                    "tool_choice",
                    LossReason::UnsupportedSemantic,
                    format!("Chat Completions tool_choice {other:?} has no IR equivalent"),
                )],
            ),
        },
        Value::Object(choice) => {
            let kind = choice
                .get("type")
                .and_then(Value::as_str)
                .unwrap_or_default();
            if kind == TOOL_TYPE_CUSTOM {
                let name = choice
                    .get("custom")
                    .and_then(|c| c.get("name"))
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                if !name.is_empty() {
                    return (
                        Some(ToolChoice {
                            mode: ToolChoiceMode::Tool,
                            name: Some(name.to_string()),
                            tool_type: Some(ToolType::Custom),
                            disable_parallel: None,
                        }),
                        Vec::new(),
                    );
                }
            }
            let name = choice
                .get("function")
                .and_then(|function| function.get("name"))
                .and_then(Value::as_str)
                .unwrap_or_default();
            if kind == TOOL_TYPE_FUNCTION && !name.is_empty() {
                (
                    Some(ToolChoice {
                        mode: ToolChoiceMode::Tool,
                        name: Some(name.to_string()),
                        tool_type: None,
                        disable_parallel: None,
                    }),
                    Vec::new(),
                )
            } else {
                (
                    None,
                    vec![loss(
                        "tool_choice",
                        "tool_choice",
                        LossReason::UnsupportedSemantic,
                        "only named function or custom Chat Completions tool_choice values are supported",
                    )],
                )
            }
        }
        _ => (
            None,
            vec![loss(
                "tool_choice",
                "tool_choice",
                LossReason::UnsupportedSemantic,
                "Chat Completions tool_choice has no IR equivalent",
            )],
        ),
    }
}

/// N-CC-6 renders the IR's four tool-choice modes in Chat Completions form.
pub(crate) fn encode_tool_choice(choice: Option<&ToolChoice>) -> (Option<Value>, Option<Loss>) {
    let Some(choice) = choice else {
        return (None, None);
    };
    match choice.mode {
        ToolChoiceMode::Auto => (Some(json!(TOOL_CHOICE_AUTO)), None),
        ToolChoiceMode::None => (Some(json!(TOOL_CHOICE_NONE)), None),
        ToolChoiceMode::Any => (Some(json!(TOOL_CHOICE_REQUIRED)), None),
        ToolChoiceMode::Tool => {
            if choice.tool_type == Some(ToolType::Custom) {
                match choice.name.as_deref() {
                    Some(name) if !name.is_empty() => (
                        Some(json!({
                            "type": TOOL_TYPE_CUSTOM,
                            "custom": { "name": name }
                        })),
                        None,
                    ),
                    _ => (
                        None,
                        Some(loss(
                            "tool_choice",
                            "tool_choice",
                            LossReason::UnsupportedSemantic,
                            "IR named custom tool choice has no name",
                        )),
                    ),
                }
            } else if choice.tool_type == Some(ToolType::ApplyPatch) {
                (
                    None,
                    Some(loss(
                        "tool_choice",
                        "tool_choice",
                        LossReason::UnsupportedSemantic,
                        "apply_patch tool choices have no Chat Completions equivalent",
                    )),
                )
            } else {
                match choice.name.as_deref() {
                    Some(name) if !name.is_empty() => (
                        Some(json!({
                            "type": TOOL_TYPE_FUNCTION,
                            "function": { "name": name }
                        })),
                        None,
                    ),
                    _ => (
                        None,
                        Some(loss(
                            "tool_choice",
                            "tool_choice",
                            LossReason::UnsupportedSemantic,
                            "IR named tool choice has no function name",
                        )),
                    ),
                }
            }
        }
    }
}

/// N-CC-7 renders image blocks as the supported image_url content parts.
pub(crate) fn encode_image_block(
    media_type: Option<&str>,
    data: Option<&str>,
    url: Option<&str>,
    path: &str,
) -> Result<ContentPart, Loss> {
    let data = data.filter(|value| !value.is_empty());
    let url = url.filter(|value| !value.is_empty());
    if data.is_some() && url.is_some() {
        return Err(loss(
            path,
            "image",
            LossReason::UnsupportedSemantic,
            "IR image contains both data and URL",
        ));
    }
    if let Some(data) = data {
        let media_type = media_type.unwrap_or_default();
        if !media_type.to_lowercase().starts_with("image/") || media_type == "image/" {
            return Err(loss(
                path,
                "media_type",
                LossReason::UnsupportedSemantic,
                "IR image media type has no Chat Completions image_url equivalent",
            ));
        }
        return Ok(ContentPart {
            kind: CONTENT_PART_TYPE_IMAGE_URL.to_string(),
            image_url: Some(ImageURLWire {
                url: format!("data:{media_type};base64,{data}"),
            }),
            ..Default::default()
        });
    }
    if let Some(url) = url
        && is_valid_https_url(url)
    {
        return Ok(ContentPart {
            kind: CONTENT_PART_TYPE_IMAGE_URL.to_string(),
            image_url: Some(ImageURLWire {
                url: url.to_string(),
            }),
            ..Default::default()
        });
    }
    Err(loss(
        path,
        "image",
        LossReason::UnsupportedSemantic,
        "IR image has no supported Chat Completions image_url equivalent",
    ))
}

/// N-CC-8 renders normal user content as a string when text-only and as a
/// parts array when it contains images.
pub(crate) fn encode_user_content(
    blocks: &[Block],
    positions: &[usize],
    path: &str,
) -> (ContentValue, Vec<Loss>) {
    let mut parts: Vec<ContentPart> = Vec::new();
    let mut text = String::new();
    let mut has_image = false;
    let mut losses = Vec::new();
    for (index, block) in blocks.iter().enumerate() {
        let original_index = positions.get(index).copied().unwrap_or(index);
        match block {
            Block::Text { text: value, citations, native, signature, phase, .. } => {
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("{path}[{original_index}].signature"), "signature", LossReason::UnmappedField, "Chat Completions carries no signature field on content parts or tool_calls"));
                }
                losses.extend(oxa_ir::phase_omissions(
                    &format!("{path}[{original_index}].phase"),
                    phase.as_deref(),
                ));
                let pcb = oxa_ir::openai_breakpoint_wire(native);
                if pcb.is_some() {
                    has_image = true;
                }
                parts.push(ContentPart {
                    kind: CONTENT_PART_TYPE_TEXT.to_string(),
                    text: value.clone(),
                    prompt_cache_breakpoint: pcb,
                    ..Default::default()
                });
                text.push_str(value);
                if let Some(cites) = citations && !cites.is_empty() {
                    let has_anthropic = cites.iter().any(|c| c.source != "openai");
                    let has_openai = cites.iter().any(|c| c.source == "openai");
                    if has_anthropic {
                        losses.push(loss(
                            format!("{path}[{original_index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                    if has_openai {
                        losses.push(loss(
                            format!("{path}[{original_index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "openai text annotations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                }
            }
            Block::Compaction { .. } => losses.push(loss(
                format!("{path}[{original_index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "Anthropic compaction block cannot be represented on the target face",
            )),
            Block::EncryptedContent { .. } => losses.push(loss(
                format!("{path}[{original_index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::ENCRYPTED_CONTENT_LOSS_DETAIL,
            )),
            Block::RedactedThinking { .. } => losses.push(loss(
                format!("{path}[{original_index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "anthropic encrypted thinking replay state; the target face cannot preserve this block",
            )),
            Block::Image {
                media_type,
                data,
                url,
                native,
                ..
            } => match encode_image_block(
                media_type.as_deref(),
                data.as_deref(),
                url.as_deref(),
                &format!("{path}[{original_index}]"),
            ) {
                Ok(mut part) => {
                    has_image = true;
                    if let Some(v) = oxa_ir::openai_breakpoint_wire(native) {
                        part.prompt_cache_breakpoint = Some(v);
                    }
                    parts.push(part);
                }
                Err(image_loss) => losses.push(image_loss),
            },
            Block::Audio { source, .. } => {
                let format = match source {
                    AudioSource::Inline { media_type, .. } => match media_type.to_ascii_lowercase().as_str() {
                        "audio/wav" | "audio/x-wav" | "audio/wave" | "audio/vnd.wave" => Some("wav"),
                        "audio/mpeg" | "audio/mp3" => Some("mp3"),
                        _ => None,
                    },
                    AudioSource::Reference { .. } => None,
                };
                match (format, source) {
                    (Some(format), AudioSource::Inline { data, .. }) => {
                        has_image = true;
                        parts.push(ContentPart {
                            kind: "input_audio".into(),
                            input_audio: Some(InputAudioWire {
                                data: data.clone(),
                                format: format.into(),
                                invalid: false,
                            }),
                            ..Default::default()
                        });
                    }
                    _ => losses.push(loss(
                        format!("{path}[{original_index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "audio input has no representation on the target face",
                    )),
                }
            }
            Block::Document { file_id, data, url, media_type, text, content_text, content, native, .. } => {
                let mut count = 0;
                if file_id.as_ref().is_some_and(|s| !s.is_empty()) { count += 1; }
                if url.as_ref().is_some_and(|s| !s.is_empty()) { count += 1; }
                if data.as_ref().is_some_and(|s| !s.is_empty()) { count += 1; }
                let alt = text.as_ref().is_some_and(|s| !s.is_empty())
                    || content_text.as_ref().is_some_and(|s| !s.is_empty())
                    || !content.is_empty();
                if alt {
                    losses.push(loss(
                        format!("{path}[{original_index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        if count > 0 {
                            "IR DocumentBlock carries conflicting file sources"
                        } else {
                            "IR DocumentBlock carries no supported file source"
                        },
                    ));
                    continue;
                }
                if count == 0 {
                    losses.push(loss(
                        format!("{path}[{original_index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        "IR DocumentBlock carries no supported file source",
                    ));
                    continue;
                }
                if count > 1 {
                    losses.push(loss(
                        format!("{path}[{original_index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        "IR DocumentBlock carries conflicting file sources",
                    ));
                    continue;
                }
                if url.is_some() {
                    losses.push(loss(
                        format!("{path}[{original_index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        "Chat Completions file content parts do not support url sources; file dropped",
                    ));
                    continue;
                }
                if data.is_some() && media_type.as_deref().is_some_and(|m| m != "application/pdf") {
                    losses.push(loss(
                        format!("{path}[{original_index}]"),
                        "content",
                        LossReason::UnsupportedSemantic,
                        "Chat Completions file content parts do not support non-PDF media types; file dropped",
                    ));
                    continue;
                }
                has_image = true;
                let pcb = oxa_ir::openai_breakpoint_wire(native);
                if let Some(fid) = file_id {
                    parts.push(ContentPart {
                        kind: CONTENT_PART_TYPE_FILE.to_string(),
                        file: Some(FileWire {
                            file_id: Some(fid.clone()),
                            file_data: None,
                            filename: None,
                        }),
                        prompt_cache_breakpoint: pcb,
                        ..Default::default()
                    });
                } else if let Some(d) = data {
                    parts.push(ContentPart {
                        kind: CONTENT_PART_TYPE_FILE.to_string(),
                        file: Some(FileWire {
                            file_id: None,
                            file_data: Some(d.clone()),
                            filename: None,
                        }),
                        prompt_cache_breakpoint: pcb,
                        ..Default::default()
                    });
                }
            }
            Block::ToolReference { .. } => losses.push(loss(
                format!("{path}[{original_index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in Chat Completions",
            )),
            Block::ServerToolUse { .. } | Block::WebSearchToolResult { .. } => losses.push(loss(
                format!("{path}[{original_index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL,
            )),
            _ => losses.push(loss(
                format!("{path}[{original_index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in a Chat Completions user message",
            )),
        }
    }
    if has_image {
        (ContentValue::Parts(parts), losses)
    } else {
        (ContentValue::Text(text), losses)
    }
}

/// N-CC-9 renders assistant text and tool_use blocks, preserving the opaque
/// function.arguments text (INV-1; the Rust IR input already carries the raw
/// text without its JSON string envelope).
pub(crate) fn encode_assistant_message(
    blocks: &[Block],
    path: &str,
    gemini_compat_output: bool,
    signature_gate: Option<(&oxa_ir::SignatureGate, i64)>,
) -> Result<(Message, Vec<Loss>), Error> {
    let mut out = Message {
        role: ROLE_ASSISTANT.to_string(),
        ..Message::default()
    };
    let mut text = String::new();
    let mut reasoning = String::new();
    let mut has_reasoning = false;
    let mut losses = Vec::new();
    for (index, block) in blocks.iter().enumerate() {
        oxa_ir::validate_block_standard_fields(block, &format!("{path}[{index}]"))
            .map_err(|error| Error::new(format!("chatcompletions: {error}")))?;
        match block {
            Block::Text { text: value, citations, signature, phase, .. } => {
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("{path}[{index}].signature"), "signature", LossReason::UnmappedField, "Chat Completions carries no signature field on content parts or tool_calls"));
                }
                losses.extend(oxa_ir::phase_omissions(
                    &format!("{path}[{index}].phase"),
                    phase.as_deref(),
                ));
                text.push_str(value);
                if let Some(cites) = citations && !cites.is_empty() {
                    let has_anthropic = cites.iter().any(|c| c.source != "openai");
                    let has_openai = cites.iter().any(|c| c.source == "openai");
                    if has_anthropic {
                        losses.push(loss(
                            format!("{path}[{index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                    if has_openai {
                        losses.push(loss(
                            format!("{path}[{index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "openai text annotations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                }
            }
            Block::Audio { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "audio cannot be rendered in a Chat Completions assistant message",
            )),
            Block::Compaction { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "Anthropic compaction block cannot be represented on the target face",
            )),
            Block::EncryptedContent { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::ENCRYPTED_CONTENT_LOSS_DETAIL,
            )),
            Block::RedactedThinking { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "anthropic encrypted thinking replay state; the target face cannot preserve this block",
            )),
            Block::Thinking {
                thinking,
                signature,
                kind,
                ..
            } => {
                has_reasoning = true;
                reasoning.push_str(thinking);
                if signature
                    .as_deref()
                    .is_some_and(|signature| !signature.is_empty())
                {
                    losses.push(loss(
                        format!("{path}[{index}].signature"),
                        "signature",
                        LossReason::UnmappedField,
                        "Chat Completions reasoning_content has no signature field; the opaque signature is dropped",
                    ));
                }
                losses.extend(oxa_ir::thinking_kind_omissions(
                    &format!("{path}[{index}].kind"),
                    kind.as_deref(),
                ));
            }
            Block::ToolUse { id, name, input, signature, .. } => {
                let mut extra_content = None;
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    if gemini_compat_output {
                        if let Some((gate, message_index)) = signature_gate {
                            let (resolved, gate_loss) = gate.resolve(
                                oxa_ir::request_signature_ref(message_index, index as i64),
                                block,
                                &format!("{path}[{index}]"),
                            );
                            if let Some(gate_loss) = gate_loss {
                                losses.push(gate_loss);
                            } else if !resolved.is_empty() {
                                extra_content = Some(
                                    serde_json::json!({ "google": { "thought_signature": resolved } }),
                                );
                            }
                        } else {
                            extra_content = signature
                                .as_ref()
                                .map(|s| {
                                    serde_json::json!({ "google": { "thought_signature": s } })
                                });
                        }
                    } else {
                        losses.push(loss(
                            format!("{path}[{index}].signature"),
                            "signature",
                            LossReason::UnmappedField,
                            "Chat Completions carries no signature field on text content parts or tool_calls; enable gemini_compat_output to render extra_content (N-CC-18)",
                        ));
                    }
                }
                out.tool_calls.get_or_insert_with(Vec::new).push(ToolCall {
                    id: id.clone(),
                    kind: TOOL_TYPE_FUNCTION.to_string(),
                    function: Some(FunctionWire {
                        name: name.clone(),
                        description: String::new(),
                        parameters: None,
                        strict: None,
                        arguments: input.clone(),
                    }),
                    custom: None,
                    extra_content,
                });
            }
            Block::CustomToolUse { id, name, input, .. } => {
                out.tool_calls.get_or_insert_with(Vec::new).push(ToolCall {
                    id: id.clone(),
                    kind: TOOL_TYPE_CUSTOM.to_string(),
                    function: None,
                    custom: Some(CustomCallWire {
                        name: Some(name.clone()),
                        input: Some(input.clone()),
                    }),
                    extra_content: None,
                });
            }
            Block::Document { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "IR DocumentBlock cannot be rendered in a Chat Completions assistant message",
            )),
            Block::Image { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "IR block cannot be rendered in a Chat Completions assistant message",
            )),
            Block::ToolResult { .. } | Block::CustomToolResult { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "IR tool_result block cannot be rendered in a Chat Completions assistant message",
            )),
            Block::ToolReference { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in Chat Completions",
            )),
            Block::WebSearchCall { .. } => losses.push(loss(
                format!("{path}[{index}]"), "type", LossReason::UnsupportedSemantic,
                "Responses web_search_call has no Chat Completions equivalent",
            )),
            Block::CompactionItem { .. } => losses.push(loss(
                format!("{path}[{index}]"), "type", LossReason::UnsupportedSemantic,
                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
            )),
            Block::ServerToolUse { .. } | Block::WebSearchToolResult { .. } => losses.push(loss(
                format!("{path}[{index}]"), "type", LossReason::UnsupportedSemantic,
                oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL,
            )),
            Block::ApplyPatchToolUse { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "IR apply_patch_tool_use block cannot be rendered in a Chat Completions assistant message",
            )),
            Block::ApplyPatchToolResult { .. } => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "IR apply_patch_tool_result block cannot be rendered in a Chat Completions assistant message",
            )),
            Block::Refusal { refusal, category, phase, .. } => {
                losses.extend(oxa_ir::phase_omissions(
                    &format!("{path}[{index}].phase"),
                    phase.as_deref(),
                ));
                if out.refusal.is_none() {
                    out.refusal = Some(refusal.clone());
                    if category.is_some() {
                        losses.push(loss(
                            format!("{path}[{index}].category"),
                            "category",
                            LossReason::UnsupportedSemantic,
                            "Anthropic refusal category has no Chat Completions equivalent",
                        ));
                    }
                } else {
                    losses.push(loss(
                        format!("{path}[{index}]"),
                        "refusal",
                        LossReason::UnsupportedSemantic,
                        "Chat Completions supports only a single refusal; subsequent refusal block dropped",
                    ));
                }
            }
        }
    }
    if out.refusal.is_some() && text.is_empty() {
        out.content = Some(ContentValue::Null(()));
    } else {
        out.content = Some(ContentValue::Text(text));
    }
    if has_reasoning {
        out.reasoning_content = Some(reasoning);
    }
    Ok((out, losses))
}

/// N-CC-10 renders tool_result blocks as role:tool messages and reports
/// result content that Chat Completions cannot represent instead of panicking.
pub(crate) fn encode_tool_result(block: &Block, path: &str) -> (Message, Vec<Loss>) {
    if let Block::CustomToolResult {
        tool_use_id,
        output,
        status,
        ..
    } = block
    {
        let (message, mut losses) = match output {
            oxa_ir::CustomToolOutput::Text(t) => (
                Message {
                    role: ROLE_TOOL.to_string(),
                    content: Some(ContentValue::Text(t.clone())),
                    tool_call_id: tool_use_id.clone(),
                    ..Message::default()
                },
                Vec::new(),
            ),
            oxa_ir::CustomToolOutput::Content(blocks) => {
                let mut parts = Vec::new();
                let mut losses = Vec::new();
                for (index, inner) in blocks.iter().enumerate() {
                    match inner {
                        Block::Text {
                            text: value, phase, ..
                        } => {
                            parts.push(ContentPart {
                                kind: CONTENT_PART_TYPE_TEXT.to_string(),
                                text: value.clone(),
                                ..Default::default()
                            });
                            losses.extend(oxa_ir::phase_omissions(
                                &format!("{path}.output[{index}].phase"),
                                phase.as_deref(),
                            ));
                        }
                        Block::Image {
                            media_type,
                            data,
                            url,
                            ..
                        } => {
                            match encode_image_block(
                                media_type.as_deref(),
                                data.as_deref(),
                                url.as_deref(),
                                &format!("{path}.output[{index}]"),
                            ) {
                                Ok(p) => parts.push(p),
                                Err(l) => losses.push(l),
                            }
                        }
                        Block::Audio { .. } => losses.push(loss(
                            format!("{path}.output[{index}]"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            "audio input has no representation on the target face",
                        )),
                        _ => losses.push(loss(
                            format!("{path}.output[{index}]"),
                            "content",
                            LossReason::UnsupportedSemantic,
                            "this IR block cannot be rendered in a Chat Completions tool result",
                        )),
                    }
                }
                (
                    Message {
                        role: ROLE_TOOL.to_string(),
                        content: Some(ContentValue::Parts(parts)),
                        tool_call_id: tool_use_id.clone(),
                        ..Message::default()
                    },
                    losses,
                )
            }
        };
        if status.as_deref() == Some(TOOL_RESULT_STATUS_FAILED) {
            losses.push(loss(
                format!("{path}.status"),
                "status",
                LossReason::UnmappedField,
                "Chat Completions tool messages have no status field",
            ));
        }
        return (message, losses);
    }
    let Block::ToolResult {
        tool_use_id,
        content,
        is_error,
        ..
    } = block
    else {
        return (
            Message {
                role: ROLE_TOOL.to_string(),
                ..Message::default()
            },
            vec![loss(
                path,
                "content",
                LossReason::UnsupportedSemantic,
                "IR block is not a tool_result block",
            )],
        );
    };
    let mut text = String::new();
    let mut losses = Vec::new();
    for (index, inner) in content.iter().enumerate() {
        match inner {
            Block::Text {
                text: value,
                signature,
                phase,
                ..
            } => {
                text.push_str(value);
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("{path}.content[{index}].signature"), "signature", LossReason::UnmappedField, "Chat Completions carries no signature field on content parts or tool_calls"));
                }
                losses.extend(oxa_ir::phase_omissions(
                    &format!("{path}.content[{index}].phase"),
                    phase.as_deref(),
                ));
            }
            Block::Audio { .. } => losses.push(loss(
                format!("{path}.content[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "audio input has no representation on the target face",
            )),
            _ => losses.push(loss(
                format!("{path}.content[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in a Chat Completions tool result",
            )),
        }
    }
    if is_error == &Some(true) {
        losses.push(loss(
            format!("{path}.is_error"),
            "is_error",
            LossReason::UnmappedField,
            "Chat Completions tool messages have no is_error field",
        ));
    }
    (
        Message {
            role: ROLE_TOOL.to_string(),
            content: Some(ContentValue::Text(text)),
            tool_call_id: tool_use_id.clone(),
            ..Message::default()
        },
        losses,
    )
}

pub(crate) fn content_system(blocks: Vec<Block>, path: &str) -> (Vec<SystemBlock>, Vec<Loss>) {
    let mut out = Vec::with_capacity(blocks.len());
    let mut losses = Vec::new();
    for (index, block) in blocks.into_iter().enumerate() {
        match block {
            Block::Text { text, native, .. } => out.push(SystemBlock::Text {
                text,
                role: String::new(),
                native,
            }),
            _ => losses.push(loss(
                format!("{path}[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in the IR system field",
            )),
        }
    }
    (out, losses)
}
