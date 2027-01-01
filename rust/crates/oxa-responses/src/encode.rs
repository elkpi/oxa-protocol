//! IR → face conversions (spec/11 §4).

use std::collections::HashMap;

use serde_json::Value;

use oxa_ir::{
    Block, CustomToolOutput, Loss, LossReason, ReasoningEffort, Request as IrRequest,
    Response as IrResponse, ResponseFormat, StopReason, Terminal, TerminalCategory, ToolType,
    Usage, WebCitation, classify_tool_calls, terminal_not_encodable_loss, validate_terminal,
};

use crate::config::Config;
use crate::error::Error;
use crate::normalize::{
    ReasoningBuilder, encode_assistant_message, encode_tool_choice, encode_user_message, loss,
};
use crate::types::{
    ContentValue, ERROR_CODE_REFUSAL, ErrorWire, INCOMPLETE_REASON_MAX_OUTPUT_TOKENS,
    ITEM_TYPE_CUSTOM_TOOL_CALL, ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT, ITEM_TYPE_FUNCTION_CALL,
    ITEM_TYPE_MESSAGE, ITEM_TYPE_REASONING, IncompleteWire, Input, InputItem, OBJECT_RESPONSE,
    OutputItem, OutputPart, OutputValue, PART_TYPE_INPUT_TEXT, PART_TYPE_OUTPUT_TEXT,
    ROLE_ASSISTANT, ROLE_USER, Request, Response, STATUS_COMPLETED, STATUS_FAILED,
    STATUS_INCOMPLETE, TOOL_TYPE_CUSTOM, TOOL_TYPE_FUNCTION, TextParams, ToolDef,
};

type StrictEncodeWithPlan = (Option<Request>, Vec<Loss>, Option<IrRequest>);

/// Strict-encoding helper that retains the planned request for JSON splices.
fn encode_request_strict_with_plan(
    req: &IrRequest,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<StrictEncodeWithPlan, Error> {
    encode_request(req, config)?;
    let plan = plan_strict(req, config, schema_fallback_name)?;
    let Some(planned) = plan.request else {
        return Ok((None, plan.losses, None));
    };
    let (wire, losses) = encode_request(&planned, config)?;
    Ok((Some(wire), losses, Some(planned)))
}

/// [`encode_request`] with strict schema handling (spec/24 N-SC-2). A refusal
/// returns no request and only its refusal losses. `schema_fallback_name`
/// names an anonymous json_schema response format when it is non-empty.
pub fn encode_request_strict_schema(
    req: &IrRequest,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<(Option<Request>, Vec<Loss>), Error> {
    let (wire, losses, _) = encode_request_strict_with_plan(req, config, schema_fallback_name)?;
    Ok((wire, losses))
}

/// [`encode_request_strict_schema`] rendered to JSON text. Top-level tool
/// parameters and the response format schema keep their verified source bytes
/// (N-SC-13); the typed `Request` carries parsed values whose spelling serde
/// normalizes, so this entry splices each planned schema text back in.
pub fn encode_request_json_strict_schema(
    req: &IrRequest,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    let (wire, losses, planned) =
        encode_request_strict_with_plan(req, config, schema_fallback_name)?;
    let Some(wire) = wire else {
        return Ok((None, losses));
    };
    let planned = planned.expect("a successful plan carries its request");
    let text = serde_json::to_string(&wire).map_err(|error| Error::new(error.to_string()))?;
    let text = splice_responses_schema_text(&planned, text)?;
    Ok((Some(text), losses))
}

fn splice_responses_schema_text(planned: &IrRequest, text: String) -> Result<String, Error> {
    let any_source = planned
        .tools
        .iter()
        .flatten()
        .any(|tool| tool.input_schema_raw.is_some())
        || matches!(
            planned
                .params
                .as_ref()
                .and_then(|p| p.response_format.as_ref()),
            Some(oxa_ir::ResponseFormat::JsonSchema {
                schema_raw: Some(_),
                ..
            })
        );
    let mut sources: Vec<(usize, usize, String)> = Vec::new();
    if any_source {
        let slots = response_function_spans(&text)?;
        let mut cursor = 0;
        for tool in planned.tools.iter().flatten() {
            let Some(schema) = &tool.input_schema else {
                continue;
            };
            let raw = tool.input_schema_raw.as_deref();
            let slot = response_schema_slot(&slots, text.as_str(), &tool.name, schema, cursor)?;
            match slot {
                Some(index) => {
                    cursor = index + 1;
                    if let Some(raw) = raw {
                        oxa_ir::verify_schema_source(raw, schema)
                            .map_err(|error| Error::new(error.to_string()))?;
                        let span = &slots[index];
                        sources.push((span.start, span.end, raw.to_string()));
                    }
                }
                None if raw.is_none() => {}
                None => {
                    return Err(Error::new(format!(
                        "responses: tool {:?} reached no wire slot for its schema",
                        tool.name
                    )));
                }
            }
        }
        if let Some(oxa_ir::ResponseFormat::JsonSchema {
            schema,
            schema_raw: Some(raw),
            ..
        }) = planned
            .params
            .as_ref()
            .and_then(|params| params.response_format.as_ref())
        {
            oxa_ir::verify_schema_source(raw, &serde_json::Value::Object(schema.clone()))
                .map_err(|error| Error::new(error.to_string()))?;
            let span = oxa_ir::raw_json_at_wire(
                &text,
                &[
                    oxa_ir::WirePath::key("text"),
                    oxa_ir::WirePath::key("format"),
                    oxa_ir::WirePath::key("schema"),
                ],
            )
            .map_err(|error| Error::new(error.to_string()))?
            .ok_or_else(|| Error::new("responses: response format schema not found"))?;
            let start = span.as_ptr() as usize - text.as_ptr() as usize;
            sources.push((start, start + span.len(), raw.to_string()));
        }
    }
    oxa_ir::splice_schema_spans_at(text, &sources).map_err(|error| Error::new(error.to_string()))
}

// Responses groups dotted function names into namespace/toolbox arrays, and a
// wire name can lose middle segments ("ns.ops.read" is written as "read").
// Walk the output tree once, recording each function slot's byte span, then
// match a schema source to its own wire tool by name and by the slot's current
// value, so grouped or repeated names cannot capture each other's text.
struct ResponseSchemaSlot {
    /// Byte span of the slot's current JSON text within the document.
    start: usize,
    end: usize,
    /// The container chain joined with the wire tool's own name.
    full_name: String,
    /// The container chain the wire tool sits under.
    prefix: String,
    local_name: String,
}

fn response_function_spans(text: &str) -> Result<Vec<ResponseSchemaSlot>, Error> {
    fn visit(
        text: &str,
        raw: &str,
        prefix: &str,
        path: &[oxa_ir::WirePath],
        out: &mut Vec<ResponseSchemaSlot>,
    ) -> Result<(), Error> {
        let items: Vec<&serde_json::value::RawValue> =
            serde_json::from_str(raw).map_err(|e| Error::new(e.to_string()))?;
        for (index, item) in items.iter().enumerate() {
            let fields: std::collections::BTreeMap<String, &serde_json::value::RawValue> =
                serde_json::from_str(item.get()).map_err(|e| Error::new(e.to_string()))?;
            let kind = fields
                .get("type")
                .and_then(|v| serde_json::from_str::<String>(v.get()).ok())
                .unwrap_or_default();
            let local = fields
                .get("name")
                .and_then(|v| serde_json::from_str::<String>(v.get()).ok())
                .unwrap_or_default();
            let mut next = path.to_vec();
            next.push(oxa_ir::WirePath::Index(index));
            if kind == "namespace" || kind == "toolbox" {
                let child_prefix = if prefix.is_empty() {
                    local.clone()
                } else {
                    format!("{prefix}.{local}")
                };
                if let Some(children) = fields.get("tools") {
                    next.push(oxa_ir::WirePath::key("tools"));
                    visit(text, children.get(), &child_prefix, &next, out)?;
                }
            } else if kind == "function"
                && let Some(parameters) = fields.get("parameters")
            {
                let full_name = if prefix.is_empty() {
                    local.clone()
                } else {
                    format!("{prefix}.{local}")
                };
                // The array is already parsed; derive the span from the slice
                // held here instead of walking the path again.
                let slice = parameters.get();
                let start = slice.as_ptr() as usize - text.as_ptr() as usize;
                out.push(ResponseSchemaSlot {
                    start,
                    end: start + slice.len(),
                    full_name,
                    prefix: prefix.to_string(),
                    local_name: local,
                });
            }
        }
        Ok(())
    }
    let Some(tools) =
        oxa_ir::raw_json_at(text, &["tools"]).map_err(|e| Error::new(e.to_string()))?
    else {
        return Ok(Vec::new());
    };
    let mut out = Vec::new();
    visit(text, tools, "", &[oxa_ir::WirePath::key("tools")], &mut out)?;
    Ok(out)
}

/// Finds the wire slot an IR tool's schema source belongs to. A wire tool
/// matches its IR name exactly, or — when the encoder kept only the last
/// dotted segment — by that segment under the same container chain. The slot
/// must currently hold the schema, so grouped or repeated names cannot
/// capture each other's source. Scan from `start`; cursor order keeps
/// equal-valued slots with their own tool.
fn response_schema_slot(
    slots: &[ResponseSchemaSlot],
    text: &str,
    name: &str,
    schema: &Value,
    start: usize,
) -> Result<Option<usize>, Error> {
    let last = name.rsplit('.').next().unwrap_or(name);
    for (offset, slot) in slots.iter().enumerate().skip(start) {
        let dotted = !slot.prefix.is_empty()
            && name.starts_with(&format!("{}.", slot.prefix))
            && slot.local_name == last
            && slot.full_name == format!("{}.{}", slot.prefix, last);
        if slot.full_name != name && !dotted {
            continue;
        }
        let current = &text[slot.start..slot.end];
        if oxa_ir::schema_source_matches_value(current, schema) {
            return Ok(Some(offset));
        }
    }
    Ok(None)
}

/// Plans the request for the JSON Schema target, mapping a planning error to
/// this face's structural error. A refusal stays in `plan.losses`.
fn plan_strict(
    req: &IrRequest,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<oxa_ir::StrictRequestPlan, Error> {
    oxa_ir::plan_strict_request(
        req,
        oxa_ir::SCHEMA_TARGET_JSON_SCHEMA,
        &oxa_ir::StrictOptions {
            response_format_name_required: true,
            schema_fallback_name: schema_fallback_name.to_string(),
            anonymous_name_loss_detail: "Responses requires a non-empty schema name".to_string(),
            host_schema: if config.host_schema_validation {
                oxa_ir::SCHEMA_HOST_OPENAI_STRICT.to_string()
            } else {
                String::new()
            },
        },
    )
    .map_err(|err| Error::new(format!("responses: {err}")))
}

/// Converts an IR request to a Responses wire request (IR → face). System
/// content renders as `instructions`; a sole user text message without system
/// content renders as the `input` string shorthand (N-R-1 and N-R-2).
pub fn encode_request(req: &IrRequest, config: &Config) -> Result<(Request, Vec<Loss>), Error> {
    if oxa_ir::has_running_tool_results(req) {
        return Err(Error::new(
            "responses: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)",
        ));
    }
    oxa_ir::validate_tool_availability(req).map_err(|e| Error::new(e.to_string()))?;
    for tool in req.tools.iter().flatten() {
        tool.validate_strict().map_err(Error::new)?;
    }
    let mut losses = Vec::new();
    for (message_index, message) in req.messages.iter().enumerate() {
        for (block_index, block) in message.content.iter().enumerate() {
            match block {
                Block::WebSearchCall {
                    id,
                    status,
                    action,
                    extra,
                } => {
                    oxa_ir::validate_web_search_extra(extra)
                        .map_err(|error| Error::new(error.to_string()))?;
                    oxa_ir::inspect_web_search_call(
                        id,
                        status,
                        action,
                        &format!("messages[{message_index}].content[{block_index}]"),
                    )
                    .map_err(|error| Error::new(error.to_string()))?;
                }
                Block::CustomToolUse { id, name, .. } if id.is_empty() || name.is_empty() => {
                    return Err(Error::new(format!(
                        "responses: messages[{message_index}].content[{block_index}] custom_tool_use requires id and name"
                    )));
                }
                Block::CustomToolResult { tool_use_id, .. } if tool_use_id.is_empty() => {
                    return Err(Error::new(format!(
                        "responses: messages[{message_index}].content[{block_index}].tool_use_id is required"
                    )));
                }
                _ => {}
            }
        }
    }
    if let Some(metadata) = &req.metadata
        && metadata.keys().any(String::is_empty)
    {
        return Err(Error::new("responses: metadata key cannot be empty"));
    }
    let mut out = Request {
        model: config.map_model(&req.model),
        metadata: req.metadata.clone().filter(|metadata| !metadata.is_empty()),
        ..Request::default()
    };
    let leading_system_items = if !req.system.is_empty() {
        let (instructions, items) = encode_system_instructions(&req.system);
        out.instructions = instructions;
        items
    } else {
        Vec::new()
    };
    if let Some(tools) = &req.tools {
        out.tools = encode_responses_grouped_tools(tools, &mut losses)?;
    }
    let native_named_choice_dropped = req
        .tool_choice
        .as_ref()
        .map(|c| {
            let is_native = c.tool_type == Some(oxa_ir::ToolType::Native)
                || req.tools.as_deref().unwrap_or(&[]).iter().any(|t| {
                    t.tool_type == Some(oxa_ir::ToolType::Native)
                        && Some(&t.name) == c.name.as_ref()
                });
            let is_openai_native = req.tools.as_deref().unwrap_or(&[]).iter().any(|t| {
                t.tool_type == Some(oxa_ir::ToolType::Native)
                    && Some(&t.name) == c.name.as_ref()
                    && t.source.as_deref() == Some("openai")
            });
            is_native && !is_openai_native
        })
        .unwrap_or(false);

    let (mut choice, choice_loss) = encode_tool_choice(req.tool_choice.as_ref());
    if req
        .tool_choice
        .as_ref()
        .is_some_and(|c| c.mode == oxa_ir::ToolChoiceMode::Any)
        && req.tools.as_ref().map(|t| !t.is_empty()).unwrap_or(false)
        && out.tools.is_empty()
    {
        choice = None;
        losses.push(loss(
            "tool_choice",
            "tool_choice",
            LossReason::UnsupportedSemantic,
            "all tool declarations were dropped",
        ));
    } else if native_named_choice_dropped {
        let name = req
            .tool_choice
            .as_ref()
            .and_then(|c| c.name.as_deref())
            .unwrap_or("");
        choice = None;
        losses.push(loss(
            "tool_choice",
            "tool_choice",
            LossReason::UnsupportedSemantic,
            format!("native tool choice \"{name}\" cannot be represented by the target protocol"),
        ));
    } else if let Some(choice_loss) = choice_loss {
        losses.push(choice_loss);
    }
    out.tool_choice = choice;
    let mut parallel_tool_calls = None;
    if let Some(dp) = req.tool_choice.as_ref().and_then(|c| c.disable_parallel) {
        parallel_tool_calls = Some(serde_json::Value::Bool(!dp));
    } else if let Some(ann) = req
        .native
        .iter()
        .find(|a| a.source == "anthropic" && a.kind == "disable_parallel_tool_use")
        && let Ok(b) = serde_json::from_str::<bool>(&ann.value)
    {
        parallel_tool_calls = Some(serde_json::Value::Bool(!b));
    }
    out.parallel_tool_calls = parallel_tool_calls;

    let mut items = leading_system_items;
    for (i, item) in req.compaction_items.iter().enumerate() {
        if item.encrypted_content.is_empty() {
            return Err(Error::new(
                "responses: compaction item encrypted_content is required",
            ));
        }
        if item.after_message < -1 || item.after_message >= req.messages.len() as isize {
            return Err(Error::new(format!(
                "responses: compaction_items[{i}].after_message is out of range"
            )));
        }
    }
    append_compaction_items(&mut items, req, -1);
    for group in &req.tool_change_groups {
        if group.message_index > req.messages.len()
            || group.content_index < -1
            || (group.content_index >= 0
                && (group.message_index >= req.messages.len()
                    || group.content_index as usize
                        > req.messages[group.message_index].content.len()))
        {
            return Err(Error::new("responses: invalid tool change group position"));
        }
    }
    for index in 0..=req.messages.len() {
        append_tool_groups(req, index, -1, &mut items, &mut losses)?;
        let Some(message) = req.messages.get(index) else {
            break;
        };
        let mut start = 0;
        for pos in 0..=message.content.len() {
            if req
                .tool_change_groups
                .iter()
                .any(|group| group.message_index == index && group.content_index == pos as isize)
            {
                if start < pos {
                    encode_message_segment(
                        message,
                        start,
                        pos,
                        index,
                        &mut items,
                        &mut losses,
                        config.official_audio_output,
                    )?;
                }
                append_tool_groups(req, index, pos as isize, &mut items, &mut losses)?;
                start = pos;
            }
        }
        if start < message.content.len() || message.content.is_empty() {
            encode_message_segment(
                message,
                start,
                message.content.len(),
                index,
                &mut items,
                &mut losses,
                config.official_audio_output,
            )?;
        }
        append_compaction_items(&mut items, req, index as isize);
    }
    if req.system.is_empty()
        && let [item] = items.as_slice()
        && item.role == ROLE_USER
        && item.phase.as_deref().is_none_or(str::is_empty)
        && let Some(ContentValue::Text(text)) = &item.content
    {
        out.input = Input::Text(text.clone());
    } else {
        out.input = Input::Items(items);
    }

    if let Some(params) = &req.params {
        out.temperature = params.temperature;
        out.top_p = params.top_p;
        out.max_output_tokens = params.max_tokens;
        let mut send_top = params.top_logprobs;
        if let Some(enabled) = params.logprobs {
            if enabled {
                if send_top.is_none() {
                    losses.push(loss(
                        "params.logprobs",
                        "logprobs",
                        LossReason::UnmappedField,
                        "Responses has no logprobs boolean; top_logprobs is the sampling switch",
                    ));
                }
            } else {
                send_top = None;
                losses.push(loss(
                    "params.logprobs",
                    "logprobs",
                    LossReason::UnmappedField,
                    "Responses has no logprobs boolean; explicit false is dropped",
                ));
            }
        }
        out.top_logprobs = send_top;
        out.reasoning = params.reasoning_effort.map(|effort| {
            let effort = match effort {
                ReasoningEffort::Minimal => "minimal",
                ReasoningEffort::Low => "low",
                ReasoningEffort::Medium => "medium",
                ReasoningEffort::High => "high",
                ReasoningEffort::XHigh => "xhigh",
                ReasoningEffort::Max => "max",
            };
            serde_json::json!({ "effort": effort })
        });
        if let Some(rf) = &params.response_format {
            if matches!(rf, ResponseFormat::JsonSchema { name, .. } if name.is_empty()) {
                losses.push(loss(
                    "params.response_format",
                    "name",
                    LossReason::UnsupportedSemantic,
                    "Responses requires a non-empty schema name",
                ));
            } else {
                let format_val = match rf {
                    ResponseFormat::Text => serde_json::json!({ "type": "text" }),
                    ResponseFormat::JsonObject => serde_json::json!({ "type": "json_object" }),
                    ResponseFormat::JsonSchema {
                        name,
                        description,
                        schema,
                        strict,
                        ..
                    } => {
                        let mut obj = serde_json::Map::new();
                        obj.insert(
                            "type".to_string(),
                            serde_json::Value::String("json_schema".to_string()),
                        );
                        obj.insert("name".to_string(), serde_json::Value::String(name.clone()));
                        if let Some(desc) = description {
                            obj.insert(
                                "description".to_string(),
                                serde_json::Value::String(desc.clone()),
                            );
                        }
                        obj.insert(
                            "schema".to_string(),
                            serde_json::Value::Object(schema.clone()),
                        );
                        if let Some(s) = strict {
                            obj.insert("strict".to_string(), serde_json::Value::Bool(*s));
                        }
                        serde_json::Value::Object(obj)
                    }
                };
                out.text = Some(TextParams {
                    verbosity: params.verbosity.clone(),
                    format: Some(format_val),
                });
            }
        }
        if out.text.is_none() && params.verbosity.is_some() {
            out.text = Some(TextParams {
                verbosity: params.verbosity.clone(),
                format: None,
            });
        }
        if params
            .stop_sequences
            .as_ref()
            .is_some_and(|stops| !stops.is_empty())
        {
            losses.push(loss(
                "params.stop_sequences",
                "stop_sequences",
                LossReason::UnmappedField,
                "Responses requests have no stop-sequences parameter; the IR stop sequences are dropped.",
            ));
        }
    }
    for n in &req.native {
        if n.source == "openai" && n.kind == oxa_ir::NATIVE_KIND_STORE {
            out.store = serde_json::from_str::<bool>(&n.value).ok();
        } else if n.source == "openai"
            && n.kind == oxa_ir::NATIVE_KIND_PROMPT_CACHE_KEY
            && let Ok(s) = serde_json::from_str::<String>(&n.value)
        {
            out.prompt_cache_key = Some(serde_json::Value::String(s));
        } else if n.source == "openai" && n.kind == oxa_ir::NATIVE_KIND_PROMPT_CACHE_OPTIONS {
            if n.value == "null" {
                out.prompt_cache_options = Some(serde_json::Value::Null);
            } else if let Ok(val) = serde_json::from_str::<serde_json::Value>(&n.value) {
                out.prompt_cache_options = Some(val);
            }
        } else if n.source == "openai"
            && n.kind == oxa_ir::NATIVE_KIND_CONTEXT_MANAGEMENT
            && let Ok(serde_json::Value::Array(entries)) =
                serde_json::from_str::<serde_json::Value>(&n.value)
        {
            out.context_management = entries;
        }
    }
    let omission_losses = oxa_ir::omitted_native_request_losses(req, "responses")
        .map_err(|e| Error::new(e.to_string()))?;
    for l in omission_losses {
        if l.field == "disable_parallel_tool_use" && out.parallel_tool_calls.is_some() {
            continue;
        }
        losses.push(l);
    }
    Ok((out, losses))
}

fn utf16_offset(text: &str, code_point_offset: i64) -> i64 {
    let mut units = 0i64;
    for (index, ch) in text.chars().enumerate() {
        if index as i64 == code_point_offset {
            return units;
        }
        units += if ch as u32 > 0xFFFF { 2 } else { 1 };
    }
    units
}

fn web_citation_annotation(text: &str, citation: &WebCitation) -> Result<Value, Error> {
    oxa_ir::validate_web_citation(citation).map_err(|error| Error::new(error.to_string()))?;
    if citation.end_index > text.chars().count() as i64 {
        return Err(Error::new(format!(
            "responses: web citation range is out of bounds for block {}",
            citation.block_index
        )));
    }
    Ok(serde_json::json!({
        "type": "url_citation",
        "url": citation.url.clone(),
        "title": citation.title.clone(),
        "start_index": utf16_offset(text, citation.start_index),
        "end_index": utf16_offset(text, citation.end_index),
    }))
}

/// Converts an IR response to a Responses wire response (IR → face). Envelope
/// fields absent from the IR use N-R-12's documented defaults without loss.
pub fn encode_response(resp: &IrResponse, config: &Config) -> Result<(Response, Vec<Loss>), Error> {
    encode_response_internal(resp, &[], config)
}

/// Explicit Responses encode entry accepting the non-document WebCitation
/// companion (spec/11 N-R-25). Default encode reads no companion.
pub fn encode_response_with_citations(
    resp: &IrResponse,
    citations: &[WebCitation],
    config: &Config,
) -> Result<(Response, Vec<Loss>), Error> {
    oxa_ir::validate_web_citations(&resp.content, citations)
        .map_err(|error| Error::new(error.to_string()))?;
    encode_response_internal(resp, citations, config)
}

fn encode_response_internal(
    resp: &IrResponse,
    citations: &[WebCitation],
    config: &Config,
) -> Result<(Response, Vec<Loss>), Error> {
    let mut citations_by_block: HashMap<i64, Vec<&WebCitation>> = HashMap::new();
    for citation in citations {
        citations_by_block
            .entry(citation.block_index)
            .or_default()
            .push(citation);
    }
    let mut losses = Vec::new();
    let mut reasoning = ReasoningBuilder::new();
    let mut message_groups: Vec<crate::standard_fields::PhaseRun<OutputPart>> = Vec::new();
    let mut calls = Vec::new();
    let mut apc_index = 0usize;
    let mut apco_index = 0usize;
    let mut refusal_msg = None;
    let mut compaction_items: Vec<OutputItem> = Vec::new();
    for (index, block) in resp.content.iter().enumerate() {
        oxa_ir::validate_block_standard_fields(block, &format!("content[{index}]"))
            .map_err(|error| Error::new(format!("responses: {error}")))?;
        match block {
            Block::Text {
                text: value,
                citations,
                logprobs,
                signature,
                phase,
                ..
            } => {
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("content[{index}].signature"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                }
                let mut part_annotations: Vec<Value> = Vec::new();
                if let Some(cites) = citations
                    && !cites.is_empty()
                {
                    let mut has_anthropic = false;
                    for c in cites {
                        if c.source == "openai" {
                            if c.value.is_empty() {
                                return Err(Error::new("ir: citation value cannot be empty"));
                            }
                            let obj: Value = serde_json::from_str(&c.value).map_err(|e| {
                                Error::new(format!("ir: citation value must be a JSON object: {e}"))
                            })?;
                            let Value::Object(map) = &obj else {
                                return Err(Error::new("ir: citation value must be a JSON object"));
                            };
                            let Some(Value::String(ann_type)) = map.get("type") else {
                                return Err(Error::new("ir: citation value requires type field"));
                            };
                            if ann_type.is_empty() {
                                return Err(Error::new(
                                    "ir: citation type must be a non-empty string",
                                ));
                            }
                            part_annotations.push(obj);
                        } else if c.source == "anthropic" {
                            has_anthropic = true;
                        } else {
                            return Err(Error::new(format!(
                                "ir: unknown citation source {:?}",
                                c.source
                            )));
                        }
                    }
                    if has_anthropic {
                        losses.push(loss(
                            format!("content[{index}].citations"),
                            "citations",
                            LossReason::UnsupportedSemantic,
                            "anthropic text citations; the target face cannot preserve source locations and replay metadata",
                        ));
                    }
                }
                if let Some(entries) = citations_by_block.get(&(index as i64)) {
                    for citation in entries.iter().copied() {
                        part_annotations.push(web_citation_annotation(value, citation)?);
                    }
                }
                crate::standard_fields::append_phase_run(
                    &mut message_groups,
                    phase.as_deref().unwrap_or(""),
                    OutputPart {
                        kind: PART_TYPE_OUTPUT_TEXT.to_string(),
                        text: value.clone(),
                        annotations: part_annotations,
                        logprobs: logprobs
                            .as_ref()
                            .and_then(|text| serde_json::from_str(text).ok()),
                        ..Default::default()
                    },
                );
            }
            Block::Compaction { .. } => losses.push(loss(
                format!("content[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "Anthropic compaction block cannot be represented on the target face",
            )),
            Block::RedactedThinking { .. } => {
                losses.push(loss(
                    format!("content[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    "anthropic encrypted thinking replay state; the target face cannot preserve this block",
                ));
            }
            Block::EncryptedContent { data, .. } => {
                if data.is_empty() {
                    return Err(Error::new(format!(
                        "responses: content[{index}].data: encrypted_content data is required"
                    )));
                }
                reasoning.add_cipher(data.clone());
            }
            Block::Thinking {
                thinking,
                signature,
                kind,
                ..
            } => {
                reasoning.add_thinking(crate::standard_fields::thinking_part(
                    kind.as_deref(),
                    thinking,
                ));
                if signature
                    .as_deref()
                    .is_some_and(|signature| !signature.is_empty())
                {
                    losses.push(loss(
                        format!("content[{index}].signature"),
                        "signature",
                        LossReason::UnmappedField,
                        "Responses reasoning items carry no provider signature",
                    ));
                }
            }
            Block::WebSearchCall {
                id,
                status,
                action,
                extra,
            } => {
                oxa_ir::validate_web_search_extra(extra)
                    .map_err(|error| Error::new(error.to_string()))?;
                oxa_ir::inspect_web_search_call(id, status, action, &format!("content[{index}]"))
                    .map_err(|error| Error::new(error.to_string()))?;
                calls.push(OutputItem {
                    kind: "web_search_call".into(),
                    id: id.clone(),
                    status: status.clone(),
                    action: Some(action.clone()),
                    extra: extra.clone(),
                    ..OutputItem::default()
                });
            }
            Block::ApplyPatchToolUse {
                id,
                status,
                operation,
                ..
            } => {
                let status_str = match status {
                    oxa_ir::ApplyPatchCallStatus::InProgress => "in_progress",
                    oxa_ir::ApplyPatchCallStatus::Completed => "completed",
                };
                calls.push(OutputItem {
                    kind: "apply_patch_call".to_string(),
                    id: format!("apc_{apc_index}"),
                    status: status_str.to_string(),
                    call_id: id.clone(),
                    operation: Some(crate::normalize::encode_apply_patch_operation(operation)),
                    ..OutputItem::default()
                });
                apc_index += 1;
            }
            Block::ApplyPatchToolResult {
                tool_use_id,
                status,
                output,
                ..
            } => {
                let status_str = match status {
                    oxa_ir::ApplyPatchResultStatus::Completed => "completed",
                    oxa_ir::ApplyPatchResultStatus::Failed => "failed",
                };
                calls.push(OutputItem {
                    kind: "apply_patch_call_output".to_string(),
                    id: format!("apco_{apco_index}"),
                    status: status_str.to_string(),
                    call_id: tool_use_id.clone(),
                    output: output.as_ref().map(|s| OutputValue::Text(s.clone())),
                    ..OutputItem::default()
                });
                apco_index += 1;
            }
            Block::ToolUse {
                id,
                name,
                input,
                signature,
                ..
            } => {
                if signature.as_ref().is_some_and(|s| !s.is_empty()) {
                    losses.push(loss(format!("content[{index}].signature"), "signature", LossReason::UnmappedField, "Responses carries no signature on message content parts or function_call items"));
                }
                let dot_idx = name.find('.');
                let (ns, nm) = if let Some(idx) = dot_idx {
                    (Some(name[..idx].to_string()), name[idx + 1..].to_string())
                } else {
                    (None, name.clone())
                };
                calls.push(OutputItem {
                    kind: ITEM_TYPE_FUNCTION_CALL.to_string(),
                    id: "fc_abc123".to_string(),
                    status: STATUS_COMPLETED.to_string(),
                    call_id: id.clone(),
                    name: nm,
                    namespace: ns,
                    arguments: input.clone(),
                    ..OutputItem::default()
                });
            }
            Block::CustomToolUse {
                id, name, input, ..
            } => {
                if id.is_empty() || name.is_empty() {
                    return Err(Error::new(format!(
                        "responses: content[{index}] custom_tool_use requires id and name"
                    )));
                }
                let dot_idx = name.find('.');
                let (ns, nm) = if let Some(idx) = dot_idx {
                    (Some(name[..idx].to_string()), name[idx + 1..].to_string())
                } else {
                    (None, name.clone())
                };
                calls.push(OutputItem {
                    kind: ITEM_TYPE_CUSTOM_TOOL_CALL.to_string(),
                    id: "ctc_abc123".to_string(),
                    call_id: id.clone(),
                    name: nm,
                    namespace: ns,
                    input: Some(input.clone()),
                    ..OutputItem::default()
                });
            }
            Block::CustomToolResult {
                tool_use_id,
                output,
                ..
            } => {
                if tool_use_id.is_empty() {
                    return Err(Error::new(format!(
                        "responses: content[{index}].tool_use_id is required"
                    )));
                }
                calls.push(OutputItem {
                    kind: ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT.to_string(),
                    call_id: tool_use_id.clone(),
                    output: Some(encode_custom_output(
                        output,
                        &format!("content[{index}]"),
                        &mut losses,
                    )),
                    ..OutputItem::default()
                });
            }
            Block::ServerToolUse { .. } | Block::WebSearchToolResult { .. } => {
                losses.push(loss(
                    format!("content[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    oxa_ir::WEB_SEARCH_HISTORY_LOSS_DETAIL,
                ));
            }
            Block::CompactionItem {
                encrypted_content,
                id,
                created_by,
            } => {
                if encrypted_content.is_empty() {
                    return Err(Error::new(
                        "responses: content encrypted_content is required",
                    ));
                }
                compaction_items.push(OutputItem {
                    kind: crate::types::ITEM_TYPE_COMPACTION.to_string(),
                    id: id.clone(),
                    encrypted_content: encrypted_content.clone(),
                    created_by: created_by.clone(),
                    ..OutputItem::default()
                });
            }
            Block::Image { .. }
            | Block::ToolResult { .. }
            | Block::ToolReference { .. }
            | Block::Document { .. } => losses.push(loss(
                format!("content[{index}]"),
                "content",
                LossReason::UnsupportedSemantic,
                "this IR block cannot be rendered in a Responses output item",
            )),
            Block::Refusal {
                refusal,
                category,
                phase,
                ..
            } => {
                if category.is_some() {
                    losses.push(loss(
                        format!("content[{index}].category"),
                        "category",
                        LossReason::UnsupportedSemantic,
                        "Anthropic refusal category has no Responses equivalent",
                    ));
                }
                crate::standard_fields::append_phase_run(
                    &mut message_groups,
                    phase.as_deref().unwrap_or(""),
                    OutputPart {
                        kind: "refusal".to_string(),
                        refusal: Some(refusal.clone()),
                        ..OutputPart::default()
                    },
                );
                if refusal_msg.is_none() {
                    refusal_msg = Some(refusal.clone());
                }
            }
            Block::Audio { .. } => losses.push(loss(
                format!("content[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "response audio is not supported",
            )),
        }
    }
    let mut output = calls;
    if !message_groups.is_empty() || (resp.content.is_empty() && reasoning.items.is_empty()) {
        if message_groups.is_empty() {
            message_groups.push(crate::standard_fields::PhaseRun {
                phase: String::new(),
                items: vec![OutputPart {
                    kind: PART_TYPE_OUTPUT_TEXT.to_string(),
                    text: String::new(),
                    annotations: Vec::new(),
                    ..Default::default()
                }],
            });
        }
        let mut message_items = Vec::with_capacity(message_groups.len());
        for (n, group) in message_groups.into_iter().enumerate() {
            message_items.push(OutputItem {
                kind: ITEM_TYPE_MESSAGE.to_string(),
                id: format!("msg_abc{}", 123 + 333 * n),
                status: STATUS_COMPLETED.to_string(),
                role: ROLE_ASSISTANT.to_string(),
                content: group.items,
                phase: crate::standard_fields::phase_ptr(&group.phase),
                ..OutputItem::default()
            });
        }
        message_items.extend(output);
        output = message_items;
    }
    for (n, item) in reasoning.items.into_iter().enumerate().rev() {
        output.insert(
            0,
            OutputItem {
                kind: ITEM_TYPE_REASONING.to_string(),
                id: format!("rs_abc{}", 123 + n),
                summary: item.summary,
                content: item.content,
                encrypted_content: item.cipher.unwrap_or_default(),
                ..OutputItem::default()
            },
        );
    }
    for (offset, item) in compaction_items.into_iter().enumerate() {
        output.insert(offset, item);
    }
    let (status, incomplete_details, error) = match resp.stop_reason {
        StopReason::EndTurn | StopReason::ToolUse => (STATUS_COMPLETED.to_string(), None, None),
        StopReason::MaxTokens => (
            STATUS_INCOMPLETE.to_string(),
            Some(IncompleteWire {
                reason: INCOMPLETE_REASON_MAX_OUTPUT_TOKENS.to_string(),
            }),
            None,
        ),
        StopReason::StopSequence => {
            losses.push(loss(
                "",
                "stop_sequence",
                LossReason::UnmappedValue,
                "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost",
            ));
            (STATUS_COMPLETED.to_string(), None, None)
        }
        StopReason::Refusal => (
            STATUS_FAILED.to_string(),
            None,
            Some(ErrorWire {
                code: ERROR_CODE_REFUSAL.to_string(),
                message: refusal_msg.unwrap_or_default(),
            }),
        ),
        StopReason::Other => {
            return Err(Error::new(
                "responses: stop reason \"other\" has no Responses equivalent",
            ));
        }
    };
    let usage = crate::standard_fields::encode_usage(&resp.usage)?;
    if resp.resumption.is_some() {
        losses.push(loss(
            "stop_details.resumption",
            "resumption",
            LossReason::UnsupportedSemantic,
            oxa_ir::RESUMPTION_LOSS_DETAIL,
        ));
    }
    Ok((
        Response {
            id: resp.id.clone(),
            object: OBJECT_RESPONSE.to_string(),
            status,
            model: config.map_model(&resp.model),
            output,
            usage: Some(usage),
            incomplete_details,
            error,
        },
        losses,
    ))
}

/// Explicit Responses encode entry reading the non-document terminal
/// companion. A refused category returns no document and one response.status
/// loss; the default encoder never reads a companion.
pub fn encode_response_with_terminal(
    resp: &IrResponse,
    terminal: &Terminal,
    config: &Config,
) -> Result<(Option<Response>, Vec<Loss>), Error> {
    validate_terminal(terminal, resp.stop_reason).map_err(|error| Error::new(error.to_string()))?;
    // Validate usage before any terminal decision so a permanent refusal cannot
    // mask invalid counts (spec/20 §2.2).
    validate_usage(&resp.usage)?;
    match terminal.category {
        TerminalCategory::Completed | TerminalCategory::Refusal => {
            encode_response(resp, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::RequiresAction => {
            if !classify_tool_calls(&resp.content).any {
                return Err(Error::new(
                    "responses: requires_action terminal has no tool call block",
                ));
            }
            encode_response(resp, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::Incomplete => {
            let reason = terminal.native.as_deref();
            if !matches!(reason, Some("max_output_tokens" | "content_filter")) {
                return Ok((None, vec![terminal_not_encodable_loss(terminal)]));
            }
            let mut planned = resp.clone();
            planned.stop_reason = StopReason::EndTurn;
            let (mut wire, losses) = encode_response(&planned, config)?;
            wire.status = STATUS_INCOMPLETE.to_string();
            wire.incomplete_details = Some(IncompleteWire {
                reason: reason.unwrap_or_default().to_string(),
            });
            Ok((Some(wire), losses))
        }
        TerminalCategory::Failed => {
            let mut planned = resp.clone();
            planned.stop_reason = StopReason::EndTurn;
            let (mut wire, losses) = encode_response(&planned, config)?;
            wire.status = STATUS_FAILED.to_string();
            if resp
                .content
                .iter()
                .any(|block| matches!(block, Block::Refusal { .. }))
            {
                wire.error = Some(ErrorWire {
                    code: "server_error".to_string(),
                    message: String::new(),
                });
            }
            Ok((Some(wire), losses))
        }
        TerminalCategory::Cancelled | TerminalCategory::BudgetExceeded => {
            Ok((None, vec![terminal_not_encodable_loss(terminal)]))
        }
    }
}

fn parse_container_path(tool: &oxa_ir::Tool) -> Option<Vec<crate::decode::ContainerEntry>> {
    for ann in &tool.native {
        if ann.source == "openai" && ann.kind == "container" {
            if let Ok(payload) =
                serde_json::from_str::<crate::decode::ContainerPathPayload>(&ann.value)
                && !payload.path.is_empty()
            {
                return Some(payload.path);
            }
            let single = ann.value.trim_matches('"');
            if !single.is_empty() {
                let dot_idx = tool.name.find('.');
                let name = if let Some(idx) = dot_idx {
                    tool.name[..idx].to_string()
                } else {
                    tool.name.clone()
                };
                return Some(vec![crate::decode::ContainerEntry {
                    r#type: single.to_string(),
                    name,
                    description: None,
                }]);
            }
        }
    }
    None
}

/// Renders one tool as a flat child declaration inside a container. The wire
/// keeps only the tool's own last segment, so `stripped_name` carries the name
/// with the container chain removed.
fn container_child_json(sub_tool: &oxa_ir::Tool, stripped_name: &str) -> serde_json::Value {
    let has_defer = sub_tool
        .native
        .iter()
        .any(|ann| ann.kind == "defer_loading" && ann.value == "true");
    let mut m = serde_json::Map::new();
    if sub_tool.tool_type == Some(ToolType::Custom) {
        m.insert(
            "type".into(),
            serde_json::Value::String(TOOL_TYPE_CUSTOM.into()),
        );
    } else {
        m.insert(
            "type".into(),
            serde_json::Value::String(TOOL_TYPE_FUNCTION.into()),
        );
    }
    m.insert(
        "name".into(),
        serde_json::Value::String(stripped_name.into()),
    );
    if let Some(ref d) = sub_tool.description {
        m.insert("description".into(), serde_json::Value::String(d.clone()));
    }
    if sub_tool.tool_type != Some(ToolType::Custom) {
        if let Some(ref p) = sub_tool.input_schema {
            m.insert("parameters".into(), p.clone());
        }
        if let Some(strict) = sub_tool.strict {
            m.insert("strict".into(), serde_json::Value::Bool(strict));
        }
    } else if let Some(f) = sub_tool
        .format
        .as_ref()
        .and_then(|f| serde_json::to_value(f).ok())
    {
        m.insert("format".into(), f);
    }
    if has_defer {
        m.insert("defer_loading".into(), serde_json::Value::Bool(true));
    }
    serde_json::Value::Object(m)
}

/// The container chain names joined with dots, used to strip a tool's wire
/// name down to its own segment.
fn container_prefix(path_stack: &[crate::decode::ContainerEntry], depth: usize) -> String {
    let mut prefix = String::new();
    for entry in &path_stack[..=depth] {
        prefix.push_str(&entry.name);
        prefix.push('.');
    }
    prefix
}

fn stripped_container_child_name<'a>(tool: &'a oxa_ir::Tool, prefix: &str) -> &'a str {
    match tool.name.strip_prefix(prefix) {
        Some(rest) => rest,
        None => match tool.name.rfind('.') {
            Some(idx) => &tool.name[idx + 1..],
            None => &tool.name,
        },
    }
}

fn build_hierarchy_container(
    path_stack: &[crate::decode::ContainerEntry],
    tools: &[oxa_ir::Tool],
    paths: &[Option<Vec<crate::decode::ContainerEntry>>],
    depth: usize,
) -> Result<ToolDef, Error> {
    if path_stack.len() <= depth {
        return Err(Error::new("empty path_stack"));
    }
    // `depth` counts container segments already consumed. The tool paths stay
    // absolute, so the level under the current one is path_stack[depth]'s
    // child: sub_path[depth + 1]. Children whose path ends at this level are
    // direct tools; children sharing a deeper segment form nested containers.
    // Both render in encounter order (N-R-15).
    let curr = &path_stack[depth];
    let prefix = container_prefix(path_stack, depth);
    let mut child_tools = Vec::new();
    let mut k = 0;
    while k < tools.len() {
        let sub_path = &paths[k];
        let Some(next_entry) = sub_path.as_ref().and_then(|p| p.get(depth + 1)) else {
            child_tools.push(container_child_json(
                &tools[k],
                stripped_container_child_name(&tools[k], &prefix),
            ));
            k += 1;
            continue;
        };
        let mut m = k;
        while m < tools.len() {
            let p = &paths[m];
            // Compare the whole entry: two containers may share a name but
            // differ in type or description, and each keeps its own identity
            // (N-R-15).
            let matches = p
                .as_ref()
                .and_then(|p| p.get(depth + 1))
                .is_some_and(|entry| entry == next_entry);
            if !matches {
                break;
            }
            m += 1;
        }
        // Recurse with the group's own full path and the next depth: sibling
        // groups rebuild from their own entries, and deeper levels keep every
        // segment of the hierarchy (N-R-15).
        let nested_def = build_hierarchy_container(
            sub_path.as_ref().unwrap(),
            &tools[k..m],
            &paths[k..m],
            depth + 1,
        )?;
        if let Some(raw) = nested_def.raw {
            child_tools.push(raw);
        }
        k = m;
    }
    let mut obj = serde_json::Map::new();
    obj.insert(
        "type".into(),
        serde_json::Value::String(curr.r#type.clone()),
    );
    obj.insert("name".into(), serde_json::Value::String(curr.name.clone()));
    if let Some(ref d) = curr.description {
        obj.insert("description".into(), serde_json::Value::String(d.clone()));
    }
    obj.insert("tools".into(), serde_json::Value::Array(child_tools));
    Ok(ToolDef {
        kind: curr.r#type.clone(),
        name: curr.name.clone(),
        description: curr.description.clone().unwrap_or_default(),
        raw: Some(serde_json::Value::Object(obj)),
        ..ToolDef::default()
    })
}

fn append_compaction_items(items: &mut Vec<InputItem>, req: &oxa_ir::Request, after: isize) {
    for item in req
        .compaction_items
        .iter()
        .filter(|i| i.after_message == after)
    {
        items.push(InputItem {
            kind: crate::types::ITEM_TYPE_COMPACTION.to_string(),
            id: item.id.clone(),
            encrypted_content: item.encrypted_content.clone(),
            created_by: item.created_by.clone(),
            ..InputItem::default()
        });
    }
}

fn encode_message_segment(
    message: &oxa_ir::Message,
    start: usize,
    end: usize,
    index: usize,
    items: &mut Vec<InputItem>,
    losses: &mut Vec<Loss>,
    official_audio_output: bool,
) -> Result<(), Error> {
    let segment = oxa_ir::Message {
        role: message.role,
        content: message.content[start..end].to_vec(),
    };
    let (output, new_losses) = match message.role {
        oxa_ir::Role::User => encode_user_message(
            &segment,
            &format!("messages[{index}]"),
            start,
            official_audio_output,
        )?,
        oxa_ir::Role::Assistant => {
            encode_assistant_message(&segment.content, &format!("messages[{index}].content"))?
        }
    };
    items.extend(output);
    losses.extend(new_losses);
    Ok(())
}

fn append_tool_groups(
    req: &IrRequest,
    message: usize,
    content: isize,
    items: &mut Vec<InputItem>,
    losses: &mut Vec<Loss>,
) -> Result<(), Error> {
    for (i, group) in req
        .tool_change_groups
        .iter()
        .enumerate()
        .filter(|(_, g)| g.message_index == message && g.content_index == content)
    {
        let mut tools = Vec::new();
        for (j, part) in group.parts.iter().enumerate() {
            if let oxa_ir::ToolChangePart::Change { change } = part
                && change.op == oxa_ir::ToolChangeOp::Add
                && let Some(tool) = &change.tool
                && (tool.tool_type != Some(ToolType::Native)
                    || tool.source.as_deref() == Some("openai"))
            {
                tool.validate_strict().map_err(Error::new)?;
                let base = format!("tool_change_groups[{i}].parts[{j}].change");
                for (k, annotation) in change.native.iter().enumerate() {
                    if annotation.source != "anthropic" && annotation.source != "openai" {
                        losses.push(loss(
                            format!("{base}.native[{k}]"),
                            "source",
                            LossReason::UnsupportedSemantic,
                            "",
                        ));
                    }
                    if annotation.source == "anthropic" && annotation.kind == "cache_control" {
                        losses.push(loss(format!("{base}.native[{k}]"), "cache_control", LossReason::UnmappedField, "anthropic-native cache breakpoint; the target face has no cache_control representation"));
                    }
                }
                for (k, annotation) in tool.native.iter().enumerate() {
                    if annotation.source != "anthropic" && annotation.source != "openai" {
                        losses.push(loss(
                            format!("{base}.tool.native[{k}]"),
                            "source",
                            LossReason::UnsupportedSemantic,
                            "",
                        ));
                    }
                    if annotation.source == "anthropic" && annotation.kind == "cache_control" {
                        losses.push(loss(format!("{base}.tool.native[{k}]"), "cache_control", LossReason::UnmappedField, "anthropic-native cache breakpoint; the target face has no cache_control representation"));
                    }
                }
                for (name, fields) in [
                    ("extra", &change.extra),
                    ("tool_extra", &change.tool_extra),
                    ("definition_extra", &change.definition_extra),
                ] {
                    if fields.as_ref().is_some_and(|value| !value.is_empty()) {
                        losses.push(loss(format!("{base}.{name}"), name, LossReason::UnmappedField, "source-native tool change extension cannot be represented on the target face"));
                    }
                }
                tools.push(tool.clone());
            } else {
                let is_text = matches!(part, oxa_ir::ToolChangePart::Text { .. });
                losses.push(loss(format!("tool_change_groups[{i}].parts[{j}]"), if is_text { "type" } else { "op" }, LossReason::UnsupportedSemantic,
                    if is_text { "positional system text has no equivalent on the target face" } else { "positional tool availability change cannot be represented on the target face" }));
            }
        }
        if !group.parts.is_empty() && tools.is_empty() {
            continue;
        }
        let defs = encode_responses_grouped_tools(&tools, losses)?;
        let values = defs
            .into_iter()
            .map(|tool| serde_json::to_value(tool).map_err(|e| Error::new(e.to_string())))
            .collect::<Result<Vec<_>, _>>()?;
        items.push(InputItem {
            kind: "additional_tools".into(),
            role: "developer".into(),
            id: group.id.clone().unwrap_or_default(),
            tools: Some(values),
            extra: group.extra.clone().unwrap_or_default(),
            ..InputItem::default()
        });
    }
    Ok(())
}

fn encode_responses_grouped_tools(
    tools: &[oxa_ir::Tool],
    losses: &mut Vec<Loss>,
) -> Result<Vec<ToolDef>, Error> {
    let mut out = Vec::new();
    // Pre-parse every tool's container path once. The recursive hierarchy
    // builder then looks each tool up instead of re-running
    // `serde_json::from_str` at every nesting depth (perf: PERF-02).
    let paths: Vec<Option<Vec<crate::decode::ContainerEntry>>> =
        tools.iter().map(parse_container_path).collect();
    let mut i = 0;
    while i < tools.len() {
        let tool = &tools[i];
        if tool.tool_type == Some(ToolType::Native) {
            if tool.source.as_deref() == Some("openai") {
                let val: serde_json::Value =
                    serde_json::from_str(tool.definition.as_deref().unwrap_or("{}"))
                        .map_err(|e| Error::new(e.to_string()))?;
                out.push(ToolDef {
                    kind: tool.name.clone(),
                    raw: Some(val),
                    ..ToolDef::default()
                });
            } else {
                let source = tool.source.as_deref().unwrap_or_default();
                losses.push(loss(
                    format!("tools[{i}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!(
                        "native tool \"{}\" from \"{source}\" cannot be represented by the target protocol",
                        tool.name
                    ),
                ));
            }
            i += 1;
            continue;
        }

        if tool.tool_type == Some(ToolType::ApplyPatch) {
            out.push(ToolDef {
                kind: "apply_patch".to_string(),
                ..ToolDef::default()
            });
            i += 1;
            continue;
        }

        let container_path = &paths[i];
        let dot_idx = tool.name.find('.');
        if let Some(path_entries) = container_path {
            let mut j = i;
            while j < tools.len() {
                let next_tool = &tools[j];
                if next_tool.tool_type == Some(ToolType::Native)
                    || next_tool.tool_type == Some(ToolType::ApplyPatch)
                {
                    break;
                }
                let next_path = &paths[j];
                if next_path
                    .as_ref()
                    .is_none_or(|p| p.is_empty() || p[0] != path_entries[0])
                {
                    break;
                }
                j += 1;
            }
            out.push(build_hierarchy_container(
                path_entries,
                &tools[i..j],
                &paths[i..j],
                0,
            )?);
            i = j;
            continue;
        } else if let Some(idx) = dot_idx {
            let prefix = &tool.name[..idx];
            let mut j = i;
            while j < tools.len() {
                let next_tool = &tools[j];
                if next_tool.tool_type == Some(ToolType::Native)
                    || next_tool.tool_type == Some(ToolType::ApplyPatch)
                {
                    break;
                }
                if !next_tool.name.starts_with(&format!("{prefix}.")) {
                    break;
                }
                j += 1;
            }
            let synthetic = vec![crate::decode::ContainerEntry {
                r#type: "namespace".to_string(),
                name: prefix.to_string(),
                description: None,
            }];
            out.push(build_hierarchy_container(
                &synthetic,
                &tools[i..j],
                &paths[i..j],
                0,
            )?);
            i = j;
            continue;
        }

        let has_defer = tool
            .native
            .iter()
            .any(|ann| ann.kind == "defer_loading" && ann.value == "true");
        if tool.tool_type == Some(ToolType::Custom) {
            let fmt_val = match &tool.format {
                Some(f) => serde_json::to_value(f).ok(),
                None => None,
            };
            out.push(ToolDef {
                kind: TOOL_TYPE_CUSTOM.to_string(),
                name: tool.name.clone(),
                description: tool.description.clone().unwrap_or_default(),
                format: fmt_val,
                defer_loading: if has_defer { Some(true) } else { None },
                ..ToolDef::default()
            });
        } else {
            out.push(ToolDef {
                kind: TOOL_TYPE_FUNCTION.to_string(),
                name: tool.name.clone(),
                description: tool.description.clone().unwrap_or_default(),
                parameters: tool.input_schema.clone(),
                strict: tool.strict,
                defer_loading: if has_defer { Some(true) } else { None },
                ..ToolDef::default()
            });
        }
        i += 1;
    }
    Ok(out)
}

fn encode_custom_output(
    output: &CustomToolOutput,
    path: &str,
    losses: &mut Vec<Loss>,
) -> OutputValue {
    match output {
        CustomToolOutput::Text(s) => OutputValue::Text(s.clone()),
        CustomToolOutput::Content(blocks) => {
            let mut parts = Vec::new();
            for (i, b) in blocks.iter().enumerate() {
                match b {
                    Block::Text { text, phase, .. } => {
                        parts.push(crate::types::ContentPart {
                            kind: PART_TYPE_INPUT_TEXT.to_string(),
                            text: text.clone(),
                            ..Default::default()
                        });
                        losses.extend(oxa_ir::phase_omissions(
                            &format!("{path}.output[{i}].phase"),
                            phase.as_deref(),
                        ));
                    }
                    Block::Image {
                        media_type,
                        data,
                        url,
                        ..
                    } => match crate::normalize::encode_image_block(
                        media_type.as_deref(),
                        data.as_deref(),
                        url.as_deref(),
                        &format!("{path}.output[{i}]"),
                    ) {
                        Ok(part) => parts.push(part),
                        Err(loss) => losses.push(loss),
                    },
                    _ => losses.push(loss(
                        format!("{path}.output[{i}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        "custom tool output content is not supported",
                    )),
                }
            }
            OutputValue::Parts(parts)
        }
    }
}

/// Responses-flavored wrapper over the shared IR usage invariants (spec/01
/// §4.2); the face prefix keeps encoder error messages consistent.
fn validate_usage(usage: &Usage) -> Result<(), Error> {
    oxa_ir::validate_usage(usage).map_err(|error| Error::new(format!("responses: {error}")))
}

fn system_block_breakpoint(block: &oxa_ir::SystemBlock) -> Option<serde_json::Value> {
    let oxa_ir::SystemBlock::Text { native, .. } = block;
    oxa_ir::openai_breakpoint_wire(native)
}

fn encode_system_instructions(
    blocks: &[oxa_ir::SystemBlock],
) -> (Option<String>, Vec<crate::types::InputItem>) {
    let has_developer = blocks.iter().any(
        |block| matches!(block, oxa_ir::SystemBlock::Text { role, .. } if role == "developer"),
    );
    let has_breakpoint = blocks
        .iter()
        .any(|block| system_block_breakpoint(block).is_some());
    if has_breakpoint {
        // Breakpoints cannot survive the instructions string; render every
        // block as its own input item (spec/15 §3.7 shorthand protection).
        let mut items = Vec::with_capacity(blocks.len());
        for block in blocks {
            let oxa_ir::SystemBlock::Text { text, role, .. } = block;
            let role_str = if role == "developer" {
                "developer".to_string()
            } else {
                "system".to_string()
            };
            let pcb = system_block_breakpoint(block);
            let content = if let Some(pcb) = pcb {
                crate::types::ContentValue::Parts(vec![crate::types::ContentPart {
                    kind: "input_text".to_string(),
                    text: text.clone(),
                    prompt_cache_breakpoint: Some(pcb),
                    ..Default::default()
                }])
            } else {
                crate::types::ContentValue::Text(text.clone())
            };
            items.push(crate::types::InputItem {
                role: role_str,
                content: Some(content),
                ..Default::default()
            });
        }
        return (None, items);
    }
    if !has_developer {
        let mut text = String::new();
        for block in blocks {
            let oxa_ir::SystemBlock::Text { text: value, .. } = block;
            text.push_str(value);
        }
        return (Some(text), Vec::new());
    }
    let mut index = 0;
    let instructions = if matches!(
        blocks.first(),
        Some(oxa_ir::SystemBlock::Text { role, .. }) if role == "developer"
    ) {
        None
    } else {
        let mut text = String::new();
        while index < blocks.len()
            && !matches!(
                &blocks[index],
                oxa_ir::SystemBlock::Text { role, .. } if role == "developer"
            )
        {
            let oxa_ir::SystemBlock::Text { text: value, .. } = &blocks[index];
            text.push_str(value);
            index += 1;
        }
        Some(text)
    };
    let mut items = Vec::new();
    while index < blocks.len() {
        let oxa_ir::SystemBlock::Text { text, role, .. } = &blocks[index];
        items.push(crate::types::InputItem {
            role: if role == "developer" {
                "developer".to_string()
            } else {
                "system".to_string()
            },
            content: Some(crate::types::ContentValue::Text(text.clone())),
            ..Default::default()
        });
        index += 1;
    }
    (instructions, items)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn container_ann(path: &[(&str, &str)]) -> oxa_ir::NativeAnnotation {
        let entries: Vec<crate::decode::ContainerEntry> = path
            .iter()
            .map(|(kind, name)| crate::decode::ContainerEntry {
                r#type: (*kind).to_string(),
                name: (*name).to_string(),
                description: None,
            })
            .collect();
        let value = serde_json::to_string(&crate::decode::ContainerPathPayload { path: entries })
            .expect("serialize container path");
        oxa_ir::NativeAnnotation {
            source: "openai".into(),
            kind: "container".into(),
            value,
            omission: None,
            projection: None,
        }
    }

    fn leaf_tool(name: &str, path: &[(&str, &str)]) -> oxa_ir::Tool {
        oxa_ir::Tool {
            name: name.to_string(),
            description: Some(format!("desc {name}")),
            input_schema: Some(serde_json::json!({"type": "object"})),
            native: vec![container_ann(path)],
            ..oxa_ir::Tool::default()
        }
    }

    #[test]
    fn deep_nested_container_preserves_structure_and_order() {
        // 8 namespace levels (ns0..ns7). One direct leaf sits beside the nested
        // ns4 container under ns3; 64 leaves nest fully under ns7. This mirrors
        // the responses_containers workload shape.
        let level_names = ["ns0", "ns1", "ns2", "ns3", "ns4", "ns5", "ns6", "ns7"];
        let ns = "namespace";
        // Direct leaf at depth 4 (direct child of ns3).
        let direct_path: Vec<(&str, &str)> =
            vec![(ns, "ns0"), (ns, "ns1"), (ns, "ns2"), (ns, "ns3")];
        let mut tools = vec![leaf_tool("ns0.ns1.ns2.ns3.direct", &direct_path)];
        // 64 fully-nested leaves under ns7.
        let deep_path: Vec<(&str, &str)> = level_names.iter().map(|n| (ns, *n)).collect();
        let dotted = level_names.join(".");
        for i in 0..64 {
            tools.push(leaf_tool(&format!("{dotted}.leaf{i}"), &deep_path));
        }

        let mut losses = Vec::new();
        let defs = encode_responses_grouped_tools(&tools, &mut losses).expect("encode");
        assert!(losses.is_empty(), "unexpected losses: {losses:?}");
        assert_eq!(defs.len(), 1, "expected a single top-level container");

        let root = serde_json::to_value(&defs[0]).expect("to_value");
        assert_eq!(root["type"], serde_json::json!("namespace"));
        assert_eq!(root["name"], serde_json::json!("ns0"));

        // ns0 -> ns1 -> ns2 -> ns3: each level holds a single nested container.
        let mut cur = root;
        for expected in ["ns1", "ns2", "ns3"] {
            let children = cur["tools"].as_array().expect("tools array");
            assert_eq!(children.len(), 1);
            cur = children[0].clone();
            assert_eq!(cur["name"], serde_json::json!(expected));
        }

        // ns3 children: the direct leaf first (encounter order), then nested ns4.
        let children = cur["tools"].as_array().expect("ns3 tools");
        assert_eq!(children.len(), 2);
        assert_eq!(children[0]["type"], serde_json::json!("function"));
        assert_eq!(children[0]["name"], serde_json::json!("direct"));
        cur = children[1].clone();
        assert_eq!(cur["name"], serde_json::json!("ns4"));

        // ns4 -> ns5 -> ns6 -> ns7: single nested chain again.
        for expected in ["ns5", "ns6", "ns7"] {
            let children = cur["tools"].as_array().expect("tools array");
            assert_eq!(children.len(), 1);
            cur = children[0].clone();
            assert_eq!(cur["name"], serde_json::json!(expected));
        }

        // 64 leaves in encounter order under ns7.
        let leaves = cur["tools"].as_array().expect("leaf tools");
        assert_eq!(leaves.len(), 64);
        assert_eq!(leaves[0]["name"], serde_json::json!("leaf0"));
        assert_eq!(leaves[63]["name"], serde_json::json!("leaf63"));
    }
}
