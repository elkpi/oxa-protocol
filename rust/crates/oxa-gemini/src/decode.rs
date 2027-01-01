//! Gemini → IR decode (spec/18 §3, §5).

use oxa_ir::{
    Block, Loss, LossReason, Message, NativeAnnotation, ReasoningEffort, Role, StopReason,
    SystemBlock, Tool, ToolChoice, ToolChoiceMode, ToolType, WebCitation,
};
use serde_json::Value;

use crate::citations::{CitationMetadataRef, CitationPart, extract_web_citations};
use crate::config::Config;
use crate::error::Error;
use crate::types::{
    Content, FunctionResponse, GenerationConfig, Part, Request, Response, Tool as WireTool,
    ToolConfig,
};

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path: path.to_string(),
        field: field.to_string(),
        reason,
        detail: detail.to_string(),
    }
}

fn unmapped_field(path: &str, field: &str) -> Loss {
    loss(
        path,
        field,
        LossReason::UnmappedField,
        &format!("Gemini {field} has no IR equivalent"),
    )
}

struct Call {
    id: String,
    name: String,
    native_id: String,
    matched: bool,
}

struct CallRegistry {
    calls: Vec<Call>,
}

impl CallRegistry {
    fn add(&mut self, id: &str, name: &str, native_id: &str) {
        self.calls.push(Call {
            id: id.to_owned(),
            name: name.to_owned(),
            native_id: native_id.to_owned(),
            matched: false,
        });
    }

    fn resolve(&mut self, id: &str, name: &str) -> Result<String, Error> {
        if !id.is_empty() {
            for call in &mut self.calls {
                if call.native_id != id || call.matched {
                    continue;
                }
                if call.name != name {
                    return Err(Error::new(format!(
                        "gemini: functionResponse name {name:?} conflicts with call {id:?}"
                    )));
                }
                call.matched = true;
                return Ok(call.id.clone());
            }
        }
        for call in &mut self.calls {
            if call.name == name && !call.matched && (id.is_empty() || call.native_id.is_empty()) {
                call.matched = true;
                return Ok(call.id.clone());
            }
        }
        if !id.is_empty() {
            return Err(Error::new(format!(
                "gemini: functionResponse id {id:?} has no matching call"
            )));
        }
        Err(Error::new(format!(
            "gemini: functionResponse name {name:?} has no matching call"
        )))
    }
}

/// Converts a Gemini request body into the IR (spec/18 §3).
pub fn decode_request(
    wire: &Request,
    config: &Config,
) -> Result<(oxa_ir::Request, Vec<Loss>), Error> {
    let mut losses = Vec::new();
    let model = if wire.model.is_empty() {
        config.map_model(&config.request_model)
    } else {
        config.map_model(&wire.model)
    };

    let mut system = Vec::new();
    if let Some(instruction) = &wire.system_instruction {
        if !instruction.role.is_empty() && instruction.role != "user" {
            return Err(Error::new("gemini: systemInstruction role must be user"));
        }
        for (i, part) in instruction.parts.iter().enumerate() {
            let Some(part_text) = &part.text else {
                return Err(Error::new("gemini: systemInstruction requires text parts"));
            };
            system.push(SystemBlock::Text {
                text: part_text.clone(),
                native: Vec::new(),
                role: String::new(),
            });
            for (key, _) in &part.extra {
                losses.push(unmapped_field(
                    &format!("systemInstruction.parts[{i}].{key}"),
                    key,
                ));
            }
        }
        for (key, _) in &instruction.extra {
            losses.push(unmapped_field(&format!("systemInstruction.{key}"), key));
        }
    }

    let mut calls = CallRegistry { calls: Vec::new() };
    let mut messages = Vec::new();
    for (i, content) in wire.contents.iter().enumerate() {
        messages.push(decode_content(content, i, &mut calls, &mut losses)?);
    }
    merge_scattered_tool_results(&mut messages);
    for message in &mut messages {
        if message.content.is_empty() {
            message.content.push(text_block(String::new()));
        }
    }
    order_tool_results(&mut messages)?;

    let mut tools = Vec::new();
    for (i, item) in wire.tools.iter().enumerate() {
        decode_tool(item, i, &mut tools, &mut losses)?;
    }

    let mut tool_choice = None;
    if let Some(tool_config) = &wire.tool_config {
        tool_choice = decode_tool_choice(tool_config, &mut losses)?;
    }

    let (params, native, pl) = decode_params(wire.generation_config.as_ref())?;
    losses.extend(pl);

    let mut native = native;
    if let Some(settings) = &wire.safety_settings {
        native.push(NativeAnnotation {
            source: "google".into(),
            kind: "safety_settings".into(),
            value: settings.get().trim().to_string(),
            omission: None,
            projection: None,
        });
    }
    for (key, _) in &wire.extra {
        losses.push(unmapped_field(key, key));
    }

    let params = if params == oxa_ir::Params::default() {
        None
    } else {
        Some(params)
    };
    Ok((
        oxa_ir::Request {
            model,
            system,
            messages,
            tools: if tools.is_empty() { None } else { Some(tools) },
            tool_choice,
            params,
            metadata: None,
            native,
            tool_change_groups: Vec::new(),
            compaction_items: Vec::new(),
        },
        losses,
    ))
}

/// Converts one GenerateContentResponse into the IR (spec/18 §5).
pub fn decode_response(
    wire: &Response,
    config: &Config,
) -> Result<(oxa_ir::Response, Vec<Loss>), Error> {
    let (response, _, losses) = decode_response_internal(wire, config, false)?;
    Ok((response, losses))
}

/// [`decode_response`] plus the non-document WebCitation companion extracted
/// from groundingMetadata/citationMetadata (spec/18 §5.1).
pub fn decode_response_with_citations(
    wire: &Response,
    config: &Config,
) -> Result<(oxa_ir::Response, Vec<WebCitation>, Vec<Loss>), Error> {
    decode_response_internal(wire, config, true)
}

fn decode_response_internal(
    wire: &Response,
    config: &Config,
    with_citations: bool,
) -> Result<(oxa_ir::Response, Vec<WebCitation>, Vec<Loss>), Error> {
    let mut losses = Vec::new();
    let usage = crate::usage::decode_usage_metadata(wire.usage_metadata.as_ref(), &mut losses)?;
    if wire.candidates.is_empty() {
        if let Some(feedback) = &wire.prompt_feedback
            && !feedback.block_reason.is_empty()
        {
            losses.push(loss(
                "promptFeedback.blockReason",
                "blockReason",
                LossReason::Degraded,
                "promptFeedback block reason degrades to refusal",
            ));
            decode_safety_ratings(
                "promptFeedback.safetyRatings",
                &feedback.safety_ratings,
                &mut losses,
            );
            for (key, _) in &feedback.extra {
                losses.push(unmapped_field(&format!("promptFeedback.{key}"), key));
            }
            for (key, _) in &wire.extra {
                losses.push(unmapped_field(key, key));
            }
            return Ok((
                oxa_ir::Response {
                    id: wire.response_id.clone(),
                    model: config.map_model(&wire.model_version),
                    content: Vec::new(),
                    stop_reason: StopReason::Refusal,
                    stop_sequence: None,
                    usage,
                    resumption: None,
                },
                Vec::new(),
                losses,
            ));
        }
        return Err(Error::new("gemini: response carries no candidates"));
    }
    for i in 1..wire.candidates.len() {
        losses.push(loss(
            &format!("candidates[{i}]"),
            "type",
            LossReason::UnsupportedSemantic,
            "additional candidates are not represented",
        ));
    }
    let candidate = &wire.candidates[0];
    let citations_with_metadata = with_citations
        && (candidate.grounding_metadata.is_some() || candidate.citation_metadata.is_some());
    let mut content = Vec::new();
    let mut part_block_indexes: Vec<i64> = Vec::new();
    let mut part_is_text: Vec<bool> = Vec::new();
    let mut part_own_text_empty: Vec<bool> = Vec::new();
    let mut calls = CallRegistry { calls: Vec::new() };
    if let Some(candidate_content) = &candidate.content {
        let mut part_blocks: Vec<Option<Block>> = Vec::with_capacity(candidate_content.parts.len());
        for (j, part) in candidate_content.parts.iter().enumerate() {
            let block = decode_part(
                part,
                0,
                j,
                &mut calls,
                &mut losses,
                PartContext {
                    role: "model",
                    in_response: true,
                },
                Some(&format!("candidates[0].content.parts[{j}]")),
            )?;
            part_blocks.push(block);
        }
        if citations_with_metadata {
            for block in &part_blocks {
                let (is_text, own_text_empty) = match block {
                    Some(Block::Text { text, .. }) => (true, text.is_empty()),
                    _ => (false, false),
                };
                part_is_text.push(is_text);
                part_own_text_empty.push(own_text_empty);
            }
        }
        (content, part_block_indexes) = coalesce_signed_empty_text(part_blocks);
        for (key, _) in &candidate_content.extra {
            losses.push(unmapped_field(&format!("candidates[0].content.{key}"), key));
        }
    }
    let stop = decode_finish_reason(&candidate.finish_reason, &content, &mut losses)?;
    for (present, key) in [
        (!candidate.finish_message.is_empty(), "finishMessage"),
        (candidate.safety_ratings.is_some(), "safetyRatings"),
        (
            !with_citations && candidate.citation_metadata.is_some(),
            "citationMetadata",
        ),
        (
            !with_citations && candidate.grounding_metadata.is_some(),
            "groundingMetadata",
        ),
        (
            candidate.url_context_metadata.is_some(),
            "urlContextMetadata",
        ),
        (candidate.avg_logprobs.is_some(), "avgLogprobs"),
        (candidate.logprobs_result.is_some(), "logprobsResult"),
        (candidate.token_count.is_some(), "tokenCount"),
        (
            !candidate.continuation_token.is_empty(),
            "continuationToken",
        ),
    ] {
        if present {
            losses.push(loss(
                &format!("candidates[0].{key}"),
                key,
                LossReason::UnmappedField,
                &format!("Gemini candidate field {key} has no IR equivalent"),
            ));
        }
    }
    let mut citations: Vec<WebCitation> = Vec::new();
    if citations_with_metadata {
        let mut parts: Vec<CitationPart<'_>> = Vec::with_capacity(part_block_indexes.len());
        for (j, &block_index) in part_block_indexes.iter().enumerate() {
            let mut text: &str = "";
            let mut is_text = false;
            // N-GM-64 verifies against the part's own text: a signed empty part
            // merged by N-GM-26 keeps its empty text, so a range inside it
            // reports L31; BlockIndex is the final IR position.
            if block_index >= 0 && part_is_text.get(j).copied().unwrap_or(false) {
                is_text = true;
                if !part_own_text_empty.get(j).copied().unwrap_or(false)
                    && let Some(Block::Text {
                        text: block_text, ..
                    }) = content.get(block_index as usize)
                {
                    text = block_text.as_str();
                }
            }
            parts.push(CitationPart {
                block_index: if is_text { block_index } else { -1 },
                text,
                is_text,
            });
        }
        let doc = CitationMetadataRef {
            grounding: candidate.grounding_metadata.as_ref(),
            citation: candidate.citation_metadata.as_ref(),
        };
        let (found, metadata_losses) = extract_web_citations(&[doc], &parts)?;
        citations = found;
        losses.extend(metadata_losses);
    }
    for (key, _) in &candidate.extra {
        losses.push(loss(
            &format!("candidates[0].{key}"),
            key,
            LossReason::UnmappedField,
            &format!("Gemini candidate field {key} has no IR equivalent"),
        ));
    }
    for (key, _) in &wire.extra {
        losses.push(unmapped_field(key, key));
    }
    Ok((
        oxa_ir::Response {
            id: wire.response_id.clone(),
            model: config.map_model(&wire.model_version),
            content,
            stop_reason: stop,
            stop_sequence: None,
            usage,
            resumption: None,
        },
        citations,
        losses,
    ))
}

fn bind_tool_schema_sources(
    raw: &str,
    wire: &Request,
    request: &mut oxa_ir::Request,
) -> Result<(), Error> {
    let Some(tools) = request.tools.as_mut() else {
        return Ok(());
    };
    // Decode emits one IR tool per function declaration and then one per
    // non-function member, in wire order. Mirror that order so a native member
    // never takes the next function tool's slot.
    let mut slot = 0;
    for (tool_index, item) in wire.tools.iter().enumerate() {
        for declaration_index in 0..item.function_declarations.len() {
            if slot < tools.len() {
                for member in ["parameters", "parametersJsonSchema"] {
                    let path = [
                        oxa_ir::WirePath::key("tools"),
                        oxa_ir::WirePath::Index(tool_index),
                        oxa_ir::WirePath::key("functionDeclarations"),
                        oxa_ir::WirePath::Index(declaration_index),
                        oxa_ir::WirePath::key(member),
                    ];
                    let source = oxa_ir::raw_json_at_wire(raw, &path)
                        .map_err(|err| Error::new(err.to_string()))?;
                    if let Some(source) = source {
                        tools[slot].input_schema_raw = Some(source.to_string());
                        break;
                    }
                }
            }
            slot += 1;
        }
        slot += item.members.len();
    }
    Ok(())
}

pub fn decode_request_json(
    raw: &str,
    config: &Config,
) -> Result<(oxa_ir::Request, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let wire: Request =
        serde_json::from_str(raw).map_err(|err| Error::new(format!("gemini: request: {err}")))?;
    let (mut request, mut losses) = decode_request(&wire, config)?;
    bind_tool_schema_sources(raw, &wire, &mut request)?;
    order_json_losses(raw, &mut losses)?;
    Ok((request, losses))
}

#[derive(Clone, PartialEq, Eq, Hash)]
enum PathSeg {
    Key(String),
    Index(usize),
}

/// Splits a loss path into segments; a root key containing dots stays one segment.
fn parse_path_segs(path: &str) -> Vec<PathSeg> {
    let chars: Vec<char> = path.chars().collect();
    let mut segments = Vec::new();
    let mut i = 0;
    while i < chars.len() {
        match chars[i] {
            '.' => i += 1,
            '[' => {
                let mut j = i + 1;
                while j < chars.len() && chars[j] != ']' {
                    j += 1;
                }
                let digits: String = chars[i + 1..j].iter().collect();
                if let Ok(index) = digits.parse::<usize>() {
                    segments.push(PathSeg::Index(index));
                }
                i = if j < chars.len() { j + 1 } else { j };
            }
            _ => {
                let start = i;
                while i < chars.len() && chars[i] != '.' && chars[i] != '[' {
                    i += 1;
                }
                segments.push(PathSeg::Key(chars[start..i].iter().collect()));
            }
        }
    }
    segments
}

fn loss_field_key(loss: &Loss) -> (Vec<PathSeg>, String) {
    if loss.path == loss.field {
        return (Vec::new(), loss.field.clone());
    }
    // Peel the full field name before parsing, so a member that itself
    // contains dots or brackets stays one segment.
    let suffix = format!(".{}", loss.field);
    if let Some(parent) = loss.path.strip_suffix(&suffix) {
        return (parse_path_segs(parent), loss.field.clone());
    }
    (parse_path_segs(&loss.path), loss.field.clone())
}

pub(crate) fn order_json_losses(raw: &str, losses: &mut [Loss]) -> Result<(), Error> {
    if losses.len() < 2 {
        return Ok(());
    }
    let root: &serde_json::value::RawValue =
        serde_json::from_str(raw).map_err(|err| Error::new(err.to_string()))?;
    let mut nodes = std::collections::HashMap::new();
    let mut fields = std::collections::HashMap::new();
    collect_source_positions(root, &[], raw.as_ptr() as usize, &mut nodes, &mut fields)?;
    losses.sort_by_key(|loss| {
        if loss.reason != LossReason::UnsupportedSemantic
            && let Some(position) = fields.get(&loss_field_key(loss))
        {
            return *position;
        }
        nodes
            .get(&parse_path_segs(&loss.path))
            .copied()
            .unwrap_or(usize::MAX)
    });
    Ok(())
}

fn collect_source_positions(
    raw: &serde_json::value::RawValue,
    segments: &[PathSeg],
    base: usize,
    nodes: &mut std::collections::HashMap<Vec<PathSeg>, usize>,
    fields: &mut std::collections::HashMap<(Vec<PathSeg>, String), usize>,
) -> Result<(), Error> {
    nodes
        .entry(segments.to_vec())
        .or_insert(raw.get().as_ptr() as usize - base);
    if raw.get().starts_with('{') {
        for (key, child) in crate::types::borrowed_pairs(raw.get(), "source positions")? {
            let mut child_segments = segments.to_vec();
            child_segments.push(PathSeg::Key(key.clone()));
            fields
                .entry((segments.to_vec(), key))
                .or_insert(child.get().as_ptr() as usize - base);
            collect_source_positions(child, &child_segments, base, nodes, fields)?;
        }
    } else if raw.get().starts_with('[') {
        let array: Vec<&serde_json::value::RawValue> =
            serde_json::from_str(raw.get()).map_err(|err| Error::new(err.to_string()))?;
        for (index, child) in array.iter().enumerate() {
            let mut child_segments = segments.to_vec();
            child_segments.push(PathSeg::Index(index));
            collect_source_positions(child, &child_segments, base, nodes, fields)?;
        }
    }
    Ok(())
}

pub fn decode_response_json(
    raw: &str,
    config: &Config,
) -> Result<(oxa_ir::Response, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let wire = Response::from_text_retained_candidate(raw)
        .map_err(|err| Error::new(format!("gemini: response: {err}")))?;
    let (response, mut losses) = decode_response(&wire, config)?;
    order_json_losses(raw, &mut losses)?;
    Ok((response, losses))
}

/// [`decode_response_with_citations`] from retained JSON text, ordering
/// losses by their source locations.
pub fn decode_response_json_with_citations(
    raw: &str,
    config: &Config,
) -> Result<(oxa_ir::Response, Vec<WebCitation>, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let wire = Response::from_text_retained_candidate(raw)
        .map_err(|err| Error::new(format!("gemini: response: {err}")))?;
    let (response, citations, mut losses) = decode_response_internal(&wire, config, true)?;
    order_json_losses(raw, &mut losses)?;
    Ok((response, citations, losses))
}

/// [`decode_response`] plus the non-document `generate_content` bindings of
/// every signed `text`/`thinking`/`tool_use` block at its final IR position
/// (spec/01 §3.10). The IR response and losses are unchanged.
pub fn decode_response_with_signature_bindings(
    wire: &Response,
    config: &Config,
) -> Result<(oxa_ir::Response, Vec<oxa_ir::SignatureBinding>, Vec<Loss>), Error> {
    let (response, losses) = decode_response(wire, config)?;
    let bindings =
        oxa_ir::response_signature_bindings(&response, oxa_ir::SignatureOrigin::GenerateContent);
    Ok((response, bindings, losses))
}

/// [`decode_response_json`] plus the non-document `generate_content` bindings
/// of every signed block at its final IR position; parses `raw` first.
pub fn decode_response_json_with_signature_bindings(
    raw: &str,
    config: &Config,
) -> Result<(oxa_ir::Response, Vec<oxa_ir::SignatureBinding>, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let wire = Response::from_text_retained_candidate(raw)
        .map_err(|err| Error::new(format!("gemini: response: {err}")))?;
    let (response, mut losses) = decode_response(&wire, config)?;
    order_json_losses(raw, &mut losses)?;
    let bindings =
        oxa_ir::response_signature_bindings(&response, oxa_ir::SignatureOrigin::GenerateContent);
    Ok((response, bindings, losses))
}

fn decode_safety_ratings(path: &str, raw: &Option<Value>, losses: &mut Vec<Loss>) {
    let Some(Value::Array(ratings)) = raw else {
        return;
    };
    for (i, rating) in ratings.iter().enumerate() {
        if let Value::Object(map) = rating {
            for key in map.keys() {
                losses.push(loss(
                    &format!("{path}[{i}].{key}"),
                    key,
                    LossReason::UnmappedField,
                    &format!("Gemini safety rating field {key} has no IR equivalent"),
                ));
            }
        }
    }
}

const FILTER_FINISH_REASONS: [&str; 8] = [
    "SAFETY",
    "RECITATION",
    "LANGUAGE",
    "BLOCKLIST",
    "PROHIBITED_CONTENT",
    "SPII",
    "ESCALATION",
    "PUP_LIMITED_DISABLED",
];

fn decode_finish_reason(
    reason: &str,
    content: &[Block],
    losses: &mut Vec<Loss>,
) -> Result<StopReason, Error> {
    if reason.is_empty() {
        return Err(Error::new("gemini: response candidate has no finishReason"));
    }
    let has_call = content
        .iter()
        .any(|block| matches!(block, Block::ToolUse { .. }));
    if reason == "STOP" {
        return Ok(if has_call {
            StopReason::ToolUse
        } else {
            StopReason::EndTurn
        });
    }
    if reason == "MAX_TOKENS" {
        return Ok(StopReason::MaxTokens);
    }
    if FILTER_FINISH_REASONS.contains(&reason) || reason.starts_with("IMAGE_") {
        losses.push(loss(
            "candidates[0].finishReason",
            "finishReason",
            LossReason::Degraded,
            &format!("filtered finish reason {reason} has no IR equivalent"),
        ));
        return Ok(StopReason::Refusal);
    }
    losses.push(loss(
        "candidates[0].finishReason",
        "finishReason",
        LossReason::UnmappedValue,
        &format!("unmapped finish reason {reason}"),
    ));
    Ok(StopReason::Other)
}

fn decode_content(
    content: &Content,
    index: usize,
    calls: &mut CallRegistry,
    losses: &mut Vec<Loss>,
) -> Result<Message, Error> {
    let role = if content.role.is_empty() {
        if index != 0 {
            return Err(Error::new(format!("gemini: contents[{index}] has no role")));
        }
        "user"
    } else {
        content.role.as_str()
    };
    let ir_role = match role {
        "user" => Role::User,
        "model" => Role::Assistant,
        other => {
            return Err(Error::new(format!(
                "gemini: contents[{index}] has unsupported role {other:?}"
            )));
        }
    };
    let mut blocks = Vec::new();
    for (j, part) in content.parts.iter().enumerate() {
        if let Some(block) = decode_part(
            part,
            index,
            j,
            calls,
            losses,
            PartContext {
                role,
                in_response: false,
            },
            None,
        )? {
            blocks.push(block);
        }
    }
    Ok(Message {
        role: ir_role,
        content: blocks,
    })
}

struct PartContext<'a> {
    role: &'a str,
    in_response: bool,
}

fn decode_part(
    part: &Part,
    content_index: usize,
    part_index: usize,
    calls: &mut CallRegistry,
    losses: &mut Vec<Loss>,
    context: PartContext<'_>,
    path_override: Option<&str>,
) -> Result<Option<Block>, Error> {
    let role = context.role;
    let in_response = context.in_response;
    let path = path_override
        .map(str::to_string)
        .unwrap_or_else(|| format!("contents[{content_index}].parts[{part_index}]"));
    let loss_start = losses.len();
    if part.inline_data.is_some() && part.file_data.is_some() {
        return Err(Error::new(format!(
            "gemini: {path} carries multiple media sources"
        )));
    }
    if role != "user" && is_audio_part(part) {
        losses.push(if in_response {
            audio_loss(&path)
        } else {
            unsupported_part(&path)
        });
        return Ok(None);
    }
    for (key, _) in &part.extra {
        losses.push(unmapped_field(&format!("{path}.{key}"), key));
    }
    if part.tool_call.is_some()
        || part.tool_response.is_some()
        || part.executable_code.is_some()
        || part.code_execution_result.is_some()
    {
        losses.truncate(loss_start);
        losses.push(loss(
            &path,
            "type",
            LossReason::UnsupportedSemantic,
            "Gemini server tool history has no IR equivalent",
        ));
        return Ok(None);
    }
    if let Some(call) = &part.function_call {
        if call.name.is_empty() {
            return Err(Error::new(format!(
                "gemini: {path} functionCall requires a name"
            )));
        }
        let input = match &call.args {
            Some(raw) => {
                let trimmed = raw.get().trim();
                if !trimmed.starts_with('{') {
                    return Err(Error::new(format!(
                        "gemini: {path} functionCall args must be a JSON object"
                    )));
                }
                trimmed.to_string()
            }
            None => "{}".to_string(),
        };
        let id = if call.id.is_empty() {
            format!(
                "{}{content_index}_{part_index}",
                crate::config::DEFAULT_TOOL_ID_PREFIX
            )
        } else {
            call.id.clone()
        };
        calls.add(&id, &call.name, &call.id);
        for (key, _) in &call.extra {
            losses.push(unmapped_field(&format!("{path}.functionCall.{key}"), key));
        }
        return Ok(Some(Block::ToolUse {
            id,
            name: call.name.clone(),
            input,
            signature: part.thought_signature.clone(),
            native: Vec::new(),
        }));
    }
    if let Some(response) = &part.function_response {
        return decode_function_response(
            response,
            &path,
            calls,
            losses,
            role == "user",
            in_response,
        )
        .map(Some);
    }
    if part.inline_data.is_some() || part.file_data.is_some() {
        let block = decode_media(part, &path, losses, role)?;
        if block.is_none() {
            losses.truncate(loss_start);
            losses.push(unsupported_part(&path));
        }
        return Ok(block);
    }
    if let Some(text_value) = &part.text {
        let thought = part.thought.unwrap_or(false);
        let signature = part.thought_signature.clone();
        let block = if thought {
            Block::Thinking {
                thinking: text_value.clone(),
                signature,
                native: Vec::new(),
                kind: None,
            }
        } else {
            Block::Text {
                text: text_value.clone(),
                citations: None,
                logprobs: None,
                signature,
                native: Vec::new(),
                phase: None,
            }
        };
        return Ok(Some(block));
    }
    Err(Error::new(format!("gemini: {path} carries no content")))
}

fn unsupported_part(path: &str) -> Loss {
    loss(
        path,
        "type",
        LossReason::UnsupportedSemantic,
        "Gemini part has no supported IR representation",
    )
}

fn audio_loss(path: &str) -> Loss {
    loss(
        path,
        "type",
        LossReason::UnsupportedSemantic,
        "audio input has no representation on the target face",
    )
}

fn is_audio_part(part: &Part) -> bool {
    part.inline_data
        .as_ref()
        .is_some_and(|data| data.mime_type.to_ascii_lowercase().starts_with("audio/"))
        || part
            .file_data
            .as_ref()
            .is_some_and(|data| data.mime_type.to_ascii_lowercase().starts_with("audio/"))
}

fn decode_media(
    part: &Part,
    path: &str,
    losses: &mut Vec<Loss>,
    role: &str,
) -> Result<Option<Block>, Error> {
    if part.thought_signature.is_some() {
        return Err(Error::new(format!(
            "gemini: {path} media part must not carry a signature"
        )));
    }
    if let Some(inline) = &part.inline_data {
        if inline.mime_type.is_empty() {
            return Err(Error::new(format!(
                "gemini: {path} inlineData requires mimeType"
            )));
        }
        let block = media_block(
            &inline.mime_type,
            Some(inline.data.clone()),
            None,
            path,
            role,
        )?;
        // A dropped media part reports one whole-part loss and absorbs its
        // own unmapped members, so audit them only when the block is kept.
        if block.is_some() {
            for (key, _) in &inline.extra {
                losses.push(loss(
                    &format!("{path}.inlineData.{key}"),
                    key,
                    LossReason::UnmappedField,
                    &format!("Gemini {key} has no IR equivalent"),
                ));
            }
        }
        return Ok(block);
    }
    if let Some(file) = &part.file_data {
        if file.mime_type.is_empty() {
            return Err(Error::new(format!(
                "gemini: {path} fileData requires mimeType"
            )));
        }
        let block = media_block(
            &file.mime_type,
            None,
            Some(file.file_uri.clone()),
            path,
            role,
        )?;
        if block.is_some() {
            for (key, _) in &file.extra {
                losses.push(loss(
                    &format!("{path}.fileData.{key}"),
                    key,
                    LossReason::UnmappedField,
                    &format!("Gemini {key} has no IR equivalent"),
                ));
            }
        }
        return Ok(block);
    }
    Err(Error::new(format!("gemini: {path} carries no media")))
}

fn media_block(
    mime_type: &str,
    data: Option<String>,
    url: Option<String>,
    path: &str,
    role: &str,
) -> Result<Option<Block>, Error> {
    let lower_mime = mime_type.to_ascii_lowercase();
    if lower_mime.starts_with("audio/") && lower_mime.len() <= "audio/".len() {
        return Err(Error::new(format!(
            "gemini: {path} audio MIME subtype must not be empty"
        )));
    }
    if (role == "user" || role == "tool") && lower_mime.starts_with("audio/") {
        if let Some(data) = data {
            if data.is_empty() {
                return Err(Error::new(format!(
                    "gemini: {path} audio data must not be empty"
                )));
            }
            return Ok(Some(Block::Audio {
                source: oxa_ir::AudioSource::Inline {
                    media_type: mime_type.to_string(),
                    data,
                },
                native: Vec::new(),
            }));
        }
        if url.as_deref().is_none_or(str::is_empty) {
            return Err(Error::new(format!(
                "gemini: {path} audio fileUri must not be empty"
            )));
        }
        return Ok(Some(Block::Audio {
            source: oxa_ir::AudioSource::Reference {
                provider: "google".into(),
                reference_type: "file_uri".into(),
                value: url.unwrap_or_default(),
                media_type: Some(mime_type.to_string()),
            },
            native: Vec::new(),
        }));
    }
    if mime_type.starts_with("image/") {
        return Ok(Some(Block::Image {
            media_type: Some(mime_type.to_string()),
            data,
            url,
            native: Vec::new(),
        }));
    }
    if mime_type == "application/pdf" {
        // The IR schema forbids media_type on URL documents; the encoder
        // restores application/pdf for a URL document without one.
        let media_type = if url.is_some() {
            None
        } else {
            Some(mime_type.to_string())
        };
        return Ok(Some(Block::Document {
            media_type,
            data,
            url,
            file_id: None,
            text: None,
            content_text: None,
            content: Vec::new(),
            native: Vec::new(),
        }));
    }
    Ok(None)
}

fn decode_function_response(
    response: &FunctionResponse,
    path: &str,
    calls: &mut CallRegistry,
    losses: &mut Vec<Loss>,
    request_side: bool,
    in_response: bool,
) -> Result<Block, Error> {
    if response.name.is_empty() {
        return Err(Error::new(format!(
            "gemini: {path} functionResponse requires a name"
        )));
    }
    let Some(raw) = &response.response else {
        return Err(Error::new(format!(
            "gemini: {path} functionResponse requires response"
        )));
    };
    let trimmed = raw.get().trim();
    let parsed: Value = serde_json::from_str(trimmed)
        .map_err(|err| Error::new(format!("gemini: {path} functionResponse.response: {err}")))?;
    if !parsed.is_object() {
        return Err(Error::new(format!(
            "gemini: {path} functionResponse.response must be a JSON object"
        )));
    }
    let call_id = calls.resolve(&response.id, &response.name)?;
    for (key, _) in &response.extra {
        losses.push(unmapped_field(
            &format!("{path}.functionResponse.{key}"),
            key,
        ));
    }
    let (text, is_error) = function_response_text(&parsed, trimmed);
    // An empty response projection is dropped when nested parts carry the
    // content, mirroring N-GM-9 on encode.
    let mut content = Vec::new();
    if !text.is_empty() || response.parts.is_empty() {
        content.push(text_block(text));
    }
    for (k, part) in response.parts.iter().enumerate() {
        let part_path = format!("{path}.functionResponse.parts[{k}]");
        if let Some(block) =
            decode_tool_result_part(part, &part_path, losses, request_side, in_response)?
        {
            content.push(block);
        }
    }
    // Response content cannot carry native annotations (spec/15 §2), so the
    // original response text is remembered only on request decode.
    let native = if request_side {
        vec![NativeAnnotation {
            source: "google".into(),
            kind: "function_response".into(),
            value: trimmed.to_string(),
            omission: None,
            projection: None,
        }]
    } else {
        Vec::new()
    };
    Ok(Block::ToolResult {
        tool_use_id: call_id,
        content,
        is_error: if is_error { Some(true) } else { None },
        status: None,
        native,
    })
}

fn decode_tool_result_part(
    part: &Part,
    path: &str,
    losses: &mut Vec<Loss>,
    allow_audio: bool,
    in_response: bool,
) -> Result<Option<Block>, Error> {
    let loss_start = losses.len();
    if part.inline_data.is_some() && part.file_data.is_some() {
        return Err(Error::new(format!(
            "gemini: {path} carries multiple media sources"
        )));
    }
    if !allow_audio && is_audio_part(part) {
        losses.push(if in_response {
            audio_loss(path)
        } else {
            unsupported_part(path)
        });
        return Ok(None);
    }
    for (key, _) in &part.extra {
        losses.push(loss(
            &format!("{path}.{key}"),
            key,
            LossReason::UnmappedField,
            &format!("Gemini {key} has no IR equivalent"),
        ));
    }
    if let Some(text_value) = &part.text {
        return Ok(Some(text_block(text_value.clone())));
    }
    if part.inline_data.is_some() || part.file_data.is_some() {
        let block = decode_media(part, path, losses, "tool")?;
        if block.is_none() {
            losses.truncate(loss_start);
            losses.push(unsupported_part(path));
        }
        return Ok(block);
    }
    losses.truncate(loss_start);
    losses.push(loss(
        path,
        "type",
        LossReason::UnsupportedSemantic,
        "Gemini part has no supported IR representation",
    ));
    Ok(None)
}

fn text_block(text: String) -> Block {
    Block::Text {
        text,
        citations: None,
        logprobs: None,
        signature: None,
        native: Vec::new(),
        phase: None,
    }
}

pub(crate) fn function_response_text(parsed: &Value, raw: &str) -> (String, bool) {
    let Value::Object(map) = parsed else {
        return (compact(raw), false);
    };
    let raw_members = serde_json::from_str::<
        std::collections::HashMap<String, Box<serde_json::value::RawValue>>,
    >(raw)
    .ok();
    for (key, is_error) in [("output", false), ("error", true)] {
        if let Some(inner) = map.get(key) {
            if let Some(text) = inner.as_str() {
                return (text.to_string(), is_error);
            }
            let text = raw_members
                .as_ref()
                .and_then(|members| members.get(key))
                .map(|value| compact(value.get()))
                .unwrap_or_else(|| compact(&inner.to_string()));
            return (text, is_error);
        }
    }
    (compact(raw), false)
}

/// Removes insignificant whitespace while preserving member order, string
/// escapes, and number tokens (canonical compact text, N-GM-9).
fn compact(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    let mut in_string = false;
    let mut escaped = false;
    for ch in raw.chars() {
        if in_string {
            out.push(ch);
            if escaped {
                escaped = false;
            } else if ch == '\\' {
                escaped = true;
            } else if ch == '"' {
                in_string = false;
            }
        } else if ch == '"' {
            in_string = true;
            out.push(ch);
        } else if !ch.is_whitespace() {
            out.push(ch);
        }
    }
    out
}

fn coalesce_signed_empty_text(blocks: Vec<Option<Block>>) -> (Vec<Block>, Vec<i64>) {
    let mut out: Vec<Block> = Vec::with_capacity(blocks.len());
    let mut indexes: Vec<i64> = Vec::with_capacity(blocks.len());
    for block in blocks {
        let Some(block) = block else {
            indexes.push(-1);
            continue;
        };
        if let Block::Text {
            text,
            signature: Some(signature),
            ..
        } = &block
            && text.is_empty()
            && let Some(Block::Text {
                signature: prev_signature,
                ..
            }) = out.last_mut()
            && prev_signature.is_none()
        {
            *prev_signature = Some(signature.clone());
            indexes.push(out.len() as i64 - 1);
            continue;
        }
        indexes.push(out.len() as i64);
        out.push(block);
    }
    (out, indexes)
}

fn merge_scattered_tool_results(messages: &mut Vec<Message>) {
    let mut input = std::mem::take(messages).into_iter().peekable();
    let mut out = Vec::new();
    while let Some(message) = input.next() {
        if message.role != Role::User {
            out.push(message);
            continue;
        }
        let mut run = vec![message];
        while input.peek().is_some_and(|m| m.role == Role::User) {
            run.push(input.next().expect("peeked user message"));
        }
        let first = run.iter().position(|m| {
            m.content
                .iter()
                .any(|b| matches!(b, Block::ToolResult { .. }))
        });
        let last = run.iter().rposition(|m| {
            m.content
                .iter()
                .any(|b| matches!(b, Block::ToolResult { .. }))
        });
        if let (Some(first), Some(last)) = (first, last) {
            let merge_start = first.saturating_sub(1);
            let mut merged: Option<Message> = None;
            for (i, message) in run.into_iter().enumerate() {
                if i < merge_start || i > last {
                    if let Some(result) = merged.take() {
                        out.push(result);
                    }
                    out.push(message);
                } else if let Some(result) = merged.as_mut() {
                    result.content.extend(message.content);
                } else {
                    merged = Some(message);
                }
            }
            if let Some(result) = merged {
                out.push(result);
            }
        } else {
            out.extend(run);
        }
    }
    *messages = out;
}

/// Restores call order inside an answering user message (INV-3): wire
/// responses may arrive in any order, but IR tool results must follow the
/// preceding assistant's tool_use order.
fn order_tool_results(messages: &mut [Message]) -> Result<(), Error> {
    const MISMATCH: &str = "gemini: function responses do not match the preceding assistant calls";
    let mut order = Vec::new();
    for message in messages {
        if message.role == Role::Assistant {
            if !order.is_empty() {
                return Err(Error::new(MISMATCH));
            }
            for block in &message.content {
                match block {
                    Block::ToolResult { .. } => return Err(Error::new(MISMATCH)),
                    Block::ToolUse { id, .. } => order.push(id.clone()),
                    _ => {}
                }
            }
            continue;
        }
        let mut slots = Vec::new();
        let mut by_id: std::collections::HashMap<&str, usize> = std::collections::HashMap::new();
        for (index, block) in message.content.iter().enumerate() {
            if let Block::ToolResult { tool_use_id, .. } = block {
                slots.push(index);
                by_id.insert(tool_use_id.as_str(), index);
            }
        }
        if slots.len() != order.len() || by_id.len() != order.len() {
            return Err(Error::new(MISMATCH));
        }
        if order.is_empty() {
            continue;
        }
        let Some(ordered_slots) = order
            .iter()
            .map(|id| by_id.get(id.as_str()).copied())
            .collect::<Option<Vec<_>>>()
        else {
            return Err(Error::new(
                "gemini: function response belongs to another turn",
            ));
        };
        if ordered_slots
            .iter()
            .copied()
            .collect::<std::collections::HashSet<_>>()
            .len()
            != ordered_slots.len()
        {
            return Err(Error::new("gemini: duplicate function call IDs"));
        }
        drop(by_id);
        let mut owned: Vec<Option<Block>> = std::mem::take(&mut message.content)
            .into_iter()
            .map(Some)
            .collect();
        let ordered: Vec<Block> = ordered_slots
            .iter()
            .map(|&source| owned[source].take().expect("tool result slot"))
            .collect();
        for (slot, block) in slots.into_iter().zip(ordered) {
            owned[slot] = Some(block);
        }
        message.content = owned
            .into_iter()
            .map(|block| block.expect("preserved content slot"))
            .collect();
        order.clear();
    }
    if !order.is_empty() {
        return Err(Error::new(MISMATCH));
    }
    Ok(())
}

fn decode_tool(
    item: &WireTool,
    index: usize,
    out: &mut Vec<Tool>,
    losses: &mut Vec<Loss>,
) -> Result<(), Error> {
    for (j, declaration) in item.function_declarations.iter().enumerate() {
        let path = format!("tools[{index}].functionDeclarations[{j}]");
        if declaration.name.is_empty() {
            return Err(Error::new(format!("gemini: {path} requires a name")));
        }
        if declaration.parameters.is_some() && declaration.parameters_json_schema.is_some() {
            return Err(Error::new(format!(
                "gemini: {path} carries both parameters and parametersJsonSchema"
            )));
        }
        if declaration.response.is_some() && declaration.response_json_schema.is_some() {
            return Err(Error::new(format!(
                "gemini: {path} carries both response and responseJsonSchema"
            )));
        }
        let mut native = Vec::new();
        let mut input_schema = None;
        if let Some(schema) = &declaration.parameters {
            input_schema = Some(schema.clone());
            native.push(annotation("function_parameters", "\"parameters\""));
        } else if let Some(schema) = &declaration.parameters_json_schema {
            input_schema = Some(schema.clone());
            native.push(annotation(
                "function_parameters",
                "\"parametersJsonSchema\"",
            ));
        }
        if let Some(schema) = &declaration.response {
            native.push(annotation("response_schema", &schema.to_string()));
        }
        if let Some(schema) = &declaration.response_json_schema {
            native.push(annotation("response_json_schema", &schema.to_string()));
        }
        for (key, _) in &declaration.extra {
            losses.push(unmapped_field(&format!("{path}.{key}"), key));
        }
        out.push(Tool {
            input_schema_raw: None,
            tool_type: None,
            name: declaration.name.clone(),
            description: declaration.description.clone(),
            input_schema,
            strict: None,
            format: None,
            native,
            source: None,
            definition: None,
        });
    }
    if item.function_declarations.is_empty() && item.members.is_empty() {
        return Err(Error::new(format!(
            "gemini: tools[{index}] carries no member"
        )));
    }
    for (key, raw) in &item.members {
        let trimmed = raw.get().trim();
        let definition = format!("{{{}:{trimmed}}}", serde_json::to_string(key).expect("key"));
        out.push(Tool {
            input_schema_raw: None,
            tool_type: Some(ToolType::Native),
            name: key.clone(),
            description: None,
            input_schema: None,
            strict: None,
            format: None,
            native: Vec::new(),
            source: Some("google".into()),
            definition: Some(definition),
        });
    }
    Ok(())
}

fn annotation(kind: &str, value: &str) -> NativeAnnotation {
    NativeAnnotation {
        source: "google".into(),
        kind: kind.to_string(),
        value: value.to_string(),
        omission: None,
        projection: None,
    }
}

fn decode_tool_choice(
    config: &ToolConfig,
    losses: &mut Vec<Loss>,
) -> Result<Option<ToolChoice>, Error> {
    for (key, _) in &config.extra {
        losses.push(unmapped_field(&format!("toolConfig.{key}"), key));
    }
    let Some(fc) = &config.function_calling_config else {
        return Ok(None);
    };
    for (key, _) in &fc.extra {
        losses.push(unmapped_field(
            &format!("toolConfig.functionCallingConfig.{key}"),
            key,
        ));
    }
    match fc.mode.as_str() {
        "" | "AUTO" | "MODE_UNSPECIFIED" => Ok(Some(ToolChoice {
            mode: ToolChoiceMode::Auto,
            name: None,
            tool_type: None,
            disable_parallel: None,
        })),
        "NONE" => Ok(Some(ToolChoice {
            mode: ToolChoiceMode::None,
            name: None,
            tool_type: None,
            disable_parallel: None,
        })),
        "ANY" => {
            if fc.allowed_function_names.len() == 1 {
                return Ok(Some(ToolChoice {
                    mode: ToolChoiceMode::Tool,
                    name: Some(fc.allowed_function_names[0].clone()),
                    tool_type: Some(ToolType::Function),
                    disable_parallel: None,
                }));
            }
            if fc.allowed_function_names.len() > 1 {
                losses.push(loss(
                    "toolConfig.functionCallingConfig.allowedFunctionNames",
                    "allowedFunctionNames",
                    LossReason::Degraded,
                    "multiple allowed function names degrade to any",
                ));
            }
            Ok(Some(ToolChoice {
                mode: ToolChoiceMode::Any,
                name: None,
                tool_type: None,
                disable_parallel: None,
            }))
        }
        "VALIDATED" => {
            losses.push(loss(
                "toolConfig.functionCallingConfig.mode",
                "mode",
                LossReason::Degraded,
                "VALIDATED tool mode degrades to auto",
            ));
            Ok(Some(ToolChoice {
                mode: ToolChoiceMode::Auto,
                name: None,
                tool_type: None,
                disable_parallel: None,
            }))
        }
        other => Err(Error::new(format!(
            "gemini: unknown toolConfig mode {other:?}"
        ))),
    }
}

fn effort_of(level: &str) -> Option<ReasoningEffort> {
    match level {
        "minimal" => Some(ReasoningEffort::Minimal),
        "low" => Some(ReasoningEffort::Low),
        "medium" => Some(ReasoningEffort::Medium),
        "high" => Some(ReasoningEffort::High),
        "xhigh" => Some(ReasoningEffort::XHigh),
        _ => None,
    }
}

/// N-NAT-3 §3.1 budget table: a thinking budget approximates a discrete effort.
fn budget_effort(budget: i64) -> ReasoningEffort {
    if budget <= 1024 {
        ReasoningEffort::Minimal
    } else if budget <= 2048 {
        ReasoningEffort::Low
    } else if budget <= 8192 {
        ReasoningEffort::Medium
    } else {
        ReasoningEffort::High
    }
}

fn decode_params(
    config: Option<&GenerationConfig>,
) -> Result<(oxa_ir::Params, Vec<NativeAnnotation>, Vec<Loss>), Error> {
    let Some(config) = config else {
        return Ok((oxa_ir::Params::default(), Vec::new(), Vec::new()));
    };
    let mut losses = Vec::new();
    let mut params = oxa_ir::Params {
        temperature: config.temperature,
        top_p: config.top_p,
        max_tokens: config.max_output_tokens,
        stop_sequences: if config.stop_sequences.is_empty() {
            None
        } else {
            Some(config.stop_sequences.clone())
        },
        logprobs: config.response_logprobs,
        top_logprobs: config.logprobs,
        ..oxa_ir::Params::default()
    };
    let mut native = Vec::new();
    if let Some(top_k) = config.top_k {
        native.push(annotation("top_k", &top_k.to_string()));
    }
    if let Some(thinking) = &config.thinking_config {
        if !thinking.thinking_level.is_empty() {
            let level = thinking.thinking_level.to_lowercase();
            let effort = effort_of(&level).ok_or_else(|| {
                Error::new(format!(
                    "gemini: unknown thinkingLevel {:?}",
                    thinking.thinking_level
                ))
            })?;
            params.reasoning_effort = Some(effort);
            native.push(annotation(
                "thinking_level",
                &serde_json::to_string(&thinking.thinking_level).expect("level"),
            ));
        }
        if let Some(budget) = thinking.thinking_budget {
            let mut ann = annotation("thinking_budget", &budget.to_string());
            // N-NAT-3 §3.1: a budget without an explicit level approximates
            // the IR effort and records the projection for exact restore.
            if thinking.thinking_level.is_empty() {
                let mapped = budget_effort(budget);
                params.reasoning_effort = Some(mapped);
                ann.projection = Some(oxa_ir::NativeProjection {
                    origin: "budget".into(),
                    effort: mapped,
                });
            }
            native.push(ann);
        }
        if let Some(include) = thinking.include_thoughts {
            native.push(annotation(
                "thinking_include_thoughts",
                &include.to_string(),
            ));
        }
        for (key, _) in &thinking.extra {
            losses.push(unmapped_field(
                &format!("generationConfig.thinkingConfig.{key}"),
                key,
            ));
        }
    }
    if config.response_schema.is_some() && config.response_json_schema.is_some() {
        return Err(Error::new(
            "gemini: generationConfig carries both responseSchema and responseJsonSchema",
        ));
    }
    let schema = config
        .response_schema
        .as_deref()
        .map(|s| ("response_schema", s))
        .or_else(|| {
            config
                .response_json_schema
                .as_deref()
                .map(|s| ("response_json_schema", s))
        });
    if let Some((kind, raw)) = schema {
        let parsed: Value = serde_json::from_str(raw.get())
            .map_err(|err| Error::new(format!("gemini: response schema: {err}")))?;
        let Value::Object(map) = parsed else {
            return Err(Error::new("gemini: response schema must be a JSON object"));
        };
        params.response_format = Some(oxa_ir::ResponseFormat::JsonSchema {
            name: String::new(),
            description: None,
            schema: map,
            schema_raw: Some(raw.get().to_string()),
            strict: None,
        });
        native.push(annotation(kind, raw.get()));
    }
    match config.response_mime_type.as_str() {
        "" => {}
        "application/json" => {
            if params.response_format.is_none() {
                params.response_format = Some(oxa_ir::ResponseFormat::JsonObject);
            }
        }
        "text/plain" => params.response_format = Some(oxa_ir::ResponseFormat::Text),
        "text/x.enum" => native.push(annotation(
            "text_enum_mime",
            &serde_json::to_string("text/x.enum").expect("mime"),
        )),
        _ => losses.push(unmapped_field(
            "generationConfig.responseMimeType",
            "responseMimeType",
        )),
    }
    for (field, present) in [
        ("candidateCount", config.candidate_count.is_some()),
        ("seed", config.seed.is_some()),
        ("presencePenalty", config.presence_penalty.is_some()),
        ("frequencyPenalty", config.frequency_penalty.is_some()),
    ] {
        if present {
            losses.push(unmapped_field(&format!("generationConfig.{field}"), field));
        }
    }
    for (key, _) in &config.extra {
        losses.push(unmapped_field(&format!("generationConfig.{key}"), key));
    }
    Ok((params, native, losses))
}
