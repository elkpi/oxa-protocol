//! Interactions API conversion (spec/22).

#[path = "interactions_stream.rs"]
mod stream_impl;
pub use stream_impl::{StreamDecoder, StreamEncoder};

use crate::{Config, Error};
use oxa_ir::{Loss, LossReason, Request, Response};
use serde_json::{Value, json, value::RawValue};
use std::collections::BTreeMap;

/// Decode an Interactions request containing a single text input.
pub fn decode_request_json(raw: &str, config: &Config) -> Result<(Request, Vec<Loss>), Error> {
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
    let messages = decode_input(input, &mut losses, &raw_arguments)?;
    validate_function_pairs(&messages)?;
    let mut result = json!({"model": config.map_model(model), "messages": messages});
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
            ("max_output_tokens", "max_tokens"),
            ("stop_sequences", "stop_sequences"),
        ] {
            if let Some(value) = generation.get(source) {
                params.insert(target.to_string(), value.clone());
            }
        }
        if let Some(choice) = generation.get("tool_choice") {
            let mode = choice.as_str().unwrap_or("object");
            if matches!(mode, "auto" | "any" | "none") {
                result["tool_choice"] = json!({"mode": mode});
            } else {
                losses.push(loss(
                    "generation_config.tool_choice",
                    "tool_choice",
                    LossReason::Degraded,
                    if mode == "validated" {
                        "validated tool choice degrades to auto"
                    } else {
                        "allowed tools degrade to auto"
                    },
                ));
                result["tool_choice"] = json!({"mode":"auto"});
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
    if let Some(tools) = object.get("tools") {
        let mut decoded = Vec::new();
        for tool in tools
            .as_array()
            .ok_or_else(|| Error::new("interactions: tools must be an array"))?
        {
            if tool.get("type").and_then(Value::as_str) != Some("function") {
                return Err(Error::new("interactions: unsupported tool"));
            }
            decoded.push(json!({"name": tool["name"], "description": tool["description"], "input_schema": tool["parameters"]}));
        }
        result["tools"] = Value::Array(decoded);
    }
    if let Some(previous) = object
        .get("previous_interaction_id")
        .and_then(Value::as_str)
    {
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
    if let Some(format) = object.get("response_format")
        && format.get("type").and_then(Value::as_str) == Some("text")
        && format.get("mime_type").and_then(Value::as_str) == Some("application/json")
    {
        result["params"]["response_format"] = if format.get("schema").is_some() {
            json!({"type":"json_schema","schema":format["schema"]})
        } else {
            json!({"type":"json_object"})
        };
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
    let request = serde_json::from_value(result)?;
    Ok((request, losses))
}

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss {
        path: path.into(),
        field: field.into(),
        reason,
        detail: detail.into(),
    }
}

pub fn decode_response_json(raw: &str, config: &Config) -> Result<(Response, Vec<Loss>), Error> {
    let wire: Value = serde_json::from_str(raw)?;
    let object = wire
        .as_object()
        .ok_or_else(|| Error::new("interactions: response must be an object"))?;
    let mut losses = Vec::new();
    let mut content = Vec::new();
    let mut calls = 0;
    let raw_arguments = raw_step_arguments(raw, "steps")?;
    if let Some(steps) = object.get("steps").and_then(Value::as_array) {
        for (index, step) in steps.iter().enumerate() {
            match step.get("type").and_then(Value::as_str) {
                Some("model_output") => {
                    if let Some(items) = step.get("content").and_then(Value::as_array) {
                        for (item_index, item) in items.iter().enumerate() {
                            let path = format!("steps[{index}].content[{item_index}]");
                            match item.get("type").and_then(Value::as_str) {
                                Some("text") => {
                                    let text = item
                                        .get("text")
                                        .and_then(Value::as_str)
                                        .ok_or_else(|| {
                                            Error::new(format!(
                                                "interactions: {path} text is required"
                                            ))
                                        })?;
                                    content.push(json!({"type":"text","text":text}));
                                    if item.get("annotations").is_some_and(|v| !v.is_null()) {
                                        losses.push(loss(
                                            &format!("{path}.annotations"),
                                            "annotations",
                                            LossReason::UnmappedField,
                                            "Interactions text annotations have no IR equivalent",
                                        ));
                                    }
                                }
                                Some("image" | "document" | "audio" | "video") => {
                                    losses.push(loss(
                                        &path,
                                        "type",
                                        LossReason::UnsupportedSemantic,
                                        "Interactions media has no supported IR representation",
                                    ))
                                }
                                Some(_) => losses.push(loss(
                                    &path,
                                    "type",
                                    LossReason::UnsupportedSemantic,
                                    "Interactions content has no supported IR representation",
                                )),
                                None => {
                                    return Err(Error::new(format!(
                                        "interactions: {path} content type is required"
                                    )));
                                }
                            }
                        }
                    }
                }
                Some("thought") => content.push(decode_thought(
                    step,
                    &format!("steps[{index}]"),
                    &mut losses,
                )?),
                Some("google_search_call") | Some("google_search_result") => losses.push(loss(
                    &format!("steps[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    "Interactions server tool step has no IR equivalent",
                )),
                Some("function_call") => {
                    calls += 1;
                    let arguments = raw_arguments
                        .get(index)
                        .and_then(Option::as_ref)
                        .ok_or_else(|| {
                            Error::new("interactions: function_call arguments are required")
                        })?;
                    if !step["arguments"].is_object() {
                        return Err(Error::new(
                            "interactions: function_call arguments must be an object",
                        ));
                    }
                    content.push(json!({"type":"tool_use","id":step["id"],"name":step["name"],"input":arguments}));
                }
                _ => return Err(Error::new("interactions: unsupported response step")),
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
    let usage = object.get("usage");
    if usage
        .and_then(|item| item.get("total_thought_tokens"))
        .is_some()
    {
        losses.push(loss(
            "usage.total_thought_tokens",
            "total_thought_tokens",
            LossReason::UnmappedField,
            "Interactions total_thought_tokens has no confirmed IR equivalent",
        ));
    }
    let response = serde_json::from_value(
        json!({"id": object["id"], "model": config.map_model(object["model"].as_str().unwrap_or("")), "content": content, "stop_reason": stop, "usage": {"input_tokens": usage.and_then(|item| item.get("total_input_tokens")).and_then(Value::as_i64).unwrap_or(0), "output_tokens": usage.and_then(|item| item.get("total_output_tokens")).and_then(Value::as_i64).unwrap_or(0)}}),
    )?;
    Ok((response, losses))
}

pub fn encode_request_json(
    request: &Request,
    _config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    let value = serde_json::to_value(request)?;
    let mut losses = Vec::new();
    let mut out = json!({"model": value["model"]});
    if let Some(system) = value.get("system").and_then(Value::as_array) {
        let mut parts = Vec::new();
        for (index, block) in system.iter().enumerate() {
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
        &mut losses,
        &mut raw_arguments,
    )?;
    if steps.is_empty() {
        return Err(Error::new("interactions: request has no encodable input"));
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
        if params.get("reasoning_effort").is_some() {
            losses.push(loss(
                "params.reasoning_effort",
                "reasoning_effort",
                LossReason::UnmappedField,
                "Interactions has no reasoning_effort field",
            ));
        }
        if let Some(format) = params.get("response_format") {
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
    Ok((
        serialize_steps_with_raw_arguments(out, "input", &raw_arguments)?,
        losses,
    ))
}

pub fn encode_response_json(
    response: &Response,
    _config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    if response.stop_reason == oxa_ir::StopReason::MaxTokens
        || response.stop_reason == oxa_ir::StopReason::Other
    {
        return Err(Error::new(format!(
            "interactions: stop reason {} cannot be encoded",
            serde_json::to_value(response.stop_reason)?
        )));
    }
    let value = serde_json::to_value(response)?;
    let status = if response.stop_reason == oxa_ir::StopReason::ToolUse {
        "requires_action"
    } else {
        "completed"
    };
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
    if value
        .get("usage")
        .and_then(|usage| usage.get("output_tokens_details"))
        .and_then(|details| details.get("reasoning_tokens"))
        .is_some()
    {
        losses.push(loss(
            "usage.reasoning_tokens",
            "reasoning_tokens",
            LossReason::UnmappedField,
            "Interactions reasoning token detail has no confirmed wire field",
        ));
    }
    let out = json!({"id":value["id"],"model":value["model"],"status":status,"steps":steps,"usage":{"total_input_tokens":value["usage"]["input_tokens"],"total_output_tokens":value["usage"]["output_tokens"]}});
    Ok((
        serialize_steps_with_raw_arguments(out, "steps", &raw_arguments)?,
        losses,
    ))
}

fn request_steps(
    messages: &[Value],
    losses: &mut Vec<Loss>,
    raw_arguments: &mut Vec<String>,
) -> Result<Vec<Value>, Error> {
    let mut steps = Vec::new();
    for (i, message) in messages.iter().enumerate() {
        let role = message.get("role").and_then(Value::as_str).unwrap_or("");
        let mut content = Vec::new();
        for (j, block) in message
            .get("content")
            .and_then(Value::as_array)
            .unwrap_or(&Vec::new())
            .iter()
            .enumerate()
        {
            let path = format!("messages[{i}].content[{j}]");
            match block.get("type").and_then(Value::as_str) {
                Some("tool_result") => {
                    if !content.is_empty() {
                        steps.push(json!({"type":"user_input","content":content}));
                        content = Vec::new();
                    }
                    steps.push(function_result(block, &path)?);
                }
                Some("text") if role == "user" => {
                    content.push(json!({"type":"text","text":block["text"]}))
                }
                Some("image") if role == "user" => content.push(
                    json!({"type":"image","mime_type":block["media_type"],"data":block["data"]}),
                ),
                Some("document") if role == "user" => content.push(
                    json!({"type":"document","mime_type":block["media_type"],"data":block["data"]}),
                ),
                Some("text") => {
                    if !content.is_empty() {
                        steps.push(json!({"type":"user_input","content":content}));
                        content = Vec::new();
                    }
                    steps.push(json!({"type":"model_output","content":[{"type":"text","text":block["text"]}]}));
                }
                Some("thinking") => {
                    if !content.is_empty() {
                        steps.push(json!({"type":"user_input","content":content}));
                        content = Vec::new();
                    }
                    steps.push(thought_step(block, &path)?);
                }
                Some("tool_use") => {
                    steps.push(function_call(block, &path)?);
                    raw_arguments.push(block["input"].as_str().unwrap_or("").trim().to_string());
                }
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
    Ok(steps)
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
        match block.get("type").and_then(Value::as_str) {
            Some("text") => content.push(json!({"type":"text","text":block["text"]})),
            Some("thinking") => {
                if !content.is_empty() {
                    steps.push(json!({"type":"model_output","content":content}));
                    content = Vec::new();
                }
                steps.push(thought_step(block, &path)?);
            }
            Some("tool_use") => {
                if !content.is_empty() {
                    steps.push(json!({"type":"model_output","content":content}));
                    content = Vec::new();
                }
                steps.push(function_call(block, &path)?);
                raw_arguments.push(block["input"].as_str().unwrap_or("").trim().to_string());
            }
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

fn thought_step(block: &Value, path: &str) -> Result<Value, Error> {
    let thinking = block.get("thinking").and_then(Value::as_str).unwrap_or("");
    let signature = block.get("signature").and_then(Value::as_str).unwrap_or("");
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

fn function_call(block: &Value, path: &str) -> Result<Value, Error> {
    let arguments = object_text(
        block.get("input").and_then(Value::as_str).unwrap_or(""),
        path,
    )?;
    Ok(json!({"type":"function_call","id":block["id"],"name":block["name"],"arguments":arguments}))
}

fn function_result(block: &Value, path: &str) -> Result<Value, Error> {
    let content = block
        .get("content")
        .and_then(Value::as_array)
        .ok_or_else(|| {
            Error::new(format!(
                "interactions: {path}: function result requires one content block"
            ))
        })?;
    if content.len() != 1 || content[0].get("type").and_then(Value::as_str) != Some("text") {
        return Err(Error::new(format!(
            "interactions: {path}: function result content must be text"
        )));
    }
    let mut step = json!({"type":"function_result","call_id":block["tool_use_id"],"result":content[0]["text"]});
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
            item["parameters"] = schema.clone();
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

fn append_tool_block(messages: &mut Vec<Value>, role: &str, block: Value) {
    if let Some(message) = messages.last_mut()
        && message["role"] == role
        && let Some(content) = message["content"].as_array_mut()
    {
        content.push(block);
        return;
    }
    messages.push(json!({"role":role,"content":[block]}));
}

fn validate_function_pairs(messages: &[Value]) -> Result<(), Error> {
    let mut answered = std::collections::HashSet::new();
    for (index, message) in messages.iter().enumerate() {
        let blocks = message
            .get("content")
            .and_then(Value::as_array)
            .ok_or_else(|| Error::new("interactions: invalid message content"))?;
        let calls: Vec<_> = blocks
            .iter()
            .filter(|block| block["type"] == "tool_use")
            .map(|block| block["id"].as_str().unwrap_or(""))
            .collect();
        if calls.is_empty() {
            continue;
        }
        let next = messages
            .get(index + 1)
            .ok_or_else(|| Error::new("interactions: function call has no result"))?;
        if next["role"] != "user" {
            return Err(Error::new("interactions: function call has no result"));
        }
        let results: Vec<_> = next["content"]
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
        for call in calls {
            answered.insert(call.to_string());
        }
    }
    for message in messages {
        if let Some(blocks) = message.get("content").and_then(Value::as_array) {
            for block in blocks {
                if block["type"] == "tool_result"
                    && !answered.contains(block["tool_use_id"].as_str().unwrap_or(""))
                {
                    return Err(Error::new(
                        "interactions: tool result does not answer the preceding assistant message",
                    ));
                }
            }
        }
    }
    Ok(())
}

fn raw_step_arguments(raw: &str, field: &str) -> Result<Vec<Option<String>>, Error> {
    let Some(items) =
        oxa_ir::raw_json_at(raw, &[field]).map_err(|err| Error::new(err.to_string()))?
    else {
        return Ok(Vec::new());
    };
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
            text.push_str(item.get("text").and_then(Value::as_str).ok_or_else(|| {
                Error::new(format!("interactions: {path} thought text is required"))
            })?);
        }
    }
    let signature = step.get("signature").and_then(Value::as_str).unwrap_or("");
    if text.is_empty() && signature.is_empty() {
        return Err(Error::new(format!(
            "interactions: {path} thought requires summary text or a signature"
        )));
    }
    let mut block = json!({"type":"thinking","thinking":text});
    if !signature.is_empty() {
        block["signature"] = json!(signature);
    }
    Ok(block)
}

fn decode_input(
    input: &Value,
    _losses: &mut Vec<Loss>,
    raw_arguments: &[Option<String>],
) -> Result<Vec<Value>, Error> {
    if let Some(text) = input.as_str() {
        return Ok(vec![
            json!({"role":"user","content":[{"type":"text","text":text}]}),
        ]);
    }
    let items = input
        .as_array()
        .ok_or_else(|| Error::new("interactions: unsupported input"))?;
    if items
        .first()
        .and_then(|item| item.get("type"))
        .and_then(Value::as_str)
        == Some("user_input")
        || items
            .first()
            .and_then(|item| item.get("type"))
            .and_then(Value::as_str)
            == Some("function_call")
    {
        let mut messages = Vec::new();
        for (index, item) in items.iter().enumerate() {
            match item.get("type").and_then(Value::as_str) {
                Some("user_input") => messages.push(json!({"role":"user","content":[{"type":"text","text":item["content"][0]["text"]}]})) ,
                Some("thought") => messages.push(json!({"role":"assistant","content":[decode_thought(item, &format!("input[{index}]"), _losses)?]})),
                Some("function_call") => {
                    if !item["arguments"].is_object() { return Err(Error::new("interactions: function_call arguments must be an object")); }
                    let arguments = raw_arguments.get(index).and_then(Option::as_ref)
                        .ok_or_else(|| Error::new("interactions: function_call arguments are required"))?;
                    append_tool_block(&mut messages, "assistant", json!({"type":"tool_use","id":item["id"],"name":item["name"],"input":arguments}));
                },
                Some("function_result") => {
                    let text = item.get("result").and_then(Value::as_str).ok_or_else(|| Error::new("interactions: function result must be text"))?;
                    let mut result = json!({"type":"tool_result","tool_use_id":item["call_id"],"content":[{"type":"text","text":text}]});
                    if item.get("is_error") == Some(&json!(true)) { result["is_error"] = json!(true); }
                    append_tool_block(&mut messages, "user", result);
                },
                _ => return Err(Error::new("interactions: unsupported input step")),
            }
        }
        return Ok(messages);
    }
    let mut blocks = Vec::new();
    for (index, item) in items.iter().enumerate() {
        match item.get("type").and_then(Value::as_str) {
            Some("text") => blocks.push(json!({"type":"text","text":item.get("text").and_then(Value::as_str).ok_or_else(|| Error::new("interactions: text is required"))?})),
            Some("image") if item.get("uri").is_some() => _losses.push(loss(&format!("input[{index}]"), "type", LossReason::UnsupportedSemantic, "Interactions image URI has no supported IR representation")),
            Some("image") => blocks.push(json!({"type":"image","media_type":item.get("mime_type").and_then(Value::as_str).ok_or_else(|| Error::new("interactions: image mime_type is required"))?,"data":item.get("data").and_then(Value::as_str).ok_or_else(|| Error::new("interactions: image data is required"))?})),
            Some("document") => blocks.push(json!({"type":"document","media_type":item["mime_type"],"data":item["data"]})),
            _ => return Err(Error::new("interactions: unsupported input content")),
        }
    }
    Ok(vec![json!({"role":"user","content":blocks})])
}
