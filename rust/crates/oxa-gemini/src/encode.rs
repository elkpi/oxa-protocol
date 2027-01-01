//! IR → Gemini encode (spec/18 §4, §6).

use oxa_ir::{
    AudioSource, Block, Loss, LossReason, NativeAnnotation, ReasoningEffort, ResponseFormat, Role,
    StopReason, Terminal, TerminalCategory, ToolChoiceMode, ToolType, classify_tool_calls,
    terminal_not_encodable_loss, validate_terminal, validate_usage,
};
use serde_json::{Map, Value, value::RawValue};

use crate::config::Config;
use crate::error::Error;
use crate::types::{
    Blob, Candidate, Content, FileData, FunctionCall, FunctionCallingConfig, FunctionDeclaration,
    FunctionResponse, GenerationConfig, Part, Request as WireRequest, Response as WireResponse,
    ThinkingConfig, Tool as WireTool, ToolConfig,
};

fn loss_media_type(path: &str, losses: &mut Vec<Loss>) {
    losses.push(loss(
        path,
        "media_type",
        LossReason::UnsupportedSemantic,
        "Gemini image URLs require a media type",
    ));
}

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path: path.to_string(),
        field: field.to_string(),
        reason,
        detail: detail.to_string(),
    }
}
fn foreign_native_losses(native: &[NativeAnnotation], loc: &str, losses: &mut Vec<Loss>) {
    for ann in native {
        if ann.source != "google" {
            losses.push(loss(
                &format!("{loc}.native.{}", ann.kind),
                &ann.kind,
                LossReason::UnmappedField,
                &format!("Gemini {} has no IR equivalent", ann.kind),
            ));
        }
    }
}

fn unmapped(path: &str, field: &str) -> Loss {
    loss(
        path,
        field,
        LossReason::UnmappedField,
        &format!("Gemini {field} has no IR equivalent"),
    )
}

struct EncodedCall {
    name: String,
    native: bool,
}

fn index_calls(
    config: &Config,
    request: &oxa_ir::Request,
) -> Result<Vec<(String, EncodedCall)>, Error> {
    let mut out: Vec<(String, EncodedCall)> = Vec::new();
    for message in &request.messages {
        for block in &message.content {
            if let Block::ToolUse { id, name, .. } = block {
                if out.iter().any(|(existing, _)| existing == id) {
                    return Err(Error::new(format!("gemini: duplicate tool-use id {id:?}")));
                }
                out.push((
                    id.clone(),
                    EncodedCall {
                        name: name.clone(),
                        native: !config.is_synthetic_id(id),
                    },
                ));
            }
        }
    }
    Ok(out)
}

fn call_of<'a>(calls: &'a [(String, EncodedCall)], id: &str) -> Result<&'a EncodedCall, Error> {
    calls
        .iter()
        .find(|(existing, _)| existing == id)
        .map(|(_, call)| call)
        .ok_or_else(|| {
            Error::new(format!(
                "gemini: tool result id {id:?} has no matching call"
            ))
        })
}

fn has_tool_result(blocks: &[Block]) -> bool {
    blocks.iter().any(|b| matches!(b, Block::ToolResult { .. }))
}

/// One merged message with its original positions (spec/18). `paths` are the
/// original per-block loss paths; `refs` are the original
/// `(message index, block index)` positions the signature gate resolves
/// against — merging must not shift binding positions.
struct MergedMessage {
    message: oxa_ir::Message,
    paths: Vec<String>,
    refs: Vec<(i64, i64)>,
}

/// Groups adjacent same-role messages.
fn merge_same_role(messages: &[oxa_ir::Message]) -> Vec<MergedMessage> {
    let mut out: Vec<MergedMessage> = Vec::with_capacity(messages.len());
    for (i, message) in messages.iter().enumerate() {
        let paths = (0..message.content.len())
            .map(|j| format!("messages[{i}].content[{j}]"))
            .collect::<Vec<_>>();
        let refs = (0..message.content.len())
            .map(|j| (i as i64, j as i64))
            .collect::<Vec<_>>();
        let merge = out.last().is_some_and(|last| {
            last.message.role == message.role
                && !(last.message.role == Role::User && has_tool_result(&last.message.content))
        });
        if merge {
            let last = out.last_mut().expect("checked");
            last.message.content.extend(message.content.clone());
            last.paths.extend(paths);
            last.refs.extend(refs);
        } else {
            out.push(MergedMessage {
                message: message.clone(),
                paths,
                refs,
            });
        }
    }
    out
}

fn raw_object(token: &str, what: &str) -> Result<Box<RawValue>, Error> {
    let trimmed = token.trim();
    let value: Value = serde_json::from_str(trimmed)
        .map_err(|err| Error::new(format!("gemini: {what}: {err}")))?;
    if !value.is_object() {
        return Err(Error::new(format!("gemini: {what} must be a JSON object")));
    }
    RawValue::from_string(trimmed.to_string()).map_err(|err| Error::new(err.to_string()))
}

/// Resolves a signature host block through the request gate. Without a
/// gate the original signature wins; under a gate the returned value is
/// authoritative — an omitted signature stays omitted.
fn resolve_gate_signature(
    gate: Option<&oxa_ir::SignatureGate>,
    refs: Option<&[(i64, i64)]>,
    index: usize,
    block: &Block,
    loc: &str,
    losses: &mut Vec<Loss>,
    original: Option<String>,
) -> Option<String> {
    let Some(gate) = gate else {
        return original;
    };
    let (message_index, block_index) = refs
        .and_then(|refs| refs.get(index).copied())
        .unwrap_or((-1, -1));
    let (signature, loss) = gate.resolve(
        oxa_ir::request_signature_ref(message_index, block_index),
        block,
        loc,
    );
    if let Some(loss) = loss {
        losses.push(loss);
    }
    if signature.is_empty() {
        None
    } else {
        Some(signature)
    }
}

/// Shared state for one [`encode_parts`] pass.
struct PartsEncoder<'a> {
    config: &'a Config,
    calls: &'a [(String, EncodedCall)],
    saw_call: bool,
    losses: &'a mut Vec<Loss>,
    allow_audio: bool,
    gate: Option<&'a oxa_ir::SignatureGate>,
    refs: Option<&'a [(i64, i64)]>,
}

impl PartsEncoder<'_> {
    fn encode_parts(
        &mut self,
        blocks: &[Block],
        paths: (&str, Option<&[String]>),
    ) -> Result<Vec<Part>, Error> {
        let config = self.config;
        let calls = self.calls;
        let gate = self.gate;
        let refs = self.refs;
        let allow_audio = self.allow_audio;
        let saw_call = &mut self.saw_call;
        let losses = &mut *self.losses;
        let mut parts = Vec::new();
        for (i, block) in blocks.iter().enumerate() {
            let loc = paths.1.map_or_else(
                || format!("{}[{i}]", paths.0),
                |original| original[i].clone(),
            );
            oxa_ir::validate_block_standard_fields(block, &loc)
                .map_err(|error| Error::new(format!("gemini: {error}")))?;
            match block {
                Block::Text {
                    text,
                    citations,
                    signature,
                    native,
                    phase,
                    ..
                } => {
                    let signature = resolve_gate_signature(
                        gate,
                        refs,
                        i,
                        block,
                        &loc,
                        losses,
                        signature.clone(),
                    );
                    if blocks.len() > 1
                        && text.is_empty()
                        && signature.as_deref().is_none_or(str::is_empty)
                        && citations.as_ref().is_none_or(|list| list.is_empty())
                        && native.is_empty()
                    {
                        continue;
                    }
                    losses.extend(oxa_ir::phase_omissions(
                        &format!("{loc}.phase"),
                        phase.as_deref(),
                    ));
                    if citations.as_ref().is_some_and(|c| !c.is_empty()) {
                        losses.push(loss(
                            &format!("{loc}.citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "Gemini has no text citations field",
                        ));
                    }
                    for ann in native {
                        losses.push(unmapped(&format!("{loc}.native.{}", ann.kind), &ann.kind));
                    }
                    parts.push(Part {
                        text: Some(text.clone()),
                        thought_signature: signature,
                        ..Part::default()
                    });
                }
                Block::Thinking {
                    thinking,
                    signature,
                    kind,
                    native,
                    ..
                } => {
                    foreign_native_losses(native, &loc, losses);
                    let signature = resolve_gate_signature(
                        gate,
                        refs,
                        i,
                        block,
                        &loc,
                        losses,
                        signature.clone(),
                    );
                    losses.extend(oxa_ir::thinking_kind_omissions(
                        &format!("{loc}.kind"),
                        kind.as_deref(),
                    ));
                    parts.push(Part {
                        text: Some(thinking.clone()),
                        thought: Some(true),
                        thought_signature: signature,
                        ..Part::default()
                    });
                }
                Block::Audio { source, .. } => {
                    validate_audio_source(source, &loc)?;
                    if !allow_audio {
                        losses.push(loss(
                            &loc,
                            "type",
                            LossReason::UnsupportedSemantic,
                            "audio input has no representation on the target face",
                        ));
                    } else {
                        let previous = parts.len();
                        match source {
                            oxa_ir::AudioSource::Inline { media_type, data } => parts.push(Part {
                                inline_data: Some(Blob {
                                    mime_type: media_type.clone(),
                                    data: data.clone(),
                                    extra: Vec::new(),
                                }),
                                ..Part::default()
                            }),
                            oxa_ir::AudioSource::Reference {
                                provider,
                                reference_type,
                                value,
                                media_type,
                            } if provider == "google" && reference_type == "file_uri" => {
                                parts.push(Part {
                                    file_data: Some(FileData {
                                        mime_type: media_type.clone().unwrap_or_default(),
                                        file_uri: value.clone(),
                                        extra: Vec::new(),
                                    }),
                                    ..Part::default()
                                });
                            }
                            _ => losses.push(loss(
                                &loc,
                                "type",
                                LossReason::UnsupportedSemantic,
                                "audio input has no representation on the target face",
                            )),
                        }
                        if parts.len() > previous {
                            losses.extend(oxa_ir::audio_native_omission_losses(
                                block, &loc, "gemini",
                            ));
                        }
                    }
                }
                Block::Image {
                    media_type,
                    data,
                    url,
                    native,
                    ..
                } => {
                    if let Some(data) = data {
                        parts.push(Part {
                            inline_data: Some(Blob {
                                mime_type: media_type.clone().unwrap_or_default(),
                                data: data.clone(),
                                extra: Vec::new(),
                            }),
                            ..Part::default()
                        });
                    } else if let Some(url) = url {
                        if media_type.as_deref().is_none_or(str::is_empty) {
                            loss_media_type(&loc, losses);
                        } else {
                            parts.push(Part {
                                file_data: Some(FileData {
                                    mime_type: media_type.clone().unwrap_or_default(),
                                    file_uri: url.clone(),
                                    extra: Vec::new(),
                                }),
                                ..Part::default()
                            });
                        }
                    } else {
                        return Err(Error::new(format!(
                            "gemini: {loc} image carries neither data nor url"
                        )));
                    }
                    foreign_native_losses(native, &loc, losses);
                }
                Block::Document {
                    media_type,
                    data,
                    url,
                    file_id,
                    native,
                    ..
                } => {
                    if file_id.is_some()
                        || media_type
                            .as_deref()
                            .is_some_and(|media| media != "application/pdf")
                    {
                        return Err(Error::new(format!(
                            "gemini: {loc} document must be an inline or URL PDF"
                        )));
                    }
                    if let Some(data) = data {
                        parts.push(Part {
                            inline_data: Some(Blob {
                                mime_type: "application/pdf".into(),
                                data: data.clone(),
                                extra: Vec::new(),
                            }),
                            ..Part::default()
                        });
                    } else if let Some(url) = url {
                        parts.push(Part {
                            file_data: Some(FileData {
                                mime_type: "application/pdf".into(),
                                file_uri: url.clone(),
                                extra: Vec::new(),
                            }),
                            ..Part::default()
                        });
                    } else {
                        return Err(Error::new(format!(
                            "gemini: {loc} document carries neither data nor url"
                        )));
                    }
                    foreign_native_losses(native, &loc, losses);
                }
                Block::ToolUse {
                    id,
                    name,
                    input,
                    signature,
                    native,
                    ..
                } => {
                    if id.is_empty() || name.is_empty() {
                        return Err(Error::new(format!(
                            "gemini: {loc} functionCall requires non-empty id and name"
                        )));
                    }
                    foreign_native_losses(native, &loc, losses);
                    if !*saw_call && signature.as_deref().is_none_or(str::is_empty) {
                        losses.push(loss(
                            &loc,
                            "signature",
                            LossReason::Degraded,
                            "function call history carries no thought signature",
                        ));
                    }
                    *saw_call = true;
                    let signature = resolve_gate_signature(
                        gate,
                        refs,
                        i,
                        block,
                        &loc,
                        losses,
                        signature.clone(),
                    );
                    let args = raw_object(input, "functionCall args")?;
                    parts.push(Part {
                        function_call: Some(FunctionCall {
                            id: if config.is_synthetic_id(id) {
                                String::new()
                            } else {
                                id.clone()
                            },
                            name: name.clone(),
                            args: Some(args),
                            extra: Vec::new(),
                        }),
                        thought_signature: signature,
                        ..Part::default()
                    });
                }
                Block::ToolResult {
                    tool_use_id,
                    content,
                    is_error,
                    native,
                    ..
                } => {
                    foreign_native_losses(native, &loc, losses);
                    let call = call_of(calls, tool_use_id)?;
                    let (response, parts_children, native_text) = encode_function_response(
                        content,
                        is_error.unwrap_or(false),
                        native,
                        &loc,
                        calls,
                        losses,
                    )?;
                    let _ = native_text;
                    parts.push(Part {
                        function_response: Some(FunctionResponse {
                            id: if call.native {
                                tool_use_id.clone()
                            } else {
                                String::new()
                            },
                            name: call.name.clone(),
                            response: Some(response),
                            parts: parts_children,
                            extra: Vec::new(),
                        }),
                        ..Part::default()
                    });
                }
                Block::Refusal { refusal, phase, .. } => {
                    losses.push(loss(
                        &loc,
                        "type",
                        LossReason::Degraded,
                        "refusal content is rendered as text",
                    ));
                    losses.extend(oxa_ir::phase_omissions(
                        &format!("{loc}.phase"),
                        phase.as_deref(),
                    ));
                    parts.push(Part {
                        text: Some(refusal.clone()),
                        ..Part::default()
                    });
                }
                Block::CompactionItem { .. } => {
                    losses.push(loss(
                        &loc,
                        "type",
                        LossReason::UnsupportedSemantic,
                        oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
                    ));
                }
                Block::CustomToolUse { .. } | Block::CustomToolResult { .. } => {
                    losses.push(loss(
                        &loc,
                        "type",
                        LossReason::UnsupportedSemantic,
                        "Gemini has no custom tool representation",
                    ));
                }
                Block::Compaction { .. } => {
                    losses.push(loss(
                        &loc,
                        "type",
                        LossReason::UnsupportedSemantic,
                        "Anthropic compaction block cannot be represented on the target face",
                    ));
                }
                _ => {
                    losses.push(loss(
                        &loc,
                        "type",
                        LossReason::UnsupportedSemantic,
                        "Gemini has no equivalent for this block",
                    ));
                }
            }
        }
        Ok(parts)
    }
}

fn encode_function_response(
    content: &[Block],
    is_error: bool,
    native: &[NativeAnnotation],
    path: &str,
    _calls: &[(String, EncodedCall)],
    losses: &mut Vec<Loss>,
) -> Result<(Box<RawValue>, Vec<Part>, String), Error> {
    let key = if is_error { "error" } else { "output" };
    let mut raw_annotation = String::new();
    for ann in native {
        if ann.source == "google" && ann.kind == "function_response" {
            raw_annotation = ann.value.clone();
            break;
        }
    }
    if !raw_annotation.is_empty()
        && content.len() == 1
        && let Block::Text {
            text,
            signature: None,
            phase,
            native: inner_native,
            ..
        } = &content[0]
        && let Ok(parsed @ Value::Object(_)) = serde_json::from_str::<Value>(&raw_annotation)
        && crate::decode::function_response_text(&parsed, &raw_annotation)
            == (text.clone(), is_error)
    {
        foreign_native_losses(inner_native, &format!("{path}.content[0]"), losses);
        losses.extend(oxa_ir::phase_omissions(
            &format!("{path}.content[0].phase"),
            phase.as_deref(),
        ));
        return Ok((
            RawValue::from_string(raw_annotation).expect("raw"),
            Vec::new(),
            text.clone(),
        ));
    }
    let mut text = String::new();
    let mut all_text = true;
    let mut children: Vec<Part> = Vec::with_capacity(content.len());
    for (i, inner) in content.iter().enumerate() {
        let inner_path = format!("{path}.content[{i}]");
        match inner {
            Block::Text {
                text: inner_text,
                phase,
                native: inner_native,
                ..
            } => {
                foreign_native_losses(inner_native, &inner_path, losses);
                losses.extend(oxa_ir::phase_omissions(
                    &format!("{inner_path}.phase"),
                    phase.as_deref(),
                ));
                text.push_str(inner_text);
                children.push(Part {
                    text: Some(inner_text.clone()),
                    ..Part::default()
                });
            }
            Block::Audio { source, .. } => {
                validate_audio_source(source, &inner_path)?;
                all_text = false;
                let previous = children.len();
                match source {
                    oxa_ir::AudioSource::Inline { media_type, data } => children.push(Part {
                        inline_data: Some(Blob {
                            mime_type: media_type.clone(),
                            data: data.clone(),
                            extra: Vec::new(),
                        }),
                        ..Part::default()
                    }),
                    oxa_ir::AudioSource::Reference {
                        provider,
                        reference_type,
                        value,
                        media_type,
                    } if provider == "google" && reference_type == "file_uri" => {
                        children.push(Part {
                            file_data: Some(FileData {
                                mime_type: media_type.clone().unwrap_or_default(),
                                file_uri: value.clone(),
                                extra: Vec::new(),
                            }),
                            ..Part::default()
                        });
                    }
                    _ => losses.push(loss(
                        &inner_path,
                        "type",
                        LossReason::UnsupportedSemantic,
                        "audio input has no representation on the target face",
                    )),
                }
                if children.len() > previous {
                    losses.extend(oxa_ir::audio_native_omission_losses(
                        inner,
                        &inner_path,
                        "gemini",
                    ));
                }
            }
            Block::Image {
                media_type,
                data,
                url,
                ..
            } => {
                all_text = false;
                if let Some(data) = data {
                    children.push(Part {
                        inline_data: Some(Blob {
                            mime_type: media_type.clone().unwrap_or_default(),
                            data: data.clone(),
                            extra: Vec::new(),
                        }),
                        ..Part::default()
                    });
                } else if let Some(url) = url {
                    if media_type.as_deref().is_none_or(str::is_empty) {
                        loss_media_type(&inner_path, losses);
                    } else {
                        children.push(Part {
                            file_data: Some(FileData {
                                mime_type: media_type.clone().unwrap_or_default(),
                                file_uri: url.clone(),
                                extra: Vec::new(),
                            }),
                            ..Part::default()
                        });
                    }
                } else {
                    return Err(Error::new(format!(
                        "gemini: {inner_path} image carries neither data nor url"
                    )));
                }
            }
            Block::Document {
                media_type,
                data,
                url,
                file_id,
                ..
            } => {
                all_text = false;
                if file_id.is_some()
                    || media_type
                        .as_deref()
                        .is_some_and(|media| media != "application/pdf")
                {
                    return Err(Error::new(format!(
                        "gemini: {inner_path} document must be an inline or URL PDF"
                    )));
                }
                if let Some(data) = data {
                    children.push(Part {
                        inline_data: Some(Blob {
                            mime_type: "application/pdf".into(),
                            data: data.clone(),
                            extra: Vec::new(),
                        }),
                        ..Part::default()
                    });
                } else if let Some(url) = url {
                    children.push(Part {
                        file_data: Some(FileData {
                            mime_type: "application/pdf".into(),
                            file_uri: url.clone(),
                            extra: Vec::new(),
                        }),
                        ..Part::default()
                    });
                } else {
                    return Err(Error::new(format!(
                        "gemini: {inner_path} document carries neither data nor url"
                    )));
                }
            }
            _ => {
                return Err(Error::new(format!(
                    "gemini: {inner_path} non-text tool result content is not implemented"
                )));
            }
        }
    }
    let payload = if children.len() <= 1 && all_text {
        serde_json::to_string(&Map::from_iter([(
            key.to_string(),
            Value::String(text.clone()),
        )]))
        .map_err(|err| Error::new(err.to_string()))?
    } else {
        serde_json::to_string(&Map::from_iter([(
            key.to_string(),
            Value::String(String::new()),
        )]))
        .map_err(|err| Error::new(err.to_string()))?
    };
    Ok((
        RawValue::from_string(payload).map_err(|err| Error::new(err.to_string()))?,
        if children.len() <= 1 && all_text {
            Vec::new()
        } else {
            children
        },
        text,
    ))
}

fn validate_audio_source(source: &AudioSource, loc: &str) -> Result<(), Error> {
    let invalid = || Error::new(format!("gemini: {loc}: invalid audio source"));
    match source {
        AudioSource::Inline { media_type, data } => {
            if media_type.len() <= 6
                || !media_type.as_bytes()[..6].eq_ignore_ascii_case(b"audio/")
                || data.is_empty()
            {
                return Err(invalid());
            }
        }
        AudioSource::Reference {
            provider,
            reference_type,
            value,
            media_type,
        } => {
            if value.is_empty() {
                return Err(invalid());
            }
            if let Some(media) = media_type
                && (media.len() <= 6 || !media.as_bytes()[..6].eq_ignore_ascii_case(b"audio/"))
            {
                return Err(invalid());
            }
            let valid = (provider == "openai" && reference_type == "file_id")
                || (provider == "google" && reference_type == "file_uri" && media_type.is_some());
            if !valid {
                return Err(invalid());
            }
        }
    }
    Ok(())
}

/// Renders an IR request as a Gemini body (spec/18 §4).
pub fn encode_request(
    request: &oxa_ir::Request,
    config: &Config,
) -> Result<(WireRequest, Vec<Loss>), Error> {
    encode_request_with_plan(request, config, None, None)
}

/// [`encode_request`] under checked signature replay (spec/01 §3.10). Passing
/// bindings (even empty) or a declared origin gates every supported host at
/// its exact original position; rejected signatures are omitted with one
/// `unmapped-field` loss each. Legacy entries are unchanged.
pub fn encode_request_with_signatures(
    request: &oxa_ir::Request,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(WireRequest, Vec<Loss>), Error> {
    let gate = options
        .request_gate(request, oxa_ir::SignatureOrigin::GenerateContent, "gemini")
        .map_err(|err| Error::new(err.to_string()))?;
    encode_request_with_plan(request, config, None, gate.as_ref())
}

/// [`encode_request_with_signatures`] rendered as JSON text.
pub fn encode_request_json_with_signatures(
    request: &oxa_ir::Request,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    let (wire, losses) = encode_request_with_signatures(request, options, config)?;
    let out = serde_json::to_string(&wire).map_err(|err| Error::new(err.to_string()))?;
    Ok((out, losses))
}

type StrictEncodeWithPlan = (
    Option<WireRequest>,
    Vec<Loss>,
    Option<oxa_ir::StrictRequestPlan>,
);

/// Strict-encoding helper that retains the plan for JSON splices.
fn encode_request_strict_with_plan(
    request: &oxa_ir::Request,
    config: &Config,
) -> Result<StrictEncodeWithPlan, Error> {
    encode_request(request, config)?;
    let plan = oxa_ir::plan_strict_request(
        request,
        oxa_ir::SCHEMA_TARGET_GEMINI,
        &oxa_ir::StrictOptions::default(),
    )
    .map_err(|err| Error::new(format!("gemini: {err}")))?;
    let Some(planned) = plan.request.clone() else {
        return Ok((None, plan.losses, None));
    };
    let (wire, losses) = encode_request_with_plan(&planned, config, Some(&plan), None)?;
    Ok((Some(wire), losses, Some(plan)))
}

/// [`encode_request`] with strict schema handling (spec/24 N-SC-2). Each schema
/// is written to the host the plan chose (N-SC-9). A refusal returns no request
/// and only its refusal losses. Gemini needs no response format name.
pub fn encode_request_strict_schema(
    request: &oxa_ir::Request,
    config: &Config,
    _schema_fallback_name: &str,
) -> Result<(Option<WireRequest>, Vec<Loss>), Error> {
    let (wire, losses, _) = encode_request_strict_with_plan(request, config)?;
    Ok((wire, losses))
}

fn encode_request_with_plan(
    request: &oxa_ir::Request,
    config: &Config,
    schema_plan: Option<&oxa_ir::StrictRequestPlan>,
    gate: Option<&oxa_ir::SignatureGate>,
) -> Result<(WireRequest, Vec<Loss>), Error> {
    if oxa_ir::has_running_tool_results(request) {
        return Err(Error::new(
            "gemini: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)",
        ));
    }
    oxa_ir::validate_tool_availability(request).map_err(|err| Error::new(err.to_string()))?;
    oxa_ir::validate_native_request(request).map_err(|err| Error::new(err.to_string()))?;
    let mut losses = Vec::new();
    for (index, _item) in request.compaction_items.iter().enumerate() {
        losses.push(loss(
            &format!("compaction_items[{index}]"),
            "type",
            LossReason::UnsupportedSemantic,
            oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
        ));
    }
    for (index, group) in request.tool_change_groups.iter().enumerate() {
        if group.parts.is_empty() {
            losses.push(loss(
                &format!("tool_change_groups[{index}]"),
                "tools",
                LossReason::UnsupportedSemantic,
                "empty positional tool group cannot be represented on the target face",
            ));
        }
        for (part_index, part) in group.parts.iter().enumerate() {
            let is_text = matches!(part, oxa_ir::ToolChangePart::Text { .. });
            losses.push(loss(
                &format!("tool_change_groups[{index}].parts[{part_index}]"),
                if is_text { "type" } else { "op" },
                LossReason::UnsupportedSemantic,
                if is_text {
                    "positional system text has no equivalent on the target face"
                } else {
                    "positional tool availability change cannot be represented on the target face"
                },
            ));
        }
    }
    let mut out = WireRequest::default();
    let mut dialect = response_schema_dialect(request)?;
    if let Some(plan) = schema_plan {
        match plan.response_format_host() {
            oxa_ir::SCHEMA_DIALECT_GEMINI_SCHEMA => dialect = Some("response_schema"),
            oxa_ir::SCHEMA_DIALECT_GEMINI_JSON_SCHEMA => dialect = Some("response_json_schema"),
            _ => {}
        }
    }

    for (i, block) in request.system.iter().enumerate() {
        let SystemBlock::Text { text, native, role } = block;
        let _ = role;
        let instruction = out.system_instruction.get_or_insert_with(Content::default);
        instruction.parts.push(Part {
            text: Some(text.clone()),
            ..Part::default()
        });
        if !role.is_empty() && role != "user" {
            losses.push(loss(
                &format!("system[{i}]"),
                "role",
                LossReason::Degraded,
                "Gemini has no developer system tier",
            ));
        }
        for ann in native {
            if ann.source != "google" {
                losses.push(unmapped(
                    &format!("system[{i}].native.{}", ann.kind),
                    &ann.kind,
                ));
            }
        }
    }

    let calls = index_calls(config, request)?;
    for merged in merge_same_role(&request.messages) {
        let role = if merged.message.role == Role::Assistant {
            "model"
        } else {
            "user"
        };
        let mut content = Content {
            role: role.to_string(),
            parts: Vec::new(),
            extra: Vec::new(),
        };
        let mut encoder = PartsEncoder {
            config,
            calls: &calls,
            saw_call: false,
            losses: &mut losses,
            allow_audio: merged.message.role == oxa_ir::Role::User,
            gate,
            refs: Some(&merged.refs),
        };
        let parts = encoder.encode_parts(&merged.message.content, ("", Some(&merged.paths)))?;
        content.parts.extend(parts);
        out.contents.push(content);
    }

    for (i, tool) in request.tools.iter().flatten().enumerate() {
        let path = format!("tools[{i}]");
        match tool.tool_type {
            None | Some(ToolType::Function) => {
                let mut schema_key = tool
                    .native
                    .iter()
                    .find(|ann| ann.source == "google" && ann.kind == "function_parameters")
                    .map(|ann| serde_json::from_str::<String>(&ann.value))
                    .transpose()
                    .map_err(|err| Error::new(err.to_string()))?
                    .unwrap_or_else(|| "parameters".to_string());
                if let Some(plan) = schema_plan {
                    match plan.tool_host(i) {
                        oxa_ir::SCHEMA_DIALECT_GEMINI_SCHEMA => {
                            schema_key = "parameters".to_string();
                        }
                        oxa_ir::SCHEMA_DIALECT_GEMINI_JSON_SCHEMA => {
                            schema_key = "parametersJsonSchema".to_string();
                        }
                        _ => {}
                    }
                }
                if schema_key != "parameters" && schema_key != "parametersJsonSchema" {
                    return Err(Error::new(format!(
                        "gemini: {path} invalid function parameters annotation"
                    )));
                }
                let Some(schema) = &tool.input_schema else {
                    return Err(Error::new(format!(
                        "gemini: {path} function tool requires input_schema"
                    )));
                };
                let mut declaration = FunctionDeclaration {
                    name: tool.name.clone(),
                    description: tool.description.clone(),
                    ..FunctionDeclaration::default()
                };
                // Source bytes stay on the IR and are spliced by the JSON strict
                // entry. The declaration itself keeps the released field set, so
                // its serialization is the parsed value (spec/24 §13).
                if schema_key == "parameters" {
                    declaration.parameters = Some(schema.clone());
                } else {
                    declaration.parameters_json_schema = Some(schema.clone());
                }
                let response_schema = tool
                    .native
                    .iter()
                    .find(|ann| ann.source == "google" && ann.kind == "response_schema");
                let response_json_schema = tool
                    .native
                    .iter()
                    .find(|ann| ann.source == "google" && ann.kind == "response_json_schema");
                if response_schema.is_some() && response_json_schema.is_some() {
                    return Err(Error::new(format!(
                        "gemini: {path} has both response_schema and response_json_schema annotations"
                    )));
                }
                if let Some(response_schema) = response_schema {
                    declaration.response = serde_json::from_str(&response_schema.value).ok();
                }
                if let Some(schema) = response_json_schema {
                    declaration.response_json_schema = serde_json::from_str(&schema.value).ok();
                }
                if tool.strict.is_some() {
                    losses.push(loss(
                        &format!("{path}.strict"),
                        "strict",
                        LossReason::UnmappedField,
                        "Gemini has no strict field",
                    ));
                }
                for ann in &tool.native {
                    if ann.source != "google" {
                        losses.push(loss(
                            &format!("{path}.native.{}", ann.kind),
                            &ann.kind,
                            LossReason::UnmappedField,
                            &format!("Gemini {} has no IR equivalent", ann.kind),
                        ));
                    }
                }
                out.tools.push(WireTool {
                    function_declarations: vec![declaration],
                    members: Vec::new(),
                });
            }
            Some(ToolType::Native) => {
                let source = tool.source.as_deref().unwrap_or_default();
                if source != "google" {
                    losses.push(loss(
                        &path,
                        "type",
                        LossReason::UnsupportedSemantic,
                        &format!(
                            "native tool {:?} from {:?} cannot be represented by the target protocol",
                            tool.name, source
                        ),
                    ));
                    continue;
                }
                let definition = tool.definition.clone().unwrap_or_default();
                let parsed: Value = serde_json::from_str(&definition).map_err(|err| {
                    Error::new(format!("gemini: {path} google definition: {err}"))
                })?;
                let Value::Object(map) = parsed else {
                    return Err(Error::new(format!(
                        "gemini: {path} google definition is not a one-member object"
                    )));
                };
                if map.len() != 1 || !map.contains_key(&tool.name) {
                    return Err(Error::new(format!(
                        "gemini: {path} google definition is not a one-member object"
                    )));
                }
                let member = serde_json::to_string(&map[&tool.name])
                    .map_err(|err| Error::new(err.to_string()))?;
                let raw =
                    RawValue::from_string(member).map_err(|err| Error::new(err.to_string()))?;
                // One wire item per adjacent Google native tool, merged back
                // when the previous item also carries the same member name.
                if let Some(previous) = out.tools.last_mut()
                    && previous.function_declarations.is_empty()
                    && !previous.members.iter().any(|(key, _)| key == &tool.name)
                {
                    previous.members.push((tool.name.clone(), raw));
                } else {
                    out.tools.push(WireTool {
                        function_declarations: Vec::new(),
                        members: vec![(tool.name.clone(), raw)],
                    });
                }
            }
            Some(ToolType::Custom) | Some(ToolType::ApplyPatch) => {
                losses.push(loss(
                    &path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Gemini has no custom tool representation",
                ));
            }
        }
    }

    if let Some(choice) = &request.tool_choice {
        if choice.disable_parallel.is_some() {
            losses.push(loss(
                "tool_choice.disable_parallel",
                "disable_parallel",
                LossReason::UnmappedField,
                "Gemini has no parallel tool switch",
            ));
        }
        let mut emit = true;
        if choice.mode == ToolChoiceMode::Tool {
            if choice.name.is_none() {
                return Err(Error::new("gemini: tool choice requires a function name"));
            }
            if tool_choice_dropped(request) {
                // N-GM-24: the whole choice is omitted rather than widened.
                emit = false;
                losses.push(loss(
                    "tool_choice",
                    "tool_choice",
                    LossReason::UnsupportedSemantic,
                    "Gemini tool choice names a dropped tool",
                ));
            }
        }
        if emit {
            let mode = match choice.mode {
                ToolChoiceMode::Auto => "AUTO",
                ToolChoiceMode::None => "NONE",
                ToolChoiceMode::Any => "ANY",
                ToolChoiceMode::Tool => "ANY",
            };
            let mut fc = FunctionCallingConfig {
                mode: mode.to_string(),
                allowed_function_names: Vec::new(),
                extra: Vec::new(),
            };
            if choice.mode == ToolChoiceMode::Tool
                && let Some(name) = &choice.name
            {
                fc.allowed_function_names.push(name.clone());
            }
            out.tool_config = Some(ToolConfig {
                function_calling_config: Some(fc),
                extra: Vec::new(),
            });
        }
    }

    let (generation, pl) = encode_params(request, dialect)?;
    losses.extend(pl);
    out.generation_config = generation;

    for (i, ann) in request.native.iter().enumerate() {
        if ann.source == "anthropic" && ann.kind == oxa_ir::NATIVE_KIND_RESUMPTION {
            let field = ann
                .omission
                .as_ref()
                .map(|om| om.field.as_str())
                .filter(|field| !field.is_empty())
                .unwrap_or("resumption");
            let reason = ann
                .omission
                .as_ref()
                .map(|om| om.reason)
                .unwrap_or(LossReason::UnsupportedSemantic);
            let detail = ann
                .omission
                .as_ref()
                .and_then(|om| om.detail.as_deref())
                .filter(|detail| !detail.is_empty())
                .unwrap_or(oxa_ir::RESUMPTION_LOSS_DETAIL);
            losses.push(loss(&format!("native[{i}]"), field, reason, detail));
            continue;
        }
        if ann.source != "google" {
            losses.push(loss(
                &format!("native[{i}]"),
                "source",
                LossReason::UnsupportedSemantic,
                &format!("unsupported native option source {:?}", ann.source),
            ));
            continue;
        }
        if ann.kind == "safety_settings" {
            out.safety_settings = Some(
                RawValue::from_string(ann.value.trim().to_string())
                    .map_err(|err| Error::new(err.to_string()))?,
            );
        }
    }
    Ok((out, losses))
}

/// N-GM-24: whether a named `tool_choice` references a tool Gemini drops.
fn tool_choice_dropped(request: &oxa_ir::Request) -> bool {
    let Some(choice) = &request.tool_choice else {
        return false;
    };
    let kind = choice.tool_type.unwrap_or(ToolType::Function);
    !request.tools.iter().flatten().any(|tool| {
        tool.name == choice.name.as_deref().unwrap_or_default()
            && match kind {
                ToolType::Function => {
                    matches!(tool.tool_type, None | Some(ToolType::Function))
                }
                ToolType::Native => {
                    tool.tool_type == Some(ToolType::Native)
                        && tool.source.as_deref() == Some("google")
                }
                _ => false,
            }
    })
}

/// N-GM-29: returns the single `response_schema`/`response_json_schema`
/// dialect annotation on a request, rejecting both regardless of order.
fn response_schema_dialect(request: &oxa_ir::Request) -> Result<Option<&str>, Error> {
    let mut dialect = None;
    for ann in &request.native {
        if ann.source != "google"
            || (ann.kind != "response_schema" && ann.kind != "response_json_schema")
        {
            continue;
        }
        if dialect.is_some() {
            return Err(Error::new(
                "gemini: responseSchema and responseJsonSchema are mutually exclusive",
            ));
        }
        dialect = Some(ann.kind.as_str());
    }
    Ok(dialect)
}

fn encode_params(
    request: &oxa_ir::Request,
    dialect: Option<&str>,
) -> Result<(Option<GenerationConfig>, Vec<Loss>), Error> {
    let params = request.params.as_ref();
    let mut losses = Vec::new();
    let mut wire = GenerationConfig::default();
    if let Some(params) = params {
        if params.stop_sequences.as_ref().is_some_and(|s| s.len() > 5) {
            return Err(Error::new(
                "gemini: at most five stop sequences are supported",
            ));
        }
        wire = GenerationConfig {
            temperature: params.temperature,
            top_p: params.top_p,
            max_output_tokens: params.max_tokens,
            stop_sequences: params.stop_sequences.clone().unwrap_or_default(),
            response_logprobs: params.logprobs,
            logprobs: params.top_logprobs,
            ..GenerationConfig::default()
        };
        if params.verbosity.is_some() {
            losses.push(loss(
                "params.verbosity",
                "verbosity",
                LossReason::UnmappedField,
                "Gemini has no verbosity field",
            ));
        }
        // A reasoning effort a thinking budget projected is restored as that budget
        // below, not as a thinkingLevel (N-NAT-3 §3.1).
        let effort_from_budget = request.native.iter().any(|ann| {
            ann.source == "google"
                && ann.kind == "thinking_budget"
                && ann.projection.as_ref().is_some_and(|p| {
                    p.origin == "budget" && Some(p.effort) == params.reasoning_effort
                })
        });
        if !effort_from_budget {
            match params.reasoning_effort {
                None => {}
                Some(ReasoningEffort::Minimal) => {
                    wire.thinking_config = Some(ThinkingConfig {
                        thinking_level: "MINIMAL".into(),
                        ..ThinkingConfig::default()
                    });
                }
                Some(ReasoningEffort::Low) => {
                    wire.thinking_config = Some(ThinkingConfig {
                        thinking_level: "LOW".into(),
                        ..ThinkingConfig::default()
                    });
                }
                Some(ReasoningEffort::Medium) => {
                    wire.thinking_config = Some(ThinkingConfig {
                        thinking_level: "MEDIUM".into(),
                        ..ThinkingConfig::default()
                    });
                }
                Some(ReasoningEffort::High) => {
                    wire.thinking_config = Some(ThinkingConfig {
                        thinking_level: "HIGH".into(),
                        ..ThinkingConfig::default()
                    });
                }
                Some(ReasoningEffort::XHigh) => {
                    wire.thinking_config = Some(ThinkingConfig {
                        thinking_level: "XHIGH".into(),
                        ..ThinkingConfig::default()
                    });
                }
                Some(ReasoningEffort::Max) => {
                    wire.thinking_config = Some(ThinkingConfig {
                        thinking_level: "XHIGH".into(),
                        ..ThinkingConfig::default()
                    });
                    losses.push(loss(
                        "params.reasoning_effort",
                        "reasoning_effort",
                        LossReason::Degraded,
                        "IR max reasoning effort degrades to XHIGH",
                    ));
                }
            }
        }
        match &params.response_format {
            None => {}
            Some(ResponseFormat::Text) => wire.response_mime_type = "text/plain".into(),
            Some(ResponseFormat::JsonObject) => wire.response_mime_type = "application/json".into(),
            Some(ResponseFormat::JsonSchema {
                name,
                description,
                schema,
                schema_raw,
                strict,
            }) => {
                // The raw-text sidecar is authoritative: a schema value edited without
                // refreshing its raw text is a structural error (spec/01 §3.7.1).
                // Native annotations only name the source dialect and never
                // override the value. The check uses the schema depth boundary,
                // so a 128-level schema serde_json's cap rejects is not misread.
                if let Some(text) = schema_raw.as_deref() {
                    oxa_ir::verify_schema_source(text, &Value::Object(schema.clone())).map_err(
                        |reason| {
                            if reason.contains("no longer matches") {
                                Error::new(
                                    "gemini: response schema source no longer matches its value",
                                )
                            } else {
                                Error::new(format!("gemini: invalid response schema: {reason}"))
                            }
                        },
                    )?;
                }
                wire.response_mime_type = "application/json".into();
                let schema_text = schema_raw
                    .clone()
                    .unwrap_or_else(|| serde_json::to_string(schema).expect("schema"));
                if schema_text.trim().is_empty() {
                    return Err(Error::new("gemini: json_schema requires a schema"));
                }
                let schema_raw_value = RawValue::from_string(schema_text.trim().to_string())
                    .map_err(|err| Error::new(err.to_string()))?;
                // N-GM-29: the dialect annotation selects the wire member; the
                // value always comes from the IR.
                if dialect == Some("response_schema") {
                    wire.response_schema = Some(schema_raw_value);
                } else {
                    wire.response_json_schema = Some(schema_raw_value);
                }
                if !name.is_empty() {
                    losses.push(loss(
                        "params.response_format.name",
                        "name",
                        LossReason::UnmappedField,
                        "Gemini has no response format name field",
                    ));
                }
                if description.is_some() {
                    losses.push(loss(
                        "params.response_format.description",
                        "description",
                        LossReason::UnmappedField,
                        "Gemini has no response format description field",
                    ));
                }
                if strict.is_some() {
                    losses.push(loss(
                        "params.response_format.strict",
                        "strict",
                        LossReason::UnmappedField,
                        "Gemini has no strict field",
                    ));
                }
            }
        }
    }
    if request.metadata.as_ref().is_some_and(|m| !m.is_empty()) {
        losses.push(loss(
            "metadata",
            "metadata",
            LossReason::UnmappedField,
            "Gemini has no metadata field",
        ));
    }
    let json_schema = matches!(
        params.and_then(|p| p.response_format.as_ref()),
        Some(ResponseFormat::JsonSchema { .. })
    );
    let mut thinking_budget = false;
    for ann in &request.native {
        if ann.source != "google" {
            continue;
        }
        match ann.kind.as_str() {
            "top_k" => {
                let value: i64 = serde_json::from_str(&ann.value).map_err(|err| {
                    Error::new(format!("gemini: invalid top_k {:?}: {err}", ann.value))
                })?;
                wire.top_k = Some(value);
            }
            "thinking_include_thoughts" => {
                let value: bool = serde_json::from_str(&ann.value).map_err(|err| {
                    Error::new(format!(
                        "gemini: invalid thinking_include_thoughts {:?}: {err}",
                        ann.value
                    ))
                })?;
                wire.thinking_config
                    .get_or_insert_with(ThinkingConfig::default)
                    .include_thoughts = Some(value);
            }
            "thinking_budget" => {
                let value: i64 = serde_json::from_str(&ann.value).map_err(|err| {
                    Error::new(format!(
                        "gemini: invalid thinking_budget {:?}: {err}",
                        ann.value
                    ))
                })?;
                let level_set = wire
                    .thinking_config
                    .as_ref()
                    .is_some_and(|t| !t.thinking_level.is_empty());
                if level_set {
                    losses.push(loss(
                        "params.reasoning_effort",
                        "thinking_budget",
                        LossReason::UnmappedField,
                        "thinking budget has no field when a thinking level is set",
                    ));
                    continue;
                }
                wire.thinking_config
                    .get_or_insert_with(ThinkingConfig::default)
                    .thinking_budget = Some(value);
                thinking_budget = true;
            }
            "response_schema" | "response_json_schema" => {
                // The dialect selected the member when the schema was written;
                // the value always comes from the IR.
            }
            "text_enum_mime" => {
                // The MIME only restores a json_schema projection.
                if !json_schema {
                    continue;
                }
                wire.response_mime_type = serde_json::from_str(&ann.value).map_err(|err| {
                    Error::new(format!(
                        "gemini: invalid text_enum_mime {:?}: {err}",
                        ann.value
                    ))
                })?;
            }
            "safety_settings" | "thinking_level" | "response_mime_type" => {}
            other => {
                losses.push(unmapped(&format!("native.{other}"), other));
            }
        }
    }
    let _ = thinking_budget;
    if generation_config_empty(&wire) {
        return Ok((None, losses));
    }
    Ok((Some(wire), losses))
}

fn generation_config_empty(wire: &GenerationConfig) -> bool {
    wire.temperature.is_none()
        && wire.top_p.is_none()
        && wire.top_k.is_none()
        && wire.max_output_tokens.is_none()
        && wire.stop_sequences.is_empty()
        && wire.candidate_count.is_none()
        && wire.seed.is_none()
        && wire.presence_penalty.is_none()
        && wire.frequency_penalty.is_none()
        && wire.response_mime_type.is_empty()
        && wire.response_schema.is_none()
        && wire.response_json_schema.is_none()
        && wire.response_logprobs.is_none()
        && wire.logprobs.is_none()
        && wire.thinking_config.is_none()
}

/// Renders an IR response as a Gemini document (spec/18 §6).
pub fn encode_response(
    response: &oxa_ir::Response,
    config: &Config,
) -> Result<(WireResponse, Vec<Loss>), Error> {
    let mut losses = Vec::new();
    let mut parts = Vec::new();
    let empty_calls: Vec<(String, EncodedCall)> = Vec::new();
    let mut encoder = PartsEncoder {
        config,
        calls: &empty_calls,
        saw_call: false,
        losses: &mut losses,
        allow_audio: false,
        gate: None,
        refs: None,
    };
    parts.extend(encoder.encode_parts(&response.content, ("content", None))?);
    let finish_reason = match response.stop_reason {
        StopReason::EndTurn | StopReason::ToolUse => "STOP",
        StopReason::MaxTokens => "MAX_TOKENS",
        StopReason::Refusal => "SAFETY",
        StopReason::StopSequence => {
            losses.push(loss(
                "stop_reason",
                "stop_reason",
                LossReason::UnmappedValue,
                "Gemini has no stop sequence name",
            ));
            "STOP"
        }
        StopReason::Other => {
            return Err(Error::new(
                "gemini: IR stop_reason other has no Gemini equivalent",
            ));
        }
    };
    let (usage, usage_losses) = crate::usage::encode_usage_metadata(&response.usage)?;
    losses.extend(usage_losses);
    if response.resumption.is_some() {
        losses.push(loss(
            "stop_details.resumption",
            "resumption",
            LossReason::UnsupportedSemantic,
            oxa_ir::RESUMPTION_LOSS_DETAIL,
        ));
    }
    Ok((
        WireResponse {
            response_id: response.id.clone(),
            model_version: config.map_model(&response.model),
            candidates: vec![Candidate {
                index: 0,
                content: Some(Content {
                    role: "model".into(),
                    parts,
                    extra: Vec::new(),
                }),
                finish_reason: finish_reason.to_string(),
                ..Candidate::default()
            }],
            usage_metadata: Some(usage),
            ..WireResponse::default()
        },
        losses,
    ))
}

/// Explicit Gemini encode entry reading the non-document terminal companion.
/// A refused category returns no document and one response.status loss; the
/// default encoder never reads a companion.
pub fn encode_response_with_terminal(
    response: &oxa_ir::Response,
    terminal: &Terminal,
    config: &Config,
) -> Result<(Option<WireResponse>, Vec<Loss>), Error> {
    validate_terminal(terminal, response.stop_reason)
        .map_err(|error| Error::new(error.to_string()))?;
    validate_usage(&response.usage).map_err(|error| Error::new(error.to_string()))?;
    match terminal.category {
        TerminalCategory::Completed | TerminalCategory::Refusal => {
            encode_response(response, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::RequiresAction => {
            let calls = classify_tool_calls(&response.content);
            if !calls.any {
                return Err(Error::new(
                    "gemini: requires_action terminal has no tool call block",
                ));
            }
            if !calls.function {
                return Ok((None, vec![terminal_not_encodable_loss(terminal)]));
            }
            encode_response(response, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::Failed
        | TerminalCategory::Incomplete
        | TerminalCategory::Cancelled
        | TerminalCategory::BudgetExceeded => {
            Ok((None, vec![terminal_not_encodable_loss(terminal)]))
        }
    }
}

pub fn encode_request_json_strict_schema(
    request: &oxa_ir::Request,
    config: &Config,
    _schema_fallback_name: &str,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    match encode_request_strict_with_plan(request, config)? {
        (None, losses, _) => Ok((None, losses)),
        (Some(wire), losses, plan) => {
            let plan = plan.expect("a successful plan carries its request");
            let raw = serde_json::to_string(&wire).map_err(|err| Error::new(err.to_string()))?;
            let raw = splice_tool_schema_text(&plan, raw)?;
            Ok((Some(raw), losses))
        }
    }
}

/// [`encode_request_strict_schema`] under checked signature replay
/// (spec/01 §3.10). The gate participates on both the N-SC-12 structural
/// probe and the planned encode; schema handling is unchanged.
pub fn encode_request_strict_schema_with_signatures(
    request: &oxa_ir::Request,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
    _schema_fallback_name: &str,
) -> Result<(Option<WireRequest>, Vec<Loss>), Error> {
    oxa_ir::encode_strict_request_with_signatures(
        request,
        options,
        oxa_ir::SignatureTarget {
            origin: oxa_ir::SignatureOrigin::GenerateContent,
            name: "gemini",
        },
        |planned| {
            oxa_ir::plan_strict_request(
                planned,
                oxa_ir::SCHEMA_TARGET_GEMINI,
                &oxa_ir::StrictOptions::default(),
            )
            .map_err(|err| Error::new(format!("gemini: {err}")))
        },
        |gate| encode_request_with_plan(request, config, None, gate).map(|_| ()),
        |planned, plan, gate| encode_request_with_plan(planned, config, Some(plan), gate),
        |err| Error::new(err.to_string()),
    )
}

/// [`encode_request_json_strict_schema`] under checked signature replay.
pub fn encode_request_json_strict_schema_with_signatures(
    request: &oxa_ir::Request,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
    _schema_fallback_name: &str,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    oxa_ir::encode_strict_request_with_signatures(
        request,
        options,
        oxa_ir::SignatureTarget {
            origin: oxa_ir::SignatureOrigin::GenerateContent,
            name: "gemini",
        },
        |planned| {
            oxa_ir::plan_strict_request(
                planned,
                oxa_ir::SCHEMA_TARGET_GEMINI,
                &oxa_ir::StrictOptions::default(),
            )
            .map_err(|err| Error::new(format!("gemini: {err}")))
        },
        |gate| encode_request_with_plan(request, config, None, gate).map(|_| ()),
        |planned, plan, gate| {
            let (wire, losses) = encode_request_with_plan(planned, config, Some(plan), gate)?;
            let raw = serde_json::to_string(&wire).map_err(|err| Error::new(err.to_string()))?;
            let raw = splice_tool_schema_text(plan, raw)?;
            Ok((raw, losses))
        },
        |err| Error::new(err.to_string()),
    )
}

/// Writes each planned tool schema's verified source text back into the
/// rendered document (N-SC-13). The plan also fixes which member —
/// `parameters` or `parametersJsonSchema` — the splice targets.
fn splice_tool_schema_text(plan: &oxa_ir::StrictRequestPlan, raw: String) -> Result<String, Error> {
    let Some(planned) = plan.request.clone() else {
        return Err(Error::new("gemini: strict plan refused without an error"));
    };
    let mut splices = Vec::new();
    // The schema member depends on each tool's planned host, so the steps live
    // in two prebuilt paths and each splice borrows one.
    let name_steps = [
        oxa_ir::WirePath::key("functionDeclarations"),
        oxa_ir::WirePath::Index(0),
        oxa_ir::WirePath::key("name"),
    ];
    let parameters = [
        oxa_ir::WirePath::key("functionDeclarations"),
        oxa_ir::WirePath::Index(0),
        oxa_ir::WirePath::key("parameters"),
    ];
    let parameters_json_schema = [
        oxa_ir::WirePath::key("functionDeclarations"),
        oxa_ir::WirePath::Index(0),
        oxa_ir::WirePath::key("parametersJsonSchema"),
    ];
    for (index, tool) in planned.tools.iter().flatten().enumerate() {
        let Some(schema) = &tool.input_schema else {
            continue;
        };
        let schema_steps = match plan.tool_host(index) {
            oxa_ir::SCHEMA_DIALECT_GEMINI_JSON_SCHEMA => &parameters_json_schema,
            _ => &parameters,
        };
        splices.push(oxa_ir::ToolSchemaSplice {
            name: &tool.name,
            schema,
            raw: tool.input_schema_raw.as_deref(),
            schema_steps,
        });
    }
    oxa_ir::splice_named_tool_schemas(raw, &name_steps, &splices)
        .map_err(|error| Error::new(format!("gemini: {error}")))
}

pub fn encode_request_json(
    request: &oxa_ir::Request,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    let (wire, losses) = encode_request(request, config)?;
    let raw = serde_json::to_string(&wire).map_err(|err| Error::new(err.to_string()))?;
    Ok((raw, losses))
}

pub fn encode_response_json(
    response: &oxa_ir::Response,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    let (wire, losses) = encode_response(response, config)?;
    let raw = serde_json::to_string(&wire).map_err(|err| Error::new(err.to_string()))?;
    Ok((raw, losses))
}

use oxa_ir::SystemBlock;
