//! Interactions API conversion (spec/22).

#[path = "interactions_stream.rs"]
mod stream_impl;
pub use stream_impl::{StreamDecoder, StreamEncoder};

use crate::{Config, Error};
use oxa_ir::{
    Loss, LossReason, Request, Response, ResponseFormat, Terminal, TerminalCategory, Usage,
    classify_tool_calls, terminal_not_encodable_loss, validate_terminal, validate_usage,
};
use serde::Deserialize;
use serde_json::{Value, json, value::RawValue};
use std::collections::BTreeMap;

const AUDIO_UNSUPPORTED_DETAIL: &str = "audio input has no representation on the target face";

/// Decode an Interactions request containing a single text input.
pub fn decode_request_json(raw: &str, config: &Config) -> Result<(Request, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let wire: Value = serde_json::from_str(raw)?;
    let object = wire
        .as_object()
        .ok_or_else(|| Error::new("interactions: request must be an object"))?;
    let model = object
        .get("model")
        .and_then(Value::as_str)
        .filter(|s| !s.is_empty())
        .ok_or_else(|| Error::new("interactions: request model is required"))?;
    let input = object
        .get("input")
        .ok_or_else(|| Error::new("interactions: input is required"))?;
    let mut losses = Vec::new();
    let raw_arguments = raw_step_arguments(raw, "input")?;
    let (messages, groups) = decode_input(input, &mut losses, &raw_arguments, config.input_audio)?;
    // INV-2: the projection must start with a user message. Interactions has
    // no web-search history exception, so an assistant-first projection is
    // invalid.
    if messages.first().and_then(|m| m["role"].as_str()) != Some("user") {
        return Err(Error::new(
            "interactions: input must begin with a user message (INV-2)",
        ));
    }
    validate_function_pairs(&messages)?;
    let mut result = json!({"model": config.map_model(model), "messages": messages});
    if !groups.is_empty() {
        result["tool_change_groups"] = Value::Array(groups);
    }
    if let Some(instruction) = object.get("system_instruction") {
        let text = instruction
            .as_str()
            .ok_or_else(|| Error::new("interactions: system_instruction must be a string"))?;
        result["system"] = json!([{"type": "text", "text": text}]);
    }
    if let Some(config) = object.get("generation_config") {
        let generation = config
            .as_object()
            .ok_or_else(|| Error::new("interactions: generation_config must be an object"))?;
        let mut params = serde_json::Map::new();
        for (source, target) in [
            ("temperature", "temperature"),
            ("top_p", "top_p"),
            ("stop_sequences", "stop_sequences"),
        ] {
            if let Some(value) = generation.get(source) {
                let valid = match source {
                    "stop_sequences" => value
                        .as_array()
                        .is_some_and(|items| items.iter().all(Value::is_string)),
                    _ => value.is_number(),
                };
                if !valid {
                    return Err(Error::new(format!(
                        "interactions: generation_config {source} has the wrong type"
                    )));
                }
                params.insert(target.to_string(), value.clone());
            }
        }
        if let Some(value) = generation.get("max_output_tokens") {
            if !(value.is_i64() || value.is_u64()) {
                return Err(Error::new(
                    "interactions: generation_config max_output_tokens must be an integer",
                ));
            }
            params.insert("max_tokens".to_string(), value.clone());
        }
        if let Some(choice) = generation.get("tool_choice") {
            if let Some(mode) = choice.as_str() {
                match mode {
                    "auto" | "any" | "none" => result["tool_choice"] = json!({"mode": mode}),
                    "validated" => {
                        losses.push(loss(
                            "generation_config.tool_choice",
                            "tool_choice",
                            LossReason::Degraded,
                            "validated tool choice degrades to auto",
                        ));
                        result["tool_choice"] = json!({"mode":"auto"});
                    }
                    other => {
                        return Err(Error::new(format!(
                            "interactions: tool_choice {other} is not supported"
                        )));
                    }
                }
            } else if let Some(object) = choice.as_object() {
                if !object.contains_key("allowed_tools") {
                    return Err(Error::new(
                        "interactions: tool_choice object requires allowed_tools",
                    ));
                }
                for key in object.keys() {
                    if key != "allowed_tools" {
                        losses.push(loss(
                            &format!("generation_config.tool_choice.{key}"),
                            key,
                            LossReason::UnmappedField,
                            &format!("Interactions {key} has no IR equivalent"),
                        ));
                    }
                }
                losses.push(loss(
                    "generation_config.tool_choice",
                    "tool_choice",
                    LossReason::Degraded,
                    "allowed tools degrade to auto",
                ));
                result["tool_choice"] = json!({"mode":"auto"});
            } else {
                return Err(Error::new(
                    "interactions: tool_choice must be a string or an object",
                ));
            }
        }
        for key in generation.keys() {
            if !matches!(
                key.as_str(),
                "temperature" | "top_p" | "max_output_tokens" | "stop_sequences" | "tool_choice"
            ) {
                losses.push(loss(
                    &format!("generation_config.{key}"),
                    key,
                    LossReason::UnmappedField,
                    &format!("Interactions {key} has no IR equivalent"),
                ));
            }
        }
        if !params.is_empty() {
            result["params"] = Value::Object(params);
        }
    }
    let mut function_tool_indexes = Vec::new();
    if let Some(tools) = object.get("tools") {
        let mut decoded = Vec::new();
        for (index, tool) in tools
            .as_array()
            .ok_or_else(|| Error::new("interactions: tools must be an array"))?
            .iter()
            .enumerate()
        {
            let tool = tool.as_object().ok_or_else(|| {
                Error::new(format!("interactions: tools[{index}] must be an object"))
            })?;
            if tool.get("type").and_then(Value::as_str) != Some("function") {
                losses.push(loss(
                    &format!("tools[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions tool has no supported IR representation",
                ));
                continue;
            }
            let name = tool
                .get("name")
                .and_then(Value::as_str)
                .filter(|value| !value.is_empty())
                .ok_or_else(|| {
                    Error::new(format!(
                        "interactions: tools[{index}] function requires a name"
                    ))
                })?;
            let parameters = tool
                .get("parameters")
                .filter(|value| value.is_object())
                .ok_or_else(|| {
                    Error::new(format!(
                        "interactions: tools[{index}] parameters must be an object"
                    ))
                })?;
            let mut item = json!({"name": name, "input_schema": parameters});
            if let Some(description) = tool.get("description") {
                let description = description.as_str().ok_or_else(|| {
                    Error::new(format!(
                        "interactions: tools[{index}] description must be a string"
                    ))
                })?;
                item["description"] = json!(description);
            }
            audit_unknown(
                &Value::Object(tool.clone()),
                &["type", "name", "description", "parameters"],
                &format!("tools[{index}]"),
                &mut losses,
            );
            decoded.push(item);
            function_tool_indexes.push(index);
        }
        result["tools"] = Value::Array(decoded);
    }
    if let Some(previous) = object.get("previous_interaction_id") {
        let previous = previous
            .as_str()
            .filter(|value| !value.is_empty())
            .ok_or_else(|| {
                Error::new("interactions: previous_interaction_id must be a non-empty string")
            })?;
        result["native"] = json!([{"source":"google","kind":"previous_interaction_id","value":serde_json::to_string(previous)?,"omission":{"field":"previous_interaction_id","reason":"unsupported-semantic","detail":"Interactions previous_interaction_id has no target equivalent"}}]);
        losses.push(Loss {
            path: "previous_interaction_id".into(),
            field: "previous_interaction_id".into(),
            reason: LossReason::UnsupportedSemantic,
            detail: "Interactions previous_interaction_id does not include conversation history"
                .into(),
        });
    }
    if object.contains_key("store") {
        losses.push(loss(
            "store",
            "store",
            LossReason::UnmappedField,
            "Interactions store has no IR equivalent",
        ));
    }
    if let Some(format) = object.get("response_format") {
        if !format.is_object() && !format.is_array() {
            return Err(Error::new(
                "interactions: response_format must be an object or an array",
            ));
        }
        if format.is_array() || format.get("type").and_then(Value::as_str) != Some("text") {
            losses.push(loss(
                "response_format",
                "type",
                LossReason::UnsupportedSemantic,
                "Interactions response format has no supported IR representation",
            ));
        } else if format.get("mime_type").and_then(Value::as_str) == Some("application/json") {
            audit_unknown(
                format,
                &["type", "mime_type", "schema"],
                "response_format",
                &mut losses,
            );
            result["params"]["response_format"] = if let Some(schema) = format.get("schema") {
                if !schema.is_object() {
                    return Err(Error::new(
                        "interactions: response_format schema must be an object",
                    ));
                }
                json!({"type":"json_schema","schema":schema})
            } else {
                json!({"type":"json_object"})
            };
        } else if matches!(
            format.get("mime_type").and_then(Value::as_str),
            None | Some("text/plain")
        ) {
            audit_unknown(
                format,
                &["type", "mime_type", "schema"],
                "response_format",
                &mut losses,
            );
            result["params"]["response_format"] = json!({"type":"text"});
        } else {
            losses.push(loss(
                "response_format.mime_type",
                "mime_type",
                LossReason::UnmappedValue,
                "Interactions response MIME type has no IR equivalent",
            ));
        }
    }
    for key in object.keys() {
        if !matches!(
            key.as_str(),
            "model"
                | "input"
                | "system_instruction"
                | "generation_config"
                | "tools"
                | "previous_interaction_id"
                | "store"
                | "response_format"
        ) {
            losses.push(loss(
                key,
                key,
                LossReason::UnmappedField,
                &format!("Interactions {key} has no IR equivalent"),
            ));
        }
    }
    let mut request: Request = serde_json::from_value(result)?;
    // Preserve each function tool's parameters source text for JSON-text
    // callers (spec/01 §3.7.1). The sidecar is in-memory only.
    if let Some(tools) = request.tools.as_mut() {
        let sources = tool_parameter_sources(raw, &function_tool_indexes)?;
        if sources.len() != tools.len() {
            return Err(Error::new(
                "interactions: tool parameter sources do not match the decoded tools",
            ));
        }
        for (tool, source) in tools.iter_mut().zip(sources) {
            tool.input_schema_raw = Some(source);
        }
    }
    // Preserve the response_format schema source text for JSON-text callers
    // (spec/01 §3.7.1). The sidecar is in-memory only.
    if let Some(ResponseFormat::JsonSchema { schema_raw, .. }) = request
        .params
        .as_mut()
        .and_then(|p| p.response_format.as_mut())
    {
        *schema_raw = oxa_ir::raw_json_at(raw, &["response_format", "schema"])
            .map_err(|e| Error::new(e.to_string()))?
            .map(str::to_owned);
    }
    crate::decode::order_json_losses(raw, &mut losses)?;
    Ok((request, losses))
}

/// The `parameters` source text of the function tools the decoder kept, addressed
/// by their wire index so a dropped tool cannot shift the binding (spec/01 §3.7.1).
fn tool_parameter_sources(raw: &str, indexes: &[usize]) -> Result<Vec<String>, Error> {
    if indexes.is_empty() {
        return Ok(Vec::new());
    }
    let mismatch = "interactions: tool parameter sources do not match the decoded tools";
    let Some(tools) =
        oxa_ir::raw_json_at(raw, &["tools"]).map_err(|e| Error::new(e.to_string()))?
    else {
        return Err(Error::new(mismatch));
    };
    let items: Vec<&RawValue> = serde_json::from_str(tools)?;
    let mut sources = Vec::with_capacity(indexes.len());
    for index in indexes {
        let item = items.get(*index).ok_or_else(|| Error::new(mismatch))?;
        let parameters =
            oxa_ir::raw_json_at_wire(item.get(), &[oxa_ir::WirePath::key("parameters")])
                .map_err(|e| Error::new(e.to_string()))?
                .ok_or_else(|| Error::new(mismatch))?;
        sources.push(parameters.to_owned());
    }
    Ok(sources)
}

fn citation_loss_at(path: &str) -> Loss {
    loss(
        path,
        "citations",
        LossReason::UnsupportedSemantic,
        "Interactions has no text citation representation",
    )
}

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path: path.into(),
        field: field.into(),
        reason,
        detail: detail.into(),
    }
}

pub(super) fn audit_unknown(value: &Value, known: &[&str], path: &str, losses: &mut Vec<Loss>) {
    if let Some(map) = value.as_object() {
        for key in map.keys() {
            if !known.contains(&key.as_str()) {
                let target = if path.is_empty() {
                    key.clone()
                } else {
                    format!("{path}.{key}")
                };
                losses.push(loss(
                    &target,
                    key,
                    LossReason::UnmappedField,
                    &format!("Interactions {key} has no IR equivalent"),
                ));
            }
        }
    }
}

fn validate_optional_string_field(
    block: &Value,
    field: &str,
    path: &str,
    valid: fn(&str) -> bool,
) -> Result<(), Error> {
    match block.get(field) {
        None | Some(Value::Null) => Ok(()),
        Some(Value::String(value)) if valid(value) => Ok(()),
        Some(Value::String(value)) => Err(Error::new(format!(
            "interactions: {path}.{field} {value:?} is not supported"
        ))),
        Some(_) => Err(Error::new(format!(
            "interactions: {path}.{field} must be a string"
        ))),
    }
}

fn validate_block_standard_fields(block: &Value, path: &str) -> Result<(), Error> {
    match block.get("type").and_then(Value::as_str).unwrap_or("") {
        "text" | "refusal" => {
            validate_optional_string_field(block, "phase", path, oxa_ir::valid_message_phase)?
        }
        "thinking" => {
            validate_optional_string_field(block, "kind", path, oxa_ir::valid_thinking_kind)?
        }
        "tool_result" => {
            if let Some(content) = block.get("content") {
                let items = content.as_array().ok_or_else(|| {
                    Error::new(format!("interactions: {path}.content must be an array"))
                })?;
                for (index, child) in items.iter().enumerate() {
                    validate_block_standard_fields(child, &format!("{path}.content[{index}]"))?;
                }
            }
        }
        "custom_tool_result" => {
            if let Some(Value::Array(items)) = block.get("output") {
                for (index, child) in items.iter().enumerate() {
                    validate_block_standard_fields(child, &format!("{path}.output[{index}]"))?;
                }
            }
        }
        _ => {}
    }
    Ok(())
}

pub fn decode_response_json(raw: &str, config: &Config) -> Result<(Response, Vec<Loss>), Error> {
    let (response, _, losses) = decode_response_json_impl(raw, config, false)?;
    Ok((response, losses))
}

/// [`decode_response_json`] plus the non-document `interactions` bindings of
/// every signed thought block at its final IR position (spec/01 §3.10). The
/// IR response and losses are unchanged.
pub fn decode_response_json_with_signature_bindings(
    raw: &str,
    config: &Config,
) -> Result<(Response, Vec<oxa_ir::SignatureBinding>, Vec<Loss>), Error> {
    let (response, losses) = decode_response_json(raw, config)?;
    let bindings =
        oxa_ir::response_signature_bindings(&response, oxa_ir::SignatureOrigin::Interactions);
    Ok((response, bindings, losses))
}

/// Explicit decode entry returning the non-document terminal companion
/// (spec/22 N-IX-13 extension).
pub fn decode_response_json_with_terminal(
    raw: &str,
    config: &Config,
) -> Result<(Response, Option<Terminal>, Vec<Loss>), Error> {
    decode_response_json_impl(raw, config, true)
}

fn decode_response_json_impl(
    raw: &str,
    config: &Config,
    with_terminal: bool,
) -> Result<(Response, Option<Terminal>, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let wire: Value = serde_json::from_str(raw)?;
    let object = wire
        .as_object()
        .ok_or_else(|| Error::new("interactions: response must be an object"))?;
    let id = object
        .get("id")
        .and_then(Value::as_str)
        .filter(|value| !value.is_empty())
        .ok_or_else(|| Error::new("interactions: response id is required"))?;
    let model = object
        .get("model")
        .and_then(Value::as_str)
        .filter(|value| !value.is_empty())
        .ok_or_else(|| Error::new("interactions: response model is required"))?;
    let mut losses = Vec::new();
    let mut content = Vec::new();
    let mut calls = 0;
    let raw_arguments = raw_step_arguments(raw, "steps")?;
    if let Some(steps) = object.get("steps") {
        let steps = steps
            .as_array()
            .ok_or_else(|| Error::new("interactions: steps must be an array"))?;
        for (index, step) in steps.iter().enumerate() {
            let path = format!("steps[{index}]");
            let kind = step
                .get("type")
                .and_then(Value::as_str)
                .ok_or_else(|| Error::new(format!("interactions: {path} step type is required")))?;
            match kind {
                "user_input" | "function_result" => {
                    return Err(Error::new(format!(
                        "interactions: {path} {kind} is not response content"
                    )));
                }
                "model_output" => {
                    let blocks = decode_content_list(
                        step.get("content"),
                        &format!("{path}.content"),
                        &mut losses,
                        true,
                        false,
                        false,
                    )?;
                    audit_unknown(step, &["type", "content"], &path, &mut losses);
                    content.extend(blocks);
                }
                "thought" => content.push(decode_thought(step, &path, &mut losses)?),
                "function_call" => {
                    for field in ["id", "name"] {
                        if !step
                            .get(field)
                            .and_then(Value::as_str)
                            .is_some_and(|s| !s.is_empty())
                        {
                            return Err(Error::new(format!(
                                "interactions: {path} function_call requires non-empty {field}"
                            )));
                        }
                    }
                    calls += 1;
                    let arguments = raw_arguments
                        .get(index)
                        .and_then(Option::as_ref)
                        .ok_or_else(|| {
                            Error::new("interactions: function_call arguments are required")
                        })?;
                    if !step.get("arguments").is_some_and(Value::is_object) {
                        return Err(Error::new(
                            "interactions: function_call arguments must be an object",
                        ));
                    }
                    content.push(json!({"type":"tool_use","id":step["id"],"name":step["name"],"input":arguments}));
                }
                other => losses.push(loss(
                    &path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    if is_server_step(other) {
                        "Interactions server tool step has no IR equivalent"
                    } else {
                        "Interactions step has no supported IR representation"
                    },
                )),
            }
        }
    }
    let status = object
        .get("status")
        .and_then(Value::as_str)
        .filter(|status| !status.is_empty())
        .ok_or_else(|| Error::new("interactions: response status is required"))?;
    let stop = match status {
        "completed" if calls > 0 => {
            return Err(Error::new(
                "interactions: completed response contains a function call",
            ));
        }
        "completed" => "end_turn",
        "requires_action" if calls == 0 => {
            return Err(Error::new(
                "interactions: requires_action response has no function call",
            ));
        }
        "requires_action" => "tool_use",
        "in_progress" | "queued" => {
            return Err(Error::new(format!(
                "interactions: status {status} is not a completed response"
            )));
        }
        other => {
            losses.push(loss(
                "status",
                "status",
                LossReason::UnmappedValue,
                &format!("unmapped interaction status {other}"),
            ));
            "other"
        }
    };
    let mut usage = oxa_ir::Usage::default();
    if let Some(usage_value) = object.get("usage") {
        let fields = usage_value
            .as_object()
            .ok_or_else(|| Error::new("interactions: usage must be an object"))?;
        for (key, value) in fields {
            match key.as_str() {
                "total_input_tokens" | "total_output_tokens" => {
                    let count = value.as_i64().ok_or_else(|| {
                        Error::new(format!("interactions: usage {key} must be an integer"))
                    })?;
                    if key == "total_input_tokens" {
                        usage.input_tokens = count;
                    } else {
                        usage.output_tokens = count;
                    }
                }
                "total_thought_tokens" => losses.push(loss(
                    "usage.total_thought_tokens",
                    "total_thought_tokens",
                    LossReason::UnmappedField,
                    "Interactions total_thought_tokens has no confirmed IR equivalent",
                )),
                other => losses.push(loss(
                    &format!("usage.{other}"),
                    other,
                    LossReason::UnmappedField,
                    &format!("Interactions usage field {other} has no IR equivalent"),
                )),
            }
        }
    }
    for key in object.keys() {
        if matches!(
            key.as_str(),
            "id" | "model"
                | "status"
                | "steps"
                | "usage"
                | "output_text"
                | "output_image"
                | "output_audio"
                | "output_video"
        ) {
            continue;
        }
        losses.push(loss(
            key,
            key,
            LossReason::UnmappedField,
            &format!("Interactions {key} has no IR equivalent"),
        ));
    }
    oxa_ir::validate_usage(&usage).map_err(|error| Error::new(format!("interactions: {error}")))?;
    let response = serde_json::from_value(json!({
        "id": id,
        "model": config.map_model(model),
        "content": content,
        "stop_reason": stop,
        "usage": usage,
    }))?;
    crate::decode::order_json_losses(raw, &mut losses)?;
    let terminal = if with_terminal {
        validate_usage(&usage).map_err(|error| Error::new(error.to_string()))?;
        decode_terminal_status(status)
    } else {
        None
    };
    Ok((response, terminal, losses))
}

pub(crate) fn decode_terminal_status(status: &str) -> Option<Terminal> {
    let category = match status {
        "completed" => TerminalCategory::Completed,
        "requires_action" => TerminalCategory::RequiresAction,
        "failed" => TerminalCategory::Failed,
        "cancelled" => TerminalCategory::Cancelled,
        "budget_exceeded" => TerminalCategory::BudgetExceeded,
        "incomplete" => TerminalCategory::Incomplete,
        _ => return None,
    };
    Some(Terminal {
        category,
        native: Some(status.to_string()),
    })
}

/// [`encode_request_json`] with strict schema handling (spec/24 N-SC-2).
/// Interactions needs no response format name. A refusal returns no document.
/// Tool parameters keep their verified source bytes (N-SC-13); the response
/// format schema already splices through the default JSON encode.
pub fn encode_request_json_strict_schema(
    request: &Request,
    config: &Config,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    encode_request_json(request, config)?;
    let (planned, refusal_losses) = strict_planned_request(request)?;
    let Some(planned) = planned else {
        return Ok((None, refusal_losses));
    };
    let (wire, losses) = encode_request_json(&planned, config)?;
    let wire = splice_interactions_schema_text(&planned, wire)?;
    Ok((Some(wire), losses))
}

/// [`encode_request_json_strict_schema`] under checked signature replay
/// (spec/01 §3.10). The gate participates on both the structural probe and
/// the planned encode; schema handling is unchanged.
pub fn encode_request_json_strict_schema_with_signatures(
    request: &Request,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    oxa_ir::encode_strict_request_with_signatures(
        request,
        options,
        oxa_ir::SignatureTarget {
            origin: oxa_ir::SignatureOrigin::Interactions,
            name: "interactions",
        },
        |planned| {
            oxa_ir::plan_strict_request(
                planned,
                oxa_ir::SCHEMA_TARGET_JSON_SCHEMA,
                &oxa_ir::StrictOptions::default(),
            )
            .map_err(|err| Error::new(format!("interactions: {err}")))
        },
        |gate| encode_request_json_impl(request, gate, config).map(|_| ()),
        |planned, _plan, gate| {
            let (wire, losses) = encode_request_json_impl(planned, gate, config)?;
            let wire = splice_interactions_schema_text(planned, wire)?;
            Ok((wire, losses))
        },
        |err| Error::new(err.to_string()),
    )
}

/// The planned request the strict entry splices verified schema text against.
/// A refused plan (`None`) carries only its refusal losses (spec/24 N-SC-2).
fn strict_planned_request(request: &Request) -> Result<(Option<Request>, Vec<Loss>), Error> {
    let plan = oxa_ir::plan_strict_request(
        request,
        oxa_ir::SCHEMA_TARGET_JSON_SCHEMA,
        &oxa_ir::StrictOptions::default(),
    )
    .map_err(|err| Error::new(format!("interactions: {err}")))?;
    if plan.request.is_none() {
        return Ok((None, plan.losses));
    }
    Ok((plan.request, Vec::new()))
}

/// Writes each planned tool schema's verified source text back into the
/// rendered document (N-SC-13).
fn splice_interactions_schema_text(planned: &Request, wire: String) -> Result<String, Error> {
    let mut splices = Vec::new();
    let name_steps = [oxa_ir::WirePath::key("name")];
    let schema_steps = [oxa_ir::WirePath::key("parameters")];
    for tool in planned.tools.iter().flatten() {
        let Some(schema) = &tool.input_schema else {
            continue;
        };
        splices.push(oxa_ir::ToolSchemaSplice {
            name: &tool.name,
            schema,
            raw: tool.input_schema_raw.as_deref(),
            schema_steps: &schema_steps,
        });
    }
    oxa_ir::splice_named_tool_schemas(wire, &name_steps, &splices)
        .map_err(|error| Error::new(format!("interactions: {error}")))
}

pub fn encode_request_json(
    request: &Request,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    encode_request_json_impl(request, None, config)
}

/// [`encode_request_json`] under checked signature replay (spec/01 §3.10).
/// Only signed `thinking` hosts are gated; a rejected signature-only thought
/// disappears with its loss instead of failing structurally.
pub fn encode_request_json_with_signatures(
    request: &Request,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    let gate = options
        .request_gate(
            request,
            oxa_ir::SignatureOrigin::Interactions,
            "interactions",
        )
        .map_err(|err| Error::new(err.to_string()))?;
    encode_request_json_impl(request, gate.as_ref(), config)
}

fn encode_request_json_impl(
    request: &Request,
    signature_gate: Option<&oxa_ir::SignatureGate>,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    if oxa_ir::has_running_tool_results(request) {
        return Err(Error::new(
            "interactions: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)",
        ));
    }
    oxa_ir::validate_tool_availability(request).map_err(|err| Error::new(err.to_string()))?;
    // The wire carries a placeholder where a response format schema would be;
    // a verified source text is spliced back below. The schema value's own
    // depth stays the default encoder's business.
    let splices_source = matches!(
        request
            .params
            .as_ref()
            .and_then(|p| p.response_format.as_ref()),
        Some(ResponseFormat::JsonSchema {
            schema_raw: Some(_),
            ..
        })
    );
    let mut value = serde_json::to_value(request)?;
    if splices_source
        && let Some(format) = value
            .get_mut("params")
            .and_then(|params| params.get_mut("response_format"))
            .and_then(|format| format.as_object_mut())
            .filter(|format| format.get("type").and_then(Value::as_str) == Some("json_schema"))
    {
        format.insert("schema".into(), Value::Object(Default::default()));
    }
    let mut losses = Vec::new();
    if value
        .get("metadata")
        .and_then(Value::as_object)
        .is_some_and(|m| !m.is_empty())
    {
        losses.push(loss(
            "metadata",
            "metadata",
            LossReason::UnmappedField,
            "Interactions has no metadata field",
        ));
    }
    for (index, _item) in request.compaction_items.iter().enumerate() {
        losses.push(loss(
            &format!("compaction_items[{index}]"),
            "type",
            LossReason::UnsupportedSemantic,
            oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
        ));
    }
    let mut out = json!({"model": config.map_model(request.model.as_str())});
    if let Some(system) = value.get("system").and_then(Value::as_array) {
        let mut parts = Vec::new();
        for (index, block) in system.iter().enumerate() {
            native_annotation_losses(
                block.get("native").and_then(Value::as_array),
                format!("system[{index}].native"),
                &mut losses,
            );
            if block.get("role").and_then(Value::as_str) == Some("developer") {
                losses.push(loss(
                    &format!("system[{index}]"),
                    "role",
                    LossReason::Degraded,
                    "Interactions has no developer system tier",
                ));
            }
            parts.push(
                block
                    .get("text")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
            );
        }
        if !parts.is_empty() {
            out["system_instruction"] = json!(parts.join("\n\n"));
        }
    }
    let mut raw_arguments = Vec::new();
    let steps = request_steps(
        value
            .get("messages")
            .and_then(Value::as_array)
            .unwrap_or(&Vec::new()),
        value
            .get("tool_change_groups")
            .and_then(Value::as_array)
            .unwrap_or(&Vec::new()),
        &mut losses,
        &mut raw_arguments,
        signature_gate,
        config.input_audio,
    )?;
    if steps.is_empty() {
        return Err(Error::new("interactions: request has no encodable input"));
    }
    if steps[0].get("type").and_then(Value::as_str) != Some("user_input") {
        return Err(Error::new(
            "interactions: request must begin with a user message (INV-2)",
        ));
    }
    out["input"] = Value::Array(steps);
    if let Some(tools) = value.get("tools").and_then(Value::as_array) {
        let encoded = encode_tools(tools, &mut losses)?;
        if !encoded.is_empty() {
            out["tools"] = Value::Array(encoded);
        }
    }
    let mut generation = serde_json::Map::new();
    if let Some(params) = value.get("params") {
        for (source, target) in [
            ("temperature", "temperature"),
            ("top_p", "top_p"),
            ("max_tokens", "max_output_tokens"),
            ("stop_sequences", "stop_sequences"),
        ] {
            if let Some(item) = params.get(source) {
                generation.insert(target.into(), item.clone());
            }
        }
        for (present, path, field, detail) in [
            (
                params.get("reasoning_effort").is_some(),
                "params.reasoning_effort",
                "reasoning_effort",
                "Interactions has no reasoning_effort field",
            ),
            (
                params.get("verbosity").is_some(),
                "params.verbosity",
                "verbosity",
                "Interactions has no verbosity field",
            ),
            (
                params.get("logprobs").is_some(),
                "params.logprobs",
                "logprobs",
                "Interactions has no logprobs field",
            ),
            (
                params.get("top_logprobs").is_some(),
                "params.top_logprobs",
                "top_logprobs",
                "Interactions has no top_logprobs field",
            ),
        ] {
            if present {
                losses.push(loss(path, field, LossReason::UnmappedField, detail));
            }
        }
        if let Some(format) = params.get("response_format") {
            if format
                .get("name")
                .and_then(Value::as_str)
                .is_some_and(|v| !v.is_empty())
            {
                losses.push(loss(
                    "params.response_format.name",
                    "name",
                    LossReason::UnmappedField,
                    "Interactions response format has no name field",
                ));
            }
            if format
                .get("description")
                .and_then(Value::as_str)
                .is_some_and(|v| !v.is_empty())
            {
                losses.push(loss(
                    "params.response_format.description",
                    "description",
                    LossReason::UnmappedField,
                    "Interactions response format has no description field",
                ));
            }
            if format.get("strict").is_some_and(|value| !value.is_null()) {
                losses.push(loss(
                    "params.response_format.strict",
                    "strict",
                    LossReason::UnmappedField,
                    "Interactions has no strict field",
                ));
            }
            out["response_format"] = encode_response_format(format)?;
        }
    }
    if let Some(choice) = value
        .get("tool_choice")
        .and_then(|choice| choice.get("mode"))
        .and_then(Value::as_str)
    {
        if matches!(choice, "auto" | "any" | "none") {
            generation.insert("tool_choice".into(), json!(choice));
        } else {
            losses.push(loss(
                "tool_choice",
                "tool_choice",
                LossReason::UnmappedField,
                "Interactions has no equivalent tool choice",
            ));
        }
    }
    if value
        .get("tool_choice")
        .and_then(|choice| choice.get("disable_parallel"))
        .is_some()
    {
        losses.push(loss(
            "tool_choice",
            "disable_parallel",
            LossReason::UnmappedField,
            "Interactions has no parallel tool control",
        ));
    }
    if !generation.is_empty() {
        out["generation_config"] = Value::Object(generation);
    }
    if let Some(native) = value.get("native").and_then(Value::as_array) {
        for (index, annotation) in native.iter().enumerate() {
            if annotation.get("source").and_then(Value::as_str) == Some("google")
                && annotation.get("kind").and_then(Value::as_str) == Some("previous_interaction_id")
            {
                let previous =
                    annotation
                        .get("value")
                        .and_then(Value::as_str)
                        .ok_or_else(|| {
                            Error::new(
                                "interactions: previous_interaction_id annotation is invalid",
                            )
                        })?;
                let previous: String = serde_json::from_str(previous)?;
                if previous.is_empty() {
                    return Err(Error::new(
                        "interactions: previous_interaction_id annotation is invalid",
                    ));
                }
                out["previous_interaction_id"] = json!(previous);
                continue;
            }
            if value
                .get("tool_choice")
                .and_then(|choice| choice.get("disable_parallel"))
                .is_some()
                && annotation.get("source").and_then(Value::as_str) == Some("anthropic")
                && annotation.get("kind").and_then(Value::as_str)
                    == Some("disable_parallel_tool_use")
            {
                continue;
            }
            if let Some(omission) = annotation.get("omission") {
                losses.push(loss(
                    &format!("native[{index}]"),
                    omission
                        .get("field")
                        .and_then(Value::as_str)
                        .unwrap_or("native"),
                    match omission.get("reason").and_then(Value::as_str).unwrap_or("") {
                        "unmapped-field" => LossReason::UnmappedField,
                        "unmapped-value" => LossReason::UnmappedValue,
                        "degraded" => LossReason::Degraded,
                        _ => LossReason::UnsupportedSemantic,
                    },
                    omission.get("detail").and_then(Value::as_str).unwrap_or(""),
                ));
            } else {
                let kind = annotation
                    .get("kind")
                    .and_then(Value::as_str)
                    .unwrap_or("native");
                losses.push(loss(
                    &format!("native[{index}]"),
                    kind,
                    LossReason::UnsupportedSemantic,
                    &format!("Interactions has no destination for native annotation {kind}"),
                ));
            }
        }
    }
    let text = serialize_steps_with_raw_arguments(out, "input", &raw_arguments)?;
    // Restore the response_format schema source text for JSON-text callers
    // (spec/01 §3.7.1). The sidecar is in-memory only; without it the wire
    // already carries the value's own serialization.
    if let Some(ResponseFormat::JsonSchema {
        schema,
        schema_raw: Some(raw),
        ..
    }) = request
        .params
        .as_ref()
        .and_then(|p| p.response_format.as_ref())
    {
        let text = oxa_ir::insert_schema_raw_wire(
            text,
            &[
                oxa_ir::WirePath::key("response_format"),
                oxa_ir::WirePath::key("schema"),
            ],
            &Value::Object(schema.clone()),
            Some(raw),
        )
        .map_err(|e| Error::new(e.to_string()))?;
        return Ok((text, losses));
    }
    Ok((text, losses))
}

pub fn encode_response_json(
    response: &Response,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    encode_response_json_with_status(response, None, config)
}

/// Explicit encode entry reading the non-document terminal companion
/// (spec/22 N-IX-13 extension). A refused category returns no document and
/// one response.status loss; the default encoder never reads a companion.
pub fn encode_response_json_with_terminal(
    response: &Response,
    terminal: &Terminal,
    config: &Config,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    validate_terminal(terminal, response.stop_reason)
        .map_err(|error| Error::new(error.to_string()))?;
    validate_usage(&response.usage).map_err(|error| Error::new(error.to_string()))?;
    match terminal.category {
        TerminalCategory::Completed => {
            encode_response_json(response, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::RequiresAction => {
            let calls = classify_tool_calls(&response.content);
            if !calls.any {
                return Err(Error::new(
                    "interactions: requires_action terminal has no tool call block",
                ));
            }
            if !calls.function {
                return Ok((None, vec![terminal_not_encodable_loss(terminal)]));
            }
            encode_response_json(response, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::Failed
        | TerminalCategory::Cancelled
        | TerminalCategory::Incomplete
        | TerminalCategory::BudgetExceeded => {
            let mut planned = response.clone();
            planned.stop_reason = if classify_tool_calls(&response.content).function {
                oxa_ir::StopReason::ToolUse
            } else {
                oxa_ir::StopReason::EndTurn
            };
            let status = if terminal.category == TerminalCategory::BudgetExceeded {
                "incomplete"
            } else {
                terminal.category.as_str()
            };
            let (wire, losses) = encode_response_json_with_status(&planned, Some(status), config)?;
            Ok((Some(wire), losses))
        }
        TerminalCategory::Refusal => Ok((None, vec![terminal_not_encodable_loss(terminal)])),
    }
}

fn encode_response_json_with_status(
    response: &Response,
    status_override: Option<&str>,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    if !matches!(
        response.stop_reason,
        oxa_ir::StopReason::EndTurn | oxa_ir::StopReason::ToolUse
    ) {
        return Err(Error::new(format!(
            "interactions: stop reason {} cannot be encoded",
            serde_json::to_value(response.stop_reason)?
        )));
    }
    oxa_ir::validate_usage(&response.usage)
        .map_err(|error| Error::new(format!("interactions: {error}")))?;
    let value = serde_json::to_value(response)?;
    let status =
        status_override.unwrap_or(if response.stop_reason == oxa_ir::StopReason::ToolUse {
            "requires_action"
        } else {
            "completed"
        });
    let mut losses = Vec::new();
    let mut raw_arguments = Vec::new();
    let steps = response_steps(
        value
            .get("content")
            .and_then(Value::as_array)
            .unwrap_or(&Vec::new()),
        &mut losses,
        &mut raw_arguments,
    )?;
    let calls = steps
        .iter()
        .filter(|step| step.get("type").and_then(Value::as_str) == Some("function_call"))
        .count();
    if response.stop_reason == oxa_ir::StopReason::ToolUse && calls == 0 {
        return Err(Error::new(
            "interactions: tool_use response has no retained function call",
        ));
    }
    if response.stop_reason == oxa_ir::StopReason::EndTurn && calls > 0 {
        return Err(Error::new(
            "interactions: end_turn response contains a function call",
        ));
    }
    losses.extend(usage_losses(&response.usage));
    if response.resumption.is_some() {
        losses.push(loss(
            "stop_details.resumption",
            "resumption",
            LossReason::UnsupportedSemantic,
            oxa_ir::RESUMPTION_LOSS_DETAIL,
        ));
    }
    let out = json!({"id":value["id"],"model": config.map_model(response.model.as_str()),"status":status,"steps":steps,"usage":{"total_input_tokens":value["usage"]["input_tokens"],"total_output_tokens":value["usage"]["output_tokens"]}});
    Ok((
        serialize_steps_with_raw_arguments(out, "steps", &raw_arguments)?,
        losses,
    ))
}

/// Usage details the Interactions wire envelope cannot carry, shared by the
/// non-streaming response encoder and the streaming encoder.
pub(crate) fn usage_losses(usage: &Usage) -> Vec<Loss> {
    let mut losses = Vec::new();
    if usage.output_tokens_details.is_some() {
        losses.push(loss(
            "usage.reasoning_tokens",
            "reasoning_tokens",
            LossReason::UnmappedField,
            "Interactions reasoning token detail has no confirmed wire field",
        ));
    }
    if usage.cache_read_input_tokens.is_some() {
        losses.push(loss(
            "usage.cache_read_input_tokens",
            "cache_read_input_tokens",
            LossReason::UnmappedField,
            "Interactions has no cache read token field",
        ));
    }
    if usage.cache_creation_input_tokens.is_some() {
        losses.push(loss(
            "usage.cache_creation_input_tokens",
            "cache_creation_input_tokens",
            LossReason::UnmappedField,
            "Interactions has no cache creation token field",
        ));
    }
    if usage.input_tokens_details.is_some() {
        losses.push(loss(
            "usage.cached_tokens",
            "cached_tokens",
            LossReason::UnmappedField,
            "Interactions has no cached token detail field",
        ));
    }
    losses.extend(oxa_ir::cache_write_usage_omissions(usage));
    losses
}

fn request_steps(
    messages: &[Value],
    groups: &[Value],
    losses: &mut Vec<Loss>,
    raw_arguments: &mut Vec<String>,
    signature_gate: Option<&oxa_ir::SignatureGate>,
    input_audio: bool,
) -> Result<Vec<Value>, Error> {
    let mut steps = Vec::new();
    let group_steps = tool_change_steps(messages, groups, losses)?;
    for (i, message) in messages.iter().enumerate() {
        let role = message.get("role").and_then(Value::as_str).unwrap_or("");
        if role == "user"
            && let Some(pending) = group_steps.get(&i)
        {
            steps.extend(pending.iter().cloned());
        }
        let mut content = Vec::new();
        for (j, block) in message
            .get("content")
            .and_then(Value::as_array)
            .unwrap_or(&Vec::new())
            .iter()
            .enumerate()
        {
            let path = format!("messages[{i}].content[{j}]");
            validate_block_standard_fields(block, &path)?;
            match block.get("type").and_then(Value::as_str) {
                Some("tool_result") => {
                    if !content.is_empty() {
                        steps.push(json!({"type":"user_input","content":content}));
                        content = Vec::new();
                    }
                    steps.push(function_result(block, &path, losses, input_audio)?);
                }
                Some("audio") if role == "user" && input_audio => {
                    let source = block.get("source");
                    let inline = source
                        .filter(|source| {
                            source.get("type").and_then(Value::as_str) == Some("inline")
                        })
                        .and_then(|source| {
                            let media = source.get("media_type").and_then(Value::as_str)?;
                            let data = source.get("data").and_then(Value::as_str)?;
                            (is_audio_mime(media) && !data.is_empty()).then_some((media, data))
                        });
                    if let Some((media, data)) = inline {
                        // The typed view is needed only to audit native
                        // annotations, and building it copies the payload, so
                        // pay that cost only when annotations exist. An
                        // invalid IR shape is a structural error instead of a
                        // silently skipped audit.
                        let has_native = match block.get("native") {
                            None => false,
                            Some(Value::Array(native)) => !native.is_empty(),
                            Some(_) => {
                                return Err(Error::new(format!(
                                    "interactions: {path}: invalid audio block: native must be an array"
                                )));
                            }
                        };
                        if has_native {
                            let typed = oxa_ir::Block::deserialize(block).map_err(|err| {
                                Error::new(format!(
                                    "interactions: {path}: invalid audio block: {err}"
                                ))
                            })?;
                            losses.extend(oxa_ir::audio_native_omission_losses(
                                &typed,
                                &path,
                                "interactions",
                            ));
                        }
                        content.push(json!({"type":"audio","mime_type":media,"data":data}));
                    } else {
                        losses.push(loss(
                            &path,
                            "type",
                            LossReason::UnsupportedSemantic,
                            AUDIO_UNSUPPORTED_DETAIL,
                        ));
                    }
                }
                Some("audio") if input_audio => {
                    losses.push(loss(
                        &path,
                        "type",
                        LossReason::UnsupportedSemantic,
                        AUDIO_UNSUPPORTED_DETAIL,
                    ));
                }
                Some("text") if role == "user" => {
                    native_annotation_losses(
                        block.get("native").and_then(Value::as_array),
                        format!("{path}.native"),
                        losses,
                    );
                    if block
                        .get("signature")
                        .and_then(Value::as_str)
                        .is_some_and(|v| !v.is_empty())
                    {
                        losses.push(loss(
                            &path,
                            "signature",
                            LossReason::UnmappedField,
                            "Interactions text content has no signature field",
                        ));
                    }
                    losses.extend(oxa_ir::phase_omissions(
                        &format!("{path}.phase"),
                        block.get("phase").and_then(Value::as_str),
                    ));
                    if block
                        .get("citations")
                        .and_then(Value::as_array)
                        .is_some_and(|v| !v.is_empty())
                    {
                        losses.push(citation_loss_at(&path));
                    }
                    content.push(json!({"type":"text","text":block["text"]}))
                }
                Some("image") if role == "user" => {
                    let url = block.get("url").and_then(Value::as_str).unwrap_or("");
                    let data = block.get("data").and_then(Value::as_str).unwrap_or("");
                    let media = block
                        .get("media_type")
                        .and_then(Value::as_str)
                        .unwrap_or("");
                    if !url.is_empty() || data.is_empty() || media.is_empty() {
                        losses.push(loss(
                            &path,
                            "type",
                            LossReason::UnsupportedSemantic,
                            "Interactions image has no supported representation",
                        ));
                    } else {
                        native_annotation_losses(
                            block.get("native").and_then(Value::as_array),
                            format!("{path}.native"),
                            losses,
                        );
                        content.push(json!({"type":"image","mime_type":media,"data":data}));
                    }
                }
                Some("document") if role == "user" => {
                    let url = block.get("url").and_then(Value::as_str).unwrap_or("");
                    let file_id = block.get("file_id").and_then(Value::as_str).unwrap_or("");
                    let data = block.get("data").and_then(Value::as_str).unwrap_or("");
                    let media = block
                        .get("media_type")
                        .and_then(Value::as_str)
                        .unwrap_or("");
                    if !url.is_empty()
                        || !file_id.is_empty()
                        || media != "application/pdf"
                        || data.is_empty()
                    {
                        losses.push(loss(
                            &path,
                            "type",
                            LossReason::UnsupportedSemantic,
                            "Interactions document has no supported representation",
                        ));
                    } else {
                        native_annotation_losses(
                            block.get("native").and_then(Value::as_array),
                            format!("{path}.native"),
                            losses,
                        );
                        content.push(json!({"type":"document","mime_type":media,"data":data}));
                    }
                }
                Some("text") => {
                    native_annotation_losses(
                        block.get("native").and_then(Value::as_array),
                        format!("{path}.native"),
                        losses,
                    );
                    if block
                        .get("signature")
                        .and_then(Value::as_str)
                        .is_some_and(|v| !v.is_empty())
                    {
                        losses.push(loss(
                            &path,
                            "signature",
                            LossReason::UnmappedField,
                            "Interactions model_output steps have no signature field",
                        ));
                    }
                    losses.extend(oxa_ir::phase_omissions(
                        &format!("{path}.phase"),
                        block.get("phase").and_then(Value::as_str),
                    ));
                    if block
                        .get("citations")
                        .and_then(Value::as_array)
                        .is_some_and(|v| !v.is_empty())
                    {
                        losses.push(citation_loss_at(&path));
                    }
                    if !content.is_empty() {
                        steps.push(json!({"type":"user_input","content":content}));
                        content = Vec::new();
                    }
                    steps.push(json!({"type":"model_output","content":[{"type":"text","text":block["text"]}]}));
                }
                Some("thinking") => {
                    losses.extend(oxa_ir::thinking_kind_omissions(
                        &format!("{path}.kind"),
                        block.get("kind").and_then(Value::as_str),
                    ));
                    if !content.is_empty() {
                        steps.push(json!({"type":"user_input","content":content}));
                        content = Vec::new();
                    }
                    let mut rejected = false;
                    let mut signature: Option<String> = block
                        .get("signature")
                        .and_then(Value::as_str)
                        .map(str::to_string);
                    if let Some(gate) = signature_gate {
                        let subject = oxa_ir::SignatureSubject {
                            block_type: "thinking",
                            signature: block.get("signature").and_then(Value::as_str),
                            call_id: "",
                            call_name: "",
                            call_input: "",
                        };
                        let (resolved, gate_loss) = gate.resolve_subject(
                            oxa_ir::request_signature_ref(i as i64, j as i64),
                            subject,
                            &path,
                        );
                        if let Some(gate_loss) = gate_loss {
                            losses.push(gate_loss);
                            rejected = true;
                        }
                        // The override is authoritative: an empty string
                        // keeps the rejected credential out of the step.
                        signature = Some(resolved);
                    }
                    // A rejected signature-only thought disappears with its
                    // loss; an unsigned signature-only thought stays a
                    // structural error (spec/01 §3.10).
                    let thinking = block.get("thinking").and_then(Value::as_str).unwrap_or("");
                    if !(rejected && thinking.is_empty()) {
                        native_annotation_losses(
                            block.get("native").and_then(Value::as_array),
                            format!("{path}.native"),
                            losses,
                        );
                        steps.push(thought_step(block, &path, signature.as_deref())?);
                    }
                }
                Some("tool_use") => {
                    native_annotation_losses(
                        block.get("native").and_then(Value::as_array),
                        format!("{path}.native"),
                        losses,
                    );
                    if block
                        .get("signature")
                        .and_then(Value::as_str)
                        .is_some_and(|v| !v.is_empty())
                    {
                        losses.push(loss(
                            &path,
                            "signature",
                            LossReason::UnmappedField,
                            "Interactions function_call steps have no signature field",
                        ));
                    }
                    push_function_call(&mut steps, raw_arguments, block, &path)?;
                }
                Some("compaction") => losses.push(loss(
                    &path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Anthropic compaction block cannot be represented on the target face",
                )),
                _ => losses.push(loss(
                    &path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions has no representation for this block",
                )),
            }
        }
        if !content.is_empty() {
            steps.push(json!({"type":"user_input","content":content}));
        }
    }
    if let Some(pending) = group_steps.get(&messages.len()) {
        steps.extend(pending.iter().cloned());
    }
    Ok(steps)
}

fn tool_change_steps(
    messages: &[Value],
    groups: &[Value],
    losses: &mut Vec<Loss>,
) -> Result<BTreeMap<usize, Vec<Value>>, Error> {
    let mut by_index: BTreeMap<usize, Vec<Value>> = BTreeMap::new();
    for (index, group) in groups.iter().enumerate() {
        let parts = group
            .get("parts")
            .and_then(Value::as_array)
            .ok_or_else(|| {
                Error::new(format!(
                    "interactions: tool_change_groups[{index}] parts must be an array"
                ))
            })?;
        let message_index = group
            .get("message_index")
            .and_then(Value::as_i64)
            .unwrap_or(-1);
        let content_index = group
            .get("content_index")
            .and_then(Value::as_i64)
            .unwrap_or(i64::MIN);
        let valid = content_index == -1
            && message_index > 0
            && (message_index as usize) <= messages.len()
            && (message_index as usize == messages.len()
                || messages[message_index as usize]
                    .get("role")
                    .and_then(Value::as_str)
                    == Some("user"));
        if parts.is_empty() {
            losses.push(loss(
                &format!("tool_change_groups[{index}]"),
                "tools",
                LossReason::UnsupportedSemantic,
                "empty positional tool group cannot be represented on the target face",
            ));
            continue;
        }
        if !valid {
            for (part_index, part) in parts.iter().enumerate() {
                let is_text = part.get("type").and_then(Value::as_str) == Some("text");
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
            continue;
        }
        let mut content: Vec<Value> = Vec::new();
        let mut removed_tools: Vec<Value> = Vec::new();
        let mut added_tools: Vec<Value> = Vec::new();
        for (part_index, part) in parts.iter().enumerate() {
            let part_path = format!("tool_change_groups[{index}].parts[{part_index}]");
            match part.get("type").and_then(Value::as_str) {
                Some("text") => {
                    native_annotation_losses(
                        part.get("native").and_then(Value::as_array),
                        format!("{part_path}.native"),
                        losses,
                    );
                    content.push(json!({
                        "type": "text",
                        "text": part.get("text").and_then(Value::as_str).unwrap_or("")
                    }));
                }
                Some("tool_change") => {
                    let change =
                        part.get("change")
                            .and_then(Value::as_object)
                            .ok_or_else(|| {
                                Error::new(format!("interactions: {part_path} is invalid"))
                            })?;
                    match change.get("op").and_then(Value::as_str) {
                        Some("add") => {
                            let tool = change.get("tool").filter(|tool| tool.is_object());
                            let function = tool.is_some_and(|tool| {
                                matches!(
                                    tool.get("type").and_then(Value::as_str),
                                    None | Some("") | Some("function")
                                )
                            });
                            if let (true, Some(tool)) = (function, tool) {
                                let name = tool
                                    .get("name")
                                    .and_then(Value::as_str)
                                    .filter(|name| !name.is_empty())
                                    .ok_or_else(|| {
                                        Error::new(format!(
                                            "interactions: {part_path}.change.tool requires a name"
                                        ))
                                    })?;
                                let schema = tool
                                    .get("input_schema")
                                    .filter(|schema| schema.is_object())
                                    .ok_or_else(|| {
                                        Error::new(format!(
                                            "interactions: {part_path}.change.tool parameters must be an object"
                                        ))
                                    })?;
                                if tool.get("strict").is_some_and(|value| !value.is_null()) {
                                    losses.push(loss(
                                        &format!("{part_path}.change.tool.strict"),
                                        "strict",
                                        LossReason::UnmappedField,
                                        "Interactions has no strict field",
                                    ));
                                }
                                change_member_losses(change, &part_path, losses);
                                let mut encoded = json!({
                                    "type": "function",
                                    "name": name,
                                    "parameters": schema
                                });
                                if let Some(description) = tool
                                    .get("description")
                                    .and_then(Value::as_str)
                                    .filter(|description| !description.is_empty())
                                {
                                    encoded["description"] = json!(description);
                                }
                                added_tools.push(encoded);
                            } else {
                                losses.push(loss(
                                    &part_path,
                                    "op",
                                    LossReason::UnsupportedSemantic,
                                    "positional tool availability change cannot be represented on the target face",
                                ));
                            }
                        }
                        Some("remove") => {
                            let reference = change.get("ref").and_then(Value::as_object);
                            let tool_reference = reference
                                .filter(|reference| {
                                    reference.get("type").and_then(Value::as_str)
                                        == Some("tool_reference")
                                })
                                .map(|reference| {
                                    reference
                                        .get("name")
                                        .and_then(Value::as_str)
                                        .filter(|name| !name.is_empty())
                                        .ok_or_else(|| {
                                            Error::new(format!(
                                                "interactions: {part_path}.change.ref requires a name"
                                            ))
                                        })
                                })
                                .transpose()?;
                            if let Some(name) = tool_reference {
                                change_member_losses(change, &part_path, losses);
                                removed_tools.push(json!({"type": "function", "name": name}));
                            } else {
                                losses.push(loss(
                                    &part_path,
                                    "op",
                                    LossReason::UnsupportedSemantic,
                                    "positional tool availability change cannot be represented on the target face",
                                ));
                            }
                        }
                        _ => {
                            return Err(Error::new(format!(
                                "interactions: {part_path}.change op is invalid"
                            )));
                        }
                    }
                }
                _ => {
                    return Err(Error::new(format!(
                        "interactions: {part_path} part type is invalid"
                    )));
                }
            }
        }
        if content.is_empty() && removed_tools.is_empty() && added_tools.is_empty() {
            continue;
        }
        let mut step = group
            .get("extra")
            .and_then(Value::as_object)
            .cloned()
            .unwrap_or_default();
        step.insert("type".into(), json!("system_input"));
        if !content.is_empty() {
            step.insert("content".into(), Value::Array(content));
        }
        if !removed_tools.is_empty() {
            step.insert("removed_tools".into(), Value::Array(removed_tools));
        }
        if !added_tools.is_empty() {
            step.insert("added_tools".into(), Value::Array(added_tools));
        }
        if let Some(id) = group
            .get("id")
            .and_then(Value::as_str)
            .filter(|id| !id.is_empty())
        {
            step.insert("id".into(), json!(id));
        }
        by_index
            .entry(message_index as usize)
            .or_default()
            .push(Value::Object(step));
    }
    Ok(by_index)
}

/// Reports each annotation the Interactions face cannot carry (N-IX-23).
fn native_annotation_losses(
    native: Option<&Vec<Value>>,
    base_path: String,
    losses: &mut Vec<Loss>,
) {
    for (k, annotation) in native.into_iter().flatten().enumerate() {
        losses.push(loss(
            &format!("{base_path}[{k}]"),
            annotation
                .get("kind")
                .and_then(Value::as_str)
                .unwrap_or("native"),
            LossReason::UnmappedField,
            "Interactions has no native annotation representation",
        ));
    }
}

/// Reports the native annotations and non-empty extension members a
/// representable tool change carries (N-IX-23). An unrepresentable part is one
/// unsupported-semantic unit and never reaches this helper.
fn change_member_losses(
    change: &serde_json::Map<String, Value>,
    part_path: &str,
    losses: &mut Vec<Loss>,
) {
    if let Some(tool) = change.get("tool").filter(|tool| tool.is_object()) {
        native_annotation_losses(
            tool.get("native").and_then(Value::as_array),
            format!("{part_path}.change.tool.native"),
            losses,
        );
    }
    if let Some(reference) = change.get("ref").and_then(Value::as_object)
        && reference
            .get("extra")
            .and_then(Value::as_object)
            .is_some_and(|extra| !extra.is_empty())
    {
        losses.push(loss(
            &format!("{part_path}.change.ref.extra"),
            "extra",
            LossReason::UnmappedField,
            "source-native tool change extension cannot be represented on the target face",
        ));
    }
    native_annotation_losses(
        change.get("native").and_then(Value::as_array),
        format!("{part_path}.change.native"),
        losses,
    );
    for (field, key) in [
        ("extra", "extra"),
        ("tool_extra", "tool_extra"),
        ("definition_extra", "definition_extra"),
    ] {
        if change
            .get(key)
            .and_then(Value::as_object)
            .is_some_and(|extra| !extra.is_empty())
        {
            losses.push(loss(
                &format!("{part_path}.change.{field}"),
                field,
                LossReason::UnmappedField,
                "source-native tool change extension cannot be represented on the target face",
            ));
        }
    }
}

fn response_steps(
    blocks: &[Value],
    losses: &mut Vec<Loss>,
    raw_arguments: &mut Vec<String>,
) -> Result<Vec<Value>, Error> {
    let mut steps = Vec::new();
    let mut content = Vec::new();
    for (index, block) in blocks.iter().enumerate() {
        let path = format!("content[{index}]");
        validate_block_standard_fields(block, &path)?;
        match block.get("type").and_then(Value::as_str) {
            Some("text") => {
                if block
                    .get("signature")
                    .and_then(Value::as_str)
                    .is_some_and(|v| !v.is_empty())
                {
                    losses.push(loss(
                        &path,
                        "signature",
                        LossReason::UnmappedField,
                        "Interactions model_output steps have no signature field",
                    ));
                }
                losses.extend(oxa_ir::phase_omissions(
                    &format!("{path}.phase"),
                    block.get("phase").and_then(Value::as_str),
                ));
                if block
                    .get("citations")
                    .and_then(Value::as_array)
                    .is_some_and(|v| !v.is_empty())
                {
                    losses.push(citation_loss_at(&path));
                }
                if block
                    .get("logprobs")
                    .and_then(Value::as_str)
                    .is_some_and(|v| !v.is_empty())
                {
                    losses.push(loss(
                        &path,
                        "logprobs",
                        LossReason::UnmappedField,
                        "Interactions has no logprobs field",
                    ));
                }
                content.push(json!({"type":"text","text":block["text"]}));
            }
            Some("thinking") => {
                losses.extend(oxa_ir::thinking_kind_omissions(
                    &format!("{path}.kind"),
                    block.get("kind").and_then(Value::as_str),
                ));
                if !content.is_empty() {
                    steps.push(json!({"type":"model_output","content":content}));
                    content = Vec::new();
                }
                steps.push(thought_step(block, &path, None)?);
            }
            Some("tool_use") => {
                if block
                    .get("signature")
                    .and_then(Value::as_str)
                    .is_some_and(|v| !v.is_empty())
                {
                    losses.push(loss(
                        &path,
                        "signature",
                        LossReason::UnmappedField,
                        "Interactions function_call steps have no signature field",
                    ));
                }
                if !content.is_empty() {
                    steps.push(json!({"type":"model_output","content":content}));
                    content = Vec::new();
                }
                push_function_call(&mut steps, raw_arguments, block, &path)?;
            }
            Some("compaction_item") => losses.push(loss(
                &path,
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
            )),
            _ => losses.push(loss(
                &path,
                "type",
                LossReason::UnsupportedSemantic,
                "Interactions has no representation for this block",
            )),
        }
    }
    if !content.is_empty() {
        steps.push(json!({"type":"model_output","content":content}));
    }
    Ok(steps)
}

fn thought_step(block: &Value, path: &str, signature: Option<&str>) -> Result<Value, Error> {
    let thinking = block.get("thinking").and_then(Value::as_str).unwrap_or("");
    let signature =
        signature.unwrap_or_else(|| block.get("signature").and_then(Value::as_str).unwrap_or(""));
    if thinking.is_empty() && signature.is_empty() {
        return Err(Error::new(format!("interactions: {path} thought is empty")));
    }
    let mut step = json!({"type":"thought"});
    if !thinking.is_empty() {
        step["summary"] = json!([{"type":"text","text":thinking}]);
    }
    if !signature.is_empty() {
        step["signature"] = json!(signature);
    }
    Ok(step)
}

fn push_function_call(
    steps: &mut Vec<Value>,
    raw_arguments: &mut Vec<String>,
    block: &Value,
    path: &str,
) -> Result<(), Error> {
    // One call site must emit the step and its raw argument together, or the
    // positional backfill in `serialize_steps_with_raw_arguments` drifts.
    steps.push(function_call(block, path)?);
    raw_arguments.push(
        block
            .get("input")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string(),
    );
    Ok(())
}

fn function_call(block: &Value, path: &str) -> Result<Value, Error> {
    let id = block
        .get("id")
        .and_then(Value::as_str)
        .filter(|value| !value.is_empty())
        .ok_or_else(|| {
            Error::new(format!(
                "interactions: {path} tool_use requires id and name"
            ))
        })?;
    let name = block
        .get("name")
        .and_then(Value::as_str)
        .filter(|value| !value.is_empty())
        .ok_or_else(|| {
            Error::new(format!(
                "interactions: {path} tool_use requires id and name"
            ))
        })?;
    let arguments = object_text(
        block.get("input").and_then(Value::as_str).unwrap_or(""),
        path,
    )?;
    Ok(json!({"type":"function_call","id":id,"name":name,"arguments":arguments}))
}

fn function_result(
    block: &Value,
    path: &str,
    losses: &mut Vec<Loss>,
    input_audio: bool,
) -> Result<Value, Error> {
    let content = block
        .get("content")
        .and_then(Value::as_array)
        .ok_or_else(|| {
            Error::new(format!(
                "interactions: {path}: function result requires one content block"
            ))
        })?;
    if content.is_empty() {
        return Err(Error::new(format!(
            "interactions: {path}: function result requires one content block"
        )));
    }
    let mut result_text = String::new();
    let mut kept = 0;
    for (k, ann) in block
        .get("native")
        .and_then(Value::as_array)
        .map(|items| items.as_slice())
        .unwrap_or(&[])
        .iter()
        .enumerate()
    {
        if ann.get("source").and_then(Value::as_str) == Some("google")
            && ann.get("kind").and_then(Value::as_str) == Some("function_response")
        {
            continue;
        }
        losses.push(loss(
            &format!("{path}.native[{k}]"),
            ann.get("kind").and_then(Value::as_str).unwrap_or("native"),
            LossReason::UnmappedField,
            "Interactions has no native annotation representation",
        ));
    }
    for (index, part) in content.iter().enumerate() {
        if part.get("type").and_then(Value::as_str) == Some("audio") && input_audio {
            losses.push(loss(
                &format!("{path}.content[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                AUDIO_UNSUPPORTED_DETAIL,
            ));
            continue;
        }
        let text = part
            .get("text")
            .and_then(Value::as_str)
            .filter(|_| part.get("type").and_then(Value::as_str) == Some("text"))
            .ok_or_else(|| {
                Error::new(format!(
                    "interactions: {path}: function result content must be text"
                ))
            })?;
        if part
            .get("citations")
            .and_then(Value::as_array)
            .is_some_and(|items| !items.is_empty())
        {
            losses.push(citation_loss_at(&format!("{path}.content[{index}]")));
        }
        native_annotation_losses(
            part.get("native").and_then(Value::as_array),
            format!("{path}.content[{index}].native"),
            losses,
        );
        losses.extend(oxa_ir::phase_omissions(
            &format!("{path}.content[{index}].phase"),
            part.get("phase").and_then(Value::as_str),
        ));
        result_text.push_str(text);
        kept += 1;
    }
    if kept == 0 {
        return Err(Error::new(format!(
            "interactions: {path}: function result requires one content block"
        )));
    }
    let mut step =
        json!({"type":"function_result","call_id":block["tool_use_id"],"result":result_text});
    if block.get("is_error") == Some(&json!(true)) {
        step["is_error"] = json!(true);
    }
    Ok(step)
}

fn serialize_steps_with_raw_arguments(
    out: Value,
    field: &str,
    arguments: &[String],
) -> Result<String, Error> {
    if arguments.is_empty() {
        return Ok(out.to_string());
    }
    let mut fields: BTreeMap<String, Box<RawValue>> = serde_json::from_str(&out.to_string())?;
    let steps = fields
        .get(field)
        .ok_or_else(|| Error::new("interactions: missing encoded steps"))?;
    let mut steps: Vec<BTreeMap<String, Box<RawValue>>> = serde_json::from_str(steps.get())?;
    let mut arguments = arguments.iter();
    for step in &mut steps {
        let kind = step.get("type").map(|value| value.get());
        if kind == Some("\"function_call\"") {
            let raw = arguments
                .next()
                .ok_or_else(|| Error::new("interactions: missing raw tool arguments"))?;
            step.insert("arguments".into(), RawValue::from_string(raw.clone())?);
        }
    }
    if arguments.next().is_some() {
        return Err(Error::new("interactions: unused raw tool arguments"));
    }
    fields.insert(
        field.into(),
        RawValue::from_string(serde_json::to_string(&steps)?)?,
    );
    Ok(serde_json::to_string(&fields)?)
}

fn object_text(raw: &str, path: &str) -> Result<Value, Error> {
    let trimmed = raw.trim();
    if !trimmed.starts_with('{') {
        return Err(Error::new(format!(
            "interactions: {path}: tool arguments must be a JSON object"
        )));
    }
    serde_json::from_str(trimmed).map_err(|_| {
        Error::new(format!(
            "interactions: {path}: tool arguments must be a JSON object"
        ))
    })
}

fn encode_tools(tools: &[Value], losses: &mut Vec<Loss>) -> Result<Vec<Value>, Error> {
    let mut out = Vec::new();
    for (index, tool) in tools.iter().enumerate() {
        let kind = tool
            .get("type")
            .and_then(Value::as_str)
            .unwrap_or("function");
        if kind != "function" {
            losses.push(loss(
                &format!("tools[{index}]"),
                "type",
                LossReason::UnsupportedSemantic,
                "Interactions has no representation for this tool",
            ));
            continue;
        }
        let name = tool
            .get("name")
            .and_then(Value::as_str)
            .filter(|name| !name.is_empty())
            .ok_or_else(|| Error::new(format!("interactions: tools[{index}] requires a name")))?;
        let mut item = json!({"type":"function","name":name});
        if let Some(description) = tool
            .get("description")
            .and_then(Value::as_str)
            .filter(|text| !text.is_empty())
        {
            item["description"] = json!(description);
        }
        if let Some(schema) = tool.get("input_schema") {
            if !schema.is_object() {
                return Err(Error::new(format!(
                    "interactions: tools[{index}] requires an object input_schema"
                )));
            }
            item["parameters"] = schema.clone();
        } else {
            return Err(Error::new(format!(
                "interactions: tools[{index}] requires an object input_schema"
            )));
        }
        if tool.get("strict").is_some_and(|value| !value.is_null()) {
            losses.push(loss(
                &format!("tools[{index}].strict"),
                "strict",
                LossReason::UnmappedField,
                "Interactions has no strict field",
            ));
        }
        for (k, annotation) in tool
            .get("native")
            .and_then(Value::as_array)
            .map(|items| items.as_slice())
            .unwrap_or(&[])
            .iter()
            .enumerate()
        {
            if annotation.get("source").and_then(Value::as_str) == Some("google") {
                continue;
            }
            losses.push(loss(
                &format!("tools[{index}].native[{k}]"),
                annotation
                    .get("kind")
                    .and_then(Value::as_str)
                    .unwrap_or("native"),
                LossReason::UnmappedField,
                "Interactions has no native annotation representation",
            ));
        }
        out.push(item);
    }
    Ok(out)
}

fn encode_response_format(format: &Value) -> Result<Value, Error> {
    match format.get("type").and_then(Value::as_str).unwrap_or("") {
        "json_schema" => {
            let schema = format.get("schema").ok_or_else(|| {
                Error::new("interactions: json_schema response format requires a schema")
            })?;
            Ok(json!({"type":"text","mime_type":"application/json","schema":schema}))
        }
        "json_object" => Ok(json!({"type":"text","mime_type":"application/json"})),
        "text" | "" => Ok(json!({"type":"text","mime_type":"text/plain"})),
        other => Err(Error::new(format!(
            "interactions: response format {other} is not supported"
        ))),
    }
}

fn append_blocks(messages: &mut Vec<Value>, role: &str, blocks: Vec<Value>) {
    if let Some(message) = messages.last_mut()
        && message["role"] == role
        && let Some(content) = message["content"].as_array_mut()
    {
        content.extend(blocks);
        return;
    }
    messages.push(json!({"role":role,"content":blocks}));
}

fn append_tool_block(messages: &mut Vec<Value>, role: &str, block: Value) {
    append_blocks(messages, role, vec![block]);
}

fn validate_function_pairs(messages: &[Value]) -> Result<(), Error> {
    let mut i = 0usize;
    while i < messages.len() {
        let blocks = messages[i]
            .get("content")
            .and_then(Value::as_array)
            .ok_or_else(|| Error::new("interactions: invalid message content"))?;
        let calls: Vec<&str> = blocks
            .iter()
            .filter(|block| block["type"] == "tool_use")
            .map(|block| block["id"].as_str().unwrap_or(""))
            .collect();
        if !calls.is_empty() {
            let mut seen = std::collections::HashSet::new();
            for id in &calls {
                if id.is_empty() || !seen.insert(*id) {
                    return Err(Error::new(
                        "interactions: duplicate or empty function call id",
                    ));
                }
            }
        }
        if calls.is_empty() {
            if blocks.iter().any(|block| block["type"] == "tool_result") {
                return Err(Error::new(
                    "interactions: tool result does not answer the immediately preceding assistant message",
                ));
            }
            i += 1;
            continue;
        }
        let next = messages
            .get(i + 1)
            .filter(|next| next["role"] == "user")
            .ok_or_else(|| Error::new("interactions: function call has no result"))?;
        let results: Vec<&str> = next["content"]
            .as_array()
            .ok_or_else(|| Error::new("interactions: invalid result content"))?
            .iter()
            .filter(|block| block["type"] == "tool_result")
            .map(|block| block["tool_use_id"].as_str().unwrap_or(""))
            .collect();
        if calls != results {
            return Err(Error::new(
                "interactions: function results do not match the preceding calls",
            ));
        }
        i += 2;
    }
    Ok(())
}
fn raw_step_arguments(raw: &str, field: &str) -> Result<Vec<Option<String>>, Error> {
    let Some(items) =
        oxa_ir::raw_json_at(raw, &[field]).map_err(|err| Error::new(err.to_string()))?
    else {
        return Ok(Vec::new());
    };
    if items.trim_start().starts_with('{') {
        let fields: BTreeMap<String, &RawValue> = serde_json::from_str(items)?;
        return Ok(vec![
            fields.get("arguments").map(|value| value.get().to_string()),
        ]);
    }
    if !items.trim_start().starts_with('[') {
        return Ok(Vec::new());
    }
    let steps: Vec<&RawValue> = serde_json::from_str(items)?;
    steps
        .into_iter()
        .map(|step| {
            if !step.get().trim_start().starts_with('{') {
                return Ok(None);
            }
            let fields: BTreeMap<String, &RawValue> = serde_json::from_str(step.get())?;
            Ok(fields.get("arguments").map(|value| value.get().to_string()))
        })
        .collect()
}

fn decode_thought(step: &Value, path: &str, losses: &mut Vec<Loss>) -> Result<Value, Error> {
    let mut text = String::new();
    if let Some(summary) = step.get("summary").and_then(Value::as_array) {
        for (index, item) in summary.iter().enumerate() {
            if item.get("type").and_then(Value::as_str) != Some("text") {
                losses.push(loss(
                    &format!("{path}.summary[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions thought summary has no supported IR representation",
                ));
                continue;
            }
            audit_unknown(
                item,
                &["type", "text"],
                &format!("{path}.summary[{index}]"),
                losses,
            );
            text.push_str(item.get("text").and_then(Value::as_str).ok_or_else(|| {
                Error::new(format!("interactions: {path} thought text is required"))
            })?);
        }
    }
    let signature = match step.get("signature") {
        None => "",
        Some(Value::String(value)) => value.as_str(),
        Some(_) => {
            return Err(Error::new(format!(
                "interactions: {path} signature must be a string"
            )));
        }
    };
    if text.is_empty() && signature.is_empty() {
        return Err(Error::new(format!(
            "interactions: {path} thought requires summary text or a signature"
        )));
    }
    let mut block = json!({"type":"thinking","thinking":text});
    if !signature.is_empty() {
        block["signature"] = json!(signature);
    }
    audit_unknown(step, &["type", "summary", "signature"], path, losses);
    Ok(block)
}

fn is_server_step(kind: &str) -> bool {
    matches!(
        kind,
        "google_search_call"
            | "google_search_result"
            | "code_execution_call"
            | "code_execution_result"
            | "file_search_call"
            | "file_search_result"
            | "url_context_call"
            | "url_context_result"
            | "google_maps_call"
            | "google_maps_result"
            | "mcp_server_tool_call"
            | "mcp_server_tool_result"
            | "retrieval_call"
            | "retrieval_result"
            | "processing_call"
            | "processing_result"
    )
}

fn is_step_kind(kind: &str) -> bool {
    is_server_step(kind)
        || matches!(
            kind,
            "user_input" | "model_output" | "thought" | "function_call" | "function_result"
        )
}

fn is_content_kind(kind: &str) -> bool {
    matches!(kind, "text" | "image" | "document" | "audio" | "video")
}

/// Whether an object should project as a step rather than content. Known steps
/// and any non-empty string type that is not a content kind project as steps,
/// so an unknown step reports one loss instead of rejecting the whole input as
/// an unknown content type.
fn step_like(value: &Value) -> bool {
    let Some(kind) = value.get("type").and_then(Value::as_str) else {
        return false;
    };
    !kind.is_empty() && (is_step_kind(kind) || !is_content_kind(kind))
}

fn is_audio_mime(value: &str) -> bool {
    let lower = value.to_ascii_lowercase();
    lower.starts_with("audio/") && lower.len() > "audio/".len()
}

fn decode_audio_content(
    item: &Value,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Result<Option<Value>, Error> {
    let has_data = item.get("data").is_some();
    let has_uri = item.get("uri").is_some();
    if has_data && has_uri {
        return Err(Error::new(format!(
            "interactions: {path} audio requires exactly one of data or uri"
        )));
    }
    if !has_data && !has_uri {
        return Err(Error::new(format!(
            "interactions: {path} audio requires data or uri"
        )));
    }
    if has_data {
        let data = item
            .get("data")
            .and_then(Value::as_str)
            .filter(|value| !value.is_empty())
            .ok_or_else(|| {
                Error::new(format!(
                    "interactions: {path} audio data must be a non-empty string"
                ))
            })?;
        let mime = item
            .get("mime_type")
            .and_then(Value::as_str)
            .filter(|value| is_audio_mime(value))
            .ok_or_else(|| {
                Error::new(format!(
                    "interactions: {path} audio mime_type must be a non-empty audio/* string"
                ))
            })?;
        audit_unknown(item, &["type", "data", "mime_type", "uri"], path, losses);
        return Ok(Some(
            json!({"type":"audio","source":{"type":"inline","media_type":mime,"data":data}}),
        ));
    }
    if !item
        .get("uri")
        .and_then(Value::as_str)
        .is_some_and(|value| !value.is_empty())
    {
        return Err(Error::new(format!(
            "interactions: {path} audio uri must be a non-empty string"
        )));
    }
    if let Some(mime) = item.get("mime_type")
        && !mime.as_str().is_some_and(is_audio_mime)
    {
        return Err(Error::new(format!(
            "interactions: {path} audio mime_type must be a non-empty audio/* string"
        )));
    }
    losses.push(loss(
        path,
        "type",
        LossReason::UnsupportedSemantic,
        AUDIO_UNSUPPORTED_DETAIL,
    ));
    Ok(None)
}

fn decode_content_item(
    item: &Value,
    path: &str,
    losses: &mut Vec<Loss>,
    response: bool,
    input_audio: bool,
    user: bool,
) -> Result<Option<Value>, Error> {
    let kind = item
        .get("type")
        .and_then(Value::as_str)
        .ok_or_else(|| Error::new(format!("interactions: {path} content type is required")))?;
    if response && matches!(kind, "image" | "document" | "audio" | "video") {
        // Interactions media is request-side only in this face.
        losses.push(loss(
            path,
            "type",
            LossReason::UnsupportedSemantic,
            "Interactions media is request-side only and has no response representation",
        ));
        return Ok(None);
    }
    if kind == "audio" && input_audio {
        if !user {
            losses.push(loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                AUDIO_UNSUPPORTED_DETAIL,
            ));
            return Ok(None);
        }
        return decode_audio_content(item, path, losses);
    }
    match kind {
        "text" => {
            let text = item
                .get("text")
                .and_then(Value::as_str)
                .ok_or_else(|| Error::new(format!("interactions: {path} text is required")))?;
            if item.get("annotations").is_some() {
                losses.push(loss(
                    &format!("{path}.annotations"),
                    "annotations",
                    LossReason::UnmappedField,
                    "Interactions text annotations have no IR equivalent",
                ));
            }
            audit_unknown(item, &["type", "text", "annotations"], path, losses);
            Ok(Some(json!({"type":"text","text":text})))
        }
        "image" => {
            if item.get("uri").is_some() {
                losses.push(loss(
                    path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions image URI has no supported IR representation",
                ));
                return Ok(None);
            }
            let media_type = item
                .get("mime_type")
                .and_then(Value::as_str)
                .ok_or_else(|| {
                    Error::new(format!("interactions: {path} image mime_type is required"))
                })?;
            let data = item.get("data").and_then(Value::as_str).ok_or_else(|| {
                Error::new(format!("interactions: {path} image data is required"))
            })?;
            if media_type.is_empty() || data.is_empty() {
                return Err(Error::new(format!(
                    "interactions: {path} image requires data and mime_type"
                )));
            }
            audit_unknown(item, &["type", "data", "mime_type", "uri"], path, losses);
            Ok(Some(
                json!({"type":"image","media_type":media_type,"data":data}),
            ))
        }
        "document" => {
            if item.get("uri").is_some()
                || item.get("mime_type").and_then(Value::as_str) != Some("application/pdf")
                || item
                    .get("data")
                    .and_then(Value::as_str)
                    .is_none_or(str::is_empty)
            {
                losses.push(loss(
                    path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions document has no supported IR representation",
                ));
                return Ok(None);
            }
            audit_unknown(item, &["type", "data", "mime_type", "uri"], path, losses);
            Ok(Some(
                json!({"type":"document","media_type":"application/pdf","data":item["data"]}),
            ))
        }
        "audio" | "video" => {
            losses.push(loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                "Interactions media has no supported IR representation",
            ));
            Ok(None)
        }
        _ => {
            losses.push(loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                "Interactions content has no supported IR representation",
            ));
            Ok(None)
        }
    }
}

fn decode_content_list(
    value: Option<&Value>,
    path: &str,
    losses: &mut Vec<Loss>,
    response: bool,
    input_audio: bool,
    user: bool,
) -> Result<Vec<Value>, Error> {
    let Some(value) = value else {
        return Ok(Vec::new());
    };
    if !value.is_array() {
        return Err(Error::new(format!("interactions: {path} must be an array")));
    }
    let mut blocks = Vec::new();
    for (index, item) in value.as_array().unwrap_or(&Vec::new()).iter().enumerate() {
        if let Some(block) = decode_content_item(
            item,
            &format!("{path}[{index}]"),
            losses,
            response,
            input_audio,
            user,
        )? {
            blocks.push(block);
        }
    }
    Ok(blocks)
}

fn decode_input(
    input: &Value,
    losses: &mut Vec<Loss>,
    raw_arguments: &[Option<String>],
    input_audio: bool,
) -> Result<(Vec<Value>, Vec<Value>), Error> {
    if let Some(text) = input.as_str() {
        return Ok((
            vec![json!({"role":"user","content":[{"type":"text","text":text}]})],
            Vec::new(),
        ));
    }
    if let Some(_object) = input.as_object() {
        if step_like(input) {
            return decode_steps(
                std::slice::from_ref(input),
                losses,
                raw_arguments,
                input_audio,
            );
        }
        let mut blocks = Vec::new();
        if let Some(block) = decode_content_item(input, "input", losses, false, input_audio, true)?
        {
            blocks.push(block);
        }
        if blocks.is_empty() {
            return Err(Error::new(
                "interactions: input has no representable content",
            ));
        }
        return Ok((vec![json!({"role":"user","content":blocks})], Vec::new()));
    }
    let items = input
        .as_array()
        .ok_or_else(|| Error::new("interactions: unsupported input"))?;
    if items.is_empty() {
        return Err(Error::new("interactions: input is empty"));
    }
    if items.first().is_some_and(step_like) {
        return decode_steps(items, losses, raw_arguments, input_audio);
    }
    let mut blocks = Vec::new();
    for (index, item) in items.iter().enumerate() {
        if let Some(block) = decode_content_item(
            item,
            &format!("input[{index}]"),
            losses,
            false,
            input_audio,
            true,
        )? {
            blocks.push(block);
        }
    }
    if blocks.is_empty() {
        return Err(Error::new(
            "interactions: input has no representable content",
        ));
    }
    Ok((vec![json!({"role":"user","content":blocks})], Vec::new()))
}

fn decode_steps(
    items: &[Value],
    losses: &mut Vec<Loss>,
    raw_arguments: &[Option<String>],
    input_audio: bool,
) -> Result<(Vec<Value>, Vec<Value>), Error> {
    let mut messages: Vec<Value> = Vec::new();
    let mut groups: Vec<Value> = Vec::new();
    let mut prev_kind = "";
    for (index, item) in items.iter().enumerate() {
        let mut projected = false;
        let path = format!("input[{index}]");
        let kind = item
            .get("type")
            .and_then(Value::as_str)
            .ok_or_else(|| Error::new(format!("interactions: {path} step type is required")))?;
        if index == 0 && kind == "system_input" {
            return Err(Error::new(format!(
                "interactions: {path} cannot be a system_input step"
            )));
        }
        match kind {
            "user_input" | "model_output" => {
                let blocks = decode_content_list(
                    item.get("content"),
                    &format!("{path}.content"),
                    losses,
                    false,
                    input_audio,
                    kind == "user_input",
                )?;
                if !blocks.is_empty() {
                    projected = true;
                    audit_unknown(item, &["type", "content"], &path, losses);
                    if kind == "model_output" {
                        append_blocks(&mut messages, "assistant", blocks);
                    } else if prev_kind == "function_result"
                        && messages
                            .last()
                            .is_some_and(|m| m["role"].as_str() == Some("user"))
                    {
                        // Join the open user message only inside a tool turn;
                        // two plain user messages stay separate.
                        append_blocks(&mut messages, "user", blocks);
                    } else {
                        messages.push(json!({"role": "user", "content": blocks}));
                    }
                }
            }
            "thought" => {
                let block = decode_thought(item, &path, losses)?;
                append_tool_block(&mut messages, "assistant", block);
                projected = true;
            }
            "function_call" => {
                let arguments = raw_arguments
                    .get(index)
                    .and_then(Option::as_ref)
                    .ok_or_else(|| {
                        Error::new("interactions: function_call arguments are required")
                    })?;
                if !item.get("arguments").is_some_and(Value::is_object) {
                    return Err(Error::new(
                        "interactions: function_call arguments must be an object",
                    ));
                }
                let id = item
                    .get("id")
                    .and_then(Value::as_str)
                    .filter(|value| !value.is_empty())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "interactions: {path} function_call requires id and name"
                        ))
                    })?;
                let name = item
                    .get("name")
                    .and_then(Value::as_str)
                    .filter(|value| !value.is_empty())
                    .ok_or_else(|| {
                        Error::new(format!(
                            "interactions: {path} function_call requires id and name"
                        ))
                    })?;
                audit_unknown(item, &["type", "id", "name", "arguments"], &path, losses);
                append_tool_block(
                    &mut messages,
                    "assistant",
                    json!({"type":"tool_use","id":id,"name":name,"input":arguments}),
                );
                projected = true;
            }
            "function_result" => {
                let Some(text) = item.get("result").and_then(Value::as_str) else {
                    losses.push(loss(
                        &format!("{path}.result"),
                        "result",
                        LossReason::UnsupportedSemantic,
                        "Interactions function result value has no supported IR representation",
                    ));
                    continue;
                };
                let mut result = json!({"type":"tool_result","tool_use_id":item["call_id"],"content":[{"type":"text","text":text}]});
                match item.get("is_error") {
                    None => {}
                    Some(Value::Bool(true)) => result["is_error"] = json!(true),
                    Some(Value::Bool(false)) => {}
                    Some(_) => {
                        return Err(Error::new(format!(
                            "interactions: {path} is_error must be a boolean"
                        )));
                    }
                }
                audit_unknown(
                    item,
                    &["type", "call_id", "result", "is_error"],
                    &path,
                    losses,
                );
                append_tool_block(&mut messages, "user", result);
                projected = true;
            }
            "system_input" => {
                groups.push(decode_system_input(
                    item,
                    &path,
                    messages.len(),
                    losses,
                    input_audio,
                )?);
            }
            other => losses.push(loss(
                &path,
                "type",
                LossReason::UnsupportedSemantic,
                if is_server_step(other) {
                    "Interactions server tool step has no IR equivalent"
                } else {
                    "Interactions stream step has no IR equivalent"
                },
            )),
        }
        // Only a step that projected IR content advances the joining history.
        // Dropped steps and steps whose content was entirely dropped stay
        // transparent to the same-side run.
        if projected {
            prev_kind = kind;
        }
    }
    if messages.is_empty() {
        return Err(Error::new(
            "interactions: input has no representable content",
        ));
    }
    Ok((messages, groups))
}

fn decode_system_input(
    item: &Value,
    path: &str,
    message_index: usize,
    losses: &mut Vec<Loss>,
    input_audio: bool,
) -> Result<Value, Error> {
    let mut parts: Vec<Value> = Vec::new();
    if let Some(content) = item.get("content") {
        let content = content
            .as_array()
            .ok_or_else(|| Error::new(format!("interactions: {path}.content must be an array")))?;
        for (index, entry) in content.iter().enumerate() {
            let item_path = format!("{path}.content[{index}]");
            // A system_input is not user content, so an audio item always takes
            // the N-IX-4 drop detail regardless of the input-audio option.
            if entry.get("type").and_then(Value::as_str) == Some("audio") {
                losses.push(loss(
                    &item_path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions media has no supported IR representation",
                ));
                continue;
            }
            let Some(block) =
                decode_content_item(entry, &item_path, losses, false, input_audio, false)?
            else {
                continue;
            };
            if block.get("type").and_then(Value::as_str) == Some("text") {
                parts.push(json!({"type":"text","text":block["text"]}));
            } else {
                losses.push(loss(
                    &item_path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions system_input content has no supported IR representation",
                ));
            }
        }
    }
    if let Some(removed) = item.get("removed_tools") {
        let removed = removed.as_array().ok_or_else(|| {
            Error::new(format!(
                "interactions: {path}.removed_tools must be an array"
            ))
        })?;
        for (index, entry) in removed.iter().enumerate() {
            let item_path = format!("{path}.removed_tools[{index}]");
            let entry = entry.as_object().ok_or_else(|| {
                Error::new(format!("interactions: {item_path} must be an object"))
            })?;
            if entry.get("type").and_then(Value::as_str) != Some("function") {
                return Err(Error::new(format!(
                    "interactions: {item_path} requires type function"
                )));
            }
            let name = entry
                .get("name")
                .and_then(Value::as_str)
                .filter(|name| !name.is_empty())
                .ok_or_else(|| {
                    Error::new(format!(
                        "interactions: {item_path} requires a non-empty name"
                    ))
                })?;
            audit_unknown(
                &Value::Object(entry.clone()),
                &["type", "name"],
                &item_path,
                losses,
            );
            parts.push(json!({
                "type": "tool_change",
                "change": {
                    "op": "remove",
                    "ref": {"type": "tool_reference", "name": name}
                }
            }));
        }
    }
    if let Some(added) = item.get("added_tools") {
        let added = added.as_array().ok_or_else(|| {
            Error::new(format!("interactions: {path}.added_tools must be an array"))
        })?;
        for (index, entry) in added.iter().enumerate() {
            let item_path = format!("{path}.added_tools[{index}]");
            let entry = entry.as_object().ok_or_else(|| {
                Error::new(format!("interactions: {item_path} must be an object"))
            })?;
            if entry.get("type").and_then(Value::as_str) != Some("function") {
                losses.push(loss(
                    &item_path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions tool has no supported IR representation",
                ));
                continue;
            }
            let name = entry
                .get("name")
                .and_then(Value::as_str)
                .filter(|name| !name.is_empty())
                .ok_or_else(|| {
                    Error::new(format!(
                        "interactions: {item_path} function requires a name"
                    ))
                })?;
            let parameters = entry
                .get("parameters")
                .filter(|parameters| parameters.is_object())
                .ok_or_else(|| {
                    Error::new(format!(
                        "interactions: {item_path} parameters must be an object"
                    ))
                })?;
            let mut tool = json!({"name": name, "input_schema": parameters});
            if let Some(description) = entry.get("description") {
                let description = description.as_str().ok_or_else(|| {
                    Error::new(format!(
                        "interactions: {item_path} description must be a string"
                    ))
                })?;
                tool["description"] = json!(description);
            }
            audit_unknown(
                &Value::Object(entry.clone()),
                &["type", "name", "description", "parameters"],
                &item_path,
                losses,
            );
            parts.push(json!({
                "type": "tool_change",
                "change": {"op": "add", "tool": tool}
            }));
        }
    }
    audit_unknown(
        item,
        &["type", "content", "added_tools", "removed_tools"],
        path,
        losses,
    );
    Ok(json!({
        "message_index": message_index,
        "content_index": -1,
        "parts": parts
    }))
}

#[cfg(test)]
mod audio_native_tests {
    use super::*;

    #[test]
    fn non_array_audio_native_is_a_structural_error() {
        let messages = vec![json!({
            "role": "user",
            "content": [{
                "type": "audio",
                "source": {"type": "inline", "media_type": "audio/wav", "data": "QQ=="},
                "native": "not-an-array"
            }]
        })];
        let mut losses = Vec::new();
        let mut raw_arguments = Vec::new();
        let error = request_steps(&messages, &[], &mut losses, &mut raw_arguments, None, true)
            .expect_err("a non-array native member must fail");
        assert!(
            error.to_string().contains("native must be an array"),
            "{error}"
        );
    }
}
