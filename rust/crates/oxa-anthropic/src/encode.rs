//! IR → face conversions (spec/12 §4).

use serde_json::value::RawValue;

use oxa_ir::{
    Block, Loss, LossReason, Request as IrRequest, Response as IrResponse, StopReason, Terminal,
    TerminalCategory, ToolChangeOp, ToolChangePart, classify_tool_calls,
    terminal_not_encodable_loss, validate_terminal, validate_usage,
};

use crate::config::Config;
use crate::error::Error;
use crate::normalize::{
    encode_system, encode_tool_choice, input_from_ir_string, invalid_image_loss, loss,
    require_json_object, unsupported_block_loss,
};
use crate::types::{
    BLOCK_TYPE_DOCUMENT, BLOCK_TYPE_IMAGE, BLOCK_TYPE_REDACTED_THINKING, BLOCK_TYPE_TEXT,
    BLOCK_TYPE_THINKING, BLOCK_TYPE_TOOL_RESULT, BLOCK_TYPE_TOOL_USE, BlockWire, ContentValue,
    Message, ROLE_ASSISTANT, ROLE_USER, Request, Response, SOURCE_TYPE_BASE64, SOURCE_TYPE_CONTENT,
    SOURCE_TYPE_FILE, SOURCE_TYPE_TEXT, SOURCE_TYPE_URL, STOP_REASON_END_TURN,
    STOP_REASON_MAX_TOKENS, STOP_REASON_REFUSAL, STOP_REASON_STOP_SEQUENCE, STOP_REASON_TOOL_USE,
    SourceWire, TYPE_MESSAGE, ToolWire, UsageWire,
};

/// Applied when an IR request carries no `params.max_tokens` and the
/// Anthropic Messages API's required max_tokens must still be emitted. 4096
/// is the value the Anthropic docs recommend as the default maximum token
/// count ("Set max_tokens", docs.claude.com; the docs' own examples use
/// 4096).
const DEFAULT_MAX_TOKENS: i64 = 4096;

/// Converts an IR request to an Anthropic Messages wire request (IR → face).
/// The IR system renders as the system block array; params map back to
/// temperature/top_p/stop_sequences; max_tokens is required on the wire, so a
/// missing `params.max_tokens` is filled with `DEFAULT_MAX_TOKENS` and
/// recorded as a degraded loss naming the default (spec/03 §3).
///
/// Message content rendering follows the from-ir rendering defaults pinned by
/// the seed vectors (vectors/README.md): the string shorthand is used only
/// for a request whose entire conversation is a single message of a single
/// text block and that carries no system prompt; every other request renders
/// block arrays.
fn encode_tool_change(
    change: &oxa_ir::ToolChange,
    path: &str,
) -> Result<(BlockWire, Vec<Loss>, bool), Error> {
    if let Some(reference) = &change.reference {
        if !matches!(
            reference.ref_type.as_str(),
            "tool_reference" | "mcp_tool_reference" | "mcp_toolset_reference"
        ) {
            return Ok((
                BlockWire::default(),
                vec![loss(
                    "tool",
                    "type",
                    LossReason::UnsupportedSemantic,
                    format!(
                        "tool change reference type {:?} is not supported",
                        reference.ref_type
                    ),
                )],
                false,
            ));
        }
        let mut raw: serde_json::Map<String, serde_json::Value> = reference
            .extra
            .clone()
            .unwrap_or_default()
            .into_iter()
            .collect();
        raw.insert("type".into(), reference.ref_type.clone().into());
        if !reference.name.is_empty() {
            raw.insert("name".into(), reference.name.clone().into());
        }
        if let Some(server) = &reference.server_name {
            raw.insert("server_name".into(), server.clone().into());
        }
        let mut wire = BlockWire {
            kind: tool_change_op_wire(change.op).to_string(),
            tool: Some(serde_json::Value::Object(raw)),
            extra: change.extra.clone().unwrap_or_default(),
            ..BlockWire::default()
        };
        if let Some(cache_control) = crate::native::get_block_cache_control(&change.native) {
            wire.cache_control = Some(cache_control);
        }
        return Ok((wire, tool_change_native_losses(change, path), true));
    }
    let Some(tool) = &change.tool else {
        return Ok((
            BlockWire::default(),
            vec![loss(
                "tool",
                "tool",
                LossReason::UnsupportedSemantic,
                "tool change has no tool payload",
            )],
            false,
        ));
    };
    let mut definition_object: serde_json::Map<String, serde_json::Value> =
        if tool.tool_type == Some(oxa_ir::ToolType::Native) {
            if tool.source.as_deref() != Some("anthropic") {
                return Err(Error::new(
                    "anthropic: native tool definition has foreign source",
                ));
            }
            serde_json::from_str(
                tool.definition
                    .as_deref()
                    .ok_or_else(|| Error::new("anthropic: native tool definition is required"))?,
            )
            .map_err(|e| Error::new(format!("anthropic: invalid native tool definition: {e}")))?
        } else {
            let mut object = serde_json::Map::new();
            object.insert("name".into(), tool.name.clone().into());
            if let Some(description) = &tool.description {
                object.insert("description".into(), description.clone().into());
            }
            if let Some(schema) = &tool.input_schema {
                object.insert("input_schema".into(), schema.clone());
            }
            if let Some(strict) = tool.strict {
                object.insert("strict".into(), strict.into());
            }
            object
        };
    if tool.tool_type != Some(oxa_ir::ToolType::Native) {
        if let Some(cache_control) = crate::native::get_block_cache_control(&tool.native) {
            definition_object.insert("cache_control".into(), cache_control);
        }
        for annotation in &tool.native {
            if annotation.source == "anthropic"
                && matches!(
                    annotation.kind.as_str(),
                    "defer_loading" | "eager_input_streaming"
                )
            {
                let value: bool = serde_json::from_str(&annotation.value)
                    .map_err(|e| Error::new(e.to_string()))?;
                definition_object.insert(annotation.kind.clone(), value.into());
            }
        }
    }
    if let Some(extra) = &change.definition_extra {
        for (key, value) in extra {
            if definition_object.contains_key(key) {
                return Err(Error::new(
                    "anthropic: tool definition extra conflicts with a known field",
                ));
            }
            definition_object.insert(key.clone(), value.clone());
        }
    }
    let mut raw: serde_json::Map<String, serde_json::Value> = change
        .tool_extra
        .clone()
        .unwrap_or_default()
        .into_iter()
        .collect();
    raw.insert("type".into(), "tool_definition".into());
    raw.insert(
        "definition".into(),
        serde_json::Value::Object(definition_object),
    );
    let mut wire = BlockWire {
        kind: tool_change_op_wire(change.op).to_string(),
        tool: Some(serde_json::Value::Object(raw)),
        extra: change.extra.clone().unwrap_or_default(),
        ..BlockWire::default()
    };
    if let Some(cache_control) = crate::native::get_block_cache_control(&change.native) {
        wire.cache_control = Some(cache_control);
    }
    let mut losses = tool_change_native_losses(change, path);
    for (index, ann) in tool.native.iter().enumerate() {
        if ann.source != oxa_ir::NATIVE_SOURCE_ANTHROPIC
            && ann.kind != oxa_ir::NATIVE_KIND_DEFER_LOADING
        {
            let native_path = format!("{path}.tool.native[{index}]");
            if let Some(omission) = &ann.omission {
                losses.push(loss(
                    native_path,
                    &omission.field,
                    omission.reason,
                    omission.detail.clone().unwrap_or_default(),
                ));
            } else {
                losses.push(loss(
                    native_path,
                    "source",
                    LossReason::UnsupportedSemantic,
                    format!("unsupported native option source {:?}", ann.source),
                ));
            }
        }
    }
    Ok((wire, losses, true))
}

fn tool_change_native_losses(change: &oxa_ir::ToolChange, path: &str) -> Vec<Loss> {
    change
        .native
        .iter()
        .enumerate()
        .filter_map(|(index, ann)| {
            if ann.source == "anthropic" && ann.kind == "cache_control" {
                return None;
            }
            let field = if ann.source == "anthropic" || ann.source == "openai" {
                "kind"
            } else {
                "source"
            };
            Some(loss(
                format!("{path}.native[{index}]"),
                field,
                LossReason::UnsupportedSemantic,
                "",
            ))
        })
        .collect()
}

fn tool_change_group_content(
    group: &oxa_ir::ToolChangeGroup,
    group_index: usize,
    losses: &mut Vec<Loss>,
) -> Result<Vec<BlockWire>, Error> {
    let mut content = Vec::new();
    for (part_index, part) in group.parts.iter().enumerate() {
        match part {
            ToolChangePart::Text { text, native } => {
                let mut wire = BlockWire {
                    kind: BLOCK_TYPE_TEXT.to_string(),
                    text: text.clone(),
                    ..BlockWire::default()
                };
                if let Some(cache_control) = crate::native::get_block_cache_control(native) {
                    wire.cache_control = Some(cache_control);
                }
                content.push(wire);
            }
            ToolChangePart::Change { change } => {
                if change.tool.as_ref().is_some_and(|tool| {
                    tool.tool_type == Some(oxa_ir::ToolType::Native)
                        && tool.source.as_deref() != Some("anthropic")
                }) {
                    losses.push(loss(format!("tool_change_groups[{group_index}].parts[{part_index}]"), "op", LossReason::UnsupportedSemantic, "positional tool availability change cannot be represented on the target face"));
                    continue;
                }
                let (wire, mut part_losses, mapped) = encode_tool_change(
                    change,
                    &format!("tool_change_groups[{group_index}].parts[{part_index}].change"),
                )?;
                if mapped {
                    content.push(wire);
                }
                losses.append(&mut part_losses);
            }
        }
    }
    Ok(content)
}

fn group_is_valid(req: &IrRequest, group: &oxa_ir::ToolChangeGroup) -> bool {
    group.content_index < 0
        && group.message_index > 0
        && group.message_index <= req.messages.len()
        && req
            .messages
            .get(group.message_index - 1)
            .is_some_and(|message| message.role == oxa_ir::Role::User)
        && (group.message_index == req.messages.len()
            || req
                .messages
                .get(group.message_index)
                .is_some_and(|message| message.role == oxa_ir::Role::Assistant))
}

fn emit_groups_at(
    req: &IrRequest,
    position: usize,
    out: &mut Request,
    losses: &mut Vec<Loss>,
) -> Result<(), Error> {
    for (group_index, group) in req.tool_change_groups.iter().enumerate() {
        if group.message_index != position {
            continue;
        }
        if !group_is_valid(req, group) || group.parts.is_empty() {
            if group.parts.is_empty() {
                losses.push(loss(
                    format!("tool_change_groups[{group_index}]"),
                    "tools",
                    LossReason::UnsupportedSemantic,
                    "empty positional tool group cannot be represented on the target face",
                ));
            }
            for (part_index, part) in group.parts.iter().enumerate() {
                let is_text = matches!(part, ToolChangePart::Text { .. });
                losses.push(loss(
                    format!("tool_change_groups[{group_index}].parts[{part_index}]"),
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
        let content = tool_change_group_content(group, group_index, losses)?;
        if !content.is_empty() {
            if group.extra.as_ref().is_some_and(|extra| !extra.is_empty()) {
                losses.push(loss(
                    format!("tool_change_groups[{group_index}].extra"),
                    "extra",
                    LossReason::UnmappedField,
                    "additional_tools item extensions have no equivalent on the target face",
                ));
            }
            if group.id.is_some() {
                losses.push(loss(
                    format!("tool_change_groups[{group_index}].id"),
                    "id",
                    LossReason::UnmappedField,
                    "additional_tools item id has no equivalent on the target face",
                ));
            }
            out.messages.push(Message {
                role: "system".into(),
                content: Some(ContentValue::Blocks(content)),
                ..Message::default()
            });
        }
    }
    Ok(())
}

fn tool_change_op_wire(op: ToolChangeOp) -> &'static str {
    match op {
        ToolChangeOp::Add => "tool_addition",
        ToolChangeOp::Remove => "tool_removal",
    }
}

/// Plans the request for the JSON Schema target (spec/24 §7).
fn plan_anthropic_strict(
    req: &IrRequest,
    config: &Config,
) -> Result<oxa_ir::StrictRequestPlan, Error> {
    oxa_ir::plan_strict_request(
        req,
        oxa_ir::SCHEMA_TARGET_JSON_SCHEMA,
        &oxa_ir::StrictOptions {
            host_schema: if config.host_schema_validation {
                oxa_ir::SCHEMA_HOST_ANTHROPIC.to_string()
            } else {
                String::new()
            },
            ..oxa_ir::StrictOptions::default()
        },
    )
    .map_err(|err| Error::new(format!("anthropic: {err}")))
}

type StrictEncodeWithPlan = (Option<Request>, Vec<Loss>, Option<IrRequest>);

fn encode_request_strict_with_plan(
    req: &IrRequest,
    config: &Config,
) -> Result<StrictEncodeWithPlan, Error> {
    encode_request(req, config)?;
    let plan = plan_anthropic_strict(req, config)?;
    let Some(planned) = plan.request else {
        return Ok((None, plan.losses, None));
    };
    let (wire, losses) = encode_request(&planned, config)?;
    Ok((Some(wire), losses, Some(planned)))
}

/// [`encode_request`] with strict schema handling (spec/24 N-SC-2). Anthropic
/// Messages needs no response format name. A refusal returns no request and
/// only its refusal losses.
pub fn encode_request_strict_schema(
    req: &IrRequest,
    config: &Config,
    _schema_fallback_name: &str,
) -> Result<(Option<Request>, Vec<Loss>), Error> {
    let (wire, losses, _) = encode_request_strict_with_plan(req, config)?;
    Ok((wire, losses))
}

/// [`encode_request_strict_schema`] rendered to JSON text. Tool input schemas
/// and the response format schema keep their verified source bytes (N-SC-13);
/// the typed `Request` carries parsed values whose spelling serde normalizes,
/// so this entry splices each planned schema text back in.
pub fn encode_request_json_strict_schema(
    req: &IrRequest,
    config: &Config,
    _schema_fallback_name: &str,
) -> Result<(Option<String>, Vec<Loss>), Error> {
    let (wire, losses, planned) = encode_request_strict_with_plan(req, config)?;
    let Some(wire) = wire else {
        return Ok((None, losses));
    };
    let planned = planned.expect("a successful plan carries its request");
    let text = serde_json::to_string(&wire).map_err(|error| Error::new(error.to_string()))?;
    let text = splice_anthropic_schema_text(&planned, text)?;
    Ok((Some(text), losses))
}

/// Writes each planned tool schema's and the response format's verified
/// source text back into the rendered document (N-SC-13).
fn splice_anthropic_schema_text(planned: &IrRequest, text: String) -> Result<String, Error> {
    let mut splices = Vec::new();
    let name_steps = [oxa_ir::WirePath::key("name")];
    let schema_steps = [oxa_ir::WirePath::key("input_schema")];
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
        .map_err(|error| Error::new(format!("anthropic: {error}")))?;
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
                oxa_ir::WirePath::key("output_config"),
                oxa_ir::WirePath::key("format"),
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
    _schema_fallback_name: &str,
) -> Result<(Option<Request>, Vec<Loss>), Error> {
    oxa_ir::encode_strict_request_with_signatures(
        req,
        options,
        oxa_ir::SignatureTarget {
            origin: oxa_ir::SignatureOrigin::Anthropic,
            name: "anthropic",
        },
        |planned| plan_anthropic_strict(planned, config),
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
    let _ = schema_fallback_name;
    oxa_ir::encode_strict_request_with_signatures(
        req,
        options,
        oxa_ir::SignatureTarget {
            origin: oxa_ir::SignatureOrigin::Anthropic,
            name: "anthropic",
        },
        |planned| plan_anthropic_strict(planned, config),
        |gate| encode_request_impl(req, config, gate).map(|_| ()),
        |planned, _plan, gate| {
            let (wire, losses) = encode_request_impl(planned, config, gate)?;
            let text =
                serde_json::to_string(&wire).map_err(|error| Error::new(error.to_string()))?;
            let text = splice_anthropic_schema_text(planned, text)?;
            Ok((text, losses))
        },
        |err| Error::new(err.to_string()),
    )
}

pub fn encode_request(req: &IrRequest, config: &Config) -> Result<(Request, Vec<Loss>), Error> {
    encode_request_impl(req, config, None)
}

/// [`encode_request`] under checked signature replay (spec/01 §3.10). Only
/// signed `thinking` hosts are gated; text and tool signatures keep their
/// legacy losses, and originally unsigned thinking keeps its degraded loss.
pub fn encode_request_with_signatures(
    req: &IrRequest,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(Request, Vec<Loss>), Error> {
    let gate = options
        .request_gate(req, oxa_ir::SignatureOrigin::Anthropic, "anthropic")
        .map_err(|err| Error::new(err.to_string()))?;
    encode_request_impl(req, config, gate.as_ref())
}

/// Renders [`encode_request_with_signatures`] as JSON text.
fn encode_request_impl(
    req: &IrRequest,
    config: &Config,
    signature_gate: Option<&oxa_ir::SignatureGate>,
) -> Result<(Request, Vec<Loss>), Error> {
    oxa_ir::validate_tool_availability(req).map_err(|e| Error::new(e.to_string()))?;
    for tool in req.tools.iter().flatten() {
        tool.validate_strict().map_err(Error::new)?;
    }
    oxa_ir::validate_native_request(req).map_err(|e| Error::new(e.to_string()))?;
    if let Some(metadata) = &req.metadata
        && metadata.keys().any(String::is_empty)
    {
        return Err(Error::new("anthropic: metadata key cannot be empty"));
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
    let metadata = encode_anthropic_metadata(req.metadata.as_ref(), &mut losses);
    let mut out = Request {
        model: config.map_model(&req.model),
        metadata,
        ..Request::default()
    };
    if !req.system.is_empty() {
        for (index, block) in req.system.iter().enumerate() {
            let oxa_ir::SystemBlock::Text { role, native, .. } = block;
            if role == "developer" {
                losses.push(loss(
                    format!("system[{index}].role"),
                    "role",
                    LossReason::Degraded,
                    "developer instruction is carried as Anthropic system content; Anthropic has no developer role",
                ));
            }
            for (ann_idx, ann) in native.iter().enumerate() {
                if ann.source == oxa_ir::NATIVE_SOURCE_OPENAI
                    && ann.kind == oxa_ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT
                {
                    losses.extend(oxa_ir::breakpoint_translation_losses(
                        &ann.value,
                        &format!("system[{index}].native[{ann_idx}]"),
                    ));
                }
            }
        }
        out.system = Some(crate::types::SystemValue::Blocks(encode_system(
            &req.system,
        )));
    }
    if let Some(tools) = &req.tools {
        let mut wire_tools = Vec::with_capacity(tools.len());
        for (index, tool) in tools.iter().enumerate() {
            for (t_ann_idx, ann) in tool.native.iter().enumerate() {
                if ann.source != oxa_ir::NATIVE_SOURCE_ANTHROPIC
                    && ann.kind != oxa_ir::NATIVE_KIND_DEFER_LOADING
                {
                    if let Some(omission) = &ann.omission {
                        losses.push(loss(
                            format!("tools[{index}].native[{t_ann_idx}]"),
                            &omission.field,
                            omission.reason,
                            omission.detail.clone().unwrap_or_default(),
                        ));
                    } else {
                        losses.push(loss(
                            format!("tools[{index}].native[{t_ann_idx}]"),
                            "source",
                            LossReason::UnsupportedSemantic,
                            format!("unsupported native option source {:?}", ann.source),
                        ));
                    }
                }
            }
            if tool.tool_type == Some(oxa_ir::ToolType::Native) {
                let source = tool.source.as_deref().unwrap_or_default();
                if source != oxa_ir::NATIVE_SOURCE_ANTHROPIC {
                    losses.push(loss(
                        format!("tools[{index}]"),
                        "type",
                        LossReason::UnsupportedSemantic,
                        format!("native tool \"{}\" from \"{source}\" cannot be represented by the target protocol", tool.name),
                    ));
                    continue;
                }
                let def = tool.definition.as_deref().unwrap_or_default();
                let wire_val: serde_json::Value = serde_json::from_str(def).map_err(|e| {
                    Error::new(format!("anthropic: invalid native tool definition: {e}"))
                })?;
                let mut tw: ToolWire = serde_json::from_value(wire_val).map_err(|e| {
                    Error::new(format!("anthropic: invalid native tool definition: {e}"))
                })?;
                if tw.name != tool.name {
                    return Err(Error::new(
                        "anthropic: native tool definition name must match tool name",
                    ));
                }
                match tw.tool_type.as_deref() {
                    Some(t) if !t.is_empty() && t != "function" && t != "custom" => {}
                    _ => {
                        return Err(Error::new(
                            "anthropic: native tool definition requires a native type",
                        ));
                    }
                }
                tw.raw_definition = Some(def.to_string());
                wire_tools.push(tw);
                continue;
            }
            if tool.tool_type == Some(oxa_ir::ToolType::Custom) {
                if let Some(fmt) = &tool.format
                    && fmt.format_type == "grammar"
                {
                    losses.push(loss(
                        format!("tools[{index}].format"),
                        "format",
                        LossReason::UnsupportedSemantic,
                        "Anthropic Messages structured tool wrapper cannot represent custom tool format constraints",
                    ));
                }
                let cache_control = crate::native::get_block_cache_control(&tool.native);
                let defer_loading = crate::native::get_tool_defer_loading(&tool.native);
                let eager_input_streaming =
                    crate::native::get_tool_eager_input_streaming(&tool.native);
                if cache_control.is_some() && defer_loading == Some(true) {
                    return Err(Error::new(format!(
                        "anthropic: tools[{index}]: cannot specify both defer_loading and cache_control"
                    )));
                }
                wire_tools.push(ToolWire {
                    tool_type: None,
                    name: tool.name.clone(),
                    description: tool.description.clone().unwrap_or_default(),
                    input_schema: Some(serde_json::json!({
                        "type": "object",
                        "properties": {"input": {"type": "string"}},
                        "required": ["input"],
                    })),
                    strict: None,
                    cache_control,
                    defer_loading,
                    eager_input_streaming,
                    raw_definition: None,
                });
                continue;
            }
            if tool.tool_type == Some(oxa_ir::ToolType::ApplyPatch) {
                losses.push(loss(
                    format!("tools[{index}]"),
                    "type",
                    LossReason::UnsupportedSemantic,
                    "apply_patch tools have no equivalent in Anthropic Messages",
                ));
                continue;
            }
            let schema_val = tool
                .input_schema
                .as_ref()
                .unwrap_or(&serde_json::Value::Null);
            let schema = serde_json::to_string(schema_val).unwrap_or_default();
            require_json_object(&schema, &format!("tools[{index}].input_schema"))?;
            let cache_control = crate::native::get_block_cache_control(&tool.native);
            let defer_loading = crate::native::get_tool_defer_loading(&tool.native);
            let eager_input_streaming = crate::native::get_tool_eager_input_streaming(&tool.native);
            if cache_control.is_some() && defer_loading == Some(true) {
                return Err(Error::new(format!(
                    "anthropic: tools[{index}]: cannot specify both defer_loading and cache_control"
                )));
            }
            wire_tools.push(ToolWire {
                tool_type: None,
                name: tool.name.clone(),
                description: tool.description.clone().unwrap_or_default(),
                input_schema: Some(schema_val.clone()),
                strict: tool.strict,
                cache_control,
                defer_loading,
                eager_input_streaming,
                raw_definition: None,
            });
        }
        if !wire_tools.is_empty() {
            out.tools = Some(wire_tools);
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
                    out.tools
                        .as_deref()
                        .unwrap_or(&[])
                        .iter()
                        .any(|t| &t.name == n)
                })
                .unwrap_or(false);
            is_native && !name_retained
        })
        .unwrap_or(false);

    let (mut choice, choice_losses) = encode_tool_choice(req.tool_choice.as_ref())?;
    losses.extend(choice_losses);
    if req
        .tool_choice
        .as_ref()
        .is_some_and(|c| c.mode == oxa_ir::ToolChoiceMode::Any)
        && req.tools.as_ref().map(|t| !t.is_empty()).unwrap_or(false)
        && out.tools.as_ref().map(|t| t.is_empty()).unwrap_or(true)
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
    if out.tools.as_deref().unwrap_or(&[]).is_empty()
        && req
            .tool_choice
            .as_ref()
            .and_then(|c| c.disable_parallel)
            .is_some()
    {
        losses.push(loss(
            "tool_choice",
            "disable_parallel_tool_use",
            LossReason::UnsupportedSemantic,
            "Anthropic does not support disable_parallel_tool_use without tools",
        ));
    }

    let shorthand = req.system.is_empty()
        && req.messages.len() == 1
        && req.messages[0].content.len() == 1
        && matches!(&req.messages[0].content[0], Block::Text { native, citations, .. } if native.is_empty() && citations.as_ref().is_none_or(|c| c.is_empty()));
    for (index, message) in req.messages.iter().enumerate() {
        for (j, block) in message.content.iter().enumerate() {
            if matches!(block, Block::Compaction { .. }) && (index != 0 || j != 0) {
                return Err(Error::new(format!(
                    "anthropic: messages[{index}].content[{j}]: compaction must be the first block of the first message"
                )));
            }
        }
        emit_groups_at(req, index, &mut out, &mut losses)?;
        if message.role == oxa_ir::Role::User {
            for (j, b) in message.content.iter().enumerate() {
                if matches!(b, Block::RedactedThinking { .. }) {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content[{j}]: redacted_thinking is not permitted in user messages"
                    )));
                }
                if matches!(b, Block::EncryptedContent { .. }) {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content[{j}]: encrypted_content is not permitted in user messages"
                    )));
                }
                if let Block::Text { citations, .. } = b
                    && citations.as_ref().is_some_and(|c| !c.is_empty())
                {
                    return Err(Error::new(format!(
                        "anthropic: messages[{index}].content[{j}].citations: citations are not permitted on user text blocks"
                    )));
                }
            }
        }
        let role = match message.role {
            oxa_ir::Role::User => ROLE_USER,
            oxa_ir::Role::Assistant => ROLE_ASSISTANT,
        };
        let (blocks, block_losses) = encode_request_blocks(
            &message.content,
            &format!("messages[{index}].content"),
            signature_gate.map(|gate| (gate, index as i64)),
        )?;
        losses.extend(block_losses);
        let content = if shorthand {
            let Block::Text { text, .. } = &req.messages[0].content[0] else {
                unreachable!("shorthand checked the single text block above");
            };
            ContentValue::Text(text.clone())
        } else if blocks.is_empty() {
            ContentValue::Json(serde_json::json!([{"type": "text", "text": ""}]))
        } else {
            ContentValue::Blocks(blocks)
        };
        out.messages.push(Message {
            role: role.to_string(),
            content: Some(content),
            ..Message::default()
        });
    }
    emit_groups_at(req, req.messages.len(), &mut out, &mut losses)?;

    let max_tokens = match req.params.as_ref().and_then(|params| params.max_tokens) {
        Some(max_tokens) => max_tokens,
        None => {
            losses.push(loss(
                "params",
                "max_tokens",
                LossReason::Degraded,
                format!(
                    "Anthropic Messages requires max_tokens; defaulting to {DEFAULT_MAX_TOKENS}"
                ),
            ));
            DEFAULT_MAX_TOKENS
        }
    };
    out.max_tokens = max_tokens;
    if let Some(params) = &req.params {
        out.temperature = params.temperature;
        out.top_p = params.top_p;
        if params.verbosity.is_some() {
            losses.push(loss(
                "params.verbosity",
                "verbosity",
                LossReason::UnmappedField,
                "",
            ));
        }
        if params.logprobs.is_some() {
            losses.push(loss(
                "params.logprobs",
                "logprobs",
                LossReason::UnmappedField,
                "Anthropic Messages has no log-probability sampling parameter",
            ));
        }
        if params.top_logprobs.is_some() {
            losses.push(loss(
                "params.top_logprobs",
                "top_logprobs",
                LossReason::UnmappedField,
                "Anthropic Messages has no log-probability sampling parameter",
            ));
        }
        out.stop_sequences = params
            .stop_sequences
            .clone()
            .filter(|sequences| !sequences.is_empty());
    }
    let nat_losses = crate::native::encode_request_native(req, &mut out)?;
    losses.extend(nat_losses);
    if let Some(format) = req.params.as_ref().and_then(|p| p.response_format.as_ref()) {
        match format {
            oxa_ir::ResponseFormat::JsonSchema {
                name,
                description,
                schema,
                strict,
                ..
            } => {
                let config = out.output_config.get_or_insert_with(Default::default);
                config.format = Some(serde_json::json!({"type":"json_schema", "schema":schema}));
                for (field, present) in [
                    ("name", !name.is_empty()),
                    (
                        "description",
                        description.as_ref().is_some_and(|s| !s.is_empty()),
                    ),
                    ("strict", strict.is_some()),
                ] {
                    if present {
                        losses.push(loss(
                            format!("params.response_format.{field}"),
                            field,
                            LossReason::UnmappedField,
                            "",
                        ));
                    }
                }
            }
            _ => losses.push(loss(
                "params.response_format",
                "response_format",
                LossReason::UnmappedField,
                "",
            )),
        }
    }
    Ok((out, losses))
}

fn encode_request_citations(
    cites: &[oxa_ir::TextCitation],
    path: &str,
) -> Result<(Option<serde_json::Value>, Vec<Loss>), Error> {
    let mut losses = Vec::new();
    let mut items = Vec::new();
    let mut has_openai = false;
    for (i, c) in cites.iter().enumerate() {
        if c.source == "openai" {
            has_openai = true;
            continue;
        }
        if c.source != "anthropic" {
            return Err(Error::new(format!(
                "anthropic: {path}[{i}]: unknown citation source {:?}",
                c.source
            )));
        }
        let mut obj: serde_json::Map<String, serde_json::Value> =
            serde_json::from_str(&c.value).map_err(|e| Error::new(e.to_string()))?;
        if let Some(fid) = obj.remove("file_id")
            && !fid.is_null()
        {
            losses.push(Loss {
                path: format!("{path}[{i}].file_id"),
                field: "file_id".to_string(),
                reason: LossReason::UnmappedField,
                detail: "response citation file_id has no request-side representation".to_string(),
            });
        }
        items.push(serde_json::Value::Object(obj));
    }
    if has_openai {
        losses.push(Loss {
            path: path.to_string(),
            field: "citations".to_string(),
            reason: LossReason::UnsupportedSemantic,
            detail: "openai text annotations; the target face cannot preserve source locations and replay metadata".to_string(),
        });
    }
    let wire = if items.is_empty() {
        None
    } else {
        Some(serde_json::Value::Array(items))
    };
    Ok((wire, losses))
}

pub(crate) fn encode_response_citations(
    cites: &[oxa_ir::TextCitation],
    path: &str,
) -> Result<(Option<serde_json::Value>, Vec<Loss>), Error> {
    let mut losses = Vec::new();
    let mut items = Vec::new();
    let mut has_openai = false;
    for (i, c) in cites.iter().enumerate() {
        if c.source == "openai" {
            has_openai = true;
            continue;
        }
        if c.source != "anthropic" {
            return Err(Error::new(format!(
                "anthropic: citations[{i}]: unknown citation source {:?}",
                c.source
            )));
        }
        let val: serde_json::Value =
            serde_json::from_str(&c.value).map_err(|e| Error::new(e.to_string()))?;
        items.push(val);
    }
    if has_openai {
        losses.push(Loss {
            path: path.to_string(),
            field: "citations".to_string(),
            reason: LossReason::UnsupportedSemantic,
            detail: "openai text annotations; the target face cannot preserve source locations and replay metadata".to_string(),
        });
    }
    let wire = if items.is_empty() {
        None
    } else {
        Some(serde_json::Value::Array(items))
    };
    Ok((wire, losses))
}

fn encode_request_blocks(
    blocks: &[Block],
    path: &str,
    signature_gate: Option<(&oxa_ir::SignatureGate, i64)>,
) -> Result<(Vec<BlockWire>, Vec<Loss>), Error> {
    let mut out = Vec::with_capacity(blocks.len());
    let mut losses = Vec::new();
    for (index, block) in blocks.iter().enumerate() {
        oxa_ir::validate_block_standard_fields(block, &format!("{path}[{index}]"))
            .map_err(|error| Error::new(format!("anthropic: {error}")))?;
        let (mut encoded, block_losses, mapped) = encode_request_block(
            block,
            &format!("{path}[{index}]"),
            signature_gate.map(|(gate, message_index)| (gate, message_index, index as i64)),
        )?;
        if mapped {
            let native = block.native();
            if let Some(cc) = crate::native::get_block_cache_control(native) {
                encoded.cache_control = Some(cc);
            }
            out.push(encoded);
        }
        losses.extend(block_losses);
        let native = block.native();
        for (ann_idx, ann) in native.iter().enumerate() {
            if ann.source == oxa_ir::NATIVE_SOURCE_OPENAI
                && ann.kind == oxa_ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT
            {
                losses.extend(oxa_ir::breakpoint_translation_losses(
                    &ann.value,
                    &format!("{path}[{index}].native[{ann_idx}]"),
                ));
            }
        }
    }
    Ok((out, losses))
}

fn part_signature_losses(signature: &Option<String>, path: &str) -> Vec<Loss> {
    if signature.as_ref().is_some_and(|s| !s.is_empty()) {
        vec![loss(
            format!("{path}.signature"),
            "signature",
            LossReason::UnmappedField,
            "Anthropic carries no signature field on text or tool_use blocks",
        )]
    } else {
        Vec::new()
    }
}

/// Returns (wire block, losses, mapped).
fn encode_request_block(
    block: &Block,
    path: &str,
    signature_gate: Option<(&oxa_ir::SignatureGate, i64, i64)>,
) -> Result<(BlockWire, Vec<Loss>, bool), Error> {
    match block {
        Block::Text {
            text,
            citations,
            signature,
            phase,
            ..
        } => {
            let (wire_cites, mut cite_losses) = if let Some(cites) = citations {
                encode_request_citations(cites, &format!("{path}.citations"))?
            } else {
                (None, Vec::new())
            };
            cite_losses.extend(part_signature_losses(signature, path));
            cite_losses.extend(oxa_ir::phase_omissions(
                &format!("{path}.phase"),
                phase.as_deref(),
            ));
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_TEXT.to_string(),
                    text: text.clone(),
                    citations: wire_cites,
                    ..BlockWire::default()
                },
                cite_losses,
                true,
            ))
        }
        Block::EncryptedContent { .. } => Ok((
            BlockWire::default(),
            vec![loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::ENCRYPTED_CONTENT_LOSS_DETAIL,
            )],
            false,
        )),
        Block::RedactedThinking { data, .. } => Ok((
            BlockWire {
                kind: BLOCK_TYPE_REDACTED_THINKING.to_string(),
                data: Some(data.clone()),
                ..BlockWire::default()
            },
            Vec::new(),
            true,
        )),
        Block::Thinking {
            thinking,
            signature,
            kind,
            ..
        } => {
            // An empty signature is absent (the Go zero-value convention), so
            // Some("") replays as unsigned with the degraded loss.
            let mut signature = signature
                .as_deref()
                .filter(|signature| !signature.is_empty())
                .map(str::to_string);
            if let Some((gate, message_index, block_index)) = signature_gate {
                let (resolved, gate_loss) = gate.resolve(
                    oxa_ir::request_signature_ref(message_index, block_index),
                    block,
                    path,
                );
                if let Some(gate_loss) = gate_loss {
                    return Ok((
                        BlockWire {
                            kind: BLOCK_TYPE_THINKING.to_string(),
                            thinking: Some(thinking.clone()),
                            signature: None,
                            ..BlockWire::default()
                        },
                        vec![gate_loss],
                        true,
                    ));
                }
                signature = if resolved.is_empty() {
                    None
                } else {
                    Some(resolved)
                };
            }
            let mut losses = if signature.is_none() {
                vec![loss(
                    path,
                    "signature",
                    LossReason::Degraded,
                    "unsigned thinking block; Anthropic may reject on replay",
                )]
            } else {
                Vec::new()
            };
            losses.extend(oxa_ir::thinking_kind_omissions(
                &format!("{path}.kind"),
                kind.as_deref(),
            ));
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_THINKING.to_string(),
                    thinking: Some(thinking.clone()),
                    signature,
                    ..BlockWire::default()
                },
                losses,
                true,
            ))
        }
        Block::Image {
            media_type,
            data,
            url,
            ..
        } => encode_image_block(media_type.as_deref(), data.as_deref(), url.as_deref(), path),
        Block::Audio { .. } => Ok((
            BlockWire::default(),
            vec![loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                "audio input has no representation on the target face",
            )],
            false,
        )),
        Block::Document {
            media_type,
            data,
            url,
            file_id,
            text,
            content_text,
            content,
            native,
        } => {
            let (mut wire, doc_losses, mapped) = encode_document_block(
                media_type.as_deref(),
                data.as_deref(),
                url.as_deref(),
                file_id.as_deref(),
                text.as_deref(),
                content_text.as_deref(),
                content,
                native,
                path,
            )?;
            if mapped && let Some(cc) = crate::native::get_block_cache_control(native) {
                wire.cache_control = Some(cc);
            }
            Ok((wire, doc_losses, mapped))
        }
        Block::ToolUse {
            id,
            name,
            input,
            signature,
            ..
        } => {
            if id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if name.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.name is required")));
            }
            let raw = input_from_ir_string(input, path)?;
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_TOOL_USE.to_string(),
                    id: id.clone(),
                    name: name.clone(),
                    input: Some(raw),
                    ..BlockWire::default()
                },
                part_signature_losses(signature, path),
                true,
            ))
        }
        Block::ToolResult { .. } => encode_tool_result_block(block, path),
        Block::CustomToolUse {
            id, name, input, ..
        } => {
            if id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if name.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.name is required")));
            }
            let raw_json = serde_json::json!({"input": input}).to_string();
            let raw = RawValue::from_string(raw_json).map_err(|e| Error::new(e.to_string()))?;
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_TOOL_USE.to_string(),
                    id: id.clone(),
                    name: name.clone(),
                    input: Some(raw),
                    ..BlockWire::default()
                },
                Vec::new(),
                true,
            ))
        }
        Block::CustomToolResult {
            tool_use_id,
            output,
            status,
            ..
        } => {
            if tool_use_id.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: {path}.tool_use_id is required"
                )));
            }
            match output {
                oxa_ir::CustomToolOutput::Text(t) => Ok((
                    BlockWire {
                        kind: BLOCK_TYPE_TOOL_RESULT.to_string(),
                        tool_use_id: tool_use_id.clone(),
                        content: Some(ContentValue::Text(t.clone())),
                        status: status.clone().filter(|s| !s.is_empty()),
                        ..BlockWire::default()
                    },
                    Vec::new(),
                    true,
                )),
                oxa_ir::CustomToolOutput::Content(blocks) => {
                    let mut content_wires = Vec::new();
                    let mut losses = Vec::new();
                    for (i, inner) in blocks.iter().enumerate() {
                        let (mut w, l, mapped) =
                            encode_request_block(inner, &format!("{path}.output[{i}]"), None)?;
                        if mapped {
                            if let Some(cc) = crate::native::get_block_cache_control(inner.native())
                            {
                                w.cache_control = Some(cc);
                            }
                            content_wires.push(w);
                        }
                        losses.extend(l);
                    }
                    Ok((
                        BlockWire {
                            kind: BLOCK_TYPE_TOOL_RESULT.to_string(),
                            tool_use_id: tool_use_id.clone(),
                            content: Some(ContentValue::Blocks(content_wires)),
                            status: status.clone().filter(|s| !s.is_empty()),
                            ..BlockWire::default()
                        },
                        losses,
                        true,
                    ))
                }
            }
        }
        Block::ServerToolUse {
            id,
            name,
            input,
            caller,
            ..
        } => {
            if id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if name != "web_search" {
                return Err(Error::new(format!(
                    "anthropic: {path}.name must be \"web_search\""
                )));
            }
            let input_value = serde_json::value::RawValue::from_string(input.clone())
                .map_err(|e| Error::new(format!("anthropic: {path}.input: {e}")))?;
            let mut wire = BlockWire {
                kind: "server_tool_use".to_string(),
                id: id.clone(),
                name: name.clone(),
                input: Some(input_value),
                ..BlockWire::default()
            };
            if let Some(caller) = caller {
                wire.caller = Some(
                    serde_json::from_str(caller)
                        .map_err(|e| Error::new(format!("anthropic: {path}.caller: {e}")))?,
                );
            }
            Ok((wire, Vec::new(), true))
        }
        Block::WebSearchToolResult {
            tool_use_id,
            content,
            caller,
            ..
        } => {
            if tool_use_id.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: {path}.tool_use_id is required"
                )));
            }
            let content_value: serde_json::Value = serde_json::from_str(content)
                .map_err(|e| Error::new(format!("anthropic: {path}.content: {e}")))?;
            let mut wire = BlockWire {
                kind: "web_search_tool_result".to_string(),
                tool_use_id: tool_use_id.clone(),
                content: Some(ContentValue::Json(content_value)),
                ..BlockWire::default()
            };
            if let Some(caller) = caller {
                wire.caller = Some(
                    serde_json::from_str(caller)
                        .map_err(|e| Error::new(format!("anthropic: {path}.caller: {e}")))?,
                );
            }
            Ok((wire, Vec::new(), true))
        }
        Block::CompactionItem { .. } => Ok((
            BlockWire::default(),
            vec![loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::COMPACTION_ITEM_LOSS_DETAIL,
            )],
            false,
        )),
        Block::WebSearchCall { .. }
        | Block::ApplyPatchToolUse { .. }
        | Block::ApplyPatchToolResult { .. } => Ok((
            BlockWire::default(),
            vec![loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                "Anthropic has no native tool block mapping for this IR block",
            )],
            false,
        )),
        Block::Refusal { .. } => Ok((
            BlockWire::default(),
            vec![loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                "Anthropic does not support refusal content blocks in request history",
            )],
            false,
        )),
        Block::Compaction {
            content,
            encrypted_content,
            signature,
            tool_changes,
            extra,
            ..
        } => {
            if matches!(content, Some(Some(text)) if text.is_empty()) {
                return Err(Error::new(format!(
                    "anthropic: {path}.content cannot be empty"
                )));
            }
            let mut changes = Vec::new();
            let mut change_losses = Vec::new();
            if let Some(items) = tool_changes {
                for (i, change) in items.iter().enumerate() {
                    let (item, item_losses, mapped) =
                        encode_tool_change(change, &format!("{path}.tool_changes[{i}]"))?;
                    change_losses.extend(item_losses);
                    if !mapped {
                        return Err(Error::new(format!(
                            "anthropic: {path}.tool_changes[{i}] cannot be preserved"
                        )));
                    }
                    changes
                        .push(serde_json::to_value(item).map_err(|e| Error::new(e.to_string()))?);
                }
            }
            Ok((
                BlockWire {
                    kind: "compaction".into(),
                    content: content.as_ref().map(|value| match value {
                        Some(text) => ContentValue::Text(text.clone()),
                        None => ContentValue::Null,
                    }),
                    encrypted_content: encrypted_content.clone(),
                    signature: signature.clone(),
                    tool_changes: tool_changes.as_ref().map(|_| changes),
                    extra: extra.clone(),
                    ..BlockWire::default()
                },
                change_losses,
                true,
            ))
        }
        Block::ToolReference { tool_name, native } => {
            if tool_name.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: {path}.tool_name is required"
                )));
            }
            Ok((
                BlockWire {
                    kind: "tool_reference".to_string(),
                    tool_name: Some(tool_name.clone()),
                    cache_control: crate::native::get_block_cache_control(native),
                    ..BlockWire::default()
                },
                Vec::new(),
                true,
            ))
        }
    }
}

/// Returns (wire block, losses, mapped). The IR image must carry exactly one
/// of data or url; violations are dropped with a loss.
fn encode_document_content_item(
    block: &Block,
    path: &str,
) -> Result<(Option<BlockWire>, Vec<Loss>), Error> {
    match block {
        Block::Text {
            text,
            citations,
            signature,
            phase,
            native,
            ..
        } => {
            let (wire_cites, mut losses) = if let Some(cites) = citations {
                encode_request_citations(cites, &format!("{path}.citations"))?
            } else {
                (None, Vec::new())
            };
            losses.extend(part_signature_losses(signature, path));
            losses.extend(oxa_ir::phase_omissions(
                &format!("{path}.phase"),
                phase.as_deref(),
            ));
            Ok((
                Some(BlockWire {
                    kind: BLOCK_TYPE_TEXT.to_string(),
                    text: text.clone(),
                    citations: wire_cites,
                    cache_control: crate::native::get_block_cache_control(native),
                    ..BlockWire::default()
                }),
                losses,
            ))
        }
        Block::Image {
            media_type,
            data,
            url,
            native,
        } => {
            let (mut image, losses, mapped) =
                encode_image_block(media_type.as_deref(), data.as_deref(), url.as_deref(), path)?;
            if !mapped {
                return Ok((None, Vec::new()));
            }
            image.cache_control = crate::native::get_block_cache_control(native);
            Ok((Some(image), losses))
        }
        _ => Ok((None, Vec::new())),
    }
}

/// Encodes an IR document block to the Anthropic document wire shape
/// (N-AN-16): exactly one of data/url/file_id/text/content_text/content,
/// with document-level metadata restored from native annotations.
#[allow(clippy::too_many_arguments)]
fn encode_document_block(
    media_type: Option<&str>,
    data: Option<&str>,
    url: Option<&str>,
    file_id: Option<&str>,
    text: Option<&str>,
    content_text: Option<&str>,
    content: &[Block],
    native: &[oxa_ir::NativeAnnotation],
    path: &str,
) -> Result<(BlockWire, Vec<Loss>, bool), Error> {
    let has_data = data.is_some_and(|value| !value.is_empty());
    let has_url = url.is_some_and(|value| !value.is_empty());
    let has_file = file_id.is_some_and(|value| !value.is_empty());
    let has_text = text.is_some_and(|value| !value.is_empty());
    let has_content_text = content_text.is_some_and(|value| !value.is_empty());
    let has_content = !content.is_empty();
    let source_count = [
        has_data,
        has_url,
        has_file,
        has_text,
        has_content_text,
        has_content,
    ]
    .into_iter()
    .filter(|present| *present)
    .count();
    let invalid = |detail: &str| {
        Ok((
            BlockWire::default(),
            vec![Loss {
                path: path.to_string(),
                field: "document".into(),
                reason: LossReason::UnsupportedSemantic,
                detail: detail.to_string(),
            }],
            false,
        ))
    };
    let (source, losses) = if source_count != 1 {
        return invalid(
            "document must contain exactly one of data, url, file_id, text, content_text, or content",
        );
    } else if has_data {
        let Some(media_type) = media_type.filter(|value| !value.is_empty()) else {
            return invalid("base64 document data requires media_type");
        };
        (
            SourceWire {
                kind: SOURCE_TYPE_BASE64.to_string(),
                media_type: media_type.to_string(),
                data: data.unwrap_or_default().to_string(),
                ..SourceWire::default()
            },
            Vec::new(),
        )
    } else if has_url {
        if media_type.is_some_and(|value| !value.is_empty()) {
            return invalid("url document must not carry media_type");
        }
        (
            SourceWire {
                kind: SOURCE_TYPE_URL.to_string(),
                url: url.unwrap_or_default().to_string(),
                ..SourceWire::default()
            },
            Vec::new(),
        )
    } else if has_file {
        if media_type.is_some_and(|value| !value.is_empty()) {
            return invalid("file document must not carry media_type");
        }
        (
            SourceWire {
                kind: SOURCE_TYPE_FILE.to_string(),
                file_id: file_id.unwrap_or_default().to_string(),
                ..SourceWire::default()
            },
            Vec::new(),
        )
    } else if has_text {
        if media_type != Some("text/plain") {
            return invalid("plain-text document requires media_type text/plain");
        }
        (
            SourceWire {
                kind: SOURCE_TYPE_TEXT.to_string(),
                media_type: "text/plain".to_string(),
                data: text.unwrap_or_default().to_string(),
                ..SourceWire::default()
            },
            Vec::new(),
        )
    } else if has_content_text {
        if media_type.is_some_and(|value| !value.is_empty()) {
            return invalid("content document must not carry media_type");
        }
        (
            SourceWire {
                kind: SOURCE_TYPE_CONTENT.to_string(),
                content: Some(serde_json::Value::String(
                    content_text.unwrap_or_default().to_string(),
                )),
                ..SourceWire::default()
            },
            Vec::new(),
        )
    } else {
        if media_type.is_some_and(|value| !value.is_empty()) {
            return invalid("content document must not carry media_type");
        }
        let mut items = Vec::with_capacity(content.len());
        let mut item_losses = Vec::new();
        for (index, block) in content.iter().enumerate() {
            let item_path = format!("{path}.content[{index}]");
            let (item, losses) = encode_document_content_item(block, &item_path)?;
            let Some(item) = item else {
                return invalid("document content item must be a text or image block");
            };
            items.push(serde_json::to_value(&item).map_err(|err| Error::new(err.to_string()))?);
            item_losses.extend(losses);
        }
        (
            SourceWire {
                kind: SOURCE_TYPE_CONTENT.to_string(),
                content: Some(serde_json::Value::Array(items)),
                ..SourceWire::default()
            },
            item_losses,
        )
    };
    let mut wire = BlockWire {
        kind: BLOCK_TYPE_DOCUMENT.to_string(),
        source: Some(source),
        ..BlockWire::default()
    };
    for n in native {
        if n.source != oxa_ir::NATIVE_SOURCE_ANTHROPIC {
            continue;
        }
        let parsed: serde_json::Value = match serde_json::from_str(&n.value) {
            Ok(value) => value,
            Err(_) => continue,
        };
        match n.kind.as_str() {
            oxa_ir::NATIVE_KIND_DOCUMENT_TITLE => {
                if let Some(title) = parsed.as_str() {
                    wire.title = Some(title.to_string());
                }
            }
            oxa_ir::NATIVE_KIND_DOCUMENT_CONTEXT => {
                if let Some(context) = parsed.as_str() {
                    wire.context = Some(context.to_string());
                }
            }
            oxa_ir::NATIVE_KIND_DOCUMENT_CITATIONS if parsed.is_object() => {
                wire.citations = Some(parsed);
            }
            _ => {}
        }
    }
    Ok((wire, losses, true))
}

fn encode_image_block(
    media_type: Option<&str>,
    data: Option<&str>,
    url: Option<&str>,
    path: &str,
) -> Result<(BlockWire, Vec<Loss>, bool), Error> {
    let has_data = data.is_some_and(|value| !value.is_empty());
    let has_url = url.is_some_and(|value| !value.is_empty());
    if has_data == has_url {
        return Ok((
            BlockWire::default(),
            vec![invalid_image_loss(
                path,
                "image must contain exactly one of data or url",
            )],
            false,
        ));
    }
    if has_data {
        let Some(media_type) = media_type.filter(|value| !value.is_empty()) else {
            return Ok((
                BlockWire::default(),
                vec![invalid_image_loss(
                    path,
                    "base64 image data requires media_type",
                )],
                false,
            ));
        };
        return Ok((
            BlockWire {
                kind: BLOCK_TYPE_IMAGE.to_string(),
                source: Some(SourceWire {
                    kind: SOURCE_TYPE_BASE64.to_string(),
                    media_type: media_type.to_string(),
                    data: data.unwrap_or_default().to_string(),
                    url: String::new(),
                    file_id: String::new(),
                    content: None,
                    has_media_type: false,
                    has_data: false,
                    has_url: false,
                    has_file_id: false,
                    has_content: false,
                }),
                ..BlockWire::default()
            },
            Vec::new(),
            true,
        ));
    }
    if media_type.is_some_and(|value| !value.is_empty()) {
        return Ok((
            BlockWire::default(),
            vec![invalid_image_loss(
                path,
                "URL image must not carry media_type",
            )],
            false,
        ));
    }
    Ok((
        BlockWire {
            kind: BLOCK_TYPE_IMAGE.to_string(),
            source: Some(SourceWire {
                kind: SOURCE_TYPE_URL.to_string(),
                url: url.unwrap_or_default().to_string(),
                ..SourceWire::default()
            }),
            ..BlockWire::default()
        },
        Vec::new(),
        true,
    ))
}

fn encode_tool_result_block(
    block: &Block,
    path: &str,
) -> Result<(BlockWire, Vec<Loss>, bool), Error> {
    let Block::ToolResult {
        tool_use_id,
        content,
        is_error,
        status,
        native,
    } = block
    else {
        return Err(Error::new(format!(
            "anthropic: {path} is not a tool_result block"
        )));
    };
    if tool_use_id.is_empty() {
        return Err(Error::new(format!(
            "anthropic: {path}.tool_use_id is required"
        )));
    }
    let mut wire_content: Vec<BlockWire> = Vec::with_capacity(content.len());
    let mut losses = Vec::new();
    for (index, inner) in content.iter().enumerate() {
        let content_path = format!("{path}.content[{index}]");
        match inner {
            Block::RedactedThinking { .. } => {
                return Err(Error::new(format!(
                    "anthropic: {content_path}: redacted_thinking is not permitted in tool_result"
                )));
            }
            Block::EncryptedContent { .. } => {
                return Err(Error::new(format!(
                    "anthropic: {content_path}: encrypted_content is not permitted in tool_result"
                )));
            }
            Block::Text {
                text,
                native,
                citations,
                signature,
                phase,
                ..
            } => {
                losses.extend(part_signature_losses(signature, &content_path));
                losses.extend(oxa_ir::phase_omissions(
                    &format!("{content_path}.phase"),
                    phase.as_deref(),
                ));
                if citations.as_ref().is_some_and(|c| !c.is_empty()) {
                    return Err(Error::new(format!(
                        "anthropic: {content_path}.citations: citations are not permitted in tool_result"
                    )));
                }
                wire_content.push(BlockWire {
                    kind: BLOCK_TYPE_TEXT.to_string(),
                    cache_control: crate::native::get_block_cache_control(native),
                    text: text.clone(),
                    ..BlockWire::default()
                })
            }
            Block::Image {
                media_type,
                data,
                url,
                native,
            } => {
                let (mut image, image_losses, mapped) = encode_image_block(
                    media_type.as_deref(),
                    data.as_deref(),
                    url.as_deref(),
                    &content_path,
                )?;
                if mapped {
                    if let Some(cc) = crate::native::get_block_cache_control(native) {
                        image.cache_control = Some(cc);
                    }
                    wire_content.push(image);
                }
                losses.extend(image_losses);
            }
            Block::Audio { .. } => {
                losses.push(loss(
                    content_path,
                    "type",
                    LossReason::UnsupportedSemantic,
                    "audio input has no representation on the target face",
                ));
            }
            Block::Document {
                media_type,
                data,
                url,
                file_id,
                text,
                content_text,
                content,
                native,
            } => {
                let (mut doc, doc_losses, mapped) = encode_document_block(
                    media_type.as_deref(),
                    data.as_deref(),
                    url.as_deref(),
                    file_id.as_deref(),
                    text.as_deref(),
                    content_text.as_deref(),
                    content,
                    native,
                    &content_path,
                )?;
                if mapped {
                    if let Some(cc) = crate::native::get_block_cache_control(native) {
                        doc.cache_control = Some(cc);
                    }
                    wire_content.push(doc);
                }
                losses.extend(doc_losses);
            }
            Block::ToolReference { tool_name, native } => {
                if tool_name.is_empty() {
                    return Err(Error::new(format!(
                        "anthropic: {content_path}.tool_name is required"
                    )));
                }
                wire_content.push(BlockWire {
                    kind: "tool_reference".to_string(),
                    tool_name: Some(tool_name.clone()),
                    cache_control: crate::native::get_block_cache_control(native),
                    ..BlockWire::default()
                });
            }
            _ => losses.push(unsupported_block_loss(
                &content_path,
                "this IR block type has no Anthropic equivalent in this position".to_string(),
            )),
        }
    }
    Ok((
        BlockWire {
            kind: BLOCK_TYPE_TOOL_RESULT.to_string(),
            tool_use_id: tool_use_id.clone(),
            content: Some(ContentValue::Blocks(wire_content)),
            is_error: status.as_deref().is_none_or(str::is_empty) && is_error == &Some(true),
            status: status.clone().filter(|s| !s.is_empty()),
            cache_control: crate::native::get_block_cache_control(native),
            ..BlockWire::default()
        },
        losses,
        true,
    ))
}

/// Converts an IR response to an Anthropic Messages wire response (IR →
/// face). Near-identity; the envelope fields type ("message") and role
/// ("assistant") are rendered defaults and record no loss
/// (vectors/README.md "From-ir rendering defaults").
pub fn encode_response(resp: &IrResponse, config: &Config) -> Result<(Response, Vec<Loss>), Error> {
    oxa_ir::validate_usage(&resp.usage)
        .map_err(|error| Error::new(format!("anthropic: {error}")))?;
    let mut out = Response {
        id: resp.id.clone(),
        kind: TYPE_MESSAGE.to_string(),
        role: ROLE_ASSISTANT.to_string(),
        model: config.map_model(&resp.model),
        usage: Some(UsageWire {
            input_tokens: resp.usage.input_tokens,
            output_tokens: resp.usage.output_tokens,
            cache_creation_input_tokens: resp.usage.cache_creation_input_tokens,
            cache_read_input_tokens: resp.usage.cache_read_input_tokens,
        }),
        ..Response::default()
    };
    let mut losses = oxa_ir::cache_write_usage_omissions(&resp.usage);
    for (index, block) in resp.content.iter().enumerate() {
        let block_path = format!("content[{index}]");
        oxa_ir::validate_block_standard_fields(block, &block_path)
            .map_err(|error| Error::new(format!("anthropic: {error}")))?;
        if let Block::Refusal { phase, .. } = block {
            losses.extend(oxa_ir::phase_omissions(
                &format!("{block_path}.phase"),
                phase.as_deref(),
            ));
        }
        let (encoded, block_losses, mapped) = encode_response_block(block, &block_path)?;
        if mapped {
            out.content.push(encoded);
        }
        losses.extend(block_losses);
    }
    let has_native_call = resp
        .content
        .iter()
        .any(|block| matches!(block, Block::ToolUse { .. } | Block::CustomToolUse { .. }));
    let has_unsupported = resp
        .content
        .iter()
        .any(|block| matches!(block, Block::ApplyPatchToolUse { .. }));
    let mut refusal_block = None;
    for (i, b) in resp.content.iter().enumerate() {
        if let Block::Refusal {
            refusal, category, ..
        } = b
        {
            if refusal_block.is_none() {
                refusal_block = Some((refusal, category));
            } else {
                losses.push(loss(
                    format!("content[{i}]"),
                    "refusal",
                    LossReason::UnsupportedSemantic,
                    "Anthropic stop_details supports only a single refusal; subsequent refusal block dropped",
                ));
            }
        }
    }
    let effective_stop = if refusal_block.is_some() {
        StopReason::Refusal
    } else if resp.stop_reason == StopReason::ToolUse && has_unsupported && !has_native_call {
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
    let (reason, seq) = encode_stop_reason(effective_stop, resp.stop_sequence.as_deref())?;
    out.stop_reason = reason.to_string();
    out.stop_sequence = seq.unwrap_or_default();
    if effective_stop == StopReason::Refusal {
        out.stop_details = Some(crate::types::StopDetailsWire {
            kind: "refusal".to_string(),
            category: refusal_block
                .and_then(|(_, cat)| cat.as_ref().filter(|c| !c.is_empty()).cloned()),
            explanation: refusal_block.and_then(|(refusal, _)| {
                if refusal.is_empty() {
                    None
                } else {
                    Some(refusal.clone())
                }
            }),
            resumption: None,
        });
    }
    if let Some(ref resumption) = resp.resumption {
        if resumption.kind.is_empty() {
            return Err(Error::new("anthropic: resumption type cannot be empty"));
        }
        let mut wire_resumption = serde_json::Map::new();
        wire_resumption.insert(
            "type".into(),
            serde_json::Value::String(resumption.kind.clone()),
        );
        if let Some(ref token) = resumption.token {
            wire_resumption.insert("token".into(), serde_json::Value::String(token.clone()));
        }
        let wire_resumption = serde_json::Value::Object(wire_resumption);
        if let Some(ref mut details) = out.stop_details {
            details.resumption = Some(wire_resumption);
        } else {
            out.stop_details = Some(crate::types::StopDetailsWire {
                kind: reason.to_string(),
                category: None,
                explanation: None,
                resumption: Some(wire_resumption),
            });
        }
    }
    Ok((out, losses))
}

/// Explicit Anthropic encode entry reading the non-document terminal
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
                    "anthropic: requires_action terminal has no tool call block",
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

pub(crate) fn encode_stop_reason(
    stop: StopReason,
    seq: Option<&str>,
) -> Result<(&'static str, Option<String>), Error> {
    match stop {
        StopReason::EndTurn => Ok((STOP_REASON_END_TURN, None)),
        StopReason::MaxTokens => Ok((STOP_REASON_MAX_TOKENS, None)),
        StopReason::StopSequence => {
            let s = seq.filter(|s| !s.is_empty()).map(|s| s.to_string());
            Ok((STOP_REASON_STOP_SEQUENCE, s))
        }
        StopReason::ToolUse => Ok((STOP_REASON_TOOL_USE, None)),
        StopReason::Refusal => Ok((STOP_REASON_REFUSAL, None)),
        StopReason::Other => Err(Error::new(
            "anthropic: stop reason \"other\" has no Anthropic equivalent",
        )),
    }
}

/// Returns (wire block, losses, mapped).
fn encode_response_block(block: &Block, path: &str) -> Result<(BlockWire, Vec<Loss>, bool), Error> {
    match block {
        Block::Text {
            text,
            citations,
            signature,
            phase,
            ..
        } => {
            let (wire_cites, mut cite_losses) = if let Some(cites) = citations {
                encode_response_citations(cites, &format!("{path}.citations"))?
            } else {
                (None, Vec::new())
            };
            cite_losses.extend(part_signature_losses(signature, path));
            cite_losses.extend(oxa_ir::phase_omissions(
                &format!("{path}.phase"),
                phase.as_deref(),
            ));
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_TEXT.to_string(),
                    text: text.clone(),
                    citations: wire_cites,
                    ..BlockWire::default()
                },
                cite_losses,
                true,
            ))
        }
        Block::EncryptedContent { .. } => Ok((
            BlockWire::default(),
            vec![loss(
                path,
                "type",
                LossReason::UnsupportedSemantic,
                oxa_ir::ENCRYPTED_CONTENT_LOSS_DETAIL,
            )],
            false,
        )),
        Block::RedactedThinking { data, .. } => Ok((
            BlockWire {
                kind: BLOCK_TYPE_REDACTED_THINKING.to_string(),
                data: Some(data.clone()),
                ..BlockWire::default()
            },
            Vec::new(),
            true,
        )),
        Block::Thinking {
            thinking,
            signature,
            kind,
            ..
        } => {
            // An empty signature is absent (the Go zero-value convention), so
            // Some("") replays as unsigned with the degraded loss.
            let signature = signature
                .as_deref()
                .filter(|signature| !signature.is_empty());
            let mut losses = if signature.is_none() {
                vec![loss(
                    path,
                    "signature",
                    LossReason::Degraded,
                    "unsigned thinking block; Anthropic may reject on replay",
                )]
            } else {
                Vec::new()
            };
            losses.extend(oxa_ir::thinking_kind_omissions(
                &format!("{path}.kind"),
                kind.as_deref(),
            ));
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_THINKING.to_string(),
                    thinking: Some(thinking.clone()),
                    signature: signature.map(str::to_string),
                    ..BlockWire::default()
                },
                losses,
                true,
            ))
        }
        Block::Image {
            media_type,
            data,
            url,
            ..
        } => encode_image_block(media_type.as_deref(), data.as_deref(), url.as_deref(), path),
        Block::ToolUse {
            id,
            name,
            input,
            signature,
            ..
        } => {
            if id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if name.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.name is required")));
            }
            let raw: Box<RawValue> = input_from_ir_string(input, path)?;
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_TOOL_USE.to_string(),
                    id: id.clone(),
                    name: name.clone(),
                    input: Some(raw),
                    ..BlockWire::default()
                },
                part_signature_losses(signature, path),
                true,
            ))
        }
        Block::CustomToolUse {
            id, name, input, ..
        } => {
            if id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if name.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.name is required")));
            }
            let raw_json = serde_json::json!({"input": input}).to_string();
            let raw = RawValue::from_string(raw_json).map_err(|e| Error::new(e.to_string()))?;
            Ok((
                BlockWire {
                    kind: BLOCK_TYPE_TOOL_USE.to_string(),
                    id: id.clone(),
                    name: name.clone(),
                    input: Some(raw),
                    ..BlockWire::default()
                },
                Vec::new(),
                true,
            ))
        }
        Block::Refusal { .. } => Ok((BlockWire::default(), Vec::new(), false)),
        Block::ServerToolUse {
            id,
            name,
            input,
            caller,
            ..
        } => {
            if id.is_empty() {
                return Err(Error::new(format!("anthropic: {path}.id is required")));
            }
            if name != "web_search" {
                return Err(Error::new(format!(
                    "anthropic: {path}.name must be \"web_search\""
                )));
            }
            let input_value = RawValue::from_string(input.clone())
                .map_err(|e| Error::new(format!("anthropic: {path}.input: {e}")))?;
            let mut wire = BlockWire {
                kind: "server_tool_use".to_string(),
                id: id.clone(),
                name: name.clone(),
                input: Some(input_value),
                ..BlockWire::default()
            };
            if let Some(caller) = caller {
                wire.caller = Some(
                    serde_json::from_str(caller)
                        .map_err(|e| Error::new(format!("anthropic: {path}.caller: {e}")))?,
                );
            }
            Ok((wire, Vec::new(), true))
        }
        Block::WebSearchToolResult {
            tool_use_id,
            content,
            caller,
            ..
        } => {
            if tool_use_id.is_empty() {
                return Err(Error::new(format!(
                    "anthropic: {path}.tool_use_id is required"
                )));
            }
            let content_value: serde_json::Value = serde_json::from_str(content)
                .map_err(|e| Error::new(format!("anthropic: {path}.content: {e}")))?;
            let mut wire = BlockWire {
                kind: "web_search_tool_result".to_string(),
                tool_use_id: tool_use_id.clone(),
                content: Some(ContentValue::Json(content_value)),
                ..BlockWire::default()
            };
            if let Some(caller) = caller {
                wire.caller = Some(
                    serde_json::from_str(caller)
                        .map_err(|e| Error::new(format!("anthropic: {path}.caller: {e}")))?,
                );
            }
            Ok((wire, Vec::new(), true))
        }
        _ => Ok((
            BlockWire::default(),
            vec![unsupported_block_loss(
                path,
                "this IR block type has no Anthropic equivalent in this position".to_string(),
            )],
            false,
        )),
    }
}

fn encode_anthropic_metadata(
    metadata: Option<&std::collections::BTreeMap<String, String>>,
    losses: &mut Vec<Loss>,
) -> Option<serde_json::Value> {
    let metadata = metadata.filter(|value| !value.is_empty())?;
    let mut user_id = None;
    for (key, value) in metadata {
        if key == "user_id" {
            user_id = Some(value.clone());
            continue;
        }
        losses.push(loss(
            format!("metadata.{key}"),
            key,
            LossReason::UnmappedField,
            "Anthropic request metadata only preserves user_id; this IR metadata key is dropped.",
        ));
    }
    user_id.map(|value| serde_json::json!({ "user_id": value }))
}
