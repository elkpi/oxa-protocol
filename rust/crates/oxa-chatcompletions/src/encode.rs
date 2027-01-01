//! IR → face conversions (spec/10 §4).

use oxa_ir::{
    Block, Loss, LossReason, ReasoningEffort, Request as IrRequest, Response as IrResponse,
    ResponseFormat, StopReason, Terminal, TerminalCategory, Usage, WebCitation,
    classify_tool_calls, terminal_not_encodable_loss, validate_terminal,
};
use serde_json::Value;

use crate::config::Config;
use crate::error::Error;
use crate::normalize::{
    encode_assistant_message, encode_tool_choice, encode_tool_result, encode_user_content, loss,
};
use crate::types::{
    Choice, CompletionTokensDetailsWire, ContentValue, FINISH_REASON_CONTENT_FILTER,
    FINISH_REASON_LENGTH, FINISH_REASON_STOP, FINISH_REASON_TOOL_CALLS, FunctionWire, Message,
    OBJECT_CHAT_COMPLETION, PromptTokensDetailsWire, ROLE_SYSTEM, ROLE_USER, Request, Response,
    TOOL_TYPE_FUNCTION, ToolWire, UsageWire,
};

type StrictEncodeWithPlan = (Option<Request>, Vec<Loss>, Option<IrRequest>);

/// Strict-encoding helper that retains the planned request for JSON splices.
fn encode_request_strict_with_plan(
    req: &IrRequest,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<StrictEncodeWithPlan, Error> {
    // N-SC-12: a structural error from the default encoder outranks a schema refusal.
    encode_request(req, config)?;
    let plan = plan_strict(req, config, schema_fallback_name)?;
    let Some(planned) = plan.request else {
        return Ok((None, plan.losses, None));
    };
    let (wire, losses) = encode_request(&planned, config)?;
    Ok((Some(wire), losses, Some(planned)))
}

/// [`encode_request`] with strict schema handling (spec/24 N-SC-2). A refusal
/// returns no request and only its refusal losses; `Err` is reserved for
/// structural errors. `schema_fallback_name` names an anonymous json_schema
/// response format when it is non-empty.
pub fn encode_request_strict_schema(
    req: &IrRequest,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<(Option<Request>, Vec<Loss>), Error> {
    let (wire, losses, _) = encode_request_strict_with_plan(req, config, schema_fallback_name)?;
    Ok((wire, losses))
}

/// [`encode_request_strict_schema`] rendered to JSON text. Schemas keep their
/// verified source bytes on the wire (N-SC-13): the typed `Request` carries
/// parsed values whose spelling serde normalizes, so this entry splices each
/// planned schema text back into the document.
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
    let text = splice_chat_schema_text(&planned, text)?;
    Ok((Some(text), losses))
}

/// Writes each planned tool schema's and the response format's verified
/// source text back into the rendered document (N-SC-13).
fn splice_chat_schema_text(planned: &IrRequest, text: String) -> Result<String, Error> {
    let mut splices = Vec::new();
    let name_steps = [
        oxa_ir::WirePath::key("function"),
        oxa_ir::WirePath::key("name"),
    ];
    let schema_steps = [
        oxa_ir::WirePath::key("function"),
        oxa_ir::WirePath::key("parameters"),
    ];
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
    let mut text = oxa_ir::splice_named_tool_schemas(text, &name_steps, &splices)
        .map_err(|error| Error::new(format!("chatcompletions: {error}")))?;
    if let Some(oxa_ir::ResponseFormat::JsonSchema {
        schema, schema_raw, ..
    }) = planned
        .params
        .as_ref()
        .and_then(|params| params.response_format.as_ref())
    {
        text = oxa_ir::insert_schema_raw_wire(
            text,
            &[
                oxa_ir::WirePath::key("response_format"),
                oxa_ir::WirePath::key("json_schema"),
                oxa_ir::WirePath::key("schema"),
            ],
            &serde_json::Value::Object(schema.clone()),
            schema_raw.as_deref(),
        )
        .map_err(|error| Error::new(error.to_string()))?;
    }
    Ok(text)
}

/// [`encode_request_strict_schema`] under checked signature replay
/// (spec/01 §3.10). The gate participates on both the N-SC-12 structural
/// probe and the planned encode; schema handling is unchanged.
pub fn encode_request_strict_schema_with_signatures(
    req: &IrRequest,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<(Option<Request>, Vec<Loss>), Error> {
    oxa_ir::encode_strict_request_with_signatures(
        req,
        options,
        oxa_ir::SignatureTarget {
            origin: oxa_ir::SignatureOrigin::GenerateContent,
            name: "chatcompletions",
        },
        |planned| plan_strict(planned, config, schema_fallback_name),
        |gate| encode_request_impl(req, config, gate).map(|_| ()),
        |planned, _plan, gate| encode_request_impl(planned, config, gate),
        |err| Error::new(err.to_string()),
    )
}

/// [`encode_request_json_strict_schema`] under checked signature replay.
pub fn encode_request_json_strict_schema_with_signatures(
    req: &IrRequest,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
    schema_fallback_name: &str,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    oxa_ir::encode_strict_request_with_signatures(
        req,
        options,
        oxa_ir::SignatureTarget {
            origin: oxa_ir::SignatureOrigin::GenerateContent,
            name: "chatcompletions",
        },
        |planned| plan_strict(planned, config, schema_fallback_name),
        |gate| encode_request_impl(req, config, gate).map(|_| ()),
        |planned, _plan, gate| {
            let (wire, losses) = encode_request_impl(planned, config, gate)?;
            let text =
                serde_json::to_string(&wire).map_err(|error| Error::new(error.to_string()))?;
            let text = splice_chat_schema_text(planned, text)?;
            Ok((text, losses))
        },
        |err| Error::new(err.to_string()),
    )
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
            anonymous_name_loss_detail: "Chat Completions requires a non-empty schema name"
                .to_string(),
            host_schema: if config.host_schema_validation {
                oxa_ir::SCHEMA_HOST_OPENAI_STRICT.to_string()
            } else {
                String::new()
            },
        },
    )
    .map_err(|err| Error::new(format!("chatcompletions: {err}")))
}

/// Converts an IR request to a Chat Completions wire request (IR → face).
/// System content renders as one leading system message; text content remains
/// a string while image input renders as content parts.
pub fn encode_request(req: &IrRequest, config: &Config) -> Result<(Request, Vec<Loss>), Error> {
    encode_request_impl(req, config, None)
}

/// [`encode_request`] under checked signature replay (spec/01 §3.10). The
/// gate participates only where [`Config::gemini_compat_output`] is enabled;
/// every other host keeps its legacy loss.
pub fn encode_request_with_signatures(
    req: &IrRequest,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(Request, Vec<Loss>), Error> {
    let gate = options
        .request_gate(
            req,
            oxa_ir::SignatureOrigin::GenerateContent,
            "chatcompletions",
        )
        .map_err(|err| Error::new(err.to_string()))?;
    encode_request_impl(req, config, gate.as_ref())
}

/// Renders [`encode_request_with_signatures`] as JSON text. The response
/// format schema keeps its verified source bytes and sidecar check, exactly
/// like the strict JSON entry (spec/01 §3.7.1).
pub fn encode_request_json_with_signatures(
    req: &IrRequest,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    let (wire, losses) = encode_request_with_signatures(req, options, config)?;
    let out = serde_json::to_string(&wire).map_err(|err| Error::new(err.to_string()))?;
    if let Some(oxa_ir::ResponseFormat::JsonSchema {
        schema, schema_raw, ..
    }) = req
        .params
        .as_ref()
        .and_then(|params| params.response_format.as_ref())
        && wire.response_format.is_some()
    {
        let out = oxa_ir::insert_schema_raw_wire(
            out,
            &[
                oxa_ir::WirePath::key("response_format"),
                oxa_ir::WirePath::key("json_schema"),
                oxa_ir::WirePath::key("schema"),
            ],
            &serde_json::Value::Object(schema.clone()),
            schema_raw.as_deref(),
        )
        .map_err(|error| Error::new(error.to_string()))?;
        return Ok((out, losses));
    }
    Ok((out, losses))
}

fn encode_request_impl(
    req: &IrRequest,
    config: &Config,
    signature_gate: Option<&oxa_ir::SignatureGate>,
) -> Result<(Request, Vec<Loss>), Error> {
    if oxa_ir::has_running_tool_results(req) {
        return Err(Error::new(
            "chatcompletions: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)",
        ));
    }
    oxa_ir::validate_tool_availability(req).map_err(|e| Error::new(e.to_string()))?;
    for tool in req.tools.iter().flatten() {
        tool.validate_strict().map_err(Error::new)?;
    }
    let mut losses = Vec::new();
    for (i, _item) in req.compaction_items.iter().enumerate() {
        losses.push(loss(
            format!("compaction_items[{i}]"),
            "type",
            LossReason::UnsupportedSemantic,
            oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
        ));
    }
    for (i, group) in req.tool_change_groups.iter().enumerate() {
        if group.parts.is_empty() {
            losses.push(loss(
                format!("tool_change_groups[{i}]"),
                "tools",
                LossReason::UnsupportedSemantic,
                "empty positional tool group cannot be represented on the target face",
            ));
        }
        for (j, part) in group.parts.iter().enumerate() {
            let is_text = matches!(part, oxa_ir::ToolChangePart::Text { .. });
            losses.push(loss(
                format!("tool_change_groups[{i}].parts[{j}]"),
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
    if let Some(metadata) = &req.metadata
        && metadata.keys().any(String::is_empty)
    {
        return Err(Error::new("chatcompletions: metadata key cannot be empty"));
    }
    let mut out = Request {
        model: config.map_model(&req.model),
        metadata: req
            .metadata
            .as_ref()
            .filter(|metadata| !metadata.is_empty())
            .map(|metadata| {
                serde_json::Value::Object(
                    metadata
                        .iter()
                        .map(|(key, value)| (key.clone(), serde_json::Value::String(value.clone())))
                        .collect(),
                )
            }),
        ..Request::default()
    };
    if let Some(tools) = &req.tools {
        let mut supported = Vec::new();
        for (index, tool) in tools.iter().enumerate() {
            if tool.tool_type == Some(oxa_ir::ToolType::Custom) {
                let fmt = tool
                    .format
                    .as_ref()
                    .map(|f| crate::types::CustomFormatWire {
                        kind: f.format_type.clone(),
                        syntax: f.syntax.clone(),
                        definition: f.definition.clone(),
                    });
                supported.push(ToolWire {
                    kind: crate::types::TOOL_TYPE_CUSTOM.to_string(),
                    function: None,
                    custom: Some(crate::types::CustomToolWire {
                        name: tool.name.clone(),
                        description: tool.description.clone(),
                        format: fmt,
                    }),
                });
                continue;
            }
            if tool.tool_type == Some(oxa_ir::ToolType::Native) {
                let source = tool.source.as_deref().unwrap_or_default();
                losses.push(loss(
                    format!("tools[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!("native tool \"{}\" from \"{source}\" cannot be represented by the target protocol", tool.name),
                ));
                continue;
            }
            if tool.tool_type == Some(oxa_ir::ToolType::ApplyPatch) {
                losses.push(loss(
                    format!("tools[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    "apply_patch tool declarations are not implemented by this Chat Completions profile",
                ));
                continue;
            }
            supported.push(ToolWire {
                kind: TOOL_TYPE_FUNCTION.to_string(),
                function: Some(FunctionWire {
                    name: tool.name.clone(),
                    description: tool.description.clone().unwrap_or_default(),
                    parameters: non_null(
                        tool.input_schema
                            .as_ref()
                            .unwrap_or(&serde_json::Value::Null),
                    ),
                    arguments: String::new(),
                    strict: tool.strict,
                }),
                custom: None,
            });
        }
        if !supported.is_empty() {
            out.tools = Some(supported);
        }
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
            let name_retained = c
                .name
                .as_ref()
                .map(|n| {
                    out.tools.as_deref().unwrap_or(&[]).iter().any(|t| {
                        t.function.as_ref().map(|f| &f.name == n).unwrap_or(false)
                            || t.custom.as_ref().map(|cu| &cu.name == n).unwrap_or(false)
                    })
                })
                .unwrap_or(false);
            is_native && !name_retained
        })
        .unwrap_or(false);

    let (mut choice, choice_loss) = encode_tool_choice(req.tool_choice.as_ref());
    if req
        .tool_choice
        .as_ref()
        .is_some_and(|c| c.mode == oxa_ir::ToolChoiceMode::Any)
        && req.tools.as_ref().map(|ts| !ts.is_empty()).unwrap_or(false)
        && out.tools.as_ref().map(|ts| ts.is_empty()).unwrap_or(true)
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
    }
    out.tool_choice = choice;
    if let Some(loss) = choice_loss {
        losses.push(loss);
    }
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
    if !req.system.is_empty() {
        let has_developer = req.system.iter().any(
            |block| matches!(block, oxa_ir::SystemBlock::Text { role, .. } if role == "developer"),
        );
        let has_breakpoint = req.system.iter().any(|block| {
            let oxa_ir::SystemBlock::Text { native, .. } = block;
            oxa_ir::openai_breakpoint_wire(native).is_some()
        });
        if !has_developer && !has_breakpoint {
            let mut text = String::new();
            for block in &req.system {
                let oxa_ir::SystemBlock::Text { text: value, .. } = block;
                text.push_str(value);
            }
            out.messages.push(Message {
                role: ROLE_SYSTEM.to_string(),
                content: Some(ContentValue::Text(text)),
                ..Message::default()
            });
        } else {
            for block in &req.system {
                let oxa_ir::SystemBlock::Text {
                    text: value,
                    role,
                    native,
                } = block;
                let role_str = if role == "developer" {
                    "developer".to_string()
                } else {
                    ROLE_SYSTEM.to_string()
                };
                let content = get_system_content(value, native);
                out.messages.push(Message {
                    role: role_str,
                    content: Some(content),
                    ..Message::default()
                });
            }
        }
    }
    for (index, message) in req.messages.iter().enumerate() {
        match message.role {
            oxa_ir::Role::Assistant => {
                let (assistant, message_losses) = encode_assistant_message(
                    &message.content,
                    &format!("messages[{index}].content"),
                    config.gemini_compat_output,
                    signature_gate.map(|gate| (gate, index as i64)),
                )?;
                out.messages.push(assistant);
                losses.extend(message_losses);
            }
            oxa_ir::Role::User => {
                let mut normal: Vec<Block> = Vec::new();
                let mut normal_positions: Vec<usize> = Vec::new();
                let mut results: Vec<(usize, Block)> = Vec::new();
                let mut retained_results = 0usize;
                // N-CC-9: tool messages are hoisted ahead of the trailing user
                // content. When ordinary content precedes a tool result in the
                // source turn, that hoisting does not preserve the source order.
                let mut last_result: Option<usize> = None;
                let mut first_normal: Option<usize> = None;
                for (position, block) in message.content.iter().enumerate() {
                    oxa_ir::validate_block_standard_fields(
                        block,
                        &format!("messages[{index}].content[{position}]"),
                    )
                    .map_err(|error| Error::new(format!("chatcompletions: {error}")))?;
                    if matches!(
                        block,
                        Block::ToolResult { .. }
                            | Block::CustomToolResult { .. }
                            | Block::ApplyPatchToolResult { .. }
                    ) {
                        results.push((position, block.clone()));
                        last_result = Some(position);
                        continue;
                    }
                    if first_normal.is_none() {
                        first_normal = Some(position);
                    }
                    normal.push(block.clone());
                    normal_positions.push(position);
                }
                if let (Some(first), Some(last)) = (first_normal, last_result)
                    && first < last
                {
                    losses.push(loss(
                            format!("messages[{index}]"),
                            "ordering",
                            LossReason::Degraded,
                            "N-CC-9: tool messages are hoisted ahead of the trailing user content; source order is not preserved",
                        ));
                }
                // Tool messages must follow the assistant invocation
                // immediately. If the IR user turn also carries normal content,
                // render it after the tool-result run as a separate user
                // message.
                for (position, result) in &results {
                    if matches!(result, Block::ApplyPatchToolResult { .. }) {
                        losses.push(loss(
                            format!("messages[{index}].content[{position}]"),
                            "type",
                            LossReason::UnsupportedSemantic,
                            "apply_patch tool results are not implemented by this profile",
                        ));
                        continue;
                    }
                    retained_results += 1;
                    let (tool_message, result_losses) = encode_tool_result(
                        result,
                        &format!("messages[{index}].content[{position}]"),
                    );
                    out.messages.push(tool_message);
                    losses.extend(result_losses);
                }
                if !normal.is_empty() || retained_results == 0 {
                    let (content, content_losses) = encode_user_content(
                        &normal,
                        &normal_positions,
                        &format!("messages[{index}].content"),
                    );
                    out.messages.push(Message {
                        role: ROLE_USER.to_string(),
                        content: Some(content),
                        ..Message::default()
                    });
                    losses.extend(content_losses);
                }
            }
        }
    }
    if let Some(params) = &req.params {
        out.temperature = params.temperature;
        out.top_p = params.top_p;
        out.verbosity = params.verbosity.clone();
        if let Some(flag) = params.logprobs {
            out.logprobs = Some(serde_json::Value::Bool(flag));
        } else if params.top_logprobs.is_some() {
            out.logprobs = Some(serde_json::Value::Bool(true));
        }
        if let Some(n) = params.top_logprobs {
            out.top_logprobs = Some(serde_json::Value::from(n));
        }
        out.max_tokens = params.max_tokens;
        let stop = params
            .stop_sequences
            .clone()
            .filter(|stops| !stops.is_empty());
        out.stop = stop;
        out.reasoning_effort = params.reasoning_effort.map(|effort| {
            match effort {
                ReasoningEffort::Minimal => "minimal",
                ReasoningEffort::Low => "low",
                ReasoningEffort::Medium => "medium",
                ReasoningEffort::High => "high",
                ReasoningEffort::XHigh => "xhigh",
                ReasoningEffort::Max => "max",
            }
            .to_string()
        });
        if let Some(rf) = &params.response_format {
            if matches!(rf, ResponseFormat::JsonSchema { name, .. } if name.is_empty()) {
                losses.push(loss(
                    "params.response_format",
                    "name",
                    LossReason::UnsupportedSemantic,
                    "Chat Completions requires a non-empty schema name",
                ));
            } else {
                out.response_format = Some(encode_response_format(rf));
            }
        }
    }
    let has_max_completion_tokens = req
        .native
        .iter()
        .any(|n| n.source == "openai" && n.kind == oxa_ir::NATIVE_KIND_MAX_COMPLETION_TOKENS);
    if has_max_completion_tokens {
        out.max_completion_tokens = out.max_tokens.take();
    }
    for n in &req.native {
        if n.source == "openai" {
            match n.kind.as_str() {
                oxa_ir::NATIVE_KIND_STORE => {
                    if n.value == "null" {
                        out.store = Some(serde_json::Value::Null);
                    } else if let Ok(b) = serde_json::from_str::<bool>(&n.value) {
                        out.store = Some(serde_json::Value::Bool(b));
                    }
                }
                oxa_ir::NATIVE_KIND_STREAM => {
                    if n.value == "null" {
                        out.stream = Some(serde_json::Value::Null);
                    } else if let Ok(b) = serde_json::from_str::<bool>(&n.value) {
                        out.stream = Some(serde_json::Value::Bool(b));
                    }
                }
                oxa_ir::NATIVE_KIND_STREAM_OPTIONS => {
                    if n.value == "null" {
                        out.stream_options = Some(serde_json::Value::Null);
                    } else if let Ok(val) = serde_json::from_str::<serde_json::Value>(&n.value) {
                        out.stream_options = Some(val);
                    }
                }
                oxa_ir::NATIVE_KIND_PROMPT_CACHE_KEY => {
                    if let Ok(s) = serde_json::from_str::<String>(&n.value) {
                        out.prompt_cache_key = Some(serde_json::Value::String(s));
                    }
                }
                oxa_ir::NATIVE_KIND_PROMPT_CACHE_OPTIONS => {
                    if n.value == "null" {
                        out.prompt_cache_options = Some(serde_json::Value::Null);
                    } else if let Ok(val) = serde_json::from_str::<serde_json::Value>(&n.value) {
                        out.prompt_cache_options = Some(val);
                    }
                }
                _ => {}
            }
        }
    }
    let omission_losses = oxa_ir::omitted_native_request_losses(req, "chatcompletions")
        .map_err(|e| Error::new(e.to_string()))?;
    for l in omission_losses {
        if l.field == "disable_parallel_tool_use" && out.parallel_tool_calls.is_some() {
            continue;
        }
        losses.push(l);
    }
    Ok((out, losses))
}

fn encode_response_format(rf: &ResponseFormat) -> serde_json::Value {
    match rf {
        ResponseFormat::Text => serde_json::json!({ "type": "text" }),
        ResponseFormat::JsonObject => serde_json::json!({ "type": "json_object" }),
        ResponseFormat::JsonSchema {
            name,
            description,
            schema,
            strict,
            ..
        } => {
            let mut inner = serde_json::Map::new();
            inner.insert("name".to_string(), serde_json::Value::String(name.clone()));
            if let Some(desc) = description {
                inner.insert(
                    "description".to_string(),
                    serde_json::Value::String(desc.clone()),
                );
            }
            inner.insert(
                "schema".to_string(),
                serde_json::Value::Object(schema.clone()),
            );
            if let Some(s) = strict {
                inner.insert("strict".to_string(), serde_json::Value::Bool(*s));
            }
            serde_json::json!({
                "type": "json_schema",
                "json_schema": serde_json::Value::Object(inner)
            })
        }
    }
}

fn non_null(value: &serde_json::Value) -> Option<serde_json::Value> {
    if value.is_null() {
        None
    } else {
        Some(value.clone())
    }
}

/// Converts an IR response to a Chat Completions wire response (IR → face).
/// Envelope fields absent from the IR are rendered with the documented
/// defaults (object "chat.completion", created 0, single choice index 0,
/// message role assistant) and record no loss. usage.total_tokens is derived
/// and recomputed.
pub fn encode_response(resp: &IrResponse, config: &Config) -> Result<(Response, Vec<Loss>), Error> {
    encode_response_internal(resp, &[], config)
}

/// Explicit Chat Completions encode entry accepting the non-document
/// WebCitation companion (spec/10 N-CC-19). Default encode reads no companion.
pub fn encode_response_with_citations(
    resp: &IrResponse,
    citations: &[WebCitation],
    config: &Config,
) -> Result<(Response, Vec<Loss>), Error> {
    oxa_ir::validate_web_citations(&resp.content, citations)
        .map_err(|error| Error::new(error.to_string()))?;
    encode_response_internal(resp, citations, config)
}

fn web_citation_annotations(blocks: &[Block], citations: &[WebCitation]) -> Vec<Value> {
    let mut starts = vec![0i64; citations.len()];
    let mut ends = vec![0i64; citations.len()];
    let mut groups = vec![Vec::new(); blocks.len()];
    for (annotation, citation) in citations.iter().enumerate() {
        let block_index = citation.block_index as usize;
        groups[block_index].push((annotation, false, citation.start_index as usize));
        groups[block_index].push((annotation, true, citation.end_index as usize));
    }
    for requests in &mut groups {
        requests.sort_by_key(|request| request.2);
    }
    let mut base = 0i64;
    for (block_index, block) in blocks.iter().enumerate() {
        let Block::Text { text, .. } = block else {
            continue;
        };
        let requests = &groups[block_index];
        let mut next = 0usize;
        let mut scalar = 0usize;
        let mut local_units = 0i64;
        for character in text.chars() {
            while next < requests.len() && requests[next].2 == scalar {
                let (annotation, is_end, _) = requests[next];
                let offset = base + local_units;
                if is_end {
                    ends[annotation] = offset;
                } else {
                    starts[annotation] = offset;
                }
                next += 1;
            }
            local_units += if character as u32 > 0xFFFF { 2 } else { 1 };
            scalar += 1;
        }
        while next < requests.len() && requests[next].2 == scalar {
            let (annotation, is_end, _) = requests[next];
            let offset = base + local_units;
            if is_end {
                ends[annotation] = offset;
            } else {
                starts[annotation] = offset;
            }
            next += 1;
        }
        base += local_units;
    }
    citations
        .iter()
        .enumerate()
        .map(|(annotation, citation)| {
            serde_json::json!({
                "type": "url_citation",
                "url_citation": {
                    "start_index": starts[annotation],
                    "end_index": ends[annotation],
                    "title": citation.title,
                    "url": citation.url,
                },
            })
        })
        .collect()
}

fn encode_response_internal(
    resp: &IrResponse,
    citations: &[WebCitation],
    config: &Config,
) -> Result<(Response, Vec<Loss>), Error> {
    validate_usage(&resp.usage)?;
    let total_tokens = resp
        .usage
        .input_tokens
        .checked_add(resp.usage.output_tokens)
        .ok_or_else(|| Error::new("chatcompletions: derived total_tokens exceeds int64"))?;
    let (mut message, mut losses) =
        encode_assistant_message(&resp.content, "content", config.gemini_compat_output, None)?;
    if !citations.is_empty() {
        message.annotations = Some(web_citation_annotations(&resp.content, citations));
    }
    let has_native_call = resp
        .content
        .iter()
        .any(|b| matches!(b, Block::ToolUse { .. } | Block::CustomToolUse { .. }));
    let has_unsupported = resp
        .content
        .iter()
        .any(|b| matches!(b, Block::ApplyPatchToolUse { .. }));
    let effective_stop =
        if resp.stop_reason == StopReason::ToolUse && has_unsupported && !has_native_call {
            losses.push(loss(
                "stop_reason",
                "stop_reason",
                LossReason::Degraded,
                "apply_patch calls were dropped; tool_use normalized to end_turn",
            ));
            StopReason::EndTurn
        } else {
            resp.stop_reason
        };
    let (finish, finish_loss) = encode_finish_reason(effective_stop)?;
    if let Some(l) = finish_loss {
        losses.push(l);
    }
    let (prompt_details, detail_losses) = encode_prompt_tokens_details(&resp.usage);
    losses.extend(detail_losses);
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
            object: OBJECT_CHAT_COMPLETION.to_string(),
            created: 0,
            model: config.map_model(&resp.model),
            choices: vec![Choice {
                index: 0,
                message,
                finish_reason: finish.to_string(),
            }],
            usage: Some(UsageWire {
                prompt_tokens: resp.usage.input_tokens,
                completion_tokens: resp.usage.output_tokens,
                total_tokens,
                prompt_tokens_details: prompt_details,
                completion_tokens_details: resp.usage.output_tokens_details.map(|details| {
                    CompletionTokensDetailsWire {
                        reasoning_tokens: details.reasoning_tokens,
                    }
                }),
            }),
        },
        losses,
    ))
}

pub(crate) fn validate_usage(usage: &Usage) -> Result<(), Error> {
    oxa_ir::validate_usage(usage).map_err(|error| Error::new(format!("chatcompletions: {error}")))
}

pub(crate) fn encode_prompt_tokens_details(
    usage: &Usage,
) -> (Option<PromptTokensDetailsWire>, Vec<Loss>) {
    let Some(details) = usage.input_tokens_details else {
        return (None, Vec::new());
    };
    let wire = PromptTokensDetailsWire {
        cached_tokens: details.cached_tokens,
        cache_write_tokens: details.cache_write_tokens,
    };
    (Some(wire), oxa_ir::cache_write_details_omissions(usage))
}

pub(crate) fn encode_finish_reason(
    stop: StopReason,
) -> Result<(&'static str, Option<Loss>), Error> {
    match stop {
        StopReason::EndTurn => Ok((FINISH_REASON_STOP, None)),
        StopReason::MaxTokens => Ok((FINISH_REASON_LENGTH, None)),
        StopReason::Refusal => Ok((FINISH_REASON_CONTENT_FILTER, None)),
        StopReason::ToolUse => Ok((FINISH_REASON_TOOL_CALLS, None)),
        StopReason::StopSequence => Ok((
            FINISH_REASON_STOP,
            Some(loss(
                "",
                "stop_sequence",
                LossReason::UnmappedValue,
                "Chat Completions finish_reason \"stop\" does not identify the matched stop sequence",
            )),
        )),
        StopReason::Other => Err(Error::new(
            "chatcompletions: stop reason \"other\" has no Chat Completions equivalent",
        )),
    }
}

/// Explicit Chat Completions encode entry reading the non-document terminal
/// companion. A refused category returns no document and one response.status
/// loss; the default encoder never reads a companion.
pub fn encode_response_with_terminal(
    resp: &IrResponse,
    terminal: &Terminal,
    config: &Config,
) -> Result<(Option<Response>, Vec<Loss>), Error> {
    validate_terminal(terminal, resp.stop_reason).map_err(|error| Error::new(error.to_string()))?;
    validate_usage(&resp.usage).map_err(|error| Error::new(error.to_string()))?;
    match terminal.category {
        TerminalCategory::Completed | TerminalCategory::Refusal => {
            encode_response(resp, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::RequiresAction => {
            let calls = classify_tool_calls(&resp.content);
            if !calls.any {
                return Err(Error::new(
                    "chatcompletions: requires_action terminal has no tool call block",
                ));
            }
            if !calls.function_like {
                return Ok((None, vec![terminal_not_encodable_loss(terminal)]));
            }
            encode_response(resp, config).map(|(wire, losses)| (Some(wire), losses))
        }
        TerminalCategory::Failed
        | TerminalCategory::Incomplete
        | TerminalCategory::Cancelled
        | TerminalCategory::BudgetExceeded => {
            Ok((None, vec![terminal_not_encodable_loss(terminal)]))
        }
    }
}

fn get_system_content(text: &str, native: &[oxa_ir::NativeAnnotation]) -> ContentValue {
    if let Some(v) = oxa_ir::openai_breakpoint_wire(native) {
        return ContentValue::Parts(vec![crate::types::ContentPart {
            kind: crate::types::CONTENT_PART_TYPE_TEXT.to_string(),
            text: text.to_string(),
            prompt_cache_breakpoint: Some(v),
            ..Default::default()
        }]);
    }
    ContentValue::Text(text.to_string())
}

#[cfg(test)]
mod strict_schema_bytes {
    use super::*;

    fn gemini_tool_request(schema: &str) -> IrRequest {
        oxa_ir::request_from_json(&format!(
            r#"{{
                "specVersion": "0.3.0",
                "model": "m",
                "messages": [{{"role": "user", "content": [{{"type": "text", "text": "hi"}}]}}],
                "tools": [{{
                    "type": "function",
                    "name": "f",
                    "input_schema": {schema},
                    "native": [{{"source": "google", "kind": "function_parameters", "value": "\"parameters\""}}]
                }}]
            }}"#
        ))
        .expect("request")
    }

    fn gemini_response_request() -> IrRequest {
        let mut request = gemini_tool_request(r#"{"type":"number"}"#);
        request.native.push(oxa_ir::NativeAnnotation {
            source: "google".into(),
            kind: "response_schema".into(),
            value: "\"responseSchema\"".into(),
            omission: None,
            projection: None,
        });
        request
    }

    #[test]
    fn rewritten_tool_schema_keeps_source_order_and_negative_zero() {
        let schema = r#"{"type":"NUMBER","title":"Z","minimum":-0,"maximum":1.500}"#;
        let mut request = gemini_tool_request(schema);
        request.tools.as_mut().unwrap()[0].input_schema_raw = Some(schema.to_string());
        let (text, losses) =
            encode_request_json_strict_schema(&request, &Config::default(), "").expect("encode");
        let text = text.expect("document");
        assert!(
            text.contains(
                r#""parameters":{"type":"number","title":"Z","minimum":-0,"maximum":1.500}"#
            ),
            "{text:?}"
        );
        assert!(losses.is_empty(), "{losses:?}");
    }

    /// A tool source with a repeated member name is a structural error
    /// (N-SC-12), not a silent fall back to the merged value.
    #[test]
    fn duplicate_tool_source_keys_are_structural_errors() {
        let mut request = gemini_tool_request(r#"{"type":"number","title":"old"}"#);
        let schema = request.tools.as_mut().unwrap()[0]
            .input_schema
            .take()
            .unwrap();
        request.tools.as_mut().unwrap()[0].input_schema = Some(schema);
        request.tools.as_mut().unwrap()[0].input_schema_raw =
            Some(r#"{"type":"NUMBER","title":"old","title":"kept"}"#.to_string());
        let error = encode_request_strict_schema(&request, &Config::default(), "")
            .expect_err("duplicate member");
        assert!(error.to_string().contains("repeats member name"), "{error}");
    }

    /// A 128-level schema that a Gemini source rewrote keeps its source bytes
    /// on the JSON entry instead of failing on serde_json's recursion cap.
    #[test]
    fn rewritten_response_schema_survives_the_serde_depth_cap() {
        let mut raw = "0".to_string();
        let mut value = serde_json::Value::from(0);
        for _ in 1..128 {
            raw = format!("[{raw}]");
            value = serde_json::Value::Array(vec![value]);
        }
        let mut request = gemini_response_request();
        request
            .params
            .get_or_insert_with(Default::default)
            .response_format = Some(oxa_ir::ResponseFormat::JsonSchema {
            name: "named".into(),
            schema: serde_json::Map::from_iter([
                ("type".to_string(), serde_json::json!("NUMBER")),
                ("default".to_string(), value),
            ]),
            schema_raw: Some(format!(r#"{{"type":"NUMBER","default":{raw}}}"#)),
            description: None,
            strict: None,
        });
        let (text, losses) =
            encode_request_json_strict_schema(&request, &Config::default(), "").expect("encode");
        let text = text.expect("document");
        assert!(text.contains(r#""type":"number""#), "{text}");
        assert!(
            text.contains(r#""default":[[[0]]]"#) || text.contains(r#"[[[["#),
            "{text}"
        );
        assert!(losses.is_empty(), "{losses:?}");
    }
}
