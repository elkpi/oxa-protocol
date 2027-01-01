use crate::types::*;
use crate::{Config, Error, Request, Response, decode_request, decode_response};
use oxa_ir::{Loss, Request as IrRequest, Response as IrResponse};
use serde::Deserialize;
use serde_json::{Value, value::RawValue};

#[derive(Default, Deserialize)]
#[serde(default)]
struct RawRequest<'a> {
    model: String,
    system: Option<SystemValue>,
    #[serde(borrow)]
    messages: Vec<RawMessage<'a>>,
    max_tokens: i64,
    temperature: Option<f64>,
    top_p: Option<f64>,
    top_k: Option<i64>,
    stop_sequences: Option<Vec<String>>,
    thinking: Option<ThinkingWire>,
    metadata: Option<Value>,
    #[serde(borrow)]
    tools: Option<Vec<&'a RawValue>>,
    tool_choice: Option<ToolChoiceWire>,
    cache_control: Option<Value>,
    output_config: Option<OutputConfigWire>,
    context_management: Option<ContextManagementWire>,
    resumption: Option<Value>,
}

#[derive(Deserialize)]
struct RawMessage<'a> {
    role: String,
    #[serde(borrow)]
    content: Option<&'a RawValue>,
    #[serde(default)]
    clear_at: Option<Value>,
    #[serde(default)]
    output_config: Option<Value>,
}

pub fn decode_request_json(raw: &str, config: &Config) -> Result<(IrRequest, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    if let Some(output_config) = oxa_ir::raw_json_at(raw, &["output_config"])
        .map_err(|error| Error::new(error.to_string()))?
        && output_config != "null"
        && oxa_ir::raw_json_at(output_config, &["format"])
            .map_err(|error| Error::new(error.to_string()))?
            == Some("null")
    {
        return Err(Error::new(
            "anthropic: output_config.format must be an object",
        ));
    }
    let cleaned = crate::audit::clean_json(root, "request")?;
    let source: RawRequest<'_> =
        serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
    let messages = source
        .messages
        .into_iter()
        .map(|message| {
            let content = message
                .content
                .map(|value| serde_json::from_str(value.get()))
                .transpose()
                .map_err(|error| Error::new(error.to_string()))?;
            Ok(Message {
                role: message.role,
                content,
                clear_at: message.clear_at,
                output_config: message.output_config,
            })
        })
        .collect::<Result<Vec<_>, Error>>()?;
    let tools = match source.tools {
        Some(raw_tools) => {
            let mut list = Vec::with_capacity(raw_tools.len());
            for (idx, raw_tool) in raw_tools.into_iter().enumerate() {
                let mut wire: ToolWire = serde_json::from_str(raw_tool.get())
                    .map_err(|error| Error::new(format!("anthropic: tools[{idx}]: {error}")))?;
                wire.raw_definition = Some(raw_tool.get().to_string());
                list.push(wire);
            }
            Some(list)
        }
        None => None,
    };
    let wire = Request {
        model: source.model,
        system: source.system,
        messages,
        max_tokens: source.max_tokens,
        temperature: source.temperature,
        top_p: source.top_p,
        top_k: source.top_k,
        stop_sequences: source.stop_sequences,
        thinking: source.thinking,
        metadata: source.metadata,
        tools,
        tool_choice: source.tool_choice,
        cache_control: source.cache_control,
        output_config: source.output_config,
        context_management: source.context_management,
        resumption: source.resumption,
    };
    let (mut value, losses) = decode_request(&wire, config)?;
    // Anthropic decoding emits one IR tool per wire tool, in the same order.
    // Pair by position, including native and custom tools, so duplicate names
    // cannot attach one function's schema source to another.
    if let (Some(tools), Some(raw_tools)) = (
        value.tools.as_mut(),
        oxa_ir::raw_json_at(raw, &["tools"]).map_err(|error| Error::new(error.to_string()))?,
    ) {
        let entries: Vec<&RawValue> =
            serde_json::from_str(raw_tools).map_err(|error| Error::new(error.to_string()))?;
        for (tool, entry) in tools.iter_mut().zip(entries) {
            if tool.input_schema.is_some() {
                let fields: std::collections::BTreeMap<String, &RawValue> =
                    serde_json::from_str(entry.get())
                        .map_err(|error| Error::new(error.to_string()))?;
                if let Some(schema) = fields.get("input_schema") {
                    tool.input_schema_raw = Some(schema.get().to_owned());
                }
            }
        }
    }
    if let Some(oxa_ir::ResponseFormat::JsonSchema { schema_raw, .. }) = value
        .params
        .as_mut()
        .and_then(|p| p.response_format.as_mut())
    {
        *schema_raw = oxa_ir::raw_json_at(raw, &["output_config", "format", "schema"])
            .map_err(|error| Error::new(error.to_string()))?
            .map(str::to_owned);
    }
    Ok((value, crate::audit::audit_losses(raw, "request", losses)?))
}

/// 编码请求并保留响应 schema 的原始文本。
pub fn encode_request_json(req: &IrRequest, config: &Config) -> Result<(String, Vec<Loss>), Error> {
    let (wire, losses) = crate::encode_request(req, config)?;
    render_request_json(req, wire, losses)
}

/// [`encode_request_json`] under checked signature replay (spec/01 §3.10).
/// The schema source text and the sidecar mismatch check behave exactly as
/// the legacy entry (spec/01 §3.7.1).
pub fn encode_request_json_with_signatures(
    req: &IrRequest,
    options: &oxa_ir::SignatureOptions,
    config: &Config,
) -> Result<(String, Vec<Loss>), Error> {
    let (wire, losses) = crate::encode::encode_request_with_signatures(req, options, config)?;
    render_request_json(req, wire, losses)
}

/// Serializes the wire request and splices a verified response-format schema
/// source back in (spec/01 §3.7.1).
fn render_request_json(
    req: &IrRequest,
    wire: Request,
    losses: Vec<Loss>,
) -> Result<(String, Vec<Loss>), Error> {
    let text = serde_json::to_string(&wire).map_err(|error| Error::new(error.to_string()))?;
    if let Some(oxa_ir::ResponseFormat::JsonSchema {
        schema, schema_raw, ..
    }) = req.params.as_ref().and_then(|p| p.response_format.as_ref())
    {
        let text = oxa_ir::insert_schema_raw(
            text,
            &["output_config", "format", "schema"],
            schema,
            schema_raw.as_deref(),
        )
        .map_err(|error| Error::new(error.to_string()))?;
        return Ok((text, losses));
    }
    Ok((text, losses))
}

/// [`decode_response_json`] plus the non-document `anthropic` bindings of
/// every signed `thinking` block at its final IR position (spec/01 §3.10).
pub fn decode_response_json_with_signature_bindings(
    raw: &str,
    config: &Config,
) -> Result<(IrResponse, Vec<oxa_ir::SignatureBinding>, Vec<Loss>), Error> {
    let (response, losses) = decode_response_json(raw, config)?;
    let bindings =
        oxa_ir::response_signature_bindings(&response, oxa_ir::SignatureOrigin::Anthropic);
    Ok((response, bindings, losses))
}

pub fn decode_response_json(raw: &str, config: &Config) -> Result<(IrResponse, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    let cleaned = crate::audit::clean_json(root, "response")?;
    let wire: Response =
        serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
    let (value, losses) = decode_response(&wire, config)?;
    Ok((value, crate::audit::audit_losses(raw, "response", losses)?))
}
