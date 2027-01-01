//! Face → IR conversions (spec/12 §4).

use std::collections::{BTreeMap, BTreeSet};

use oxa_ir::{
    Loss, LossReason, Params, Request as IrRequest, Response as IrResponse, StopReason, Usage,
};

use crate::config::Config;
use crate::error::Error;
use crate::normalize::{decode_block, decode_content, decode_system, decode_tool_choice, loss};
use crate::types::{
    ROLE_ASSISTANT, ROLE_SYSTEM, ROLE_USER, Request, Response, STOP_REASON_END_TURN,
    STOP_REASON_MAX_TOKENS, STOP_REASON_REFUSAL, STOP_REASON_STOP_SEQUENCE, STOP_REASON_TOOL_USE,
};

fn is_custom_tool_input_schema(schema: &serde_json::Value) -> bool {
    let Some(obj) = schema.as_object() else {
        return false;
    };
    if obj.get("type").and_then(|v| v.as_str()) != Some("object") {
        return false;
    }
    let Some(props) = obj.get("properties").and_then(|v| v.as_object()) else {
        return false;
    };
    if props.len() != 1 {
        return false;
    }
    let Some(input_prop) = props.get("input").and_then(|v| v.as_object()) else {
        return false;
    };
    input_prop.get("type").and_then(|v| v.as_str()) == Some("string")
}

fn is_server_tool_result_type(kind: &str) -> bool {
    kind.ends_with("_tool_result") && kind != "tool_result"
}

fn content_block_types(content: Option<&crate::types::ContentValue>) -> Option<Vec<String>> {
    match content? {
        crate::types::ContentValue::Blocks(blocks) => {
            Some(blocks.iter().map(|block| block.kind.clone()).collect())
        }
        crate::types::ContentValue::Json(serde_json::Value::Array(items)) => Some(
            items
                .iter()
                .map(|item| {
                    item.get("type")
                        .and_then(serde_json::Value::as_str)
                        .unwrap_or("")
                        .to_string()
                })
                .collect(),
        ),
        _ => None,
    }
}

fn assistant_ends_with_server_tool_result(message: &crate::types::Message) -> bool {
    content_block_types(message.content.as_ref())
        .and_then(|types| types.last().cloned())
        .is_some_and(|kind| is_server_tool_result_type(&kind))
}

fn system_message_is_text_only(message: &crate::types::Message) -> bool {
    match &message.content {
        Some(crate::types::ContentValue::Text(_)) => true,
        Some(_) => content_block_types(message.content.as_ref())
            .is_some_and(|types| types.iter().all(|kind| kind == "text")),
        None => false,
    }
}

/// Converts an Anthropic Messages wire request to the IR (face → IR). The
/// mapping is near-identity: system (string or block array) becomes the IR
/// system, required max_tokens becomes `params.max_tokens`, and
/// temperature/top_p/stop_sequences map 1:1. cache_control annotations have
/// no IR equivalent in v1 and are dropped with unmapped-field losses.
pub fn decode_request(wire: &Request, config: &Config) -> Result<(IrRequest, Vec<Loss>), Error> {
    let mut losses = Vec::new();
    if wire.max_tokens <= 0 {
        return Err(Error::new(
            "anthropic: max_tokens is required and must be positive",
        ));
    }
    let metadata = if let Some(value) = &wire.metadata {
        anthropic_metadata(value, &mut losses)?
    } else {
        None
    };
    let mut req = IrRequest {
        model: config.map_model(&wire.model),
        system: Vec::new(),
        messages: Vec::new(),
        tools: None,
        tool_choice: None,
        params: None,
        metadata,
        native: Vec::new(),
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    let mut declared_tools: BTreeSet<String> = BTreeSet::new();
    let mut custom_tools: BTreeSet<String> = BTreeSet::new();
    let mut native_tools: BTreeSet<String> = BTreeSet::new();
    if let Some(wire_tools) = &wire.tools {
        let mut tools = Vec::with_capacity(wire_tools.len());
        for (index, tool) in wire_tools.iter().enumerate() {
            if tool.name.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: tools[{index}].name cannot be empty"
                )));
            }
            declared_tools.insert(tool.name.clone());

            if let Some(ref t_type) = tool.tool_type
                && !t_type.is_empty()
                && t_type != "function"
                && t_type != "custom"
            {
                native_tools.insert(tool.name.clone());
                let definition = tool
                    .raw_definition
                    .clone()
                    .unwrap_or_else(|| serde_json::to_string(tool).unwrap_or_default());
                tools.push(oxa_ir::Tool {
                    input_schema_raw: None,
                    tool_type: Some(oxa_ir::ToolType::Native),
                    name: tool.name.clone(),
                    description: None,
                    input_schema: None,
                    strict: None,
                    format: None,
                    native: Vec::new(),
                    source: Some(oxa_ir::NATIVE_SOURCE_ANTHROPIC.into()),
                    definition: Some(definition),
                });
                continue;
            }

            let schema_val = tool.input_schema.as_ref().ok_or_else(|| {
                Error::new(format!(
                    "anthropic: tools[{index}].input_schema is required"
                ))
            })?;
            let schema = serde_json::to_string(schema_val).unwrap_or_default();
            crate::normalize::require_json_object(
                &schema,
                &format!("tools[{index}].input_schema"),
            )?;
            let mut native = Vec::new();
            if tool.defer_loading == Some(true) {
                if tool.cache_control.is_some() {
                    return Err(Error::new(format!(
                        "anthropic: tools[{index}]: cannot specify both defer_loading and cache_control"
                    )));
                }
                native.push(oxa_ir::NativeAnnotation {
                    source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
                    kind: oxa_ir::NATIVE_KIND_DEFER_LOADING.into(),
                    value: "true".into(),
                    omission: Some(oxa_ir::NativeOmission {
                        field: "defer_loading".into(),
                        reason: LossReason::Degraded,
                        detail: Some(oxa_ir::DEFER_LOADING_LOSS_DETAIL.into()),
                    }),
                    projection: None,
                });
            } else if let Some(ref cc) = tool.cache_control {
                let path = format!("tools[{index}].cache_control");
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
            if let Some(es) = tool.eager_input_streaming {
                native.push(oxa_ir::NativeAnnotation {
                    source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
                    kind: oxa_ir::NATIVE_KIND_EAGER_INPUT_STREAMING.into(),
                    value: es.to_string(),
                    omission: if es {
                        Some(oxa_ir::NativeOmission {
                            field: "eager_input_streaming".into(),
                            reason: LossReason::Degraded,
                            detail: Some(oxa_ir::EAGER_INPUT_STREAMING_LOSS_DETAIL.into()),
                        })
                    } else {
                        None
                    },
                    projection: None,
                });
            }
            if tool.strict.is_none() && is_custom_tool_input_schema(schema_val) {
                custom_tools.insert(tool.name.clone());
                tools.push(oxa_ir::Tool {
                    input_schema_raw: None,
                    tool_type: Some(oxa_ir::ToolType::Custom),
                    name: tool.name.clone(),
                    description: non_empty(tool.description.clone()),
                    input_schema: None,
                    strict: None,
                    format: None,
                    native,
                    source: None,
                    definition: None,
                });
                continue;
            }
            tools.push(oxa_ir::Tool {
                input_schema_raw: None,
                tool_type: None,
                name: tool.name.clone(),
                description: non_empty(tool.description.clone()),
                input_schema: Some(schema_val.clone()),
                strict: tool.strict,
                format: None,
                native,
                source: None,
                definition: None,
            });
        }
        if !tools.is_empty() {
            req.tools = Some(tools);
        }
    }
    let (choice, choice_losses) =
        decode_tool_choice(wire.tool_choice.as_ref(), &custom_tools, &native_tools)?;
    req.tool_choice = choice;
    losses.extend(choice_losses);
    if let Some(ref tc) = wire.tool_choice
        && let Some(dpu) = tc.disable_parallel_tool_use
    {
        req.native.push(oxa_ir::NativeAnnotation {
            source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.into(),
            kind: oxa_ir::NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE.into(),
            value: if dpu { "true".into() } else { "false".into() },
            omission: Some(oxa_ir::NativeOmission {
                field: "disable_parallel_tool_use".into(),
                reason: LossReason::UnmappedField,
                detail: None,
            }),
            projection: None,
        });
    }

    let (system, system_losses) = decode_system(wire.system.as_ref())?;
    losses.extend(system_losses);
    req.system = system;

    for (i, m) in wire.messages.iter().enumerate() {
        if m.role.as_str() == ROLE_SYSTEM {
            if i == 0 {
                return Err(Error::new(
                    "anthropic: messages[0]: system message cannot appear at messages[0]",
                ));
            }
            let mut last_in_run = i;
            while last_in_run + 1 < wire.messages.len()
                && wire.messages[last_in_run + 1].role.as_str() == ROLE_SYSTEM
            {
                last_in_run += 1;
            }
            let prev = &wire.messages[i - 1];
            let prev_role = prev.role.as_str();
            if prev_role != ROLE_USER && prev_role != ROLE_SYSTEM {
                let text_only = wire.messages[i..=last_in_run]
                    .iter()
                    .all(system_message_is_text_only);
                if prev_role != ROLE_ASSISTANT
                    || !assistant_ends_with_server_tool_result(prev)
                    || !text_only
                {
                    return Err(Error::new(format!(
                        "anthropic: messages[{i}]: system message must follow a user turn"
                    )));
                }
            }
            if last_in_run + 1 < wire.messages.len() {
                let next_role = wire.messages[last_in_run + 1].role.as_str();
                if next_role != ROLE_ASSISTANT {
                    return Err(Error::new(format!(
                        "anthropic: messages[{i}]: system message must be followed by an assistant turn or be the last message"
                    )));
                }
            }
        }
    }

    let mut custom_call_ids = BTreeSet::new();
    for (index, message) in wire.messages.iter().enumerate() {
        if let Some(crate::types::ContentValue::Blocks(blocks)) = &message.content {
            for (j, block) in blocks.iter().enumerate() {
                if block.kind == "compaction" && (index != 0 || j != 0) {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content[{j}]: compaction must be the first block of the first message"
                    )));
                }
            }
        }
        if message.role.as_str() == ROLE_SYSTEM {
            if message.clear_at.is_some() {
                losses.push(loss(
                    format!("messages[{index}].clear_at"),
                    "clear_at",
                    LossReason::UnmappedField,
                    "Anthropic system message clear_at has no IR equivalent",
                ));
            }
            if message.output_config.is_some() {
                losses.push(loss(
                    format!("messages[{index}].output_config"),
                    "output_config",
                    LossReason::UnmappedField,
                    "Anthropic per-message output_config has no IR equivalent",
                ));
            }
            if let Some(crate::types::ContentValue::Blocks(blocks)) = &message.content
                && blocks
                    .iter()
                    .any(|b| matches!(b.kind.as_str(), "tool_addition" | "tool_removal"))
            {
                let mut parts = Vec::with_capacity(blocks.len());
                for (j, block) in blocks.iter().enumerate() {
                    let path = format!("messages[{index}].content[{j}]");
                    match block.kind.as_str() {
                        "text" => parts.push(oxa_ir::ToolChangePart::Text {
                            text: block.text.clone(),
                            native: crate::tool_change::cache_annotation(
                                block.cache_control.as_ref(),
                                &format!("{path}.cache_control"),
                                &mut losses,
                            ),
                        }),
                        "tool_addition" | "tool_removal" => {
                            let (change, change_losses) =
                                crate::tool_change::decode_change(block, &path)?;
                            losses.extend(change_losses);
                            if let Some(tool) = &change.tool {
                                declared_tools.insert(tool.name.clone());
                                if tool.tool_type == Some(oxa_ir::ToolType::Custom) {
                                    custom_tools.insert(tool.name.clone());
                                } else {
                                    custom_tools.remove(&tool.name);
                                }
                            }
                            parts.push(oxa_ir::ToolChangePart::Change {
                                change: Box::new(change),
                            });
                        }
                        _ => {
                            return Err(Error::new(format!(
                                "anthropic: {path}: unsupported system content type {:?}",
                                block.kind
                            )));
                        }
                    }
                }
                req.tool_change_groups.push(oxa_ir::ToolChangeGroup {
                    message_index: req.messages.len(),
                    content_index: -1,
                    parts,
                    id: None,
                    extra: None,
                });
                continue;
            }
            losses.push(loss(
                format!("messages[{index}].role"),
                "role",
                LossReason::Degraded,
                "Anthropic mid-conversation system message is carried as request-level system content; mid-conversation position is not preserved.",
            ));
            let Some(content) = message.content.as_ref() else {
                return Err(Error::new(format!(
                    "anthropic: messages[{index}]: content is missing"
                )));
            };
            match content {
                crate::types::ContentValue::Null => {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content must not be null"
                    )));
                }
                crate::types::ContentValue::Text(text) => {
                    req.system.push(oxa_ir::SystemBlock::Text {
                        text: text.clone(),
                        role: String::new(),
                        native: Vec::new(),
                    });
                }
                crate::types::ContentValue::Json(_) => {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content must not be a JSON value"
                    )));
                }
                crate::types::ContentValue::Blocks(blocks) => {
                    for (j, b) in blocks.iter().enumerate() {
                        if b.kind != crate::types::BLOCK_TYPE_TEXT {
                            return Err(Error::new(format!(
                                "anthropic: messages[{index}]: system content must be text"
                            )));
                        }
                        let mut nat = Vec::new();
                        if let Some(cc) = &b.cache_control {
                            let (canon, l) = crate::native::parse_cache_control(
                                cc,
                                &format!("messages[{index}].content[{j}].cache_control"),
                            );
                            if let Some(l) = l {
                                losses.push(l);
                            }
                            if let Some(canon) = canon {
                                nat.push(oxa_ir::NativeAnnotation {
                                    source: oxa_ir::NATIVE_SOURCE_ANTHROPIC.to_string(),
                                    kind: oxa_ir::NATIVE_KIND_CACHE_CONTROL.to_string(),
                                    value: canon,
                                    omission: Some(oxa_ir::NativeOmission {
                                        field: "cache_control".to_string(),
                                        reason: LossReason::UnmappedField,
                                        detail: Some(
                                            crate::native::CACHE_CONTROL_LOSS_DETAIL.to_string(),
                                        ),
                                    }),
                                    projection: None,
                                });
                            }
                        }
                        req.system.push(oxa_ir::SystemBlock::Text {
                            text: b.text.clone(),
                            role: String::new(),
                            native: nat,
                        });
                    }
                }
            }
            continue;
        }

        let role = match message.role.as_str() {
            ROLE_USER => oxa_ir::Role::User,
            ROLE_ASSISTANT => oxa_ir::Role::Assistant,
            other => {
                return Err(Error::new(format!(
                    "anthropic: messages[{index}]: unknown role {other:?}"
                )));
            }
        };
        if role == oxa_ir::Role::User
            && let Some(crate::types::ContentValue::Blocks(blocks)) = &message.content
        {
            for (j, b) in blocks.iter().enumerate() {
                if b.kind == crate::types::BLOCK_TYPE_REDACTED_THINKING {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content[{j}]: redacted_thinking is not permitted in user messages"
                    )));
                }
                if b.kind == crate::types::BLOCK_TYPE_TEXT
                    && b.citations.as_ref().is_some_and(|c| {
                        !c.is_null() && c.as_array().is_some_and(|a| !a.is_empty())
                    })
                {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content[{j}].citations: citations are not permitted on user text blocks"
                    )));
                }
            }
        }
        let (blocks, block_losses) = decode_content(
            message.content.as_ref(),
            &format!("messages[{index}].content"),
            &custom_tools,
            &mut custom_call_ids,
            &declared_tools,
            true,
            false,
        )?;
        losses.extend(block_losses);
        req.messages.push(oxa_ir::Message {
            role,
            content: blocks,
        });
    }
    if req.messages.is_empty() {
        return Err(Error::new("anthropic: request carries no messages"));
    }

    let stop = wire
        .stop_sequences
        .clone()
        .filter(|sequences| !sequences.is_empty());
    let params = Params {
        temperature: wire.temperature,
        top_p: wire.top_p,
        max_tokens: Some(wire.max_tokens),
        stop_sequences: stop,
        reasoning_effort: None,
        verbosity: None,
        response_format: None,
        logprobs: None,
        top_logprobs: None,
    };
    req.params = Some(params);
    let nat_losses = crate::native::decode_request_native(wire, &mut req)?;
    losses.extend(nat_losses);
    oxa_ir::validate_async_tool_pairing(&req).map_err(|e| Error::new(format!("anthropic: {e}")))?;
    Ok((req, losses))
}

fn non_empty(value: String) -> Option<String> {
    if value.is_empty() { None } else { Some(value) }
}

/// [`decode_response`] plus the non-document `anthropic` bindings of every
/// signed `thinking` block at its final IR position (spec/01 §3.10). The IR
/// response and losses are unchanged.
pub fn decode_response_with_signature_bindings(
    wire: &Response,
    config: &Config,
) -> Result<(IrResponse, Vec<oxa_ir::SignatureBinding>, Vec<Loss>), Error> {
    let (response, losses) = decode_response(wire, config)?;
    let bindings =
        oxa_ir::response_signature_bindings(&response, oxa_ir::SignatureOrigin::Anthropic);
    Ok((response, bindings, losses))
}

/// Converts an Anthropic Messages wire response to the IR (face → IR). Text,
/// image, and tool_use blocks map near-identically; stop_reason maps by value
/// (stop_sequence also carries the matched sequence), and usage maps 1:1. The
/// envelope fields type and role are exempt from losses
/// (vectors/README.md loss conventions).
pub fn decode_response(wire: &Response, config: &Config) -> Result<(IrResponse, Vec<Loss>), Error> {
    let mut losses = Vec::new();
    let mut content = Vec::new();
    for (index, block) in wire.content.iter().enumerate() {
        let (decoded, block_losses, mapped) = decode_block(
            block,
            &format!("content[{index}]"),
            &BTreeSet::new(),
            &mut BTreeSet::new(),
            &BTreeSet::new(),
            false,
            false,
        )?;
        if mapped {
            content.extend(decoded);
        }
        losses.extend(block_losses);
    }
    let (stop, stop_loss) = decode_stop_reason(&wire.stop_reason)?;
    if let Some(stop_loss) = stop_loss {
        losses.push(stop_loss);
    }
    let mut resumption: Option<oxa_ir::Resumption> = None;
    if let Some(ref details) = wire.stop_details
        && let Some(ref raw_resumption) = details.resumption
    {
        let Some(obj) = raw_resumption.as_object() else {
            return Err(Error::new(
                "anthropic: stop_details.resumption must be an object",
            ));
        };
        let Some(kind) = obj
            .get("type")
            .and_then(serde_json::Value::as_str)
            .filter(|value| !value.is_empty())
        else {
            return Err(Error::new(
                "anthropic: stop_details.resumption.type must be a non-empty string",
            ));
        };
        let token = match obj.get("token") {
            None | Some(serde_json::Value::Null) => None,
            Some(serde_json::Value::String(value)) => Some(value.clone()),
            Some(_) => {
                return Err(Error::new(
                    "anthropic: stop_details.resumption.token must be a string or null",
                ));
            }
        };
        if kind != "available" && kind != "unavailable" && kind != "available_on_other_model" {
            losses.push(Loss {
                path: "stop_details.resumption.type".into(),
                field: "type".into(),
                reason: LossReason::UnmappedValue,
                detail: oxa_ir::RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL.into(),
            });
        }
        resumption = Some(oxa_ir::Resumption {
            kind: kind.to_string(),
            token,
        });
    }
    if wire.incomplete_content.is_some() {
        losses.push(Loss {
            path: "incomplete_content".into(),
            field: "incomplete_content".into(),
            reason: LossReason::UnmappedField,
            detail: oxa_ir::INCOMPLETE_CONTENT_LOSS_DETAIL.into(),
        });
    }
    if stop == StopReason::Refusal
        && let Some(ref details) = wire.stop_details
        && details.kind == "refusal"
    {
        let expl = details.explanation.as_deref().unwrap_or_default();
        let has_expl = !expl.is_empty();
        let has_cat = details.category.as_deref().is_some_and(|c| !c.is_empty());
        if has_expl || has_cat {
            content.push(oxa_ir::Block::Refusal {
                refusal: expl.to_string(),
                category: details.category.clone().filter(|c| !c.is_empty()),
                native: Vec::new(),
                phase: None,
            });
        }
    }
    let usage = wire
        .usage
        .as_ref()
        .map(|usage| Usage {
            input_tokens: usage.input_tokens,
            output_tokens: usage.output_tokens,
            cache_creation_input_tokens: usage.cache_creation_input_tokens,
            cache_read_input_tokens: usage.cache_read_input_tokens,
            ..Usage::default()
        })
        .unwrap_or_default();
    oxa_ir::validate_usage(&usage).map_err(|error| Error::new(format!("anthropic: {error}")))?;
    let resp = IrResponse {
        id: wire.id.clone(),
        model: config.map_model(&wire.model),
        content,
        stop_reason: stop,
        stop_sequence: non_empty(wire.stop_sequence.clone()),
        usage,
        resumption,
        resumption: None,
    };
    Ok((resp, losses))
}

pub(crate) fn decode_stop_reason(stop: &str) -> Result<(StopReason, Option<Loss>), Error> {
    match stop {
        STOP_REASON_END_TURN => Ok((StopReason::EndTurn, None)),
        STOP_REASON_MAX_TOKENS => Ok((StopReason::MaxTokens, None)),
        STOP_REASON_STOP_SEQUENCE => Ok((StopReason::StopSequence, None)),
        STOP_REASON_TOOL_USE => Ok((StopReason::ToolUse, None)),
        STOP_REASON_REFUSAL => Ok((StopReason::Refusal, None)),
        "" => Err(Error::new("anthropic: stop_reason is missing")),
        other => Ok((
            StopReason::Other,
            Some(loss(
                "stop_reason",
                "stop_reason",
                LossReason::UnmappedValue,
                format!("Anthropic stop_reason {other:?} has no IR equivalent"),
            )),
        )),
    }
}

fn anthropic_metadata(
    value: &serde_json::Value,
    losses: &mut Vec<Loss>,
) -> Result<Option<BTreeMap<String, String>>, Error> {
    if value.is_null() {
        return Ok(None);
    }
    let Some(object) = value.as_object() else {
        return Err(Error::new("anthropic: metadata must be an object"));
    };
    let mut user_id = None;
    for (key, item) in object {
        if key.is_empty() {
            return Err(Error::new("anthropic: metadata key cannot be empty"));
        }
        if key != "user_id" {
            losses.push(loss(
                format!("metadata.{key}"),
                key,
                LossReason::UnmappedField,
                "Anthropic request metadata only preserves user_id; this key is dropped.",
            ));
            continue;
        }
        let Some(text) = item.as_str() else {
            return Err(Error::new("anthropic: metadata.user_id must be a string"));
        };
        user_id = Some(text.to_string());
    }
    Ok(user_id.map(|value| BTreeMap::from([("user_id".to_string(), value)])))
}
