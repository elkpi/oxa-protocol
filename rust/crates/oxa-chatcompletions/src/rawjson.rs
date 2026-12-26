use crate::{Config, Error, Request, Response, decode_request, decode_response};
use oxa_ir::{Loss, Request as IrRequest, Response as IrResponse};
use serde_json::value::RawValue;

pub fn decode_request_json(raw: &str, config: &Config) -> Result<(IrRequest, Vec<Loss>), Error> {
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    oxa_ir::reject_duplicate_keys(raw)
        .map_err(|error| Error::new(format!("chatcompletions: {error}")))?;
    let cleaned = crate::audit::clean_json(root, "request")?;
    let wire: Request =
        serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
    let (mut value, losses) = decode_request(&wire, config)?;
    if let Some(oxa_ir::ResponseFormat::JsonSchema { schema_raw, .. }) = value
        .params
        .as_mut()
        .and_then(|p| p.response_format.as_mut())
    {
        *schema_raw = oxa_ir::raw_json_at(raw, &["response_format", "json_schema", "schema"])
            .map_err(|error| Error::new(error.to_string()))?
            .map(str::to_owned);
    }
    // Keep each function tool's schema source so a later strict encode can
    // write it back verbatim (N-SC-13). Chat decode keeps tool order, so the
    // IR index names the same wire slot. Parse the wire `tools` array once and
    // navigate each entry directly: re-resolving `tools[index]` per tool with
    // `raw_json_at_wire` re-parsed the whole array every time (O(n^2) over the
    // function tools).
    if let Some(tools) = value.tools.as_mut() {
        let entries: Vec<&RawValue> = match oxa_ir::raw_json_at(raw, &["tools"])
            .map_err(|error| Error::new(error.to_string()))?
        {
            Some(tools_text) => {
                serde_json::from_str(tools_text).map_err(|error| Error::new(error.to_string()))?
            }
            None => Vec::new(),
        };
        for (index, tool) in tools.iter_mut().enumerate() {
            if (tool.tool_type.is_some() && tool.tool_type != Some(oxa_ir::ToolType::Function))
                || tool.input_schema.is_none()
            {
                continue;
            }
            let Some(entry) = entries.get(index) else {
                continue;
            };
            let path = [
                oxa_ir::WirePath::key("function"),
                oxa_ir::WirePath::key("parameters"),
            ];
            if let Some(text) = oxa_ir::raw_json_at_wire(entry.get(), &path)
                .map_err(|error| Error::new(error.to_string()))?
            {
                tool.input_schema_raw = Some(text.to_owned());
            }
        }
    }
    Ok((value, crate::audit::audit_losses(raw, "request", losses)?))
}

/// [`decode_response_json`] plus non-document bindings at final response
/// block positions (spec/01 §3.10). Without a declared `expected` the
/// signatures stay unbound.
pub fn decode_response_json_with_signature_bindings(
    raw: &str,
    config: &Config,
    expected: Option<oxa_ir::SignatureOrigin>,
) -> Result<(IrResponse, Vec<oxa_ir::SignatureBinding>, Vec<Loss>), Error> {
    let (response, losses) = decode_response_json(raw, config)?;
    let bindings = expected
        .map(|origin| oxa_ir::response_signature_bindings(&response, origin))
        .unwrap_or_default();
    Ok((response, bindings, losses))
}

pub fn decode_response_json(raw: &str, config: &Config) -> Result<(IrResponse, Vec<Loss>), Error> {
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    oxa_ir::reject_duplicate_keys(raw)
        .map_err(|error| Error::new(format!("chatcompletions: {error}")))?;
    let cleaned = crate::audit::clean_json(root, "response")?;
    let wire: Response =
        serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
    let (value, losses) = decode_response(&wire, config)?;
    Ok((value, crate::audit::audit_losses(raw, "response", losses)?))
}
