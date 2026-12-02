//! Interactions API conversion (spec/22).

#[path = "interactions_stream.rs"]
mod stream_impl;
pub use stream_impl::{StreamDecoder, StreamEncoder};

use crate::{Config, Error};
use oxa_ir::{Loss, LossReason, Request, Response};
use serde_json::{Value, json};

/// Decode an Interactions request containing a single text input.
pub fn decode_request_json(raw: &str, config: &Config) -> Result<(Request, Vec<Loss>), Error> {
    let wire: Value = serde_json::from_str(raw)?;
    let object = wire.as_object().ok_or_else(|| Error::new("interactions: request must be an object"))?;
    let model = object.get("model").and_then(Value::as_str).filter(|s| !s.is_empty())
        .ok_or_else(|| Error::new("interactions: request model is required"))?;
    let input = object.get("input").ok_or_else(|| Error::new("interactions: input is required"))?;
    let mut losses = Vec::new();
    let messages = decode_input(input, &mut losses)?;
    let mut result = json!({"model": config.map_model(model), "messages": messages});
    if let Some(instruction) = object.get("system_instruction") {
        let text = instruction.as_str().ok_or_else(|| Error::new("interactions: system_instruction must be a string"))?;
        result["system"] = json!([{"type": "text", "text": text}]);
    }
    if let Some(config) = object.get("generation_config") {
        let generation = config.as_object().ok_or_else(|| Error::new("interactions: generation_config must be an object"))?;
        let mut params = serde_json::Map::new();
        for (source, target) in [("temperature", "temperature"), ("top_p", "top_p"), ("max_output_tokens", "max_tokens"), ("stop_sequences", "stop_sequences")] {
            if let Some(value) = generation.get(source) {
                params.insert(target.to_string(), value.clone());
            }
        }
        if let Some(choice) = generation.get("tool_choice") {
            let mode = choice.as_str().unwrap_or("object");
            if matches!(mode, "auto" | "any" | "none") { result["tool_choice"] = json!({"mode": mode}); }
            else { losses.push(loss("generation_config.tool_choice", "tool_choice", LossReason::Degraded, if mode == "validated" { "validated tool choice degrades to auto" } else { "allowed tools degrade to auto" })); result["tool_choice"] = json!({"mode":"auto"}); }
        }
        for key in generation.keys() {
            if !matches!(key.as_str(), "temperature" | "top_p" | "max_output_tokens" | "stop_sequences" | "tool_choice") {
                losses.push(loss(&format!("generation_config.{key}"), key, LossReason::UnmappedField, &format!("Interactions {key} has no IR equivalent")));
            }
        }
        if !params.is_empty() { result["params"] = Value::Object(params); }
    }
    if let Some(tools) = object.get("tools") {
        let mut decoded = Vec::new();
        for tool in tools.as_array().ok_or_else(|| Error::new("interactions: tools must be an array"))? {
            if tool.get("type").and_then(Value::as_str) != Some("function") {
                return Err(Error::new("interactions: unsupported tool"));
            }
            decoded.push(json!({"name": tool["name"], "description": tool["description"], "input_schema": tool["parameters"]}));
        }
        result["tools"] = Value::Array(decoded);
    }
    if let Some(previous) = object.get("previous_interaction_id").and_then(Value::as_str) {
        result["native"] = json!([{"source":"google","kind":"previous_interaction_id","value":serde_json::to_string(previous)?,"omission":{"field":"previous_interaction_id","reason":"unsupported-semantic","detail":"Interactions previous_interaction_id has no target equivalent"}}]);
        losses.push(Loss { path: "previous_interaction_id".into(), field: "previous_interaction_id".into(), reason: LossReason::UnsupportedSemantic, detail: "Interactions previous_interaction_id does not include conversation history".into() });
    }
    if object.contains_key("store") { losses.push(loss("store", "store", LossReason::UnmappedField, "Interactions store has no IR equivalent")); }
    if let Some(format) = object.get("response_format") {
        if format.get("type").and_then(Value::as_str) == Some("text") && format.get("mime_type").and_then(Value::as_str) == Some("application/json") {
            result["params"]["response_format"] = if format.get("schema").is_some() { json!({"type":"json_schema","schema":format["schema"]}) } else { json!({"type":"json_object"}) };
        }
    }
    for key in object.keys() {
        if !matches!(key.as_str(), "model" | "input" | "system_instruction" | "generation_config" | "tools" | "previous_interaction_id" | "store" | "response_format") {
            losses.push(loss(key, key, LossReason::UnmappedField, &format!("Interactions {key} has no IR equivalent")));
        }
    }
    let request = serde_json::from_value(result)?;
    Ok((request, losses))
}

fn loss(path: &str, field: &str, reason: LossReason, detail: &str) -> Loss {
    Loss { path: path.into(), field: field.into(), reason, detail: detail.into() }
}

pub fn decode_response_json(raw: &str, config: &Config) -> Result<(Response, Vec<Loss>), Error> {
    let wire: Value = serde_json::from_str(raw)?;
    let object = wire.as_object().ok_or_else(|| Error::new("interactions: response must be an object"))?;
    let mut losses = Vec::new();
    let mut content = Vec::new();
    let mut calls = 0;
    if let Some(steps) = object.get("steps").and_then(Value::as_array) {
        for (index, step) in steps.iter().enumerate() {
            match step.get("type").and_then(Value::as_str) {
                Some("model_output") => content.push(json!({"type":"text","text":step["content"][0]["text"]})),
                Some("google_search_call") | Some("google_search_result") => losses.push(loss(&format!("steps[{index}]"), "type", LossReason::UnsupportedSemantic, "Interactions server tool step has no IR equivalent")),
                Some("function_call") => { calls += 1; content.push(json!({"type":"tool_use","id":step["id"],"name":step["name"],"input":step["arguments"].to_string()})); }
                _ => return Err(Error::new("interactions: unsupported response step")),
            }
        }
    }
    let status = object.get("status").and_then(Value::as_str).unwrap_or("");
    let stop = match status { "completed" => "end_turn", "requires_action" => "tool_use", "incomplete" | "failed" | "cancelled" | "budget_exceeded" => { losses.push(loss("status", "status", LossReason::UnmappedValue, &format!("unmapped interaction status {status}"))); "other" } other => return Err(Error::new(format!("interactions: status {other} is not supported"))) };
    let usage = object.get("usage");
    if usage.and_then(|item| item.get("total_thought_tokens")).is_some() { losses.push(loss("usage.total_thought_tokens", "total_thought_tokens", LossReason::UnmappedField, "Interactions total_thought_tokens has no confirmed IR equivalent")); }
    let response = serde_json::from_value(json!({"id": object["id"], "model": config.map_model(object["model"].as_str().unwrap_or("")), "content": content, "stop_reason": stop, "usage": {"input_tokens": usage.and_then(|item| item.get("total_input_tokens")).and_then(Value::as_i64).unwrap_or(0), "output_tokens": usage.and_then(|item| item.get("total_output_tokens")).and_then(Value::as_i64).unwrap_or(0)}}))?;
    let _ = calls;
    Ok((response, losses))
}

pub fn encode_request_json(request: &Request, _config: &Config) -> Result<(String, Vec<Loss>), Error> {
    let value = serde_json::to_value(request)?;
    let mut steps = Vec::new();
    for message in value["messages"].as_array().unwrap_or(&Vec::new()) {
        let role = message["role"].as_str().unwrap_or("");
        let mut content = Vec::new();
        for block in message["content"].as_array().unwrap_or(&Vec::new()) {
            match block["type"].as_str() {
                Some("text") if role == "user" => content.push(json!({"type":"text","text":block["text"]})),
                Some("image") => content.push(json!({"type":"image","mime_type":block["media_type"],"data":block["data"]})),
                Some("document") => content.push(json!({"type":"document","mime_type":block["media_type"],"data":block["data"]})),
                Some("text") => { if !content.is_empty() { steps.push(json!({"type":"user_input","content":content})); content = Vec::new(); } steps.push(json!({"type":"model_output","content":[{"type":"text","text":block["text"]}] })); }
                Some("tool_use") => steps.push(json!({"type":"function_call","id":block["id"],"name":block["name"],"arguments":serde_json::from_str::<Value>(block["input"].as_str().unwrap_or("{}")).unwrap_or(json!({}))})),
                Some("tool_result") => { if !content.is_empty() { steps.push(json!({"type":"user_input","content":content})); content = Vec::new(); } steps.push(json!({"type":"function_result","call_id":block["tool_use_id"],"result":block["content"][0]["text"]})); }
                _ => {}
            }
        }
        if !content.is_empty() { steps.push(json!({"type":"user_input","content":content})); }
    }
    let mut out = json!({"model": value["model"], "input": steps});
    if value.get("system").and_then(Value::as_array).is_some() { out["system_instruction"] = value["system"][0]["text"].clone(); }
    if let Some(params) = value.get("params") { let mut generation = serde_json::Map::new(); for (source, target) in [("temperature","temperature"),("top_p","top_p"),("max_tokens","max_output_tokens"),("stop_sequences","stop_sequences")] { if params.get(source).is_some() { generation.insert(target.into(), params[source].clone()); } } if !generation.is_empty() { out["generation_config"] = Value::Object(generation); } }
    Ok((out.to_string(), Vec::new()))
}

pub fn encode_response_json(response: &Response, _config: &Config) -> Result<(String, Vec<Loss>), Error> {
    if response.stop_reason == oxa_ir::StopReason::MaxTokens || response.stop_reason == oxa_ir::StopReason::Other { return Err(Error::new(format!("interactions: stop reason {} cannot be encoded", serde_json::to_value(response.stop_reason)?))); }
    let value = serde_json::to_value(response)?;
    let status = if response.stop_reason == oxa_ir::StopReason::ToolUse { "requires_action" } else { "completed" };
    let mut steps = Vec::new();
    let mut content = Vec::new();
    for block in value["content"].as_array().unwrap_or(&Vec::new()) {
        if block["type"] == "text" { content.push(json!({"type":"text","text":block["text"]})); }
    }
    if !content.is_empty() { steps.push(json!({"type":"model_output","content":content})); }
    Ok((json!({"id":value["id"],"model":value["model"],"status":status,"steps":steps,"usage":{"total_input_tokens":value["usage"]["input_tokens"],"total_output_tokens":value["usage"]["output_tokens"]}}).to_string(), Vec::new()))
}

fn decode_input(input: &Value, _losses: &mut Vec<Loss>) -> Result<Vec<Value>, Error> {
    if let Some(text) = input.as_str() {
        return Ok(vec![json!({"role":"user","content":[{"type":"text","text":text}]})]);
    }
    let items = input.as_array().ok_or_else(|| Error::new("interactions: unsupported input"))?;
    if items.first().and_then(|item| item.get("type")).and_then(Value::as_str) == Some("user_input")
        || items.first().and_then(|item| item.get("type")).and_then(Value::as_str) == Some("function_call")
    {
        let mut messages = Vec::new();
        for item in items {
            match item.get("type").and_then(Value::as_str) {
                Some("user_input") => messages.push(json!({"role":"user","content":[{"type":"text","text":item["content"][0]["text"]}]})) ,
                Some("thought") => messages.push(json!({"role":"assistant","content":[{"type":"thinking","thinking":item["summary"][0]["text"],"signature":item["signature"]}]})),
                Some("function_call") => messages.push(json!({"role":"assistant","content":[{"type":"tool_use","id":item["id"],"name":item["name"],"input":item["arguments"].to_string()}]})),
                Some("function_result") => messages.push(json!({"role":"user","content":[{"type":"tool_result","tool_use_id":item["call_id"],"content":[{"type":"text","text":item["result"]}]}]})),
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
